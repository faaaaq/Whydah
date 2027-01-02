package server

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/jobs"
)

type mediaServerAccount struct {
	ProviderUserID string `json:"providerUserId"`
	Username       string `json:"username"`
}

type mediaServerAccountRow struct {
	ProviderUserID string  `json:"providerUserId"`
	Username       string  `json:"username"`
	IdentityID     *string `json:"identityId"`
	LinkedUserID   *string `json:"linkedUserId"`
	LinkedUsername *string `json:"linkedUsername"`
}

type mediaAccountsCacheEntry struct {
	accounts  []mediaServerAccount
	expiresAt time.Time
}

const mediaAccountsCacheTTL = 5 * time.Minute

func (s *Server) cachedMediaServerAccounts(key string) ([]mediaServerAccount, bool) {
	s.mediaAccountsMu.Lock()
	defer s.mediaAccountsMu.Unlock()
	entry, ok := s.mediaAccounts[key]
	if !ok {
		return nil, false
	}
	if !time.Now().Before(entry.expiresAt) {
		delete(s.mediaAccounts, key)
		return nil, false
	}
	return append([]mediaServerAccount(nil), entry.accounts...), true
}

func (s *Server) cacheMediaServerAccounts(key string, accounts []mediaServerAccount) {
	s.mediaAccountsMu.Lock()
	defer s.mediaAccountsMu.Unlock()
	if s.mediaAccounts == nil {
		s.mediaAccounts = map[string]mediaAccountsCacheEntry{}
	}
	s.mediaAccounts[key] = mediaAccountsCacheEntry{
		accounts:  append([]mediaServerAccount(nil), accounts...),
		expiresAt: time.Now().Add(mediaAccountsCacheTTL),
	}
}

func sortMediaAccounts(accounts []mediaServerAccount) {
	sort.SliceStable(accounts, func(i, j int) bool {
		left := strings.ToLower(accounts[i].Username)
		right := strings.ToLower(accounts[j].Username)
		if left == right {
			return accounts[i].Username < accounts[j].Username
		}
		return left < right
	})
}

func plexAccountID(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		if typed == float64(int64(typed)) {
			return fmt.Sprintf("%d", int64(typed))
		}
		return fmt.Sprintf("%v", typed)
	default:
		return fmt.Sprint(typed)
	}
}

func parseMediaUserMap(raw sql.NullString) map[string]string {
	mapping := map[string]string{}
	if !raw.Valid || raw.String == "" {
		return mapping
	}
	var parsed map[string]string
	if json.Unmarshal([]byte(raw.String), &parsed) == nil && parsed != nil {
		return parsed
	}
	return mapping
}

