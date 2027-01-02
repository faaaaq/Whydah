package server_test

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"
	"testing"

	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/metadata"
)

type fakeMetaProvider struct {
	search              []metadata.SearchResult
	movie               *metadata.MetadataItem
	series              *metadata.MetadataItem
	credits             *metadata.TitleCredits
	person              *metadata.PersonDetails
	searchPeopleResults []metadata.PersonSearchResult
	popularPeople       []metadata.PersonSearchResult
	trendingResults     []metadata.SearchResult
	recs                []metadata.SearchResult
	artworks            []metadata.ImageRef
	collection          *metadata.MetadataCollection
	episodesBySeason    map[int][]metadata.EpisodeMetadata
	calls               int
}

var _ metadata.Provider = (*fakeMetaProvider)(nil)

func (f *fakeMetaProvider) ID() string      { return "tmdb" }
func (f *fakeMetaProvider) Version() string { return "1.0.0" }
func (f *fakeMetaProvider) Label() string   { return "Fake TMDB" }
func (f *fakeMetaProvider) Capabilities() []metadata.Capability {
	return []metadata.Capability{
		metadata.CapabilitySearch, metadata.CapabilityMovie, metadata.CapabilitySeries,
		metadata.CapabilityEpisodes, metadata.CapabilityTrending, metadata.CapabilityDiscover,
		metadata.CapabilityCredits, metadata.CapabilityPeople,
	}
}
func (f *fakeMetaProvider) DefaultPriority() int { return 10 }
func (f *fakeMetaProvider) Search(ctx context.Context, query string, kind metadata.Kind) ([]metadata.SearchResult, error) {
	f.calls++
	return f.search, nil
}
func (f *fakeMetaProvider) GetMovie(ctx context.Context, ids metadata.ExternalIds) (*metadata.MetadataItem, error) {
	f.calls++
	return f.movie, nil
}
func (f *fakeMetaProvider) GetSeries(ctx context.Context, ids metadata.ExternalIds) (*metadata.MetadataItem, error) {
	f.calls++
	return f.series, nil
}
func (f *fakeMetaProvider) GetEpisodes(ctx context.Context, ids metadata.ExternalIds, season int) ([]metadata.EpisodeMetadata, error) {
	if f.episodesBySeason != nil {
		if episodes, ok := f.episodesBySeason[season]; ok {
			return episodes, nil
		}
	}
	return []metadata.EpisodeMetadata{}, nil
}
func (f *fakeMetaProvider) Trending(ctx context.Context, kind metadata.Kind, window string) ([]metadata.SearchResult, error) {
	f.calls++
	return f.trendingResults, nil
}
func (f *fakeMetaProvider) Popular(ctx context.Context, kind metadata.Kind) ([]metadata.SearchResult, error) {
	f.calls++
	return f.trendingResults, nil
}
func (f *fakeMetaProvider) Discover(ctx context.Context, params map[string]string) ([]metadata.SearchResult, error) {
	return []metadata.SearchResult{}, nil
}
func (f *fakeMetaProvider) Recommendations(ctx context.Context, ids metadata.ExternalIds, kind metadata.Kind) ([]metadata.SearchResult, error) {
	f.calls++
	return f.recs, nil
}
func (f *fakeMetaProvider) GetArtwork(ctx context.Context, ids metadata.ExternalIds, kind metadata.Kind) ([]metadata.ImageRef, error) {
	f.calls++
	return f.artworks, nil
}
func (f *fakeMetaProvider) GetCredits(ctx context.Context, ids metadata.ExternalIds, kind metadata.Kind) (*metadata.TitleCredits, error) {
	f.calls++
	return f.credits, nil
}
func (f *fakeMetaProvider) SearchPeople(ctx context.Context, query string, page int) ([]metadata.PersonSearchResult, error) {
	f.calls++
	return f.searchPeopleResults, nil
}
func (f *fakeMetaProvider) PopularPeople(ctx context.Context, page int) ([]metadata.PersonSearchResult, error) {
	f.calls++
	return f.popularPeople, nil
}
func (f *fakeMetaProvider) GetPerson(ctx context.Context, tmdbID int) (*metadata.PersonDetails, error) {
	f.calls++
	return f.person, nil
}
func (f *fakeMetaProvider) GetCollection(ctx context.Context, collectionID int) (*metadata.MetadataCollection, error) {
	f.calls++
	return f.collection, nil
}
func (f *fakeMetaProvider) GetMovieReleaseDates(ctx context.Context, ids metadata.ExternalIds) (*metadata.MovieReleaseDates, error) {
	return nil, nil
}

