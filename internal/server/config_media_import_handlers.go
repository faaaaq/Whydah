package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/importlists"
	"github.com/faaaaq/whydah/internal/jobs"
)

func (s *Server) handleListMediaServers(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	rows, err := s.queryMaps(r.Context(),
		`SELECT id, provider, name, url, resolve_ip, enabled, share_watched, last_sync_at, token_enc, user_map_json
		 FROM media_server_connections ORDER BY name`)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		var lastSyncAt any
		if value, ok := row["last_sync_at"]; ok && value != nil {
			switch v := value.(type) {
			case int64:
				if v != 0 {
					lastSyncAt = v
				}
			case float64:
				if v != 0 {
					lastSyncAt = v
				}
			}
		}
		userMap := map[string]any{}
		if raw, ok := row["user_map_json"].(string); ok && raw != "" {
			var parsed map[string]any
			if json.Unmarshal([]byte(raw), &parsed) == nil && parsed != nil {
				userMap = parsed
			}
		}
		out = append(out, map[string]any{
			"id": row["id"], "provider": row["provider"], "name": row["name"], "url": row["url"],
			"resolveIp": row["resolve_ip"], "enabled": dbBool(row["enabled"]), "shareWatched": dbBool(row["share_watched"]),
			"lastSyncAt": lastSyncAt, "hasToken": dbStringTruthy(row["token_enc"]), "userMap": userMap,
		})
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleSaveMediaServer(w http.ResponseWriter, r *http.Request) error {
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
	provider, err := requiredBodyEnum(body, "provider", []string{"plex", "emby", "jellyfin"})
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 0)
	if err != nil {
		return err
	}
	urlValue, err := requireURLField(body, "url")
	if err != nil {
		return err
	}
	resolveIP, err := optionalString(body, "resolveIp")
	if err != nil {
		return err
	}
	token, err := optionalString(body, "token")
	if err != nil {
		return err
	}
	enabled, err := optionalBoolDefault(body, "enabled", true)
	if err != nil {
		return err
	}
	id := ""
	if idValue != nil {
		id = *idValue
	} else {
		id = "media-" + strconv.FormatInt(time.Now().UnixMilli(), 36)
	}
	var tokenEnc any
	if token != nil && *token != "" {
		if s.secrets == nil {
			return errors.New("secret box is not configured")
		}
		encrypted, err := s.secrets.EncryptString(*token)
		if err != nil {
			return err
		}
		tokenEnc = encrypted
	}
	normalizedURL := strings.TrimSuffix(urlValue, "/")
	resolved := trimmedOrNil(resolveIP)
	enabledValue := 0
	if enabled {
		enabledValue = 1
	}
	if _, err := s.db.Exec(r.Context(),
		`INSERT INTO media_server_connections (id, provider, name, url, resolve_ip, token_enc, enabled, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET provider = excluded.provider, name = excluded.name, url = excluded.url, resolve_ip = excluded.resolve_ip,
		   token_enc = COALESCE(excluded.token_enc, media_server_connections.token_enc), enabled = excluded.enabled`,
		id, provider, name, normalizedURL, ptrValue(resolved), tokenEnc, enabledValue, time.Now().UnixMilli()); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

func (s *Server) handleDeleteMediaServer(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(), `DELETE FROM media_server_connections WHERE id = ?`, r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handlePatchMediaServer(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requirePlaybackEnabled(); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	shareWatched, err := optionalBool(body, "shareWatched")
	if err != nil {
		return err
	}
	if shareWatched != nil {
		value := 0
		if *shareWatched {
			value = 1
		}
		if _, err := s.db.Exec(r.Context(), `UPDATE media_server_connections SET share_watched = ? WHERE id = ?`, value, r.PathValue("id")); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleMediaServersWatchedSync(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requirePlaybackEnabled(); err != nil {
		return err
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "watch.state_sync", Category: "normal",
	})
	if err != nil {
		return err
	}
	var jobValue any
	if jobID != "" {
		jobValue = jobID
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": jobID != "", "jobId": jobValue})
	return nil
}

func (s *Server) handleMediaServerSync(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requirePlaybackEnabled(); err != nil {
		return err
	}
	id := r.PathValue("id")
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "watch.sync", Payload: map[string]any{"id": id}, Category: "user",
	})
	if err != nil {
		return err
	}
	var jobValue any
	if jobID != "" {
		jobValue = jobID
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobValue})
	return nil
}

func (s *Server) handleMediaServerUsers(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	id := r.PathValue("id")
	var userMapRaw sql.NullString
	err := s.db.QueryRow(r.Context(), `SELECT user_map_json FROM media_server_connections WHERE id = ?`, id).Scan(&userMapRaw)
	if errors.Is(err, sql.ErrNoRows) {
		writeJSON(w, http.StatusOK, map[string]any{"users": []string{}})
		return nil
	}
	if err != nil {
		return err
	}
	names := map[string]bool{}
	if userMapRaw.Valid && userMapRaw.String != "" {
		var mapped map[string]any
		if json.Unmarshal([]byte(userMapRaw.String), &mapped) == nil {
			for key := range mapped {
				names[key] = true
			}
		}
	}
	rows, err := s.db.Query(r.Context(),
		`SELECT DISTINCT provider_user FROM watch_history WHERE connection_id = ? AND provider_user IS NOT NULL ORDER BY provider_user`, id)
	if err != nil {
		return err
	}
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			rows.Close()
			return err
		}
		names[name] = true
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	users := make([]string, 0, len(names))
	for name := range names {
		users = append(users, name)
	}
	sort.Strings(users)
	writeJSON(w, http.StatusOK, map[string]any{"users": users})
	return nil
}

