package password

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"golang.org/x/crypto/argon2"
	"golang.org/x/crypto/scrypt"
)

const (
	argon2DefaultTime    = 3
	argon2DefaultMemory  = 65536
	argon2DefaultThreads = 4
	argon2DefaultKeyLen  = 32
	argon2SaltLength     = 16

	scryptN = 1 << 14
	scryptR = 8
	scryptP = 1
)

// Hash returns a Node-compatible Argon2id PHC hash.
func Hash(password string) (string, error) {
	salt := make([]byte, argon2SaltLength)
	if _, err := rand.Read(salt); err != nil {
		return "", fmt.Errorf("password: generate salt: %w", err)
	}
	key := argon2.IDKey([]byte(password), salt, argon2DefaultTime, argon2DefaultMemory, argon2DefaultThreads, argon2DefaultKeyLen)
	return encodeArgon2("argon2id", 19, argon2DefaultMemory, argon2DefaultTime, argon2DefaultThreads, salt, key), nil
}

// Verify verifies either an Argon2id PHC hash or the legacy scrypt format.
func Verify(stored, password string) (bool, error) {
	if strings.HasPrefix(stored, "scrypt$") {
		return verifyScrypt(stored, password)
	}
	return verifyArgon2(stored, password)
}

// NeedsRehash reports whether the stored hash should be upgraded.
func NeedsRehash(stored string) bool {
	return strings.HasPrefix(stored, "scrypt$")
}

type argon2Params struct {
	variant string
	version int
	memory  uint32
	time    uint32
	threads uint8
	salt    []byte
	key     []byte
}

func encodeArgon2(variant string, version int, memory, time uint32, threads uint8, salt, key []byte) string {
	return fmt.Sprintf("$%s$v=%d$m=%d,t=%d,p=%d$%s$%s",
		variant, version, memory, time, threads,
		base64.RawStdEncoding.EncodeToString(salt),
		base64.RawStdEncoding.EncodeToString(key),
	)
}

func verifyArgon2(stored, password string) (bool, error) {
	params, err := parseArgon2(stored)
	if err != nil {
		return false, nil
	}
	var key []byte
	switch params.variant {
	case "argon2id":
		key = argon2.IDKey([]byte(password), params.salt, params.time, params.memory, params.threads, uint32(len(params.key)))
	case "argon2i":
		key = argon2.Key([]byte(password), params.salt, params.time, params.memory, params.threads, uint32(len(params.key)))
	default:
		return false, nil
	}
	return subtle.ConstantTimeCompare(key, params.key) == 1, nil
}

func parseArgon2(stored string) (*argon2Params, error) {
	parts := strings.Split(stored, "$")
	if len(parts) != 6 || parts[0] != "" {
		return nil, errors.New("password: malformed argon2 hash")
	}
	variant := parts[1]
	if variant != "argon2id" && variant != "argon2i" && variant != "argon2d" {
		return nil, fmt.Errorf("password: unsupported argon2 variant %q", variant)
	}
	if !strings.HasPrefix(parts[2], "v=") {
		return nil, errors.New("password: missing argon2 version")
	}
	version, err := strconv.Atoi(parts[2][2:])
	if err != nil || version < 16 || version > 19 {
		return nil, errors.New("password: unsupported argon2 version")
	}
	settings := strings.Split(parts[3], ",")
	if len(settings) != 3 {
		return nil, errors.New("password: malformed argon2 parameters")
	}
	memory, err := parseUintSetting(settings[0], "m")
	if err != nil {
		return nil, err
	}
	time, err := parseUintSetting(settings[1], "t")
	if err != nil {
		return nil, err
	}
	threads, err := parseUintSetting(settings[2], "p")
	if err != nil {
		return nil, err
	}
	if threads == 0 || threads > 255 {
		return nil, errors.New("password: invalid argon2 parallelism")
	}
	salt, err := decodeRawBase64(parts[4])
	if err != nil {
		return nil, fmt.Errorf("password: decode argon2 salt: %w", err)
	}
	key, err := decodeRawBase64(parts[5])
	if err != nil {
		return nil, fmt.Errorf("password: decode argon2 key: %w", err)
	}
	if len(salt) == 0 || len(key) == 0 {
		return nil, errors.New("password: empty argon2 salt or key")
	}
	return &argon2Params{
		variant: variant, version: version,
		memory: memory, time: time, threads: uint8(threads),
		salt: salt, key: key,
	}, nil
}

func parseUintSetting(value, name string) (uint32, error) {
	if !strings.HasPrefix(value, name+"=") {
		return 0, fmt.Errorf("password: missing argon2 %s parameter", name)
	}
	parsed, err := strconv.ParseUint(value[len(name)+1:], 10, 32)
	if err != nil || parsed == 0 {
		return 0, fmt.Errorf("password: invalid argon2 %s parameter", name)
	}
	return uint32(parsed), nil
}

func decodeRawBase64(value string) ([]byte, error) {
	if decoded, err := base64.RawStdEncoding.DecodeString(value); err == nil {
		return decoded, nil
	}
	return base64.StdEncoding.DecodeString(value)
}

func verifyScrypt(stored, password string) (bool, error) {
	parts := strings.Split(stored, "$")
	if len(parts) != 6 || parts[0] != "scrypt" {
		return false, nil
	}
	n, err := strconv.ParseUint(parts[1], 10, 32)
	if err != nil || n == 0 {
		return false, nil
	}
	r, err := strconv.ParseUint(parts[2], 10, 32)
	if err != nil || r == 0 {
		return false, nil
	}
	p, err := strconv.ParseUint(parts[3], 10, 32)
	if err != nil || p == 0 {
		return false, nil
	}
	salt, err := base64.StdEncoding.DecodeString(parts[4])
	if err != nil {
		return false, nil
	}
	expected, err := base64.StdEncoding.DecodeString(parts[5])
	if err != nil || len(expected) == 0 {
		return false, nil
	}
	actual, err := scrypt.Key([]byte(password), salt, int(n), int(r), int(p), len(expected))
	if err != nil {
		return false, nil
	}
	return subtle.ConstantTimeCompare(actual, expected) == 1, nil
}
