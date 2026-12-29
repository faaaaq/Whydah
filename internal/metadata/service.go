package metadata

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/httpclient"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/security/secretbox"
)

// RateLimitConfig mirrors RateLimitConfig from service.ts.
type RateLimitConfig struct {
	Requests      int  `json:"requests"`
	WindowMs      int  `json:"windowMs"`
	Concurrency   int  `json:"concurrency"`
	BackoffBaseMs *int `json:"backoffBaseMs,omitempty"`
}

type rateLimitPartial struct {
	Requests      *int `json:"requests"`
	WindowMs      *int `json:"windowMs"`
	Concurrency   *int `json:"concurrency"`
	BackoffBaseMs *int `json:"backoffBaseMs"`
}

// ProviderConfig is one metadata_providers row.
type ProviderConfig struct {
	ID        string          `json:"id"`
	Priority  int             `json:"priority"`
	Enabled   bool            `json:"enabled"`
	RateLimit json.RawMessage `json:"rateLimit,omitempty"`
}

// TTLMinutes configures cache TTLs.
type TTLMinutes struct {
	Search   int
	Item     int
	Trending int
	Artwork  int
}

// BreakerConfig configures the per-provider circuit breaker.
type BreakerConfig struct {
	Threshold  int
	CooldownMs int64
}

// Options configures a MetadataService.
type Options struct {
	DB        *db.Raw
	Registry  *providers.Registry[Provider]
	Logger    *slog.Logger
	Providers func() ([]ProviderConfig, error)
	TTL       TTLMinutes
	Breaker   BreakerConfig
	Now       func() int64
}

type providerStats struct {
	Requests    int   `json:"requests"`
	CacheHits   int   `json:"cacheHits"`
	Failures    int   `json:"failures"`
	RateLimited int   `json:"rateLimited"`
	LatencySum  int64 `json:"latencySum"`
}

type queueEntry struct {
	run    func() (any, error)
	weight int
	seq    int64
	ctx    context.Context
	result chan runResult
}

type runResult struct {
	value any
	err   error
}

type providerState struct {
	tokens     int
	lastRefill int64
	inflight   int
	failures   int
	openUntil  int64
	queue      []*queueEntry
	stats      providerStats
}

type inflightCall struct {
	done   chan struct{}
	result any
	err    error
}

// Service is the MetadataService port.
type Service struct {
	db        *db.Raw
	registry  *providers.Registry[Provider]
	logger    *slog.Logger
	providers func() ([]ProviderConfig, error)
	ttl       TTLMinutes
	breaker   BreakerConfig
	now       func() int64

	mu       sync.Mutex
	states   map[string]*providerState
	stateIDs []string
	inflight map[string]*inflightCall
	seq      int64
}

// NewService creates a metadata service.
func NewService(opts Options) *Service {
	s := &Service{
		db:        opts.DB,
		registry:  opts.Registry,
		logger:    opts.Logger,
		providers: opts.Providers,
		ttl:       opts.TTL,
		breaker:   opts.Breaker,
		now:       opts.Now,
		states:    map[string]*providerState{},
		inflight:  map[string]*inflightCall{},
	}
	if s.registry == nil {
		s.registry = providers.NewRegistry[Provider]("metadata", "1", s.logger)
	}
	if s.logger == nil {
		s.logger = slog.Default()
	}
	if s.now == nil {
		s.now = func() int64 { return time.Now().UnixMilli() }
	}
	if s.ttl.Search == 0 {
		s.ttl.Search = 60
	}
	if s.ttl.Item == 0 {
		s.ttl.Item = 10080
	}
	if s.ttl.Trending == 0 {
		s.ttl.Trending = 360
	}
	if s.ttl.Artwork == 0 {
		s.ttl.Artwork = 43200
	}
	if s.breaker.Threshold == 0 {
		s.breaker.Threshold = 5
	}
	if s.breaker.CooldownMs == 0 {
		s.breaker.CooldownMs = 120_000
	}
	return s
}

// Registry returns the provider registry.
func (s *Service) Registry() *providers.Registry[Provider] { return s.registry }

