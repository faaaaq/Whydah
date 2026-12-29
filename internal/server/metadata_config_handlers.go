package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"os"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
)

func (s *Server) handleListMetadataProviders(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(),
		`SELECT id, kind, name, enabled, priority, rate_limit, api_key_enc FROM metadata_providers ORDER BY priority`)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var id, kind, name string
		var enabled, priority int
		var rateLimit, apiKeyEnc sql.NullString
		if err := rows.Scan(&id, &kind, &name, &enabled, &priority, &rateLimit, &apiKeyEnc); err != nil {
			return err
		}
		var parsedRateLimit any
		if rateLimit.Valid && rateLimit.String != "" {
			var parsed any
			if err := json.Unmarshal([]byte(rateLimit.String), &parsed); err == nil {
				parsedRateLimit = parsed
			}
		}
		hasAPIKey := (apiKeyEnc.Valid && apiKeyEnc.String != "") ||
			(kind == "tmdb" && os.Getenv("WHYDAH_TMDB_KEY") != "") ||
			(kind == "tvdb" && os.Getenv("WHYDAH_TVDB_KEY") != "")
		out = append(out, map[string]any{
			"id":        id,
			"kind":      kind,
			"name":      name,
			"enabled":   enabled != 0,
			"priority":  priority,
			"rateLimit": parsedRateLimit,
			"hasApiKey": hasAPIKey,
		})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func parseRateLimitField(body map[string]any) (any, error) {
	raw, ok := body["rateLimit"]
	if !ok {
		return nil, nil
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, validationError("rateLimit", "Invalid input: expected object, received "+jsonTypeName(raw))
	}
	parsed := map[string]float64{}
	for _, field := range []string{"requests", "windowMs", "concurrency"} {
		value, exists := object[field]
		if !exists {
			return nil, validationError("rateLimit."+field, "Invalid input: expected number, received undefined")
		}
		number, err := numberValue(value)
		if err != nil {
			return nil, validationError("rateLimit."+field, "Invalid input: expected number, received "+jsonTypeName(value))
		}
		parsed[field] = number
	}
	encoded, err := json.Marshal(parsed)
	if err != nil {
		return nil, err
	}
	return string(encoded), nil
}

func (s *Server) handlePatchMetadataProvider(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	kind := r.PathValue("kind")
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	apiKey, err := optionalString(body, "apiKey")
	if err != nil {
		return err
	}
	enabled, err := optionalBool(body, "enabled")
	if err != nil {
		return err
	}
	priority, err := optionalInt(body, "priority", -(1 << 31), 1<<31)
	if err != nil {
		return err
	}
	rateLimitJSON, err := parseRateLimitField(body)
	if err != nil {
		return err
	}

	var apiKeyEnc any
	if apiKey != nil && *apiKey != "" {
		if s.secrets == nil {
			return apierr.New("internal_error", "Secret storage is not configured", http.StatusInternalServerError, nil)
		}
		encrypted, err := s.secrets.EncryptString(*apiKey)
		if err != nil {
			return err
		}
		apiKeyEnc = encrypted
	}
	var enabledValue any
	if enabled != nil {
		if *enabled {
			enabledValue = 1
		} else {
			enabledValue = 0
		}
	}
	var priorityValue any
	if priority != nil {
		priorityValue = *priority
	}
	var rateLimitValue any
	if rateLimitJSON != nil {
		rateLimitValue = rateLimitJSON
	}
	var existingID string
	err = s.db.QueryRow(r.Context(), `SELECT id FROM metadata_providers WHERE kind = ?`, kind).Scan(&existingID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if err == nil {
		if _, err := s.db.Exec(r.Context(),
			`UPDATE metadata_providers SET api_key_enc = COALESCE(?, api_key_enc), enabled = COALESCE(?, enabled), priority = COALESCE(?, priority), rate_limit = COALESCE(?, rate_limit) WHERE kind = ?`,
			apiKeyEnc, enabledValue, priorityValue, rateLimitValue, kind); err != nil {
			return err
		}
	}
	if err := s.metadataService().ConfigureProviders(r.Context(), s.secrets); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleMetadataRefresh(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if err := s.metadataService().Invalidate(r.Context(), ""); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}
