// Package server implements the HTTP API layer of the Go Whydah server with the
// same middleware, authentication and CSRF rules as apps/server/src/app.ts.
package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/acquisition"
	"github.com/faaaaq/whydah/internal/announce"
	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/artwork"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/automation"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/config"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/downloads"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/httpclient"
	"github.com/faaaaq/whydah/internal/importer"
	"github.com/faaaaq/whydah/internal/importlists"
	"github.com/faaaaq/whydah/internal/indexers"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/librarysync"
	"github.com/faaaaq/whydah/internal/mediaserver"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/modules"
	"github.com/faaaaq/whydah/internal/music"
	"github.com/faaaaq/whydah/internal/notifications"
	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/requests"
	"github.com/faaaaq/whydah/internal/scan"
	"github.com/faaaaq/whydah/internal/search"
	"github.com/faaaaq/whydah/internal/security/secretbox"
	"github.com/faaaaq/whydah/internal/settings"
	"github.com/faaaaq/whydah/internal/storage"
	"github.com/faaaaq/whydah/internal/subsonic"
	"github.com/faaaaq/whydah/internal/subtitles"
	"github.com/faaaaq/whydah/internal/transcode"
	"github.com/faaaaq/whydah/internal/vpn"
)

// Constants shared with the Node server.
const (
	SessionCookie = "whydah_session"
	CSRFHeader    = "x-whydah-csrf"
)

var safeMethods = map[string]bool{
	http.MethodGet:     true,
	http.MethodHead:    true,
	http.MethodOptions: true,
}

var publicPaths = map[string]bool{
	"/api/v1/auth/status":        true,
	"/api/v1/auth/setup":         true,
	"/api/v1/auth/setup/modules": true,
	"/api/v1/auth/login":         true,
	"/api/v1/auth/oidc/login":    true,
	"/api/v1/auth/oidc/callback": true,
	"/api/v1/health":             true,
	"/api/v1/system/version":     true,
}

var libraryItemPath = regexp.MustCompile(`^/api/v1/library/[^/]+(/(credits|recommendations|franchise|episodes|artwork|artwork/(poster|fanart)))?$`)
var collectionItemPath = regexp.MustCompile(`^/api/v1/collections/[^/]+$`)

// Options configures the HTTP server.
type Options struct {
	Config         config.Config
	DB             *db.Raw
	Auth           *auth.Service
	Settings       *settings.Store
	Modules        *modules.Registry
	Logger         *slog.Logger
	Version        string
	StartedAt      time.Time
	Subsonic       *subsonic.Service
	Secrets        *secretbox.Box
	Artwork        *artwork.Service
	Catalog        *catalog.Service
	Metadata       *metadata.Service
	Requests       *requests.Service
	RequestLists   *requests.ListService
	Events         *events.Bus
	VPN            *vpn.Service
	VPNPortForward *vpn.PortForward
	Indexers       *indexers.Service
	Music          *music.Service
	FFmpeg         string
	StaticDir      string

	Subtitles         *subtitles.Service
	SubtitleInventory *subtitles.InventoryService
}

type rateEntry struct {
	count   int
	resetAt time.Time
}

