package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/search"
)

func parseStringArray(body map[string]any, field string, minItems, maxItems int) (*[]string, error) {
	value, ok := body[field]
	if !ok {
		return nil, nil
	}
	if minItems == -1 && value == nil {
		return nil, nil
	}
	list, ok := value.([]any)
	if !ok {
		return nil, validationError(field, "Invalid input: expected array, received "+jsonTypeName(value))
	}
	if minItems > 0 && len(list) < minItems {
		return nil, validationError(field, fmt.Sprintf("Too small: expected array to have >=%d items", minItems))
	}
	if maxItems > 0 && len(list) > maxItems {
		return nil, validationError(field, fmt.Sprintf("Too big: expected array to have <=%d items", maxItems))
	}
	out := make([]string, 0, len(list))
	for i, item := range list {
		str, ok := item.(string)
		if !ok {
			return nil, validationError(fmt.Sprintf("%s.%d", field, i), "Invalid input: expected string, received "+jsonTypeName(item))
		}
		out = append(out, str)
	}
	return &out, nil
}

// parseNullableStringPatch distinguishes an omitted field from an explicit
// null value (needed for PATCH routes that can clear columns).
func parseNullableStringPatch(body map[string]any, field string) (catalog.Nullable[string], error) {
	var out catalog.Nullable[string]
	value, ok := body[field]
	if !ok {
		return out, nil
	}
	out.Set = true
	if value == nil {
		return out, nil
	}
	str, ok := value.(string)
	if !ok {
		return out, validationError(field, "Invalid input: expected string, received "+jsonTypeName(value))
	}
	out.Value = &str
	return out, nil
}

func parseNullableInt64(body map[string]any, field string, minValue, maxValue int64) (catalog.Nullable[int64], error) {
	var out catalog.Nullable[int64]
	value, ok := body[field]
	if !ok {
		return out, nil
	}
	out.Set = true
	if value == nil {
		return out, nil
	}
	var number float64
	switch v := value.(type) {
	case json.Number:
		parsed, err := v.Float64()
		if err != nil {
			return out, validationError(field, "Invalid input: expected number")
		}
		number = parsed
	case float64:
		number = v
	case int:
		number = float64(v)
	case int64:
		number = float64(v)
	default:
		return out, validationError(field, "Invalid input: expected number, received "+jsonTypeName(value))
	}
	if number != math.Trunc(number) {
		return out, validationError(field, "Invalid input: expected integer")
	}
	if number < float64(minValue) {
		return out, validationError(field, fmt.Sprintf("Too small: expected number to be >=%d", minValue))
	}
	if maxValue > 0 && number > float64(maxValue) {
		return out, validationError(field, fmt.Sprintf("Too big: expected number to be <=%d", maxValue))
	}
	parsed := int64(number)
	out.Value = &parsed
	return out, nil
}

func requiredNumberInt(body map[string]any, field string) (int, error) {
	value, ok := body[field]
	if !ok {
		return 0, validationError(field, "Invalid input: expected number, received undefined")
	}
	number, err := numberToFloat(value)
	if err != nil {
		return 0, validationError(field, "Invalid input: expected number, received "+jsonTypeName(value))
	}
	return int(number), nil
}

func numberToFloat(value any) (float64, error) {
	switch v := value.(type) {
	case json.Number:
		return v.Float64()
	case float64:
		return v, nil
	case int:
		return float64(v), nil
	case int64:
		return float64(v), nil
	default:
		return 0, errors.New("not a number")
	}
}

func optionalNumberInt(body map[string]any, field string, minValue, maxValue int) (*int, error) {
	value, ok := body[field]
	if !ok {
		return nil, nil
	}
	number, err := numberToFloat(value)
	if err != nil {
		return nil, validationError(field, "Invalid input: expected number, received "+jsonTypeName(value))
	}
	if number != math.Trunc(number) {
		return nil, validationError(field, "Invalid input: expected integer")
	}
	if number < float64(minValue) {
		return nil, validationError(field, fmt.Sprintf("Too small: expected number to be >=%d", minValue))
	}
	if maxValue > 0 && number > float64(maxValue) {
		return nil, validationError(field, fmt.Sprintf("Too big: expected number to be <=%d", maxValue))
	}
	parsed := int(number)
	return &parsed, nil
}

