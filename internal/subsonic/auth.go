// Package subsonic ports the Subsonic music-server auth, catalogue data and
// playback-state services from packages/core/src/subsonic.
package subsonic

import (
	"context"
	"crypto/md5"
	"crypto/rand"
	"crypto/subtle"
	"database/sql"
	"encoding/hex"
	"errors"
	"strings"
	"sync/atomic"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/security/secretbox"
)

// AuthUser is an authenticated Subsonic account.
type AuthUser struct {
	ID                string
	Username          string
	Legacy            bool
	Enabled           bool
	ScrobblingEnabled bool
	AdminRole         bool
	SettingsRole      bool
	DownloadRole      bool
	UploadRole        bool
	PlaylistRole      bool
	CoverArtRole      bool
	ShareRole         bool
	StreamQuality     string
	DownloadProfile   string
}

// HasRole reports whether user has role (admin implies all), matching flag().
func (u AuthUser) HasRole(role string) bool {
	if u.AdminRole {
		return true
	}
	switch role {
	case "settingsRole":
		return u.SettingsRole
	case "downloadRole":
		return u.DownloadRole
	case "uploadRole":
		return u.UploadRole
	case "playlistRole":
		return u.PlaylistRole
	case "coverArtRole":
		return u.CoverArtRole
	case "shareRole":
		return u.ShareRole
	default:
		return false
	}
}

const crockford = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// GenerateCrockford returns a random Crockford-base32 string.
func GenerateCrockford(length int) string {
	if length <= 0 {
		length = 20
	}
	buf := make([]byte, length)
	_, _ = rand.Read(buf)
	var b strings.Builder
	for _, c := range buf {
		b.WriteByte(crockford[int(c)%32])
	}
	return b.String()
}

func toBool(v any) bool {
	switch value := v.(type) {
	case bool:
		return value
	case int64:
		return value != 0
	case int:
		return value != 0
	case []byte:
		return value != nil && len(value) > 0 && value[0] != 0
	case string:
		return value == "1" || strings.EqualFold(value, "true")
	case nil:
		return false
	default:
		return false
	}
}

