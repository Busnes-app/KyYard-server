## Child DOX Index

- `docs/AGENTS.md` — mdBook manual, chapter ownership and documentation checks.

- [tests/browser/AGENTS.md](../../tests/browser/AGENTS.md): Real-server Chromium regressions, disposable fixture lifecycle and test-only tooling.

- [internal/applications/AGENTS.md](../../internal/applications/AGENTS.md): Bounded Compose import and transient secret separation.

- [internal/agent/AGENTS.md](../../internal/agent/AGENTS.md): Agent identity, enrollment, connection lifecycle and shared protocol.
- [internal/runtime/AGENTS.md](../../internal/runtime/AGENTS.md): Docker and Kubernetes runtime adapters, bounded streams and exec session primitives.
- [internal/config/AGENTS.md](../../internal/config/AGENTS.md): Configuration management and environment loader.
- [internal/permissions/AGENTS.md](../../internal/permissions/AGENTS.md): Named actions and fixed platform/tenant permission mappings.
- [internal/store/AGENTS.md](../../internal/store/AGENTS.md): Pluggable database abstraction layer (SQLite & PostgreSQL).
- [internal/crypto/AGENTS.md](../../internal/crypto/AGENTS.md): Cryptographic primitives (AES-256-GCM, HMAC, SHA-256, randomness, PKCE).
- [internal/auth/AGENTS.md](../../internal/auth/AGENTS.md): Authentication, MFA (TOTP), recovery codes, sessions, and CAPTCHA.
- [internal/sso/AGENTS.md](../../internal/sso/AGENTS.md): Single Sign-On federation (KySignOn, OIDC, SAML 2.0).
- [internal/backup/AGENTS.md](../../internal/backup/AGENTS.md): Product-side adapters over `ky-primitives/recoveryclient`: payload collection, drill checks, settings and sealer glue.
- [internal/registry/AGENTS.md](../../internal/registry/AGENTS.md): Image reference parsing and the guarded registry client that resolves manifest digests.
- [internal/migration/AGENTS.md](../../internal/migration/AGENTS.md): The pure Docker-to-Kubernetes migration analyzer: report format, finding, checklist and assumption vocabularies.
- [internal/testdb/AGENTS.md](../../internal/testdb/AGENTS.md): Test-only isolated database provisioning (SQLite or PostgreSQL).
- [internal/suite/AGENTS.md](../../internal/suite/AGENTS.md): Client for suite runner protocol v1 over the runner's Unix socket.
- [internal/api/AGENTS.md](../../internal/api/AGENTS.md): HTTP REST API endpoints, routing, and middleware.
- [internal/agentskill/AGENTS.md](../../internal/agentskill/AGENTS.md): The embedded SKILL.md that teaches AI agents KyYard's MCP tools.
- [web/AGENTS.md](../../web/AGENTS.md): React 19 + TypeScript + Vite PWA frontend and KySecurity design system.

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