func parseStringMapField(body map[string]any, field string) (map[string]string, error) {
	raw, present := body[field]
	if !present {
		return nil, validationError(field, "Invalid input: expected record, received undefined")
	}
	if raw == nil {
		return nil, validationError(field, "Invalid input: expected record, received null")
	}
	object, ok := raw.(map[string]any)
	if !ok {
		return nil, validationError(field, "Invalid input: expected record, received "+jsonTypeName(raw))
	}
	out := map[string]string{}
	for key, value := range object {
		str, ok := value.(string)
		if !ok {
			return nil, validationError(field+"."+key, "Invalid input: expected string, received "+jsonTypeName(value))
		}
		out[key] = str
	}
	return out, nil
}

func (s *Server) handlePatchMediaServerUserMap(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	mapping, err := parseStringMapField(body, "userMap")
	if err != nil {
		return err
	}
	encoded, err := json.Marshal(mapping)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(), `UPDATE media_server_connections SET user_map_json = ? WHERE id = ?`, string(encoded), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleListMediaIdentities(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	rows, err := s.queryMaps(r.Context(),
		`SELECT i.id, i.user_id, i.username, i.provider, i.connection_id, m.name AS connection_name, u.username AS user_username
		 FROM user_media_identities i
		 LEFT JOIN media_server_connections m ON m.id = i.connection_id
		 LEFT JOIN users u ON u.id = i.user_id
		 ORDER BY u.username, i.username`)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"identities": rows})
	return nil
}

func (s *Server) mergeMediaServerUserMap(r *http.Request, connectionID string, entries map[string]string) error {
	var existing sql.NullString
	err := s.db.QueryRow(r.Context(), `SELECT user_map_json FROM media_server_connections WHERE id = ?`, connectionID).Scan(&existing)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	mapping := map[string]string{}
	if existing.Valid && existing.String != "" {
		var parsed map[string]string
		if json.Unmarshal([]byte(existing.String), &parsed) == nil && parsed != nil {
			mapping = parsed
		}
	}
	for key, value := range entries {
		mapping[key] = value
	}
	encoded, err := json.Marshal(mapping)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(r.Context(), `UPDATE media_server_connections SET user_map_json = ? WHERE id = ?`, string(encoded), connectionID)
	return err
}

