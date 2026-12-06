
# DOX framework

- DOX is highly performant AGENTS.md hierarchy installed here
- Agent must follow DOX instructions across any edits

## Core Contract

- AGENTS.md files are binding work contracts for their subtrees
- Work products, source materials, instructions, records, assets, and durable docs must stay understandable from the nearest applicable AGENTS.md plus every parent AGENTS.md above it

## Read Before Editing

1. Read the root AGENTS.md
2. Identify every file or folder you expect to touch
3. Walk from the repository root to each target path
4. Read every AGENTS.md found along each route
5. If a parent AGENTS.md lists a child AGENTS.md whose scope contains the path, read that child and continue from there
6. Use the nearest AGENTS.md as the local contract and parent docs for repo-wide rules
7. If docs conflict, the closer doc controls local work details, but no child doc may weaken DOX

Do not rely on memory. Re-read the applicable DOX chain in the current session before editing.

## Update After Editing

Every meaningful change requires a DOX pass before the task is done.

Update the closest owning AGENTS.md when a change affects:

- purpose, scope, ownership, or responsibilities
- durable structure, contracts, workflows, or operating rules
- required inputs, outputs, permissions, constraints, side effects, or artifacts
- user preferences about behavior, communication, process, organization, or quality
- AGENTS.md creation, deletion, move, rename, or index contents

Update parent docs when parent-level structure, ownership, workflow, or child index changes. Update child docs when parent changes alter local rules. Remove stale or contradictory text immediately. Small edits that do not change behavior or contracts may leave docs unchanged, but the DOX pass still must happen.

## Hierarchy

- Root AGENTS.md is the DOX rail: project-wide instructions, global preferences, durable workflow rules, and the top-level Child DOX Index
- Child AGENTS.md files own domain-specific instructions and their own Child DOX Index
- Each parent explains what its direct children cover and what stays owned by the parent
- The closer a doc is to the work, the more specific and practical it must be

## Child Doc Shape

- Create a child AGENTS.md when a folder becomes a durable boundary with its own purpose, rules, responsibilities, workflow, materials, or quality standards
- Work Guidance must reflect the current standards of the project or user instructions; if there are no specific standards or instructions yet, leave it empty
- Verification must reflect an existing check; if no verification framework exists yet, leave it empty and update it when one exists

Default section order:
- Purpose
- Ownership
- Local Contracts
- Work Guidance
- Verification
- Child DOX Index

## Style

- Keep docs concise, current, and operational
- Document stable contracts, not diary entries
- Put broad rules in parent docs and concrete details in child docs
- Prefer direct bullets with explicit names
- Do not duplicate rules across many files unless each scope needs a local version
- Delete stale notes instead of explaining history
- Trim obvious statements, repeated rules, misplaced detail, and warnings for risks that no longer exist

## Closeout

1. Re-check changed paths against the DOX chain
2. Update nearest owning docs and any affected parents or children
3. Refresh every affected Child DOX Index
4. Remove stale or contradictory text
5. Run existing verification when relevant
6. Report any docs intentionally left unchanged and why

## User Preferences

- Home is a bounded fleet overview of Docker hosts and Kubernetes clusters, with useful runtime counts and direct run actions.
- Keep image-run forms compact; accept direct Docker Compose and native Kubernetes Deployment YAML through a reviewed, confirmed run path. Container images must be runnable on a selected Kubernetes endpoint. Expose image-update hints and an explicit pull-and-recreate action.

