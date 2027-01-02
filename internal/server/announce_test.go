package server_test

import (
	"context"
	"strings"
	"testing"
)

func TestAnnouncementSourcesPresetsAndParse(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	presets := h.call("GET", "/api/v1/announcements/presets", nil, s, nil)
	if presets.status != 200 {
		t.Fatalf("presets = %d %s", presets.status, presets.rawBody)
	}
	list, _ := presets.body2()
	if len(list) == 0 {
		t.Fatalf("presets empty: %s", presets.rawBody)
	}
	trackerPresets := h.call("GET", "/api/v1/announcements/tracker-presets", nil, s, nil)
	if trackerPresets.status != 200 || !strings.Contains(string(trackerPresets.rawBody), `"id":"iptorrents"`) ||
		!strings.Contains(string(trackerPresets.rawBody), `"host":"irc.iptorrents.com"`) {
		t.Fatalf("tracker presets = %d %s", trackerPresets.status, trackerPresets.rawBody)
	}
	parsed := h.call("POST", "/api/v1/announcements/parse-line", map[string]any{
		"text": "New: [TV] Show.S01E02.1080p.WEB-DL-GRP [1.4 GB]",
	}, s, nil)
	if parsed.status != 200 || parsed.body["title"] != "Show.S01E02.1080p.WEB-DL-GRP" ||
		parsed.body["category"] != "TV" || parsed.body["freeleech"] != false || parsed.body["sizeBytes"] == nil {
		t.Fatalf("parse = %d %s", parsed.status, parsed.rawBody)
	}
	badParse := h.call("POST", "/api/v1/announcements/parse-line", map[string]any{"text": ""}, s, nil)
	if badParse.status != 400 || errCode(badParse.body) != "validation_error" {
		t.Fatalf("bad parse = %d %s", badParse.status, badParse.rawBody)
	}

	emptySources := h.call("GET", "/api/v1/announcements/sources", nil, s, nil)
	if emptySources.status != 200 || strings.TrimSpace(string(emptySources.rawBody)) != "[]" {
		t.Fatalf("empty sources = %d %s", emptySources.status, emptySources.rawBody)
	}
	missingName := h.call("POST", "/api/v1/announcements/sources", map[string]any{"kind": "irc", "settings": map[string]any{}}, s, nil)
	if missingName.status != 400 || errCode(missingName.body) != "validation_error" {
		t.Fatalf("missing name = %d %s", missingName.status, missingName.rawBody)
	}
	missingHost := h.call("POST", "/api/v1/announcements/sources", map[string]any{
		"name": "IRC", "kind": "irc", "settings": map[string]any{"channels": []any{"#announce"}},
	}, s, nil)
	if missingHost.status != 400 || errMessage(missingHost.body) != "IRC sources need a server host" {
		t.Fatalf("missing host = %d %s", missingHost.status, missingHost.rawBody)
	}
	missingChannel := h.call("POST", "/api/v1/announcements/sources", map[string]any{
		"name": "IRC", "kind": "irc", "settings": map[string]any{"host": "irc.example"},
	}, s, nil)
	if missingChannel.status != 400 || errMessage(missingChannel.body) != "IRC sources need at least one channel" {
		t.Fatalf("missing channel = %d %s", missingChannel.status, missingChannel.rawBody)
	}
	rssMissingIndexer := h.call("POST", "/api/v1/announcements/sources", map[string]any{
		"name": "RSS", "kind": "rss", "settings": map[string]any{},
	}, s, nil)
	if rssMissingIndexer.status != 400 || errMessage(rssMissingIndexer.body) != "RSS sources need an indexer" {
		t.Fatalf("rss missing indexer = %d %s", rssMissingIndexer.status, rssMissingIndexer.rawBody)
	}
	saved := h.call("POST", "/api/v1/announcements/sources", map[string]any{
		"name": "IPT IRC", "kind": "irc", "settings": map[string]any{
			"host": "irc.example", "port": 6697, "tls": true, "channels": []any{"#announce"}, "indexerId": "idx",
		},
		"secrets": map[string]any{"serverPassword": "server-secret", "nickservPassword": "nick-secret"},
	}, s, nil)
	if saved.status != 200 {
		t.Fatalf("save source = %d %s", saved.status, saved.rawBody)
	}
	sourceID, _ := saved.body["id"].(string)
	if sourceID == "" || saved.body["name"] != "IPT IRC" || saved.body["kind"] != "irc" ||
		saved.body["enabled"] != true || saved.body["status"] != "idle" || saved.body["hasSecrets"] != true ||
		strings.Contains(string(saved.rawBody), "server-secret") || strings.Contains(string(saved.rawBody), "nick-secret") {
		t.Fatalf("saved = %d %s", saved.status, saved.rawBody)
	}
	var settingsEnc string
	if err := h.raw.QueryRow(ctx, `SELECT settings_enc FROM announce_sources WHERE id = ?`, sourceID).Scan(&settingsEnc); err != nil {
		t.Fatal(err)
	}
	if settingsEnc == "" || strings.Contains(settingsEnc, "server-secret") {
		t.Fatalf("settings_enc = %q", settingsEnc)
	}
	decrypted := map[string]any{}
	if err := h.secrets.DecryptJSON(settingsEnc, &decrypted); err != nil || decrypted["serverPassword"] != "server-secret" {
		t.Fatalf("decrypted = %v err=%v", decrypted, err)
	}
	// Updating without secrets keeps encrypted values.
	updated := h.call("POST", "/api/v1/announcements/sources", map[string]any{
		"id": sourceID, "name": "IPT IRC 2", "kind": "irc", "enabled": false,
		"settings": map[string]any{"host": "irc.example", "channels": []any{"#announce"}},
	}, s, nil)
	if updated.status != 200 || updated.body["enabled"] != false || updated.body["hasSecrets"] != true {
		t.Fatalf("updated = %d %s", updated.status, updated.rawBody)
	}
	var keptEnc string
	if err := h.raw.QueryRow(ctx, `SELECT settings_enc FROM announce_sources WHERE id = ?`, sourceID).Scan(&keptEnc); err != nil || keptEnc != settingsEnc {
		t.Fatalf("kept enc = %q err=%v", keptEnc, err)
	}
	rss := h.call("POST", "/api/v1/announcements/sources", map[string]any{
		"name": "RSS Feed", "kind": "rss", "indexerId": "idx", "settings": map[string]any{"query": "show"},
	}, s, nil)
	if rss.status != 200 || rss.body["hasSecrets"] != false {
		t.Fatalf("rss = %d %s", rss.status, rss.rawBody)
	}
	status := h.call("GET", "/api/v1/announcements/status", nil, s, nil)
	if status.status != 200 {
		t.Fatalf("status = %d %s", status.status, status.rawBody)
	}
	statusRows, _ := status.body2()
	if len(statusRows) != 2 {
		t.Fatalf("status rows = %s", status.rawBody)
	}
	rssID, _ := rss.body["id"].(string)
	testRSS := h.call("POST", "/api/v1/announcements/sources/"+rssID+"/test", nil, s, nil)
	if testRSS.status != 200 || testRSS.body["ok"] != false || testRSS.body["latencyMs"] == nil {
		t.Fatalf("test rss = %d %s", testRSS.status, testRSS.rawBody)
	}
	deleted := h.call("DELETE", "/api/v1/announcements/sources/"+rssID, nil, s, nil)
	if deleted.status != 200 || deleted.body["ok"] != true {
		t.Fatalf("delete source = %d %s", deleted.status, deleted.rawBody)
	}
}

