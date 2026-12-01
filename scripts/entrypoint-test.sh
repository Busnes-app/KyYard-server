#!/usr/bin/env bash
# Runs the image entrypoint's branches against a real container and checks who the server runs
# as and what it chowned: no socket, a socket whose gid has a group (0) and one whose gid has
# none, a socket kyyard cannot use, an unreadable database CA, a read-only data volume, and
# --user. The socket is a dummy made in a throwaway directory, never the host's.
# Usage: scripts/entrypoint-test.sh IMAGE [HELPER_IMAGE]
# HELPER_IMAGE (default alpine:3.24) must have a shell; it seeds and lists volumes as root.
# The same checks passed against the Alpine image with the shell entrypoint.
set -euo pipefail
image=${1:?usage: $0 IMAGE [HELPER_IMAGE]}
helper=${2:-alpine:3.24}
p=${KY_ENTRYPOINT_TEST_PREFIX:-ky-entrypoint-test}
tmp=$(mktemp -d)
failed=0

# shellcheck disable=SC2329 # run by the EXIT trap
cleanup() {
	docker rm -f "$p-c" > /dev/null 2>&1 || true
	docker volume rm -f "$p-data" "$p-backups" > /dev/null 2>&1 || true
	docker run --rm -v "$tmp:/t" "$helper" rm -rf /t/s > /dev/null 2>&1 || true
	rm -rf "$tmp"
}
trap cleanup EXIT

fail() { echo "FAIL [$name]: $*" >&2; failed=1; }

# seed makes fresh volumes: root-owned files, a kyyard file with another group (kept), a
# symlink to /etc/passwd (the link changes, never the target).
seed() {
	docker rm -f "$p-c" > /dev/null 2>&1 || true
	docker volume rm -f "$p-data" "$p-backups" > /dev/null 2>&1 || true
	docker run --rm -v "$p-data:/data" -v "$p-backups:/backups" "$helper" sh -c '
		mkdir -p /data/sub && touch /data/root-file /backups/old-capsule
		touch /data/sub/kept && chown 10001:5 /data/sub/kept
		ln -s /etc/passwd /data/link'
}

# socket MODE GID makes the dummy Docker socket, owned by root.
socket() {
	docker run --rm -v "$tmp:/t" "$helper" rm -rf /t/s
	mkdir -p "$tmp/s"
	python3 -c 'import socket,sys; socket.socket(socket.AF_UNIX).bind(sys.argv[1])' "$tmp/s/docker.sock"
	docker run --rm -v "$tmp/s:/s" "$helper" sh -c "chown 0:$2 /s/docker.sock && chmod $1 /s/docker.sock"
}

start() {
	docker run -d --name "$p-c" -e KY_ALLOW_PLAINTEXT_BIND=true -e KY_CAPTCHA_PROVIDER=none \
		-e KY_BACKUP_DIR=/backups -v "$p-backups:/backups" "$@" "$image" > /dev/null
}

# ready waits for the server's readiness through its own health check.
ready() {
	for _ in $(seq 60); do
		docker exec "$p-c" /app/kyyard-server healthcheck > /dev/null 2>&1 && return 0
		sleep 1
	done
	fail "not ready"; docker logs "$p-c" >&2 || true; return 1
}

# ids prints PID 1's "uid gid [ groups ]" from the host's /proc, groups sorted and unique
# (su-exec listed kyyard's own gid twice).
ids() {
	local pid
	pid=$(docker inspect -f '{{.State.Pid}}' "$p-c")
	awk '/^Uid:/{u=$2} /^Gid:/{g=$2} /^Groups:/{for (i = 2; i <= NF; i++) if (!seen[$i]++) gs = gs " " $i}
		END{print u, g, "[" gs " ]"}' "/proc/$pid/status"
}

expect_ids() { local got; got=$(ids); [ "$got" = "$1" ] || fail "ids: got '$got', want '$1'"; }

