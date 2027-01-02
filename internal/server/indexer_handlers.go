package server

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/indexers"
)

func parseCategoriesField(body map[string]any, field string) (any, error) {
	value, present := body[field]
	if !present || value == nil {
		return nil, nil
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, validationError(field, "Invalid input: expected record, received "+jsonTypeName(value))
	}
	out := map[string][]int{}
	for key, raw := range object {
		list, ok := raw.([]any)
		if !ok {
			return nil, validationError(field+"."+key, "Invalid input: expected array, received "+jsonTypeName(raw))
		}
		numbers := make([]int, 0, len(list))
		for i, entry := range list {
			number, err := numberValue(entry)
			if err != nil {
				return nil, validationError(fmt.Sprintf("%s.%s.%d", field, key, i), "Invalid input: expected number, received "+jsonTypeName(entry))
			}
			if number != math.Trunc(number) {
				return nil, validationError(fmt.Sprintf("%s.%s.%d", field, key, i), "Invalid input: expected int, received number")
			}
			numbers = append(numbers, int(number))
		}
		out[key] = numbers
	}
	return out, nil
}

func parseIndexerSecrets(body map[string]any) (indexers.Secrets, bool, error) {
	raw, present := body["secrets"]
	if !present {
		return nil, false, nil
	}
	if raw == nil {
		return nil, false, validationError("secrets", "Invalid input: expected object, received null")
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, false, validationError("secrets", "Invalid input: expected object, received "+jsonTypeName(raw))
	}
	secrets := indexers.Secrets{}
	for _, key := range []string{"password", "cookies", "passkey", "rssUrl"} {
		value, present := object[key]
		if !present {
			continue
		}
		str, ok := value.(string)
		if !ok {
			return nil, false, validationError("secrets."+key, "Invalid input: expected string, received "+jsonTypeName(value))
		}
		if str != "" {
			secrets[key] = str
		}
	}
	return secrets, true, nil
}

