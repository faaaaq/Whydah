// Package migrations applies the SQL-first schema with checksums that remain
// byte-compatible with the Node.js migration runner in `packages/core/src/db`.
package migrations

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path"
	"regexp"
	"sort"
	"strings"
)

const createMetaTable = `CREATE TABLE IF NOT EXISTS schema_meta (
  key TEXT PRIMARY KEY NOT NULL,
  value TEXT NOT NULL
)`

// Migration is one immutable SQL migration file.
type Migration struct {
	Name     string
	SQL      string
	Checksum string
}

// Loader reads migration files from disk in dialect-specific directories.
type Loader struct{}

// Load returns migrations sorted by filename for the given dialect.
func (Loader) Load(dir string, dialect Dialect) ([]Migration, error) {
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	return LoadFS(os.DirFS(dir), ".", dialect)
}

// LoadFS returns migrations sorted by filename for the given dialect from an
// fs.FS rooted at the migrations directory (which contains the postgres `pg/`
// subdirectory).
func LoadFS(fsys fs.FS, dir string, dialect Dialect) ([]Migration, error) {
	source := dir
	if dialect == DialectPostgres {
		source = path.Join(dir, "pg")
	}
	if _, err := fs.Stat(fsys, source); err != nil {
		if errors.Is(err, fs.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	entries, err := fs.ReadDir(fsys, source)
	if err != nil {
		return nil, err
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".sql") {
			continue
		}
		names = append(names, entry.Name())
	}
	sort.Strings(names)
	out := make([]Migration, 0, len(names))
	for _, name := range names {
		raw, err := fs.ReadFile(fsys, path.Join(source, name))
		if err != nil {
			return nil, err
		}
		sql := strings.ReplaceAll(string(raw), "\r\n", "\n")
		out = append(out, Migration{Name: name, SQL: sql, Checksum: Checksum(sql)})
	}
	return out, nil
}

// Checksum returns the first 16 hex characters of the SHA-256 hash of the
// normalized SQL.
func Checksum(sql string) string {
	sum := sha256.Sum256([]byte(sql))
	return hex.EncodeToString(sum[:])[:16]
}

// legacyChecksum reproduces the pre-normalization CRLF checksum.
func legacyChecksum(sql string) string {
	sum := sha256.Sum256([]byte(strings.ReplaceAll(sql, "\n", "\r\n")))
	return hex.EncodeToString(sum[:])[:16]
}

var statementSeparator = regexp.MustCompile(`;\s*\n`)

func statements(sql string) []string {
	split := statementSeparator.Split(sql, -1)
	out := make([]string, 0, len(split))
	for _, part := range split {
		part = strings.TrimSpace(part)
		if part == "" {
			continue
		}
		if !strings.HasSuffix(part, ";") {
			part += ";"
		}
		out = append(out, part)
	}
	return out
}

// Apply runs forward migrations inside one transaction and returns the newly
// applied migration names.
func Apply(ctx context.Context, db *sql.DB, migrations []Migration, dialect Dialect) ([]string, error) {
	if _, err := db.ExecContext(ctx, bindPlaceholders(createMetaTable, dialect)); err != nil {
		return nil, fmt.Errorf("migrations: create schema_meta: %w", err)
	}
	rows, err := db.QueryContext(ctx, `SELECT key, value FROM schema_meta WHERE key LIKE 'migration:%'`)
	if err != nil {
		return nil, fmt.Errorf("migrations: read schema_meta: %w", err)
	}
	applied := make(map[string]string)
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			_ = rows.Close()
			return nil, fmt.Errorf("migrations: scan schema_meta: %w", err)
		}
		applied[strings.TrimPrefix(key, "migration:")] = value
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, fmt.Errorf("migrations: read schema_meta: %w", err)
	}
	if err := rows.Close(); err != nil {
		return nil, fmt.Errorf("migrations: read schema_meta: %w", err)
	}

	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return nil, fmt.Errorf("migrations: begin: %w", err)
	}
	defer func() { _ = tx.Rollback() }()
	appliedNames := make([]string, 0, len(migrations))
	for _, migration := range migrations {
		previous, found := applied[migration.Name]
		if found {
			if previous == migration.Checksum {
				continue
			}
			if previous == legacyChecksum(migration.SQL) {
				if _, err := tx.ExecContext(ctx,
					bindPlaceholders(`UPDATE schema_meta SET value = ? WHERE key = ?`, dialect),
					migration.Checksum, "migration:"+migration.Name,
				); err != nil {
					return nil, fmt.Errorf("migrations: update checksum: %w", err)
				}
				continue
			}
			return nil, fmt.Errorf("migration %s was modified after being applied (checksum mismatch). Migrations are immutable; add a new migration instead.", migration.Name)
		}
		for _, statement := range statements(migration.SQL) {
			if _, err := tx.ExecContext(ctx, statement); err != nil {
				return nil, fmt.Errorf("migrations: apply %s: %w", migration.Name, err)
			}
		}
		if _, err := tx.ExecContext(ctx,
			bindPlaceholders(`INSERT INTO schema_meta (key, value) VALUES (?, ?)`, dialect),
			"migration:"+migration.Name, migration.Checksum,
		); err != nil {
			return nil, fmt.Errorf("migrations: record %s: %w", migration.Name, err)
		}
		appliedNames = append(appliedNames, migration.Name)
	}
	if err := tx.Commit(); err != nil {
		return nil, fmt.Errorf("migrations: commit: %w", err)
	}
	return appliedNames, nil
}
