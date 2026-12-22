package api

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/agent/protocol"
	"github.com/Busnes-app/kyyard-server/internal/store"
	"github.com/coder/websocket"
	"github.com/google/uuid"
)

const (
	// frameBudget bounds one frame handler and the offline write; a frame this recent also
	// counts as proof of life when a duplicate is probed.
	frameBudget       = 10 * time.Second
	agentHeartbeat    = 30 * time.Second
	agentReadTimeout  = 3 * agentHeartbeat // three missed heartbeats mark the endpoint offline
	agentFrameLimit   = 4 << 20
	preAuthFrameLimit = 16 << 10
	maxControlPayload = 64 << 10
	handshakeTimeout  = 10 * time.Second
)

// agentConn is one live socket. The registry holds at most one per endpoint.
type agentConn struct {
	nonce []byte
	// session names this connection in the store: the endpoint row while it holds the endpoint,
	// and every command and deployment handed to it. ready is set once the endpoint row names
	// it; until then it holds the slot but is not connected and takes no frames.
	session        string
	ready          atomic.Bool
	endpointID     string
	organizationID string
	environmentID  string
	fingerprint    string // the key that authenticated this session
	runtime        string // docker or kubernetes, fixed at enrollment
	ip             string
	conn           *websocket.Conn
	send           chan protocol.Envelope
	queueMu        sync.Mutex
	ended          bool // set by markOffline before its writes; enqueue then refuses
	closed         chan struct{}
	closeOnce      sync.Once
	reason         string
	lastFrame      atomic.Int64 // unix nanoseconds of the last frame the reader delivered
	carriedMu      sync.Mutex
	carried        map[string]struct{} // command IDs this socket took and has not answered
	lastMetrics    time.Time           // last metrics frame handed to the store; loop goroutine only
	skewRaised     bool                // generation_rejected raised this session; loop goroutine only
}

// enqueue queues e unless the connection has ended or its queue is full, and says whether it
// did. markOffline sets ended under the same lock before any of its writes, so a frame for work
// named on this connection is either queued before those writes, which then abandon the work,
// or refused.
func (c *agentConn) enqueue(e protocol.Envelope) bool {
	c.queueMu.Lock()
	defer c.queueMu.Unlock()
	if c.ended {
		return false
	}
	select {
	case c.send <- e:
		return true
	default:
		return false
	}
}

func (c *agentConn) end() {
	c.queueMu.Lock()
	c.ended = true
	c.queueMu.Unlock()
}

func (c *agentConn) carry(id string) {
	c.carriedMu.Lock()
	defer c.carriedMu.Unlock()
	if c.carried == nil {
		c.carried = map[string]struct{}{}
	}
	c.carried[id] = struct{}{}
}

func (c *agentConn) answered(id string) {
	c.carriedMu.Lock()
	defer c.carriedMu.Unlock()
	delete(c.carried, id)
}

// unanswered takes the commands this socket carried and never answered.
func (c *agentConn) unanswered() []string {
	c.carriedMu.Lock()
	defer c.carriedMu.Unlock()
	ids := make([]string, 0, len(c.carried))
	for id := range c.carried {
		ids = append(ids, id)
	}
	c.carried = nil
	return ids
}

// carriedRetry is how long a socket's end waits before settling its unanswered commands again.
var carriedRetry = 10 * time.Second

// retryWait sleeps carriedRetry, waking early and reporting false once the server is stopping.
func (s *Server) retryWait() bool {
	for until := time.Now().Add(carriedRetry); time.Now().Before(until); {
		if s.stopping.Load() {
			return false
		}
		time.Sleep(min(100*time.Millisecond, time.Until(until)))
	}
	return !s.stopping.Load()
}

// settleCarried settles ids unknown, each within frameBudget, and returns those the store refused.
func (s *Server) settleCarried(ctx context.Context, endpointID string, ids []string) []string {
	var left []string
	for _, id := range ids {
		wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), frameBudget)
		if err := s.store.Tenancy().SettleCommand(wctx, endpointID, id, protocol.OutcomeUnknown, store.AbandonedDetail); err != nil {
			left = append(left, id)
		}
		cancel()
	}
	return left
}

// alive pings the socket with a short deadline; a peer that cannot answer is not a competitor.
// alive tells a dropped peer from a busy one. A frame delivered inside the handler budget
// proves the socket lived moments ago even though the reader, blocked handing that frame to
// the loop, cannot answer a ping; otherwise the ping decides.
func (c *agentConn) alive(ctx context.Context) bool {
	if c.conn == nil {
		return false
	}
	if time.Since(time.Unix(0, c.lastFrame.Load())) < frameBudget {
		return true
	}
	pctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	return c.conn.Ping(pctx) == nil
}

func (c *agentConn) close(reason string) {
	c.closeOnce.Do(func() {
		c.reason = reason
		close(c.closed)
	})
}

// agentRegistry refuses a second connection for an endpoint and lets tenant handlers reach a
// live socket to close it (revocation) or notify it (approval) in the same request.
type agentRegistry struct {
	mu    sync.Mutex
	conns map[string]*agentConn
	// claims serializes, per endpoint, a connection's "do I still hold the slot?" with its claim
	// write (Server.claimEndpoint). One mutex per endpoint that ever connected, kept for the
	// life of the process: endpoints are enrolled identities, so the map stays small.
	claims map[string]*sync.Mutex
}

