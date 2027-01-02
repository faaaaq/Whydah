package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestTranscodeBulkAndItemRoutes(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	profileRes := h.call("POST", "/api/v1/config/transcode-profiles", map[string]any{
		"name": "1080p H.264", "videoCodec": "h264", "resolution": "1080p", "rateControl": "quality",
		"quality": 20, "videoBitrateKbps": nil, "preset": "medium", "audioMode": "copy",
		"audioBitrateKbps": nil, "hardware": "auto",
	}, s, nil)
	if profileRes.status != 200 {
		t.Fatalf("create profile = %d %s", profileRes.status, profileRes.rawBody)
	}
	profileID, _ := profileRes.body["id"].(string)
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, images, tags, genres, studios, transcode_profile_id, added_at, updated_at) VALUES
		 ('tc-series', 'series', 'TC Show', 'tc show', 'released', 1, '[]', '[]', '[]', '[]', ?, 1, 1),
		 ('tc-movie', 'movie', 'TC Film', 'tc film', 'released', 1, '[]', '[]', '[]', '[]', ?, 1, 1),
		 ('tc-noprofile', 'movie', 'No Profile', 'no profile', 'released', 1, '[]', '[]', '[]', '[]', NULL, 1, 1)`,
		profileID, profileID); err != nil {
		t.Fatalf("insert items: %v", err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at, parsed_release, parsed_season, parsed_episode) VALUES
		 ('mf-s1', '/tv/TC Show/Season 02/TC Show - S02E03.mkv', 100, 1, 'tc-series', 'ok', 1, 1, '{"season":2,"episodes":[3]}', 2, 3),
		 ('mf-s2', '/tv/TC Show/Season 02/TC Show - S02E04.mkv', 100, 1, 'tc-series', 'ok', 1, 1, '{"season":2,"episodes":[4]}', 2, 4),
		 ('mf-s3', '/tv/TC Show/Season 02/TC Show - S02E05.txt', 100, 1, 'tc-series', 'ok', 1, 1, NULL, 2, 5),
		 ('mf-m1', '/movies/TC Film.mp4', 100, 1, 'tc-movie', 'ok', 1, 1, NULL, NULL, NULL)`); err != nil {
		t.Fatalf("insert files: %v", err)
	}

	// Missing ids and empty ids.
	bad := h.call("POST", "/api/v1/library/transcode", map[string]any{}, s, nil)
	if bad.status != 400 || errCode(bad.body) != "validation_error" {
		t.Fatalf("missing ids = %d %s", bad.status, bad.rawBody)
	}
	empty := h.call("POST", "/api/v1/library/transcode", map[string]any{"ids": []any{}}, s, nil)
	if empty.status != 200 || empty.body["items"].(float64) != 0 || empty.body["queued"].(float64) != 0 {
		t.Fatalf("empty ids = %d %s", empty.status, empty.rawBody)
	}
	badItem := h.call("POST", "/api/v1/library/transcode", map[string]any{"ids": []any{""}}, s, nil)
	if badItem.status != 400 || errCode(badItem.body) != "validation_error" {
		t.Fatalf("blank id = %d %s", badItem.status, badItem.rawBody)
	}

	// Item transcode scope validation and queueing.
	seasonNeeds := h.call("POST", "/api/v1/library/tc-movie/transcode", map[string]any{"scope": "season"}, s, nil)
	if seasonNeeds.status != 400 || errCode(seasonNeeds.body) != "validation_error" || !strings.Contains(string(seasonNeeds.rawBody), "Season scope needs a season number") {
		t.Fatalf("season scope = %d %s", seasonNeeds.status, seasonNeeds.rawBody)
	}
	movieSeason := h.call("POST", "/api/v1/library/tc-movie/transcode", map[string]any{"scope": "episode", "season": 1, "episode": 1}, s, nil)
	if movieSeason.status != 400 || errMessage(movieSeason.body) != "Movies are transcoded as a whole item" {
		t.Fatalf("movie scope = %d %s", movieSeason.status, movieSeason.rawBody)
	}
	noProfile := h.call("POST", "/api/v1/library/tc-noprofile/transcode", map[string]any{}, s, nil)
	if noProfile.status != 400 || errMessage(noProfile.body) != "Set a transcode profile on this item first" {
		t.Fatalf("no profile = %d %s", noProfile.status, noProfile.rawBody)
	}
	episode := h.call("POST", "/api/v1/library/tc-series/transcode", map[string]any{"scope": "episode", "season": 2, "episode": 4}, s, nil)
	if episode.status != 200 || episode.body["queued"] != true || episode.body["files"].(float64) != 1 ||
		episode.body["profile"] != "1080p H.264" || episode.body["scope"] != "S02E04" || episode.body["jobId"] == nil {
		t.Fatalf("episode transcode = %d %s", episode.status, episode.rawBody)
	}
	jobID, _ := episode.body["jobId"].(string)
	var jobType, jobCategory, jobDedupe, jobPayload, jobResources string
	var jobPriority, jobMaxAttempts, jobTimeout int
	if err := h.raw.QueryRow(ctx,
		`SELECT type, category, priority, dedupe_key, payload, max_attempts, timeout_ms, resources FROM jobs WHERE id = ?`, jobID).
		Scan(&jobType, &jobCategory, &jobPriority, &jobDedupe, &jobPayload, &jobMaxAttempts, &jobTimeout, &jobResources); err != nil {
		t.Fatalf("read transcode job: %v", err)
	}
	var jobPayloadMap map[string]any
	if err := json.Unmarshal([]byte(jobPayload), &jobPayloadMap); err != nil {
		t.Fatalf("decode payload: %v", err)
	}
	fileIDs, _ := jobPayloadMap["fileIds"].([]any)
	if jobType != "transcode.item" || jobCategory != "user" || jobPriority != 8 ||
		jobDedupe != "transcode:item:tc-series" || jobMaxAttempts != 1 || jobTimeout != 604800000 ||
		jobResources != `["transcode"]` || jobPayloadMap["scopeLabel"] != "S02E04" || len(fileIDs) != 1 || fileIDs[0] != "mf-s2" {
		t.Fatalf("transcode job = %s %s %d %s %s %d %d %s", jobType, jobCategory, jobPriority, jobDedupe, jobPayload, jobMaxAttempts, jobTimeout, jobResources)
	}
	if _, err := h.raw.Exec(ctx, `DELETE FROM jobs WHERE type = 'transcode.item'`); err != nil {
		t.Fatalf("clear jobs: %v", err)
	}

	// Bulk transcode deduplicates ids and skips missing profiles/files.
	bulk := h.call("POST", "/api/v1/library/transcode", map[string]any{
		"ids": []any{"tc-series", "tc-series", "tc-movie", "tc-noprofile"},
	}, s, nil)
	if bulk.status != 200 || bulk.body["items"].(float64) != 3 || bulk.body["queued"].(float64) != 2 ||
		bulk.body["alreadyQueued"].(float64) != 0 || bulk.body["skippedNoProfile"].(float64) != 1 ||
		bulk.body["skippedNoFiles"].(float64) != 0 || bulk.body["files"].(float64) != 3 {
		t.Fatalf("bulk transcode = %d %s", bulk.status, bulk.rawBody)
	}
	var jobCount int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM jobs WHERE type = 'transcode.item'`).Scan(&jobCount); err != nil || jobCount != 2 {
		t.Fatalf("transcode jobs = %d err=%v", jobCount, err)
	}
	again := h.call("POST", "/api/v1/library/transcode", map[string]any{
		"ids": []any{"tc-series", "tc-movie", "tc-noprofile"},
	}, s, nil)
	if again.status != 200 || again.body["queued"].(float64) != 0 || again.body["alreadyQueued"].(float64) != 2 ||
		again.body["files"].(float64) != 0 {
		t.Fatalf("bulk transcode again = %d %s", again.status, again.rawBody)
	}
	var activityCount int
	var activityMessage string
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*), MIN(message) FROM activity WHERE title = 'Transcode queued for selected items'`).Scan(&activityCount, &activityMessage); err != nil ||
		activityCount != 1 || activityMessage != "2 items · 3 files queued · 1 without a profile skipped" {
		t.Fatalf("transcode activity = %d %q err=%v", activityCount, activityMessage, err)
	}
	// Item route with no matching files returns a null job id but still reports profile and scope.
	noFiles := h.call("POST", "/api/v1/library/tc-series/transcode", map[string]any{"scope": "season", "season": 0}, s, nil)
	if noFiles.status != 200 || noFiles.body["jobId"] != nil || noFiles.body["queued"] != false ||
		noFiles.body["files"].(float64) != 0 || noFiles.body["scope"] != "Specials" {
		t.Fatalf("no files transcode = %d %s", noFiles.status, noFiles.rawBody)
	}
	missingItem := h.call("POST", "/api/v1/library/nope/transcode", map[string]any{}, s, nil)
	if missingItem.status != 404 || errMessage(missingItem.body) != "Library item not found" {
		t.Fatalf("missing item transcode = %d %s", missingItem.status, missingItem.rawBody)
	}
}

