package server

import (
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/faaaaq/whydah/internal/acquisition"
	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/downloads"
	"github.com/faaaaq/whydah/internal/release"
)

var magnetPattern = regexp.MustCompile(`(?i)^magnet:\?`)

func (s *Server) handleManualTorrent(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	title, err := optionalString(body, "title")
	if err != nil {
		return err
	}
	if title != nil && jsLen(*title) > 500 {
		return validationError("title", "Too big: expected string to have <=500 characters")
	}
	torrentBase64, err := optionalString(body, "torrentBase64")
	if err != nil {
		return err
	}
	if torrentBase64 != nil && jsLen(*torrentBase64) > 30_000_000 {
		return validationError("torrentBase64", "Too big: expected string to have <=30000000 characters")
	}
	magnet, err := optionalString(body, "magnet")
	if err != nil {
		return err
	}
	if magnet != nil && jsLen(*magnet) > 20_000 {
		return validationError("magnet", "Too big: expected string to have <=20000 characters")
	}
	urlValue, err := optionalString(body, "url")
	if err != nil {
		return err
	}
	if urlValue != nil {
		if jsLen(*urlValue) > 20_000 {
			return validationError("url", "Too big: expected string to have <=20000 characters")
		}
		parsed, parseErr := url.Parse(*urlValue)
		if parseErr != nil || parsed.Scheme == "" {
			return validationError("url", "Invalid URL")
		}
	}
	season, err := optionalInt(body, "season", 0, 2000)
	if err != nil {
		return err
	}
	episode, err := optionalInt(body, "episode", 0, 10_000)
	if err != nil {
		return err
	}
	provided := 0
	if torrentBase64 != nil && *torrentBase64 != "" {
		provided++
	}
	if magnet != nil && *magnet != "" {
		provided++
	}
	if urlValue != nil && *urlValue != "" {
		provided++
	}
	if provided != 1 {
		return validationError("", "Provide exactly one of a .torrent file, magnet link, or URL")
	}
	var source downloads.AddSource
	if torrentBase64 != nil && *torrentBase64 != "" {
		bytes, decodeErr := base64.StdEncoding.DecodeString(*torrentBase64)
		if decodeErr != nil {
			bytes, decodeErr = base64.RawStdEncoding.DecodeString(*torrentBase64)
		}
		if decodeErr != nil || len(bytes) == 0 || len(bytes) > 20*1024*1024 {
			return apierr.BadRequest("Invalid .torrent size", nil)
		}
		if bytes[0] != 0x64 {
			return apierr.BadRequest("That file is not a valid .torrent", nil)
		}
		source = downloads.AddSource{Type: "file", Bytes: bytes}
	} else if magnet != nil && *magnet != "" {
		if !magnetPattern.MatchString(*magnet) {
			return apierr.BadRequest("Invalid magnet link", nil)
		}
		source = downloads.AddSource{Type: "magnet", Value: *magnet}
	} else {
		source = downloads.AddSource{Type: "url", Value: *urlValue}
	}
	item, err := s.catalogService().GetItem(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	chosenTitle := item.Title
	if title != nil && strings.TrimSpace(*title) != "" {
		chosenTitle = strings.TrimSpace(*title)
	}
	if s.acquisitionSvc == nil {
		return apierr.New("internal_error", "Acquisition service is not available", http.StatusInternalServerError, nil)
	}
	result, err := s.acquisitionSvc.GrabManualTorrent(r.Context(), r.PathValue("id"), acquisition.GrabManualInput{
		Title: chosenTitle, Source: source, Season: season, Episode: episode,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleGrabRelease(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	rawRelease, ok := body["release"]
	if !ok {
		return validationError("release", "Invalid input: expected record, received undefined")
	}
	if _, isObject := rawRelease.(map[string]any); !isObject {
		return validationError("release", "Invalid input: expected record")
	}
	encoded, err := json.Marshal(rawRelease)
	if err != nil {
		return apierr.BadRequest("Invalid release payload", nil)
	}
	var parsed release.ParsedRelease
	if err := json.Unmarshal(encoded, &parsed); err != nil {
		return apierr.BadRequest("Invalid release payload", nil)
	}
	if s.acquisitionSvc == nil {
		return apierr.New("internal_error", "Acquisition service is not available", http.StatusInternalServerError, nil)
	}
	result, err := s.acquisitionSvc.GrabParsed(r.Context(), r.PathValue("id"), parsed, "manual", acquisition.GrabExtra{})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}
