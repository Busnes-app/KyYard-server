package api

import (
	"errors"
	"fmt"
	"log"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/agent/protocol"
	"github.com/Busnes-app/kyyard-server/internal/auth"
	"github.com/Busnes-app/kyyard-server/internal/crypto"
	"github.com/Busnes-app/kyyard-server/internal/permissions"
	"github.com/Busnes-app/kyyard-server/internal/store"
)

const (
	// defaultLogTail is what a request gets when it names no history: enough to see what a
	// container is doing now without waiting for a long log to arrive.
	defaultLogTail = 200
	// maxLogLineBytes bounds one line. A container that prints megabytes without a newline
	// must not become a line this server is still assembling; past it the line is split and
	// the split is reported.
	maxLogLineBytes = 64 << 10
	// maxLogSearchBytes bounds the filter. It is a plain substring, matched here rather than
	// at the runtime, because the runtime has no such filter and the bound on what is read
	// must not depend on how many lines happen to match.
	maxLogSearchBytes = 200
	// accessRecheck is both the keepalive for an idle follow -- a quiet container is the
	// common case, and whatever sits between the browser and this server must not drop it --
	// and how often a stream asks again whether its reader may still have it.
	accessRecheck = 25 * time.Second
	// historyBudget and followBudget match the agent's own budgets for the two shapes, so the
	// response deadline is the one the design chose. deadlineSlack is how far ahead of now
	// each write pushes it, bounded by the budget.
	historyBudget = 90 * time.Second
	followBudget  = time.Hour
	deadlineSlack = 2 * accessRecheck
)

// refuseServiceFollow refuses follow=1 for a service principal, before any endpoint lookup: a
// service token reads a bounded slice of a log; an open stream is a session, and a session
// belongs to a person. Reports whether it wrote a response.
func (s *Server) refuseServiceFollow(w http.ResponseWriter, r *http.Request, a store.TenantAccess, follow bool) bool {
	if a.ServiceTokenID == "" || !follow {
		return false
	}
	_ = s.store.Tenancy().DenyService(r.Context(), a, permissions.ContainerLogs, "follow")
	s.tenantError(w, store.ErrForbidden)
	return true
}

// handleContainerLogs streams one container's log, named as the operator sees it and resolved
// to the ID the endpoint last reported.
func (s *Server) handleContainerLogs(w http.ResponseWriter, r *http.Request, a store.TenantAccess) {
	id, err := endpointID(r)
	if err != nil {
		s.tenantError(w, err)
		return
	}
	q, err := parseLogQuery(r)
	if err != nil {
		s.tenantError(w, err)
		return
	}
	if s.refuseServiceFollow(w, r, a, q.follow) {
		return
	}
	if !s.runtimeGate(w, r, a, id, dockerRoute) {
		return
	}
	// Authorization, the audit row, and the resolution of the name the operator used into the
	// container the endpoint last reported, all in one place.
	target, err := s.store.Tenancy().OpenLogTarget(r.Context(), a, id, r.PathValue("container"))
	if err != nil {
		s.tenantError(w, err)
		return
	}
	s.streamLog(w, r, a, id, q, target.Name, protocol.LogRequest{Container: target.ContainerID})
}