// Server is the root HTTP handler for the Whydah API.
type Server struct {
	cfg       config.Config
	db        *db.Raw
	auth      *auth.Service
	settings  *settings.Store
	modules   *modules.Registry
	logger    *slog.Logger
	version   string
	startedAt time.Time

	rateMu      sync.Mutex
	attempts    map[string]*rateEntry
	subFailMu   sync.Mutex
	subFailures map[string]*rateEntry

	mediaAccountsMu sync.Mutex
	mediaAccounts   map[string]mediaAccountsCacheEntry
	mux             *http.ServeMux

	subsonicSvc       *subsonic.Service
	secrets           *secretbox.Box
	artworkSvc        *artwork.Service
	catalogSvc        *catalog.Service
	metadataSvc       *metadata.Service
	requestsSvc       *requests.Service
	requestListsSvc   *requests.ListService
	events            *events.Bus
	vpnSvc            *vpn.Service
	vpnPortForward    *vpn.PortForward
	downloadSvc       *downloads.Registry
	acquisitionSvc    *acquisition.Service
	indexerSvc        *indexers.Service
	automationSvc     *automation.Engine
	notificationSvc   *notifications.Service
	storageSvc        *storage.Service
	importListSvc     *importlists.Service
	searchSvc         *search.Service
	announceSvc       *announce.Service
	importerSvc       *importer.Service
	analyzerSvc       *scan.MediaAnalyzer
	transcodeSvc      *transcode.Service
	scannerSvc        *scan.LibraryScanner
	librarySyncSvc    *librarysync.Service
	mediaServerSvc    *mediaserver.Service
	mkvCleaner        *storage.MkvTitleCleaner
	subtitleSvc       *subtitles.Service
	subtitleInventory *subtitles.InventoryService
	musicSvc          *music.Service
	ffmpegPath        string
	ffprobePath       string
	staticDir         string
	jobsEngine        *jobs.Engine
	jobsScheduler     *jobs.Scheduler
}

