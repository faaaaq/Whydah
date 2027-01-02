package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/importer"
	"github.com/faaaaq/whydah/internal/naming"
	"github.com/faaaaq/whydah/internal/release"
)

type renameChange struct {
	FileID  string `json:"fileId"`
	ItemID  string `json:"itemId"`
	Title   string `json:"title"`
	Kind    string `json:"kind"`
	OldPath string `json:"oldPath"`
	NewPath string `json:"newPath"`
}

type renameError struct {
	Path  string `json:"path"`
	Error string `json:"error"`
}

type renameRequest struct {
	ItemIDs []string
	Kinds   []string
}

func renameExtname(path string) string {
	base := filepath.Base(path)
	if base == "." || base == ".." {
		return ""
	}
	index := strings.LastIndexByte(base, '.')
	if index <= 0 {
		return ""
	}
	return base[index:]
}

func parseRenameRequest(body map[string]any) (renameRequest, error) {
	var request renameRequest
	if raw, ok := body["itemIds"]; ok && raw == nil {
		return request, validationError("itemIds", "Invalid input: expected array, received null")
	}
	itemIDs, err := parseStringArray(body, "itemIds", -1, 10_000)
	if err != nil {
		return request, err
	}
	if itemIDs != nil {
		request.ItemIDs = *itemIDs
	}
	if raw, ok := body["kinds"]; ok {
		list, ok := raw.([]any)
		if !ok {
			return request, validationError("kinds", "Invalid input: expected array, received "+jsonTypeName(raw))
		}
		allowed := []string{"movie", "series", "anime"}
		for i, entry := range list {
			value, ok := entry.(string)
			if !ok {
				return request, validationError(fmt.Sprintf("kinds.%d", i), "Invalid input: expected string, received "+jsonTypeName(entry))
			}
			valid := false
			for _, candidate := range allowed {
				if value == candidate {
					valid = true
					break
				}
			}
			if !valid {
				return request, validationError(fmt.Sprintf("kinds.%d", i), fmt.Sprintf("Invalid option: expected one of %q", allowed))
			}
			request.Kinds = append(request.Kinds, value)
		}
	}
	return request, nil
}

func namingYearFromNull(value sql.NullInt64) *int64 {
	if !value.Valid {
		return nil
	}
	converted := value.Int64
	return &converted
}

func namingIntFromNull(value sql.NullInt64) *int {
	if !value.Valid {
		return nil
	}
	converted := int(value.Int64)
	return &converted
}

func namingStringFromNull(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	converted := value.String
	return &converted
}

