# Changelog

## Unreleased

- **Installer-managed directory: a removal applies whatever was changed on the account here.** When a
  managed account had been given a local password, a removal or deactivation from KyIdentity was
  refused with 422 and not sent again, so the account stayed active. It now applies at once: the
  account becomes inactive and its sessions end. Giving access back needs the role that setup
  assigned and no local password. That, and any event for an account that belongs to another sign-in
  now, answers 503, so KyIdentity sends the event again and it applies once the account is repaired.
  A removal for an account that is gone is recorded as applied. No configuration or schema change.

- **Installer-managed directory: temporary failures now answer 503.** When the server could not
  apply a signed directory delivery (`POST /api/installer/directory` and the managed sync alias)
  because its database failed, it answered 422 as if the delivery had been refused. It now answers
  503 with `Retry-After`, so the same delivery can be sent again. A delivery that can never apply
  (an older or conflicting revision, a person who was not assigned) is still 422, a wrong
  signature 401.
  The same goes for a cause on the server's own side: a missing or unreadable setup, directory
  record or credential. The delivery applies once that is repaired, and the log names a fixed
  category instead of the raw error. Without a managed setup the route answered 404; that is 503
  too.

- **PostgreSQL: a stalled connection attempt no longer stalls the server for minutes.** Each
  attempt now gives up after 5 seconds unless `KY_DB_DSN` sets a non-zero `connect_timeout`.
  Before, one attempt that a database or router accepted and never answered held every request
  waiting for a connection until TCP gave up, about two minutes. A server slower than 5 seconds
  to accept a connection now fails that attempt; set `connect_timeout` (seconds) in the DSN to
  allow longer; with several hosts in the DSN the limit applies to each host in turn. SQLite
  installs are unaffected.

- **A failed session lookup no longer reads as signed out.** When the database cannot answer,
  routes that need a session, `/api/auth/me`, `/api/settings` and service-token requests answer
  503 (`"code":"unavailable"`, `Retry-After: 5`) instead of 401 or `{"authenticated":false}`,
  and the web app shows "temporarily unavailable" with a Try again button instead of the
  sign-in form. 401 now means only a missing, expired, unknown or revoked credential; API
  clients and kyPulse should retry a 503 and keep their session or token.

- **Sign-out no longer reports success when the session could not be deleted.** It answers 503,
  keeps the cookies so a retry can end the session, and the web app says "You're not signed out
  yet. Try again."

- **Sign-out ends every session it is shown.** A request carrying both a Bearer token and a
  session cookie of different sessions now ends both, in one statement; before, only the Bearer
  session ended while the other's cookie was cleared. A browser that lost its CSRF cookie is no
  longer stuck signed in: `GET /api/auth/me` issues the cookie again and the web app retries the
  sign-out once. A failed delete of an inactive account's session is now logged.

- **Refusals stay refusals; outages stay outages.** An installer-managed account removed from
  this installation is signed out again (401, `authenticated:false`) instead of seeing
  "temporarily unavailable"; a store failure in that check is 503. An agent token the store
  cannot check gets 503 with `Retry-After` on `/mcp`, without counting or auditing it as a failed
  sign-in. A live log stream whose access check hits a store failure still stops, but says
  KyYard is temporarily unavailable rather than that access was withdrawn. A sign-out answered
  401 shows the sign-in page only when `/api/auth/me` then says `authenticated:false`, and
  `/api/auth/me` is sent with `Cache-Control: no-store`.

- **A dropped agent connection no longer knocks out its replacement.** When an agent reconnected
  quickly, the old connection's clean-up could land after the new one had taken over, mark the
  endpoint offline while it was connected and settle the new connection's commands and
  deployments as `unknown`; an operation could then fail with `adoption_changed` or
  `endpoint_offline` against a live host. Each connection now carries its own session, and its
  clean-up touches only the endpoint state, commands and deployments of that session. A
  connection displaced before it took over writes nothing, and a command or deployment is sent
  only once it is recorded against the connection that still holds the endpoint: one handed to a
  connection that is ending is answered `endpoint_offline` or `deployment_not_sent` and its row
  reads failed, even when the ending connection's clean-up had already marked it `unknown` (it is
  settled `unknown` only if the frame was already queued), instead of being left in progress. A
  connection displaced by its agent's new one takes no further work, and when the agent's next
  connection takes over it settles as `unknown` anything an earlier connection left in progress,
  so a clean-up the database refused cannot keep a container edit blocked until its deadline. At
  start, every endpoint still marked active is set offline until its agent reconnects. Database
  migration 49 adds the session columns; it runs on a server with work in flight, and rows from
  before it are settled as before (commands at start, deployments by their deadline). No
  configuration change.

- **A database fault during a revoke, claim or enrollment no longer reads as a refusal.** When the
  database accepted a write but could not say whether it changed a row, KyYard answered "not
  found" or recorded a denied attempt, and a directory event was answered as already applied.
  These calls now fail as a server fault and leave no change, so a retry works. Pairing a service
  and enrolling an agent answer 503 for any database fault instead of 403 and 401, and a suite
  operation whose result could not be saved answers 503 instead of its old state. The expiry of
  an unused agent token can no longer be saved without its audit row.

