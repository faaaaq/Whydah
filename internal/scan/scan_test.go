package scan

import (
	"context"
	"database/sql"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"

	"github.com/faaaaq/whydah/internal/testutil"
)

func ip(v int) *int       { return &v }
func sp(v string) *string { return &v }

func TestParseFfprobe(t *testing.T) {
	dualAudioProbe := map[string]any{
		"streams": []any{
			map[string]any{
				"index": 0, "codec_type": "video", "codec_name": "hevc", "width": 1920, "height": 1080,
				"avg_frame_rate": "24000/1001", "color_transfer": "smpte2084", "color_primaries": "bt2020", "bits_per_raw_sample": "10",
			},
			map[string]any{"index": 1, "codec_type": "audio", "codec_name": "eac3", "channels": 2, "tags": map[string]any{"language": "jpn"}, "disposition": map[string]any{"default": 1}},
			map[string]any{"index": 2, "codec_type": "audio", "codec_name": "aac", "channels": 2, "tags": map[string]any{"language": "eng", "title": "English Dub"}},
			map[string]any{"index": 3, "codec_type": "subtitle", "codec_name": "ass", "tags": map[string]any{"language": "eng"}, "disposition": map[string]any{"forced": 0}},
		},
		"format": map[string]any{"format_name": "matroska,webm", "duration": "1440.5", "bit_rate": "8000000"},
	}
	result := ParseFfprobe(dualAudioProbe, "test")
	if result.VideoCodec == nil || *result.VideoCodec != "hevc" || result.Resolution != 1080 ||
		len(result.Hdr) != 1 || result.Hdr[0] != "hdr10" || len(result.Audio) != 2 ||
		result.AudioLanguageConfidence != "verified" || result.Subtitles[0].Language == nil || *result.Subtitles[0].Language != "en" ||
		result.DurationMs == nil || *result.DurationMs != 1_440_500 {
		t.Fatalf("result = %+v", result)
	}
	sort.Strings(result.AudioLanguages)
	if !reflect.DeepEqual(result.AudioLanguages, []string{"en", "ja"}) {
		t.Fatalf("languages = %v", result.AudioLanguages)
	}
	noTags := ParseFfprobe(map[string]any{
		"streams": []any{
			map[string]any{"index": 0, "codec_type": "video", "codec_name": "h264", "height": 720},
			map[string]any{"index": 1, "codec_type": "audio", "codec_name": "aac", "channels": 2},
		},
		"format": map[string]any{},
	}, "test")
	if len(noTags.AudioLanguages) != 0 || noTags.AudioLanguageConfidence != "unknown" {
		t.Fatalf("no tags = %+v", noTags)
	}
	if ResolutionFromDimensions(ip(1920), ip(800)) != 1080 || ResolutionFromDimensions(ip(3840), ip(1600)) != 2160 ||
		ResolutionFromDimensions(ip(1280), ip(720)) != 720 || ResolutionFromDimensions(ip(720), ip(480)) != 480 ||
		ResolutionFromDimensions(nil, nil) != 0 {
		t.Fatal("resolution")
	}
	for input, want := range map[string]*string{"jpn": sp("ja"), "eng": sp("en"), "tur": sp("tr"), "tu": sp("tr"), "nld": sp("nl"), "ces": sp("cs"), "und": nil} {
		got := NormalizeLanguage(sp(input))
		if want == nil {
			if got != nil {
				t.Fatalf("normalize %s = %v", input, *got)
			}
		} else if got == nil || *got != *want {
			t.Fatalf("normalize %s = %v", input, got)
		}
	}
}

