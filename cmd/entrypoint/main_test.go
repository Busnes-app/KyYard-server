package main

import (
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

// fakeEnv is getenv over a map; a missing key is unset.
func fakeEnv(m map[string]string) func(string) (string, bool) {
	return func(k string) (string, bool) { v, ok := m[k]; return v, ok }
}

type recorder struct {
	calls []string
	fail  map[string]bool // checks that fail
}

func (r *recorder) probe(groups []int, checks ...string) bool {
	ok := true
	for _, c := range checks {
		ok = ok && !r.fail[c]
	}
	r.calls = append(r.calls, "probe "+groupString(groups)+" "+strings.Join(checks, " "))
	return ok
}

func groupString(groups []int) string {
	s := make([]string, len(groups))
	for i, g := range groups {
		s[i] = strconv.Itoa(g)
	}
	return strings.Join(s, ",")
}

func (r *recorder) own(uid int, dirs ...string) {
	r.calls = append(r.calls, "own "+strconv.Itoa(uid)+" "+strings.Join(dirs, " "))
}

// socketAt makes a listening Unix socket in a short temp dir (socket paths are limited).
func socketAt(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "ep")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { os.RemoveAll(dir) })
	path := filepath.Join(dir, "d.sock")
	l, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	return path
}

func TestDecide(t *testing.T) {
	gid := strconv.Itoa(os.Getgid()) // a socket we make has our gid
	sock := socketAt(t)
	notSock := filepath.Join(t.TempDir(), "plain")
	if err := os.WriteFile(notSock, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	ca := filepath.Join(t.TempDir(), "ca.crt")
	if err := os.WriteFile(ca, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	missingCA := filepath.Join(t.TempDir(), "none.crt")

	for _, tc := range []struct {
		name     string
		sock     *string // nil: unset
		ca       string
		fail     []string
		asKyyard bool
		groups   string
		calls    []string
	}{
		{name: "no socket", sock: ptr(""), ca: missingCA, asKyyard: true, groups: "10001",
			calls: []string{"own 10001 DATA /b", "probe 10001 wDATA"}},
		{name: "path is not a socket", sock: &notSock, ca: missingCA, asKyyard: true, groups: "10001",
			calls: []string{"own 10001 DATA /b", "probe 10001 wDATA"}},
		{name: "socket joins its group", sock: &sock, ca: missingCA, asKyyard: true, groups: "10001," + gid,
			calls: []string{"probe 10001," + gid + " w" + sock, "own 10001 DATA /b", "probe 10001," + gid + " wDATA"}},
		{name: "socket and CA", sock: &sock, ca: ca, asKyyard: true, groups: "10001," + gid,
			calls: []string{"probe 10001," + gid + " w" + sock + " r" + ca, "own 10001 DATA /b", "probe 10001," + gid + " wDATA"}},
		{name: "unusable socket keeps root", sock: &sock, ca: missingCA, fail: []string{"w" + sock},
			calls: []string{"probe 10001," + gid + " w" + sock, "own 0 DATA /b"}},
		{name: "unreadable CA keeps root", sock: ptr(""), ca: ca, fail: []string{"r" + ca},
			calls: []string{"probe 10001 r" + ca, "own 0 DATA /b"}},
		{name: "unwritable data hands it back to root", sock: ptr(""), ca: missingCA, fail: []string{"wDATA"},
			calls: []string{"own 10001 DATA /b", "probe 10001 wDATA", "own 0 DATA /b"}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			data := filepath.Join(t.TempDir(), "made", "data")
			env := map[string]string{"KY_DATA_DIR": data, "KY_BACKUP_DIR": "/b"}
			if tc.sock != nil {
				env["KY_DOCKER_SOCKET"] = *tc.sock
			}
			caPath = tc.ca
			r := &recorder{fail: map[string]bool{}}
			for _, f := range tc.fail {
				r.fail[strings.ReplaceAll(f, "DATA", data)] = true
			}
			as, groups, err := decide(fakeEnv(env), r.probe, r.own)
			if err != nil {
				t.Fatal(err)
			}
			if fi, err := os.Stat(data); err != nil || !fi.IsDir() {
				t.Fatalf("data directory not made: %v", err)
			}
			want := make([]string, len(tc.calls))
			for i, c := range tc.calls {
				want[i] = strings.ReplaceAll(c, "DATA", data)
			}
			if as != tc.asKyyard || groupString(groups) != tc.groups || !slices.Equal(r.calls, want) {
				t.Fatalf("got %v %v %q, want %v %v %q", as, groups, r.calls, tc.asKyyard, tc.groups, want)
			}
		})
	}
}

func TestDecideDefaults(t *testing.T) {
	// Unset KY_DOCKER_SOCKET means /var/run/docker.sock (checked when the host has one) and an
	// unset KY_BACKUP_DIR passes an empty directory, which own skips.
	caPath = filepath.Join(t.TempDir(), "none.crt")
	r := &recorder{fail: map[string]bool{}}
	data := t.TempDir()
	if _, _, err := decide(fakeEnv(map[string]string{"KY_DATA_DIR": data}), r.probe, r.own); err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(r.calls, "|")
	_, sockErr := os.Stat("/var/run/docker.sock")
	if !strings.Contains(joined, "own 10001 "+data+" |") || (sockErr == nil) != strings.Contains(joined, " w/var/run/docker.sock") {
		t.Fatalf("defaults: %q", r.calls)
	}
}

func TestDecideRefusesFileAsDataDir(t *testing.T) {
	f := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	r := &recorder{}
	if _, _, err := decide(fakeEnv(map[string]string{"KY_DATA_DIR": f, "KY_DOCKER_SOCKET": ""}), r.probe, r.own); err == nil || len(r.calls) != 0 {
		t.Fatalf("a file as data directory: err %v, calls %q", err, r.calls)
	}
}

func TestOwnChangesLinksNotTargets(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	must(t, os.WriteFile(filepath.Join(outside, "secret"), nil, 0o600))
	data := filepath.Join(root, "data")
	must(t, os.MkdirAll(filepath.Join(data, "sub"), 0o755))
	must(t, os.WriteFile(filepath.Join(data, "sub", "key"), nil, 0o600))
	must(t, os.Symlink(outside, filepath.Join(data, "dirlink")))
	must(t, os.Symlink(filepath.Join(outside, "secret"), filepath.Join(data, "filelink")))
	must(t, os.Symlink(outside, filepath.Join(root, "linked-dir")))

	var got []string
	lchown = func(p string, uid, gid int) error {
		if uid != gid {
			t.Errorf("chown %s to %d:%d", p, uid, gid)
		}
		got = append(got, strings.TrimPrefix(p, root))
		return nil
	}
	t.Cleanup(func() { lchown = os.Lchown })

	other := os.Getuid() + 1
	own(other, data, "", filepath.Join(root, "missing"), filepath.Join(data, "sub", "key"), filepath.Join(root, "linked-dir"))
	want := []string{"/data", "/data/dirlink", "/data/filelink", "/data/sub", "/data/sub/key", "/linked-dir"}
	if !slices.Equal(got, want) {
		t.Fatalf("chowned %q, want %q", got, want)
	}

	got = nil
	own(os.Getuid(), data)
	if len(got) != 0 {
		t.Fatalf("chowned files already owned: %q", got)
	}
}

func TestProbe(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root passes every access check")
	}
	dir := t.TempDir()
	readable := filepath.Join(dir, "r")
	closed := filepath.Join(dir, "closed")
	must(t, os.WriteFile(readable, nil, 0o400))
	must(t, os.WriteFile(closed, nil, 0))
	for _, tc := range []struct {
		checks []string
		want   int
	}{
		{nil, 0},
		{[]string{"r" + readable, "w" + dir}, 0},
		{[]string{"w" + readable}, 1},
		{[]string{"r" + readable, "r" + closed}, 1},
		{[]string{"r" + filepath.Join(dir, "missing")}, 1},
		{[]string{"r"}, 1},
	} {
		if got := probe(tc.checks); got != tc.want {
			t.Errorf("probe(%q) = %d, want %d", tc.checks, got, tc.want)
		}
	}
}

func TestWithHome(t *testing.T) {
	got := withHome([]string{"HOME=/root", "HOMER=x", "PATH=/bin"}, "/nonexistent")
	if !slices.Equal(got, []string{"HOMER=x", "PATH=/bin", "HOME=/nonexistent"}) {
		t.Fatalf("%q", got)
	}
}

func ptr(s string) *string { return &s }

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}
