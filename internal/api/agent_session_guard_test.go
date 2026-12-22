package api_test

import (
	"context"
	"encoding/json"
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