// New builds a server with all current routes registered.
func New(opts Options) *Server {
	if opts.Logger == nil {
		opts.Logger = slog.Default()
	}
	if opts.StartedAt.IsZero() {
		opts.StartedAt = time.Now()
	}
	if opts.Version == "" {
		opts.Version = "1.5.1"
	}
	staticDir := opts.StaticDir
	if staticDir == "" {
		staticDir = opts.Config.StaticDir
	}
	if staticDir == "" {
		staticDir = findStaticDir()
	}
	ffmpegPath := opts.FFmpeg
	if ffmpegPath == "" {
		ffmpegPath = opts.Config.FFmpegPath
	}
	ffprobePath := opts.Config.FFprobePath
	if ffprobePath == "" {
		ffprobePath = "ffprobe"
	}
	s := &Server{
		cfg:             opts.Config,
		db:              opts.DB,
		auth:            opts.Auth,
		settings:        opts.Settings,
		modules:         opts.Modules,
		logger:          opts.Logger,
		version:         opts.Version,
		startedAt:       opts.StartedAt,
		attempts:        map[string]*rateEntry{},
		subFailures:     map[string]*rateEntry{},
		mux:             http.NewServeMux(),
		subsonicSvc:     opts.Subsonic,
		secrets:         opts.Secrets,
		artworkSvc:      opts.Artwork,
		catalogSvc:      opts.Catalog,
		metadataSvc:     opts.Metadata,
		requestsSvc:     opts.Requests,
		requestListsSvc: opts.RequestLists,
		ffmpegPath:      ffmpegPath,
		ffprobePath:     ffprobePath,
		staticDir:       staticDir,
		musicSvc:        opts.Music,
	}
	if s.musicSvc == nil && opts.DB != nil {
		s.musicSvc = music.NewService(music.Deps{
			DB: opts.DB, Logger: opts.Logger, Secrets: opts.Secrets, Settings: opts.Settings,
			ConfigDir: opts.Config.ConfigDir, StorageDir: opts.Config.StorageDir,
			FFmpegPath: s.ffmpegPath, FFprobePath: s.ffprobePath,
		})
		if err := s.musicSvc.Init(context.Background()); err != nil {
			opts.Logger.Warn("initialize music service", "err", err)
		}
	}
	if s.catalogSvc == nil && opts.DB != nil {
		s.catalogSvc = catalog.NewService(opts.DB)
	}
	if s.metadataSvc == nil && opts.DB != nil {
		registry := providers.NewRegistry[metadata.Provider]("metadata", "1", opts.Logger)
		service := metadata.NewService(metadata.Options{DB: opts.DB, Registry: registry, Logger: opts.Logger})
		if err := service.ConfigureProviders(context.Background(), opts.Secrets); err != nil {
			opts.Logger.Warn("configure metadata providers", "err", err)
		}
		s.metadataSvc = service
	}
	if s.requestsSvc == nil && opts.DB != nil {
		s.requestsSvc = requests.NewService(requests.Options{
			DB:       opts.DB,
			Logger:   opts.Logger,
			Metadata: s.metadataSvc,
			Catalog:  s.catalogSvc,
		})
	}
	if s.requestListsSvc == nil && opts.DB != nil {
		s.requestListsSvc = requests.NewListService(requests.ListOptions{
			DB:       opts.DB,
			Logger:   opts.Logger,
			Metadata: s.metadataSvc,
			Requests: s.requestsSvc,
			Settings: opts.Settings,
			Secrets:  opts.Secrets,
		})
	}
	if opts.Events == nil && opts.DB != nil {
		opts.Events = events.New(opts.DB, opts.Logger)
	}
	s.events = opts.Events
	if opts.VPN != nil {
		s.vpnSvc = opts.VPN
	} else if opts.DB != nil {
		registry, err := vpn.NewRegistry(opts.Logger, vpn.RegistryOptions{
			SidecarURL:   opts.Config.VPNSidecarURL,
			SidecarKey:   opts.Config.VPNSidecarKey,
			ControlURL:   opts.Config.VPNControlURL,
			ControlToken: opts.Config.VPNControlKey,
		})
		if err != nil {
			opts.Logger.Warn("register vpn providers", "err", err)
		} else {
			isolated := opts.Config.VPNIsolated || opts.Config.VPNEmbedded
			s.vpnSvc = vpn.NewService(vpn.Options{
				DB:                opts.DB,
				Registry:          registry,
				Logger:            opts.Logger,
				Secrets:           opts.Secrets,
				Events:            s.events,
				IsolationVerified: func() bool { return isolated },
			})
		}
	}
	if opts.VPNPortForward != nil {
		s.vpnPortForward = opts.VPNPortForward
	} else if s.vpnSvc != nil && opts.DB != nil {
		s.vpnPortForward = vpn.NewPortForward(vpn.PortForwardOptions{
			DB:       opts.DB,
			Logger:   opts.Logger,
			Secrets:  opts.Secrets,
			Registry: s.vpnSvc.Registry(),
		})
	}
	if opts.Indexers != nil {
		s.indexerSvc = opts.Indexers
	} else if opts.DB != nil {
		s.indexerSvc = indexers.NewService(indexers.Options{DB: opts.DB, Logger: opts.Logger, Secrets: opts.Secrets, Events: s.events})
	}
	if opts.DB != nil {
		s.downloadSvc = downloads.NewRegistry(opts.DB, opts.Secrets, opts.Logger)
		if err := s.downloadSvc.Configure(context.Background()); err != nil {
			opts.Logger.Warn("configure download clients", "err", err)
		}
		var acquisitionIndexers acquisition.TorrentFetcher
		if s.indexerSvc != nil {
			acquisitionIndexers = s.indexerSvc
		}
		var acquisitionSettings acquisition.SettingsLoader
		if s.settings != nil {
			acquisitionSettings = s.settings
		}
		s.acquisitionSvc = acquisition.NewService(acquisition.Options{
			DB: opts.DB, Logger: opts.Logger, Events: s.events, Clients: s.downloadSvc,
			Indexers: acquisitionIndexers, Settings: acquisitionSettings,
		})
		if s.vpnPortForward != nil {
			s.vpnPortForward.SetClients(func() []vpn.PortForwardClient {
				adapters := s.downloadSvc.List()
				out := make([]vpn.PortForwardClient, 0, len(adapters))
				for _, adapter := range adapters {
					out = append(out, downloadPortForwardClient{adapter: adapter})
				}
				return out
			})
		}
		s.notificationSvc = notifications.NewService(notifications.Options{
			DB: opts.DB, Logger: opts.Logger, Secrets: opts.Secrets,
		})
		s.importListSvc = importlists.NewService(importlists.Options{
			DB: opts.DB, Logger: opts.Logger, Metadata: s.metadataSvc, Catalog: s.catalogService(),
		})
		var metadataProvider search.MetadataProvider
		if s.metadataSvc != nil {
			metadataProvider = s.metadataSvc
		}
		var settingsLoader search.SettingsLoader
		if s.settings != nil {
			settingsLoader = s.settings
		}
		s.searchSvc = search.NewService(search.Options{
			DB: opts.DB, Logger: opts.Logger, Catalog: s.catalogService(), Indexers: s.indexerSvc,
			Metadata: metadataProvider, Settings: settingsLoader,
		})
		var announceSecrets announce.SecretBox
		if opts.Secrets != nil {
			announceSecrets = opts.Secrets
		}
		var announceIndexers announce.IndexerProvider
		if s.indexerSvc != nil {
			announceIndexers = s.indexerSvc
		}
		var announceAcquisition announce.AcquisitionClient
		if s.acquisitionSvc != nil {
			announceAcquisition = s.acquisitionSvc
		}
		var announceSearch announce.SearchEvaluator
		if s.searchSvc != nil {
			announceSearch = s.searchSvc
		}
		s.announceSvc = announce.NewService(announce.Options{
			DB: opts.DB, Logger: opts.Logger, Secrets: announceSecrets, Events: s.events,
			Indexers: announceIndexers, Acquisition: announceAcquisition, Search: announceSearch,
			RequestSearch: s.announcementRequestSearch, Notify: s.announcementNotify,
		})
		s.analyzerSvc = scan.NewMediaAnalyzer(scan.AnalyzerOptions{
			DB: opts.DB, Logger: opts.Logger, FFprobePath: s.ffprobePath,
		})
		s.transcodeSvc = transcode.NewService(transcode.Options{
			DB: opts.DB, Logger: opts.Logger, Analyzer: s.analyzerSvc, FFmpegPath: s.ffmpegPath,
		})
		if opts.Subtitles != nil {
			s.subtitleSvc = opts.Subtitles
		} else {
			s.subtitleSvc = subtitles.NewService(subtitles.ServiceOptions{Logger: opts.Logger})
			if err := s.configureSubtitleProviders(context.Background()); err != nil {
				opts.Logger.Warn("configure subtitle providers", "err", err)
			}
		}
		if opts.SubtitleInventory != nil {
			s.subtitleInventory = opts.SubtitleInventory
		} else {
			s.subtitleInventory = subtitles.NewInventoryService(subtitles.InventoryOptions{
				DB: opts.DB, Logger: opts.Logger, Analyzer: s.analyzerSvc,
			})
		}
		if s.events != nil {
			s.events.On("media.imported", s.onMediaImportedForSubtitles)
		}
		s.scannerSvc = scan.NewLibraryScanner(opts.DB, opts.Logger)
		s.importerSvc = importer.NewService(importer.Options{
			DB: opts.DB, Logger: opts.Logger, Events: s.events, Catalog: s.catalogService(),
			Analyzer: s.analyzerSvc,
			AnimeAudio: func(ctx context.Context) (importer.AnimeAudioConfig, error) {
				if s.settings == nil {
					return importer.AnimeAudioConfig{Policy: "any"}, nil
				}
				loaded, err := s.settings.Load(ctx, false)
				if err != nil {
					return importer.AnimeAudioConfig{}, err
				}
				return importer.AnimeAudioConfig{
					Policy: loaded.Anime.AudioPolicy, AllowUnverified: loaded.Anime.AllowUnverifiedAudio,
				}, nil
			},
		})
		s.librarySyncSvc = librarysync.NewService(librarysync.Options{
			DB: opts.DB, Logger: opts.Logger, Catalog: s.catalogService(), Metadata: s.metadataSvc, Scanner: s.scannerSvc,
		})
		s.mediaServerSvc = mediaserver.NewService(mediaserver.Options{DB: opts.DB, Logger: opts.Logger, Secrets: opts.Secrets})
		s.mkvCleaner = storage.NewMkvTitleCleaner(storage.MkvCleanerOptions{
			Logger: opts.Logger, MkvpropeditPath: opts.Config.MkvpropeditPath, MkvmergePath: opts.Config.MkvmergePath,
			MkvextractPath: opts.Config.MkvextractPath, FFprobePath: s.ffprobePath,
		})
		workerCount := 4
		resourceLimits := map[string]int{"ffprobe": 1, "metadata": 4, "disk_io": 2, "network": 6}
		if s.settings != nil {
			if loaded, err := s.settings.Load(context.Background(), false); err == nil {
				if loaded.Jobs.WorkerCount > 0 {
					workerCount = loaded.Jobs.WorkerCount
				}
				if len(loaded.Jobs.ResourceLimits) > 0 {
					resourceLimits = loaded.Jobs.ResourceLimits
				}
			}
		}
		resourceLimits["transcode"] = 1
		s.jobsEngine = jobs.NewEngine(jobs.EngineOptions{
			DB: opts.DB, Logger: opts.Logger, Events: s.events, Concurrency: workerCount,
			ResourceLimits: resourceLimits,
		})
		if err := s.jobsEngine.RegisterAll(s.jobDefinitions()); err != nil {
			opts.Logger.Warn("register job definitions", "err", err)
		}
		s.jobsScheduler = jobs.NewScheduler(opts.DB, s.jobsEngine, opts.Logger, 30_000)
		s.storageSvc = storage.NewService(storage.ServiceOptions{
			DB: opts.DB, Events: s.events,
			Roots: func(ctx context.Context) ([]storage.Root, error) {
				roots, err := s.catalogService().RootFolders(ctx)
				if err != nil {
					return nil, err
				}
				out := make([]storage.Root, 0, len(roots))
				for _, root := range roots {
					out = append(out, storage.Root{
						ID: root.ID, Path: root.Path, Category: root.Category,
						FreeSpaceMinGb: root.FreeSpaceMinGb, QuotaGb: root.QuotaGb, Capabilities: root.Capabilities,
					})
				}
				return out, nil
			},
			SaveCapabilities: func(ctx context.Context, id string, capabilities any) error {
				return s.catalogService().SaveRootCapabilities(ctx, id, capabilities)
			},
		})
		retries := 1
		s.automationSvc = automation.New(automation.Options{
			DB: opts.DB, Logger: opts.Logger, Events: s.events,
			Handlers: automation.ActionHandlers{
				Monitor: func(ctx context.Context, itemID string, monitored bool) error {
					return s.catalogService().UpdateItem(ctx, itemID, catalog.UpdateItemInput{Monitored: &monitored})
				},
				Search: func(ctx context.Context, itemID string) error {
					_, err := jobs.Enqueue(ctx, s.db, jobs.EnqueueInput{
						Type: "search.item", Payload: map[string]any{"itemId": itemID}, Category: "user",
					})
					return err
				},
				Grab: func(ctx context.Context, itemID string, params map[string]any) error {
					return errors.New("Grab actions must be configured from a search result")
				},
				ApplyTag: func(ctx context.Context, itemID, tag string) error {
					item, err := s.getLibraryItem(ctx, itemID)
					if err != nil {
						return err
					}
					tags := []string{}
					found := false
					for _, raw := range item.Tags {
						if str, ok := raw.(string); ok {
							tags = append(tags, str)
							if str == tag {
								found = true
							}
						}
					}
					if !found {
						tags = append(tags, tag)
					}
					return s.catalogService().UpdateItem(ctx, itemID, catalog.UpdateItemInput{Tags: &tags})
				},
				Notify: func(ctx context.Context, title, message string) error {
					s.notificationSvc.NotifyTrigger(ctx, "automation", notifications.Message{Title: title, Message: message})
					return nil
				},
				Webhook: func(ctx context.Context, target string, payload any) error {
					_, err := httpclient.Request(ctx, target, httpclient.Options{
						Method: http.MethodPost, Body: payload, Retries: &retries,
					})
					return err
				},
			},
		})
	}
	s.registerRoutes()
	return s
}

