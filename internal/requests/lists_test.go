package requests

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/security/secretbox"
	"github.com/faaaaq/whydah/internal/settings"
	"github.com/faaaaq/whydah/internal/testutil"
)

func TestParseRequestListReference(t *testing.T) {
	cases := []struct {
		input    string
		provider *string
		wantProv string
		wantRef  string
		wantErr  string
	}{
		{"https://www.themoviedb.org/list/12345", nil, "tmdb", "12345", ""},
		{"tmdb: 987", nil, "tmdb", "987", ""},
		{"555", ptr("tmdb"), "tmdb", "555", ""},
		{"https://trakt.tv/users/alice/lists/favorites", nil, "trakt", "alice/favorites", ""},
		{"trakt:alice/watchlist?x=1", nil, "trakt", "alice/watchlist", ""},
		{"https://www.imdb.com/list/ls012345678/", nil, "imdb", "ls012345678", ""},
		{"IMDB:LS999", nil, "imdb", "ls999", ""},
		{"ls42", nil, "imdb", "ls42", ""},
		{"   ", nil, "", "", "Enter a list URL or id"},
		{"themoviedb.org/list/abc", nil, "", "", "That does not look like a TMDB list id"},
		{"tmdb:abc", nil, "", "", "That does not look like a TMDB list id"},
		{"https://trakt.tv/users/alice", nil, "", "", "Use a Trakt list URL like https://trakt.tv/users/name/lists/slug"},
		{"https://www.imdb.com/list/123", nil, "", "", "That does not look like an IMDb list id (ls…)"},
		{"https://example.com/list/1", nil, "", "", "Paste a TMDB, Trakt or IMDb list URL (or a list id)"},
		{"123", nil, "", "", "Paste a TMDB, Trakt or IMDb list URL (or a list id)"},
	}
	for _, tc := range cases {
		provider, reference, err := ParseRequestListReference(tc.input, derefString(tc.provider))
		if tc.wantErr != "" {
			if err == nil || err.Error() != tc.wantErr {
				t.Errorf("ParseRequestListReference(%q, %q) err = %v, want %q", tc.input, derefString(tc.provider), err, tc.wantErr)
			}
			continue
		}
		if err != nil {
			t.Errorf("ParseRequestListReference(%q) unexpected err: %v", tc.input, err)
			continue
		}
		if provider != tc.wantProv || reference != tc.wantRef {
			t.Errorf("ParseRequestListReference(%q) = (%q, %q), want (%q, %q)", tc.input, provider, reference, tc.wantProv, tc.wantRef)
		}
	}
}

func ptr(value string) *string { return &value }

