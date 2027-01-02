package server_test

import (
	"context"
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/metadata"
)

func createLibraryRoot(t *testing.T, h *testHarness, s session, path, category string) string {
	t.Helper()
	res := h.call("POST", "/api/v1/config/root-folders", map[string]any{"path": path, "category": category}, s, nil)
	if res.status != 200 {
		t.Fatalf("create root folder %s = %d %s", category, res.status, res.rawBody)
	}
	id, _ := res.body["id"].(string)
	if id == "" {
		t.Fatalf("root folder id missing: %s", res.rawBody)
	}
	return id
}

func firstQualityProfileID(t *testing.T, h *testHarness) string {
	t.Helper()
	var id string
	if err := h.raw.QueryRow(context.Background(), `SELECT id FROM quality_profiles ORDER BY name LIMIT 1`).Scan(&id); err != nil {
		t.Fatalf("read quality profile: %v", err)
	}
	return id
}

func libraryFakeMetadata() *fakeMetaProvider {
	return &fakeMetaProvider{
		movie: &metadata.MetadataItem{
			Provider: "tmdb", Kind: metadata.KindMovie,
			IDs:   metadata.ExternalIds{Tmdb: 550, Imdb: "tt0137523"},
			Title: "Fight Club", Year: intPtrTest(1999), Status: "released",
			Genres: []string{"Drama"}, Studios: []string{"Fox"}, Images: []metadata.ImageRef{},
		},
		series: &metadata.MetadataItem{
			Provider: "tmdb", Kind: metadata.KindSeries,
			IDs:   metadata.ExternalIds{Tmdb: 1396, Tvdb: 81189, Imdb: "tt0903747"},
			Title: "Breaking Bad", Year: intPtrTest(2008), Status: "released",
			Genres: []string{"Drama"}, Images: []metadata.ImageRef{}, Seasons: intPtrTest(2),
		},
		episodesBySeason: map[int][]metadata.EpisodeMetadata{
			1: {
				{Season: 1, Episode: 1, Title: "Pilot", AirDate: "2008-01-20"},
				{Season: 1, Episode: 2, Title: "Cat's in the Bag...", AirDate: "2099-01-27"},
			},
			2: {
				{Season: 2, Episode: 1, Title: "Seven Thirty-Seven", AirDate: "2009-03-08"},
			},
		},
	}
}

func addTestMovie(t *testing.T, h *testHarness, s session, rootID, profileID string, extra map[string]any) (string, map[string]any) {
	t.Helper()
	body := map[string]any{
		"kind": "movie", "tmdbId": 550, "rootFolderId": rootID, "qualityProfileId": profileID,
	}
	for k, v := range extra {
		body[k] = v
	}
	res := h.call("POST", "/api/v1/library", body, s, nil)
	if res.status != 200 {
		t.Fatalf("add movie = %d %s", res.status, res.rawBody)
	}
	item, _ := res.body["item"].(map[string]any)
	id, _ := item["id"].(string)
	if id == "" {
		t.Fatalf("added movie has no id: %s", res.rawBody)
	}
	return id, item
}

func addTestSeries(t *testing.T, h *testHarness, s session, rootID, profileID string, extra map[string]any) (string, map[string]any) {
	t.Helper()
	body := map[string]any{
		"kind": "series", "tmdbId": 1396, "rootFolderId": rootID, "qualityProfileId": profileID,
	}
	for k, v := range extra {
		body[k] = v
	}
	res := h.call("POST", "/api/v1/library", body, s, nil)
	if res.status != 200 {
		t.Fatalf("add series = %d %s", res.status, res.rawBody)
	}
	item, _ := res.body["item"].(map[string]any)
	id, _ := item["id"].(string)
	if id == "" {
		t.Fatalf("added series has no id: %s", res.rawBody)
	}
	return id, item
}

func TestLibraryAddMovieVersionsSearchAndActivity(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	registerFakeMetadata(t, h, libraryFakeMetadata())
	moviesRoot := t.TempDir()
	rootID := createLibraryRoot(t, h, s, moviesRoot, "movies")
	profileID := firstQualityProfileID(t, h)

	res := h.call("POST", "/api/v1/library", map[string]any{
		"kind": "movie", "tmdbId": 550, "rootFolderId": rootID, "qualityProfileId": profileID,
		"searchOnAdd": true,
		"versions": []any{
			map[string]any{"name": "Theatrical"},
			map[string]any{"name": "Extended", "qualityProfileId": "alt-profile"},
		},
	}, s, nil)
	if res.status != 200 {
		t.Fatalf("add movie = %d %s", res.status, res.rawBody)
	}
	if res.body["created"] != true {
		t.Fatalf("created = %v body=%s", res.body["created"], res.rawBody)
	}
	item, _ := res.body["item"].(map[string]any)
	id, _ := item["id"].(string)
	if id == "" || item["title"] != "Fight Club" || item["kind"] != "movie" ||
		item["sortTitle"] != "fight club" || item["rootFolderId"] != rootID ||
		item["qualityProfileId"] != profileID || item["tmdbId"].(float64) != 550 ||
		item["imdbId"] != "tt0137523" || item["year"].(float64) != 1999 {
		t.Fatalf("added movie item = %s", res.rawBody)
	}
	if _, counted := item["fileCount"]; counted {
		t.Fatalf("added movie item should not include counts: %s", res.rawBody)
	}

	versions := h.call("GET", "/api/v1/library/"+id+"/versions", nil, s, nil)
	if versions.status != 200 {
		t.Fatalf("list versions = %d %s", versions.status, versions.rawBody)
	}
	rows, ok := versions.body2()
	if !ok || len(rows) != 2 {
		t.Fatalf("versions = %s", versions.rawBody)
	}
	byName := map[string]map[string]any{}
	for _, row := range rows {
		version, _ := row.(map[string]any)
		name, _ := version["name"].(string)
		byName[name] = version
	}
	first := byName["Theatrical"]
	second := byName["Extended"]
	if first == nil || first["kind"] != "edition" || first["qualityProfileId"] != profileID ||
		first["monitored"] != true || first["isPreferred"] != false || first["hasFile"] != false ||
		first["filePath"] != nil || first["size"] != nil || first["itemId"] != id {
		t.Fatalf("first version = %v", first)
	}
	if second == nil || second["qualityProfileId"] != "alt-profile" {
		t.Fatalf("second version = %v", second)
	}

	// searchOnAdd enqueues search.item with the default dedupe key.
	var jobType, category, status, dedupeKey, payload, resources string
	var priority, attempts, maxAttempts, timeoutMs int
	if err := h.raw.QueryRow(ctx,
		`SELECT type, category, priority, status, dedupe_key, payload, attempts, max_attempts, timeout_ms, resources
		 FROM jobs WHERE type = 'search.item'`).
		Scan(&jobType, &category, &priority, &status, &dedupeKey, &payload, &attempts, &maxAttempts, &timeoutMs, &resources); err != nil {
		t.Fatalf("read search job: %v", err)
	}
	if jobType != "search.item" || category != "user" || priority != 8 || status != "queued" ||
		dedupeKey != "search:"+id+":auto:all:all" || attempts != 0 || maxAttempts != 3 ||
		timeoutMs != 300000 || resources != "[]" {
		t.Fatalf("search job = %s %s %d %s %s %s %d %d %d %s", jobType, category, priority, status, dedupeKey, payload, attempts, maxAttempts, timeoutMs, resources)
	}
	var payloadMap map[string]any
	if err := json.Unmarshal([]byte(payload), &payloadMap); err != nil || payloadMap["itemId"] != id {
		t.Fatalf("search job payload = %s err=%v", payload, err)
	}

	var activityTitle, activityMessage, activityCategory, activityItem string
	if err := h.raw.QueryRow(ctx,
		`SELECT title, message, category, item_id FROM activity WHERE title = 'Added to library'`).
		Scan(&activityTitle, &activityMessage, &activityCategory, &activityItem); err != nil {
		t.Fatalf("read add activity: %v", err)
	}
	if activityMessage != "Fight Club (1999)" || activityCategory != "library" || activityItem != id {
		t.Fatalf("add activity = %s %s %s %s", activityTitle, activityMessage, activityCategory, activityItem)
	}

	// Duplicate metadata is rejected with the existing item id in details.
	dup := h.call("POST", "/api/v1/library", map[string]any{
		"kind": "movie", "tmdbId": 550, "rootFolderId": rootID, "qualityProfileId": profileID,
	}, s, nil)
	if dup.status != 400 || errCode(dup.body) != "bad_request" ||
		errMessage(dup.body) != `"Fight Club" is already in the library` {
		t.Fatalf("duplicate add = %d %s", dup.status, dup.rawBody)
	}
	errObj, _ := dup.body["error"].(map[string]any)
	details, _ := errObj["details"].(map[string]any)
	if details["itemId"] != id {
		t.Fatalf("duplicate add details = %s", dup.rawBody)
	}

	// GET /library/:id for a movie with an unanalyzed file marks analysis pending
	// and queues a deduped media.analyze job.
	mediaPath := filepath.Join(moviesRoot, "Fight Club (1999)", "Fight Club.mkv")
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at)
		 VALUES ('mf-movie', ?, 1000, 1, ?, 'available', 1, 1)`, mediaPath, id); err != nil {
		t.Fatalf("insert movie media file: %v", err)
	}
	detail := h.call("GET", "/api/v1/library/"+id, nil, s, nil)
	if detail.status != 200 || detail.body["analysisPending"] != true {
		t.Fatalf("library detail = %d %s", detail.status, detail.rawBody)
	}
	var analyzeDedupe, analyzePayload, analyzeResources, analyzeCategory string
	var analyzePriority, analyzeTimeout int
	if err := h.raw.QueryRow(ctx,
		`SELECT category, priority, dedupe_key, payload, timeout_ms, resources FROM jobs WHERE type = 'media.analyze'`).
		Scan(&analyzeCategory, &analyzePriority, &analyzeDedupe, &analyzePayload, &analyzeTimeout, &analyzeResources); err != nil {
		t.Fatalf("read analyze job: %v", err)
	}
	if analyzeCategory != "user" || analyzePriority != 8 || analyzeDedupe != "analyze:"+mediaPath ||
		analyzeTimeout != 120000 || analyzeResources != `["ffprobe"]` {
		t.Fatalf("analyze job = %s %d %s %s %d %s", analyzeCategory, analyzePriority, analyzeDedupe, analyzePayload, analyzeTimeout, analyzeResources)
	}
	var analyzePayloadMap map[string]any
	if err := json.Unmarshal([]byte(analyzePayload), &analyzePayloadMap); err != nil ||
		analyzePayloadMap["path"] != mediaPath || analyzePayloadMap["mediaFileId"] != "mf-movie" {
		t.Fatalf("analyze payload = %s err=%v", analyzePayload, err)
	}
	// Re-fetching does not queue a duplicate job.
	if again := h.call("GET", "/api/v1/library/"+id, nil, s, nil); again.status != 200 || again.body["analysisPending"] != true {
		t.Fatalf("second library detail = %d %s", again.status, again.rawBody)
	}
	var analyzeCount int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM jobs WHERE type = 'media.analyze'`).Scan(&analyzeCount); err != nil || analyzeCount != 1 {
		t.Fatalf("analyze job count = %d err=%v", analyzeCount, err)
	}
}