func (s *Server) handleMediaServerAccounts(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	connectionID := r.PathValue("id")
	var scannedID, provider, name, urlValue string
	var resolveRaw, tokenRaw sql.NullString
	err := s.db.QueryRow(r.Context(),
		`SELECT id, provider, name, url, resolve_ip, token_enc FROM media_server_connections WHERE id = ?`, connectionID).
		Scan(&scannedID, &provider, &name, &urlValue, &resolveRaw, &tokenRaw)
	_ = scannedID
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("Media server")
	}
	if err != nil {
		return err
	}
	token := ""
	if tokenRaw.Valid && tokenRaw.String != "" && s.secrets != nil {
		if plain, decryptErr := s.secrets.Decrypt(tokenRaw.String); decryptErr == nil {
			token = string(plain)
		}
	}
	var resolveIP *string
	if resolveRaw.Valid && resolveRaw.String != "" {
		value := resolveRaw.String
		resolveIP = &value
	}
	fail := func(err error) error {
		if s.logger != nil {
			s.logger.Warn("media server user listing failed", "err", err, "connection", connectionID)
		}
		return err
	}
	base := strings.TrimSuffix(urlValue, "/")
	tokenHash := sha256.Sum256([]byte(token))
	cacheKey := connectionID + "|" + provider + "|" + base + "|" + hex.EncodeToString(tokenHash[:])
	accounts := []mediaServerAccount{}
	if cached, ok := s.cachedMediaServerAccounts(cacheKey); ok {
		accounts = cached
	} else {
		switch provider {
		case "jellyfin", "emby":
			response, err := mediaGet(r.Context(), base+"/Users?api_key="+url.QueryEscape(token), resolveIP, map[string]string{"x-emby-token": token})
			if err != nil {
				return fail(err)
			}
			if !response.OK {
				return fail(apierr.BadRequest(fmt.Sprintf("The media server rejected the request (%d)", response.StatusCode), nil))
			}
			var users []struct {
				ID   string `json:"Id"`
				Name string `json:"Name"`
			}
			if err := json.Unmarshal(response.Body, &users); err != nil {
				return fail(err)
			}
			for _, user := range users {
				if user.ID != "" && user.Name != "" {
					accounts = append(accounts, mediaServerAccount{ProviderUserID: user.ID, Username: user.Name})
				}
			}
		case "plex":
			response, err := mediaGet(r.Context(), base+"/accounts?X-Plex-Token="+url.QueryEscape(token), resolveIP, map[string]string{"accept": "application/json"})
			if err != nil {
				return fail(err)
			}
			if !response.OK {
				return fail(apierr.BadRequest(fmt.Sprintf("The media server rejected the request (%d)", response.StatusCode), nil))
			}
			type plexAccount struct {
				ID    any     `json:"id"`
				Name  *string `json:"name"`
				Title *string `json:"title"`
			}
			var body struct {
				MediaContainer struct {
					Account []plexAccount `json:"Account"`
					User    []plexAccount `json:"User"`
				} `json:"MediaContainer"`
			}
			if err := json.Unmarshal(response.Body, &body); err != nil {
				return fail(err)
			}
			raw := append([]plexAccount{}, body.MediaContainer.Account...)
			raw = append(raw, body.MediaContainer.User...)
			for _, account := range raw {
				providerUserID := plexAccountID(account.ID)
				username := ""
				if account.Name != nil {
					username = *account.Name
				} else if account.Title != nil {
					username = *account.Title
				}
				if providerUserID != "" && username != "" {
					accounts = append(accounts, mediaServerAccount{ProviderUserID: providerUserID, Username: username})
				}
			}
		default:
			return fail(apierr.BadRequest("Unsupported media server type", nil))
		}
		sortMediaAccounts(accounts)
		s.cacheMediaServerAccounts(cacheKey, accounts)
	}
	type identityRow struct {
		id             string
		userID         string
		providerUserID string
	}
	byAccount := map[string]identityRow{}
	identityRows, err := s.db.Query(r.Context(),
		`SELECT id, user_id, provider_user_id FROM user_media_identities WHERE connection_id = ?`, connectionID)
	if err != nil {
		return err
	}
	for identityRows.Next() {
		var row identityRow
		if err := identityRows.Scan(&row.id, &row.userID, &row.providerUserID); err != nil {
			identityRows.Close()
			return err
		}
		byAccount[row.providerUserID] = row
	}
	if err := identityRows.Err(); err != nil {
		identityRows.Close()
		return err
	}
	identityRows.Close()
	users, err := s.auth.ListUsers(r.Context())
	if err != nil {
		return err
	}
	usersByID := map[string]string{}
	for _, user := range users {
		usersByID[user.ID] = user.Username
	}
	var mapRaw sql.NullString
	err = s.db.QueryRow(r.Context(), `SELECT user_map_json FROM media_server_connections WHERE id = ?`, connectionID).Scan(&mapRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	mapping := parseMediaUserMap(mapRaw)
	out := make([]mediaServerAccountRow, 0, len(accounts))
	for _, account := range accounts {
		row := mediaServerAccountRow{ProviderUserID: account.ProviderUserID, Username: account.Username}
		identity, hasIdentity := byAccount[account.ProviderUserID]
		var mapped *string
		if hasIdentity {
			identityID := identity.id
			row.IdentityID = &identityID
			value := identity.userID
			mapped = &value
		} else if value, ok := mapping[account.Username]; ok {
			mapped = &value
		} else if value, ok := mapping[account.ProviderUserID]; ok {
			mapped = &value
		}
		row.LinkedUserID = mapped
		if mapped != nil && *mapped != "" {
			username, ok := usersByID[*mapped]
			if !ok {
				username = "unknown"
			}
			row.LinkedUsername = &username
		}
		out = append(out, row)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"connection": map[string]any{"id": connectionID, "name": name, "provider": provider},
		"accounts":   out,
	})
	return nil
}

