package api

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"net/url"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Busnes-app/ky-primitives/health"
	"github.com/Busnes-app/ky-primitives/iphash"
	"github.com/Busnes-app/ky-primitives/logging"
	"github.com/Busnes-app/ky-primitives/recoveryclient"
	"github.com/Busnes-app/kyyard-server/internal/agent/protocol"
	"github.com/Busnes-app/kyyard-server/internal/auth"
	"github.com/Busnes-app/kyyard-server/internal/config"
	"github.com/Busnes-app/kyyard-server/internal/crypto"
	"github.com/Busnes-app/kyyard-server/internal/permissions"
	"github.com/Busnes-app/kyyard-server/internal/sso"
	"github.com/Busnes-app/kyyard-server/internal/store"
	"github.com/Busnes-app/kyyard-server/internal/suite"
	"github.com/Busnes-app/kyyard-server/web"
)

// recoveryClient is the KyRecovery client as the handlers use it, narrowed so tests can stand
// in a fake without reaching the network.
type recoveryClient interface {
	ClaimPairing(ctx context.Context, serverURL, pairingCode, serviceName, appName string) (recoveryclient.PairingResult, error)
	recoveryclient.Depositor
}

type Server struct {
	providersMu sync.Mutex
	loginMu     sync.Mutex
	logins      map[string]loginAttempt
	// loginCounts is in-flight logins per address bucket (ipHasher), guarded by loginMu;
	// loginsSwept is when expired logins were last dropped.
	loginCounts map[string]int
	loginsSwept time.Time
	// ssoStartRate is Security.SSOStartPerMinute (default when unset); ipHasher keys the
	// per-address SSO start accounting by a rotating keyed hash, never the address.
	ssoStartRate int
	ipHasher     *iphash.Hasher
	config       *config.Config
	store        store.Store
	sessions     *auth.SessionManager
	kysignon     *sso.KySignOnClient
	saml         *sso.SAMLServiceProvider
	recovery     recoveryClient
	mux          *http.ServeMux
	attemptsMu   sync.Mutex
	attempts     map[string]attemptWindow
	// accounts holds windows keyed on a known account, apart from attempts, so flooding
	// client keys cannot evict them. loginBackoff is keyed on the typed username (and device); both are
	// guarded by attemptsMu.
	accounts     map[string]attemptWindow
	loginBackoff map[string]loginBackoff
	pow          auth.PoWVerifier
	// claimGlobal is the service-claim bound across every address. It lives outside attempts
	// so makeRoom cannot evict it; guarded by attemptsMu.
	claimGlobal attemptWindow
	// detached counts the requests running on a context deliberately separated from their
	// connection. http.Server.Shutdown does not know about them, so runServer waits on this
	// before the store closes.
	detached detachedCounter
	// stopCtx carries the slow legs of detached backup work: the database snapshot, the
	// upload and the pairing claim. StopDetached cancels it; a dropped connection does not.
	stopCtx      context.Context
	stopDetached context.CancelFunc
	stopping     atomic.Bool
	agents       agentRegistry
	// beforeOfflineWrites, when set by a test, runs in a connection's end after its slot is
	// freed and before its offline and abandon writes: a fixed point to land them late. The
	// func it returns, if any, runs once those writes are done.
	beforeOfflineWrites func(endpointID string) (after func())
	// beforeClaim, when set by a test, runs as an admitted connection is about to take the
	// endpoint's claim lock; handOffStep runs once tracked work is named on a connection
	// ("named") and once its frame is queued ("queued"). Fixed points for the session tests.
	beforeClaim func(endpointID string)
	handOffStep func(endpointID, step string)
	logs        *logRegistry
	execs       execRegistry
	inspections inspectionRegistry
	// configurations admits configuration reads.
	configurations inspectionRegistry
	// imageChecks holds "org/env/app" while an update check runs; one process is the supported
	// deployment, so an in-memory guard is enough.
	imageChecks sync.Map
	// digestResolver answers update checks and update plans; nil means the real registry client.
	digestResolver store.DigestResolver
	// planInspector replaces the agent round trip of one plan-time inspection; nil means the
	// connected agent. Tests only.
	planInspector func(context.Context, protocol.InspectionTarget) (protocol.ContainerInspection, error)
	// inventoryFreshFor replaces the age freshenInventory accepts; zero means the default. Tests only.
	inventoryFreshFor time.Duration
	// registrySlots bounds update checks and update plans in flight across the server;
	// registryHeld counts each organization's share of them, under registryMu.
	registrySlots chan struct{}
	registryMu    sync.Mutex
	registryHeld  map[string]int
	// policies is the update-policy scheduler's in-memory state (policies.go).
	policies policyScheduler
	// validations is the health-validation loop's in-memory state (validations.go).
	validations validationLoop
	// serviceReads counts reads per service token between hourly summaries (service_reads.go).
	serviceReads serviceReadCounter
	// health serves the suite health contract at /healthz.
	health *logging.Logger
	// suite is the suite runner client; nil when KY_SUITE_RUNNER_SOCKET is unset.
	suite *suite.Client
}

