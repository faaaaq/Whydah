package server

import (
	"encoding/json"
	"fmt"
	"math"
	"net/http"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/requests"
)

var (
	requestKinds     = []string{"movie", "series", "anime"}
	requestListKinds = []string{"movie", "series", "mixed"}
	requestProviders = []string{"tmdb", "imdb", "trakt"}
)

func (s *Server) requireRequestsModule() error {
	if s.modules == nil || !s.modules.IsEnabled("requests") {
		return apierr.NotFound("Requests module is disabled")
	}
	return nil
}

func (s *Server) requireRequestsService() error {
	if s.requestsSvc == nil {
		return apierr.New("internal_error", "Requests service is not available", http.StatusInternalServerError, nil)
	}
	return nil
}

func (s *Server) requireRequestListsService() error {
	if s.requestListsSvc == nil {
		return apierr.New("internal_error", "Request list service is not available", http.StatusInternalServerError, nil)
	}
	return nil
}

func optionalStringBounds(body map[string]any, field string, minLen, maxLen int) (*string, error) {
	value, err := optionalString(body, field)
	if err != nil || value == nil {
		return value, err
	}
	length := jsLen(*value)
	if minLen > 0 && length < minLen {
		return nil, validationError(field, fmt.Sprintf("Too small: expected string to have >=%d characters", minLen))
	}
	if maxLen > 0 && length > maxLen {
		return nil, validationError(field, fmt.Sprintf("Too big: expected string to have <=%d characters", maxLen))
	}
	return value, nil
}

func optionalIntArray(body map[string]any, field string, maxItems int) ([]int, error) {
	raw, ok := body[field]
	if !ok {
		return nil, nil
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, validationError(field, fmt.Sprintf("Invalid input: expected array, received %s", jsonTypeName(raw)))
	}
	if maxItems > 0 && len(list) > maxItems {
		return nil, validationError(field, fmt.Sprintf("Too big: expected array to have <=%d items", maxItems))
	}
	out := make([]int, 0, len(list))
	for i, item := range list {
		var number float64
		switch v := item.(type) {
		case json.Number:
			parsed, err := v.Float64()
			if err != nil {
				return nil, validationError(fmt.Sprintf("%s.%d", field, i), "Invalid input: expected number")
			}
			number = parsed
		case int:
			number = float64(v)
		case float64:
			number = v
		default:
			return nil, validationError(fmt.Sprintf("%s.%d", field, i), fmt.Sprintf("Invalid input: expected number, received %s", jsonTypeName(item)))
		}
		if number != math.Trunc(number) {
			return nil, validationError(fmt.Sprintf("%s.%d", field, i), "Invalid input: expected integer")
		}
		out = append(out, int(number))
	}
	return out, nil
}

func (s *Server) handleListRequests(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly)
	if err != nil {
		return err
	}
	if err := s.requireRequestsService(); err != nil {
		return err
	}
	userID := ctxAuth.UserID
	if ctxAuth.Role == auth.RoleAdmin {
		userID = ""
	}
	all, err := s.requestsSvc.List(r.Context(), userID)
	if err != nil {
		return err
	}
	pending := 0
	for _, request := range all {
		if request.Status == "pending" {
			pending++
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"requests": all, "pending": pending})
	return nil
}

func (s *Server) handleCreateRequest(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	kind, err := requiredBodyEnum(body, "kind", requestKinds)
	if err != nil {
		return err
	}
	tmdbID, err := optionalInt(body, "tmdbId", 1, math.MaxInt32)
	if err != nil {
		return err
	}
	tvdbID, err := optionalInt(body, "tvdbId", 1, math.MaxInt32)
	if err != nil {
		return err
	}
	imdbID, err := optionalString(body, "imdbId")
	if err != nil {
		return err
	}
	title, err := requireString(body, "title", 1, 0)
	if err != nil {
		return err
	}
	year, err := optionalInt(body, "year", math.MinInt32, math.MaxInt32)
	if err != nil {
		return err
	}
	seasons, err := optionalIntArray(body, "seasons", 100)
	if err != nil {
		return err
	}
	note, err := optionalStringBounds(body, "note", 0, 1000)
	if err != nil {
		return err
	}
	if err := s.requireRequestsService(); err != nil {
		return err
	}
	request, err := s.requestsSvc.Create(r.Context(), requests.CreateRequestInput{
		UserID:  ctxAuth.UserID,
		Kind:    kind,
		TmdbID:  tmdbID,
		TvdbID:  tvdbID,
		ImdbID:  imdbID,
		Title:   title,
		Year:    year,
		Seasons: seasons,
		Note:    note,
	}, requests.CreateOptions{})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, request)
	return nil
}

type requestApprovedAudit struct {
	Title       string  `json:"title"`
	ItemID      *string `json:"itemId"`
	CleanupDays *int    `json:"cleanupDays,omitempty"`
}

func (s *Server) handleApproveRequest(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	cleanupDays, err := optionalInt(body, "cleanupDays", 1, 3650)
	if err != nil {
		return err
	}
	if err := s.requireRequestsService(); err != nil {
		return err
	}
	request, err := s.requestsSvc.Approve(r.Context(), r.PathValue("id"), ctxAuth.UserID, requests.ApproveOptions{CleanupDays: cleanupDays})
	if err != nil {
		return err
	}
	target := request.ID
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "request.approved", &target, requestApprovedAudit{
		Title: request.Title, ItemID: request.ItemID, CleanupDays: cleanupDays,
	}, s.clientIP(r))
	writeJSON(w, http.StatusOK, request)
	return nil
}

