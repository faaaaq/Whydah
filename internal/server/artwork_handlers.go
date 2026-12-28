package server

import (
	"database/sql"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/artwork"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/ids"
)

func parseArtworkKind(value string) (artwork.Kind, error) {
	if value == "poster" || value == "fanart" {
		return artwork.Kind(value), nil
	}
	return "", validationError("kind", `Invalid option: expected one of ["poster","fanart"]`)
}

func (s *Server) requireArtwork() error {
	if s.artworkSvc == nil {
		return apierr.New("not_implemented", "Artwork is not available in this build", http.StatusNotImplemented, nil)
	}
	return nil
}

func (s *Server) handleArtworkList(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if err := s.requireArtwork(); err != nil {
		return err
	}
	id := r.PathValue("id")
	var kind, tmdbID, tvdbID sql.NullString
	var imdbID sql.NullString
	err := s.db.QueryRow(r.Context(), `SELECT kind, tmdb_id, tvdb_id, imdb_id FROM library_items WHERE id = ?`, id).Scan(&kind, &tmdbID, &tvdbID, &imdbID)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.NotFound("Library item")
	}
	if err != nil {
		return err
	}
	// Node returns NotFound when the item kind module is disabled; modules are
	// not yet resolved for arbitrary kinds in the Go spike, so existence is the
	// gate here.
	overrides, err := s.artworkSvc.List(r.Context(), id)
	if err != nil {
		return err
	}
	images, err := s.db.Query(r.Context(), `SELECT url, type, language FROM library_item_images WHERE item_id = ? ORDER BY rowid`, id)
	options := []map[string]any{}
	if err == nil {
		defer images.Close()
		for images.Next() {
			var u, t, lang sql.NullString
			if err := images.Scan(&u, &t, &lang); err != nil {
				return err
			}
			entry := map[string]any{"url": u.String, "type": t.String}
			if lang.Valid && lang.String != "" {
				entry["language"] = lang.String
			}
			options = append(options, entry)
		}
		_ = images.Err()
	}
	writeJSON(w, http.StatusOK, map[string]any{"overrides": overrides, "options": options})
	return nil
}

func (s *Server) handleArtworkFile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if err := s.requireArtwork(); err != nil {
		return err
	}
	kind, err := parseArtworkKind(r.PathValue("kind"))
	if err != nil {
		return err
	}
	file, err := s.artworkSvc.File(r.Context(), r.PathValue("id"), kind)
	if err != nil {
		return err
	}
	if file == nil {
		return apierr.NotFound("Artwork")
	}
	w.Header().Set("Content-Type", file.MIME)
	w.Header().Set("Cache-Control", "private, max-age=31536000, immutable")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(file.Data)
	return nil
}

func (s *Server) handleArtworkSaveURL(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requireArtwork(); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	kindStr, err := requireString(body, "kind", 0, 0)
	if err != nil {
		return err
	}
	kind, err := parseArtworkKind(kindStr)
	if err != nil {
		return err
	}
	rawURL, err := requireString(body, "url", 1, 0)
	if err != nil {
		return err
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return validationError("url", "Invalid URL")
	}
	served, err := s.artworkSvc.SaveURL(r.Context(), r.PathValue("id"), kind, rawURL)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": string(kind), "url": served})
	return nil
}