// StopDetached aborts the slow legs of every detached handler in flight: a backup's snapshot
// or upload, a pairing claim. cmd/server calls it on SIGTERM so WaitDetached takes seconds.
// The handlers' own writes (key pin, receipt, audit row) still finish, and an aborted deposit
// is due again on the next start.
func (s *Server) StopDetached() { s.stopDetached() }

// detachedCounter is a WaitGroup that tolerates a registration arriving while the wait is
// already running. sync.WaitGroup panics on an Add from zero concurrent with Wait, and there is
// no barrier that rules that out here: Shutdown returns when its own timeout expires, with
// requests still in flight, so a second admin request can register just as the first finishes
// and drops the count to zero. A counter under a condition variable has no such rule.
type detachedCounter struct {
	once sync.Once
	mu   sync.Mutex
	cond *sync.Cond
	n    int
}

// signal builds the condition variable on first use, so the zero value of Server works.
func (d *detachedCounter) signal() *sync.Cond {
	d.once.Do(func() { d.cond = sync.NewCond(&d.mu) })
	return d.cond
}

func (d *detachedCounter) add() {
	c := d.signal()
	c.L.Lock()
	d.n++
	c.L.Unlock()
}

func (d *detachedCounter) done() {
	c := d.signal()
	c.L.Lock()
	d.n--
	c.L.Unlock()
	c.Broadcast()
}

// tracked counts a request as detached for as long as h runs. It wraps the auth middleware
// rather than the handler: requireAdmin authenticates against the store before the handler is
// reached, ReadTimeout (15s) outlasts cmd/server's shutdownTimeout (5s), and a SIGTERM landing
// during that lookup would otherwise leave the counter at zero, WaitDetached returning and the
// store closing under a request about to pin a key.
//
// The window before ServeHTTP is entered -- while net/http is still reading the request line
// and headers -- cannot be covered by any counter: there is no handler goroutine to register
// yet. Shutdown's own drain is all that covers it, which is why shutdownTimeout is spent first.
func (s *Server) tracked(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		s.detached.add()
		defer s.detached.done()
		h(w, r)
	}
}

// WaitDetached blocks until every request that detached from its connection has finished. It is
// called after http.Server.Shutdown and before the store is closed: pairing, the key pin and a
// deposit all keep writing after their connection is gone, and a closed store under them leaves
// a key pinned on disk with no row recording it.
func (s *Server) WaitDetached() {
	c := s.detached.signal()
	c.L.Lock()
	defer c.L.Unlock()
	for s.detached.n > 0 {
		c.Wait()
	}
}

type attemptWindow struct {
	count int
	reset time.Time
}

// attemptsCap bounds the limiter map. Unauthenticated callers influence the keys, so the map
// is itself attack surface. At the cap we evict, never refuse: refusing every unknown key
// would let one caller fill the map and lock every new client out of login.
//
// The trade-off: memory is bounded, but an attacker who fills the map shortens other clients'
// windows, since an evicted counter starts again from zero. That weakens throttling while the
// attack runs; it never locks anyone out, which is the failure mode worth avoiding.
//
// Eviction is deliberately blind to how much of a window is left. Picking the entry nearest to
// expiry would always sacrifice the shortest windows first, so a caller minting keys with a
// long window could keep the one-minute login counter from ever reaching its limit. Every key
// is therefore equally likely to go. The real defence is that no key carries caller-supplied
// bytes, so filling the map costs an attacker one slot per IP.
const attemptsCap = 10000

func NewServer(cfg *config.Config, st store.Store) *Server {
	sessions := auth.NewSessionManager(st, cfg.Security)
	kysignon := sso.NewKySignOnClient(cfg.SSO, st)
	saml := sso.NewSAMLServiceProvider(cfg.SSO.SAMLEntityID, cfg.Server.AppURL+"/saml/acs")
	recovery := recoveryclient.NewClient(recoveryclient.Options{AllowPrivate: cfg.Backup.AllowPrivateRecovery})
	healthLog, err := logging.New(logging.Config{App: "kyyard", Out: os.Stderr})
	if err != nil {
		panic(err)
	}

	ssoStartRate := cfg.Security.SSOStartPerMinute
	if ssoStartRate < 1 {
		ssoStartRate = config.DefaultSSOStartPerMinute
	}
	s := &Server{
		ssoStartRate: ssoStartRate,
		ipHasher:     iphash.New(),
		config:       cfg,
		store:        st,
		sessions:     sessions,
		kysignon:     kysignon,
		saml:         saml,
		recovery:     recovery,
		mux:          http.NewServeMux(),
		logs:         newLogRegistry(),
		attempts:     make(map[string]attemptWindow),
		accounts:     make(map[string]attemptWindow),
		loginBackoff: make(map[string]loginBackoff),
		health:       healthLog,
		// Each check or update plan may hold a registry connection per service for up to
		// store.ImageCheckDeadline.
		registrySlots: make(chan struct{}, registrySlotsTotal),
	}

	if cfg.Suite.RunnerSocket != "" {
		s.suite = suite.New(cfg.Suite.RunnerSocket)
	}

	s.stopCtx, s.stopDetached = context.WithCancel(context.Background())
	s.routes()
	return s
}