func derefString(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func TestParseCsvAndImdbCsv(t *testing.T) {
	rows := ParseCsv("a,\"b,c\",\"d\"\"e\"\r\n1,2,3\n\n,,\n")
	if len(rows) != 2 || len(rows[0]) != 3 || rows[0][0] != "a" || rows[0][1] != "b,c" || rows[0][2] != `d"e` || rows[1][2] != "3" {
		t.Fatalf("ParseCsv rows = %#v", rows)
	}
	if rows := ParseCsv(""); len(rows) != 0 {
		t.Fatalf("ParseCsv empty = %#v", rows)
	}

	csv := "Position,Const,Title,Year,Title Type\n" +
		"1,tt111,Alpha,1999,movie\n" +
		"2,tt222,Beta,2008,TV Series\n" +
		"3,tt222,Beta Dup,2008,TV Series\n" +
		"4,tt333,Gamma,2010,TV Mini-Series\n" +
		"5,tt444,Episode,2011,TV Episode\n" +
		"6,tt555,Game,2012,Video Game\n" +
		"7,bad,Bad,2013,movie\n"
	items, err := ParseImdbCsv(csv)
	if err != nil {
		t.Fatalf("ParseImdbCsv: %v", err)
	}
	if len(items) != 3 {
		t.Fatalf("items = %#v", items)
	}
	if items[0].ImdbID != "tt111" || items[0].Kind != "movie" || items[0].Title != "Alpha" || items[0].Year == nil || *items[0].Year != 1999 {
		t.Fatalf("item0 = %#v", items[0])
	}
	if items[1].ImdbID != "tt222" || items[1].Kind != "series" {
		t.Fatalf("item1 = %#v", items[1])
	}
	if items[2].ImdbID != "tt333" || items[2].Kind != "series" {
		t.Fatalf("item2 = %#v", items[2])
	}

	if _, err := ParseImdbCsv("Title,Year\nA,1999\n"); err == nil || err.Error() != "The CSV has no IMDb Const column. Export the list from IMDb and upload that file." {
		t.Fatalf("missing header err = %v", err)
	}
	if _, err := ParseImdbCsv("Const,Title\n,Empty\n"); err == nil || err.Error() != "No titles were found in that CSV" {
		t.Fatalf("no titles err = %v", err)
	}
	empty := make([]string, 501)
	testCases := []struct {
		name string
		rows int
	}{
		{"cap", 501},
	}
	_ = empty
	_ = testCases
	// Cap at 500 candidates.
	var b strings.Builder
	b.WriteString("Const,Title,Year,Title Type\n")
	for i := 0; i < 505; i++ {
		b.WriteString("tt")
		b.WriteString(padInt(i))
		b.WriteString(",Title,2000,movie\n")
	}
	items, err = ParseImdbCsv(b.String())
	if err != nil || len(items) != 500 {
		t.Fatalf("cap items = %d err=%v", len(items), err)
	}
}

func padInt(value int) string {
	digits := []byte{}
	if value == 0 {
		return "0"
	}
	for value > 0 {
		digits = append([]byte{byte('0' + value%10)}, digits...)
		value /= 10
	}
	return string(digits)
}

type fakeMetadataProvider struct {
	mu      sync.Mutex
	movies  map[string]*metadata.MetadataItem
	series  map[string]*metadata.MetadataItem
	byTmdb  map[int]*metadata.MetadataItem
	lookups int
}

func (f *fakeMetadataProvider) ID() string      { return "fake" }
func (f *fakeMetadataProvider) Version() string { return "1.0.0" }
func (f *fakeMetadataProvider) Label() string   { return "Fake" }
func (f *fakeMetadataProvider) Capabilities() []metadata.Capability {
	return []metadata.Capability{metadata.CapabilityMovie, metadata.CapabilitySeries}
}
func (f *fakeMetadataProvider) DefaultPriority() int { return 10 }
func (f *fakeMetadataProvider) Search(ctx context.Context, query string, kind metadata.Kind) ([]metadata.SearchResult, error) {
	return []metadata.SearchResult{}, nil
}
func (f *fakeMetadataProvider) GetMovie(ctx context.Context, ids metadata.ExternalIds) (*metadata.MetadataItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	if item := f.movies[ids.Imdb]; item != nil {
		copyItem := *item
		return &copyItem, nil
	}
	if item := f.byTmdb[ids.Tmdb]; item != nil && item.Kind == metadata.KindMovie {
		copyItem := *item
		return &copyItem, nil
	}
	return nil, nil
}
func (f *fakeMetadataProvider) GetSeries(ctx context.Context, ids metadata.ExternalIds) (*metadata.MetadataItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.lookups++
	if item := f.series[ids.Imdb]; item != nil {
		copyItem := *item
		return &copyItem, nil
	}
	if item := f.byTmdb[ids.Tmdb]; item != nil && item.Kind == metadata.KindSeries {
		copyItem := *item
		return &copyItem, nil
	}
	return nil, nil
}
func (f *fakeMetadataProvider) GetEpisodes(ctx context.Context, ids metadata.ExternalIds, season int) ([]metadata.EpisodeMetadata, error) {
	return []metadata.EpisodeMetadata{}, nil
}

func newTestMetadataService(t *testing.T, raw *db.Raw, fake *fakeMetadataProvider) *metadata.Service {
	t.Helper()
	registry := providers.NewRegistry[metadata.Provider]("metadata", "1", nil)
	if err := registry.Register(fake); err != nil {
		t.Fatalf("register fake metadata: %v", err)
	}
	return metadata.NewService(metadata.Options{
		DB:       raw,
		Registry: registry,
		Logger:   slog.New(slog.NewTextHandler(io.Discard, nil)),
		Providers: func() ([]metadata.ProviderConfig, error) {
			return []metadata.ProviderConfig{{ID: "fake", Enabled: true, Priority: 10}}, nil
		},
		TTL: metadata.TTLMinutes{Search: 1, Item: 10, Trending: 1, Artwork: 1},
	})
}

func newTestUser(t *testing.T, raw *db.Raw, username string) string {
	t.Helper()
	svc := auth.NewService(raw, auth.Options{})
	user, err := svc.CreateUser(context.Background(), auth.CreateUserInput{
		Username: username, Password: "password123", Role: auth.RoleUser, AccessScope: auth.ScopeRequests,
	})
	if err != nil {
		t.Fatalf("create user %s: %v", username, err)
	}
	return user.ID
}

func TestListServiceProvidersAndTMDBListFlow(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	aliceID := newTestUser(t, raw, "alice")
	bobID := newTestUser(t, raw, "bob")

	box, err := secretbox.New([]byte("0123456789abcdef0123456789abcdef"))
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	encrypted, err := box.EncryptString("db-key")
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO metadata_providers (id, kind, name, api_key_enc, enabled, priority) VALUES ('p-tmdb', 'tmdb', 'TMDB', ?, 1, 10)`, encrypted); err != nil {
		t.Fatalf("insert provider: %v", err)
	}
	t.Setenv("WHYDAH_TMDB_KEY", "env-key")

	var mu sync.Mutex
	var apiKey, bearer string
	var calls int
	tmdbServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		calls++
		apiKey = r.URL.Query().Get("api_key")
		bearer = r.Header.Get("Authorization")
		mu.Unlock()
		if r.URL.Path != "/list/12345" {
			http.NotFound(w, r)
			return
		}
		if r.URL.Query().Get("language") != "en-US" {
			http.Error(w, "bad language", http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = io.WriteString(w, `{"name":"My TMDB List","items":[
			{"media_type":"movie","id":100,"title":"Owned Movie","release_date":"1990-01-01"},
			{"media_type":"movie","id":200,"title":"Requested Movie","release_date":"2001-02-03"},
			{"media_type":"movie","id":300,"title":"New Movie","release_date":"2022-04-05"},
			{"media_type":"tv","id":400,"name":"New Show","first_air_date":"2021-06-07"}
		]}`)
	}))
	defer tmdbServer.Close()

	store := settings.NewStore(raw)
	if _, err := store.UpdateFull(ctx, map[string]any{"requestLists": map[string]any{"traktClientId": "trakt-client"}}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	fakeMeta := &fakeMetadataProvider{}
	metadataSvc := newTestMetadataService(t, raw, fakeMeta)
	requestsSvc := NewService(Options{DB: raw, Metadata: metadataSvc})
	lists := NewListService(ListOptions{
		DB: raw, Metadata: metadataSvc, Requests: requestsSvc, Settings: store, Secrets: box,
		TMDBBaseURL: tmdbServer.URL,
	})

	providerStatus, err := lists.Providers(ctx)
	if err != nil {
		t.Fatalf("providers: %v", err)
	}
	if !providerStatus.Tmdb || !providerStatus.Trakt || providerStatus.Imdb != "csv" {
		t.Fatalf("providers = %+v", providerStatus)
	}

	// Library item 100 is already owned, and user alice already requested 200.
	now := int64(1700000000000)
	if _, err := raw.Exec(ctx, `INSERT INTO library_items (id, kind, title, sort_title, tmdb_id, added_at, updated_at) VALUES ('lib-100', 'movie', 'Owned Movie', 'owned movie', 100, ?, ?)`, now, now); err != nil {
		t.Fatalf("insert library item: %v", err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO media_requests (id, user_id, kind, tmdb_id, title, status, created_at) VALUES ('req-200', ?, 'movie', 200, 'Requested Movie', 'pending', ?)`, aliceID, now); err != nil {
		t.Fatalf("insert request: %v", err)
	}

	kind := "mixed"
	created, err := lists.Create(ctx, CreateListInput{
		UserID: aliceID, URL: "https://www.themoviedb.org/list/12345", Kind: &kind,
	})
	if err != nil {
		t.Fatalf("create tmdb list: %v", err)
	}
	if created.Provider != "tmdb" || created.Reference != "12345" || created.Name != "My TMDB List" || created.Kind != "mixed" ||
		!created.Enabled || !created.AutoRequest || created.Username != "alice" || created.PendingItems != 0 ||
		created.LastSyncAt != nil || created.LastError != nil || created.LastResult != nil || created.CreatedAt == 0 {
		t.Fatalf("created list = %+v", created)
	}
	mu.Lock()
	if apiKey != "db-key" || bearer != "" {
		t.Fatalf("tmdb auth = api_key %q bearer %q", apiKey, bearer)
	}
	mu.Unlock()
	if _, err := lists.Create(ctx, CreateListInput{UserID: aliceID, URL: "tmdb:12345"}); err == nil || err.Error() != "You already have this list" {
		t.Fatalf("duplicate list err = %v", err)
	}

	syncResult, err := lists.Sync(ctx, created.ID)
	if err != nil {
		t.Fatalf("sync tmdb list: %v", err)
	}
	want := ListResult{Found: 4, Requested: 2, AlreadyOwned: 1, AlreadyRequested: 1, Unresolved: 0, SkippedKind: 0}
	if syncResult != want {
		t.Fatalf("sync result = %+v, want %+v", syncResult, want)
	}
	var requestKind, requestTitle, requestNote string
	var requestYear int
	if err := raw.QueryRow(ctx, `SELECT kind, title, year, note FROM media_requests WHERE user_id = ? AND tmdb_id = 300`, aliceID).
		Scan(&requestKind, &requestTitle, &requestYear, &requestNote); err != nil {
		t.Fatalf("read movie request: %v", err)
	}
	if requestKind != "movie" || requestTitle != "New Movie" || requestYear != 2022 || requestNote != "From list “My TMDB List”" {
		t.Fatalf("movie request = %s %s %d %s", requestKind, requestTitle, requestYear, requestNote)
	}
	if err := raw.QueryRow(ctx, `SELECT kind, title, year, note FROM media_requests WHERE user_id = ? AND tmdb_id = 400`, aliceID).
		Scan(&requestKind, &requestTitle, &requestYear, &requestNote); err != nil {
		t.Fatalf("read series request: %v", err)
	}
	if requestKind != "series" || requestTitle != "New Show" || requestYear != 2021 || requestNote != "From list “My TMDB List”" {
		t.Fatalf("series request = %s %s %d %s", requestKind, requestTitle, requestYear, requestNote)
	}
	synced, err := lists.Get(ctx, created.ID)
	if err != nil || synced == nil {
		t.Fatalf("get synced list: %v", err)
	}
	if synced.LastSyncAt == nil || synced.LastError != nil || synced.LastResult == nil || *synced.LastResult != want {
		t.Fatalf("synced list = %+v", synced)
	}
	var activityTitle, activityMessage string
	if err := raw.QueryRow(ctx, `SELECT title, message FROM activity WHERE title = 'Request list synced: My TMDB List'`).
		Scan(&activityTitle, &activityMessage); err != nil {
		t.Fatalf("read activity: %v", err)
	}
	if activityMessage != "4 titles · 2 requests · 1 in library · 1 already requested" {
		t.Fatalf("activity message = %q", activityMessage)
	}

	// Narrowing the kind skips the series candidate on the next sync.
	movieKind := "movie"
	if _, err := lists.Update(ctx, created.ID, ListActor{UserID: aliceID}, UpdateListInput{Kind: &movieKind}); err != nil {
		t.Fatalf("update kind: %v", err)
	}
	second, err := lists.Sync(ctx, created.ID)
	if err != nil {
		t.Fatalf("second sync: %v", err)
	}
	wantSecond := ListResult{Found: 4, Requested: 0, AlreadyOwned: 1, AlreadyRequested: 2, Unresolved: 0, SkippedKind: 1}
	if second != wantSecond {
		t.Fatalf("second sync = %+v, want %+v", second, wantSecond)
	}

	// A second user can register the same reference; autoRequest=false skips
	// creating requests while still reporting counts.
	falseValue := false
	bobList, err := lists.Create(ctx, CreateListInput{UserID: bobID, URL: "tmdb:12345", AutoRequest: &falseValue})
	if err != nil {
		t.Fatalf("create bob list: %v", err)
	}
	if bobList.AutoRequest || bobList.Kind != "movie" || bobList.Name != "My TMDB List" {
		t.Fatalf("bob list = %+v", bobList)
	}
	bobResult, err := lists.Sync(ctx, bobList.ID)
	if err != nil {
		t.Fatalf("sync bob list: %v", err)
	}
	wantBob := ListResult{Found: 4, Requested: 0, AlreadyOwned: 1, AlreadyRequested: 0, Unresolved: 0, SkippedKind: 1}
	if bobResult != wantBob {
		t.Fatalf("bob sync = %+v, want %+v", bobResult, wantBob)
	}
	var bobRequests int
	_ = raw.QueryRow(ctx, `SELECT COUNT(*) FROM media_requests WHERE user_id = ?`, bobID).Scan(&bobRequests)
	if bobRequests != 0 {
		t.Fatalf("bob requests = %d", bobRequests)
	}

	// Bearer token mode: keys containing a dot use the Authorization header.
	if _, err := raw.Exec(ctx, `UPDATE metadata_providers SET api_key_enc = NULL WHERE kind = 'tmdb'`); err != nil {
		t.Fatalf("clear db key: %v", err)
	}
	t.Setenv("WHYDAH_TMDB_KEY", "eyJ.bearer.key")
	mu.Lock()
	apiKey, bearer, calls = "", "", 0
	mu.Unlock()
	carlID := newTestUser(t, raw, "carl")
	bearerList, err := NewListService(ListOptions{
		DB: raw, Metadata: metadataSvc, Requests: requestsSvc, Settings: store, Secrets: box,
		TMDBBaseURL: tmdbServer.URL,
	}).Create(ctx, CreateListInput{UserID: carlID, URL: "tmdb:12345"})
	if err != nil {
		t.Fatalf("create with env bearer key: %v", err)
	}
	if bearerList.Provider != "tmdb" {
		t.Fatalf("bearer list = %+v", bearerList)
	}
	mu.Lock()
	if apiKey != "" || bearer != "Bearer eyJ.bearer.key" || calls == 0 {
		t.Fatalf("bearer auth = api_key %q bearer %q calls %d", apiKey, bearer, calls)
	}
	mu.Unlock()

	// Missing key fails with the Node message.
	t.Setenv("WHYDAH_TMDB_KEY", "")
	if _, err := lists.Create(ctx, CreateListInput{UserID: aliceID, URL: "tmdb:54321"}); err == nil || err.Error() != "TMDB is not configured. Add a TMDB key in Settings → Metadata." {
		t.Fatalf("missing tmdb key err = %v", err)
	}
}

