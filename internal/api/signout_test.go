package api_test

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/api"
	"github.com/Busnes-app/kyyard-server/internal/auth"
	"github.com/Busnes-app/kyyard-server/internal/config"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

// send makes one request with exactly the credentials given: cookies, an optional Bearer token
// and an optional CSRF header. Nothing is added behind the caller's back.
func send(t *testing.T, srv *api.Server, method, path, bearer, csrfHeader string, cookies ...*http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(method, path, nil)
	for _, c := range cookies {
		req.AddCookie(c)
	}
	if bearer != "" {
		req.Header.Set("Authorization", "Bearer "+bearer)
	}
	if csrfHeader != "" {
		req.Header.Set(auth.HeaderCSRF, csrfHeader)
	}
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	return w
}

func setCookie(w *httptest.ResponseRecorder, name string) *http.Cookie {
	for _, c := range w.Result().Cookies() {
		if c.Name == name {
			return c
		}
	}
	return nil
}

func liveSession(t *testing.T, srv *api.Server, session *http.Cookie) bool {
	t.Helper()
	w := send(t, srv, "GET", "/api/auth/me", "", "", session)
	if w.Code != http.StatusOK {
		t.Fatalf("/me: %d %s", w.Code, w.Body.String())
	}
	return strings.Contains(w.Body.String(), `"authenticated":true`)
}

// A browser that lost its CSRF cookie but still has its session is not stuck: sign-out is refused
// (it is never exempt from the CSRF check), /api/auth/me issues the CSRF cookie again, and the
// retried sign-out succeeds. /me never issues one to a request that already has it, to a Bearer
// session, or to a session that has ended.
func TestLostCSRFCookieIsRestoredForSignOut(t *testing.T) {
	t.Parallel()
	srv, st, _ := setupTestServer(t)
	session := loginAs(t, srv, st, "lost-csrf", "admin")

	if w := send(t, srv, "POST", "/api/auth/logout", "", "", session); w.Code != http.StatusForbidden {
		t.Fatalf("sign-out without a CSRF cookie: %d %s, want 403", w.Code, w.Body.String())
	}
	if !liveSession(t, srv, session) {
		t.Fatal("a refused sign-out ended the session")
	}

	held := &http.Cookie{Name: auth.CSRFCookieName, Value: "held-token"}
	if w := send(t, srv, "GET", "/api/auth/me", "", "", session, held); setCookie(w, auth.CSRFCookieName) != nil {
		t.Fatal("/me replaced a CSRF cookie the browser still has")
	}
	if w := send(t, srv, "GET", "/api/auth/me", session.Value, ""); setCookie(w, auth.CSRFCookieName) != nil {
		t.Fatal("/me issued a CSRF cookie to a Bearer session")
	}

	me := send(t, srv, "GET", "/api/auth/me", "", "", session)
	csrf := setCookie(me, auth.CSRFCookieName)
	if me.Code != http.StatusOK || !strings.Contains(me.Body.String(), `"authenticated":true`) || csrf == nil || csrf.Value == "" || csrf.HttpOnly {
		t.Fatalf("/me without a CSRF cookie: %d %s, CSRF cookie %v", me.Code, me.Body.String(), csrf)
	}
	if !csrf.Expires.After(time.Now().Add(time.Hour)) {
		t.Fatalf("restored CSRF cookie expires %v, want the session's expiry", csrf.Expires)
	}

	if w := send(t, srv, "POST", "/api/auth/logout", "", csrf.Value, session, csrf); w.Code != http.StatusOK {
		t.Fatalf("retried sign-out: %d %s", w.Code, w.Body.String())
	}
	if liveSession(t, srv, session) {
		t.Fatal("the session outlived the retried sign-out")
	}
	if w := send(t, srv, "GET", "/api/auth/me", "", "", session); setCookie(w, auth.CSRFCookieName) != nil {
		t.Fatal("/me issued a CSRF cookie for an ended session")
	}
}

