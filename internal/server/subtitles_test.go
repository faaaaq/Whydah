package server_test

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/faaaaq/whydah/internal/artwork"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/config"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/modules"
	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/security/secretbox"
	"github.com/faaaaq/whydah/internal/server"
	"github.com/faaaaq/whydah/internal/settings"
	"github.com/faaaaq/whydah/internal/subsonic"
	"github.com/faaaaq/whydah/internal/subtitles"
	"github.com/faaaaq/whydah/internal/testutil"
)

type fakeSubtitleAdapter struct {
	searchFn   func(ctx context.Context, opts subtitles.SearchOptions) ([]subtitles.SubtitleSearchResult, error)
	downloadFn func(ctx context.Context, id, providerID string) (subtitles.SubtitleDownload, error)
	testFn     func(ctx context.Context) error
}

func (f *fakeSubtitleAdapter) ID() string   { return "opensubtitles" }
func (f *fakeSubtitleAdapter) Name() string { return "OpenSubtitles" }
func (f *fakeSubtitleAdapter) Search(ctx context.Context, opts subtitles.SearchOptions) ([]subtitles.SubtitleSearchResult, error) {
	if f.searchFn != nil {
		return f.searchFn(ctx, opts)
	}
	return []subtitles.SubtitleSearchResult{}, nil
}
func (f *fakeSubtitleAdapter) Download(ctx context.Context, id, providerID string) (subtitles.SubtitleDownload, error) {
	if f.downloadFn != nil {
		return f.downloadFn(ctx, id, providerID)
	}
	return subtitles.SubtitleDownload{}, nil
}
func (f *fakeSubtitleAdapter) Test(ctx context.Context) error {
	if f.testFn != nil {
		return f.testFn(ctx)
	}
	return nil
}

type subtitleHarness struct {
	*testHarness
	srv         *server.Server
	subtitleSvc *subtitles.Service
}

func newSubtitleHarness(t *testing.T, adapter subtitles.SubtitleProviderAdapter) *subtitleHarness {
	t.Helper()
	raw := testutil.MigratedSQLite(t)
	if err := catalog.SeedDefaults(context.Background(), raw, []string{"movie", "series", "anime"}); err != nil {
		t.Fatalf("seed defaults: %v", err)
	}
	configDir := t.TempDir()
	cfg := config.Config{DB: config.DB{Driver: config.DBDriverSQLite}, ConfigDir: configDir}
	secrets, err := secretbox.FromEnvOrFile(configDir, "")
	if err != nil {
		t.Fatalf("secretbox: %v", err)
	}
	store := settings.NewStore(raw)
	initial, err := store.Load(context.Background(), true)
	if err != nil {
		t.Fatalf("settings load: %v", err)
	}
	authSvc := auth.NewService(raw, auth.Options{
		SessionIdleMinutes: initial.Auth.SessionIdleMinutes, SessionAbsoluteDays: initial.Auth.SessionAbsoluteDays,
	})
	registry := modules.Resolve(modules.ResolutionInput{
		Available: modules.Availability(nil),
		Overrides: map[string]bool{"subtitles": true, "music": true, "music-server": true},
	})
	subsonicSvc := subsonic.NewService(raw, secrets)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	metadataRegistry := providers.NewRegistry[metadata.Provider]("metadata", "1", logger)
	metadataSvc := metadata.NewService(metadata.Options{DB: raw, Registry: metadataRegistry, Logger: logger})
	if err := metadataSvc.ConfigureProviders(context.Background(), secrets); err != nil {
		t.Fatalf("configure metadata providers: %v", err)
	}
	subtitleSvc := subtitles.NewService(subtitles.ServiceOptions{Logger: logger})
	if adapter != nil {
		subtitleSvc.RegisterAdapter(adapter)
	}
	srv := server.New(server.Options{
		Config: cfg, DB: raw, Auth: authSvc, Settings: store, Modules: registry, Logger: logger,
		Subsonic: subsonicSvc, Secrets: secrets,
		Artwork: artwork.NewService(raw, configDir, logger), Metadata: metadataSvc,
		Subtitles: subtitleSvc,
	})
	h := &testHarness{
		t: t, handler: srv.Handler(), auth: authSvc, raw: raw, secrets: secrets,
		subsonicSvc: subsonicSvc, metadataSvc: metadataSvc, configDir: configDir,
	}
	return &subtitleHarness{testHarness: h, srv: srv, subtitleSvc: subtitleSvc}
}

