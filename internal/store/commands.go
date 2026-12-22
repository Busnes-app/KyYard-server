package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/agent/protocol"
	"github.com/Busnes-app/kyyard-server/internal/permissions"
	"github.com/google/uuid"
)

// CommandRetention keeps a settled command long enough to answer "what happened to my restart"
// the next morning, and no longer. An unsettled one is never pruned: a command whose outcome
// nobody knows is exactly the record an operator needs.
const CommandRetention = 7 * 24 * time.Hour

// CommandDeadline is how long an agent has to answer before the outcome is timed out.
const CommandDeadline = 30 * time.Second

// Command is one instruction and what became of it. Outcome is empty while the command is in
// flight; afterwards it is one of protocol's five, and the set is closed, so a command whose
// answer never arrived reads as unknown rather than as a row with nothing in it.
type Command struct {
	ID             string               `json:"id"`
	EndpointID     string               `json:"endpoint_id"`
	OrganizationID string               `json:"organization_id"`
	EnvironmentID  string               `json:"environment_id"`
	ActorID        string               `json:"actor_id"`
	RequestID      string               `json:"request_id"`
	Action         string               `json:"action"`
	ContainerID    string               `json:"container_id,omitempty"`
	Reference      string               `json:"reference,omitempty"`
	Expects        protocol.Expectation `json:"expects"`
	Deadline       time.Time            `json:"deadline"`
	Outcome        string               `json:"outcome"`
	Detail         string               `json:"detail,omitempty"`
	CreatedAt      time.Time            `json:"created_at"`
	DispatchedAt   *time.Time           `json:"dispatched_at,omitempty"`
	SettledAt      *time.Time           `json:"settled_at,omitempty"`
	// Result is a direct recreate or run's step table; nil for every other command.
	Result *storedDeploymentResult `json:"result,omitempty"`
	// ResultContainerID is the container a direct command created; ContainerID stays its target.
	ResultContainerID string `json:"result_container_id,omitempty"`
}

// InFlight reports whether the command is still waiting for an answer.
func (c *Command) InFlight() bool { return c.Outcome == "" }

// commandActions maps each action to the permission it needs. Removing a container is not a
// stronger form of stopping one: it is a different thing to be allowed to do.
var commandActions = map[string]permissions.Action{
	protocol.ActionStart:       permissions.ContainerOperate,
	protocol.ActionStop:        permissions.ContainerOperate,
	protocol.ActionRestart:     permissions.ContainerOperate,
	protocol.ActionRemove:      permissions.ContainerDestroy,
	protocol.ActionImagePull:   permissions.ImagePull,
	protocol.ActionImageRemove: permissions.ImageDestroy,
	// A restart or scale is reversible like a container restart; a delete is not.
	protocol.ActionWorkloadRestart: permissions.ContainerOperate,
	protocol.ActionWorkloadScale:   permissions.ContainerOperate,
	protocol.ActionWorkloadDelete:  permissions.ContainerDestroy,
	protocol.ActionPodDelete:       permissions.ContainerDestroy,
}

// CommandPermission is the permission a command action needs; false for an unknown action.
func CommandPermission(action string) (permissions.Action, bool) {
	if directActions[action] || action == ActionWorkloadApply || action == ActionWorkloadRun {
		return permissions.ContainerConfigure, true
	}
	p, ok := commandActions[action]
	return p, ok
}

// destructivePermissions are the permissions whose actions cannot be undone. Destructiveness
// is a property of what an action is allowed to do rather than a list beside the actions, so a
// new action granted one of these inherits the confirmation ceremony rather than missing it.
var destructivePermissions = map[permissions.Action]bool{
	permissions.ContainerDestroy: true,
	permissions.ImageDestroy:     true,
}

// imageActions name a reference rather than a container.
var imageActions = map[string]bool{protocol.ActionImagePull: true, protocol.ActionImageRemove: true}

