// Package db opens the Whydah database with the drivers and pragmas needed by
// the Go implementation. SQLite uses the pure-Go driver so the binary can be
// built without CGO; PostgreSQL uses pgx/v5 through database/sql.
package db

import (
	"database/sql"
	"fmt"
	"os"

	"github.com/faaaaq/whydah/internal/config"

	_ "github.com/jackc/pgx/v5/stdlib"
	_ "modernc.org/sqlite"
)

const sqliteDriver = "sqlite"

// Open creates a *sql.DB for the configured driver. The caller owns the
// returned handle and must close it.
func Open(cfg config.Config) (*sql.DB, error) {
	switch cfg.DB.Driver {
	case config.DBDriverSQLite:
		if cfg.DataDir != "" {
			if err := os.MkdirAll(cfg.DataDir, 0o755); err != nil {
				return nil, fmt.Errorf("create data dir: %w", err)
			}
		}
		handle, err := sql.Open(sqliteDriver, cfg.DB.URL)
		if err != nil {
			return nil, fmt.Errorf("open sqlite: %w", err)
		}
		for _, pragma := range []string{
			"PRAGMA journal_mode = WAL",
			"PRAGMA foreign_keys = ON",
			"PRAGMA busy_timeout = 5000",
			"PRAGMA synchronous = NORMAL",
			"PRAGMA temp_store = MEMORY",
			"PRAGMA cache_size = -32000",
		} {
			if _, err := handle.Exec(pragma); err != nil {
				_ = handle.Close()
				return nil, fmt.Errorf("sqlite pragma: %w", err)
			}
		}
		return handle, nil
	case config.DBDriverPostgres:
		handle, err := sql.Open("pgx/v5", cfg.DB.URL)
		if err != nil {
			return nil, fmt.Errorf("open postgres: %w", err)
		}
		handle.SetMaxOpenConns(12)
		return handle, nil
	default:
		return nil, fmt.Errorf("unsupported database driver %q", cfg.DB.Driver)
	}
}