// lockClaim takes the endpoint's claim lock and returns its unlock.
func (r *agentRegistry) lockClaim(id string) (unlock func()) {
	r.mu.Lock()
	if r.claims == nil {
		r.claims = map[string]*sync.Mutex{}
	}
	m := r.claims[id]
	if m == nil {
		m = &sync.Mutex{}
		r.claims[id] = m
	}
	r.mu.Unlock()
	m.Lock()
	return m.Unlock
}

// holds reports whether c still holds its endpoint's slot.
func (r *agentRegistry) holds(c *agentConn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.conns[c.endpointID] == c
}

// add registers c, or returns the incumbent socket that already holds the endpoint.
func (r *agentRegistry) add(c *agentConn) (incumbent *agentConn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conns == nil {
		r.conns = map[string]*agentConn{}
	}
	if live, ok := r.conns[c.endpointID]; ok {
		return live
	}
	r.conns[c.endpointID] = c
	return nil
}

// replace hands the endpoint from old to c in one step, so old's unwind never sees the slot
// empty and marks a live endpoint offline. It fails when a third socket took the slot. old is
// marked ended in the same step (lock order: registry, then the connection's queue), so it
// refuses frames from here on rather than until its loop reaches markOffline.
func (r *agentRegistry) replace(old, c *agentConn) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if cur := r.conns[c.endpointID]; cur != old && cur != nil {
		return false
	}
	if old != nil {
		old.end()
	}
	r.conns[c.endpointID] = c
	return true
}

func (r *agentRegistry) remove(c *agentConn) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.conns[c.endpointID] == c {
		delete(r.conns, c.endpointID)
	}
}

func (r *agentRegistry) closeEndpoint(id, reason string) {
	r.mu.Lock()
	c := r.conns[id]
	r.mu.Unlock()
	if c != nil {
		c.close(reason)
	}
}

// live is the endpoint's connection once it is ready; the caller holds r.mu.
func (r *agentRegistry) live(id string) *agentConn {
	if c := r.conns[id]; c != nil && c.ready.Load() {
		return c
	}
	return nil
}

func (r *agentRegistry) notify(id string, e protocol.Envelope) {
	r.mu.Lock()
	c := r.live(id)
	r.mu.Unlock()
	if c != nil {
		select {
		case c.send <- e:
		default:
		}
	}
}

// deliver queues a frame for one endpoint and says whether it was taken. It is for frames the
// store does not track (log requests, inventory refreshes); tracked work goes through
// Server.handOffDeployment and Server.handOffCommand, which name the connection first.
func (r *agentRegistry) deliver(id string, e protocol.Envelope) bool {
	c := r.connection(id, "")
	return c != nil && c.enqueue(e)
}

// connection is the endpoint's live connection, nil when there is none. A non-empty command ID
// is recorded on that connection while the registry lock is held, the lock replace and remove
// take too, so whichever socket carried it settles it when that socket ends, even with a
// successor holding the endpoint by then.
func (r *agentRegistry) connection(id, command string) *agentConn {
	r.mu.Lock()
	defer r.mu.Unlock()
	c := r.live(id)
	if c != nil && command != "" {
		c.carry(command)
	}
	return c
}

func (r *agentRegistry) closeAll(reason string) {
	r.mu.Lock()
	conns := make([]*agentConn, 0, len(r.conns))
	for _, c := range r.conns {
		conns = append(conns, c)
	}
	r.mu.Unlock()
	for _, c := range conns {
		c.close(reason)
	}
}

// Connected reports whether an endpoint holds a live socket that has claimed it in the store;
// tests and status screens use it.
func (s *Server) Connected(endpointID string) bool {
	s.agents.mu.Lock()
	defer s.agents.mu.Unlock()
	return s.agents.live(endpointID) != nil
}

func envelope(typ string, payload any) protocol.Envelope {
	raw, _ := json.Marshal(payload)
	return protocol.Envelope{V: protocol.Version, Type: typ, Payload: raw}
}

// handleAgentConnect runs the handshake from docs/agent-protocol.md section 2, then serves the
// socket until heartbeat timeout, revocation, shutdown or the agent leaves. It never trusts the
// agent's claim about state: state comes from the store at connect and again on every frame that
// needs it.
func (s *Server) handleAgentConnect(w http.ResponseWriter, r *http.Request) {
	s.agentConnect(w, r, "agent-connect:"+s.limitIP(r))
}

