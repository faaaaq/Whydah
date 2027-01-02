package subtitles

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/testutil"
)

type fakeAdapter struct {
	id         string
	name       string
	searchFn   func(ctx context.Context, opts SearchOptions) ([]SubtitleSearchResult, error)
	downloadFn func(ctx context.Context, id, providerID string) (SubtitleDownload, error)
	testFn     func(ctx context.Context) error
}

func (f *fakeAdapter) ID() string   { return f.id }
func (f *fakeAdapter) Name() string { return f.name }
func (f *fakeAdapter) Search(ctx context.Context, opts SearchOptions) ([]SubtitleSearchResult, error) {
	if f.searchFn != nil {
		return f.searchFn(ctx, opts)
	}
	return []SubtitleSearchResult{}, nil
}
func (f *fakeAdapter) Download(ctx context.Context, id, providerID string) (SubtitleDownload, error) {
	if f.downloadFn != nil {
		return f.downloadFn(ctx, id, providerID)
	}
	return SubtitleDownload{}, nil
}
func (f *fakeAdapter) Test(ctx context.Context) error {
	if f.testFn != nil {
		return f.testFn(ctx)
	}
	return nil
}

func TestSidecarNamingAndAtomicWrite(t *testing.T) {
	got := SubtitleSidecarPath("/media/Example.2024.mkv", "eng", "SRT", []string{"sdh", "forced", "forced"})
	if got != "/media/Example.2024.en.forced.sdh.srt" {
		t.Fatalf("sidecar path = %q", got)
	}
	if got := SubtitleSidecarPath("/media/Movie.mkv", "zz", "bad/format", nil); got != "/media/Movie.zz.srt" {
		t.Fatalf("fallback sidecar path = %q", got)
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "Movie.en.srt")
	if err := WriteSubtitleAtomic(path, []byte("first"), false); err != nil {
		t.Fatalf("write: %v", err)
	}
	if err := WriteSubtitleAtomic(path, []byte("second"), false); err == nil {
		t.Fatal("expected conflict")
	} else if apiErr, ok := err.(*apierr.Error); !ok || apiErr.Code != "conflict" || apiErr.Status != 409 {
		t.Fatalf("conflict error = %#v", err)
	}
	data, _ := os.ReadFile(path)
	if string(data) != "first" {
		t.Fatalf("content after conflict = %q", data)
	}
	if err := WriteSubtitleAtomic(path, []byte("second"), true); err != nil {
		t.Fatalf("replace: %v", err)
	}
	data, _ = os.ReadFile(path)
	if string(data) != "second" {
		t.Fatalf("content after replace = %q", data)
	}
}