// ConfigureProviders loads provider API keys and (re)registers adapters,
// mirroring configureMetadataProviders in container.ts.
func (s *Service) ConfigureProviders(ctx context.Context, box *secretbox.Box) error {
	rows, err := s.db.Query(ctx, `SELECT kind, api_key_enc FROM metadata_providers`)
	if err != nil {
		return err
	}
	keys := map[string]string{}
	for rows.Next() {
		var kind string
		var encrypted sql.NullString
		if err := rows.Scan(&kind, &encrypted); err != nil {
			rows.Close()
			return err
		}
		if encrypted.Valid && encrypted.String != "" && box != nil {
			plaintext, decErr := box.Decrypt(encrypted.String)
			if decErr != nil {
				rows.Close()
				return decErr
			}
			keys[kind] = string(plaintext)
		} else {
			keys[kind] = ""
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	for _, id := range s.registry.IDs() {
		s.registry.Unregister(id)
	}
	tmdbKey := keys["tmdb"]
	if tmdbKey == "" {
		tmdbKey = os.Getenv("WHYDAH_TMDB_KEY")
	}
	tvdbKey := keys["tvdb"]
	if tvdbKey == "" {
		tvdbKey = os.Getenv("WHYDAH_TVDB_KEY")
	}
	if err := s.registry.Register(NewTMDBProvider(tmdbKey)); err != nil {
		return err
	}
	if tvdbKey != "" {
		if err := s.registry.Register(NewTVDBProvider(tvdbKey)); err != nil {
			return err
		}
	}
	return nil
}

func marshalNoEscape(value any) string {
	var buf strings.Builder
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "null"
	}
	return strings.TrimSuffix(buf.String(), "\n")
}

func (s *Service) cacheKey(providerID, op string, params any) string {
	return providerID + ":" + op + ":" + marshalNoEscape(params)
}

func (s *Service) loadProviderConfigs(ctx context.Context) ([]ProviderConfig, error) {
	if s.providers != nil {
		return s.providers()
	}
	rows, err := s.db.Query(ctx, `SELECT kind, enabled, priority, rate_limit FROM metadata_providers`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ProviderConfig{}
	for rows.Next() {
		var cfg ProviderConfig
		var enabled int
		var priority int
		var rateLimit sql.NullString
		if err := rows.Scan(&cfg.ID, &enabled, &priority, &rateLimit); err != nil {
			return nil, err
		}
		cfg.Enabled = enabled != 0
		cfg.Priority = priority
		if rateLimit.Valid && rateLimit.String != "" {
			cfg.RateLimit = json.RawMessage(rateLimit.String)
		}
		out = append(out, cfg)
	}
	return out, rows.Err()
}

type orderedProvider struct {
	provider Provider
	priority int
	rate     *RateLimitConfig
}

func (s *Service) orderedProviders(ctx context.Context, capability Capability, kind Kind, ids *ExternalIds) []orderedProvider {
	configs, err := s.loadProviderConfigs(ctx)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("could not load metadata provider configuration", "err", err)
		}
		configs = nil
	}
	cfgByID := map[string]ProviderConfig{}
	for _, cfg := range configs {
		cfgByID[cfg.ID] = cfg
	}
	out := []orderedProvider{}
	for _, provider := range s.registry.List() {
		if !hasCapability(provider, capability) {
			continue
		}
		cfg, hasCfg := cfgByID[provider.ID()]
		enabled := true
		if hasCfg {
			enabled = cfg.Enabled
		}
		if !enabled {
			continue
		}
		if ids != nil {
			switch provider.ID() {
			case "tmdb":
				if ids.Tmdb == 0 && ids.Imdb == "" && ids.Tvdb == 0 && capability != CapabilitySearch && capability != CapabilityPeople {
					continue
				}
			case "tvdb":
				if ids.Tvdb == 0 && capability != CapabilitySearch {
					continue
				}
			case "anidb":
				if ids.Anidb == 0 && kind != KindAnime {
					continue
				}
			}
		}
		priority := provider.DefaultPriority()
		if hasCfg {
			priority = cfg.Priority
		}
		var rate *RateLimitConfig
		if hasCfg && len(cfg.RateLimit) > 0 && string(cfg.RateLimit) != "null" {
			parsed := RateLimitConfig{}
			if json.Unmarshal(cfg.RateLimit, &parsed) == nil {
				rate = &parsed
			}
		}
		out = append(out, orderedProvider{provider: provider, priority: priority, rate: rate})
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].priority < out[j].priority })
	return out
}