- Automatically check image updates for visible Docker container rows when opening the list; keep checks bounded and show specific registry failures.
- Keep container lists paginated and bounded. Normal installation workflows must not require organization management; preserve authorization scope internally and explicit switching for existing multi-membership accounts.
- Container rows are one compact line (name and image, state and health, uptime, ports, IP, CPU/memory). Image update, registry configuration, port detail and usage open in the row's detail drawer; row actions sit in a ⋯ popover menu that overlays and never reflows the table. Every container has its own page with Overview, Configuration, Logs, Terminal and Activity tabs, where the actions stay icon buttons.
- Keep the interface coherent across the whole site: clear operational navigation, consistent Ky design patterns, readable forms and tables, and reachable controls on mobile. Prioritize interface corrections over adding more UI clutter.
- The local Docker host connects automatically in the standard installation, without an enrollment command, separate agent container or fingerprint approval. Additional hosts retain explicit enrollment.
- Remote-host setup is one image-pulling Docker run command with an enrollment link; do not require inspecting a server container or running a separate enrollment container.
- Home and Endpoints are the primary navigation. Home leads with fleet summaries; native containers and workloads live on their endpoint pages. Administration stays in Settings.
- Appearance is a Settings tab (`/settings/appearance`; the old `/appearance` opens it) with the ky-ui palette pairs (Match system / Light / Dark per pair), saved browser-locally under `kyyard-theme`. Settings holds Account and Appearance ahead of the app's own sections; there is no Appearance or Account navigation row. The sign-in screen carries the suite's compact theme picker top-right; the app header has none.
- Support configurable OAuth 2 / OIDC providers including KyIdentity; preserve local sign-in. SCIM and phone pairing are retired from the product.
- Existing local accounts connect SSO explicitly by proving the current KyYard password, the original session and the provider identity. Preserve the account ID, local credentials and tenant permissions; never link automatically by username or email.
- The default one-container SQLite installation uses Docker's existing `bridge`; optional database and container-proxy profiles follow their documented network contracts.
- Product requirement: support an operator-selected static Kubernetes Service ClusterIP for each deployed Ky service, stable across application updates and restarts. Nginx or cloudflared runs in the same cluster and uses these internal backend IPs for proxied HTTPS access. This requirement does not change the default KyYard server installation network.
- AI agents reach KyYard over MCP at `/mcp` the way the rest of the Ky suite does (KyCalendar's design is the reference): per-agent tokens, separate from other credentials, managed by the organization administrator, Read only by default and Operator (restart, apply a pending update) by explicit choice, revoked after 90 days unused. Nothing destructive in v1 (no delete, stop, exec, volume or compose changes); every agent operation is audited; workload logs are labelled untrusted in tool output.
- Bootstrap passwords and passwords installed by `init-admin` must be replaced before privileged use. Operator resets atomically clear MFA (TOTP and recovery codes) and revoke sessions, MFA challenges and device pairings. Untouched existing accounts are not retroactively flagged.

When the user requests a durable behavior change, record it here or in the relevant child AGENTS.md

## KyYard product planning

- Container-local installer boundary: `kyyard-server apply-setup --file /absolute/private/bundle.json [--check]` and `--capabilities`. The running server owns a private `/data/.installer/setup.sock`; CLI calls never open or migrate the database. Native provider readers activate the committed `ky.product-setup/1` record without restart. `docs/INSTALLER_SETUP.md` owns the bundle contract and remaining qualification gates.

- Build the KyYard agent with runtime adapters; Portainer backend/agent integration and evaluation are out of scope by user decision.

- Repository: `Busnes-app/KyYard-server`; Go module: `github.com/Busnes-app/kyyard-server`; binary: `kyyard-server`; image: `ghcr.io/busnes-app/kyyard`; Compose service/container: `kyyard`; display and default recovery service name: `KyYard`. Container persistence is `/data`, including `/data/backups`.
- Git history starts fresh by user decision. The imported baseline derives from `ky_server_base` revision `2a31d5c`.
- The M3 design package lives in `docs/`: `agent-protocol.md`, `threat-model.md`, `authorization-matrix.md`, `application-schema.md`, `retention-policy.md`. Each records its review status and a decisions table; values marked *proposed* are planning defaults, not settled product decisions, and every numeric retention or capacity value must survive the SQLite soak before it is frozen. Agent, endpoint, application and retention code must cite the document section it implements and update the document when the implementation diverges.

- Standard Compose mounts the local Docker socket and runs the built-in local agent inside the server process, retaining default bridge networking and one container. Local startup creates an approved endpoint in the initial organization once; existing tenant permissions gate actions, and revocation survives restart/deletion. The published `/app/kyyard-agent` remains for additional hosts. Manual/legacy same-host agents still need recreation after server replacement; README owns that runbook. Remote HTTPS enrollment discovers the installed server image’s official repository digest through the local Docker socket and uses one `--link` command. When discovery is unavailable, `KY_AGENT_IMAGE` must explicitly name a verified digest; mutable tags are never generated.
- `docker-compose.proxy-container.yml` supports a fixed-address NPM on KyPost-owned external `kypost-net`; Compose >=2.24 resets bridge mode and host publishing while retaining the private default database network. PostgreSQL uses default-network DNS and verified TLS.
- Default Compose is one container, SQLite, a named `/data` volume and a loopback-only host HTTP publish (bridge peers can reach the container bind). It explicitly acknowledges its container-wide plaintext bind alongside the loopback host publish; the bare image fails closed without that acknowledgement or HTTPS configuration. Existing bind installs must enable `docker-compose.bind.yml`; proxy and PostgreSQL options have separate overlays. Server settings the compose files do not list reach the server only through the optional, git-ignored `.env.server` env_file, never `.env` (which would activate stale lines) and never per-name `environment:` entries (which would shadow an operator's own env_file); `TestComposeForwardsServerSettingsFile` and the CI step "Compose forwards .env.server without overriding operator env_files" hold both. README owns setup and transport instructions; `docs/RESTORE.md` restores via the bind overlay while preserving the original named volume. The binary healthcheck probes readiness without loading config or creating keys.
- The image embeds the committed, CI-checked `web/dist` (no frontend build stage) and copies only `go.mod`/`go.sum`, `cmd/`, `internal/`, `web/embed.go` and `web/dist/` into the builder. Base images are pinned `tag@sha256`; every `golang` builder stage runs on `$BUILDPLATFORM`, cross-compiles for `$TARGETARCH`, and its tag equals the go.mod `toolchain` line, which CI's setup-go also reads (the Go job checks both). The runtime image is distroless static (no shell, `cat`, `stat` or `su-exec`; CA certificates and tzdata included), default user `0:0`, with `kyyard` (10001:10001) added to its passwd and group files; directories are made in a builder stage and copied with `--chown`. The server and agent run no external program; a new one needs a static build copied in. The entrypoint `/app/docker-entrypoint.sh` is the static Go program `cmd/entrypoint` (a port of the former shell script): it starts as root, chowns the data directories (symlinks changed, never followed), adds the socket's gid to kyyard's groups, checks as kyyard in a child process, then drops to `kyyard` (uid 10001) and execs the server, keeping root with a logged warning only when that user cannot use them; any other starting user just execs the server. Health checks, `docker exec` and the agent (`--entrypoint /app/kyyard-agent`) never pass through it. `docs/CONTAINERS.md` "Container user" owns the operator contract.
- `cmd/soak` drives the storage path at the capacity targets and fails on any bound the retention policy promises but does not hold (docs/soak.md). Its short functional run is part of `make ci`; fixed-measurement tests cover the 500 ms latency verdict. The command evaluates that unchanged wall-clock target, while functional reports explicitly say latency is not evaluated. The 24-hour run is the M4 gate and is started by hand.
- `cmd/server` calls `Tenancy.Initialize` after account bootstrap and before serving HTTP. Store owns the one-time initial-organization migration and its marker. Tenant HTTP routes use named permissions and store-owned transactional authorization/audit; platform administration never implies tenant access.
- First boot persists encryption, session and instance keys; config owns key lifecycle and backup owns restore identity/session semantics. A generated bootstrap password goes to owner-only `<DataDir>/initial-admin-password` (written before the account, logged by path only after it is saved, deleted when `admin` replaces it); a supplied `KY_ADMIN_PASSWORD` must pass `auth.ValidatePassword`. `init-admin` reads its password from stdin and refuses `-password`; it prints an existing account's previous role and status and refuses a non-local account, and one that is not an active administrator unless `-promote` is given (ky-server-base Q8 A, `TestInitAdminPromotesOnlyWhenAsked`).

## Coding standard

Contributions follow these style guides. CI enforces the parts a tool can check, so a style failure is a red build, not a review comment.

| Language | Style guide | Enforced by |
|---|---|---|
| Go | [Effective Go](https://go.dev/doc/effective_go) and the [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments) | `gofmt` (must list no file), `go mod tidy` (no diff) and `go vet ./...` in the `Go build, vet & tests (SQLite)` job; `make lint` runs gofmt and vet locally |
| TypeScript (`web/`) | The TypeScript compiler in `strict` mode, refusing unused locals and parameters | `tsc -b` in `npm run build` (`Frontend typecheck & build` job) |
| Shell (`scripts/`) | [ShellCheck](https://www.shellcheck.net/) clean | `shellcheck scripts/*.sh` in the `End-to-end smoke test` job |

Beyond what the tools check: keep to the naming and comment density of the file you are editing, and follow the DOX rules above.

## Verification

- Merge gate `Go build, vet & tests (SQLite)` requires every application CI job in `.github/workflows/ci.yml` to succeed on pull requests and merge-queue candidates.

- `scripts/test-postgres-17-to-18.sh` (CI job `PostgreSQL 17 to 18 upgrade (Compose)`): seeds PostgreSQL 17 data with the previous `docker-compose.postgres.yml` (pinned commit), checks a dump beside the live 17 refuses, runs this overlay's `up -d` over the running 17 stack and asserts rows, roles and passwords survive (checked from another container, wrong password refused), rerun is a no-op, rollback to 17 works, a return to 18 after 17 ran is refused (also after the dump is cleaned up) until the documented "move 17 again" (the new row reaches 18, the replaced cluster is kept) or "keep 18" step, a bad dump never yields a cluster and a fresh install initialises. `scripts/postgres-17-to-18.sh` is the Ky kit (v4)'s script, vendored byte-identical (checksum held by `TestPostgresOverlayMovesSeventeenToEighteen`); fix the kit, never only this copy.

- `python3 scripts/check-proxy-compose.py` renders the container-proxy profile with and without PostgreSQL, checking exact IPv4/IPv6 address trust, no host publish, external network ownership and database DNS/TLS configuration. It starts no containers.

- `KY_INSTALLER_TEST_BINARY=/absolute/path/to/kyyard-server python3 scripts/installer-oidc-test.py`: disposable built-process setup and certificate-verified TLS OIDC regression (Python 3 and OpenSSL). Checks explicit owner/everyday/unassigned admission, PKCE, global-role rejection, app-role loss and durable session revocation. CI runs it in the existing `smoke` job after `make build`; main publication and release-image validation require this job.

CI (`.github/workflows/ci.yml`) runs on every push and every non-draft pull request (drafts skip until marked ready):
- `make lint` equivalent: gofmt, `go vet`, `go mod tidy`/`verify`
- `go test -race` with coverage on SQLite (`go-default`), and `GODEBUG=fips140=on` (without `-race`) in `go-strong-key`. `Go tests (PostgreSQL)` dynamically discovers packages whose test binaries depend on `internal/testdb` and runs both default (`-race`) and `GODEBUG=fips140=on` profiles against PostgreSQL 18 in one job. The required check `Go build, vet & tests (SQLite)` is the umbrella merge gate requiring every application CI job to pass.
- Bounded fuzzing in the `security` job, one step per target with a fixed execution count: `FuzzParseReference` (`internal/registry`), `FuzzParseCompose` (`internal/applications`), `FuzzSnapshotDecodeClamp` and `FuzzCleanText` (`internal/agent/protocol`). Each target's corpus seeds also run in the normal `go test`; a crasher found later is committed under the package's `testdata/fuzz/<Target>/`.
- Frontend vitest suite, then typecheck/build plus a check that committed `web/dist` matches source (it is embedded in the binary). Generated bundles and TypeScript build metadata use non-text diffs so review input includes source; the build comparison (`git status --porcelain`) still fails on any changed, deleted or untracked file under `web/dist` or in `web/tsconfig.tsbuildinfo`.
- Browser regressions run the committed bundle against a fresh real SQLite server on desktop and phone Chromium (inside the SHA-pinned `mcr.microsoft.com/playwright` container matching `tests/browser/package-lock.json`), with real cookies, CSRF, tenant writes and revocation. `tests/browser/AGENTS.md` owns fixture isolation and scope; both publication and release images require this job.
- `govulncheck` (pinned version) and `npm audit --audit-level=high`
- `release binaries are repeatable` (Go job, right after `go vet`): builds `kyyard-server` and `kyyard-agent` from `git archive` copies in two directories with `-trimpath`, as the Dockerfile does, and requires identical bytes. `docs/VERIFYING-RELEASES.md` tells users how to rebuild a release and compare; `docs/ASSURANCE-CASE.md` is the security argument and moves with `docs/threat-model.md`.
- `scripts/smoke-test.sh`: bounds its owned container fixture by CPU, memory, swap and PIDs, checks memory-limit readback, and runs the built binaries and asserts CLI, auth, session, SPA behavior and the agent enroll/approve/connect/revoke path; with `KY_SMOKE_IMAGE` (default `alpine:3.24`) present on the host it also runs, reads, recreates, reads and removes a container through the enrolled agent (`--inventory-every 2s`), and prints a skip otherwise; the CI `smoke` job pulls `alpine:3.24` and sets `KY_SMOKE_REQUIRE_EDIT=1`, which makes a missing image or agent binary a failure
- `scripts/spikes/websocket-proxy/run.sh`: developer-run, not part of CI. The compatibility spike behind `docs/agent-protocol.md` section 2 (own Go module, needs Docker, binds loopback only); prints `RESULT <proxy> PASS` for Caddy and nginx. Re-run it when the transport decision or proxy guidance changes.
- Real Docker runtime regressions (`go test -race ./internal/runtime/docker -run '^Test(Exec|Inspection|Deploy|Recheck|Remove|Recreate|Run|RecreateRollback|StopWait)RealDocker$'` and `./internal/api -run '^Test(BrowserExec|Apply)RealDocker$'`): redacted inspection (runtime and authorized HTTP/agent round trip, with `health` `none` for a container without a healthcheck and `healthy` once Docker has run one, plus a third fixture on the default bridge asserting `StartedAt`, `RestartPolicy` and a parseable network IP, and a fourth whose env, labels, limits, capabilities, restart policy and dynamic port `ReadConfiguration` reads back, and a fifth whose uncarried settings it names), exec PTY, deployment replacement and removal (`TestRemoveRealDocker`), explicit frames (`TestRecreateRealDocker`, `TestRunRealDocker`, `TestRecreateRollbackRealDocker` with `KY_TEST_DOCKER_INSPECTION_IMAGE`: a recreate with a new env value and memory limit keeps the name and removes the old container, a run creates from a present image and `Remove` takes it away, and a start that fails, or whose container exits at once (`sh -c 'exit 1'`), is rolled back to the old container running under its name), the recheck (`TestRecheckRealDocker`: a fixture container whose memory limit is changed between the phases is `denied` at `recheck` and left running under its name), the deploy pull step (`TestDeployRealDocker` with `KY_TEST_DOCKER_PULL_DIGEST`, which CI derives from `alpine:3.24`'s repository digest after `docker pull`: a second fixture service is replaced from `docker.io/library/alpine@<digest>` pulled anonymously by digest; the image is already present, so the download itself is not exercised), the full apply-then-remove regression (`TestApplyRealDocker`, `KY_TEST_DOCKER_DEPLOY_IMAGE`: server plus a real agent plan/apply a fixture container to `succeeded`, resources rebound, `current_revision` advanced, then removes the application and asserts the containers are gone, the network remains, the instance is released and the application is marked removed), the stop wait (`TestStopWaitRealDocker` with `KY_TEST_DOCKER_INSPECTION_IMAGE`: the wait endpoint returns "still running" under a 2 s bound and returns the body once a concurrent stop finishes), and browser-protocol/server/agent regressions, first in the `smoke` job (isolated fixtures, explicit non-root user, first approved connection, resize and exit status). The same step sets `KY_TEST_REGISTRY_ONLINE=1` and runs `TestResolveDockerHubAlpine`, which resolves `alpine:3.24` on Docker Hub through `internal/registry`; locally it skips unless that variable is set.
- Docker image build and container HTTP check (the server runs as uid 10001, read from the host's `/proc`); `scripts/entrypoint-test.sh IMAGE [HELPER]` runs every entrypoint branch in real containers with a dummy socket (no socket, socket gid with and without a group, unusable socket, unreadable CA, read-only data, `--user`) and checks PID 1's ids and the chowns; `scripts/agent-install-test.py` proves the socket is reached as uid 10001, automatic local inventory, restart/replacement and durable revocation, then executes the generated additional-agent command with fingerprint approval and identity-preserving reconnect.
- On a push or manual workflow dispatch on `master` that passes every job, `publish` pushes the exact image the Docker check ran against (handed over as an artifact, no rebuild) to `ghcr.io/busnes-app/kyyard:<commit sha>`, attests it and verifies the attestation pinned to this workflow on `master`; `promote` then moves `:latest` to that digest, only at the tip of `master`, and asserts the tag resolves to the attested digest. `docker-compose.yml` names the published image and never builds; source installs add `docker-compose.build.yml` to the `COMPOSE_FILE` chain in `.env` (overlay tags `kyyard:local`) so every compose command, recovery docs included, uses the local build.
- The version has one source: `internal/appversion/VERSION` (`X.Y.Z`, the release line; `web/package.json` has no version, and the agent skill's frontmatter `version` is held to the file by a test). Go code calls `appversion.String()`; a release image build sets the tag's full version through `-ldflags -X …/internal/appversion.release` (the `VERSION` build arg) on both `kyyard-server` and `kyyard-agent`, so images report `X.Y.Z` or `X.Y.Z.N` and source builds report the line.
- Publishing a GitHub release `vX.Y.Z` or `vX.Y.Z.N` runs `release-image.yml` (a dispatch on a published release's tag runs it too). It refuses a malformed tag, a tag whose `X.Y.Z` disagrees with `internal/appversion/VERSION`, and any commit on which a ci.yml job in its `REQUIRED` list did not pass. It then builds `:X.Y.Z[.N]` with provenance and SBOM, attests and verifies it (identity `release-image.yml@refs/tags/<tag>`), and moves `:stable` to that digest only for the highest non-prerelease. It never moves `:latest`; `master` CI owns that. A job added to ci.yml must be added to `REQUIRED` too.
- `dependency-release.yml` runs daily at 22:27 UTC: if Dependabot commits landed on `master` since the newest release on the current line and the push CI run on `master`'s tip succeeded, it publishes the next `vX.Y.Z.N` (one per day however many PRs merged) and dispatches `release-image.yml` on it, since a `GITHUB_TOKEN` release raises no release event. Run by hand, it releases `master` without the Dependabot condition. It waits while the line in `VERSION` has no `vX.Y.Z` release: bump `VERSION` (and the skill's `version`) and publish `vX.Y.Z` by hand for a new line.
- Kubernetes: `go test ./internal/runtime/kubernetes/...` runs against the fake clientset in CI; the real-cluster tests run only with `KY_TEST_KUBECONFIG` set, locally, against a disposable cluster: `TestManifestOnARealCluster` (manifest, RBAC including the workload and `pods/exec` grants per namespace by `SelfSubjectAccessReview`, static Service IPs, and a standalone workload run written `name:kyyard-pin@<digest>` whose pod reports that digest; needs `KY_TEST_DEPLOY_IMAGE`) and `TestPodExecOnARealCluster` (a pod terminal's output and exit code; needs `KY_TEST_EXEC_IMAGE`, a digest-pinned image with `sh`).

Run the same checks locally with `make ci` (`tidy-check lint test-race test-web smoke test-browser`); add `make test-postgres` when a Postgres instance is available.

## Child DOX Index

- `docs/AGENTS.md` — mdBook manual, chapter ownership and documentation checks.

- [tests/browser/AGENTS.md](tests/browser/AGENTS.md): Real-server Chromium regressions, disposable fixture lifecycle and test-only tooling.

- [internal/applications/AGENTS.md](internal/applications/AGENTS.md): Bounded Compose import and transient secret separation.

- [internal/agent/AGENTS.md](internal/agent/AGENTS.md): Agent identity, enrollment, connection lifecycle and shared protocol.
- [internal/runtime/AGENTS.md](internal/runtime/AGENTS.md): Docker and Kubernetes runtime adapters, bounded streams and exec session primitives.
- [internal/config/AGENTS.md](internal/config/AGENTS.md): Configuration management and environment loader.
- [internal/permissions/AGENTS.md](internal/permissions/AGENTS.md): Named actions and fixed platform/tenant permission mappings.
- [internal/store/AGENTS.md](internal/store/AGENTS.md): Pluggable database abstraction layer (SQLite & PostgreSQL).
- [internal/crypto/AGENTS.md](internal/crypto/AGENTS.md): Cryptographic primitives (AES-256-GCM, HMAC, SHA-256, randomness, PKCE).
- [internal/auth/AGENTS.md](internal/auth/AGENTS.md): Authentication, MFA (TOTP), recovery codes, sessions, and CAPTCHA.
- [internal/sso/AGENTS.md](internal/sso/AGENTS.md): Single Sign-On federation (KySignOn, OIDC, SAML 2.0).
- [internal/backup/AGENTS.md](internal/backup/AGENTS.md): Product-side adapters over `ky-primitives/recoveryclient`: payload collection, drill checks, settings and sealer glue.
- [internal/registry/AGENTS.md](internal/registry/AGENTS.md): Image reference parsing and the guarded registry client that resolves manifest digests.
- [internal/migration/AGENTS.md](internal/migration/AGENTS.md): The pure Docker-to-Kubernetes migration analyzer: report format, finding, checklist and assumption vocabularies.
- [internal/testdb/AGENTS.md](internal/testdb/AGENTS.md): Test-only isolated database provisioning (SQLite or PostgreSQL).
- [internal/suite/AGENTS.md](internal/suite/AGENTS.md): Client for suite runner protocol v1 over the runner's Unix socket.
- [internal/api/AGENTS.md](internal/api/AGENTS.md): HTTP REST API endpoints, routing, and middleware.
- [internal/agentskill/AGENTS.md](internal/agentskill/AGENTS.md): The embedded SKILL.md that teaches AI agents KyYard's MCP tools.
- [web/AGENTS.md](web/AGENTS.md): React 19 + TypeScript + Vite PWA frontend and KySecurity design system.

`cmd/server` runs the server only with no argument; an argument that is not a subcommand or `help` exits 2 before configuration loads (`TestUnknownCommandStartsNothing`). `runServer` starts in this order: lock `<DataDir>/server.lock` (a second server on the data directory exits; a filesystem without locks is logged and allowed; `TestDataDirLockRefusesASecondServer`), open the store (migrations; a schema newer than the binary is refused), bootstrap the admin, `startStore` (`Tenancy().Initialize`, then `Tenancy().ReconcileAfterStart`), and only then `api.NewServer`, the local-agent, backup and prune loops and the listener. A `startStore` failure is fatal like a failed migration. `TestStartStoreSettlesInFlightCommands` proves `startStore` settles an in-flight command; that `runServer` calls it before the listener is not tested, so keep the order.

`cmd/server` supervises the built-in local agent with jittered exponential retry (1s to 60s base delay); disabled configuration and persisted authority refusal stop the loop. Transient socket/store failures retry. Shutdown cancels and waits for this loop before the detached-handler wait and store close. Its private authenticated WebSocket handler joins the existing detached counter.

`cmd/server` owns the scheduler: `backupLoop` builds the `RunConfig` once and returns with
`scheduler disabled: ...` if that fails, because a run that never stamps its attempt would log
and audit the same failure every minute forever. Shutdown interrupts backup work instead of
waiting it out. On SIGTERM `runServer` cancels the loop's context and calls
`api.Server.StopDetached()` before `httpServer.Shutdown`; `backup.Run` aborts the snapshot or
upload, hands the attempt stamp back so the run is due again on the next start, and returns
`backup.ErrInterrupted`, which is audited. `runServer` then waits on the loop's `done` channel
and on `api.Server.WaitDetached()` for the pair, pin-key and deposit handlers, so the receipt,
key pin and audit writes land before the store closes.
`api.Server.RunPolicies`, the update-policy scheduler, starts beside `backupLoop` and
closes its own `done` only when its loop has stopped and no policy run is in flight; `runServer`
waits on it inside the same handler wait. A policy run is not interrupted: it finishes rather
than cut an apply in half, and its worst case (under 3 minutes) is what sets the wait budget. `api.Server.RunValidations`, the health-validation loop, starts beside it and closes
its `done` only between ticks, a rollback in flight included (under `context.WithoutCancel`);
`runServer` waits on it in the same handler wait (`TestServerRunsAndAwaitsTheValidationLoop`).
`api.Server.RunServiceReadSummaries`, the service-token read-summary loop, starts beside it and
closes its `done` only after a final flush on a context detached from the loop; `runServer`
waits on it in the same handler wait (`TestServerRunsAndAwaitsTheServiceReadSummaryLoop`).
`main.go` blank-imports `time/tzdata` so policy zones load the same on every host
(`TestServerEmbedsTheTimeZoneDatabase`). Nothing writes into a closed store. Both waits run under
one `backupWaitTimeout` context (3m, a policy run's worst case; with none in flight shutdown
takes seconds) -- a context, not a timer channel, which delivers once and would leave the second
wait unbounded; the HTTP drain is `shutdownTimeout` (5s). `docker-compose.yml` grants a
`stop_grace_period` above their sum (4m), and a Kubernetes deployment needs a
`terminationGracePeriodSeconds` above it too (240); `TestShutdownBudgetFitsTheGracePeriods`
keeps the constants and the compose file in step. Past the deadline the work is abandoned with a
log line rather than killed silently.

The KyRecovery wire contract is `kyrecovery-server/zero_code_pairing_handoff_spec.md` (v2.0.0, sealed-capsule deposit); the product half is `ky-primitives/recoveryclient`, wired through `internal/backup` and `internal/api` so every server built on this base inherits it. Operator documents: `docs/RECOVERY.md` (disaster recovery and every `KY_BACKUP_*` variable), `docs/RUNNING.md` (deployment and the LAN DNS override), `docs/RESTORE.md` (the restore runbook, proven against a scratch 2-of-3 kit), and `docs/ACCEPTANCE.md` (the acceptance script as a runbook against the current UI; its Known gaps list must track UI changes).

## Operator documentation

`INSTALL.md` is the root-owned standalone entry point. When installation prerequisites, bootstrap, persistence or verification change, update it together with `README.md` and the linked operator guides.


## README and topic guides

Keep `README.md` as the concise product overview and navigation. `CHANGELOG.md` records, under `Unreleased`, what an upgrade changes for an existing install (defaults, refusals, upgrade order) and user-visible fixes. Detailed procedures live in `docs/RUNNING.md`, `docs/TENANTS.md`, `docs/INTEGRATIONS.md`, `docs/CONTAINERS.md`, `docs/AGENTS-AND-KUBERNETES.md`, `docs/RECOVERY.md`, `docs/UPDATES.md`, `docs/VERIFYING-RELEASES.md`. Update the owning topic guide and preserve README links when a procedure changes. Commands in these guides run from the repository root.

## Supported cryptographic configuration

- `docs/STRONG-CRYPTO.md` owns server/agent key and TLS configuration, original-key/identity/custody preservation and peer migration. `docker-compose.strong-crypto.yml` adds only GODEBUG; preserve operator `.env.server`/env_files, mounts and network overlays.
- Existing keyfile validation remains unchanged. Nonempty legacy webhook HMAC inputs require 16 literal bytes at startup/use; shared TOTP requires 16 decoded bytes, and OIDC JWKS RSA moduli require 2048 actual bits through verifier-matched parsing.
- CI runs the full SQLite suite and the `internal/testdb`-scoped PostgreSQL suite in both default (`-race`) and `GODEBUG=fips140=on` profiles, and compares seven complete synthetic Compose chains. Keep all existing fuzz, runtime, installer, image and release gates; local `make ci` uses the same 20-minute package timeout as CI.