func (s *Server) planRenames(ctx context.Context, request renameRequest) ([]renameChange, error) {
	query := `SELECT f.id AS file_id, f.path, f.parsed_season, f.parsed_episode, f.parsed_absolute, f.parsed_release,
	                 i.id AS item_id, i.kind, i.title, i.year, i.tmdb_id, i.tvdb_id, i.imdb_id, i.root_folder_id,
	                 e.title AS episode_title
	          FROM media_files f
	          JOIN library_items i ON i.id = f.item_id
	          LEFT JOIN episodes e ON e.item_id = f.item_id AND e.season_number = f.parsed_season AND e.episode_number = f.parsed_episode
	          WHERE f.status != 'missing' AND f.item_id IS NOT NULL`
	args := []any{}
	if len(request.ItemIDs) > 0 {
		query += ` AND i.id IN (` + questionPlaceholders(len(request.ItemIDs)) + `)`
		args = append(args, stringArgs(request.ItemIDs)...)
	}
	if len(request.Kinds) > 0 {
		query += ` AND i.kind IN (` + questionPlaceholders(len(request.Kinds)) + `)`
		args = append(args, stringArgs(request.Kinds)...)
	}
	query += ` ORDER BY i.title, f.path LIMIT 5000`
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	changes := []renameChange{}
	for rows.Next() {
		var fileID, path, itemID, kind, title string
		var parsedSeason, parsedEpisode, parsedAbsolute, year, tmdbID, tvdbID sql.NullInt64
		var parsedRelease, imdbID, rootFolderID, episodeTitle sql.NullString
		if err := rows.Scan(&fileID, &path, &parsedSeason, &parsedEpisode, &parsedAbsolute, &parsedRelease,
			&itemID, &kind, &title, &year, &tmdbID, &tvdbID, &imdbID, &rootFolderID, &episodeTitle); err != nil {
			return nil, err
		}
		namingCfg, err := s.namingConfigFor(ctx, namingStringFromNull(rootFolderID))
		if err != nil {
			return nil, err
		}
		var parsed *release.ParsedRelease
		if parsedRelease.Valid && parsedRelease.String != "" {
			var value release.ParsedRelease
			if err := json.Unmarshal([]byte(parsedRelease.String), &value); err != nil {
				return nil, err
			}
			parsed = &value
		}
		var tmdbPtr, tvdbPtr *int64
		if tmdbID.Valid {
			value := tmdbID.Int64
			tmdbPtr = &value
		}
		if tvdbID.Valid {
			value := tvdbID.Int64
			tvdbPtr = &value
		}
		nameCtx := naming.Context{
			Title: title, Year: namingYearFromNull(year), ImdbID: namingStringFromNull(imdbID),
			TmdbID: tmdbPtr, TvdbID: tvdbPtr,
			Season: namingIntFromNull(parsedSeason), Episode: namingIntFromNull(parsedEpisode),
			Absolute: namingIntFromNull(parsedAbsolute), EpisodeTitle: namingStringFromNull(episodeTitle),
		}
		if parsed != nil {
			nameCtx.Release = importer.NamingRelease(*parsed)
		}
		var plan naming.PlannedPath
		if kind == "movie" {
			plan = naming.PlanMoviePath(nameCtx, namingCfg)
		} else {
			plan = naming.PlanEpisodePath(nameCtx, namingCfg)
		}
		if plan.FileName == "" {
			continue
		}
		newPath := filepath.Join(filepath.Dir(path), plan.FileName+renameExtname(path))
		if newPath != path {
			changes = append(changes, renameChange{
				FileID: fileID, ItemID: itemID, Title: title, Kind: kind, OldPath: path, NewPath: newPath,
			})
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return changes, nil
}

func (s *Server) handleRenamePreview(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	request, err := parseRenameRequest(body)
	if err != nil {
		return err
	}
	changes, err := s.planRenames(r.Context(), request)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"changes": changes, "total": len(changes)})
	return nil
}

func (s *Server) handleRenameApply(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	request, err := parseRenameRequest(body)
	if err != nil {
		return err
	}
	changes, err := s.planRenames(r.Context(), request)
	if err != nil {
		return err
	}
	renamed := 0
	skipped := []string{}
	failures := []renameError{}
	for _, change := range changes {
		if _, statErr := os.Stat(change.NewPath); statErr == nil {
			skipped = append(skipped, change.OldPath+" → target already exists")
			continue
		}
		if err := os.Rename(change.OldPath, change.NewPath); err != nil {
			failures = append(failures, renameError{Path: change.OldPath, Error: err.Error()})
			continue
		}
		if _, err := s.db.Exec(r.Context(), `UPDATE media_files SET path = ? WHERE id = ?`, change.NewPath, change.FileID); err != nil {
			failures = append(failures, renameError{Path: change.OldPath, Error: err.Error()})
			continue
		}
		renamed++
	}
	level := "info"
	if len(failures) > 0 {
		level = "warn"
	}
	message := fmt.Sprintf("%d renamed · %d skipped · %d failed", renamed, len(skipped), len(failures))
	if _, err := s.db.Exec(r.Context(),
		`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, ?, 'library', 'Bulk rename', ?)`,
		ids.NewULID(), time.Now().UnixMilli(), level, message); err != nil {
		return err
	}
	skippedExamples := skipped
	if len(skippedExamples) > 20 {
		skippedExamples = skippedExamples[:20]
	}
	errorExamples := failures
	if len(errorExamples) > 20 {
		errorExamples = errorExamples[:20]
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"renamed": renamed, "skipped": len(skipped), "failed": len(failures),
		"skippedExamples": skippedExamples, "errors": errorExamples,
	})
	return nil
}