func optionalIDNumber(body map[string]any, field string) (*int, error) {
	value, ok := body[field]
	if !ok || value == nil {
		return nil, nil
	}
	number, err := numberToFloat(value)
	if err != nil {
		return nil, validationError(field, "Invalid input: expected number, received "+jsonTypeName(value))
	}
	parsed := int(number)
	return &parsed, nil
}

func (s *Server) insertActivity(ctx context.Context, level, category, title, message string, itemID *string) error {
	var itemValue any
	if itemID != nil {
		itemValue = *itemID
	}
	_, err := s.db.Exec(ctx,
		`INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, ?, ?, ?, ?, ?)`,
		ids.NewULID(), time.Now().UnixMilli(), level, category, title, message, itemValue)
	return err
}

func episodeAirDateMs(value string) (int64, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UnixMilli(), true
		}
	}
	return 0, false
}

func (s *Server) handleAddLibraryItem(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	kind, err := requiredBodyEnum(body, "kind", metadataKinds)
	if err != nil {
		return err
	}
	if err := s.assertKindEnabled(kind); err != nil {
		return err
	}
	tmdbID, err := optionalIDNumber(body, "tmdbId")
	if err != nil {
		return err
	}
	tvdbID, err := optionalIDNumber(body, "tvdbId")
	if err != nil {
		return err
	}
	imdbID, err := optionalString(body, "imdbId")
	if err != nil {
		return err
	}
	rootFolderID, err := requireString(body, "rootFolderId", 0, 0)
	if err != nil {
		return err
	}
	qualityProfileID, err := requireString(body, "qualityProfileId", 0, 0)
	if err != nil {
		return err
	}
	releaseProfileID, err := nullableStringField(body, "releaseProfileId")
	if err != nil {
		return err
	}
	monitored, err := optionalBool(body, "monitored")
	if err != nil {
		return err
	}
	searchOnAdd, err := optionalBool(body, "searchOnAdd")
	if err != nil {
		return err
	}
	var versions []catalog.AddItemVersion
	if raw, ok := body["versions"]; ok && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return validationError("versions", "Invalid input: expected array, received "+jsonTypeName(raw))
		}
		for i, entry := range list {
			obj, ok := entry.(map[string]any)
			if !ok {
				return validationError(fmt.Sprintf("versions.%d", i), "Invalid input: expected object, received "+jsonTypeName(entry))
			}
			name, err := requireString(obj, "name", 0, 0)
			if err != nil {
				return err
			}
			versionQuality, err := optionalString(obj, "qualityProfileId")
			if err != nil {
				return err
			}
			versions = append(versions, catalog.AddItemVersion{Name: name, QualityProfileID: versionQuality})
		}
	}
	seasonMonitoring := "all"
	if value, err := optionalEnum(body, "seasonMonitoring", []string{"all", "first", "none", "future"}); err != nil {
		return err
	} else if value != nil {
		seasonMonitoring = *value
	}
	metaSvc := s.metadataService()
	if metaSvc == nil {
		return apierr.New("internal_error", "Metadata service is not available", http.StatusInternalServerError, nil)
	}
	extIDs := metadata.ExternalIds{}
	if tmdbID != nil {
		extIDs.Tmdb = *tmdbID
	}
	if tvdbID != nil {
		extIDs.Tvdb = *tvdbID
	}
	if imdbID != nil {
		extIDs.Imdb = *imdbID
	}
	var meta *metadata.MetadataItem
	if kind == "movie" {
		meta, err = metaSvc.GetMovie(r.Context(), extIDs, metadata.PriorityUser)
	} else {
		meta, err = metaSvc.GetSeries(r.Context(), extIDs, metadata.PriorityUser)
	}
	if err != nil {
		return err
	}
	if meta == nil {
		return apierr.NotFound("Metadata for this item")
	}
	result, err := s.catalogService().AddItem(r.Context(), catalog.AddItemInput{
		Kind:             kind,
		Metadata:         *meta,
		RootFolderID:     rootFolderID,
		QualityProfileID: qualityProfileID,
		ReleaseProfileID: releaseProfileID,
		Monitored:        monitored,
		Versions:         versions,
	})
	if err != nil {
		return err
	}
	if kind != "movie" {
		seasonCount := 1
		if meta.Seasons != nil {
			seasonCount = *meta.Seasons
		}
		if seasonCount > 50 {
			seasonCount = 50
		}
		now := time.Now().UnixMilli()
		for season := 1; season <= seasonCount; season++ {
			episodes, err := metaSvc.GetEpisodes(r.Context(), meta.IDs, season, metadata.PriorityUser)
			if err != nil {
				return err
			}
			if len(episodes) == 0 {
				continue
			}
			inputs := make([]catalog.SyncEpisodeInput, 0, len(episodes))
			hasFuture := false
			for _, episode := range episodes {
				title := episode.Title
				var airDate *string
				if episode.AirDate != "" {
					value := episode.AirDate
					airDate = &value
					if ms, ok := episodeAirDateMs(episode.AirDate); ok && ms > now {
						hasFuture = true
					}
				}
				inputs = append(inputs, catalog.SyncEpisodeInput{
					Season: episode.Season, Episode: episode.Episode,
					Title: &title, AirDate: airDate,
				})
			}
			if _, _, err := s.catalogService().SyncEpisodes(r.Context(), result.ID, inputs); err != nil {
				return err
			}
			monitor := seasonMonitoring == "all" ||
				(seasonMonitoring == "first" && season == 1) ||
				(seasonMonitoring == "future" && hasFuture)
			if !monitor {
				if err := s.catalogService().SetSeasonMonitoring(r.Context(), result.ID, season, false); err != nil {
					return err
				}
			}
		}
		if kind == "anime" {
			if _, err := s.catalogService().RecomputeAnimeAbsolute(r.Context(), result.ID); err != nil {
				return err
			}
		}
	}
	if searchOnAdd != nil && *searchOnAdd {
		if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
			Type: "search.item", Payload: map[string]any{"itemId": result.ID}, Category: "user",
		}); err != nil {
			return err
		}
	}
	message := meta.Title
	if meta.Year != nil && *meta.Year != 0 {
		message = fmt.Sprintf("%s (%d)", meta.Title, *meta.Year)
	}
	if err := s.insertActivity(r.Context(), "info", "library", "Added to library", message, &result.ID); err != nil {
		return err
	}
	item, err := s.getLibraryItem(r.Context(), result.ID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"item": item, "created": result.Created})
	return nil
}