// CreateCommand records the intent before anything is sent. The row exists first so that a
// command which is dispatched and then lost still has somewhere to be marked unknown: an
// operation the control plane cannot account for is worse than one that failed.
func (t *tenancyStore) CreateCommand(ctx context.Context, a TenantAccess, endpointID, action, containerID, confirm string, expects protocol.Expectation) (*Command, error) {
	needs, ok := commandActions[action]
	if !ok {
		return nil, fmt.Errorf("%w: unsupported action %q", ErrInvalid, action)
	}
	if workloadActions[action] {
		return t.createWorkloadCommand(ctx, a, endpointID, action, containerID, confirm, expects)
	}
	if expects.Replicas != nil {
		return nil, fmt.Errorf("%w: replicas are a scale's", ErrInvalid)
	}
	destructive := destructivePermissions[needs]
	if needs == permissions.ContainerDestroy && expects.State == "" {
		// Without this the actor is asking to destroy whatever is there now, not the thing
		// they looked at.
		return nil, fmt.Errorf("%w: a destructive command must say what state it expects", ErrInvalid)
	}
	if imageActions[action] {
		if !protocol.ValidImageReference(containerID) {
			return nil, fmt.Errorf("%w: image reference", ErrInvalid)
		}
		if _, tag := protocol.SplitImageReference(containerID); tag == "" && action == protocol.ActionImagePull {
			// Recorded as what was actually asked for. A bare name means every tag in the
			// repository to a runtime, so the record would say less than the command did.
			return nil, fmt.Errorf("%w: a pull must name a tag or a digest", ErrInvalid)
		}
		if expects.ImageDigest != "" || expects.State != "" {
			// An image has no state, and its digest is not the caller's to assert: a removal
			// pins identity from the inventory below. Accepting an expectation here and
			// ignoring it would read as a check that happened.
			return nil, fmt.Errorf("%w: an image command carries no expectation", ErrInvalid)
		}
	} else if !protocol.ValidContainerID(containerID) {
		// Docker's own grammar for a name or ID. displaySafe is not enough for a value that
		// becomes part of a URL: it permits a slash, a query and a fragment.
		return nil, fmt.Errorf("%w: container", ErrInvalid)
	}
	if !displaySafe(expects.ImageDigest) || !displaySafe(expects.State) {
		return nil, fmt.Errorf("%w: expectation", ErrInvalid)
	}
	now := time.Now().UTC()
	cmd := &Command{
		ID:         uuid.NewString(),
		EndpointID: endpointID,
		ActorID:    a.Principal(),
		Action:     action,
		Expects:    expects,
		Deadline:   now.Add(CommandDeadline),
		CreatedAt:  now,
	}
	// One target, named for what it is. An image reference is not a container ID, and a row
	// that stores it in the container column would read as one to everything downstream.
	if imageActions[action] {
		cmd.Reference = containerID
	} else {
		cmd.ContainerID = containerID
	}
	err := t.withTenantTarget(ctx, a, needs, endpointID, func(tx *sql.Tx) error {
		var state string
		row := tx.QueryRowContext(ctx, t.store.rebind(`SELECT organization_id,environment_id,state FROM endpoints WHERE id=? AND organization_id=? AND (?='' OR environment_id=?)`),
			endpointID, a.OrganizationID, a.EnvironmentID, a.EnvironmentID)
		if err := row.Scan(&cmd.OrganizationID, &cmd.EnvironmentID, &state); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return ErrNotFound
			}
			return err
		}
		if destructive && imageActions[action] {
			// The same ceremony as a container destruction, against what the host last
			// reported: confirm the reference as observed, and pin the image it resolved to
			// so the agent refuses if the tag has since moved to a different image.
			observed, imageID, err := t.confirmableImage(ctx, tx, endpointID, containerID)
			if err != nil {
				return err
			}
			if confirm != observed {
				return fmt.Errorf("%w: confirm must be %q", ErrInvalid, observed)
			}
			cmd.Reference = observed
			cmd.Expects.ImageDigest = imageID
		} else if destructive {
			// The confirmation is checked against what the server knows the container is
			// called, not against the request repeating itself, which would attest to
			// nothing. The identifier may be a name or an ID; both resolve here.
			name, resolvedID, err := t.confirmable(ctx, tx, endpointID, containerID)
			if err != nil {
				return err
			}
			if confirm != name {
				return fmt.Errorf("%w: confirm must be %q", ErrInvalid, name)
			}
			// What travels is the container the confirmation was checked against, not the
			// name it answered to. A name is a label the runtime reassigns: a compose
			// recreate puts a different container behind it, and the preview warns about
			// exactly that. Sending the name would confirm one container and destroy
			// whichever holds the label when the agent acts.
			cmd.ContainerID = resolvedID
		}
		if state != "active" {
			// A command for an endpoint that is not connected has nowhere to go, and queueing
			// it would mean an operator's decision executing at an unknown later time against
			// a host whose state they have not seen since.
			return fmt.Errorf("%w: it is %s", ErrEndpointOffline, state)
		}
		cmd.RequestID = a.CorrelationID
		// Marshalled here because a destructive image command pins its expectation above.
		raw, err := json.Marshal(cmd.Expects)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, t.store.rebind(`INSERT INTO endpoint_commands (id,endpoint_id,organization_id,environment_id,actor_id,request_id,action,container_id,reference,expects,deadline,created_at) VALUES (?,?,?,?,?,?,?,?,?,?,?,?)`),
			cmd.ID, cmd.EndpointID, cmd.OrganizationID, cmd.EnvironmentID, cmd.ActorID, cmd.RequestID, cmd.Action, cmd.ContainerID, cmd.Reference, string(raw), cmd.Deadline, cmd.CreatedAt)
		return err
	})
	if err != nil {
		return nil, err
	}
	return cmd, nil
}