func TestScannerScanLifecycle(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	ctx := context.Background()
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	root := t.TempDir()
	movie := filepath.Join(root, "Movie.2024.1080p.WEB-DL.x264-GRP.mkv")
	if err := os.WriteFile(movie, []byte("video-data"), 0o644); err != nil {
		t.Fatal(err)
	}
	subDir := filepath.Join(root, "Extras")
	if err := os.MkdirAll(subDir, 0o755); err != nil {
		t.Fatal(err)
	}
	extra := filepath.Join(subDir, "Extra.2024.720p.mkv")
	if err := os.WriteFile(extra, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "notes.txt"), []byte("ignore"), 0o644); err != nil {
		t.Fatal(err)
	}
	scanner := NewLibraryScanner(raw, logger)
	progress := 0
	result, err := scanner.Scan(ctx, ScanOptions{
		RootFolderID: "root", Path: root, Kind: "movie", VideoExtensions: []string{".mkv"},
		BatchSize: 10, OnProgress: func(ScanProgress) { progress++ },
	})
	if err != nil {
		t.Fatalf("scan: %v", err)
	}
	if result.Scanned != 2 || result.Added != 2 || result.Unmapped != 2 || progress != 2 || result.DurationMs < 0 {
		t.Fatalf("result = %+v progress=%d", result, progress)
	}
	var count int
	if err := raw.QueryRow(ctx, `SELECT COUNT(*) FROM media_files WHERE status = 'unmapped'`).Scan(&count); err != nil || count != 2 {
		t.Fatalf("count = %d err=%v", count, err)
	}
	var title, kind, status string
	var season, episode, absolute, year sql.NullInt64
	var parsedRelease string
	if err := raw.QueryRow(ctx, `SELECT parsed_title, kind, status, parsed_year, parsed_season, parsed_episode, parsed_absolute, parsed_release FROM media_files WHERE path = ?`, movie).
		Scan(&title, &kind, &status, &year, &season, &episode, &absolute, &parsedRelease); err != nil {
		t.Fatal(err)
	}
	if title != "Movie" || kind != "movie" || status != "unmapped" || !year.Valid || year.Int64 != 2024 ||
		season.Valid || episode.Valid || absolute.Valid || parsedRelease == "" {
		t.Fatalf("row = %s %s %s year=%v season=%v ep=%v abs=%v release=%s", title, kind, status, year, season, episode, absolute, parsedRelease)
	}
	result, err = scanner.Scan(ctx, ScanOptions{RootFolderID: "root", Path: root, Kind: "movie", VideoExtensions: []string{".mkv"}, BatchSize: 1})
	if err != nil || result.Unchanged != 2 || result.Added != 0 || result.Changed != 0 || result.Removed != 0 {
		t.Fatalf("second scan = %+v err=%v", result, err)
	}
	// Change one file and remove the other.
	if _, err := raw.Exec(ctx, `UPDATE media_files SET analysis_id = 'a1' WHERE path = ?`, extra); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(movie, []byte("video-data-changed"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(extra); err != nil {
		t.Fatal(err)
	}
	result, err = scanner.Scan(ctx, ScanOptions{RootFolderID: "root", Path: root, Kind: "movie", VideoExtensions: []string{".mkv"}, BatchSize: 10})
	if err != nil {
		t.Fatalf("third scan: %v", err)
	}
	if result.Changed != 1 || result.Removed != 1 || result.Unchanged != 0 || result.Scanned != 1 {
		t.Fatalf("third = %+v", result)
	}
	var analysisID sql.NullString
	var missingStatus string
	if err := raw.QueryRow(ctx, `SELECT analysis_id FROM media_files WHERE path = ?`, movie).Scan(&analysisID); err != nil || analysisID.Valid {
		t.Fatalf("analysis = %+v err=%v", analysisID, err)
	}
	if err := raw.QueryRow(ctx, `SELECT status FROM media_files WHERE path = ?`, extra).Scan(&missingStatus); err != nil || missingStatus != "missing" {
		t.Fatalf("missing status = %s err=%v", missingStatus, err)
	}
	// Restoring a missing file brings it back to unmapped.
	if err := os.WriteFile(extra, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	result, err = scanner.Scan(ctx, ScanOptions{RootFolderID: "root", Path: root, Kind: "movie", VideoExtensions: []string{".mkv"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Scanned != 2 {
		t.Fatalf("restore = %+v", result)
	}
	if err := raw.QueryRow(ctx, `SELECT status FROM media_files WHERE path = ?`, extra).Scan(&missingStatus); err != nil || missingStatus != "unmapped" {
		t.Fatalf("restored status = %s err=%v", missingStatus, err)
	}
}
