package server

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/jobs"
)

type unmatchedRow struct {
	ID             string
	Path           string
	Size           int64
	Kind           sql.NullString
	ParsedTitle    sql.NullString
	ParsedYear     sql.NullInt64
	ParsedSeason   sql.NullInt64
	ParsedEpisode  sql.NullInt64
	ParsedAbsolute sql.NullInt64
	ParsedRelease  sql.NullString
	Status         string
	LastSeenAt     int64
}

func unmatchedMap(row unmatchedRow) map[string]any {
	var cleanTitle any
	if row.ParsedRelease.Valid && row.ParsedRelease.String != "" {
		var parsed struct {
			CleanTitle *string `json:"cleanTitle"`
		}
		if err := json.Unmarshal([]byte(row.ParsedRelease.String), &parsed); err == nil && parsed.CleanTitle != nil {
			cleanTitle = *parsed.CleanTitle
		}
	}
	nullableInt := func(value sql.NullInt64) any {
		if !value.Valid {
			return nil
		}
		return value.Int64
	}
	nullableString := func(value sql.NullString) any {
		if !value.Valid {
			return nil
		}
		return value.String
	}
	return map[string]any{
		"id": row.ID, "path": row.Path, "size": row.Size, "kind": nullableString(row.Kind),
		"parsedTitle": nullableString(row.ParsedTitle), "cleanTitle": cleanTitle,
		"parsedYear": nullableInt(row.ParsedYear), "parsedSeason": nullableInt(row.ParsedSeason),
		"parsedEpisode": nullableInt(row.ParsedEpisode), "parsedAbsolute": nullableInt(row.ParsedAbsolute),
		"status": row.Status, "lastSeenAt": row.LastSeenAt,
	}
}

func parseUnmatchedPagingNumber(r *http.Request, field string, fallback, min, max int) (int, error) {
	values, present := r.URL.Query()[field]
	if !present {
		return fallback, nil
	}
	raw := ""
	if len(values) > 0 {
		raw = values[0]
	}
	parsed := 0.0
	if raw != "" {
		value, err := strconv.ParseFloat(raw, 64)
		if err != nil {
			return 0, validationError(field, "Invalid input: expected number, received NaN")
		}
		parsed = value
	}
	if parsed < float64(min) {
		return 0, validationError(field, "Too small: expected number to be >="+strconv.Itoa(min))
	}
	if parsed > float64(max) {
		return 0, validationError(field, "Too big: expected number to be <="+strconv.Itoa(max))
	}
	return int(parsed), nil
}

func (s *Server) handleUnmatchedMediaFiles(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if values, present := r.URL.Query()["includeIgnored"]; present {
		value := ""
		if len(values) > 0 {
			value = values[0]
		}
		if value != "true" && value != "false" {
			return validationError("includeIgnored", `Invalid option: expected one of ["true","false"]`)
		}
	}
	includeIgnored := r.URL.Query().Get("includeIgnored") == "true"
	search := ""
	if values, present := r.URL.Query()["search"]; present && len(values) > 0 {
		search = strings.TrimSpace(values[0])
	}
	limit, err := parseUnmatchedPagingNumber(r, "limit", 100, 1, 500)
	if err != nil {
		return err
	}
	offset, err := parseUnmatchedPagingNumber(r, "offset", 0, 0, int(^uint(0)>>1))
	if err != nil {
		return err
	}
	baseWhere := "(status = 'unmapped' OR (status = 'ok' AND item_id IS NULL))"
	if includeIgnored {
		baseWhere = "(status = 'unmapped' OR (status = 'ok' AND item_id IS NULL) OR status = 'ignored')"
	}
	where := []string{baseWhere}
	params := []any{}
	if search != "" {
		where = append(where, "(path LIKE ? OR parsed_title LIKE ?)")
		pattern := "%" + search + "%"
		params = append(params, pattern, pattern)
	}
	clause := strings.Join(where, " AND ")
	query := `SELECT id, path, size, kind, parsed_title, parsed_year, parsed_season, parsed_episode, parsed_absolute, parsed_release, status, last_seen_at
		FROM media_files WHERE ` + clause + ` ORDER BY path LIMIT ? OFFSET ?`
	queryArgs := append(append([]any{}, params...), limit, offset)
	rows, err := s.db.Query(r.Context(), query, queryArgs...)
	if err != nil {
		return err
	}
	items := []map[string]any{}
	for rows.Next() {
		var row unmatchedRow
		if err := rows.Scan(&row.ID, &row.Path, &row.Size, &row.Kind, &row.ParsedTitle, &row.ParsedYear,
			&row.ParsedSeason, &row.ParsedEpisode, &row.ParsedAbsolute, &row.ParsedRelease, &row.Status, &row.LastSeenAt); err != nil {
			rows.Close()
			return err
		}
		items = append(items, unmatchedMap(row))
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	var totalCount int64
	if err := s.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM media_files WHERE `+clause, params...).Scan(&totalCount); err != nil {
		return err
	}
	unmatchedWhere := "(status = 'unmapped' OR (status = 'ok' AND item_id IS NULL))"
	unmatchedArgs := []any{}
	if search != "" {
		unmatchedWhere += " AND (path LIKE ? OR parsed_title LIKE ?)"
		pattern := "%" + search + "%"
		unmatchedArgs = append(unmatchedArgs, pattern, pattern)
	}
	var unmatchedCount int64
	if err := s.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM media_files WHERE `+unmatchedWhere, unmatchedArgs...).Scan(&unmatchedCount); err != nil {
		return err
	}
	var ignoredCount int64
	if err := s.db.QueryRow(r.Context(), `SELECT COUNT(*) FROM media_files WHERE status = 'ignored'`).Scan(&ignoredCount); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"items": items, "total": totalCount, "unmatchedCount": unmatchedCount, "ignoredCount": ignoredCount,
	})
	return nil
}

