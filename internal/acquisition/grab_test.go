package acquisition

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/downloads"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/release"
	"github.com/faaaaq/whydah/internal/testutil"
)

type fakeAdapter struct {
	addResult downloads.AddResult
	requests  []downloads.AddRequest
}

func (f *fakeAdapter) ID() string      { return "client-1" }
func (f *fakeAdapter) Version() string { return "1.0.0" }
func (f *fakeAdapter) Label() string   { return "Fake QB" }
func (f *fakeAdapter) Kind() string    { return "torrent" }
func (f *fakeAdapter) Test(ctx context.Context) downloads.TestResult {
	return downloads.TestResult{OK: true}
}
func (f *fakeAdapter) DefaultSavePath(ctx context.Context) *string { return nil }
func (f *fakeAdapter) Add(ctx context.Context, request downloads.AddRequest) (downloads.AddResult, error) {
	f.requests = append(f.requests, request)
	return f.addResult, nil
}
func (f *fakeAdapter) List(ctx context.Context) ([]downloads.Download, error) { return nil, nil }
func (f *fakeAdapter) Get(ctx context.Context, id string) (*downloads.Download, error) {
	return nil, nil
}
func (f *fakeAdapter) Pause(ctx context.Context, ids []string) error  { return nil }
func (f *fakeAdapter) Resume(ctx context.Context, ids []string) error { return nil }
func (f *fakeAdapter) Remove(ctx context.Context, id string, deleteFiles bool) error {
	return nil
}
func (f *fakeAdapter) Limits(ctx context.Context) (*downloads.Limits, error) { return nil, nil }
func (f *fakeAdapter) SetLimits(ctx context.Context, limits *downloads.Limits) error {
	return nil
}
func (f *fakeAdapter) Stats(ctx context.Context) (*downloads.Stats, error) { return nil, nil }

