package importlists

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/testutil"
)

type fakeProvider struct {
	trending []metadata.SearchResult
	popular  []metadata.SearchResult
}

func (f *fakeProvider) ID() string      { return "tmdb" }
func (f *fakeProvider) Version() string { return "1.0.0" }
func (f *fakeProvider) Label() string   { return "Fake" }
func (f *fakeProvider) Capabilities() []metadata.Capability {
	return []metadata.Capability{
		metadata.CapabilitySearch, metadata.CapabilityMovie, metadata.CapabilitySeries,
		metadata.CapabilityEpisodes, metadata.CapabilityTrending,
	}
}
func (f *fakeProvider) DefaultPriority() int { return 10 }
func (f *fakeProvider) Search(ctx context.Context, query string, kind metadata.Kind) ([]metadata.SearchResult, error) {
	return nil, nil
}
func (f *fakeProvider) GetMovie(ctx context.Context, ids metadata.ExternalIds) (*metadata.MetadataItem, error) {
	return &metadata.MetadataItem{
		Provider: "tmdb", Kind: metadata.KindMovie, IDs: ids, Title: "New Movie", Year: intPtr(2024),
		Images: []metadata.ImageRef{}, Genres: []string{}, AlternateTitles: []metadata.AlternateTitle{},
	}, nil
}
func (f *fakeProvider) GetSeries(ctx context.Context, ids metadata.ExternalIds) (*metadata.MetadataItem, error) {
	return &metadata.MetadataItem{
		Provider: "tmdb", Kind: metadata.KindSeries, IDs: ids, Title: "New Series", Year: intPtr(2023),
		Images: []metadata.ImageRef{}, Genres: []string{}, AlternateTitles: []metadata.AlternateTitle{},
	}, nil
}
func (f *fakeProvider) GetEpisodes(ctx context.Context, ids metadata.ExternalIds, season int) ([]metadata.EpisodeMetadata, error) {
	return []metadata.EpisodeMetadata{}, nil
}
func (f *fakeProvider) Trending(ctx context.Context, kind metadata.Kind, window string) ([]metadata.SearchResult, error) {
	return f.trending, nil
}
func (f *fakeProvider) Popular(ctx context.Context, kind metadata.Kind) ([]metadata.SearchResult, error) {
	return f.popular, nil
}

func intPtr(v int) *int { return &v }

