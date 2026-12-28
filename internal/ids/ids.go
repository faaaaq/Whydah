// Package ids provides the identifier and token helpers used by the Node core:
// Crockford base32 ULIDs, base64url random tokens, and SHA-256 hex digests.
package ids

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"encoding/hex"
	"sync"
	"time"
)

const alphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

var ulidMu sync.Mutex
var lastTime int64
var lastRandom [16]int

// ULID returns a 26-character lexicographically sortable identifier.
func ULID(now time.Time) string {
	return ulidMillis(now.UnixMilli())
}

// NewULID returns a ULID for the current time.
func NewULID() string { return ULID(time.Now()) }

func ulidMillis(now int64) string {
	ulidMu.Lock()
	defer ulidMu.Unlock()
	var randChars [16]int
	if now == lastTime {
		randChars = lastRandom
		for i := len(randChars) - 1; i >= 0; i-- {
			if randChars[i] < 31 {
				randChars[i]++
				break
			}
			randChars[i] = 0
		}
	} else {
		var raw [16]byte
		_, _ = rand.Read(raw[:])
		for i, b := range raw {
			randChars[i] = int(b & 31)
		}
	}
	lastTime = now
	lastRandom = randChars
	var out [26]byte
	remaining := now
	for i := 9; i >= 0; i-- {
		out[i] = alphabet[remaining%32]
		remaining /= 32
	}
	for i, n := range randChars {
		out[10+i] = alphabet[n]
	}
	return string(out[:])
}

// Token returns n random bytes encoded as raw base64url, matching Node's
// randomBytes(n).toString("base64url").
func Token(n int) string {
	buf := make([]byte, n)
	_, _ = rand.Read(buf)
	return base64.RawURLEncoding.EncodeToString(buf)
}

// SHA256Hex returns the lowercase hex SHA-256 digest of input.
func SHA256Hex(input string) string {
	sum := sha256.Sum256([]byte(input))
	return hex.EncodeToString(sum[:])
}

// SafeEqual compares two strings in constant time.
func SafeEqual(a, b string) bool {
	if len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}