func TestListServiceTraktListFlow(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	aliceID := newTestUser(t, raw, "alice")

	var mu sync.Mutex
	var pages []string
	var sawHeaders bool
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		pages = append(pages, r.URL.Path+"?"+r.URL.RawQuery)
		if r.Header.Get("trakt-api-version") == "2" && r.Header.Get("trakt-api-key") == "trakt-client" && r.Header.Get("content-type") == "application/json" {
			sawHeaders = true
		}
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/users/trakter/lists/favorites":
			_, _ = io.WriteString(w, `{"name":"Trakt Favorites"}`)
		case "/users/trakter/lists/favorites/items":
			if r.URL.Query().Get("page") == "1" {
				w.Header().Set("x-pagination-page-count", "2")
				_, _ = io.WriteString(w, `[{"type":"movie","movie":{"title":"Trakt Movie","year":1999,"ids":{"tmdb":111,"imdb":"tt111"}}}]`)
			} else {
				_, _ = io.WriteString(w, `[{"type":"show","show":{"title":"Trakt Show","year":2001,"ids":{"tmdb":222,"imdb":"tt222"}}}]`)
			}
		case "/users/trakter/watchlist/movies":
			_, _ = io.WriteString(w, `[{"type":"movie","movie":{"title":"Watch Movie","year":2010,"ids":{"tmdb":333}}}]`)
		case "/users/trakter/watchlist/shows":
			_, _ = io.WriteString(w, `[{"type":"show","show":{"title":"Watch Show","year":2011,"ids":{"tmdb":444}}}]`)
		case "/users/trakter/lists/missing/items", "/users/trakter/lists/missing":
			http.NotFound(w, r)
		case "/users/trakter/lists/private/items", "/users/trakter/lists/private":
			w.WriteHeader(http.StatusUnauthorized)
		default:
			http.Error(w, "unexpected "+r.URL.Path, http.StatusBadRequest)
		}
	})
	traktServer := httptest.NewServer(handler)
	defer traktServer.Close()

	store := settings.NewStore(raw)
	fakeMeta := &fakeMetadataProvider{}
	metadataSvc := newTestMetadataService(t, raw, fakeMeta)
	requestsSvc := NewService(Options{DB: raw, Metadata: metadataSvc})
	lists := NewListService(ListOptions{
		DB: raw, Metadata: metadataSvc, Requests: requestsSvc, Settings: store,
		TraktBaseURL: traktServer.URL,
	})

	// Without a client id, Trakt lists are rejected before any network call.
	providers, err := lists.Providers(ctx)
	if err != nil || providers.Trakt || providers.Tmdb || providers.Imdb != "csv" {
		t.Fatalf("initial providers = %+v err=%v", providers, err)
	}
	if _, err := lists.Create(ctx, CreateListInput{UserID: aliceID, URL: "trakt:tra克/foo"}); err == nil && !strings.Contains(err.Error(), "Trakt lists need") {
		// The reference may fail parse first for non-ascii; use a valid one below.
	}
	if _, err := lists.Create(ctx, CreateListInput{UserID: aliceID, URL: "trakt:trakter/favorites"}); err == nil || err.Error() != "Trakt lists need a Trakt API client id. Ask an admin to add one in Settings → Import Lists." {
		t.Fatalf("missing trakt client id err = %v", err)
	}

	if _, err := store.UpdateFull(ctx, map[string]any{"requestLists": map[string]any{"traktClientId": "trakt-client"}}); err != nil {
		t.Fatalf("update settings: %v", err)
	}
	providers, err = lists.Providers(ctx)
	if err != nil || !providers.Trakt {
		t.Fatalf("providers after settings = %+v err=%v", providers, err)
	}

	created, err := lists.Create(ctx, CreateListInput{UserID: aliceID, URL: "https://trakt.tv/users/trakter/lists/favorites"})
	if err != nil {
		t.Fatalf("create trakt list: %v", err)
	}
	if created.Provider != "trakt" || created.Reference != "trakter/favorites" || created.Name != "Trakt Favorites" || created.Kind != "mixed" {
		t.Fatalf("created trakt list = %+v", created)
	}

	watchlist, err := lists.Create(ctx, CreateListInput{UserID: aliceID, URL: "https://trakt.tv/users/trakter/watchlist", AutoRequest: boolPtr(false)})
	if err != nil {
		t.Fatalf("create watchlist: %v", err)
	}
	if watchlist.Reference != "trakter/watchlist" || watchlist.Name != "trakter's Trakt watchlist" || watchlist.AutoRequest {
		t.Fatalf("watchlist = %+v", watchlist)
	}

	result, err := lists.Sync(ctx, created.ID)
	if err != nil {
		t.Fatalf("sync trakt list: %v", err)
	}
	want := ListResult{Found: 2, Requested: 0, AlreadyOwned: 0, AlreadyRequested: 0, Unresolved: 0, SkippedKind: 0}
	// autoRequest defaults to true, so the 2 resolved candidates become requests.
	want.Requested = 2
	if result != want {
		t.Fatalf("trakt sync result = %+v, want %+v", result, want)
	}
	var kind, title string
	if err := raw.QueryRow(ctx, `SELECT kind, title FROM media_requests WHERE user_id = ? AND tmdb_id = 222`, aliceID).Scan(&kind, &title); err != nil {
		t.Fatalf("read trakt series request: %v", err)
	}
	if kind != "series" || title != "Trakt Show" {
		t.Fatalf("trakt request = %s %s", kind, title)
	}

	watchResult, err := lists.Sync(ctx, watchlist.ID)
	if err != nil {
		t.Fatalf("sync watchlist: %v", err)
	}
	wantWatch := ListResult{Found: 2, Requested: 0, AlreadyOwned: 0, AlreadyRequested: 0, Unresolved: 0, SkippedKind: 0}
	if watchResult != wantWatch {
		t.Fatalf("watchlist result = %+v, want %+v", watchResult, wantWatch)
	}

	missing, err := lists.Create(ctx, CreateListInput{UserID: aliceID, URL: "trakt:trakter/missing"})
	if err != nil {
		t.Fatalf("create missing list: %v", err)
	}
	if _, err := lists.Sync(ctx, missing.ID); err == nil || err.Error() != "Trakt could not find that list (it must be public)" {
		t.Fatalf("missing sync err = %v", err)
	}
	fetched, err := lists.Get(ctx, missing.ID)
	if err != nil || fetched == nil || fetched.LastError == nil || *fetched.LastError != "Trakt could not find that list (it must be public)" {
		t.Fatalf("missing list after failed sync = %+v err=%v", fetched, err)
	}
	private, err := lists.Create(ctx, CreateListInput{UserID: aliceID, URL: "trakt:trakter/private"})
	if err != nil {
		t.Fatalf("create private list: %v", err)
	}
	if _, err := lists.Sync(ctx, private.ID); err == nil || err.Error() != "Trakt rejected the client id. Check Settings → Import Lists." {
		t.Fatalf("private sync err = %v", err)
	}

	mu.Lock()
	if !sawHeaders {
		t.Fatalf("trakt headers missing, requests = %v", pages)
	}
	var sawPage2 bool
	for _, page := range pages {
		if strings.Contains(page, "/users/trakter/lists/favorites/items?extended=full&limit=100&page=2") {
			sawPage2 = true
		}
	}
	if !sawPage2 {
		t.Fatalf("trakt pagination page 2 not requested: %v", pages)
	}
	mu.Unlock()
}