// MarkCommandDispatched names the connection session the command's frame is about to be handed
// to, before it is queued, in one statement that holds only while the endpoint row still names
// session: false means another connection holds the endpoint (or none does), or the command was
// already named, and the frame must not be sent. Until this is set the command was never sent;
// a restart settles it as unknown so it stops looking pending. Only that connection's end
// abandons it.
func (t *tenancyStore) MarkCommandDispatched(ctx context.Context, id, session string) (bool, error) {
	if session == "" {
		return false, ErrInvalid
	}
	res, err := t.store.db.ExecContext(ctx, t.store.rebind(`UPDATE endpoint_commands SET dispatched_at=?, session_id=? WHERE id=? AND dispatched_at IS NULL AND EXISTS (SELECT 1 FROM endpoints e WHERE e.id=endpoint_commands.endpoint_id AND e.session_id=?)`), time.Now().UTC(), session, id, session)
	if err != nil {
		return false, err
	}
	n, err := res.RowsAffected()
	return n == 1, err
}

// AbandonedDetail is the detail a connection's end writes on work it took and left unanswered
// (outcome or state unknown). FailUnsentCommand and FailDeployment recognise it, and only it.
const AbandonedDetail = "the connection ended before a result arrived"

// FailUnsentCommand records that a command's frame certainly never left the server: its sender
// was refused before or at the queue. Either kind of command (a result or a deployment.result
// settles it) becomes failed with detail, from an empty outcome or from the unknown its
// connection's end wrote (AbandonedDetail) while the sender held it. A real answer is never
// touched: it carries the agent's own detail, or for a direct command its stored result.
func (t *tenancyStore) FailUnsentCommand(ctx context.Context, endpointID, id, detail string) error {
	detail = protocol.CleanText(detail, protocol.MaxResultDetailBytes)
	res, err := t.store.db.ExecContext(ctx, t.store.rebind(`UPDATE endpoint_commands SET outcome=?, detail=?, settled_at=? WHERE id=? AND endpoint_id=? AND (outcome='' OR (outcome=? AND detail=?)) AND action NOT IN `+directIn),
		append([]any{protocol.OutcomeFailed, detail, time.Now().UTC(), id, endpointID, protocol.OutcomeUnknown, AbandonedDetail}, settledByResult...)...)
	if err != nil {
		return err
	}
	if n, err := res.RowsAffected(); err != nil || n == 1 {
		return err
	}
	err = t.settleDirect(ctx, endpointID, id, protocol.OutcomeFailed, detail, "", "", nil, `(outcome='' OR (outcome=? AND detail=? AND result=''))`, []any{protocol.OutcomeUnknown, AbandonedDetail})
	if errors.Is(err, ErrNotFound) {
		return nil
	}
	return err
}

// SettleCommand records an outcome once. The first answer wins: a late duplicate from an agent
// that retried, or an unknown written when the socket dropped, must not overwrite a real one.
// A direct command is not its to settle (SettleDirectCommand, FailUnsentCommand).
func (t *tenancyStore) SettleCommand(ctx context.Context, endpointID, id, outcome, detail string) error {
	switch outcome {
	case protocol.OutcomeSucceeded, protocol.OutcomeFailed, protocol.OutcomeDenied, protocol.OutcomeTimedOut, protocol.OutcomeUnknown:
	default:
		return fmt.Errorf("%w: outcome %q", ErrInvalid, outcome)
	}
	detail = protocol.CleanText(detail, protocol.MaxResultDetailBytes)
	_, err := t.store.db.ExecContext(ctx, t.store.rebind(`UPDATE endpoint_commands SET outcome=?, detail=?, settled_at=? WHERE id=? AND endpoint_id=? AND outcome='' AND action NOT IN `+directIn),
		append([]any{outcome, detail, time.Now().UTC(), id, endpointID}, settledByResult...)...)
	return err
}

