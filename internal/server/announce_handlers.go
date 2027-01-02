package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"github.com/faaaaq/whydah/internal/announce"
	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/notifications"
)

var announceFilterFields = []string{
	"title", "releaseName", "releaseGroup", "resolution", "source", "videoCodec", "audioCodec",
	"hdr", "audioLanguage", "dualAudio", "subtitleLanguage", "season", "episode", "category",
	"tracker", "size", "freeleech", "age", "uncensored", "batch", "seeders",
}

func parseAnnouncementAction(value any, path string) (announce.AnnouncementAction, error) {
	object, ok := value.(map[string]any)
	if !ok {
		return announce.AnnouncementAction{}, validationError(path, "Invalid input")
	}
	actionType, ok := object["type"].(string)
	if !ok {
		return announce.AnnouncementAction{}, validationError(path+".type", "Invalid input: expected string")
	}
	switch actionType {
	case "grab", "notify", "assign", "acquire":
	default:
		return announce.AnnouncementAction{}, validationError(path+".type", "Invalid option")
	}
	action := announce.AnnouncementAction{Type: actionType}
	if rawClient, ok := object["clientId"]; ok {
		clientID, ok := rawClient.(string)
		if !ok {
			return announce.AnnouncementAction{}, validationError(path+".clientId", "Invalid input: expected string")
		}
		action.ClientID = &clientID
	}
	if rawItem, ok := object["itemId"]; ok {
		itemID, ok := rawItem.(string)
		if !ok {
			return announce.AnnouncementAction{}, validationError(path+".itemId", "Invalid input: expected string")
		}
		action.ItemID = &itemID
	}
	return action, nil
}

func parseOptionalStringArray(body map[string]any, field string) ([]string, error) {
	raw, exists := body[field]
	if !exists {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, validationError(field, "Invalid input: expected array")
	}
	out := make([]string, 0, len(list))
	for _, entry := range list {
		text, ok := entry.(string)
		if !ok {
			return nil, validationError(field, "Invalid input: expected string")
		}
		out = append(out, text)
	}
	return out, nil
}

func (s *Server) handleAnnouncementTrackerPresets(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	writeJSON(w, http.StatusOK, s.announceSvc.TrackerPresets())
	return nil
}

func (s *Server) handleAnnouncementDetectIrc(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	tracker, err := requireString(body, "tracker", 1, 0)
	if err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	result, err := s.announceSvc.DetectIrc(r.Context(), tracker, nil)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleAnnouncementSourcesList(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	sources, err := s.announceSvc.ListSources(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, sources)
	return nil
}

func (s *Server) handleAnnouncementSourceSave(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	var input announce.SaveSourceInput
	if rawID, ok := body["id"]; ok && rawID != nil {
		id, ok := rawID.(string)
		if !ok {
			return validationError("id", "Invalid input: expected string")
		}
		input.ID = &id
	}
	input.Name, err = requireString(body, "name", 1, 0)
	if err != nil {
		return err
	}
	kind, err := requireString(body, "kind", 1, 0)
	if err != nil {
		return err
	}
	if kind != "irc" && kind != "rss" {
		return validationError("kind", "Invalid option")
	}
	input.Kind = kind
	if rawTracker, ok := body["tracker"]; ok && rawTracker != nil {
		tracker, ok := rawTracker.(string)
		if !ok {
			return validationError("tracker", "Invalid input: expected string")
		}
		input.Tracker = &tracker
	}
	if rawIndexer, ok := body["indexerId"]; ok && rawIndexer != nil {
		indexerID, ok := rawIndexer.(string)
		if !ok {
			return validationError("indexerId", "Invalid input: expected string")
		}
		input.IndexerID = &indexerID
	}
	rawSettings, exists := body["settings"]
	if !exists {
		return validationError("settings", "Invalid input: expected record")
	}
	settings, ok := rawSettings.(map[string]any)
	if !ok {
		return validationError("settings", "Invalid input: expected record")
	}
	input.Settings = settings
	if rawSecrets, ok := body["secrets"]; ok && rawSecrets != nil {
		secretsObj, ok := rawSecrets.(map[string]any)
		if !ok {
			return validationError("secrets", "Invalid input: expected object")
		}
		secrets := map[string]any{}
		for _, key := range []string{"serverPassword", "nickservPassword"} {
			if value, exists := secretsObj[key]; exists && value != nil {
				text, ok := value.(string)
				if !ok {
					return validationError("secrets."+key, "Invalid input: expected string")
				}
				secrets[key] = text
			}
		}
		input.Secrets = secrets
	}
	input.Enabled, err = optionalBool(body, "enabled")
	if err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	saved, err := s.announceSvc.SaveSource(r.Context(), input)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, saved)
	return nil
}