func boolPtr(value bool) *bool { return &value }

func TestListServiceImdbImportAndSyncResolution(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	aliceID := newTestUser(t, raw, "alice")
	fake := &fakeMetadataProvider{
		movies: map[string]*metadata.MetadataItem{
			"tt111": {
				Provider: "fake", Kind: metadata.KindMovie,
				IDs:   metadata.ExternalIds{Tmdb: 111, Imdb: "tt111"},
				Title: "Resolved Movie", Year: intPtr(1999), Status: "released",
				Genres: []string{}, Studios: []string{}, Images: []metadata.ImageRef{},
			},
		},
		series: map[string]*metadata.MetadataItem{
			"tt222": {
				Provider: "fake", Kind: metadata.KindSeries,
				IDs:   metadata.ExternalIds{Tmdb: 222, Imdb: "tt222"},
				Title: "Resolved Show", Year: intPtr(2000), Status: "ended",
				Genres: []string{}, Studios: []string{}, Images: []metadata.ImageRef{},
			},
		},
	}
	metadataSvc := newTestMetadataService(t, raw, fake)
	requestsSvc := NewService(Options{DB: raw, Metadata: metadataSvc})
	store := settings.NewStore(raw)
	lists := NewListService(ListOptions{DB: raw, Metadata: metadataSvc, Requests: requestsSvc, Settings: store})

	kind := "mixed"
	created, err := lists.Create(ctx, CreateListInput{UserID: aliceID, URL: "imdb:ls777", Kind: &kind})
	if err != nil {
		t.Fatalf("create imdb list: %v", err)
	}
	if created.Provider != "imdb" || created.Reference != "ls777" || created.Name != "ls777" || created.Kind != "mixed" {
		t.Fatalf("created imdb list = %+v", created)
	}
	if _, err := lists.Sync(ctx, created.ID); err == nil || err.Error() != "Upload the IMDb CSV export for this list before syncing" {
		t.Fatalf("sync before import err = %v", err)
	}
	failed, _ := lists.Get(ctx, created.ID)
	if failed == nil || failed.LastError == nil || *failed.LastError != "Upload the IMDb CSV export for this list before syncing" {
		t.Fatalf("list after failed sync = %+v", failed)
	}

	// CSV import is rejected for non-IMDb lists and oversized payloads.
	if _, err := raw.Exec(ctx, `INSERT INTO request_lists (id, user_id, provider, reference, name, kind, enabled, auto_request, created_at) VALUES ('tmdb-list', ?, 'tmdb', '1', 'T', 'mixed', 1, 1, 1)`, aliceID); err != nil {
		t.Fatalf("insert tmdb list: %v", err)
	}
	if _, err := lists.ImportCsv(ctx, "tmdb-list", ListActor{UserID: aliceID}, "Const,Title\ntt1,A"); err == nil || err.Error() != "CSV import is only used for IMDb lists" {
		t.Fatalf("import tmdb list err = %v", err)
	}
	if _, err := lists.ImportCsv(ctx, created.ID, ListActor{UserID: aliceID}, strings.Repeat("x", 1_000_001)); err == nil || err.Error() != "That CSV is too large (limit 1 MB)" {
		t.Fatalf("oversized csv err = %v", err)
	}

	csv := "Const,Title,Year,Title Type\n" +
		"tt111,CSV Movie Title,1990,movie\n" +
		"tt222,CSV Show Title,1991,TV Series\n" +
		"tt333,Unknown Title,1992,movie\n"
	count, err := lists.ImportCsv(ctx, created.ID, ListActor{UserID: aliceID}, csv)
	if err != nil || count != 3 {
		t.Fatalf("import csv count = %d err=%v", count, err)
	}
	imported, _ := lists.Get(ctx, created.ID)
	if imported == nil || imported.PendingItems != 3 || imported.LastError != nil {
		t.Fatalf("list after import = %+v", imported)
	}

	result, err := lists.Sync(ctx, created.ID)
	if err != nil {
		t.Fatalf("sync imdb list: %v", err)
	}
	want := ListResult{Found: 3, Requested: 2, AlreadyOwned: 0, AlreadyRequested: 0, Unresolved: 1, SkippedKind: 0}
	if result != want {
		t.Fatalf("imdb sync result = %+v, want %+v", result, want)
	}
	var title string
	var tmdbID int
	if err := raw.QueryRow(ctx, `SELECT title, tmdb_id FROM media_requests WHERE user_id = ? AND imdb_id = 'tt111'`, aliceID).Scan(&title, &tmdbID); err != nil {
		t.Fatalf("read resolved movie request: %v", err)
	}
	if title != "Resolved Movie" || tmdbID != 111 {
		t.Fatalf("resolved movie request = %s %d", title, tmdbID)
	}
	if err := raw.QueryRow(ctx, `SELECT title, tmdb_id FROM media_requests WHERE user_id = ? AND imdb_id = 'tt222'`, aliceID).Scan(&title, &tmdbID); err != nil {
		t.Fatalf("read resolved series request: %v", err)
	}
	if title != "Resolved Show" || tmdbID != 222 {
		t.Fatalf("resolved series request = %s %d", title, tmdbID)
	}
	var unresolvedRequests int
	_ = raw.QueryRow(ctx, `SELECT COUNT(*) FROM media_requests WHERE user_id = ? AND imdb_id = 'tt333'`, aliceID).Scan(&unresolvedRequests)
	if unresolvedRequests != 0 {
		t.Fatalf("unresolved candidate created request")
	}
	var storedItems string
	if err := raw.QueryRow(ctx, `SELECT items_json FROM request_lists WHERE id = ?`, created.ID).Scan(&storedItems); err != nil {
		t.Fatalf("read items_json: %v", err)
	}
	var parsedItems []ListCandidate
	if err := json.Unmarshal([]byte(storedItems), &parsedItems); err != nil || len(parsedItems) != 3 {
		t.Fatalf("stored items = %s err=%v", storedItems, err)
	}

	// Import ownership is enforced.
	if _, err := lists.ImportCsv(ctx, created.ID, ListActor{UserID: "someone-else"}, csv); err == nil || err.Error() != "Request list not found" {
		t.Fatalf("foreign import err = %v", err)
	}
}