func TestGrabParsedRoutesAddsAndPersists(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if _, err := raw.Exec(ctx,
		`INSERT INTO download_clients (id, name, kind, engine, url, category, priority, enabled, download_dir)
		 VALUES ('client-1', 'QB', 'torrent', 'qbittorrent', 'http://localhost:8080', NULL, 1, 1, '/downloads')`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, added_at, updated_at)
		 VALUES ('show-1', 'series', 'Show', 'show', 'continuing', 1, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO episodes (id, item_id, season_number, episode_number, monitored, has_file)
		 VALUES ('ep-1', 'show-1', 1, 2, 1, 0)`); err != nil {
		t.Fatal(err)
	}
	adapter := &fakeAdapter{addResult: downloads.AddResult{ID: "ext-1"}}
	registry := downloads.NewRegistry(raw, nil, logger)
	if err := registry.Register(adapter); err != nil {
		t.Fatal(err)
	}
	eventsBus := events.New(raw, logger)
	service := NewService(Options{DB: raw, Logger: logger, Events: eventsBus, Clients: registry})
	parsed := release.ParseReleaseName("Show.S01E02.1080p.WEB-DL.x264-GRP", release.ParseContext{})
	url := "https://indexer.test/download.torrent"
	indexerID := "idx-1"
	indexerName := "Indexer"
	parsed.DownloadURL = &url
	parsed.IndexerID = &indexerID
	parsed.IndexerName = &indexerName
	parsed.SizeBytes = 123456
	result, err := service.GrabParsed(ctx, "show-1", parsed, "search", GrabExtra{
		EpisodeIDs: []string{"ep-1"}, Score: 123,
		EvaluationReasons: []any{map[string]any{"rule": "Title match", "status": "pass", "detail": "exact"}},
	})
	if err != nil {
		t.Fatalf("grab: %v", err)
	}
	if result.GrabID == "" || result.DownloadID == "" || result.ClientID != "client-1" || result.ClientName != "QB" || result.DownloadIDExternal != "ext-1" {
		t.Fatalf("result = %+v", result)
	}
	if len(adapter.requests) != 1 {
		t.Fatalf("requests = %+v", adapter.requests)
	}
	request := adapter.requests[0]
	if request.Kind != "torrent" || request.Title == nil || *request.Title != parsed.Title ||
		request.Category == nil || *request.Category != "whydah" || request.SavePath == nil || *request.SavePath != "/downloads" ||
		request.Source.Type != "url" || request.Source.Value != url ||
		len(request.Tags) != 2 || request.Tags[0] != "whydah" || request.Tags[1] != "show-1" {
		t.Fatalf("request = %+v", request)
	}
	var decisionID, source, itemID, episodeID, indexer, releaseJSON, reasonsJSON string
	var score, accepted int
	if err := raw.QueryRow(ctx,
		`SELECT id, item_id, episode_id, source, indexer_id, release, score, accepted, reasons FROM release_decisions WHERE item_id = 'show-1'`).
		Scan(&decisionID, &itemID, &episodeID, &source, &indexer, &releaseJSON, &score, &accepted, &reasonsJSON); err != nil {
		t.Fatal(err)
	}
	if itemID != "show-1" || episodeID != "ep-1" || source != "search" || indexer != "idx-1" || score != 123 || accepted != 1 {
		t.Fatalf("decision = %s %s %s %s %d %d", itemID, episodeID, source, indexer, score, accepted)
	}
	var releasePayload map[string]any
	if err := json.Unmarshal([]byte(releaseJSON), &releasePayload); err != nil {
		t.Fatal(err)
	}
	if releasePayload["title"] != parsed.Title || releasePayload["quality"].(float64) != 1080 || releasePayload["group"] != "GRP" {
		t.Fatalf("release payload = %s", releaseJSON)
	}
	if !strings.Contains(reasonsJSON, "Title match") {
		t.Fatalf("reasons = %s", reasonsJSON)
	}
	var grabDownloadID, grabStatus, grabClient string
	if err := raw.QueryRow(ctx, `SELECT decision_id, download_id, status, download_client_id FROM grabs WHERE id = ?`, result.GrabID).
		Scan(&decisionID, &grabDownloadID, &grabStatus, &grabClient); err != nil {
		t.Fatal(err)
	}
	if grabDownloadID != "ext-1" || grabStatus != "queued" || grabClient != "client-1" {
		t.Fatalf("grab = %s %s %s", grabDownloadID, grabStatus, grabClient)
	}
	var downloadTitle, downloadKind, downloadStatus string
	var category sql.NullString
	var size int64
	if err := raw.QueryRow(ctx, `SELECT title, kind, size, status, category FROM downloads WHERE id = ?`, result.DownloadID).
		Scan(&downloadTitle, &downloadKind, &size, &downloadStatus, &category); err != nil {
		t.Fatal(err)
	}
	if downloadTitle != parsed.Title || downloadKind != "torrent" || size != 123456 || downloadStatus != "downloading" || category.Valid {
		t.Fatalf("download = %s %s %d %s %+v", downloadTitle, downloadKind, size, downloadStatus, category)
	}
	var activityTitle, activityMessage, activityItem, activityGrab string
	if err := raw.QueryRow(ctx, `SELECT title, message, item_id, grab_id FROM activity WHERE category = 'grab'`).
		Scan(&activityTitle, &activityMessage, &activityItem, &activityGrab); err != nil {
		t.Fatal(err)
	}
	if activityTitle != `Grabbed "`+parsed.Title+`"` || activityMessage != "via Indexer → QB" || activityItem != "show-1" || activityGrab != result.GrabID {
		t.Fatalf("activity = %s %s %s %s", activityTitle, activityMessage, activityItem, activityGrab)
	}
	var eventPayload string
	if err := raw.QueryRow(ctx, `SELECT payload FROM events_outbox WHERE type = 'release.grabbed'`).Scan(&eventPayload); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(eventPayload, result.GrabID) || !strings.Contains(eventPayload, `"itemId":"show-1"`) {
		t.Fatalf("event = %s", eventPayload)
	}

	titles, err := service.ActiveReleaseTitles(ctx, "show-1")
	if err != nil || !titles[strings.ToLower(parsed.Title)] {
		t.Fatalf("active titles = %+v err=%v", titles, err)
	}
	active, err := service.HasActiveEpisode(ctx, "show-1", []string{"ep-1"})
	if err != nil || !active {
		t.Fatalf("active episode = %v err=%v", active, err)
	}
	none, err := service.HasActiveEpisode(ctx, "show-1", []string{"ep-2"})
	if err != nil || none {
		t.Fatalf("active other = %v err=%v", none, err)
	}

	// Adding the same external id reuses the existing download.
	second, err := service.GrabParsed(ctx, "show-1", parsed, "search", GrabExtra{})
	if err != nil {
		t.Fatalf("second grab: %v", err)
	}
	if second.DownloadID != result.DownloadID || second.GrabID != result.GrabID || second.DownloadIDExternal != "ext-1" {
		t.Fatalf("second = %+v first=%+v", second, result)
	}
	var downloadCount, grabCount int
	if err := raw.QueryRow(ctx, `SELECT (SELECT COUNT(*) FROM downloads), (SELECT COUNT(*) FROM grabs)`).Scan(&downloadCount, &grabCount); err != nil {
		t.Fatal(err)
	}
	if downloadCount != 1 || grabCount != 1 {
		t.Fatalf("counts = %d %d", downloadCount, grabCount)
	}
}

func TestGrabValidationAndMissingClient(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	registry := downloads.NewRegistry(raw, nil, logger)
	service := NewService(Options{DB: raw, Logger: logger, Clients: registry})
	empty := release.ParseReleaseName("Show.S01E01.1080p.WEB-DL.x264-GRP", release.ParseContext{})
	if _, err := service.GrabParsed(ctx, "show-1", empty, "search", GrabExtra{}); err == nil || !strings.Contains(err.Error(), "no download link") {
		t.Fatalf("missing link err = %v", err)
	}
	magnet := "magnet:?xt=urn:btih:0123456789abcdef0123456789abcdef01234567"
	rel := release.ParseReleaseName("Show.S01E01.1080p.WEB-DL.x264-GRP", release.ParseContext{})
	rel.MagnetURL = &magnet
	if _, err := service.GrabParsed(ctx, "show-1", rel, "search", GrabExtra{}); err == nil || !strings.Contains(err.Error(), "No torrent download client is configured") {
		t.Fatalf("missing client err = %v", err)
	}
}
