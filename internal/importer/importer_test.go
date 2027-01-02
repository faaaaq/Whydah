package importer

import (
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/release"
	"github.com/faaaaq/whydah/internal/testutil"
)

func intP(v int) *int       { return &v }
func strP(v string) *string { return &v }

func TestAnimeEpisodePairs(t *testing.T) {
	absoluteMap := map[int]catalog.AbsoluteEpisode{
		1: {Season: 1, Episode: 1}, 12: {Season: 1, Episode: 12}, 13: {Season: 2, Episode: 1}, 28: {Season: 2, Episode: 16},
	}
	offsets := map[int]int{1: 0, 2: 12}
	pairs := AnimeEpisodePairs(nil, []int{28}, []int{28}, absoluteMap, offsets)
	if !reflect.DeepEqual(pairs, []EpisodePair{{Season: 2, Episode: 16}}) {
		t.Fatalf("pairs = %+v", pairs)
	}
	pairs = AnimeEpisodePairs(nil, []int{13}, nil, absoluteMap, offsets)
	if !reflect.DeepEqual(pairs, []EpisodePair{{Season: 2, Episode: 1}}) {
		t.Fatalf("bare = %+v", pairs)
	}
	pairs = AnimeEpisodePairs(intP(2), []int{16}, nil, absoluteMap, offsets)
	if !reflect.DeepEqual(pairs, []EpisodePair{{Season: 2, Episode: 16}}) {
		t.Fatalf("offset = %+v", pairs)
	}
	if len(AnimeEpisodePairs(intP(3), []int{1}, nil, absoluteMap, offsets)) != 0 {
		t.Fatal("unknown season should be empty")
	}
	pairs = AnimeEpisodePairs(nil, []int{13, 13}, []int{13}, absoluteMap, offsets)
	if !reflect.DeepEqual(pairs, []EpisodePair{{Season: 2, Episode: 1}}) {
		t.Fatalf("dedup = %+v", pairs)
	}
}

func TestEpisodeTitleExtractionAndMatching(t *testing.T) {
	if got := ExtractEpisodeTitle("Show.S02E05.The.Real.Title.1080p.WEB-DL.x264-GRP.mkv"); got == nil || *got != "The Real Title" {
		t.Fatalf("extract = %v", got)
	}
	if got := ExtractEpisodeTitle("Show - 05 - The Real Title.mkv"); got == nil || *got != "The Real Title" {
		t.Fatalf("absolute = %v", got)
	}
	if got := ExtractEpisodeTitle("Show.S02E05.1080p.WEB-DL.x264-GRP.mkv"); got != nil {
		t.Fatalf("no title = %v", *got)
	}
	episodes := []EpisodeTitleCandidate{
		{ID: "e1", Season: 1, Episode: 1, Title: "The Real Episode Title"},
		{ID: "e2", Season: 1, Episode: 2, Title: "A Completely Different Name"},
		{ID: "e3", Season: 1, Episode: 3, Title: "The Real Episode Title"},
	}
	if matched := MatchEpisodeByTitle([]string{"A Completely Different Name"}, episodes, 0); matched == nil || matched.Episode.ID != "e2" {
		t.Fatalf("match = %+v", matched)
	}
	if matched := MatchEpisodeByTitle([]string{"The Real Episode Title"}, episodes, 0); matched != nil {
		t.Fatalf("ambiguous = %+v", matched)
	}
	if matched := MatchEpisodeByTitle([]string{"Real"}, episodes, 0); matched != nil {
		t.Fatalf("weak = %+v", matched)
	}
}

func TestAnimeAudioVerdict(t *testing.T) {
	dualName := []release.AudioLanguageEvidence{
		{Language: "ja", Source: "title", Confidence: "likely"},
		{Language: "en", Source: "title", Confidence: "likely"},
	}
	verdict := AnimeAudioVerdict([]string{"ja"}, dualName, AnimeAudioConfig{Policy: "english-dub-or-dual"}, "Show S01E01 Dual Audio")
	if verdict.Satisfied {
		t.Fatalf("ja only = %+v", verdict)
	}
	verdict = AnimeAudioVerdict([]string{"ja", "en"}, nil, AnimeAudioConfig{Policy: "english-dub-or-dual"}, "")
	if !verdict.Satisfied {
		t.Fatalf("dual tracks = %+v", verdict)
	}
	verdict = AnimeAudioVerdict(nil, dualName, AnimeAudioConfig{Policy: "english-dub-or-dual"}, "Show Dual Audio")
	if !verdict.Satisfied {
		t.Fatalf("fallback = %+v", verdict)
	}
}