type downloadPortForwardClient struct{ adapter downloads.Adapter }

func (c downloadPortForwardClient) ID() string   { return c.adapter.ID() }
func (c downloadPortForwardClient) Kind() string { return c.adapter.Kind() }
func (c downloadPortForwardClient) SetListenPort(ctx context.Context, port int) error {
	value := float64(port)
	return c.adapter.SetLimits(ctx, &downloads.Limits{ListenPort: &value})
}

// VPN exposes the VPN service so the process entry point can start polling.
func (s *Server) VPN() *vpn.Service { return s.vpnSvc }

// Announcements returns the announcement service.
func (s *Server) Announcements() *announce.Service { return s.announceSvc }

// Jobs returns the job execution engine.
func (s *Server) Jobs() *jobs.Engine { return s.jobsEngine }

// JobScheduler returns the job scheduler.
func (s *Server) JobScheduler() *jobs.Scheduler { return s.jobsScheduler }

// Music returns the music service.
func (s *Server) Music() *music.Service { return s.musicSvc }

func (s *Server) metadataService() *metadata.Service { return s.metadataSvc }

// Handler returns the fully wrapped HTTP handler.
func (s *Server) Handler() http.Handler {
	wrapped := s.rateLimit(http.HandlerFunc(s.withAuth))
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		s.setSecurityHeaders(w)
		cw := newCompressWriter(w, r)
		wrapped.ServeHTTP(cw, r)
		cw.finish()
	})
}

