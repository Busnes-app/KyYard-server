// Command entrypoint is the image's ENTRYPOINT, installed as /app/docker-entrypoint.sh (the
// path the shell script had). Started as root, it gives the kyyard user (uid 10001) the data
// directories and the mounted Docker socket's group, then runs the server as kyyard. If kyyard
// still cannot use the socket, the database CA or the data directory, it keeps root with a
// warning, so an upgrade never stops a working install; with the socket mounted the server is
// host-root-equivalent either way. Started as any other user (--user), it just runs the server.
//
// Each step mirrors the shell script it replaces, which ran on Alpine with su-exec; the
// distroless image has no shell. Health checks, docker exec and the agent never pass through it.
package main

import (
	"errors"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
)

const (
	server    = "/app/kyyard-server"
	kyyard    = 10001                 // uid and gid
	probeName = "kyyard-access-probe" // argv[0] of the access check run as kyyard
	accessR   = 4                     // R_OK
	accessW   = 2                     // W_OK
)

// Variables so tests can run unprivileged.
var (
	caPath = "/etc/kyyard-db-ca.crt"
	lchown = os.Lchown
)

func main() {
	if filepath.Base(os.Args[0]) == probeName {
		os.Exit(probe(os.Args[1:]))
	}
	if os.Geteuid() != 0 {
		fail(execServer(os.Environ()))
	}
	asKyyard, groups, err := decide(os.LookupEnv, probeAsKyyard, own)
	if err != nil {
		fail(err)
	}
	env := os.Environ()
	if asKyyard {
		if err := drop(groups); err != nil {
			fail(err)
		}
		env = withHome(env, "/nonexistent") // su-exec set HOME from kyyard's passwd entry
	}
	fail(execServer(env))
}

// decide runs the root steps: it makes the data directory, works out kyyard's groups, checks
// what kyyard can use and hands the data directories to the user the server will run as.
func decide(getenv func(string) (string, bool), probe func(groups []int, checks ...string) bool,
	own func(uid int, dirs ...string)) (asKyyard bool, groups []int, err error) {
	data, _ := getenv("KY_DATA_DIR")
	if data == "" {
		data = "/data"
	}
	backup, _ := getenv("KY_BACKUP_DIR")
	sock, set := getenv("KY_DOCKER_SOCKET") // set but empty means no socket
	if !set {
		sock = "/var/run/docker.sock"
	}
	if err := os.MkdirAll(data, 0o777); err != nil {
		return false, nil, err
	}

	groups = []int{kyyard}
	isSock := false
	if fi, err := os.Stat(sock); sock != "" && err == nil && fi.Mode().Type() == fs.ModeSocket {
		isSock = true
		// The script read the gid with busybox stat, which does not follow a final symlink.
		li, err := os.Lstat(sock)
		if err != nil {
			return false, nil, err
		}
		if gid := int(li.Sys().(*syscall.Stat_t).Gid); gid != kyyard {
			groups = append(groups, gid)
		}
	}

	checks := []string{}
	if isSock {
		checks = append(checks, "w"+sock)
	}
	if _, err := os.Stat(caPath); err == nil {
		checks = append(checks, "r"+caPath)
	}
	if len(checks) == 0 || probe(groups, checks...) {
		own(kyyard, data, backup)
		if probe(groups, "w"+data) {
			return true, groups, nil
		}
	}
	fmt.Fprintf(os.Stderr, "kyyard: running as root: user kyyard (uid 10001) cannot use %s, %s or %s; see README \"Container user\"\n", data, sock, caPath)
	own(0, data, backup)
	return false, nil, nil
}

// own chowns everything under each directory not already owned by uid to uid:uid. The key
// files must belong to whichever user the server runs as. Symlinks are changed, not followed,
// and errors are skipped, as the script's find ... -exec chown -h did.
func own(uid int, dirs ...string) {
	for _, dir := range dirs {
		if fi, err := os.Stat(dir); dir == "" || err != nil || !fi.IsDir() {
			continue
		}
		_ = filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil // unreadable entry or directory: skip it, keep walking
			}
			if fi, err := d.Info(); err == nil && int(fi.Sys().(*syscall.Stat_t).Uid) != uid {
				_ = lchown(path, uid, uid)
			}
			return nil
		})
	}
}

// probeAsKyyard runs this binary as kyyard with groups to check each "r<path>" or "w<path>".
func probeAsKyyard(groups []int, checks ...string) bool {
	self, err := os.Executable()
	if err != nil {
		return false
	}
	gs := make([]uint32, len(groups))
	for i, g := range groups {
		gs[i] = uint32(g)
	}
	cmd := &exec.Cmd{
		Path:        self,
		Args:        append([]string{probeName}, checks...),
		Env:         []string{},
		Stderr:      os.Stderr,
		SysProcAttr: &syscall.SysProcAttr{Credential: &syscall.Credential{Uid: kyyard, Gid: kyyard, Groups: gs}},
	}
	return cmd.Run() == nil
}

// probe is the child side: 0 when the caller may read or write every path named.
func probe(checks []string) int {
	for _, c := range checks {
		mode := uint32(accessR)
		if c != "" && c[0] == 'w' {
			mode = accessW
		}
		if len(c) < 2 || syscall.Access(c[1:], mode) != nil {
			return 1
		}
	}
	return 0
}

// drop becomes kyyard with groups for good: groups first, then gid, then uid.
func drop(groups []int) error {
	if err := syscall.Setgroups(groups); err != nil {
		return fmt.Errorf("setgroups: %w", err)
	}
	if err := syscall.Setgid(kyyard); err != nil {
		return fmt.Errorf("setgid: %w", err)
	}
	if err := syscall.Setuid(kyyard); err != nil {
		return fmt.Errorf("setuid: %w", err)
	}
	if os.Getuid() != kyyard || os.Geteuid() != kyyard || os.Getgid() != kyyard || os.Getegid() != kyyard ||
		syscall.Setuid(0) == nil {
		return errors.New("did not drop root")
	}
	return nil
}

func withHome(env []string, home string) []string {
	out := make([]string, 0, len(env)+1)
	for _, kv := range env {
		if len(kv) < 5 || kv[:5] != "HOME=" {
			out = append(out, kv)
		}
	}
	return append(out, "HOME="+home)
}

func execServer(env []string) error {
	return syscall.Exec(server, append([]string{server}, os.Args[1:]...), env)
}

func fail(err error) {
	fmt.Fprintln(os.Stderr, "kyyard entrypoint:", err)
	os.Exit(1)
}
