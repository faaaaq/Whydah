package server_test

import (
	"context"
	"encoding/json"
	"testing"
)

func TestCollectionsAndCalendar(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	now := int64(1700000000000)
	if _, err := h.raw.Exec(ctx, `INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, images, genres, rating, theatrical_release_date, added_at, updated_at) VALUES ('col-item-1', 'movie', 'Collection Movie', 'collection movie', 2024, 'released', 1, '[{"url":"https://example.com/poster.jpg","type":"poster"}]', '["Drama"]', 8.0, ?, ?, ?)`, now, now, now); err != nil {
		t.Fatalf("insert movie: %v", err)
	}
	if _, err := h.raw.Exec(ctx, `INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, images, added_at, updated_at) VALUES ('col-item-2', 'series', 'Collection Show', 'collection show', 2023, 'Returning Series', 1, '[]', ?, ?)`, now, now); err != nil {
		t.Fatalf("insert series: %v", err)
	}
	if _, err := h.raw.Exec(ctx, `INSERT INTO episodes (id, item_id, season_number, episode_number, air_date, title, monitored, has_file) VALUES ('ep1', 'col-item-2', 1, 1, ?, 'Pilot', 1, 1), ('ep2', 'col-item-2', 1, 2, ?, 'Second', 1, 0)`, now, now+86400000); err != nil {
		t.Fatalf("insert episodes: %v", err)
	}

	// Smart collection by genre.
	created := h.call("POST", "/api/v1/collections", map[string]any{
		"name": "Dramas", "rules": map[string]any{"genres": []string{"Drama"}},
	}, s, nil)
	if created.status != 200 {
		t.Fatalf("create collection = %d %s", created.status, created.rawBody)
	}
	if created.body["itemCount"].(float64) != 1 {
		t.Fatalf("smart collection count = %v", created.body)
	}
	collectionID, _ := created.body["id"].(string)

	list := h.call("GET", "/api/v1/collections", nil, s, nil)
	if list.status != 200 {
		t.Fatalf("list collections = %d %s", list.status, list.rawBody)
	}
	var collections []map[string]any
	if err := json.Unmarshal(list.rawBody, &collections); err != nil || len(collections) != 1 {
		t.Fatalf("collections = %d err=%v", len(collections), err)
	}
	if collections[0]["posters"] == nil {
		t.Fatalf("collection posters missing: %s", list.rawBody)
	}
	posters, _ := collections[0]["posters"].([]any)
	if len(posters) != 1 || posters[0] != "https://example.com/poster.jpg" {
		t.Fatalf("posters = %v", posters)
	}

	detail := h.call("GET", "/api/v1/collections/"+collectionID, nil, s, nil)
	if detail.status != 200 {
		t.Fatalf("get collection = %d %s", detail.status, detail.rawBody)
	}
	items, _ := detail.body["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("collection items = %v", detail.body["items"])
	}

	// Manual membership.
	added := h.call("POST", "/api/v1/collections/"+collectionID+"/items", map[string]any{"itemIds": []string{"col-item-2", "col-item-2"}}, s, nil)
	if added.status != 200 || added.body["added"].(float64) != 1 {
		t.Fatalf("add items = %d %s", added.status, added.rawBody)
	}
	detail2 := h.call("GET", "/api/v1/collections/"+collectionID, nil, s, nil)
	coll2, _ := detail2.body["collection"].(map[string]any)
	if coll2["itemCount"].(float64) != 2 {
		t.Fatalf("collection after add = %v", coll2)
	}
	removed := h.call("DELETE", "/api/v1/collections/"+collectionID+"/items/col-item-2", nil, s, nil)
	if removed.status != 200 {
		t.Fatalf("remove item = %d %s", removed.status, removed.rawBody)
	}
	missing := h.call("GET", "/api/v1/collections/nope", nil, s, nil)
	if missing.status != 404 {
		t.Fatalf("missing collection = %d %s", missing.status, missing.rawBody)
	}

	// Calendar: movie theatrical + episodes in window.
	from := now - 1000
	to := now + 30*86400000
	cal := h.call("GET", "/api/v1/calendar?from="+itoa64(from)+"&to="+itoa64(to), nil, s, nil)
	if cal.status != 200 {
		t.Fatalf("calendar = %d %s", cal.status, cal.rawBody)
	}
	var events []map[string]any
	if err := json.Unmarshal(cal.rawBody, &events); err != nil {
		t.Fatalf("calendar parse: %v body=%s", err, cal.rawBody)
	}
	var kinds []string
	for _, event := range events {
		kinds = append(kinds, event["kind"].(string))
	}
	// 1 movie (theatrical) + 2 episodes.
	if len(events) != 3 {
		t.Fatalf("calendar events = %d %s", len(events), cal.rawBody)
	}
	// Episode events carry season/episode; finale flags on last episode of season.
	var lastEpisode map[string]any
	for _, event := range events {
		if event["episode"] != nil && event["episode"].(float64) == 2 {
			lastEpisode = event
		}
	}
	if lastEpisode == nil || lastEpisode["seasonFinale"] != true || lastEpisode["seriesFinale"] != false {
		t.Fatalf("finale flags = %v body=%s", lastEpisode, cal.rawBody)
	}
	// Kinds filter.
	moviesOnly := h.call("GET", "/api/v1/calendar?from="+itoa64(from)+"&to="+itoa64(to)+"&kinds=movie", nil, s, nil)
	var movieEvents []map[string]any
	_ = json.Unmarshal(moviesOnly.rawBody, &movieEvents)
	if len(movieEvents) != 1 || movieEvents[0]["releaseType"] != "theatrical" {
		t.Fatalf("movie calendar = %s", moviesOnly.rawBody)
	}
	// Empty kinds => [].
	none := h.call("GET", "/api/v1/calendar?kinds=banana", nil, s, nil)
	if none.status != 200 || string(none.rawBody) != "[]" {
		t.Fatalf("banana kinds = %d %s", none.status, none.rawBody)
	}

	// Delete collection.
	deleted := h.call("DELETE", "/api/v1/collections/"+collectionID, nil, s, nil)
	if deleted.status != 200 {
		t.Fatalf("delete collection = %d %s", deleted.status, deleted.rawBody)
	}
}

func itoa64(value int64) string {
	return jsonNumber(value)
}

func jsonNumber(value int64) string {
	encoded, _ := json.Marshal(value)
	return string(encoded)
}
