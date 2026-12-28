// Command whydah is the Go implementation entrypoint used by the migration
// spike. It currently exposes database migration plus a minimal health server.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"github.com/faaaaq/whydah"
	"github.com/faaaaq/whydah/internal/config"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/db/migrations"
)

const version = "0.1.0-spike"

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return errors.New("usage: whydah <serve|migrate|version>")
	}
	switch args[0] {
	case "migrate":
		return runMigrate(args[1:])
	case "serve":
		return runServe(args[1:])
	case "version":
		fmt.Println(version)
		return nil
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runMigrate(args []string) error {
	fs := flag.NewFlagSet("migrate", flag.ContinueOnError)
	dir := fs.String("dir", "", "migrations directory (defaults to WHYDAH_MIGRATIONS_DIR)")
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := config.Load()
	migrationsDir := *dir
	if migrationsDir == "" {
		migrationsDir = os.Getenv("WHYDAH_MIGRATIONS_DIR")
	}
	dialect := migrations.DialectFromDriverName(cfg.DB.Driver)
	loaded, err := loadMigrations(migrationsDir, dialect)
	if err != nil {
		return err
	}
	db, err := whydahdb.Open(cfg)
	if err != nil {
		return err
	}
	defer db.Close()
	applied, err := migrations.Apply(context.Background(), db, loaded, dialect)
	if err != nil {
		return err
	}
	if len(applied) == 0 {
		fmt.Println("migrations: already up to date")
		return nil
	}
	for _, name := range applied {
		fmt.Printf("migrations: applied %s\n", name)
	}
	return nil
}

func runServe(args []string) error {
	fs := flag.NewFlagSet("serve", flag.ContinueOnError)
	if err := fs.Parse(args); err != nil {
		return err
	}
	cfg := config.Load()
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/health", func(w http.ResponseWriter, r *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"ok":       true,
			"uptimeMs": time.Since(startTime).Milliseconds(),
			"version":  version,
		})
	})
	server := &http.Server{
		Addr:              netAddr(cfg),
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
	}
	logger.Info("whydah api listening", "host", cfg.Host, "port", cfg.Port, "driver", cfg.DB.Driver)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	errCh := make(chan error, 1)
	go func() { errCh <- server.ListenAndServe() }()
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-stop:
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return server.Shutdown(ctx)
	}
}

func loadMigrations(dir string, dialect migrations.Dialect) ([]migrations.Migration, error) {
	if dir != "" {
		loaded, err := (migrations.Loader{}).Load(dir, dialect)
		if err != nil {
			return nil, fmt.Errorf("migrations dir %s: %w", dir, err)
		}
		return loaded, nil
	}
	embedded, err := fs.Sub(whydah.MigrationsFS, "packages/core/drizzle")
	if err != nil {
		return nil, fmt.Errorf("embedded migrations: %w", err)
	}
	return migrations.LoadFS(embedded, ".", dialect)
}

var startTime = time.Now()

func netAddr(cfg config.Config) string {
	return cfg.Host + ":" + strconv.Itoa(cfg.Port)
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(value)
}
