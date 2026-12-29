package metadata

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/testutil"
)

type fakeProvider struct {
	id       string
	caps     []Capability
	priority int

	mu          sync.Mutex
	searchCalls int
	searchFn    func(ctx context.Context, query string, kind Kind) ([]SearchResult, error)
	movieFn     func(ctx context.Context, ids ExternalIds) (*MetadataItem, error)
}

func (f *fakeProvider) ID() string      { return f.id }
func (f *fakeProvider) Version() string { return "1.0.0" }
func (f *fakeProvider) Label() string   { return f.id }
func (f *fakeProvider) Capabilities() []Capability {
	return f.caps
}
func (f *fakeProvider) DefaultPriority() int { return f.priority }
func (f *fakeProvider) Search(ctx context.Context, query string, kind Kind) ([]SearchResult, error) {
	f.mu.Lock()
	f.searchCalls++
	fn := f.searchFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, query, kind)
	}
	return []SearchResult{}, nil
}
func (f *fakeProvider) calls() int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.searchCalls
}
func (f *fakeProvider) GetMovie(ctx context.Context, ids ExternalIds) (*MetadataItem, error) {
	if f.movieFn != nil {
		return f.movieFn(ctx, ids)
	}
	return nil, nil
}
func (f *fakeProvider) GetSeries(ctx context.Context, ids ExternalIds) (*MetadataItem, error) {
	return nil, nil
}
func (f *fakeProvider) GetEpisodes(ctx context.Context, ids ExternalIds, season int) ([]EpisodeMetadata, error) {
	return []EpisodeMetadata{}, nil
}

func newTestService(t *testing.T, adapters []Provider, configs []ProviderConfig, now *int64) *Service {
	t.Helper()
	raw := testutil.MigratedSQLite(t)
	registry := providers.NewRegistry[Provider]("metadata", "1", nil)
	for _, adapter := range adapters {
		if err := registry.Register(adapter); err != nil {
			t.Fatalf("register %s: %v", adapter.ID(), err)
		}
	}
	opts := Options{
		DB:       raw,
		Registry: registry,
		Providers: func() ([]ProviderConfig, error) {
			return configs, nil
		},
		TTL: TTLMinutes{Search: 1, Item: 1, Trending: 1, Artwork: 1},
	}
	if now != nil {
		opts.Now = func() int64 { return atomic.LoadInt64(now) }
	}
	return NewService(opts)
}

func TestSearchTriesProvidersInPriorityOrder(t *testing.T) {
	first := &fakeProvider{id: "tmdb", caps: []Capability{CapabilitySearch}, priority: 10}
	second := &fakeProvider{id: "tvdb", caps: []Capability{CapabilitySearch}, priority: 20}
	second.searchFn = func(ctx context.Context, query string, kind Kind) ([]SearchResult, error) {
		return []SearchResult{{Provider: "tvdb", Title: "Fallback"}}, nil
	}
	configs := []ProviderConfig{{ID: "tmdb", Enabled: true, Priority: 10}, {ID: "tvdb", Enabled: true, Priority: 20}}
	service := newTestService(t, []Provider{first, second}, configs, nil)
	results := service.Search(context.Background(), "query", KindSeries, PriorityUser)
	if len(results) != 1 || results[0].Title != "Fallback" {
		t.Fatalf("results = %+v", results)
	}
	if first.calls() != 1 || second.calls() != 1 {
		t.Fatalf("calls = %d/%d", first.calls(), second.calls())
	}

	// First provider returning results short-circuits lower-priority providers.
	first.searchFn = func(ctx context.Context, query string, kind Kind) ([]SearchResult, error) {
		return []SearchResult{{Provider: "tmdb", Title: "Primary"}}, nil
	}
	results = service.Search(context.Background(), "other", KindSeries, PriorityUser)
	if len(results) != 1 || results[0].Title != "Primary" {
		t.Fatalf("results = %+v", results)
	}
	if second.calls() != 1 {
		t.Fatalf("second provider should not have been called again, calls=%d", second.calls())
	}
}

