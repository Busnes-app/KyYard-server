package store

import (
	"database/sql"
	"time"

	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/stdlib"
)

// pgConnectTimeout bounds each PostgreSQL dial unless the DSN sets connect_timeout. database/sql
// opens connections for waiting callers in one background goroutine with no deadline of its
// own: without this, one dial that is accepted and never answered (a saturated router) holds
// every pool slot queued behind it until TCP gives up, about two minutes, while callers wait.
const pgConnectTimeout = 5 * time.Second

// pgConfig parses dsn and bounds its dials by pgConnectTimeout unless it sets a non-zero
// connect_timeout of its own.
func pgConfig(dsn string) (*pgx.ConnConfig, error) {
	cfg, err := pgx.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	if cfg.ConnectTimeout <= 0 {
		cfg.ConnectTimeout = pgConnectTimeout
	}
	return cfg, nil
}

// openPGPool opens a PostgreSQL pool whose dials are bounded (pgConfig).
func openPGPool(dsn string) (*sql.DB, error) {
	cfg, err := pgConfig(dsn)
	if err != nil {
		return nil, err
	}
	return stdlib.OpenDB(*cfg), nil
}
