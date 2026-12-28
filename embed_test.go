package whydah_test

import (
	"io/fs"
	"testing"

	"github.com/faaaaq/whydah"
	"github.com/faaaaq/whydah/internal/db/migrations"
)

func TestEmbeddedMigrationsLoad(t *testing.T) {
	root, err := fs.Sub(whydah.MigrationsFS, "packages/core/drizzle")
	if err != nil {
		t.Fatalf("fs.Sub: %v", err)
	}
	for _, dialect := range []migrations.Dialect{migrations.DialectSQLite, migrations.DialectPostgres} {
		loaded, err := migrations.LoadFS(root, ".", dialect)
		if err != nil {
			t.Fatalf("load %s: %v", dialect, err)
		}
		if len(loaded) == 0 {
			t.Fatalf("load %s: no migrations embedded", dialect)
		}
		if loaded[0].Name != "0000_init.sql" {
			t.Fatalf("load %s: first migration = %q", dialect, loaded[0].Name)
		}
	}
}