func (s *Server) allowAttempt(key string, limit int, window time.Duration) bool {
	s.attemptsMu.Lock()
	defer s.attemptsMu.Unlock()
	return allowIn(s.attempts, key, limit, window)
}

// allowAccountAttempt is allowAttempt for keys naming an existing account.
func (s *Server) allowAccountAttempt(key string, limit int, window time.Duration) bool {
	s.attemptsMu.Lock()
	defer s.attemptsMu.Unlock()
	return allowIn(s.accounts, key, limit, window)
}

func allowIn(m map[string]attemptWindow, key string, limit int, window time.Duration) bool {
	now := time.Now()
	if _, known := m[key]; !known && len(m) >= attemptsCap {
		makeRoom(m, now)
	}
	entry := bumpWindow(m[key], now, window)
	m[key] = entry
	return entry.count <= limit
}

// makeRoom frees a slot for a new key: it drops every expired window, and if the map is still
// full it drops one live entry chosen at random, never the one nearest expiry. Caller holds
// attemptsMu. The scan is O(attemptsCap) and only runs for a new key while the map is full;
// 10 000 entries is microseconds.
func makeRoom(m map[string]attemptWindow, now time.Time) {
	for candidate, w := range m {
		if now.After(w.reset) {
			delete(m, candidate)
		}
	}
	if len(m) >= attemptsCap {
		// Go randomises map iteration, so the first entry is an unbiased victim.
		for candidate := range m {
			delete(m, candidate)
			break
		}
	}
}

// Login backoff per typed username: loginFreeFailures failures, then a delay doubling from a
// minute to loginMaxDelay. A delay, never a lock. A browser that has signed in as the
// username carries a device cookie and backs off on its own, so strangers guessing at an
// account do not delay its owner. An entry quiet for loginForget after its delay is dropped.
const (
	loginFreeFailures = 5
	loginMaxDelay     = 15 * time.Minute
	loginForget       = time.Hour
	loginDeviceCookie = "ky_login_device"
	loginDeviceMaxAge = 90 * 24 * time.Hour
)

type loginBackoff struct {
	failures int
	until    time.Time
}

// loginKey is the backoff key for username: the username alone, or with the device id when
// the request carries a valid device cookie for it. A digest: the username is caller-supplied
// and unbounded.
func (s *Server) loginKey(r *http.Request, username string) string {
	name := strings.ToLower(username)
	if id := s.loginDevice(r, name); id != "" {
		return crypto.SHA256Hex([]byte(name + "\x00" + id))
	}
	return crypto.SHA256Hex([]byte(name))
}

// loginDevice returns the id of a device cookie signed for name, or "".
func (s *Server) loginDevice(r *http.Request, name string) string {
	c, err := r.Cookie(loginDeviceCookie)
	if err != nil {
		return ""
	}
	id, mac, ok := strings.Cut(c.Value, ".")
	if !ok || id == "" || !crypto.VerifyHMACSHA256([]byte(loginDeviceMessage(id, name)), s.config.Security.SessionSecret, mac) {
		return ""
	}
	return id
}

func loginDeviceMessage(id, name string) string { return "login-device\x00" + id + "\x00" + name }

// setLoginDevice gives the browser a device cookie for username unless it already holds one.
func (s *Server) setLoginDevice(w http.ResponseWriter, r *http.Request, username string) {
	name := strings.ToLower(username)
	if s.loginDevice(r, name) != "" {
		return
	}
	id := crypto.RandomHex(16)
	mac := crypto.ComputeHMACSHA256([]byte(loginDeviceMessage(id, name)), s.config.Security.SessionSecret)
	http.SetCookie(w, &http.Cookie{Name: loginDeviceCookie, Value: id + "." + mac, Path: "/api/auth/login", MaxAge: int(loginDeviceMaxAge / time.Second), HttpOnly: true, Secure: s.config.Security.CookieSecure, SameSite: http.SameSiteStrictMode})
}

// beginLogin admits one password check for key, or refuses while it is backing off. The
// attempt counts as a failure until loginSucceeded clears it, so parallel guesses cannot all
// pass one open slot.
func (s *Server) beginLogin(key string) bool {
	now := time.Now()
	s.attemptsMu.Lock()
	defer s.attemptsMu.Unlock()
	e, known := s.loginBackoff[key]
	if now.Before(e.until) {
		return false
	}
	if now.After(e.until.Add(loginForget)) {
		e = loginBackoff{}
	}
	if !known && len(s.loginBackoff) >= attemptsCap {
		s.makeLoginRoom(now)
	}
	e.failures++
	e.until = now
	if e.failures >= loginFreeFailures {
		e.until = now.Add(min(time.Minute<<min(e.failures-loginFreeFailures, 4), loginMaxDelay))
	}
	s.loginBackoff[key] = e
	return true
}

func (s *Server) loginSucceeded(key string) {
	s.attemptsMu.Lock()
	defer s.attemptsMu.Unlock()
	delete(s.loginBackoff, key)
}

