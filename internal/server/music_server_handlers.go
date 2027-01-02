package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/subsonic"
)

func musicStr(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case []byte:
		return string(v)
	default:
		return fmt.Sprint(v)
	}
}

func musicBool(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case bool:
		return v
	case int64:
		return v != 0
	case int:
		return v != 0
	case float64:
		return v != 0
	case string:
		return v == "1" || strings.EqualFold(v, "true")
	default:
		return false
	}
}

func musicInt64(value any) int64 {
	switch v := value.(type) {
	case int64:
		return v
	case int:
		return int64(v)
	case float64:
		return int64(v)
	case string:
		var parsed int64
		_, _ = fmt.Sscan(v, &parsed)
		return parsed
	default:
		return 0
	}
}

func (s *Server) musicServerSettings(r *http.Request) (map[string]any, error) {
	rows, err := s.queryMaps(r.Context(), `SELECT * FROM music_server_settings WHERE id = 1`)
	if err != nil {
		return nil, err
	}
	enabled := false
	revision := int64(1)
	if len(rows) > 0 {
		enabled = musicBool(rows[0]["enabled"])
		revision = musicInt64(rows[0]["revision"])
		if revision == 0 {
			revision = 1
		}
	}
	return map[string]any{"enabled": enabled, "revision": revision}, nil
}

func (s *Server) musicServerToken(r *http.Request) (string, error) {
	if s.secrets == nil {
		return "", nil
	}
	rows, err := s.queryMaps(r.Context(), `SELECT settings_enc FROM music_integrations WHERE kind = ?`, "music-server-token")
	if err != nil || len(rows) == 0 {
		return "", err
	}
	enc := musicStr(rows[0]["settings_enc"])
	if enc == "" {
		return "", nil
	}
	var payload struct {
		Token string `json:"token"`
	}
	if err := s.secrets.DecryptJSON(enc, &payload); err != nil {
		return "", nil
	}
	return payload.Token, nil
}

func (s *Server) saveMusicServerToken(r *http.Request, token string) error {
	if s.secrets == nil {
		return apierr.New("internal_error", "Internal server error", http.StatusInternalServerError, nil)
	}
	enc, err := s.secrets.EncryptJSON(map[string]any{"token": token})
	if err != nil {
		return err
	}
	_, err = s.db.Exec(r.Context(),
		`INSERT INTO music_integrations (kind, settings_enc, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(kind) DO UPDATE SET settings_enc = excluded.settings_enc, updated_at = excluded.updated_at`,
		"music-server-token", enc, time.Now().UnixMilli())
	return err
}

func (s *Server) musicServerUserMap(row map[string]any) map[string]any {
	var accountUsername any
	if row["account_username"] != nil {
		accountUsername = musicStr(row["account_username"])
	}
	var accountRole any
	if row["account_role"] != nil {
		accountRole = musicStr(row["account_role"])
	}
	return map[string]any{
		"id": musicStr(row["id"]), "username": musicStr(row["username"]), "legacy": false,
		"enabled": musicBool(row["enabled"]), "scrobblingEnabled": musicBool(row["scrobbling_enabled"]),
		"adminRole": musicBool(row["admin_role"]), "settingsRole": musicBool(row["settings_role"]),
		"downloadRole": musicBool(row["download_role"]), "uploadRole": musicBool(row["upload_role"]),
		"playlistRole": musicBool(row["playlist_role"]), "coverArtRole": musicBool(row["cover_art_role"]),
		"shareRole": musicBool(row["share_role"]), "streamQuality": musicStr(row["stream_quality"]),
		"downloadProfile": musicStr(row["download_profile"]), "userId": musicStr(row["user_id"]),
		"passwordGenerated": musicBool(row["password_generated"]), "accountUsername": accountUsername,
		"accountRole": accountRole, "createdAt": musicInt64(row["created_at"]),
		"updatedAt": musicInt64(row["updated_at"]), "lastUsedAt": musicInt64(row["last_used_at"]),
	}
}