// A request may carry a Bearer token and a session cookie of two different sessions. Sign-out ends
// both, in one statement, before it clears anything; if that delete fails, both stay live, the
// cookies stay and the answer is 503.
func TestSignOutEndsEverySessionItPresents(t *testing.T) {
	t.Parallel()
	for _, fail := range []bool{false, true} {
		t.Run(map[bool]string{false: "delete succeeds", true: "delete fails"}[fail], func(t *testing.T) {
			srv, st, cfg := setupTestServer(t)
			bearerSession := loginAs(t, srv, st, "mixed-bearer", "admin")
			cookieSession := loginAs(t, srv, st, "mixed-cookie", "admin")
			wrapped := &lookupFailingStore{Store: st, del: true, err: errors.New("database dial failed")}
			srv = api.NewServer(cfg, wrapped)
			wrapped.armed.Store(fail)

			csrf := &http.Cookie{Name: auth.CSRFCookieName, Value: "mixed-csrf"}
			w := send(t, srv, "POST", "/api/auth/logout", bearerSession.Value, csrf.Value, cookieSession, csrf)
			wrapped.armed.Store(false)
			if fail {
				if w.Code != http.StatusServiceUnavailable || len(w.Result().Cookies()) != 0 {
					t.Fatalf("failed sign-out: %d %s, cookies %v", w.Code, w.Body.String(), w.Result().Cookies())
				}
			} else if w.Code != http.StatusOK || setCookie(w, auth.SessionCookieName) == nil {
				t.Fatalf("sign-out: %d %s", w.Code, w.Body.String())
			}
			for name, s := range map[string]*http.Cookie{"bearer": bearerSession, "cookie": cookieSession} {
				if live := liveSession(t, srv, s); live != fail {
					t.Errorf("%s session live=%v after the sign-out, want %v", name, live, fail)
				}
			}
		})
	}
}

// passwordRaceStore runs hook once, when the next password change or session creation reaches
// the store, to put a competing step exactly between the handler's checks and its write.
type passwordRaceStore struct {
	store.Store
	hook     atomic.Pointer[func()]
	failNext atomic.Bool // the next password change fails as a failed commit would
}

func (s *passwordRaceStore) runHook() {
	if h := s.hook.Swap(nil); h != nil {
		(*h)()
	}
}

func (s *passwordRaceStore) Users() store.UserStore {
	return passwordRaceUsers{UserStore: s.Store.Users(), owner: s}
}

func (s *passwordRaceStore) Sessions() store.SessionStore {
	return passwordRaceSessions{SessionStore: s.Store.Sessions(), owner: s}
}

type passwordRaceUsers struct {
	store.UserStore
	owner *passwordRaceStore
}

func (u passwordRaceUsers) CompletePasswordChange(ctx context.Context, userID, oldHash, newHash, ip string) error {
	u.owner.runHook()
	if u.owner.failNext.Swap(false) {
		return errors.New("commit failed")
	}
	return u.UserStore.CompletePasswordChange(ctx, userID, oldHash, newHash, ip)
}

// ChangePassword is the voluntary change (/api/account/password).
func (u passwordRaceUsers) ChangePassword(ctx context.Context, userID, oldHash, newHash, ip string) error {
	u.owner.runHook()
	if u.owner.failNext.Swap(false) {
		return errors.New("commit failed")
	}
	return u.UserStore.ChangePassword(ctx, userID, oldHash, newHash, ip)
}

type passwordRaceSessions struct {
	store.SessionStore
	owner *passwordRaceStore
}

func (s passwordRaceSessions) CreateSession(ctx context.Context, sess *store.Session, expectedPasswordHash string) error {
	s.owner.runHook()
	return s.SessionStore.CreateSession(ctx, sess, expectedPasswordHash)
}

const (
	raceOldPassword = "SuperSecretPass123!" // loginAs's password
	raceNewPassword = "ReplacementPassword456!"
)

func changePassword(t *testing.T, srv *api.Server, session *http.Cookie) *httptest.ResponseRecorder {
	t.Helper()
	body, _ := json.Marshal(map[string]string{"password": raceOldPassword, "new_password": raceNewPassword})
	req := httptest.NewRequest("POST", "/api/account/password", bytes.NewReader(body))
	req.Header.Set("Content-Type", "application/json")
	req.AddCookie(session)
	req.AddCookie(&http.Cookie{Name: auth.CSRFCookieName, Value: "race-csrf"})
	req.Header.Set(auth.HeaderCSRF, "race-csrf")
	w := httptest.NewRecorder()
	srv.ServeHTTP(w, req)
	return w
}

