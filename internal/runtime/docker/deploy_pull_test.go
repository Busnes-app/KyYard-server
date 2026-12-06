package docker_test

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/Busnes-app/kyyard-server/internal/agent/protocol"
)

func pulledService(reference string) protocol.DeploymentService {
	s := webService()
	s.ImageID, s.Pull = "", &protocol.ImagePull{Reference: reference + "@" + pullDigest, Digest: pullDigest, Tag: reference + ":1.2"}
	return s
}

func TestDeployPullsThePinnedDigest(t *testing.T) {
	t.Parallel()
	f := newFakeDeployEngine(t)
	f.newStates = []string{healthy}
	req := request(pulledService("ghcr.io/org/app"))
	// "a?" puts a '/' in the standard alphabet; the daemon decodes URL-safe and would drop it.
	req.Registries = map[string]protocol.RegistryAuth{"ghcr.io": {Username: "u", Secret: "a?"}}
	res := f.client().Deploy(context.Background(), req, func() {})
	if res.Outcome != protocol.OutcomeSucceeded {
		t.Fatalf("outcome: %+v", res)
	}
	inspect := "GET /images/" + url.PathEscape("ghcr.io/org/app@"+pullDigest) + "/json"
	// The tag moves only after the digest is verified, and before any container is touched.
	want := []string{"GET /info", "GET /containers/" + oldID + "/json", "GET /images/" + oldImage + "/json", "POST /images/create", inspect, "POST /images/" + newImage + "/tag", "GET /containers/" + oldID + "/json", "POST /containers/" + oldID + "/rename", "POST /containers/create", "POST /containers/" + oldID + "/stop", "POST /containers/" + newID + "/start", "GET /containers/" + newID + "/json", "GET /containers/" + newID + "/json", "DELETE /containers/" + oldID}
	if got := f.steps(); strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("call order:\n got %v\nwant %v", got, want)
	}
	if q, _ := url.ParseQuery(f.calls[3].Query); len(q) != 2 || q.Get("fromImage") != "ghcr.io/org/app" || q.Get("tag") != pullDigest {
		t.Fatalf("pull query: %q", f.calls[3].Query)
	}
	if q, _ := url.ParseQuery(f.calls[5].Query); len(q) != 2 || q.Get("repo") != "ghcr.io/org/app" || q.Get("tag") != "1.2" {
		t.Fatalf("tag query: %q", f.calls[5].Query)
	}
	raw, err := base64.URLEncoding.DecodeString(f.pullAuth[0])
	if err != nil || string(raw) != `{"username":"u","password":"a?","serveraddress":"ghcr.io"}` {
		t.Fatalf("X-Registry-Auth: %q %v", raw, err)
	}
	var body struct{ Image string }
	if err := json.Unmarshal([]byte(f.calls[8].Body), &body); err != nil || body.Image != "ghcr.io/org/app:1.2@"+pullDigest {
		t.Fatalf("create body image: %q %v", body.Image, err)
	}
	steps := []string{}
	for _, s := range res.Steps {
		steps = append(steps, s.Step)
	}
	if strings.Join(steps, ",") != "precondition,pull,recheck,rename,create,stop,start,remove" {
		t.Fatalf("steps: %v", steps)
	}
	if len(res.Services) != 1 || res.Services[0].ImageID != newImage || res.Services[0].ImageDigest != pullDigest {
		t.Fatalf("identity: %+v", res.Services)
	}
	if err := res.Validate(); err != nil {
		t.Fatal(err)
	}

	// A digest-pinned spec reference has no tag to move.
	f = newFakeDeployEngine(t)
	anon := pulledService("ghcr.io/org/app")
	anon.Pull.Tag = ""
	if res := f.client().Deploy(context.Background(), request(anon), func() {}); res.Outcome != protocol.OutcomeSucceeded || len(f.pullAuth) != 1 || f.pullAuth[0] != "" {
		t.Fatalf("anonymous pull: %+v auth=%q", res, f.pullAuth)
	}
	created, ok := f.call("POST", "/containers/create")
	if !ok || json.Unmarshal([]byte(created.Body), &body) != nil || body.Image != "ghcr.io/org/app@"+pullDigest {
		t.Fatalf("digest-pinned creation: %s", created.Body)
	}
	for _, c := range f.steps() {
		if strings.HasSuffix(c, "/tag") {
			t.Fatalf("tagged without a tag: %v", f.steps())
		}
	}
}