func (s *Server) musicServerListUsers(r *http.Request) (map[string]any, error) {
	rows, err := s.queryMaps(r.Context(),
		`SELECT s.*, u.username AS account_username, u.role AS account_role, u.disabled AS account_disabled
		 FROM music_server_users s LEFT JOIN users u ON u.id = s.user_id ORDER BY lower(s.username) ASC`)
	if err != nil {
		return nil, err
	}
	users := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		users = append(users, s.musicServerUserMap(row))
	}
	token, err := s.musicServerToken(r)
	if err != nil {
		return nil, err
	}
	var hint any
	if token != "" {
		suffix := token
		if len(suffix) > 4 {
			suffix = suffix[len(suffix)-4:]
		}
		hint = "••••" + suffix
	}
	return map[string]any{"users": users, "tokenConfigured": token != "", "tokenHint": hint}, nil
}

func (s *Server) musicServerGetUser(r *http.Request, id string) (map[string]any, error) {
	rows, err := s.queryMaps(r.Context(),
		`SELECT s.*, u.username AS account_username, u.role AS account_role, u.disabled AS account_disabled
		 FROM music_server_users s LEFT JOIN users u ON u.id = s.user_id WHERE s.id = ?`, id)
	if err != nil || len(rows) == 0 {
		return nil, err
	}
	return s.musicServerUserMap(rows[0]), nil
}

func (s *Server) handleMusicServerGet(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireMusicServerModule(); err != nil {
		return err
	}
	settings, err := s.musicServerSettings(r)
	if err != nil {
		return err
	}
	list, err := s.musicServerListUsers(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"settings": settings, "tokenConfigured": list["tokenConfigured"], "tokenHint": list["tokenHint"],
	})
	return nil
}