type mediaAccountImportInput struct {
	ProviderUserID string
	Username       string
	LinkUserID     *string
}

type mediaImportResult struct {
	ProviderUserID string  `json:"providerUserId"`
	Username       string  `json:"username"`
	LinkUserID     *string `json:"linkUserId,omitempty"`
	UserID         string  `json:"userId"`
	Status         string  `json:"status"`
	InvitePath     string  `json:"invitePath,omitempty"`
}

func parseMediaImportAccounts(body map[string]any) ([]mediaAccountImportInput, error) {
	raw, ok := body["accounts"]
	if !ok {
		return nil, validationError("accounts", "Invalid input: expected array, received undefined")
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, validationError("accounts", "Invalid input: expected array, received "+jsonTypeName(raw))
	}
	if len(list) < 1 {
		return nil, validationError("accounts", "Too small: expected array to have >=1 items")
	}
	if len(list) > 500 {
		return nil, validationError("accounts", "Too big: expected array to have <=500 items")
	}
	out := make([]mediaAccountImportInput, 0, len(list))
	for i, entry := range list {
		object, ok := entry.(map[string]any)
		if !ok {
			return nil, validationError(fmt.Sprintf("accounts.%d", i), "Invalid input: expected object, received "+jsonTypeName(entry))
		}
		providerUserID, err := requireString(object, "providerUserId", 1, 0)
		if err != nil {
			return nil, validationError(fmt.Sprintf("accounts.%d.providerUserId", i), validationMessage(err))
		}
		username, err := requireString(object, "username", 1, 0)
		if err != nil {
			return nil, validationError(fmt.Sprintf("accounts.%d.username", i), validationMessage(err))
		}
		linkUserID, err := optionalString(object, "linkUserId")
		if err != nil {
			return nil, validationError(fmt.Sprintf("accounts.%d.linkUserId", i), validationMessage(err))
		}
		out = append(out, mediaAccountImportInput{ProviderUserID: providerUserID, Username: username, LinkUserID: linkUserID})
	}
	return out, nil
}

func validationMessage(err error) string {
	var apiErr *apierr.Error
	if errors.As(err, &apiErr) && apiErr.Details != nil {
		if details, ok := apiErr.Details.([]map[string]string); ok && len(details) > 0 {
			if message, ok := details[0]["message"]; ok {
				return message
			}
		}
	}
	return err.Error()
}

