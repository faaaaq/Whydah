package server

import (
	"encoding/base64"
	"encoding/json"
	"regexp"
	"time"

	"github.com/faaaaq/whydah/internal/security/secretbox"
)

const (
	musicStreamPurpose    = "music-stream"
	MusicStreamTokenTTLMs = int64(12 * 60 * 60 * 1000)
)

type musicStreamTokenPayload struct {
	V       int    `json:"v"`
	Purpose string `json:"purpose"`
	Exp     int64  `json:"exp"`
	Session string `json:"session"`
}

// MusicStreamToken is a decrypted stream token.
type MusicStreamToken struct {
	Session   string
	ExpiresAt int64
}

var (
	musicMediaStreamPath = regexp.MustCompile(`^/api/v1/music/files/[^/]+/stream$`)
	musicMediaExportPath = regexp.MustCompile(`^/api/v1/music/files/[^/]+/export$`)
	musicMediaCoverPath  = regexp.MustCompile(`^/api/v1/music/albums/[^/]+/cover$`)
	musicMediaImagePath  = regexp.MustCompile(`^/api/v1/music/artists/[^/]+/image$`)
)

// isMusicMediaPath mirrors isMusicMediaPath from apps/server/src/stream-token.ts.
func isMusicMediaPath(path string) bool {
	return musicMediaStreamPath.MatchString(path) || musicMediaExportPath.MatchString(path) ||
		musicMediaCoverPath.MatchString(path) || musicMediaImagePath.MatchString(path)
}

func createMusicStreamToken(secrets *secretbox.Box, sessionToken string, nowMs, ttlMs int64) (string, int64, error) {
	expiresAt := nowMs + ttlMs
	payload := musicStreamTokenPayload{V: 1, Purpose: musicStreamPurpose, Exp: expiresAt, Session: sessionToken}
	raw, err := json.Marshal(payload)
	if err != nil {
		return "", 0, err
	}
	ciphertext, err := secrets.EncryptString(string(raw))
	if err != nil {
		return "", 0, err
	}
	token := base64.RawURLEncoding.EncodeToString([]byte(ciphertext))
	return token, expiresAt, nil
}

func readMusicStreamToken(secrets *secretbox.Box, token string, nowMs int64) *MusicStreamToken {
	if token == "" || len(token) > 2048 || secrets == nil {
		return nil
	}
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil {
		return nil
	}
	plain, err := secrets.Decrypt(string(decoded))
	if err != nil {
		return nil
	}
	var payload musicStreamTokenPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return nil
	}
	if payload.V != 1 || payload.Purpose != musicStreamPurpose {
		return nil
	}
	if payload.Exp <= nowMs {
		return nil
	}
	if len(payload.Session) < 16 {
		return nil
	}
	return &MusicStreamToken{Session: payload.Session, ExpiresAt: payload.Exp}
}

var _ = time.Now
