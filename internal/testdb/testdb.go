// Package testdb hands tests an isolated database configuration.
//
// Default backend is a throwaway SQLite file. Set KY_TEST_POSTGRES_DSN to run
// the same tests against a real Postgres instance; each caller gets its own
// schema, dropped on cleanup.
package testdb

import (
	"context"
	"database/sql"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/Busnes-app/kyyard-server/internal/config"
	"github.com/google/uuid"
)

// SQLiteTemplate caches a freshly initialized SQLite database in memory once per
// test binary so individual tests copy the migrated bytes instead of replaying
// every schema migration.
type SQLiteTemplate struct {
	once sync.Once
	data []byte
	err  error
}

// Copy writes the cached SQLite database to dst, which must not exist yet.
// init runs once per process with a temporary path and must close its handle so
// WAL frames are checkpointed into the main file before returning.
func (s *SQLiteTemplate) Copy(t *testing.T, dst string, init func(dsn string) error) {
	t.Helper()
	s.once.Do(func() {
		dir, err := os.MkdirTemp("", "kyyard-sqlite-template-")
		if err != nil {
			s.err = err
			return
		}
		defer os.RemoveAll(dir)

		src := filepath.Join(dir, "template.db")
		if err := init(src); err != nil {
			s.err = err
			return
		}
		if fi, err := os.Stat(src + "-wal"); err == nil && fi.Size() > 0 {
			s.err = os.ErrInvalid
			return
		}
		data, err := os.ReadFile(src)
		if err != nil {
			s.err = err
			return
		}
		s.data = data
	})
	if s.err != nil {
		t.Fatalf("testdb: sqlite template: %v", s.err)
	}
	if err := os.WriteFile(dst, s.data, 0o600); err != nil {
		t.Fatalf("testdb: copy sqlite template: %v", err)
	}
}

// Config returns a database config pointing at an isolated, empty database.
func Config(t *testing.T) config.DatabaseConfig {
	t.Helper()

	dsn := os.Getenv("KY_TEST_POSTGRES_DSN")
	if dsn == "" {
		return config.DatabaseConfig{
			Driver: "sqlite",
			DSN:    filepath.Join(t.TempDir(), "test.db"),
		}
	}
	return postgresConfig(t, dsn)
}

// pgDropMu serializes DROP SCHEMA ... CASCADE across parallel tests. Each drop
// acquires AccessExclusiveLocks on every table and index in the schema; letting
// dozens run at once can exceed PostgreSQL's default max_locks_per_transaction.
var pgDropMu sync.Mutex

func postgresConfig(t *testing.T, dsn string) config.DatabaseConfig {
	t.Helper()

	// The "pgx" driver is registered by the store package, which every caller imports.
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("testdb: open postgres: %v", err)
	}
	admin.SetMaxOpenConns(1)
	admin.SetMaxIdleConns(0)

	schema := "t_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(context.Background(), "CREATE SCHEMA "+schema); err != nil {
		_ = admin.Close()
		t.Fatalf("testdb: create schema %s: %v", schema, err)
	}

	t.Cleanup(func() {
		pgDropMu.Lock()
		_, _ = admin.ExecContext(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		pgDropMu.Unlock()
		_ = admin.Close()
	})

	sep := "?"
	if strings.Contains(dsn, "?") {
		sep = "&"
	}

	return config.DatabaseConfig{
		Driver:       "postgres",
		DSN:          dsn + sep + "search_path=" + schema,
		MaxOpenConns: 8,
		MaxIdleConns: 1,
	}
}

// DatabaseConfig owns the whole database when a test measures database-wide
// disk usage. A schema cannot isolate pg_database_size from other fixtures.
// PostgreSQL test credentials need CREATEDB; production never calls this helper.
func DatabaseConfig(t *testing.T) config.DatabaseConfig {
	t.Helper()
	dsn := os.Getenv("KY_TEST_POSTGRES_DSN")
	if dsn == "" {
		return Config(t)
	}
	endpoint, err := url.Parse(dsn)
	if err != nil || (endpoint.Scheme != "postgres" && endpoint.Scheme != "postgresql") {
		t.Fatal("testdb: dedicated database requires a PostgreSQL URI")
	}
	admin, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Fatalf("testdb: open PostgreSQL: %v", err)
	}
	admin.SetMaxOpenConns(1)
	admin.SetMaxIdleConns(0)
	name := "t_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err := admin.ExecContext(context.Background(), "CREATE DATABASE "+name); err != nil {
		admin.Close()
		t.Fatalf("testdb: create dedicated database (requires CREATEDB): %v", err)
	}
	t.Cleanup(func() {
		_, err := admin.ExecContext(context.Background(), "DROP DATABASE "+name+" WITH (FORCE)")
		if err != nil {
			t.Errorf("testdb: drop owned database %s: %v", name, err)
		}
		admin.Close()
	})
	endpoint.Path = "/" + name
	endpoint.RawPath = ""
	query := endpoint.Query()
	query.Del("search_path")
	endpoint.RawQuery = query.Encode()
	return config.DatabaseConfig{
		Driver:       "postgres",
		DSN:          endpoint.String(),
		MaxOpenConns: 8,
		MaxIdleConns: 1,
	}
}