func (s *Server) handleSetLibraryKindMonitoring(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	kind, err := requiredBodyEnum(body, "kind", metadataKinds)
	if err != nil {
		return err
	}
	if err := s.assertKindEnabled(kind); err != nil {
		return err
	}
	monitored, err := requiredBool(body, "monitored")
	if err != nil {
		return err
	}
	updated, err := s.catalogService().SetKindMonitoring(r.Context(), kind, monitored)
	if err != nil {
		return err
	}
	target := kind
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "library.set_kind_monitoring", &target, map[string]any{"monitored": monitored, "updated": updated}, s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"updated": updated})
	return nil
}

func (s *Server) handleBulkUpdateLibrary(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	rawIDs, ok := body["ids"]
	if !ok {
		return validationError("ids", "Invalid input: expected array, received undefined")
	}
	list, ok := rawIDs.([]any)
	if !ok {
		return validationError("ids", "Invalid input: expected array, received "+jsonTypeName(rawIDs))
	}
	if len(list) < 1 {
		return validationError("ids", "Too small: expected array to have >=1 items")
	}
	if len(list) > 10000 {
		return validationError("ids", "Too big: expected array to have <=10000 items")
	}
	idsList := make([]string, 0, len(list))
	for i, item := range list {
		str, ok := item.(string)
		if !ok {
			return validationError(fmt.Sprintf("ids.%d", i), "Invalid input: expected string, received "+jsonTypeName(item))
		}
		if str == "" {
			return validationError(fmt.Sprintf("ids.%d", i), "Too small: expected string to have >=1 characters")
		}
		idsList = append(idsList, str)
	}
	input := catalog.BulkUpdateInput{IDs: idsList}
	if input.Monitored, err = optionalBool(body, "monitored"); err != nil {
		return err
	}
	if value, err := optionalEnum(body, "episodeMonitoring", []string{"all", "future", "current-season-and-future"}); err != nil {
		return err
	} else {
		input.EpisodeMonitoring = value
	}
	if input.QualityProfileID, err = parseNullableStringPatch(body, "qualityProfileId"); err != nil {
		return err
	}
	if input.ReleaseProfileID, err = parseNullableStringPatch(body, "releaseProfileId"); err != nil {
		return err
	}
	if input.RootFolderID, err = parseNullableStringPatch(body, "rootFolderId"); err != nil {
		return err
	}
	if input.Tags, err = parseStringArray(body, "tags", -1, 0); err != nil {
		return err
	}
	if input.Monitored == nil && input.EpisodeMonitoring == nil && !input.QualityProfileID.Set &&
		!input.ReleaseProfileID.Set && !input.RootFolderID.Set && input.Tags == nil {
		return validationError("", "Nothing to update")
	}
	result, err := s.catalogService().UpdateMany(r.Context(), input)
	if err != nil {
		return err
	}
	detail := map[string]any{}
	for _, key := range []string{"monitored", "episodeMonitoring", "qualityProfileId", "releaseProfileId", "rootFolderId"} {
		if value, ok := body[key]; ok {
			detail[key] = value
		}
	}
	target := fmt.Sprintf("%d items", result.Updated)
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "library.bulk_update", &target, detail, s.clientIP(r))
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleSearchMonitored(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	var requestedKinds []string
	if raw, ok := body["kinds"]; ok && raw != nil {
		list, ok := raw.([]any)
		if !ok {
			return validationError("kinds", "Invalid input: expected array, received "+jsonTypeName(raw))
		}
		if len(list) < 1 {
			return validationError("kinds", "Too small: expected array to have >=1 items")
		}
		if len(list) > 3 {
			return validationError("kinds", "Too big: expected array to have <=3 items")
		}
		for i, item := range list {
			str, ok := item.(string)
			if !ok {
				return validationError(fmt.Sprintf("kinds.%d", i), "Invalid input: expected string, received "+jsonTypeName(item))
			}
			valid := false
			for _, candidate := range metadataKinds {
				if str == candidate {
					valid = true
					break
				}
			}
			if !valid {
				return validationError(fmt.Sprintf("kinds.%d", i), `Invalid option: expected one of ["movie","series","anime"]`)
			}
			requestedKinds = append(requestedKinds, str)
		}
	}
	kinds := []string{}
	if len(requestedKinds) > 0 {
		seen := map[string]bool{}
		for _, kind := range requestedKinds {
			if seen[kind] {
				continue
			}
			seen[kind] = true
			if s.modules.KindEnabled(kind) {
				kinds = append(kinds, kind)
			}
		}
	} else {
		for _, descriptor := range s.modules.LibraryKindsForModules() {
			kinds = append(kinds, descriptor.ID)
		}
	}
	target := strings.Join(kinds, ",")
	if len(kinds) == 0 {
		s.auth.Audit(r.Context(), &ctxAuth.UserID, "library.search_monitored", &target, map[string]any{"jobId": nil, "count": 0}, s.clientIP(r))
		writeJSON(w, http.StatusOK, map[string]any{"jobId": nil, "count": 0, "kinds": kinds})
		return nil
	}
	settings, err := s.settings.Load(r.Context(), false)
	if err != nil {
		return err
	}
	eligible, err := s.catalogService().SearchableMonitored(r.Context(), kinds, time.Now().UnixMilli(), settings.Library.MinimumAvailability)
	if err != nil {
		return err
	}
	if len(eligible) == 0 {
		s.auth.Audit(r.Context(), &ctxAuth.UserID, "library.search_monitored", &target, map[string]any{"jobId": nil, "count": 0}, s.clientIP(r))
		writeJSON(w, http.StatusOK, map[string]any{"jobId": nil, "count": 0, "kinds": kinds})
		return nil
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "search.monitored", Payload: map[string]any{"kinds": kinds}, Category: "user",
	})
	if err != nil {
		return err
	}
	var jobValue any
	if jobID != "" {
		jobValue = jobID
	}
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "library.search_monitored", &target, map[string]any{"jobId": jobValue, "count": len(eligible)}, s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobValue, "count": len(eligible), "kinds": kinds})
	return nil
}