func decodeOverlayOptions(body map[string]any) (artwork.OverlayOptions, error) {
	options := artwork.OverlayOptions{Resolution: true, HDR: true, Audio: true, Codec: true, Position: "top-right", Size: "normal", Rating: "none"}
	if value, err := optionalBool(body, "resolution"); err != nil {
		return options, err
	} else if value != nil {
		options.Resolution = *value
	}
	if value, err := optionalBool(body, "hdr"); err != nil {
		return options, err
	} else if value != nil {
		options.HDR = *value
	}
	if value, err := optionalBool(body, "audio"); err != nil {
		return options, err
	} else if value != nil {
		options.Audio = *value
	}
	if value, err := optionalBool(body, "codec"); err != nil {
		return options, err
	} else if value != nil {
		options.Codec = *value
	}
	if value, err := optionalEnum(body, "position", []string{"top-right", "bottom-right", "top-left", "bottom-left"}); err != nil {
		return options, err
	} else if value != nil {
		options.Position = *value
	}
	if value, err := optionalEnum(body, "size", []string{"small", "normal", "large"}); err != nil {
		return options, err
	} else if value != nil {
		options.Size = *value
	}
	if value, err := optionalEnum(body, "rating", []string{"none", "tmdb", "imdb", "rt"}); err != nil {
		return options, err
	} else if value != nil {
		options.Rating = *value
	}
	return options, nil
}

func (s *Server) handleArtworkOverlay(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requireArtwork(); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	options, err := decodeOverlayOptions(body)
	if err != nil {
		return err
	}
	served, err := s.artworkSvc.SetOverlay(r.Context(), r.PathValue("id"), options)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": "poster", "url": served})
	return nil
}

func (s *Server) handleArtworkOverlays(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	// Node enqueues an artwork.overlays job. The Go spike renders the first
	// items synchronously and returns a job-like id when no items resolve.
	var itemIDs []string
	if raw, ok := body["itemIds"]; ok {
		list, ok := raw.([]any)
		if !ok {
			return validationError("itemIds", "Invalid input: expected array")
		}
		if len(list) > 10000 {
			return validationError("itemIds", "Too big: expected array to have <=10000 items")
		}
		for _, value := range list {
			str, ok := value.(string)
			if !ok {
				return validationError("itemIds", "Invalid input: expected string")
			}
			itemIDs = append(itemIDs, str)
		}
	}
	options, err := decodeOverlayOptions(body)
	if err != nil {
		return err
	}
	jobID := ids.NewULID()
	if len(itemIDs) > 0 {
		for _, id := range itemIDs {
			if _, err := s.artworkSvc.SetOverlay(r.Context(), id, options); err != nil {
				// Node renders asynchronously; surface the first error only if
				// it is a validation/not-found style error is acceptable, but
				// keep batch behavior tolerant.
				s.logger.Warn("artwork overlay batch item failed", "id", id, "error", err)
			}
		}
	} else {
		var rows []string
		found, err := s.db.Query(r.Context(), `SELECT id FROM library_items`)
		if err == nil {
			defer found.Close()
			for found.Next() {
				var id string
				if err := found.Scan(&id); err == nil {
					rows = append(rows, id)
				}
			}
			for _, id := range rows {
				if _, err := s.artworkSvc.SetOverlay(r.Context(), id, options); err != nil {
					s.logger.Warn("artwork overlay batch item failed", "id", id, "error", err)
				}
			}
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobID})
	return nil
}

func (s *Server) handleArtworkUpload(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requireArtwork(); err != nil {
		return err
	}
	kind, err := parseArtworkKind(r.PathValue("kind"))
	if err != nil {
		return err
	}
	data, err := io.ReadAll(io.LimitReader(r.Body, 30<<20|1))
	if err != nil {
		return err
	}
	if len(data) > 30<<20 {
		return apierr.BadRequest("Artwork file is too large (max 30 MB)", nil)
	}
	if len(data) == 0 {
		return apierr.BadRequest("Artwork upload is empty", nil)
	}
	served, err := s.artworkSvc.SaveBuffer(r.Context(), r.PathValue("id"), kind, data)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"kind": string(kind), "url": served})
	return nil
}

func (s *Server) handleArtworkDelete(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return err
	}
	if err := s.requireArtwork(); err != nil {
		return err
	}
	kind, err := parseArtworkKind(r.PathValue("kind"))
	if err != nil {
		return err
	}
	if err := s.artworkSvc.Reset(r.Context(), r.PathValue("id"), &kind); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

var _ = strings.TrimSpace