// makeLoginRoom drops forgotten entries, then one that is not backing off if any, so a
// flood of one-off usernames does not reset a delay being served. Caller holds attemptsMu.
func (s *Server) makeLoginRoom(now time.Time) {
	for k, e := range s.loginBackoff {
		if now.After(e.until.Add(loginForget)) {
			delete(s.loginBackoff, k)
		}
	}
	if len(s.loginBackoff) < attemptsCap {
		return
	}
	victim := ""
	for k, e := range s.loginBackoff {
		victim = k
		if !now.Before(e.until) {
			break
		}
	}
	delete(s.loginBackoff, victim)
}

// allowGlobalClaim bumps the claim window shared by every caller.
func (s *Server) allowGlobalClaim(limit int, window time.Duration) bool {
	s.attemptsMu.Lock()
	defer s.attemptsMu.Unlock()
	s.claimGlobal = bumpWindow(s.claimGlobal, time.Now(), window)
	return s.claimGlobal.count <= limit
}

func bumpWindow(entry attemptWindow, now time.Time, window time.Duration) attemptWindow {
	if now.After(entry.reset) {
		entry = attemptWindow{reset: now.Add(window)}
	}
	entry.count++
	return entry
}

// requestIP is the limiter's key for unauthenticated routes. It resolves to the same address
// a session is bound to, and honours X-Forwarded-For only from a configured trusted proxy:
// keying on a caller-supplied header would make every limit here bypassable.
func (s *Server) requestIP(r *http.Request) string {
	return auth.ClientIP(r, s.config.Security.TrustedProxies)
}

// limitIP is requestIP grouped for limiter keys: an IPv6 client counts as its /64.
func (s *Server) limitIP(r *http.Request) string {
	return auth.RateKey(s.requestIP(r))
}