// handlePodLogs streams one pod container's log under the same authorization, bounds and
// shapes as a container's. The pod is named, not resolved: the agent reads the pod spec and
// refuses an unnamed container in a pod that runs several.
func (s *Server) handlePodLogs(w http.ResponseWriter, r *http.Request, a store.TenantAccess) {
	id, err := endpointID(r)
	if err != nil {
		s.tenantError(w, err)
		return
	}
	pod := protocol.PodTarget{Namespace: r.PathValue("namespace"), Name: r.PathValue("pod"), Container: r.URL.Query().Get("container")}
	if pod.Validate() != nil {
		s.tenantError(w, store.ErrInvalid)
		return
	}
	q, err := parseLogQuery(r)
	if err != nil {
		s.tenantError(w, err)
		return
	}
	if s.refuseServiceFollow(w, r, a, q.follow) {
		return
	}
	ep, err := s.store.Tenancy().ReadEndpoint(r.Context(), a, id)
	if err != nil {
		s.tenantError(w, err)
		return
	}
	if ep.Runtime != protocol.RuntimeKubernetes {
		s.tenantError(w, store.ErrRuntimeUnsupported)
		return
	}
	if !slices.Contains(ep.Capabilities, protocol.CapabilityPodLogs) {
		s.writeError(w, http.StatusNotImplemented, "Upgrade the cluster agent to read pod logs")
		return
	}
	if err := s.store.Tenancy().OpenPodLogTarget(r.Context(), a, id, pod); err != nil {
		s.tenantError(w, err)
		return
	}
	name := pod.Namespace + "/" + pod.Name
	if pod.Container != "" {
		name += "/" + pod.Container
	}
	s.streamLog(w, r, a, id, q, name, protocol.LogRequest{Pod: &pod})
}

// logQuery is a log request's options, bounded at the boundary.
type logQuery struct {
	search                       string
	since                        time.Time
	tail                         int
	timestamps, follow, download bool
}

func parseLogQuery(r *http.Request) (logQuery, error) {
	v := r.URL.Query()
	q := logQuery{search: v.Get("search"), tail: defaultLogTail, timestamps: v.Get("timestamps") == "1", follow: v.Get("follow") == "1", download: v.Get("download") == "1"}
	if len(q.search) > maxLogSearchBytes {
		return q, store.ErrInvalid
	}
	since, err := parseSince(v.Get("since"))
	if err != nil {
		return q, store.ErrInvalid
	}
	q.since = since
	if raw := v.Get("tail"); raw != "" {
		n, convErr := strconv.Atoi(raw)
		if convErr != nil || n < 1 || n > protocol.MaxLogTail {
			return q, store.ErrInvalid
		}
		q.tail = n
	}
	// A download is a file, and a file has an end. Asking for both says nothing coherent.
	if q.follow && q.download {
		return q, store.ErrInvalid
	}
	return q, nil
}

// streamLog opens the stream on the endpoint and serves it: history, or history followed by
// whatever arrives next. The body is never stored and never interpreted -- it is the
// application's own output, forwarded as text.
//
// Every bound is explicit and reported when it bites: the request ends at
// protocol.MaxLogLines or protocol.MaxLogBytes with a line saying so, a reader that cannot
// keep up gets a gap marker naming the bytes dropped rather than a log that looks continuous,
// and an endpoint serves only so many streams at once.
func (s *Server) streamLog(w http.ResponseWriter, r *http.Request, a store.TenantAccess, id string, q logQuery, name string, request protocol.LogRequest) {
	stream, refusal := s.logs.open(id, a.Principal(), a.OrganizationID)
	if refusal != "" {
		s.writeError(w, http.StatusTooManyRequests, refusal)
		return
	}
	defer s.logs.release(stream)
	request.Stream, request.Tail, request.Since, request.Timestamps, request.Follow = stream.id, q.tail, q.since, q.timestamps, q.follow
	if !s.agents.deliver(id, envelope(protocol.TypeLogOpen, request)) {
		s.writeError(w, http.StatusConflict, "The endpoint is not connected")
		return
	}
	// The agent stops reading the host when the reader goes, however the reader goes.
	defer s.agents.deliver(id, envelope(protocol.TypeLogCancel, protocol.LogCancel{Stream: stream.id}))

	out := newLogWriter(w, q.follow, q.download, name)
	out.head(budgetFor(q.follow))
	ticker := time.NewTicker(accessRecheck)
	defer ticker.Stop()
	for {
		select {
		case <-r.Context().Done():
			return
		case <-ticker.C:
			// Authorization is not a thing that was true once. A membership taken away, a
			// role narrowed, an account disabled or a session ended between one chunk and the
			// next must end the stream; the event-driven closes are the fast path and this is
			// the backstop for anything not wired to one.
			if err := s.recheckLogAccess(r, a, id); err != nil {
				out.notice(logRecheckNotice(err))
				return
			}
			if out.expired() {
				out.notice("this stream reached its time limit; open it again to carry on watching")
				return
			}
			out.keepalive()
		case chunk := <-stream.chunks:
			out.gap(stream.gap())
			if done := out.write(chunk.Data, q.search); done {
				return
			}
		case <-stream.done:
			// Drain what arrived before the end: a short log finishes before the reader has
			// looked, and losing it would make a container that printed once look silent.
			for {
				select {
				case chunk := <-stream.chunks:
					out.gap(stream.gap())
					if done := out.write(chunk.Data, q.search); done {
						return
					}
					continue
				default:
				}
				break
			}
			out.gap(stream.gap())
			out.end(stream.end.Load())
			return
		}
	}
}

