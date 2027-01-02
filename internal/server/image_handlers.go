package server

import (
	"net/http"
	"strconv"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
)

func (s *Server) handleCachedImage(w http.ResponseWriter, r *http.Request) error {
	if s.artworkSvc == nil {
		return apierr.New("not_implemented", "Image cache is not available in this build", http.StatusNotImplemented, nil)
	}
	rawURL := strings.TrimSpace(r.URL.Query().Get("url"))
	if rawURL == "" {
		return validationError("url", "A URL is required")
	}
	image, err := s.artworkSvc.CachedImage(r.Context(), rawURL)
	if err != nil {
		return err
	}
	etag := "\"" + image.Key + "\""
	w.Header().Set("Content-Type", image.MIME)
	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	w.Header().Set("ETag", etag)
	if match := r.Header.Get("If-None-Match"); match == "*" || strings.Contains(match, etag) {
		w.WriteHeader(http.StatusNotModified)
		return nil
	}
	w.Header().Set("Content-Length", strconv.Itoa(len(image.Data)))
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(image.Data)
	return nil
}