func (s *Server) routes() {
	s.mux.HandleFunc("GET /api/organizations/{organization}", s.tenantRoute(s.handleTenantOrganization))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/instances", s.tenantRoute(s.handleApplicationInstances))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/applications", s.tenantRoute(s.handleApplicationInstances))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/{application}/preflight", s.tenantRoute(s.handleApplicationPreflight))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/deployments", s.tenantRoute(s.handlePlanDeployment))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/{application}/deployments", s.tenantRoute(s.handleDeployments))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/{application}/deployments/{deployment}", s.tenantRoute(s.handleDeployment))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/deployments/{deployment}/apply", s.tenantRoute(s.handleApplyDeployment))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/removal", s.tenantRoute(s.handleRemoveApplication))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/{application}/mapping", s.tenantRoute(s.handleApplicationMapping))
	s.mux.HandleFunc("PUT /api/organizations/{organization}/environments/{environment}/applications/{application}/mapping", s.tenantRoute(s.handleSetApplicationMapping))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/revisions", s.tenantRoute(s.handleReplaceApplicationRevision))
	s.mux.HandleFunc("PUT /api/organizations/{organization}/environments/{environment}/applications/{application}/networking", s.tenantRoute(s.handleApplicationServiceIPs))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/{application}/comparison", s.tenantRoute(s.handleApplicationComparison))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/{application}/updates", s.tenantRoute(s.handleImageChecks))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/updates/check", s.tenantRoute(s.handleCheckImageUpdates))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/{application}/update-policy", s.tenantRoute(s.handleUpdatePolicy))
	s.mux.HandleFunc("PUT /api/organizations/{organization}/environments/{environment}/applications/{application}/update-policy", s.tenantRoute(s.handlePutUpdatePolicy))
	s.mux.HandleFunc("DELETE /api/organizations/{organization}/environments/{environment}/applications/{application}/update-policy", s.tenantRoute(s.handleDeleteUpdatePolicy))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/update-policy/resume", s.tenantRoute(s.handleResumeUpdatePolicy))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/{application}/update-policy/runs", s.tenantRoute(s.handlePolicyRuns))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/migration", s.tenantRoute(s.handleStartMigration))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/{application}/migration", s.tenantRoute(s.handleMigration))
	s.mux.HandleFunc("DELETE /api/organizations/{organization}/environments/{environment}/applications/{application}/migration", s.tenantRoute(s.handleAbandonMigration))
	s.mux.HandleFunc("PUT /api/organizations/{organization}/environments/{environment}/applications/{application}/migration/choices", s.tenantRoute(s.handleMigrationChoices))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/migration/analyze", s.tenantRoute(s.handleAnalyzeMigration))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/migration/destination", s.tenantRoute(s.handleMigrationDestination))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/migration/validated", s.tenantRoute(s.handleConfirmMigration("validated")))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/migration/cutover", s.tenantRoute(s.handleConfirmMigration("cutover")))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/{application}/adoption", s.tenantRoute(s.handleAdoptionPreview))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications/{application}/adoption", s.tenantRoute(s.handleAdoption))
	s.mux.HandleFunc("DELETE /api/organizations/{organization}/environments/{environment}/applications/{application}/adoption", s.tenantRoute(s.handleReleaseApplication))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications", s.tenantRoute(s.handleApplications))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/applications", s.tenantRoute(s.handleImportApplication))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/applications/{application}/revisions/{revision}", s.tenantRoute(s.handleApplicationRevision))
	s.mux.HandleFunc("DELETE /api/organizations/{organization}/environments/{environment}/applications/{application}", s.tenantRoute(s.handleDiscardApplication))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments", s.tenantRoute(s.handleTenantEnvironments))
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments", s.tenantRoute(s.handleCreateEnvironment))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}", s.tenantRoute(s.handleTenantEnvironment))
	s.mux.HandleFunc("PATCH /api/organizations/{organization}/environments/{environment}", s.tenantRoute(s.handleUpdateEnvironment))
	s.mux.HandleFunc("DELETE /api/organizations/{organization}/environments/{environment}", s.tenantRoute(s.handleRemoveEnvironment))
	s.mux.HandleFunc("GET /api/organizations/{organization}/audit", s.tenantRoute(s.handleTenantAudit))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/audit", s.tenantRoute(s.handleTenantAudit))
	s.mux.HandleFunc("POST /api/service-tokens/claim", s.handleClaimServiceToken)
	s.mux.HandleFunc("GET /api/organizations/{organization}/agent-tokens", s.tenantRoute(s.handleAgentTokens))
	s.mux.HandleFunc("POST /api/organizations/{organization}/agent-tokens", s.tenantRoute(s.handleCreateAgentToken))
	s.mux.HandleFunc("PATCH /api/organizations/{organization}/agent-tokens/{token}", s.tenantRoute(s.handleSetAgentTokenScope))
	s.mux.HandleFunc("DELETE /api/organizations/{organization}/agent-tokens/{token}", s.tenantRoute(s.handleRevokeAgentToken))
	s.mux.HandleFunc("GET /api/organizations/{organization}/status-feeds", s.tenantRoute(s.handleStatusFeeds))
	s.mux.HandleFunc("POST /api/organizations/{organization}/status-feeds", s.tenantRoute(s.handleCreateStatusFeed))
	s.mux.HandleFunc("DELETE /api/organizations/{organization}/status-feeds/{feed}", s.tenantRoute(s.handleRevokeStatusFeed))
	// Public: the token in the path is the credential (status_feed_handlers.go).
	s.mux.HandleFunc("GET /api/feeds/{token}/down.rss", s.handleStatusFeed)
	// MCP for AI agents (mcp.go): agent tokens only, never a browser; the skill is public.
	s.mux.Handle("/mcp", s.newMCPHandler())
	s.mux.HandleFunc("GET /agent/skills/kyyard/SKILL.md", s.handleAgentSkill)
	s.mux.HandleFunc("POST /api/organizations/{organization}/service-tokens/pairings", s.tenantRoute(s.handleCreateServicePairing))
	s.mux.HandleFunc("GET /api/organizations/{organization}/service-tokens", s.tenantRoute(s.handleServiceTokens))
	s.mux.HandleFunc("DELETE /api/organizations/{organization}/service-tokens/{token}", s.tenantRoute(s.handleRevokeServiceToken))
	s.mux.HandleFunc("GET /api/organizations/{organization}/members", s.tenantRoute(s.handleTenantMembers))
	s.mux.HandleFunc("PUT /api/organizations/{organization}/members/{user}", s.tenantRoute(s.handlePutMembership))
	s.mux.HandleFunc("DELETE /api/organizations/{organization}/members/{user}", s.tenantRoute(s.handleRemoveMembership))
	s.mux.HandleFunc("GET /api/organizations/{organization}/registries", s.tenantRoute(s.handleRegistries))
	s.mux.HandleFunc("PUT /api/organizations/{organization}/registries", s.tenantRoute(s.handlePutRegistry))
	s.mux.HandleFunc("DELETE /api/organizations/{organization}/registries/{registry}", s.tenantRoute(s.handleDeleteRegistry))
	s.mux.HandleFunc("GET /api/organizations/{organization}/registry-policy", s.tenantRoute(s.handleRegistryPolicy))
	s.mux.HandleFunc("PUT /api/organizations/{organization}/registry-policy", s.tenantRoute(s.handleSetRegistryPolicy))
	s.mux.HandleFunc("GET /api/organizations", s.handleMyOrganizations)
	s.mux.HandleFunc("POST /api/organizations/{organization}/environments/{environment}/enrollment-tokens", s.tenantRoute(s.handleCreateEnrollmentToken))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints", s.tenantRoute(s.handleTenantEndpoints))
	s.mux.HandleFunc("GET /api/organizations/{organization}/environments/{environment}/endpoints", s.tenantRoute(s.handleTenantEndpoints))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}", s.tenantRoute(s.handleTenantEndpoint))
	s.mux.HandleFunc("PATCH /api/organizations/{organization}/endpoints/{endpoint}", s.tenantRoute(s.handleRenameEndpoint))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/inventory", s.tenantRoute(s.handleEndpointInventory))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/inventory/refresh", s.tenantRoute(s.handleRefreshEndpointInventory))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/samples", s.tenantRoute(s.handleLatestSamples))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/containers/{container}/samples", s.tenantRoute(s.handleContainerSamples))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/containers/{container}/rollups", s.tenantRoute(s.handleContainerRollups))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/containers/{container}/removal", s.tenantRoute(s.handleRemovalPreview))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/commands", s.tenantRoute(s.handleDispatchCommand))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/commands", s.tenantRoute(s.handleListCommands))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/commands/{command}", s.tenantRoute(s.handleReadCommand))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/containers/{container}/inspection", s.tenantRoute(s.handleContainerInspection))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/containers/{container}/updates/check", s.tenantRoute(s.handleContainerUpdateCheck))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/containers/{container}/configuration", s.tenantRoute(s.handleContainerConfiguration))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/containers/{container}/recreate", s.tenantRoute(s.handleRecreateContainer))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/run-yaml/preview", s.tenantRoute(s.handleRunYAML))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/containers", s.tenantRoute(s.handleRunContainer))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/containers/{container}/logs", s.tenantRoute(s.handleContainerLogs))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/pods/{namespace}/{pod}/logs", s.tenantRoute(s.handlePodLogs))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/containers/{container}/exec", s.tracked(s.tenantRoute(s.handleContainerExec)))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/pods/{namespace}/{pod}/exec", s.tracked(s.tenantRoute(s.handlePodExec)))
	s.mux.HandleFunc("GET /api/organizations/{organization}/endpoints/{endpoint}/workloads/{namespace}/{kind}/{name}/configuration", s.tenantRoute(s.handleWorkloadConfiguration))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/workloads/{namespace}/{kind}/{name}/apply", s.tenantRoute(s.handleApplyWorkload))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/workloads/{namespace}/{kind}/{name}/updates/check", s.tenantRoute(s.handleWorkloadUpdateCheck))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/workloads", s.tenantRoute(s.handleRunWorkload))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/approve", s.tenantRoute(s.handleApproveEndpoint))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/manifest", s.tenantRoute(s.handleEndpointManifest))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/reject", s.tenantRoute(s.endpointTransition(s.store.Tenancy().RejectEndpoint)))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/revoke", s.tenantRoute(s.endpointTransition(s.store.Tenancy().RevokeEndpoint)))
	s.mux.HandleFunc("DELETE /api/organizations/{organization}/endpoints/{endpoint}", s.tenantRoute(s.handleDeleteEndpoint))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/keys/{fingerprint}/acknowledge", s.tenantRoute(s.handleAcknowledgeKey))
	s.mux.HandleFunc("POST /api/organizations/{organization}/endpoints/{endpoint}/events/{event}/acknowledge", s.tenantRoute(s.handleAcknowledgeEvent))
	s.mux.HandleFunc("POST /api/agent/v1/enroll", s.handleAgentEnroll)
	s.mux.HandleFunc("GET /api/agent/v1/connect", s.handleAgentConnect)
	s.mux.HandleFunc("/api/agent/", func(w http.ResponseWriter, r *http.Request) {
		s.writeError(w, http.StatusNotFound, "Agent route not found")
	})
	s.mux.HandleFunc("/api/organizations/", func(w http.ResponseWriter, r *http.Request) {
		s.writeError(w, http.StatusNotFound, "Tenant route not found")
	})

	// Public, secret-free probes; readiness includes the database.
	s.mux.HandleFunc("/health/live", s.handleHealth)
	s.mux.HandleFunc("/health/ready", s.handleHealth)
	// The suite health contract (ky.health/1) for kyPulse; /health/live and /health/ready
	// stay for compose and the binary healthcheck.
	s.mux.Handle("GET /healthz", health.Handler("kyyard", s.health, health.Check{Name: "database", Run: s.store.Ping}))

	// Auth
	s.mux.HandleFunc("/api/auth/pow-challenge", s.handlePoWChallenge)
	s.mux.HandleFunc("/api/auth/login", s.handleLogin)
	s.mux.HandleFunc("/api/auth/mfa/totp", s.handleMFATOTP)
	s.mux.HandleFunc("/api/auth/mfa/recovery-code", s.handleMFARecovery)
	s.mux.HandleFunc("/api/auth/logout", s.handleLogout)
	s.mux.HandleFunc("/api/auth/me", s.handleMe)
	s.mux.HandleFunc("/api/auth/change-password", s.handleChangePassword)

	// Self-service sign-in security. Not under /api/auth/mfa/, which is CSRF-exempt.
	s.mux.HandleFunc("POST /api/account/password", s.handleAccountPassword)
	s.mux.HandleFunc("POST /api/account/mfa/enrol", s.handleMFAEnrol)
	s.mux.HandleFunc("POST /api/account/mfa/confirm", s.handleMFAConfirm)
	s.mux.HandleFunc("POST /api/account/mfa/disable", s.handleMFADisable)
	s.mux.HandleFunc("POST /api/account/mfa/recovery-codes", s.handleMFARecoveryCodes)

	// SSO
	s.mux.HandleFunc("GET /api/sso/{provider}/login", s.handleProviderLogin)
	s.mux.HandleFunc("GET /api/sso/{provider}/callback", s.handleProviderCallback)
	s.mux.HandleFunc("GET /api/auth/sso", s.handleSSOLinkOptions)
	s.mux.HandleFunc("POST /api/sso/{provider}/link", s.handleLinkProvider)
	s.mux.HandleFunc("GET /api/account/sso", s.handleAccountSSO)
	s.mux.HandleFunc("POST /api/account/sso/{provider}/unlink", s.handleUnlinkSSO)
	s.mux.HandleFunc("POST /api/sso/{provider}/backchannel-logout", s.handleBackchannelLogout)
	s.mux.HandleFunc("/api/sso/kysignon/sync", s.handleKySignOnSyncWebhook)
	s.mux.HandleFunc("POST /api/installer/directory", s.handleInstallerDirectory)
	s.mux.HandleFunc("GET /api/installer/network", s.handleInstallerNetwork)
	s.mux.HandleFunc("/saml/metadata", s.handleSAMLMetadata)

	// Retired mobile pairing namespace.
	s.mux.HandleFunc("/api/devices/", func(w http.ResponseWriter, r *http.Request) {
		s.writeError(w, http.StatusNotFound, "Mobile pairing is not available in KyYard")
	})

	// Feature 0 KyBackup & Restore Drills. Capsules carry site data and keys: admins only.
	// Method patterns: only the declared method reaches a handler. Export is a POST so the
	// CSRF check covers a download that carries the whole instance.
	s.mux.HandleFunc("POST /api/backup/drill", s.requireAdmin(s.handleBackupDrill))
	s.mux.HandleFunc("POST /api/backup/export-capsule", s.requireAdmin(s.handleExportCapsule))
	s.mux.HandleFunc("POST /api/backup/pair-remote", s.tracked(s.requireAdmin(s.handlePairRemoteRecovery)))
	s.mux.HandleFunc("POST /api/backup/deposit", s.tracked(s.requireAdmin(s.handleRunBackup)))
	s.mux.HandleFunc("DELETE /api/backup/pairing", s.requireAdmin(s.handleUnpair))
	s.mux.HandleFunc("POST /api/backup/pin-key", s.tracked(s.requireAdmin(s.handlePinKey)))
	s.mux.HandleFunc("PUT /api/backup/schedule", s.requireAdmin(s.handleSetSchedule))
	s.mux.HandleFunc("GET /api/backup/status", s.requireAdmin(s.handleBackupStatus))

	// Platform administration: organizations and local accounts.
	s.mux.HandleFunc("GET /api/admin/organizations", s.requireAdmin(s.handleAdminListOrganizations))
	s.mux.HandleFunc("POST /api/admin/organizations", s.requireAdmin(s.handleAdminCreateOrganization))
	s.mux.HandleFunc("GET /api/admin/users", s.requireAdmin(s.handleAdminListUsers))
	s.mux.HandleFunc("POST /api/admin/users", s.requireAdmin(s.handleAdminCreateUser))

	// Suite runner (KyQuickStart hand-off): platform administrators only.
	s.mux.HandleFunc("GET /api/suite/status", s.requirePlatform(permissions.SuiteRead, s.handleSuiteStatus))
	s.mux.HandleFunc("GET /api/suite/catalog", s.requirePlatform(permissions.SuiteRead, s.handleSuiteCatalog))
	s.mux.HandleFunc("GET /api/suite/plan", s.requirePlatform(permissions.SuiteRead, s.handleSuitePlan))
	s.mux.HandleFunc("POST /api/suite/operations", s.requirePlatform(permissions.SuiteManage, s.handleSuiteStart))
	s.mux.HandleFunc("GET /api/suite/operations/{id}", s.requirePlatform(permissions.SuiteRead, s.handleSuiteOperation))

	s.mux.HandleFunc("GET /api/settings/sso", s.requireAdmin(s.handleProviders))
	s.mux.HandleFunc("POST /api/settings/sso", s.requireAdmin(s.handleSaveProvider))
	s.mux.HandleFunc("PUT /api/settings/sso/{provider}", s.requireAdmin(s.handleUpdateProvider))
	s.mux.HandleFunc("DELETE /api/settings/sso/{provider}", s.requireAdmin(s.handleDeleteProvider))
	// Settings & Theme. The read endpoint tiers its own payload by role.
	s.mux.HandleFunc("/api/settings", s.handleGetSettings)
	s.mux.HandleFunc("/api/settings/theme", s.requireAdmin(s.handleSetTheme))

	// Embedded React PWA Frontend
	s.mux.Handle("/", web.Handler())
}