// AbandonCommands settles everything the connection session took and has not answered as
// unknown. The socket going is not evidence that the work did not happen, so the outcome says
// exactly that rather than guessing at failure, and nothing is retried on its own. A direct
// command gets its outcome audit row (code disconnected) like any other settle. Work a later
// connection of the same endpoint took is not this connection's to abandon.
func (t *tenancyStore) AbandonCommands(ctx context.Context, endpointID, session string) (int64, error) {
	tx, err := t.store.beginTx(ctx, true)
	if err != nil {
		return 0, err
	}
	defer tx.Rollback()
	n, err := t.abandonCommandsTx(ctx, tx, endpointID, `session_id=?`, session)
	if err != nil {
		return 0, err
	}
	return n, tx.Commit()
}

// abandonCommandsTx settles as unknown the endpoint's dispatched, unanswered commands whose
// session matches sessionFilter (never the empty session), inside the caller's audited
// transaction. Direct commands get their outcome audit row.
func (t *tenancyStore) abandonCommandsTx(ctx context.Context, tx *sql.Tx, endpointID, sessionFilter string, sessionArgs ...any) (int64, error) {
	inFlight := `endpoint_id=? AND ` + sessionFilter + ` AND session_id<>'' AND outcome='' AND dispatched_at IS NOT NULL`
	filterArgs := append([]any{endpointID}, sessionArgs...)
	direct, err := t.directIDs(ctx, tx, inFlight, filterArgs...)
	if err != nil {
		return 0, err
	}
	now := time.Now().UTC()
	result, err := tx.ExecContext(ctx, t.store.rebind(`UPDATE endpoint_commands SET outcome=?, detail=?, settled_at=? WHERE `+inFlight),
		append([]any{protocol.OutcomeUnknown, AbandonedDetail, now}, filterArgs...)...)
	if err != nil {
		return 0, err
	}
	for _, id := range direct {
		if err := t.auditDirect(ctx, tx, endpointID, id, protocol.OutcomeUnknown, "disconnected", "", now); err != nil {
			return 0, err
		}
	}
	return result.RowsAffected()
}

// ReadCommand returns one command in the caller's scope.
func (t *tenancyStore) ReadCommand(ctx context.Context, a TenantAccess, endpointID, id string) (*Command, error) {
	var cmd *Command
	err := t.readTenant(ctx, a, permissions.EndpointRead, func(tx *sql.Tx) error {
		if err := t.endpointInScope(ctx, tx, a, endpointID); err != nil {
			return err
		}
		row := tx.QueryRowContext(ctx, t.store.rebind(commandColumns+` WHERE id=? AND endpoint_id=?`), id, endpointID)
		var err error
		cmd, err = scanCommand(row)
		return err
	})
	if err != nil {
		return nil, err
	}
	return cmd, nil
}

// ListCommands returns an endpoint's recent commands, newest first; a non-empty containerID
// narrows them to that container, a non-empty reference to that image or workload.
func (t *tenancyStore) ListCommands(ctx context.Context, a TenantAccess, endpointID, containerID, reference string, limit int) ([]Command, error) {
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	out := []Command{}
	err := t.readTenant(ctx, a, permissions.EndpointRead, func(tx *sql.Tx) error {
		if err := t.endpointInScope(ctx, tx, a, endpointID); err != nil {
			return err
		}
		query, args := commandColumns+` WHERE endpoint_id=? ORDER BY created_at DESC LIMIT ?`, []any{endpointID, limit}
		switch {
		case containerID != "":
			query, args = commandColumns+` WHERE endpoint_id=? AND (container_id=? OR result_container_id=?) ORDER BY created_at DESC LIMIT ?`, []any{endpointID, containerID, containerID, limit}
		case reference != "":
			query, args = commandColumns+` WHERE endpoint_id=? AND reference=? ORDER BY created_at DESC LIMIT ?`, []any{endpointID, reference, limit}
		}
		rows, err := tx.QueryContext(ctx, t.store.rebind(query), args...)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			cmd, err := scanCommand(rows)
			if err != nil {
				return err
			}
			out = append(out, *cmd)
		}
		return rows.Err()
	})
	if err != nil {
		return nil, err
	}
	return out, nil
}