func (s *Server) handleMatchAllMediaFiles(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{
		Type: "library.match_unmapped", Payload: map[string]any{}, Category: "user",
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

func resolveEpisodeField(bodyValue *int, parsed sql.NullInt64) *int {
	if bodyValue != nil {
		return bodyValue
	}
	if parsed.Valid {
		value := int(parsed.Int64)
		return &value
	}
	return nil
}

func (s *Server) handleMatchMediaFile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	itemID, err := requireString(body, "itemId", 1, 0)
	if err != nil {
		return err
	}
	seasonBody, err := optionalNumberInt(body, "season", 0, 0)
	if err != nil {
		return err
	}
	episodeBody, err := optionalNumberInt(body, "episode", 0, 0)
	if err != nil {
		return err
	}
	absoluteBody, err := optionalNumberInt(body, "absolute", 1, 0)
	if err != nil {
		return err
	}
	var fileID, filePath string
	var parsedSeason, parsedEpisode, parsedAbsolute sql.NullInt64
	err = s.db.QueryRow(r.Context(), `SELECT id, path, parsed_season, parsed_episode, parsed_absolute FROM media_files WHERE id = ?`, r.PathValue("id")).
		Scan(&fileID, &filePath, &parsedSeason, &parsedEpisode, &parsedAbsolute)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("Media file")
	}
	if err != nil {
		return err
	}
	item, err := s.getLibraryItem(r.Context(), itemID)
	if err != nil {
		return err
	}
	if !s.modules.KindEnabled(item.Kind) {
		return apierr.BadRequest("That library kind is disabled", nil)
	}
	var episodeID *string
	episodeLabel := ""
	if item.Kind != "movie" {
		season := resolveEpisodeField(seasonBody, parsedSeason)
		episode := resolveEpisodeField(episodeBody, parsedEpisode)
		absolute := resolveEpisodeField(absoluteBody, parsedAbsolute)
		if season != nil && episode != nil {
			var rowID string
			var title sql.NullString
			err := s.db.QueryRow(r.Context(),
				`SELECT id, title FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
				item.ID, *season, *episode).Scan(&rowID, &title)
			label := fmt.Sprintf("S%02dE%02d", *season, *episode)
			if errors.Is(err, sql.ErrNoRows) {
				return apierr.NotFound("Episode " + label + " for this item")
			}
			if err != nil {
				return err
			}
			episodeID = &rowID
			episodeLabel = label
			if title.Valid && title.String != "" {
				episodeLabel += " · " + title.String
			}
		} else if absolute != nil {
			var rowID string
			var seasonNumber, episodeNumber int
			var title sql.NullString
			err := s.db.QueryRow(r.Context(),
				`SELECT id, season_number, episode_number, title FROM episodes WHERE item_id = ? AND absolute_number = ?`,
				item.ID, *absolute).Scan(&rowID, &seasonNumber, &episodeNumber, &title)
			if errors.Is(err, sql.ErrNoRows) {
				return apierr.NotFound(fmt.Sprintf("Absolute episode %d for this item", *absolute))
			}
			if err != nil {
				return err
			}
			episodeID = &rowID
			episodeLabel = fmt.Sprintf("S%02dE%02d", seasonNumber, episodeNumber)
			if title.Valid && title.String != "" {
				episodeLabel += " · " + title.String
			}
		}
	}
	message := filePath + " → " + item.Title
	if episodeLabel != "" {
		message += " " + episodeLabel
	}
	err = s.db.Tx(r.Context(), func(tx *whydahdb.Raw) error {
		var episodeValue any
		if episodeID != nil {
			episodeValue = *episodeID
		}
		if _, err := tx.Exec(r.Context(), `UPDATE media_files SET item_id = ?, episode_id = ?, status = 'ok' WHERE id = ?`, item.ID, episodeValue, fileID); err != nil {
			return err
		}
		if episodeID != nil {
			if _, err := tx.Exec(r.Context(), `UPDATE episodes SET has_file = 1 WHERE id = ?`, *episodeID); err != nil {
				return err
			}
		}
		_, err := tx.Exec(r.Context(),
			`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'library', ?, ?)`,
			ids.NewULID(), time.Now().UnixMilli(), "Manually matched media", message)
		return err
	})
	if err != nil {
		return err
	}
	var episodeValue any
	if episodeID != nil {
		episodeValue = *episodeID
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "itemId": item.ID, "episodeId": episodeValue})
	return nil
}

func (s *Server) handleIgnoreMediaFile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	id := r.PathValue("id")
	var existing string
	err := s.db.QueryRow(r.Context(), `SELECT id FROM media_files WHERE id = ?`, id).Scan(&existing)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("Media file")
	}
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(), `UPDATE media_files SET status = 'ignored' WHERE id = ?`, id); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleRestoreMediaFile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	id := r.PathValue("id")
	var existing, status string
	err := s.db.QueryRow(r.Context(), `SELECT id, status FROM media_files WHERE id = ?`, id).Scan(&existing, &status)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("Media file")
	}
	if err != nil {
		return err
	}
	if status != "ignored" {
		return apierr.BadRequest("This file is not ignored", nil)
	}
	if _, err := s.db.Exec(r.Context(), `UPDATE media_files SET status = 'unmapped' WHERE id = ?`, id); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}
