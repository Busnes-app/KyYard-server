package api_test

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Busnes-app/ky-primitives/applysetup"
	"github.com/Busnes-app/kyyard-server/internal/api"
	"github.com/Busnes-app/kyyard-server/internal/auth"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

// installerCheckStore answers the installer assignment check with a fixed result.
type installerCheckStore struct {
	store.Store
	allowed bool
	err     error
}

func (s installerCheckStore) InstallerUserAllowed(context.Context, *store.User) (bool, error) {
	return s.allowed, s.err
}

// An installer-managed identity no longer assigned to this installation reads as signed out, as
// before: authenticated:false on /me (the web app then shows sign-in) and 401 elsewhere. A check
// the store cannot answer (or an ownership record it cannot read, which the store reports as an
// error: TestInstallerUserAllowedAnswers) fails closed with 503 instead, so a working account is
// never told it is signed out.
func TestInstallerAssignmentRefusalIsSignedOutButAFailedCheckIsUnavailable(t *testing.T) {
	t.Parallel()
	srv, st, cfg := setupTestServer(t)
	ctx := context.Background()
	bundle := applysetup.Common{Schema: applysetup.Schema, Service: "kyyard", SetupID: "12345678-1234-1234-1234-123456789abc", SSO: &applysetup.SSO{IssuerURL: "https://identity.example", ClientID: "yard", ClientSecretFile: "/data/installer/client.secret", DirectorySecretFile: "/data/installer/directory.secret", RedirectURI: "https://yard.example/api/sso/kyidentity/callback"}, Admins: []applysetup.Identity{{Issuer: "https://identity.example", Subject: "owner", Username: "owner-admin"}}, Everyday: []applysetup.Identity{{Issuer: "https://identity.example", Subject: "daily", Username: "everyday"}}}
	if _, err := st.ApplyInstaller(ctx, bundle, false); err != nil {
		t.Fatal(err)
	}
	user, err := st.Users().GetUserBySSO(ctx, store.InstallerProvider, "daily")
	if err != nil {
		t.Fatal(err)
	}
	w := httptest.NewRecorder()
	if _, _, err := auth.NewSessionManager(st, cfg.Security).IssueSession(ctx, w, httptest.NewRequest("POST", "/api/auth/login", nil), user); err != nil {
		t.Fatal(err)
	}
	session := setCookie(w, auth.SessionCookieName)
	expect := func(label string, srv *api.Server, me, orgs int, meBody string) {
		t.Helper()
		if w := send(t, srv, "GET", "/api/auth/me", "", "", session); w.Code != me || !strings.Contains(w.Body.String(), meBody) || strings.Contains(w.Body.String(), "private connection details") {
			t.Errorf("%s: /me %d %s, want %d with %s", label, w.Code, w.Body.String(), me, meBody)
		}
		if w := send(t, srv, "GET", "/api/organizations", "", "", session); w.Code != orgs {
			t.Errorf("%s: /api/organizations %d %s, want %d", label, w.Code, w.Body.String(), orgs)
		}
	}
	expect("assigned", srv, http.StatusOK, http.StatusOK, `"authenticated":true`)
	expect("check fails", api.NewServer(cfg, installerCheckStore{Store: st, err: errors.New("database dial failed: private connection details")}), http.StatusServiceUnavailable, http.StatusServiceUnavailable, `"code":"unavailable"`)
	unassigned := api.NewServer(cfg, installerCheckStore{Store: st})
	expect("no longer assigned", unassigned, http.StatusOK, http.StatusUnauthorized, `"authenticated":false`)
	expect("assigned again", srv, http.StatusOK, http.StatusOK, `"authenticated":true`)
}