func safeEqualText(a, b string) bool {
	if len(a) != len(b) {
		subtle.ConstantTimeCompare([]byte(a), []byte(a))
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func normalizeCrockford(value string) string {
	value = strings.ToUpper(value)
	value = strings.NewReplacer(" ", "", "-", "", "_", "", "\t", "").Replace(value)
	value = strings.ReplaceAll(value, "O", "0")
	value = strings.ReplaceAll(value, "I", "1")
	value = strings.ReplaceAll(value, "L", "1")
	value = strings.ReplaceAll(value, "U", "V")
	return value
}

func md5Hex(value string) string {
	sum := md5.Sum([]byte(value))
	return hex.EncodeToString(sum[:])
}

// Service authenticates Subsonic users against music_server_users and the
// shared music-server token integration.
type Service struct {
	db      *db.Raw
	secrets *secretbox.Box
	nowMs   func() int64
}

var _ = atomic.Int64{}

// NewService creates a Subsonic auth service.
func NewService(raw *db.Raw, secrets *secretbox.Box) *Service {
	return &Service{db: raw, secrets: secrets, nowMs: func() int64 { return time.Now().UnixMilli() }}
}

// DB exposes the raw handle for the data/state services.
func (s *Service) DB() *db.Raw { return s.db }

// Secrets exposes the secret box.
func (s *Service) Secrets() *secretbox.Box { return s.secrets }

// Settings returns enabled/revision.
func (s *Service) Settings(ctx context.Context) (bool, int64, error) {
	var enabled int64
	var revision int64
	err := s.db.QueryRow(ctx, `SELECT enabled, revision FROM music_server_settings WHERE id = 1`).Scan(&enabled, &revision)
	if errors.Is(err, sql.ErrNoRows) {
		return false, 1, nil
	}
	return enabled != 0, revision, err
}

// UpdateSettings sets enabled guarded by revision.
func (s *Service) UpdateSettings(ctx context.Context, enabled *bool, revision int64) (bool, int64, error) {
	currentEnabled, currentRevision, err := s.Settings(ctx)
	if err != nil {
		return false, 0, err
	}
	if revision != currentRevision {
		return false, 0, apierr.New("plan_changed", "The music server settings changed since they were loaded. Refresh and try again.", 409, nil)
	}
	value := currentEnabled
	if enabled != nil {
		value = *enabled
	}
	if _, err := s.db.Exec(ctx, `UPDATE music_server_settings SET enabled = ?, revision = revision + 1, updated_at = ? WHERE id = 1`, boolInt(value), s.nowMs()); err != nil {
		return false, 0, err
	}
	return s.Settings(ctx)
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

type authRow struct {
	id                string
	userID            sql.NullString
	username          string
	passwordEnc       string
	passwordGenerated int64
	enabled           int64
	scrobblingEnabled int64
	adminRole         int64
	settingsRole      int64
	downloadRole      int64
	uploadRole        int64
	playlistRole      int64
	coverArtRole      int64
	shareRole         int64
	streamQuality     sql.NullString
	downloadProfile   sql.NullString
	accountDisabled   sql.NullInt64
	lastUsedAt        int64
}

func (r authRow) toUser() AuthUser {
	stream := ""
	if r.streamQuality.Valid {
		stream = r.streamQuality.String
	}
	profile := ""
	if r.downloadProfile.Valid {
		profile = r.downloadProfile.String
	}
	return AuthUser{
		ID: r.id, Username: r.username, Legacy: false, Enabled: r.enabled != 0,
		ScrobblingEnabled: r.scrobblingEnabled != 0, AdminRole: r.adminRole != 0,
		SettingsRole: r.settingsRole != 0, DownloadRole: r.downloadRole != 0,
		UploadRole: r.uploadRole != 0, PlaylistRole: r.playlistRole != 0,
		CoverArtRole: r.coverArtRole != 0, ShareRole: r.shareRole != 0,
		StreamQuality: stream, DownloadProfile: profile,
	}
}

const authColumns = `s.id, s.user_id, s.username, s.password_enc, s.password_generated, s.enabled, s.scrobbling_enabled, s.admin_role, s.settings_role, s.download_role, s.upload_role, s.playlist_role, s.cover_art_role, s.share_role, s.stream_quality, s.download_profile, u.disabled, s.last_used_at`

func scanAuthRow(ctx context.Context, raw *db.Raw, query string, args ...any) (authRow, error) {
	var r authRow
	err := raw.QueryRow(ctx, query, args...).Scan(
		&r.id, &r.userID, &r.username, &r.passwordEnc, &r.passwordGenerated, &r.enabled, &r.scrobblingEnabled,
		&r.adminRole, &r.settingsRole, &r.downloadRole, &r.uploadRole, &r.playlistRole, &r.coverArtRole, &r.shareRole,
		&r.streamQuality, &r.downloadProfile, &r.accountDisabled, &r.lastUsedAt,
	)
	return r, err
}

// Authenticate validates u/p or u/t/s credentials.
func (s *Service) Authenticate(ctx context.Context, u, p, t, salt string, hasP, hasT, hasS bool) (*AuthUser, error) {
	enabled, _, err := s.Settings(ctx)
	if err != nil || !enabled {
		return nil, err
	}
	username := strings.TrimSpace(u)
	if username == "" || len(username) > 200 {
		return nil, nil
	}
	row, err := scanAuthRow(ctx, s.db,
		`SELECT `+authColumns+` FROM music_server_users s LEFT JOIN users u ON u.id = s.user_id WHERE lower(s.username) = lower(?) LIMIT 1`, username)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if err == nil {
		if row.enabled == 0 {
			return nil, nil
		}
		if row.accountDisabled.Valid && row.accountDisabled.Int64 != 0 {
			return nil, nil
		}
		if row.userID.Valid && row.userID.String != "" {
			var accountID string
			if err := s.db.QueryRow(ctx, `SELECT id FROM users WHERE id = ?`, row.userID.String).Scan(&accountID); err != nil {
				if errors.Is(err, sql.ErrNoRows) {
					return nil, nil
				}
				return nil, err
			}
		}
		expected := ""
		if row.passwordEnc != "" && s.secrets != nil {
			plain, err := s.secrets.Decrypt(row.passwordEnc)
			if err == nil {
				expected = string(plain)
			}
		}
		if expected != "" && passwordMatches(expected, row.passwordGenerated != 0, p, t, salt, hasP, hasT, hasS) {
			now := s.nowMs()
			if now-row.lastUsedAt > 300_000 {
				_, _ = s.db.Exec(ctx, `UPDATE music_server_users SET last_used_at = ? WHERE id = ?`, now, row.id)
			}
			user := row.toUser()
			return &user, nil
		}
	}
	token := s.sharedToken(ctx)
	if token != "" && passwordMatches(token, true, p, t, salt, hasP, hasT, hasS) {
		return &AuthUser{ID: "-1", Username: username, Legacy: true, Enabled: true, ScrobblingEnabled: true, AdminRole: true, SettingsRole: true, DownloadRole: true, UploadRole: false, PlaylistRole: true, CoverArtRole: true, ShareRole: true}, nil
	}
	return nil, nil
}

func (s *Service) sharedToken(ctx context.Context) string {
	var enc sql.NullString
	if err := s.db.QueryRow(ctx, `SELECT settings_enc FROM music_integrations WHERE kind = ?`, "music-server-token").Scan(&enc); err != nil || !enc.Valid {
		return ""
	}
	var payload struct {
		Token string `json:"token"`
	}
	if s.secrets == nil {
		return ""
	}
	if err := s.secrets.DecryptJSON(enc.String, &payload); err != nil {
		return ""
	}
	return payload.Token
}

// GenerateSharedToken creates and stores a new shared token.
func (s *Service) GenerateSharedToken(ctx context.Context) (string, string, error) {
	token := GenerateCrockford(20)
	if err := s.saveIntegration(ctx, "music-server-token", map[string]any{"token": token}); err != nil {
		return "", "", err
	}
	hint := token
	if len(hint) > 4 {
		hint = "••••" + hint[len(hint)-4:]
	}
	return token, hint, nil
}

// DeleteSharedToken removes the shared token.
func (s *Service) DeleteSharedToken(ctx context.Context) error {
	_, err := s.db.Exec(ctx, `DELETE FROM music_integrations WHERE kind = ?`, "music-server-token")
	return err
}

func (s *Service) saveIntegration(ctx context.Context, kind string, value any) error {
	enc, err := s.secrets.EncryptJSON(value)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `INSERT INTO music_integrations (kind, settings_enc, updated_at) VALUES (?, ?, ?)
		ON CONFLICT(kind) DO UPDATE SET settings_enc = excluded.settings_enc, updated_at = excluded.updated_at`, kind, enc, s.nowMs())
	return err
}

// SharedTokenHint returns the masked shared token.
func (s *Service) SharedTokenHint(ctx context.Context) (bool, *string) {
	token := s.sharedToken(ctx)
	if token == "" {
		return false, nil
	}
	hint := "••••" + token[len(token)-4:]
	if len(token) < 4 {
		hint = "••••" + token
	}
	return true, &hint
}

func passwordMatches(expected string, generated bool, p, t, salt string, hasP, hasT, hasS bool) bool {
	if hasT && hasS {
		challenge := md5Hex(expected + salt)
		return safeEqualText(challenge, strings.ToLower(t))
	}
	provided := ""
	if hasP {
		provided = p
	}
	if strings.HasPrefix(strings.ToLower(provided), "enc:") {
		raw, ok := decodeHex(provided[4:])
		if !ok {
			return false
		}
		provided = string(raw)
	}
	if safeEqualText(provided, expected) {
		return true
	}
	if generated {
		return safeEqualText(normalizeCrockford(provided), normalizeCrockford(expected))
	}
	return false
}

func decodeHex(value string) ([]byte, bool) {
	if len(value)%2 != 0 {
		return nil, false
	}
	out := make([]byte, len(value)/2)
	for i := 0; i < len(out); i++ {
		hi, ok1 := hexVal(value[2*i])
		lo, ok2 := hexVal(value[2*i+1])
		if !ok1 || !ok2 {
			return nil, false
		}
		out[i] = hi<<4 | lo
	}
	return out, true
}

func hexVal(c byte) (byte, bool) {
	switch {
	case c >= '0' && c <= '9':
		return c - '0', true
	case c >= 'a' && c <= 'f':
		return c - 'a' + 10, true
	case c >= 'A' && c <= 'F':
		return c - 'A' + 10, true
	default:
		return 0, false
	}
}

var _ = ids.NewULID