func (s *Server) handleAnnouncementSourceDelete(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	if err := s.announceSvc.DeleteSource(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleAnnouncementSourceTest(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	result, err := s.announceSvc.TestSource(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleAnnouncementPresets(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	presets := s.announceSvc.Presets()
	if s.modules != nil && !s.modules.KindEnabled("anime") {
		filtered := make([]announce.FilterPreset, 0, len(presets))
		for _, preset := range presets {
			if !strings.Contains(preset.Key, "anime") {
				filtered = append(filtered, preset)
			}
		}
		presets = filtered
	}
	writeJSON(w, http.StatusOK, presets)
	return nil
}

func (s *Server) handleAnnouncementFiltersList(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	filterList, err := s.announceSvc.ListFilters(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, filterList)
	return nil
}

func (s *Server) handleAnnouncementFilterSave(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	var input announce.SaveFilterInput
	if rawID, ok := body["id"]; ok && rawID != nil {
		id, ok := rawID.(string)
		if !ok {
			return validationError("id", "Invalid input: expected string")
		}
		input.ID = &id
	}
	input.Name, err = requireString(body, "name", 1, 0)
	if err != nil {
		return err
	}
	input.Enabled, err = optionalBool(body, "enabled")
	if err != nil {
		return err
	}
	input.SourceIDs, err = parseOptionalStringArray(body, "sourceIds")
	if err != nil {
		return err
	}
	if input.SourceIDs == nil {
		input.SourceIDs = []string{}
	}
	rawFilter, exists := body["filter"]
	if !exists {
		return validationError("filter", "Invalid input")
	}
	input.Filter, err = parseFilterNode(rawFilter, "filter", announceFilterFields)
	if err != nil {
		return err
	}
	rawAction, exists := body["action"]
	if !exists {
		return validationError("action", "Invalid input")
	}
	input.Action, err = parseAnnouncementAction(rawAction, "action")
	if err != nil {
		return err
	}
	if rawClient, ok := body["clientId"]; ok && rawClient != nil {
		clientID, ok := rawClient.(string)
		if !ok {
			return validationError("clientId", "Invalid input: expected string")
		}
		input.ClientID = &clientID
	}
	input.CooldownSec, err = optionalInt(body, "cooldownSec", -1_000_000_000, 1_000_000_000)
	if err != nil {
		return err
	}
	input.Priority, err = optionalInt(body, "priority", -1_000_000_000, 1_000_000_000)
	if err != nil {
		return err
	}
	dryRun, err := optionalBool(body, "dryRun")
	if err != nil {
		return err
	}
	if dryRun != nil {
		input.DryRun = *dryRun
	}
	if input.Action.Type == "grab" && input.Action.ItemID != nil && *input.Action.ItemID != "" {
		var existing string
		err := s.db.QueryRow(r.Context(), `SELECT id FROM library_items WHERE id = ?`, *input.Action.ItemID).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.BadRequest("The selected library item no longer exists", nil)
		}
		if err != nil {
			return err
		}
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	id, err := s.announceSvc.SaveFilter(r.Context(), input)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id})
	return nil
}

func (s *Server) handleAnnouncementFilterDelete(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	if err := s.announceSvc.DeleteFilter(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleAnnouncementFeed(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	limit := 100
	if raw := strings.TrimSpace(r.URL.Query().Get("limit")); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			return apierr.BadRequest("limit must be a number", nil)
		}
		limit = parsed
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	items, err := s.announceSvc.Feed(r.Context(), limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, items)
	return nil
}

func (s *Server) handleAnnouncementPoll(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	result, err := s.announceSvc.Poll(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleAnnouncementSimulate(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	rawFilter, exists := body["filter"]
	if !exists {
		return validationError("filter", "Invalid input")
	}
	filterNode, err := parseFilterNode(rawFilter, "filter", announceFilterFields)
	if err != nil {
		return err
	}
	sourceIDs, err := parseOptionalStringArray(body, "sourceIds")
	if err != nil {
		return err
	}
	if sourceIDs == nil {
		sourceIDs = []string{}
	}
	lines, err := parseOptionalStringArray(body, "lines")
	if err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	results := s.announceSvc.Simulate(r.Context(), filterNode, sourceIDs, lines)
	writeJSON(w, http.StatusOK, results)
	return nil
}

func (s *Server) handleAnnouncementParseLine(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	text, err := requireString(body, "text", 1, 0)
	if err != nil {
		return err
	}
	regex, err := optionalString(body, "regex")
	if err != nil {
		return err
	}
	result := announce.ParseAnnounceLine(text, regex)
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleAnnouncementStatus(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if s.announceSvc == nil {
		return apierr.New("internal_error", "Announcement service is not available", http.StatusInternalServerError, nil)
	}
	sources, err := s.announceSvc.ListSources(r.Context())
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(sources))
	for _, source := range sources {
		out = append(out, map[string]any{
			"id": source.ID, "name": source.Name, "kind": source.Kind, "status": source.Status,
			"lastError": source.LastError, "lastEventAt": source.LastEventAt,
		})
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) announcementRequestSearch(ctx context.Context, itemID string, season, episode *int, scope string) error {
	payload := map[string]any{"itemId": itemID}
	if season != nil {
		payload["season"] = *season
	}
	if episode != nil {
		payload["episode"] = *episode
	}
	if scope != "" {
		payload["scope"] = scope
	}
	_, err := jobs.Enqueue(ctx, s.db, jobs.EnqueueInput{Type: "search.item", Payload: payload, Category: "user"})
	return err
}

func (s *Server) announcementNotify(ctx context.Context, title, message string) {
	if s.notificationSvc == nil {
		return
	}
	s.notificationSvc.NotifyTrigger(ctx, "announcement", notifications.Message{Title: title, Message: message})
}