// parseSince reads either an instant or an age. An operator types "10m" far more often than an
// RFC 3339 timestamp, and a UI sends the timestamp.
func parseSince(raw string) (time.Time, error) {
	if raw == "" {
		return time.Time{}, nil
	}
	if d, err := time.ParseDuration(raw); err == nil {
		if d <= 0 {
			return time.Time{}, fmt.Errorf("a negative age")
		}
		return time.Now().UTC().Add(-d), nil
	}
	t, err := time.Parse(time.RFC3339, raw)
	if err != nil {
		return time.Time{}, err
	}
	return t.UTC(), nil
}

// logWriter turns chunks into lines and lines into a response, in whichever shape the caller
// asked for, while counting what it has spent against the request's bounds.
type logWriter struct {
	w        http.ResponseWriter
	flusher  http.Flusher
	follow   bool
	download bool
	name     string
	token    string
	budget   time.Duration
	deadline time.Time
	pending  strings.Builder
	afterCR  bool
	lines    int
	bytes    int
	wroteAny bool
}

func newLogWriter(w http.ResponseWriter, follow, download bool, name string) *logWriter {
	f, _ := w.(http.Flusher)
	return &logWriter{w: w, flusher: f, follow: follow, download: download, name: name, token: crypto.RandomHex(8)}
}

// budgetFor is how long this shape of request may take, matched to the agent's own budget for
// it, so the deadline that ends a stream is the one the design chose rather than a timeout
// sized for a request that answers in a moment.
func budgetFor(follow bool) time.Duration {
	if follow {
		return followBudget
	}
	return historyBudget
}

// extend pushes the response deadline out. It is called on every write for a following stream,
// so a live stream stays alive, and it is bounded: the request's own budget ends it.
func (l *logWriter) extend() {
	if l.deadline.IsZero() {
		l.deadline = time.Now().Add(l.budget)
	}
	next := time.Now().Add(deadlineSlack)
	if next.After(l.deadline) {
		next = l.deadline
	}
	_ = http.NewResponseController(l.w).SetWriteDeadline(next)
}

// head writes the response head and gives the response a deadline of its own. The server's
// WriteTimeout is an absolute deadline for a whole response, and it is sized for a request
// that answers: a stream that runs to the agent's budget would be severed by it mid-log, with
// none of the markers this handler promises ever reaching the reader.
func (l *logWriter) head(budget time.Duration) {
	l.budget = budget
	l.extend()
	h := l.w.Header()
	h.Set("Cache-Control", "no-store")
	// The marker token is minted per request and announced here. A container can print
	// anything, including a line shaped like one of this server's notices, so what
	// distinguishes them is a token the container could not have known.
	h.Set("X-KyYard-Notice-Token", l.token)
	// Whatever sits between the browser and here must not hold a stream back waiting for a
	// buffer to fill; a log arrives when it arrives.
	h.Set("X-Accel-Buffering", "no")
	switch {
	case l.follow:
		h.Set("Content-Type", "text/event-stream")
	case l.download:
		h.Set("Content-Type", "text/plain; charset=utf-8")
		h.Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", downloadName(l.name)))
	default:
		h.Set("Content-Type", "text/plain; charset=utf-8")
	}
	l.w.WriteHeader(http.StatusOK)
	l.flush()
}