func TestLibraryAddSeriesEpisodesSeasonsWanted(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	registerFakeMetadata(t, h, libraryFakeMetadata())
	seriesRoot := t.TempDir()
	rootID := createLibraryRoot(t, h, s, seriesRoot, "series")
	profileID := firstQualityProfileID(t, h)

	// seasonMonitoring "first" syncs all episodes but unmonitors later seasons.
	id, item := addTestSeries(t, h, s, rootID, profileID, map[string]any{"monitored": true, "seasonMonitoring": "first"})
	if seriesRoot == "" || item["rootFolderId"] != rootID {
		t.Fatalf("added series = %v", item)
	}

	seasons := h.call("GET", "/api/v1/library/"+id+"/seasons", nil, s, nil)
	if seasons.status != 200 {
		t.Fatalf("list seasons = %d %s", seasons.status, seasons.rawBody)
	}
	seasonRows, ok := seasons.body2()
	if !ok || len(seasonRows) != 2 {
		t.Fatalf("seasons = %s", seasons.rawBody)
	}
	s1, _ := seasonRows[0].(map[string]any)
	s2, _ := seasonRows[1].(map[string]any)
	if s1["seasonNumber"].(float64) != 1 || s1["monitored"] != true || s1["episodeCount"].(float64) != 2 || s1["fileCount"].(float64) != 0 {
		t.Fatalf("season 1 = %v", s1)
	}
	if s2["seasonNumber"].(float64) != 2 || s2["monitored"] != false || s2["episodeCount"].(float64) != 1 {
		t.Fatalf("season 2 = %v", s2)
	}

	episodes := h.call("GET", "/api/v1/library/"+id+"/episodes", nil, s, nil)
	if episodes.status != 200 {
		t.Fatalf("list episodes = %d %s", episodes.status, episodes.rawBody)
	}
	episodeRows, ok := episodes.body2()
	if !ok || len(episodeRows) != 3 {
		t.Fatalf("episodes = %s", episodes.rawBody)
	}
	ep1, _ := episodeRows[0].(map[string]any)
	ep2, _ := episodeRows[1].(map[string]any)
	ep3, _ := episodeRows[2].(map[string]any)
	if ep1["seasonNumber"].(float64) != 1 || ep1["episodeNumber"].(float64) != 1 || ep1["title"] != "Pilot" ||
		ep1["monitored"] != true || ep1["hasFile"] != false || ep1["mappingSource"] != "provider" ||
		ep1["mediaInfo"] != nil || ep1["fileSizeBytes"] != nil || ep1["mediaPending"] != false ||
		ep1["airDate"].(float64) != 1200787200000 {
		t.Fatalf("episode 1 = %v", ep1)
	}
	if ep2["episodeNumber"].(float64) != 2 || ep2["title"] != "Cat's in the Bag..." {
		t.Fatalf("episode 2 = %v", ep2)
	}
	if ep3["seasonNumber"].(float64) != 2 || ep3["monitored"] != false || ep3["title"] != "Seven Thirty-Seven" {
		t.Fatalf("episode 3 = %v", ep3)
	}
	episodeID, _ := ep1["id"].(string)

	// Season filter.
	filtered := h.call("GET", "/api/v1/library/"+id+"/episodes?season=2", nil, s, nil)
	filteredRows, _ := filtered.body2()
	if len(filteredRows) != 1 || filteredRows[0].(map[string]any)["title"] != "Seven Thirty-Seven" {
		t.Fatalf("filtered episodes = %s", filtered.rawBody)
	}

	// Setting season monitoring updates episodes.
	setSeason := h.call("PUT", "/api/v1/library/"+id+"/seasons/2", map[string]any{"monitored": true}, s, nil)
	if setSeason.status != 200 || setSeason.body["ok"] != true {
		t.Fatalf("set season = %d %s", setSeason.status, setSeason.rawBody)
	}
	var monitored int
	if err := h.raw.QueryRow(ctx, `SELECT monitored FROM episodes WHERE title = 'Seven Thirty-Seven'`).Scan(&monitored); err != nil || monitored != 1 {
		t.Fatalf("season 2 episode monitored = %d err=%v", monitored, err)
	}

	// Episode monitoring bulk toggle.
	setEpisodes := h.call("PATCH", "/api/v1/library/"+id+"/episodes", map[string]any{
		"episodes": []any{map[string]any{"season": 1, "episode": 2}}, "monitored": false,
	}, s, nil)
	if setEpisodes.status != 200 || setEpisodes.body["ok"] != true {
		t.Fatalf("set episodes = %d %s", setEpisodes.status, setEpisodes.rawBody)
	}
	if err := h.raw.QueryRow(ctx, `SELECT monitored FROM episodes WHERE title = 'Cat''s in the Bag...'`).Scan(&monitored); err != nil || monitored != 0 {
		t.Fatalf("episode monitored = %d err=%v", monitored, err)
	}

	// Manual mapping override marks the row user/verified.
	mapping := h.call("PATCH", "/api/v1/library/"+id+"/episodes/"+episodeID+"/mapping", map[string]any{
		"season": 1, "episode": 5, "absolute": 10,
	}, s, nil)
	if mapping.status != 200 || mapping.body["ok"] != true {
		t.Fatalf("override mapping = %d %s", mapping.status, mapping.rawBody)
	}
	var seasonNumber, episodeNumber, absolute int
	var mappingSource, mappingConfidence string
	if err := h.raw.QueryRow(ctx,
		`SELECT season_number, episode_number, absolute_number, mapping_source, mapping_confidence FROM episodes WHERE id = ?`, episodeID).
		Scan(&seasonNumber, &episodeNumber, &absolute, &mappingSource, &mappingConfidence); err != nil {
		t.Fatalf("read mapped episode: %v", err)
	}
	if seasonNumber != 1 || episodeNumber != 5 || absolute != 10 || mappingSource != "user" || mappingConfidence != "verified" {
		t.Fatalf("mapped episode = %d %d %d %s %s", seasonNumber, episodeNumber, absolute, mappingSource, mappingConfidence)
	}

	// Wanted/missing lists monitored items with no file ordered by air date desc.
	missing := h.call("GET", "/api/v1/wanted/missing", nil, s, nil)
	if missing.status != 200 {
		t.Fatalf("wanted missing = %d %s", missing.status, missing.rawBody)
	}
	missingRows, ok := missing.body2()
	if !ok || len(missingRows) != 2 {
		t.Fatalf("missing rows = %s", missing.rawBody)
	}
	firstMissing, _ := missingRows[0].(map[string]any)
	secondMissing, _ := missingRows[1].(map[string]any)
	if firstMissing["itemId"] != id || firstMissing["title"] != "Breaking Bad" ||
		firstMissing["season"].(float64) != 2 || firstMissing["episode"].(float64) != 1 ||
		firstMissing["airDate"].(float64) != 1236470400000 {
		t.Fatalf("first missing = %v", firstMissing)
	}
	if secondMissing["season"].(float64) != 1 || secondMissing["episode"].(float64) != 5 ||
		secondMissing["airDate"].(float64) != 1200787200000 {
		t.Fatalf("second missing = %v", secondMissing)
	}
	limited := h.call("GET", "/api/v1/wanted/missing?limit=1", nil, s, nil)
	limitedRows, _ := limited.body2()
	if len(limitedRows) != 1 {
		t.Fatalf("limited missing = %s", limited.rawBody)
	}
	badLimit := h.call("GET", "/api/v1/wanted/missing?limit=nope", nil, s, nil)
	if badLimit.status != 400 || errCode(badLimit.body) != "validation_error" {
		t.Fatalf("bad limit = %d %s", badLimit.status, badLimit.rawBody)
	}

	// Episode files are listed with media pending and queue analysis jobs.
	episodeFile := filepath.Join(seriesRoot, "Breaking Bad (2008)", "Season 01", "episode.mkv")
	if episodeID == "" {
		t.Fatal("ep1 id missing")
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, status, added_at, last_seen_at)
		 VALUES ('mf-ep1', ?, 2222, 1, ?, ?, 'available', 1, 1)`, episodeFile, id, episodeID); err != nil {
		t.Fatalf("insert episode file: %v", err)
	}
	if _, err := h.raw.Exec(ctx, `UPDATE episodes SET has_file = 1 WHERE id = ?`, episodeID); err != nil {
		t.Fatalf("mark ep1 has file: %v", err)
	}
	withFile := h.call("GET", "/api/v1/library/"+id+"/episodes", nil, s, nil)
	withFileRows, _ := withFile.body2()
	var firstWithFile map[string]any
	for _, row := range withFileRows {
		entry, _ := row.(map[string]any)
		if entry["id"] == episodeID {
			firstWithFile = entry
		}
	}
	if firstWithFile == nil || firstWithFile["hasFile"] != true || firstWithFile["mediaPending"] != true ||
		firstWithFile["fileSizeBytes"].(float64) != 2222 || firstWithFile["mediaInfo"] != nil {
		t.Fatalf("episode with pending file = %v", firstWithFile)
	}
	var analyzeCount int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM jobs WHERE type = 'media.analyze' AND dedupe_key = ?`, "analyze:"+episodeFile).Scan(&analyzeCount); err != nil || analyzeCount != 1 {
		t.Fatalf("episode analyze jobs = %d err=%v", analyzeCount, err)
	}
}