func registerFakeMetadata(t *testing.T, h *testHarness, provider *fakeMetaProvider) {
	t.Helper()
	if err := h.metadataSvc.Registry().Register(provider); err != nil {
		t.Fatalf("register fake metadata provider: %v", err)
	}
}

func TestMetadataProviderConfigRoutes(t *testing.T) {
	t.Setenv("WHYDAH_TVDB_KEY", "env-tvdb")
	t.Setenv("WHYDAH_TMDB_KEY", "")
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	list := h.call("GET", "/api/v1/config/metadata-providers", nil, s, nil)
	if list.status != 200 {
		t.Fatalf("list providers = %d %s", list.status, list.rawBody)
	}
	rows, _ := list.body2()
	if len(rows) != 2 {
		t.Fatalf("providers = %s", list.rawBody)
	}
	first, _ := rows[0].(map[string]any)
	second, _ := rows[1].(map[string]any)
	if first["kind"] != "tmdb" || first["name"] != "TMDB" || first["enabled"] != true || first["priority"].(float64) != 10 || first["rateLimit"] != nil || first["hasApiKey"] != false {
		t.Fatalf("tmdb row = %v", first)
	}
	if second["kind"] != "tvdb" || second["hasApiKey"] != true {
		t.Fatalf("tvdb row = %v", second)
	}

	patch := h.call("PATCH", "/api/v1/config/metadata-providers/tmdb", map[string]any{
		"apiKey":   "secret-tmdb",
		"enabled":  false,
		"priority": 3,
		"rateLimit": map[string]any{
			"requests": 10, "windowMs": 20000, "concurrency": 2,
		},
	}, s, nil)
	if patch.status != 200 || patch.body["ok"] != true {
		t.Fatalf("patch provider = %d %s", patch.status, patch.rawBody)
	}
	var encrypted sql.NullString
	var enabled, priority int
	var rateLimit sql.NullString
	if err := h.raw.QueryRow(ctx, `SELECT api_key_enc, enabled, priority, rate_limit FROM metadata_providers WHERE kind = 'tmdb'`).
		Scan(&encrypted, &enabled, &priority, &rateLimit); err != nil {
		t.Fatalf("query provider: %v", err)
	}
	if !encrypted.Valid || encrypted.String == "" {
		t.Fatal("api key was not encrypted")
	}
	decrypted, err := h.secrets.Decrypt(encrypted.String)
	if err != nil || string(decrypted) != "secret-tmdb" {
		t.Fatalf("decrypted = %q err = %v", decrypted, err)
	}
	if enabled != 0 || priority != 3 {
		t.Fatalf("enabled=%d priority=%d", enabled, priority)
	}
	var parsedRate map[string]float64
	if err := json.Unmarshal([]byte(rateLimit.String), &parsedRate); err != nil || parsedRate["requests"] != 10 || parsedRate["windowMs"] != 20000 || parsedRate["concurrency"] != 2 {
		t.Fatalf("rate limit = %q err=%v", rateLimit.String, err)
	}
	provider, ok := h.metadataSvc.Registry().TryGet("tmdb")
	if !ok {
		t.Fatal("tmdb provider missing after configure")
	}
	tmdbProvider, ok := provider.(*metadata.TMDBProvider)
	if !ok || tmdbProvider.APIKey != "secret-tmdb" {
		t.Fatalf("tmdb provider = %#v", provider)
	}

	list = h.call("GET", "/api/v1/config/metadata-providers", nil, s, nil)
	rows, _ = list.body2()
	first, _ = rows[0].(map[string]any)
	if first["enabled"] != false || first["priority"].(float64) != 3 || first["hasApiKey"] != true {
		t.Fatalf("patched row = %v", first)
	}
	rl, _ := first["rateLimit"].(map[string]any)
	if rl == nil || rl["requests"].(float64) != 10 || rl["windowMs"].(float64) != 20000 || rl["concurrency"].(float64) != 2 {
		t.Fatalf("patched rateLimit = %v", first["rateLimit"])
	}

	// Omitting apiKey keeps the existing encrypted key; priority updates via COALESCE.
	patch = h.call("PATCH", "/api/v1/config/metadata-providers/tmdb", map[string]any{"priority": 7}, s, nil)
	if patch.status != 200 {
		t.Fatalf("second patch = %d %s", patch.status, patch.rawBody)
	}
	var encrypted2 sql.NullString
	var enabled2, priority2 int
	if err := h.raw.QueryRow(ctx, `SELECT api_key_enc, enabled, priority FROM metadata_providers WHERE kind = 'tmdb'`).
		Scan(&encrypted2, &enabled2, &priority2); err != nil {
		t.Fatalf("query provider 2: %v", err)
	}
	if encrypted2.String != encrypted.String || enabled2 != 0 || priority2 != 7 {
		t.Fatalf("unexpected provider state enc=%q enabled=%d priority=%d", encrypted2.String, enabled2, priority2)
	}
	// Empty apiKey does not overwrite the stored key, enabled can be re-enabled.
	patch = h.call("PATCH", "/api/v1/config/metadata-providers/tmdb", map[string]any{"apiKey": "", "enabled": true}, s, nil)
	if patch.status != 200 {
		t.Fatalf("third patch = %d %s", patch.status, patch.rawBody)
	}
	if err := h.raw.QueryRow(ctx, `SELECT api_key_enc, enabled FROM metadata_providers WHERE kind = 'tmdb'`).Scan(&encrypted2, &enabled2); err != nil {
		t.Fatalf("query provider 3: %v", err)
	}
	if encrypted2.String != encrypted.String || enabled2 != 1 {
		t.Fatalf("unexpected provider state after empty key enc=%q enabled=%d", encrypted2.String, enabled2)
	}

	bad := h.call("PATCH", "/api/v1/config/metadata-providers/tmdb", map[string]any{"rateLimit": map[string]any{"requests": 1}}, s, nil)
	if bad.status != 400 || errCode(bad.body) != "validation_error" {
		t.Fatalf("bad rateLimit = %d %s", bad.status, bad.rawBody)
	}

	// Non-admin users cannot read or mutate provider configuration.
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "reader-meta", Password: "password123", Role: auth.RoleReadonly}); err != nil {
		t.Fatalf("create reader: %v", err)
	}
	login := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "reader-meta", "password": "password123"}, nil)
	var cookie string
	for _, c := range login.cookies {
		if c.Name == "whydah_session" {
			cookie = c.Name + "=" + c.Value
		}
	}
	reader := session{cookie: cookie, csrf: login.body["csrfToken"].(string)}
	if res := h.call("GET", "/api/v1/config/metadata-providers", nil, reader, nil); res.status != 403 {
		t.Fatalf("reader list providers = %d %s", res.status, res.rawBody)
	}
	if res := h.call("PATCH", "/api/v1/config/metadata-providers/tmdb", map[string]any{"priority": 1}, reader, nil); res.status != 403 {
		t.Fatalf("reader patch provider = %d %s", res.status, res.rawBody)
	}
}