func (s *Service) stateLocked(id string) *providerState {
	st, ok := s.states[id]
	if !ok {
		st = &providerState{}
		s.states[id] = st
		s.stateIDs = append(s.stateIDs, id)
	}
	return st
}

func effectiveRate(configured *RateLimitConfig) RateLimitConfig {
	rate := RateLimitConfig{Requests: 40, WindowMs: 10_000, Concurrency: 4}
	if configured != nil {
		if configured.Requests != 0 {
			rate.Requests = configured.Requests
		}
		if configured.WindowMs != 0 {
			rate.WindowMs = configured.WindowMs
		}
		if configured.Concurrency != 0 {
			rate.Concurrency = configured.Concurrency
		}
		rate.BackoffBaseMs = configured.BackoffBaseMs
	}
	if rate.Requests <= 0 {
		rate.Requests = 40
	}
	if rate.WindowMs <= 0 {
		rate.WindowMs = 10_000
	}
	if rate.Concurrency <= 0 {
		rate.Concurrency = 4
	}
	return rate
}

func (s *Service) rateFor(providerID string) RateLimitConfig {
	configs, err := s.loadProviderConfigs(context.Background())
	if err != nil {
		return effectiveRate(nil)
	}
	for _, cfg := range configs {
		if cfg.ID != providerID {
			continue
		}
		if len(cfg.RateLimit) == 0 || string(cfg.RateLimit) == "null" {
			return effectiveRate(nil)
		}
		parsed := RateLimitConfig{}
		if err := json.Unmarshal(cfg.RateLimit, &parsed); err != nil {
			return effectiveRate(nil)
		}
		return effectiveRate(&parsed)
	}
	return effectiveRate(nil)
}

func takeTokenLocked(st *providerState, rate RateLimitConfig, now int64) bool {
	if st.lastRefill < now {
		elapsed := now - st.lastRefill
		refill := int(float64(elapsed) / float64(rate.WindowMs) * float64(rate.Requests))
		if refill > 0 {
			st.tokens += refill
			if st.tokens > rate.Requests {
				st.tokens = rate.Requests
			}
			st.lastRefill = now
		}
		if st.tokens == 0 && st.lastRefill < now-int64(rate.WindowMs) {
			st.tokens = rate.Requests
			st.lastRefill = now
		}
	}
	if st.tokens > 0 {
		st.tokens--
		return true
	}
	return false
}