func TestLibraryUpdateBulkMonitoringPolicy(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	registerFakeMetadata(t, h, libraryFakeMetadata())
	moviesRoot := t.TempDir()
	seriesRoot := t.TempDir()
	moviesRootID := createLibraryRoot(t, h, s, moviesRoot, "movies")
	seriesRootID := createLibraryRoot(t, h, s, seriesRoot, "series")
	profileID := firstQualityProfileID(t, h)
	movieID, _ := addTestMovie(t, h, s, moviesRootID, profileID, nil)
	seriesID, _ := addTestSeries(t, h, s, seriesRootID, profileID, nil)

	if _, err := h.raw.Exec(ctx,
		`INSERT INTO transcode_profiles (id, name, video_codec, created_at, updated_at) VALUES ('tc-1', 'TC', 'h264', 1, 1)`); err != nil {
		t.Fatalf("insert transcode profile: %v", err)
	}

	// PATCH sets nullable and boolean fields.
	patched := h.call("PATCH", "/api/v1/library/"+movieID, map[string]any{
		"monitored": false, "title": "The Movie", "tags": []any{"a", "b"},
		"qualityProfileId": "q-2", "releaseProfileId": "rel-1", "transcodeProfileId": "tc-1",
		"subtitleProfileId": "sub-1", "subtitleAuto": true, "subtitleUpgrade": true,
		"expiresAt": 1700000000000, "cleanupDays": 14,
	}, s, nil)
	if patched.status != 200 {
		t.Fatalf("patch item = %d %s", patched.status, patched.rawBody)
	}
	if patched.body["id"] != movieID || patched.body["title"] != "The Movie" || patched.body["sortTitle"] != "movie" ||
		patched.body["monitored"] != false || patched.body["qualityProfileId"] != "q-2" ||
		patched.body["releaseProfileId"] != "rel-1" || patched.body["transcodeProfileId"] != "tc-1" ||
		patched.body["subtitleProfileId"] != "sub-1" || patched.body["subtitleAuto"] != true ||
		patched.body["subtitleUpgrade"] != true || patched.body["expiresAt"].(float64) != 1700000000000 ||
		patched.body["cleanupDays"].(float64) != 14 ||
		patched.body["rootFolderId"] != moviesRootID {
		t.Fatalf("patched item = %s", patched.rawBody)
	}
	if tags, _ := patched.body["tags"].([]any); len(tags) != 2 || tags[0] != "a" || tags[1] != "b" {
		t.Fatalf("patched tags = %v", patched.body["tags"])
	}

	// Explicit null clears nullable fields.
	cleared := h.call("PATCH", "/api/v1/library/"+movieID, map[string]any{
		"releaseProfileId": nil, "transcodeProfileId": nil, "subtitleProfileId": nil,
		"expiresAt": nil, "cleanupDays": nil,
	}, s, nil)
	if cleared.status != 200 {
		t.Fatalf("clear nullable = %d %s", cleared.status, cleared.rawBody)
	}
	for _, field := range []string{"releaseProfileId", "transcodeProfileId", "subtitleProfileId", "expiresAt", "cleanupDays"} {
		if cleared.body[field] != nil {
			t.Fatalf("%s not cleared: %s", field, cleared.rawBody)
		}
	}
	if cleared.body["title"] != "The Movie" || cleared.body["monitored"] != false {
		t.Fatalf("cleared item lost fields: %s", cleared.rawBody)
	}

	// Validation and profile checks match Node messages.
	badTC := h.call("PATCH", "/api/v1/library/"+movieID, map[string]any{"transcodeProfileId": "nope"}, s, nil)
	if badTC.status != 400 || errMessage(badTC.body) != "Transcode profile not found" {
		t.Fatalf("bad transcode profile = %d %s", badTC.status, badTC.rawBody)
	}
	badCleanup := h.call("PATCH", "/api/v1/library/"+movieID, map[string]any{"cleanupDays": 0}, s, nil)
	if badCleanup.status != 400 || errCode(badCleanup.body) != "validation_error" {
		t.Fatalf("bad cleanup days = %d %s", badCleanup.status, badCleanup.rawBody)
	}
	badRoot := h.call("PATCH", "/api/v1/library/"+movieID, map[string]any{"rootFolderId": seriesRootID}, s, nil)
	if badRoot.status != 400 || errMessage(badRoot.body) != `"`+seriesRoot+`" is set up for series; choose a movies root folder for movie items` {
		t.Fatalf("incompatible root = %d %s", badRoot.status, badRoot.rawBody)
	}

	// Kind monitoring updates all rows of a kind and audits.
	kindRes := h.call("POST", "/api/v1/library/monitoring", map[string]any{"kind": "movie", "monitored": true}, s, nil)
	if kindRes.status != 200 || kindRes.body["updated"].(float64) != 1 {
		t.Fatalf("kind monitoring = %d %s", kindRes.status, kindRes.rawBody)
	}
	var monitored int
	if err := h.raw.QueryRow(ctx, `SELECT monitored FROM library_items WHERE id = ?`, movieID).Scan(&monitored); err != nil || monitored != 1 {
		t.Fatalf("movie monitored after kind toggle = %d err=%v", monitored, err)
	}
	var auditTarget, auditDetail string
	if err := h.raw.QueryRow(ctx, `SELECT target, detail FROM audit_log WHERE action = 'library.set_kind_monitoring'`).Scan(&auditTarget, &auditDetail); err != nil {
		t.Fatalf("read kind audit: %v", err)
	}
	if auditTarget != "movie" || !strings.Contains(auditDetail, `"updated":1`) || !strings.Contains(auditDetail, `"monitored":true`) {
		t.Fatalf("kind audit = %s %s", auditTarget, auditDetail)
	}

	// Bulk validation.
	noIDs := h.call("PATCH", "/api/v1/library/bulk", map[string]any{"monitored": false}, s, nil)
	if noIDs.status != 400 || errCode(noIDs.body) != "validation_error" {
		t.Fatalf("bulk no ids = %d %s", noIDs.status, noIDs.rawBody)
	}
	nothing := h.call("PATCH", "/api/v1/library/bulk", map[string]any{"ids": []any{movieID}}, s, nil)
	if nothing.status != 400 || errCode(nothing.body) != "validation_error" || !strings.Contains(string(nothing.rawBody), "Nothing to update") {
		t.Fatalf("bulk nothing = %d %s", nothing.status, nothing.rawBody)
	}
	badBulkRoot := h.call("PATCH", "/api/v1/library/bulk", map[string]any{
		"ids": []any{movieID, seriesID}, "rootFolderId": seriesRootID,
	}, s, nil)
	if badBulkRoot.status != 400 || errMessage(badBulkRoot.body) != `"`+seriesRoot+`" is set up for series; choose a movies root folder for movie items` {
		t.Fatalf("bulk bad root = %d %s", badBulkRoot.status, badBulkRoot.rawBody)
	}

	mixedRoot := t.TempDir()
	mixedRootID := createLibraryRoot(t, h, s, mixedRoot, "mixed")
	bulk := h.call("PATCH", "/api/v1/library/bulk", map[string]any{
		"ids": []any{movieID, seriesID, movieID}, "monitored": false, "qualityProfileId": nil,
		"rootFolderId": mixedRootID, "tags": []any{"bulk"},
	}, s, nil)
	if bulk.status != 200 || bulk.body["updated"].(float64) != 2 {
		t.Fatalf("bulk update = %d %s", bulk.status, bulk.rawBody)
	}
	if _, present := bulk.body["episodes"]; present {
		t.Fatalf("bulk update should omit episodes: %s", bulk.rawBody)
	}
	var quality, root, tags string
	if err := h.raw.QueryRow(ctx, `SELECT monitored, COALESCE(quality_profile_id, ''), root_folder_id, tags FROM library_items WHERE id = ?`, movieID).
		Scan(&monitored, &quality, &root, &tags); err != nil {
		t.Fatalf("read bulk updated movie: %v", err)
	}
	if monitored != 0 || quality != "" || root != mixedRootID || tags != `["bulk"]` {
		t.Fatalf("bulk updated movie = %d %q %q %q", monitored, quality, root, tags)
	}
	if err := h.raw.QueryRow(ctx, `SELECT target, detail FROM audit_log WHERE action = 'library.bulk_update'`).Scan(&auditTarget, &auditDetail); err != nil {
		t.Fatalf("read bulk audit: %v", err)
	}
	if auditTarget != "2 items" || !strings.Contains(auditDetail, `"monitored":false`) || !strings.Contains(auditDetail, `"qualityProfileId":null`) {
		t.Fatalf("bulk audit = %s %s", auditTarget, auditDetail)
	}

	// episodeMonitoring "all" monitors every episode and the parent items.
	epBulk := h.call("PATCH", "/api/v1/library/bulk", map[string]any{
		"ids": []any{seriesID}, "episodeMonitoring": "all",
	}, s, nil)
	if epBulk.status != 200 || epBulk.body["updated"].(float64) != 1 || epBulk.body["episodes"].(float64) != 3 {
		t.Fatalf("bulk episode all = %d %s", epBulk.status, epBulk.rawBody)
	}
	if err := h.raw.QueryRow(ctx, `SELECT monitored FROM library_items WHERE id = ?`, seriesID).Scan(&monitored); err != nil || monitored != 1 {
		t.Fatalf("series monitored after episode bulk = %d err=%v", monitored, err)
	}
	epFuture := h.call("PATCH", "/api/v1/library/bulk", map[string]any{
		"ids": []any{seriesID}, "episodeMonitoring": "future",
	}, s, nil)
	if epFuture.status != 200 || epFuture.body["updated"].(float64) != 1 || epFuture.body["episodes"].(float64) != 1 {
		t.Fatalf("bulk episode future = %d %s", epFuture.status, epFuture.rawBody)
	}
	var futureMonitored int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM episodes WHERE item_id = ? AND monitored = 1`, seriesID).Scan(&futureMonitored); err != nil || futureMonitored != 1 {
		t.Fatalf("future monitored count = %d err=%v", futureMonitored, err)
	}

	// Apply monitoring policy.
	unmonitored := h.call("POST", "/api/v1/library/apply-monitoring-policy", map[string]any{"policy": "unmonitored"}, s, nil)
	if unmonitored.status != 200 || unmonitored.body["total"].(float64) != 2 ||
		unmonitored.body["monitored"].(float64) != 0 || unmonitored.body["unmonitored"].(float64) != 2 {
		t.Fatalf("apply unmonitored = %d %s", unmonitored.status, unmonitored.rawBody)
	}
	var activityTitle, activityMessage string
	if err := h.raw.QueryRow(ctx, `SELECT title, message FROM activity WHERE title = 'Monitoring policy applied'`).Scan(&activityTitle, &activityMessage); err != nil {
		t.Fatalf("read policy activity: %v", err)
	}
	if activityMessage != "2 items: 0 monitored, 2 unmonitored" {
		t.Fatalf("policy activity = %s %s", activityTitle, activityMessage)
	}
	if err := h.raw.QueryRow(ctx, `SELECT target, detail FROM audit_log WHERE action = 'library.apply_monitoring_policy'`).Scan(&auditTarget, &auditDetail); err != nil {
		t.Fatalf("read policy audit: %v", err)
	}
	if auditTarget != "unmonitored" || !strings.Contains(auditDetail, `"total":2`) {
		t.Fatalf("policy audit = %s %s", auditTarget, auditDetail)
	}
	monitorAll := h.call("POST", "/api/v1/library/apply-monitoring-policy", map[string]any{"policy": "monitored"}, s, nil)
	if monitorAll.status != 200 || monitorAll.body["monitored"].(float64) != 2 || monitorAll.body["unmonitored"].(float64) != 0 {
		t.Fatalf("apply monitored = %d %s", monitorAll.status, monitorAll.rawBody)
	}
}

func TestLibrarySearchMonitoredSearchItemAndBackfill(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	registerFakeMetadata(t, h, libraryFakeMetadata())
	moviesRoot := t.TempDir()
	seriesRoot := t.TempDir()
	moviesRootID := createLibraryRoot(t, h, s, moviesRoot, "movies")
	seriesRootID := createLibraryRoot(t, h, s, seriesRoot, "series")
	profileID := firstQualityProfileID(t, h)
	if _, _ = addTestMovie(t, h, s, moviesRootID, profileID, nil); false {
		t.Fatal("unreachable")
	}
	seriesID, _ := addTestSeries(t, h, s, seriesRootID, profileID, nil)

	invalidKinds := h.call("POST", "/api/v1/library/search-monitored", map[string]any{"kinds": []any{"movie", "nope"}}, s, nil)
	if invalidKinds.status != 400 || errCode(invalidKinds.body) != "validation_error" {
		t.Fatalf("invalid kinds = %d %s", invalidKinds.status, invalidKinds.rawBody)
	}
	emptyKinds := h.call("POST", "/api/v1/library/search-monitored", map[string]any{"kinds": []any{}}, s, nil)
	if emptyKinds.status != 400 || errCode(emptyKinds.body) != "validation_error" {
		t.Fatalf("empty kinds = %d %s", emptyKinds.status, emptyKinds.rawBody)
	}

	searched := h.call("POST", "/api/v1/library/search-monitored", map[string]any{}, s, nil)
	if searched.status != 200 {
		t.Fatalf("search monitored = %d %s", searched.status, searched.rawBody)
	}
	jobID, _ := searched.body["jobId"].(string)
	if jobID == "" || searched.body["count"].(float64) != 2 {
		t.Fatalf("search monitored response = %s", searched.rawBody)
	}
	kinds, _ := searched.body["kinds"].([]any)
	if len(kinds) != 3 || kinds[0] != "movie" || kinds[1] != "series" || kinds[2] != "anime" {
		t.Fatalf("search monitored kinds = %v", kinds)
	}
	var jobType, category, dedupeKey, payload, resources string
	var priority, timeoutMs int
	if err := h.raw.QueryRow(ctx,
		`SELECT type, category, priority, dedupe_key, payload, timeout_ms, resources FROM jobs WHERE id = ?`, jobID).
		Scan(&jobType, &category, &priority, &dedupeKey, &payload, &timeoutMs, &resources); err != nil {
		t.Fatalf("read monitored job: %v", err)
	}
	if jobType != "search.monitored" || category != "user" || priority != 8 ||
		dedupeKey != "search.monitored:anime,movie,series" || timeoutMs != 3600000 || resources != "[]" {
		t.Fatalf("monitored job = %s %s %d %s %s %d %s", jobType, category, priority, dedupeKey, payload, timeoutMs, resources)
	}
	var payloadMap map[string]any
	if err := json.Unmarshal([]byte(payload), &payloadMap); err != nil {
		t.Fatalf("monitored payload: %v", err)
	}
	stdKinds, _ := payloadMap["kinds"].([]any)
	if len(stdKinds) != 3 || stdKinds[0] != "movie" || stdKinds[1] != "series" || stdKinds[2] != "anime" {
		t.Fatalf("monitored payload = %s", payload)
	}
	// Active dedupe returns null jobId.
	dup := h.call("POST", "/api/v1/library/search-monitored", map[string]any{}, s, nil)
	if dup.status != 200 || dup.body["jobId"] != nil || dup.body["count"].(float64) != 2 {
		t.Fatalf("duplicate search monitored = %d %s", dup.status, dup.rawBody)
	}
	var auditTarget, auditDetail string
	if err := h.raw.QueryRow(ctx,
		`SELECT target, detail FROM audit_log WHERE action = 'library.search_monitored' ORDER BY at DESC, rowid DESC LIMIT 1`).
		Scan(&auditTarget, &auditDetail); err != nil {
		t.Fatalf("read search monitored audit: %v", err)
	}
	if auditTarget != "movie,series,anime" || !strings.Contains(auditDetail, `"jobId":null`) || !strings.Contains(auditDetail, `"count":2`) {
		t.Fatalf("search monitored audit = %s %s", auditTarget, auditDetail)
	}

	// Kinds-filtered search produces a distinct dedupe key.
	movieSearch := h.call("POST", "/api/v1/library/search-monitored", map[string]any{"kinds": []any{"movie"}}, s, nil)
	movieJobID, _ := movieSearch.body["jobId"].(string)
	if movieSearch.status != 200 || movieJobID == "" || movieSearch.body["count"].(float64) != 1 {
		t.Fatalf("movie search monitored = %d %s", movieSearch.status, movieSearch.rawBody)
	}
	var movieKey string
	if err := h.raw.QueryRow(ctx, `SELECT dedupe_key FROM jobs WHERE id = ?`, movieJobID).Scan(&movieKey); err != nil || movieKey != "search.monitored:movie" {
		t.Fatalf("movie monitored key = %q err=%v", movieKey, err)
	}

	// POST /library/:id/search enqueues search.item with payload-scoped dedupe.
	scoped := h.call("POST", "/api/v1/library/"+seriesID+"/search", map[string]any{
		"season": 1, "episode": 2, "scope": "episode",
	}, s, nil)
	scopedJobID, _ := scoped.body["jobId"].(string)
	if scoped.status != 200 || scopedJobID == "" {
		t.Fatalf("search item = %d %s", scoped.status, scoped.rawBody)
	}
	var scopedDedupe, scopedPayload string
	if err := h.raw.QueryRow(ctx, `SELECT dedupe_key, payload FROM jobs WHERE id = ?`, scopedJobID).Scan(&scopedDedupe, &scopedPayload); err != nil {
		t.Fatalf("read search item job: %v", err)
	}
	if scopedDedupe != "search:"+seriesID+":episode:1:2" {
		t.Fatalf("search item dedupe = %q", scopedDedupe)
	}
	var scopedMap map[string]any
	if err := json.Unmarshal([]byte(scopedPayload), &scopedMap); err != nil ||
		scopedMap["itemId"] != seriesID || scopedMap["season"].(float64) != 1 ||
		scopedMap["episode"].(float64) != 2 || scopedMap["scope"] != "episode" {
		t.Fatalf("search item payload = %s err=%v", scopedPayload, err)
	}
	scopedDup := h.call("POST", "/api/v1/library/"+seriesID+"/search", map[string]any{
		"season": 1, "episode": 2, "scope": "episode",
	}, s, nil)
	if scopedDup.status != 200 || scopedDup.body["jobId"] != nil {
		t.Fatalf("duplicate search item = %d %s", scopedDup.status, scopedDup.rawBody)
	}

	seasonNeeds := h.call("POST", "/api/v1/library/"+seriesID+"/search", map[string]any{"scope": "season"}, s, nil)
	if seasonNeeds.status != 200 || seasonNeeds.body["error"] != "Season scope needs a season number" {
		t.Fatalf("season scope error = %d %s", seasonNeeds.status, seasonNeeds.rawBody)
	}
	episodeNeeds := h.call("POST", "/api/v1/library/"+seriesID+"/search", map[string]any{"scope": "episode", "season": 1}, s, nil)
	if episodeNeeds.status != 200 || episodeNeeds.body["error"] != "Episode scope needs a season and episode number" {
		t.Fatalf("episode scope error = %d %s", episodeNeeds.status, episodeNeeds.rawBody)
	}
	badScope := h.call("POST", "/api/v1/library/"+seriesID+"/search", map[string]any{"scope": "nope"}, s, nil)
	if badScope.status != 400 || errCode(badScope.body) != "validation_error" {
		t.Fatalf("bad scope = %d %s", badScope.status, badScope.rawBody)
	}

	// Backfill jobs require admin, carry job definitions, and dedupe where defined.
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "worker", Password: "password123", Role: auth.RoleUser}); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	worker := loginAs(t, h, "worker", "password123")
	denied := h.call("POST", "/api/v1/library/backfill-details", map[string]any{}, worker, nil)
	if denied.status != 403 || errCode(denied.body) != "forbidden" {
		t.Fatalf("non-admin backfill = %d %s", denied.status, denied.rawBody)
	}

	assertBackfill := func(path, wantType string, wantTimeout int, wantDedupe bool, secondSame bool) {
		t.Helper()
		first := h.call("POST", path, map[string]any{}, s, nil)
		if first.status != 200 {
			t.Fatalf("%s = %d %s", path, first.status, first.rawBody)
		}
		firstID, _ := first.body["jobId"].(string)
		if firstID == "" {
			t.Fatalf("%s jobId missing: %s", path, first.rawBody)
		}
		var typ, category, key, payload, resources string
		var priority, timeout int
		if err := h.raw.QueryRow(ctx,
			`SELECT type, category, priority, COALESCE(dedupe_key, ''), payload, timeout_ms, resources FROM jobs WHERE id = ?`, firstID).
			Scan(&typ, &category, &priority, &key, &payload, &timeout, &resources); err != nil {
			t.Fatalf("read %s job: %v", path, err)
		}
		if typ != wantType || category != "user" || priority != 8 || timeout != wantTimeout || payload != "{}" || resources != "[]" {
			t.Fatalf("%s job = %s %s %d %q %s %d %s", path, typ, category, priority, key, payload, timeout, resources)
		}
		if wantDedupe && key == "" {
			t.Fatalf("%s missing dedupe key", path)
		}
		if !wantDedupe && key != "" {
			t.Fatalf("%s unexpected dedupe key %q", path, key)
		}
		second := h.call("POST", path, map[string]any{}, s, nil)
		if second.status != 200 {
			t.Fatalf("%s second = %d %s", path, second.status, second.rawBody)
		}
		secondID, _ := second.body["jobId"].(string)
		if wantDedupe {
			if secondID != "" {
				t.Fatalf("%s second call should be deduped: %s", path, second.rawBody)
			}
		} else if secondID == "" {
			t.Fatalf("%s second call should enqueue a new job: %s", path, second.rawBody)
		}
	}
	assertBackfill("/api/v1/library/backfill-release-dates", "metadata.movie_release_dates", 3600000, true, false)
	assertBackfill("/api/v1/library/backfill-air-times", "metadata.series_air_times", 3600000, true, false)
	assertBackfill("/api/v1/library/backfill-ratings", "metadata.external_ratings", 10800000, false, false)
	assertBackfill("/api/v1/library/backfill-details", "metadata.backfill_details", 21600000, false, false)

	// Empty library: search-monitored returns null jobId without enqueueing.
	h2 := newHarness(t)
	s2 := h2.setupAdmin()
	emptyRes := h2.call("POST", "/api/v1/library/search-monitored", map[string]any{}, s2, nil)
	if emptyRes.status != 200 || emptyRes.body["jobId"] != nil || emptyRes.body["count"].(float64) != 0 {
		t.Fatalf("empty search monitored = %d %s", emptyRes.status, emptyRes.rawBody)
	}
}

func TestLibraryVersionsDeletePurgeAndRBAC(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	registerFakeMetadata(t, h, libraryFakeMetadata())
	moviesRoot := t.TempDir()
	seriesRoot := t.TempDir()
	moviesRootID := createLibraryRoot(t, h, s, moviesRoot, "movies")
	seriesRootID := createLibraryRoot(t, h, s, seriesRoot, "series")
	profileID := firstQualityProfileID(t, h)
	movieID, _ := addTestMovie(t, h, s, moviesRootID, profileID, nil)
	seriesID, _ := addTestSeries(t, h, s, seriesRootID, profileID, nil)

	// Version creation trims names, defaults profiles, and validates.
	v1Res := h.call("POST", "/api/v1/library/"+movieID+"/versions", map[string]any{"name": "  Theatrical  "}, s, nil)
	if v1Res.status != 200 {
		t.Fatalf("add version = %d %s", v1Res.status, v1Res.rawBody)
	}
	v1 := v1Res.body
	if v1["name"] != "Theatrical" || v1["kind"] != "edition" || v1["itemId"] != movieID ||
		v1["qualityProfileId"] != profileID || v1["releaseProfileId"] != nil ||
		v1["monitored"] != true || v1["isPreferred"] != false || v1["createdAt"] == nil {
		t.Fatalf("created version = %s", v1Res.rawBody)
	}
	v1ID, _ := v1["id"].(string)
	v2Res := h.call("POST", "/api/v1/library/"+movieID+"/versions", map[string]any{
		"name": "Extended", "qualityProfileId": "q2", "monitored": false,
	}, s, nil)
	if v2Res.status != 200 || v2Res.body["qualityProfileId"] != "q2" || v2Res.body["monitored"] != false {
		t.Fatalf("second version = %d %s", v2Res.status, v2Res.rawBody)
	}
	v2ID, _ := v2Res.body["id"].(string)
	emptyName := h.call("POST", "/api/v1/library/"+movieID+"/versions", map[string]any{"name": ""}, s, nil)
	if emptyName.status != 400 || errCode(emptyName.body) != "validation_error" {
		t.Fatalf("empty version name = %d %s", emptyName.status, emptyName.rawBody)
	}
	spaceName := h.call("POST", "/api/v1/library/"+movieID+"/versions", map[string]any{"name": "   "}, s, nil)
	if spaceName.status != 400 || errMessage(spaceName.body) != "Version name is required" {
		t.Fatalf("spaces version name = %d %s", spaceName.status, spaceName.rawBody)
	}
	if missing := h.call("POST", "/api/v1/library/nope/versions", map[string]any{"name": "X"}, s, nil); missing.status != 404 {
		t.Fatalf("version for missing item = %d %s", missing.status, missing.rawBody)
	}

	versionFile := filepath.Join(moviesRoot, "Fight Club (1999)", "Extended.avi")
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, version_id, status, added_at, last_seen_at)
		 VALUES ('mf-version', ?, 4321, 1, ?, ?, 'available', 1, 1)`, versionFile, movieID, v2ID); err != nil {
		t.Fatalf("insert version file: %v", err)
	}
	updatedVersion := h.call("PATCH", "/api/v1/versions/"+v2ID, map[string]any{
		"monitored": true, "qualityProfileId": nil, "isPreferred": true,
	}, s, nil)
	if updatedVersion.status != 200 || updatedVersion.body["monitored"] != true ||
		updatedVersion.body["qualityProfileId"] != nil || updatedVersion.body["isPreferred"] != true {
		t.Fatalf("update version = %d %s", updatedVersion.status, updatedVersion.rawBody)
	}
	if missing := h.call("PATCH", "/api/v1/versions/nope", map[string]any{"monitored": true}, s, nil); missing.status != 404 || errMessage(missing.body) != "Version not found" {
		t.Fatalf("update missing version = %d %s", missing.status, missing.rawBody)
	}
	versions := h.call("GET", "/api/v1/library/"+movieID+"/versions", nil, s, nil)
	versionRows, _ := versions.body2()
	if len(versionRows) != 2 {
		t.Fatalf("versions = %s", versions.rawBody)
	}
	versionByID := map[string]map[string]any{}
	for _, row := range versionRows {
		entry, _ := row.(map[string]any)
		entryID, _ := entry["id"].(string)
		versionByID[entryID] = entry
	}
	v1Row := versionByID[v1ID]
	v2Row := versionByID[v2ID]
	if v1Row == nil || v1Row["isPreferred"] != false || v1Row["hasFile"] != false ||
		v2Row == nil || v2Row["isPreferred"] != true || v2Row["hasFile"] != true ||
		v2Row["filePath"] != versionFile || v2Row["size"].(float64) != 4321 {
		t.Fatalf("versions listed = %s", versions.rawBody)
	}
	deleteVersion := h.call("DELETE", "/api/v1/versions/"+v2ID, nil, s, nil)
	if deleteVersion.status != 200 || deleteVersion.body["ok"] != true {
		t.Fatalf("delete version = %d %s", deleteVersion.status, deleteVersion.rawBody)
	}
	var versionIDValue *string
	if err := h.raw.QueryRow(ctx, `SELECT version_id FROM media_files WHERE id = 'mf-version'`).Scan(&versionIDValue); err != nil || versionIDValue != nil {
		t.Fatalf("media file version after delete = %v err=%v", versionIDValue, err)
	}
	afterDelete := h.call("GET", "/api/v1/library/"+movieID+"/versions", nil, s, nil)
	afterRows, _ := afterDelete.body2()
	if len(afterRows) != 1 || afterRows[0].(map[string]any)["id"] != v1ID {
		t.Fatalf("versions after delete = %s", afterDelete.rawBody)
	}

	// Purge titles queues media.clean_titles for mkv files only.
	purgePath := filepath.Join(moviesRoot, "Fight Club (1999)", "Fight Club.mkv")
	ignoredPath := filepath.Join(moviesRoot, "Fight Club (1999)", "sample.mp4")
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at)
		 VALUES ('mf-purge', ?, 1000, 1, ?, 'available', 1, 1), ('mf-ignored', ?, 100, 1, ?, 'available', 1, 1)`,
		purgePath, movieID, ignoredPath, movieID); err != nil {
		t.Fatalf("insert purge media files: %v", err)
	}
	purge := h.call("POST", "/api/v1/library/"+movieID+"/purge-titles", nil, s, nil)
	if purge.status != 200 || purge.body["queued"] != true || purge.body["files"].(float64) != 1 {
		t.Fatalf("purge titles = %d %s", purge.status, purge.rawBody)
	}
	purgeJobID, _ := purge.body["jobId"].(string)
	var purgeType, purgeCategory, purgeDedupe, purgePayload, purgeResources string
	var purgePriority, purgeTimeout int
	if err := h.raw.QueryRow(ctx,
		`SELECT type, category, priority, dedupe_key, payload, timeout_ms, resources FROM jobs WHERE id = ?`, purgeJobID).
		Scan(&purgeType, &purgeCategory, &purgePriority, &purgeDedupe, &purgePayload, &purgeTimeout, &purgeResources); err != nil {
		t.Fatalf("read purge job: %v", err)
	}
	sum := sha1.Sum([]byte(purgePath))
	wantDedupe := "clean:" + hex.EncodeToString(sum[:])
	if purgeType != "media.clean_titles" || purgeCategory != "user" || purgePriority != 8 ||
		purgeDedupe != wantDedupe || purgeTimeout != 21600000 || purgeResources != `["disk_io"]` {
		t.Fatalf("purge job = %s %s %d %s %s %d %s", purgeType, purgeCategory, purgePriority, purgeDedupe, purgePayload, purgeTimeout, purgeResources)
	}
	var purgeMap map[string]any
	if err := json.Unmarshal([]byte(purgePayload), &purgeMap); err != nil || purgeMap["itemId"] != movieID || purgeMap["source"] != "manual" {
		t.Fatalf("purge payload = %s err=%v", purgePayload, err)
	}
	purgePaths, _ := purgeMap["paths"].([]any)
	if len(purgePaths) != 1 || purgePaths[0] != purgePath {
		t.Fatalf("purge paths = %v", purgePaths)
	}
	var auditTarget, auditDetail string
	if err := h.raw.QueryRow(ctx, `SELECT target, detail FROM audit_log WHERE action = 'library.purge_titles'`).Scan(&auditTarget, &auditDetail); err != nil {
		t.Fatalf("read purge audit: %v", err)
	}
	if auditTarget != movieID || !strings.Contains(auditDetail, `"files":1`) || !strings.Contains(auditDetail, `"jobId":"`+purgeJobID+`"`) {
		t.Fatalf("purge audit = %s %s", auditTarget, auditDetail)
	}
	purgeAgain := h.call("POST", "/api/v1/library/"+movieID+"/purge-titles", nil, s, nil)
	if purgeAgain.status != 200 || purgeAgain.body["jobId"] != nil || purgeAgain.body["queued"] != false || purgeAgain.body["files"].(float64) != 1 {
		t.Fatalf("second purge = %d %s", purgeAgain.status, purgeAgain.rawBody)
	}

	// DELETE without deleteFiles detaches media files and returns empty arrays.
	delMovie := h.call("DELETE", "/api/v1/library/"+movieID, nil, s, nil)
	if delMovie.status != 200 {
		t.Fatalf("delete movie = %d %s", delMovie.status, delMovie.rawBody)
	}
	deletedFiles, _ := delMovie.body["deletedFiles"].([]any)
	deletedFolders, _ := delMovie.body["deletedFolders"].([]any)
	if len(deletedFiles) != 0 || len(deletedFolders) != 0 {
		t.Fatalf("delete without files = %s", delMovie.rawBody)
	}
	var remainingItem *string
	if err := h.raw.QueryRow(ctx, `SELECT item_id FROM media_files WHERE id = 'mf-purge'`).Scan(&remainingItem); err != nil || remainingItem != nil {
		t.Fatalf("media file after detach = %v err=%v", remainingItem, err)
	}
	var fileStatus string
	if err := h.raw.QueryRow(ctx, `SELECT status FROM media_files WHERE id = 'mf-purge'`).Scan(&fileStatus); err != nil || fileStatus != "unmapped" {
		t.Fatalf("media file status after detach = %q err=%v", fileStatus, err)
	}
	if again := h.call("DELETE", "/api/v1/library/"+movieID, nil, s, nil); again.status != 404 || errMessage(again.body) != "Library item not found" {
		t.Fatalf("delete missing item = %d %s", again.status, again.rawBody)
	}
	if badQuery := h.call("DELETE", "/api/v1/library/"+seriesID+"?deleteFiles=banana", nil, s, nil); badQuery.status != 400 || errCode(badQuery.body) != "validation_error" {
		t.Fatalf("bad deleteFiles query = %d %s", badQuery.status, badQuery.rawBody)
	}

	// deleteFiles requires admin.
	showFolder := filepath.Join(seriesRoot, "Breaking Bad (2008)")
	seasonFolder := filepath.Join(showFolder, "Season 01")
	if err := os.MkdirAll(seasonFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	seriesFile := filepath.Join(seasonFolder, "episode.mkv")
	if err := os.WriteFile(seriesFile, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at)
		 VALUES ('mf-series', ?, 1000, 1, ?, 'available', 1, 1)`, seriesFile, seriesID); err != nil {
		t.Fatalf("insert series file: %v", err)
	}
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "worker", Password: "password123", Role: auth.RoleUser}); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	worker := loginAs(t, h, "worker", "password123")
	denied := h.call("DELETE", "/api/v1/library/"+seriesID+"?deleteFiles=true", nil, worker, nil)
	if denied.status != 403 || errCode(denied.body) != "forbidden" {
		t.Fatalf("non-admin delete files = %d %s", denied.status, denied.rawBody)
	}
	delSeries := h.call("DELETE", "/api/v1/library/"+seriesID+"?deleteFiles=true", nil, s, nil)
	if delSeries.status != 200 {
		t.Fatalf("delete series with files = %d %s", delSeries.status, delSeries.rawBody)
	}
	delFiles, _ := delSeries.body["deletedFiles"].([]any)
	delFolders, _ := delSeries.body["deletedFolders"].([]any)
	if len(delFiles) != 1 || delFiles[0] != seriesFile || len(delFolders) != 1 || delFolders[0] != showFolder {
		t.Fatalf("delete with files = %s", delSeries.rawBody)
	}
	if _, err := os.Stat(seriesFile); !os.IsNotExist(err) {
		t.Fatalf("series file still exists: %v", err)
	}
	var historyReason, historyPath string
	if err := h.raw.QueryRow(ctx, `SELECT from_path, reason FROM file_history WHERE action = 'deleted'`).Scan(&historyPath, &historyReason); err != nil {
		t.Fatalf("read file history: %v", err)
	}
	if historyPath != seriesFile || historyReason != "Item Breaking Bad removed with files" {
		t.Fatalf("file history = %s %s", historyPath, historyReason)
	}
	if err := h.raw.QueryRow(ctx, `SELECT target, detail FROM audit_log WHERE action = 'library.delete' ORDER BY at DESC, rowid DESC LIMIT 1`).Scan(&auditTarget, &auditDetail); err != nil {
		t.Fatalf("read delete audit: %v", err)
	}
	if auditTarget != seriesID || !strings.Contains(auditDetail, `"deleteFiles":"true"`) || !strings.Contains(auditDetail, `"deletedFiles":1`) {
		t.Fatalf("delete audit = %s %s", auditTarget, auditDetail)
	}
}

