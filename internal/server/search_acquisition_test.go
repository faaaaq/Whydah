package server_test

import (
	"context"
	"encoding/base64"
	"strings"
	"testing"
)

func TestLibrarySearchRoute(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, added_at, updated_at)
		 VALUES ('show-1', 'series', 'Show', 'show', 'continuing', 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	res := h.call("GET", "/api/v1/library/show-1/search", nil, s, nil)
	if res.status != 200 || res.body["itemId"] != "show-1" || res.body["title"] != "Show" {
		t.Fatalf("search = %d %s", res.status, res.rawBody)
	}
	if hits, ok := res.body["hits"].([]any); !ok || len(hits) != 0 {
		t.Fatalf("hits = %v", res.body["hits"])
	}
	if _, ok := res.body["searchedAt"].(float64); !ok {
		t.Fatalf("searchedAt = %v", res.body["searchedAt"])
	}
	scopeMissing := h.call("GET", "/api/v1/library/show-1/search?scope=season", nil, s, nil)
	if scopeMissing.status != 200 || scopeMissing.body["error"] != "Season scope needs a season number" {
		t.Fatalf("scope missing = %d %s", scopeMissing.status, scopeMissing.rawBody)
	}
	episodeMissing := h.call("GET", "/api/v1/library/show-1/search?scope=episode&season=1", nil, s, nil)
	if episodeMissing.status != 200 || episodeMissing.body["error"] != "Episode scope needs a season and episode number" {
		t.Fatalf("episode missing = %d %s", episodeMissing.status, episodeMissing.rawBody)
	}
	notFound := h.call("GET", "/api/v1/library/nope/search", nil, s, nil)
	if notFound.status != 404 {
		t.Fatalf("not found = %d %s", notFound.status, notFound.rawBody)
	}
}

func TestManualTorrentAndGrabRoutes(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	if _, err := h.raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, added_at, updated_at)
		 VALUES ('show-1', 'series', 'Show', 'show', 'continuing', 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	empty := h.call("POST", "/api/v1/library/show-1/manual-torrent", map[string]any{}, s, nil)
	if empty.status != 400 || errCode(empty.body) != "validation_error" ||
		!strings.Contains(string(empty.rawBody), "Provide exactly one of a .torrent file, magnet link, or URL") {
		t.Fatalf("empty = %d %s", empty.status, empty.rawBody)
	}
	both := h.call("POST", "/api/v1/library/show-1/manual-torrent", map[string]any{
		"magnet": "magnet:?xt=abc", "url": "https://example.test/a.torrent",
	}, s, nil)
	if both.status != 400 || errCode(both.body) != "validation_error" {
		t.Fatalf("both = %d %s", both.status, both.rawBody)
	}
	badURL := h.call("POST", "/api/v1/library/show-1/manual-torrent", map[string]any{"url": "not a url"}, s, nil)
	if badURL.status != 400 || errCode(badURL.body) != "validation_error" {
		t.Fatalf("bad url = %d %s", badURL.status, badURL.rawBody)
	}
	badMagnet := h.call("POST", "/api/v1/library/show-1/manual-torrent", map[string]any{"magnet": "http://example.test"}, s, nil)
	if badMagnet.status != 400 || errCode(badMagnet.body) != "bad_request" || errMessage(badMagnet.body) != "Invalid magnet link" {
		t.Fatalf("bad magnet = %d %s", badMagnet.status, badMagnet.rawBody)
	}
	badTorrent := h.call("POST", "/api/v1/library/show-1/manual-torrent", map[string]any{
		"torrentBase64": base64.StdEncoding.EncodeToString([]byte("abc")),
	}, s, nil)
	if badTorrent.status != 400 || errMessage(badTorrent.body) != "That file is not a valid .torrent" {
		t.Fatalf("bad torrent = %d %s", badTorrent.status, badTorrent.rawBody)
	}
	missingItem := h.call("POST", "/api/v1/library/nope/manual-torrent", map[string]any{"magnet": "magnet:?xt=abc"}, s, nil)
	if missingItem.status != 404 {
		t.Fatalf("missing item = %d %s", missingItem.status, missingItem.rawBody)
	}
	noClient := h.call("POST", "/api/v1/library/show-1/manual-torrent", map[string]any{"magnet": "magnet:?xt=abc", "season": 1, "episode": 2}, s, nil)
	if noClient.status != 400 || errCode(noClient.body) != "no_download_client" ||
		!strings.Contains(errMessage(noClient.body), "No torrent download client is configured") {
		t.Fatalf("no client = %d %s", noClient.status, noClient.rawBody)
	}
	var decisions int
	if err := h.raw.QueryRow(ctx, `SELECT COUNT(*) FROM release_decisions WHERE source = 'manual'`).Scan(&decisions); err != nil || decisions != 0 {
		t.Fatalf("decisions = %d err=%v", decisions, err)
	}

	grabMissing := h.call("POST", "/api/v1/library/show-1/grab", map[string]any{}, s, nil)
	if grabMissing.status != 400 || errCode(grabMissing.body) != "validation_error" {
		t.Fatalf("grab missing = %d %s", grabMissing.status, grabMissing.rawBody)
	}
	grabBad := h.call("POST", "/api/v1/library/show-1/grab", map[string]any{"release": "nope"}, s, nil)
	if grabBad.status != 400 || errCode(grabBad.body) != "validation_error" {
		t.Fatalf("grab bad = %d %s", grabBad.status, grabBad.rawBody)
	}
	grabNoLink := h.call("POST", "/api/v1/library/show-1/grab", map[string]any{"release": map[string]any{"title": "Show"}}, s, nil)
	if grabNoLink.status != 400 || errCode(grabNoLink.body) != "bad_request" {
		t.Fatalf("grab no link = %d %s", grabNoLink.status, grabNoLink.rawBody)
	}
	grabNoClient := h.call("POST", "/api/v1/library/show-1/grab", map[string]any{"release": map[string]any{
		"title": "Show S01E01", "downloadUrl": "https://example.test/a.torrent",
	}}, s, nil)
	if grabNoClient.status != 400 || errCode(grabNoClient.body) != "no_download_client" {
		t.Fatalf("grab no client = %d %s", grabNoClient.status, grabNoClient.rawBody)
	}
}