func (s *Service) enqueue(ctx context.Context, provider Provider, priority Priority, run func() (any, error)) (any, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	weight, ok := priorityWeight[priority]
	if !ok {
		weight = priorityWeight[PriorityUser]
	}
	entry := &queueEntry{
		run:    run,
		weight: weight,
		ctx:    ctx,
		result: make(chan runResult, 1),
	}
	now := s.now()
	s.mu.Lock()
	st := s.stateLocked(provider.ID())
	if st.openUntil > now {
		openUntil := st.openUntil
		s.mu.Unlock()
		return nil, fmt.Errorf("%s is cooling down until %s", provider.ID(), time.UnixMilli(openUntil).UTC().Format("2006-01-02T15:04:05.000Z"))
	}
	s.seq++
	entry.seq = s.seq
	st.queue = append(st.queue, entry)
	sort.SliceStable(st.queue, func(i, j int) bool {
		if st.queue[i].weight != st.queue[j].weight {
			return st.queue[i].weight < st.queue[j].weight
		}
		return st.queue[i].seq < st.queue[j].seq
	})
	s.mu.Unlock()

	s.pump(provider)

	select {
	case result := <-entry.result:
		return result.value, result.err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (s *Service) pump(provider Provider) {
	rate := s.rateFor(provider.ID())
	now := s.now()
	s.mu.Lock()
	st := s.stateLocked(provider.ID())
	var start []*queueEntry
	waitMs := 0
	for len(st.queue) > 0 && st.inflight < rate.Concurrency {
		entry := st.queue[0]
		if entry.ctx != nil && entry.ctx.Err() != nil {
			st.queue = st.queue[1:]
			entry.result <- runResult{err: entry.ctx.Err()}
			continue
		}
		if !takeTokenLocked(st, rate, now) {
			waitMs = rate.WindowMs / rate.Requests
			if waitMs < 50 {
				waitMs = 50
			}
			break
		}
		st.queue = st.queue[1:]
		st.inflight++
		start = append(start, entry)
	}
	s.mu.Unlock()

	for _, entry := range start {
		go s.runEntry(provider, entry, rate)
	}
	if waitMs > 0 {
		time.AfterFunc(time.Duration(waitMs)*time.Millisecond, func() { s.pump(provider) })
	}
}

func (s *Service) runEntry(provider Provider, entry *queueEntry, rate RateLimitConfig) {
	started := s.now()
	value, err := entry.run()
	finished := s.now()
	s.mu.Lock()
	st := s.stateLocked(provider.ID())
	st.inflight--
	if err != nil {
		st.stats.Failures++
		st.failures++
		var httpErr *httpclient.Error
		if errors.As(err, &httpErr) && httpErr.StatusCode == http.StatusTooManyRequests {
			st.stats.RateLimited++
			backoff := int64(5000)
			if rate.BackoffBaseMs != nil {
				backoff = int64(*rate.BackoffBaseMs)
			}
			if httpErr.RetryAfterMs != nil {
				backoff = *httpErr.RetryAfterMs
			}
			st.tokens = 0
			st.lastRefill = finished + backoff
			s.logger.Warn("metadata provider rate-limited; backing off", "provider", provider.ID(), "backoff", backoff)
		} else if st.failures >= s.breaker.Threshold {
			st.openUntil = finished + s.breaker.CooldownMs
			s.logger.Warn("metadata provider circuit opened", "provider", provider.ID())
		}
	} else {
		st.failures = 0
		st.stats.LatencySum += finished - started
	}
	s.mu.Unlock()
	entry.result <- runResult{value: value, err: err}
	s.pump(provider)
}

func call[T any](s *Service, ctx context.Context, provider Provider, op string, params any, priority Priority, fn func() (T, error), ttlMs int64) (T, error) {
	var zero T
	key := s.cacheKey(provider.ID(), op, params)
	now := s.now()
	var payload string
	var expiresAt int64
	err := s.db.QueryRow(ctx, `SELECT payload, expires_at FROM metadata_cache WHERE cache_key = ?`, key).Scan(&payload, &expiresAt)
	if err == nil && expiresAt > now {
		var cached T
		if unmarshalErr := json.Unmarshal([]byte(payload), &cached); unmarshalErr != nil {
			return zero, unmarshalErr
		}
		s.mu.Lock()
		s.stateLocked(provider.ID()).stats.CacheHits++
		s.mu.Unlock()
		return cached, nil
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return zero, err
	}

	s.mu.Lock()
	existing := s.inflight[key]
	if existing == nil {
		existing = &inflightCall{done: make(chan struct{})}
		s.inflight[key] = existing
		existingLeader := existing
		go func() {
			value, callErr := s.enqueue(ctx, provider, priority, func() (any, error) {
				return fn()
			})
			if callErr == nil {
				var typed T
				if value != nil {
					typed, _ = value.(T)
				} else {
					typed = zero
				}
				s.mu.Lock()
				s.stateLocked(provider.ID()).stats.Requests++
				s.mu.Unlock()
				fetchedAt := s.now()
				encoded := marshalNoEscape(typed)
				_, cacheErr := s.db.Exec(ctx,
					`INSERT INTO metadata_cache (id, provider, cache_key, payload, fetched_at, expires_at)
					 VALUES (?, ?, ?, ?, ?, ?)
					 ON CONFLICT(cache_key) DO UPDATE SET payload = excluded.payload, fetched_at = excluded.fetched_at, expires_at = excluded.expires_at`,
					ids.NewULID(), provider.ID(), key, encoded, fetchedAt, fetchedAt+ttlMs)
				if cacheErr != nil {
					callErr = cacheErr
				} else {
					existingLeader.result = typed
				}
			}
			existingLeader.err = callErr
			s.mu.Lock()
			if s.inflight[key] == existingLeader {
				delete(s.inflight, key)
			}
			s.mu.Unlock()
			close(existingLeader.done)
		}()
	}
	s.mu.Unlock()

	<-existing.done
	if existing.err != nil {
		return zero, existing.err
	}
	if existing.result == nil {
		return zero, nil
	}
	typed, _ := existing.result.(T)
	return typed, nil
}

// Call lookup helpers for provider optional capabilities.

func (s *Service) searchCall(ctx context.Context, provider Provider, query string, kind Kind, priority Priority, ttlMs int64) ([]SearchResult, error) {
	params := struct {
		Query string `json:"query"`
		Kind  Kind   `json:"kind"`
	}{query, kind}
	return call(s, ctx, provider, "search", params, priority, func() ([]SearchResult, error) {
		return provider.Search(ctx, query, kind)
	}, ttlMs)
}

// Search queries metadata providers in priority order.
func (s *Service) Search(ctx context.Context, query string, kind Kind, priority Priority) []SearchResult {
	ordered := s.orderedProviders(ctx, CapabilitySearch, kind, nil)
	var errs []string
	for _, entry := range ordered {
		results, err := s.searchCall(ctx, entry.provider, query, kind, priority, int64(s.ttl.Search)*60_000)
		if err != nil {
			errs = append(errs, entry.provider.ID()+": "+err.Error())
			continue
		}
		if len(results) > 0 {
			return results
		}
	}
	if len(errs) > 0 {
		s.logger.Warn("metadata search failed on all providers", "errors", errs, "query", query)
	}
	return []SearchResult{}
}

type idsParams struct {
	IDs ExternalIds `json:"ids"`
}

func (s *Service) getByKind(ctx context.Context, ids ExternalIds, kind Kind, priority Priority) (*MetadataItem, error) {
	ordered := s.orderedProviders(ctx, capabilityForKind(kind), kind, &ids)
	for _, entry := range ordered {
		provider := entry.provider
		op := "series"
		if kind == KindMovie {
			op = "movie_v2"
		}
		item, err := call(s, ctx, provider, op, idsParams{ids}, priority, func() (*MetadataItem, error) {
			if kind == KindMovie {
				return provider.GetMovie(ctx, ids)
			}
			return provider.GetSeries(ctx, ids)
		}, int64(s.ttl.Item)*60_000)
		if err != nil {
			s.logger.Warn("metadata fetch failed, trying next provider", "provider", provider.ID(), "err", err)
			continue
		}
		if item != nil {
			if item.AlternateTitles == nil {
				item.AlternateTitles = []AlternateTitle{}
			}
			if item.Images == nil {
				item.Images = []ImageRef{}
			}
			if item.Genres == nil {
				item.Genres = []string{}
			}
			return item, nil
		}
	}
	return nil, nil
}

func capabilityForKind(kind Kind) Capability {
	if kind == KindMovie {
		return CapabilityMovie
	}
	return CapabilitySeries
}

// GetMovie fetches movie metadata.
func (s *Service) GetMovie(ctx context.Context, ids ExternalIds, priority Priority) (*MetadataItem, error) {
	return s.getByKind(ctx, ids, KindMovie, priority)
}

// GetSeries fetches series metadata.
func (s *Service) GetSeries(ctx context.Context, ids ExternalIds, priority Priority) (*MetadataItem, error) {
	return s.getByKind(ctx, ids, KindSeries, priority)
}

// GetCollection fetches a movie collection.
func (s *Service) GetCollection(ctx context.Context, collectionID int, priority Priority) (*MetadataCollection, error) {
	ordered := s.orderedProviders(ctx, CapabilityMovie, KindMovie, nil)
	for _, entry := range ordered {
		provider, ok := entry.provider.(CollectionProvider)
		if !ok {
			continue
		}
		params := struct {
			ID int `json:"id"`
		}{collectionID}
		collection, err := call(s, ctx, entry.provider, "collection", params, priority, func() (*MetadataCollection, error) {
			return provider.GetCollection(ctx, collectionID)
		}, int64(s.ttl.Item)*60_000)
		if err != nil {
			s.logger.Warn("collection fetch failed, trying next provider", "provider", entry.provider.ID(), "err", err)
			continue
		}
		if collection != nil {
			if collection.Parts == nil {
				collection.Parts = []MetadataCollectionPart{}
			}
			return collection, nil
		}
	}
	return nil, nil
}

// GetMovieReleaseDates fetches release dates by region.
func (s *Service) GetMovieReleaseDates(ctx context.Context, ids ExternalIds, priority Priority) (*MovieReleaseDates, error) {
	ordered := s.orderedProviders(ctx, CapabilityMovie, KindMovie, &ids)
	region := os.Getenv("WHYDAH_RELEASE_REGION")
	if region == "" {
		region = "US"
	}
	for _, entry := range ordered {
		provider, ok := entry.provider.(ReleaseDatesProvider)
		if !ok {
			continue
		}
		params := struct {
			IDs    ExternalIds `json:"ids"`
			Region string      `json:"region"`
		}{ids, region}
		dates, err := call(s, ctx, entry.provider, "release_dates", params, priority, func() (*MovieReleaseDates, error) {
			return provider.GetMovieReleaseDates(ctx, ids)
		}, int64(s.ttl.Item)*60_000)
		if err != nil {
			s.logger.Warn("movie release date fetch failed", "provider", entry.provider.ID(), "err", err)
			continue
		}
		if dates != nil {
			return dates, nil
		}
	}
	return nil, nil
}

// GetEpisodes fetches episodes for a season.
func (s *Service) GetEpisodes(ctx context.Context, ids ExternalIds, season int, priority Priority) ([]EpisodeMetadata, error) {
	ordered := s.orderedProviders(ctx, CapabilityEpisodes, KindSeries, &ids)
	for _, entry := range ordered {
		provider := entry.provider
		params := struct {
			IDs    ExternalIds `json:"ids"`
			Season int         `json:"season"`
		}{ids, season}
		eps, err := call(s, ctx, provider, "episodes", params, priority, func() ([]EpisodeMetadata, error) {
			return provider.GetEpisodes(ctx, ids, season)
		}, int64(s.ttl.Item)*60_000)
		if err != nil {
			s.logger.Warn("episode metadata fetch failed", "provider", provider.ID(), "err", err, "season", season)
			continue
		}
		if len(eps) > 0 {
			return eps, nil
		}
	}
	return []EpisodeMetadata{}, nil
}

// Trending fetches trending titles.
func (s *Service) Trending(ctx context.Context, kind Kind, window string) []SearchResult {
	ordered := s.orderedProviders(ctx, CapabilityTrending, kind, nil)
	for _, entry := range ordered {
		provider, ok := entry.provider.(TrendingProvider)
		if !ok {
			continue
		}
		params := struct {
			Kind   Kind   `json:"kind"`
			Window string `json:"window"`
		}{kind, window}
		results, err := call(s, ctx, entry.provider, "trending", params, PriorityRefresh, func() ([]SearchResult, error) {
			return provider.Trending(ctx, kind, window)
		}, int64(s.ttl.Trending)*60_000)
		if err != nil {
			s.logger.Warn("trending fetch failed", "provider", entry.provider.ID(), "err", err)
			continue
		}
		return results
	}
	return []SearchResult{}
}

// Recommendations fetches recommendations for a title.
func (s *Service) Recommendations(ctx context.Context, ids ExternalIds, kind Kind) []SearchResult {
	ordered := s.orderedProviders(ctx, CapabilityMovie, kind, &ids)
	for _, entry := range ordered {
		provider, ok := entry.provider.(RecommendationsProvider)
		if !ok {
			continue
		}
		params := struct {
			IDs  ExternalIds `json:"ids"`
			Kind Kind        `json:"kind"`
		}{ids, kind}
		results, err := call(s, ctx, entry.provider, "recommendations", params, PriorityRefresh, func() ([]SearchResult, error) {
			return provider.Recommendations(ctx, ids, kind)
		}, int64(s.ttl.Trending)*60_000)
		if err != nil {
			s.logger.Warn("recommendations fetch failed", "provider", entry.provider.ID(), "err", err)
			continue
		}
		if len(results) > 0 {
			return results
		}
	}
	return []SearchResult{}
}

// Popular fetches popular titles.
func (s *Service) Popular(ctx context.Context, kind Kind) []SearchResult {
	ordered := s.orderedProviders(ctx, CapabilityTrending, kind, nil)
	for _, entry := range ordered {
		provider, ok := entry.provider.(PopularProvider)
		if !ok {
			continue
		}
		params := struct {
			Kind Kind `json:"kind"`
		}{kind}
		results, err := call(s, ctx, entry.provider, "popular", params, PriorityRefresh, func() ([]SearchResult, error) {
			return provider.Popular(ctx, kind)
		}, 6*60*60_000)
		if err != nil {
			s.logger.Warn("popular titles fetch failed", "provider", entry.provider.ID(), "err", err)
			continue
		}
		return results
	}
	return []SearchResult{}
}

// GetArtwork fetches artwork references.
func (s *Service) GetArtwork(ctx context.Context, ids ExternalIds, kind Kind) []ImageRef {
	ordered := s.orderedProviders(ctx, CapabilityMovie, kind, &ids)
	for _, entry := range ordered {
		provider, ok := entry.provider.(ArtworkProvider)
		if !ok {
			continue
		}
		params := struct {
			IDs  ExternalIds `json:"ids"`
			Kind Kind        `json:"kind"`
		}{ids, kind}
		images, err := call(s, ctx, entry.provider, "artwork", params, PriorityRefresh, func() ([]ImageRef, error) {
			return provider.GetArtwork(ctx, ids, kind)
		}, 24*60*60_000)
		if err != nil {
			s.logger.Warn("artwork fetch failed", "provider", entry.provider.ID(), "err", err)
			continue
		}
		if len(images) > 0 {
			return images
		}
	}
	return []ImageRef{}
}

// GetCredits fetches cast/crew credits.
func (s *Service) GetCredits(ctx context.Context, ids ExternalIds, kind Kind, priority Priority) (*TitleCredits, error) {
	ordered := s.orderedProviders(ctx, CapabilityCredits, kind, &ids)
	for _, entry := range ordered {
		provider, ok := entry.provider.(CreditsProvider)
		if !ok {
			continue
		}
		params := struct {
			IDs  ExternalIds `json:"ids"`
			Kind Kind        `json:"kind"`
		}{ids, kind}
		credits, err := call(s, ctx, entry.provider, "credits", params, priority, func() (*TitleCredits, error) {
			return provider.GetCredits(ctx, ids, kind)
		}, int64(s.ttl.Item)*60_000)
		if err != nil {
			s.logger.Warn("credits fetch failed", "provider", entry.provider.ID(), "err", err)
			continue
		}
		if credits != nil {
			if credits.Cast == nil {
				credits.Cast = []CastMember{}
			}
			if credits.Crew == nil {
				credits.Crew = []CrewMember{}
			}
			return credits, nil
		}
	}
	return nil, nil
}

// SearchPeople searches people.
func (s *Service) SearchPeople(ctx context.Context, query string, page int) []PersonSearchResult {
	ordered := s.orderedProviders(ctx, CapabilityPeople, KindMovie, nil)
	for _, entry := range ordered {
		provider, ok := entry.provider.(PeopleSearchProvider)
		if !ok {
			continue
		}
		params := struct {
			Query string `json:"query"`
			Page  int    `json:"page"`
		}{query, page}
		results, err := call(s, ctx, entry.provider, "people_search", params, PriorityUser, func() ([]PersonSearchResult, error) {
			return provider.SearchPeople(ctx, query, page)
		}, int64(s.ttl.Search)*60_000)
		if err != nil {
			s.logger.Warn("people search failed", "provider", entry.provider.ID(), "err", err)
			continue
		}
		if len(results) > 0 {
			return results
		}
	}
	return []PersonSearchResult{}
}

// PopularPeople fetches popular people.
func (s *Service) PopularPeople(ctx context.Context, page int) []PersonSearchResult {
	ordered := s.orderedProviders(ctx, CapabilityPeople, KindMovie, nil)
	for _, entry := range ordered {
		provider, ok := entry.provider.(PopularPeopleProvider)
		if !ok {
			continue
		}
		params := struct {
			Page int `json:"page"`
		}{page}
		results, err := call(s, ctx, entry.provider, "people_popular", params, PriorityRefresh, func() ([]PersonSearchResult, error) {
			return provider.PopularPeople(ctx, page)
		}, 24*60*60_000)
		if err != nil {
			s.logger.Warn("popular people fetch failed", "provider", entry.provider.ID(), "err", err)
			continue
		}
		if len(results) > 0 {
			return results
		}
	}
	return []PersonSearchResult{}
}

// GetPerson fetches a person and combined credits.
func (s *Service) GetPerson(ctx context.Context, tmdbID int) (*PersonDetails, error) {
	ordered := s.orderedProviders(ctx, CapabilityPeople, KindMovie, nil)
	for _, entry := range ordered {
		provider, ok := entry.provider.(PersonProvider)
		if !ok {
			continue
		}
		params := struct {
			TmdbID int `json:"tmdbId"`
		}{tmdbID}
		person, err := call(s, ctx, entry.provider, "person", params, PriorityUser, func() (*PersonDetails, error) {
			return provider.GetPerson(ctx, tmdbID)
		}, int64(s.ttl.Item)*60_000)
		if err != nil {
			s.logger.Warn("person fetch failed", "provider", entry.provider.ID(), "err", err)
			continue
		}
		if person != nil {
			if person.Movies == nil {
				person.Movies = []PersonCredit{}
			}
			if person.Shows == nil {
				person.Shows = []PersonCredit{}
			}
			return person, nil
		}
	}
	return nil, nil
}

// ProviderHealth mirrors MetadataService.health() entries.
type ProviderHealth struct {
	Provider  string        `json:"provider"`
	Breaker   string        `json:"breaker"`
	OpenUntil *int64        `json:"openUntil"`
	Inflight  int           `json:"inflight"`
	Queued    int           `json:"queued"`
	Stats     providerStats `json:"stats"`
}

// Health returns per-provider circuit breaker and queue state.
func (s *Service) Health() []ProviderHealth {
	now := s.now()
	s.mu.Lock()
	defer s.mu.Unlock()
	out := []ProviderHealth{}
	for _, id := range s.stateIDs {
		st := s.states[id]
		entry := ProviderHealth{
			Provider: id,
			Breaker:  "closed",
			Inflight: st.inflight,
			Queued:   len(st.queue),
			Stats:    st.stats,
		}
		if st.openUntil > now {
			entry.Breaker = "open"
			openUntil := st.openUntil
			entry.OpenUntil = &openUntil
		}
		out = append(out, entry)
	}
	return out
}

// Invalidate clears cached metadata rows (optionally for one provider).
func (s *Service) Invalidate(ctx context.Context, provider string) error {
	if provider != "" {
		_, err := s.db.Exec(ctx, `DELETE FROM metadata_cache WHERE provider = ?`, provider)
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM metadata_cache`)
	return err
}

// Ensure provider configs from DB default when Providers is nil.
var _ = json.RawMessage{}
