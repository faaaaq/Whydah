package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/catalog"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/notifications"
	"github.com/faaaaq/whydah/internal/scan"
	"github.com/faaaaq/whydah/internal/subtitles"
)

const (
	subtitleUploadLimit = 8 * 1024 * 1024
)

type subtitleProviderRow struct {
	ID          string
	Kind        string
	Name        string
	APIKeyEnc   sql.NullString
	SettingsEnc sql.NullString
	QuotaJSON   sql.NullString
	Enabled     int64
}

type subtitleProfileRow struct {
	ID        string
	Name      string
	Languages string
	IsDefault int64
	CreatedAt int64
	UpdatedAt int64
}

func (s *Server) requireSubtitlesModule() error {
	if s.modules == nil || !s.modules.IsEnabled("subtitles") {
		return apierr.NotFound("Subtitles module is disabled")
	}
	return nil
}

func (s *Server) requireSubtitlesServices() error {
	if s.subtitleSvc == nil || s.subtitleInventory == nil {
		return apierr.New("internal_error", "Subtitle service is not available", http.StatusInternalServerError, nil)
	}
	return nil
}

func (s *Server) subtitleIsAdmin(r *http.Request) bool {
	ctx := authFrom(r)
	return ctx != nil && ctx.Role == auth.RoleAdmin
}

func (s *Server) decryptSubtitleString(value sql.NullString) (string, error) {
	if !value.Valid || value.String == "" {
		return "", nil
	}
	if s.secrets == nil {
		return "", apierr.New("internal_error", "Secret storage is not available", http.StatusInternalServerError, nil)
	}
	plain, err := s.secrets.Decrypt(value.String)
	if err != nil {
		return "", err
	}
	return string(plain), nil
}

func (s *Server) decryptSubtitleAccount(value sql.NullString) (map[string]any, error) {
	if !value.Valid || value.String == "" {
		return nil, nil
	}
	if s.secrets == nil {
		return nil, apierr.New("internal_error", "Secret storage is not available", http.StatusInternalServerError, nil)
	}
	var account map[string]any
	if err := s.secrets.DecryptJSON(value.String, &account); err != nil {
		return nil, err
	}
	return account, nil
}

func publicSubtitleProvider(row subtitleProviderRow, account map[string]any) map[string]any {
	hasAccount := false
	if account != nil {
		username, _ := account["username"].(string)
		password, _ := account["password"].(string)
		hasAccount = username != "" && password != ""
	}
	hasAPIKey := row.APIKeyEnc.Valid && row.APIKeyEnc.String != ""
	return map[string]any{
		"id": row.ID, "kind": row.Kind, "name": row.Name, "enabled": row.Enabled != 0,
		"hasApiKey": hasAPIKey, "hasAccount": hasAccount,
		"quota": parseSubtitleJSON(row.QuotaJSON, nil),
	}
}

func parseSubtitleJSON(value sql.NullString, fallback any) any {
	if !value.Valid || value.String == "" {
		return fallback
	}
	var parsed any
	if err := json.Unmarshal([]byte(value.String), &parsed); err != nil {
		return fallback
	}
	return parsed
}

func scanSubtitleProvider(row interface{ Scan(...any) error }) (subtitleProviderRow, error) {
	var out subtitleProviderRow
	err := row.Scan(&out.ID, &out.Kind, &out.Name, &out.APIKeyEnc, &out.SettingsEnc, &out.QuotaJSON, &out.Enabled)
	return out, err
}

const subtitleProviderColumns = `id, kind, name, api_key_enc, settings_enc, quota_json, enabled`