// body2 decodes the top-level JSON array response body.
func (r response) body2() ([]any, bool) {
	var out []any
	if err := json.Unmarshal(r.rawBody, &out); err != nil {
		return nil, false
	}
	return out, true
}

func TestMetadataDiscoverPeopleAndHealthRoutes(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	fake := &fakeMetaProvider{
		search: []metadata.SearchResult{
			{Provider: "tmdb", IDs: metadata.ExternalIds{Tmdb: 550}, Title: "Fight Club", Kind: metadata.KindMovie},
			{Provider: "tmdb", IDs: metadata.ExternalIds{Tmdb: 999}, Title: "Other Movie", Kind: metadata.KindMovie},
		},
		movie: &metadata.MetadataItem{
			Provider: "tmdb", Kind: metadata.KindMovie, IDs: metadata.ExternalIds{Tmdb: 550}, Title: "Fight Club",
			AlternateTitles: []metadata.AlternateTitle{}, Images: []metadata.ImageRef{}, Genres: []string{},
			Collection: &metadata.CollectionRef{ID: 10, Name: "Fight Collection"},
		},
		credits: &metadata.TitleCredits{
			Cast: []metadata.CastMember{{Name: "Edward Norton", Character: "Narrator", Order: 0}},
			Crew: []metadata.CrewMember{{Name: "David Fincher", Job: "Director"}},
		},
		trendingResults: []metadata.SearchResult{{Provider: "tmdb", IDs: metadata.ExternalIds{Tmdb: 550}, Title: "Fight Club", Kind: metadata.KindMovie}},
		searchPeopleResults: []metadata.PersonSearchResult{
			{Provider: "tmdb", TmdbID: 287, Name: "Brad Pitt", KnownFor: []string{"Fight Club"}},
		},
		popularPeople: []metadata.PersonSearchResult{
			{Provider: "tmdb", TmdbID: 288, Name: "Popular Person", KnownFor: []string{}},
		},
		person: &metadata.PersonDetails{
			Provider: "tmdb", TmdbID: 287, Name: "Brad Pitt",
			Movies: []metadata.PersonCredit{
				{TmdbID: 550, MediaType: "movie", Title: "Fight Club"},
				{TmdbID: 999, MediaType: "movie", Title: "Other Movie"},
			},
			Shows: []metadata.PersonCredit{},
		},
	}
	registerFakeMetadata(t, h, fake)
	now := int64(1700000000000)
	if _, err := h.raw.Exec(ctx, `INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, images, tags, genres, studios, added_at, updated_at, tmdb_id) VALUES ('lib1', 'movie', 'Fight Club', 'fight club', 1999, 'released', 1, '[]', '[]', '[]', '[]', ?, ?, 550)`, now, now); err != nil {
		t.Fatalf("insert library item: %v", err)
	}

	search := h.call("GET", "/api/v1/discover/search?query=fight&kind=movie", nil, s, nil)
	if search.status != 200 {
		t.Fatalf("discover search = %d %s", search.status, search.rawBody)
	}
	results, _ := search.body2()
	if len(results) != 2 {
		t.Fatalf("search results = %s", search.rawBody)
	}
	first, _ := results[0].(map[string]any)
	second, _ := results[1].(map[string]any)
	if first["inLibrary"] != true || first["libraryItemId"] != "lib1" || first["title"] != "Fight Club" {
		t.Fatalf("owned result = %v", first)
	}
	if second["inLibrary"] != false {
		t.Fatalf("unowned result = %v", second)
	}
	if _, present := second["libraryItemId"]; present {
		t.Fatalf("unowned result should not include libraryItemId: %v", second)
	}
	if missing := h.call("GET", "/api/v1/discover/search?kind=movie", nil, s, nil); missing.status != 400 || errCode(missing.body) != "validation_error" {
		t.Fatalf("missing query = %d %s", missing.status, missing.rawBody)
	}
	if bad := h.call("GET", "/api/v1/discover/search?query=x&kind=book", nil, s, nil); bad.status != 400 || errCode(bad.body) != "validation_error" {
		t.Fatalf("bad kind = %d %s", bad.status, bad.rawBody)
	}

	details := h.call("GET", "/api/v1/discover/details?kind=movie&tmdbId=550", nil, s, nil)
	if details.status != 200 {
		t.Fatalf("discover details = %d %s", details.status, details.rawBody)
	}
	item, _ := details.body["item"].(map[string]any)
	if item == nil || item["title"] != "Fight Club" || details.body["inLibrary"] != true || details.body["libraryItemId"] != "lib1" {
		t.Fatalf("details = %s", details.rawBody)
	}
	if creditsMap, _ := details.body["credits"].(map[string]any); creditsMap == nil || len(creditsMap["cast"].([]any)) != 1 {
		t.Fatalf("details credits = %v", details.body["credits"])
	}
	unowned := h.call("GET", "/api/v1/discover/details?kind=movie&tmdbId=999", nil, s, nil)
	if unowned.status != 200 || unowned.body["inLibrary"] != false || unowned.body["libraryItemId"] != nil {
		t.Fatalf("unowned details = %d %s", unowned.status, unowned.rawBody)
	}
	if noID := h.call("GET", "/api/v1/discover/details?kind=movie", nil, s, nil); noID.status != 400 || errCode(noID.body) != "bad_request" {
		t.Fatalf("details without id = %d %s", noID.status, noID.rawBody)
	}

	trending := h.call("GET", "/api/v1/discover/trending?kind=movie&window=day", nil, s, nil)
	if trending.status != 200 {
		t.Fatalf("trending = %d %s", trending.status, trending.rawBody)
	}
	if trendRows, _ := trending.body2(); len(trendRows) != 1 {
		t.Fatalf("trending rows = %s", trending.rawBody)
	}
	if bad := h.call("GET", "/api/v1/discover/trending?window=month", nil, s, nil); bad.status != 400 {
		t.Fatalf("bad trending window = %d %s", bad.status, bad.rawBody)
	}

	people := h.call("GET", "/api/v1/discover/people?query=brad&page=2", nil, s, nil)
	if people.status != 200 || people.body["page"].(float64) != 2 || people.body["hasMore"] != false {
		t.Fatalf("people = %d %s", people.status, people.rawBody)
	}
	peopleRows, _ := people.body["results"].([]any)
	if len(peopleRows) != 1 || peopleRows[0].(map[string]any)["name"] != "Brad Pitt" {
		t.Fatalf("people rows = %v", peopleRows)
	}
	popularPeople := h.call("GET", "/api/v1/discover/people", nil, s, nil)
	if popularPeople.status != 200 {
		t.Fatalf("popular people = %d %s", popularPeople.status, popularPeople.rawBody)
	}
	popularRows, _ := popularPeople.body["results"].([]any)
	if len(popularRows) != 1 || popularRows[0].(map[string]any)["name"] != "Popular Person" {
		t.Fatalf("popular rows = %v", popularRows)
	}
	if bad := h.call("GET", "/api/v1/discover/people?page=101", nil, s, nil); bad.status != 400 {
		t.Fatalf("bad page = %d %s", bad.status, bad.rawBody)
	}

	person := h.call("GET", "/api/v1/people/287", nil, s, nil)
	if person.status != 200 || person.body["name"] != "Brad Pitt" {
		t.Fatalf("person = %d %s", person.status, person.rawBody)
	}
	movies, _ := person.body["movies"].([]any)
	if len(movies) != 2 {
		t.Fatalf("person movies = %s", person.rawBody)
	}
	ownedCredit, _ := movies[0].(map[string]any)
	if ownedCredit["inLibrary"] != true || ownedCredit["libraryItemId"] != "lib1" || ownedCredit["libraryKind"] != "movie" {
		t.Fatalf("owned credit = %v", ownedCredit)
	}
	unownedCredit, _ := movies[1].(map[string]any)
	if _, present := unownedCredit["inLibrary"]; present {
		t.Fatalf("unowned credit should not have inLibrary: %v", unownedCredit)
	}
	if bad := h.call("GET", "/api/v1/people/0", nil, s, nil); bad.status != 400 || errCode(bad.body) != "bad_request" {
		t.Fatalf("invalid person id = %d %s", bad.status, bad.rawBody)
	}

	// Ignored titles.
	ignore := h.call("POST", "/api/v1/discover/ignored", map[string]any{"tmdbId": 550, "kind": "movie"}, s, nil)
	if ignore.status != 200 || ignore.body["ok"] != true {
		t.Fatalf("ignore = %d %s", ignore.status, ignore.rawBody)
	}
	dupe := h.call("POST", "/api/v1/discover/ignored", map[string]any{"tmdbId": 550, "kind": "movie"}, s, nil)
	if dupe.status != 200 {
		t.Fatalf("duplicate ignore = %d %s", dupe.status, dupe.rawBody)
	}
	ignoredList := h.call("GET", "/api/v1/discover/ignored", nil, s, nil)
	ignoredRows, _ := ignoredList.body2()
	if ignoredList.status != 200 || len(ignoredRows) != 1 {
		t.Fatalf("ignored list = %d %s", ignoredList.status, ignoredList.rawBody)
	}
	if ignoredRows[0].(map[string]any)["tmdbId"].(float64) != 550 || ignoredRows[0].(map[string]any)["kind"] != "movie" {
		t.Fatalf("ignored row = %v", ignoredRows[0])
	}
	if bad := h.call("POST", "/api/v1/discover/ignored", map[string]any{"tmdbId": 0, "kind": "movie"}, s, nil); bad.status != 400 {
		t.Fatalf("bad ignore = %d %s", bad.status, bad.rawBody)
	}
	if bad := h.call("DELETE", "/api/v1/discover/ignored/abc", nil, s, nil); bad.status != 400 || errCode(bad.body) != "bad_request" {
		t.Fatalf("bad unignore id = %d %s", bad.status, bad.rawBody)
	}
	unignore := h.call("DELETE", "/api/v1/discover/ignored/550?kind=movie", nil, s, nil)
	if unignore.status != 200 {
		t.Fatalf("unignore = %d %s", unignore.status, unignore.rawBody)
	}
	afterUnignore := h.call("GET", "/api/v1/discover/ignored", nil, s, nil)
	if rows, _ := afterUnignore.body2(); len(rows) != 0 {
		t.Fatalf("ignored after unignore = %s", afterUnignore.rawBody)
	}

	// Health reports provider state and cache stats; refresh clears the cache.
	health := h.call("GET", "/api/v1/system/metadata/health", nil, s, nil)
	if health.status != 200 {
		t.Fatalf("metadata health = %d %s", health.status, health.rawBody)
	}
	providers, _ := health.body["providers"].([]any)
	if len(providers) == 0 {
		t.Fatalf("metadata health providers = %s", health.rawBody)
	}
	providerEntry, _ := providers[0].(map[string]any)
	stats, _ := providerEntry["stats"].(map[string]any)
	if providerEntry["provider"] != "tmdb" || providerEntry["breaker"] != "closed" || stats["requests"].(float64) < 1 {
		t.Fatalf("provider health = %v", providerEntry)
	}
	cache, _ := health.body["cache"].(map[string]any)
	if cache["entries"].(float64) < 1 {
		t.Fatalf("metadata cache = %v", cache)
	}
	// Calling search again serves from cache.
	callsBefore := fake.calls
	again := h.call("GET", "/api/v1/discover/search?query=fight&kind=movie", nil, s, nil)
	if again.status != 200 || fake.calls != callsBefore {
		t.Fatalf("cached search calls = %d, want %d (status %d)", fake.calls, callsBefore, again.status)
	}
	refresh := h.call("POST", "/api/v1/system/metadata/refresh", nil, s, nil)
	if refresh.status != 200 || refresh.body["ok"] != true {
		t.Fatalf("refresh = %d %s", refresh.status, refresh.rawBody)
	}
	healthAfter := h.call("GET", "/api/v1/system/metadata/health", nil, s, nil)
	cacheAfter, _ := healthAfter.body["cache"].(map[string]any)
	if cacheAfter["entries"].(float64) != 0 {
		t.Fatalf("cache after refresh = %v", cacheAfter)
	}
	if res := h.call("GET", "/api/v1/discover/search?query=fight&kind=movie", nil, s, nil); res.status != 200 || fake.calls <= callsBefore {
		t.Fatalf("search after refresh did not re-fetch: calls=%d status=%d", fake.calls, res.status)
	}
	systemHealth := h.call("GET", "/api/v1/system/health", nil, s, nil)
	if systemHealth.status != 200 {
		t.Fatalf("system health = %d %s", systemHealth.status, systemHealth.rawBody)
	}
	if metadataHealth, ok := systemHealth.body["metadata"].([]any); !ok || len(metadataHealth) == 0 {
		t.Fatalf("system health metadata = %v", systemHealth.body["metadata"])
	}
}

