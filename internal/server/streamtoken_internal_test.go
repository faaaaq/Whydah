package server

import (
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/security/secretbox"
)

func TestMusicStreamTokens(t *testing.T) {
	box, err := secretbox.New([]byte(strings.Repeat("S", 32)))
	if err != nil {
		t.Fatal(err)
	}
	sessionToken := "session-token-0123456789abcdef"
	issued, expiresAt, err := createMusicStreamToken(box, sessionToken, 1_000, 5_000)
	if err != nil {
		t.Fatal(err)
	}
	if expiresAt != 6_000 || strings.Contains(issued, sessionToken) {
		t.Fatalf("issued = %q exp=%d", issued, expiresAt)
	}
	parsed := readMusicStreamToken(box, issued, 2_000)
	if parsed == nil || parsed.Session != sessionToken || parsed.ExpiresAt != 6_000 {
		t.Fatalf("parsed = %+v", parsed)
	}
	if parsed := readMusicStreamToken(box, issued, 6_001); parsed != nil {
		t.Fatalf("expired token accepted: %+v", parsed)
	}
	tampered := issued[:12] + string(map[byte]byte{'A': 'B', 'B': 'A'}[issued[12]]) + issued[13:]
	if parsed := readMusicStreamToken(box, tampered, 2_000); parsed != nil {
		t.Fatalf("tampered token accepted: %+v", parsed)
	}
	if parsed := readMusicStreamToken(box, "not-a-token", 2_000); parsed != nil {
		t.Fatalf("malformed token accepted: %+v", parsed)
	}
	if parsed := readMusicStreamToken(box, "", 2_000); parsed != nil {
		t.Fatalf("empty token accepted: %+v", parsed)
	}
	other, _ := secretbox.New([]byte(strings.Repeat("T", 32)))
	if parsed := readMusicStreamToken(other, issued, 2_000); parsed != nil {
		t.Fatalf("wrongly keyed token accepted: %+v", parsed)
	}
	for _, path := range []string{
		"/api/v1/music/files/01ABC/stream",
		"/api/v1/music/files/01ABC/export",
		"/api/v1/music/albums/01ABC/cover",
		"/api/v1/music/artists/01ABC/image",
	} {
		if !isMusicMediaPath(path) {
			t.Fatalf("expected media path %s", path)
		}
	}
	for _, path := range []string{"/api/v1/library", "/api/v1/music/albums/01ABC"} {
		if isMusicMediaPath(path) {
			t.Fatalf("unexpected media path %s", path)
		}
	}
}
