package store

import (
	"context"
	"testing"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/agent/protocol"
	"github.com/Busnes-app/kyyard-server/internal/store/migrations"
)

// An ended connection's writes reach only what its own session claimed or took: a successor
// that claimed the endpoint, and the commands and deployments handed to it, are not touched,
// however late the old writes land. The successor's claim abandons what the old session left in
// flight, once. The agent's real result still settles a deployment whichever connection
// delivers it.
func TestEndedSessionTouchesOnlyItsOwnWork(t *testing.T) {
	t.Parallel()
	st, a, app, endpoint, _, _, d, key := applyFixture(t)
	ctx := context.Background()
	ts := st.Tenancy()
	state := func() string {
		t.Helper()
		s, err := ts.EndpointState(ctx, endpoint)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	if state() != "active" {
		t.Fatalf("fixture endpoint is %s", state())
	}

	// An endpoint no connection has claimed is not marked by an empty session.
	if err := ts.MarkEndpointOffline(ctx, endpoint, ""); err != nil || state() != "active" {
		t.Fatalf("an empty session marked the endpoint: %s %v", state(), err)
	}
	if err := ts.ClaimEndpointSession(ctx, endpoint, ""); err == nil {
		t.Fatal("an empty session claimed the endpoint")
	}

	if err := ts.ClaimEndpointSession(ctx, endpoint, "old"); err != nil {
		t.Fatal(err)
	}
	oldCmd, err := ts.CreateCommand(ctx, a, endpoint, protocol.ActionImagePull, "docker.io/library/alpine:3.24", "", protocol.Expectation{})
	if err != nil {
		t.Fatal(err)
	}
	mustName(t)(ts.MarkCommandDispatched(ctx, oldCmd.ID, "old"))
	if _, _, err := ts.ApplyDeployment(ctx, a, app.ID, d.ID, "shop", key, protocol.MaxDeploymentRequestBytes); err != nil {
		t.Fatal(err)
	}
	mustName(t)(ts.MarkDeploymentDispatched(ctx, d.ID, "old"))

	// The successor claims the endpoint, which abandons what the old session left in flight,
	// and takes a command of its own. A dispatch mark does not move a deployment no longer
	// applying.
	if err := ts.ClaimEndpointSession(ctx, endpoint, "new"); err != nil {
		t.Fatal(err)
	}
	if got, err := ts.ReadCommand(ctx, a, endpoint, oldCmd.ID); err != nil || got.Outcome != protocol.OutcomeUnknown || got.Detail != AbandonedDetail {
		t.Fatalf("the old session's command after the claim: %+v %v", got, err)
	}
	if got, _ := ts.ReadDeployment(ctx, a, app.ID, d.ID); got.State != "unknown" || got.Detail != AbandonedDetail {
		t.Fatalf("the old session's deployment after the claim: %+v", got)
	}
	newCmd, err := ts.CreateCommand(ctx, a, endpoint, protocol.ActionImagePull, "docker.io/library/alpine:3.23", "", protocol.Expectation{})
	if err != nil {
		t.Fatal(err)
	}
	// Work is named on a connection only while the endpoint row names it: the old session can
	// no longer take anything, and its frame is then not sent.
	if named, err := ts.MarkCommandDispatched(ctx, newCmd.ID, "old"); err != nil || named {
		t.Fatalf("the old session named a command after the successor's claim: %v %v", named, err)
	}
	mustName(t)(ts.MarkCommandDispatched(ctx, newCmd.ID, "new"))
	if named, err := ts.MarkDeploymentDispatched(ctx, d.ID, "new"); err != nil || named {
		t.Fatalf("an abandoned deployment was named again: %v %v", named, err)
	}
	// Claiming again under the same session leaves that session's own work alone.
	if err := ts.ClaimEndpointSession(ctx, endpoint, "new"); err != nil {
		t.Fatal(err)
	}
	if got, err := ts.ReadCommand(ctx, a, endpoint, newCmd.ID); err != nil || got.Outcome != "" {
		t.Fatalf("the claim settled its own session's command: %+v %v", got, err)
	}

	// The old session's late writes find nothing left: the claim already wrote them, and the
	// abandon is audited once.
	if err := ts.MarkEndpointOffline(ctx, endpoint, "old"); err != nil {
		t.Fatal(err)
	}
	if state() != "active" {
		t.Fatalf("the old session demoted the successor's endpoint: %s", state())
	}
	if n, err := ts.AbandonCommands(ctx, endpoint, "old"); err != nil || n != 0 {
		t.Fatalf("old session's commands: %d %v", n, err)
	}
	if got, err := ts.ReadCommand(ctx, a, endpoint, newCmd.ID); err != nil || got.Outcome != "" {
		t.Fatalf("the old session settled the successor's command: %+v %v", got, err)
	}
	if n, err := ts.AbandonDeployments(ctx, "new"); err != nil || n != 0 {
		t.Fatalf("the successor abandoned the old session's deployment: %d %v", n, err)
	}
	if n, err := ts.AbandonDeployments(ctx, "old"); err != nil || n != 0 {
		t.Fatalf("old session's deployments: %d %v", n, err)
	}
	var abandoned int
	if err := st.db.QueryRow(st.rebind(`SELECT COUNT(*) FROM audit_records WHERE correlation_id=? AND details=?`), d.CorrelationID, "outcome=abandoned").Scan(&abandoned); err != nil || abandoned != 1 {
		t.Fatalf("abandon audit rows: %d %v", abandoned, err)
	}
	// The agent re-sends its real answer over the successor's connection; it settles the row.
	if err := ts.SettleDeployment(ctx, endpoint, settledResult(d, protocol.OutcomeFailed, "")); err != nil {
		t.Fatal(err)
	}
	if got, _ := ts.ReadDeployment(ctx, a, app.ID, d.ID); got.State != "failed" {
		t.Fatalf("the real result did not settle: %+v", got)
	}

	// The successor's own end marks both.
	if err := ts.MarkEndpointOffline(ctx, endpoint, "new"); err != nil || state() != "offline" {
		t.Fatalf("the owning session could not mark the endpoint offline: %s %v", state(), err)
	}
	if n, err := ts.AbandonCommands(ctx, endpoint, "new"); err != nil || n != 1 {
		t.Fatalf("successor's commands: %d %v", n, err)
	}
}

// A process that dies with a connection open writes nothing at its end. The next start settles
// its commands, the agent's new connection claims the endpoint (which abandons the old
// deployment) and its own end marks it offline, the old deployment still takes the agent's real
// result, and one with no result stays unknown: nothing stays applying.
func TestRestartMidSessionLeavesNothingInFlight(t *testing.T) {
	t.Parallel()
	for _, answered := range []bool{true, false} {
		st, a, app, endpoint, _, _, d, key := applyFixture(t)
		ctx := context.Background()
		ts := st.Tenancy()
		if err := ts.ClaimEndpointSession(ctx, endpoint, "dead-process"); err != nil {
			t.Fatal(err)
		}
		cmd, err := ts.CreateCommand(ctx, a, endpoint, protocol.ActionImagePull, "docker.io/library/alpine:3.24", "", protocol.Expectation{})
		if err != nil {
			t.Fatal(err)
		}
		mustName(t)(ts.MarkCommandDispatched(ctx, cmd.ID, "dead-process"))
		if _, _, err := ts.ApplyDeployment(ctx, a, app.ID, d.ID, "shop", key, protocol.MaxDeploymentRequestBytes); err != nil {
			t.Fatal(err)
		}
		mustName(t)(ts.MarkDeploymentDispatched(ctx, d.ID, "dead-process"))

		// The next process starts.
		if _, err := ts.ReconcileAfterStart(ctx); err != nil {
			t.Fatal(err)
		}
		if got, err := ts.ReadCommand(ctx, a, endpoint, cmd.ID); err != nil || got.Outcome != protocol.OutcomeUnknown {
			t.Fatalf("a command of the dead process: %+v %v", got, err)
		}
		// No connection survives a restart: the endpoint reads offline until its agent is back.
		if s, holder := endpointHolder(t, st, endpoint); s != "offline" || holder != "" {
			t.Fatalf("after the restart the endpoint is %s held by %q", s, holder)
		}
		if named, err := ts.MarkDeploymentDispatched(ctx, d.ID, "dead-process"); err != nil || named {
			t.Fatalf("the dead process's session still names work: %v %v", named, err)
		}
		if err := ts.ClaimEndpointSession(ctx, endpoint, "after-restart"); err != nil {
			t.Fatal(err)
		}
		reconnected(t, ts, endpoint)
		if answered {
			// The agent re-sends its answer on the new connection.
			if err := ts.SettleDeployment(ctx, endpoint, settledResult(d, protocol.OutcomeFailed, "")); err != nil {
				t.Fatal(err)
			}
		}
		if err := ts.MarkEndpointOffline(ctx, endpoint, "after-restart"); err != nil {
			t.Fatal(err)
		}
		if s, _ := ts.EndpointState(ctx, endpoint); s != "offline" {
			t.Fatalf("the new connection's end left the endpoint %s", s)
		}
		if !answered {
			if _, err := st.db.Exec(st.rebind(`UPDATE deployments SET deadline=? WHERE id=?`), time.Now().Add(-3*time.Minute), d.ID); err != nil {
				t.Fatal(err)
			}
			if _, err := ts.Prune(ctx); err != nil {
				t.Fatal(err)
			}
		}
		want := "failed"
		if !answered {
			want = "unknown"
		}
		if got, _ := ts.ReadDeployment(ctx, a, app.ID, d.ID); got.State != want {
			t.Fatalf("answered=%v: deployment %+v, want %s", answered, got, want)
		}
	}
}

// Migration 49 runs on a server with work in flight: an applying deployment, a dispatched
// command and an active endpoint. They keep their state with an empty session, the next start
// settles the command, the agent's next connection takes the endpoint and its end marks it,
// and the deployment still takes the agent's result.
func TestAgentSessionMigrationWithWorkInFlight(t *testing.T) {
	t.Parallel()
	st, a, app, endpoint, _, _, d, key := applyFixture(t)
	ctx := context.Background()
	ts := st.Tenancy()
	if _, _, err := ts.ApplyDeployment(ctx, a, app.ID, d.ID, "shop", key, protocol.MaxDeploymentRequestBytes); err != nil {
		t.Fatal(err)
	}
	cmd, err := ts.CreateCommand(ctx, a, endpoint, protocol.ActionImagePull, "docker.io/library/alpine:3.24", "", protocol.Expectation{})
	if err != nil {
		t.Fatal(err)
	}
	if err := ts.ClaimEndpointSession(ctx, endpoint, "pre-upgrade"); err != nil {
		t.Fatal(err)
	}
	mustName(t)(ts.MarkCommandDispatched(ctx, cmd.ID, "pre-upgrade"))
	// Back to the version 48 schema, with the work still in flight.
	for _, q := range []string{
		`DROP INDEX idx_endpoint_commands_session`, `DROP INDEX idx_deployments_session`,
		`ALTER TABLE endpoints DROP COLUMN session_id`, `ALTER TABLE endpoint_commands DROP COLUMN session_id`, `ALTER TABLE deployments DROP COLUMN session_id`,
		`DELETE FROM schema_migrations WHERE version = 49`,
	} {
		if _, err := st.db.ExecContext(ctx, q); err != nil {
			t.Fatal(q, err)
		}
	}
	if err := migrations.Run(ctx, st.db, st.Driver()); err != nil {
		t.Fatal(err)
	}
	var deployment, command, endpointSession string
	if err := st.db.QueryRowContext(ctx, st.rebind(`SELECT session_id FROM deployments WHERE id=?`), d.ID).Scan(&deployment); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, st.rebind(`SELECT session_id FROM endpoint_commands WHERE id=?`), cmd.ID).Scan(&command); err != nil {
		t.Fatal(err)
	}
	if err := st.db.QueryRowContext(ctx, st.rebind(`SELECT session_id FROM endpoints WHERE id=?`), endpoint).Scan(&endpointSession); err != nil {
		t.Fatal(err)
	}
	if deployment != "" || command != "" || endpointSession != "" {
		t.Fatalf("sessions after the upgrade: %q %q %q", deployment, command, endpointSession)
	}
	if got, _ := ts.ReadDeployment(ctx, a, app.ID, d.ID); got.State != "applying" {
		t.Fatalf("the upgrade moved the running deployment: %+v", got)
	}

	if _, err := ts.ReconcileAfterStart(ctx); err != nil {
		t.Fatal(err)
	}
	if got, _ := ts.ReadCommand(ctx, a, endpoint, cmd.ID); got.Outcome != protocol.OutcomeUnknown {
		t.Fatalf("the pre-upgrade command after start: %+v", got)
	}
	if s, holder := endpointHolder(t, st, endpoint); s != "offline" || holder != "" {
		t.Fatalf("after the upgrade's start the endpoint is %s held by %q", s, holder)
	}
	// An empty session matches nothing.
	if n, err := ts.AbandonDeployments(ctx, ""); err != nil || n != 0 {
		t.Fatalf("an empty session abandoned %d: %v", n, err)
	}
	if err := ts.ClaimEndpointSession(ctx, endpoint, "after-upgrade"); err != nil {
		t.Fatal(err)
	}
	reconnected(t, ts, endpoint)
	if err := ts.SettleDeployment(ctx, endpoint, settledResult(d, protocol.OutcomeFailed, "")); err != nil {
		t.Fatal(err)
	}
	if got, _ := ts.ReadDeployment(ctx, a, app.ID, d.ID); got.State != "failed" {
		t.Fatalf("the agent's result after the upgrade: %+v", got)
	}
	if err := ts.MarkEndpointOffline(ctx, endpoint, "after-upgrade"); err != nil {
		t.Fatal(err)
	}
	if s, _ := ts.EndpointState(ctx, endpoint); s != "offline" {
		t.Fatalf("endpoint after the new connection's end: %s", s)
	}
}