func (s *Server) setSecurityHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("x-content-type-options", "nosniff")
	h.Set("x-frame-options", "DENY")
	h.Set("referrer-policy", "strict-origin-when-cross-origin")
	h.Set("permissions-policy", "camera=(), microphone=(), geolocation=()")
	h.Set("cross-origin-opener-policy", "same-origin")
	h.Set("content-security-policy", "default-src 'self'; base-uri 'self'; object-src 'none'; frame-ancestors 'none'; img-src 'self' data: blob: https:; style-src 'self' 'unsafe-inline'; script-src 'self'; font-src 'self' data:; connect-src 'self'; form-action 'self'")
}

func (s *Server) rateLimit(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		path := r.URL.Path
		if path != "/api/v1/auth/login" && path != "/api/v1/auth/setup" {
			next.ServeHTTP(w, r)
			return
		}
		key := s.clientIP(r)
		now := time.Now()
		s.rateMu.Lock()
		entry := s.attempts[key]
		if entry == nil || entry.resetAt.Before(now) {
			s.attempts[key] = &rateEntry{count: 1, resetAt: now.Add(time.Minute)}
			s.rateMu.Unlock()
			next.ServeHTTP(w, r)
			return
		}
		entry.count++
		blocked := entry.count > 20
		s.rateMu.Unlock()
		if blocked {
			s.writeAPIError(w, apierr.New("rate_limited", "Too many login attempts; try again shortly", http.StatusTooManyRequests, nil))
			return
		}
		next.ServeHTTP(w, r)
	})
}