func TestAnnouncementFiltersFeedAndSimulate(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()

	empty := h.call("GET", "/api/v1/announcements/filters", nil, s, nil)
	if empty.status != 200 || strings.TrimSpace(string(empty.rawBody)) != "[]" {
		t.Fatalf("empty filters = %d %s", empty.status, empty.rawBody)
	}
	badFilter := h.call("POST", "/api/v1/announcements/filters", map[string]any{
		"name": "Bad", "filter": map[string]any{"type": "condition", "field": "not-a-field", "operator": "is", "value": "x"},
		"action": map[string]any{"type": "notify"},
	}, s, nil)
	if badFilter.status != 400 || errCode(badFilter.body) != "validation_error" {
		t.Fatalf("bad filter = %d %s", badFilter.status, badFilter.rawBody)
	}
	missingRelease := h.call("POST", "/api/v1/announcements/filters", map[string]any{
		"name": "Grab", "filter": map[string]any{"type": "condition", "field": "resolution", "operator": "greaterThan", "value": 0},
		"action": map[string]any{"type": "grab", "itemId": "nope"},
	}, s, nil)
	if missingRelease.status != 400 || errCode(missingRelease.body) != "bad_request" ||
		errMessage(missingRelease.body) != "The selected library item no longer exists" {
		t.Fatalf("missing release item = %d %s", missingRelease.status, missingRelease.rawBody)
	}
	saved := h.call("POST", "/api/v1/announcements/filters", map[string]any{
		"name": "Acquire", "enabled": true, "sourceIds": []any{"source-1", "indexer:idx"},
		"filter": map[string]any{"type": "group", "logic": "and", "children": []any{
			map[string]any{"type": "condition", "field": "resolution", "operator": "greaterThan", "value": 0},
			map[string]any{"type": "condition", "field": "freeleech", "operator": "is", "value": true},
		}},
		"action": map[string]any{"type": "acquire"}, "cooldownSec": 120, "priority": 5, "dryRun": true,
	}, s, nil)
	if saved.status != 200 || saved.body["id"] == nil {
		t.Fatalf("save filter = %d %s", saved.status, saved.rawBody)
	}
	filterID, _ := saved.body["id"].(string)
	listed := h.call("GET", "/api/v1/announcements/filters", nil, s, nil)
	if listed.status != 200 {
		t.Fatalf("list filters = %d %s", listed.status, listed.rawBody)
	}
	rows, _ := listed.body2()
	if len(rows) != 1 {
		t.Fatalf("filters = %s", listed.rawBody)
	}
	row, _ := rows[0].(map[string]any)
	if row["id"] != filterID || row["name"] != "Acquire" || row["enabled"] != true || row["dryRun"] != true ||
		row["cooldownSec"].(float64) != 120 || row["clientId"] != nil ||
		len(row["sourceIds"].([]any)) != 2 || len(row["sources"].([]any)) != 2 ||
		row["action"].(map[string]any)["type"] != "acquire" {
		t.Fatalf("filter row = %v", row)
	}

	if _, err := h.raw.Exec(ctx,
		`INSERT INTO announcements (id, at, source, guid, release, matched_filter_id, match_score, grabbed, rejected_reason, status)
		 VALUES ('ann-1', 1000, 'IPT IRC', 'guid-1', '{"title":"Release.Title","size":123,"indexer":"IPT"}', ?, 100, 0, 'simulated', 'simulated')`,
		filterID); err != nil {
		t.Fatal(err)
	}
	feed := h.call("GET", "/api/v1/announcements/feed?limit=5", nil, s, nil)
	if feed.status != 200 {
		t.Fatalf("feed = %d %s", feed.status, feed.rawBody)
	}
	feedRows, _ := feed.body2()
	if len(feedRows) != 1 {
		t.Fatalf("feed = %s", feed.rawBody)
	}
	releaseObj, _ := feedRows[0].(map[string]any)["release"].(map[string]any)
	if releaseObj == nil || releaseObj["title"] != "Release.Title" || feedRows[0].(map[string]any)["source"] != "IPT IRC" {
		t.Fatalf("feed row = %v", feedRows[0])
	}

	simulate := h.call("POST", "/api/v1/announcements/simulate", map[string]any{
		"filter":    map[string]any{"type": "condition", "field": "resolution", "operator": "is", "value": 1080},
		"sourceIds": []any{},
	}, s, nil)
	if simulate.status != 200 || strings.TrimSpace(string(simulate.rawBody)) != "[]" {
		t.Fatalf("simulate = %d %s", simulate.status, simulate.rawBody)
	}
	poll := h.call("POST", "/api/v1/announcements/poll", nil, s, nil)
	if poll.status != 200 || poll.body["processed"].(float64) != 0 || poll.body["matched"].(float64) != 0 {
		t.Fatalf("poll = %d %s", poll.status, poll.rawBody)
	}
	deleted := h.call("DELETE", "/api/v1/announcements/filters/"+filterID, nil, s, nil)
	if deleted.status != 200 || deleted.body["ok"] != true {
		t.Fatalf("delete filter = %d %s", deleted.status, deleted.rawBody)
	}
}
