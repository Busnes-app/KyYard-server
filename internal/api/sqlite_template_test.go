package api_test

import (
	"context"
	"testing"

	"github.com/Busnes-app/kyyard-server/internal/config"
	"github.com/Busnes-app/kyyard-server/internal/store"
	"github.com/Busnes-app/kyyard-server/internal/testdb"
)

// Replaying every migration per test under -race cost this package most of its run time and
// pushed it past go test's 10-minute timeout. store.Open on a fresh file only migrates, so
// each test copies one database migrated once per process instead.
var sqliteTemplate testdb.SQLiteTemplate

// copyMigratedSQLite writes a fully migrated database to dst, which must not exist yet.
func copyMigratedSQLite(t *testing.T, dst string) {
	t.Helper()
	sqliteTemplate.Copy(t, dst, func(dsn string) error {
		st, err := store.Open(context.Background(), config.DatabaseConfig{Driver: "sqlite", DSN: dsn})
		if err != nil {
			return err
		}
		return st.Close() // checkpoints the WAL into the main file
	})
}