type authContextKey struct{}

func authFrom(r *http.Request) *auth.AuthContext {
	ctx, _ := r.Context().Value(authContextKey{}).(*auth.AuthContext)
	return ctx
}

func sessionTokenFrom(r *http.Request) string {
	if cookie, err := r.Cookie(SessionCookie); err == nil && cookie.Value != "" {
		return cookie.Value
	}
	return r.Header.Get("x-whydah-session")
}

func (s *Server) withAuth(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if strings.HasPrefix(path, "/rest/") {
		s.handleSubsonic(w, r)
		return
	}
	if !strings.HasPrefix(path, "/api/") {
		s.mux.ServeHTTP(w, r)
		return
	}
	if r.Method == http.MethodGet && path == "/api/v1/images" {
		s.mux.ServeHTTP(w, r)
		return
	}
	sessionToken := sessionTokenFrom(r)
	if sessionToken == "" && r.Method == http.MethodGet && isMusicMediaPath(path) {
		queryToken := r.URL.Query().Get("stream_token")
		if parsed := readMusicStreamToken(s.secrets, queryToken, time.Now().UnixMilli()); parsed != nil {
			sessionToken = parsed.Session
		}
	}
	apiKey := ""
	if strings.HasPrefix(path, "/api/v1/proxy/") {
		apiKey = r.URL.Query().Get("apikey")
	}
	if apiKey == "" {
		apiKey = r.Header.Get("x-api-key")
	}
	if apiKey == "" {
		if authorization := r.Header.Get("Authorization"); strings.HasPrefix(authorization, "ApiKey ") {
			apiKey = authorization[len("ApiKey "):]
		}
	}
	var ctxAuth *auth.AuthContext
	var err error
	if apiKey != "" {
		ctxAuth, err = s.auth.ValidateAPIKey(r.Context(), apiKey)
	} else if sessionToken != "" {
		ctxAuth, err = s.auth.ValidateSession(r.Context(), sessionToken)
	}
	if err != nil {
		s.handleError(w, r, err)
		return
	}
	if ctxAuth != nil {
		r = r.WithContext(context.WithValue(r.Context(), authContextKey{}, ctxAuth))
	}
	if publicPaths[path] || strings.HasPrefix(path, "/api/v1/auth/invite/") {
		s.mux.ServeHTTP(w, r)
		return
	}
	if ctxAuth == nil {
		message := "Authentication required"
		if sessionToken != "" {
			message = "Session expired"
		}
		s.writeAPIError(w, apierr.New("unauthorized", message, http.StatusUnauthorized, nil))
		return
	}
	if !safeMethods[r.Method] && ctxAuth.Via == "session" && sessionToken != "" {
		expected, err := s.auth.SessionCSRF(r.Context(), sessionToken)
		if err != nil {
			s.handleError(w, r, err)
			return
		}
		provided := r.Header.Get(CSRFHeader)
		if expected == "" || provided == "" || provided != expected {
			s.writeAPIError(w, apierr.New("csrf_failed", "Missing or invalid CSRF token", http.StatusForbidden, nil))
			return
		}
	}
	if ctxAuth.Role != auth.RoleAdmin {
		requestMutation := path == "/api/v1/requests" || strings.HasPrefix(path, "/api/v1/requests/")
		authMutation := strings.HasPrefix(path, "/api/v1/auth/")
		accountMutation := strings.HasPrefix(path, "/api/v1/me/")
		if !safeMethods[r.Method] && !requestMutation && !authMutation && !accountMutation {
			s.writeAPIError(w, apierr.New("forbidden", "Your account is read-only", http.StatusForbidden, nil))
			return
		}
		if !requestMutation && !accountMutation && ctxAuth.AccessScope != auth.ScopeFull && !limitedAccess(path, r.Method, ctxAuth.AccessScope) {
			s.writeAPIError(w, apierr.New("forbidden", "This area is not available for your account", http.StatusForbidden, nil))
			return
		}
	}
	s.mux.ServeHTTP(w, r)
}

