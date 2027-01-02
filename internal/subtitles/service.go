package subtitles

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/importer"
	"github.com/faaaaq/whydah/internal/scan"
)

const (
	searchSelectionTTL = 15 * 60_000
	queryCacheTTL      = 15 * 60_000
	maxSubtitleBytes   = 64 * 1024 * 1024
	downloadTimeout    = 30 * time.Second
)

// ServiceOptions configures a SubtitleService.
type ServiceOptions struct {
	Logger      *slog.Logger
	APIKey      string
	DownloadDir string
	Username    string
	Password    string
	HTTPClient  *http.Client
}

type searchSelection struct {
	mediaFileID string
	result      SubtitleSearchResult
	expiresAt   int64
}

type queryCacheEntry struct {
	results   []SubtitleSearchResult
	expiresAt int64
}

type inflightSearch struct {
	done    chan struct{}
	results []SubtitleSearchResult
	err     error
}

// Service orchestrates subtitle provider adapters, search selections and
// sidecar downloads.
type Service struct {
	logger     *slog.Logger
	httpClient *http.Client

	mu         sync.Mutex
	adapters   map[string]SubtitleProviderAdapter
	adapterIDs []string
	selections map[string]searchSelection
	queryCache map[string]queryCacheEntry
	inflight   map[string]*inflightSearch
	providerMu map[string]*sync.Mutex
}

// NewService creates a subtitle service, optionally registering the default
// OpenSubtitles adapter when an API key is provided.
func NewService(opts ServiceOptions) *Service {
	client := opts.HTTPClient
	if client == nil {
		client = http.DefaultClient
	}
	svc := &Service{
		logger: opts.Logger, httpClient: client,
		adapters: map[string]SubtitleProviderAdapter{}, selections: map[string]searchSelection{},
		queryCache: map[string]queryCacheEntry{}, inflight: map[string]*inflightSearch{},
		providerMu: map[string]*sync.Mutex{},
	}
	if opts.APIKey != "" {
		svc.RegisterAdapter(NewOpenSubtitlesAdapter(OpenSubtitlesOptions{
			APIKey: opts.APIKey, Logger: opts.Logger, Username: opts.Username, Password: opts.Password,
		}))
	}
	return svc
}

// RegisterAdapter registers or replaces a provider adapter by ID.
func (s *Service) RegisterAdapter(adapter SubtitleProviderAdapter) {
	if adapter == nil {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	id := adapter.ID()
	if _, exists := s.adapters[id]; !exists {
		s.adapterIDs = append(s.adapterIDs, id)
	}
	s.adapters[id] = adapter
}

// ReplaceAdapters replaces all configured providers and clears selections and
// query caches.
func (s *Service) ReplaceAdapters(adapters []SubtitleProviderAdapter) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.adapters = map[string]SubtitleProviderAdapter{}
	s.adapterIDs = nil
	for _, adapter := range adapters {
		if adapter == nil {
			continue
		}
		id := adapter.ID()
		if _, exists := s.adapters[id]; !exists {
			s.adapterIDs = append(s.adapterIDs, id)
		}
		s.adapters[id] = adapter
	}
	s.selections = map[string]searchSelection{}
	s.queryCache = map[string]queryCacheEntry{}
}

// ClearAdapters removes all provider adapters.
func (s *Service) ClearAdapters() { s.ReplaceAdapters(nil) }

// GetProvider returns a registered provider adapter.
func (s *Service) GetProvider(id string) SubtitleProviderAdapter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.adapters[id]
}

func (s *Service) firstAdapter() SubtitleProviderAdapter {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, id := range s.adapterIDs {
		if adapter, ok := s.adapters[id]; ok {
			return adapter
		}
	}
	return nil
}

// ProviderSummary describes a registered provider.
type ProviderSummary struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Enabled bool   `json:"enabled"`
}

// ListProviders lists registered provider adapters in registration order.
func (s *Service) ListProviders() []ProviderSummary {
	s.mu.Lock()
	defer s.mu.Unlock()
	out := make([]ProviderSummary, 0, len(s.adapterIDs))
	for _, id := range s.adapterIDs {
		if adapter, ok := s.adapters[id]; ok {
			out = append(out, ProviderSummary{ID: adapter.ID(), Name: adapter.Name(), Enabled: true})
		}
	}
	return out
}

func (s *Service) requireProvider(id string) (SubtitleProviderAdapter, error) {
	adapter := s.GetProvider(id)
	if adapter == nil {
		return nil, apierr.New("subtitle_provider_not_found", "Subtitle provider "+id+" not found", http.StatusBadRequest, nil)
	}
	return adapter, nil
}

