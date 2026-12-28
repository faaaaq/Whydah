package secretbox

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

func TestRoundTripAndTamperDetection(t *testing.T) {
	box, err := New([]byte(strings.Repeat("A", 32)))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	payload, err := box.EncryptString("super-secret-api-key")
	if err != nil {
		t.Fatalf("EncryptString() error = %v", err)
	}
	if !strings.HasPrefix(payload, "v1:") || strings.Contains(payload, "super-secret") {
		t.Fatalf("unexpected payload %q", payload)
	}
	plaintext, err := box.Decrypt(payload)
	if err != nil {
		t.Fatalf("Decrypt() error = %v", err)
	}
	if string(plaintext) != "super-secret-api-key" {
		t.Fatalf("Decrypt() = %q", plaintext)
	}
	if _, err := box.Decrypt(payload[:len(payload)-4] + "AAAA"); err == nil {
		t.Fatal("Decrypt(tampered) error = nil, want error")
	}
}

func TestJSONRoundTrip(t *testing.T) {
	box, err := New([]byte(strings.Repeat("B", 32)))
	if err != nil {
		t.Fatalf("New() error = %v", err)
	}
	payload, err := box.EncryptJSON(map[string]any{"token": "abc"})
	if err != nil {
		t.Fatalf("EncryptJSON() error = %v", err)
	}
	var decoded map[string]any
	if err := box.DecryptJSON(payload, &decoded); err != nil {
		t.Fatalf("DecryptJSON() error = %v", err)
	}
	if decoded["token"] != "abc" {
		t.Fatalf("decoded = %v", decoded)
	}
}

func TestFromEnvScryptDerivation(t *testing.T) {
	box, err := FromEnvOrFile(t.TempDir(), "not-base64-32-bytes")
	if err != nil {
		t.Fatalf("FromEnvOrFile() error = %v", err)
	}
	payload, err := box.EncryptString("value")
	if err != nil {
		t.Fatalf("EncryptString() error = %v", err)
	}
	if plaintext, err := box.Decrypt(payload); err != nil || string(plaintext) != "value" {
		t.Fatalf("round trip = (%q, %v)", plaintext, err)
	}
}

func TestFromKeyFile(t *testing.T) {
	dir := t.TempDir()
	first, err := FromEnvOrFile(dir, "")
	if err != nil {
		t.Fatalf("FromEnvOrFile() error = %v", err)
	}
	second, err := FromEnvOrFile(dir, "")
	if err != nil {
		t.Fatalf("FromEnvOrFile() error = %v", err)
	}
	payload, err := first.EncryptString("secret")
	if err != nil {
		t.Fatalf("EncryptString() error = %v", err)
	}
	if plaintext, err := second.Decrypt(payload); err != nil || string(plaintext) != "secret" {
		t.Fatalf("second box round trip = (%q, %v)", plaintext, err)
	}
	info, err := os.Stat(filepath.Join(dir, "secret.key"))
	if err != nil {
		t.Fatalf("stat key file: %v", err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0o600 {
		t.Fatalf("key file mode = %v, want 0600", info.Mode().Perm())
	}
}
