package server_test

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"net/url"
	"os"
	"path/filepath"
	"testing"
)

func TestCachedImageEndpointServesCoverWithoutSession(t *testing.T) {
	h := newHarness(t)
	posterURL := "https://image.tmdb.org/t/p/w500/poster.jpg"
	sum := sha256.Sum256([]byte(posterURL))
	key := hex.EncodeToString(sum[:])
	dir := filepath.Join(h.configDir, "artwork", "cache")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatalf("mkdir cache: %v", err)
	}
	posterPath := filepath.Join(dir, key)
	data := makePNG(t)
	if err := os.WriteFile(posterPath, data, 0o644); err != nil {
		t.Fatalf("write cached cover: %v", err)
	}
	if _, err := h.raw.Exec(context.Background(), `INSERT INTO artwork_cache (id, url_hash, url, path, content_type, size, fetched_at) VALUES ('img1', ?, ?, ?, 'image/png', ?, 1)`, key, posterURL, posterPath, len(data)); err != nil {
		t.Fatalf("insert artwork_cache: %v", err)
	}

	res := h.do("GET", "/api/v1/images?url="+url.QueryEscape(posterURL), nil, nil)
	if res.status != 200 {
		t.Fatalf("cached image = %d %s", res.status, res.rawBody)
	}
	if !bytes.Equal(res.rawBody, data) {
		t.Fatalf("cached image bytes differ")
	}
	if res.header.Get("Content-Type") != "image/png" {
		t.Fatalf("content-type = %q", res.header.Get("Content-Type"))
	}
	if res.header.Get("Cache-Control") != "public, max-age=31536000, immutable" {
		t.Fatalf("cache-control = %q", res.header.Get("Cache-Control"))
	}
	etag := "\"" + key + "\""
	if res.header.Get("ETag") != etag {
		t.Fatalf("etag = %q, want %q", res.header.Get("ETag"), etag)
	}

	cached := h.do("GET", "/api/v1/images?url="+url.QueryEscape(posterURL), nil, map[string]string{"If-None-Match": etag})
	if cached.status != 304 {
		t.Fatalf("conditional image = %d, want 304", cached.status)
	}

	bad := h.do("GET", "/api/v1/images?url="+url.QueryEscape("https://example.com/poster.jpg"), nil, nil)
	if bad.status != 400 {
		t.Fatalf("disallowed image = %d %s", bad.status, bad.rawBody)
	}
}