func TestMetadataLibraryRoutes(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	fake := &fakeMetaProvider{
		movie: &metadata.MetadataItem{
			Provider: "tmdb", Kind: metadata.KindMovie, IDs: metadata.ExternalIds{Tmdb: 550}, Title: "Fight Club",
			AlternateTitles: []metadata.AlternateTitle{}, Images: []metadata.ImageRef{}, Genres: []string{},
			Collection: &metadata.CollectionRef{ID: 10, Name: "Fight Collection"},
		},
		series: &metadata.MetadataItem{
			Provider: "tmdb", Kind: metadata.KindSeries, IDs: metadata.ExternalIds{Tmdb: 1396, Tvdb: 81189}, Title: "Breaking Bad",
			AlternateTitles: []metadata.AlternateTitle{}, Images: []metadata.ImageRef{}, Genres: []string{},
		},
		credits: &metadata.TitleCredits{
			Cast: []metadata.CastMember{{Name: "Edward Norton", Character: "Narrator", Order: 0}},
			Crew: []metadata.CrewMember{{Name: "David Fincher", Job: "Director"}},
		},
		recs: []metadata.SearchResult{{Provider: "tmdb", IDs: metadata.ExternalIds{Tmdb: 807}, Title: "Se7en", Kind: metadata.KindMovie}},
		artworks: []metadata.ImageRef{
			{URL: "https://img.test/p1.jpg", Type: "poster", Language: "en"},
			{URL: "https://img.test/b1.jpg", Type: "fanart"},
		},
		collection: &metadata.MetadataCollection{
			ID: 10, Name: "Fight Collection", Overview: "Collection", Poster: "https://img.test/c.jpg",
			Parts: []metadata.MetadataCollectionPart{
				{TmdbID: 550, Title: "Fight Club"},
				{TmdbID: 551, Title: "Fight Club 2"},
				{TmdbID: 552, Title: "Fight Club 3"},
			},
		},
	}
	registerFakeMetadata(t, h, fake)
	now := int64(1700000000000)
	if _, err := h.raw.Exec(ctx, `INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, images, tags, genres, studios, added_at, updated_at, tmdb_id, tvdb_id, imdb_id) VALUES
		('lib1', 'movie', 'Fight Club', 'fight club', 1999, 'released', 1, '[]', '[]', '[]', '[]', ?, ?, 550, NULL, 'tt0137523'),
		('lib2', 'movie', 'Fight Club 2', 'fight club 2', 2005, 'released', 1, '[]', '[]', '[]', '[]', ?, ?, 551, NULL, NULL),
		('lib3', 'series', 'Breaking Bad', 'breaking bad', 2008, 'released', 1, '[]', '[]', '[]', '[]', ?, ?, 1396, 81189, NULL)`, now, now, now, now, now, now); err != nil {
		t.Fatalf("insert library items: %v", err)
	}

	credits := h.call("GET", "/api/v1/library/lib1/credits", nil, s, nil)
	if credits.status != 200 {
		t.Fatalf("library credits = %d %s", credits.status, credits.rawBody)
	}
	cast, _ := credits.body["cast"].([]any)
	if len(cast) != 1 || cast[0].(map[string]any)["name"] != "Edward Norton" {
		t.Fatalf("credits cast = %v", credits.body)
	}
	seriesCredits := h.call("GET", "/api/v1/library/lib3/credits", nil, s, nil)
	if seriesCredits.status != 200 {
		t.Fatalf("series credits = %d %s", seriesCredits.status, seriesCredits.rawBody)
	}
	if missing := h.call("GET", "/api/v1/library/missing/credits", nil, s, nil); missing.status != 404 || errCode(missing.body) != "not_found" {
		t.Fatalf("missing credits = %d %s", missing.status, missing.rawBody)
	}

	recs := h.call("GET", "/api/v1/library/lib1/recommendations", nil, s, nil)
	if recs.status != 200 {
		t.Fatalf("recommendations = %d %s", recs.status, recs.rawBody)
	}
	if rows, _ := recs.body2(); len(rows) != 1 || rows[0].(map[string]any)["title"] != "Se7en" {
		t.Fatalf("recommendations rows = %s", recs.rawBody)
	}

	artwork := h.call("GET", "/api/v1/library/lib1/artwork", nil, s, nil)
	if artwork.status != 200 {
		t.Fatalf("artwork list = %d %s", artwork.status, artwork.rawBody)
	}
	options, _ := artwork.body["options"].([]any)
	if len(options) != 2 || options[0].(map[string]any)["url"] != "https://img.test/p1.jpg" || options[1].(map[string]any)["type"] != "fanart" {
		t.Fatalf("artwork options = %s", artwork.rawBody)
	}

	franchise := h.call("GET", "/api/v1/library/lib1/franchise", nil, s, nil)
	if franchise.status != 200 {
		t.Fatalf("franchise = %d %s", franchise.status, franchise.rawBody)
	}
	collection, _ := franchise.body["collection"].(map[string]any)
	if collection == nil || collection["id"].(float64) != 10 || collection["name"] != "Fight Collection" || collection["poster"] != "https://img.test/c.jpg" {
		t.Fatalf("franchise collection = %s", franchise.rawBody)
	}
	parts, _ := franchise.body["parts"].([]any)
	if len(parts) != 3 {
		t.Fatalf("franchise parts = %s", franchise.rawBody)
	}
	part0 := parts[0].(map[string]any)
	part1 := parts[1].(map[string]any)
	part2 := parts[2].(map[string]any)
	if part0["inLibrary"] != true || part0["libraryItemId"] != "lib1" || part0["isCurrent"] != true {
		t.Fatalf("part0 = %v", part0)
	}
	if part1["inLibrary"] != true || part1["libraryItemId"] != "lib2" || part1["isCurrent"] != false {
		t.Fatalf("part1 = %v", part1)
	}
	if part2["inLibrary"] != false || part2["libraryItemId"] != nil || part2["isCurrent"] != false {
		t.Fatalf("part2 = %v", part2)
	}
	seriesFranchise := h.call("GET", "/api/v1/library/lib3/franchise", nil, s, nil)
	if seriesFranchise.status != 200 || seriesFranchise.body["collection"] != nil {
		t.Fatalf("series franchise = %d %s", seriesFranchise.status, seriesFranchise.rawBody)
	}
	seriesParts, _ := seriesFranchise.body["parts"].([]any)
	if len(seriesParts) != 0 {
		t.Fatalf("series franchise parts = %s", seriesFranchise.rawBody)
	}

	// Artwork list for a series item still returns metadata artwork.
	seriesArtwork := h.call("GET", "/api/v1/library/lib3/artwork", nil, s, nil)
	if seriesArtwork.status != 200 || len(seriesArtwork.body["options"].([]any)) != 2 {
		t.Fatalf("series artwork = %d %s", seriesArtwork.status, seriesArtwork.rawBody)
	}
	_ = http.StatusOK
}