func (s *Server) handleLinkMediaIdentity(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	connectionID, err := requireString(body, "connectionId", 1, 0)
	if err != nil {
		return err
	}
	providerUserID, err := requireString(body, "providerUserId", 1, 0)
	if err != nil {
		return err
	}
	username, err := requireString(body, "username", 1, 0)
	if err != nil {
		return err
	}
	userID := r.PathValue("id")
	var userExists string
	err = s.db.QueryRow(r.Context(), `SELECT id FROM users WHERE id = ?`, userID).Scan(&userExists)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("User")
	}
	if err != nil {
		return err
	}
	var connectionProvider string
	err = s.db.QueryRow(r.Context(), `SELECT provider FROM media_server_connections WHERE id = ?`, connectionID).Scan(&connectionProvider)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("Media server")
	}
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(),
		`INSERT INTO user_media_identities (id, user_id, connection_id, provider, provider_user_id, username, created_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(connection_id, provider_user_id) DO UPDATE SET user_id = excluded.user_id, username = excluded.username`,
		ids.NewULID(), userID, connectionID, connectionProvider, providerUserID, username, time.Now().UnixMilli()); err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(),
		`UPDATE watch_history SET user_id = ? WHERE connection_id = ? AND provider_user = ?`,
		userID, connectionID, username); err != nil {
		return err
	}
	if err := s.mergeMediaServerUserMap(r, connectionID, map[string]string{username: userID, providerUserID: userID}); err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "watch.sync", Payload: map[string]any{"id": connectionID}, Category: "user",
	}); err != nil {
		return err
	}
	target := userID
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "user.media_identity.linked", &target, map[string]any{
		"connectionId": connectionID, "username": username,
	}, s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleUnlinkMediaIdentity(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	userID := r.PathValue("id")
	identityID := r.PathValue("identityId")
	var connectionID, providerUserID, username string
	err = s.db.QueryRow(r.Context(),
		`SELECT connection_id, provider_user_id, username FROM user_media_identities WHERE id = ? AND user_id = ?`, identityID, userID).
		Scan(&connectionID, &providerUserID, &username)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("Media account")
	}
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(), `DELETE FROM user_media_identities WHERE id = ?`, identityID); err != nil {
		return err
	}
	var userMapRaw sql.NullString
	err = s.db.QueryRow(r.Context(), `SELECT user_map_json FROM media_server_connections WHERE id = ?`, connectionID).Scan(&userMapRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if userMapRaw.Valid && userMapRaw.String != "" {
		var mapping map[string]string
		if json.Unmarshal([]byte(userMapRaw.String), &mapping) == nil && mapping != nil {
			for _, key := range []string{username, providerUserID} {
				if mapping[key] == userID {
					delete(mapping, key)
				}
			}
			encoded, err := json.Marshal(mapping)
			if err == nil {
				if _, err := s.db.Exec(r.Context(), `UPDATE media_server_connections SET user_map_json = ? WHERE id = ?`, string(encoded), connectionID); err != nil {
					return err
				}
			}
		}
	}
	target := userID
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "user.media_identity.unlinked", &target, map[string]any{
		"connectionId": connectionID, "username": username,
	}, s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

// --- import lists ---

func (s *Server) handleListImportLists(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	lists, err := s.importListSvc.List(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, lists)
	return nil
}

func (s *Server) handleSaveImportList(w http.ResponseWriter, r *http.Request) error {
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
	kind, err := requiredBodyEnum(body, "kind", []string{"tmdb-trending-movie", "tmdb-trending-series", "tmdb-popular-movie", "tmdb-popular-series"})
	if err != nil {
		return err
	}
	enabled, err := optionalBoolDefault(body, "enabled", true)
	if err != nil {
		return err
	}
	autoMonitor, err := optionalBoolDefault(body, "autoMonitor", false)
	if err != nil {
		return err
	}
	interval := 1440
	if _, present := body["syncIntervalMin"]; present {
		parsed, err := optionalNumberBound(body, "syncIntervalMin", 15, 0, true)
		if err != nil {
			return err
		}
		interval = int(*parsed)
	}
	rootFolderID, err := optionalString(body, "rootFolderId")
	if err != nil {
		return err
	}
	qualityProfileID, err := optionalString(body, "qualityProfileId")
	if err != nil {
		return err
	}
	settings := map[string]any{}
	if rootFolderID != nil {
		settings["rootFolderId"] = *rootFolderID
	}
	if qualityProfileID != nil {
		settings["qualityProfileId"] = *qualityProfileID
	}
	saved, err := s.importListSvc.Save(r.Context(), importlists.SaveInput{
		ID: idValue, Kind: kind, Name: name, Settings: settings,
		AutoMonitor: autoMonitor, SyncIntervalMin: interval, Enabled: &enabled,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, saved)
	return nil
}

func (s *Server) handleDeleteImportList(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.importListSvc.Remove(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleSyncImportList(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "import_list.sync", Payload: map[string]any{"id": r.PathValue("id")}, Category: "user",
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobID})
	return nil
}
