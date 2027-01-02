package server

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/transcode"
)

var defaultVideoExtensions = []string{".mkv", ".mp4", ".avi", ".m4v", ".mov", ".ts", ".m2ts", ".webm", ".wmv"}

func (s *Server) videoExtensionsFor(ctx context.Context) ([]string, error) {
	if s.settings == nil {
		return append([]string{}, defaultVideoExtensions...), nil
	}
	loaded, err := s.settings.Load(ctx, false)
	if err != nil {
		return nil, err
	}
	if len(loaded.Scanning.VideoExtensions) == 0 {
		return append([]string{}, defaultVideoExtensions...), nil
	}
	return loaded.Scanning.VideoExtensions, nil
}

func matchesVideoExtension(path string, extensions []string) bool {
	lower := strings.ToLower(path)
	for _, extension := range extensions {
		if strings.HasSuffix(lower, strings.ToLower(extension)) {
			return true
		}
	}
	return false
}

func questionPlaceholders(n int) string {
	if n <= 0 {
		return ""
	}
	return strings.TrimSuffix(strings.Repeat("?,", n), ",")
}

func stringArgs(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

func payloadStringSlice(payload map[string]any, key string) ([]string, bool) {
	raw, ok := payload[key]
	if !ok || raw == nil {
		return nil, false
	}
	switch list := raw.(type) {
	case []string:
		return append([]string{}, list...), true
	case []any:
		out := make([]string, 0, len(list))
		for _, entry := range list {
			if value, ok := entry.(string); ok {
				out = append(out, value)
			}
		}
		return out, true
	default:
		return nil, true
	}
}

func parseTranscodeIDs(body map[string]any) ([]string, error) {
	raw, ok := body["ids"]
	if !ok {
		return nil, validationError("ids", "Invalid input: expected array, received undefined")
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, validationError("ids", "Invalid input: expected array, received "+jsonTypeName(raw))
	}
	if len(list) > 10_000 {
		return nil, validationError("ids", "Too big: expected array to have <=10000 items")
	}
	out := make([]string, 0, len(list))
	for i, entry := range list {
		value, ok := entry.(string)
		if !ok {
			return nil, validationError(fmt.Sprintf("ids.%d", i), "Invalid input: expected string, received "+jsonTypeName(entry))
		}
		if value == "" {
			return nil, validationError(fmt.Sprintf("ids.%d", i), "Too small: expected string to have >=1 characters")
		}
		out = append(out, value)
	}
	return out, nil
}

func (s *Server) handleBulkTranscode(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	idsList, err := parseTranscodeIDs(body)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	uniqueIDs := make([]string, 0, len(idsList))
	for _, id := range idsList {
		if !seen[id] {
			seen[id] = true
			uniqueIDs = append(uniqueIDs, id)
		}
	}
	if len(uniqueIDs) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"items": 0, "queued": 0, "alreadyQueued": 0, "skippedNoProfile": 0, "skippedNoFiles": 0, "files": 0,
		})
		return nil
	}
	videoExtensions, err := s.videoExtensionsFor(r.Context())
	if err != nil {
		return err
	}
	type itemRow struct {
		id      string
		title   string
		profile sql.NullString
	}
	type fileRow struct {
		id   string
		path string
	}
	items := []itemRow{}
	filesByItem := map[string][]fileRow{}
	for offset := 0; offset < len(uniqueIDs); offset += 400 {
		end := offset + 400
		if end > len(uniqueIDs) {
			end = len(uniqueIDs)
		}
		chunk := uniqueIDs[offset:end]
		placeholders := questionPlaceholders(len(chunk))
		args := stringArgs(chunk)
		rows, err := s.db.Query(r.Context(),
			`SELECT id, title, transcode_profile_id FROM library_items WHERE id IN (`+placeholders+`)`, args...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var row itemRow
			if err := rows.Scan(&row.id, &row.title, &row.profile); err != nil {
				rows.Close()
				return err
			}
			items = append(items, row)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		fileRows, err := s.db.Query(r.Context(),
			`SELECT id, item_id, path FROM media_files WHERE item_id IN (`+placeholders+`) AND status != 'missing'`, args...)
		if err != nil {
			return err
		}
		for fileRows.Next() {
			var id, itemID, path string
			if err := fileRows.Scan(&id, &itemID, &path); err != nil {
				fileRows.Close()
				return err
			}
			filesByItem[itemID] = append(filesByItem[itemID], fileRow{id: id, path: path})
		}
		if err := fileRows.Err(); err != nil {
			fileRows.Close()
			return err
		}
		fileRows.Close()
	}
	queued, alreadyQueued, skippedNoProfile, skippedNoFiles, files := 0, 0, 0, 0, 0
	for _, item := range items {
		if !item.profile.Valid || item.profile.String == "" {
			skippedNoProfile++
			continue
		}
		selectedIDs := []string{}
		for _, file := range filesByItem[item.id] {
			if matchesVideoExtension(file.path, videoExtensions) {
				selectedIDs = append(selectedIDs, file.id)
			}
		}
		if len(selectedIDs) == 0 {
			skippedNoFiles++
			continue
		}
		jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
			Type: "transcode.item",
			Payload: map[string]any{
				"itemId": item.id, "fileIds": selectedIDs, "scopeLabel": "all files",
			},
			Category: "user",
		})
		if err != nil {
			return err
		}
		if jobID != "" {
			queued++
			files += len(selectedIDs)
		} else {
			alreadyQueued++
		}
	}
	if queued > 0 {
		itemWord := "items"
		if queued == 1 {
			itemWord = "item"
		}
		fileWord := "files"
		if files == 1 {
			fileWord = "file"
		}
		message := fmt.Sprintf("%d %s · %d %s queued", queued, itemWord, files, fileWord)
		if skippedNoProfile > 0 {
			message += fmt.Sprintf(" · %d without a profile skipped", skippedNoProfile)
		}
		if skippedNoFiles > 0 {
			message += fmt.Sprintf(" · %d without files skipped", skippedNoFiles)
		}
		if err := s.insertActivity(r.Context(), "info", "library", "Transcode queued for selected items", message, nil); err != nil {
			return err
		}
	}
	target := fmt.Sprintf("%d items", len(uniqueIDs))
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "library.bulk_transcode", &target, map[string]any{
		"queued": queued, "alreadyQueued": alreadyQueued, "skippedNoProfile": skippedNoProfile,
		"skippedNoFiles": skippedNoFiles, "files": files,
	}, s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"items": len(items), "queued": queued, "alreadyQueued": alreadyQueued,
		"skippedNoProfile": skippedNoProfile, "skippedNoFiles": skippedNoFiles, "files": files,
	})
	return nil
}

