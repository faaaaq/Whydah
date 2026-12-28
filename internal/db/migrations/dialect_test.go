package migrations

import "testing"

func TestDialectFromDriverName(t *testing.T) {
	if got := DialectFromDriverName("pgx/v5"); got != DialectPostgres {
		t.Fatalf("DialectFromDriverName(pgx/v5) = %q", got)
	}
	if got := DialectFromDriverName("sqlite"); got != DialectSQLite {
		t.Fatalf("DialectFromDriverName(sqlite) = %q", got)
	}
}

func TestBindPlaceholders(t *testing.T) {
	if got := BindPlaceholders(`INSERT INTO schema_meta (key, value) VALUES (?, ?)`, DialectSQLite); got != `INSERT INTO schema_meta (key, value) VALUES (?, ?)` {
		t.Fatalf("sqlite bind = %q", got)
	}
	if got := BindPlaceholders(`INSERT INTO schema_meta (key, value) VALUES (?, ?)`, DialectPostgres); got != `INSERT INTO schema_meta (key, value) VALUES ($1, $2)` {
		t.Fatalf("postgres bind = %q", got)
	}
	if got := BindPlaceholders(`SELECT 'what?', 'it''s?' WHERE x = ?`, DialectPostgres); got != `SELECT 'what?', 'it''s?' WHERE x = $1` {
		t.Fatalf("postgres literal bind = %q", got)
	}
}