// The listener selects the budget; request headers cannot opt into the private one.
func (s *Server) agentConnect(w http.ResponseWriter, r *http.Request, limitKey string) {
	if !s.allowAttempt(limitKey, 20, time.Minute) {
		s.writeError(w, http.StatusTooManyRequests, "Too many connection attempts")
		return
	}
	agentNonce, err := protocol.AgentNonce(r.URL.Query())
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "Bad agent nonce")
		return
	}
	instanceFP, err := protocol.InstanceFP(r.URL.Query())
	if err != nil {
		s.writeError(w, http.StatusBadRequest, "Bad instance fingerprint")
		return
	}
	conn, err := websocket.Accept(w, r, &websocket.AcceptOptions{CompressionMode: websocket.CompressionDisabled})
	if err != nil {
		return
	}
	// Only a small auth frame is legitimate before the handshake; the full limit waits for it.
	conn.SetReadLimit(preAuthFrameLimit)
	ctx, cancel := context.WithCancel(r.Context())
	defer cancel()

	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		_ = conn.CloseNow()
		return
	}
	identity, closeReason := s.agentHandshake(ctx, conn, r, nonce, agentNonce, instanceFP)
	if identity == nil {
		conn.Close(websocket.StatusPolicyViolation, closeReason)
		return
	}
	conn.SetReadLimit(agentFrameLimit)
	c := &agentConn{nonce: nonce, session: uuid.NewString(), endpointID: identity.Endpoint.ID, organizationID: identity.Endpoint.OrganizationID, environmentID: identity.Endpoint.EnvironmentID, fingerprint: identity.Fingerprint, runtime: identity.Endpoint.Runtime, ip: s.requestIP(r), conn: conn, send: make(chan protocol.Envelope, 8), closed: make(chan struct{})}
	if incumbent := s.agents.add(c); incumbent != nil {
		// The incumbent may be a socket the network dropped without a FIN: the agent gives up
		// after two heartbeats and redials before the server's three-heartbeat timeout. Probe
		// it; a dead incumbent is evicted, audited, and the newcomer admitted with no event.
		if !incumbent.alive(ctx) {
			// A stream was opened against the session being displaced, and the successor has
			// never heard of it: nothing will ever arrive on it again. Ending it here is what
			// keeps every socket transition closing the endpoint's readers exactly once --
			// the loser's unwind must not do it, because by then the successor's own readers
			// would go with them.
			s.logs.closeEndpointStreams(c.endpointID, "the endpoint reconnected")
			if s.agents.replace(incumbent, c) {
				incumbent.close(protocol.CloseTimeout)
				_ = s.store.Tenancy().RecordAgentConnect(ctx, &identity.Endpoint, incumbent.ip, "failure", "evicted: unanswering socket displaced by "+s.requestIP(r))
				goto admitted
			}
		}
		// A second live socket is the signature of a copied identity volume: audit it, raise
		// an operator-facing event naming both parties (the refused one is usually the real
		// host, the holder is the one to doubt), and block rotation until someone looks.
		_ = s.store.Tenancy().RecordAgentConnect(ctx, &identity.Endpoint, s.requestIP(r), "denied", "")
		_ = s.store.Tenancy().RecordEndpointEvent(ctx, &identity.Endpoint, "high", "duplicate_connection", "refused "+s.requestIP(r)+"; live socket held from "+incumbent.ip)
		conn.Close(websocket.StatusPolicyViolation, protocol.CloseDuplicate)
		return
	}
admitted:
	defer s.execs.closeAgent(c)
	defer s.inspections.closeAgent(c)
	defer s.configurations.closeAgent(c)
	// Every way out ends the session the same way: slot freed, endpoint offline, work in
	// flight unknown -- unless a successor already holds the endpoint.
	defer s.markOffline(ctx, c)
	if s.stopping.Load() {
		conn.Close(websocket.StatusGoingAway, protocol.CloseShutdown)
		return
	}
	// The endpoint row names this connection before it counts as connected or takes any work,
	// so a predecessor's late end, which writes only under its own session, cannot mark it
	// offline or abandon what it carries. A store that cannot take the claim ends the
	// connection like any other store failure: the agent redials, and the slot is freed with
	// nothing written, since the row still names the predecessor.
	held, err := s.claimEndpoint(ctx, c)
	if err != nil {
		log.Printf("agent %s: could not record the connection: %v", c.endpointID, err)
		conn.Close(websocket.StatusTryAgainLater, protocol.CloseProtocol)
		return
	}
	if !held {
		// Evicted before it claimed: the successor owns the row, and this connection writes nothing.
		conn.Close(websocket.StatusPolicyViolation, protocol.CloseTimeout)
		return
	}
	_ = s.store.Tenancy().RecordAgentConnect(ctx, &identity.Endpoint, s.requestIP(r), "success", "")
	if err := s.writeFrame(ctx, conn, envelope(protocol.TypeHello, protocol.Hello{State: identity.Endpoint.State, HeartbeatSeconds: int(agentHeartbeat / time.Second)})); err != nil {
		return
	}
	s.serveAgent(ctx, c, identity.Endpoint.State == "pending")
}

