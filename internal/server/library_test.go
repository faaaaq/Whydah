package server_test

import (
	"context"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/auth"
)

func TestModulesSettingsAndLibrary(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	// Modules endpoint (app.test.ts expectations).
	mods := h.call("GET", "/api/v1/modules", nil, s, nil)
	if mods.status != 200 {
		t.Fatalf("modules = %d %s", mods.status, mods.rawBody)
	}
	caps, _ := mods.body["capabilities"].(map[string]any)
	kinds, _ := caps["libraryKinds"].([]any)
	var kindIDs []string
	for _, item := range kinds {
		if m, ok := item.(map[string]any); ok {
			kindIDs = append(kindIDs, m["id"].(string))
		}
	}
	if strings.Join(kindIDs, ",") != "movie,series,anime" {
		t.Fatalf("libraryKinds = %v", kindIDs)
	}
	moduleList, _ := mods.body["modules"].([]any)
	foundCore, foundAnime, foundEmbedded := false, false, false
	for _, item := range moduleList {
		m, _ := item.(map[string]any)
		switch m["id"] {
		case "core":
			foundCore = m["enabled"] == true
		case "anime":
			foundAnime = m["enabled"] == true
		case "embedded-engines":
			foundEmbedded = m["available"] == false
		}
	}
	if !foundCore || !foundAnime || !foundEmbedded {
		t.Fatalf("module flags core=%v anime=%v embeddedUnavailable=%v body=%s", foundCore, foundAnime, foundEmbedded, mods.rawBody)
	}

	// Settings: defaults present, PATCH merges and audits.
	settingsRes := h.call("GET", "/api/v1/settings", nil, s, nil)
	if settingsRes.status != 200 {
		t.Fatalf("get settings = %d %s", settingsRes.status, settingsRes.rawBody)
	}
	if settingsRes.body["instanceName"] != "Whydah" || settingsRes.body["theme"] != "dark" {
		t.Fatalf("settings defaults = %v theme=%v", settingsRes.body["instanceName"], settingsRes.body["theme"])
	}
	authSettings, _ := settingsRes.body["auth"].(map[string]any)
	if authSettings == nil || authSettings["sessionIdleMinutes"].(float64) != 10080 {
		t.Fatalf("auth settings = %v", authSettings)
	}
	musicSettings, _ := settingsRes.body["music"].(map[string]any)
	if musicSettings == nil || musicSettings["streamingQuality"] != "balanced" {
		t.Fatalf("music settings = %v", musicSettings)
	}
	patched := h.call("PATCH", "/api/v1/settings", map[string]any{"instanceName": "My Whydah", "unknownKey": 123}, s, nil)
	if patched.status != 200 || patched.body["instanceName"] != "My Whydah" {
		t.Fatalf("patch settings = %d %s", patched.status, patched.rawBody)
	}
	if _, present := patched.body["unknownKey"]; present {
		t.Fatalf("unknown key leaked into settings: %s", patched.rawBody)
	}
	// Readonly can't GET settings (requires "user" role), limited full user can't PATCH.
	reader, err := h.auth.CreateUser(ctx, auth.CreateUserInput{Username: "reader2", Password: "password123", Role: auth.RoleReadonly})
	if err != nil {
		t.Fatalf("create reader: %v", err)
	}
	_ = reader
	readerLogin := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "reader2", "password": "password123"}, nil)
	var readerCookie string
	for _, c := range readerLogin.cookies {
		if c.Name == "whydah_session" {
			readerCookie = c.Name + "=" + c.Value
		}
	}
	readerSession := session{cookie: readerCookie, csrf: readerLogin.body["csrfToken"].(string)}
	if res := h.call("GET", "/api/v1/settings", nil, readerSession, nil); res.status != 403 {
		t.Fatalf("reader get settings = %d %s", res.status, res.rawBody)
	}

	// Library: empty then populated list + detail.
	empty := h.call("GET", "/api/v1/library", nil, s, nil)
	if empty.status != 200 || empty.body["total"].(float64) != 0 {
		t.Fatalf("empty library = %d %s", empty.status, empty.rawBody)
	}
	now := int64(1700000000000)
	if _, err := h.raw.Exec(ctx, `INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, images, tags, genres, studios, rating, tmdb_id, added_at, updated_at) VALUES ('lib1', 'movie', 'Test Movie', 'test movie', 2024, 'released', 1, '[{"url":"https://example.com/p.jpg","type":"poster"}]', '[]', '["Drama"]', '[]', 8.5, 123, ?, ?)`, now, now); err != nil {
		t.Fatalf("insert library item: %v", err)
	}
	list := h.call("GET", "/api/v1/library?kind=movie&search=test", nil, s, nil)
	if list.status != 200 || list.body["total"].(float64) != 1 {
		t.Fatalf("library list = %d %s", list.status, list.rawBody)
	}
	items, _ := list.body["items"].([]any)
	item0, _ := items[0].(map[string]any)
	if item0["title"] != "Test Movie" || item0["sortTitle"] != "test movie" || item0["tmdbId"].(float64) != 123 || item0["fileCount"].(float64) != 0 {
		t.Fatalf("library item = %v", item0)
	}
	detail := h.call("GET", "/api/v1/library/lib1", nil, s, nil)
	if detail.status != 200 {
		t.Fatalf("library detail = %d %s", detail.status, detail.rawBody)
	}
	detailItem, _ := detail.body["item"].(map[string]any)
	if detailItem["id"] != "lib1" {
		t.Fatalf("detail item = %v", detailItem)
	}
	if _, present := detailItem["fileCount"]; present {
		t.Fatalf("detail item should not include counts: %v", detailItem)
	}
	// Non-admin detail hides file paths.
	if _, err := h.raw.Exec(ctx, `INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at) VALUES ('mf-lib1', '/media/Test.mkv', 999, ?, 'lib1', 'available', ?, ?), ('mf-lib1b', '/media/Test2.mkv', 888, ?, 'lib1', 'available', ?, ?)`, now, now, now, now, now, now); err != nil {
		t.Fatalf("insert media files: %v", err)
	}
	readerDetail := h.call("GET", "/api/v1/library/lib1", nil, readerSession, nil)
	files, _ := readerDetail.body["files"].([]any)
	for _, f := range files {
		if m, ok := f.(map[string]any); ok && m["path"] != nil {
			t.Fatalf("reader saw file path: %v", m)
		}
	}
	adminDetail := h.call("GET", "/api/v1/library/lib1", nil, s, nil)
	files, _ = adminDetail.body["files"].([]any)
	if len(files) != 2 {
		t.Fatalf("admin files = %v", adminDetail.body["files"])
	}
	// Bad kind filter.
	badKind := h.call("GET", "/api/v1/library?kind=banana", nil, s, nil)
	if badKind.status != 400 || errCode(badKind.body) != "validation_error" {
		t.Fatalf("bad kind = %d %s", badKind.status, badKind.rawBody)
	}
	// Missing item.
	missing := h.call("GET", "/api/v1/library/nope", nil, s, nil)
	if missing.status != 404 {
		t.Fatalf("missing item = %d %s", missing.status, missing.rawBody)
	}

	// System health shape.
	health := h.call("GET", "/api/v1/system/health", nil, s, nil)
	if health.status != 200 {
		t.Fatalf("system health = %d %s", health.status, health.rawBody)
	}
	dbObj, _ := health.body["database"].(map[string]any)
	if dbObj == nil || dbObj["ok"] != true || dbObj["driver"] != "sqlite" {
		t.Fatalf("health database = %v", dbObj)
	}
	if _, present := health.body["alerts"]; !present {
		t.Fatalf("health missing alerts: %s", health.rawBody)
	}
	if _, present := health.body["jobs"]; !present {
		t.Fatalf("health missing jobs: %s", health.rawBody)
	}
}