// The daemon reports a Docker Hub image under its short name; the digest must still be byte-equal.
func TestDeployPullVerifiesDockerHubSpelling(t *testing.T) {
	t.Parallel()
	for name, tc := range map[string]struct {
		digests []string
		outcome string
	}{
		"short name":       {[]string{"alpine@" + pullDigest}, protocol.OutcomeSucceeded},
		"full name":        {[]string{"docker.io/library/alpine@" + pullDigest}, protocol.OutcomeSucceeded},
		"index host":       {[]string{"index.docker.io/library/alpine@" + pullDigest}, protocol.OutcomeSucceeded},
		"other repository": {[]string{"other/repo@" + pullDigest}, protocol.OutcomeFailed},
		"other digest":     {[]string{"alpine@sha256:" + strings.Repeat("b", 64)}, protocol.OutcomeFailed},
		"no digests":       {nil, protocol.OutcomeFailed},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeDeployEngine(t)
			f.pulled = map[string]any{"Id": newImage, "RepoDigests": tc.digests}
			res := f.client().Deploy(context.Background(), request(pulledService("docker.io/library/alpine")), func() {})
			if res.Outcome != tc.outcome {
				t.Fatalf("%+v", res)
			}
			if tc.outcome == protocol.OutcomeFailed && (res.Steps[1].Step != protocol.StepPull || res.Steps[1].Code != "pull_digest_mismatch") {
				t.Fatalf("pull step: %+v", res.Steps[1])
			}
		})
	}
}