func (s *Server) agentHandshake(ctx context.Context, conn *websocket.Conn, r *http.Request, nonce, agentNonce []byte, instanceFP string) (*store.AgentIdentity, string) {
	hctx, cancel := context.WithTimeout(ctx, handshakeTimeout)
	defer cancel()
	// Signed for the host the agent dialed, as the agent's auth is: a proxy must keep Host. An
	// agent older than the proof sends no nonce and ignores the proof, so it gets none.
	// Pre-upgrade remote agents omit instance_fp and pin legacyInstanceFingerprint; upgraded
	// agents always pass their pinned fingerprint via instance_fp. Answer with the legacy
	// Ed25519 challenge when instance_fp is omitted or matches legacyInstanceFingerprint so
	// existing agents reconnect seamlessly across a server-only upgrade; upgraded agents
	// pinning the hybridsig fingerprint receive the ML-DSA-65 + Ed25519 hybridsig challenge.
	legacyFP := s.legacyInstanceFingerprint()
	useLegacy := legacyFP != "" && (instanceFP == "" || instanceFP == legacyFP)
	fp := s.instanceFingerprint()
	if useLegacy {
		fp = legacyFP
	}
	ch := protocol.Challenge{Nonce: nonce, InstanceFingerprint: fp, Versions: []int{protocol.Version}}
	if len(s.config.Security.InstanceKey) == ed25519.SeedSize && agentNonce != nil {
		if useLegacy {
			ch = protocol.SignChallenge(ed25519.NewKeyFromSeed(s.config.Security.InstanceKey), nonce, agentNonce, r.Host)
		} else if _, hybridPriv, err := protocol.DeriveInstanceHybridKey(s.config.Security.InstanceKey); err == nil {
			ch = protocol.SignChallenge(hybridPriv, nonce, agentNonce, r.Host)
		}
	}
	if err := s.writeFrame(hctx, conn, envelope(protocol.TypeChallenge, ch)); err != nil {
		return nil, protocol.CloseProtocol
	}
	frame, err := readFrame(hctx, conn)
	if err != nil || frame.Type != protocol.TypeAuth {
		return nil, protocol.CloseProtocol
	}
	var auth protocol.Auth
	if err := json.Unmarshal(frame.Payload, &auth); err != nil || auth.EndpointID == "" || len(auth.EndpointID) > 64 {
		return nil, protocol.CloseProtocol
	}
	if auth.Version != protocol.Version {
		return nil, protocol.CloseIncompatible
	}
	if len(auth.Fingerprint) != 64 {
		return nil, protocol.CloseProtocol
	}
	identity, err := s.store.Tenancy().AgentIdentity(hctx, auth.EndpointID, auth.Fingerprint)
	if err != nil {
		if errors.Is(err, store.ErrForbidden) {
			if e, readErr := s.store.Tenancy().ReadEndpointRaw(hctx, auth.EndpointID); readErr == nil {
				_ = s.store.Tenancy().RecordAgentConnect(hctx, e, s.requestIP(r), "denied", "")
			}
		}
		return nil, agentStoreCloseReason(err)
	}
	if identity.Endpoint.State == "revoked" || identity.Endpoint.State == "expired" {
		_ = s.store.Tenancy().RecordAgentConnect(hctx, &identity.Endpoint, s.requestIP(r), "denied", "")
		return nil, protocol.CloseRevoked
	}
	if !protocol.VerifyAuth(identity.PublicKey, auth.EndpointID, nonce, r.Host, auth.Version, auth.Signature) {
		_ = s.store.Tenancy().RecordAgentConnect(hctx, &identity.Endpoint, s.requestIP(r), "denied", "")
		return nil, protocol.CloseRevoked
	}
	return identity, ""
}

// Store outages fail closed for this connection, but must not revoke the identity.
func agentStoreCloseReason(err error) string {
	switch {
	case errors.Is(err, store.ErrKeyRetired):
		return protocol.CloseKeyRetired
	case errors.Is(err, store.ErrKeyPendingReview):
		return protocol.CloseKeyPending
	case errors.Is(err, store.ErrForbidden), errors.Is(err, store.ErrNotFound):
		return protocol.CloseRevoked
	default:
		return protocol.CloseProtocol
	}
}

// serveAgent pumps frames both ways. A pending endpoint may only refresh facts and wait for
// enrollment.approved; approved, active and offline endpoints get heartbeats and inventory.
func (s *Server) serveAgent(ctx context.Context, c *agentConn, pending bool) {
	ts := s.store.Tenancy()
	frames := make(chan protocol.Envelope)
	readErr := make(chan error, 1)
	go func() {
		for {
			f, err := readFrame(ctx, c.conn)
			if err != nil {
				readErr <- err
				return
			}
			c.lastFrame.Store(time.Now().UnixNano())
			select {
			case frames <- f:
			case <-ctx.Done():
				return
			}
		}
	}()
	timer := time.NewTimer(agentReadTimeout)
	defer timer.Stop()
	helloSeen := false
	for {
		select {
		case <-c.closed:
			code := websocket.StatusPolicyViolation
			if c.reason == protocol.CloseShutdown {
				code = websocket.StatusGoingAway
			}
			c.conn.Close(code, c.reason)
			return
		case e := <-c.send:
			if err := s.writeFrame(ctx, c.conn, e); err != nil {
				return
			}
		case <-timer.C:
			c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseTimeout)
			return
		case <-readErr:
			return
		case f := <-frames:
			if !timer.Stop() {
				<-timer.C
			}
			timer.Reset(agentReadTimeout)
			if s.handleAgentFrame(ctx, ts, c, f, pending, &helloSeen) {
				return
			}
		}
	}
}