// requireAdmin rejects requests without a valid session, or with a non-admin one.
func (s *Server) requireAdmin(h http.HandlerFunc) http.HandlerFunc {
	return s.requirePlatform(permissions.PlatformAdmin, h)
}

// requirePlatform rejects requests without a valid session, or whose platform role lacks action.
func (s *Server) requirePlatform(action permissions.Action, h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := s.authenticate(w, r)
		if user == nil {
			return
		}
		if !permissions.PlatformAllows(user.Role, action) {
			s.writeError(w, http.StatusForbidden, "Administrator role required")
			return
		}
		h(w, withSessionUser(r, user))
	}
}

func (s *Server) requireAuthenticated(h http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		user := s.authenticate(w, r)
		if user == nil {
			return
		}
		h(w, withSessionUser(r, user))
	}
}

type sessionUserKey struct{}

func withSessionUser(r *http.Request, user *store.User) *http.Request {
	return r.WithContext(context.WithValue(r.Context(), sessionUserKey{}, user))
}

// authenticate returns the request's session user, or answers through writeAuthError and
// returns nil.
func (s *Server) authenticate(w http.ResponseWriter, r *http.Request) *store.User {
	user, _, err := s.sessions.AuthenticateRequest(r)
	if err != nil {
		s.writeAuthError(w, err)
		return nil
	}
	return user
}

