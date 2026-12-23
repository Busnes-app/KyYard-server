package api_test

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Busnes-app/ky-primitives/password"
	"github.com/Busnes-app/kyyard-server/internal/auth"
	"github.com/Busnes-app/kyyard-server/internal/config"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

func TestForcedPasswordReplacement(t *testing.T) {
	t.Parallel()
	srv, st, cfg := setupTestServer(t)
	ctx := context.Background()
	oldPassword, newPassword := "TemporaryPassword123!", "ReplacementPassword456!"
	hash, _ := password.Hash(oldPassword)
	user := &store.User{ID: "bootstrap", Username: "admin", PasswordHash: hash, Role: "admin", Status: "active", SSOProvider: "local", MustChangePassword: true}
	if err := st.Users().CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	manager := auth.NewSessionManager(st, cfg.Security)
	login := httptest.NewRecorder()
	_, token, err := manager.IssueSession(ctx, login, httptest.NewRequest("POST", "/api/auth/login", nil), user)
	if err != nil {
		t.Fatal(err)
	}
	call := func(method, path, body string, cookie, csrf bool) *httptest.ResponseRecorder {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		if cookie {
			for _, c := range login.Result().Cookies() {
				req.AddCookie(c)
				if csrf && c.Name == auth.CSRFCookieName {
					req.Header.Set(auth.HeaderCSRF, c.Value)
				}
			}
		} else {
			req.Header.Set("Authorization", "Bearer "+token)
		}
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	for _, cookies := range []bool{false, true} {
		for _, route := range []struct{ method, path string }{{"GET", "/api/backup/status"}, {"POST", "/api/settings/theme"}, {"POST", "/api/backup/export-capsule"}} {
			w := call(route.method, route.path, `{"theme":"oled"}`, cookies, true)
			if w.Code != 403 || !strings.Contains(w.Body.String(), "password_change_required") {
				t.Fatalf("restricted %s: %d %s", route.path, w.Code, w.Body)
			}
		}
		w := call("GET", "/api/settings", "", cookies, true)
		if strings.Contains(w.Body.String(), "extra_settings") || strings.Contains(w.Body.String(), "db_driver") || strings.Contains(w.Body.String(), `"version"`) {
			t.Fatal("restricted settings leaked", w.Body)
		}
	}
	if w := call("GET", "/api/auth/me", "", true, true); !strings.Contains(w.Body.String(), `"must_change_password":true`) {
		t.Fatal(w.Body)
	}
	body := func(old, new string) string {
		b, _ := json.Marshal(map[string]string{"current_password": old, "new_password": new})
		return string(b)
	}
	if w := call("POST", "/api/auth/change-password", body(oldPassword, newPassword), true, false); w.Code != 403 {
		t.Fatal("missing CSRF accepted", w.Code)
	}
	for _, bad := range []struct {
		old, new string
		status   int
	}{{oldPassword, "short", 400}, {oldPassword, oldPassword, 400}, {"incorrect", newPassword, 401}} {
		if w := call("POST", "/api/auth/change-password", body(bad.old, bad.new), true, true); w.Code != bad.status {
			t.Fatal(w.Code, w.Body)
		}
	}
	initial := filepath.Join(cfg.Database.DataDir, config.InitialAdminPasswordFile)
	if err := os.WriteFile(initial, []byte(oldPassword+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if w := call("POST", "/api/auth/change-password", body(oldPassword, newPassword), true, true); w.Code != 200 {
		t.Fatal(w.Code, w.Body)
	}
	if _, err := os.Stat(initial); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("bootstrap password file outlived its replacement: %v", err)
	}
	if w := call("GET", "/api/auth/me", "", false, true); strings.Contains(w.Body.String(), `"authenticated":true`) {
		t.Fatal("old session survived")
	}
	updated, err := st.Users().GetUserByID(ctx, user.ID)
	if err != nil {
		t.Fatal(err)
	}
	if updated.MustChangePassword {
		t.Fatal("flag still set")
	}
	if ok, _ := password.Verify(newPassword, updated.PasswordHash); !ok {
		t.Fatal("new password does not verify")
	}
	if _, _, err := manager.IssueSession(ctx, httptest.NewRecorder(), httptest.NewRequest("POST", "/api/auth/login", nil), user); err == nil {
		t.Fatal("stale password login issued a session")
	}
	for _, tc := range []struct {
		pass   string
		status int
	}{{oldPassword, 401}, {newPassword, 200}} {
		b, _ := json.Marshal(map[string]string{"username": "admin", "password": tc.pass})
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest("POST", "/api/auth/login", strings.NewReader(string(b))))
		if w.Code != tc.status {
			t.Fatal("login after replacement", w.Code, w.Body)
		}
	}
	audits, _, err := st.Audit().ListAuditRecords(ctx, 0, 100)
	if err != nil {
		t.Fatal(err)
	}
	found := false
	for _, a := range audits {
		if a.Action == "auth.password_changed" {
			found = true
		}
		if strings.Contains(a.Details, newPassword) || strings.Contains(a.Details, oldPassword) {
			t.Fatal("audit leaked password")
		}
	}
	if !found {
		t.Fatal("missing audit")
	}
}

func TestPasswordReplacementRequiresSessionAndPost(t *testing.T) {
	t.Parallel()
	srv, _, _ := setupTestServer(t)
	for _, tc := range []struct {
		method string
		want   int
	}{{http.MethodPost, 401}, {http.MethodGet, 405}} {
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, httptest.NewRequest(tc.method, "/api/auth/change-password", nil))
		if w.Code != tc.want {
			t.Fatal(w.Code)
		}
	}
}