func (s *Service) providerLock(providerID string) *sync.Mutex {
	s.mu.Lock()
	defer s.mu.Unlock()
	lock := s.providerMu[providerID]
	if lock == nil {
		lock = &sync.Mutex{}
		s.providerMu[providerID] = lock
	}
	return lock
}

func runSerialized[T any](s *Service, providerID string, fn func() (T, error)) (T, error) {
	lock := s.providerLock(providerID)
	lock.Lock()
	defer lock.Unlock()
	return fn()
}

// TestProvider tests a registered provider serially.
func (s *Service) TestProvider(ctx context.Context, id string) error {
	adapter, err := s.requireProvider(id)
	if err != nil {
		return err
	}
	_, err = runSerialized(s, id, func() (struct{}, error) { return struct{}{}, adapter.Test(ctx) })
	return err
}

// Search queries the selected provider with caching and in-flight deduplication.
func (s *Service) Search(ctx context.Context, opts SearchOptions) ([]SubtitleSearchResult, error) {
	var adapter SubtitleProviderAdapter
	if opts.ProviderID != nil && *opts.ProviderID != "" {
		resolved, err := s.requireProvider(*opts.ProviderID)
		if err != nil {
			return nil, err
		}
		adapter = resolved
	} else {
		adapter = s.firstAdapter()
	}
	if adapter == nil {
		return nil, apierr.New("no_subtitle_providers", "No subtitle providers configured", http.StatusBadRequest, nil)
	}
	keyBytes, err := json.Marshal([]any{adapter.ID(), opts})
	if err != nil {
		return nil, err
	}
	key := string(keyBytes)
	now := time.Now().UnixMilli()
	s.mu.Lock()
	if cached, ok := s.queryCache[key]; ok && cached.expiresAt > now {
		s.mu.Unlock()
		return cached.results, nil
	}
	if pending, ok := s.inflight[key]; ok {
		s.mu.Unlock()
		<-pending.done
		return pending.results, pending.err
	}
	entry := &inflightSearch{done: make(chan struct{})}
	s.inflight[key] = entry
	s.mu.Unlock()
	results, err := runSerialized(s, adapter.ID(), func() ([]SubtitleSearchResult, error) {
		return adapter.Search(ctx, opts)
	})
	s.mu.Lock()
	if err == nil {
		s.queryCache[key] = queryCacheEntry{results: results, expiresAt: time.Now().UnixMilli() + queryCacheTTL}
	}
	delete(s.inflight, key)
	entry.results = results
	entry.err = err
	close(entry.done)
	s.mu.Unlock()
	return results, err
}

// CacheSearchResults stores opaque selections per media file and returns copies
// tagged with a fresh searchId.
func (s *Service) CacheSearchResults(mediaFileID string, results []SubtitleSearchResult) []SubtitleSearchResult {
	now := time.Now().UnixMilli()
	s.mu.Lock()
	defer s.mu.Unlock()
	for id, selection := range s.selections {
		if selection.expiresAt <= now {
			delete(s.selections, id)
		}
	}
	out := make([]SubtitleSearchResult, 0, len(results))
	for _, result := range results {
		searchID := ids.NewULID()
		s.selections[searchID] = searchSelection{mediaFileID: mediaFileID, result: result, expiresAt: now + searchSelectionTTL}
		copyResult := result
		copyResult.SearchID = &searchID
		out = append(out, copyResult)
	}
	return out
}

// ResolveSearchResult resolves an opaque search selection for its media file.
func (s *Service) ResolveSearchResult(mediaFileID, searchID string) (SubtitleSearchResult, error) {
	now := time.Now().UnixMilli()
	s.mu.Lock()
	selection, ok := s.selections[searchID]
	s.mu.Unlock()
	if !ok || selection.expiresAt <= now {
		return SubtitleSearchResult{}, apierr.New("subtitle_search_expired", "This subtitle search has expired; search again", http.StatusBadRequest, nil)
	}
	if selection.mediaFileID != mediaFileID {
		return SubtitleSearchResult{}, apierr.New("subtitle_target_mismatch", "The selected subtitle belongs to a different media file", http.StatusBadRequest, nil)
	}
	return selection.result, nil
}

// DownloadOptions overrides language, flags, and replacement behavior.
type DownloadOptions struct {
	Language *string
	Flags    []string
	Replace  bool
}

// DownloadResult is the result of downloading and writing a subtitle sidecar.
type DownloadResult struct {
	Path     string           `json:"path"`
	Subtitle SubtitleDownload `json:"subtitle"`
}