func (s *Server) handleImportMediaServerUsers(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	connectionID := r.PathValue("id")
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	accounts, err := parseMediaImportAccounts(body)
	if err != nil {
		return err
	}
	role, err := optionalEnumDefault(body, "role", []string{"admin", "user", "readonly"}, "user")
	if err != nil {
		return err
	}
	scopeValue, err := optionalEnum(body, "accessScope", []string{"full", "limited", "requests"})
	if err != nil {
		return err
	}
	requestAutoApprove, err := optionalBool(body, "requestAutoApprove")
	if err != nil {
		return err
	}
	requestAutoMonitor, err := optionalBool(body, "requestAutoMonitor")
	if err != nil {
		return err
	}
	requestAutoSearch, err := optionalBool(body, "requestAutoSearch")
	if err != nil {
		return err
	}
	createInvites, err := optionalBoolDefault(body, "createInvites", true)
	if err != nil {
		return err
	}
	var provider string
	err = s.db.QueryRow(r.Context(), `SELECT provider FROM media_server_connections WHERE id = ?`, connectionID).Scan(&provider)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("Media server")
	}
	if err != nil {
		return err
	}
	var mapRaw sql.NullString
	err = s.db.QueryRow(r.Context(), `SELECT user_map_json FROM media_server_connections WHERE id = ?`, connectionID).Scan(&mapRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	existingMap := parseMediaUserMap(mapRaw)
	results := []mediaImportResult{}
	mapEntries := map[string]string{}
	changed := false
	for _, account := range accounts {
		var existingUserID string
		err := s.db.QueryRow(r.Context(),
			`SELECT user_id FROM user_media_identities WHERE connection_id = ? AND provider_user_id = ?`,
			connectionID, account.ProviderUserID).Scan(&existingUserID)
		if err == nil {
			results = append(results, mediaImportResult{
				ProviderUserID: account.ProviderUserID, Username: account.Username,
				LinkUserID: account.LinkUserID, UserID: existingUserID, Status: "exists",
			})
			continue
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		userID := ""
		if account.LinkUserID != nil {
			userID = *account.LinkUserID
		} else if value, ok := existingMap[account.Username]; ok {
			userID = value
		} else if value, ok := existingMap[account.ProviderUserID]; ok {
			userID = value
		}
		if userID != "" {
			var targetID string
			err := s.db.QueryRow(r.Context(), `SELECT id FROM users WHERE id = ?`, userID).Scan(&targetID)
			if errors.Is(err, sql.ErrNoRows) {
				return apierr.NotFound("User to link")
			}
			if err != nil {
				return err
			}
			results = append(results, mediaImportResult{
				ProviderUserID: account.ProviderUserID, Username: account.Username,
				LinkUserID: account.LinkUserID, UserID: userID, Status: "linked",
			})
		} else {
			var scope auth.AccessScope
			if scopeValue != nil {
				scope = auth.AccessScope(*scopeValue)
			}
			user, err := s.auth.CreateInactiveUser(r.Context(), auth.CreateInactiveUserInput{
				SuggestedUsername: account.Username, Role: auth.Role(role), AccessScope: scope,
				RequestAutoApprove: requestAutoApprove, RequestAutoMonitor: requestAutoMonitor, RequestAutoSearch: requestAutoSearch,
			})
			if err != nil {
				return err
			}
			userID = user.ID
			result := mediaImportResult{
				ProviderUserID: account.ProviderUserID, Username: account.Username,
				LinkUserID: account.LinkUserID, UserID: userID, Status: "created",
			}
			if createInvites {
				invite, err := s.auth.CreateInvite(r.Context(), userID, ctxAuth.UserID, 0)
				if err != nil {
					return err
				}
				result.InvitePath = "/invite/" + invite.Token
			}
			results = append(results, result)
		}
		if _, err := s.db.Exec(r.Context(),
			`INSERT INTO user_media_identities (id, user_id, connection_id, provider, provider_user_id, username, created_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?)`,
			ids.NewULID(), userID, connectionID, provider, account.ProviderUserID, account.Username, time.Now().UnixMilli()); err != nil {
			return err
		}
		if _, err := s.db.Exec(r.Context(),
			`UPDATE watch_history SET user_id = ? WHERE connection_id = ? AND provider_user = ?`,
			userID, connectionID, account.Username); err != nil {
			return err
		}
		mapEntries[account.Username] = userID
		mapEntries[account.ProviderUserID] = userID
		changed = true
	}
	if changed {
		if err := s.mergeMediaServerUserMap(r, connectionID, mapEntries); err != nil {
			return err
		}
		if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
			Type: "watch.sync", Payload: map[string]any{"id": connectionID}, Category: "user",
		}); err != nil {
			return err
		}
	}
	created, linked := 0, 0
	for _, result := range results {
		switch result.Status {
		case "created":
			created++
		case "linked":
			linked++
		}
	}
	target := connectionID
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "user.media_import", &target, map[string]any{
		"created": created, "linked": linked,
	}, s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"results": results})
	return nil
}
