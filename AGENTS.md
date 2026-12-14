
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

- Keep this root file under 16 KB; put new detail in the child doc that owns it.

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

## Coding standard

Contributions follow these style guides. CI enforces the parts a tool can check, so a style failure is a red build, not a review comment.

| Language | Style guide | Enforced by |
|---|---|---|
| Go | [Effective Go](https://go.dev/doc/effective_go) and the [Go Code Review Comments](https://go.dev/wiki/CodeReviewComments) | `gofmt` (must list no file), `go mod tidy` (no diff) and `go vet ./...` in the `Go build, vet & tests (SQLite)` job; `make lint` runs gofmt and vet locally |
| TypeScript (`web/`) | The TypeScript compiler in `strict` mode, refusing unused locals and parameters | `tsc -b` in `npm run build` (`Frontend typecheck & build` job) |
| Shell (`scripts/`) | [ShellCheck](https://www.shellcheck.net/) clean | `shellcheck scripts/*.sh` in the `End-to-end smoke test` job |

Beyond what the tools check: keep to the naming and comment density of the file you are editing, and follow the DOX rules above.

## Operator documentation

`INSTALL.md` is the root-owned standalone entry point. When installation prerequisites, bootstrap, persistence or verification change, update it together with `README.md` and the linked operator guides.


## README and topic guides

Keep `README.md` as the concise product overview and navigation. `CHANGELOG.md` records, under `Unreleased`, what an upgrade changes for an existing install (defaults, refusals, upgrade order) and user-visible fixes. Detailed procedures live in `docs/RUNNING.md`, `docs/TENANTS.md`, `docs/INTEGRATIONS.md`, `docs/CONTAINERS.md`, `docs/AGENTS-AND-KUBERNETES.md`, `docs/RECOVERY.md`, `docs/UPDATES.md`, `docs/VERIFYING-RELEASES.md`. Update the owning topic guide and preserve README links when a procedure changes. Commands in these guides run from the repository root.

## Supported cryptographic configuration

- `docs/STRONG-CRYPTO.md` owns server/agent key and TLS configuration, original-key/identity/custody preservation and peer migration. `docker-compose.strong-crypto.yml` adds only GODEBUG; preserve operator `.env.server`/env_files, mounts and network overlays.
- Existing keyfile validation remains unchanged. Nonempty legacy webhook HMAC inputs require 16 literal bytes at startup/use; shared TOTP requires 16 decoded bytes, and OIDC JWKS RSA moduli require 2048 actual bits through verifier-matched parsing.
- CI runs the full SQLite suite and the `internal/testdb`-scoped PostgreSQL suite in both default (`-race`) and `GODEBUG=fips140=on` profiles, and compares seven complete synthetic Compose chains. Keep all existing fuzz, runtime, installer, image and release gates; local `make ci` uses the same 20-minute package timeout as CI.

## Verification

- See [`docs/agents/verification.md`](docs/agents/verification.md) for the repository checks and release gates.

## Child DOX Index

- `docs/agents/user-preferences.md` — owner product decisions; read before changing product behavior.
- `docs/agents/product-planning.md` — KyYard product scope and plans; read before changing product capabilities.
- `docs/agents/verification.md` — CI and verification requirements; read before changing checks.
- `docs/agents/child-index-details.md` — extended child repository guidance; read before editing indexed products.