# owners prints "uid:gid path" for the seeded paths, symlinks as themselves.
owners() {
	docker run --rm -v "$p-data:/data" -v "$p-backups:/backups" "$helper" \
		stat -c "%u:%g %n" /backups /backups/old-capsule /data /data/link /data/root-file /data/sub /data/sub/kept | tr '\n' ' '
}

expect_owners() {
	local got; got=$(owners)
	[ "$got" = "$1" ] || fail "owners: got '$got', want '$1'"
	got=$(docker cp "$p-c:/etc/passwd" - | tar -tvf - | awk '{print $2}')
	[ "$got" = root/root ] || [ "$got" = 0/0 ] || fail "/etc/passwd followed through the link: $got"
}

warned() { docker logs "$p-c" 2>&1 | grep -F > /dev/null "kyyard: running as root: user kyyard (uid 10001) cannot use $1; see README \"Container user\""; }

kyyard_owned="10001:10001 /backups 10001:10001 /backups/old-capsule 10001:10001 /data 10001:10001 /data/link 10001:10001 /data/root-file 10001:10001 /data/sub 10001:5 /data/sub/kept "
root_owned="0:0 /backups 0:0 /backups/old-capsule 0:0 /data 0:0 /data/link 0:0 /data/root-file 0:0 /data/sub 0:0 /data/sub/kept "

name="no socket"; seed
start -v "$p-data:/data"
ready && expect_ids "10001 10001 [ 10001 ]"
expect_owners "$kyyard_owned"
if warned "/data, /var/run/docker.sock or /etc/kyyard-db-ca.crt"; then fail "warned"; fi

name="socket gid 4242, no group"; seed; socket 660 4242
start -v "$p-data:/data" -v "$tmp/s/docker.sock:/var/run/docker.sock"
ready && expect_ids "10001 10001 [ 4242 10001 ]"
expect_owners "$kyyard_owned"

name="socket gid 0, group root"; seed; socket 660 0
start -v "$p-data:/data" -v "$tmp/s/docker.sock:/var/run/docker.sock"
ready && expect_ids "10001 10001 [ 0 10001 ]"

name="socket mode 0600 keeps root"; seed; socket 600 4242
start -v "$p-data:/data" -v "$tmp/s/docker.sock:/var/run/docker.sock"
# Root's supplementary groups come from the base image's group file; only the ids matter.
ready && [ "$(ids | cut -d' ' -f1-2)" = "0 0" ] || fail "not root"
warned "/data, /var/run/docker.sock or /etc/kyyard-db-ca.crt" || fail "no warning"
expect_owners "$root_owned"

name="unreadable database CA keeps root"; seed
printf 'not a certificate\n' > "$tmp/ca.crt"; chmod 600 "$tmp/ca.crt"
start -v "$p-data:/data" -v "$tmp/ca.crt:/etc/kyyard-db-ca.crt:ro" -e KY_DOCKER_SOCKET=
ready && [ "$(ids | cut -d' ' -f1-2)" = "0 0" ] || fail "not root"
warned "/data,  or /etc/kyyard-db-ca.crt" || fail "no warning"
expect_owners "$root_owned"

name="read-only data keeps root"; seed
start -v "$p-data:/data:ro"
for _ in $(seq 20); do warned "/data, /var/run/docker.sock or /etc/kyyard-db-ca.crt" && break; sleep 1; done
warned "/data, /var/run/docker.sock or /etc/kyyard-db-ca.crt" || fail "no warning"

name="--user skips the root steps"; seed
docker run --rm -v "$p-data:/data" "$helper" chown -R 10001:10001 /data/root-file /data/sub /data
start -v "$p-data:/data" --user 10001:10001
ready && expect_ids "10001 10001 [ 10001 ]"
[ "$(owners | grep -o '0:0 /backups/old-capsule')" = "0:0 /backups/old-capsule" ] || fail "chowned under --user"

docker rm -f "$p-c" > /dev/null
[ "$failed" = 0 ] && echo "entrypoint: every branch passed for $image"
exit "$failed"
