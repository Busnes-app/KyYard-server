package docker_test

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/agent/protocol"
	"github.com/Busnes-app/kyyard-server/internal/runtime/docker"
)

// The container identifier arrives in a request body and is concatenated into a URL addressed
// to the host's root-equivalent socket. It must name a container and nothing else: no extra
// path segment, no query, whatever the caller sent.
func TestAContainerIdentifierCannotShapeTheURL(t *testing.T) {
	t.Parallel()
	var paths, queries []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// The escaped form is what went on the wire and what a router sees; URL.Path has
		// already had %2F turned back into a separator by the time a handler reads it.
		paths = append(paths, r.URL.EscapedPath())
		queries = append(queries, r.URL.RawQuery)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Image":"sha256:abc","State":{"Status":"running"}}`))
	}))
	defer srv.Close()
	c := docker.NewHTTP(srv.Client(), srv.URL)
	// An identifier that is not a container name is refused before anything is sent: the
	// agent checks the grammar itself rather than trusting the control plane to have done it.
	if outcome, detail := c.Operate(context.Background(), protocol.Command{
		Action:    protocol.ActionRestart,
		Container: "c1/../../images/json?all=1#x",
	}); outcome != protocol.OutcomeDenied || len(paths) != 0 {
		t.Fatalf("a shaping identifier was answered %s %q after %d requests", outcome, detail, len(paths))
	}
	// Escaping is the second layer, and it holds for every identifier the grammar does admit.
	c.Operate(context.Background(), protocol.Command{Action: protocol.ActionRestart, Container: "web.api_2-x"})
	if len(paths) == 0 {
		t.Fatal("the adapter made no request")
	}
	for i, p := range paths {
		cut := strings.Index(p, "/containers/")
		if cut < 0 {
			t.Fatalf("request %d left the containers route: %q", i, p)
		}
		rest := p[cut+len("/containers/"):]
		// One segment for the container, one for the verb, and nothing else.
		if segments := strings.Split(rest, "/"); len(segments) != 2 {
			t.Fatalf("request %d addressed %q, which is not one container and one action", i, p)
		}
		if queries[i] != "" && queries[i] != "t=10" {
			t.Fatalf("request %d carried a query the caller chose: %q", i, queries[i])
		}
	}
}

// Removal refuses a running container rather than forcing it, refuses when something still
// depends on it, and never takes the data with it.
func TestRemovalRefusesRatherThanForces(t *testing.T) {
	t.Parallel()
	var methods, paths, queries []string
	state := "running"
	conflict := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		methods = append(methods, r.Method)
		paths = append(paths, r.URL.EscapedPath())
		queries = append(queries, r.URL.RawQuery)
		if r.Method == http.MethodDelete {
			if conflict {
				w.WriteHeader(http.StatusConflict)
				return
			}
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"Image":"sha256:abc","State":{"Status":"` + state + `"},"Mounts":[{"Name":"data","Type":"volume"}]}`))
	}))
	defer srv.Close()
	c := docker.NewHTTP(srv.Client(), srv.URL)
	cmd := protocol.Command{Action: protocol.ActionRemove, Container: "web", Expects: protocol.Expectation{State: "running"}}

	outcome, detail := c.Operate(context.Background(), cmd)
	if outcome != protocol.OutcomeDenied || !strings.Contains(detail, "stop it first") {
		t.Fatalf("a running container was not refused: %s %q", outcome, detail)
	}
	for _, m := range methods {
		if m == http.MethodDelete {
			t.Fatal("a running container was deleted")
		}
	}

	state = "exited"
	cmd.Expects.State = "exited"
	conflict = true
	if outcome, detail := c.Operate(context.Background(), cmd); outcome != protocol.OutcomeDenied || !strings.Contains(detail, "depends on") {
		t.Fatalf("a dependency conflict was not reported as a refusal: %s %q", outcome, detail)
	}

	conflict = false
	methods, queries = nil, nil
	if outcome, detail := c.Operate(context.Background(), cmd); outcome != protocol.OutcomeSucceeded {
		t.Fatalf("a stopped container was not removed: %s %q", outcome, detail)
	}
	for i, m := range methods {
		if m == http.MethodDelete && queries[i] != "" {
			// v=1 would take named volumes with it. Destroying data is a separate action
			// with its own confirmation, so this request carries no options at all.
			t.Fatalf("the delete carried options the caller never asked for: %q", queries[i])
		}
	}
}

// A stop or restart asks for the container's own grace, never cut short, and its call waits out
// that grace before it counts as timed out: a database given two minutes to shut down is not
// killed early, and its stop is reported as it ended.
func TestStopKeepsTheContainersGrace(t *testing.T) {
	t.Parallel()
	for name, c := range map[string]struct {
		stopTimeout string
		want        string
	}{
		"unset":     {"null", "t=10"},
		"shorter":   {"3", "t=3"},
		"zero":      {"0", "t=0"},
		"two min":   {"120", "t=120"},
		"over edit": {"7200", "t=3600"},
		"forever":   {"-1", "t=3600"},
	} {
		for _, action := range []string{protocol.ActionStop, protocol.ActionRestart} {
			var query string
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.Method == http.MethodPost {
					query = r.URL.RawQuery
					w.WriteHeader(http.StatusNoContent)
					return
				}
				_, _ = w.Write([]byte(`{"Image":"sha256:abc","Config":{"StopTimeout":` + c.stopTimeout + `},"State":{"Status":"running"}}`))
			}))
			outcome, _ := docker.NewHTTP(srv.Client(), srv.URL).Operate(context.Background(), protocol.Command{Action: action, Container: "web"})
			srv.Close()
			if outcome != protocol.OutcomeSucceeded || query != c.want {
				t.Errorf("%s %s: %s with %q, want %q", name, action, outcome, query, c.want)
			}
		}
	}
	// A daemon answering after the margin but within grace plus margin is an answer.
	for stopTimeout, want := range map[string]string{"0": protocol.OutcomeTimedOut, "1": protocol.OutcomeSucceeded} {
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method == http.MethodPost {
				time.Sleep(300 * time.Millisecond)
				w.WriteHeader(http.StatusNoContent)
				return
			}
			_, _ = w.Write([]byte(`{"Image":"sha256:abc","Config":{"StopTimeout":` + stopTimeout + `},"State":{"Status":"running"}}`))
		}))
		outcome, _ := docker.NewHTTP(srv.Client(), srv.URL).OperateMarginFor(100*time.Millisecond).Operate(context.Background(), protocol.Command{Action: protocol.ActionStop, Container: "web"})
		srv.Close()
		if outcome != want {
			t.Errorf("StopTimeout %s answered after the margin: %s, want %s", stopTimeout, outcome, want)
		}
	}
}