// Download downloads a selected subtitle result and writes it atomically next
// to the media file.
func (s *Service) Download(ctx context.Context, result SubtitleSearchResult, mediaPath string, opts *DownloadOptions) (DownloadResult, error) {
	adapter, err := s.requireProvider(result.ProviderID)
	if err != nil {
		return DownloadResult{}, err
	}
	selectedFileID := result.ID
	if result.FileID != nil {
		selectedFileID = strconv.Itoa(*result.FileID)
	}
	download, err := runSerialized(s, adapter.ID(), func() (SubtitleDownload, error) {
		return adapter.Download(ctx, selectedFileID, result.ProviderID)
	})
	if err != nil {
		return DownloadResult{}, err
	}
	fallbackFormat := result.Format
	if download.Format != "" {
		fallbackFormat = download.Format
	}
	extension := SubtitleFileExtension(download.FileName, fallbackFormat)
	language := result.Language
	flags := result.Flags
	replace := false
	if opts != nil {
		if opts.Language != nil {
			language = *opts.Language
		}
		if opts.Flags != nil {
			flags = opts.Flags
		}
		replace = opts.Replace
	}
	uniqueFlags := uniqueStrings(flags)
	subtitleName := SubtitleSidecarPath(mediaPath, language, extension, uniqueFlags)
	requestCtx, cancel := context.WithTimeout(ctx, downloadTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(requestCtx, http.MethodGet, download.DownloadURL, nil)
	if err != nil {
		return DownloadResult{}, err
	}
	response, err := s.httpClient.Do(req)
	if err != nil {
		return DownloadResult{}, err
	}
	defer response.Body.Close()
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return DownloadResult{}, apierr.New("subtitle_download", fmt.Sprintf("Failed to download subtitle: HTTP %d", response.StatusCode), http.StatusBadGateway, nil)
	}
	data, err := io.ReadAll(io.LimitReader(response.Body, maxSubtitleBytes+1))
	if err != nil {
		return DownloadResult{}, err
	}
	if len(data) == 0 {
		return DownloadResult{}, apierr.New("subtitle_download", "The downloaded subtitle is empty", http.StatusBadGateway, nil)
	}
	if len(data) > maxSubtitleBytes {
		return DownloadResult{}, apierr.New("subtitle_download", "The downloaded subtitle exceeds the 64 MB limit", http.StatusBadRequest, nil)
	}
	if err := WriteSubtitleAtomic(subtitleName, data, replace); err != nil {
		return DownloadResult{}, err
	}
	return DownloadResult{Path: subtitleName, Subtitle: download}, nil
}

// AutoDownloadItem is the media identity used for automatic subtitle lookup.
type AutoDownloadItem struct {
	ID            string
	ImdbID        *string
	TmdbID        *int
	TvdbID        *int
	Title         *string
	Year          *int
	SeasonNumber  *int
	EpisodeNumber *int
}

// AutoDownloadOptions configures an automatic subtitle download.
type AutoDownloadOptions struct {
	Language        string
	ProviderID      *string
	HearingImpaired string
	Forced          string
}

// AutoDownloadResult is returned when a subtitle was downloaded automatically.
type AutoDownloadResult struct {
	Path     string
	Subtitle SubtitleDownload
	Result   SubtitleSearchResult
}

// AutoDownload checks coverage, searches, ranks, and downloads the best result.
func (s *Service) AutoDownload(ctx context.Context, item AutoDownloadItem, mediaPath string, opts AutoDownloadOptions) (*AutoDownloadResult, error) {
	exists, err := s.CheckExistingSubtitles(mediaPath, opts.Language)
	if err != nil {
		return nil, err
	}
	if exists {
		return nil, nil
	}
	results, err := s.Search(ctx, SearchOptions{
		ImdbID: item.ImdbID, TmdbID: item.TmdbID, TvdbID: item.TvdbID, Title: item.Title,
		Year: item.Year, Language: opts.Language, SeasonNumber: item.SeasonNumber,
		EpisodeNumber: item.EpisodeNumber, ProviderID: opts.ProviderID,
	})
	if err != nil {
		return nil, err
	}
	if len(results) == 0 {
		return nil, nil
	}
	ranked := ScoreSubtitleResults(results, ScoreOptions{
		MediaName: filepath.Base(mediaPath), HearingImpaired: opts.HearingImpaired, Forced: opts.Forced,
	})
	selected := ranked[0]
	downloaded, err := s.Download(ctx, selected, mediaPath, &DownloadOptions{Language: &opts.Language})
	if err != nil {
		return nil, err
	}
	return &AutoDownloadResult{Path: downloaded.Path, Subtitle: downloaded.Subtitle, Result: selected}, nil
}

