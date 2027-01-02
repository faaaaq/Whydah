package server

import (
	"fmt"
	"math"
	"net/http"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/music"
)

func (s *Server) handleMusicTidalStatus(w http.ResponseWriter, r *http.Request) error {
	status, err := s.musicSvc.Acquisition.TidalStatus(r.Context())
	if err != nil {
		return err
	}
	if status.TokenPresent {
		verified, err := s.musicSvc.Acquisition.TidalVerify(r.Context())
		if err != nil {
			return err
		}
		writeJSON(w, http.StatusOK, verified)
		return nil
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (s *Server) handleMusicTidalVerify(w http.ResponseWriter, r *http.Request) error {
	status, err := s.musicSvc.Acquisition.TidalVerify(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (s *Server) handleMusicTidalLoginStatus(w http.ResponseWriter, r *http.Request) error {
	login, err := s.musicSvc.Acquisition.TidalLoginStatus(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"login": login})
	return nil
}

func (s *Server) handleMusicTidalBeginLogin(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.Acquisition.TidalBeginLogin(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, result)
	return nil
}

func (s *Server) handleMusicTidalDisconnect(w http.ResponseWriter, r *http.Request) error {
	if err := s.musicSvc.Acquisition.TidalDisconnect(r.Context()); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleMusicTidalQuality(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	quality, err := requiredBodyEnum(body, "quality", []string{"LOW", "HIGH", "LOSSLESS", "HI_RES_LOSSLESS"})
	if err != nil {
		return err
	}
	if err := s.musicSvc.Acquisition.SetTidalQuality(r.Context(), quality); err != nil {
		return err
	}
	updated, err := s.musicSvc.UpdatePreferences(r.Context(), map[string]any{"tidalQuality": quality})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"preferences": updated})
	return nil
}

func (s *Server) handleMusicAcquisitionsList(w http.ResponseWriter, r *http.Request) error {
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	limit, err := musicQueryInt(r, "limit", 1, 100, 25)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.Acquisition.ListAcquisitions(r.Context(), page, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func parseAcquireTracks(body map[string]any) ([]music.AcquireTrackInput, error) {
	raw, present := body["tracks"]
	if !present {
		return nil, validationError("tracks", "Invalid input: expected array, received undefined")
	}
	list, ok := raw.([]any)
	if !ok {
		return nil, validationError("tracks", fmt.Sprintf("Invalid input: expected array, received %s", jsonTypeName(raw)))
	}
	if len(list) < 1 {
		return nil, validationError("tracks", "Too small: expected array to have >=1 items")
	}
	if len(list) > 100 {
		return nil, validationError("tracks", "Too big: expected array to have <=100 items")
	}
	out := make([]music.AcquireTrackInput, 0, len(list))
	for i, item := range list {
		prefix := fmt.Sprintf("tracks.%d", i)
		trackMap, ok := item.(map[string]any)
		if !ok {
			return nil, validationError(prefix, fmt.Sprintf("Invalid input: expected object, received %s", jsonTypeName(item)))
		}
		title, err := requireString(trackMap, "title", 1, 300)
		if err != nil {
			return nil, prefixValidation(err, prefix)
		}
		artist, err := requireString(trackMap, "artist", 1, 300)
		if err != nil {
			return nil, prefixValidation(err, prefix)
		}
		album, err := optionalStringBounds(trackMap, "album", 0, 300)
		if err != nil {
			return nil, prefixValidation(err, prefix)
		}
		albumArtist, err := optionalStringBounds(trackMap, "albumArtist", 0, 300)
		if err != nil {
			return nil, prefixValidation(err, prefix)
		}
		year, err := musicOptionalYear(trackMap, "year")
		if err != nil {
			return nil, prefixValidation(err, prefix)
		}
		trackNumber, err := musicOptionalInt(trackMap, "trackNumber", 1, 999)
		if err != nil {
			return nil, prefixValidation(err, prefix)
		}
		discNumber, err := musicOptionalInt(trackMap, "discNumber", 1, 99)
		if err != nil {
			return nil, prefixValidation(err, prefix)
		}
		durationMs, err := musicOptionalInt(trackMap, "durationMs", 0, math.MaxInt32)
		if err != nil {
			return nil, prefixValidation(err, prefix)
		}
		coverURL, err := optionalStringBounds(trackMap, "coverUrl", 0, 2048)
		if err != nil {
			return nil, prefixValidation(err, prefix)
		}
		sourceURL, err := optionalStringBounds(trackMap, "sourceUrl", 0, 2048)
		if err != nil {
			return nil, prefixValidation(err, prefix)
		}
		searchQuery, err := optionalStringBounds(trackMap, "searchQuery", 0, 400)
		if err != nil {
			return nil, prefixValidation(err, prefix)
		}
		input := music.AcquireTrackInput{Title: title, Artist: artist, Year: year}
		if album != nil {
			input.Album = *album
		}
		if albumArtist != nil {
			input.AlbumArtist = *albumArtist
		}
		if trackNumber != nil {
			input.TrackNumber = *trackNumber
		}
		if discNumber != nil {
			input.DiscNumber = *discNumber
		}
		if durationMs != nil {
			input.DurationMs = int64(*durationMs)
		}
		if coverURL != nil {
			input.CoverURL = *coverURL
		}
		if sourceURL != nil {
			input.SourceURL = *sourceURL
		}
		if searchQuery != nil {
			input.SearchQuery = *searchQuery
		}
		out = append(out, input)
	}
	return out, nil
}

func (s *Server) handleMusicAcquisitionCreate(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	sourceURL, err := optionalStringBounds(body, "sourceUrl", 0, 2048)
	if err != nil {
		return err
	}
	sourceKind, err := optionalStringBounds(body, "sourceKind", 0, 64)
	if err != nil {
		return err
	}
	title, err := optionalStringBounds(body, "title", 0, 300)
	if err != nil {
		return err
	}
	root, err := optionalStringBounds(body, "root", 0, 1024)
	if err != nil {
		return err
	}
	format, err := optionalStringBounds(body, "format", 0, 64)
	if err != nil {
		return err
	}
	audioSource, err := optionalEnum(body, "audioSource", []string{"", "automatic", "tidal", "youtube"})
	if err != nil {
		return err
	}
	tracks, err := parseAcquireTracks(body)
	if err != nil {
		return err
	}
	reviewed, err := requiredBool(body, "reviewed")
	if err != nil {
		return err
	}
	if !reviewed {
		return apierr.BadRequest("Queuing a download requires reviewed: true.", nil)
	}
	input := music.AcquireInput{Tracks: tracks, Reviewed: &reviewed}
	if sourceURL != nil {
		input.SourceURL = *sourceURL
	}
	if sourceKind != nil {
		input.SourceKind = *sourceKind
	}
	if title != nil {
		input.Title = *title
	}
	if root != nil {
		input.Root = *root
	}
	if format != nil {
		input.Format = *format
	}
	if audioSource != nil {
		input.AudioSource = *audioSource
	}
	job, err := s.musicSvc.Acquisition.StartAcquisition(r.Context(), input)
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.acquire", Payload: map[string]any{}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
	return nil
}

func (s *Server) handleMusicAcquisitionGet(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.Acquisition.GetAcquisition(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if result == nil {
		return apierr.NotFound("Acquisition job")
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicAcquisitionRetry(w http.ResponseWriter, r *http.Request) error {
	job, err := s.musicSvc.Acquisition.RetryAcquisition(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.acquire", Payload: map[string]any{}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
	return nil
}

func (s *Server) handleMusicAcquisitionAcknowledge(w http.ResponseWriter, r *http.Request) error {
	job, err := s.musicSvc.Acquisition.AcknowledgeAcquisition(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
	return nil
}

func (s *Server) handleMusicAcquisitionTrackRetry(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	sourceURL, err := optionalStringBounds(body, "sourceUrl", 0, 2048)
	if err != nil {
		return err
	}
	reviewed, err := requiredBool(body, "reviewed")
	if err != nil {
		return err
	}
	if !reviewed {
		return apierr.BadRequest("Retrying a track requires reviewed: true.", nil)
	}
	url := ""
	if sourceURL != nil {
		url = *sourceURL
	}
	job, err := s.musicSvc.Acquisition.RetryTrack(r.Context(), r.PathValue("id"), r.PathValue("trackId"), url, &reviewed)
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.acquire", Payload: map[string]any{}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
	return nil
}

func (s *Server) handleMusicAlbumAcquire(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	root, err := optionalStringBounds(body, "root", 0, 1024)
	if err != nil {
		return err
	}
	format, err := optionalStringBounds(body, "format", 0, 64)
	if err != nil {
		return err
	}
	audioSource, err := optionalEnum(body, "audioSource", []string{"", "automatic", "tidal", "youtube"})
	if err != nil {
		return err
	}
	reviewed, err := requiredBool(body, "reviewed")
	if err != nil {
		return err
	}
	if !reviewed {
		return apierr.BadRequest("Queuing an album download requires reviewed: true.", nil)
	}
	input := music.AlbumAcquireInput{Reviewed: &reviewed}
	if root != nil {
		input.Root = *root
	}
	if format != nil {
		input.Format = *format
	}
	if audioSource != nil {
		input.AudioSource = *audioSource
	}
	job, err := s.musicSvc.Acquisition.StartAlbumAcquisition(r.Context(), r.PathValue("id"), input)
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.acquire", Payload: map[string]any{}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
	return nil
}

func (s *Server) handleMusicLinkPreview(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	link, err := requireString(body, "url", 1, 2048)
	if err != nil {
		return err
	}
	preview, err := s.musicSvc.Acquisition.LinkPreview(r.Context(), link)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, preview)
	return nil
}

func (s *Server) handleMusicLinkCreate(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	link, err := requireString(body, "url", 1, 2048)
	if err != nil {
		return err
	}
	indices, err := musicIntArray(body, "trackIndices", 0, 0, 200)
	if err != nil {
		return err
	}
	root, err := optionalStringBounds(body, "root", 0, 1024)
	if err != nil {
		return err
	}
	format, err := optionalStringBounds(body, "format", 0, 64)
	if err != nil {
		return err
	}
	audioSource, err := optionalEnum(body, "audioSource", []string{"", "automatic", "tidal", "youtube"})
	if err != nil {
		return err
	}
	reviewed, err := requiredBool(body, "reviewed")
	if err != nil {
		return err
	}
	if !reviewed {
		return apierr.BadRequest("Creating a link download requires reviewed: true.", nil)
	}
	input := music.LinkAcquisitionInput{URL: link, TrackIndices: indices, Reviewed: &reviewed}
	if root != nil {
		input.Root = *root
	}
	if format != nil {
		input.Format = *format
	}
	if audioSource != nil {
		input.AudioSource = *audioSource
	}
	job, err := s.musicSvc.Acquisition.CreateLinkAcquisition(r.Context(), input)
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.acquire", Payload: map[string]any{}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job})
	return nil
}

func (s *Server) handleMusicCharts(w http.ResponseWriter, r *http.Request) error {
	limit, err := musicQueryInt(r, "limit", 1, 50, 20)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.Acquisition.Charts(r.Context(), limit, musicQueryRefresh(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicMonitorGet(w http.ResponseWriter, r *http.Request) error {
	settings, err := s.musicSvc.Acquisition.MonitorSettings(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": settings})
	return nil
}

func (s *Server) handleMusicMonitorPut(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	enabled, err := optionalBool(body, "enabled")
	if err != nil {
		return err
	}
	intervalHours, err := musicOptionalInt(body, "intervalHours", 1, 168)
	if err != nil {
		return err
	}
	settings, err := s.musicSvc.Acquisition.UpdateMonitorSettings(r.Context(), music.MonitorPatch{Enabled: enabled, IntervalHours: intervalHours})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"settings": settings})
	return nil
}

func (s *Server) handleMusicMonitorRun(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.Acquisition.RunMonitor(r.Context(), true)
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.acquire", Payload: map[string]any{}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicMonitorSourcesList(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.Acquisition.ListMonitorSources(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicMonitorSourceAdd(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	url, err := requireString(body, "url", 1, 2048)
	if err != nil {
		return err
	}
	source, err := s.musicSvc.Acquisition.AddMonitorSource(r.Context(), url)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, source)
	return nil
}

func (s *Server) handleMusicMonitorSourceUpdate(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	enabled, err := requiredBool(body, "enabled")
	if err != nil {
		return err
	}
	source, err := s.musicSvc.Acquisition.UpdateMonitorSource(r.Context(), r.PathValue("id"), &enabled)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, source)
	return nil
}

func (s *Server) handleMusicMonitorSourceDelete(w http.ResponseWriter, r *http.Request) error {
	if err := s.musicSvc.Acquisition.DeleteMonitorSource(r.Context(), r.PathValue("id")); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleMusicScheduleRun(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.Acquisition.RunWanted(r.Context(), true)
	if err != nil {
		return err
	}
	if queued := anyToIntServer(result["queued"]); queued > 0 {
		if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.acquire", Payload: map[string]any{}, Category: "user"}); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func anyToIntServer(value any) int {
	switch v := value.(type) {
	case int:
		return v
	case int64:
		return int(v)
	case float64:
		return int(v)
	default:
		return 0
	}
}

var _ = strings.TrimSpace