// writeAuthError answers a failed AuthenticateRequest: 403 for a session that must change its
// password first, 401 for no valid session, and 503 when the store cannot answer, which is
// never read as signed out.
func (s *Server) writeAuthError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, auth.ErrPasswordChangeRequired):
		s.writeJSON(w, http.StatusForbidden, map[string]string{"error": "Change your password before continuing", "code": "password_change_required"})
	case auth.SignedOut(err):
		s.writeError(w, http.StatusUnauthorized, "Authentication required")
	default:
		s.writeUnavailable(w, err)
	}
}

func (s *Server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("X-Content-Type-Options", "nosniff")
	w.Header().Set("X-Frame-Options", "DENY")
	w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
	w.Header().Set("Content-Security-Policy", "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; img-src 'self' data:; font-src 'self'; connect-src 'self'; frame-ancestors 'none'; base-uri 'self'; form-action 'self'")
	if s.config.Security.CookieSecure {
		w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
	}

	// /mcp answers agents, not browsers: no CORS headers, no OPTIONS short-circuit and no
	// cookie path. withMCPAuth refuses any request carrying an Origin.
	if r.URL.Path == "/mcp" {
		if r.Body != nil {
			r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
		}
		s.mux.ServeHTTP(w, r)
		return
	}

	origin := r.Header.Get("Origin")
	if origin != "" && sameOrigin(origin, s.config.Server.AppURL) {
		w.Header().Set("Access-Control-Allow-Origin", origin)
		w.Header().Set("Access-Control-Allow-Credentials", "true")
		w.Header().Set("Vary", "Origin")
	}
	w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-CSRF-Token, X-KySignOn-Signature")

	if r.Method == http.MethodOptions {
		if origin != "" && !sameOrigin(origin, s.config.Server.AppURL) {
			http.Error(w, "Origin not allowed", http.StatusForbidden)
			return
		}
		w.WriteHeader(http.StatusOK)
		return
	}

	if isUnsafeMethod(r.Method) && origin != "" && !sameOrigin(origin, s.config.Server.AppURL) {
		s.writeError(w, http.StatusForbidden, "Origin not allowed; use the configured KY_APP_URL")
		return
	}
	if isUnsafeMethod(r.Method) && hasSessionCookie(r) && !csrfExempt(r.URL.Path) && !auth.ValidateCSRF(r) {
		s.writeError(w, http.StatusForbidden, "Invalid CSRF token")
		return
	}
	if r.Body != nil {
		r.Body = http.MaxBytesReader(w, r.Body, 1<<20)
	}

	if !s.config.SSO.Enabled && r.URL.Path == "/api/sso/kysignon/sync" {
		_, managed, err := s.store.InstallerConfiguration(r.Context())
		if err != nil {
			s.writeError(w, 503, "Directory unavailable")
			return
		}
		if !managed {
			s.writeError(w, 404, "SSO is disabled")
			return
		}
	}
	if !s.config.SSO.Enabled && strings.HasPrefix(r.URL.Path, "/saml/") {
		s.writeError(w, http.StatusNotFound, "SSO is disabled")
		return
	}

	// Retired SCIM namespace.
	if strings.HasPrefix(r.URL.Path, "/scim/v2") {
		s.writeError(w, http.StatusNotFound, "SCIM is not available in KyYard")
		return
	}

	s.mux.ServeHTTP(w, r)
}

