package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/downloads"
)

func optionalNumberBound(body map[string]any, field string, min, max float64, integer bool) (*float64, error) {
	raw, ok := body[field]
	if !ok {
		return nil, nil
	}
	if raw == nil {
		return nil, validationError(field, "Invalid input: expected number, received null")
	}
	parsed, err := numberValue(raw)
	if err != nil {
		return nil, validationError(field, "Invalid input: expected number, received "+jsonTypeName(raw))
	}
	if integer && parsed != math.Trunc(parsed) {
		return nil, validationError(field, "Invalid input: expected int, received number")
	}
	format := func(v float64) string { return strconv.FormatFloat(v, 'f', -1, 64) }
	if parsed < min {
		return nil, validationError(field, "Too small: expected number to be >="+format(min))
	}
	if max > 0 && parsed > max {
		return nil, validationError(field, "Too big: expected number to be <="+format(max))
	}
	return &parsed, nil
}

func requireURLField(body map[string]any, field string) (string, error) {
	value, err := requireString(body, field, 0, 0)
	if err != nil {
		return "", err
	}
	parsed, err := url.Parse(value)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", validationError(field, "Invalid URL")
	}
	return value, nil
}

func ptrValue(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func trimmedOrNil(value *string) *string {
	if value == nil {
		return nil
	}
	trimmed := strings.TrimSpace(*value)
	if trimmed == "" {
		return nil
	}
	return &trimmed
}

func dbStringTruthy(value any) bool {
	switch v := value.(type) {
	case nil:
		return false
	case string:
		return v != ""
	case []byte:
		return len(v) > 0
	default:
		return true
	}
}

func dbBool(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case int64:
		return v != 0
	case int:
		return v != 0
	case float64:
		return v != 0
	default:
		return false
	}
}

