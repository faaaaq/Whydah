package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestImportPreviewFileDirectoryAndManual(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	root := t.TempDir()
	if _, err := rawExec(h, `INSERT INTO root_folders (id, path, category, naming_preset) VALUES ('root-movies', ?, 'movies', 'plex')`, root); err != nil {
		t.Fatal(err)
	}
	if _, err := rawExec(h, `INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, root_folder_id, tmdb_id, added_at, updated_at)
		VALUES ('movie-1', 'movie', 'Movie', 'movie', 2024, 'released', 1, 'root-movies', 12345, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := rawExec(h, `INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, root_folder_id, tvdb_id, added_at, updated_at)
		VALUES ('show-1', 'series', 'Show', 'show', 2020, 'continuing', 1, 'root-movies', 98765, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := rawExec(h, `INSERT INTO episodes (id, item_id, season_number, episode_number, title, monitored, has_file) VALUES ('ep-1', 'show-1', 2, 7, 'Chapter One', 1, 0)`); err != nil {
		t.Fatal(err)
	}

	namingPreview := h.call("GET", "/api/v1/import/naming/preview", nil, s, nil)
	if namingPreview.status != 200 {
		t.Fatalf("naming preview = %d %s", namingPreview.status, namingPreview.rawBody)
	}
	moviePreview, _ := namingPreview.body["movie"].(map[string]any)
	episodePreview, _ := namingPreview.body["episode"].(map[string]any)
	if moviePreview == nil || !strings.Contains(moviePreview["relativePath"].(string), "Movie") ||
		episodePreview == nil || !strings.Contains(episodePreview["relativePath"].(string), "Season 01") {
		t.Fatalf("naming preview = %d %s", namingPreview.status, namingPreview.rawBody)
	}
	badPreview := h.call("POST", "/api/v1/import/preview", map[string]any{"itemId": "movie-1"}, s, nil)
	if badPreview.status != 400 || errCode(badPreview.body) != "validation_error" {
		t.Fatalf("bad preview = %d %s", badPreview.status, badPreview.rawBody)
	}
	preview := h.call("POST", "/api/v1/import/preview", map[string]any{
		"itemId": "movie-1", "sourcePath": "Movie.2024.1080p.WEB-DL.x264-GRP.mkv",
	}, s, nil)
	if preview.status != 200 || !strings.HasPrefix(preview.body["relativePath"].(string), "Movie (2024) [tmdbid-12345]/") ||
		!strings.Contains(preview.body["fileName"].(string), "1080p SDR") {
		t.Fatalf("preview = %d %s", preview.status, preview.rawBody)
	}
	episodePlan := h.call("POST", "/api/v1/import/preview", map[string]any{
		"itemId": "show-1", "episodeIds": []any{"ep-1"}, "sourcePath": "Show.S02E07.1080p.WEB-DL.x264-GRP.mkv",
	}, s, nil)
	if episodePlan.status != 200 || !strings.Contains(episodePlan.body["relativePath"].(string), "Season 02") ||
		!strings.Contains(episodePlan.body["fileName"].(string), "Chapter One") {
		t.Fatalf("episode preview = %d %s", episodePlan.status, episodePlan.rawBody)
	}

	sourceDir := t.TempDir()
	source := filepath.Join(sourceDir, "Movie.2024.1080p.WEB-DL.x264-GRP.mkv")
	if err := os.WriteFile(source, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	imported := h.call("POST", "/api/v1/import/file", map[string]any{
		"sourcePath": source, "itemId": "movie-1", "mode": "copy",
	}, s, nil)
	if imported.status != 200 || imported.body["action"] != "copy" || imported.body["path"] == nil {
		t.Fatalf("import file = %d %s", imported.status, imported.rawBody)
	}
	targetPath := imported.body["path"].(string)
	if _, err := os.Stat(targetPath); err != nil {
		t.Fatalf("target missing: %v", err)
	}
	conflict := h.call("POST", "/api/v1/import/file", map[string]any{
		"sourcePath": source, "itemId": "movie-1", "mode": "copy",
	}, s, nil)
	if conflict.status != 409 || errCode(conflict.body) != "conflict" {
		t.Fatalf("conflict = %d %s", conflict.status, conflict.rawBody)
	}
	upgrade := h.call("POST", "/api/v1/import/file", map[string]any{
		"sourcePath": source, "itemId": "movie-1", "mode": "copy", "isUpgrade": true,
	}, s, nil)
	if upgrade.status != 200 || upgrade.body["path"] != targetPath {
		t.Fatalf("upgrade = %d %s", upgrade.status, upgrade.rawBody)
	}
	badMode := h.call("POST", "/api/v1/import/file", map[string]any{
		"sourcePath": source, "itemId": "movie-1", "mode": "teleport",
	}, s, nil)
	if badMode.status != 400 || errCode(badMode.body) != "validation_error" {
		t.Fatalf("bad mode = %d %s", badMode.status, badMode.rawBody)
	}
	history := h.call("GET", "/api/v1/import/history", nil, s, nil)
	if history.status != 200 {
		t.Fatalf("history = %d %s", history.status, history.rawBody)
	}
	rows, _ := history.body2()
	foundHistory := false
	for _, rawRow := range rows {
		row, _ := rawRow.(map[string]any)
		if row["action"] == "imported" && row["item_id"] == "movie-1" {
			foundHistory = true
		}
	}
	if !foundHistory {
		t.Fatalf("history rows = %s", history.rawBody)
	}

	manualEmpty := h.call("POST", "/api/v1/library/movie-1/manual-import", map[string]any{}, s, nil)
	if manualEmpty.status != 400 || !strings.Contains(string(manualEmpty.rawBody), "Provide a server path or an upload token") {
		t.Fatalf("manual empty = %d %s", manualEmpty.status, manualEmpty.rawBody)
	}
	manualRelative := h.call("POST", "/api/v1/library/movie-1/manual-import", map[string]any{"path": "relative/file.mkv"}, s, nil)
	if manualRelative.status != 400 || errMessage(manualRelative.body) != "Use an absolute path on the server" {
		t.Fatalf("manual relative = %d %s", manualRelative.status, manualRelative.rawBody)
	}
	manualMissing := h.call("POST", "/api/v1/library/movie-1/manual-import", map[string]any{"path": filepath.Join(sourceDir, "missing.mkv")}, s, nil)
	if manualMissing.status != 400 || errMessage(manualMissing.body) != "That path does not exist on the server" {
		t.Fatalf("manual missing = %d %s", manualMissing.status, manualMissing.rawBody)
	}
	nonVideo := filepath.Join(sourceDir, "notes.txt")
	_ = os.WriteFile(nonVideo, []byte("x"), 0o644)
	manualNotVideo := h.call("POST", "/api/v1/library/movie-1/manual-import", map[string]any{"path": nonVideo}, s, nil)
	if manualNotVideo.status != 400 || errMessage(manualNotVideo.body) != "Only video files can be imported" {
		t.Fatalf("manual not video = %d %s", manualNotVideo.status, manualNotVideo.rawBody)
	}
	manualOK := h.call("POST", "/api/v1/library/movie-1/manual-import", map[string]any{"path": source, "mode": "copy"}, s, nil)
	if manualOK.status != 200 || manualOK.body["jobId"] == nil || manualOK.body["path"] != source {
		t.Fatalf("manual ok = %d %s", manualOK.status, manualOK.rawBody)
	}
	var jobType, jobPayload string
	if err := h.raw.QueryRow(ctx, `SELECT type, payload FROM jobs WHERE id = ?`, manualOK.body["jobId"]).Scan(&jobType, &jobPayload); err != nil ||
		jobType != "import.manual" || !strings.Contains(jobPayload, `"mode":"copy"`) || !strings.Contains(jobPayload, `"itemId":"movie-1"`) {
		t.Fatalf("job = %s %s err=%v", jobType, jobPayload, err)
	}
	manualDup := h.call("POST", "/api/v1/library/movie-1/manual-import", map[string]any{"path": source, "mode": "copy"}, s, nil)
	if manualDup.status != 200 || manualDup.body["jobId"] != nil {
		t.Fatalf("manual duplicate = %d %s", manualDup.status, manualDup.rawBody)
	}
}

func TestImportSonarrAndRadarrPreview(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("x-api-key") != "secret-key" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch r.URL.Path {
		case "/api/v3/series":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"title": "Show A", "tvdbId": 100, "year": 2020, "monitored": true, "rootFolderPath": "/tv", "qualityProfileId": 1,
					"seasons": []map[string]any{{"seasonNumber": 1, "monitored": true}, {"seasonNumber": 2, "monitored": false}}},
				{"title": "Show B", "tvdbId": 200, "monitored": false, "qualityProfileId": 2},
			})
		case "/api/v3/qualityprofile":
			_ = json.NewEncoder(w).Encode([]map[string]any{{"id": 1, "name": "HD"}, {"id": 2, "name": "Any"}})
		case "/api/v3/movie":
			_ = json.NewEncoder(w).Encode([]map[string]any{
				{"title": "Movie A", "tmdbId": 500, "year": 2024, "monitored": true},
			})
		default:
			http.NotFound(w, r)
		}
	}))
	defer fake.Close()

	badURL := h.call("POST", "/api/v1/import/sonarr/preview", map[string]any{"url": "nope", "apiKey": "secret-key"}, s, nil)
	if badURL.status != 400 || errCode(badURL.body) != "validation_error" {
		t.Fatalf("bad url = %d %s", badURL.status, badURL.rawBody)
	}
	missingKey := h.call("POST", "/api/v1/import/sonarr/preview", map[string]any{"url": fake.URL}, s, nil)
	if missingKey.status != 400 || errCode(missingKey.body) != "validation_error" {
		t.Fatalf("missing key = %d %s", missingKey.status, missingKey.rawBody)
	}
	sonarr := h.call("POST", "/api/v1/import/sonarr/preview", map[string]any{"url": fake.URL + "/", "apiKey": "secret-key"}, s, nil)
	if sonarr.status != 200 || sonarr.body["total"].(float64) != 2 || sonarr.body["alreadyPresent"].(float64) != 0 {
		t.Fatalf("sonarr preview = %d %s", sonarr.status, sonarr.rawBody)
	}
	items, _ := sonarr.body["items"].([]any)
	if len(items) != 2 {
		t.Fatalf("sonarr items = %s", sonarr.rawBody)
	}
	first, _ := items[0].(map[string]any)
	if first["title"] != "Show A" || first["qualityProfile"] != "HD" || first["alreadyPresent"] != false ||
		len(first["monitoredSeasons"].([]any)) != 1 {
		t.Fatalf("sonarr item = %v", first)
	}
	radarr := h.call("POST", "/api/v1/import/radarr/preview", map[string]any{"url": fake.URL, "apiKey": "secret-key"}, s, nil)
	if radarr.status != 200 || radarr.body["total"].(float64) != 1 {
		t.Fatalf("radarr preview = %d %s", radarr.status, radarr.rawBody)
	}
	radarrItems, _ := radarr.body["items"].([]any)
	if len(radarrItems) != 1 || radarrItems[0].(map[string]any)["title"] != "Movie A" ||
		radarrItems[0].(map[string]any)["alreadyPresent"] != false {
		t.Fatalf("radarr items = %s", radarr.rawBody)
	}
	unauthorized := h.call("POST", "/api/v1/import/sonarr/preview", map[string]any{"url": fake.URL, "apiKey": "wrong-key"}, s, nil)
	if unauthorized.status == 200 {
		t.Fatalf("unauthorized = %d %s", unauthorized.status, unauthorized.rawBody)
	}
}

func rawExec(h *testHarness, query string, args ...any) (any, error) {
	return h.raw.Exec(context.Background(), query, args...)
}