func isUnsafeMethod(method string) bool {
	return method != http.MethodGet && method != http.MethodHead && method != http.MethodOptions
}

func hasSessionCookie(r *http.Request) bool {
	cookie, err := r.Cookie(auth.SessionCookieName)
	return err == nil && cookie.Value != ""
}

func csrfExempt(path string) bool {
	return path == "/api/auth/login" || strings.HasPrefix(path, "/api/auth/mfa/") || path == "/api/sso/kysignon/sync" || path == "/api/installer/directory"
}

func sameOrigin(origin, appURL string) bool {
	a, err := url.Parse(appURL)
	if err != nil || a.Scheme == "" || a.Host == "" {
		return false
	}
	o, err := url.Parse(origin)
	return err == nil && o.User == nil && o.Path == "" && o.RawQuery == "" && !o.ForceQuery && o.Fragment == "" && o.Scheme == a.Scheme && o.Host == a.Host
}

func (s *Server) writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func (s *Server) writeError(w http.ResponseWriter, status int, message string) {
	s.writeJSON(w, status, map[string]string{"error": message})
}

// writeUnavailable answers a request the store could not serve; the client keeps its session.
func (s *Server) writeUnavailable(w http.ResponseWriter, err error) {
	log.Printf("[API] store unavailable: %v", err)
	w.Header().Set("Retry-After", "5")
	s.writeJSON(w, http.StatusServiceUnavailable, map[string]string{"error": "KyYard is temporarily unavailable; try again", "code": "unavailable"})
}
