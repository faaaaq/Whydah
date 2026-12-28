package server_test

import (
	"bytes"
	"context"
	"image"
	"image/color"
	"image/png"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func makePNG(t *testing.T) []byte {
	t.Helper()
	img := image.NewRGBA(image.Rect(0, 0, 16, 16))
	for y := 0; y < 16; y++ {
		for x := 0; x < 16; x++ {
			img.Set(x, y, color.RGBA{255, 0, 0, 255})
		}
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		t.Fatalf("encode png: %v", err)
	}
	return buf.Bytes()
}

func TestArtworkUploadListFileDelete(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	if _, err := h.raw.Exec(ctx, `INSERT INTO library_items (id, kind, title, sort_title, images, added_at, updated_at) VALUES ('item1', 'movie', 'Test Movie', 'test movie', '[{"url":"https://example.com/poster.jpg","type":"poster"}]', 1, 1)`); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	pngData := makePNG(t)

	upload := h.call("PUT", "/api/v1/library/item1/artwork/poster", string(pngData), s, map[string]string{"Content-Type": "image/png"})
	if upload.status != 200 {
		t.Fatalf("upload = %d %s", upload.status, upload.rawBody)
	}
	urlValue, _ := upload.body["url"].(string)
	if !strings.Contains(urlValue, "/api/v1/library/item1/artwork/poster?v=") {
		t.Fatalf("upload url = %v", upload.body)
	}

	file := h.call("GET", "/api/v1/library/item1/artwork/poster", nil, s, nil)
	if file.status != 200 {
		t.Fatalf("get artwork = %d %s", file.status, file.rawBody)
	}
	if len(file.rawBody) < 3 || file.rawBody[0] != 0xFF || file.rawBody[1] != 0xD8 {
		t.Fatalf("artwork is not JPEG: % x", file.rawBody[:8])
	}
	if file.header.Get("Content-Type") != "image/jpeg" {
		t.Fatalf("artwork content-type = %q", file.header.Get("Content-Type"))
	}
	if file.header.Get("Cache-Control") != "private, max-age=31536000, immutable" {
		t.Fatalf("artwork cache = %q", file.header.Get("Cache-Control"))
	}

	list := h.call("GET", "/api/v1/library/item1/artwork", nil, s, nil)
	if list.status != 200 {
		t.Fatalf("list artwork = %d %s", list.status, list.rawBody)
	}
	overrides, _ := list.body["overrides"].([]any)
	if len(overrides) != 1 {
		t.Fatalf("overrides = %v", list.body["overrides"])
	}

	badKind := h.call("GET", "/api/v1/library/item1/artwork/banner", nil, s, nil)
	if badKind.status != 400 {
		t.Fatalf("bad kind = %d %s", badKind.status, badKind.rawBody)
	}

	del := h.call("DELETE", "/api/v1/library/item1/artwork/poster", nil, s, nil)
	if del.status != 200 {
		t.Fatalf("delete artwork = %d %s", del.status, del.rawBody)
	}
	gone := h.call("GET", "/api/v1/library/item1/artwork/poster", nil, s, nil)
	if gone.status != 404 {
		t.Fatalf("get deleted = %d %s", gone.status, gone.rawBody)
	}
	// Images restored to the original remote poster.
	var images string
	if err := h.raw.QueryRow(ctx, `SELECT images FROM library_items WHERE id = 'item1'`).Scan(&images); err != nil {
		t.Fatalf("read images: %v", err)
	}
	if !strings.Contains(images, "example.com/poster.jpg") {
		t.Fatalf("images after reset = %s", images)
	}

	// Readonly user can GET but not PUT/DELETE.
	readerLogin := h.call("POST", "/api/v1/users", map[string]any{"username": "reader", "password": "password123", "role": "readonly"}, s, nil)
	if readerLogin.status != 200 {
		t.Fatalf("create reader = %d %s", readerLogin.status, readerLogin.rawBody)
	}
	login := h.do("POST", "/api/v1/auth/login", map[string]any{"username": "reader", "password": "password123"}, nil)
	var cookie string
	for _, c := range login.cookies {
		if c.Name == "whydah_session" {
			cookie = c.Name + "=" + c.Value
		}
	}
	reader := session{cookie: cookie, csrf: login.body["csrfToken"].(string)}
	uploadDenied := h.call("PUT", "/api/v1/library/item1/artwork/poster", string(pngData), reader, map[string]string{"Content-Type": "image/png"})
	if uploadDenied.status != 403 {
		t.Fatalf("reader upload = %d %s", uploadDenied.status, uploadDenied.rawBody)
	}
}

func TestArtworkOverlay(t *testing.T) {
	h := newHarness(t)
	s := h.setupAdmin()
	ctx := context.Background()
	now := int64(1700000000000)
	if _, err := h.raw.Exec(ctx, `INSERT INTO library_items (id, kind, title, sort_title, images, rating, added_at, updated_at) VALUES ('item2', 'movie', 'Overlay Movie', 'overlay movie', '[{"url":"https://example.com/p.jpg","type":"poster"}]', 8.5, ?, ?)`, now, now); err != nil {
		t.Fatalf("insert item: %v", err)
	}
	if _, err := h.raw.Exec(ctx, `INSERT INTO media_analysis (id, path, size, mtime, analyzer_version, video, hdr, audio, analyzed_at) VALUES ('analysis1', '/media/Overlay.mkv', 123, 1700000000000, '1', '{"width":3840,"height":2160,"codec":"hevc"}', '["hdr10"]', '[{"codec":"ac3","channels":6}]', 1700000000000)`); err != nil {
		t.Fatalf("insert analysis: %v", err)
	}
	if _, err := h.raw.Exec(ctx, `INSERT INTO media_files (id, item_id, path, size, mtime, status, analysis_id, added_at, last_seen_at) VALUES ('mf1', 'item2', '/media/Overlay.mkv', 123, 1700000000000, 'available', 'analysis1', 1700000000000, 1700000000000)`); err != nil {
		t.Fatalf("insert media file: %v", err)
	}
	// Seed a poster override file directly so SetOverlay can use it as base.
	upload := h.call("PUT", "/api/v1/library/item2/artwork/poster", string(makePNG(t)), s, map[string]string{"Content-Type": "image/png"})
	if upload.status != 200 {
		t.Fatalf("seed poster = %d %s", upload.status, upload.rawBody)
	}
	overlay := h.call("POST", "/api/v1/library/item2/artwork/overlay", map[string]any{"rating": "tmdb"}, s, nil)
	if overlay.status != 200 {
		t.Fatalf("overlay = %d %s", overlay.status, overlay.rawBody)
	}
	file := h.call("GET", "/api/v1/library/item2/artwork/poster", nil, s, nil)
	if file.status != 200 || len(file.rawBody) < 3 || file.rawBody[0] != 0xFF {
		t.Fatalf("overlay file = %d len=%d", file.status, len(file.rawBody))
	}
	// Ensure request builder still compiles/runs for a raw httptest request.
	_ = httptest.NewRequest(http.MethodGet, "/", nil)
}