func TestSubtitleSuffixAndSidecars(t *testing.T) {
	if got := SubtitleSuffix("Show.S01E01.mkv", "Show.S01E01"); got != nil {
		t.Fatalf("video ext = %v", *got)
	}
	if got := SubtitleSuffix("Show.S01E01.en.srt", "Show.S01E01"); got == nil || *got != ".en.srt" {
		t.Fatalf("en = %v", got)
	}
	if got := SubtitleSuffix("Show.S01E01.ENG.forced.srt", "Show.S01E01"); got == nil || *got != ".en.forced.srt" {
		t.Fatalf("forced = %v", got)
	}
	if got := SubtitleSuffix("Show.S01E01.srt", "Show.S01E01"); got == nil || *got != ".srt" {
		t.Fatalf("plain = %v", got)
	}
	dir := t.TempDir()
	video := filepath.Join(dir, "Show.S01E01.mkv")
	_ = os.WriteFile(video, []byte("v"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Show.S01E01.en.srt"), []byte("s"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Show.S01E01.fr.forced.ass"), []byte("s"), 0o644)
	_ = os.WriteFile(filepath.Join(dir, "Other.en.srt"), []byte("s"), 0o644)
	subsDir := filepath.Join(dir, "Subs")
	_ = os.MkdirAll(subsDir, 0o755)
	_ = os.WriteFile(filepath.Join(subsDir, "Show.S01E01.de.srt"), []byte("s"), 0o644)
	files := DiscoverSidecarFiles(video)
	sort.Strings(files)
	if len(files) != 3 {
		t.Fatalf("sidecars = %v", files)
	}
	videoFiles, err := CollectVideoFiles(dir, []string{".mkv"})
	if err != nil || len(videoFiles) != 1 || videoFiles[0] != video {
		t.Fatalf("video files = %v err=%v", videoFiles, err)
	}
}