func TestLibraryRenamePreviewAndApply(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	root := t.TempDir()
	rootRes := h.call("POST", "/api/v1/config/root-folders", map[string]any{"path": root, "category": "movies", "namingPreset": "plex"}, s, nil)
	if rootRes.status != 200 {
		t.Fatalf("create root = %d %s", rootRes.status, rootRes.rawBody)
	}
	rootID, _ := rootRes.body["id"].(string)
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, images, tags, genres, studios, root_folder_id, tmdb_id, added_at, updated_at)
		 VALUES ('rename-movie', 'movie', 'Old Film', 'old film', 2020, 'released', 1, '[]', '[]', '[]', '[]', ?, 12345, 1, 1)`, rootID); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	oldPath := filepath.Join(root, "Old.Film.1080p.mkv")
	if err := os.WriteFile(oldPath, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	parsed := `{"title":"Old.Film.1080p.WEB-DL.x264-AAC","cleanTitle":"Old Film","mediaType":"movie","episodes":[],"absoluteEpisodes":[],"isSeasonPack":false,"isBatch":false,"isCompleteSeries":false,"resolution":1080,"source":"webdl","videoCodec":"x264","audioCodec":"aac","hdr":"sdr","isRemux":false,"isProper":false,"isRepack":false,"isReal":false,"isDualAudio":false,"isMultiAudio":false,"audioLanguages":[],"subtitleLanguages":[]}`
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at, parsed_season, parsed_episode, parsed_release)
		 VALUES ('rename-file', ?, 5, 1, 'rename-movie', 'ok', 1, 1, NULL, NULL, ?)`, oldPath, parsed); err != nil {
		t.Fatalf("insert media file: %v", err)
	}

	if res := h.call("POST", "/api/v1/library/rename/preview", map[string]any{"kinds": []any{"series", "bad"}}, s, nil); res.status != 400 || errCode(res.body) != "validation_error" {
		t.Fatalf("bad rename kinds = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/library/rename/preview", map[string]any{"kinds": []any{"series"}}, s, nil); res.status != 200 || res.body["total"].(float64) != 0 {
		t.Fatalf("empty rename preview = %d %s", res.status, res.rawBody)
	}
	preview := h.call("POST", "/api/v1/library/rename/preview", map[string]any{"itemIds": []any{"rename-movie"}}, s, nil)
	if preview.status != 200 || preview.body["total"].(float64) != 1 {
		t.Fatalf("rename preview = %d %s", preview.status, preview.rawBody)
	}
	changes, _ := preview.body["changes"].([]any)
	if len(changes) != 1 {
		t.Fatalf("changes = %s", preview.rawBody)
	}
	change, _ := changes[0].(map[string]any)
	newPath, _ := change["newPath"].(string)
	if change["fileId"] != "rename-file" || change["itemId"] != "rename-movie" || change["kind"] != "movie" ||
		change["oldPath"] != oldPath || !strings.Contains(newPath, "Old Film (2020)") || !strings.HasSuffix(newPath, ".mkv") {
		t.Fatalf("change = %v", change)
	}
	if err := os.WriteFile(newPath, []byte("existing"), 0o644); err != nil {
		t.Fatal(err)
	}
	skipped := h.call("POST", "/api/v1/library/rename/apply", map[string]any{}, s, nil)
	if skipped.status != 200 || skipped.body["renamed"].(float64) != 0 || skipped.body["skipped"].(float64) != 1 ||
		skipped.body["failed"].(float64) != 0 {
		t.Fatalf("skipped rename apply = %d %s", skipped.status, skipped.rawBody)
	}
	examples, _ := skipped.body["skippedExamples"].([]any)
	if len(examples) != 1 || !strings.Contains(examples[0].(string), "target already exists") {
		t.Fatalf("skipped examples = %s", skipped.rawBody)
	}
	if err := os.Remove(newPath); err != nil {
		t.Fatal(err)
	}
	applied := h.call("POST", "/api/v1/library/rename/apply", map[string]any{}, s, nil)
	if applied.status != 200 || applied.body["renamed"].(float64) != 1 || applied.body["skipped"].(float64) != 0 ||
		applied.body["failed"].(float64) != 0 {
		t.Fatalf("rename apply = %d %s", applied.status, applied.rawBody)
	}
	if _, err := os.Stat(oldPath); !os.IsNotExist(err) {
		t.Fatalf("old path still exists: %v", err)
	}
	if _, err := os.Stat(newPath); err != nil {
		t.Fatalf("new path missing: %v", err)
	}
	var storedPath string
	if err := h.raw.QueryRow(ctx, `SELECT path FROM media_files WHERE id = 'rename-file'`).Scan(&storedPath); err != nil || storedPath != newPath {
		t.Fatalf("stored path = %q err=%v", storedPath, err)
	}
	var activityMessage string
	if err := h.raw.QueryRow(ctx, `SELECT message FROM activity WHERE title = 'Bulk rename' ORDER BY at DESC, rowid DESC LIMIT 1`).Scan(&activityMessage); err != nil ||
		activityMessage != "1 renamed · 0 skipped · 0 failed" {
		t.Fatalf("rename activity = %q err=%v", activityMessage, err)
	}
}

