package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/agent/protocol"
	"github.com/Busnes-app/kyyard-server/internal/api"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

// A dropped connection's offline and abandon writes can land after the agent's next connection
// has claimed the endpoint, reported inventory and taken a command. Held at that fixed point,
// they must leave the live endpoint active and the successor's command in flight, while still
// settling the command the dropped connection carried. The successor's own end then marks both.
func TestLateOfflineWritesLeaveTheSuccessorAlone(t *testing.T) {
	t.Parallel()
	s, st, _ := setupTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ts := st.Tenancy()
	_ = ts.CreateOrganization(ctx, &store.Organization{ID: "a", Name: "A"})
	_ = ts.CreateEnvironment(ctx, &store.Environment{ID: "env-a", OrganizationID: "a", Name: "Prod"})
	admin := loginAs(t, s, st, "envadmin", "user")
	_ = ts.SetMembership(ctx, &store.OrganizationMembership{OrganizationID: "a", UserID: "usr_envadmin", Role: store.RoleOrganizationAdmin, Status: "active"})

	// The first connection's end stops before its writes until released, and says when they
	// are done. Later ends run straight through.
	var first atomic.Bool
	paused, release, written := make(chan struct{}), make(chan struct{}), make(chan struct{})
	api.SetBeforeOfflineWritesForTest(s, func(string) func() {
		if !first.CompareAndSwap(false, true) {
			return nil
		}
		close(paused)
		<-release
		return func() { close(written) }
	})

	httpSrv := httptest.NewServer(s)
	defer httpSrv.Close()
	ag := enrollAgent(t, s, st, admin, "host-guard")
	if w := tenantRequest(s, admin, "POST", "/api/organizations/a/endpoints/"+ag.id+"/approve", `{"fingerprint":"`+ag.fp+`"}`, true); w.Code != 204 {
		t.Fatal("approve")
	}
	gen := uint64(time.Now().Unix())
	online := func() *agentSocket {
		t.Helper()
		sock, reason := connect(t, ctx, httpSrv.URL, ag, ag.priv, protocol.Version)
		if sock == nil {
			t.Fatalf("connect refused: %s", reason)
		}
		gen++
		writeEnvelope(t, ctx, sock.conn, protocol.TypeInventory, protocol.Snapshot{Generation: gen, Containers: []protocol.Container{}, Images: []protocol.Image{}, Networks: []protocol.Network{}, Volumes: []protocol.Volume{}})
		// A heartbeat round trip proves the inventory was handled: the loop is sequential.
		writeEnvelope(t, ctx, sock.conn, protocol.TypeHeartbeat, nil)
		if f := readEnvelope(t, ctx, sock.conn); f.Type != protocol.TypeHeartbeat {
			t.Fatalf("expected a heartbeat, got %s", f.Type)
		}
		return sock
	}
	view := store.TenantAccess{ActorID: "usr_envadmin", OrganizationID: "a"}
	dispatch := func(sock *agentSocket, container string) store.Command {
		t.Helper()
		w := tenantRequest(s, admin, "POST", "/api/organizations/a/endpoints/"+ag.id+"/commands", `{"action":"container.stop","container":"`+container+`"}`, true)
		if w.Code != 202 {
			t.Fatalf("dispatch: %d %s", w.Code, w.Body.String())
		}
		var cmd store.Command
		_ = json.Unmarshal(w.Body.Bytes(), &cmd)
		if f := readEnvelope(t, ctx, sock.conn); f.Type != protocol.TypeCommand {
			t.Fatalf("expected the command, got %s", f.Type)
		}
		waitFor(t, func() bool {
			got, err := ts.ReadCommand(ctx, view, ag.id, cmd.ID)
			return err == nil && got.DispatchedAt != nil
		})
		return cmd
	}
	outcome := func(id string) string {
		t.Helper()
		got, err := ts.ReadCommand(ctx, view, ag.id, id)
		if err != nil {
			t.Fatal(err)
		}
		return got.Outcome
	}
	endpointState := func() string {
		t.Helper()
		e, err := ts.ReadEndpointRaw(ctx, ag.id)
		if err != nil {
			t.Fatal(err)
		}
		return e.State
	}

	old := online()
	carried := dispatch(old, "c1")
	old.conn.CloseNow()
	select {
	case <-paused:
	case <-ctx.Done():
		t.Fatal("the dropped connection's end never reached its writes")
	}

	successor := online()
	if !s.Connected(ag.id) || endpointState() != "active" {
		t.Fatalf("successor not live: connected=%v state=%s", s.Connected(ag.id), endpointState())
	}
	live := dispatch(successor, "c2")

	close(release)
	select {
	case <-written:
	case <-ctx.Done():
		t.Fatal("the dropped connection's writes never finished")
	}
	if state := endpointState(); state != "active" || !s.Connected(ag.id) {
		t.Fatalf("the late writes demoted the live endpoint: state=%s connected=%v", state, s.Connected(ag.id))
	}
	if got := outcome(carried.ID); got != protocol.OutcomeUnknown {
		t.Fatalf("the dropped connection's command: %q", got)
	}
	if got := outcome(live.ID); got != "" {
		t.Fatalf("the late writes settled the successor's command: %q", got)
	}

	// An ordinary disconnect still marks the endpoint and its work.
	successor.conn.CloseNow()
	waitFor(t, func() bool { return endpointState() == "offline" && outcome(live.ID) == protocol.OutcomeUnknown })
}