func (s *Server) handleMusicServerPut(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireMusicServerModule(); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	enabled, err := optionalBool(body, "enabled")
	if err != nil {
		return err
	}
	revision, err := musicRequiredInt(body, "revision", 1, math.MaxInt32)
	if err != nil {
		return err
	}
	current, err := s.musicServerSettings(r)
	if err != nil {
		return err
	}
	if int64(revision) != musicInt64(current["revision"]) {
		return apierr.New("plan_changed", "The music server settings changed since they were loaded. Refresh and try again.", http.StatusConflict, nil)
	}
	value := musicBool(current["enabled"])
	if enabled != nil {
		value = *enabled
	}
	enabledInt := 0
	if value {
		enabledInt = 1
	}
	if _, err := s.db.Exec(r.Context(), `UPDATE music_server_settings SET enabled = ?, revision = revision + 1, updated_at = ? WHERE id = 1`, enabledInt, time.Now().UnixMilli()); err != nil {
		return err
	}
	settings, err := s.musicServerSettings(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": settings})
	return nil
}

func (s *Server) handleMusicServerUsersList(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireMusicServerModule(); err != nil {
		return err
	}
	result, err := s.musicServerListUsers(r)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

type musicServerRolePatch struct {
	Enabled           *bool
	ScrobblingEnabled *bool
	AdminRole         *bool
	SettingsRole      *bool
	DownloadRole      *bool
	UploadRole        *bool
	PlaylistRole      *bool
	CoverArtRole      *bool
	ShareRole         *bool
	StreamQuality     *string
	DownloadProfile   *string
}

func parseMusicServerRolePatch(body map[string]any) (musicServerRolePatch, error) {
	patch := musicServerRolePatch{}
	var err error
	if patch.Enabled, err = optionalBool(body, "enabled"); err != nil {
		return patch, err
	}
	if patch.ScrobblingEnabled, err = optionalBool(body, "scrobblingEnabled"); err != nil {
		return patch, err
	}
	if patch.AdminRole, err = optionalBool(body, "adminRole"); err != nil {
		return patch, err
	}
	if patch.SettingsRole, err = optionalBool(body, "settingsRole"); err != nil {
		return patch, err
	}
	if patch.DownloadRole, err = optionalBool(body, "downloadRole"); err != nil {
		return patch, err
	}
	if patch.UploadRole, err = optionalBool(body, "uploadRole"); err != nil {
		return patch, err
	}
	if patch.PlaylistRole, err = optionalBool(body, "playlistRole"); err != nil {
		return patch, err
	}
	if patch.CoverArtRole, err = optionalBool(body, "coverArtRole"); err != nil {
		return patch, err
	}
	if patch.ShareRole, err = optionalBool(body, "shareRole"); err != nil {
		return patch, err
	}
	if patch.StreamQuality, err = optionalEnum(body, "streamQuality", []string{"", "auto", "data-saver", "balanced", "high", "premium", "original"}); err != nil {
		return patch, err
	}
	if patch.DownloadProfile, err = optionalStringBounds(body, "downloadProfile", 0, 100); err != nil {
		return patch, err
	}
	return patch, nil
}

func validMusicServerUsername(username string) bool {
	if username == "" || len([]rune(username)) > 64 {
		return false
	}
	for _, r := range username {
		if r <= 0x1f || r == 0x7f {
			return false
		}
	}
	return true
}

func (s *Server) handleMusicServerUserCreate(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireMusicServerModule(); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	userID, err := requireString(body, "userId", 1, 0)
	if err != nil {
		return err
	}
	rawUsername, err := requireString(body, "username", 1, 64)
	if err != nil {
		return err
	}
	username := strings.TrimSpace(rawUsername)
	if !validMusicServerUsername(username) {
		return apierr.New("music_server_user_invalid", "Subsonic usernames must be 1–64 characters.", http.StatusBadRequest, nil)
	}
	passwordValue, err := optionalStringBounds(body, "password", 0, 200)
	if err != nil {
		return err
	}
	patch, err := parseMusicServerRolePatch(body)
	if err != nil {
		return err
	}
	accounts, err := s.queryMaps(r.Context(), `SELECT id, username FROM users WHERE id = ?`, userID)
	if err != nil {
		return err
	}
	if len(accounts) == 0 {
		return apierr.New("music_server_user_invalid", "Choose an existing Whydah account.", http.StatusBadRequest, nil)
	}
	existingName, err := s.queryMaps(r.Context(), `SELECT id FROM music_server_users WHERE lower(username) = lower(?)`, username)
	if err != nil {
		return err
	}
	if len(existingName) > 0 {
		return apierr.New("music_server_user_exists", "A music server account with that username already exists.", http.StatusConflict, nil)
	}
	existingUser, err := s.queryMaps(r.Context(), `SELECT id FROM music_server_users WHERE user_id = ?`, userID)
	if err != nil {
		return err
	}
	if len(existingUser) > 0 {
		return apierr.New("music_server_user_exists", "That Whydah account already has music server credentials.", http.StatusConflict, nil)
	}
	password := ""
	if passwordValue != nil {
		password = strings.TrimSpace(*passwordValue)
	}
	generated := false
	if password == "" {
		password = subsonic.GenerateCrockford(20)
		generated = true
	} else if len([]rune(password)) < 4 || len([]rune(password)) > 200 {
		return apierr.New("music_server_user_invalid", "Passwords must be 4–200 characters.", http.StatusBadRequest, nil)
	}
	if s.secrets == nil {
		return apierr.New("internal_error", "Internal server error", http.StatusInternalServerError, nil)
	}
	encrypted, err := s.secrets.EncryptString(password)
	if err != nil {
		return err
	}
	id := ids.NewULID()
	now := time.Now().UnixMilli()
	boolInt := func(value *bool, fallback bool) int {
		result := fallback
		if value != nil {
			result = *value
		}
		if result {
			return 1
		}
		return 0
	}
	streamQuality := ""
	if patch.StreamQuality != nil {
		streamQuality = *patch.StreamQuality
	}
	downloadProfile := ""
	if patch.DownloadProfile != nil {
		downloadProfile = *patch.DownloadProfile
	}
	if _, err := s.db.Exec(r.Context(),
		`INSERT INTO music_server_users (id, user_id, username, password_enc, password_generated, enabled, scrobbling_enabled,
		   admin_role, settings_role, download_role, upload_role, playlist_role, cover_art_role, share_role, stream_quality, download_profile, created_at, updated_at, last_used_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
		id, userID, username, encrypted, boolInt(&generated, false), boolInt(patch.Enabled, true),
		boolInt(patch.ScrobblingEnabled, true), boolInt(patch.AdminRole, false), boolInt(patch.SettingsRole, false),
		boolInt(patch.DownloadRole, true), boolInt(patch.UploadRole, false), boolInt(patch.PlaylistRole, true),
		boolInt(patch.CoverArtRole, true), boolInt(patch.ShareRole, false), streamQuality, downloadProfile, now, now); err != nil {
		return err
	}
	user, err := s.musicServerGetUser(r, id)
	if err != nil {
		return err
	}
	response := map[string]any{"user": user}
	if generated {
		response["password"] = password
	}
	writeJSON(w, http.StatusCreated, response)
	return nil
}

func (s *Server) handleMusicServerUserUpdate(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireMusicServerModule(); err != nil {
		return err
	}
	id := r.PathValue("id")
	rows, err := s.queryMaps(r.Context(), `SELECT * FROM music_server_users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return apierr.New("music_server_user_not_found", "Music server account not found", http.StatusNotFound, nil)
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	usernameValue, err := optionalStringBounds(body, "username", 0, 64)
	if err != nil {
		return err
	}
	passwordValue, err := optionalStringBounds(body, "password", 0, 200)
	if err != nil {
		return err
	}
	patch, err := parseMusicServerRolePatch(body)
	if err != nil {
		return err
	}
	updates := []string{}
	params := []any{}
	if usernameValue != nil {
		username := strings.TrimSpace(*usernameValue)
		if !validMusicServerUsername(username) {
			return apierr.New("music_server_user_invalid", "Subsonic usernames must be 1–64 characters.", http.StatusBadRequest, nil)
		}
		conflict, err := s.queryMaps(r.Context(), `SELECT id FROM music_server_users WHERE lower(username) = lower(?) AND id != ?`, username, id)
		if err != nil {
			return err
		}
		if len(conflict) > 0 {
			return apierr.New("music_server_user_exists", "A music server account with that username already exists.", http.StatusConflict, nil)
		}
		updates = append(updates, "username = ?")
		params = append(params, username)
	}
	if passwordValue != nil {
		password := strings.TrimSpace(*passwordValue)
		if len([]rune(password)) < 4 || len([]rune(password)) > 200 {
			return apierr.New("music_server_user_invalid", "Passwords must be 4–200 characters.", http.StatusBadRequest, nil)
		}
		encrypted, err := s.secrets.EncryptString(password)
		if err != nil {
			return err
		}
		updates = append(updates, "password_enc = ?", "password_generated = 0")
		params = append(params, encrypted)
	}
	flag := func(column string, value *bool) {
		if value == nil {
			return
		}
		if *value {
			updates = append(updates, column+" = 1")
		} else {
			updates = append(updates, column+" = 0")
		}
	}
	flag("enabled", patch.Enabled)
	flag("scrobbling_enabled", patch.ScrobblingEnabled)
	flag("admin_role", patch.AdminRole)
	flag("settings_role", patch.SettingsRole)
	flag("download_role", patch.DownloadRole)
	flag("upload_role", patch.UploadRole)
	flag("playlist_role", patch.PlaylistRole)
	flag("cover_art_role", patch.CoverArtRole)
	flag("share_role", patch.ShareRole)
	if patch.StreamQuality != nil {
		updates = append(updates, "stream_quality = ?")
		params = append(params, *patch.StreamQuality)
	}
	if patch.DownloadProfile != nil {
		updates = append(updates, "download_profile = ?")
		params = append(params, *patch.DownloadProfile)
	}
	if len(updates) == 0 {
		user, err := s.musicServerGetUser(r, id)
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"user": user})
		return nil
	}
	updates = append(updates, "updated_at = ?")
	params = append(params, time.Now().UnixMilli(), id)
	if _, err := s.db.Exec(r.Context(), `UPDATE music_server_users SET `+strings.Join(updates, ", ")+` WHERE id = ?`, params...); err != nil {
		return err
	}
	user, err := s.musicServerGetUser(r, id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"user": user})
	return nil
}

