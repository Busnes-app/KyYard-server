# TestDB

## Purpose
Supplies tests with an isolated, empty database configuration so the same suite runs on either supported backend.

## Ownership
Owns test-only database provisioning and teardown. Never imported by production code.

## Local Contracts
- `Config(t *testing.T) config.DatabaseConfig` returns a SQLite temp file by default.
- With `KY_TEST_POSTGRES_DSN` set, it returns a Postgres config scoped to a per-caller schema, dropped on cleanup (serialized via a mutex so parallel schema drops do not exhaust PostgreSQL's `max_locks_per_transaction`). Admin handles keep `SetMaxIdleConns(0)` and returned Postgres configs cap pool connections (`MaxOpenConns: 8`, `MaxIdleConns: 1`) so parallel tests do not exhaust PostgreSQL `max_connections`.
- `DatabaseConfig(t)` owns a separate PostgreSQL database for database-wide disk-pressure measurements; test credentials require CREATEDB, and cleanup drops only that generated database. It uses the existing SQLite temp-file path on SQLite. Schema-only fixtures still use `Config`.
- `SQLiteTemplate` caches a once-per-process migrated SQLite database in memory (`Copy(t, dst, init)`) so individual tests copy bytes instead of replaying every migration.
- Test files must obtain database config here, never by hardcoding a driver, so CI can switch backends. CI scopes `Go tests (PostgreSQL)` dynamically to packages whose test binaries import `internal/testdb`; SQLite-only test packages should not import `internal/testdb`.

## Verification
- `go test ./...` (SQLite)
- `KY_TEST_POSTGRES_DSN=... go test -count=1 ./...` (PostgreSQL)

## Child DOX Index
None.