- **Capacity for shared office addresses on SSO sign-in.** An SSO sign-in start was limited to
  10 a minute per address, and only 256 sign-ins could be in progress at once, with the oldest
  dropped to make room. Starts now allow `KY_RATE_LIMIT_SSO_START_PER_MINUTE` per IPv4 address
  or IPv6 /64 (default 300), so an office of 200 sharing one address signs in within a minute.
  Each address may hold at most twice that many sign-ins in progress, and the server 20,000.
  Past either limit, new starts get 429 or 503 with `Retry-After`, and no sign-in already in
  progress is dropped. The address is counted only as an in-memory rotating keyed hash.
  Password sign-in limits are unchanged. Below 1 refuses to start.

- **The image is distroless** (`gcr.io/distroless/static-debian12`, 101 MB, from 109 MB). It
  has no shell, `cat`, `stat`, `apk` or `su-exec`. The entrypoint `/app/docker-entrypoint.sh` is
  now a static Go program (`cmd/entrypoint`) that does what the shell script did: as root it
  hands `/data` and `KY_BACKUP_DIR` to `kyyard`, adds the mounted Docker socket's gid to its
  groups and runs the server as `kyyard`, or keeps root with the same `kyyard: running as root`
  warning; under `--user` it just runs the server. **Upgrade:** `docker exec … sh` and
  `docker compose exec kyyard cat …` no longer work; read the first-run password with
  `docker compose cp kyyard:/data/initial-admin-password - | tar -xO`. The uid (10001), the
  image's default user (root), entrypoint path, `/data` volume, port, environment, health check
  and the agent's `--entrypoint /app/kyyard-agent` are unchanged, and existing data opens as
  before. The image adds the base image's `SSL_CERT_FILE` (the same CA bundle path). The
  Compose files need no change.

- Refresh shared browser assets and the shipped web bundle to ky-ui `0.13.0`.
  No configuration or data migration is required.

- **PostgreSQL 17 to 18: a return to 18 after a rollback is refused, not silent.** The
  vendored move script is the Ky kit v4. After a rollback that started 17 again, the next `up`
  with the PostgreSQL overlay no longer starts the older 18 cluster, which lacks what 17 wrote.
  `postgres-17-dump` exits with an error that names two choices: move 17 again or keep 18
  ([Back to 18 after a rollback](docs/RUNNING.md#postgresql-17-to-18)). Removing
  `upgrade-from-17` stays safe. **Upgrade impact:** none for installs that never rolled back.

- Keep SQLite `v1.62.0` with its upstream-required libc `v1.80.1` and memory `v1.12.1`; defer independent updates of those runtime dependencies.

- Prepare application version `0.6.1` (from `0.6.0`) for the compatible dependency refresh. Rebuild or install the updated application; this version bump requires no additional data, account, key or configuration migration.

- Refresh compatible dependency versions and lockfiles. Rebuild or install the updated application; no database, configuration, account or key migration is required.

- The short soak regression checks functional bounds under race instrumentation
  without treating shared-runner scheduling delays as a capacity result. Its report
  explicitly marks latency unqualified. The soak command retains the 500 ms p95
  gate, now also refusing a run with no completed reads; deterministic tests cover
  its boundary. **Upgrade impact:** no server behavior or resource limit changes.

### Changed on upgrade

- **The PostgreSQL overlay moves to PostgreSQL 18.** The next `docker compose up` dumps the 17
  database once and restores it into a new `postgres` volume; the 17 `pgdata` volume is kept for
  rollback and removed only by you. It needs about twice the data size free. See
  [PostgreSQL 17 to 18](docs/RUNNING.md#postgresql-17-to-18). SQLite installs are unaffected.

- **Stopping no longer waits up to 17 minutes for a backup.** On SIGTERM a backup in flight is
  interrupted: the snapshot and the upload to KyRecovery are cancelled, the interruption is
  audited, and the scheduled backup runs again about a minute after the next start. An
  interrupted `POST /api/backup/deposit` answers 503. An update-policy run in flight still
  finishes, so shutdown takes seconds without one and up to 3 minutes with one.
  `docker-compose.yml` lowers `stop_grace_period` from 20m to 4m; a Kubernetes
  `terminationGracePeriodSeconds` of 240 is enough.

- Agent exec, inspection and configuration grants refused only for expiry now return a refusal without losing the authenticated connection. Malformed grants, wrong scope/nonce/runtime and all replays still end it. Consumed IDs remain for the socket lifetime, with a reconnect at the existing 1,024-ID bound instead of evicting replay evidence.

- **SQLite retention budget is now 192 MiB (was 2 GiB).** One backup capsule holds 256 MiB, so a
  database kept to the old budget could grow past what any backup can carry. Existing SQLite
  installs that did not set `KY_RETENTION_DISK_BUDGET` prune older history on upgrade: metrics
  fall back to the shorter window the budget allows. PostgreSQL keeps 2 GiB.
- **A SQLite `KY_RETENTION_DISK_BUDGET` above 256 MiB refuses startup while backups are on.**
  Lower it, or turn backups off (the schedule off on the Backup page or by
  `KY_BACKUP_DEPOSIT_INTERVAL=0`, and no `KY_BACKUP_DIR`). The
  Backup page warns from 80 % of a capsule and says when backups fail; a failed backup's audit
  row names the size limit.
- **Upgrade the server before cluster agents.** A cluster agent from this release advertises
  `kubernetes.names.subdomain`, which an older server refuses at hello.

### Fixed

- Kubernetes workloads and pods with dotted or long (up to 253 characters) names have their
  pages and controls. An older cluster agent refuses them until it is upgraded.