func TestMediaServerAccountsAndImportUsers(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("api_key") == "bad-token" {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		switch r.URL.Path {
		case "/Users":
			if r.Header.Get("x-emby-token") == "" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`[{"Id":"u2","Name":"Zed"},{"Id":"u1","Name":"alice"},{"Id":"","Name":"bad"},{"Id":"u3","Name":""}]`))
		case "/accounts":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"MediaContainer":{"Account":[{"id":11,"name":"Bob"}],"User":[{"id":"22","title":"Alice"}]}}`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer server.Close()
	parsedURL, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	resolveBase := "http://media.example:" + parsedURL.Port()
	jellyfinRes := h.call("POST", "/api/v1/config/media-servers", map[string]any{
		"id": "media-jellyfin", "provider": "jellyfin", "name": "Jellyfin", "url": resolveBase, "resolveIp": "127.0.0.1", "token": "jf-token",
	}, s, nil)
	if jellyfinRes.status != 200 {
		t.Fatalf("create jellyfin = %d %s", jellyfinRes.status, jellyfinRes.rawBody)
	}
	jellyfinID, _ := jellyfinRes.body["id"].(string)
	plexRes := h.call("POST", "/api/v1/config/media-servers", map[string]any{
		"id": "media-plex", "provider": "plex", "name": "Plex", "url": server.URL, "token": "plex-token",
	}, s, nil)
	if plexRes.status != 200 {
		t.Fatalf("create plex = %d %s", plexRes.status, plexRes.rawBody)
	}
	plexID, _ := plexRes.body["id"].(string)
	badRes := h.call("POST", "/api/v1/config/media-servers", map[string]any{
		"id": "media-bad", "provider": "jellyfin", "name": "Bad", "url": server.URL, "token": "bad-token",
	}, s, nil)
	badID, _ := badRes.body["id"].(string)

	missing := h.call("GET", "/api/v1/config/media-servers/nope/accounts", nil, s, nil)
	if missing.status != 404 || errMessage(missing.body) != "Media server not found" {
		t.Fatalf("missing accounts = %d %s", missing.status, missing.rawBody)
	}
	plexAccounts := h.call("GET", "/api/v1/config/media-servers/"+plexID+"/accounts", nil, s, nil)
	if plexAccounts.status != 200 {
		t.Fatalf("plex accounts = %d %s", plexAccounts.status, plexAccounts.rawBody)
	}
	plexConnection, _ := plexAccounts.body["connection"].(map[string]any)
	plexRows, _ := plexAccounts.body["accounts"].([]any)
	if plexConnection["id"] != plexID || plexConnection["provider"] != "plex" || plexConnection["name"] != "Plex" || len(plexRows) != 2 {
		t.Fatalf("plex accounts body = %s", plexAccounts.rawBody)
	}
	firstPlex, _ := plexRows[0].(map[string]any)
	secondPlex, _ := plexRows[1].(map[string]any)
	if firstPlex["username"] != "Alice" || firstPlex["providerUserId"] != "22" || firstPlex["linkedUserId"] != nil ||
		firstPlex["identityId"] != nil || secondPlex["username"] != "Bob" || secondPlex["providerUserId"] != "11" {
		t.Fatalf("plex accounts = %s", plexAccounts.rawBody)
	}
	badAccounts := h.call("GET", "/api/v1/config/media-servers/"+badID+"/accounts", nil, s, nil)
	if badAccounts.status != 400 || errCode(badAccounts.body) != "bad_request" ||
		errMessage(badAccounts.body) != "The media server rejected the request (401)" {
		t.Fatalf("bad accounts = %d %s", badAccounts.status, badAccounts.rawBody)
	}

	if _, err := h.raw.Exec(ctx,
		`INSERT INTO watch_history (id, connection_id, provider_user, provider_item_id, watched_at) VALUES ('wh-alice', ?, 'alice', 'pi1', 1)`, jellyfinID); err != nil {
		t.Fatal(err)
	}
	var adminID string
	if err := h.raw.QueryRow(ctx, `SELECT id FROM users WHERE username = 'admin'`).Scan(&adminID); err != nil {
		t.Fatal(err)
	}
	badImport := h.call("POST", "/api/v1/config/media-servers/"+jellyfinID+"/import-users", map[string]any{"accounts": []any{}}, s, nil)
	if badImport.status != 400 || errCode(badImport.body) != "validation_error" {
		t.Fatalf("empty import = %d %s", badImport.status, badImport.rawBody)
	}
	missingImport := h.call("POST", "/api/v1/config/media-servers/nope/import-users", map[string]any{
		"accounts": []any{map[string]any{"providerUserId": "u1", "username": "alice"}},
	}, s, nil)
	if missingImport.status != 404 || errMessage(missingImport.body) != "Media server not found" {
		t.Fatalf("missing import = %d %s", missingImport.status, missingImport.rawBody)
	}
	missingLink := h.call("POST", "/api/v1/config/media-servers/"+jellyfinID+"/import-users", map[string]any{
		"accounts": []any{map[string]any{"providerUserId": "u9", "username": "nobody", "linkUserId": "missing-user"}},
	}, s, nil)
	if missingLink.status != 404 || errMessage(missingLink.body) != "User to link not found" {
		t.Fatalf("missing link = %d %s", missingLink.status, missingLink.rawBody)
	}
	imported := h.call("POST", "/api/v1/config/media-servers/"+jellyfinID+"/import-users", map[string]any{
		"accounts": []any{
			map[string]any{"providerUserId": "u1", "username": "alice"},
			map[string]any{"providerUserId": "u2", "username": "bob", "linkUserId": adminID},
			map[string]any{"providerUserId": "u3", "username": "carol"},
		},
		"role": "user", "accessScope": "limited", "requestAutoApprove": true,
	}, s, nil)
	if imported.status != 200 {
		t.Fatalf("import users = %d %s", imported.status, imported.rawBody)
	}
	results, _ := imported.body["results"].([]any)
	if len(results) != 3 {
		t.Fatalf("import results = %s", imported.rawBody)
	}
	byID := map[string]map[string]any{}
	for _, entry := range results {
		row, _ := entry.(map[string]any)
		byID[row["providerUserId"].(string)] = row
	}
	if byID["u1"]["status"] != "created" || !strings.HasPrefix(byID["u1"]["invitePath"].(string), "/invite/") || byID["u1"]["userId"] == "" {
		t.Fatalf("u1 result = %v", byID["u1"])
	}
	if byID["u2"]["status"] != "linked" || byID["u2"]["userId"] != adminID || byID["u2"]["invitePath"] != nil {
		t.Fatalf("u2 result = %v", byID["u2"])
	}
	if byID["u3"]["status"] != "created" || byID["u3"]["userId"] == "" {
		t.Fatalf("u3 result = %v", byID["u3"])
	}
	var aliceID string
	var identityCount int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM user_media_identities WHERE connection_id = ?`, jellyfinID).Scan(&identityCount); err != nil || identityCount != 3 {
		t.Fatalf("identity count = %d err=%v", identityCount, err)
	}
	if err := h.raw.QueryRow(ctx, `SELECT id FROM users WHERE username = 'alice'`).Scan(&aliceID); err != nil {
		t.Fatal(err)
	}
	var disabled, autoApprove int
	var role, scope, passwordHash string
	if err := h.raw.QueryRow(ctx, `SELECT disabled, role, access_scope, request_auto_approve, password_hash FROM users WHERE id = ?`, aliceID).
		Scan(&disabled, &role, &scope, &autoApprove, &passwordHash); err != nil {
		t.Fatal(err)
	}
	if disabled != 1 || role != "user" || scope != "limited" || autoApprove != 1 || passwordHash == "" {
		t.Fatalf("inactive user alice = disabled=%d role=%s scope=%s approve=%d", disabled, role, scope, autoApprove)
	}
	var watchUser string
	if err := h.raw.QueryRow(ctx, `SELECT user_id FROM watch_history WHERE id = 'wh-alice'`).Scan(&watchUser); err != nil || watchUser != aliceID {
		t.Fatalf("watch history relink = %q err=%v", watchUser, err)
	}
	var mappedRaw string
	if err := h.raw.QueryRow(ctx, `SELECT user_map_json FROM media_server_connections WHERE id = ?`, jellyfinID).Scan(&mappedRaw); err != nil {
		t.Fatal(err)
	}
	mapped := map[string]string{}
	if err := json.Unmarshal([]byte(mappedRaw), &mapped); err != nil || mapped["alice"] != aliceID || mapped["u1"] != aliceID ||
		mapped["bob"] != adminID || mapped["u2"] != adminID || mapped["carol"] == "" || mapped["u3"] != mapped["carol"] {
		t.Fatalf("user map = %s", mappedRaw)
	}
	var syncJobs int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM jobs WHERE type = 'watch.sync' AND payload = ?`, `{"id":"`+jellyfinID+`"}`).Scan(&syncJobs); err != nil || syncJobs != 1 {
		t.Fatalf("watch sync jobs = %d err=%v", syncJobs, err)
	}
	var auditCount int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM audit_log WHERE action = 'user.media_import' AND target = ?`, jellyfinID).Scan(&auditCount); err != nil || auditCount != 1 {
		t.Fatalf("import audit = %d err=%v", auditCount, err)
	}
	repeated := h.call("POST", "/api/v1/config/media-servers/"+jellyfinID+"/import-users", map[string]any{
		"accounts": []any{
			map[string]any{"providerUserId": "u1", "username": "alice"},
			map[string]any{"providerUserId": "u2", "username": "bob"},
		},
	}, s, nil)
	if repeated.status != 200 {
		t.Fatalf("repeat import = %d %s", repeated.status, repeated.rawBody)
	}
	repeatResults, _ := repeated.body["results"].([]any)
	for _, entry := range repeatResults {
		if entry.(map[string]any)["status"] != "exists" {
			t.Fatalf("repeat result = %v", entry)
		}
	}
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM jobs WHERE type = 'watch.sync' AND payload = ?`, `{"id":"`+jellyfinID+`"}`).Scan(&syncJobs); err != nil || syncJobs != 1 {
		t.Fatalf("repeat should not enqueue sync: %d err=%v", syncJobs, err)
	}
	noInvite := h.call("POST", "/api/v1/config/media-servers/"+jellyfinID+"/import-users", map[string]any{
		"accounts": []any{map[string]any{"providerUserId": "u5", "username": "erin"}}, "createInvites": false,
	}, s, nil)
	if noInvite.status != 200 {
		t.Fatalf("no invite import = %d %s", noInvite.status, noInvite.rawBody)
	}
	noInviteResults, _ := noInvite.body["results"].([]any)
	if len(noInviteResults) != 1 {
		t.Fatalf("no invite results = %s", noInvite.rawBody)
	}
	if row := noInviteResults[0].(map[string]any); row["status"] != "created" || row["invitePath"] != nil {
		t.Fatalf("no invite result = %v", row)
	}

	accounts := h.call("GET", "/api/v1/config/media-servers/"+jellyfinID+"/accounts", nil, s, nil)
	if accounts.status != 200 {
		t.Fatalf("jellyfin accounts = %d %s", accounts.status, accounts.rawBody)
	}
	accountRows, _ := accounts.body["accounts"].([]any)
	if len(accountRows) != 2 {
		t.Fatalf("jellyfin accounts = %s", accounts.rawBody)
	}
	firstAccount, _ := accountRows[0].(map[string]any)
	secondAccount, _ := accountRows[1].(map[string]any)
	if firstAccount["username"] != "alice" || firstAccount["providerUserId"] != "u1" ||
		firstAccount["linkedUserId"] != aliceID || firstAccount["linkedUsername"] != "alice" || firstAccount["identityId"] == nil ||
		secondAccount["username"] != "Zed" || secondAccount["providerUserId"] != "u2" ||
		secondAccount["linkedUserId"] != adminID || secondAccount["linkedUsername"] != "admin" || secondAccount["identityId"] == nil {
		t.Fatalf("jellyfin accounts = %s", accounts.rawBody)
	}
}