func (s *Server) handleListSubtitleProviders(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(), `SELECT `+subtitleProviderColumns+` FROM subtitle_providers ORDER BY name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		row, err := scanSubtitleProvider(rows)
		if err != nil {
			return err
		}
		account, err := s.decryptSubtitleAccount(row.SettingsEnc)
		if err != nil {
			return err
		}
		out = append(out, publicSubtitleProvider(row, account))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"providers": out})
	return nil
}

func (s *Server) handlePatchSubtitleProvider(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	id := r.PathValue("id")
	if id != "opensubtitles" {
		return apierr.NotFound("Subtitle provider")
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	apiKey, err := optionalStringBounds(body, "apiKey", 0, 4096)
	if err != nil {
		return err
	}
	username, err := optionalStringBounds(body, "username", 0, 256)
	if err != nil {
		return err
	}
	password, err := optionalStringBounds(body, "password", 0, 4096)
	if err != nil {
		return err
	}
	enabled, err := optionalBool(body, "enabled")
	if err != nil {
		return err
	}
	clearAPIKey, err := optionalBool(body, "clearApiKey")
	if err != nil {
		return err
	}
	clearAccount, err := optionalBool(body, "clearAccount")
	if err != nil {
		return err
	}
	var trimmedAPIKey *string
	if apiKey != nil {
		trimmed := strings.TrimSpace(*apiKey)
		trimmedAPIKey = &trimmed
	}
	if clearAPIKey != nil && *clearAPIKey && trimmedAPIKey != nil && *trimmedAPIKey != "" {
		return apierr.BadRequest("Cannot replace and clear the API key in the same request", nil)
	}
	if clearAccount != nil && *clearAccount && (username != nil || password != nil) {
		return apierr.BadRequest("Cannot replace and clear the account in the same request", nil)
	}
	var existing *subtitleProviderRow
	row, err := scanSubtitleProvider(s.db.QueryRow(r.Context(), `SELECT `+subtitleProviderColumns+` FROM subtitle_providers WHERE id = ?`, id))
	if err == nil {
		existing = &row
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	previousAccount := map[string]any{}
	if existing != nil {
		account, err := s.decryptSubtitleAccount(existing.SettingsEnc)
		if err != nil {
			return err
		}
		if account != nil {
			previousAccount = account
		}
	}
	usernameValue := ""
	if username == nil {
		usernameValue, _ = previousAccount["username"].(string)
	} else {
		usernameValue = strings.TrimSpace(*username)
	}
	passwordValue := ""
	if password != nil && *password != "" {
		passwordValue = *password
	} else {
		passwordValue, _ = previousAccount["password"].(string)
	}
	clearingAccount := clearAccount != nil && *clearAccount
	if !clearingAccount && ((usernameValue != "" && passwordValue == "") || (usernameValue == "" && passwordValue != "")) {
		return apierr.BadRequest("OpenSubtitles account login requires both username and password", nil)
	}
	var settingsEnc any
	if !clearingAccount && usernameValue != "" {
		if s.secrets == nil {
			return apierr.New("internal_error", "Secret storage is not available", http.StatusInternalServerError, nil)
		}
		encrypted, err := s.secrets.EncryptJSON(map[string]any{"username": usernameValue, "password": passwordValue})
		if err != nil {
			return err
		}
		settingsEnc = encrypted
	}
	var apiKeyEnc any
	if clearAPIKey != nil && *clearAPIKey {
		apiKeyEnc = nil
	} else if trimmedAPIKey != nil && *trimmedAPIKey != "" {
		if s.secrets == nil {
			return apierr.New("internal_error", "Secret storage is not available", http.StatusInternalServerError, nil)
		}
		encrypted, err := s.secrets.EncryptString(*trimmedAPIKey)
		if err != nil {
			return err
		}
		apiKeyEnc = encrypted
	} else if existing != nil && existing.APIKeyEnc.Valid {
		apiKeyEnc = existing.APIKeyEnc.String
	}
	enabledValue := int64(1)
	if existing != nil {
		enabledValue = existing.Enabled
	}
	if enabled != nil {
		if *enabled {
			enabledValue = 1
		} else {
			enabledValue = 0
		}
	}
	if _, err := s.db.Exec(r.Context(),
		`INSERT INTO subtitle_providers (id, kind, name, api_key_enc, settings_enc, enabled) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET api_key_enc = excluded.api_key_enc, settings_enc = excluded.settings_enc, enabled = excluded.enabled`,
		id, id, "OpenSubtitles", apiKeyEnc, settingsEnc, enabledValue); err != nil {
		return err
	}
	if err := s.configureSubtitleProviders(r.Context()); err != nil {
		return err
	}
	saved, err := scanSubtitleProvider(s.db.QueryRow(r.Context(), `SELECT `+subtitleProviderColumns+` FROM subtitle_providers WHERE id = ?`, id))
	if err != nil {
		return err
	}
	account, err := s.decryptSubtitleAccount(saved.SettingsEnc)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"provider": publicSubtitleProvider(saved, account)})
	return nil
}

func (s *Server) handleTestSubtitleProvider(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requireSubtitlesServices(); err != nil {
		return err
	}
	if err := s.subtitleSvc.TestProvider(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func scanSubtitleProfile(row interface{ Scan(...any) error }) (subtitleProfileRow, error) {
	var out subtitleProfileRow
	err := row.Scan(&out.ID, &out.Name, &out.Languages, &out.IsDefault, &out.CreatedAt, &out.UpdatedAt)
	return out, err
}

const subtitleProfileColumns = `id, name, languages, is_default, created_at, updated_at`

func publicSubtitleProfile(row subtitleProfileRow) map[string]any {
	languages := any([]any{})
	var parsed any
	if err := json.Unmarshal([]byte(row.Languages), &parsed); err == nil && parsed != nil {
		languages = parsed
	}
	return map[string]any{
		"id": row.ID, "name": row.Name, "languages": languages,
		"isDefault": row.IsDefault != 0, "createdAt": row.CreatedAt, "updatedAt": row.UpdatedAt,
	}
}

func parseSubtitleProfileName(raw any, required bool) (*string, error) {
	if raw == nil {
		if required {
			return nil, validationError("name", "Invalid input: expected string, received undefined")
		}
		return nil, nil
	}
	text, ok := raw.(string)
	if !ok {
		return nil, validationError("name", fmt.Sprintf("Invalid input: expected string, received %s", jsonTypeName(raw)))
	}
	trimmed := strings.TrimSpace(text)
	length := jsLen(trimmed)
	if length < 1 {
		return nil, validationError("name", "Too small: expected string to have >=1 characters")
	}
	if length > 80 {
		return nil, validationError("name", "Too big: expected string to have <=80 characters")
	}
	return &trimmed, nil
}

func parseSubtitleRequirementMode(object map[string]any, field, path string) (string, error) {
	value, exists := object[field]
	if !exists {
		return subtitles.RequirementAny, nil
	}
	text, ok := value.(string)
	if !ok {
		return "", validationError(path, fmt.Sprintf("Invalid input: expected string, received %s", jsonTypeName(value)))
	}
	switch text {
	case "any", "only", "never":
		return text, nil
	default:
		return "", validationError(path, `Invalid option: expected one of ["any","only","never"]`)
	}
}

func parseSubtitleRequirements(raw any, present, required bool) ([]subtitles.SubtitleLanguageRequirement, error) {
	if !present {
		if required {
			return nil, validationError("languages", "Invalid input: expected array, received undefined")
		}
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, validationError("languages", fmt.Sprintf("Invalid input: expected array, received %s", jsonTypeName(raw)))
	}
	if len(list) < 1 {
		return nil, validationError("languages", "Too small: expected array to have >=1 items")
	}
	if len(list) > 20 {
		return nil, validationError("languages", "Too big: expected array to have <=20 items")
	}
	out := make([]subtitles.SubtitleLanguageRequirement, 0, len(list))
	for i, entry := range list {
		path := fmt.Sprintf("languages.%d", i)
		object, ok := entry.(map[string]any)
		if !ok {
			return nil, validationError(path, fmt.Sprintf("Invalid input: expected object, received %s", jsonTypeName(entry)))
		}
		rawLanguage, exists := object["language"]
		if !exists {
			return nil, validationError(path+".language", "Invalid input: expected string, received undefined")
		}
		languageText, ok := rawLanguage.(string)
		if !ok {
			return nil, validationError(path+".language", fmt.Sprintf("Invalid input: expected string, received %s", jsonTypeName(rawLanguage)))
		}
		length := jsLen(languageText)
		if length < 2 {
			return nil, validationError(path+".language", "Too small: expected string to have >=2 characters")
		}
		if length > 20 {
			return nil, validationError(path+".language", "Too big: expected string to have <=20 characters")
		}
		forced, err := parseSubtitleRequirementMode(object, "forced", path+".forced")
		if err != nil {
			return nil, err
		}
		hearingImpaired, err := parseSubtitleRequirementMode(object, "hearingImpaired", path+".hearingImpaired")
		if err != nil {
			return nil, err
		}
		out = append(out, subtitles.SubtitleLanguageRequirement{
			Language: languageText, Forced: forced, HearingImpaired: hearingImpaired,
		})
	}
	return out, nil
}

func normalizeSubtitleRequirements(input []subtitles.SubtitleLanguageRequirement) ([]subtitles.SubtitleLanguageRequirement, error) {
	out := make([]subtitles.SubtitleLanguageRequirement, 0, len(input))
	for _, requirement := range input {
		language := scan.NormalizeLanguage(&requirement.Language)
		if language == nil {
			return nil, apierr.BadRequest("Unknown subtitle language: "+requirement.Language, nil)
		}
		out = append(out, subtitles.SubtitleLanguageRequirement{
			Language: *language, Forced: requirement.Forced, HearingImpaired: requirement.HearingImpaired,
		})
	}
	return out, nil
}

func encodeSubtitleRequirements(languages []subtitles.SubtitleLanguageRequirement) (string, error) {
	var buf strings.Builder
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(languages); err != nil {
		return "", err
	}
	return strings.TrimSuffix(buf.String(), "\n"), nil
}

func (s *Server) handleListSubtitleProfiles(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(), `SELECT `+subtitleProfileColumns+` FROM subtitle_profiles ORDER BY is_default DESC, name`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		row, err := scanSubtitleProfile(rows)
		if err != nil {
			return err
		}
		out = append(out, publicSubtitleProfile(row))
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": out})
	return nil
}

func (s *Server) handleCreateSubtitleProfile(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	rawName, exists := body["name"]
	if !exists {
		return validationError("name", "Invalid input: expected string, received undefined")
	}
	name, err := parseSubtitleProfileName(rawName, true)
	if err != nil {
		return err
	}
	rawLanguages, languagesPresent := body["languages"]
	languagesInput, err := parseSubtitleRequirements(rawLanguages, languagesPresent, true)
	if err != nil {
		return err
	}
	isDefault, err := optionalBool(body, "isDefault")
	if err != nil {
		return err
	}
	var idValue *string
	if rawID, exists := body["id"]; exists {
		text, ok := rawID.(string)
		if !ok {
			return validationError("id", fmt.Sprintf("Invalid input: expected string, received %s", jsonTypeName(rawID)))
		}
		idValue = &text
	}
	languages, err := normalizeSubtitleRequirements(languagesInput)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	profileID := ids.NewULID()
	if idValue != nil {
		profileID = *idValue
	}
	languagesJSON, err := encodeSubtitleRequirements(languages)
	if err != nil {
		return err
	}
	defaultInt := 0
	if isDefault != nil && *isDefault {
		defaultInt = 1
	}
	if err := s.db.Tx(r.Context(), func(tx *whydahdb.Raw) error {
		if defaultInt == 1 {
			if _, err := tx.Exec(r.Context(), `UPDATE subtitle_profiles SET is_default = 0, updated_at = ?`, now); err != nil {
				return err
			}
		}
		_, err := tx.Exec(r.Context(), `INSERT INTO subtitle_profiles (id, name, languages, is_default, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
			ON CONFLICT(id) DO UPDATE SET name = excluded.name, languages = excluded.languages, is_default = excluded.is_default, updated_at = excluded.updated_at`,
			profileID, *name, languagesJSON, defaultInt, now, now)
		return err
	}); err != nil {
		return err
	}
	saved, err := scanSubtitleProfile(s.db.QueryRow(r.Context(), `SELECT `+subtitleProfileColumns+` FROM subtitle_profiles WHERE id = ?`, profileID))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"profile": publicSubtitleProfile(saved)})
	return nil
}

func (s *Server) handlePatchSubtitleProfile(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	id := r.PathValue("id")
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	var name *string
	if rawName, exists := body["name"]; exists {
		name, err = parseSubtitleProfileName(rawName, true)
		if err != nil {
			return err
		}
	}
	rawLanguages, languagesPresent := body["languages"]
	languagesInput, err := parseSubtitleRequirements(rawLanguages, languagesPresent, false)
	if err != nil {
		return err
	}
	isDefault, err := optionalBool(body, "isDefault")
	if err != nil {
		return err
	}
	existing, err := scanSubtitleProfile(s.db.QueryRow(r.Context(), `SELECT `+subtitleProfileColumns+` FROM subtitle_profiles WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("Subtitle profile")
	}
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	nameValue := existing.Name
	if name != nil {
		nameValue = *name
	}
	languagesValue := existing.Languages
	if languagesInput != nil {
		normalized, err := normalizeSubtitleRequirements(languagesInput)
		if err != nil {
			return err
		}
		encoded, err := encodeSubtitleRequirements(normalized)
		if err != nil {
			return err
		}
		languagesValue = encoded
	}
	isDefaultValue := existing.IsDefault
	if isDefault != nil {
		if *isDefault {
			isDefaultValue = 1
		} else {
			isDefaultValue = 0
		}
	}
	if err := s.db.Tx(r.Context(), func(tx *whydahdb.Raw) error {
		if isDefault != nil && *isDefault {
			if _, err := tx.Exec(r.Context(), `UPDATE subtitle_profiles SET is_default = 0, updated_at = ?`, now); err != nil {
				return err
			}
		}
		_, err := tx.Exec(r.Context(), `UPDATE subtitle_profiles SET name = ?, languages = ?, is_default = ?, updated_at = ? WHERE id = ?`,
			nameValue, languagesValue, isDefaultValue, now, id)
		return err
	}); err != nil {
		return err
	}
	saved, err := scanSubtitleProfile(s.db.QueryRow(r.Context(), `SELECT `+subtitleProfileColumns+` FROM subtitle_profiles WHERE id = ?`, id))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"profile": publicSubtitleProfile(saved)})
	return nil
}