// Two connections of one endpoint claim it in reverse order: the first is admitted, then held
// just before its claim while the second evicts it, claims and goes live. Released, the first
// finds the slot gone and writes nothing, so the endpoint row keeps naming the live connection:
// it stays active and still takes work.
func TestALateClaimLeavesItsSuccessorAlone(t *testing.T) {
	t.Parallel()
	s, st, _ := setupTestServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	ts := st.Tenancy()
	_ = ts.CreateOrganization(ctx, &store.Organization{ID: "a", Name: "A"})
	_ = ts.CreateEnvironment(ctx, &store.Environment{ID: "env-a", OrganizationID: "a", Name: "Prod"})
	admin := loginAs(t, s, st, "envadmin", "user")
	_ = ts.SetMembership(ctx, &store.OrganizationMembership{OrganizationID: "a", UserID: "usr_envadmin", Role: store.RoleOrganizationAdmin, Status: "active"})

	var claims atomic.Int32
	held, release := make(chan struct{}), make(chan struct{})
	api.SetBeforeClaimForTest(s, func(string) {
		if claims.Add(1) == 1 {
			close(held)
			<-release
		}
	})
	httpSrv := httptest.NewServer(s)
	defer httpSrv.Close()
	ag := enrollAgent(t, s, st, admin, "host-claims")
	if w := tenantRequest(s, admin, "POST", "/api/organizations/a/endpoints/"+ag.id+"/approve", `{"fingerprint":"`+ag.fp+`"}`, true); w.Code != 204 {
		t.Fatal("approve")
	}

	firstEnded := make(chan string, 1)
	go func() {
		sock, reason := connect(t, ctx, httpSrv.URL, ag, ag.priv, protocol.Version)
		if sock != nil {
			sock.conn.CloseNow()
			reason = "admitted"
		}
		firstEnded <- reason
	}()
	select {
	case <-held:
	case <-ctx.Done():
		t.Fatal("the first connection never reached its claim")
	}

	// The second connection evicts the first, which cannot answer a ping while it is held.
	second, reason := connect(t, ctx, httpSrv.URL, ag, ag.priv, protocol.Version)
	if second == nil {
		t.Fatalf("the second connection was refused: %s", reason)
	}
	defer second.conn.CloseNow()
	writeEnvelope(t, ctx, second.conn, protocol.TypeInventory, protocol.Snapshot{Generation: uint64(time.Now().Unix()), Containers: []protocol.Container{}, Images: []protocol.Image{}, Networks: []protocol.Network{}, Volumes: []protocol.Volume{}})
	writeEnvelope(t, ctx, second.conn, protocol.TypeHeartbeat, nil)
	if f := readEnvelope(t, ctx, second.conn); f.Type != protocol.TypeHeartbeat {
		t.Fatalf("expected a heartbeat, got %s", f.Type)
	}

	close(release)
	select {
	case got := <-firstEnded:
		if got != protocol.CloseTimeout {
			t.Fatalf("the evicted connection ended with %q", got)
		}
	case <-ctx.Done():
		t.Fatal("the evicted connection never ended")
	}
	if e, err := ts.ReadEndpointRaw(ctx, ag.id); err != nil || e.State != "active" || !s.Connected(ag.id) {
		t.Fatalf("after the late claim: %+v %v connected=%v", e, err, s.Connected(ag.id))
	}
	// Work is named only on the connection the endpoint row names: the live one takes it.
	w := tenantRequest(s, admin, "POST", "/api/organizations/a/endpoints/"+ag.id+"/commands", `{"action":"container.stop","container":"c1"}`, true)
	if w.Code != 202 {
		t.Fatalf("the live connection could not take a command: %d %s", w.Code, w.Body.String())
	}
	if f := readEnvelope(t, ctx, second.conn); f.Type != protocol.TypeCommand {
		t.Fatalf("expected the command, got %s", f.Type)
	}
}

