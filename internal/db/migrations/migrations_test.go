package migrations

import (
	"context"
	"database/sql"
	"path/filepath"
	"strings"
	"testing"

	_ "modernc.org/sqlite"
)

func migrationDir(t *testing.T) string {
	t.Helper()
	return filepath.Join("..", "..", "..", "packages", "core", "drizzle")
}

func TestLoadMigrationCatalog(t *testing.T) {
	loader := Loader{}
	sqlite, err := loader.Load(migrationDir(t), "sqlite")
	if err != nil {
		t.Fatalf("Load(sqlite) error = %v", err)
	}
	postgres, err := loader.Load(migrationDir(t), "postgres")
	if err != nil {
		t.Fatalf("Load(postgres) error = %v", err)
	}
	if len(sqlite) == 0 || len(sqlite) != len(postgres) {
		t.Fatalf("migration counts differ: sqlite=%d postgres=%d", len(sqlite), len(postgres))
	}
	for i := range sqlite {
		if sqlite[i].Name != postgres[i].Name {
			t.Fatalf("migration %d names differ: sqlite=%q postgres=%q", i, sqlite[i].Name, postgres[i].Name)
		}
	}
	if sqlite[0].Name != "0000_init.sql" || postgres[0].Name != "0000_init.sql" {
		t.Fatalf("unexpected first migration: %q", sqlite[0].Name)
	}
}

func TestApplySQLiteMigrations(t *testing.T) {
	migrations, err := (Loader{}).Load(migrationDir(t), "sqlite")
	if err != nil {
		t.Fatalf("Load() error = %v", err)
	}
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	defer db.Close()
	applied, err := Apply(context.Background(), db, migrations, DialectSQLite)
	if err != nil {
		t.Fatalf("Apply() error = %v", err)
	}
	if len(applied) != len(migrations) {
		t.Fatalf("applied %d migrations, want %d", len(applied), len(migrations))
	}
	var count int
	if err := db.QueryRow(`SELECT COUNT(*) FROM schema_meta`).Scan(&count); err != nil {
		t.Fatalf("count schema_meta: %v", err)
	}
	if count != len(migrations) {
		t.Fatalf("schema_meta rows = %d, want %d", count, len(migrations))
	}
	again, err := Apply(context.Background(), db, migrations, DialectSQLite)
	if err != nil {
		t.Fatalf("Apply() second time error = %v", err)
	}
	if len(again) != 0 {
		t.Fatalf("second Apply() returned %d migrations, want 0", len(again))
	}
}

func TestChecksumNormalization(t *testing.T) {
	if got := Checksum(strings.ReplaceAll("SELECT 1\r\nSELECT 2\n", "\r\n", "\n")); got != Checksum("SELECT 1\nSELECT 2\n") {
		t.Fatalf("Checksum() is not CRLF-normalized: %q", got)
	}
}