// write takes a chunk, emits whatever complete lines it completes, and reports whether the
// request has spent its budget.
func (l *logWriter) write(data, search string) (done bool) {
	for len(data) > 0 {
		// A chunk can end between the CR and the LF of one break; the pairing has to survive
		// the boundary or a blank line appears that the container never printed.
		if l.afterCR {
			l.afterCR = false
			if data[0] == '\n' {
				data = data[1:]
				continue
			}
		}
		// A bare carriage return ends a line too. The event-stream grammar says so -- a CR
		// left inside a payload would end the data field and let container output introduce
		// its own fields, including the one this server reserves for saying something -- and
		// a progress bar produces the same corruption by accident.
		cut := strings.IndexAny(data, "\n\r")
		if cut < 0 {
			l.pending.WriteString(data)
			if l.pending.Len() >= maxLogLineBytes {
				line := l.pending.String()
				l.pending.Reset()
				l.notice(fmt.Sprintf("a line longer than %d bytes was split", maxLogLineBytes))
				return l.emit(line, search)
			}
			return false
		}
		line, ended := data[:cut], data[cut]
		data = data[cut+1:]
		// CRLF is one break, not two -- but LF LF is two, and dropping the second would eat
		// every blank line the container printed, including from a download, which is meant
		// to be the log as it was written.
		if ended == '\r' {
			if len(data) > 0 && data[0] == '\n' {
				data = data[1:]
			} else {
				l.afterCR = true
			}
		}
		if l.pending.Len() > 0 {
			l.pending.WriteString(line)
			line = l.pending.String()
			l.pending.Reset()
		}
		if l.emit(line, search) {
			return true
		}
	}
	return false
}

// emit writes one line if it matches the filter, and reports whether the bounds are spent.
// The bounds count every line read rather than only the ones that matched: what a request may
// cost must not depend on how much of the log happens to be interesting.
func (l *logWriter) emit(line, search string) (done bool) {
	l.lines++
	l.bytes += len(line) + 1
	if search == "" || strings.Contains(strings.ToLower(line), strings.ToLower(search)) {
		l.line(line)
	}
	if l.lines >= protocol.MaxLogLines || l.bytes >= protocol.MaxLogBytes {
		l.notice(fmt.Sprintf("this request reached its limit of %d lines or %d bytes; ask for a narrower window to see more", protocol.MaxLogLines, protocol.MaxLogBytes))
		return true
	}
	return false
}

func (l *logWriter) line(text string) {
	l.wroteAny = true
	// Nothing the container printed may end this server's line. Whatever survived the split
	// is text, not framing.
	text = strings.NewReplacer("\r", "", "\n", "").Replace(text)
	if l.follow {
		fmt.Fprintf(l.w, "data: %s\n\n", text)
	} else {
		fmt.Fprintf(l.w, "%s\n", text)
	}
	l.flush()
}

// gap reports bytes that were dropped between what came before and what comes next. A reader
// is told about the hole; it is never shown a log that looks continuous when it is not.
func (l *logWriter) gap(dropped int64) {
	if dropped > 0 {
		l.notice(fmt.Sprintf("%d bytes were dropped here because this reader was not keeping up", dropped))
	}
}

// notice is this server speaking rather than the container. It is marked as such in both
// shapes, so nothing the control plane says can be mistaken for something the application
// printed.
func (l *logWriter) notice(text string) {
	// The token makes the difference real rather than conventional: a container can print a
	// line that looks like a notice, but not one carrying a token minted for this request and
	// sent in a header the container never sees.
	if l.follow {
		fmt.Fprintf(l.w, "event: notice\ndata: [%s] %s\n\n", l.token, text)
	} else {
		fmt.Fprintf(l.w, "--- kyyard %s: %s ---\n", l.token, text)
	}
	l.flush()
}

// keepalive runs on every recheck tick. It refreshes the response deadline whether or not it
// has anything to send: a request whose endpoint has gone quiet is still a request this server
// means to answer, and letting the deadline lapse would cut it off before it could say why.
func (l *logWriter) keepalive() {
	l.extend()
	if l.follow {
		fmt.Fprint(l.w, ": keepalive\n\n")
		l.flush()
	}
}