func (s *Server) handleDeleteRequest(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	if err := s.requireRequestsService(); err != nil {
		return err
	}
	id := r.PathValue("id")
	if ctxAuth.Role != auth.RoleAdmin {
		own, err := s.requestsSvc.List(r.Context(), ctxAuth.UserID)
		if err != nil {
			return err
		}
		var found *requests.MediaRequest
		for i := range own {
			if own[i].ID == id {
				found = &own[i]
				break
			}
		}
		if found == nil {
			return apierr.NotFound("Request")
		}
		if found.Status != "pending" {
			return apierr.BadRequest("Only pending requests can be cancelled", nil)
		}
	}
	if err := s.requestsSvc.Remove(r.Context(), id); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

type requestRejectedAudit struct {
	Title string `json:"title"`
}

func (s *Server) handleRejectRequest(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	note, err := optionalStringBounds(body, "note", 0, 1000)
	if err != nil {
		return err
	}
	if err := s.requireRequestsService(); err != nil {
		return err
	}
	request, err := s.requestsSvc.Reject(r.Context(), r.PathValue("id"), ctxAuth.UserID, note)
	if err != nil {
		return err
	}
	target := request.ID
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "request.rejected", &target, requestRejectedAudit{Title: request.Title}, s.clientIP(r))
	writeJSON(w, http.StatusOK, request)
	return nil
}

func (s *Server) handleListRequestLists(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly)
	if err != nil {
		return err
	}
	if err := s.requireRequestListsService(); err != nil {
		return err
	}
	userID := ctxAuth.UserID
	if ctxAuth.Role == auth.RoleAdmin {
		userID = ""
	}
	lists, err := s.requestListsSvc.List(r.Context(), userID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"lists": lists})
	return nil
}

func (s *Server) handleRequestListProviders(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if err := s.requireRequestListsService(); err != nil {
		return err
	}
	providers, err := s.requestListsSvc.Providers(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, providers)
	return nil
}

type requestListCreateAudit struct {
	Provider  string `json:"provider"`
	Reference string `json:"reference"`
}

func (s *Server) handleCreateRequestList(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	rawURL, err := requireString(body, "url", 1, 500)
	if err != nil {
		return err
	}
	provider, err := optionalEnum(body, "provider", requestProviders)
	if err != nil {
		return err
	}
	name, err := optionalStringBounds(body, "name", 0, 200)
	if err != nil {
		return err
	}
	kind, err := optionalEnum(body, "kind", requestListKinds)
	if err != nil {
		return err
	}
	autoRequest, err := optionalBool(body, "autoRequest")
	if err != nil {
		return err
	}
	if err := s.requireRequestListsService(); err != nil {
		return err
	}
	list, err := s.requestListsSvc.Create(r.Context(), requests.CreateListInput{
		UserID:      ctxAuth.UserID,
		URL:         rawURL,
		Provider:    provider,
		Name:        name,
		Kind:        kind,
		AutoRequest: autoRequest,
	})
	if err != nil {
		return err
	}
	target := list.ID
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "request_list.create", &target,
		requestListCreateAudit{Provider: list.Provider, Reference: list.Reference}, s.clientIP(r))
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (s *Server) handlePatchRequestList(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	name, err := optionalStringBounds(body, "name", 1, 200)
	if err != nil {
		return err
	}
	kind, err := optionalEnum(body, "kind", requestListKinds)
	if err != nil {
		return err
	}
	enabled, err := optionalBool(body, "enabled")
	if err != nil {
		return err
	}
	autoRequest, err := optionalBool(body, "autoRequest")
	if err != nil {
		return err
	}
	if err := s.requireRequestListsService(); err != nil {
		return err
	}
	list, err := s.requestListsSvc.Update(r.Context(), r.PathValue("id"), requests.ListActor{
		UserID: ctxAuth.UserID, Admin: ctxAuth.Role == auth.RoleAdmin,
	}, requests.UpdateListInput{Name: name, Kind: kind, Enabled: enabled, AutoRequest: autoRequest})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, list)
	return nil
}

func (s *Server) handleDeleteRequestList(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	if err := s.requireRequestListsService(); err != nil {
		return err
	}
	if err := s.requestListsSvc.Remove(r.Context(), r.PathValue("id"), requests.ListActor{
		UserID: ctxAuth.UserID, Admin: ctxAuth.Role == auth.RoleAdmin,
	}); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleSyncRequestList(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	if err := s.requireRequestListsService(); err != nil {
		return err
	}
	id := r.PathValue("id")
	if _, err := s.requestListsSvc.RequireOwned(r.Context(), id, requests.ListActor{
		UserID: ctxAuth.UserID, Admin: ctxAuth.Role == auth.RoleAdmin,
	}); err != nil {
		return err
	}
	dedupeKey := id
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type:      "request_list.sync",
		Category:  "user",
		Payload:   map[string]any{"listId": id},
		DedupeKey: &dedupeKey,
		TimeoutMs: 30 * 60_000,
	})
	if err != nil {
		return err
	}
	var jobValue any
	if jobID != "" {
		jobValue = jobID
	}
	writeJSON(w, http.StatusOK, map[string]any{"queued": true, "jobId": jobValue})
	return nil
}

func (s *Server) handleImportRequestList(w http.ResponseWriter, r *http.Request) error {
	if err := s.requireRequestsModule(); err != nil {
		return err
	}
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	csv, err := requireString(body, "csv", 1, 0)
	if err != nil {
		return err
	}
	if err := s.requireRequestListsService(); err != nil {
		return err
	}
	items, err := s.requestListsSvc.ImportCsv(r.Context(), r.PathValue("id"), requests.ListActor{
		UserID: ctxAuth.UserID, Admin: ctxAuth.Role == auth.RoleAdmin,
	}, csv)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items})
	return nil
}
