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
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/metadata"
)

var metadataKinds = []string{"movie", "series", "anime"}

func (s *Server) assertKindEnabled(kind string) error {
	if s.modules != nil && !s.modules.KindEnabled(kind) {
		return apierr.BadRequest("The "+kind+" module is not enabled in this deployment", nil)
	}
	return nil
}

func metadataKindFor(kind string) metadata.Kind {
	if kind == "movie" {
		return metadata.KindMovie
	}
	return metadata.KindSeries
}

func requiredQueryString(r *http.Request, field string) (string, error) {
	values, ok := r.URL.Query()[field]
	if !ok || len(values) == 0 {
		return "", validationError(field, "Invalid input: expected string, received undefined")
	}
	value := values[0]
	if value == "" {
		return "", validationError(field, "Too small: expected string to have >=1 characters")
	}
	return value, nil
}

func queryEnum(r *http.Request, field string, allowed []string, def string, required bool) (string, error) {
	values, ok := r.URL.Query()[field]
	if !ok || len(values) == 0 {
		if required {
			return "", validationError(field, "Invalid input: expected string, received undefined")
		}
		return def, nil
	}
	value := values[0]
	for _, candidate := range allowed {
		if value == candidate {
			return value, nil
		}
	}
	return "", validationError(field, fmt.Sprintf("Invalid option: expected one of %q", allowed))
}

func coerceQueryNumber(value string) float64 {
	if value == "" {
		return 0
	}
	parsed, err := strconv.ParseFloat(value, 64)
	if err != nil {
		return math.NaN()
	}
	return parsed
}

func queryPositiveInt(r *http.Request, field string) (*int, error) {
	values, ok := r.URL.Query()[field]
	if !ok || len(values) == 0 {
		return nil, nil
	}
	number := coerceQueryNumber(values[0])
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return nil, validationError(field, "Invalid input: expected number, received NaN")
	}
	if number != math.Trunc(number) {
		return nil, validationError(field, "Invalid input: expected int, received number")
	}
	if number <= 0 {
		return nil, validationError(field, "Too small: expected number to be >=1")
	}
	if number > math.MaxInt32 {
		return nil, validationError(field, "Too big: expected number to be <2147483648")
	}
	parsed := int(number)
	return &parsed, nil
}

func queryPage(r *http.Request) (int, error) {
	values, ok := r.URL.Query()["page"]
	if !ok || len(values) == 0 {
		return 1, nil
	}
	number := coerceQueryNumber(values[0])
	if math.IsNaN(number) || math.IsInf(number, 0) {
		return 0, validationError("page", "Invalid input: expected number, received NaN")
	}
	if number != math.Trunc(number) {
		return 0, validationError("page", "Invalid input: expected int, received number")
	}
	if number < 1 {
		return 0, validationError("page", "Too small: expected number to be >=1")
	}
	if number > 100 {
		return 0, validationError("page", "Too big: expected number to be <=100")
	}
	return int(number), nil
}

func requiredBodyEnum(body map[string]any, field string, allowed []string) (string, error) {
	value, ok := body[field]
	if !ok || value == nil {
		return "", validationError(field, "Invalid input: expected string, received undefined")
	}
	str, ok := value.(string)
	if !ok {
		return "", validationError(field, "Invalid input: expected string, received "+jsonTypeName(value))
	}
	for _, candidate := range allowed {
		if str == candidate {
			return str, nil
		}
	}
	return "", validationError(field, fmt.Sprintf("Invalid option: expected one of %q", allowed))
}

func requiredBodyInt(body map[string]any, field string, minValue, maxValue int) (int, error) {
	if _, ok := body[field]; !ok {
		return 0, validationError(field, "Invalid input: expected number, received undefined")
	}
	parsed, err := optionalInt(body, field, minValue, maxValue)
	if err != nil {
		return 0, err
	}
	return *parsed, nil
}

func structMap(value any) (map[string]any, error) {
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(encoded, &out); err != nil {
		return nil, err
	}
	return out, nil
}

