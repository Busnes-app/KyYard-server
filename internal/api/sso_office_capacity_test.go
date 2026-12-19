package api_test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/Busnes-app/kyyard-server/internal/config"
	"github.com/Busnes-app/kyyard-server/internal/crypto"
	"github.com/Busnes-app/kyyard-server/internal/sso"
)

// An office of 200 behind one address signs in within a minute: the start limit is
// KY_RATE_LIMIT_SSO_START_PER_MINUTE per address, a flood past it still gets 429, and
// another address is unaffected.
func TestSSOStartAdmitsAnOfficeBehindOneAddress(t *testing.T) {
	f := newFakeIdP(t)
	srv, st, cfg := setupTestServer(t)
	plain, _ := json.Marshal([]sso.Provider{{ID: "idp_a", Name: "A", Kind: "oidc", Issuer: f.issuer, ClientID: "yard-a", Enabled: true}})
	sealed, _ := crypto.EncryptAESGCM(plain, crypto.DeriveKey(cfg.Security.EncryptionKey, "kyyard/sso/providers/v1"))
	if err := st.Settings().SetSetting(context.Background(), "sso_providers_enc", sealed); err != nil {
		t.Fatal(err)
	}
	start := func(addr string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, "/api/sso/idp_a/login", nil)
		req.RemoteAddr = addr
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w
	}
	for i := range config.DefaultSSOStartPerMinute {
		if w := start("198.51.100.7:4000"); w.Code != http.StatusFound {
			t.Fatalf("office start %d: %d %s", i+1, w.Code, w.Body.String())
		}
	}
	if w := start("198.51.100.7:4000"); w.Code != http.StatusTooManyRequests {
		t.Fatalf("start past the limit: %d, want 429", w.Code)
	}
	if w := start("[2001:db8:1:2::9]:4000"); w.Code != http.StatusFound {
		t.Fatalf("another address: %d, want 302", w.Code)
	}
	if w := start("[2001:db8:1:2::a]:4000"); w.Code != http.StatusFound {
		t.Fatalf("same /64 second start: %d, want 302", w.Code)
	}
}

// The password and credential caps are unchanged at their exact boundary, and stay their own:
// an address that has spent its whole SSO start allowance still gets exactly 20 password
// sign-ins and 20 MFA attempts a minute, the 21st refused with 429.
func TestCredentialCapsUnchangedBySSOStarts(t *testing.T) {
	f := newFakeIdP(t)
	srv, st, cfg := setupTestServer(t)
	plain, _ := json.Marshal([]sso.Provider{{ID: "idp_a", Name: "A", Kind: "oidc", Issuer: f.issuer, ClientID: "yard-a", Enabled: true}})
	sealed, _ := crypto.EncryptAESGCM(plain, crypto.DeriveKey(cfg.Security.EncryptionKey, "kyyard/sso/providers/v1"))
	if err := st.Settings().SetSetting(context.Background(), "sso_providers_enc", sealed); err != nil {
		t.Fatal(err)
	}
	const office = "198.51.100.30:4000"
	send := func(method, path, body string) int {
		req := httptest.NewRequest(method, path, strings.NewReader(body))
		req.RemoteAddr = office
		req.Header.Set("Content-Type", "application/json")
		w := httptest.NewRecorder()
		srv.ServeHTTP(w, req)
		return w.Code
	}
	for i := range config.DefaultSSOStartPerMinute {
		if code := send(http.MethodGet, "/api/sso/idp_a/login", ""); code != http.StatusFound {
			t.Fatalf("SSO start %d: %d", i+1, code)
		}
	}
	if code := send(http.MethodGet, "/api/sso/idp_a/login", ""); code != http.StatusTooManyRequests {
		t.Fatalf("SSO start past its limit: %d, want 429", code)
	}
	for name, try := range map[string]func(i int) int{
		"password sign-in": func(i int) int {
			return send(http.MethodPost, "/api/auth/login", fmt.Sprintf(`{"username":"nobody-%d","password":"wrong-password"}`, i))
		},
		"MFA": func(int) int { return send(http.MethodPost, "/api/auth/mfa/totp", `{"mfa_token":"x","code":"000000"}`) },
	} {
		for i := range 20 {
			if code := try(i); code == http.StatusTooManyRequests {
				t.Fatalf("%s attempt %d refused under its 20", name, i+1)
			}
		}
		if code := try(20); code != http.StatusTooManyRequests {
			t.Fatalf("%s attempt 21: %d, want 429", name, code)
		}
	}
}