func (s *Server) handleDeleteSubtitleProfile(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	id := r.PathValue("id")
	if id == "default-english" {
		return apierr.BadRequest("The fallback English profile cannot be deleted", nil)
	}
	if err := s.db.Tx(r.Context(), func(tx *whydahdb.Raw) error {
		if _, err := tx.Exec(r.Context(), `UPDATE library_items SET subtitle_profile_id = NULL WHERE subtitle_profile_id = ?`, id); err != nil {
			return err
		}
		_, err := tx.Exec(r.Context(), `DELETE FROM subtitle_profiles WHERE id = ?`, id)
		return err
	}); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func subtitleQueryValue(r *http.Request, field string) (string, bool) {
	values, present := r.URL.Query()[field]
	if !present {
		return "", false
	}
	if len(values) == 0 {
		return "", true
	}
	return values[0], true
}

func parseSubtitleQueryInt(r *http.Request, field string, fallback, minValue, maxValue int) (int, error) {
	raw, present := subtitleQueryValue(r, field)
	if !present {
		return fallback, nil
	}
	trimmed := strings.TrimSpace(raw)
	number := 0.0
	if trimmed != "" {
		parsed, err := strconv.ParseFloat(trimmed, 64)
		if err != nil {
			return 0, validationError(field, "Invalid input: expected number, received NaN")
		}
		number = parsed
	}
	if number != float64(int(number)) {
		return 0, validationError(field, "Invalid input: expected integer")
	}
	value := int(number)
	if value < minValue {
		return 0, validationError(field, fmt.Sprintf("Too small: expected number to be >=%d", minValue))
	}
	if value > maxValue {
		return 0, validationError(field, fmt.Sprintf("Too big: expected number to be <=%d", maxValue))
	}
	return value, nil
}

func subtitleQueryEnum(r *http.Request, field string, allowed []string) (*string, error) {
	raw, present := subtitleQueryValue(r, field)
	if !present {
		return nil, nil
	}
	for _, candidate := range allowed {
		if raw == candidate {
			value := raw
			return &value, nil
		}
	}
	return nil, validationError(field, fmt.Sprintf("Invalid option: expected one of %q", allowed))
}

func subIntPtr(value int) *int { return &value }

func publicSubtitleTarget(target subtitles.SubtitleTarget, admin bool) map[string]any {
	out := map[string]any{
		"mediaFileId": target.MediaFileID, "itemId": target.ItemID, "itemKind": target.ItemKind,
		"title": target.Title, "year": target.Year, "mediaPath": nil,
	}
	if admin {
		out["mediaPath"] = target.MediaPath
	}
	if target.ImdbID != nil {
		out["imdbId"] = *target.ImdbID
	}
	if target.TmdbID != nil {
		out["tmdbId"] = *target.TmdbID
	}
	if target.TvdbID != nil {
		out["tvdbId"] = *target.TvdbID
	}
	if target.EpisodeID != nil {
		out["episodeId"] = *target.EpisodeID
	}
	if target.SeasonNumber != nil {
		out["seasonNumber"] = *target.SeasonNumber
	}
	if target.EpisodeNumber != nil {
		out["episodeNumber"] = *target.EpisodeNumber
	}
	if target.EpisodeTitle != nil {
		out["episodeTitle"] = *target.EpisodeTitle
	}
	return out
}

func publicSubtitleInventory(file subtitles.SubtitleFileInventory, admin bool) map[string]any {
	tracks := make([]subtitles.SubtitleTrack, len(file.Tracks))
	for i, track := range file.Tracks {
		copyTrack := track
		if !admin {
			copyTrack.Path = nil
		}
		tracks[i] = copyTrack
	}
	return map[string]any{
		"target": publicSubtitleTarget(file.Target, admin), "tracks": tracks,
		"missing": file.Missing, "profile": file.Profile,
		"autoDownload": file.AutoDownload, "autoUpgrade": file.AutoUpgrade,
		"analysisPending": file.AnalysisPending,
	}
}

func (s *Server) handleListSubtitleWanted(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if err := s.requireSubtitlesServices(); err != nil {
		return err
	}
	kind, err := subtitleQueryEnum(r, "kind", []string{"movie", "series", "anime"})
	if err != nil {
		return err
	}
	language, _ := subtitleQueryValue(r, "language")
	autoOnly := false
	if raw, present := subtitleQueryValue(r, "autoOnly"); present {
		autoOnly = raw != ""
	}
	limit, err := parseSubtitleQueryInt(r, "limit", 50, 1, 100)
	if err != nil {
		return err
	}
	offset, err := parseSubtitleQueryInt(r, "offset", 0, 0, 1<<30)
	if err != nil {
		return err
	}
	kindValue := ""
	if kind != nil {
		kindValue = *kind
	}
	all, err := s.subtitleInventory.ListWanted(r.Context(), subtitles.ListWantedOptions{
		Kind: kindValue, Language: language, AutoOnly: autoOnly, Limit: subIntPtr(500), Offset: subIntPtr(0),
	})
	if err != nil {
		return err
	}
	admin := s.subtitleIsAdmin(r)
	languages := map[string]int{}
	for _, file := range all {
		for _, requirement := range file.Missing {
			languages[requirement.Language]++
		}
	}
	items := []map[string]any{}
	if offset < len(all) {
		end := offset + limit
		if end > len(all) {
			end = len(all)
		}
		for _, file := range all[offset:end] {
			items = append(items, publicSubtitleInventory(file, admin))
		}
	}
	movies, series, anime := 0, 0, 0
	for _, file := range all {
		switch file.Target.ItemKind {
		case "movie":
			movies++
		case "series":
			series++
		case "anime":
			anime++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": len(all), "hasMore": len(all) == 500,
		"summary": map[string]any{"movies": movies, "series": series, "anime": anime, "languages": languages},
	})
	return nil
}

func (s *Server) handleListLibrarySubtitles(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if err := s.requireSubtitlesServices(); err != nil {
		return err
	}
	files, err := s.subtitleInventory.ListItem(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	admin := s.subtitleIsAdmin(r)
	out := make([]map[string]any, 0, len(files))
	for _, file := range files {
		out = append(out, publicSubtitleInventory(file, admin))
	}
	writeJSON(w, http.StatusOK, map[string]any{"files": out})
	return nil
}

type subtitleItemPatch struct {
	ProfileSet bool
	ProfileID  *string
	ClearProf  bool
	Auto       *bool
	Upgrade    *bool
}

func parseSubtitleItemPatch(body map[string]any) (subtitleItemPatch, error) {
	var patch subtitleItemPatch
	if raw, exists := body["profileId"]; exists {
		patch.ProfileSet = true
		if raw == nil {
			patch.ClearProf = true
		} else {
			text, ok := raw.(string)
			if !ok {
				return patch, validationError("profileId", fmt.Sprintf("Invalid input: expected string, received %s", jsonTypeName(raw)))
			}
			patch.ProfileID = &text
		}
	}
	var err error
	if patch.Auto, err = optionalBool(body, "autoDownload"); err != nil {
		return patch, err
	}
	if patch.Upgrade, err = optionalBool(body, "autoUpgrade"); err != nil {
		return patch, err
	}
	return patch, nil
}

func (s *Server) requireSubtitleProfile(ctx context.Context, id string) error {
	var existing string
	err := s.db.QueryRow(ctx, `SELECT id FROM subtitle_profiles WHERE id = ?`, id).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.BadRequest("Subtitle profile not found", nil)
	}
	return err
}

func (s *Server) catalogUpdateSubtitlePatch(ctx context.Context, id string, patch subtitleItemPatch) error {
	var update catalog.UpdateItemInput
	if patch.ProfileSet {
		if patch.ClearProf {
			update.ClearSubtitleProfile = true
		} else {
			update.SubtitleProfileID = patch.ProfileID
		}
	}
	update.SubtitleAuto = patch.Auto
	update.SubtitleUpgrade = patch.Upgrade
	if err := s.catalogService().UpdateItem(ctx, id, update); err != nil {
		return err
	}
	if _, err := s.getLibraryItem(ctx, id); err != nil {
		return err
	}
	return nil
}

func (s *Server) handlePatchLibrarySubtitles(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	id := r.PathValue("id")
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	patch, err := parseSubtitleItemPatch(body)
	if err != nil {
		return err
	}
	if patch.ProfileID != nil && *patch.ProfileID != "" {
		if err := s.requireSubtitleProfile(r.Context(), *patch.ProfileID); err != nil {
			return err
		}
	}
	if err := s.catalogUpdateSubtitlePatch(r.Context(), id, patch); err != nil {
		return err
	}
	item, err := s.getLibraryItem(r.Context(), id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, item)
	return nil
}

func (s *Server) handleBulkSubtitlePatch(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	rawIDs, exists := body["ids"]
	if !exists {
		return validationError("ids", "Invalid input: expected array, received undefined")
	}
	list, ok := rawIDs.([]any)
	if !ok {
		return validationError("ids", fmt.Sprintf("Invalid input: expected array, received %s", jsonTypeName(rawIDs)))
	}
	if len(list) < 1 {
		return validationError("ids", "Too small: expected array to have >=1 items")
	}
	if len(list) > 1000 {
		return validationError("ids", "Too big: expected array to have <=1000 items")
	}
	idsList := make([]string, 0, len(list))
	for i, entry := range list {
		text, ok := entry.(string)
		if !ok {
			return validationError(fmt.Sprintf("ids.%d", i), fmt.Sprintf("Invalid input: expected string, received %s", jsonTypeName(entry)))
		}
		idsList = append(idsList, text)
	}
	patch, err := parseSubtitleItemPatch(body)
	if err != nil {
		return err
	}
	if patch.ProfileID != nil && *patch.ProfileID != "" {
		if err := s.requireSubtitleProfile(r.Context(), *patch.ProfileID); err != nil {
			return err
		}
	}
	for _, id := range idsList {
		if err := s.catalogUpdateSubtitlePatch(r.Context(), id, patch); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"updated": len(idsList)})
	return nil
}