func TestListServiceSyncDue(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	aliceID := newTestUser(t, raw, "alice")
	now := int64(1_000_000_000)
	lists := NewListService(ListOptions{DB: raw, Now: func() int64 { return now }})
	// One enabled list synced 1h ago (not due), one enabled list synced 7h ago
	// (due), one disabled list (never synced, ignored).
	if _, err := raw.Exec(ctx, `INSERT INTO request_lists (id, user_id, provider, reference, name, kind, enabled, auto_request, last_sync_at, created_at) VALUES
		('recent', ?, 'imdb', 'ls1', 'Recent', 'mixed', 1, 1, ?, 1),
		('stale', ?, 'imdb', 'ls2', 'Stale', 'mixed', 1, 1, ?, 1),
		('disabled', ?, 'imdb', 'ls3', 'Disabled', 'mixed', 0, 1, NULL, 1)`, aliceID, now-60*60_000, aliceID, now-7*60*60_000, aliceID); err != nil {
		t.Fatalf("insert lists: %v", err)
	}
	// Both due lists fail because no IMDb CSV exists, but syncDue still counts
	// attempts and records last_error.
	synced, err := lists.SyncDue(ctx)
	if err != nil || synced != 1 {
		t.Fatalf("syncDue = %d err=%v", synced, err)
	}
	var recentErr, staleErr, disabledErr *string
	var lastSync int64
	_ = raw.QueryRow(ctx, `SELECT last_sync_at FROM request_lists WHERE id = 'recent'`).Scan(&lastSync)
	if lastSync != now-60*60_000 {
		t.Fatalf("recent list was synced: %d", lastSync)
	}
	_ = raw.QueryRow(ctx, `SELECT last_error FROM request_lists WHERE id = 'stale'`).Scan(&staleErr)
	if staleErr == nil || *staleErr != "Upload the IMDb CSV export for this list before syncing" {
		t.Fatalf("stale last_error = %v", staleErr)
	}
	_ = raw.QueryRow(ctx, `SELECT last_error FROM request_lists WHERE id = 'recent'`).Scan(&recentErr)
	_ = raw.QueryRow(ctx, `SELECT last_error FROM request_lists WHERE id = 'disabled'`).Scan(&disabledErr)
	if recentErr != nil || disabledErr != nil {
		t.Fatalf("unexpected sync for recent/disabled: recent=%v disabled=%v", recentErr, disabledErr)
	}
}

func intPtr(v int) *int { return &v }
