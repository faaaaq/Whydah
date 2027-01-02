package search

import (
	"context"
	"reflect"
	"testing"

	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/indexers"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/release"
	"github.com/faaaaq/whydah/internal/testutil"
)

type fakeIndexers struct {
	results  []indexers.Result
	lastReq  indexers.SearchRequest
	lastKind string
}

func (f *fakeIndexers) Search(ctx context.Context, kind string, request indexers.SearchRequest) (indexers.SearchOutcome, error) {
	f.lastKind = kind
	f.lastReq = request
	return indexers.SearchOutcome{Results: f.results, Errors: []indexers.SearchError{}}, nil
}

type fakeMetadata struct{}

func (f *fakeMetadata) GetMovie(ctx context.Context, ids metadata.ExternalIds, priority metadata.Priority) (*metadata.MetadataItem, error) {
	return nil, nil
}
func (f *fakeMetadata) GetSeries(ctx context.Context, ids metadata.ExternalIds, priority metadata.Priority) (*metadata.MetadataItem, error) {
	year := 2020
	return &metadata.MetadataItem{
		Title: "Show", OriginalTitle: "Original Show", Year: &year,
		AlternateTitles: []metadata.AlternateTitle{{Title: "Alternate Show"}},
	}, nil
}

func TestSelectLatestMissing(t *testing.T) {
	d1990 := int64(631152000000)
	d2025 := int64(1761955200000)
	d2026a := int64(1796083200000)
	d2026b := int64(1796688000000)
	target := SelectLatestMissing([]MissingEpisode{
		{SeasonNumber: 1, EpisodeNumber: 1, AirDate: &d1990},
		{SeasonNumber: 37, EpisodeNumber: 5, AirDate: &d2025},
		{SeasonNumber: 38, EpisodeNumber: 9, AirDate: &d2026a},
		{SeasonNumber: 38, EpisodeNumber: 10, AirDate: &d2026b},
	})
	if target == nil || target.Season != 38 || !reflect.DeepEqual(target.Episodes, []int{9, 10}) {
		t.Fatalf("target = %+v", target)
	}
	if SelectLatestMissing(nil) != nil {
		t.Fatal("expected nil for empty input")
	}
}

func TestSearchForItemEvaluatesAndPersists(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	if err := catalog.SeedDefaults(ctx, raw, []string{"movie", "series", "anime"}); err != nil {
		t.Fatal(err)
	}
	catalogSvc := catalog.NewService(raw)
	upgrade := true
	profile, err := catalogSvc.SaveQualityProfile(ctx, catalog.SaveQualityProfileInput{
		Name: "Test 1080", Items: []int{10}, UpgradeAllowed: &upgrade,
	})
	if err != nil {
		t.Fatal(err)
	}
	const fixedNow = int64(2_000_000_000_000)
	if _, err := raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, year, quality_profile_id, added_at, updated_at)
		 VALUES ('show-1', 'series', 'Show', 'show', 'continuing', 1, 2020, ?, 1, 1)`, profile.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO episodes (id, item_id, season_number, episode_number, air_date, monitored, has_file)
		 VALUES ('ep-1', 'show-1', 1, 2, ?, 1, 0)`, fixedNow-1000); err != nil {
		t.Fatal(err)
	}
	fake := &fakeIndexers{results: []indexers.Result{{
		Title: "Original Show S01E02 1080p WEB-DL x264-GRP", GUID: "guid-1", Size: 2_000_000_000,
		PublishDate: fixedNow - 86_400_000, Categories: []int{}, IndexerID: "idx", IndexerName: "Indexer",
		IndexerPriority: 10, Flags: []string{}, Attributes: map[string]string{},
	}}}
	service := NewService(Options{
		DB: raw, Catalog: catalogSvc, Indexers: fake, Metadata: &fakeMetadata{},
		Now: func() int64 { return fixedNow },
	})
	response, err := service.SearchForItem(ctx, "show-1", SearchOptions{})
	if err != nil {
		t.Fatalf("search: %v", err)
	}
	if response.ItemID != "show-1" || response.Title != "Show" || response.SearchedAt != fixedNow ||
		len(response.Hits) != 1 || response.Errors == nil {
		t.Fatalf("response = %+v", response)
	}
	if fake.lastKind != "series" || fake.lastReq.Query != "Show" || fake.lastReq.Season == nil || *fake.lastReq.Season != 1 ||
		fake.lastReq.Episode == nil || *fake.lastReq.Episode != 2 || fake.lastReq.Limit == nil || *fake.lastReq.Limit != 100 ||
		fake.lastReq.PackType != "" {
		t.Fatalf("request = %+v kind=%s", fake.lastReq, fake.lastKind)
	}
	hit := response.Hits[0]
	if !hit.Evaluation.Accepted || hit.Release.CleanTitle != "Original Show" || hit.Raw.IndexerID != "idx" {
		t.Fatalf("hit = %+v", hit)
	}
	var accepted int
	var releaseJSON, reasonsJSON string
	if err := raw.QueryRow(ctx, `SELECT accepted, release, reasons FROM release_decisions WHERE item_id = 'show-1' AND source = 'search'`).
		Scan(&accepted, &releaseJSON, &reasonsJSON); err != nil {
		t.Fatalf("decision row: %v", err)
	}
	if accepted != 1 || releaseJSON == "" || reasonsJSON == "" {
		t.Fatalf("decision = %d %s %s", accepted, releaseJSON, reasonsJSON)
	}

	episode := 2
	season := 1
	if _, err := service.SearchForItem(ctx, "show-1", SearchOptions{Scope: "episode", Season: &season, Episode: &episode}); err != nil {
		t.Fatal(err)
	}
	if fake.lastReq.Season == nil || *fake.lastReq.Season != 1 || fake.lastReq.Episode == nil || *fake.lastReq.Episode != 2 {
		t.Fatalf("episode request = %+v", fake.lastReq)
	}
}

