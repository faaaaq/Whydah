// Command whydah is the Go implementation entrypoint used by the migration
// spike. It exposes database migration, serve, and version commands.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io/fs"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/faaaaq/whydah"
	"github.com/faaaaq/whydah/internal/artwork"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/config"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/db/migrations"
	"github.com/faaaaq/whydah/internal/embedded"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/modules"
	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/requests"
	"github.com/faaaaq/whydah/internal/security/secretbox"
	"github.com/faaaaq/whydah/internal/server"
	"github.com/faaaaq/whydah/internal/settings"
	"github.com/faaaaq/whydah/internal/subsonic"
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
	case "supervisor":
		os.Exit(embedded.RunSupervisor())
		return nil
	case "__fetch-ip":
		if err := embedded.FetchIP(); err != nil {
			return err
		}
		return nil
	case "__azire-portforward":
		if err := embedded.AzirePortForwardHelper(); err != nil {
			return err
		}
		return nil
	case "health":
		resp, err := http.Get("http://127.0.0.1:8787/api/v1/health")
		if err != nil {
			return err
		}
		defer resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode >= 300 {
			return fmt.Errorf("health check failed: HTTP %d", resp.StatusCode)
		}
		return nil
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}

func runMigrate(args []string) error {
	fsFlags := flag.NewFlagSet("migrate", flag.ContinueOnError)
	dir := fsFlags.String("dir", "", "migrations directory (defaults to WHYDAH_MIGRATIONS_DIR or embedded)")
	if err := fsFlags.Parse(args); err != nil {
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
	fsFlags := flag.NewFlagSet("serve", flag.ContinueOnError)
	if err := fsFlags.Parse(args); err != nil {
		return err
	}
	cfg := config.Load()
	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: logLevel(cfg.LogLevel)}))
	if cfg.ConfigDir != "" {
		if err := os.MkdirAll(cfg.ConfigDir, 0o755); err != nil {
			return fmt.Errorf("create config dir: %w", err)
		}
	}
	dbHandle, err := whydahdb.Open(cfg)
	if err != nil {
		return err
	}
	defer dbHandle.Close()

	dialect := migrations.DialectFromDriverName(cfg.DB.Driver)
	loaded, err := loadMigrations(os.Getenv("WHYDAH_MIGRATIONS_DIR"), dialect)
	if err != nil {
		return err
	}
	applied, err := migrations.Apply(context.Background(), dbHandle, loaded, dialect)
	if err != nil {
		return err
	}
	if len(applied) > 0 {
		logger.Info("applied database migrations", "applied", applied)
	}

	raw := whydahdb.NewRaw(dbHandle, cfg.DB.Driver)
	settingsStore := settings.NewStore(raw)
	initial, err := settingsStore.Load(context.Background(), true)
	if err != nil {
		return err
	}
	requested := os.Getenv("WHYDAH_MODULES")
	moduleRegistry := modules.Resolve(modules.ResolutionInput{
		Available:    modules.Availability(envMap()),
		Requested:    requested,
		BaseDefaults: strings.TrimSpace(strings.ToLower(requested)) == "base",
		Overrides:    initial.Modules,
	})
	var enabledKinds []string
	for _, kind := range moduleRegistry.LibraryKindsForModules() {
		enabledKinds = append(enabledKinds, kind.ID)
	}
	if err := catalog.SeedDefaults(context.Background(), raw, enabledKinds); err != nil {
		return fmt.Errorf("seed defaults: %w", err)
	}
	authService := auth.NewService(raw, auth.Options{
		SessionIdleMinutes:  initial.Auth.SessionIdleMinutes,
		SessionAbsoluteDays: initial.Auth.SessionAbsoluteDays,
		Logger:              logger,
	})
	secrets, err := secretbox.FromEnvOrFile(cfg.ConfigDir, cfg.SecretKey)
	if err != nil {
		return fmt.Errorf("secret box: %w", err)
	}
	subsonicService := subsonic.NewService(raw, secrets)
	artworkService := artwork.NewService(raw, cfg.ConfigDir, logger)
	metadataRegistry := providers.NewRegistry[metadata.Provider]("metadata", "1", logger)
	metadataService := metadata.NewService(metadata.Options{
		DB:       raw,
		Registry: metadataRegistry,
		Logger:   logger,
		TTL: metadata.TTLMinutes{
			Search:   initial.Metadata.CacheTTLMinutes.Search,
			Item:     initial.Metadata.CacheTTLMinutes.Item,
			Trending: initial.Metadata.CacheTTLMinutes.Trending,
			Artwork:  initial.Metadata.CacheTTLMinutes.Artwork,
		},
		Breaker: metadata.BreakerConfig{
			Threshold:  initial.Metadata.CircuitBreakerThreshold,
			CooldownMs: int64(initial.Metadata.CircuitBreakerCooldownSec) * 1000,
		},
	})
	if err := metadataService.ConfigureProviders(context.Background(), secrets); err != nil {
		return fmt.Errorf("configure metadata providers: %w", err)
	}
	catalogService := catalog.NewService(raw)
	requestService := requests.NewService(requests.Options{
		DB:       raw,
		Logger:   logger,
		Metadata: metadataService,
		Catalog:  catalogService,
	})
	requestLists := requests.NewListService(requests.ListOptions{
		DB:       raw,
		Logger:   logger,
		Metadata: metadataService,
		Requests: requestService,
		Settings: settingsStore,
		Secrets:  secrets,
	})
	api := server.New(server.Options{
		Config:       cfg,
		DB:           raw,
		Auth:         authService,
		Settings:     settingsStore,
		Modules:      moduleRegistry,
		Logger:       logger,
		Subsonic:     subsonicService,
		Secrets:      secrets,
		Artwork:      artworkService,
		Catalog:      catalogService,
		Metadata:     metadataService,
		Requests:     requestService,
		RequestLists: requestLists,
		FFmpeg:       cfg.FFmpegPath,
	})
	if api.VPN() != nil {
		api.VPN().Start()
		defer api.VPN().Stop()
	}
	if api.Announcements() != nil {
		api.Announcements().Start(context.Background())
		defer api.Announcements().Stop()
	}
	if api.Jobs() != nil {
		api.Jobs().Start()
		defer api.Jobs().Stop(20_000)
	}
	if api.JobScheduler() != nil {
		schedules := []jobs.ScheduleSpec{
			{JobType: "downloads.refresh", Cron: "* * * * *"},
			{JobType: "seeding.check", Cron: "* * * * *"},
			{JobType: "maintenance.cleanup", Cron: "17 4 * * *"},
			{JobType: "storage.check", Cron: "*/15 * * * *"},
			{JobType: "announcements.poll", Cron: "*/2 * * * *"},
			{JobType: "import_list.sync", Cron: "23 * * * *"},
			{JobType: "maintenance.expire_items", Cron: "43 4 * * *"},
			{JobType: "request_list.sync", Cron: "37 */6 * * *"},
			{JobType: "requests.cleanup_watched", Cron: "53 4 * * *"},
			{JobType: "maintenance.cleanup_watched_items", Cron: "47 4 * * *"},
			{JobType: "watch.sync", Cron: "*/30 * * * *"},
			{JobType: "watch.sessions", Cron: "*/2 * * * *"},
			{JobType: "watch.state_sync", Cron: "17,47 * * * *"},
			{JobType: "scan.reconcile", Cron: "0 */6 * * *"},
			{JobType: "metadata.series_air_times", Cron: "23 * * * *"},
			{JobType: "search.monitored", Cron: "*/30 * * * *", Payload: map[string]any{"scheduled": true}},
		}
		if moduleRegistry.IsEnabled("vpn") {
			schedules = append(schedules,
				jobs.ScheduleSpec{JobType: "vpn.health", Cron: "*/2 * * * *"},
				jobs.ScheduleSpec{JobType: "vpn.port_forward", Cron: "17 */6 * * *"},
			)
		}
		if moduleRegistry.IsEnabled("music") {
			schedules = append(schedules,
				jobs.ScheduleSpec{JobType: "music.wanted", Cron: "29 * * * *"},
				jobs.ScheduleSpec{JobType: "music.monitor", Cron: "19 * * * *"},
			)
		}
		for _, spec := range schedules {
			if err := api.JobScheduler().Ensure(spec); err != nil {
				logger.Warn("could not ensure schedule", "jobType", spec.JobType, "err", err)
			}
		}
		playbackSchedules := []string{"maintenance.cleanup_watched_items", "watch.sync", "watch.sessions", "watch.state_sync"}
		for _, jobType := range playbackSchedules {
			if moduleRegistry.IsEnabled("playback") {
				_ = api.JobScheduler().Enable(jobType)
			} else {
				_ = api.JobScheduler().Disable(jobType)
			}
		}
		requestSchedules := []string{"request_list.sync", "requests.cleanup_watched"}
		for _, jobType := range requestSchedules {
			active := moduleRegistry.IsEnabled("requests")
			if jobType == "requests.cleanup_watched" {
				active = active && moduleRegistry.IsEnabled("playback")
			}
			if active {
				_ = api.JobScheduler().Enable(jobType)
			} else {
				_ = api.JobScheduler().Disable(jobType)
			}
		}
		subtitleSchedules := []jobs.ScheduleSpec{
			{JobType: "subtitle.wanted", Cron: "41 */6 * * *"},
			{JobType: "subtitle.upgrades", Cron: "41 3 * * *"},
			{JobType: "subtitle.inventory", Cron: "9 5 * * 0"},
		}
		for _, spec := range subtitleSchedules {
			if err := api.JobScheduler().Ensure(spec); err != nil {
				logger.Warn("could not ensure schedule", "jobType", spec.JobType, "err", err)
			}
			if moduleRegistry.IsEnabled("subtitles") {
				if err := api.JobScheduler().Enable(spec.JobType); err != nil {
					logger.Warn("could not enable schedule", "jobType", spec.JobType, "err", err)
				}
			} else {
				if err := api.JobScheduler().Disable(spec.JobType); err != nil {
					logger.Warn("could not disable schedule", "jobType", spec.JobType, "err", err)
				}
			}
		}
		api.JobScheduler().Start()
		defer api.JobScheduler().Stop()
	}
	httpServer := &http.Server{
		Addr:              netAddr(cfg),
		Handler:           api.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}
	logger.Info("whydah api listening", "host", cfg.Host, "port", cfg.Port, "driver", cfg.DB.Driver)
	stop := make(chan os.Signal, 1)
	signal.Notify(stop, os.Interrupt, syscall.SIGTERM)
	errCh := make(chan error, 1)
	go func() { errCh <- httpServer.ListenAndServe() }()
	select {
	case err := <-errCh:
		if errors.Is(err, http.ErrServerClosed) {
			return nil
		}
		return err
	case <-stop:
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		return httpServer.Shutdown(ctx)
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

func envMap() map[string]string {
	out := map[string]string{}
	for _, entry := range os.Environ() {
		key, value, ok := strings.Cut(entry, "=")
		if ok {
			out[key] = value
		}
	}
	return out
}

func logLevel(value string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(value)) {
	case "debug", "trace":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func netAddr(cfg config.Config) string {
	return cfg.Host + ":" + strconv.Itoa(cfg.Port)
}