func (s *Server) handleMusicServerUserDelete(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireMusicServerModule(); err != nil {
		return err
	}
	id := r.PathValue("id")
	rows, err := s.queryMaps(r.Context(), `SELECT id FROM music_server_users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"deleted": false})
		return nil
	}
	for _, statement := range []string{
		`DELETE FROM music_playback_marks WHERE server_user_id = ?`,
		`DELETE FROM music_now_playing WHERE server_user_id = ?`,
		`DELETE FROM music_play_queue_entries WHERE server_user_id = ?`,
		`DELETE FROM music_play_queue WHERE server_user_id = ?`,
	} {
		if _, err := s.db.Exec(r.Context(), statement, id); err != nil {
			return err
		}
	}
	playlists, err := s.queryMaps(r.Context(), `SELECT id FROM music_playlists WHERE server_user_id = ?`, id)
	if err != nil {
		return err
	}
	for _, playlist := range playlists {
		playlistID := musicStr(playlist["id"])
		if _, err := s.db.Exec(r.Context(), `DELETE FROM music_playlist_entries WHERE playlist_id = ?`, playlistID); err != nil {
			return err
		}
		if _, err := s.db.Exec(r.Context(), `DELETE FROM music_playlists WHERE id = ?`, playlistID); err != nil {
			return err
		}
	}
	for _, statement := range []string{
		`DELETE FROM music_play_events WHERE server_user_id = ?`,
		`DELETE FROM music_server_users WHERE id = ?`,
	} {
		if _, err := s.db.Exec(r.Context(), statement, id); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": true})
	return nil
}

func (s *Server) handleMusicServerUserPassword(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireMusicServerModule(); err != nil {
		return err
	}
	id := r.PathValue("id")
	rows, err := s.queryMaps(r.Context(), `SELECT id FROM music_server_users WHERE id = ?`, id)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return apierr.New("music_server_user_not_found", "Music server account not found", http.StatusNotFound, nil)
	}
	password := subsonic.GenerateCrockford(20)
	if s.secrets == nil {
		return apierr.New("internal_error", "Internal server error", http.StatusInternalServerError, nil)
	}
	encrypted, err := s.secrets.EncryptString(password)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(), `UPDATE music_server_users SET password_enc = ?, password_generated = 1, updated_at = ? WHERE id = ?`, encrypted, time.Now().UnixMilli(), id); err != nil {
		return err
	}
	user, err := s.musicServerGetUser(r, id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"password": password, "user": user})
	return nil
}

func (s *Server) handleMusicServerTokenGenerate(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireMusicServerModule(); err != nil {
		return err
	}
	token := subsonic.GenerateCrockford(20)
	if err := s.saveMusicServerToken(r, token); err != nil {
		return err
	}
	suffix := token
	if len(suffix) > 4 {
		suffix = suffix[len(suffix)-4:]
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "hint": "••••" + suffix})
	return nil
}

func (s *Server) handleMusicServerTokenDelete(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireMusicServerModule(); err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(), `DELETE FROM music_integrations WHERE kind = ?`, "music-server-token"); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

var (
	_ = sql.ErrNoRows
	_ = errors.Is
	_ = json.Number("")
)
