package server

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/metadata"
)

func (s *Server) libraryItemMetadataRefs(ctx context.Context, id string) (string, metadata.ExternalIds, error) {
	var kind string
	var tmdbID, tvdbID sql.NullInt64
	var imdbID sql.NullString
	err := s.db.QueryRow(ctx, `SELECT kind, tmdb_id, tvdb_id, imdb_id FROM library_items WHERE id = ?`, id).
		Scan(&kind, &tmdbID, &tvdbID, &imdbID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", metadata.ExternalIds{}, apierr.NotFound("Library item")
	}
	if err != nil {
		return "", metadata.ExternalIds{}, err
	}
	if s.modules != nil && !s.modules.KindEnabled(kind) {
		return "", metadata.ExternalIds{}, apierr.NotFound("Library item")
	}
	extIDs := metadata.ExternalIds{}
	if tmdbID.Valid && tmdbID.Int64 != 0 {
		extIDs.Tmdb = int(tmdbID.Int64)
	}
	if tvdbID.Valid && tvdbID.Int64 != 0 {
		extIDs.Tvdb = int(tvdbID.Int64)
	}
	if imdbID.Valid && imdbID.String != "" {
		extIDs.Imdb = imdbID.String
	}
	return kind, extIDs, nil
}

func (s *Server) handleLibraryCredits(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	kind, extIDs, err := s.libraryItemMetadataRefs(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	credits, err := s.metadataService().GetCredits(r.Context(), extIDs, metadataKindFor(kind), metadata.PriorityNewItem)
	if err != nil {
		return err
	}
	if credits == nil {
		credits = &metadata.TitleCredits{Cast: []metadata.CastMember{}, Crew: []metadata.CrewMember{}}
	}
	writeJSON(w, http.StatusOK, credits)
	return nil
}

func (s *Server) handleLibraryRecommendations(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	kind, extIDs, err := s.libraryItemMetadataRefs(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, s.metadataService().Recommendations(r.Context(), extIDs, metadataKindFor(kind)))
	return nil
}

type franchiseCollection struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Overview string `json:"overview,omitempty"`
	Poster   string `json:"poster,omitempty"`
	Backdrop string `json:"backdrop,omitempty"`
}

func (s *Server) handleLibraryFranchise(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	itemID := r.PathValue("id")
	kind, extIDs, err := s.libraryItemMetadataRefs(r.Context(), itemID)
	if err != nil {
		return err
	}
	empty := map[string]any{"collection": nil, "parts": []map[string]any{}}
	if kind != "movie" {
		writeJSON(w, http.StatusOK, empty)
		return nil
	}
	ctx := r.Context()
	movie, err := s.metadataService().GetMovie(ctx, metadata.ExternalIds{Tmdb: extIDs.Tmdb, Imdb: extIDs.Imdb}, metadata.PriorityUser)
	if err != nil || movie == nil || movie.Collection == nil {
		writeJSON(w, http.StatusOK, empty)
		return nil
	}
	collection, err := s.metadataService().GetCollection(ctx, movie.Collection.ID, metadata.PriorityUser)
	if err != nil || collection == nil {
		writeJSON(w, http.StatusOK, empty)
		return nil
	}
	tmdbSet := map[int]bool{}
	for _, part := range collection.Parts {
		tmdbSet[part.TmdbID] = true
	}
	owned := map[int]string{}
	if len(tmdbSet) > 0 {
		placeholders := make([]string, 0, len(tmdbSet))
		params := make([]any, 0, len(tmdbSet))
		for id := range tmdbSet {
			placeholders = append(placeholders, "?")
			params = append(params, id)
		}
		rows, err := s.db.Query(ctx,
			"SELECT id, tmdb_id FROM library_items WHERE kind = 'movie' AND tmdb_id IN ("+strings.Join(placeholders, ",")+")", params...)
		if err != nil {
			return err
		}
		for rows.Next() {
			var id string
			var tmdbID sql.NullInt64
			if err := rows.Scan(&id, &tmdbID); err != nil {
				rows.Close()
				return err
			}
			if tmdbID.Valid {
				owned[int(tmdbID.Int64)] = id
			}
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}
	parts := make([]map[string]any, 0, len(collection.Parts))
	for _, part := range collection.Parts {
		entry, err := structMap(part)
		if err != nil {
			return err
		}
		libraryID, isOwned := owned[part.TmdbID]
		if isOwned {
			entry["inLibrary"] = true
			entry["libraryItemId"] = libraryID
		} else {
			entry["inLibrary"] = false
			entry["libraryItemId"] = nil
		}
		entry["isCurrent"] = isOwned && libraryID == itemID
		parts = append(parts, entry)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"collection": franchiseCollection{
			ID:       collection.ID,
			Name:     collection.Name,
			Overview: collection.Overview,
			Poster:   collection.Poster,
			Backdrop: collection.Backdrop,
		},
		"parts": parts,
	})
	return nil
}

// metaArtworkOptions returns metadata artwork candidates for an item.
func (s *Server) metaArtworkOptions(ctx context.Context, kind string, extIDs metadata.ExternalIds) []metadata.ImageRef {
	if s.metadataService() == nil {
		return []metadata.ImageRef{}
	}
	options := s.metadataService().GetArtwork(ctx, extIDs, metadataKindFor(kind))
	if options == nil {
		return []metadata.ImageRef{}
	}
	return options
}