func (s *Server) handleItemTranscode(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	item, err := s.catalogService().GetItem(r.Context(), id)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	scope, err := optionalEnumDefault(body, "scope", []string{"item", "season", "episode"}, "item")
	if err != nil {
		return err
	}
	season, err := optionalInt(body, "season", 0, 2000)
	if err != nil {
		return err
	}
	episode, err := optionalInt(body, "episode", 0, 10_000)
	if err != nil {
		return err
	}
	if scope == "season" && season == nil {
		return validationError("", "Season scope needs a season number")
	}
	if scope == "episode" && (season == nil || episode == nil) {
		return validationError("", "Episode scope needs a season and episode number")
	}
	if scope != "item" && item.Kind == "movie" {
		return apierr.BadRequest("Movies are transcoded as a whole item", nil)
	}
	if s.transcodeSvc == nil {
		return apierr.New("internal_error", "Transcode service is not available", http.StatusInternalServerError, nil)
	}
	profile, err := s.transcodeSvc.ProfileForItem(r.Context(), id)
	if err != nil {
		return err
	}
	if profile == nil {
		return apierr.BadRequest("Set a transcode profile on this item first", nil)
	}
	videoExtensions, err := s.videoExtensionsFor(r.Context())
	if err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(),
		`SELECT mf.id, mf.path, mf.parsed_release, mf.parsed_season, mf.parsed_episode,
		        e.season_number AS ep_season, e.episode_number AS ep_episode
		 FROM media_files mf LEFT JOIN episodes e ON e.id = mf.episode_id
		 WHERE mf.item_id = ? AND mf.status != 'missing'`, id)
	if err != nil {
		return err
	}
	defer rows.Close()
	fileIDs := []string{}
	for rows.Next() {
		var record transcode.ScopeRecord
		var parsedRelease sql.NullString
		var parsedSeason, parsedEpisode, epSeason, epEpisode sql.NullInt64
		if err := rows.Scan(&record.ID, &record.Path, &parsedRelease, &parsedSeason, &parsedEpisode, &epSeason, &epEpisode); err != nil {
			return err
		}
		if parsedRelease.Valid {
			value := parsedRelease.String
			record.ParsedRelease = &value
		}
		if parsedSeason.Valid {
			value := int(parsedSeason.Int64)
			record.ParsedSeason = &value
		}
		if parsedEpisode.Valid {
			value := int(parsedEpisode.Int64)
			record.ParsedEpisode = &value
		}
		if epSeason.Valid {
			value := int(epSeason.Int64)
			record.EpSeason = &value
		}
		if epEpisode.Valid {
			value := int(epEpisode.Int64)
			record.EpEpisode = &value
		}
		if !matchesVideoExtension(record.Path, videoExtensions) {
			continue
		}
		if transcode.FileMatchesTranscodeScope(record, scope, season, episode) {
			fileIDs = append(fileIDs, record.ID)
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	scopeLabel := transcode.TranscodeScopeLabel(scope, season, episode)
	if len(fileIDs) == 0 {
		writeJSON(w, http.StatusOK, map[string]any{
			"jobId": nil, "queued": false, "files": 0, "profile": profile.Name, "scope": scopeLabel,
		})
		return nil
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "transcode.item",
		Payload: map[string]any{
			"itemId": id, "fileIds": fileIDs, "scopeLabel": scopeLabel,
		},
		Category: "user",
	})
	if err != nil {
		return err
	}
	var jobValue any
	if jobID != "" {
		jobValue = jobID
	}
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "library.transcode", &id, map[string]any{
		"files": len(fileIDs), "jobId": jobValue, "profile": profile.Name, "scope": scopeLabel,
	}, s.clientIP(r))
	writeJSON(w, http.StatusOK, map[string]any{
		"jobId": jobValue, "queued": jobID != "", "files": len(fileIDs),
		"profile": profile.Name, "scope": scopeLabel,
	})
	return nil
}
