package server_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func serverFFmpegAvailable(t *testing.T) {
	t.Helper()
	if err := exec.Command("ffmpeg", "-version").Run(); err != nil {
		t.Skip("ffmpeg not available")
	}
	if err := exec.Command("ffprobe", "-version").Run(); err != nil {
		t.Skip("ffprobe not available")
	}
}

func makeServerFLAC(t *testing.T, path string) {
	t.Helper()
	cmd := exec.Command("ffmpeg", "-y", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1",
		"-metadata", "artist=Test Artist", "-metadata", "album_artist=Test Artist",
		"-metadata", "album=Test Album", "-metadata", "title=Track One",
		"-metadata", "track=1/1", "-metadata", "disc=1", "-metadata", "date=2024", path)
	if output, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("make flac: %v %s", err, output)
	}
}

func TestMusicScanDeliveryRoutesWithFFmpeg(t *testing.T) {
	serverFFmpegAvailable(t)
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	musicRoot := t.TempDir()
	source := filepath.Join(musicRoot, "Track One.flac")
	makeServerFLAC(t, source)
	if res := h.call("POST", "/api/v1/music/roots", map[string]any{"path": musicRoot}, s, nil); res.status != 200 {
		t.Fatalf("add root = %d %s", res.status, res.rawBody)
	}
	scanRes := h.call("POST", "/api/v1/music/scans", map[string]any{"roots": []string{musicRoot}}, s, nil)
	if scanRes.status != 202 {
		t.Fatalf("create scan = %d %s", scanRes.status, scanRes.rawBody)
	}
	scanID := scanRes.body["scan"].(map[string]any)["id"].(string)
	if err := h.srv.Music().RunScanWalk(ctx, scanID); err != nil {
		t.Fatalf("run scan walk: %v", err)
	}
	detail := h.call("GET", "/api/v1/music/scans/"+scanID, nil, s, nil)
	if detail.status != 200 {
		t.Fatalf("scan detail = %d %s", detail.status, detail.rawBody)
	}
	scanObj := detail.body["scan"].(map[string]any)
	if scanObj["state"] != "review" || scanObj["matchedCount"].(float64) != 1 || scanObj["unresolvedCount"].(float64) != 0 {
		t.Fatalf("scan detail = %s", detail.rawBody)
	}
	if _, err := h.srv.Music().RunFinalize(ctx, scanID); err != nil {
		t.Fatalf("run finalize: %v", err)
	}
	organized := filepath.Join(musicRoot, "Test Artist", "Test Album", "01 Track One.flac")
	if _, err := os.Stat(organized); err != nil {
		t.Fatalf("organized file missing: %v", err)
	}
	if _, err := os.Stat(source); !os.IsNotExist(err) {
		t.Fatalf("source should have moved, err=%v", err)
	}
	albums := h.call("GET", "/api/v1/music/albums?query=Test", nil, s, nil)
	if albums.status != 200 || albums.body["total"].(float64) != 1 {
		t.Fatalf("albums = %d %s", albums.status, albums.rawBody)
	}
	albumItem := albums.body["items"].([]any)[0].(map[string]any)
	if albumItem["title"] != "Test Album" || albumItem["artistName"] != "Test Artist" || albumItem["fileCount"].(float64) != 1 {
		t.Fatalf("album = %v", albumItem)
	}
	artists := h.call("GET", "/api/v1/music/artists?page=1&limit=1", nil, s, nil)
	if artists.status != 200 || artists.body["total"].(float64) != 1 {
		t.Fatalf("artists = %d %s", artists.status, artists.rawBody)
	}
	tracks := h.call("GET", "/api/v1/music/tracks?sort=title&page=1&limit=1", nil, s, nil)
	if tracks.status != 200 || tracks.body["total"].(float64) != 1 || tracks.body["items"].([]any)[0].(map[string]any)["title"] != "Track One" {
		t.Fatalf("tracks = %d %s", tracks.status, tracks.rawBody)
	}
	files := h.call("GET", "/api/v1/music/files", nil, s, nil)
	if files.status != 200 || len(files.body["items"].([]any)) != 1 {
		t.Fatalf("files = %d %s", files.status, files.rawBody)
	}
	file := files.body["items"].([]any)[0].(map[string]any)
	fileID := file["id"].(string)
	if file["relativePath"] != "Test Artist/Test Album/01 Track One.flac" {
		t.Fatalf("file = %v", file)
	}
	player := h.call("GET", "/api/v1/music/player/tracks", nil, s, nil)
	if player.status != 200 || player.body["total"].(float64) != 1 {
		t.Fatalf("player = %d %s", player.status, player.rawBody)
	}
	stream := h.call("GET", "/api/v1/music/files/"+fileID+"/stream?format=raw", nil, s, map[string]string{"Range": "bytes=0-99"})
	if stream.status != 206 || !strings.HasPrefix(stream.header.Get("content-range"), "bytes 0-99/") || stream.header.Get("content-length") != "100" || len(stream.rawBody) != 100 {
		t.Fatalf("raw stream = %d headers=%v len=%d", stream.status, stream.header, len(stream.rawBody))
	}
	live := h.call("GET", "/api/v1/music/files/"+fileID+"/stream?format=opus&maxBitRate=96", nil, s, nil)
	if live.status != 200 || !strings.Contains(live.header.Get("content-type"), "audio/ogg") || len(live.rawBody) < 100 {
		t.Fatalf("live stream = %d headers=%v len=%d", live.status, live.header, len(live.rawBody))
	}
	export := h.call("GET", "/api/v1/music/files/"+fileID+"/export?profile=mp3-maximum", nil, s, nil)
	if export.status != 200 || !strings.Contains(export.header.Get("content-type"), "audio/mpeg") || !strings.Contains(export.header.Get("content-disposition"), ".mp3") || len(export.rawBody) < 100 {
		t.Fatalf("export = %d headers=%v len=%d", export.status, export.header, len(export.rawBody))
	}
	queued := h.call("POST", "/api/v1/music/conversions", map[string]any{"fileId": fileID, "profile": "opus-high", "kind": "library"}, s, nil)
	if queued.status != 202 {
		t.Fatalf("queue conversion = %d %s", queued.status, queued.rawBody)
	}
	processed, err := h.srv.Music().Conversions.ProcessQueue(ctx, 5)
	if err != nil || rowIntServer(processed, "completed") != 1 || rowIntServer(processed, "failed") != 0 {
		t.Fatalf("process conversion = %+v %v", processed, err)
	}
	filesAfter := h.call("GET", "/api/v1/music/files", nil, s, nil)
	if filesAfter.status != 200 || len(filesAfter.body["items"].([]any)) != 2 {
		t.Fatalf("files after conversion = %d %s", filesAfter.status, filesAfter.rawBody)
	}
	foundVariant := false
	for _, raw := range filesAfter.body["items"].([]any) {
		item := raw.(map[string]any)
		if item["variantRole"] == "variant" {
			foundVariant = true
			if item["variantProfile"] != "opus-high" || !strings.HasSuffix(item["relativePath"].(string), " [opus-high].opus") {
				t.Fatalf("variant = %v", item)
			}
		}
	}
	if !foundVariant {
		t.Fatalf("variant missing = %s", filesAfter.rawBody)
	}
	conversionList := h.call("GET", "/api/v1/music/conversions", nil, s, nil)
	if conversionList.status != 200 || conversionList.body["total"].(float64) != 1 || conversionList.body["items"].([]any)[0].(map[string]any)["state"] != "completed" {
		t.Fatalf("conversions = %d %s", conversionList.status, conversionList.rawBody)
	}
	preview := h.call("POST", "/api/v1/music/optimize/preview", map[string]any{"profile": "opus-balanced", "all": true}, s, nil)
	if preview.status != 200 || preview.body["eligible"].(float64) < 1 {
		t.Fatalf("optimize preview = %d %s", preview.status, preview.rawBody)
	}
	apply := h.call("POST", "/api/v1/music/optimize/apply", map[string]any{"profile": "opus-balanced", "fileIds": []string{fileID}}, s, nil)
	if apply.status != 200 || apply.body["queued"].(float64) != 1 {
		t.Fatalf("optimize apply = %d %s", apply.status, apply.rawBody)
	}
}

func rowIntServer(row map[string]any, key string) int {
	switch value := row[key].(type) {
	case int:
		return value
	case int64:
		return int(value)
	case float64:
		return int(value)
	default:
		return 0
	}
}