// A deployment is named on its connection before its frame is queued. The connection ends at
// a fixed point in that hand-off; either way nothing is left applying: stopped between the name
// and the queue, the frame is refused and the apply answers that it was not sent (the row
// failed); stopped between the queue and the end of the socket, the connection's end abandons
// the row it named (unknown).
func TestADeploymentHandedToAnEndingConnectionIsNotLeftApplying(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		step   string
		status int
		state  string
	}{
		{"named", 409, "failed"},
		{"queued", 202, "unknown"},
	} {
		t.Run(tc.step, func(t *testing.T) {
			t.Parallel()
			h := newPlanHost(t, inspecting, "web")
			api.SetPlanInspectorForTest(h.s, verifiedInspector)
			sock, ctx := h.online(t, inspecting)
			var planned store.Deployment
			if err := json.Unmarshal([]byte(h.do(t, "POST", h.deployments, h.planBody, 201)), &planned); err != nil {
				t.Fatal(err)
			}

			paused, release, written := make(chan struct{}), make(chan struct{}), make(chan struct{})
			api.SetHandOffStepForTest(h.s, func(_, step string) {
				if step == tc.step {
					close(paused)
					<-release
				}
			})
			api.SetBeforeOfflineWritesForTest(h.s, func(string) func() { return func() { close(written) } })
			answered := make(chan int, 1)
			go func() {
				w := tenantRequest(h.s, h.admin, "POST", h.deployments+"/"+planned.ID+"/apply", `{"confirm":"shop"}`, true)
				answered <- w.Code
			}()
			select {
			case <-paused:
			case <-ctx.Done():
				t.Fatal("the apply never reached the hand-off")
			}
			sock.conn.CloseNow()
			select {
			case <-written:
			case <-ctx.Done():
				t.Fatal("the connection's end never wrote")
			}
			close(release)
			if code := <-answered; code != tc.status {
				t.Fatalf("apply answered %d, want %d", code, tc.status)
			}
			var got store.Deployment
			if err := json.Unmarshal([]byte(h.do(t, "GET", h.deployments+"/"+planned.ID, "", 200)), &got); err != nil {
				t.Fatal(err)
			}
			if got.State != tc.state {
				t.Fatalf("deployment after the connection ended: %s (%s), want %s", got.State, got.Detail, tc.state)
			}
		})
	}
}

// A command named on a connection that ends before its frame is queued was certainly not sent,
// even though the connection's end already wrote it unknown: the answer and the row both say
// failed, for a command a result settles and for a direct command a deployment.result settles.
func TestACommandHandedToAnEndingConnectionIsFailedNotUnknown(t *testing.T) {
	t.Parallel()
	for _, kind := range []string{"command", "direct"} {
		t.Run(kind, func(t *testing.T) {
			t.Parallel()
			f := directFixture(t, directCaps)
			paused, release, written := make(chan struct{}), make(chan struct{}), make(chan struct{})
			api.SetHandOffStepForTest(f.s, func(_, step string) {
				if step == "named" {
					close(paused)
					<-release
				}
			})
			api.SetBeforeOfflineWritesForTest(f.s, func(string) func() { return func() { close(written) } })
			base := "/api/organizations/a/endpoints/" + f.ag.id
			answered := make(chan int, 1)
			go func() {
				path, body := base+"/commands", `{"action":"container.stop","container":"`+terminalSpec.Container+`"}`
				if kind == "direct" {
					path, body = recreatePath(f), recreateBody(directSpec("renamed-web"))
				}
				answered <- tenantRequest(f.s, f.admin, "POST", path, body, true).Code
			}()
			select {
			case <-paused:
			case <-f.ctx.Done():
				t.Fatal("the request never reached the hand-off")
			}
			f.ag.conn.CloseNow()
			select {
			case <-written:
			case <-f.ctx.Done():
				t.Fatal("the connection's end never wrote")
			}
			close(release)
			if code := <-answered; code != 409 {
				t.Fatalf("answered %d, want 409", code)
			}
			w := tenantRequest(f.s, f.admin, "GET", base+"/commands", "", false)
			var list []store.Command
			if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &list) != nil || len(list) != 1 {
				t.Fatalf("commands: %d %s", w.Code, w.Body.String())
			}
			if got := list[0]; got.Outcome != protocol.OutcomeFailed || got.Detail == store.AbandonedDetail {
				t.Fatalf("the unsent command reads %s (%s)", got.Outcome, got.Detail)
			}
		})
	}
}