func (s *Server) handleApplyMonitoringPolicy(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	policy, err := requiredBodyEnum(body, "policy", []string{"unmonitored", "airing", "monitored"})
	if err != nil {
		return err
	}
	result, err := s.catalogService().ApplyMonitoringPolicy(r.Context(), policy)
	if err != nil {
		return err
	}
	message := fmt.Sprintf("%d items: %d monitored, %d unmonitored", result.Total, result.Monitored, result.Unmonitored)
	if err := s.insertActivity(r.Context(), "info", "library", "Monitoring policy applied", message, nil); err != nil {
		return err
	}
	target := policy
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "library.apply_monitoring_policy", &target, result, s.clientIP(r))
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleUpdateLibraryItem(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	var patch catalog.UpdateItemInput
	if patch.Monitored, err = optionalBool(body, "monitored"); err != nil {
		return err
	}
	if patch.QualityProfileID, err = optionalString(body, "qualityProfileId"); err != nil {
		return err
	}
	release, err := parseNullableStringPatch(body, "releaseProfileId")
	if err != nil {
		return err
	}
	if release.Set {
		if release.Value == nil {
			patch.ClearReleaseProfile = true
		} else {
			patch.ReleaseProfileID = release.Value
		}
	}
	transcode, err := parseNullableStringPatch(body, "transcodeProfileId")
	if err != nil {
		return err
	}
	if transcode.Set {
		if transcode.Value == nil {
			patch.ClearTranscodeProfile = true
		} else {
			patch.TranscodeProfileID = transcode.Value
		}
	}
	subtitle, err := parseNullableStringPatch(body, "subtitleProfileId")
	if err != nil {
		return err
	}
	if subtitle.Set {
		if subtitle.Value == nil {
			patch.ClearSubtitleProfile = true
		} else {
			patch.SubtitleProfileID = subtitle.Value
		}
	}
	if patch.SubtitleAuto, err = optionalBool(body, "subtitleAuto"); err != nil {
		return err
	}
	if patch.SubtitleUpgrade, err = optionalBool(body, "subtitleUpgrade"); err != nil {
		return err
	}
	if patch.RootFolderID, err = optionalString(body, "rootFolderId"); err != nil {
		return err
	}
	if patch.Tags, err = parseStringArray(body, "tags", -1, 0); err != nil {
		return err
	}
	if patch.Title, err = optionalString(body, "title"); err != nil {
		return err
	}
	expires, err := parseNullableInt64(body, "expiresAt", -9_000_000_000_000, 9_000_000_000_000)
	if err != nil {
		return err
	}
	if expires.Set {
		if expires.Value == nil {
			patch.ClearExpiresAt = true
		} else {
			patch.ExpiresAt = expires.Value
		}
	}
	cleanup, err := parseNullableInt64(body, "cleanupDays", 1, 3650)
	if err != nil {
		return err
	}
	if cleanup.Set {
		if cleanup.Value == nil {
			patch.ClearCleanupDays = true
		} else {
			patch.CleanupDays = cleanup.Value
		}
	}
	if patch.TranscodeProfileID != nil && *patch.TranscodeProfileID != "" {
		var existing string
		err := s.db.QueryRow(r.Context(), `SELECT id FROM transcode_profiles WHERE id = ?`, *patch.TranscodeProfileID).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			return apierr.BadRequest("Transcode profile not found", nil)
		}
		if err != nil {
			return err
		}
	}
	if err := s.catalogService().UpdateItem(r.Context(), id, patch); err != nil {
		return err
	}
	item, err := s.getLibraryItem(r.Context(), id)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, item)
	return nil
}