func limitedAccess(path, method string, scope auth.AccessScope) bool {
	if strings.HasPrefix(path, "/api/v1/auth/") {
		return true
	}
	if path == "/api/v1/health" || path == "/api/v1/system/version" {
		return true
	}
	if path == "/api/v1/system/health" || path == "/api/v1/system/activity-feed" || path == "/api/v1/vpn/status" {
		return true
	}
	if path == "/api/v1/modules" {
		return true
	}
	if strings.HasPrefix(path, "/api/v1/me/") {
		return true
	}
	if path == "/api/v1/requests" || strings.HasPrefix(path, "/api/v1/requests?") {
		return true
	}
	if scope == auth.ScopeRequests {
		return method == http.MethodGet && (strings.HasPrefix(path, "/api/v1/discover/") || strings.HasPrefix(path, "/api/v1/people/"))
	}
	if method != http.MethodGet {
		return false
	}
	if strings.HasPrefix(path, "/api/v1/music/artists") || strings.HasPrefix(path, "/api/v1/music/albums") ||
		strings.HasPrefix(path, "/api/v1/music/tracks") || strings.HasPrefix(path, "/api/v1/music/files") ||
		strings.HasPrefix(path, "/api/v1/music/playlists") || path == "/api/v1/music/preferences" ||
		path == "/api/v1/music/roots" || path == "/api/v1/music/wanted" {
		return true
	}
	return path == "/api/v1/library" || strings.HasPrefix(path, "/api/v1/library?") ||
		libraryItemPath.MatchString(path) || path == "/api/v1/calendar" || strings.HasPrefix(path, "/api/v1/calendar?") ||
		path == "/api/v1/collections" || collectionItemPath.MatchString(path) ||
		strings.HasPrefix(path, "/api/v1/discover/") || strings.HasPrefix(path, "/api/v1/people/")
}

