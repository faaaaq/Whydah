package ids

import (
	"testing"
	"time"
)

func TestULID(t *testing.T) {
	now := time.UnixMilli(1700000000000)
	first := ULID(now)
	second := ULID(now)
	if len(first) != 26 {
		t.Fatalf("ULID length = %d, want 26", len(first))
	}
	for _, c := range first {
		if !containsRune(alphabet, c) {
			t.Fatalf("ULID %q has invalid character %q", first, c)
		}
	}
	if first == second {
		t.Fatalf("ULID repeated: %q", first)
	}
}

func containsRune(s string, r rune) bool {
	for _, c := range s {
		if c == r {
			return true
		}
	}
	return false
}

func TestTokenLength(t *testing.T) {
	if got := Token(32); len(got) != 43 { // ceil(32*4/3) without padding
		t.Fatalf("Token(32) length = %d, want 43", len(got))
	}
	if got := Token(24); len(got) != 32 {
		t.Fatalf("Token(24) length = %d, want 32", len(got))
	}
}

func TestSHA256Hex(t *testing.T) {
	if got := SHA256Hex("abc"); got != "ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad" {
		t.Fatalf("SHA256Hex(abc) = %s", got)
	}
}
