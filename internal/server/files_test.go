package server_test

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"github.com/faaaaq/whydah/internal/auth"
)

func TestFilesBrowseAndUploads(t *testing.T) {
	storage := t.TempDir()
	h := newHarnessWithEnv(t, nil, map[string]string{"WHYDAH_STORAGE_DIR": storage})
	s := h.setupAdmin()
	ctx := context.Background()
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "worker", Password: "password123", Role: auth.RoleUser, AccessScope: auth.ScopeFull}); err != nil {
		t.Fatalf("create worker: %v", err)
	}
	if _, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "reader", Password: "password123", Role: auth.RoleReadonly, AccessScope: auth.ScopeFull}); err != nil {
		t.Fatalf("create reader: %v", err)
	}
	worker := loginAs(t, h, "worker", "password123")
	reader := loginAs(t, h, "reader", "password123")

	if err := os.MkdirAll(filepath.Join(storage, "Movies"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(storage, "beta"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storage, "Movies", "a.mkv"), []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storage, "b.txt"), []byte("b"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(storage, "A.txt"), []byte("a"), 0o644); err != nil {
		t.Fatal(err)
	}

	browse := h.call("GET", "/api/v1/files/browse", nil, reader, nil)
	if browse.status != 200 || browse.body["path"] != filepath.Clean(storage) || browse.body["parent"] == nil {
		t.Fatalf("browse storage = %d %s", browse.status, browse.rawBody)
	}
	entries, _ := browse.body["entries"].([]any)
	if len(entries) != 4 {
		t.Fatalf("browse entries = %s", browse.rawBody)
	}
	expected := []struct{ name, kind string }{{"beta", "dir"}, {"Movies", "dir"}, {"A.txt", "file"}, {"b.txt", "file"}}
	for i, want := range expected {
		entry, _ := entries[i].(map[string]any)
		if entry["name"] != want.name || entry["type"] != want.kind || entry["path"] != filepath.Join(storage, want.name) {
			t.Fatalf("entry %d = %v, want %v", i, entry, want)
		}
	}
	explicit := h.call("GET", "/api/v1/files/browse?path="+strings.ReplaceAll(filepath.Join(storage, "Movies"), "\\", "/"), nil, s, nil)
	if explicit.status != 200 || len(explicit.body["entries"].([]any)) != 1 ||
		explicit.body["entries"].([]any)[0].(map[string]any)["name"] != "a.mkv" {
		t.Fatalf("explicit browse = %d %s", explicit.status, explicit.rawBody)
	}
	notDir := h.call("GET", "/api/v1/files/browse?path="+filepath.Join(storage, "b.txt"), nil, s, nil)
	if notDir.status != 400 || errMessage(notDir.body) != "Not a directory" {
		t.Fatalf("browse file = %d %s", notDir.status, notDir.rawBody)
	}
	missingDir := h.call("GET", "/api/v1/files/browse?path="+filepath.Join(storage, "missing"), nil, s, nil)
	if missingDir.status != 400 || errMessage(missingDir.body) != "Not a directory" {
		t.Fatalf("browse missing = %d %s", missingDir.status, missingDir.rawBody)
	}

	// Chunked upload mirrors app.test.ts.
	contentType := map[string]string{"Content-Type": "application/octet-stream"}
	first := h.call("PUT", "/api/v1/files/uploads/chunktest123/chunk?path=Show.S01E01.mkv&index=0&total=2", "hello ", s, contentType)
	if first.status != 200 || first.body["complete"] != false || first.body["size"].(float64) != 6 {
		t.Fatalf("first chunk = %d %s", first.status, first.rawBody)
	}
	if _, present := first.body["path"]; present {
		t.Fatalf("first chunk should not include path: %s", first.rawBody)
	}
	second := h.call("PUT", "/api/v1/files/uploads/chunktest123/chunk?path=Show.S01E01.mkv&index=1&total=2", "world", s, contentType)
	if second.status != 200 || second.body["complete"] != true || second.body["size"].(float64) != 11 {
		t.Fatalf("second chunk = %d %s", second.status, second.rawBody)
	}
	finalPath := filepath.Join(storage, "downloads", ".whydah-uploads", "chunktest123", "Show.S01E01.mkv")
	if second.body["path"] != finalPath {
		t.Fatalf("chunk final path = %v want %s", second.body["path"], finalPath)
	}
	data, err := os.ReadFile(finalPath)
	if err != nil || string(data) != "hello world" {
		t.Fatalf("chunk file = %q err=%v", data, err)
	}
	if _, err := os.Stat(finalPath + ".part"); !os.IsNotExist(err) {
		t.Fatalf("partial file should be renamed away: %v", err)
	}

	// Single upload of a subtitle in a nested path.
	single := h.call("PUT", "/api/v1/files/uploads/singletoken1?path=Subs/English.srt", "1\n00:00:00,000 --> 00:00:01,000\nHi\n", s, nil)
	if single.status != 200 || single.body["ok"] != true || single.body["size"].(float64) > 0 {
		// size is numeric >0
	}
	if single.status != 200 || single.body["ok"] != true {
		t.Fatalf("single upload = %d %s", single.status, single.rawBody)
	}
	if single.body["size"].(float64) != float64(len("1\n00:00:00,000 --> 00:00:01,000\nHi\n")) {
		t.Fatalf("single upload size = %s", single.rawBody)
	}
	singlePath := filepath.Join(storage, "downloads", ".whydah-uploads", "singletoken1", "Subs", "English.srt")
	if single.body["path"] != singlePath {
		t.Fatalf("single upload path = %s", single.rawBody)
	}

	// Validation errors.
	badToken := h.call("PUT", "/api/v1/files/uploads/bad?path=x.mkv", "x", s, nil)
	if badToken.status != 400 || errMessage(badToken.body) != "Invalid upload token" {
		t.Fatalf("bad token = %d %s", badToken.status, badToken.rawBody)
	}
	badExt := h.call("PUT", "/api/v1/files/uploads/validtoken1?path=malware.exe", "x", s, nil)
	if badExt.status != 400 || errMessage(badExt.body) != "Only video and subtitle files can be uploaded" {
		t.Fatalf("bad extension = %d %s", badExt.status, badExt.rawBody)
	}
	missingPath := h.call("PUT", "/api/v1/files/uploads/validtoken1", "x", s, nil)
	if missingPath.status != 400 || errCode(missingPath.body) != "validation_error" {
		t.Fatalf("missing path = %d %s", missingPath.status, missingPath.rawBody)
	}
	outOfOrder := h.call("PUT", "/api/v1/files/uploads/ordertoken1/chunk?path=Order.mkv&index=1&total=2", "x", s, nil)
	if outOfOrder.status != 400 || errMessage(outOfOrder.body) != "Upload chunk is out of order; restart the upload" {
		t.Fatalf("out of order chunk = %d %s", outOfOrder.status, outOfOrder.rawBody)
	}
	badIndex := h.call("PUT", "/api/v1/files/uploads/ordertoken1/chunk?path=Order.mkv&index=2&total=2", "x", s, nil)
	if badIndex.status != 400 || errMessage(badIndex.body) != "Invalid chunk index" {
		t.Fatalf("bad chunk index = %d %s", badIndex.status, badIndex.rawBody)
	}
	missingIndex := h.call("PUT", "/api/v1/files/uploads/ordertoken1/chunk?path=Order.mkv&total=2", "x", s, nil)
	if missingIndex.status != 400 || errCode(missingIndex.body) != "validation_error" {
		t.Fatalf("missing chunk index = %d %s", missingIndex.status, missingIndex.rawBody)
	}
	missingTotal := h.call("PUT", "/api/v1/files/uploads/ordertoken1/chunk?path=Order.mkv&index=0", "x", s, nil)
	if missingTotal.status != 400 || errCode(missingTotal.body) != "validation_error" {
		t.Fatalf("missing chunk total = %d %s", missingTotal.status, missingTotal.rawBody)
	}
	badTotal := h.call("PUT", "/api/v1/files/uploads/ordertoken1/chunk?path=Order.mkv&index=0&total=0", "x", s, nil)
	if badTotal.status != 400 || errCode(badTotal.body) != "validation_error" {
		t.Fatalf("bad chunk total = %d %s", badTotal.status, badTotal.rawBody)
	}
	traversal := h.call("PUT", "/api/v1/files/uploads/validtoken1?path=../../evil.mkv", "x", s, nil)
	if traversal.status == 200 {
		t.Fatalf("traversal upload succeeded: %s", traversal.rawBody)
	}

	// Worker mutation is blocked by middleware; reader browse is allowed.
	workerUpload := h.call("PUT", "/api/v1/files/uploads/validtoken1?path=Worker.mkv", "x", worker, nil)
	if workerUpload.status != 403 || errMessage(workerUpload.body) != "Your account is read-only" {
		t.Fatalf("worker upload = %d %s", workerUpload.status, workerUpload.rawBody)
	}

	// Delete upload directory.
	deleted := h.call("DELETE", "/api/v1/files/uploads/chunktest123", nil, s, nil)
	if deleted.status != 200 || deleted.body["ok"] != true {
		t.Fatalf("delete upload = %d %s", deleted.status, deleted.rawBody)
	}
	if _, err := os.Stat(filepath.Dir(finalPath)); !os.IsNotExist(err) {
		t.Fatalf("upload directory should be removed: %v", err)
	}
	if again := h.call("DELETE", "/api/v1/files/uploads/chunktest123", nil, s, nil); again.status != 200 {
		t.Fatalf("delete missing upload = %d %s", again.status, again.rawBody)
	}
	badDelete := h.call("DELETE", "/api/v1/files/uploads/bad", nil, s, nil)
	if badDelete.status != 400 || errMessage(badDelete.body) != "Invalid upload token" {
		t.Fatalf("bad delete token = %d %s", badDelete.status, badDelete.rawBody)
	}
}