// mustName fails the test unless a dispatch mark named the work.
func mustName(t *testing.T) func(bool, error) {
	t.Helper()
	return func(named bool, err error) {
		t.Helper()
		if err != nil || !named {
			t.Fatalf("the dispatch mark did not name the work: %v %v", named, err)
		}
	}
}

// endpointHolder reads the endpoint's state and the session holding it.
func endpointHolder(t *testing.T, st *SQLStore, endpoint string) (state, session string) {
	t.Helper()
	if err := st.db.QueryRow(st.rebind(`SELECT state,session_id FROM endpoints WHERE id=?`), endpoint).Scan(&state, &session); err != nil {
		t.Fatal(err)
	}
	return state, session
}

// reconnected reports inventory on the connection that just claimed the endpoint, which makes
// an offline endpoint active again.
func reconnected(t *testing.T, ts TenancyStore, endpoint string) {
	t.Helper()
	if ok, err := ts.AcceptInventory(context.Background(), endpoint, uint64(time.Now().Add(time.Minute).Unix()), time.Now(), nil); err != nil || !ok {
		t.Fatalf("inventory after reconnecting: %v %v", ok, err)
	}
	if s, _ := ts.EndpointState(context.Background(), endpoint); s != "active" {
		t.Fatalf("reconnected endpoint is %s", s)
	}
}

// dispatchOn claims the endpoint for session and names the command on it, as a connection does
// before it sends the frame.
func dispatchOn(t *testing.T, ts TenancyStore, endpoint, command, session string) {
	t.Helper()
	if err := ts.ClaimEndpointSession(context.Background(), endpoint, session); err != nil {
		t.Fatal(err)
	}
	mustName(t)(ts.MarkCommandDispatched(context.Background(), command, session))
}