func defaultSearchAdapter(t *testing.T) *fakeSubtitleAdapter {
	t.Helper()
	return &fakeSubtitleAdapter{
		searchFn: func(ctx context.Context, opts subtitles.SearchOptions) ([]subtitles.SubtitleSearchResult, error) {
			firstID, secondID := 1, 2
			return []subtitles.SubtitleSearchResult{
				{ID: "first", ProviderID: "opensubtitles", FileID: &firstID, Language: "en", Format: "srt", Flags: []string{}, Release: strPtrTest("First"), MovieName: "Example Show"},
				{ID: "second", ProviderID: "opensubtitles", FileID: &secondID, Language: "en", Format: "srt", Flags: []string{}, Release: strPtrTest("Second"), MovieName: "Example Show"},
			}, nil
		},
	}
}

func strPtrTest(value string) *string { return &value }

func setupSubtitleFixture(t *testing.T, h *subtitleHarness) (string, string) {
	t.Helper()
	mediaDir := t.TempDir()
	mediaPath := filepath.Join(mediaDir, "Example.Show.S01E01.mkv")
	if err := os.WriteFile(mediaPath, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := rawExec(h.testHarness, `INSERT INTO library_items (id, kind, title, sort_title, tmdb_id, imdb_id, added_at, updated_at) VALUES ('item1', 'series', 'Example Show', 'Example Show', 100, 'tt100', 0, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := rawExec(h.testHarness, `INSERT INTO episodes (id, item_id, season_number, episode_number, title) VALUES ('ep1', 'item1', 1, 1, 'Pilot')`); err != nil {
		t.Fatal(err)
	}
	if _, err := rawExec(h.testHarness, `INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, status, added_at, last_seen_at) VALUES ('mf1', ?, 5, 0, 'item1', 'ep1', 'ok', 0, 0)`, mediaPath); err != nil {
		t.Fatal(err)
	}
	return mediaDir, mediaPath
}

func TestSubtitleRoutesSearchAndDownloadJob(t *testing.T) {
	h := newSubtitleHarness(t, defaultSearchAdapter(t))
	s := h.setupAdmin()
	setupSubtitleFixture(t, h)
	wanted := h.call("GET", "/api/v1/subtitles/wanted", nil, s, nil)
	if wanted.status != 200 {
		t.Fatalf("wanted = %d %s", wanted.status, wanted.rawBody)
	}
	items, _ := wanted.body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("wanted items = %s", wanted.rawBody)
	}
	target, _ := items[0].(map[string]any)["target"].(map[string]any)
	if target["mediaFileId"] != "mf1" || target["episodeId"] != "ep1" || target["seasonNumber"] != float64(1) || target["episodeNumber"] != float64(1) {
		t.Fatalf("wanted target = %s", wanted.rawBody)
	}
	searched := h.call("POST", "/api/v1/subtitles/search", map[string]any{"mediaFileId": "mf1"}, s, nil)
	if searched.status != 200 {
		t.Fatalf("search = %d %s", searched.status, searched.rawBody)
	}
	results, _ := searched.body["results"].([]any)
	if len(results) != 2 {
		t.Fatalf("results = %s", searched.rawBody)
	}
	first, _ := results[0].(map[string]any)
	second, _ := results[1].(map[string]any)
	if first["fileId"] != float64(1) || second["fileId"] != float64(2) {
		t.Fatalf("file ids = %s", searched.rawBody)
	}
	if first["searchId"] == second["searchId"] || first["searchId"] == nil {
		t.Fatalf("search ids = %s", searched.rawBody)
	}
	queued := h.call("POST", "/api/v1/subtitles/download", map[string]any{
		"mediaFileId": "mf1", "searchId": second["searchId"],
	}, s, nil)
	if queued.status != 200 || queued.body["queued"] != true {
		t.Fatalf("download = %d %s", queued.status, queued.rawBody)
	}
	var payload string
	if err := h.raw.QueryRow(context.Background(), `SELECT payload FROM jobs WHERE type = 'subtitle.download'`).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(payload), &parsed); err != nil {
		t.Fatal(err)
	}
	payloadResult, _ := parsed["result"].(map[string]any)
	payloadTarget, _ := parsed["target"].(map[string]any)
	if payloadResult["id"] != "second" || payloadResult["fileId"] != float64(2) ||
		payloadTarget["mediaFileId"] != "mf1" || payloadTarget["episodeId"] != "ep1" {
		t.Fatalf("payload = %s", payload)
	}
	history := h.call("GET", "/api/v1/subtitles/history", nil, s, nil)
	if history.status != 200 || !strings.Contains(string(history.rawBody), `"action":"search"`) || !strings.Contains(string(history.rawBody), `"status":"completed"`) {
		t.Fatalf("history = %d %s", history.status, history.rawBody)
	}
}

func TestSubtitleRoutesUploadDeleteAndHistory(t *testing.T) {
	h := newSubtitleHarness(t, defaultSearchAdapter(t))
	s := h.setupAdmin()
	mediaDir, _ := setupSubtitleFixture(t, h)
	uploaded := h.call("PUT", "/api/v1/subtitles/upload?mediaFileId=mf1&language=fr&format=srt&forced=true",
		"1\n00:00:01,000 --> 00:00:02,000\nBonjour", s, map[string]string{"Content-Type": "application/octet-stream"})
	if uploaded.status != 200 || uploaded.body["ok"] != true {
		t.Fatalf("upload = %d %s", uploaded.status, uploaded.rawBody)
	}
	sidecar := filepath.Join(mediaDir, "Example.Show.S01E01.fr.forced.srt")
	data, err := os.ReadFile(sidecar)
	if err != nil || !strings.Contains(string(data), "Bonjour") {
		t.Fatalf("sidecar = %q err=%v", data, err)
	}
	inventory := h.call("GET", "/api/v1/library/item1/subtitles", nil, s, nil)
	if inventory.status != 200 {
		t.Fatalf("inventory = %d %s", inventory.status, inventory.rawBody)
	}
	files, _ := inventory.body["files"].([]any)
	if len(files) != 1 {
		t.Fatalf("inventory files = %s", inventory.rawBody)
	}
	fileObj, _ := files[0].(map[string]any)
	tracks, _ := fileObj["tracks"].([]any)
	var trackID string
	for _, entry := range tracks {
		track, _ := entry.(map[string]any)
		if track["language"] == "fr" {
			if track["kind"] != "external" || track["forced"] != true {
				t.Fatalf("track = %v", track)
			}
			trackID, _ = track["id"].(string)
		}
	}
	if trackID == "" {
		t.Fatalf("fr track missing: %s", inventory.rawBody)
	}
	deleted := h.call("DELETE", "/api/v1/subtitles/tracks/"+trackID, nil, s, nil)
	if deleted.status != 200 || deleted.body["ok"] != true {
		t.Fatalf("delete = %d %s", deleted.status, deleted.rawBody)
	}
	if _, err := os.Stat(sidecar); !os.IsNotExist(err) {
		t.Fatalf("sidecar still exists err=%v", err)
	}
	history := h.call("GET", "/api/v1/subtitles/history", nil, s, nil)
	if history.status != 200 || !strings.Contains(string(history.rawBody), `"action":"upload"`) || !strings.Contains(string(history.rawBody), `"action":"delete"`) {
		t.Fatalf("history = %d %s", history.status, history.rawBody)
	}
}

func TestSubtitleRoutesReadOnlyRedactionAndProfiles(t *testing.T) {
	h := newSubtitleHarness(t, defaultSearchAdapter(t))
	s := h.setupAdmin()
	_, mediaPath := setupSubtitleFixture(t, h)
	adminView := h.call("GET", "/api/v1/library/item1/subtitles", nil, s, nil)
	if adminView.status != 200 {
		t.Fatalf("admin view = %d %s", adminView.status, adminView.rawBody)
	}
	files, _ := adminView.body["files"].([]any)
	if files[0].(map[string]any)["target"].(map[string]any)["mediaPath"] != mediaPath {
		t.Fatalf("admin mediaPath = %s", adminView.rawBody)
	}
	if _, err := h.auth.CreateUser(context.Background(), auth.CreateUserInput{
		Username: "viewer", Password: "viewerpass", Role: auth.RoleUser, AccessScope: auth.ScopeFull,
	}); err != nil {
		t.Fatal(err)
	}
	viewer := loginAs(t, h.testHarness, "viewer", "viewerpass")
	viewerView := h.call("GET", "/api/v1/library/item1/subtitles", nil, viewer, nil)
	if viewerView.status != 200 {
		t.Fatalf("viewer view = %d %s", viewerView.status, viewerView.rawBody)
	}
	vfiles, _ := viewerView.body["files"].([]any)
	if vfiles[0].(map[string]any)["target"].(map[string]any)["mediaPath"] != nil {
		t.Fatalf("viewer mediaPath not redacted: %s", viewerView.rawBody)
	}
	denied := h.call("POST", "/api/v1/subtitles/search", map[string]any{"mediaFileId": "mf1"}, viewer, nil)
	if denied.status != 403 {
		t.Fatalf("viewer search = %d %s", denied.status, denied.rawBody)
	}

	created := h.call("POST", "/api/v1/subtitles/profiles", map[string]any{
		"name": "English SDH",
		"languages": []any{map[string]any{
			"language": "en", "forced": "any", "hearingImpaired": "only",
		}},
		"isDefault": true,
	}, s, nil)
	if created.status != 200 {
		t.Fatalf("create profile = %d %s", created.status, created.rawBody)
	}
	profile, _ := created.body["profile"].(map[string]any)
	profileID, _ := profile["id"].(string)
	if profileID == "" {
		t.Fatalf("profile = %s", created.rawBody)
	}
	defaultView := h.call("GET", "/api/v1/library/item1/subtitles", nil, s, nil)
	dfiles, _ := defaultView.body["files"].([]any)
	if dfiles[0].(map[string]any)["profile"].(map[string]any)["name"] != "English SDH" {
		t.Fatalf("default profile = %s", defaultView.rawBody)
	}
	assigned := h.call("PATCH", "/api/v1/library/item1/subtitles", map[string]any{
		"profileId": profileID, "autoDownload": true,
	}, s, nil)
	if assigned.status != 200 || assigned.body["subtitleProfileId"] != profileID || assigned.body["subtitleAuto"] != true {
		t.Fatalf("assign = %d %s", assigned.status, assigned.rawBody)
	}
	after := h.call("GET", "/api/v1/library/item1/subtitles", nil, s, nil)
	afiles, _ := after.body["files"].([]any)
	langs := afiles[0].(map[string]any)["profile"].(map[string]any)["languages"].([]any)
	if langs[0].(map[string]any)["hearingImpaired"] != "only" || afiles[0].(map[string]any)["autoDownload"] != true {
		t.Fatalf("after assign = %s", after.rawBody)
	}
}

func TestSubtitleProviderConfiguration(t *testing.T) {
	h := newSubtitleHarness(t, defaultSearchAdapter(t))
	s := h.setupAdmin()
	listed := h.call("GET", "/api/v1/subtitles/providers", nil, s, nil)
	if listed.status != 200 {
		t.Fatalf("providers = %d %s", listed.status, listed.rawBody)
	}
	providersList, _ := listed.body["providers"].([]any)
	if len(providersList) != 1 {
		t.Fatalf("providers = %s", listed.rawBody)
	}
	provider := providersList[0].(map[string]any)
	if provider["id"] != "opensubtitles" || provider["kind"] != "opensubtitles" || provider["name"] != "OpenSubtitles" ||
		provider["enabled"] != true || provider["hasApiKey"] != false || provider["hasAccount"] != false || provider["quota"] != nil {
		t.Fatalf("provider = %s", listed.rawBody)
	}
	saved := h.call("PATCH", "/api/v1/subtitles/providers/opensubtitles", map[string]any{"apiKey": "  first-secret  ", "enabled": true}, s, nil)
	if saved.status != 200 || strings.Contains(string(saved.rawBody), "first-secret") {
		t.Fatalf("save = %d %s", saved.status, saved.rawBody)
	}
	savedProvider := saved.body["provider"].(map[string]any)
	if savedProvider["enabled"] != true || savedProvider["hasApiKey"] != true {
		t.Fatalf("saved provider = %s", saved.rawBody)
	}
	var firstEnc string
	if err := h.raw.QueryRow(context.Background(), `SELECT api_key_enc FROM subtitle_providers WHERE id = 'opensubtitles'`).Scan(&firstEnc); err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(firstEnc, "v1:") || strings.Contains(firstEnc, "first-secret") {
		t.Fatalf("api_key_enc = %q", firstEnc)
	}
	plain, err := h.secrets.Decrypt(firstEnc)
	if err != nil || string(plain) != "first-secret" {
		t.Fatalf("decrypt = %q err=%v", plain, err)
	}
	if providersAfter := h.subtitleSvc.ListProviders(); len(providersAfter) != 1 {
		t.Fatalf("service providers = %+v", providersAfter)
	}
	blank := h.call("PATCH", "/api/v1/subtitles/providers/opensubtitles", map[string]any{"apiKey": "   "}, s, nil)
	if blank.status != 200 {
		t.Fatalf("blank = %d %s", blank.status, blank.rawBody)
	}
	var blankEnc string
	_ = h.raw.QueryRow(context.Background(), `SELECT api_key_enc FROM subtitle_providers WHERE id = 'opensubtitles'`).Scan(&blankEnc)
	if blankEnc != firstEnc {
		t.Fatalf("blank changed key: %q != %q", blankEnc, firstEnc)
	}
	replaced := h.call("PATCH", "/api/v1/subtitles/providers/opensubtitles", map[string]any{"apiKey": "second-secret"}, s, nil)
	if replaced.status != 200 || strings.Contains(string(replaced.rawBody), "second-secret") {
		t.Fatalf("replace = %d %s", replaced.status, replaced.rawBody)
	}
	var secondEnc string
	_ = h.raw.QueryRow(context.Background(), `SELECT api_key_enc FROM subtitle_providers WHERE id = 'opensubtitles'`).Scan(&secondEnc)
	if secondEnc == firstEnc {
		t.Fatal("second key did not change")
	}
	plain, _ = h.secrets.Decrypt(secondEnc)
	if string(plain) != "second-secret" {
		t.Fatalf("second decrypt = %q", plain)
	}
	disabled := h.call("PATCH", "/api/v1/subtitles/providers/opensubtitles", map[string]any{"enabled": false}, s, nil)
	if disabled.status != 200 || disabled.body["provider"].(map[string]any)["enabled"] != false || disabled.body["provider"].(map[string]any)["hasApiKey"] != true {
		t.Fatalf("disabled = %d %s", disabled.status, disabled.rawBody)
	}
	if len(h.subtitleSvc.ListProviders()) != 0 {
		t.Fatalf("providers after disable = %+v", h.subtitleSvc.ListProviders())
	}
	enabled := h.call("PATCH", "/api/v1/subtitles/providers/opensubtitles", map[string]any{"enabled": true}, s, nil)
	if enabled.status != 200 || len(h.subtitleSvc.ListProviders()) != 1 {
		t.Fatalf("enabled = %d %s providers=%+v", enabled.status, enabled.rawBody, h.subtitleSvc.ListProviders())
	}
	cleared := h.call("PATCH", "/api/v1/subtitles/providers/opensubtitles", map[string]any{"clearApiKey": true}, s, nil)
	if cleared.status != 200 || cleared.body["provider"].(map[string]any)["hasApiKey"] != false || strings.Contains(string(cleared.rawBody), secondEnc) {
		t.Fatalf("cleared = %d %s", cleared.status, cleared.rawBody)
	}
	var clearedEnc *string
	if err := h.raw.QueryRow(context.Background(), `SELECT api_key_enc FROM subtitle_providers WHERE id = 'opensubtitles'`).Scan(&clearedEnc); err != nil {
		t.Fatal(err)
	}
	if clearedEnc != nil {
		t.Fatalf("cleared api_key_enc = %q", *clearedEnc)
	}
	if len(h.subtitleSvc.ListProviders()) != 0 {
		t.Fatalf("providers after clear = %+v", h.subtitleSvc.ListProviders())
	}
	account := h.call("PATCH", "/api/v1/subtitles/providers/opensubtitles", map[string]any{"username": "subtitle-user", "password": "subtitle-pass"}, s, nil)
	if account.status != 200 || account.body["provider"].(map[string]any)["hasAccount"] != true || strings.Contains(string(account.rawBody), "subtitle-pass") {
		t.Fatalf("account = %d %s", account.status, account.rawBody)
	}
	var settingsEnc string
	if err := h.raw.QueryRow(context.Background(), `SELECT settings_enc FROM subtitle_providers WHERE id = 'opensubtitles'`).Scan(&settingsEnc); err != nil {
		t.Fatal(err)
	}
	var decrypted map[string]any
	if !strings.HasPrefix(settingsEnc, "v1:") || h.secrets.DecryptJSON(settingsEnc, &decrypted) != nil || decrypted["username"] != "subtitle-user" || decrypted["password"] != "subtitle-pass" {
		t.Fatalf("settings_enc = %q decrypted=%v", settingsEnc, decrypted)
	}
	clearedAccount := h.call("PATCH", "/api/v1/subtitles/providers/opensubtitles", map[string]any{"clearAccount": true}, s, nil)
	if clearedAccount.status != 200 || clearedAccount.body["provider"].(map[string]any)["hasAccount"] != false {
		t.Fatalf("clear account = %d %s", clearedAccount.status, clearedAccount.rawBody)
	}
	var clearedSettings *string
	if err := h.raw.QueryRow(context.Background(), `SELECT settings_enc FROM subtitle_providers WHERE id = 'opensubtitles'`).Scan(&clearedSettings); err != nil {
		t.Fatal(err)
	}
	if clearedSettings != nil {
		t.Fatalf("cleared settings_enc = %q", *clearedSettings)
	}
	if res := h.call("PATCH", "/api/v1/subtitles/providers/unknown", map[string]any{"apiKey": "secret"}, s, nil); res.status != 404 {
		t.Fatalf("unknown provider = %d %s", res.status, res.rawBody)
	}
	if res := h.call("PATCH", "/api/v1/subtitles/providers/opensubtitles", map[string]any{"apiKey": "secret", "clearApiKey": true}, s, nil); res.status != 400 {
		t.Fatalf("conflicting clear = %d %s", res.status, res.rawBody)
	}
}

func TestSubtitleModuleDisabled(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	res := h.call("GET", "/api/v1/subtitles/providers", nil, s, nil)
	if res.status != 404 || errCode(res.body) != "not_found" {
		t.Fatalf("disabled module = %d %s", res.status, res.rawBody)
	}
}

func TestSubtitleWantedJobAutomation(t *testing.T) {
	downloadServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("subtitle"))
	}))
	defer downloadServer.Close()
	adapter := &fakeSubtitleAdapter{
		searchFn: func(ctx context.Context, opts subtitles.SearchOptions) ([]subtitles.SubtitleSearchResult, error) {
			fileID := 1
			if opts.EpisodeNumber != nil {
				fileID = *opts.EpisodeNumber
			}
			score := 80.0
			lang := opts.Language
			return []subtitles.SubtitleSearchResult{{
				ID: "subtitle-" + episodeNumberString(opts), ProviderID: "opensubtitles", FileID: &fileID,
				Language: lang, Format: "srt", Flags: []string{}, Release: strPtrTest("Example.Show.1080p.WEB"),
				MovieName: "Example Show", Score: &score,
			}}, nil
		},
		downloadFn: func(ctx context.Context, id, providerID string) (subtitles.SubtitleDownload, error) {
			remaining := 10
			fileName := "chosen.srt"
			return subtitles.SubtitleDownload{
				Language: "en", Format: "srt", Flags: []string{}, FileName: &fileName,
				DownloadURL: downloadServer.URL + "/" + id + ".srt", ProviderID: "opensubtitles", Remaining: &remaining,
			}, nil
		},
	}
	h := newSubtitleHarness(t, adapter)
	s := h.setupAdmin()
	mediaDir := t.TempDir()
	if _, err := rawExec(h.testHarness, `INSERT INTO library_items (id, kind, title, sort_title, tmdb_id, subtitle_auto, added_at, updated_at) VALUES ('item1', 'series', 'Example Show', 'Example Show', 100, 1, 0, 0)`); err != nil {
		t.Fatal(err)
	}
	for episode := 1; episode <= 2; episode++ {
		episodeID := "ep" + string(rune('0'+episode))
		mediaID := "mf" + string(rune('0'+episode))
		path := filepath.Join(mediaDir, "Example.S01E0"+string(rune('0'+episode))+".mkv")
		if err := os.WriteFile(path, []byte("video"), 0o644); err != nil {
			t.Fatal(err)
		}
		if _, err := rawExec(h.testHarness, `INSERT INTO episodes (id, item_id, season_number, episode_number) VALUES (?, 'item1', 1, ?)`, episodeID, episode); err != nil {
			t.Fatal(err)
		}
		if _, err := rawExec(h.testHarness, `INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, status, added_at, last_seen_at) VALUES (?, ?, 5, 0, 'item1', ?, 'ok', 0, 0)`, mediaID, path, episodeID); err != nil {
			t.Fatal(err)
		}
	}
	patched := h.call("PATCH", "/api/v1/settings", map[string]any{
		"subtitles": map[string]any{"autoDownload": true, "batchLimit": 1, "dailyDownloadLimit": 2},
	}, s, nil)
	if patched.status != 200 {
		t.Fatalf("settings = %d %s", patched.status, patched.rawBody)
	}
	queued := h.call("POST", "/api/v1/subtitles/wanted", map[string]any{}, s, nil)
	if queued.status != 200 || queued.body["queued"] != true {
		t.Fatalf("wanted job = %d %s", queued.status, queued.rawBody)
	}
	h.srv.Jobs().Start()
	defer h.srv.Jobs().Stop(5_000)
	deadline := time.Now().Add(5 * time.Second)
	for {
		var status string
		if err := h.raw.QueryRow(context.Background(), `SELECT status FROM jobs WHERE type = 'subtitle.wanted' ORDER BY rowid DESC LIMIT 1`).Scan(&status); err == nil && status == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("subtitle.wanted job did not complete")
		}
		time.Sleep(25 * time.Millisecond)
	}
	wanted := h.call("GET", "/api/v1/subtitles/wanted", nil, s, nil)
	wantedItems, _ := wanted.body["items"].([]any)
	if len(wantedItems) != 1 {
		t.Fatalf("wanted after job = %d %s", wanted.status, wanted.rawBody)
	}
	history := h.call("GET", "/api/v1/subtitles/history", nil, s, nil)
	if !strings.Contains(string(history.rawBody), `"action":"download"`) {
		t.Fatalf("history after job = %s", history.rawBody)
	}
}

func TestSubtitleDownloadJobExecution(t *testing.T) {
	downloadServer := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte("1\n00:00:01,000 --> 00:00:02,000\nHello"))
	}))
	defer downloadServer.Close()
	base := defaultSearchAdapter(t)
	adapter := &fakeSubtitleAdapter{
		searchFn: base.searchFn,
		downloadFn: func(ctx context.Context, id, providerID string) (subtitles.SubtitleDownload, error) {
			remaining := 10
			requests := 4
			fileName := "chosen.srt"
			return subtitles.SubtitleDownload{
				Language: "en", Format: "srt", Flags: []string{}, FileName: &fileName,
				DownloadURL: downloadServer.URL + "/chosen.srt", ProviderID: "opensubtitles",
				Remaining: &remaining, Requests: &requests,
			}, nil
		},
	}
	h := newSubtitleHarness(t, adapter)
	s := h.setupAdmin()
	mediaDir, _ := setupSubtitleFixture(t, h)
	searched := h.call("POST", "/api/v1/subtitles/search", map[string]any{"mediaFileId": "mf1"}, s, nil)
	if searched.status != 200 {
		t.Fatalf("search = %d %s", searched.status, searched.rawBody)
	}
	results, _ := searched.body["results"].([]any)
	first, _ := results[0].(map[string]any)
	queued := h.call("POST", "/api/v1/subtitles/download", map[string]any{
		"mediaFileId": "mf1", "searchId": first["searchId"],
	}, s, nil)
	if queued.status != 200 || queued.body["queued"] != true {
		t.Fatalf(" download = %d %s", queued.status, queued.rawBody)
	}
	h.srv.Jobs().Start()
	defer h.srv.Jobs().Stop(5_000)
	deadline := time.Now().Add(5 * time.Second)
	for {
		var status string
		if err := h.raw.QueryRow(context.Background(), `SELECT status FROM jobs WHERE type = 'subtitle.download' ORDER BY rowid DESC LIMIT 1`).Scan(&status); err == nil && status == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("subtitle.download job did not complete")
		}
		time.Sleep(25 * time.Millisecond)
	}
	sidecar := filepath.Join(mediaDir, "Example.Show.S01E01.en.srt")
	data, err := os.ReadFile(sidecar)
	if err != nil || !strings.Contains(string(data), "Hello") {
		t.Fatalf("sidecar = %q err=%v", data, err)
	}
	var origin, providerID, providerFileID, releaseName string
	if err := h.raw.QueryRow(context.Background(), `SELECT origin, provider_id, provider_file_id, release_name FROM subtitle_tracks WHERE path = ?`, sidecar).
		Scan(&origin, &providerID, &providerFileID, &releaseName); err != nil {
		t.Fatal(err)
	}
	if origin != "provider" || providerID != "opensubtitles" || providerFileID != "1" || releaseName != "First" {
		t.Fatalf("track = %q %q %q %q", origin, providerID, providerFileID, releaseName)
	}
	var quotaJSON string
	if err := h.raw.QueryRow(context.Background(), `SELECT quota_json FROM subtitle_providers WHERE id = 'opensubtitles'`).Scan(&quotaJSON); err != nil {
		t.Fatal(err)
	}
	var quota map[string]any
	if err := json.Unmarshal([]byte(quotaJSON), &quota); err != nil || quota["remaining"] != float64(10) || quota["requests"] != float64(4) {
		t.Fatalf("quota = %s err=%v", quotaJSON, err)
	}
}

func TestSubtitleInventoryJobExecution(t *testing.T) {
	h := newSubtitleHarness(t, defaultSearchAdapter(t))
	s := h.setupAdmin()
	mediaDir, _ := setupSubtitleFixture(t, h)
	if err := os.WriteFile(filepath.Join(mediaDir, "Example.Show.S01E01.en.srt"), []byte("subtitle"), 0o644); err != nil {
		t.Fatal(err)
	}
	queued := h.call("POST", "/api/v1/subtitles/inventory", map[string]any{"mediaFileId": "mf1"}, s, nil)
	if queued.status != 200 || queued.body["queued"] != true {
		t.Fatalf("inventory job = %d %s", queued.status, queued.rawBody)
	}
	h.srv.Jobs().Start()
	defer h.srv.Jobs().Stop(5_000)
	deadline := time.Now().Add(5 * time.Second)
	for {
		var status string
		if err := h.raw.QueryRow(context.Background(), `SELECT status FROM jobs WHERE type = 'subtitle.inventory' ORDER BY rowid DESC LIMIT 1`).Scan(&status); err == nil && status == "completed" {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("subtitle.inventory job did not complete")
		}
		time.Sleep(25 * time.Millisecond)
	}
	inventory := h.call("GET", "/api/v1/library/item1/subtitles", nil, s, nil)
	if inventory.status != 200 || !strings.Contains(string(inventory.rawBody), `"language":"en"`) {
		t.Fatalf("inventory = %d %s", inventory.status, inventory.rawBody)
	}
}

func episodeNumberString(opts subtitles.SearchOptions) string {
	if opts.EpisodeNumber == nil {
		return "0"
	}
	return strconv.Itoa(*opts.EpisodeNumber)
}