func (s *Server) ownedKeysForResults(ctx context.Context, results []metadata.SearchResult) (map[string]bool, map[string]string, error) {
	owned := map[string]bool{}
	itemIDs := map[string]string{}
	tmdbSet := map[int]bool{}
	tvdbSet := map[int]bool{}
	for _, result := range results {
		if result.IDs.Tmdb != 0 {
			tmdbSet[result.IDs.Tmdb] = true
		}
		if result.IDs.Tvdb != 0 {
			tvdbSet[result.IDs.Tvdb] = true
		}
	}
	if len(tmdbSet) == 0 && len(tvdbSet) == 0 {
		return owned, itemIDs, nil
	}
	var clauses []string
	var params []any
	if len(tmdbSet) > 0 {
		placeholders := make([]string, 0, len(tmdbSet))
		for id := range tmdbSet {
			placeholders = append(placeholders, "?")
			params = append(params, id)
		}
		clauses = append(clauses, "tmdb_id IN ("+strings.Join(placeholders, ",")+")")
	}
	if len(tvdbSet) > 0 {
		placeholders := make([]string, 0, len(tvdbSet))
		for id := range tvdbSet {
			placeholders = append(placeholders, "?")
			params = append(params, id)
		}
		clauses = append(clauses, "tvdb_id IN ("+strings.Join(placeholders, ",")+")")
	}
	rows, err := s.db.Query(ctx, "SELECT id, kind, tmdb_id, tvdb_id FROM library_items WHERE "+strings.Join(clauses, " OR "), params...)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, kind string
		var tmdbID, tvdbID sql.NullInt64
		if err := rows.Scan(&id, &kind, &tmdbID, &tvdbID); err != nil {
			return nil, nil, err
		}
		if tmdbID.Valid && tmdbID.Int64 != 0 {
			key := kind + ":" + strconv.FormatInt(tmdbID.Int64, 10)
			owned[key] = true
			itemIDs[key] = id
		}
		if tvdbID.Valid && tvdbID.Int64 != 0 {
			key := kind + ":" + strconv.FormatInt(tvdbID.Int64, 10)
			owned[key] = true
			itemIDs[key] = id
		}
	}
	return owned, itemIDs, rows.Err()
}

func (s *Server) handleDiscoverSearch(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	query, err := requiredQueryString(r, "query")
	if err != nil {
		return err
	}
	kind, err := queryEnum(r, "kind", metadataKinds, "", true)
	if err != nil {
		return err
	}
	if err := s.assertKindEnabled(kind); err != nil {
		return err
	}
	results := s.metadataService().Search(r.Context(), query, metadata.Kind(kind), metadata.PriorityUser)
	owned, itemIDs, err := s.ownedKeysForResults(r.Context(), results)
	if err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(results))
	for _, result := range results {
		entry, err := structMap(result)
		if err != nil {
			return err
		}
		key := ""
		if result.IDs.Tmdb != 0 {
			key = string(result.Kind) + ":" + strconv.Itoa(result.IDs.Tmdb)
		} else if result.IDs.Tvdb != 0 {
			key = string(result.Kind) + ":" + strconv.Itoa(result.IDs.Tvdb)
		}
		if key != "" && owned[key] {
			entry["inLibrary"] = true
			entry["libraryItemId"] = itemIDs[key]
		} else {
			entry["inLibrary"] = false
		}
		out = append(out, entry)
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleDiscoverDetails(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	kind, err := queryEnum(r, "kind", metadataKinds, "", true)
	if err != nil {
		return err
	}
	tmdbID, err := queryPositiveInt(r, "tmdbId")
	if err != nil {
		return err
	}
	tvdbID, err := queryPositiveInt(r, "tvdbId")
	if err != nil {
		return err
	}
	imdbValues, hasImdb := r.URL.Query()["imdbId"]
	var imdbID string
	if hasImdb && len(imdbValues) > 0 {
		imdbID = imdbValues[0]
		if imdbID == "" {
			return validationError("imdbId", "Too small: expected string to have >=1 characters")
		}
	}
	if err := s.assertKindEnabled(kind); err != nil {
		return err
	}
	if tmdbID == nil && tvdbID == nil && imdbID == "" {
		return apierr.BadRequest("A metadata id is required", nil)
	}
	extIDs := metadata.ExternalIds{Imdb: imdbID}
	if tmdbID != nil {
		extIDs.Tmdb = *tmdbID
	}
	if tvdbID != nil {
		extIDs.Tvdb = *tvdbID
	}
	ctx := r.Context()
	var item *metadata.MetadataItem
	if kind == "movie" {
		item, err = s.metadataService().GetMovie(ctx, extIDs, metadata.PriorityUser)
	} else {
		item, err = s.metadataService().GetSeries(ctx, extIDs, metadata.PriorityUser)
	}
	if err != nil {
		return err
	}
	credits, _ := s.metadataService().GetCredits(ctx, extIDs, metadataKindFor(kind), metadata.PriorityUser)
	var libraryID string
	err = s.db.QueryRow(ctx,
		`SELECT id FROM library_items
		 WHERE (tmdb_id IS NOT NULL AND tmdb_id = ?) OR (tvdb_id IS NOT NULL AND tvdb_id = ?) OR (imdb_id IS NOT NULL AND imdb_id = ?)
		 LIMIT 1`,
		nullableIntValue(tmdbID), nullableIntValue(tvdbID), nullableStringValue(imdbID)).Scan(&libraryID)
	if errors.Is(err, sql.ErrNoRows) {
		libraryID = ""
		err = nil
	}
	if err != nil {
		return err
	}
	if item == nil {
		return apierr.NotFound("Title")
	}
	response := map[string]any{
		"item":          item,
		"credits":       credits,
		"inLibrary":     libraryID != "",
		"libraryItemId": nil,
	}
	if libraryID != "" {
		response["libraryItemId"] = libraryID
	}
	writeJSON(w, http.StatusOK, response)
	return nil
}

func nullableIntValue(value *int) any {
	if value == nil {
		return nil
	}
	return *value
}

func nullableStringValue(value string) any {
	if value == "" {
		return nil
	}
	return value
}

func (s *Server) handleDiscoverTrending(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	kind, err := queryEnum(r, "kind", metadataKinds, "movie", false)
	if err != nil {
		return err
	}
	window, err := queryEnum(r, "window", []string{"day", "week"}, "week", false)
	if err != nil {
		return err
	}
	if err := s.assertKindEnabled(kind); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.metadataService().Trending(r.Context(), metadata.Kind(kind), window))
	return nil
}