// CheckExistingSubtitles reports whether a sidecar for language already exists.
func (s *Service) CheckExistingSubtitles(mediaPath, language string) (bool, error) {
	normalized := scan.NormalizeLanguage(&language)
	base := filepath.Base(mediaPath)
	videoBase := strings.TrimSuffix(base, filepath.Ext(base))
	for _, path := range importer.DiscoverSidecarFiles(mediaPath) {
		name := filepath.Base(path)
		extension := filepath.Ext(name)
		start := len(videoBase) + 1
		end := len(name) - len(extension)
		tagsSlice := ""
		if start <= end && start <= len(name) && end >= 0 {
			tagsSlice = name[start:end]
		}
		for _, tag := range strings.Split(tagsSlice, ".") {
			tagCopy := tag
			if optionalStringEqual(scan.NormalizeLanguage(&tagCopy), normalized) {
				return true, nil
			}
		}
	}
	return false, nil
}

func optionalStringEqual(a, b *string) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

// ScoreOptions tunes automatic result scoring.
type ScoreOptions struct {
	MediaName       string
	HearingImpaired string
	Forced          string
}

var tokenPattern = regexp.MustCompile(`[a-z0-9]+`)

func tokenize(value string) []string {
	matches := tokenPattern.FindAllString(strings.ToLower(value), -1)
	seen := map[string]bool{}
	out := []string{}
	for _, match := range matches {
		if len(match) <= 1 || seen[match] {
			continue
		}
		seen[match] = true
		out = append(out, match)
	}
	return out
}

func containsString(list []string, target string) bool {
	for _, value := range list {
		if value == target {
			return true
		}
	}
	return false
}

func jsRound(value float64) float64 { return math.Floor(value + 0.5) }

// ScoreSubtitleResults ranks subtitle search results.
func ScoreSubtitleResults(results []SubtitleSearchResult, opts ScoreOptions) []SubtitleSearchResult {
	mediaTokens := tokenize(opts.MediaName)
	ranked := make([]SubtitleSearchResult, 0, len(results))
	for _, result := range results {
		hearingImpaired := (result.HearingImpaired != nil && *result.HearingImpaired) || containsString(result.Flags, FlagSDH) || containsString(result.Flags, FlagCC)
		forced := (result.ForeignPartsOnly != nil && *result.ForeignPartsOnly) || containsString(result.Flags, FlagForced)
		scoreValue := 0.0
		if result.Score != nil {
			scoreValue = *result.Score
		}
		downloadCount := 0
		if result.DownloadCount != nil {
			downloadCount = *result.DownloadCount
		}
		score := scoreValue*10 + math.Log10(float64(downloadCount)+1)*5
		releaseName := result.MovieName
		if result.Release != nil {
			releaseName = *result.Release
		} else if result.FileName != nil {
			releaseName = *result.FileName
		}
		releaseTokens := tokenize(releaseName)
		overlap := 0
		for _, token := range mediaTokens {
			if containsString(releaseTokens, token) {
				overlap++
			}
		}
		score += float64(overlap) * 8
		if opts.HearingImpaired == "only" {
			if hearingImpaired {
				score += 40
			} else {
				score -= 100
			}
		}
		if opts.HearingImpaired == "never" && hearingImpaired {
			score -= 50
		}
		if opts.Forced == "only" {
			if forced {
				score += 40
			} else {
				score -= 100
			}
		}
		if opts.Forced == "never" && forced {
			score -= 50
		}
		if (result.AITranslated != nil && *result.AITranslated) || (result.MachineTranslated != nil && *result.MachineTranslated) {
			score -= 20
		}
		rounded := jsRound(score*100) / 100
		copyResult := result
		copyResult.Score = &rounded
		ranked = append(ranked, copyResult)
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		scoreI, scoreJ := 0.0, 0.0
		if ranked[i].Score != nil {
			scoreI = *ranked[i].Score
		}
		if ranked[j].Score != nil {
			scoreJ = *ranked[j].Score
		}
		if scoreI != scoreJ {
			return scoreI > scoreJ
		}
		countI, countJ := 0, 0
		if ranked[i].DownloadCount != nil {
			countI = *ranked[i].DownloadCount
		}
		if ranked[j].DownloadCount != nil {
			countJ = *ranked[j].DownloadCount
		}
		return countI > countJ
	})
	return ranked
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := []string{}
	for _, value := range values {
		if !seen[value] {
			seen[value] = true
			out = append(out, value)
		}
	}
	return out
}