// A failed pull ends the run before any container is touched, with a fixed detail: the daemon's
// text and the credential never reach the result.
func TestDeployPullFailuresTouchNothing(t *testing.T) {
	t.Parallel()
	const daemonText = "daemon-text-canary"
	for name, tc := range map[string]struct {
		mutate func(*fakeDeployEngine)
		detail string
	}{
		"401": {func(f *fakeDeployEngine) { f.pullStatus, f.pullBody = 401, daemonText }, "pull_unauthorized"},
		"403": {func(f *fakeDeployEngine) { f.pullStatus, f.pullBody = 403, daemonText }, "pull_unauthorized"},
		"404": {func(f *fakeDeployEngine) { f.pullStatus, f.pullBody = 404, daemonText }, "pull_not_found"},
		"500": {func(f *fakeDeployEngine) { f.pullStatus, f.pullBody = 500, daemonText }, "pull_failed"},
		"stream error": {func(f *fakeDeployEngine) {
			f.pullBody = `{"status":"Pulling"}` + "\n" + `{"error":"` + daemonText + `"}` + "\n"
		}, "pull_failed"},
		"mismatch":    {func(f *fakeDeployEngine) { f.pulled["RepoDigests"] = []string{daemonText + "@" + pullDigest} }, "pull_digest_mismatch"},
		"id shape":    {func(f *fakeDeployEngine) { f.pulled["Id"] = "abc" }, "pull_digest_mismatch"},
		"inspect 404": {func(f *fakeDeployEngine) { f.pulledStatus = 404 }, "runtime_status: 404"},
		"inspect 500": {func(f *fakeDeployEngine) { f.pulledStatus = 500 }, "runtime_status: 500"},
		"tag 500":     {func(f *fakeDeployEngine) { f.tagStatus = 500 }, "pull_failed"},
		"tag 404":     {func(f *fakeDeployEngine) { f.tagStatus = 404 }, "pull_failed"},
		// A line past the per-line bound ends the scan with an error, never a success.
		"stream cut": {func(f *fakeDeployEngine) { f.pullBody = `{"status":"` + strings.Repeat("x", 1<<20+1) + `"}` + "\n" }, "runtime_error"},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeDeployEngine(t)
			tc.mutate(f)
			req := request(pulledService("ghcr.io/org/app"))
			req.Registries = map[string]protocol.RegistryAuth{"ghcr.io": {Username: "user-canary", Secret: "secret-canary"}}
			res := f.client().Deploy(context.Background(), req, func() {})
			if res.Outcome != protocol.OutcomeFailed || res.Steps[1].Step != protocol.StepPull || res.Steps[1].Outcome != protocol.OutcomeFailed || stepText(res.Steps[1]) != tc.detail || len(res.Services) != 0 {
				t.Fatalf("%+v", res)
			}
			for _, s := range res.Steps[2:] {
				if s.Outcome != protocol.OutcomeSkipped {
					t.Fatalf("later step ran: %+v", s)
				}
			}
			for _, c := range f.steps() {
				if !strings.HasPrefix(c, "GET ") && c != "POST /images/create" && c != "POST /images/"+newImage+"/tag" {
					t.Fatalf("a container was touched: %v", f.steps())
				}
			}
			raw, _ := json.Marshal(res)
			for _, leak := range []string{daemonText, "user-canary", "secret-canary", f.pullAuth[0]} {
				if strings.Contains(string(raw), leak) {
					t.Fatalf("%q reached the result: %s", leak, raw)
				}
			}
			if err := res.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// All pulls run before any replacement: a second service's refused pull leaves the first
// service's container untouched although its own pull succeeded.
func TestDeploySecondPullFailureTouchesNothing(t *testing.T) {
	t.Parallel()
	f := newFakeDeployEngine(t)
	f.pullStatusFor = map[string]int{"ghcr.io/org/db": 401}
	db := pulledService("ghcr.io/org/db")
	db.Name, db.ContainerName, db.Replaces.ContainerID, db.Ports = "db", "shop-db-1", otherOldID, nil
	res := f.client().Deploy(context.Background(), request(pulledService("ghcr.io/org/app"), db), func() {})
	if res.Outcome != protocol.OutcomeFailed || res.Code != protocol.ResultStepFailed || res.Steps[3].Code != "pull_unauthorized" || len(res.Services) != 0 {
		t.Fatalf("%+v", res)
	}
	for _, c := range f.steps() {
		if !strings.HasPrefix(c, "GET ") && c != "POST /images/create" && c != "POST /images/"+newImage+"/tag" {
			t.Fatalf("a container was touched: %v", f.steps())
		}
	}
	got := []string{}
	for _, s := range res.Steps {
		got = append(got, s.Service+" "+s.Step+" "+s.Outcome)
	}
	if strings.Join(got[:4], ",") != "web precondition succeeded,web pull succeeded,db precondition succeeded,db pull failed" || len(got) != 16 {
		t.Fatalf("steps: %v", got)
	}
}

// A pull that could not get callBudget inside the pull phase is refused before it is sent. The
// phase does not reserve a replacement per service: two services get the same window as one.
func TestDeployPullRefusedWithoutTimeToReplace(t *testing.T) {
	t.Parallel()
	const replace = 2*30*time.Second + 4*20*time.Second // replaceBudget
	for name, tc := range map[string]struct {
		services []protocol.DeploymentService
		left     time.Duration
	}{
		"one service":  {[]protocol.DeploymentService{pulledService("ghcr.io/org/app")}, replace + 10*time.Second},
		"two services": {[]protocol.DeploymentService{pulledService("ghcr.io/org/app"), webService()}, replace + 10*time.Second},
	} {
		t.Run(name, func(t *testing.T) {
			f := newFakeDeployEngine(t)
			if len(tc.services) == 2 {
				tc.services[1].Name, tc.services[1].ContainerName, tc.services[1].Replaces.ContainerID, tc.services[1].Ports = "db", "shop-db-1", otherOldID, nil
			}
			req := request(tc.services...)
			req.Deadline = time.Now().Add(tc.left)
			res := f.client().Deploy(context.Background(), req, func() {})
			if res.Outcome != protocol.OutcomeTimedOut || res.Steps[1].Step != protocol.StepPull || res.Steps[1].Outcome != protocol.OutcomeTimedOut || res.Steps[1].Code != "deadline" {
				t.Fatalf("%+v", res)
			}
			for _, c := range f.steps() {
				if !strings.HasPrefix(c, "GET ") {
					t.Fatalf("pulled or touched a container: %v", f.steps())
				}
			}
		})
	}
}