func TestServiceSelectionsAndDownload(t *testing.T) {
	service := NewService(ServiceOptions{})
	service.RegisterAdapter(&fakeAdapter{id: "opensubtitles", name: "OpenSubtitles"})
	service.RegisterAdapter(&fakeAdapter{id: "opensubtitles", name: "OpenSubtitles"})
	providers := service.ListProviders()
	if len(providers) != 1 || providers[0].ID != "opensubtitles" {
		t.Fatalf("providers = %+v", providers)
	}
	fileID := 42
	result := SubtitleSearchResult{
		ID: "provider-subtitle", ProviderID: "opensubtitles", FileID: &fileID,
		Language: "en", Format: "srt", Flags: []string{}, Release: stringPtr("Example.2024.1080p.WEB"),
		MovieName: "Example", Bytes: 0, DownloadURL: "",
	}
	cached := service.CacheSearchResults("mf1", []SubtitleSearchResult{result})
	if len(cached) != 1 || cached[0].SearchID == nil || *cached[0].SearchID == "" {
		t.Fatalf("cached = %+v", cached)
	}
	resolved, err := service.ResolveSearchResult("mf1", *cached[0].SearchID)
	if err != nil || resolved.ID != "provider-subtitle" || *resolved.FileID != 42 {
		t.Fatalf("resolved = %+v err=%v", resolved, err)
	}
	if _, err := service.ResolveSearchResult("mf2", *cached[0].SearchID); err == nil || !strings.Contains(err.Error(), "different media file") {
		t.Fatalf("mismatch err = %v", err)
	}

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("1\n00:00:01,000 --> 00:00:02,000\nHello"))
	}))
	defer server.Close()
	var downloadedIDs []string
	service.ReplaceAdapters([]SubtitleProviderAdapter{&fakeAdapter{
		id: "opensubtitles", name: "OpenSubtitles",
		downloadFn: func(ctx context.Context, id, providerID string) (SubtitleDownload, error) {
			downloadedIDs = append(downloadedIDs, id)
			return SubtitleDownload{
				Language: "en", Format: "srt", Flags: []string{}, FileName: stringPtr("chosen.srt"),
				DownloadURL: server.URL + "/chosen.srt", ProviderID: "opensubtitles",
			}, nil
		},
	}})
	service.httpClient = server.Client()
	dir := t.TempDir()
	mediaPath := filepath.Join(dir, "Example.2024.mkv")
	if err := os.WriteFile(mediaPath, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	downloaded, err := service.Download(context.Background(), result, mediaPath, nil)
	if err != nil {
		t.Fatalf("download: %v", err)
	}
	if len(downloadedIDs) != 1 || downloadedIDs[0] != "42" {
		t.Fatalf("downloaded ids = %v", downloadedIDs)
	}
	if downloaded.Path != filepath.Join(dir, "Example.2024.en.srt") {
		t.Fatalf("downloaded path = %q", downloaded.Path)
	}
	data, _ := os.ReadFile(downloaded.Path)
	if !strings.Contains(string(data), "Hello") {
		t.Fatalf("content = %q", data)
	}
	if _, err := service.Download(context.Background(), result, mediaPath, nil); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("second download err = %v", err)
	}
	if _, err := service.Download(context.Background(), result, mediaPath, &DownloadOptions{Replace: true}); err != nil {
		t.Fatalf("replace download: %v", err)
	}
	if len(downloadedIDs) != 3 {
		t.Fatalf("downloaded ids after replace = %v", downloadedIDs)
	}
	service.ClearAdapters()
	if len(service.ListProviders()) != 0 {
		t.Fatalf("providers after clear = %+v", service.ListProviders())
	}
}

func stringPtr(value string) *string  { return &value }
func intPtr(value int) *int           { return &value }
func floatPtr(value float64) *float64 { return &value }