// A session created while a password change is in flight never outlives it: one created just
// before the change commits is ended by it, and a sign-in that checked the old password but
// reaches the store after the change gets no session at all.
func TestSessionCreatedDuringAPasswordChangeDoesNotSurvive(t *testing.T) {
	t.Parallel()
	t.Run("created before the commit", func(t *testing.T) {
		t.Parallel()
		srv, st, cfg := setupTestServer(t)
		session := loginAs(t, srv, st, "race-before", "admin")
		wrapped := &passwordRaceStore{Store: st}
		srv = api.NewServer(cfg, wrapped)
		user, err := st.Users().GetUserByID(context.Background(), "usr_race-before")
		if err != nil {
			t.Fatal(err)
		}
		late := &store.Session{TokenHash: "race-late-session", UserID: user.ID, CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(time.Hour)}
		hook := func() {
			if err := st.Sessions().CreateSession(context.Background(), late, user.PasswordHash); err != nil {
				t.Errorf("session before the change: %v", err)
			}
		}
		wrapped.hook.Store(&hook)
		if w := changePassword(t, srv, session); w.Code != http.StatusOK {
			t.Fatalf("change password: %d %s", w.Code, w.Body.String())
		}
		if _, err := st.Sessions().GetSession(context.Background(), late.TokenHash); !errors.Is(err, store.ErrNotFound) {
			t.Fatalf("a session created during the change survived it: %v", err)
		}
		if liveSession(t, srv, session) {
			t.Fatal("the changing session survived")
		}
	})
	t.Run("sign-in finishing after the commit", func(t *testing.T) {
		t.Parallel()
		_, st, _ := setupTestServer(t)
		loginAs(t, nil, st, "race-after", "admin")
		user, err := st.Users().GetUserByID(context.Background(), "usr_race-after")
		if err != nil {
			t.Fatal(err)
		}
		wrapped := &passwordRaceStore{Store: st}
		hook := func() {
			if err := st.Users().ChangePassword(context.Background(), user.ID, user.PasswordHash, "replaced-hash", ""); err != nil {
				t.Errorf("password change during sign-in: %v", err)
			}
		}
		wrapped.hook.Store(&hook)
		// The login handler's last step, with the user it read and verified before the change.
		w := httptest.NewRecorder()
		_, _, err = auth.NewSessionManager(wrapped, config.SecurityConfig{}).IssueSession(context.Background(), w, httptest.NewRequest("POST", "/api/auth/login", nil), user)
		if err == nil || setCookie(w, auth.SessionCookieName) != nil {
			t.Fatalf("a sign-in checked against the old password got a session: %v", err)
		}
	})
}

// A password change that fails to commit changed nothing: the person is still signed in, every
// session stays live and no cookie is cleared.
func TestFailedPasswordChangeKeepsCookiesAndSessions(t *testing.T) {
	t.Parallel()
	srv, st, cfg := setupTestServer(t)
	session := loginAs(t, srv, st, "change-fails", "admin")
	user, err := st.Users().GetUserByID(context.Background(), "usr_change-fails")
	if err != nil {
		t.Fatal(err)
	}
	other := &store.Session{TokenHash: "change-fails-other", UserID: user.ID, CreatedAt: time.Now().UTC(), ExpiresAt: time.Now().UTC().Add(time.Hour)}
	if err := st.Sessions().CreateSession(context.Background(), other, user.PasswordHash); err != nil {
		t.Fatal(err)
	}
	wrapped := &passwordRaceStore{Store: st}
	wrapped.failNext.Store(true)
	srv = api.NewServer(cfg, wrapped)
	w := changePassword(t, srv, session)
	if w.Code < 500 {
		t.Fatalf("failed change: %d %s, want a server error", w.Code, w.Body.String())
	}
	if cookies := w.Result().Cookies(); len(cookies) != 0 {
		t.Fatalf("a failed change cleared cookies: %v", cookies)
	}
	if !liveSession(t, srv, session) {
		t.Fatal("a failed change ended the session")
	}
	if _, err := st.Sessions().GetSession(context.Background(), other.TokenHash); err != nil {
		t.Fatalf("a failed change ended another session: %v", err)
	}
}