// abandonFails refuses a connection's end its command abandon write while armed, once, and
// then closes failed.
type abandonFails struct {
	store.TenancyStore
	armed  atomic.Bool
	failed chan struct{}
}

func (a *abandonFails) AbandonCommands(ctx context.Context, endpointID, session string) (int64, error) {
	if a.armed.CompareAndSwap(true, false) {
		close(a.failed)
		return 0, errors.New("injected abandon failure")
	}
	return a.TenancyStore.AbandonCommands(ctx, endpointID, session)
}

type abandonFailsStore struct {
	store.Store
	t *abandonFails
}

func (s abandonFailsStore) Tenancy() store.TenancyStore { return s.t }

// A connection whose end could not write its abandon leaves its direct command in flight, and
// nothing else matches that session again. The agent's next connection claims the endpoint, and
// the claim abandons the command: it reads unknown, and the next direct command is accepted
// instead of refused as command_in_progress.
func TestTheNextClaimAbandonsWhatAFailedEndLeftInFlight(t *testing.T) {
	t.Parallel()
	var faults *abandonFails
	f := directFixtureWithStore(t, directCaps, func(st store.Store) store.Store {
		faults = &abandonFails{TenancyStore: st.Tenancy(), failed: make(chan struct{})}
		return abandonFailsStore{Store: st, t: faults}
	})
	w := tenantRequest(f.s, f.admin, "POST", recreatePath(f), recreateBody(directSpec("web")), true)
	if w.Code != 202 {
		t.Fatalf("recreate: %d %s", w.Code, w.Body.String())
	}
	var cmd store.Command
	if err := json.Unmarshal(w.Body.Bytes(), &cmd); err != nil {
		t.Fatal(err)
	}
	applyFrame(t, f)

	faults.armed.Store(true)
	f.ag.conn.CloseNow()
	select {
	case <-faults.failed:
	case <-f.ctx.Done():
		t.Fatal("the connection's end never tried its abandon")
	}
	read := func() store.Command {
		t.Helper()
		w := tenantRequest(f.s, f.admin, "GET", "/api/organizations/a/endpoints/"+f.ag.id+"/commands/"+cmd.ID, "", false)
		var got store.Command
		if w.Code != 200 || json.Unmarshal(w.Body.Bytes(), &got) != nil {
			t.Fatalf("read the command: %d %s", w.Code, w.Body.String())
		}
		return got
	}
	if read().Outcome != "" {
		t.Fatalf("the injected failure did not leave the command in flight: %+v", read())
	}

	sock, reason := connect(t, f.ctx, f.url, f.ag.enrolled, f.ag.enrolled.priv, protocol.Version)
	if sock == nil {
		t.Fatalf("reconnect refused: %s", reason)
	}
	f.ag.conn = sock.conn
	directHost(t, f, directCaps, uint64(time.Now().Unix())+3)
	if got := read(); got.Outcome != protocol.OutcomeUnknown || got.Detail != store.AbandonedDetail {
		t.Fatalf("after the reconnect the command reads %q (%s)", got.Outcome, got.Detail)
	}
	if w := tenantRequest(f.s, f.admin, "POST", recreatePath(f), recreateBody(directSpec("web")), true); w.Code != 202 {
		t.Fatalf("the next direct command: %d %s", w.Code, w.Body.String())
	}
	applyFrame(t, f)
}