const commandColumns = `SELECT id,endpoint_id,organization_id,environment_id,actor_id,request_id,action,container_id,reference,expects,deadline,outcome,detail,created_at,dispatched_at,settled_at,result,result_container_id FROM endpoint_commands`

type scanner interface{ Scan(dest ...any) error }

func scanCommand(row scanner) (*Command, error) {
	var c Command
	var expects, result string
	var deadline, created any
	var dispatched, settled sql.NullTime
	if err := row.Scan(&c.ID, &c.EndpointID, &c.OrganizationID, &c.EnvironmentID, &c.ActorID, &c.RequestID, &c.Action, &c.ContainerID, &c.Reference, &expects, &deadline, &c.Outcome, &c.Detail, &created, &dispatched, &settled, &result, &c.ResultContainerID); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrNotFound
		}
		return nil, err
	}
	var err error
	if c.Deadline, err = scanTime(deadline); err != nil {
		return nil, err
	}
	if c.CreatedAt, err = scanTime(created); err != nil {
		return nil, err
	}
	if dispatched.Valid {
		at := dispatched.Time.UTC()
		c.DispatchedAt = &at
	}
	if settled.Valid {
		at := settled.Time.UTC()
		c.SettledAt = &at
	}
	if err := json.Unmarshal([]byte(expects), &c.Expects); err != nil {
		return nil, err
	}
	if result != "" {
		if err := json.Unmarshal([]byte(result), &c.Result); err != nil {
			return nil, err
		}
	}
	return &c, nil
}

// confirmable resolves a container identifier against the last inventory and returns both the
// name a destructive confirmation must repeat and the ID the command will carry. Without an
// inventory there is nothing to confirm against, and guessing would make the confirmation
// ceremonial.
func (t *tenancyStore) confirmable(ctx context.Context, tx *sql.Tx, endpointID, identifier string) (name, id string, err error) {
	var raw string
	err = tx.QueryRowContext(ctx, t.store.rebind(`SELECT snapshot FROM endpoint_inventory WHERE endpoint_id=?`), endpointID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("%w: this endpoint has reported no inventory to confirm against", ErrInvalid)
	}
	if err != nil {
		return "", "", err
	}
	var snap protocol.Snapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return "", "", err
	}
	for _, c := range snap.Containers {
		if c.ID == identifier || c.Name == identifier {
			if !protocol.ValidContainerID(c.ID) {
				return "", "", fmt.Errorf("%w: the recorded container ID is not usable", ErrInvalid)
			}
			return c.Name, c.ID, nil
		}
	}
	return "", "", fmt.Errorf("%w: no container %q in the last inventory", ErrNotFound, identifier)
}

// confirmableImage resolves an image reference against the last inventory the same way
// confirmable resolves a container: it answers with the reference as the host reported it,
// which is what the operator must type back, and the image ID that reference stands for.
//
// The reference rather than the ID is what gets dispatched. Docker treats the two differently
// -- deleting a tag untags, deleting an ID deletes the image under every tag it has -- so
// substituting the ID would quietly widen what the operator confirmed. The ID travels as the
// expectation instead, and the agent refuses if the tag has moved.
func (t *tenancyStore) confirmableImage(ctx context.Context, tx *sql.Tx, endpointID, identifier string) (observed, id string, err error) {
	var raw string
	err = tx.QueryRowContext(ctx, t.store.rebind(`SELECT snapshot FROM endpoint_inventory WHERE endpoint_id=?`), endpointID).Scan(&raw)
	if errors.Is(err, sql.ErrNoRows) {
		return "", "", fmt.Errorf("%w: this endpoint has reported no inventory to confirm against", ErrInvalid)
	}
	if err != nil {
		return "", "", err
	}
	var snap protocol.Snapshot
	if err := json.Unmarshal([]byte(raw), &snap); err != nil {
		return "", "", err
	}
	for _, im := range snap.Images {
		for _, candidate := range append(append([]string{im.ID}, im.Tags...), im.Digests...) {
			if candidate != identifier {
				continue
			}
			if !protocol.ValidImageReference(im.ID) || !protocol.ValidImageReference(candidate) {
				return "", "", fmt.Errorf("%w: the recorded image is not usable", ErrInvalid)
			}
			return candidate, im.ID, nil
		}
	}
	return "", "", fmt.Errorf("%w: no image %q in the last inventory", ErrNotFound, identifier)
}