func TestSearchRespectsDisabledProvider(t *testing.T) {
	provider := &fakeProvider{id: "tmdb", caps: []Capability{CapabilitySearch}, priority: 10}
	provider.searchFn = func(ctx context.Context, query string, kind Kind) ([]SearchResult, error) {
		return []SearchResult{{Title: "Should not happen"}}, nil
	}
	service := newTestService(t, []Provider{provider}, []ProviderConfig{{ID: "tmdb", Enabled: false, Priority: 10}}, nil)
	results := service.Search(context.Background(), "anything", KindMovie, PriorityUser)
	if len(results) != 0 || provider.calls() != 0 {
		t.Fatalf("results=%v calls=%d", results, provider.calls())
	}
}

func TestSearchCachesAndExpiresAndInvalidates(t *testing.T) {
	var now int64 = 1_000_000
	provider := &fakeProvider{id: "tmdb", caps: []Capability{CapabilitySearch}, priority: 10}
	provider.searchFn = func(ctx context.Context, query string, kind Kind) ([]SearchResult, error) {
		return []SearchResult{{Provider: "tmdb", Title: query, Kind: kind, IDs: ExternalIds{Tmdb: 1}}}, nil
	}
	service := newTestService(t, []Provider{provider}, []ProviderConfig{{ID: "tmdb", Enabled: true, Priority: 10}}, &now)
	ctx := context.Background()
	first := service.Search(ctx, "hello", KindMovie, PriorityUser)
	second := service.Search(ctx, "hello", KindMovie, PriorityUser)
	if len(first) != 1 || len(second) != 1 || second[0].Title != "hello" {
		t.Fatalf("first=%+v second=%+v", first, second)
	}
	if provider.calls() != 1 {
		t.Fatalf("calls = %d, want 1 due to cache", provider.calls())
	}
	health := service.Health()
	if len(health) != 1 || health[0].Stats.Requests != 1 || health[0].Stats.CacheHits != 1 {
		t.Fatalf("health = %+v", health)
	}
	// Advance past the one-minute TTL.
	now += 61_000
	third := service.Search(ctx, "hello", KindMovie, PriorityUser)
	if len(third) != 1 || provider.calls() != 2 {
		t.Fatalf("third=%+v calls=%d", third, provider.calls())
	}
	if err := service.Invalidate(ctx, "tmdb"); err != nil {
		t.Fatalf("invalidate: %v", err)
	}
	var count int
	if err := service.db.QueryRow(ctx, `SELECT COUNT(*) FROM metadata_cache`).Scan(&count); err != nil {
		t.Fatalf("count: %v", err)
	}
	if count != 0 {
		t.Fatalf("cache rows = %d", count)
	}
}

func TestSearchDeduplicatesInflightRequests(t *testing.T) {
	gate := make(chan struct{})
	started := make(chan struct{}, 1)
	provider := &fakeProvider{id: "tmdb", caps: []Capability{CapabilitySearch}, priority: 10}
	provider.searchFn = func(ctx context.Context, query string, kind Kind) ([]SearchResult, error) {
		started <- struct{}{}
		<-gate
		return []SearchResult{{Title: "Shared"}}, nil
	}
	service := newTestService(t, []Provider{provider}, []ProviderConfig{{ID: "tmdb", Enabled: true, Priority: 10}}, nil)
	var wg sync.WaitGroup
	results := make([][]SearchResult, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(index int) {
			defer wg.Done()
			results[index] = service.Search(context.Background(), "shared", KindMovie, PriorityUser)
		}(i)
	}
	<-started
	time.Sleep(30 * time.Millisecond)
	close(gate)
	wg.Wait()
	if provider.calls() != 1 {
		t.Fatalf("calls = %d, want 1", provider.calls())
	}
	for i, result := range results {
		if len(result) != 1 || result[0].Title != "Shared" {
			t.Fatalf("result[%d] = %+v", i, result)
		}
	}
}