func TestImportFileSeriesAndUpgrade(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := catalog.SeedDefaults(ctx, raw, []string{"movie", "series", "anime"}); err != nil {
		t.Fatal(err)
	}
	catalogSvc := catalog.NewService(raw)
	root := t.TempDir()
	if _, err := raw.Exec(ctx, `INSERT INTO root_folders (id, path, category, naming_preset) VALUES ('root-series', ?, 'series', 'plex')`, root); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, root_folder_id, tvdb_id, quality_profile_id, added_at, updated_at)
		 VALUES ('show-1', 'series', 'Show', 'show', 2020, 'continuing', 1, 'root-series', 98765, NULL, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO episodes (id, item_id, season_number, episode_number, absolute_number, title, monitored, has_file)
		 VALUES ('ep-1', 'show-1', 1, 2, 2, 'The Real Episode Title', 1, 0)`); err != nil {
		t.Fatal(err)
	}
	sourceDir := t.TempDir()
	source := filepath.Join(sourceDir, "Show.S01E02.The.Real.Episode.Title.1080p.WEB-DL.x264-GRP.mkv")
	if err := os.WriteFile(source, []byte("video-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sourceDir, "Show.S01E02.The.Real.Episode.Title.1080p.WEB-DL.x264-GRP.en.srt"), []byte("subs"), 0o644); err != nil {
		t.Fatal(err)
	}
	service := NewService(Options{DB: raw, Logger: logger, Events: events.New(raw, logger), Catalog: catalogSvc})
	result, err := service.ImportFile(ctx, ImportFileInput{SourcePath: source, ItemID: "show-1", Mode: "copy"})
	if err != nil {
		t.Fatalf("import: %v", err)
	}
	absRoot, _ := filepath.Abs(root)
	rel, _ := filepath.Rel(absRoot, result.Path)
	relSlash := filepath.ToSlash(rel)
	if relSlash != "Show (2020) [tvdbid-98765]/Season 01/Show - S01E02 - The Real Episode Title - 1080p SDR.mkv" {
		t.Fatalf("target = %s action=%s", relSlash, result.Action)
	}
	if result.Action != "copy" {
		t.Fatalf("action = %s", result.Action)
	}
	if _, err := os.Stat(result.Path); err != nil {
		t.Fatalf("target missing: %v", err)
	}
	sidecar := strings.TrimSuffix(result.Path, ".mkv") + ".en.srt"
	if data, err := os.ReadFile(sidecar); err != nil || string(data) != "subs" {
		t.Fatalf("sidecar = %q err=%v", string(data), err)
	}
	if _, err := os.Stat(source); err != nil {
		t.Fatalf("source should remain without removeSource: %v", err)
	}
	var mediaID, kind, status, itemID, episodeID string
	var parsedRelease string
	if err := raw.QueryRow(ctx,
		`SELECT id, kind, status, item_id, episode_id, parsed_release FROM media_files WHERE path = ?`, result.Path).
		Scan(&mediaID, &kind, &status, &itemID, &episodeID, &parsedRelease); err != nil {
		t.Fatal(err)
	}
	if kind != "series" || status != "ok" || itemID != "show-1" || episodeID != "ep-1" || mediaID == "" {
		t.Fatalf("media = %s %s %s %s %s", mediaID, kind, status, itemID, episodeID)
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(parsedRelease), &parsed); err != nil || !strings.HasPrefix(parsed["cleanTitle"].(string), "Show") {
		t.Fatalf("parsed = %s err=%v", parsedRelease, err)
	}
	var hasFile int
	if err := raw.QueryRow(ctx, `SELECT has_file FROM episodes WHERE id = 'ep-1'`).Scan(&hasFile); err != nil || hasFile != 1 {
		t.Fatalf("has_file = %d err=%v", hasFile, err)
	}
	var historyAction, reason string
	if err := raw.QueryRow(ctx, `SELECT action, reason FROM file_history WHERE media_file_id = ?`, mediaID).Scan(&historyAction, &reason); err != nil {
		t.Fatal(err)
	}
	if historyAction != "imported" || !strings.Contains(reason, "copy import (Show)") {
		t.Fatalf("history = %s %s", historyAction, reason)
	}
	var activityTitle, eventPayload string
	if err := raw.QueryRow(ctx, `SELECT title FROM activity WHERE category = 'import'`).Scan(&activityTitle); err != nil || activityTitle != "Imported media" {
		t.Fatalf("activity = %s err=%v", activityTitle, err)
	}
	if err := raw.QueryRow(ctx, `SELECT payload FROM events_outbox WHERE type = 'media.imported'`).Scan(&eventPayload); err != nil ||
		!strings.Contains(eventPayload, `"itemId":"show-1"`) || !strings.Contains(eventPayload, mediaID) {
		t.Fatalf("event = %s err=%v", eventPayload, err)
	}

	// Existing target without isUpgrade conflicts.
	if _, err := service.ImportFile(ctx, ImportFileInput{SourcePath: source, ItemID: "show-1", Mode: "copy"}); err == nil || !strings.Contains(err.Error(), "Target file already exists") {
		t.Fatalf("conflict err = %v", err)
	}
	upgraded, err := service.ImportFile(ctx, ImportFileInput{SourcePath: source, ItemID: "show-1", Mode: "copy", IsUpgrade: true, RemoveSource: true})
	if err != nil {
		t.Fatalf("upgrade: %v", err)
	}
	if upgraded.Path != result.Path {
		t.Fatalf("upgraded path = %s", upgraded.Path)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("source should be removed: %v", err)
	}
	var upgradedTitle string
	if err := raw.QueryRow(ctx, `SELECT title FROM activity WHERE category = 'import' AND title = 'Upgraded media'`).Scan(&upgradedTitle); err != nil {
		t.Fatal(err)
	}
}

func TestImportDirectoryAndConflictSkip(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := catalog.SeedDefaults(ctx, raw, []string{"movie", "series", "anime"}); err != nil {
		t.Fatal(err)
	}
	catalogSvc := catalog.NewService(raw)
	root := t.TempDir()
	if _, err := raw.Exec(ctx, `INSERT INTO root_folders (id, path, category, naming_preset) VALUES ('root-movies', ?, 'movies', 'plex')`, root); err != nil {
		t.Fatal(err)
	}
	if _, err := raw.Exec(ctx,
		`INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, root_folder_id, tmdb_id, added_at, updated_at)
		 VALUES ('movie-1', 'movie', 'Movie', 'movie', 2024, 'released', 1, 'root-movies', 12345, 1, 1)`); err != nil {
		t.Fatal(err)
	}
	sourceDir := t.TempDir()
	_ = os.WriteFile(filepath.Join(sourceDir, "Movie.2024.1080p.WEB-DL.x264-GRP.mkv"), []byte("v"), 0o644)
	_ = os.MkdirAll(filepath.Join(sourceDir, "nested"), 0o755)
	_ = os.WriteFile(filepath.Join(sourceDir, "nested", "Movie.2024.1080p.WEB-DL.x264-GRP.nfo"), []byte("n"), 0o644)
	service := NewService(Options{DB: raw, Logger: logger, Catalog: catalogSvc})
	result, err := service.ImportDirectory(ctx, ImportDirectoryInput{ContentPath: sourceDir, ItemID: "movie-1", Mode: "move", VideoExtensions: []string{".mkv"}})
	if err != nil {
		t.Fatalf("import dir: %v", err)
	}
	if len(result.Imported) != 1 || len(result.Skipped) != 0 {
		t.Fatalf("result = %+v", result)
	}
	rel, _ := filepath.Rel(root, result.Imported[0].Path)
	if !strings.HasPrefix(filepath.ToSlash(rel), "Movie (2024) [tmdbid-12345]/") {
		t.Fatalf("rel = %s", rel)
	}
	var count int
	if err := raw.QueryRow(ctx, `SELECT COUNT(*) FROM media_files WHERE item_id = 'movie-1' AND status = 'ok'`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("count = %d err=%v", count, err)
	}
	if _, err := service.ImportDirectory(ctx, ImportDirectoryInput{ContentPath: sourceDir, ItemID: "movie-1", Mode: "copy", VideoExtensions: []string{".mkv"}}); err != nil {
		t.Fatalf("empty dir import: %v", err)
	}
}