func (s *Server) handleDiscoverPeople(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	page, err := queryPage(r)
	if err != nil {
		return err
	}
	query := strings.TrimSpace(r.URL.Query().Get("query"))
	var results []metadata.PersonSearchResult
	if query != "" {
		results = s.metadataService().SearchPeople(r.Context(), query, page)
	} else {
		results = s.metadataService().PopularPeople(r.Context(), page)
	}
	if results == nil {
		results = []metadata.PersonSearchResult{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"results": results,
		"page":    page,
		"hasMore": len(results) >= 20,
	})
	return nil
}

func (s *Server) handleListIgnoredDiscover(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly)
	if err != nil {
		return err
	}
	rows, err := s.db.Query(r.Context(),
		`SELECT tmdb_id, kind FROM discover_ignored_titles WHERE user_id = ? ORDER BY created_at DESC`, ctxAuth.UserID)
	if err != nil {
		return err
	}
	defer rows.Close()
	out := []map[string]any{}
	for rows.Next() {
		var tmdbID int64
		var kind string
		if err := rows.Scan(&tmdbID, &kind); err != nil {
			return err
		}
		out = append(out, map[string]any{"tmdbId": tmdbID, "kind": kind})
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, out)
	return nil
}

func (s *Server) handleIgnoreDiscoverTitle(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	tmdbID, err := requiredBodyInt(body, "tmdbId", 1, math.MaxInt32)
	if err != nil {
		return err
	}
	kind, err := requiredBodyEnum(body, "kind", metadataKinds)
	if err != nil {
		return err
	}
	if _, err := s.db.Exec(r.Context(),
		`INSERT INTO discover_ignored_titles (id, user_id, tmdb_id, kind, created_at) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(user_id, tmdb_id, kind) DO NOTHING`,
		ids.NewULID(), ctxAuth.UserID, tmdbID, kind, time.Now().UnixMilli()); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleUnignoreDiscoverTitle(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleUser)
	if err != nil {
		return err
	}
	tmdbID, err := strconv.Atoi(r.PathValue("tmdbId"))
	if err != nil || tmdbID <= 0 {
		return apierr.BadRequest("Invalid TMDB id", nil)
	}
	kind := r.URL.Query().Get("kind")
	if kind != "" {
		_, err = s.db.Exec(r.Context(),
			`DELETE FROM discover_ignored_titles WHERE user_id = ? AND tmdb_id = ? AND kind = ?`, ctxAuth.UserID, tmdbID, kind)
	} else {
		_, err = s.db.Exec(r.Context(),
			`DELETE FROM discover_ignored_titles WHERE user_id = ? AND tmdb_id = ?`, ctxAuth.UserID, tmdbID)
	}
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handlePersonDetails(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	personID, err := strconv.Atoi(r.PathValue("id"))
	if err != nil || personID <= 0 {
		return apierr.BadRequest("Invalid person id", nil)
	}
	person, err := s.metadataService().GetPerson(r.Context(), personID)
	if err != nil {
		return err
	}
	if person == nil {
		return apierr.NotFound("Person")
	}
	idSet := map[int]bool{}
	for _, credit := range person.Movies {
		idSet[credit.TmdbID] = true
	}
	for _, credit := range person.Shows {
		idSet[credit.TmdbID] = true
	}
	if len(idSet) > 0 {
		placeholders := make([]string, 0, len(idSet))
		params := make([]any, 0, len(idSet))
		for id := range idSet {
			placeholders = append(placeholders, "?")
			params = append(params, id)
		}
		rows, err := s.db.Query(r.Context(),
			"SELECT id, kind, tmdb_id FROM library_items WHERE tmdb_id IN ("+strings.Join(placeholders, ",")+")", params...)
		if err != nil {
			return err
		}
		type ownedRow struct {
			id   string
			kind string
		}
		owned := map[int]ownedRow{}
		for rows.Next() {
			var id, kind string
			var tmdbID sql.NullInt64
			if err := rows.Scan(&id, &kind, &tmdbID); err != nil {
				rows.Close()
				return err
			}
			if tmdbID.Valid {
				owned[int(tmdbID.Int64)] = ownedRow{id: id, kind: kind}
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		annotate := func(credits []metadata.PersonCredit) {
			for i := range credits {
				if row, ok := owned[credits[i].TmdbID]; ok {
					credits[i].InLibrary = true
					credits[i].LibraryItemID = row.id
					credits[i].LibraryKind = row.kind
				}
			}
		}
		annotate(person.Movies)
		annotate(person.Shows)
	}
	writeJSON(w, http.StatusOK, person)
	return nil
}
