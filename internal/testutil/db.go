// Package testutil provides shared fixtures for Go tests.
package testutil

import (
	"context"
	"io/fs"
	"path/filepath"
	"testing"

	"github.com/faaaaq/whydah"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/config"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/db/migrations"
)

// MigratedSQLite opens a temporary SQLite database and applies all embedded
// migrations. The handle is closed when the test finishes.
func MigratedSQLite(t *testing.T) *whydahdb.Raw {
	t.Helper()
	dir := t.TempDir()
	cfg := config.FromValues(map[string]string{
		"WHYDAH_DATA_DIR": dir,
		"WHYDAH_DB_URL":   filepath.Join(dir, "test.db"),
	})
	handle, err := whydahdb.Open(cfg)
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	t.Cleanup(func() { _ = handle.Close() })
	root, err := fs.Sub(whydah.MigrationsFS, "packages/core/drizzle")
	if err != nil {
		t.Fatalf("embedded migrations: %v", err)
	}
	loaded, err := migrations.LoadFS(root, ".", migrations.DialectSQLite)
	if err != nil {
		t.Fatalf("load migrations: %v", err)
	}
	if _, err := migrations.Apply(context.Background(), handle, loaded, migrations.DialectSQLite); err != nil {
		t.Fatalf("apply migrations: %v", err)
	}
	raw := whydahdb.NewRaw(handle, cfg.DB.Driver)
	if err := catalog.SeedDefaults(context.Background(), raw, []string{"movie", "series", "anime"}); err != nil {
		t.Fatalf("seed defaults: %v", err)
	}
	return raw
}