func (s *Server) handleListIndexers(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	list, err := s.indexerSvc.List(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func indexerConfigMap(config indexers.Config) (map[string]any, error) {
	encoded, err := json.Marshal(config)
	if err != nil {
		return nil, err
	}
	out := map[string]any{}
	if err := json.Unmarshal(encoded, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) handleSaveIndexer(w http.ResponseWriter, r *http.Request) error {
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
	kind, err := optionalEnumDefault(body, "kind", []string{"torznab", "newznab", "nyaa", "iptorrents", "custom"}, "torznab")
	if err != nil {
		return err
	}
	baseURLValue, err := optionalString(body, "baseUrl")
	if err != nil {
		return err
	}
	baseURL := ""
	if baseURLValue != nil {
		baseURL = *baseURLValue
	}
	apiKey, err := optionalString(body, "apiKey")
	if err != nil {
		return err
	}
	categories, err := parseCategoriesField(body, "categories")
	if err != nil {
		return err
	}
	var settings any
	settingsSet := false
	if raw, present := body["settings"]; present {
		if raw == nil {
			return validationError("settings", "Invalid input: expected record, received null")
		}
		object, ok := raw.(map[string]any)
		if !ok {
			return validationError("settings", "Invalid input: expected record, received "+jsonTypeName(raw))
		}
		settings = object
		settingsSet = true
	}
	secrets, secretsSet, err := parseIndexerSecrets(body)
	if err != nil {
		return err
	}
	priority := 25
	if _, present := body["priority"]; present {
		parsed, err := optionalNumberBound(body, "priority", 1, 50, false)
		if err != nil {
			return err
		}
		priority = int(*parsed)
	}
	enabled, err := optionalBoolDefault(body, "enabled", true)
	if err != nil {
		return err
	}
	enableMovies, err := optionalBoolDefault(body, "enableMovies", true)
	if err != nil {
		return err
	}
	enableTv, err := optionalBoolDefault(body, "enableTv", true)
	if err != nil {
		return err
	}
	enableAnime, err := optionalBoolDefault(body, "enableAnime", true)
	if err != nil {
		return err
	}
	if !s.modules.KindEnabled("anime") {
		enableAnime = false
	}
	if baseURL == "" {
		switch kind {
		case "nyaa":
			baseURL = "https://nyaa.si"
		case "iptorrents":
			baseURL = "https://iptorrents.com"
		}
	}
	saved, err := s.indexerSvc.Save(r.Context(), indexers.SaveInput{
		ID: idValue, Name: name, Kind: kind, BaseURL: baseURL, APIKey: apiKey,
		Categories: categories, Settings: settings, SettingsSet: settingsSet,
		Secrets: secrets, SecretsSet: secretsSet, Priority: priority,
		Enabled: &enabled, EnableMovies: &enableMovies, EnableTv: &enableTv, EnableAnime: &enableAnime,
	})
	if err != nil {
		return err
	}
	if saved.Kind == "iptorrents" {
		password := ""
		cookies := ""
		if secrets != nil {
			password, _ = secrets["password"].(string)
			cookies, _ = secrets["cookies"].(string)
		}
		if password != "" || cookies != "" {
			check, testErr := s.indexerSvc.Test(r.Context(), saved.ID)
			ok := testErr == nil && check.OK
			checkError := check.Error
			if testErr != nil {
				checkError = testErr.Error()
			}
			if !ok {
				if checkError == "" {
					checkError = "IPTorrents verification failed."
				}
				response, err := indexerConfigMap(saved)
				if err != nil {
					return err
				}
				response["error"] = checkError
				writeJSON(w, http.StatusOK, response)
				return nil
			}
		}
	}
	writeJSON(w, http.StatusOK, saved)
	return nil
}

func (s *Server) handleDeleteIndexer(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.indexerSvc.Remove(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleTestIndexer(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	result, err := s.indexerSvc.Test(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleSearchIndexer(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	queryValues, present := r.URL.Query()["query"]
	if !present {
		return validationError("query", "Invalid input: expected string, received undefined")
	}
	if len(queryValues) == 0 || queryValues[0] == "" {
		return validationError("query", "Too small: expected string to have >=1 characters")
	}
	adapter, err := s.indexerSvc.AdapterFor(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	limit := 50
	results, err := adapter.Search(r.Context(), indexers.SearchRequest{Query: queryValues[0], Limit: &limit})
	if err != nil {
		return err
	}
	if results == nil {
		results = []indexers.Result{}
	}
	writeJSON(w, http.StatusOK, results)
	return nil
}

func (s *Server) handleListTrackers(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	search := r.URL.Query().Get("search")
	trackerType := r.URL.Query().Get("type")
	where := []string{}
	args := []any{}
	if search != "" {
		where = append(where, "(LOWER(name) LIKE ? OR LOWER(description) LIKE ?)")
		pattern := "%" + strings.ToLower(search) + "%"
		args = append(args, pattern, pattern)
	}
	if trackerType != "" {
		where = append(where, "type = ?")
		args = append(args, trackerType)
	}
	query := `SELECT * FROM tracker_catalog`
	if len(where) > 0 {
		query += ` WHERE ` + strings.Join(where, " AND ")
	}
	query += ` ORDER BY name`
	rows, err := s.queryMaps(r.Context(), query, args...)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		categories := parseJSONField(row["categories"])
		if categories == nil {
			categories = []any{}
		}
		definition := parseJSONField(row["definition"])
		out = append(out, map[string]any{
			"id": row["id"], "slug": row["slug"], "name": row["name"], "type": row["type"],
			"website": row["website"], "description": row["description"],
			"categories": categories, "authKind": row["auth_kind"], "invitation": row["invitation"],
			"definition": definition,
		})
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleGetTracker(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	slug := r.PathValue("slug")
	rows, err := s.queryMaps(r.Context(), `SELECT * FROM tracker_catalog WHERE slug = ? OR id = ? LIMIT 1`, slug, slug)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return apierr.NotFound("Tracker")
	}
	writeJSON(w, http.StatusOK, rows[0])
	return nil
}

func (s *Server) handleAddTracker(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	slug := r.PathValue("slug")
	rows, err := s.queryMaps(r.Context(), `SELECT * FROM tracker_catalog WHERE slug = ? LIMIT 1`, slug)
	if err != nil {
		return err
	}
	if len(rows) == 0 {
		return apierr.NotFound("Tracker")
	}
	row := rows[0]
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	apiKey, err := optionalString(body, "apiKey")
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
	cookies, err := optionalString(body, "cookies")
	if err != nil {
		return err
	}
	rssURL, err := optionalString(body, "rssUrl")
	if err != nil {
		return err
	}
	baseURLBody, err := optionalString(body, "baseUrl")
	if err != nil {
		return err
	}
	nameBody, err := optionalString(body, "name")
	if err != nil {
		return err
	}
	definition := map[string]any{}
	if raw, ok := row["definition"].(string); ok && raw != "" {
		_ = json.Unmarshal([]byte(raw), &definition)
	}
	definitionBaseURL, _ := definition["baseUrl"].(string)
	definitionKind, _ := definition["kind"].(string)
	if definitionKind == "" {
		definitionKind = "torznab"
	}
	baseURL := definitionBaseURL
	if baseURLBody != nil {
		baseURL = *baseURLBody
	}
	kind := definitionKind
	if baseURL == "" && kind != "nyaa" && kind != "iptorrents" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "This tracker has no API endpoint; configure it manually."})
		return nil
	}
	if (kind == "torznab" || kind == "newznab") && !downloadStringTruthy(apiKey) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "This tracker needs an API key."})
		return nil
	}
	pastedCookies := ""
	if downloadStringTruthy(cookies) {
		pastedCookies = *cookies
	} else if kind == "iptorrents" && downloadStringTruthy(apiKey) {
		pastedCookies = *apiKey
	}
	if kind == "iptorrents" && !(downloadStringTruthy(username) && downloadStringTruthy(password)) && pastedCookies == "" {
		writeJSON(w, http.StatusOK, map[string]any{"error": "IPTorrents password login is blocked by Cloudflare Turnstile. Paste a browser session cookie (or a personal RSS URL)."})
		return nil
	}
	nativeKind := ""
	if kind == "iptorrents" || kind == "nyaa" {
		nativeKind = kind
	}
	var existing map[string]any
	if nativeKind != "" {
		existingRows, err := s.queryMaps(r.Context(), `SELECT * FROM indexers WHERE kind = ? ORDER BY priority LIMIT 1`, nativeKind)
		if err != nil {
			return err
		}
		if len(existingRows) > 0 {
			existing = existingRows[0]
		}
	}
	name := ""
	if nameBody != nil {
		name = *nameBody
	} else if existing != nil {
		name, _ = existing["name"].(string)
	} else {
		name, _ = row["name"].(string)
	}
	if baseURL == "" {
		if kind == "nyaa" {
			baseURL = "https://nyaa.si"
		} else {
			baseURL = "https://iptorrents.com"
		}
	}
	var existingID *string
	priority := 25
	enabled := true
	enableMovies := true
	enableTv := true
	enableAnime := true
	if existing != nil {
		if value, ok := existing["id"].(string); ok {
			existingID = &value
		}
		if value, ok := existing["priority"]; ok && value != nil {
			switch v := value.(type) {
			case int64:
				priority = int(v)
			case float64:
				priority = int(v)
			case int:
				priority = v
			}
		}
		enabled = dbBool(existing["enabled"])
		enableMovies = dbBool(existing["enable_movies"])
		enableTv = dbBool(existing["enable_tv"])
		enableAnime = dbBool(existing["enable_anime"])
	}
	var settings any
	if downloadStringTruthy(username) {
		settings = map[string]any{"username": *username}
	}
	var secrets indexers.Secrets
	secretsSet := false
	if downloadStringTruthy(password) || downloadStringTruthy(rssURL) || pastedCookies != "" {
		secrets = indexers.Secrets{}
		if password != nil {
			secrets["password"] = *password
		}
		if rssURL != nil {
			secrets["rssUrl"] = *rssURL
		}
		if pastedCookies != "" {
			secrets["cookies"] = pastedCookies
		}
		secretsSet = true
	}
	var saveAPIKey *string
	if kind != "iptorrents" {
		saveAPIKey = apiKey
	}
	saved, err := s.indexerSvc.Save(r.Context(), indexers.SaveInput{
		ID: existingID, Name: name, Kind: kind, BaseURL: baseURL, APIKey: saveAPIKey,
		Categories: nil, Settings: settings, SettingsSet: true,
		Secrets: secrets, SecretsSet: secretsSet, Priority: priority,
		Enabled: &enabled, EnableMovies: &enableMovies, EnableTv: &enableTv, EnableAnime: &enableAnime,
	})
	if err != nil {
		return err
	}
	if kind == "iptorrents" || kind == "nyaa" {
		check, testErr := s.indexerSvc.Test(r.Context(), saved.ID)
		ok := testErr == nil && check.OK
		checkError := check.Error
		if testErr != nil {
			checkError = testErr.Error()
		}
		if !ok {
			if existing == nil {
				_ = s.indexerSvc.Remove(r.Context(), saved.ID)
			}
			if checkError == "" {
				checkError = "Tracker verification failed."
			}
			writeJSON(w, http.StatusOK, map[string]any{"error": checkError})
			return nil
		}
	}
	response, err := indexerConfigMap(saved)
	if err != nil {
		return err
	}
	response["ircSource"] = nil
	writeJSON(w, http.StatusOK, response)
	return nil
}
