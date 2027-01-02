package artwork

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/faaaaq/whydah/internal/testutil"
)

func renderPNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 8, 8))
	for y := 0; y < 8; y++ {
		for x := 0; x < 8; x++ {
			img.Set(x, y, color.RGBA{10, 200, 30, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestCachedImageFetchesOnceAndThenUsesDisk(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	service := NewService(raw, t.TempDir(), nil)
	data := renderPNG(t)
	hits := 0
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits++
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(data)
	}))
	defer server.Close()
	service.imageClient = server.Client()
	service.imageHosts = map[string]bool{"127.0.0.1": true}
	ctx := context.Background()
	posterURL := server.URL + "/poster.png"

	first, err := service.CachedImage(ctx, posterURL)
	if err != nil {
		t.Fatalf("first cached image: %v", err)
	}
	if first.MIME != "image/png" || !bytes.Equal(first.Data, data) {
		t.Fatalf("first image = %q len=%d", first.MIME, len(first.Data))
	}
	second, err := service.CachedImage(ctx, posterURL)
	if err != nil {
		t.Fatalf("second cached image: %v", err)
	}
	if !bytes.Equal(second.Data, data) {
		t.Fatalf("second image bytes differ")
	}
	if hits != 1 {
		t.Fatalf("upstream hits = %d, want 1", hits)
	}
	sum := sha256.Sum256([]byte(posterURL))
	var count int
	if err := raw.QueryRow(ctx, `SELECT COUNT(*) FROM artwork_cache WHERE url_hash = ?`, hex.EncodeToString(sum[:])).Scan(&count); err != nil {
		t.Fatalf("query artwork_cache: %v", err)
	}
	if count != 1 {
		t.Fatalf("artwork_cache rows = %d, want 1", count)
	}
}

func TestPruneImageCacheRemovesExpiredAndOverBudgetEntries(t *testing.T) {
	ctx := context.Background()
	raw := testutil.MigratedSQLite(t)
	service := NewService(raw, t.TempDir(), nil)
	dir := t.TempDir()
	now := time.Now().UnixMilli()
	entries := []struct {
		id        string
		fetchedAt int64
		keep      bool
	}{
		{id: "newest", fetchedAt: now, keep: true},
		{id: "second", fetchedAt: now - 1000, keep: false},
		{id: "expired", fetchedAt: now - (200 * 24 * time.Hour).Milliseconds(), keep: false},
	}
	for _, entry := range entries {
		path := filepath.Join(dir, entry.id+".img")
		if err := os.WriteFile(path, bytes.Repeat([]byte{1}, 10), 0o644); err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256([]byte(entry.id))
		if _, err := raw.Exec(ctx, `INSERT INTO artwork_cache (id, url_hash, url, path, content_type, size, fetched_at) VALUES (?, ?, ?, ?, 'image/jpeg', 10, ?)`,
			entry.id, hex.EncodeToString(sum[:]), "https://image.tmdb.org/t/p/w500/"+entry.id+".jpg", path, entry.fetchedAt); err != nil {
			t.Fatal(err)
		}
	}
	pruned, err := service.PruneImageCache(ctx, ImageCachePruneOptions{MaxAge: 180 * 24 * time.Hour, MaxBytes: 15})
	if err != nil {
		t.Fatal(err)
	}
	if pruned.Deleted != 2 || pruned.FreedBytes != 20 {
		t.Fatalf("prune result = %+v, want deleted=2 freed=20", pruned)
	}
	for _, entry := range entries {
		_, statErr := os.Stat(filepath.Join(dir, entry.id+".img"))
		if entry.keep && statErr != nil {
			t.Fatalf("expected %s to remain: %v", entry.id, statErr)
		}
		if !entry.keep && !os.IsNotExist(statErr) {
			t.Fatalf("expected %s to be removed, stat err=%v", entry.id, statErr)
		}
	}
	var remaining int
	if err := raw.QueryRow(ctx, `SELECT COUNT(*) FROM artwork_cache`).Scan(&remaining); err != nil {
		t.Fatal(err)
	}
	if remaining != 1 {
		t.Fatalf("remaining artwork_cache rows = %d, want 1", remaining)
	}
}

func TestCachedImageRejectsDisallowedURLs(t *testing.T) {
	service := NewService(testutil.MigratedSQLite(t), t.TempDir(), nil)
	for _, rawURL := range []string{"https://example.com/poster.jpg", "http://image.tmdb.org/t/p/w500/poster.jpg", "file:///etc/passwd"} {
		if _, err := service.CachedImage(context.Background(), rawURL); err == nil {
			t.Fatalf("expected %s to be rejected", rawURL)
		}
	}
}
