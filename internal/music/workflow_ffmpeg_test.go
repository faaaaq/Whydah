package music

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/security/secretbox"
	"github.com/faaaaq/whydah/internal/settings"
)

func requireFFmpeg(t *testing.T) {
	t.Helper()
	if err := exec.Command("ffmpeg", "-version").Run(); err != nil {
		t.Skip("ffmpeg not available")
	}
	if err := exec.Command("ffprobe", "-version").Run(); err != nil {
		t.Skip("ffprobe not available")
	}
}

func makeTaggedFLAC(t *testing.T, path string, metadata map[string]string) {
	t.Helper()
	args := []string{"-y", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=0.4"}
	for key, value := range metadata {
		args = append(args, "-metadata", key+"="+value)
	}
	args = append(args, path)
	cmd := exec.Command("ffmpeg", args...)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make flac: %v %s", err, output)
	}
}

func probeTitle(t *testing.T, path string) string {
	t.Helper()
	output, err := exec.Command("ffprobe", "-v", "error", "-show_entries", "format_tags=title", "-of", "default=nw=1:nk=1", path).Output()
	if err != nil {
		t.Fatalf("ffprobe title: %v", err)
	}
	return strings.TrimSpace(string(output))
}

func TestMusicScanFinalizeEditConvertWorkflow(t *testing.T) {
	requireFFmpeg(t)
	ctx := context.Background()
	raw := testMusicDB(t)
	tempDir := t.TempDir()
	storageDir := filepath.Join(tempDir, "storage")
	configDir := filepath.Join(tempDir, "config")
	if err := os.MkdirAll(storageDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(configDir, 0o755); err != nil {
		t.Fatal(err)
	}
	box, err := secretbox.FromEnvOrFile(configDir, "")
	if err != nil {
		t.Fatal(err)
	}
	store := settings.NewStore(raw)
	service := NewService(Deps{
		DB: raw, Secrets: box, Settings: store, ConfigDir: configDir, StorageDir: storageDir,
		FFmpegPath: "ffmpeg", FFprobePath: "ffprobe",
	})
	if err := service.Init(ctx); err != nil {
		t.Fatal(err)
	}
	musicRoot := filepath.Join(storageDir, "Music")
	if err := os.MkdirAll(musicRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	sourceFile := filepath.Join(musicRoot, "Track One.flac")
	makeTaggedFLAC(t, sourceFile, map[string]string{
		"artist": "Test Artist", "album_artist": "Test Artist", "album": "Test Album",
		"title": "Track One", "track": "1/1", "disc": "1", "date": "2024",
	})
	scan, err := service.StartScan(ctx, []string{musicRoot}, false)
	if err != nil {
		t.Fatal(err)
	}
	if err := service.RunScanWalk(ctx, scan.ID); err != nil {
		t.Fatal(err)
	}
	scanDetail, err := service.GetScan(ctx, scan.ID, 1, "", 100)
	if err != nil {
		t.Fatal(err)
	}
	scanRow := scanDetail["scan"].(ScanRow)
	if scanRow.State != "review" || scanRow.MatchedCount != 1 || scanRow.UnresolvedCount != 0 {
		t.Fatalf("scan after walk = %+v files=%+v", scanRow, scanDetail["files"])
	}
	finalized, err := service.RunFinalize(ctx, scan.ID)
	if err != nil {
		t.Fatal(err)
	}
	if rowInt(finalized, "registered") != 1 || rowInt(finalized, "failed") != 0 {
		t.Fatalf("finalize = %+v", finalized)
	}
	organized := filepath.Join(musicRoot, "Test Artist", "Test Album", "01 Track One.flac")
	if _, err := os.Stat(organized); err != nil {
		t.Fatalf("organized file missing: %v", err)
	}
	if _, err := os.Stat(sourceFile); !os.IsNotExist(err) {
		t.Fatalf("original file should be moved, err=%v", err)
	}
	files, err := service.Library.ListFiles(ctx, nil, "", "", "", 1, 100)
	if err != nil {
		t.Fatal(err)
	}
	fileItems := files["items"].([]map[string]any)
	if len(fileItems) != 1 || fileItems[0]["relativePath"] != "Test Artist/Test Album/01 Track One.flac" {
		t.Fatalf("files = %+v", fileItems)
	}
	fileID := fileItems[0]["id"].(string)
	plan, err := service.PreviewEdits(ctx, []string{fileID}, &TagWriteFields{Title: strPtr("Renamed Track")})
	if err != nil {
		t.Fatal(err)
	}
	if plan.Summary.Retag != 1 || plan.Summary.Total != 1 {
		t.Fatalf("preview plan = %+v", plan)
	}
	jobID, err := service.CreateEditJob(ctx, []string{fileID}, plan.PlanHash, &TagWriteFields{Title: strPtr("Renamed Track")})
	if err != nil {
		t.Fatal(err)
	}
	editResult, err := service.RunEditJob(ctx, jobID, nil)
	if err != nil {
		t.Fatal(err)
	}
	if rowInt(editResult, "failed") != 0 || rowInt(editResult, "completed") != 1 {
		t.Fatalf("edit result = %+v", editResult)
	}
	renamed := filepath.Join(musicRoot, "Test Artist", "Test Album", "01 Renamed Track.flac")
	if _, err := os.Stat(renamed); err != nil {
		t.Fatalf("renamed file missing: %v", err)
	}
	if _, err := os.Stat(organized + ".whydah-backup"); err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	if title := probeTitle(t, renamed); title != "Renamed Track" {
		t.Fatalf("renamed title = %q", title)
	}
	rollback, err := service.RollbackEditJob(ctx, jobID)
	if err != nil {
		t.Fatal(err)
	}
	if rowInt(rollback, "restored") != 1 || rowInt(rollback, "failed") != 0 {
		t.Fatalf("rollback = %+v", rollback)
	}
	if _, err := os.Stat(organized); err != nil {
		t.Fatalf("restored file missing: %v", err)
	}
	if _, err := os.Stat(organized + ".whydah-backup"); !os.IsNotExist(err) {
		t.Fatalf("backup should be removed, err=%v", err)
	}
	if title := probeTitle(t, organized); title != "Track One" {
		t.Fatalf("restored title = %q", title)
	}

	// Conversion creates a variant and leaves the original primary.
	queued, deduplicated, err := service.Conversions.Enqueue(ctx, fileID, "opus-high", "library")
	if err != nil || deduplicated || queued.State != "queued" {
		t.Fatalf("enqueue conversion = %+v %v %v", queued, deduplicated, err)
	}
	processed, err := service.Conversions.ProcessQueue(ctx, 5)
	if err != nil || rowInt(processed, "completed") != 1 || rowInt(processed, "failed") != 0 {
		t.Fatalf("process conversions = %+v %v", processed, err)
	}
	files, _ = service.Library.ListFiles(ctx, nil, "", "", "", 1, 100)
	foundVariant := false
	foundOriginal := false
	for _, item := range files["items"].([]map[string]any) {
		if item["variantRole"] == "variant" {
			foundVariant = true
			if item["variantProfile"] != "opus-high" || !strings.HasSuffix(item["relativePath"].(string), " [opus-high].opus") {
				t.Fatalf("variant = %+v", item)
			}
			if _, err := os.Stat(filepath.Join(musicRoot, filepath.FromSlash(item["relativePath"].(string)))); err != nil {
				t.Fatalf("variant file missing: %v", err)
			}
		}
		if item["id"] == fileID {
			foundOriginal = item["variantRole"] == "primary"
		}
	}
	if !foundVariant || !foundOriginal {
		t.Fatalf("conversion files = %+v", files["items"])
	}
	jobs, err := service.Conversions.ListJobs(ctx, 1, 25)
	if err != nil || len(jobs["items"].([]ConversionJobView)) != 1 || jobs["items"].([]ConversionJobView)[0].State != "completed" {
		t.Fatalf("conversion jobs = %+v %v", jobs, err)
	}

	// Direct and live streaming plans.
	info, err := service.StreamInfo(ctx, fileID)
	if err != nil {
		t.Fatal(err)
	}
	source := StreamSourceInfo{FileID: info.File.ID, FileSha256: info.File.Sha256, AbsolutePath: info.AbsolutePath, Format: info.File.Format, BitrateKbps: info.File.Bitrate, DurationMs: info.File.DurationMs}
	direct, err := service.Streaming.Open(ctx, source, StreamRequestOptions{Format: "raw"}, StreamPrefs{StreamingQuality: "original", CacheLimitMb: 512})
	if err != nil || direct.Mode != "direct" || direct.FilePath == "" {
		t.Fatalf("direct plan = %+v %v", direct, err)
	}
	live, err := service.Streaming.Open(ctx, source, StreamRequestOptions{Format: "opus", MaxBitRate: 96}, StreamPrefs{StreamingQuality: "balanced", CacheLimitMb: 512})
	if err != nil {
		t.Fatalf("live plan = %+v %v", live, err)
	}
	data := make([]byte, 1024)
	n, readErr := live.Stream.Read(data)
	_ = live.Stream.Close()
	if live.Release != nil {
		live.Release()
	}
	if n == 0 && readErr != nil {
		t.Fatalf("live stream read: %v", readErr)
	}
	if live.ContentType != "audio/ogg" {
		t.Fatalf("live content type = %q", live.ContentType)
	}
}