func TestCircuitBreakerOpensAfterFailures(t *testing.T) {
	var now int64 = 1_000_000
	var attempt int
	provider := &fakeProvider{id: "tmdb", caps: []Capability{CapabilitySearch}, priority: 10}
	provider.searchFn = func(ctx context.Context, query string, kind Kind) ([]SearchResult, error) {
		attempt++
		if attempt <= 2 {
			return nil, errors.New("upstream down")
		}
		return []SearchResult{{Title: "Recovered"}}, nil
	}
	service := newTestService(t, []Provider{provider}, []ProviderConfig{{ID: "tmdb", Enabled: true, Priority: 10}}, &now)
	service.breaker = BreakerConfig{Threshold: 2, CooldownMs: 5_000}
	ctx := context.Background()
	for i := 0; i < 2; i++ {
		if results := service.Search(ctx, "q", KindMovie, PriorityUser); len(results) != 0 {
			t.Fatalf("results = %v", results)
		}
	}
	health := service.Health()
	if len(health) != 1 || health[0].Breaker != "open" || health[0].OpenUntil == nil || *health[0].OpenUntil != now+5_000 {
		t.Fatalf("health = %+v", health)
	}
	// While open, calls are rejected without hitting the provider.
	_ = service.Search(ctx, "q2", KindMovie, PriorityUser)
	if provider.calls() != 2 {
		t.Fatalf("calls = %d, want 2", provider.calls())
	}
	// After cooldown the breaker closes and calls resume; success resets failures.
	now += 5_001
	if results := service.Search(ctx, "q3", KindMovie, PriorityUser); len(results) != 1 || results[0].Title != "Recovered" {
		t.Fatalf("results after cooldown = %+v", results)
	}
	if provider.calls() != 3 {
		t.Fatalf("calls = %d, want 3", provider.calls())
	}
	if health := service.Health(); health[0].Breaker != "closed" || health[0].OpenUntil != nil {
		t.Fatalf("health after cooldown = %+v", health[0])
	}
}

func TestGetMovieFallbackAndNormalisesPayload(t *testing.T) {
	breaking := &fakeProvider{id: "tmdb", caps: []Capability{CapabilityMovie}, priority: 10}
	breaking.movieFn = func(ctx context.Context, ids ExternalIds) (*MetadataItem, error) {
		return nil, errors.New("tmdb broken")
	}
	fallback := &fakeProvider{id: "custom", caps: []Capability{CapabilityMovie}, priority: 20}
	fallback.movieFn = func(ctx context.Context, ids ExternalIds) (*MetadataItem, error) {
		return &MetadataItem{Provider: "custom", Kind: KindMovie, Title: "Movie", IDs: ExternalIds{Tmdb: ids.Tmdb}}, nil
	}
	configs := []ProviderConfig{{ID: "tmdb", Enabled: true, Priority: 10}, {ID: "custom", Enabled: true, Priority: 20}}
	service := newTestService(t, []Provider{breaking, fallback}, configs, nil)
	item, err := service.GetMovie(context.Background(), ExternalIds{Tmdb: 42}, PriorityUser)
	if err != nil {
		t.Fatalf("get movie: %v", err)
	}
	if item == nil || item.Title != "Movie" || item.Provider != "custom" {
		t.Fatalf("item = %+v", item)
	}
	if item.AlternateTitles == nil || item.Images == nil || item.Genres == nil {
		t.Fatalf("expected normalised slices, got %+v", item)
	}
}

func TestSortHelpers(t *testing.T) {
	cases := map[string]string{
		"The Matrix":    "matrix",
		"A Quiet Place": "quiet place",
		"An Education":  "education",
		"The   ":        "",
		"Title":         "title",
	}
	for input, want := range cases {
		if got := NormalizeSortTitle(input); got != want {
			t.Errorf("NormalizeSortTitle(%q) = %q, want %q", input, got, want)
		}
	}
	if got := SortLetter("The Office"); got != "O" {
		t.Errorf("SortLetter = %q", got)
	}
	if got := SortLetter("123"); got != "#" {
		t.Errorf("SortLetter numeric = %q", got)
	}
}