// end closes the response, flushing a last partial line and saying why the stream stopped.
func (l *logWriter) end(closed *protocol.LogClose) {
	if l.pending.Len() > 0 {
		l.line(l.pending.String())
		l.pending.Reset()
	}
	switch {
	case closed != nil && closed.Failed:
		l.notice("the stream ended: " + closed.Reason)
	case l.follow:
		l.notice("the stream ended")
	}
}

func (l *logWriter) flush() {
	l.extend()
	if l.flusher != nil {
		l.flusher.Flush()
	}
}

// expired reports whether this request has spent its budget. A following stream ends on its
// own rather than living as long as a browser tab stays open.
func (l *logWriter) expired() bool {
	return !l.deadline.IsZero() && time.Now().After(l.deadline)
}

// downloadName is a filename a browser will accept, built from the container name rather than
// from anything a caller typed.
func downloadName(name string) string {
	safe := strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_' || r == '.' {
			return r
		}
		return '-'
	}, name)
	if safe == "" {
		safe = "container"
	}
	return fmt.Sprintf("%s-%s.log", safe, time.Now().UTC().Format("20060102-150405"))
}

// logRecheckNotice is what the reader is told when a recheck ends the stream. Either way the
// stream ends (it fails closed), but only a definite refusal says the access was withdrawn.
func logRecheckNotice(err error) string {
	if errors.Is(err, errAccessWithdrawn) {
		return "your access to this log was withdrawn"
	}
	log.Printf("[API] log stream access check failed: %v", err)
	return "KyYard is temporarily unavailable, so this stream stopped; open it again in a moment"
}

// errAccessWithdrawn is an access recheck's definite refusal. Any other recheck error is the
// store not answering: the caller still stops, but must not say the access was taken away.
var errAccessWithdrawn = errors.New("access withdrawn")

// recheckLogAccess asks again whether this reader may hold this stream: the caller must still
// authenticate, and its membership or token must still carry container.logs on this endpoint.
// Neither is something that was settled when the stream opened.
func (s *Server) recheckLogAccess(r *http.Request, a store.TenantAccess, endpointID string) error {
	if err := s.recheckAuthenticated(r, a); err != nil {
		return err
	}
	err := s.store.Tenancy().StillAllowed(r.Context(), a, permissions.ContainerLogs, endpointID)
	if errors.Is(err, store.ErrForbidden) {
		return errAccessWithdrawn
	}
	return err
}

// stillAuthenticated reports whether the request that started long-running work still
// authenticates; any failure, the store's included, is a no. It writes nothing.
func (s *Server) stillAuthenticated(r *http.Request, a store.TenantAccess) bool {
	return s.recheckAuthenticated(r, a) == nil
}

// recheckAuthenticated re-authenticates the request that started long-running work: the session
// for a user, the same live bearer for a service token. A definite refusal is errAccessWithdrawn.
func (s *Server) recheckAuthenticated(r *http.Request, a store.TenantAccess) error {
	if a.ServiceTokenID == "" {
		_, _, err := s.sessions.AuthenticateRequest(r)
		if err != nil && (auth.SignedOut(err) || errors.Is(err, auth.ErrPasswordChangeRequired)) {
			return errAccessWithdrawn
		}
		return err
	}
	token, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return errAccessWithdrawn
	}
	var tok *store.ServiceToken
	var err error
	if token = strings.TrimSpace(token); strings.HasPrefix(token, store.AgentTokenPrefix) {
		tok, err = s.store.Tenancy().LookupAgentToken(r.Context(), token, time.Now())
	} else {
		tok, err = s.store.Tenancy().LookupServiceToken(r.Context(), token)
	}
	switch {
	case errors.Is(err, store.ErrForbidden):
		return errAccessWithdrawn
	case err != nil:
		return err
	case tok.ID != a.ServiceTokenID:
		return errAccessWithdrawn
	}
	return nil
}