func TestEvaluateAnnouncedRelease(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	if err := catalog.SeedDefaults(ctx, raw, []string{"movie", "series", "anime"}); err != nil {
		t.Fatal(err)
	}
	catalogSvc := catalog.NewService(raw)
	upgrade := true
	profile, err := catalogSvc.SaveQualityProfile(ctx, catalog.SaveQualityProfileInput{
		Name: "Any 1080", Items: []int{}, UpgradeAllowed: &upgrade,
	})
	if err != nil {
		t.Fatal(err)
	}
	const fixedNow = int64(2_000_000_000_000)
	if _, err := raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, year, quality_profile_id, added_at, updated_at)
		 VALUES ('show-1', 'series', 'Show', 'show', 'continuing', 1, 2020, ?, 1, 1)`, profile.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO episodes (id, item_id, season_number, episode_number, air_date, monitored, has_file)
		 VALUES ('ep-1', 'show-1', 1, 2, 1, 1, 0)`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, status, monitored, year, quality_profile_id, added_at, updated_at)
		 VALUES ('movie-1', 'movie', 'Movie', 'movie', 'released', 1, 2020, ?, 1, 1)`, profile.ID); err != nil {
		t.Fatal(err)
	}
	service := NewService(Options{
		DB: raw, Catalog: catalogSvc, Indexers: &fakeIndexers{}, Metadata: &fakeMetadata{},
		Now: func() int64 { return fixedNow },
	})
	parsed := release.ParseReleaseName("Show.S01E02.1080p.WEB-DL.x264-GRP", release.ParseContext{})
	indexerID := "idx"
	parsed.IndexerID = &indexerID
	publish := fixedNow - 1000
	parsed.PublishDate = &publish
	result, err := service.EvaluateAnnouncedRelease(ctx, "show-1", parsed)
	if err != nil {
		t.Fatalf("announced: %v", err)
	}
	if result == nil || result.Label != "S01E02" || len(result.EpisodeIDs) != 1 || result.EpisodeIDs[0] != "ep-1" ||
		result.Season == nil || *result.Season != 1 || result.Target == nil || result.Target.Season != 1 ||
		!reflect.DeepEqual(result.Target.Episodes, []int{2}) || !result.Evaluation.Accepted {
		t.Fatalf("result = %+v", result)
	}
	movie := release.ParseReleaseName("Movie.2020.1080p.WEB-DL.x264-GRP", release.ParseContext{})
	announcement, err := service.EvaluateAnnouncedRelease(ctx, "movie-1", movie)
	if err != nil || announcement == nil || announcement.Label != "Movie" || announcement.Target != nil || !announcement.Evaluation.Accepted {
		t.Fatalf("movie = %+v err=%v", announcement, err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, quality_json, status, added_at, last_seen_at)
		 VALUES ('mf-1', '/media/movie.mkv', 1000, 1, 'movie-1', '{}', 'available', 1, 1)`); err != nil {
		t.Fatal(err)
	}
	announcement, err = service.EvaluateAnnouncedRelease(ctx, "movie-1", movie)
	if err != nil || announcement != nil {
		t.Fatalf("movie with existing file = %+v err=%v", announcement, err)
	}
}
