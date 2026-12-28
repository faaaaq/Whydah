package secretbox

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/scrypt"
)

const (
	version   = "v1"
	prefix    = version + ":"
	ivLength  = 12
	tagLength = 16
	keyLength = 32
)

// Box encrypts secrets with AES-256-GCM. It is byte-compatible with the
// Node.js `SecretBox` format `v1:<iv>:<tag>:<ciphertext>`.
type Box struct {
	key []byte
}

// New returns a Box for a 32-byte key.
func New(key []byte) (*Box, error) {
	if len(key) != keyLength {
		return nil, fmt.Errorf("secretbox: key must be %d bytes, got %d", keyLength, len(key))
	}
	copyKey := make([]byte, keyLength)
	copy(copyKey, key)
	return &Box{key: copyKey}, nil
}

// GenerateKey returns a random 32-byte key encoded as padded standard base64.
func GenerateKey() (string, error) {
	key := make([]byte, keyLength)
	if _, err := rand.Read(key); err != nil {
		return "", fmt.Errorf("secretbox: generate key: %w", err)
	}
	return base64.StdEncoding.EncodeToString(key), nil
}

// FromEnvOrFile mirrors SecretBox.fromEnvOrFile: a 32-byte base64 env value is
// used directly, otherwise the value is used as an scrypt password, otherwise
// a key file is generated/reused under configDir.
func FromEnvOrFile(configDir, envValue string) (*Box, error) {
	if envValue != "" {
		if key, err := decodeBase64(envValue); err == nil && len(key) == keyLength {
			return New(key)
		}
		key, err := deriveKeyFromSecret(envValue)
		if err != nil {
			return nil, err
		}
		return New(key)
	}
	return FromFile(filepath.Join(configDir, "secret.key"))
}

// FromFile loads or creates the app key file.
func FromFile(path string) (*Box, error) {
	if raw, err := os.ReadFile(path); err == nil {
		key, err := decodeBase64(strings.TrimSpace(string(raw)))
		if err != nil {
			return nil, fmt.Errorf("secretbox: read key file: %w", err)
		}
		return New(key)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("secretbox: read key file: %w", err)
	}

	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, fmt.Errorf("secretbox: create config dir: %w", err)
	}
	encoded, err := GenerateKey()
	if err != nil {
		return nil, err
	}
	file, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return nil, fmt.Errorf("secretbox: create key file: %w", err)
	}
	defer file.Close()
	if _, err := file.WriteString(encoded); err != nil {
		return nil, fmt.Errorf("secretbox: write key file: %w", err)
	}
	key, err := decodeBase64(encoded)
	if err != nil {
		return nil, err
	}
	return New(key)
}

func deriveKeyFromSecret(secret string) ([]byte, error) {
	key, err := scrypt.Key([]byte(secret), []byte("whydah-secret-key"), 16384, 8, 1, keyLength)
	if err != nil {
		return nil, fmt.Errorf("secretbox: derive key: %w", err)
	}
	return key, nil
}

// decodeBase64 decodes padded or unpadded standard base64, ignoring whitespace.
func decodeBase64(value string) ([]byte, error) {
	value = strings.Map(func(r rune) rune {
		switch r {
		case ' ', '\t', '\r', '\n':
			return -1
		default:
			return r
		}
	}, value)
	if value == "" {
		return nil, nil
	}
	if raw, err := base64.StdEncoding.DecodeString(value); err == nil {
		return raw, nil
	}
	return base64.RawStdEncoding.DecodeString(value)
}

// Encrypt encrypts plaintext into the Node-compatible v1 format.
func (b *Box) Encrypt(plaintext []byte) (string, error) {
	block, err := aes.NewCipher(b.key)
	if err != nil {
		return "", fmt.Errorf("secretbox: new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", fmt.Errorf("secretbox: new GCM: %w", err)
	}
	iv := make([]byte, ivLength)
	if _, err := rand.Read(iv); err != nil {
		return "", fmt.Errorf("secretbox: generate IV: %w", err)
	}
	sealed := gcm.Seal(nil, iv, plaintext, nil)
	tag := sealed[len(sealed)-tagLength:]
	ciphertext := sealed[:len(sealed)-tagLength]
	return strings.Join([]string{
		version,
		base64.StdEncoding.EncodeToString(iv),
		base64.StdEncoding.EncodeToString(tag),
		base64.StdEncoding.EncodeToString(ciphertext),
	}, ":"), nil
}

// Decrypt verifies and decrypts a v1 payload.
func (b *Box) Decrypt(payload string) ([]byte, error) {
	parts := strings.Split(payload, ":")
	if len(parts) != 4 || parts[0] != version {
		return nil, errors.New("secretbox: invalid ciphertext format")
	}
	iv, err := decodeBase64(parts[1])
	if err != nil {
		return nil, fmt.Errorf("secretbox: decode IV: %w", err)
	}
	tag, err := decodeBase64(parts[2])
	if err != nil {
		return nil, fmt.Errorf("secretbox: decode tag: %w", err)
	}
	ciphertext, err := decodeBase64(parts[3])
	if err != nil {
		return nil, fmt.Errorf("secretbox: decode ciphertext: %w", err)
	}
	if len(iv) != ivLength || len(tag) != tagLength {
		return nil, errors.New("secretbox: invalid ciphertext lengths")
	}
	block, err := aes.NewCipher(b.key)
	if err != nil {
		return nil, fmt.Errorf("secretbox: new cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("secretbox: new GCM: %w", err)
	}
	plaintext, err := gcm.Open(nil, iv, append(ciphertext, tag...), nil)
	if err != nil {
		return nil, fmt.Errorf("secretbox: decrypt: %w", err)
	}
	return plaintext, nil
}

// EncryptString encrypts a UTF-8 string.
func (b *Box) EncryptString(value string) (string, error) {
	return b.Encrypt([]byte(value))
}

// EncryptJSON serializes value without HTML escaping and encrypts it.
func (b *Box) EncryptJSON(value any) (string, error) {
	var buf strings.Builder
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(value); err != nil {
		return "", fmt.Errorf("secretbox: encode JSON: %w", err)
	}
	return b.EncryptString(strings.TrimSuffix(buf.String(), "\n"))
}

// DecryptJSON decrypts payload into target. Empty payloads are ignored.
func (b *Box) DecryptJSON(payload string, target any) error {
	if payload == "" {
		return nil
	}
	plaintext, err := b.Decrypt(payload)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(plaintext, target); err != nil {
		return fmt.Errorf("secretbox: decode JSON: %w", err)
	}
	return nil
}