func (s *Server) handleDeleteLibraryItem(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	deleteFiles, err := queryEnum(r, "deleteFiles", []string{"true", "false"}, "false", false)
	if err != nil {
		return err
	}
	if deleteFiles == "true" {
		if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
			return err
		}
	}
	ctxAuth := authFrom(r)
	id := r.PathValue("id")
	result, err := s.catalogService().Remove(r.Context(), id, deleteFiles == "true")
	if err != nil {
		return err
	}
	target := id
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "library.delete", &target, map[string]any{
		"deleteFiles":    deleteFiles,
		"deletedFiles":   len(result.DeletedFiles),
		"deletedFolders": len(result.DeletedFolders),
	}, s.clientIP(r))
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleListLibraryVersions(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	versions, err := s.catalogService().Versions(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, versions)
	return nil
}

func (s *Server) handleAddLibraryVersion(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 0)
	if err != nil {
		return err
	}
	quality, err := nullableStringField(body, "qualityProfileId")
	if err != nil {
		return err
	}
	monitored, err := optionalBool(body, "monitored")
	if err != nil {
		return err
	}
	version, err := s.catalogService().AddVersion(r.Context(), r.PathValue("id"), catalog.AddVersionInput{
		Name: name, QualityProfileID: quality, Monitored: monitored,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, version)
	return nil
}