// claimEndpoint writes c's session on the endpoint row while c still holds the registry slot,
// and only then makes c ready. The check and the write run under the endpoint's claim lock: a
// connection evicted before it claims finds the slot gone and writes nothing (held false), and
// one evicted while it writes finishes before its successor, whose own claim waits for the lock
// and lands last. KyYard runs as one process, so an in-process lock is enough.
func (s *Server) claimEndpoint(ctx context.Context, c *agentConn) (held bool, err error) {
	if s.beforeClaim != nil {
		s.beforeClaim(c.endpointID)
	}
	unlock := s.agents.lockClaim(c.endpointID)
	defer unlock()
	if !s.agents.holds(c) {
		return false, nil
	}
	if err := s.store.Tenancy().ClaimEndpointSession(ctx, c.endpointID, c.session); err != nil {
		return true, err
	}
	c.ready.Store(true)
	return true, nil
}

// errNotSent is tracked work named on a connection whose queue then refused the frame: the
// connection had ended or its queue was full. The caller fails the record.
var errNotSent = errors.New("the frame could not be queued")

// handOffDeployment sends an applying deployment's frame to the endpoint's live connection. The
// connection's session is written on the row first, in one statement that holds only while the
// endpoint row still names that session, and the frame is queued after. The connection's end
// marks itself ended before it abandons what carries its session, so either the row was named
// in time to be abandoned, or the queue refuses the frame. store.ErrEndpointOffline: no
// connection, or the endpoint row names another one; nothing was named or sent. errNotSent:
// not queued. Either way the caller fails the row.
func (s *Server) handOffDeployment(ctx context.Context, endpointID, id string, e protocol.Envelope) error {
	c := s.agents.connection(endpointID, "")
	if c == nil {
		return store.ErrEndpointOffline
	}
	named, err := s.store.Tenancy().MarkDeploymentDispatched(ctx, id, c.session)
	return s.queueNamed(c, id, e, named, err)
}

// handOffCommand is handOffDeployment for a command row. A carried command (one a result frame
// settles) is also recorded on the connection (agentRegistry.connection) and taken off it again
// when it is not sent; a direct command is settled from deployment.result and is not carried.
func (s *Server) handOffCommand(ctx context.Context, endpointID, id string, e protocol.Envelope, carried bool) error {
	carry := ""
	if carried {
		carry = id
	}
	c := s.agents.connection(endpointID, carry)
	if c == nil {
		return store.ErrEndpointOffline
	}
	named, err := s.store.Tenancy().MarkCommandDispatched(ctx, id, c.session)
	err = s.queueNamed(c, id, e, named, err)
	if err != nil && carried {
		c.answered(id)
	}
	return err
}

// writeUnsent answers tracked work that was not sent: 409 endpoint_offline when no connection
// held the endpoint, else 409 deployment_not_sent with message.
func (s *Server) writeUnsent(w http.ResponseWriter, err error, message string) {
	if errors.Is(err, store.ErrEndpointOffline) {
		s.tenantError(w, store.ErrEndpointOffline)
		return
	}
	s.writeJSON(w, http.StatusConflict, map[string]string{"error": message, "code": "deployment_not_sent"})
}

// queueNamed queues the frame of work the store named on c (named), or says why it did not.
func (s *Server) queueNamed(c *agentConn, id string, e protocol.Envelope, named bool, err error) error {
	if err != nil {
		// Whether the name landed is unknown; the frame is not sent, and the caller fails the row.
		log.Printf("agent %s: naming the connection on %s: %v", c.endpointID, id, err)
		return errNotSent
	}
	if !named {
		return store.ErrEndpointOffline
	}
	if s.handOffStep != nil {
		s.handOffStep(c.endpointID, "named")
	}
	if !c.enqueue(e) {
		return errNotSent
	}
	if s.handOffStep != nil {
		s.handOffStep(c.endpointID, "queued")
	}
	return nil
}

// markOffline ends a session: the slot is freed first so a reconnecting agent never waits on
// the writer lock and reads as its own duplicate. The offline and abandon writes carry this
// connection's session, so a late write cannot demote a live successor or abandon its work.
// The detached context is bounded.
func (s *Server) markOffline(ctx context.Context, c *agentConn) {
	s.agents.remove(c)
	// From here on no frame is queued on this connection (enqueue), so work named on it after
	// the writes below is refused and failed by its sender rather than left in flight.
	c.end()
	// What this socket carried and never answered cannot be answered by a successor, which never
	// heard of it: settle it unknown here.
	if ids := c.unanswered(); len(ids) > 0 {
		if left := s.settleCarried(ctx, c.endpointID, ids); len(left) > 0 && !s.stopping.Load() {
			// The store refused: keep trying, so a slow database cannot leave them in flight
			// while a successor holds the endpoint. The worker is detached work WaitDetached
			// joins, and it stops at shutdown; a restart reconciles whatever is left.
			s.detached.add()
			go func() {
				defer s.detached.done()
				for len(left) > 0 && s.retryWait() {
					left = s.settleCarried(ctx, c.endpointID, left)
				}
			}()
		}
	}
	if !s.Connected(c.endpointID) {
		// A reader waiting on this endpoint is waiting on a socket that has gone. Telling it so
		// is the honest answer; leaving the request open until its own timeout is not. With a
		// successor holding the endpoint -- an evicted socket unwinding, an ordinary flow -- the
		// readers attached to the live session must not be told the endpoint disconnected.
		s.logs.closeEndpointStreams(c.endpointID, "the endpoint disconnected")
	}
	if !c.ready.Load() {
		// It never claimed the endpoint row and was never handed work, so nothing carries its
		// session: there is nothing to mark.
		return
	}
	if s.beforeOfflineWrites != nil {
		if after := s.beforeOfflineWrites(c.endpointID); after != nil {
			defer after()
		}
	}
	// Each write below matches only this connection's session, one statement each, with no
	// check before it: a successor that already claimed the endpoint, and the work it took,
	// are not touched however late these land.
	wctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), frameBudget)
	defer cancel()
	_ = s.store.Tenancy().MarkEndpointOffline(wctx, c.endpointID, c.session)
	// Anything this connection took and never answered is now unknown. The connection ending is
	// not evidence the work did not happen, and nothing is retried on its own.
	if n, err := s.store.Tenancy().AbandonCommands(wctx, c.endpointID, c.session); err == nil && n > 0 {
		log.Printf("agent %s: %d commands left unknown when the connection ended", c.endpointID, n)
	}
	if n, err := s.store.Tenancy().AbandonDeployments(wctx, c.session); err == nil && n > 0 {
		log.Printf("agent %s: %d deployments left unknown when the connection ended", c.endpointID, n)
	}
}