func (s *Server) clientIP(r *http.Request) string {
	if forwarded := r.Header.Get("X-Forwarded-For"); forwarded != "" {
		first, _, _ := strings.Cut(forwarded, ",")
		if trimmed := strings.TrimSpace(first); trimmed != "" {
			return trimmed
		}
	}
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err == nil {
		return host
	}
	return r.RemoteAddr
}

type apiHandler func(w http.ResponseWriter, r *http.Request) error

func (s *Server) handle(h apiHandler) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if err := h(w, r); err != nil {
			s.handleError(w, r, err)
		}
	}
}

type errorEnvelope struct {
	Error errorPayload `json:"error"`
}

type errorPayload struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Details any    `json:"details,omitempty"`
}

func (s *Server) writeAPIError(w http.ResponseWriter, err error) {
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) {
		apiErr = apierr.New("internal_error", "Internal server error", http.StatusInternalServerError, nil)
	}
	status := apiErr.Status
	if status == 0 {
		status = http.StatusInternalServerError
	}
	writeJSON(w, status, errorEnvelope{Error: errorPayload{Code: apiErr.Code, Message: apiErr.Message, Details: apiErr.Details}})
}

func (s *Server) handleError(w http.ResponseWriter, r *http.Request, err error) {
	var apiErr *apierr.Error
	if errors.As(err, &apiErr) {
		s.writeAPIError(w, apiErr)
		return
	}
	s.logger.Error("unhandled request error", "error", err, "method", r.Method, "path", r.URL.Path)
	s.writeAPIError(w, apierr.New("internal_error", "Internal server error", http.StatusInternalServerError, nil))
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	payload, err := marshalJSON(value)
	if err != nil {
		http.Error(w, `{"error":{"code":"internal_error","message":"Internal server error"}}`, http.StatusInternalServerError)
		return
	}
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_, _ = w.Write(payload)
}

func marshalJSON(value any) ([]byte, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return nil, err
	}
	out := buf.Bytes()
	if len(out) > 0 && out[len(out)-1] == '\n' {
		out = out[:len(out)-1]
	}
	return out, nil
}

func parseIntParam(value string) (int, bool) {
	parsed, err := strconv.Atoi(value)
	return parsed, err == nil
}