// Simulate replacement committing after session lookup but before user lookup.
type resetDuringReadUsers struct {
	store.UserStore
	reset func()
}

func (u *resetDuringReadUsers) GetUserByID(ctx context.Context, id string) (*store.User, error) {
	if u.reset != nil {
		f := u.reset
		u.reset = nil
		f()
	}
	return u.UserStore.GetUserByID(ctx, id)
}

type resetDuringReadStore struct {
	store.Store
	users store.UserStore
}

func (s *resetDuringReadStore) Users() store.UserStore { return s.users }

func TestRestrictedSessionCannotInheritClearedFlag(t *testing.T) {
	t.Parallel()
	_, st, cfg := setupTestServer(t)
	ctx := context.Background()
	u := &store.User{ID: "race", Username: "race", PasswordHash: "old", Status: "active", Role: "admin", SSOProvider: "local", MustChangePassword: true}
	if err := st.Users().CreateUser(ctx, u); err != nil {
		t.Fatal(err)
	}
	manager := auth.NewSessionManager(st, cfg.Security)
	_, token, err := manager.IssueSession(ctx, httptest.NewRecorder(), httptest.NewRequest("POST", "/api/auth/login", nil), u)
	if err != nil {
		t.Fatal(err)
	}
	users := &resetDuringReadUsers{UserStore: st.Users(), reset: func() {
		if err := st.Users().CompletePasswordChange(ctx, u.ID, "old", "new", "127.0.0.1"); err != nil {
			t.Fatal(err)
		}
	}}
	manager = auth.NewSessionManager(&resetDuringReadStore{Store: st, users: users}, cfg.Security)
	req := httptest.NewRequest("GET", "/api/backup/status", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	if _, _, err := manager.AuthenticateRequest(req); err == nil {
		t.Fatal("revoked restricted session inherited full access")
	}
}

func TestReplacementRefusesUnflaggedAndFederatedAccounts(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name, provider string
		flag           bool
	}{{"unflagged", "local", false}, {"federated", "kysignon", true}} {
		t.Run(tc.name, func(t *testing.T) {
			srv, st, cfg := setupTestServer(t)
			ctx := context.Background()
			u := &store.User{ID: "user", Username: "user", Status: "active", Role: "admin", SSOProvider: tc.provider, MustChangePassword: tc.flag}
			if err := st.Users().CreateUser(ctx, u); err != nil {
				t.Fatal(err)
			}
			manager := auth.NewSessionManager(st, cfg.Security)
			_, token, err := manager.IssueSession(ctx, httptest.NewRecorder(), httptest.NewRequest("POST", "/api/auth/login", nil), u)
			if err != nil {
				t.Fatal(err)
			}
			req := httptest.NewRequest("POST", "/api/auth/change-password", strings.NewReader(`{"current_password":"x","new_password":"NewPassword123!"}`))
			req.Header.Set("Authorization", "Bearer "+token)
			w := httptest.NewRecorder()
			srv.ServeHTTP(w, req)
			if w.Code != 409 {
				t.Fatal(w.Code, w.Body)
			}
		})
	}
}

// A session that must change its password still reaches the three routes it needs:
// AuthenticateRequest lets it through on GET /api/auth/me, POST /api/auth/logout and
// POST /api/auth/change-password, so none of them answers 403 or 503 for it.
func TestPasswordChangeRequiredSessionReachesMeSignOutAndChange(t *testing.T) {
	t.Parallel()
	srv, st, cfg := setupTestServer(t)
	ctx := context.Background()
	user := &store.User{ID: "usr_must-change", Username: "must-change", PasswordHash: cachedPasswordHash(t, raceOldPassword), Role: "admin", Status: "active", SSOProvider: "local", MustChangePassword: true}
	if err := st.Users().CreateUser(ctx, user); err != nil {
		t.Fatal(err)
	}
	manager := auth.NewSessionManager(st, cfg.Security)
	session := func() *http.Cookie {
		w := httptest.NewRecorder()
		if _, _, err := manager.IssueSession(ctx, w, httptest.NewRequest("POST", "/api/auth/login", nil), user); err != nil {
			t.Fatal(err)
		}
		return setCookie(w, auth.SessionCookieName)
	}
	changing, leaving := session(), session()

	w := send(t, srv, "GET", "/api/auth/me", "", "", changing)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"authenticated":true`) || !strings.Contains(w.Body.String(), `"must_change_password":true`) {
		t.Fatalf("/me: %d %s", w.Code, w.Body.String())
	}
	csrf := &http.Cookie{Name: auth.CSRFCookieName, Value: "must-change-csrf"}
	if w := send(t, srv, "POST", "/api/auth/logout", "", csrf.Value, leaving, csrf); w.Code != http.StatusOK {
		t.Fatalf("logout: %d %s", w.Code, w.Body.String())
	}
	if liveSession(t, srv, leaving) || !liveSession(t, srv, changing) {
		t.Fatal("logout ended the wrong session")
	}
	body, _ := json.Marshal(map[string]string{"current_password": raceOldPassword, "new_password": raceNewPassword})
	req := httptest.NewRequest("POST", "/api/auth/change-password", strings.NewReader(string(body)))
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(auth.HeaderCSRF, csrf.Value)
	req.AddCookie(changing)
	req.AddCookie(csrf)
	w = httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	if w.Code != http.StatusOK {
		t.Fatalf("change password: %d %s", w.Code, w.Body.String())
	}
	if liveSession(t, srv, changing) {
		t.Fatal("the session outlived the password change")
	}
}