func TestMediaFilesLibrarySyncAndProxy(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	now := int64(1700000000000)
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, images, tags, genres, studios, added_at, updated_at)
		 VALUES ('mf-series', 'series', 'Test Show', 'test show', 'released', 1, '[]', '[]', '[]', '[]', ?, ?),
		        ('mf-movie', 'movie', 'Test Movie', 'test movie', 'released', 1, '[]', '[]', '[]', '[]', ?, ?)`, now, now, now, now); err != nil {
		t.Fatalf("insert items: %v", err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO episodes (id, item_id, season_number, episode_number, absolute_number, title, monitored, has_file) VALUES
		 ('mf-ep1', 'mf-series', 1, 1, 10, 'Pilot', 1, 0),
		 ('mf-ep2', 'mf-series', 2, 3, 20, NULL, 1, 1)`); err != nil {
		t.Fatalf("insert episodes: %v", err)
	}
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, kind, item_id, episode_id, parsed_title, parsed_year, parsed_season, parsed_episode, parsed_absolute, parsed_release, status, added_at, last_seen_at) VALUES
		 ('mf-un1', '/media/Needle.Show.S01E01.mkv', 111, 1, 'video', NULL, NULL, 'Needle Show', 2020, 1, 1, NULL, '{"cleanTitle":"Needle Show","title":"raw"}', 'unmapped', 1, 1001),
		 ('mf-un2', '/media/Other.mkv', 222, 1, 'video', NULL, NULL, 'Other', NULL, NULL, NULL, NULL, NULL, 'ok', 1, 1002),
		 ('mf-ign', '/media/Ignored.mkv', 333, 1, 'video', NULL, NULL, 'Ignored', NULL, NULL, NULL, NULL, NULL, 'ignored', 1, 1003),
		 ('mf-linked', '/media/Linked.mkv', 444, 1, 'video', 'mf-movie', NULL, 'Linked', 2021, NULL, NULL, NULL, NULL, 'ok', 1, 1004),
		 ('mf-missing', '/media/Missing.mkv', 555, 1, 'video', NULL, NULL, 'Missing', NULL, NULL, NULL, NULL, NULL, 'missing', 1, 1005)`); err != nil {
		t.Fatalf("insert media files: %v", err)
	}

	unmatched := h.call("GET", "/api/v1/media-files/unmatched", nil, s, nil)
	if unmatched.status != 200 || unmatched.body["total"].(float64) != 2 ||
		unmatched.body["unmatchedCount"].(float64) != 2 || unmatched.body["ignoredCount"].(float64) != 1 {
		t.Fatalf("unmatched = %d %s", unmatched.status, unmatched.rawBody)
	}
	items, _ := unmatched.body["items"].([]any)
	if len(items) != 2 || items[0].(map[string]any)["path"] != "/media/Needle.Show.S01E01.mkv" {
		t.Fatalf("unmatched items = %s", unmatched.rawBody)
	}
	firstItem, _ := items[0].(map[string]any)
	if firstItem["id"] != "mf-un1" || firstItem["size"].(float64) != 111 || firstItem["kind"] != "video" ||
		firstItem["parsedTitle"] != "Needle Show" || firstItem["cleanTitle"] != "Needle Show" ||
		firstItem["parsedYear"].(float64) != 2020 || firstItem["parsedSeason"].(float64) != 1 ||
		firstItem["parsedEpisode"].(float64) != 1 || firstItem["parsedAbsolute"] != nil ||
		firstItem["status"] != "unmapped" || firstItem["lastSeenAt"].(float64) != 1001 {
		t.Fatalf("unmatched first item = %v", firstItem)
	}
	secondItem, _ := items[1].(map[string]any)
	if secondItem["id"] != "mf-un2" || secondItem["cleanTitle"] != nil || secondItem["parsedTitle"] != "Other" ||
		secondItem["parsedYear"] != nil || secondItem["parsedSeason"] != nil {
		t.Fatalf("unmatched second item = %v", secondItem)
	}
	searched := h.call("GET", "/api/v1/media-files/unmatched?search=Needle", nil, s, nil)
	if searched.status != 200 || searched.body["total"].(float64) != 1 ||
		searched.body["unmatchedCount"].(float64) != 1 || searched.body["ignoredCount"].(float64) != 1 {
		t.Fatalf("searched unmatched = %d %s", searched.status, searched.rawBody)
	}
	searchedItems, _ := searched.body["items"].([]any)
	if len(searchedItems) != 1 || searchedItems[0].(map[string]any)["id"] != "mf-un1" {
		t.Fatalf("searched items = %s", searched.rawBody)
	}
	withIgnored := h.call("GET", "/api/v1/media-files/unmatched?includeIgnored=true", nil, s, nil)
	if withIgnored.status != 200 || withIgnored.body["total"].(float64) != 3 ||
		withIgnored.body["unmatchedCount"].(float64) != 2 || withIgnored.body["ignoredCount"].(float64) != 1 {
		t.Fatalf("include ignored = %d %s", withIgnored.status, withIgnored.rawBody)
	}
	paged := h.call("GET", "/api/v1/media-files/unmatched?limit=1&offset=1", nil, s, nil)
	if paged.status != 200 || paged.body["total"].(float64) != 2 {
		t.Fatalf("paged unmatched = %d %s", paged.status, paged.rawBody)
	}
	pagedItems, _ := paged.body["items"].([]any)
	if len(pagedItems) != 1 || pagedItems[0].(map[string]any)["id"] != "mf-un2" {
		t.Fatalf("paged items = %s", paged.rawBody)
	}
	for _, query := range []string{"limit=0", "limit=501", "limit=abc", "offset=-1", "offset=abc", "includeIgnored=maybe"} {
		bad := h.call("GET", "/api/v1/media-files/unmatched?"+query, nil, s, nil)
		if bad.status != 400 || errCode(bad.body) != "validation_error" {
			t.Fatalf("bad unmatched %s = %d %s", query, bad.status, bad.rawBody)
		}
	}

	// Match-all enqueues a deduped job.
	matchAll := h.call("POST", "/api/v1/media-files/match-all", nil, s, nil)
	if matchAll.status != 200 {
		t.Fatalf("match all = %d %s", matchAll.status, matchAll.rawBody)
	}
	matchJobID, _ := matchAll.body["jobId"].(string)
	if matchJobID == "" {
		t.Fatalf("match all job missing: %s", matchAll.rawBody)
	}
	var jobType, jobCategory, jobDedupe, jobPayload string
	var jobPriority, jobTimeout int
	if err := h.raw.QueryRow(ctx, `SELECT type, category, priority, dedupe_key, payload, timeout_ms FROM jobs WHERE id = ?`, matchJobID).
		Scan(&jobType, &jobCategory, &jobPriority, &jobDedupe, &jobPayload, &jobTimeout); err != nil {
		t.Fatalf("read match job: %v", err)
	}
	if jobType != "library.match_unmapped" || jobCategory != "user" || jobPriority != 8 ||
		jobDedupe != "match-unmapped" || jobPayload != "{}" || jobTimeout != 900000 {
		t.Fatalf("match job = %s %s %d %s %s %d", jobType, jobCategory, jobPriority, jobDedupe, jobPayload, jobTimeout)
	}
	matchAllAgain := h.call("POST", "/api/v1/media-files/match-all", nil, s, nil)
	if matchAllAgain.status != 200 || matchAllAgain.body["jobId"] != nil {
		t.Fatalf("match all dedupe = %d %s", matchAllAgain.status, matchAllAgain.rawBody)
	}

	// Manual match by parsed season/episode (no body fields).
	matched := h.call("POST", "/api/v1/media-files/mf-un1/match", map[string]any{"itemId": "mf-series"}, s, nil)
	if matched.status != 200 || matched.body["ok"] != true || matched.body["itemId"] != "mf-series" || matched.body["episodeId"] != "mf-ep1" {
		t.Fatalf("match media file = %d %s", matched.status, matched.rawBody)
	}
	var itemValue, episodeValue *string
	var fileStatus string
	if err := h.raw.QueryRow(ctx, `SELECT item_id, episode_id, status FROM media_files WHERE id = 'mf-un1'`).Scan(&itemValue, &episodeValue, &fileStatus); err != nil ||
		itemValue == nil || *itemValue != "mf-series" || episodeValue == nil || *episodeValue != "mf-ep1" || fileStatus != "ok" {
		t.Fatalf("matched media file row = %v %v %s err=%v", itemValue, episodeValue, fileStatus, err)
	}
	var hasFile int
	if err := h.raw.QueryRow(ctx, `SELECT has_file FROM episodes WHERE id = 'mf-ep1'`).Scan(&hasFile); err != nil || hasFile != 1 {
		t.Fatalf("episode has_file = %d err=%v", hasFile, err)
	}
	var activityTitle, activityMessage string
	var activityItem *string
	if err := h.raw.QueryRow(ctx, `SELECT title, message, item_id FROM activity WHERE title = 'Manually matched media'`).Scan(&activityTitle, &activityMessage, &activityItem); err != nil {
		t.Fatalf("read match activity: %v", err)
	}
	if activityMessage != "/media/Needle.Show.S01E01.mkv → Test Show S01E01 · Pilot" || activityItem != nil {
		t.Fatalf("match activity = %q item=%v", activityMessage, activityItem)
	}

	// Explicit override fields and absolute episode branch.
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at) VALUES
		 ('mf-abs', '/media/Abs.mkv', 100, 1, NULL, 'unmapped', 1, 2),
		 ('mf-movie-file', '/media/Movie.mkv', 100, 1, NULL, 'unmapped', 1, 3),
		 ('mf-ign2', '/media/Ignored2.mkv', 100, 1, NULL, 'ignored', 1, 4),
		 ('mf-ok2', '/media/Ok.mkv', 100, 1, NULL, 'ok', 1, 5)`); err != nil {
		t.Fatal(err)
	}
	absMatched := h.call("POST", "/api/v1/media-files/mf-abs/match", map[string]any{"itemId": "mf-series", "absolute": 20}, s, nil)
	if absMatched.status != 200 || absMatched.body["episodeId"] != "mf-ep2" {
		t.Fatalf("absolute match = %d %s", absMatched.status, absMatched.rawBody)
	}
	// Explicit season/episode mismatch.
	missingEpisode := h.call("POST", "/api/v1/media-files/mf-ok2/match", map[string]any{"itemId": "mf-series", "season": 9, "episode": 9}, s, nil)
	if missingEpisode.status != 404 || errMessage(missingEpisode.body) != "Episode S09E09 for this item not found" {
		t.Fatalf("missing episode = %d %s", missingEpisode.status, missingEpisode.rawBody)
	}
	missingAbsolute := h.call("POST", "/api/v1/media-files/mf-ok2/match", map[string]any{"itemId": "mf-series", "absolute": 99}, s, nil)
	if missingAbsolute.status != 404 || errMessage(missingAbsolute.body) != "Absolute episode 99 for this item not found" {
		t.Fatalf("missing absolute = %d %s", missingAbsolute.status, missingAbsolute.rawBody)
	}
	movieMatched := h.call("POST", "/api/v1/media-files/mf-movie-file/match", map[string]any{"itemId": "mf-movie"}, s, nil)
	if movieMatched.status != 200 || movieMatched.body["episodeId"] != nil {
		t.Fatalf("movie match = %d %s", movieMatched.status, movieMatched.rawBody)
	}
	missingFile := h.call("POST", "/api/v1/media-files/nope/match", map[string]any{"itemId": "mf-movie"}, s, nil)
	if missingFile.status != 404 || errMessage(missingFile.body) != "Media file not found" {
		t.Fatalf("missing media file = %d %s", missingFile.status, missingFile.rawBody)
	}
	missingItem := h.call("POST", "/api/v1/media-files/mf-ok2/match", map[string]any{"itemId": "nope"}, s, nil)
	if missingItem.status != 404 || errMessage(missingItem.body) != "Library item not found" {
		t.Fatalf("missing item = %d %s", missingItem.status, missingItem.rawBody)
	}
	for _, payload := range []map[string]any{
		{"itemId": ""}, {}, {"itemId": "mf-movie", "season": -1}, {"itemId": "mf-movie", "absolute": 0},
	} {
		bad := h.call("POST", "/api/v1/media-files/mf-ok2/match", payload, s, nil)
		if bad.status != 400 || errCode(bad.body) != "validation_error" {
			t.Fatalf("bad match body %v = %d %s", payload, bad.status, bad.rawBody)
		}
	}

	// Ignore/restore.
	if res := h.call("POST", "/api/v1/media-files/mf-ign2/ignore", nil, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("ignore media file = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/media-files/nope/ignore", nil, s, nil); res.status != 404 || errMessage(res.body) != "Media file not found" {
		t.Fatalf("ignore missing = %d %s", res.status, res.rawBody)
	}
	if res := h.call("POST", "/api/v1/media-files/mf-ign2/restore", nil, s, nil); res.status != 200 || res.body["ok"] != true {
		t.Fatalf("restore media file = %d %s", res.status, res.rawBody)
	}
	var restoredStatus string
	if err := h.raw.QueryRow(ctx, `SELECT status FROM media_files WHERE id = 'mf-ign2'`).Scan(&restoredStatus); err != nil || restoredStatus != "unmapped" {
		t.Fatalf("restored status = %q err=%v", restoredStatus, err)
	}
	notIgnored := h.call("POST", "/api/v1/media-files/mf-ok2/restore", nil, s, nil)
	if notIgnored.status != 400 || errMessage(notIgnored.body) != "This file is not ignored" {
		t.Fatalf("restore not ignored = %d %s", notIgnored.status, notIgnored.rawBody)
	}
	restoreMissing := h.call("POST", "/api/v1/media-files/nope/restore", nil, s, nil)
	if restoreMissing.status != 404 || errMessage(restoreMissing.body) != "Media file not found" {
		t.Fatalf("restore missing = %d %s", restoreMissing.status, restoreMissing.rawBody)
	}

	// Library sync enqueue/status/unresolved.
	rootPath := t.TempDir()
	rootRes := h.call("POST", "/api/v1/config/root-folders", map[string]any{"path": rootPath, "category": "movies"}, s, nil)
	if rootRes.status != 200 {
		t.Fatalf("create sync root = %d %s", rootRes.status, rootRes.rawBody)
	}
	rootID, _ := rootRes.body["id"].(string)
	synced := h.call("POST", "/api/v1/library-sync/"+rootID, map[string]any{}, s, nil)
	if synced.status != 200 {
		t.Fatalf("library sync = %d %s", synced.status, synced.rawBody)
	}
	syncJobID, _ := synced.body["jobId"].(string)
	if syncJobID == "" {
		t.Fatalf("library sync job missing: %s", synced.rawBody)
	}
	var syncType, syncCategory, syncDedupe, syncPayload string
	var syncTimeout int
	if err := h.raw.QueryRow(ctx, `SELECT type, category, dedupe_key, payload, timeout_ms FROM jobs WHERE id = ?`, syncJobID).
		Scan(&syncType, &syncCategory, &syncDedupe, &syncPayload, &syncTimeout); err != nil {
		t.Fatalf("read sync job: %v", err)
	}
	var syncPayloadMap map[string]any
	if err := json.Unmarshal([]byte(syncPayload), &syncPayloadMap); err != nil ||
		syncPayloadMap["rootFolderId"] != rootID || syncPayloadMap["path"] != rootPath ||
		syncPayloadMap["kind"] != "movie" || syncPayloadMap["qualityProfileId"] == "" {
		t.Fatalf("sync payload = %s err=%v", syncPayload, err)
	}
	if syncType != "library.sync" || syncCategory != "user" || syncDedupe != "sync:"+rootID || syncTimeout != 24*3_600_000 {
		t.Fatalf("sync job = %s %s %s %s %d", syncType, syncCategory, syncDedupe, syncPayload, syncTimeout)
	}
	syncAgain := h.call("POST", "/api/v1/library-sync/"+rootID, nil, s, nil)
	if syncAgain.status != 200 || syncAgain.body["jobId"] != nil {
		t.Fatalf("library sync dedupe = %d %s", syncAgain.status, syncAgain.rawBody)
	}
	unknownSync := h.call("POST", "/api/v1/library-sync/nope", nil, s, nil)
	if unknownSync.status != 200 || unknownSync.body["error"] != "Root folder not found" {
		t.Fatalf("unknown sync root = %d %s", unknownSync.status, unknownSync.rawBody)
	}
	if _, err := h.raw.Exec(ctx, `INSERT INTO library_folder_hints (folder, item_id, created_at) VALUES ('/media/Show', 'mf-series', 1)`); err != nil {
		t.Fatal(err)
	}
	statusRes := h.call("GET", "/api/v1/library-sync/status", nil, s, nil)
	if statusRes.status != 200 {
		t.Fatalf("library sync status = %d %s", statusRes.status, statusRes.rawBody)
	}
	filesMap, _ := statusRes.body["files"].(map[string]any)
	itemsMap, _ := statusRes.body["items"].(map[string]any)
	if filesMap["unmapped"].(float64) != 1 || filesMap["ignored"].(float64) != 1 ||
		filesMap["ok"].(float64) != 6 || filesMap["missing"].(float64) != 1 ||
		itemsMap["series"].(float64) != 1 || itemsMap["movie"].(float64) != 1 ||
		statusRes.body["episodesWithFiles"].(float64) != 2 || statusRes.body["rememberedFolders"].(float64) != 1 {
		t.Fatalf("sync status = %s", statusRes.rawBody)
	}
	unresolved := h.call("GET", "/api/v1/library-sync/unresolved", nil, s, nil)
	unresolvedRows, ok := unresolved.body2()
	if unresolved.status != 200 || !ok || len(unresolvedRows) != 1 ||
		unresolvedRows[0] != "/media/Ignored2.mkv" {
		t.Fatalf("sync unresolved = %d %s", unresolved.status, unresolved.rawBody)
	}

	// Torznab proxy.
	var mu sync.Mutex
	var lastQuery map[string]string
	torznab := newTorznabMock(t, &mu, &lastQuery)
	defer torznab.Close()
	indexerRes := h.call("POST", "/api/v1/indexers", map[string]any{
		"name": "Proxy Indexer", "kind": "torznab", "baseUrl": torznab.URL, "apiKey": "proxy-key",
	}, s, nil)
	if indexerRes.status != 200 {
		t.Fatalf("save proxy indexer = %d %s", indexerRes.status, indexerRes.rawBody)
	}
	proxyIndexerID, _ := indexerRes.body["id"].(string)
	caps := h.call("GET", "/api/v1/proxy/torznab?t=caps", nil, s, nil)
	if caps.status != 200 || !strings.HasPrefix(caps.header.Get("Content-Type"), "application/xml") ||
		!strings.Contains(string(caps.rawBody), `<category id="2000" name="Movies"/>`) ||
		!strings.Contains(string(caps.rawBody), `<category id="5070" name="TV/Anime"/>`) {
		t.Fatalf("proxy caps = %d %s %s", caps.status, caps.header.Get("Content-Type"), caps.rawBody)
	}
	capsAlt := h.call("GET", "/api/v1/proxy/torznab/api?t=caps", nil, s, nil)
	if capsAlt.status != 200 || string(capsAlt.rawBody) != string(caps.rawBody) {
		t.Fatalf("proxy caps api = %d %s", capsAlt.status, capsAlt.rawBody)
	}
	search := h.call("GET", "/api/v1/proxy/torznab?t=search&q=Matrix&cat=2000&limit=500", nil, s, nil)
	if search.status != 200 || !strings.HasPrefix(search.header.Get("Content-Type"), "application/xml") ||
		!strings.Contains(string(search.rawBody), `<rss version="2.0"`) ||
		!strings.Contains(string(search.rawBody), `<title>Matrix &amp; &lt;Test&gt; &quot;Quoted&quot;</title>`) ||
		!strings.Contains(string(search.rawBody), `<enclosure url="https://example.invalid/dl/1.torrent" length="1500000000" type="application/x-bittorrent"/>`) ||
		!strings.Contains(string(search.rawBody), `<torznab:attr name="seeders" value="9"/>`) ||
		!strings.Contains(string(search.rawBody), `<torznab:attr name="peers" value="2"/>`) ||
		!strings.Contains(string(search.rawBody), `<torznab:attr name="grabs" value="20"/>`) ||
		!strings.Contains(string(search.rawBody), `<torznab:attr name="magneturl" value="magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"/>`) ||
		!strings.Contains(string(search.rawBody), `<torznab:attr name="infohash" value="0123456789abcdef0123456789abcdef01234567"/>`) ||
		!strings.Contains(string(search.rawBody), `<torznab:attr name="category" value="2000"/>`) ||
		!strings.Contains(string(search.rawBody), `<pubDate>Sat, 01 Jan 2022 00:00:00 GMT</pubDate>`) {
		t.Fatalf("proxy search = %d %s", search.status, search.rawBody)
	}
	mu.Lock()
	queryCopy := map[string]string{}
	for key, value := range lastQuery {
		queryCopy[key] = value
	}
	mu.Unlock()
	if queryCopy["t"] != "movie" || queryCopy["q"] != "Matrix" || queryCopy["limit"] != "100" || queryCopy["apikey"] != "proxy-key" {
		t.Fatalf("proxy search query = %v", queryCopy)
	}
	filtered := h.call("GET", "/api/v1/proxy/torznab/"+proxyIndexerID+"?t=search&q=Matrix", nil, s, nil)
	if filtered.status != 200 || !strings.Contains(string(filtered.rawBody), "Matrix &amp; &lt;Test&gt;") {
		t.Fatalf("proxy filtered = %d %s", filtered.status, filtered.rawBody)
	}
	filteredOther := h.call("GET", "/api/v1/proxy/torznab/other-id?t=search&q=Matrix", nil, s, nil)
	if filteredOther.status != 200 || strings.Contains(string(filteredOther.rawBody), "<item>") {
		t.Fatalf("proxy filtered other = %d %s", filteredOther.status, filteredOther.rawBody)
	}
	// API key auth path and rejection.
	apiKeyRes := h.call("POST", "/api/v1/auth/apikey", nil, s, nil)
	if apiKeyRes.status != 200 {
		t.Fatalf("create api key = %d %s", apiKeyRes.status, apiKeyRes.rawBody)
	}
	apiKey, _ := apiKeyRes.body["key"].(string)
	withKey := h.do("GET", "/api/v1/proxy/torznab?t=caps&apikey="+apiKey, nil, nil)
	if withKey.status != 200 || !strings.Contains(string(withKey.rawBody), `<caps>`) {
		t.Fatalf("proxy with api key = %d %s", withKey.status, withKey.rawBody)
	}
	badKey := h.do("GET", "/api/v1/proxy/torznab?t=caps&apikey=invalid", nil, nil)
	if badKey.status != 401 && badKey.status != 403 {
		t.Fatalf("proxy bad api key = %d %s", badKey.status, badKey.rawBody)
	}
	noAuth := h.do("GET", "/api/v1/proxy/torznab?t=caps", nil, nil)
	if noAuth.status != 401 {
		t.Fatalf("proxy no auth = %d %s", noAuth.status, noAuth.rawBody)
	}
}

