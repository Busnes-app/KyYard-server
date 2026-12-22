package api_test

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/Busnes-app/kyyard-server/internal/agent/protocol"
	"github.com/Busnes-app/kyyard-server/internal/api"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

var errRowCount = errors.New("row count unavailable: private connection details")

// rowCountStore answers the single-row writes the way the store does when it cannot read their
// row count, while armed.
type rowCountStore struct {
	store.Store
	armed *atomic.Bool
}

func (s rowCountStore) Tenancy() store.TenancyStore {
	return rowCountTenancy{s.Store.Tenancy(), s.armed}
}
func (s rowCountStore) Suite() store.SuiteStore { return rowCountSuite{s.Store.Suite(), s.armed} }

type rowCountTenancy struct {
	store.TenancyStore
	armed *atomic.Bool
}

func (s rowCountTenancy) RevokeAgentToken(ctx context.Context, a store.TenantAccess, id string) error {
	if s.armed.Load() {
		return errRowCount
	}
	return s.TenancyStore.RevokeAgentToken(ctx, a, id)
}

func (s rowCountTenancy) RevokeStatusFeed(ctx context.Context, a store.TenantAccess, id string) error {
	if s.armed.Load() {
		return errRowCount
	}
	return s.TenancyStore.RevokeStatusFeed(ctx, a, id)
}

func (s rowCountTenancy) RevokeServiceToken(ctx context.Context, a store.TenantAccess, id string) error {
	if s.armed.Load() {
		return errRowCount
	}
	return s.TenancyStore.RevokeServiceToken(ctx, a, id)
}

func (s rowCountTenancy) ClaimServiceToken(ctx context.Context, code, name, ip string) (*store.ServiceTokenIssue, error) {
	if s.armed.Load() {
		return nil, errRowCount
	}
	return s.TenancyStore.ClaimServiceToken(ctx, code, name, ip)
}

func (s rowCountTenancy) Enroll(ctx context.Context, req store.EnrollmentRequest) (*store.Endpoint, error) {
	if s.armed.Load() {
		return nil, errRowCount
	}
	return s.TenancyStore.Enroll(ctx, req)
}

type rowCountSuite struct {
	store.SuiteStore
	armed *atomic.Bool
}

func (s rowCountSuite) UpdateSuiteOperation(ctx context.Context, op *store.SuiteOperation) error {
	if s.armed.Load() {
		return errRowCount
	}
	return s.SuiteStore.UpdateSuiteOperation(ctx, op)
}

// faultThenRetry sends one request three times: during the fault it must answer fault without
// the error's text, then ok once the store answers again, then refusal because the row is spent.
func faultThenRetry(t *testing.T, armed *atomic.Bool, send func() *httptest.ResponseRecorder, fault, ok, refusal int) {
	t.Helper()
	armed.Store(true)
	w := send()
	want(t, w, fault)
	if strings.Contains(w.Body.String(), "private connection details") {
		t.Fatalf("the store's error reached the caller: %s", w.Body)
	}
	if fault == http.StatusServiceUnavailable && w.Header().Get("Retry-After") == "" {
		t.Fatal("503 without Retry-After")
	}
	armed.Store(false)
	want(t, send(), ok)
	want(t, send(), refusal)
}

// rowCountFixture is an organization administrator on a server whose store can be armed.
func rowCountFixture(t *testing.T) (*api.Server, store.Store, *http.Cookie, store.TenantAccess, *atomic.Bool) {
	t.Helper()
	srv, st, cookie, _, org := tenantAdminFixture(t)
	armed := new(atomic.Bool)
	api.SetStoreForTest(srv, rowCountStore{Store: st, armed: armed})
	return srv, st, cookie, store.TenantAccess{ActorID: "usr_orgadmin", OrganizationID: org}, armed
}

func TestAgentTokenRevokeFaultIsNotNotFound(t *testing.T) {
	t.Parallel()
	srv, st, cookie, a, armed := rowCountFixture(t)
	issue, err := st.Tenancy().CreateAgentToken(context.Background(), a, "homelab", store.ScopeMCPRead)
	if err != nil {
		t.Fatal(err)
	}
	faultThenRetry(t, armed, func() *httptest.ResponseRecorder {
		return tenantRequest(srv, cookie, "DELETE", "/api/organizations/"+a.OrganizationID+"/agent-tokens/"+issue.ID, "", true)
	}, 500, 204, 404)
}