func (s *Server) handleUpdateVersion(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	var patch catalog.UpdateVersionInput
	if patch.Monitored, err = optionalBool(body, "monitored"); err != nil {
		return err
	}
	if patch.QualityProfileID, err = parseNullableStringPatch(body, "qualityProfileId"); err != nil {
		return err
	}
	if patch.IsPreferred, err = optionalBool(body, "isPreferred"); err != nil {
		return err
	}
	version, err := s.catalogService().UpdateVersion(r.Context(), r.PathValue("id"), patch)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, version)
	return nil
}

func (s *Server) handleDeleteVersion(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	if err := s.catalogService().RemoveVersion(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleListLibrarySeasons(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	seasons, err := s.catalogService().Seasons(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, seasons)
	return nil
}

func (s *Server) handleSetLibrarySeasonMonitoring(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	season, err := strconv.Atoi(r.PathValue("season"))
	if err != nil {
		return validationError("season", "Invalid input: expected number")
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	monitored, err := requiredBool(body, "monitored")
	if err != nil {
		return err
	}
	if err := s.catalogService().SetSeasonMonitoring(r.Context(), r.PathValue("id"), season, monitored); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

// queueAnalysisDedup is the Node catalog.ts queueAnalysis helper: it enqueues
// media.analyze jobs unless an active or recently-failed job exists for the
// same file path.
func (s *Server) queueAnalysisDedup(ctx context.Context, files []analysisFile) (map[string]bool, error) {
	failed := map[string]bool{}
	if len(files) == 0 {
		return failed, nil
	}
	cutoff := time.Now().UnixMilli() - 6*3_600_000
	keys := make([]string, 0, len(files))
	for _, file := range files {
		keys = append(keys, "analyze:"+file.Path)
	}
	active := map[string]bool{}
	placeholders := make([]string, len(keys))
	args := make([]any, 0, len(keys)+1)
	for i, key := range keys {
		placeholders[i] = "?"
		args = append(args, key)
	}
	args = append(args, cutoff)
	rows, err := s.db.Query(ctx,
		`SELECT dedupe_key, status FROM jobs
		 WHERE dedupe_key IN (`+strings.Join(placeholders, ",")+`)
		   AND (status IN ('queued', 'running') OR (status = 'failed' AND run_at > ?))`, args...)
	if err != nil {
		return failed, err
	}
	for rows.Next() {
		var key string
		var status string
		if err := rows.Scan(&key, &status); err != nil {
			rows.Close()
			return failed, err
		}
		if status == "failed" {
			failed[key] = true
		} else {
			active[key] = true
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return failed, err
	}
	rows.Close()
	for _, file := range files {
		key := "analyze:" + file.Path
		if failed[key] || active[key] {
			continue
		}
		dedupe := key
		_, _ = jobs.Enqueue(ctx, s.db, jobs.EnqueueInput{
			Type:      "media.analyze",
			Payload:   map[string]any{"path": file.Path, "mediaFileId": file.ID},
			Category:  "user",
			DedupeKey: &dedupe,
			TimeoutMs: 120_000,
			Resources: []string{"ffprobe"},
		})
	}
	return failed, nil
}

type analysisFile struct {
	ID   string
	Path string
}

func (s *Server) handleListLibraryEpisodes(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	id := r.PathValue("id")
	var season *int
	if raw := r.URL.Query().Get("season"); raw != "" {
		if parsed, err := strconv.Atoi(raw); err == nil {
			season = &parsed
		} else if parsedFloat, ferr := strconv.ParseFloat(raw, 64); ferr == nil {
			value := int(parsedFloat)
			season = &value
		} else {
			value := 0
			season = &value
		}
	}
	episodes, err := s.catalogService().Episodes(r.Context(), id, season)
	if err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(),
		`SELECT mf.episode_id, mf.id, mf.path, mf.analysis_id, mf.size,
		   ma.video, ma.hdr, ma.audio, ma.subtitles, ma.container, ma.duration_ms, ma.bitrate, ma.audio_languages
		 FROM media_files mf LEFT JOIN media_analysis ma ON ma.id = mf.analysis_id
		 WHERE mf.item_id = ? AND mf.episode_id IS NOT NULL AND mf.status != 'missing'
		 ORDER BY mf.size DESC`, id)
	if err != nil {
		return err
	}
	type episodeFile struct {
		media     map[string]any
		sizeBytes any
		pending   *analysisFile
	}
	byEpisode := map[string]episodeFile{}
	episodeOrder := []string{}
	for rows.Next() {
		var episodeID, fileID, path string
		var analysisID sql.NullString
		var size sql.NullInt64
		var video, hdr, audio, subtitles, container, audioLangs sql.NullString
		var durationMs, bitrate sql.NullInt64
		if err := rows.Scan(&episodeID, &fileID, &path, &analysisID, &size, &video, &hdr, &audio, &subtitles, &container, &durationMs, &bitrate, &audioLangs); err != nil {
			rows.Close()
			return err
		}
		if _, exists := byEpisode[episodeID]; exists {
			continue
		}
		entry := episodeFile{}
		if size.Valid {
			entry.sizeBytes = size.Int64
		}
		if analysisID.Valid && analysisID.String != "" {
			entry.media = summarizeMedia(size, video, hdr, audio, subtitles, container, durationMs, bitrate, audioLangs)
		} else {
			entry.pending = &analysisFile{ID: fileID, Path: path}
		}
		byEpisode[episodeID] = entry
		episodeOrder = append(episodeOrder, episodeID)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	pending := []analysisFile{}
	for _, episodeID := range episodeOrder {
		if entry := byEpisode[episodeID]; entry.pending != nil {
			pending = append(pending, *entry.pending)
			if len(pending) >= 60 {
				break
			}
		}
	}
	failed := map[string]bool{}
	if len(pending) > 0 {
		failed, err = s.queueAnalysisDedup(r.Context(), pending)
		if err != nil {
			return err
		}
	}
	type episodeWithMedia struct {
		catalog.EpisodeRow
		MediaInfo     any  `json:"mediaInfo"`
		FileSizeBytes any  `json:"fileSizeBytes"`
		MediaPending  bool `json:"mediaPending"`
	}
	out := make([]episodeWithMedia, 0, len(episodes))
	for _, episode := range episodes {
		entry, ok := byEpisode[episode.ID]
		item := episodeWithMedia{EpisodeRow: episode}
		if ok {
			item.MediaInfo = entry.media
			item.FileSizeBytes = entry.sizeBytes
			if entry.pending != nil {
				item.MediaPending = !failed["analyze:"+entry.pending.Path]
			}
		}
		out = append(out, item)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func parseEpisodeRefs(raw any) ([]catalog.EpisodeRef, error) {
	list, ok := raw.([]any)
	if !ok {
		if raw == nil {
			return nil, validationError("episodes", "Invalid input: expected array, received undefined")
		}
		return nil, validationError("episodes", "Invalid input: expected array, received "+jsonTypeName(raw))
	}
	out := make([]catalog.EpisodeRef, 0, len(list))
	for i, entry := range list {
		obj, ok := entry.(map[string]any)
		if !ok {
			return nil, validationError(fmt.Sprintf("episodes.%d", i), "Invalid input: expected object, received "+jsonTypeName(entry))
		}
		season, err := requiredNumberInt(obj, "season")
		if err != nil {
			return nil, err
		}
		episode, err := requiredNumberInt(obj, "episode")
		if err != nil {
			return nil, err
		}
		out = append(out, catalog.EpisodeRef{Season: season, Episode: episode})
	}
	return out, nil
}

func (s *Server) handleSetLibraryEpisodeMonitoring(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	episodes, err := parseEpisodeRefs(body["episodes"])
	if err != nil {
		return err
	}
	monitored, err := requiredBool(body, "monitored")
	if err != nil {
		return err
	}
	if err := s.catalogService().SetEpisodeMonitoring(r.Context(), r.PathValue("id"), episodes, monitored); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleOverrideEpisodeMapping(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	season, err := requiredNumberInt(body, "season")
	if err != nil {
		return err
	}
	episode, err := requiredNumberInt(body, "episode")
	if err != nil {
		return err
	}
	absolute, err := optionalNumberInt(body, "absolute", -1_000_000, 1_000_000)
	if err != nil {
		return err
	}
	if err := s.catalogService().OverrideEpisodeMapping(r.Context(), r.PathValue("id"), r.PathValue("episodeId"), catalog.EpisodeMapping{
		Season: season, Episode: episode, Absolute: absolute,
	}); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleWantedMissing(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	limit := 100
	if raw := r.URL.Query().Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil {
			value, ferr := strconv.ParseFloat(raw, 64)
			if ferr != nil {
				return validationError("limit", "Invalid input: expected number")
			}
			parsed = int(value)
		}
		limit = parsed
	}
	rows, err := s.catalogService().Missing(r.Context(), limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}

func (s *Server) handleBackfillJob(w http.ResponseWriter, r *http.Request, jobType string) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: jobType, Payload: map[string]any{}, Category: "user",
	})
	if err != nil {
		return err
	}
	var value any
	if jobID != "" {
		value = jobID
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobId": value})
	return nil
}

func (s *Server) handleGetLibrarySearch(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	parseQueryInt := func(name string) (*int, error) {
		raw := strings.TrimSpace(r.URL.Query().Get(name))
		if raw == "" {
			return nil, nil
		}
		value, err := strconv.Atoi(raw)
		if err != nil {
			return nil, apierr.BadRequest(name+" must be a number", nil)
		}
		return &value, nil
	}
	season, err := parseQueryInt("season")
	if err != nil {
		return err
	}
	episode, err := parseQueryInt("episode")
	if err != nil {
		return err
	}
	scope := strings.TrimSpace(r.URL.Query().Get("scope"))
	if scope != "" {
		if _, err := optionalEnum(map[string]any{"scope": scope}, "scope", []string{"auto", "series", "season", "episode"}); err != nil {
			return err
		}
	}
	if scope == "season" && season == nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "Season scope needs a season number"})
		return nil
	}
	if scope == "episode" && (season == nil || episode == nil) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "Episode scope needs a season and episode number"})
		return nil
	}
	if s.searchSvc == nil {
		return apierr.New("internal_error", "Search service is not available", http.StatusInternalServerError, nil)
	}
	response, err := s.searchSvc.SearchForItem(r.Context(), r.PathValue("id"), search.SearchOptions{
		Manual: true, Season: season, Episode: episode, Scope: scope,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, response)
	return nil
}

func (s *Server) handleSearchLibraryItem(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	season, err := optionalNumberInt(body, "season", -1_000_000, 1_000_000)
	if err != nil {
		return err
	}
	episode, err := optionalNumberInt(body, "episode", -1_000_000, 1_000_000)
	if err != nil {
		return err
	}
	scope, err := optionalEnum(body, "scope", []string{"auto", "series", "season", "episode"})
	if err != nil {
		return err
	}
	if scope != nil && *scope == "season" && season == nil {
		writeJSON(w, http.StatusOK, map[string]any{"error": "Season scope needs a season number"})
		return nil
	}
	if scope != nil && *scope == "episode" && (season == nil || episode == nil) {
		writeJSON(w, http.StatusOK, map[string]any{"error": "Episode scope needs a season and episode number"})
		return nil
	}
	payload := map[string]any{"itemId": r.PathValue("id")}
	if season != nil {
		payload["season"] = *season
	}
	if episode != nil {
		payload["episode"] = *episode
	}
	if scope != nil {
		payload["scope"] = *scope
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "search.item", Payload: payload, Category: "user",
	})
	if err != nil {
		return err
	}
	var value any
	if jobID != "" {
		value = jobID
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobId": value})
	return nil
}

func (s *Server) handlePurgeLibraryTitles(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	id := r.PathValue("id")
	item, err := s.getLibraryItem(r.Context(), id)
	if err != nil {
		return err
	}
	_ = item
	rows, err := s.db.Query(r.Context(),
		`SELECT path FROM media_files WHERE item_id = ? AND status != 'missing' AND LOWER(path) LIKE '%.mkv'`, id)
	if err != nil {
		return err
	}
	paths := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			rows.Close()
			return err
		}
		paths = append(paths, path)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if len(paths) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{"jobId": nil, "queued": false, "files": 0})
		return nil
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type:     "media.clean_titles",
		Payload:  map[string]any{"itemId": id, "paths": paths, "source": "manual"},
		Category: "user",
	})
	if err != nil {
		return err
	}
	var jobValue any
	queued := false
	if jobID != "" {
		jobValue = jobID
		queued = true
	}
	ctxAuth := authFrom(r)
	target := id
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "library.purge_titles", &target, map[string]any{"files": len(paths), "jobId": jobValue}, s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobValue, "queued": queued, "files": len(paths)})
	return nil
}