// handleAgentFrame applies one received frame and reports whether the session must end. A
// frame that was received is applied even if the socket drops while we work: the request
// context dies with the connection, and an inventory report or rotation offer must not be
// lost to that race, so store calls run on a detached, bounded context.
func (s *Server) handleAgentFrame(ctx context.Context, ts store.TenancyStore, c *agentConn, f protocol.Envelope, pending bool, helloSeen *bool) bool {
	fctx, fcancel := context.WithTimeout(context.WithoutCancel(ctx), frameBudget)
	defer fcancel()
	// Revocation between frames must not be outrun by a cached state, and neither must the
	// retirement of the key that authenticated this session.
	state, err := ts.EndpointState(fctx, c.endpointID)
	if err != nil {
		c.conn.Close(websocket.StatusPolicyViolation, agentStoreCloseReason(err))
		return true
	}
	if state == "revoked" {
		c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseRevoked)
		return true
	}
	if _, err := ts.AgentIdentity(fctx, c.endpointID, c.fingerprint); err != nil {
		c.conn.Close(websocket.StatusPolicyViolation, agentStoreCloseReason(err))
		return true
	}
	if (f.Type == protocol.TypeInspectionResult && len(f.Payload) > protocol.MaxInspectionFrameBytes) || (f.Type == protocol.TypeConfigurationResult && len(f.Payload) > protocol.MaxConfigurationFrameBytes) {
		s.inspections.closeAgent(c)
		s.configurations.closeAgent(c)
		c.close(protocol.CloseProtocol)
		_ = c.conn.CloseNow()
		return true
	}
	if f.Type == protocol.TypeMetrics && len(f.Payload) > protocol.MaxMetricsBytes {
		if err := s.writeFrame(ctx, c.conn, envelope(protocol.TypeError, map[string]any{"code": "metrics_too_large", "limit_bytes": protocol.MaxMetricsBytes})); err != nil {
			return true
		}
		return false
	}
	if f.Type == protocol.TypeLogChunk && len(f.Payload) > protocol.MaxLogFrameBytes {
		c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
		return true
	}
	if f.Type == protocol.TypeDeploymentResult && len(f.Payload) > protocol.MaxDeploymentResultBytes {
		c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
		return true
	}
	if f.Type != protocol.TypeInventory && f.Type != protocol.TypeLogChunk && f.Type != protocol.TypeDeploymentResult && f.Type != protocol.TypeConfigurationResult && len(f.Payload) > maxControlPayload {
		c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
		return true
	}
	switch f.Type {
	case protocol.TypeHello:
		// One hello per session: a second carries nothing new and must not rewrite the set.
		if *helloSeen {
			return false
		}
		*helloSeen = true
		var hello protocol.Hello
		if protocol.UnmarshalHelloBounded(f.Payload, &hello) != nil {
			return false
		}
		// Stored capabilities gate every handler, so an agent claiming another runtime's
		// capabilities is refused outright rather than recorded.
		if !protocol.CapabilitiesFit(c.runtime, hello.Capabilities) {
			_ = s.writeFrame(ctx, c.conn, envelope(protocol.TypeError, map[string]string{"code": "capability_mismatch", "runtime": c.runtime}))
			c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
			return true
		}
		if !pending {
			if err := ts.SetEndpointCapabilities(fctx, c.endpointID, hello.Capabilities); err != nil {
				log.Printf("agent %s: capabilities: %v", c.endpointID, err)
			}
		}
	case protocol.TypeRotate:
		if pending {
			return false
		}
		var rot protocol.Rotate
		if err := json.Unmarshal(f.Payload, &rot); err != nil {
			c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
			return true
		}
		fp, err := ts.RotateEndpointKey(fctx, c.endpointID, rot.PublicKey, rot.Signature, c.ip)
		reply := protocol.Rotated{Fingerprint: fp}
		switch {
		case errors.Is(err, store.ErrRotationPending):
			reply.Code = "rotation_pending"
		case errors.Is(err, store.ErrRotationBlocked):
			reply.Code = "rotation_blocked"
		case err != nil:
			reply.Code = "rotation_refused"
		}
		if err := s.writeFrame(ctx, c.conn, envelope(protocol.TypeRotate, reply)); err != nil {
			return true
		}
	case protocol.TypeHeartbeat:
		if !pending {
			_ = ts.TouchEndpoint(fctx, c.endpointID)
		}
		if err := s.writeFrame(ctx, c.conn, envelope(protocol.TypeHeartbeat, nil)); err != nil {
			return true
		}
	case protocol.TypeResult:
		if pending {
			return false
		}
		var res protocol.Result
		if err := json.Unmarshal(f.Payload, &res); err != nil || res.ID == "" {
			c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
			return true
		}
		// The first answer wins, and an answer for a command this endpoint was never given
		// changes nothing: the update is scoped to both.
		// The command stays this socket's until its answer is written, so a failed write is
		// still settled unknown when the socket ends.
		if err := ts.SettleCommand(fctx, c.endpointID, res.ID, res.Outcome, res.Detail); err == nil {
			c.answered(res.ID)
		} else {
			// The identifier is server-minted, so anything else is the agent's invention and
			// none of it reaches the line: an agent does not get to write the operator's log.
			id := "an unrecognised id"
			if _, uErr := uuid.Parse(res.ID); uErr == nil {
				id = res.ID
			}
			log.Printf("agent %s: settling command %s: %v", c.endpointID, id, err)
		}
	case protocol.TypeDeploymentResult:
		if pending {
			return false
		}
		var res protocol.DeploymentResult
		if err := json.Unmarshal(f.Payload, &res); err != nil {
			c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
			return true
		}
		err := ts.SettleDeployment(fctx, c.endpointID, res)
		if errors.Is(err, store.ErrNotFound) {
			// Not a deployment row: a direct recreate or run is the other thing a result settles.
			err = ts.SettleDirectCommand(fctx, c.endpointID, res)
		}
		switch {
		case err == nil:
		case errors.Is(err, store.ErrUnreadableResult):
			// The size is already bounded. Closing would only make the agent re-send the same
			// result on reconnect, so drop it; the row stays until the deadline sweep.
			log.Printf("agent %s: dropped an unreadable deployment result", c.endpointID)
		case errors.Is(err, store.ErrNotFound):
			// A row this endpoint may not settle: nothing to report to the agent.
			log.Printf("agent %s: late deployment result ignored: %s", c.endpointID, res.Deployment)
		case errors.Is(err, store.ErrInvalid), errors.Is(err, store.ErrAdoptionChanged):
			// The host may have acted, but not as planned: record that rather than guess.
			if err := ts.RefuseDeploymentResult(fctx, c.endpointID, res.Deployment, "the host's result did not match the plan; inspect the host"); err != nil && !errors.Is(err, store.ErrNotFound) {
				log.Printf("agent %s: refusing deployment %s: store error", c.endpointID, res.Deployment)
			}
		default:
			log.Printf("agent %s: settling deployment %s: store error", c.endpointID, res.Deployment)
		}
	case protocol.TypeInspectionResult:
		var result protocol.InspectionResult
		if pending || len(f.Payload) > protocol.MaxInspectionFrameBytes || execJSON(f.Payload, &result) != nil || result.Request == "" {
			s.inspections.closeAgent(c)
			c.close(protocol.CloseProtocol)
			_ = c.conn.CloseNow()
			return true
		}
		s.inspections.deliver(c, result)
	case protocol.TypeConfigurationResult:
		var result protocol.ConfigurationResult
		if pending || execJSON(f.Payload, &result) != nil || result.Validate() != nil {
			s.configurations.closeAgent(c)
			c.close(protocol.CloseProtocol)
			_ = c.conn.CloseNow()
			return true
		}
		s.configurations.deliver(c, result)
	case protocol.TypeExecReady, protocol.TypeExecOutput, protocol.TypeExecClose:
		if !pending {
			s.handleExecFrame(c, f)
		}
	case protocol.TypeLogChunk:
		if pending {
			return false
		}
		var chunk protocol.LogChunk
		if json.Unmarshal(f.Payload, &chunk) != nil {
			c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
			return true
		}
		// A stream this endpoint was never given addresses nothing: the lookup is scoped to
		// the endpoint, so an agent cannot write into another endpoint's reader.
		stream := s.logs.find(c.endpointID, chunk.Stream)
		if stream == nil {
			return false
		}
		if len(chunk.Data) > protocol.MaxLogChunkBytes {
			// One bad data frame ends one stream. Closing the session instead would turn an
			// agent-side framing slip into an endpoint nobody can manage: this socket carries
			// the heartbeats, the inventory and every command as well.
			stream.finish(&protocol.LogClose{Stream: chunk.Stream, Reason: "the endpoint sent an oversized chunk", Failed: true})
			return false
		}
		stream.deliver(chunk)
	case protocol.TypeLogClose:
		if pending {
			return false
		}
		var end protocol.LogClose
		if json.Unmarshal(f.Payload, &end) != nil {
			c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
			return true
		}
		if stream := s.logs.find(c.endpointID, end.Stream); stream != nil {
			end.Reason = protocol.CleanText(end.Reason, protocol.MaxResultDetailBytes)
			stream.finish(&end)
		}
	case protocol.TypeMetrics:
		if pending {
			return false
		}
		var m protocol.Metrics
		if err := json.Unmarshal(f.Payload, &m); err != nil || store.ValidateSamples(m) != nil {
			c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
			return true
		}
		// Metrics are the first telemetry dropped when storage runs short: cheapest to lose,
		// fastest to grow. The session, its heartbeats and the audit trail continue.
		if p := s.store.Pressure(); p != store.PressureNormal {
			if err := s.writeFrame(ctx, c.conn, envelope(protocol.TypeError, map[string]any{"code": "retention_pressure", "pressure": p.String(), "dropped": "metrics"})); err != nil {
				return true
			}
			return false
		}
		if !c.lastMetrics.IsZero() && time.Since(c.lastMetrics) < store.SampleCadence {
			return false
		}
		c.lastMetrics = time.Now()
		if err := ts.RecordSamples(fctx, c.endpointID, m); err != nil {
			if errors.Is(err, store.ErrSampleBudget) {
				if err := s.writeFrame(ctx, c.conn, envelope(protocol.TypeError, map[string]any{"code": "samples_budget_exhausted", "limit_rows": s.store.SampleCeiling()})); err != nil {
					return true
				}
				return false
			}
			if errors.Is(err, store.ErrInvalid) {
				// A frame the store refuses is a protocol violation: close so the socket cannot
				// become an unbounded write channel of rejected frames.
				c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
				return true
			}
			log.Printf("agent %s: metrics: %v", c.endpointID, err)
		}
	case protocol.TypeInventory:
		if pending {
			return false
		}
		// Inventory goes only when dropping metrics was not enough. Heartbeats and endpoint
		// state still flow, so the fleet stays visible while storage is recovered.
		if s.store.Pressure() == store.PressureStopped {
			if err := s.writeFrame(ctx, c.conn, envelope(protocol.TypeError, map[string]any{"code": "retention_pressure", "pressure": store.PressureStopped.String(), "dropped": "inventory"})); err != nil {
				return true
			}
			return false
		}
		var inv protocol.Snapshot
		if len(f.Payload) > protocol.MaxSnapshotBytes {
			// A data problem, not an availability one: say so and keep the session so
			// heartbeats continue and the endpoint stays visible.
			if err := s.writeFrame(ctx, c.conn, envelope(protocol.TypeError, map[string]any{"code": "snapshot_too_large", "limit_bytes": protocol.MaxSnapshotBytes})); err != nil {
				return true
			}
			return false
		}
		if err := protocol.UnmarshalSnapshotBounded(f.Payload, &inv); err != nil {
			c.conn.Close(websocket.StatusPolicyViolation, protocol.CloseProtocol)
			return true
		}
		// A snapshot of the wrong shape is a data problem like snapshot_too_large: say so and
		// keep the session.
		if err := protocol.CheckRuntimeShape(c.runtime, &inv); err != nil {
			if err := s.writeFrame(ctx, c.conn, envelope(protocol.TypeError, map[string]string{"code": "snapshot_rejected", "runtime": c.runtime})); err != nil {
				return true
			}
			return false
		}
		if inv.ObservedAt.IsZero() {
			inv.ObservedAt = time.Now().UTC()
		}
		// Store the schema-conforming re-encoding, never the agent's bytes.
		protocol.Clamp(&inv)
		body := protocol.Shrink(&inv)
		accepted, err := ts.AcceptInventory(fctx, c.endpointID, inv.Generation, inv.ObservedAt, body)
		if err != nil {
			log.Printf("agent %s: inventory: %v", c.endpointID, err)
		} else if !accepted {
			if inv.Generation > uint64(time.Now().UTC().Add(store.GenerationSkew).Unix()) && !c.skewRaised {
				// Once per session; the store also keeps one unacknowledged event per kind.
				c.skewRaised = true
				if err := ts.RecordEndpointEvent(fctx, &store.Endpoint{ID: c.endpointID, OrganizationID: c.organizationID, EnvironmentID: c.environmentID}, "high", "generation_rejected", "generation is ahead of the server clock"); err != nil {
					log.Printf("agent %s: generation rejection audit: %v", c.endpointID, err)
				}
			}
			log.Printf("agent %s: inventory generation %d not accepted (not newer, or implausible); snapshot ignored", c.endpointID, inv.Generation)
			if err := s.writeFrame(ctx, c.conn, envelope(protocol.TypeError, map[string]any{"code": "generation_rejected", "generation": inv.Generation})); err != nil {
				return true
			}
		}
	default:
		if err := s.writeFrame(ctx, c.conn, envelope(protocol.TypeError, map[string]string{"code": "unsupported_type", "type": f.Type})); err != nil {
			return true
		}
	}
	return false
}

func (s *Server) writeFrame(ctx context.Context, conn *websocket.Conn, e protocol.Envelope) error {
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	wctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	return conn.Write(wctx, websocket.MessageText, raw)
}

func readFrame(ctx context.Context, conn *websocket.Conn) (protocol.Envelope, error) {
	var e protocol.Envelope
	_, raw, err := conn.Read(ctx)
	if err != nil {
		return e, err
	}
	if err := json.Unmarshal(raw, &e); err != nil {
		return e, err
	}
	if e.V != protocol.Version {
		return e, errors.New("unsupported envelope version")
	}
	return e, nil
}