func TestStatusFeedRevokeFaultIsNotNotFound(t *testing.T) {
	t.Parallel()
	srv, st, cookie, a, armed := rowCountFixture(t)
	issue, err := st.Tenancy().CreateStatusFeed(context.Background(), a, "reader")
	if err != nil {
		t.Fatal(err)
	}
	faultThenRetry(t, armed, func() *httptest.ResponseRecorder {
		return tenantRequest(srv, cookie, "DELETE", "/api/organizations/"+a.OrganizationID+"/status-feeds/"+issue.ID, "", true)
	}, 500, 204, 404)
}

func TestServiceTokenFaultIsNotRefused(t *testing.T) {
	t.Parallel()
	srv, st, cookie, a, armed := rowCountFixture(t)
	p, err := st.Tenancy().CreateServicePairing(context.Background(), a)
	if err != nil {
		t.Fatal(err)
	}
	armed.Store(true)
	claim := func() *httptest.ResponseRecorder {
		return tenantRequest(srv, nil, "POST", "/api/service-tokens/claim", `{"pairing_code":"`+p.Code+`","service_name":"kypulse"}`, false)
	}
	want(t, claim(), 503)
	if rows := auditByActor(t, st, "anonymous", "service_token.claim"); len(rows) != 0 {
		t.Fatalf("%d denied claims recorded for a store fault", len(rows))
	}
	faultThenRetry(t, armed, claim, 503, 200, 403)
	if rows := auditByActor(t, st, "anonymous", "service_token.claim"); len(rows) != 1 {
		t.Fatalf("%d denied claims recorded for one refusal", len(rows))
	}

	tokens, err := st.Tenancy().ListServiceTokens(context.Background(), a)
	if err != nil || len(tokens) != 1 {
		t.Fatalf("tokens: %+v %v", tokens, err)
	}
	faultThenRetry(t, armed, func() *httptest.ResponseRecorder {
		return tenantRequest(srv, cookie, "DELETE", "/api/organizations/"+a.OrganizationID+"/service-tokens/"+tokens[0].ID, "", true)
	}, 500, 204, 404)
}

func TestEnrollmentFaultIsNotRefused(t *testing.T) {
	t.Parallel()
	srv, st, _, a, armed := rowCountFixture(t)
	ctx := context.Background()
	if err := st.Tenancy().CreateEnvironment(ctx, &store.Environment{ID: "env-a", OrganizationID: a.OrganizationID, Name: "Prod"}); err != nil {
		t.Fatal(err)
	}
	a.EnvironmentID = "env-a"
	token, err := st.Tenancy().CreateEnrollmentToken(ctx, a, protocol.RuntimeDocker, "")
	if err != nil {
		t.Fatal(err)
	}
	pub, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	b64 := base64.RawURLEncoding.EncodeToString
	body, _ := json.Marshal(map[string]any{"token": b64(token.Secret), "public_key": b64(pub), "proof": b64(ed25519.Sign(priv, protocol.Preimage(protocol.ContextEnroll, token.Secret))), "name": "nas"})
	faultThenRetry(t, armed, func() *httptest.ResponseRecorder {
		return tenantRequest(srv, nil, "POST", "/api/agent/v1/enroll", string(body), false)
	}, 503, 201, 401)
}

// A suite operation whose outcome could not be recorded is not answered as still running.
func TestSuiteOperationFaultIsNotAnOldAnswer(t *testing.T) {
	t.Parallel()
	runner := startFakeRunner(t)
	srv, st, cfg := suiteServer(t, runner.socket)
	call := suiteCaller(t, srv, st, cfg, adminUser("usr_fault"))
	w := call("POST", "/api/suite/operations", install("hello"), true)
	want(t, w, 202)
	path := "/api/suite/operations/" + decodeBody(t, w)["id"].(string)
	armed := new(atomic.Bool)
	api.SetStoreForTest(srv, rowCountStore{Store: st, armed: armed})
	faultThenRetry(t, armed, func() *httptest.ResponseRecorder { return call("GET", path, nil, false) }, 503, 200, 200)
	if op := decodeBody(t, call("GET", path, nil, false)); op["state"] != "unknown" || op["error_code"] != "lost" {
		t.Fatalf("after the fault: %v", op)
	}
}