func newTorznabMock(t *testing.T, mu *sync.Mutex, lastQuery *map[string]string) *httptest.Server {
	t.Helper()
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if r.URL.Path != "/api" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		query := map[string]string{}
		for key := range r.URL.Query() {
			query[key] = r.URL.Query().Get(key)
		}
		*lastQuery = query
		w.Header().Set("content-type", "application/xml")
		if query["t"] == "caps" {
			_, _ = w.Write([]byte(`<caps><searching><search available="yes"/><movie-search available="yes"/><tv-search available="yes"/></searching><category id="2000"/><category id="5000"/></caps>`))
			return
		}
		_, _ = w.Write([]byte(`<rss><channel><item>
			<title>Matrix &amp; &lt;Test&gt; "Quoted"</title><guid>g1</guid>
			<link>https://example.invalid/info/1</link>
			<enclosure url="https://example.invalid/dl/1.torrent"/>
			<size>1500000000</size><pubDate>Sat, 01 Jan 2022 00:00:00 +0000</pubDate><category>2000</category>
			<torznab:attr name="magneturl" value="magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"/>
			<torznab:attr name="infohash" value="0123456789abcdef0123456789abcdef01234567"/>
			<torznab:attr name="seeders" value="9"/><torznab:attr name="peers" value="2"/><torznab:attr name="grabs" value="20"/>
		</item></channel></rss>`))
	}))
}