func TestImportListSaveListAndSync(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := catalog.SeedDefaults(ctx, raw, []string{"movie", "series", "anime"}); err != nil {
		t.Fatalf("seed defaults: %v", err)
	}
	if _, err := raw.Exec(ctx, `INSERT INTO root_folders (id, path, category) VALUES ('root-movies', '/media/movies', 'movies')`); err != nil {
		t.Fatal(err)
	}
	var profileID string
	if err := raw.QueryRow(ctx, `SELECT id FROM quality_profiles ORDER BY name LIMIT 1`).Scan(&profileID); err != nil {
		t.Fatal(err)
	}
	registry := providers.NewRegistry[metadata.Provider]("metadata", "1", logger)
	fake := &fakeProvider{
		trending: []metadata.SearchResult{
			{Provider: "tmdb", IDs: metadata.ExternalIds{Tmdb: 100}, Title: "New Movie", Kind: metadata.KindMovie},
			{Provider: "tmdb", IDs: metadata.ExternalIds{Tmdb: 555}, Title: "Owned", Kind: metadata.KindMovie},
			{Provider: "tmdb", IDs: metadata.ExternalIds{Tmdb: 0}, Title: "No TMDB", Kind: metadata.KindMovie},
		},
		popular: []metadata.SearchResult{
			{Provider: "tmdb", IDs: metadata.ExternalIds{Tmdb: 200}, Title: "Popular Movie", Kind: metadata.KindMovie},
		},
	}
	if err := registry.Register(fake); err != nil {
		t.Fatal(err)
	}
	metadataSvc := metadata.NewService(metadata.Options{DB: raw, Registry: registry, Logger: logger})
	catalogSvc := catalog.NewService(raw)
	if _, err := raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, tmdb_id, added_at, updated_at)
		 VALUES ('owned', 'movie', 'Owned', 'owned', 'released', 1, 555, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	service := NewService(Options{DB: raw, Logger: logger, Metadata: metadataSvc, Catalog: catalogSvc})

	lists, err := service.List(ctx)
	if err != nil || len(lists) != 0 {
		t.Fatalf("empty list = %+v err=%v", lists, err)
	}
	if _, err := service.Save(ctx, SaveInput{Kind: "tmdb-trending-movie", Name: "   "}); err == nil || !strings.Contains(err.Error(), "List name is required") {
		t.Fatalf("blank name err = %v", err)
	}
	enabled := true
	saved, err := service.Save(ctx, SaveInput{
		Kind: "tmdb-trending-movie", Name: "  Trending  ", Settings: map[string]any{"rootFolderId": "root-movies", "qualityProfileId": profileID},
		AutoMonitor: true, SyncIntervalMin: 60, Enabled: &enabled,
	})
	if err != nil {
		t.Fatalf("save list: %v", err)
	}
	if saved.ID == "" || saved.Name != "Trending" || saved.Kind != "tmdb-trending-movie" || !saved.AutoMonitor ||
		saved.SyncIntervalMin != 60 || !saved.Enabled || saved.LastSyncAt != nil ||
		saved.Settings["rootFolderId"] != "root-movies" || saved.Settings["qualityProfileId"] != profileID {
		t.Fatalf("saved list = %+v", saved)
	}
	if lists, err := service.List(ctx); err != nil || len(lists) != 1 || lists[0].ID != saved.ID {
		t.Fatalf("list = %+v err=%v", lists, err)
	}

	result, err := service.Sync(ctx, saved.ID)
	if err != nil {
		t.Fatalf("sync: %v", err)
	}
	if result.Found != 3 || result.Added != 1 || result.Skipped != 2 {
		t.Fatalf("sync result = %+v", result)
	}
	var title string
	var monitored int
	var tmdbID int
	if err := raw.QueryRow(ctx, `SELECT title, monitored, tmdb_id FROM library_items WHERE id != 'owned'`).Scan(&title, &monitored, &tmdbID); err != nil {
		t.Fatalf("read added item: %v", err)
	}
	if title != "New Movie" || monitored != 1 || tmdbID != 100 {
		t.Fatalf("added item = %s %d %d", title, monitored, tmdbID)
	}
	var lastSync *int64
	if err := raw.QueryRow(ctx, `SELECT last_sync_at FROM import_lists WHERE id = ?`, saved.ID).Scan(&lastSync); err != nil || lastSync == nil || *lastSync == 0 {
		t.Fatalf("last_sync_at = %v err=%v", lastSync, err)
	}
	var activityTitle, activityMessage string
	if err := raw.QueryRow(ctx, `SELECT title, message FROM activity WHERE title = ?`, "Import list: Trending").Scan(&activityTitle, &activityMessage); err != nil ||
		activityMessage != "3 titles · 1 added · 2 already in library" {
		t.Fatalf("activity = %q %q err=%v", activityTitle, activityMessage, err)
	}
	if _, err := raw.Exec(ctx, `UPDATE import_lists SET last_sync_at = ? WHERE id = ?`, *lastSync, saved.ID); err != nil {
		t.Fatal(err)
	}
	if synced := service.SyncDue(ctx); synced != 0 {
		t.Fatalf("syncDue immediately = %d", synced)
	}
	if _, err := raw.Exec(ctx, `UPDATE import_lists SET last_sync_at = 1 WHERE id = ?`, saved.ID); err != nil {
		t.Fatal(err)
	}
	if synced := service.SyncDue(ctx); synced != 1 {
		t.Fatalf("syncDue due = %d", synced)
	}
	var count int
	if err := raw.QueryRow(ctx, `SELECT COUNT(*) FROM library_items WHERE tmdb_id = 100`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicate item count = %d err=%v", count, err)
	}
	// Popular list syncs too.
	popularList, err := service.Save(ctx, SaveInput{Kind: "tmdb-popular-movie", Name: "Popular", Settings: map[string]any{"rootFolderId": "root-movies", "qualityProfileId": profileID}})
	if err != nil {
		t.Fatal(err)
	}
	popularResult, err := service.Sync(ctx, popularList.ID)
	if err != nil || popularResult.Found != 1 || popularResult.Added != 1 || popularResult.Skipped != 0 {
		t.Fatalf("popular sync = %+v err=%v", popularResult, err)
	}
	if _, err := service.Sync(ctx, "nope"); err == nil || !strings.Contains(err.Error(), "Import list not found") {
		t.Fatalf("missing sync err = %v", err)
	}
	if err := service.Remove(ctx, saved.ID); err != nil {
		t.Fatal(err)
	}
	if err := service.Remove(ctx, popularList.ID); err != nil {
		t.Fatal(err)
	}
	if lists, err := service.List(ctx); err != nil || len(lists) != 0 {
		t.Fatalf("after remove = %+v err=%v", lists, err)
	}
}
