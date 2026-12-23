package api_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/api"
	"github.com/Busnes-app/kyyard-server/internal/permissions"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

// tokenStoreDown fails agent- and service-token lookups and access rechecks once armed, as a
// store that cannot answer would.
type tokenStoreDown struct {
	store.Store
	armed *atomic.Bool
}

func (s tokenStoreDown) Tenancy() store.TenancyStore {
	return tokenTenancyDown{TenancyStore: s.Store.Tenancy(), armed: s.armed}
}

type tokenTenancyDown struct {
	store.TenancyStore
	armed *atomic.Bool
}

var errTokenStoreDown = errors.New("database dial failed: private connection details")

func (s tokenTenancyDown) AuthenticateAgentToken(ctx context.Context, token, ip string, now time.Time) (*store.ServiceToken, error) {
	if s.armed.Load() {
		return nil, errTokenStoreDown
	}
	return s.TenancyStore.AuthenticateAgentToken(ctx, token, ip, now)
}

func (s tokenTenancyDown) LookupServiceToken(ctx context.Context, token string) (*store.ServiceToken, error) {
	if s.armed.Load() {
		return nil, errTokenStoreDown
	}
	return s.TenancyStore.LookupServiceToken(ctx, token)
}

func (s tokenTenancyDown) StillAllowed(ctx context.Context, a store.TenantAccess, action permissions.Action, endpoint string) error {
	if s.armed.Load() {
		return errTokenStoreDown
	}
	return s.TenancyStore.StillAllowed(ctx, a, action, endpoint)
}

// An agent token the store cannot check is not an invalid token: /mcp answers 503 with
// Retry-After, charges nothing against the address and writes no mcp.auth_failed row. A token
// that really is invalid keeps its 401 and its audit row.
func TestMCPStoreFailureIsUnavailableNotRefused(t *testing.T) {
	t.Parallel()
	armed := new(atomic.Bool)
	f := newTerminalFixtureWithStore(t, func(st store.Store) store.Store { return tokenStoreDown{Store: st, armed: armed} })
	good := agentToken(t, f.st, "usr_execadmin", store.ScopeMCPRead)
	armed.Store(true)
	for i := range 12 { // more than the ten failures that would shut the address out
		w := rawMCP(f.s, "POST", map[string]string{"Authorization": "Bearer " + good.Token}, nil)
		if w.Code != http.StatusServiceUnavailable || w.Header().Get("Retry-After") == "" || strings.Contains(w.Body.String(), "private connection details") {
			t.Fatalf("attempt %d with the store down: %d %q (Retry-After %q)", i+1, w.Code, w.Body.String(), w.Header().Get("Retry-After"))
		}
	}
	if rows := auditByActor(t, f.st, "anonymous", "mcp.auth_failed"); len(rows) != 0 {
		t.Fatalf("%d mcp.auth_failed rows for a store failure", len(rows))
	}
	armed.Store(false)
	if w := rawMCP(f.s, "POST", map[string]string{"Authorization": "Bearer " + good.Token}, nil); w.Code != http.StatusOK {
		t.Fatalf("the token after the outage: %d %s", w.Code, w.Body.String())
	}
	wrong := good.Token[:len(good.Token)-4] + "0000"
	if w := rawMCP(f.s, "POST", map[string]string{"Authorization": "Bearer " + wrong}, nil); w.Code != http.StatusUnauthorized {
		t.Fatalf("an invalid token: %d", w.Code)
	}
	if rows := auditByActor(t, f.st, "anonymous", "mcp.auth_failed"); len(rows) != 1 {
		t.Fatalf("%d mcp.auth_failed rows for one invalid token", len(rows))
	}
}

// A live log stream's periodic re-check ends the stream on any failure, but tells the reader
// their access was withdrawn only for a definite refusal; a store that cannot answer gets the
// temporarily-unavailable notice instead.
func TestLogRecheckSaysWithdrawnOnlyForADefiniteRefusal(t *testing.T) {
	t.Parallel()
	armed := new(atomic.Bool)
	f := newTerminalFixtureWithStore(t, func(st store.Store) store.Store { return tokenStoreDown{Store: st, armed: armed} })
	token, a := serviceAccess(t, f)
	req := httptest.NewRequest("GET", "/api/organizations/a/endpoints/"+f.ag.id+"/containers/web/logs", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if notice := api.LogRecheckNoticeForTest(f.s, req, a, f.ag.id); notice != "" {
		t.Fatalf("a live token: %q", notice)
	}
	armed.Store(true)
	if notice := api.LogRecheckNoticeForTest(f.s, req, a, f.ag.id); !strings.Contains(notice, "temporarily unavailable") || strings.Contains(notice, "withdrawn") {
		t.Fatalf("store down: %q", notice)
	}
	armed.Store(false)
	if err := f.st.Tenancy().RevokeServiceToken(f.ctx, store.TenantAccess{ActorID: "usr_execadmin", OrganizationID: "a"}, a.ServiceTokenID); err != nil {
		t.Fatal(err)
	}
	if notice := api.LogRecheckNoticeForTest(f.s, req, a, f.ag.id); !strings.Contains(notice, "withdrawn") {
		t.Fatalf("revoked token: %q", notice)
	}
}

// /api/auth/me is never cached: the answer belongs to one session and may set a CSRF cookie.
func TestMeIsNeverCached(t *testing.T) {
	t.Parallel()
	srv, st, _ := setupTestServer(t)
	session := loginAs(t, srv, st, "me-no-store", "admin")
	for name, cookies := range map[string][]*http.Cookie{"signed out": nil, "signed in": {session}} {
		if w := send(t, srv, "GET", "/api/auth/me", "", "", cookies...); w.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: Cache-Control %q", name, w.Header().Get("Cache-Control"))
		}
	}
}
