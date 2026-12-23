package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Busnes-app/kyyard-server/internal/api"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

// lookupFailingStore answers session, user or service-token lookups (or only session deletes)
// with err once armed.
type lookupFailingStore struct {
	store.Store
	armed atomic.Bool
	user  bool // fail the user read instead of the session read
	del   bool // fail only session deletes
	token bool // fail only service-token authentication
	err   error
}

func (s *lookupFailingStore) Sessions() store.SessionStore {
	return lookupFailingSessions{SessionStore: s.Store.Sessions(), owner: s}
}

func (s *lookupFailingStore) Users() store.UserStore {
	return lookupFailingUsers{UserStore: s.Store.Users(), owner: s}
}

func (s *lookupFailingStore) Tenancy() store.TenancyStore {
	return lookupFailingTenancy{TenancyStore: s.Store.Tenancy(), owner: s}
}

// session reports whether the session/user lookups fail.
func (s *lookupFailingStore) session() bool { return s.armed.Load() && !s.del && !s.token }

type lookupFailingSessions struct {
	store.SessionStore
	owner *lookupFailingStore
}

func (s lookupFailingSessions) GetSession(ctx context.Context, tokenHash string) (*store.Session, error) {
	if s.owner.session() && !s.owner.user {
		return nil, s.owner.err
	}
	return s.SessionStore.GetSession(ctx, tokenHash)
}

func (s lookupFailingSessions) DeleteSession(ctx context.Context, tokenHash string) error {
	if s.owner.armed.Load() && s.owner.del {
		return s.owner.err
	}
	return s.SessionStore.DeleteSession(ctx, tokenHash)
}

func (s lookupFailingSessions) DeleteSessions(ctx context.Context, tokenHashes ...string) error {
	if s.owner.armed.Load() && s.owner.del {
		return s.owner.err
	}
	return s.SessionStore.DeleteSessions(ctx, tokenHashes...)
}

type lookupFailingUsers struct {
	store.UserStore
	owner *lookupFailingStore
}

func (s lookupFailingUsers) GetUserByID(ctx context.Context, id string) (*store.User, error) {
	if s.owner.session() && s.owner.user {
		return nil, s.owner.err
	}
	return s.UserStore.GetUserByID(ctx, id)
}

type lookupFailingTenancy struct {
	store.TenancyStore
	owner *lookupFailingStore
}

func (s lookupFailingTenancy) AuthenticateServiceToken(ctx context.Context, token, ip string) (*store.ServiceToken, error) {
	if s.owner.armed.Load() && s.owner.token {
		return nil, s.owner.err
	}
	return s.TenancyStore.AuthenticateServiceToken(ctx, token, ip)
}

func wantUnavailable(t *testing.T, label string, w *httptest.ResponseRecorder) {
	t.Helper()
	var got map[string]string
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got["code"] != "unavailable" || w.Header().Get("Retry-After") == "" {
		t.Errorf("%s: unavailable reply %q (Retry-After %q)", label, w.Body.String(), w.Header().Get("Retry-After"))
	}
	if strings.Contains(w.Body.String(), "private connection details") {
		t.Errorf("%s: reply exposes the store error: %s", label, w.Body.String())
	}
}

// A session lookup the store cannot answer is never read as signed out: every authenticated
// route answers 503 without running its handler, and /api/auth/me does not say
// authenticated:false. A missing or expired session still reads as signed out.
func TestFailedSessionLookupIsUnavailableNotSignedOut(t *testing.T) {
	t.Parallel()
	outage := errors.New("database dial failed: private connection details")
	routes := []struct{ method, path string }{
		{"GET", "/api/auth/me"},
		{"GET", "/api/settings"},
		{"GET", "/api/organizations"},       // handleMyOrganizations
		{"GET", "/api/organizations/org-a"}, // tenantRoute
		{"GET", "/api/backup/status"},       // requirePlatform
		{"POST", "/api/suite/operations"},   // requirePlatform, then the handler's own check
		{"GET", "/api/account/sso"},
		{"POST", "/api/account/password"},
		{"POST", "/api/auth/change-password"},
	}
	for _, tc := range []struct {
		name string
		user bool
		err  error
		want int // for the authenticated routes; /me and settings are 200 when signed out
	}{
		{"session read fails", false, outage, http.StatusServiceUnavailable},
		{"user read fails", true, outage, http.StatusServiceUnavailable},
		{"session missing", false, store.ErrNotFound, http.StatusUnauthorized},
		{"session expired", false, store.ErrSessionExpired, http.StatusUnauthorized},
	} {
		t.Run(tc.name, func(t *testing.T) {
			srv, st, cfg := setupTestServer(t)
			session := loginAs(t, srv, st, "lookup-admin", "admin")
			wrapped := &lookupFailingStore{Store: st, user: tc.user, err: tc.err}
			srv = api.NewServer(cfg, wrapped)
			wrapped.armed.Store(true)
			for _, r := range routes {
				w := adminDo(t, srv, session, r.method, r.path, map[string]any{"current_password": "x", "new_password": "y"})
				want := tc.want
				if want == http.StatusUnauthorized && (r.path == "/api/auth/me" || r.path == "/api/settings") {
					want = http.StatusOK
				}
				if w.Code != want {
					t.Errorf("%s %s: %d %s, want %d", r.method, r.path, w.Code, w.Body.String(), want)
					continue
				}
				if want == http.StatusServiceUnavailable {
					wantUnavailable(t, r.method+" "+r.path, w)
				}
				if r.path == "/api/auth/me" && want == http.StatusOK && !strings.Contains(w.Body.String(), `"authenticated":false`) {
					t.Errorf("signed-out /me: %s", w.Body.String())
				}
			}
			wrapped.armed.Store(false)
			if w := do(t, srv, "GET", "/api/backup/status", session); tc.err == outage && w.Code != http.StatusOK {
				t.Errorf("session lost after the outage: %d %s", w.Code, w.Body.String())
			}
		})
	}
}