func TestLibraryFolderPlanAndCreate(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	registerFakeMetadata(t, h, libraryFakeMetadata())
	moviesRoot := t.TempDir()
	seriesRoot := t.TempDir()
	moviesRootID := createLibraryRoot(t, h, s, moviesRoot, "movies")
	seriesRootID := createLibraryRoot(t, h, s, seriesRoot, "series")
	profileID := firstQualityProfileID(t, h)
	movieID, _ := addTestMovie(t, h, s, moviesRootID, profileID, nil)
	seriesID, _ := addTestSeries(t, h, s, seriesRootID, profileID, nil)

	plannedMovieFolder := filepath.Join(moviesRoot, "Fight Club (1999) [tmdbid-550]")
	getFolder := h.call("GET", "/api/v1/library/"+movieID+"/folder", nil, s, nil)
	if getFolder.status != 200 || getFolder.body["path"] != plannedMovieFolder ||
		getFolder.body["relativePath"] != "Fight Club (1999) [tmdbid-550]" || getFolder.body["exists"] != false {
		t.Fatalf("movie folder plan = %d %s", getFolder.status, getFolder.rawBody)
	}

	// A file at the expected folder path is rejected.
	if err := os.MkdirAll(filepath.Dir(plannedMovieFolder), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(plannedMovieFolder, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	fileConflict := h.call("GET", "/api/v1/library/"+movieID+"/folder", nil, s, nil)
	if fileConflict.status != 400 || errMessage(fileConflict.body) != "A file already exists at the expected folder path" {
		t.Fatalf("folder file conflict = %d %s", fileConflict.status, fileConflict.rawBody)
	}
	if err := os.Remove(plannedMovieFolder); err != nil {
		t.Fatal(err)
	}

	createMovieFolder := h.call("POST", "/api/v1/library/"+movieID+"/folder", nil, s, nil)
	if createMovieFolder.status != 200 || createMovieFolder.body["path"] != plannedMovieFolder ||
		createMovieFolder.body["exists"] != true || createMovieFolder.body["created"] != true {
		t.Fatalf("create movie folder = %d %s", createMovieFolder.status, createMovieFolder.rawBody)
	}
	if info, err := os.Stat(plannedMovieFolder); err != nil || !info.IsDir() {
		t.Fatalf("movie folder not created: %v", err)
	}
	createAgain := h.call("POST", "/api/v1/library/"+movieID+"/folder", nil, s, nil)
	if createAgain.status != 200 || createAgain.body["created"] != false || createAgain.body["exists"] != true {
		t.Fatalf("create existing folder = %d %s", createAgain.status, createAgain.rawBody)
	}

	seriesFolderPlan := h.call("GET", "/api/v1/library/"+seriesID+"/folder", nil, s, nil)
	plannedSeriesFolder := filepath.Join(seriesRoot, "Breaking Bad (2008) [tvdbid-81189]")
	if seriesFolderPlan.status != 200 || seriesFolderPlan.body["path"] != plannedSeriesFolder ||
		seriesFolderPlan.body["relativePath"] != "Breaking Bad (2008) [tvdbid-81189]" || seriesFolderPlan.body["exists"] != false {
		t.Fatalf("series folder plan = %d %s", seriesFolderPlan.status, seriesFolderPlan.rawBody)
	}

	// Existing media files determine the folder instead of the naming preset.
	customMovieFolder := filepath.Join(moviesRoot, "Custom Movie")
	if err := os.MkdirAll(customMovieFolder, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at)
		 VALUES ('mf-folder-movie', ?, 500, 1, ?, 'available', 1, 1)`,
		filepath.Join(customMovieFolder, "movie.mkv"), movieID); err != nil {
		t.Fatalf("insert movie folder file: %v", err)
	}
	movieExisting := h.call("GET", "/api/v1/library/"+movieID+"/folder", nil, s, nil)
	if movieExisting.status != 200 || movieExisting.body["path"] != customMovieFolder ||
		movieExisting.body["relativePath"] != "Custom Movie" || movieExisting.body["exists"] != true {
		t.Fatalf("movie folder existing = %d %s", movieExisting.status, movieExisting.rawBody)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at)
		 VALUES ('mf-folder-series', ?, 500, 1, ?, 'available', 1, 1)`,
		filepath.Join(seriesRoot, "Show Alt", "Season 01", "ep.mkv"), seriesID); err != nil {
		t.Fatalf("insert series folder file: %v", err)
	}
	seriesExisting := h.call("GET", "/api/v1/library/"+seriesID+"/folder", nil, s, nil)
	if seriesExisting.status != 200 || seriesExisting.body["path"] != filepath.Join(seriesRoot, "Show Alt") ||
		seriesExisting.body["relativePath"] != "Show Alt" {
		t.Fatalf("series folder existing = %d %s", seriesExisting.status, seriesExisting.rawBody)
	}

	// Non-admin users cannot read or create folders.
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "worker", Password: "password123", Role: auth.RoleUser}); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	worker := loginAs(t, h, "worker", "password123")
	if denied := h.call("GET", "/api/v1/library/"+movieID+"/folder", nil, worker, nil); denied.status != 403 {
		t.Fatalf("non-admin get folder = %d %s", denied.status, denied.rawBody)
	}
	if denied := h.call("POST", "/api/v1/library/"+movieID+"/folder", nil, worker, nil); denied.status != 403 {
		t.Fatalf("non-admin create folder = %d %s", denied.status, denied.rawBody)
	}
	if missing := h.call("GET", "/api/v1/library/nope/folder", nil, s, nil); missing.status != 404 {
		t.Fatalf("missing item folder = %d %s", missing.status, missing.rawBody)
	}

	// Items without a root folder are rejected.
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, root_folder_id, added_at, updated_at)
		 VALUES ('no-root', 'movie', 'No Root', 'no root', 'released', 1, NULL, 1, 1)`); err != nil {
		t.Fatalf("insert no-root item: %v", err)
	}
	noRoot := h.call("GET", "/api/v1/library/no-root/folder", nil, s, nil)
	if noRoot.status != 400 || errMessage(noRoot.body) != "This item has no root folder" {
		t.Fatalf("no root folder = %d %s", noRoot.status, noRoot.rawBody)
	}

	// Empty naming templates are rejected (requires no existing media files).
	if _, err := h.raw.Exec(ctx, `DELETE FROM media_files WHERE item_id = ?`, movieID); err != nil {
		t.Fatalf("delete movie media files: %v", err)
	}
	if _, err := h.raw.Exec(ctx, `UPDATE naming_configs SET movie_folder = '' WHERE preset = 'plex'`); err != nil {
		t.Fatalf("empty naming template: %v", err)
	}
	emptyPlan := h.call("GET", "/api/v1/library/"+movieID+"/folder", nil, s, nil)
	if emptyPlan.status != 400 || errMessage(emptyPlan.body) != "The root folder's naming preset produced an empty folder name" {
		t.Fatalf("empty folder plan = %d %s", emptyPlan.status, emptyPlan.rawBody)
	}
	if _, err := h.raw.Exec(ctx, `UPDATE naming_configs SET movie_folder = '{Movie Title} ({Release Year}) {TmdbTag}' WHERE preset = 'plex'`); err != nil {
		t.Fatalf("restore naming template: %v", err)
	}

	// Deleted root folders are reported.
	if _, err := h.raw.Exec(ctx, `DELETE FROM root_folders WHERE id = ?`, moviesRootID); err != nil {
		t.Fatalf("delete root folder: %v", err)
	}
	goneRoot := h.call("GET", "/api/v1/library/"+movieID+"/folder", nil, s, nil)
	if goneRoot.status != 400 || errMessage(goneRoot.body) != "The item's root folder no longer exists" {
		t.Fatalf("gone root folder = %d %s", goneRoot.status, goneRoot.rawBody)
	}
}

func TestLibraryAddValidationMetadataAndModuleGate(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	moviesRoot := t.TempDir()
	rootID := createLibraryRoot(t, h, s, moviesRoot, "movies")
	profileID := firstQualityProfileID(t, h)

	// No fake provider returns metadata, so adds fail with not found.
	registerFakeMetadata(t, h, &fakeMetaProvider{})
	notFound := h.call("POST", "/api/v1/library", map[string]any{
		"kind": "movie", "tmdbId": 1, "rootFolderId": rootID, "qualityProfileId": profileID,
	}, s, nil)
	if notFound.status != 404 || errCode(notFound.body) != "not_found" || errMessage(notFound.body) != "Metadata for this item not found" {
		t.Fatalf("missing metadata = %d %s", notFound.status, notFound.rawBody)
	}
	badKind := h.call("POST", "/api/v1/library", map[string]any{
		"kind": "documentary", "rootFolderId": rootID, "qualityProfileId": profileID,
	}, s, nil)
	if badKind.status != 400 || errCode(badKind.body) != "validation_error" {
		t.Fatalf("bad kind = %d %s", badKind.status, badKind.rawBody)
	}
	missingFields := h.call("POST", "/api/v1/library", map[string]any{"kind": "movie"}, s, nil)
	if missingFields.status != 400 || errCode(missingFields.body) != "validation_error" {
		t.Fatalf("missing fields = %d %s", missingFields.status, missingFields.rawBody)
	}

	// Anime module disabled blocks anime adds with the Node message.
	hAnime := newHarnessWithOverrides(t, map[string]bool{"music": true, "music-server": true, "anime": false})
	sAnime := hAnime.setupAdmin()
	registerFakeMetadata(t, hAnime, libraryFakeMetadata())
	animeRoot := t.TempDir()
	animeRootID := createLibraryRoot(t, hAnime, sAnime, animeRoot, "mixed")
	animeProfile := firstQualityProfileID(t, hAnime)
	disabled := hAnime.call("POST", "/api/v1/library", map[string]any{
		"kind": "anime", "tmdbId": 1, "rootFolderId": animeRootID, "qualityProfileId": animeProfile,
	}, sAnime, nil)
	if disabled.status != 400 || errMessage(disabled.body) != "The anime module is not enabled in this deployment" {
		t.Fatalf("disabled anime add = %d %s", disabled.status, disabled.rawBody)
	}
	disabledMonitor := hAnime.call("POST", "/api/v1/library/monitoring", map[string]any{"kind": "anime", "monitored": true}, sAnime, nil)
	if disabledMonitor.status != 400 || errMessage(disabledMonitor.body) != "The anime module is not enabled in this deployment" {
		t.Fatalf("disabled anime monitoring = %d %s", disabledMonitor.status, disabledMonitor.rawBody)
	}

	// Wrong root category is rejected after metadata resolves.
	registerFakeMetadata(t, h, libraryFakeMetadata())
	seriesRoot := t.TempDir()
	seriesRootID := createLibraryRoot(t, h, s, seriesRoot, "series")
	if _, err := h.raw.Exec(ctx, `DELETE FROM metadata_cache`); err != nil {
		t.Fatalf("clear metadata cache: %v", err)
	}
	wrongRoot := h.call("POST", "/api/v1/library", map[string]any{
		"kind": "movie", "tmdbId": 550, "rootFolderId": seriesRootID, "qualityProfileId": profileID,
	}, s, nil)
	if wrongRoot.status != 400 || errMessage(wrongRoot.body) != `"`+seriesRoot+`" is set up for series; choose a movies root folder for movie items` {
		t.Fatalf("wrong root = %d %s", wrongRoot.status, wrongRoot.rawBody)
	}

	// Purging an item without mkv files returns an empty result.
	movieID, _ := addTestMovie(t, h, s, rootID, profileID, nil)
	noFiles := h.call("POST", "/api/v1/library/"+movieID+"/purge-titles", nil, s, nil)
	if noFiles.status != 200 || noFiles.body["jobId"] != nil || noFiles.body["queued"] != false || noFiles.body["files"].(float64) != 0 {
		t.Fatalf("purge no files = %d %s", noFiles.status, noFiles.rawBody)
	}
}