func (s *Server) handleListSubtitleHistory(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	itemID, _ := subtitleQueryValue(r, "itemId")
	mediaFileID, _ := subtitleQueryValue(r, "mediaFileId")
	action, _ := subtitleQueryValue(r, "action")
	status, err := subtitleQueryEnum(r, "status", []string{"completed", "failed"})
	if err != nil {
		return err
	}
	limit, err := parseSubtitleQueryInt(r, "limit", 50, 1, 200)
	if err != nil {
		return err
	}
	offset, err := parseSubtitleQueryInt(r, "offset", 0, 0, 1<<30)
	if err != nil {
		return err
	}
	conditions := []string{}
	args := []any{}
	if itemID != "" {
		conditions = append(conditions, `h.item_id = ?`)
		args = append(args, itemID)
	}
	if mediaFileID != "" {
		conditions = append(conditions, `h.media_file_id = ?`)
		args = append(args, mediaFileID)
	}
	if action != "" {
		conditions = append(conditions, `h.action = ?`)
		args = append(args, action)
	}
	if status != nil {
		conditions = append(conditions, `h.status = ?`)
		args = append(args, *status)
	}
	args = append(args, limit, offset)
	where := ""
	if len(conditions) > 0 {
		where = " WHERE " + strings.Join(conditions, " AND ")
	}
	rows, err := s.queryMaps(r.Context(),
		`SELECT h.*, li.title AS item_title, e.season_number, e.episode_number, e.title AS episode_title
		 FROM subtitle_history h
		 LEFT JOIN library_items li ON li.id = h.item_id
		 LEFT JOIN episodes e ON e.id = h.episode_id`+where+`
		 ORDER BY h.created_at DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return err
	}
	admin := s.subtitleIsAdmin(r)
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		if !admin {
			row["path"] = nil
		}
		row["flags"] = parseSubtitleHistoryFlags(row["flags"])
		items = append(items, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}

func parseSubtitleHistoryFlags(value any) any {
	text, ok := value.(string)
	if !ok || text == "" {
		return []any{}
	}
	var parsed any
	if err := json.Unmarshal([]byte(text), &parsed); err != nil {
		return []any{}
	}
	return parsed
}

func (s *Server) requireSubtitleTarget(ctx context.Context, mediaFileID string) (subtitles.SubtitleTarget, error) {
	if err := s.requireSubtitlesServices(); err != nil {
		return subtitles.SubtitleTarget{}, err
	}
	target, err := s.subtitleInventory.GetTarget(ctx, mediaFileID)
	if err != nil {
		return subtitles.SubtitleTarget{}, err
	}
	if target == nil {
		return subtitles.SubtitleTarget{}, apierr.NotFound("Mapped media file")
	}
	return *target, nil
}

func (s *Server) searchSubtitleTarget(ctx context.Context, target subtitles.SubtitleTarget, language, providerID *string) ([]subtitles.SubtitleSearchResult, error) {
	inventory, err := s.subtitleInventory.ListItem(ctx, target.ItemID)
	if err != nil {
		return nil, err
	}
	var file *subtitles.SubtitleFileInventory
	for i := range inventory {
		if inventory[i].Target.MediaFileID == target.MediaFileID {
			file = &inventory[i]
			break
		}
	}
	requirements := []subtitles.SubtitleLanguageRequirement{}
	if language != nil && *language != "" {
		normalized := scan.NormalizeLanguage(language)
		value := *language
		if normalized != nil {
			value = *normalized
		}
		requirements = []subtitles.SubtitleLanguageRequirement{{Language: value, Forced: "any", HearingImpaired: "any"}}
	} else if file != nil {
		requirements = file.Missing
	}
	var videoSize *int64
	var size sql.NullInt64
	if err := s.db.QueryRow(ctx, `SELECT size FROM media_files WHERE id = ?`, target.MediaFileID).Scan(&size); err != nil {
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	} else if size.Valid {
		value := size.Int64
		videoSize = &value
	}
	results := []subtitles.SubtitleSearchResult{}
	title := target.Title
	for _, requirement := range requirements {
		found, err := s.subtitleSvc.Search(ctx, subtitles.SearchOptions{
			ImdbID: target.ImdbID, TmdbID: target.TmdbID, TvdbID: target.TvdbID, Title: &title,
			Year: target.Year, SeasonNumber: target.SeasonNumber, EpisodeNumber: target.EpisodeNumber,
			Language: requirement.Language, VideoSize: videoSize, ProviderID: providerID,
		})
		detailLanguage := requirement.Language
		if err != nil {
			detail := err.Error()
			_ = s.subtitleInventory.RecordHistory(ctx, subtitles.HistoryRecordInput{
				MediaFileID: &target.MediaFileID, ItemID: &target.ItemID, EpisodeID: target.EpisodeID,
				Action: "search", Status: "failed", Language: &detailLanguage, Detail: &detail,
			})
			return nil, err
		}
		ranked := subtitles.ScoreSubtitleResults(found, subtitles.ScoreOptions{
			MediaName: target.MediaPath, Forced: requirement.Forced, HearingImpaired: requirement.HearingImpaired,
		})
		results = append(results, ranked...)
		detail := fmt.Sprintf("%d results", len(ranked))
		_ = s.subtitleInventory.RecordHistory(ctx, subtitles.HistoryRecordInput{
			MediaFileID: &target.MediaFileID, ItemID: &target.ItemID, EpisodeID: target.EpisodeID,
			Action: "search", Status: "completed", Language: &detailLanguage, Detail: &detail,
		})
	}
	sort.SliceStable(results, func(i, j int) bool {
		scoreI, scoreJ := 0.0, 0.0
		if results[i].Score != nil {
			scoreI = *results[i].Score
		}
		if results[j].Score != nil {
			scoreJ = *results[j].Score
		}
		return scoreI > scoreJ
	})
	return results, nil
}

func subtitleJobIDValue(jobID string) any {
	if jobID == "" {
		return nil
	}
	return jobID
}

func (s *Server) handleSearchSubtitles(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	mediaFileID, err := requireString(body, "mediaFileId", 0, 0)
	if err != nil {
		return err
	}
	language, err := optionalString(body, "language")
	if err != nil {
		return err
	}
	providerID, err := optionalString(body, "providerId")
	if err != nil {
		return err
	}
	target, err := s.requireSubtitleTarget(r.Context(), mediaFileID)
	if err != nil {
		return err
	}
	results, err := s.searchSubtitleTarget(r.Context(), target, language, providerID)
	if err != nil {
		return err
	}
	cached := s.subtitleSvc.CacheSearchResults(target.MediaFileID, results)
	writeJSON(w, http.StatusOK, map[string]any{"results": cached})
	return nil
}

func subtitleSelectedID(result subtitles.SubtitleSearchResult) string {
	if result.FileID != nil {
		return strconv.Itoa(*result.FileID)
	}
	return result.ID
}

func (s *Server) handleDownloadSubtitle(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	mediaFileID, err := requireString(body, "mediaFileId", 0, 0)
	if err != nil {
		return err
	}
	searchID, err := requireString(body, "searchId", 0, 0)
	if err != nil {
		return err
	}
	replace, err := optionalBool(body, "replace")
	if err != nil {
		return err
	}
	replaceValue := replace != nil && *replace
	target, err := s.requireSubtitleTarget(r.Context(), mediaFileID)
	if err != nil {
		return err
	}
	result, err := s.subtitleSvc.ResolveSearchResult(target.MediaFileID, searchID)
	if err != nil {
		return err
	}
	dedupeKey := fmt.Sprintf("subtitle:%s:%s", target.MediaFileID, subtitleSelectedID(result))
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "subtitle.download", Category: "user",
		Payload:   map[string]any{"target": target, "result": result, "replace": replaceValue},
		DedupeKey: &dedupeKey,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": jobID != "", "jobId": subtitleJobIDValue(jobID)})
	return nil
}

func (s *Server) handleAutoSubtitle(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	mediaFileID, err := requireString(body, "mediaFileId", 0, 0)
	if err != nil {
		return err
	}
	language, err := optionalString(body, "language")
	if err != nil {
		return err
	}
	replace, err := optionalBool(body, "replace")
	if err != nil {
		return err
	}
	replaceValue := replace != nil && *replace
	target, err := s.requireSubtitleTarget(r.Context(), mediaFileID)
	if err != nil {
		return err
	}
	results, err := s.searchSubtitleTarget(r.Context(), target, language, nil)
	if err != nil {
		return err
	}
	if len(results) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"queued": false, "reason": "No matching subtitles found"})
		return nil
	}
	selected := results[0]
	cached := s.subtitleSvc.CacheSearchResults(target.MediaFileID, []subtitles.SubtitleSearchResult{selected})
	dedupeKey := fmt.Sprintf("subtitle:%s:%s", target.MediaFileID, subtitleSelectedID(selected))
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "subtitle.download", Category: "user",
		Payload:   map[string]any{"target": target, "result": selected, "replace": replaceValue},
		DedupeKey: &dedupeKey,
	})
	if err != nil {
		return err
	}
	searchID := ""
	if len(cached) > 0 && cached[0].SearchID != nil {
		searchID = *cached[0].SearchID
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": jobID != "", "jobId": subtitleJobIDValue(jobID), "searchId": searchID})
	return nil
}

func parseSubtitleItemIDs(body map[string]any) ([]string, bool, error) {
	raw, exists := body["itemIds"]
	if !exists {
		return nil, false, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, true, validationError("itemIds", fmt.Sprintf("Invalid input: expected array, received %s", jsonTypeName(raw)))
	}
	if len(list) > 1000 {
		return nil, true, validationError("itemIds", "Too big: expected array to have <=1000 items")
	}
	out := make([]string, 0, len(list))
	for i, entry := range list {
		text, ok := entry.(string)
		if !ok {
			return nil, true, validationError(fmt.Sprintf("itemIds.%d", i), fmt.Sprintf("Invalid input: expected string, received %s", jsonTypeName(entry)))
		}
		out = append(out, text)
	}
	return out, true, nil
}

func (s *Server) handleSubtitleWantedJob(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	itemIDs, present, err := parseSubtitleItemIDs(body)
	if err != nil {
		return err
	}
	payload := map[string]any{"manual": true}
	if present {
		payload["itemIds"] = itemIDs
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "subtitle.wanted", Payload: payload, Category: "user"})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": jobID != "", "jobId": subtitleJobIDValue(jobID)})
	return nil
}

func (s *Server) handleSubtitleInventoryJob(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	mediaFileID, err := optionalString(body, "mediaFileId")
	if err != nil {
		return err
	}
	itemID, err := optionalString(body, "itemId")
	if err != nil {
		return err
	}
	payload := map[string]any{}
	if mediaFileID != nil {
		payload["mediaFileId"] = *mediaFileID
	}
	if itemID != nil {
		payload["itemId"] = *itemID
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "subtitle.inventory", Payload: payload, Category: "maintenance"})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": jobID != "", "jobId": subtitleJobIDValue(jobID)})
	return nil
}

func (s *Server) handleUploadSubtitle(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	mediaFileIDRaw, present := subtitleQueryValue(r, "mediaFileId")
	if !present {
		return validationError("mediaFileId", "Invalid input: expected string, received undefined")
	}
	languageRaw, present := subtitleQueryValue(r, "language")
	if !present {
		return validationError("language", "Invalid input: expected string, received undefined")
	}
	if jsLen(languageRaw) < 2 {
		return validationError("language", "Too small: expected string to have >=2 characters")
	}
	if jsLen(languageRaw) > 20 {
		return validationError("language", "Too big: expected string to have <=20 characters")
	}
	formatRaw, present := subtitleQueryValue(r, "format")
	if !present {
		return validationError("format", "Invalid input: expected string, received undefined")
	}
	validFormat := false
	for _, candidate := range []string{"srt", "ass", "ssa", "vtt", "sub", "idx", "sup"} {
		if formatRaw == candidate {
			validFormat = true
			break
		}
	}
	if !validFormat {
		return validationError("format", `Invalid option: expected one of ["srt","ass","ssa","vtt","sub","idx","sup"]`)
	}
	coercedBool := func(field string) bool {
		if raw, present := subtitleQueryValue(r, field); present {
			return raw != ""
		}
		return false
	}
	forced := coercedBool("forced")
	hearingImpaired := coercedBool("hearingImpaired")
	replace := coercedBool("replace")
	target, err := s.requireSubtitleTarget(r.Context(), mediaFileIDRaw)
	if err != nil {
		return err
	}
	language := scan.NormalizeLanguage(&languageRaw)
	if language == nil {
		return apierr.BadRequest("A known subtitle language is required", nil)
	}
	flags := []string{}
	if forced {
		flags = append(flags, "forced")
	}
	if hearingImpaired {
		flags = append(flags, "sdh")
	}
	destination := subtitles.SubtitleSidecarPath(target.MediaPath, *language, formatRaw, flags)
	mediaDir, err := filepath.Abs(filepath.Dir(target.MediaPath))
	if err != nil {
		return err
	}
	destDir, err := filepath.Abs(filepath.Dir(destination))
	if err != nil {
		return err
	}
	if destDir != mediaDir {
		return apierr.BadRequest("Invalid subtitle destination", nil)
	}
	if isBlockedPath(destination) {
		return fmt.Errorf("Path is restricted: %s", destination)
	}
	if info, err := os.Lstat(destination); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return apierr.BadRequest("Subtitle destination cannot be a symlink", nil)
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, subtitleUploadLimit+1))
	if err != nil {
		return err
	}
	if len(data) > subtitleUploadLimit {
		return apierr.BadRequest("Subtitle upload exceeds the 8 MB limit", nil)
	}
	if len(data) == 0 {
		return apierr.BadRequest("Subtitle upload is empty", nil)
	}
	if err := subtitles.WriteSubtitleAtomic(destination, data, replace); err != nil {
		return err
	}
	if err := s.subtitleInventory.RefreshMediaFile(r.Context(), target.MediaFileID); err != nil {
		return err
	}
	uploadLanguage := *language
	if err := s.subtitleInventory.RecordHistory(r.Context(), subtitles.HistoryRecordInput{
		MediaFileID: &target.MediaFileID, ItemID: &target.ItemID, EpisodeID: target.EpisodeID,
		Action: "upload", Status: "completed", Language: &uploadLanguage, Flags: flags, Path: &destination,
	}); err != nil {
		return err
	}
	if s.events != nil {
		s.events.Emit(r.Context(), "subtitle.uploaded", map[string]any{
			"itemId": target.ItemID, "mediaFileId": target.MediaFileID, "path": destination, "language": uploadLanguage,
		})
	}
	if s.notificationSvc != nil {
		s.notificationSvc.NotifyTrigger(r.Context(), "subtitle", notifications.Message{
			Title:   fmt.Sprintf("Subtitle uploaded for %s", target.Title),
			Message: fmt.Sprintf("%s · %s", uploadLanguage, formatRaw),
		})
	}
	var pathValue any
	if s.subtitleIsAdmin(r) {
		pathValue = destination
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "path": pathValue})
	return nil
}

func (s *Server) handleDeleteSubtitleTrack(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireSubtitlesModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requireSubtitlesServices(); err != nil {
		return err
	}
	id := r.PathValue("id")
	var mediaFileID, kind, itemID, title string
	var path, language, episodeID sql.NullString
	err := s.db.QueryRow(r.Context(),
		`SELECT st.media_file_id, st.kind, st.path, st.language, mf.item_id, mf.episode_id, li.title
		 FROM subtitle_tracks st
		 JOIN media_files mf ON mf.id = st.media_file_id
		 JOIN library_items li ON li.id = mf.item_id
		 WHERE st.id = ?`, id).
		Scan(&mediaFileID, &kind, &path, &language, &itemID, &episodeID, &title)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("Subtitle track")
	}
	if err != nil {
		return err
	}
	if kind != "external" || !path.Valid || path.String == "" {
		return apierr.BadRequest("Embedded subtitle streams cannot be deleted", nil)
	}
	if isBlockedPath(path.String) {
		return fmt.Errorf("Path is restricted: %s", path.String)
	}
	if info, err := os.Lstat(path.String); err == nil && info.Mode()&os.ModeSymlink != 0 {
		return apierr.BadRequest("Subtitle destination cannot be a symlink", nil)
	}
	if err := os.Remove(path.String); err != nil {
		return err
	}
	if err := s.subtitleInventory.RefreshMediaFile(r.Context(), mediaFileID); err != nil {
		return err
	}
	var languagePtr *string
	if language.Valid {
		value := language.String
		languagePtr = &value
	}
	var episodePtr *string
	if episodeID.Valid {
		value := episodeID.String
		episodePtr = &value
	}
	if err := s.subtitleInventory.RecordHistory(r.Context(), subtitles.HistoryRecordInput{
		MediaFileID: &mediaFileID, ItemID: &itemID, EpisodeID: episodePtr,
		Action: "delete", Status: "completed", Language: languagePtr, Path: &path.String,
	}); err != nil {
		return err
	}
	if s.events != nil {
		payload := map[string]any{"itemId": itemID, "mediaFileId": mediaFileID, "path": path.String}
		if languagePtr != nil {
			payload["language"] = *languagePtr
		}
		s.events.Emit(r.Context(), "subtitle.deleted", payload)
	}
	if s.notificationSvc != nil {
		message := "Unknown language"
		if languagePtr != nil {
			message = *languagePtr
		}
		s.notificationSvc.NotifyTrigger(r.Context(), "subtitle", notifications.Message{
			Title: "Subtitle deleted for " + title, Message: message,
		})
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}