func TestOpenSubtitlesContract(t *testing.T) {
	t.Run("search normalizes episode results and file IDs", func(t *testing.T) {
		var mu sync.Mutex
		var gotURL string
		var gotHeaders http.Header
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			mu.Lock()
			gotURL = r.URL.Path + "?" + r.URL.RawQuery
			gotHeaders = r.Header.Clone()
			mu.Unlock()
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"data":[{"id":"subtitle-1","attributes":{"language":"en","release":"Example.Show.S02E05.1080p.WEB","download_count":321,"ratings":8.5,"hearing_impaired":true,"foreign_parts_only":false,"ai_translated":false,"machine_translated":false,"feature_details":{"title":"Example Show","year":2024,"season_number":2,"episode_number":5},"files":[{"file_id":456,"file_name":"example.en.sdh.srt"}]}}]}`))
		}))
		defer server.Close()
		adapter := NewOpenSubtitlesAdapter(OpenSubtitlesOptions{APIKey: "test-key", BaseURL: server.URL + "/api/v1"})
		results, err := adapter.Search(context.Background(), SearchOptions{
			TmdbID: intPtr(100), SeasonNumber: intPtr(2), EpisodeNumber: intPtr(5),
			Language: "en", Title: stringPtr("Example Show"),
		})
		if err != nil {
			t.Fatalf("search: %v", err)
		}
		mu.Lock()
		urlValue := gotURL
		headers := gotHeaders
		mu.Unlock()
		if !strings.HasPrefix(urlValue, "/api/v1/subtitles?") {
			t.Fatalf("url = %q", urlValue)
		}
		for _, part := range []string{"parent_tmdb_id=100", "season_number=2", "episode_number=5", "languages=en", "query=Example+Show"} {
			if !strings.Contains(urlValue, part) {
				t.Fatalf("url %q missing %q", urlValue, part)
			}
		}
		if headers.Get("Api-Key") != "test-key" {
			t.Fatalf("Api-Key = %q", headers.Get("Api-Key"))
		}
		if headers.Get("Authorization") != "" {
			t.Fatalf("unexpected Authorization = %q", headers.Get("Authorization"))
		}
		if len(results) != 1 {
			t.Fatalf("results = %+v", results)
		}
		result := results[0]
		if result.ID != "subtitle-1" || result.ProviderID != "opensubtitles" || result.FileID == nil || *result.FileID != 456 ||
			result.FileName == nil || *result.FileName != "example.en.sdh.srt" ||
			result.Release == nil || *result.Release != "Example.Show.S02E05.1080p.WEB" ||
			result.Language != "en" || result.Format != "srt" ||
			result.SeasonNumber == nil || *result.SeasonNumber != 2 || result.EpisodeNumber == nil || *result.EpisodeNumber != 5 ||
			result.DownloadCount == nil || *result.DownloadCount != 321 ||
			result.HearingImpaired == nil || !*result.HearingImpaired ||
			len(result.Flags) != 1 || result.Flags[0] != "sdh" {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("downloads exact selected file and parses quota fields", func(t *testing.T) {
		var mu sync.Mutex
		var gotPath, gotBody, gotAPIKey string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			raw := make([]byte, 1024)
			n, _ := r.Body.Read(raw)
			mu.Lock()
			gotPath = r.URL.Path
			gotBody = string(raw[:n])
			gotAPIKey = r.Header.Get("Api-Key")
			mu.Unlock()
			w.Header().Set("content-type", "application/json")
			_, _ = w.Write([]byte(`{"link":"https://download.example/subtitle.srt","file_name":"subtitle.srt","requests":4,"remaining":1,"reset_time":"2 hours","reset_time_utc":"2026-12-14T12:00:00Z"}`))
		}))
		defer server.Close()
		adapter := NewOpenSubtitlesAdapter(OpenSubtitlesOptions{APIKey: "test-key", BaseURL: server.URL + "/api/v1"})
		result, err := adapter.Download(context.Background(), "456", "opensubtitles")
		if err != nil {
			t.Fatalf("download: %v", err)
		}
		mu.Lock()
		pathValue, bodyValue, apiKey := gotPath, gotBody, gotAPIKey
		mu.Unlock()
		if pathValue != "/api/v1/download" {
			t.Fatalf("path = %q", pathValue)
		}
		var body map[string]any
		if err := json.Unmarshal([]byte(bodyValue), &body); err != nil || body["file_id"] != float64(456) {
			t.Fatalf("body = %q err=%v", bodyValue, err)
		}
		if apiKey != "test-key" {
			t.Fatalf("api key = %q", apiKey)
		}
		if result.ProviderID != "opensubtitles" || result.FileName == nil || *result.FileName != "subtitle.srt" ||
			result.Format != "srt" || result.DownloadURL != "https://download.example/subtitle.srt" ||
			result.Requests == nil || *result.Requests != 4 || result.Remaining == nil || *result.Remaining != 1 ||
			result.ResetTime == nil || *result.ResetTime != "2 hours" {
			t.Fatalf("result = %+v", result)
		}
	})

	t.Run("optional account login retries expired token once", func(t *testing.T) {
		loginCount := 0
		var mu sync.Mutex
		var authHeaders []string
		var loginBody map[string]any
		var loginAPIKey string
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("content-type", "application/json")
			if strings.HasSuffix(r.URL.Path, "/login") {
				var body map[string]any
				_ = json.NewDecoder(r.Body).Decode(&body)
				mu.Lock()
				loginCount++
				current := loginCount
				loginBody = body
				loginAPIKey = r.Header.Get("Api-Key")
				mu.Unlock()
				_, _ = w.Write([]byte(`{"token":"token-` + strconv.Itoa(current) + `"}`))
				return
			}
			mu.Lock()
			authHeaders = append(authHeaders, r.Header.Get("Authorization"))
			current := loginCount
			mu.Unlock()
			if current == 1 {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"message":"expired"}`))
				return
			}
			_, _ = w.Write([]byte(`{"data":[]}`))
		}))
		defer server.Close()
		adapter := NewOpenSubtitlesAdapter(OpenSubtitlesOptions{
			APIKey: "test-key", Username: "user", Password: "pass", BaseURL: server.URL + "/api/v1",
		})
		if _, err := adapter.Search(context.Background(), SearchOptions{Language: "en"}); err != nil {
			t.Fatalf("search: %v", err)
		}
		mu.Lock()
		defer mu.Unlock()
		if loginCount != 2 {
			t.Fatalf("loginCount = %d", loginCount)
		}
		if loginBody["username"] != "user" || loginBody["password"] != "pass" || loginAPIKey != "test-key" {
			t.Fatalf("login body=%v key=%q", loginBody, loginAPIKey)
		}
		if len(authHeaders) != 2 || authHeaders[0] != "Bearer token-1" || authHeaders[1] != "Bearer token-2" {
			t.Fatalf("auth headers = %v", authHeaders)
		}
	})

	t.Run("surfaces rate-limit retry and quota metadata", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("retry-after", "12")
			w.Header().Set("content-type", "application/json")
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"message":"quota exhausted","remaining":0,"reset_time":"1 hour"}`))
		}))
		defer server.Close()
		adapter := NewOpenSubtitlesAdapter(OpenSubtitlesOptions{APIKey: "test-key", BaseURL: server.URL + "/api/v1"})
		_, err := adapter.Search(context.Background(), SearchOptions{Language: "en"})
		apiErr, ok := err.(*apierr.Error)
		if !ok {
			t.Fatalf("err = %#v", err)
		}
		details, _ := apiErr.Details.(map[string]any)
		if details["retryAfterSeconds"] != 12 || details["remaining"] != 0 || details["resetTime"] != "1 hour" {
			t.Fatalf("details = %#v", details)
		}
	})
}

func TestScoreSubtitleResults(t *testing.T) {
	hiTrue := true
	results := []SubtitleSearchResult{
		{ID: "plain", ProviderID: "x", MovieName: "Example Show", Release: stringPtr("Example.Show.1080p.WEB"), Flags: []string{}, DownloadCount: intPtr(10)},
		{ID: "sdh", ProviderID: "x", MovieName: "Example Show", Release: stringPtr("Example.Show.1080p.WEB"), Flags: []string{"sdh"}, HearingImpaired: &hiTrue, DownloadCount: intPtr(10)},
		{ID: "ai", ProviderID: "x", MovieName: "Example Show", Release: stringPtr("Example.Show.1080p.WEB"), Flags: []string{}, AITranslated: boolPtr(true), DownloadCount: intPtr(10)},
	}
	ranked := ScoreSubtitleResults(results, ScoreOptions{MediaName: "Example.Show.1080p.WEB.mkv", HearingImpaired: "only"})
	if len(ranked) != 3 || ranked[0].ID != "sdh" || ranked[1].ID != "plain" || ranked[len(ranked)-1].ID != "ai" {
		t.Fatalf("ranked = %+v", ranked)
	}
	if ranked[0].Score == nil || *ranked[0].Score <= *ranked[2].Score {
		t.Fatalf("scores = %+v", ranked)
	}
	_ = floatPtr
}

func boolPtr(value bool) *bool { return &value }

func TestInventorySidecarsEmbeddedAndWanted(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	service := NewInventoryService(InventoryOptions{DB: raw})
	mediaDir := t.TempDir()
	episodePath := filepath.Join(mediaDir, "Example.Show.S01E01.mkv")
	secondPath := filepath.Join(mediaDir, "Example.Show.S01E02.mkv")
	if err := os.WriteFile(episodePath, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(secondPath, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, statement := range []string{
		`INSERT INTO library_items (id, kind, title, sort_title, subtitle_auto, added_at, updated_at) VALUES ('item1', 'series', 'Example Show', 'Example Show', 0, 0, 0)`,
		`INSERT INTO episodes (id, item_id, season_number, episode_number, title) VALUES ('ep1', 'item1', 1, 1, 'Pilot')`,
		`INSERT INTO episodes (id, item_id, season_number, episode_number, title) VALUES ('ep2', 'item1', 1, 2, 'Second')`,
	} {
		if _, err := raw.Exec(ctx, statement); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := raw.Exec(ctx, `INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, status, added_at, last_seen_at) VALUES ('mf1', ?, 5, 0, 'item1', 'ep1', 'ok', 0, 0)`, episodePath); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, status, added_at, last_seen_at) VALUES ('mf2', ?, 5, 0, 'item1', 'ep2', 'ok', 0, 0)`, secondPath); err != nil {
		t.Fatal(err)
	}
	english := filepath.Join(mediaDir, "Example.Show.S01E01.en.srt")
	forced := filepath.Join(mediaDir, "Example.Show.S01E01.eng.forced.ass")
	if err := os.WriteFile(english, []byte("1\n00:00:01,000 --> 00:00:02,000\nHello"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(forced, []byte("[Script Info]"), 0o644); err != nil {
		t.Fatal(err)
	}
	analysisJSON := `[{"index":4,"codec":"subrip","language":"eng","title":"English SDH","default":1,"hearingImpaired":1}]`
	if _, err := raw.Exec(ctx, `INSERT INTO media_analysis (id, path, size, mtime, analyzer_version, subtitles, analyzed_at) VALUES ('analysis1', ?, 5, 0, 'test', ?, 0)`, episodePath, analysisJSON); err != nil {
		t.Fatal(err)
	}
	if err := service.RefreshMediaFile(ctx, "mf1"); err != nil {
		t.Fatalf("refresh: %v", err)
	}
	tracks, err := service.ListTracks(ctx, "mf1")
	if err != nil {
		t.Fatal(err)
	}
	if len(tracks) != 3 {
		t.Fatalf("tracks = %+v", tracks)
	}
	foundEnglish, foundForced, foundEmbedded := false, false, false
	for _, track := range tracks {
		if track.Path != nil && *track.Path == english {
			foundEnglish = true
			if track.Language == nil || *track.Language != "en" || track.Kind != "external" || track.Forced {
				t.Fatalf("english track = %+v", track)
			}
		}
		if track.Path != nil && *track.Path == forced {
			foundForced = true
			if track.Language == nil || *track.Language != "en" || !track.Forced || track.Format != "ass" {
				t.Fatalf("forced track = %+v", track)
			}
		}
		if track.Kind == "embedded" {
			foundEmbedded = true
			if track.Language == nil || *track.Language != "en" || track.StreamIndex == nil || *track.StreamIndex != 4 ||
				!track.Default || !track.HearingImpaired {
				t.Fatalf("embedded track = %+v", track)
			}
		}
	}
	if !foundEnglish || !foundForced || !foundEmbedded {
		t.Fatalf("missing tracks: %+v", tracks)
	}
	target, err := service.GetTarget(ctx, "mf1")
	if err != nil || target == nil {
		t.Fatalf("target = %+v err=%v", target, err)
	}
	if target.MediaFileID != "mf1" || target.ItemID != "item1" || target.EpisodeID == nil || *target.EpisodeID != "ep1" ||
		target.SeasonNumber == nil || *target.SeasonNumber != 1 || target.EpisodeNumber == nil || *target.EpisodeNumber != 1 ||
		target.EpisodeTitle == nil || *target.EpisodeTitle != "Pilot" {
		t.Fatalf("target = %+v", target)
	}
	if missing, _ := service.GetTarget(ctx, "missing"); missing != nil {
		t.Fatalf("missing target = %+v", missing)
	}
	if err := os.Remove(english); err != nil {
		t.Fatal(err)
	}
	if err := service.RefreshMediaFile(ctx, "mf1"); err != nil {
		t.Fatal(err)
	}
	tracks, _ = service.ListTracks(ctx, "mf1")
	for _, track := range tracks {
		if track.Path != nil && *track.Path == english {
			t.Fatalf("stale track still present: %+v", track)
		}
	}

	// Wanted inventory and profile assignment.
	if err := os.WriteFile(filepath.Join(mediaDir, "Example.Show.S01E01.en.srt"), []byte("subtitle"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := service.RefreshMediaFile(ctx, "mf1"); err != nil {
		t.Fatal(err)
	}
	if err := service.RefreshMediaFile(ctx, "mf2"); err != nil {
		t.Fatal(err)
	}
	items, err := service.ListItem(ctx, "item1")
	if err != nil || len(items) != 2 {
		t.Fatalf("items = %+v err=%v", items, err)
	}
	if len(items[0].Missing) != 0 {
		t.Fatalf("first file missing = %+v", items[0].Missing)
	}
	if len(items[1].Missing) != 1 || items[1].Missing[0].Language != "en" ||
		items[1].Missing[0].Forced != "any" || items[1].Missing[0].HearingImpaired != "any" {
		t.Fatalf("second file missing = %+v", items[1].Missing)
	}
	autoOnly := true
	if wanted, err := service.ListWanted(ctx, ListWantedOptions{AutoOnly: autoOnly}); err != nil || len(wanted) != 0 {
		t.Fatalf("wanted before opt-in = %+v err=%v", wanted, err)
	}
	if _, err := raw.Exec(ctx, `UPDATE library_items SET subtitle_auto = 1 WHERE id = 'item1'`); err != nil {
		t.Fatal(err)
	}
	wanted, err := service.ListWanted(ctx, ListWantedOptions{AutoOnly: true})
	if err != nil || len(wanted) != 1 || wanted[0].Target.MediaFileID != "mf2" {
		t.Fatalf("wanted after opt-in = %+v err=%v", wanted, err)
	}
	if wantedFr, err := service.ListWanted(ctx, ListWantedOptions{Language: "fr"}); err != nil || len(wantedFr) != 0 {
		t.Fatalf("wanted fr = %+v err=%v", wantedFr, err)
	}
	mediaFileID := "mf2"
	itemID := "item1"
	episodeID := "ep2"
	lang := "en"
	detail := "No results"
	if err := service.RecordHistory(ctx, HistoryRecordInput{
		MediaFileID: &mediaFileID, ItemID: &itemID, EpisodeID: &episodeID,
		Action: "search", Status: "completed", Language: &lang, Detail: &detail,
	}); err != nil {
		t.Fatal(err)
	}
	var action, status, language string
	if err := raw.QueryRow(ctx, `SELECT action, status, language FROM subtitle_history WHERE media_file_id = 'mf2'`).Scan(&action, &status, &language); err != nil ||
		action != "search" || status != "completed" || language != "en" {
		t.Fatalf("history = %q %q %q err=%v", action, status, language, err)
	}
}

func TestMissingRequirements(t *testing.T) {
	profile := SubtitleProfile{
		ID: "profile", Name: "English full",
		Languages: []SubtitleLanguageRequirement{{Language: "en", Forced: "any", HearingImpaired: "any"}},
	}
	track := func(overrides func(*SubtitleTrack)) []SubtitleTrack {
		value := SubtitleTrack{
			ID: "track", MediaFileID: "mf", Kind: "external", Path: nil, StreamIndex: nil,
			Language: stringPtr("en"), Format: "srt", Title: nil, Forced: false, Default: false,
			HearingImpaired: false, Origin: "import", ProviderID: nil, ProviderSubtitleID: nil,
			ProviderFileID: nil, ReleaseName: nil, Score: nil, Present: true,
		}
		if overrides != nil {
			overrides(&value)
		}
		return []SubtitleTrack{value}
	}
	if len(MissingRequirements(profile, track(func(track *SubtitleTrack) { track.Forced = true }))) != 1 {
		t.Fatal("forced-only track should not satisfy full requirement")
	}
	if len(MissingRequirements(profile, track(func(track *SubtitleTrack) { track.Language = nil }))) != 1 {
		t.Fatal("unknown-language track should not satisfy")
	}
	if len(MissingRequirements(profile, track(nil))) != 0 {
		t.Fatal("full track should satisfy")
	}
	sdhOnly := profile
	sdhOnly.Languages = []SubtitleLanguageRequirement{{Language: "en", Forced: "any", HearingImpaired: "only"}}
	if len(MissingRequirements(sdhOnly, track(nil))) != 1 {
		t.Fatal("non-SDH track should not satisfy sdh-only")
	}
	if len(MissingRequirements(sdhOnly, track(func(track *SubtitleTrack) { track.HearingImpaired = true }))) != 0 {
		t.Fatal("SDH track should satisfy sdh-only")
	}
}