// A service token the store could not check may well be valid: 503, not 401. An unknown or
// revoked one (ErrForbidden) is still 401.
func TestFailedServiceTokenLookupIsUnavailable(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		err  error
		want int
	}{{errors.New("database dial failed: private connection details"), http.StatusServiceUnavailable}, {store.ErrForbidden, http.StatusUnauthorized}} {
		_, st, cfg := setupTestServer(t)
		wrapped := &lookupFailingStore{Store: st, token: true, err: tc.err}
		srv := api.NewServer(cfg, wrapped)
		wrapped.armed.Store(true)
		req := httptest.NewRequest("GET", "/api/organizations/org-a", nil)
		req.Header.Set("Authorization", "Bearer kyy_pulse_0123456789abcdef")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		if w.Code != tc.want {
			t.Errorf("%v: %d %s, want %d", tc.err, w.Code, w.Body.String(), tc.want)
		}
		if tc.want == http.StatusServiceUnavailable {
			wantUnavailable(t, "service token", w)
		}
	}
}

// Sign-out whose session delete fails is not a sign-out: the token would keep working wherever it
// was copied. It answers 503 and leaves the cookies, and a retry after the outage ends the session.
func TestFailedSignOutKeepsTheSessionAndItsCookies(t *testing.T) {
	t.Parallel()
	srv, st, cfg := setupTestServer(t)
	session := loginAs(t, srv, st, "logout-admin", "admin")
	wrapped := &lookupFailingStore{Store: st, del: true, err: errors.New("database dial failed: private connection details")}
	srv = api.NewServer(cfg, wrapped)
	wrapped.armed.Store(true)
	w := adminDo(t, srv, session, "POST", "/api/auth/logout", nil)
	if w.Code != http.StatusServiceUnavailable {
		t.Fatalf("logout with a failing delete: %d %s, want 503", w.Code, w.Body.String())
	}
	wantUnavailable(t, "logout", w)
	if cookies := w.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("a failed sign-out touched the cookies: %v", cookies)
	}
	wrapped.armed.Store(false)
	if w := do(t, srv, "GET", "/api/auth/me", session); !strings.Contains(w.Body.String(), `"authenticated":true`) {
		t.Fatalf("the session should still be live after a failed sign-out: %s", w.Body.String())
	}
	if w := adminDo(t, srv, session, "POST", "/api/auth/logout", nil); w.Code != http.StatusOK || len(w.Result().Cookies()) == 0 {
		t.Fatalf("retried sign-out: %d %v", w.Code, w.Result().Cookies())
	}
	if w := do(t, srv, "GET", "/api/auth/me", session); !strings.Contains(w.Body.String(), `"authenticated":false`) {
		t.Fatalf("the session outlived a successful sign-out: %s", w.Body.String())
	}
}

// A disabled or deleted account is a definite answer, not an outage: the usual signed-out reply.
func TestDisabledOrDeletedUserIsSignedOut(t *testing.T) {
	t.Parallel()
	for _, gone := range []string{"disabled", "deleted"} {
		t.Run(gone, func(t *testing.T) {
			srv, st, _ := setupTestServer(t)
			session := loginAs(t, srv, st, "gone-"+gone, "admin")
			ctx := context.Background()
			u, err := st.Users().GetUserByUsername(ctx, "gone-"+gone)
			if err != nil {
				t.Fatal(err)
			}
			if gone == "deleted" {
				err = st.Users().DeleteUser(ctx, u.ID)
			} else {
				u.Status = "disabled"
				err = st.Users().UpdateUser(ctx, u)
			}
			if err != nil {
				t.Fatal(err)
			}
			if w := do(t, srv, "GET", "/api/backup/status", session); w.Code != http.StatusUnauthorized {
				t.Errorf("admin route: %d %s, want 401", w.Code, w.Body.String())
			}
			if w := do(t, srv, "GET", "/api/auth/me", session); w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"authenticated":false`) {
				t.Errorf("/me: %d %s", w.Code, w.Body.String())
			}
		})
	}
}
