package api_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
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