func (s *Server) handleListDownloadClients(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	rows, err := s.queryMaps(r.Context(), `SELECT * FROM download_clients ORDER BY priority`)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		health := parseJSONField(row["health"])
		out = append(out, map[string]any{
			"id":             row["id"],
			"name":           row["name"],
			"kind":           row["kind"],
			"engine":         row["engine"],
			"url":            row["url"],
			"username":       row["username"],
			"category":       row["category"],
			"priority":       row["priority"],
			"enabled":        dbBool(row["enabled"]),
			"downloadDir":    row["download_dir"],
			"remotePath":     row["remote_path"],
			"localPath":      row["local_path"],
			"hasCredentials": dbStringTruthy(row["password_enc"]) || dbStringTruthy(row["api_key_enc"]),
			"health":         health,
		})
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleSaveDownloadClient(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	idValue, err := optionalString(body, "id")
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 0)
	if err != nil {
		return err
	}
	kind, err := requiredBodyEnum(body, "kind", []string{"torrent", "usenet"})
	if err != nil {
		return err
	}
	engine, err := requiredBodyEnum(body, "engine", []string{"qbittorrent", "sabnzbd", "transmission", "nzbget"})
	if err != nil {
		return err
	}
	urlValue, err := requireURLField(body, "url")
	if err != nil {
		return err
	}
	username, err := optionalString(body, "username")
	if err != nil {
		return err
	}
	password, err := optionalString(body, "password")
	if err != nil {
		return err
	}
	apiKey, err := optionalString(body, "apiKey")
	if err != nil {
		return err
	}
	category, err := optionalString(body, "category")
	if err != nil {
		return err
	}
	priority := 1.0
	if _, present := body["priority"]; present {
		parsed, err := optionalNumberBound(body, "priority", -math.MaxFloat64, 0, false)
		if err != nil {
			return err
		}
		priority = *parsed
	}
	enabled, err := optionalBoolDefault(body, "enabled", true)
	if err != nil {
		return err
	}
	downloadDir, err := optionalString(body, "downloadDir")
	if err != nil {
		return err
	}
	remotePath, err := optionalString(body, "remotePath")
	if err != nil {
		return err
	}
	localPath, err := optionalString(body, "localPath")
	if err != nil {
		return err
	}
	if kind == "torrent" && engine != "qbittorrent" && engine != "transmission" {
		return apierr.BadRequest("Torrent clients must use qBittorrent or Transmission", nil)
	}
	if kind == "usenet" && engine != "sabnzbd" && engine != "nzbget" {
		return apierr.BadRequest("Usenet clients must use SABnzbd or NZBGet", nil)
	}
	remote := trimmedOrNil(remotePath)
	local := trimmedOrNil(localPath)
	if !downloads.IsValidPathMapping(remote, local) {
		return apierr.BadRequest("Set both the client path and the local path, or leave both blank", nil)
	}
	if remote != nil && !downloads.IsValidRemotePath(*remote) {
		return apierr.BadRequest("The client path must be an absolute path (for example /downloads or D:\\Downloads)", nil)
	}
	if local != nil && !downloads.IsValidLocalPath(*local) {
		return apierr.BadRequest("The local path must be an absolute path inside the Whydah container (for example /storage/downloads)", nil)
	}
	id := ""
	if idValue != nil {
		id = *idValue
	} else {
		id = engine + "-" + strconv.FormatInt(time.Now().UnixMilli(), 36)
	}
	var passwordEnc, apiKeyEnc any
	if downloadStringTruthy(password) {
		if s.secrets == nil {
			return errors.New("secret box is not configured")
		}
		encrypted, err := s.secrets.EncryptString(*password)
		if err != nil {
			return err
		}
		passwordEnc = encrypted
	}
	if downloadStringTruthy(apiKey) {
		if s.secrets == nil {
			return errors.New("secret box is not configured")
		}
		encrypted, err := s.secrets.EncryptString(*apiKey)
		if err != nil {
			return err
		}
		apiKeyEnc = encrypted
	}
	enabledValue := 0
	if enabled {
		enabledValue = 1
	}
	dir := trimmedOrNil(downloadDir)
	if _, err := s.db.Exec(r.Context(),
		`INSERT INTO download_clients (id, name, kind, engine, url, username, password_enc, api_key_enc, category, priority, enabled, download_dir, remote_path, local_path)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, kind = excluded.kind, engine = excluded.engine, url = excluded.url, username = excluded.username,
		   password_enc = COALESCE(excluded.password_enc, download_clients.password_enc), api_key_enc = COALESCE(excluded.api_key_enc, download_clients.api_key_enc),
		   category = excluded.category, priority = excluded.priority, enabled = excluded.enabled, download_dir = excluded.download_dir,
		   remote_path = excluded.remote_path, local_path = excluded.local_path`,
		id, name, kind, engine, urlValue, ptrValue(username), passwordEnc, apiKeyEnc, ptrValue(category), priority, enabledValue, ptrValue(dir), ptrValue(remote), ptrValue(local)); err != nil {
		return err
	}
	if err := s.downloadSvc.Configure(r.Context()); err != nil {
		return err
	}
	response := map[string]any{"id": id}
	if engine == "qbittorrent" && downloadStringTruthy(category) {
		if adapter, ok := s.downloadSvc.TryGet(id); ok {
			if ensurer, ok := adapter.(downloads.CategoryEnsurer); ok {
				ensured := ensurer.EnsureCategory(r.Context(), *category)
				response["categoryCreated"] = ensured.Created
				if ensured.Error != "" {
					response["warning"] = "Client saved, but the category could not be created: " + ensured.Error
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, response)
	return nil
}

func (s *Server) handleDeleteDownloadClient(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(), `DELETE FROM download_clients WHERE id = ?`, r.PathValue("id")); err != nil {
		return err
	}
	if err := s.downloadSvc.Configure(r.Context()); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func buildDetectedAdapter(engine, urlValue string, username, password, apiKey *string) downloads.Adapter {
	user := ""
	if username != nil {
		user = *username
	}
	pass := ""
	if password != nil {
		pass = *password
	}
	switch engine {
	case "qbittorrent":
		return downloads.NewQbittorrentAdapter(downloads.QbittorrentOptions{URL: urlValue, Username: user, Password: pass})
	case "transmission":
		return downloads.NewTransmissionAdapter(downloads.TransmissionOptions{URL: urlValue, Username: user, Password: pass})
	case "nzbget":
		return downloads.NewNzbgetAdapter(downloads.NzbgetOptions{URL: urlValue, Username: user, Password: pass})
	default:
		key := ""
		if apiKey != nil {
			key = *apiKey
		}
		return downloads.NewSabnzbdAdapter(downloads.SabnzbdOptions{URL: urlValue, APIKey: key})
	}
}

func testResultFields(result downloads.TestResult, target map[string]any) map[string]any {
	target["ok"] = result.OK
	if result.Version != "" {
		target["version"] = result.Version
	}
	if result.Error != "" {
		target["error"] = result.Error
	}
	return target
}

func nullablePathValue(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func (s *Server) handleDetectDownloadClient(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	engine, err := requiredBodyEnum(body, "engine", []string{"qbittorrent", "sabnzbd", "transmission", "nzbget"})
	if err != nil {
		return err
	}
	urlValue, err := requireURLField(body, "url")
	if err != nil {
		return err
	}
	username, err := optionalString(body, "username")
	if err != nil {
		return err
	}
	password, err := optionalString(body, "password")
	if err != nil {
		return err
	}
	apiKey, err := optionalString(body, "apiKey")
	if err != nil {
		return err
	}
	category, err := optionalString(body, "category")
	if err != nil {
		return err
	}
	adapter := buildDetectedAdapter(engine, urlValue, username, password, apiKey)
	result := adapter.Test(r.Context())
	if !result.OK {
		writeJSON(w, http.StatusOK, result)
		return nil
	}
	response := testResultFields(result, map[string]any{})
	if downloadStringTruthy(category) {
		if ensurer, ok := adapter.(downloads.CategoryEnsurer); ok {
			ensured := ensurer.EnsureCategory(r.Context(), *category)
			response["categoryCreated"] = ensured.Created
			if ensured.Error != "" {
				response["categoryError"] = ensured.Error
			}
		}
	}
	response["detectedSavePath"] = nullablePathValue(adapter.DefaultSavePath(r.Context()))
	writeJSON(w, http.StatusOK, response)
	return nil
}

func (s *Server) handleTestDownloadClient(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	id := r.PathValue("id")
	adapter, ok := s.downloadSvc.TryGet(id)
	if !ok {
		writeJSON(w, http.StatusOK, map[string]any{"ok": false, "error": "Client is disabled or not configured"})
		return nil
	}
	result := adapter.Test(r.Context())
	health := testResultFields(result, map[string]any{})
	health["at"] = time.Now().UnixMilli()
	encoded, err := json.Marshal(health)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(), `UPDATE download_clients SET health = ? WHERE id = ?`, string(encoded), id); err != nil {
		return err
	}
	response := testResultFields(result, map[string]any{})
	if result.OK {
		if ensurer, ok := adapter.(downloads.CategoryEnsurer); ok {
			var category sql.NullString
			err := s.db.QueryRow(r.Context(), `SELECT category FROM download_clients WHERE id = ?`, id).Scan(&category)
			if err != nil && !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if category.Valid && category.String != "" {
				ensured := ensurer.EnsureCategory(r.Context(), category.String)
				response["detectedSavePath"] = nullablePathValue(adapter.DefaultSavePath(r.Context()))
				response["categoryCreated"] = ensured.Created
				if ensured.Error != "" {
					response["categoryError"] = ensured.Error
				}
				writeJSON(w, http.StatusOK, response)
				return nil
			}
		}
		response["detectedSavePath"] = nullablePathValue(adapter.DefaultSavePath(r.Context()))
	} else {
		response["detectedSavePath"] = nil
	}
	writeJSON(w, http.StatusOK, response)
	return nil
}

// helper reused by the downloads handlers
func missingClientResponse(w http.ResponseWriter) {
	writeJSON(w, http.StatusOK, map[string]any{"error": "Client not configured"})
}

func (s *Server) configureDownloadClients(ctx context.Context) error {
	if s.downloadSvc == nil {
		return nil
	}
	return s.downloadSvc.Configure(ctx)
}

func downloadStringTruthy(value *string) bool { return value != nil && *value != "" }
