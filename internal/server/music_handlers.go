package server

import (
	"encoding/json"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/music"
)

func (s *Server) registerMusicRoutes() {
	add := func(pattern string, min auth.Role, h apiHandler) {
		s.mux.HandleFunc(pattern, s.musicRoute(min, h))
	}
	add("GET /api/v1/music/roots", auth.RoleReadonly, s.handleMusicRootsList)
	add("POST /api/v1/music/roots", auth.RoleAdmin, s.handleMusicRootsSave)

	add("GET /api/v1/music/metadata/artists", auth.RoleAdmin, s.handleMusicMetadataArtists)
	add("GET /api/v1/music/metadata/albums", auth.RoleAdmin, s.handleMusicMetadataAlbums)

	add("GET /api/v1/music/artists", auth.RoleReadonly, s.handleMusicArtistsList)
	add("POST /api/v1/music/artists", auth.RoleAdmin, s.handleMusicArtistAdd)
	add("POST /api/v1/music/artists/match", auth.RoleAdmin, s.handleMusicArtistsMatch)
	add("GET /api/v1/music/artists/{id}", auth.RoleReadonly, s.handleMusicArtistGet)
	add("DELETE /api/v1/music/artists/{id}", auth.RoleAdmin, s.handleMusicArtistDelete)
	add("GET /api/v1/music/artists/{id}/tracks", auth.RoleReadonly, s.handleMusicArtistTracks)
	add("GET /api/v1/music/artists/{id}/top-tracks", auth.RoleReadonly, s.handleMusicArtistTopTracks)
	add("GET /api/v1/music/artists/{id}/songs", auth.RoleReadonly, s.handleMusicArtistSongs)
	add("GET /api/v1/music/artists/{id}/image", auth.RoleReadonly, s.handleMusicArtistImage)
	add("GET /api/v1/music/artists/{id}/discography", auth.RoleAdmin, s.handleMusicArtistDiscography)
	add("POST /api/v1/music/artists/{id}/albums", auth.RoleAdmin, s.handleMusicArtistAddAlbum)
	add("POST /api/v1/music/artists/{id}/refresh", auth.RoleAdmin, s.handleMusicArtistRefresh)
	add("POST /api/v1/music/albums/{id}/refresh", auth.RoleAdmin, s.handleMusicAlbumRefresh)

	add("GET /api/v1/music/aliases", auth.RoleAdmin, s.handleMusicAliasesList)
	add("POST /api/v1/music/aliases", auth.RoleAdmin, s.handleMusicAliasSave)
	add("DELETE /api/v1/music/aliases/{id}", auth.RoleAdmin, s.handleMusicAliasDelete)

	add("GET /api/v1/music/albums", auth.RoleReadonly, s.handleMusicAlbumsList)
	add("GET /api/v1/music/albums/{id}", auth.RoleReadonly, s.handleMusicAlbumGet)
	add("DELETE /api/v1/music/albums/{id}", auth.RoleAdmin, s.handleMusicAlbumDelete)
	add("GET /api/v1/music/albums/{id}/cover", auth.RoleReadonly, s.handleMusicAlbumCover)

	add("GET /api/v1/music/tracks", auth.RoleReadonly, s.handleMusicTracksList)
	add("GET /api/v1/music/player/tracks", auth.RoleReadonly, s.handleMusicPlayerTracks)
	add("GET /api/v1/music/files", auth.RoleReadonly, s.handleMusicFilesList)
	add("PATCH /api/v1/music/tracks/{id}/rating", auth.RoleAdmin, s.handleMusicTrackRating)

	add("PUT /api/v1/music/import/media-monkey/chunks/{token}", auth.RoleAdmin, s.handleMusicMediaMonkeyChunkPut)
	add("DELETE /api/v1/music/import/media-monkey/chunks/{token}", auth.RoleAdmin, s.handleMusicMediaMonkeyChunkDelete)
	add("POST /api/v1/music/import/media-monkey", auth.RoleAdmin, s.handleMusicMediaMonkeyImport)

	add("GET /api/v1/music/stream-token", auth.RoleReadonly, s.handleMusicStreamToken)
	add("GET /api/v1/music/files/{id}/stream", auth.RoleReadonly, s.handleMusicFileStream)
	add("GET /api/v1/music/files/{id}/export", auth.RoleReadonly, s.handleMusicFileExport)
	add("GET /api/v1/music/files/{id}/stream-info", auth.RoleReadonly, s.handleMusicFileStreamInfo)
	add("DELETE /api/v1/music/files/{id}", auth.RoleAdmin, s.handleMusicFileDelete)

	add("GET /api/v1/music/profiles", auth.RoleReadonly, s.handleMusicProfilesList)
	add("POST /api/v1/music/profiles", auth.RoleAdmin, s.handleMusicProfileCreate)
	add("PUT /api/v1/music/profiles/{key}", auth.RoleAdmin, s.handleMusicProfileUpdate)
	add("DELETE /api/v1/music/profiles/{key}", auth.RoleAdmin, s.handleMusicProfileDelete)

	add("GET /api/v1/music/conversions", auth.RoleReadonly, s.handleMusicConversionsList)
	add("POST /api/v1/music/conversions", auth.RoleAdmin, s.handleMusicConversionCreate)
	add("POST /api/v1/music/conversions/{id}/cancel", auth.RoleAdmin, s.handleMusicConversionCancel)
	add("POST /api/v1/music/conversions/{id}/retry", auth.RoleAdmin, s.handleMusicConversionRetry)
	add("POST /api/v1/music/optimize/preview", auth.RoleAdmin, s.handleMusicOptimizePreview)
	add("POST /api/v1/music/optimize/apply", auth.RoleAdmin, s.handleMusicOptimizeApply)
	add("GET /api/v1/music/cache", auth.RoleAdmin, s.handleMusicCacheGet)
	add("DELETE /api/v1/music/cache", auth.RoleAdmin, s.handleMusicCacheDelete)

	add("GET /api/v1/music/playlists", auth.RoleReadonly, s.handleMusicPlaylistsList)
	add("POST /api/v1/music/playlists", auth.RoleAdmin, s.handleMusicPlaylistCreate)
	add("GET /api/v1/music/playlists/{id}", auth.RoleReadonly, s.handleMusicPlaylistGet)
	add("PUT /api/v1/music/playlists/{id}", auth.RoleAdmin, s.handleMusicPlaylistRename)
	add("DELETE /api/v1/music/playlists/{id}", auth.RoleAdmin, s.handleMusicPlaylistDelete)
	add("POST /api/v1/music/playlists/{id}/tracks", auth.RoleAdmin, s.handleMusicPlaylistAddTrack)
	add("DELETE /api/v1/music/playlists/{id}/tracks", auth.RoleAdmin, s.handleMusicPlaylistRemoveTrack)
	add("PUT /api/v1/music/playlists/{id}/tracks", auth.RoleAdmin, s.handleMusicPlaylistReorder)

	add("GET /api/v1/music/preferences", auth.RoleReadonly, s.handleMusicPreferencesGet)
	add("PUT /api/v1/music/preferences", auth.RoleAdmin, s.handleMusicPreferencesPut)

	add("GET /api/v1/music/tidal/status", auth.RoleAdmin, s.handleMusicTidalStatus)
	add("POST /api/v1/music/tidal/verify", auth.RoleAdmin, s.handleMusicTidalVerify)
	add("GET /api/v1/music/tidal/login", auth.RoleAdmin, s.handleMusicTidalLoginStatus)
	add("POST /api/v1/music/tidal/login", auth.RoleAdmin, s.handleMusicTidalBeginLogin)
	add("POST /api/v1/music/tidal/disconnect", auth.RoleAdmin, s.handleMusicTidalDisconnect)
	add("POST /api/v1/music/tidal/quality", auth.RoleAdmin, s.handleMusicTidalQuality)

	add("GET /api/v1/music/acquisitions", auth.RoleReadonly, s.handleMusicAcquisitionsList)
	add("POST /api/v1/music/acquisitions", auth.RoleAdmin, s.handleMusicAcquisitionCreate)
	add("GET /api/v1/music/acquisitions/{id}", auth.RoleReadonly, s.handleMusicAcquisitionGet)
	add("POST /api/v1/music/acquisitions/{id}/retry", auth.RoleAdmin, s.handleMusicAcquisitionRetry)
	add("POST /api/v1/music/acquisitions/{id}/acknowledge", auth.RoleAdmin, s.handleMusicAcquisitionAcknowledge)
	add("POST /api/v1/music/acquisitions/{id}/tracks/{trackId}/retry", auth.RoleAdmin, s.handleMusicAcquisitionTrackRetry)
	add("POST /api/v1/music/albums/{id}/acquire", auth.RoleAdmin, s.handleMusicAlbumAcquire)
	add("POST /api/v1/music/links/preview", auth.RoleAdmin, s.handleMusicLinkPreview)
	add("POST /api/v1/music/links", auth.RoleAdmin, s.handleMusicLinkCreate)

	add("GET /api/v1/music/charts", auth.RoleAdmin, s.handleMusicCharts)
	add("GET /api/v1/music/monitor", auth.RoleAdmin, s.handleMusicMonitorGet)
	add("PUT /api/v1/music/monitor", auth.RoleAdmin, s.handleMusicMonitorPut)
	add("POST /api/v1/music/monitor/run", auth.RoleAdmin, s.handleMusicMonitorRun)
	add("GET /api/v1/music/monitor/sources", auth.RoleAdmin, s.handleMusicMonitorSourcesList)
	add("POST /api/v1/music/monitor/sources", auth.RoleAdmin, s.handleMusicMonitorSourceAdd)
	add("PUT /api/v1/music/monitor/sources/{id}", auth.RoleAdmin, s.handleMusicMonitorSourceUpdate)
	add("DELETE /api/v1/music/monitor/sources/{id}", auth.RoleAdmin, s.handleMusicMonitorSourceDelete)
	add("POST /api/v1/music/schedule/run", auth.RoleAdmin, s.handleMusicScheduleRun)

	add("GET /api/v1/music/wanted", auth.RoleReadonly, s.handleMusicWanted)
	add("GET /api/v1/music/scans", auth.RoleReadonly, s.handleMusicScansList)
	add("POST /api/v1/music/scans", auth.RoleAdmin, s.handleMusicScanCreate)
	add("GET /api/v1/music/scans/{id}", auth.RoleReadonly, s.handleMusicScanGet)
	add("POST /api/v1/music/scans/{id}/match-all", auth.RoleAdmin, s.handleMusicScanMatchAll)
	add("POST /api/v1/music/scans/{id}/finalize", auth.RoleAdmin, s.handleMusicScanFinalize)
	add("POST /api/v1/music/scans/{id}/discover", auth.RoleAdmin, s.handleMusicScanDiscover)
	add("POST /api/v1/music/scans/{id}/fingerprint", auth.RoleAdmin, s.handleMusicScanFingerprint)
	add("POST /api/v1/music/scans/{id}/register", auth.RoleAdmin, s.handleMusicScanRegister)
	add("POST /api/v1/music/scans/{id}/skip", auth.RoleAdmin, s.handleMusicScanSkip)
	add("POST /api/v1/music/scans/{id}/cancel", auth.RoleAdmin, s.handleMusicScanCancel)
	add("GET /api/v1/music/scans/{id}/corrections", auth.RoleAdmin, s.handleMusicScanCorrectionsSearch)
	add("POST /api/v1/music/scans/{id}/corrections", auth.RoleAdmin, s.handleMusicScanCorrectionsApply)

	add("GET /api/v1/music/acoustid", auth.RoleAdmin, s.handleMusicAcoustidGet)
	add("PUT /api/v1/music/acoustid", auth.RoleAdmin, s.handleMusicAcoustidPut)
	add("DELETE /api/v1/music/acoustid", auth.RoleAdmin, s.handleMusicAcoustidDelete)
	add("GET /api/v1/music/musicbrainz", auth.RoleAdmin, s.handleMusicMusicBrainzGet)
	add("PUT /api/v1/music/musicbrainz", auth.RoleAdmin, s.handleMusicMusicBrainzPut)
	add("DELETE /api/v1/music/musicbrainz", auth.RoleAdmin, s.handleMusicMusicBrainzDelete)

	add("GET /api/v1/music/edits", auth.RoleReadonly, s.handleMusicEditsList)
	add("POST /api/v1/music/edits/preview", auth.RoleAdmin, s.handleMusicEditsPreview)
	add("POST /api/v1/music/edits/apply", auth.RoleAdmin, s.handleMusicEditsApply)
	add("GET /api/v1/music/edits/{id}", auth.RoleReadonly, s.handleMusicEditGet)
	add("POST /api/v1/music/edits/{id}/rollback", auth.RoleAdmin, s.handleMusicEditRollback)

	add("GET /api/v1/music/server", auth.RoleAdmin, s.handleMusicServerGet)
	add("PUT /api/v1/music/server", auth.RoleAdmin, s.handleMusicServerPut)
	add("GET /api/v1/music/server/users", auth.RoleAdmin, s.handleMusicServerUsersList)
	add("POST /api/v1/music/server/users", auth.RoleAdmin, s.handleMusicServerUserCreate)
	add("PUT /api/v1/music/server/users/{id}", auth.RoleAdmin, s.handleMusicServerUserUpdate)
	add("DELETE /api/v1/music/server/users/{id}", auth.RoleAdmin, s.handleMusicServerUserDelete)
	add("POST /api/v1/music/server/users/{id}/password", auth.RoleAdmin, s.handleMusicServerUserPassword)
	add("POST /api/v1/music/server/token", auth.RoleAdmin, s.handleMusicServerTokenGenerate)
	add("DELETE /api/v1/music/server/token", auth.RoleAdmin, s.handleMusicServerTokenDelete)
}

// ── Roots ─────────────────────────────────────────────────────────────────

func (s *Server) handleMusicRootsList(w http.ResponseWriter, r *http.Request) error {
	roots, err := s.musicSvc.EnsureMusicRoots(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"roots": roots})
	return nil
}

var musicRootAbsolutePrefix = regexp.MustCompile(`^[A-Za-z]:[\\/]`)

func (s *Server) handleMusicRootsSave(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	rawPath, err := requireString(body, "path", 1, 1024)
	if err != nil {
		return err
	}
	path := strings.TrimSpace(rawPath)
	if path == "" || (!strings.HasPrefix(path, "/") && !musicRootAbsolutePrefix.MatchString(path)) {
		return apierr.BadRequest("Enter an absolute music folder path.", nil)
	}
	existing, err := s.queryMaps(r.Context(), `SELECT id FROM root_folders WHERE category = 'music' AND path = ?`, path)
	if err != nil {
		return err
	}
	if len(existing) > 0 {
		writeJSON(w, http.StatusOK, map[string]any{"id": existing[0]["id"], "path": path})
		return nil
	}
	id := ids.NewULID()
	if _, err := s.db.Exec(r.Context(), `INSERT INTO root_folders (id, path, category, naming_preset) VALUES (?, ?, 'music', 'music')`, id, path); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"id": id, "path": path})
	return nil
}

func (s *Server) handleMusicMetadataArtists(w http.ResponseWriter, r *http.Request) error {
	queryString, err := queryRequiredString(r, "query")
	if err != nil {
		return err
	}
	if len([]rune(queryString)) > 200 {
		return validationError("query", "Too big: expected string to have <=200 characters")
	}
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.SearchArtists(r.Context(), queryString, page)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicMetadataAlbums(w http.ResponseWriter, r *http.Request) error {
	queryString, err := queryRequiredString(r, "query")
	if err != nil {
		return err
	}
	if len([]rune(queryString)) > 200 {
		return validationError("query", "Too big: expected string to have <=200 characters")
	}
	limit, err := musicQueryInt(r, "limit", 1, 25, 10)
	if err != nil {
		return err
	}
	albums, err := s.musicSvc.SearchMusicBrainzAlbums(r.Context(), queryString, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"albums": albums})
	return nil
}

// ── Artists ───────────────────────────────────────────────────────────────

func (s *Server) handleMusicArtistsList(w http.ResponseWriter, r *http.Request) error {
	query, err := musicQueryOptionalString(r, "query", 0)
	if err != nil {
		return err
	}
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	limit, err := musicQueryInt(r, "limit", 1, 500, 48)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.Catalog.ListArtists(r.Context(), query, page, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicArtistAdd(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	mbid, err := requireString(body, "musicbrainzId", 1, 64)
	if err != nil {
		return err
	}
	monitored, err := optionalBool(body, "monitored")
	if err != nil {
		return err
	}
	result, err := s.musicSvc.AddArtistFromMusicBrainz(r.Context(), mbid, monitored)
	if err != nil {
		return err
	}
	status := http.StatusOK
	if created, _ := result["created"].(bool); created {
		status = http.StatusCreated
	}
	writeJSON(w, status, result)
	return nil
}

func (s *Server) handleMusicArtistsMatch(w http.ResponseWriter, r *http.Request) error {
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.match_artists", Payload: map[string]any{}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"request": "match_artists"})
	return nil
}

func (s *Server) handleMusicArtistGet(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.Catalog.GetArtist(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if result == nil {
		return apierr.NotFound("Artist not found")
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicArtistDelete(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.Catalog.DeleteArtist(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicArtistTracks(w http.ResponseWriter, r *http.Request) error {
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	limit, err := musicQueryInt(r, "limit", 1, 500, 100)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.Catalog.ListTracks(r.Context(), nil, r.PathValue("id"), "", false, page, limit, "")
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func musicQueryRefresh(r *http.Request) bool {
	value := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("refresh")))
	return value == "true" || value == "1"
}

func (s *Server) handleMusicArtistTopTracks(w http.ResponseWriter, r *http.Request) error {
	limit, err := musicQueryInt(r, "limit", 1, 100, 50)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.ArtistDiscovery.TopTracks(r.Context(), r.PathValue("id"), limit, musicQueryRefresh(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicArtistSongs(w http.ResponseWriter, r *http.Request) error {
	queryString, err := queryRequiredString(r, "query")
	if err != nil {
		return err
	}
	if len([]rune(queryString)) > 200 {
		return validationError("query", "Too big: expected string to have <=200 characters")
	}
	limit, err := musicQueryInt(r, "limit", 1, 50, 25)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.ArtistDiscovery.SearchSongs(r.Context(), r.PathValue("id"), queryString, limit, musicQueryRefresh(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicArtistImage(w http.ResponseWriter, r *http.Request) error {
	bytes, err := s.musicSvc.Artwork.GetArtistImage(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if bytes == nil {
		return apierr.NotFound("Artist image not available")
	}
	w.Header().Set("content-type", music.DetectImageType(bytes))
	w.Header().Set("cache-control", "private, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(bytes)
	return nil
}

func (s *Server) handleMusicArtistDiscography(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.ArtistDiscography(r.Context(), r.PathValue("id"), musicQueryRefresh(r))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

var tidalIDPattern = regexp.MustCompile(`^\d{1,20}$`)

func (s *Server) handleMusicArtistAddAlbum(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	mbid, err := optionalStringBounds(body, "musicbrainzId", 1, 64)
	if err != nil {
		return err
	}
	tidalID, err := optionalStringBounds(body, "tidalId", 1, 20)
	if err != nil {
		return err
	}
	if tidalID != nil && !tidalIDPattern.MatchString(*tidalID) {
		return validationError("tidalId", `Invalid string: must match pattern /^\d{1,20}$/`)
	}
	monitored, err := optionalBool(body, "monitored")
	if err != nil {
		return err
	}
	acquire, err := optionalBool(body, "acquire")
	if err != nil {
		return err
	}
	root, err := optionalStringBounds(body, "root", 0, 1024)
	if err != nil {
		return err
	}
	audioSource, err := optionalEnum(body, "audioSource", []string{"", "automatic", "tidal", "youtube"})
	if err != nil {
		return err
	}
	artistID := r.PathValue("id")
	var result map[string]any
	if mbid != nil && *mbid != "" {
		result, err = s.musicSvc.LoadAlbumFromMusicBrainz(r.Context(), artistID, *mbid, monitored)
	} else if tidalID != nil && *tidalID != "" {
		result, err = s.musicSvc.AddAlbumFromTidal(r.Context(), artistID, *tidalID, monitored)
	} else {
		return apierr.BadRequest("Provide a MusicBrainz release group or TIDAL album id.", nil)
	}
	if err != nil {
		return err
	}
	status := http.StatusOK
	if created, _ := result["created"].(bool); created {
		status = http.StatusCreated
	}
	if acquire != nil && *acquire {
		album, ok := result["album"].(music.MusicAlbum)
		if !ok {
			return apierr.New("internal_error", "Internal server error", http.StatusInternalServerError, nil)
		}
		input := music.AlbumAcquireInput{Reviewed: boolPtrServer(true)}
		if root != nil {
			input.Root = *root
		}
		if audioSource != nil {
			input.AudioSource = *audioSource
		}
		job, err := s.musicSvc.Acquisition.StartAlbumAcquisition(r.Context(), album.ID, input)
		if err != nil {
			return err
		}
		if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.acquire", Payload: map[string]any{}, Category: "user"}); err != nil {
			return err
		}
		result["job"] = job
	}
	writeJSON(w, status, result)
	return nil
}

func boolPtrServer(value bool) *bool { return &value }

func (s *Server) handleMusicArtistRefresh(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.RefreshArtistMetadata(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicAlbumRefresh(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.RefreshAlbumMetadata(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

// ── Aliases ───────────────────────────────────────────────────────────────

func (s *Server) handleMusicAliasesList(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.ListAliases(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicAliasSave(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	groupKey, err := requireString(body, "groupKey", 1, 100)
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 200)
	if err != nil {
		return err
	}
	alias, err := s.musicSvc.AddAlias(r.Context(), groupKey, name)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{"alias": alias})
	return nil
}

func (s *Server) handleMusicAliasDelete(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.DeleteAlias(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

// ── Albums ────────────────────────────────────────────────────────────────

func (s *Server) handleMusicAlbumsList(w http.ResponseWriter, r *http.Request) error {
	query, err := musicQueryOptionalString(r, "query", 0)
	if err != nil {
		return err
	}
	artistID, err := musicQueryOptionalString(r, "artistId", 0)
	if err != nil {
		return err
	}
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	limit, err := musicQueryInt(r, "limit", 1, 500, 48)
	if err != nil {
		return err
	}
	sortValue, err := musicQueryEnum(r, "sort", []string{"title", "artist", "newest"})
	if err != nil {
		return err
	}
	artist := ""
	if artistID != nil {
		artist = *artistID
	}
	sortMode := ""
	if sortValue != nil {
		sortMode = *sortValue
	}
	result, err := s.musicSvc.Catalog.ListAlbums(r.Context(), query, artist, page, limit, sortMode)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicAlbumGet(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.Catalog.GetAlbum(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if result == nil {
		return apierr.NotFound("Album not found")
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicAlbumDelete(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.Catalog.DeleteAlbum(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicAlbumCover(w http.ResponseWriter, r *http.Request) error {
	bytes, err := s.musicSvc.Artwork.GetAlbumCover(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if bytes == nil {
		return apierr.NotFound("Cover art not available")
	}
	w.Header().Set("content-type", music.DetectImageType(bytes))
	w.Header().Set("cache-control", "private, max-age=86400")
	w.WriteHeader(http.StatusOK)
	_, _ = w.Write(bytes)
	return nil
}

// ── Tracks / files ────────────────────────────────────────────────────────

func (s *Server) handleMusicTracksList(w http.ResponseWriter, r *http.Request) error {
	query, err := musicQueryOptionalString(r, "query", 0)
	if err != nil {
		return err
	}
	artistID, err := musicQueryOptionalString(r, "artistId", 0)
	if err != nil {
		return err
	}
	albumID, err := musicQueryOptionalString(r, "albumId", 0)
	if err != nil {
		return err
	}
	registered := musicQueryBool(r, "registered")
	sortValue, err := musicQueryEnum(r, "sort", []string{"title", "artist", "album"})
	if err != nil {
		return err
	}
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	limit, err := musicQueryInt(r, "limit", 1, 500, 100)
	if err != nil {
		return err
	}
	artist, album, sortMode := "", "", ""
	if artistID != nil {
		artist = *artistID
	}
	if albumID != nil {
		album = *albumID
	}
	if sortValue != nil {
		sortMode = *sortValue
	}
	result, err := s.musicSvc.Catalog.ListTracks(r.Context(), query, artist, album, registered != nil && *registered, page, limit, sortMode)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicPlayerTracks(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.Catalog.PlayableTracks(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicFilesList(w http.ResponseWriter, r *http.Request) error {
	query, err := musicQueryOptionalString(r, "query", 0)
	if err != nil {
		return err
	}
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	limit, err := musicQueryInt(r, "limit", 1, 500, 100)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.Library.ListFiles(r.Context(), query, "", "", "", page, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicTrackRating(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	rating, err := musicRequiredInt(body, "rating", 0, 100)
	if err != nil {
		return err
	}
	if rating%10 != 0 {
		return validationError("rating", "Invalid number: Must be a multiple of 10")
	}
	result, err := s.musicSvc.Catalog.SetTrackRating(r.Context(), r.PathValue("id"), rating)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

// ── MediaMonkey import ────────────────────────────────────────────────────

const (
	mmdbChunkBytes = 32 * 1024 * 1024
	mmdbMaxBytes   = 512 * 1024 * 1024
	mmdbMaxChunks  = 256
)

var mmdbTokenPattern = regexp.MustCompile(`^[a-zA-Z0-9_-]{8,80}$`)

func mmdbTempPath(configDir, token string) string {
	return filepath.Join(configDir, "tmp", "media-monkey", token+".db")
}

func (s *Server) handleMusicMediaMonkeyChunkPut(w http.ResponseWriter, r *http.Request) error {
	token := r.PathValue("token")
	if !mmdbTokenPattern.MatchString(token) {
		return apierr.BadRequest("Invalid MediaMonkey upload token", nil)
	}
	index, err := musicQueryInt(r, "index", 0, 0, 0)
	if err != nil {
		return err
	}
	if _, present := r.URL.Query()["index"]; !present {
		return validationError("index", "Invalid input: expected number, received undefined")
	}
	if _, present := r.URL.Query()["total"]; !present {
		return validationError("total", "Invalid input: expected number, received undefined")
	}
	total, err := musicQueryInt(r, "total", 1, mmdbMaxChunks, 0)
	if err != nil {
		return err
	}
	if index >= total {
		return apierr.BadRequest("Invalid MediaMonkey upload chunk index", nil)
	}
	dest := mmdbTempPath(s.musicSvc.ConfigDir(), token)
	partial := dest + ".part"
	if err := os.MkdirAll(filepath.Dir(dest), 0o755); err != nil {
		return err
	}
	if index == 0 {
		_ = os.Remove(partial)
	} else if info, err := os.Stat(partial); err != nil || !info.Mode().IsRegular() {
		return apierr.BadRequest("MediaMonkey upload chunk is out of order; restart the upload", nil)
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_APPEND
	if index == 0 {
		flags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}
	file, err := os.OpenFile(partial, flags, 0o644)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(file, io.LimitReader(r.Body, mmdbChunkBytes+1))
	closeErr := file.Close()
	if copyErr != nil || closeErr != nil {
		_ = os.Remove(partial)
		if copyErr != nil {
			return copyErr
		}
		return closeErr
	}
	if written > mmdbChunkBytes {
		_ = os.Remove(partial)
		return apierr.BadRequest("MediaMonkey upload chunk is too large", nil)
	}
	info, err := os.Stat(partial)
	if err != nil {
		_ = os.Remove(partial)
		return err
	}
	if info.Size() > mmdbMaxBytes {
		_ = os.Remove(partial)
		return apierr.BadRequest("MediaMonkey database exceeds the 512 MB limit", nil)
	}
	if index == total-1 {
		if err := os.Rename(partial, dest); err != nil {
			_ = os.Remove(partial)
			return err
		}
		writeJSON(w, http.StatusOK, map[string]any{"ok": true, "size": info.Size(), "complete": true})
		return nil
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "size": info.Size(), "complete": false})
	return nil
}

func (s *Server) handleMusicMediaMonkeyChunkDelete(w http.ResponseWriter, r *http.Request) error {
	token := r.PathValue("token")
	if !mmdbTokenPattern.MatchString(token) {
		return apierr.BadRequest("Invalid MediaMonkey upload token", nil)
	}
	dest := mmdbTempPath(s.musicSvc.ConfigDir(), token)
	_ = os.Remove(dest + ".part")
	_ = os.Remove(dest)
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleMusicMediaMonkeyImport(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	uploadID, err := requireString(body, "uploadId", 0, 0)
	if err != nil {
		return err
	}
	if !mmdbTokenPattern.MatchString(uploadID) {
		return validationError("uploadId", `Invalid string: must match pattern /^[a-zA-Z0-9_-]{8,80}$/`)
	}
	importRatings, err := optionalBoolDefault(body, "importRatings", true)
	if err != nil {
		return err
	}
	importPlaylists, err := optionalBoolDefault(body, "importPlaylists", true)
	if err != nil {
		return err
	}
	file := mmdbTempPath(s.musicSvc.ConfigDir(), uploadID)
	info, err := os.Stat(file)
	if err != nil || !info.Mode().IsRegular() || info.Size() == 0 {
		return apierr.BadRequest("Upload a MediaMonkey MM.db database first", nil)
	}
	defer os.Remove(file)
	importer := &music.MediaMonkeyImporter{DB: s.db}
	result, err := importer.ImportDatabase(r.Context(), file, music.MediaMonkeyImportOptions{ImportRatings: &importRatings, ImportPlaylists: &importPlaylists})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

// ── Streaming ─────────────────────────────────────────────────────────────

func (s *Server) handleMusicStreamToken(w http.ResponseWriter, r *http.Request) error {
	sessionToken := sessionTokenFrom(r)
	if sessionToken == "" {
		return apierr.Unauthorized("Sign in to authorize music playback")
	}
	token, expiresAt, err := createMusicStreamToken(s.secrets, sessionToken, time.Now().UnixMilli(), MusicStreamTokenTTLMs)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"token": token, "expiresAt": expiresAt})
	return nil
}

func (s *Server) handleMusicFileStream(w http.ResponseWriter, r *http.Request) error {
	format, err := musicQueryOptionalString(r, "format", 20)
	if err != nil {
		return err
	}
	maxBitRate, err := musicQueryOptionalInt(r, "maxBitRate", 1, 320)
	if err != nil {
		return err
	}
	timeOffset, err := musicQueryOptionalFloat(r, "timeOffset", 0, 86400)
	if err != nil {
		return err
	}
	compat, err := musicQueryOptionalString(r, "compat", 10)
	if err != nil {
		return err
	}
	if _, err := musicQueryOptionalString(r, "stream_id", 64); err != nil {
		return err
	}
	info, err := s.musicSvc.StreamInfo(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	prefs, err := s.musicSvc.Preferences(r.Context())
	if err != nil {
		return err
	}
	sourceFormat := info.File.Format
	if sourceFormat == "" {
		sourceFormat = strings.TrimPrefix(filepath.Ext(info.AbsolutePath), ".")
	}
	opts := music.StreamRequestOptions{}
	if format != nil {
		opts.Format = *format
	}
	if maxBitRate != nil {
		opts.MaxBitRate = *maxBitRate
	}
	if timeOffset != nil {
		opts.TimeOffset = *timeOffset
	}
	if compat != nil {
		opts.Compat = *compat
	}
	plan, err := s.musicSvc.Streaming.Open(r.Context(), music.StreamSourceInfo{
		FileID: info.File.ID, FileSha256: info.File.Sha256, AbsolutePath: info.AbsolutePath,
		Format: sourceFormat, BitrateKbps: info.File.Bitrate, DurationMs: info.File.DurationMs,
	}, opts, music.StreamPrefs{StreamingQuality: prefs.StreamingQuality, CacheLimitMb: prefs.CacheLimitMb})
	if err != nil {
		return err
	}
	requested := "source"
	if format != nil && *format != "" {
		requested = *format
	}
	delivered := plan.Codec
	if plan.BitrateKbps != 0 {
		delivered = fmt.Sprintf("%s-%d", plan.Codec, plan.BitrateKbps)
	}
	w.Header().Set("x-whydah-requested-format", requested)
	w.Header().Set("x-whydah-delivered-format", delivered)
	w.Header().Set("x-whydah-playback-path", plan.Mode)
	if plan.FilePath != "" {
		stat, err := os.Stat(plan.FilePath)
		if err != nil {
			return err
		}
		return sendAudioFile(w, r, plan.FilePath, plan.ContentType, stat.Size())
	}
	if plan.Stream == nil {
		return fmt.Errorf("Playback plan produced no stream")
	}
	return sendAudioPlan(w, r, plan)
}

func (s *Server) handleMusicFileExport(w http.ResponseWriter, r *http.Request) error {
	profileKey, err := musicQueryOptionalString(r, "profile", 80)
	if err != nil {
		return err
	}
	info, err := s.musicSvc.StreamInfo(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	prefs, err := s.musicSvc.Preferences(r.Context())
	if err != nil {
		return err
	}
	explicit := ""
	if profileKey != nil {
		explicit = *profileKey
	}
	profile, err := s.musicSvc.Profiles.Resolve(r.Context(), explicit, prefs.DownloadProfile)
	if err != nil {
		return err
	}
	originalName := filepath.Base(info.AbsolutePath)
	if profile.Codec == music.CodecOriginal {
		w.Header().Set("content-disposition", `attachment; filename="`+strings.ReplaceAll(originalName, `"`, "")+`"`)
		return sendAudioFile(w, r, info.AbsolutePath, info.ContentType, info.SizeBytes)
	}
	tempDir := filepath.Join(s.musicSvc.ConfigDir(), "tmp")
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		return err
	}
	ext := music.ProfileFileExtension(profile)
	tempPath := filepath.Join(tempDir, fmt.Sprintf("export-%s-%d%s", r.PathValue("id"), time.Now().UnixMilli(), ext))
	if err := s.musicSvc.Streaming.ConvertToFile(r.Context(), info.AbsolutePath, tempPath, profile); err != nil {
		return err
	}
	defer os.Remove(tempPath)
	stat, err := os.Stat(tempPath)
	if err != nil {
		return err
	}
	baseName := strings.TrimSuffix(filepath.Base(info.AbsolutePath), filepath.Ext(info.AbsolutePath))
	filename := strings.ReplaceAll(baseName+" ["+profile.Name+"]"+ext, `"`, "")
	w.Header().Set("content-disposition", `attachment; filename="`+filename+`"`)
	return sendAudioFile(w, r, tempPath, music.ProfileContentType(profile), stat.Size())
}

func (s *Server) handleMusicFileStreamInfo(w http.ResponseWriter, r *http.Request) error {
	info, err := s.musicSvc.StreamInfo(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"fileId": info.File.ID, "format": info.File.Format, "codec": info.File.Format,
		"bitrate": info.File.Bitrate, "sizeBytes": info.SizeBytes, "durationMs": info.File.DurationMs,
		"mode": "direct", "rangeSeekable": true,
	})
	return nil
}

func (s *Server) handleMusicFileDelete(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.DeleteFile(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

// ── Profiles ──────────────────────────────────────────────────────────────

func (s *Server) handleMusicProfilesList(w http.ResponseWriter, r *http.Request) error {
	profiles, err := s.musicSvc.Profiles.List(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"profiles": profiles})
	return nil
}

func parseMusicProfileBody(body map[string]any) (music.CustomProfileInput, error) {
	input := music.CustomProfileInput{}
	name, err := requireString(body, "name", 1, 100)
	if err != nil {
		return input, err
	}
	input.Name = name
	codec, err := requiredBodyEnum(body, "codec", []string{"original", "flac", "mp3", "aac", "opus"})
	if err != nil {
		return input, err
	}
	input.Codec = music.MusicCodec(codec)
	if input.BitrateKbps, err = musicOptionalInt(body, "bitrateKbps", 1, 320); err != nil {
		return input, err
	}
	if input.CompressionLevel, err = musicOptionalInt(body, "compressionLevel", 0, 8); err != nil {
		return input, err
	}
	if input.VBR, err = optionalBool(body, "vbr"); err != nil {
		return input, err
	}
	if input.RequireLossless, err = optionalBool(body, "requireLossless"); err != nil {
		return input, err
	}
	if input.KeepOriginal, err = optionalBool(body, "keepOriginal"); err != nil {
		return input, err
	}
	return input, nil
}

func (s *Server) handleMusicProfileCreate(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	input, err := parseMusicProfileBody(body)
	if err != nil {
		return err
	}
	profile, err := s.musicSvc.Profiles.Create(r.Context(), input, "")
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{"profile": profile})
	return nil
}

func (s *Server) handleMusicProfileUpdate(w http.ResponseWriter, r *http.Request) error {
	existing, err := s.musicSvc.Profiles.Find(r.Context(), r.PathValue("key"))
	if err != nil {
		return err
	}
	if existing == nil || existing.Builtin {
		return apierr.NotFound("Custom music profile")
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	input, err := parseMusicProfileBody(body)
	if err != nil {
		return err
	}
	profile, err := s.musicSvc.Profiles.Create(r.Context(), input, existing.ID)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"profile": profile})
	return nil
}

func (s *Server) handleMusicProfileDelete(w http.ResponseWriter, r *http.Request) error {
	key := r.PathValue("key")
	deleted, id, err := s.musicSvc.Profiles.Remove(r.Context(), key)
	if err != nil {
		return err
	}
	if deleted {
		prefs, err := s.musicSvc.Preferences(r.Context())
		if err == nil && prefs.DownloadProfile == key {
			if _, err := s.musicSvc.UpdatePreferences(r.Context(), map[string]any{"downloadProfile": "original"}); err != nil {
				return err
			}
		}
		if _, err := s.db.Exec(r.Context(), `UPDATE music_albums SET download_profile = NULL WHERE download_profile = ?`, key); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"deleted": deleted, "id": id})
	return nil
}

// ── Conversions ───────────────────────────────────────────────────────────

func (s *Server) handleMusicConversionsList(w http.ResponseWriter, r *http.Request) error {
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	limit, err := musicQueryInt(r, "limit", 1, 500, 100)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.Conversions.ListJobs(r.Context(), page, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicConversionCreate(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	fileID, err := requireString(body, "fileId", 1, 0)
	if err != nil {
		return err
	}
	profile, err := requireString(body, "profile", 1, 0)
	if err != nil {
		return err
	}
	kindValue, err := optionalEnum(body, "kind", []string{"library", "download", "export"})
	if err != nil {
		return err
	}
	kind := "library"
	if kindValue != nil {
		kind = *kindValue
	}
	job, deduplicated, err := s.musicSvc.Conversions.Enqueue(r.Context(), fileID, profile, kind)
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.convert", Payload: map[string]any{}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": job, "deduplicated": deduplicated})
	return nil
}

func (s *Server) handleMusicConversionCancel(w http.ResponseWriter, r *http.Request) error {
	job, err := s.musicSvc.Conversions.Cancel(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
	return nil
}

func (s *Server) handleMusicConversionRetry(w http.ResponseWriter, r *http.Request) error {
	job, err := s.musicSvc.Conversions.Retry(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.convert", Payload: map[string]any{}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"job": job})
	return nil
}

func parseOptimizeInput(body map[string]any) (music.OptimizePreviewInput, error) {
	profile, err := requireString(body, "profile", 1, 0)
	if err != nil {
		return music.OptimizePreviewInput{}, err
	}
	fileIDs, _, err := musicStringArray(body, "fileIds", 0, 500)
	if err != nil {
		return music.OptimizePreviewInput{}, err
	}
	all, err := optionalBool(body, "all")
	if err != nil {
		return music.OptimizePreviewInput{}, err
	}
	input := music.OptimizePreviewInput{ProfileKey: profile, FileIDs: fileIDs}
	if all != nil {
		input.All = *all
	}
	return input, nil
}

func (s *Server) handleMusicOptimizePreview(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	input, err := parseOptimizeInput(body)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.Conversions.OptimizePreview(r.Context(), input)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicOptimizeApply(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	input, err := parseOptimizeInput(body)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.Conversions.OptimizeApply(r.Context(), input)
	if err != nil {
		return err
	}
	if queued, _ := result["queued"].(int); queued > 0 {
		if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.convert", Payload: map[string]any{}, Category: "user"}); err != nil {
			return err
		}
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicCacheGet(w http.ResponseWriter, r *http.Request) error {
	prefs, err := s.musicSvc.Preferences(r.Context())
	if err != nil {
		return err
	}
	stats, err := s.musicSvc.StreamCache.Stats(r.Context(), prefs.CacheLimitMb)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, stats)
	return nil
}

func (s *Server) handleMusicCacheDelete(w http.ResponseWriter, r *http.Request) error {
	if err := s.musicSvc.StreamCache.Clear(r.Context()); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

// ── Playlists ─────────────────────────────────────────────────────────────

func (s *Server) handleMusicPlaylistsList(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.Playlists.List(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicPlaylistCreate(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 100)
	if err != nil {
		return err
	}
	trackID, err := optionalString(body, "trackId")
	if err != nil {
		return err
	}
	track := ""
	if trackID != nil {
		track = *trackID
	}
	playlist, err := s.musicSvc.Playlists.Create(r.Context(), name, track)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusCreated, map[string]any{"playlist": playlist})
	return nil
}

func (s *Server) handleMusicPlaylistGet(w http.ResponseWriter, r *http.Request) error {
	playlist, err := s.musicSvc.Playlists.Get(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if playlist == nil {
		return apierr.NotFound("Playlist")
	}
	writeJSON(w, http.StatusOK, map[string]any{"playlist": playlist})
	return nil
}

func (s *Server) handleMusicPlaylistRename(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	name, err := requireString(body, "name", 1, 100)
	if err != nil {
		return err
	}
	revision, err := musicRequiredInt(body, "revision", 1, math.MaxInt32)
	if err != nil {
		return err
	}
	playlist, err := s.musicSvc.Playlists.Rename(r.Context(), r.PathValue("id"), name, revision)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"playlist": playlist})
	return nil
}

func (s *Server) handleMusicPlaylistDelete(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	revision, err := musicRequiredInt(body, "revision", 1, math.MaxInt32)
	if err != nil {
		return err
	}
	if err := s.musicSvc.Playlists.Delete(r.Context(), r.PathValue("id"), revision); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleMusicPlaylistAddTrack(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	trackID, err := requireString(body, "trackId", 1, 0)
	if err != nil {
		return err
	}
	revision, err := musicRequiredInt(body, "revision", 1, math.MaxInt32)
	if err != nil {
		return err
	}
	playlist, err := s.musicSvc.Playlists.AddTrack(r.Context(), r.PathValue("id"), trackID, revision)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"playlist": playlist})
	return nil
}

func (s *Server) handleMusicPlaylistRemoveTrack(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	trackID, err := requireString(body, "trackId", 1, 0)
	if err != nil {
		return err
	}
	revision, err := musicRequiredInt(body, "revision", 1, math.MaxInt32)
	if err != nil {
		return err
	}
	playlist, err := s.musicSvc.Playlists.RemoveTrack(r.Context(), r.PathValue("id"), trackID, revision)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"playlist": playlist})
	return nil
}

func (s *Server) handleMusicPlaylistReorder(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	trackIDs, _, err := musicStringArray(body, "trackIds", 0, 10_000)
	if err != nil {
		return err
	}
	if _, present := body["trackIds"]; !present {
		return validationError("trackIds", "Invalid input: expected array, received undefined")
	}
	revision, err := musicRequiredInt(body, "revision", 1, math.MaxInt32)
	if err != nil {
		return err
	}
	playlist, err := s.musicSvc.Playlists.Reorder(r.Context(), r.PathValue("id"), trackIDs, revision)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"playlist": playlist})
	return nil
}

// ── Preferences ───────────────────────────────────────────────────────────

func (s *Server) handleMusicPreferencesGet(w http.ResponseWriter, r *http.Request) error {
	prefs, err := s.musicSvc.Preferences(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"preferences": prefs})
	return nil
}

var musicPreferenceKeys = map[string]bool{
	"allowLossless": true, "minBitrate": true, "preferredFormats": true, "downloadProfile": true,
	"streamingQuality": true, "originalRetention": true, "fallbackPolicy": true, "transcodingEnabled": true,
	"cacheLimitMb": true, "maxConversions": true, "downloadSource": true, "tidalQuality": true,
	"defaultRoot": true, "scheduleEnabled": true, "scheduleIntervalHours": true, "scheduleMode": true,
	"monitorEnabled": true, "monitorIntervalHours": true,
}

func parseMusicPreferencesPatch(body map[string]any) (map[string]any, error) {
	patch := map[string]any{}
	for key := range body {
		if !musicPreferenceKeys[key] {
			return nil, validationError("", "Unrecognized key(s) in object: "+key)
		}
	}
	if _, present := body["allowLossless"]; present {
		value, err := optionalBool(body, "allowLossless")
		if err != nil {
			return nil, err
		}
		if value == nil {
			return nil, validationError("allowLossless", "Invalid input: expected boolean, received null")
		}
		patch["allowLossless"] = *value
	}
	intField := func(field string, minValue, maxValue int) error {
		if _, present := body[field]; !present {
			return nil
		}
		raw := body[field]
		if raw == nil {
			return validationError(field, "Invalid input: expected number, received null")
		}
		number, err := numberValue(raw)
		if err != nil {
			return validationError(field, fmt.Sprintf("Invalid input: expected number, received %s", jsonTypeName(raw)))
		}
		if number != math.Trunc(number) {
			return validationError(field, "Invalid input: expected int, received number")
		}
		parsed := int(number)
		if parsed < minValue {
			return validationError(field, fmt.Sprintf("Too small: expected number to be >=%d", minValue))
		}
		if parsed > maxValue {
			return validationError(field, fmt.Sprintf("Too big: expected number to be <=%d", maxValue))
		}
		patch[field] = parsed
		return nil
	}
	if err := intField("minBitrate", 0, 320); err != nil {
		return nil, err
	}
	if _, present := body["preferredFormats"]; present {
		list, _, err := musicStringArray(body, "preferredFormats", 0, 0)
		if err != nil {
			return nil, err
		}
		patch["preferredFormats"] = list
	}
	stringField := func(field string, maxAuth int, allowEmpty bool) error {
		if _, present := body[field]; !present {
			return nil
		}
		value, err := optionalStringBounds(body, field, 0, maxAuth)
		if err != nil {
			return err
		}
		if value == nil {
			return validationError(field, "Invalid input: expected string, received null")
		}
		patch[field] = *value
		return nil
	}
	if err := stringField("downloadProfile", 0, true); err != nil {
		return nil, err
	}
	enumField := func(field string, allowed []string) error {
		if _, present := body[field]; !present {
			return nil
		}
		raw := body[field]
		if raw == nil {
			return validationError(field, "Invalid input: expected string, received null")
		}
		value, err := optionalEnum(body, field, allowed)
		if err != nil {
			return err
		}
		patch[field] = *value
		return nil
	}
	if err := enumField("streamingQuality", []string{"auto", "data-saver", "balanced", "high", "premium", "original"}); err != nil {
		return nil, err
	}
	if err := enumField("originalRetention", []string{"keep", "delete", "ask"}); err != nil {
		return nil, err
	}
	if err := enumField("fallbackPolicy", []string{"best", "skip", "approve"}); err != nil {
		return nil, err
	}
	if _, present := body["transcodingEnabled"]; present {
		value, err := optionalBool(body, "transcodingEnabled")
		if err != nil {
			return nil, err
		}
		if value == nil {
			return nil, validationError("transcodingEnabled", "Invalid input: expected boolean, received null")
		}
		patch["transcodingEnabled"] = *value
	}
	if err := intField("cacheLimitMb", 64, 4096); err != nil {
		return nil, err
	}
	if err := intField("maxConversions", 1, 4); err != nil {
		return nil, err
	}
	if err := enumField("downloadSource", []string{"automatic", "tidal", "youtube"}); err != nil {
		return nil, err
	}
	if err := enumField("tidalQuality", []string{"LOW", "HIGH", "LOSSLESS", "HI_RES_LOSSLESS"}); err != nil {
		return nil, err
	}
	if err := stringField("defaultRoot", 0, true); err != nil {
		return nil, err
	}
	if _, present := body["scheduleEnabled"]; present {
		value, err := optionalBool(body, "scheduleEnabled")
		if err != nil {
			return nil, err
		}
		if value == nil {
			return nil, validationError("scheduleEnabled", "Invalid input: expected boolean, received null")
		}
		patch["scheduleEnabled"] = *value
	}
	if err := intField("scheduleIntervalHours", 1, 168); err != nil {
		return nil, err
	}
	if err := enumField("scheduleMode", []string{"search", "download"}); err != nil {
		return nil, err
	}
	if _, present := body["monitorEnabled"]; present {
		value, err := optionalBool(body, "monitorEnabled")
		if err != nil {
			return nil, err
		}
		if value == nil {
			return nil, validationError("monitorEnabled", "Invalid input: expected boolean, received null")
		}
		patch["monitorEnabled"] = *value
	}
	if err := intField("monitorIntervalHours", 1, 168); err != nil {
		return nil, err
	}
	return patch, nil
}

func (s *Server) handleMusicPreferencesPut(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	patch, err := parseMusicPreferencesPatch(body)
	if err != nil {
		return err
	}
	updated, err := s.musicSvc.UpdatePreferences(r.Context(), patch)
	if err != nil {
		return err
	}
	if quality, ok := patch["tidalQuality"].(string); ok {
		_ = s.musicSvc.Acquisition.SetTidalQuality(r.Context(), quality)
	}
	writeJSON(w, http.StatusOK, map[string]any{"preferences": updated})
	return nil
}

// ── Scans ─────────────────────────────────────────────────────────────────

func (s *Server) handleMusicWanted(w http.ResponseWriter, r *http.Request) error {
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	limit, err := musicQueryInt(r, "limit", 1, 200, 50)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.WantedAlbums(r.Context(), page, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicScansList(w http.ResponseWriter, r *http.Request) error {
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	limit, err := musicQueryInt(r, "limit", 1, 100, 20)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.ListScans(r.Context(), page, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicScanCreate(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	roots, hasRoots, err := musicStringArray(body, "roots", 0, 0)
	if err != nil {
		return err
	}
	rootValue, err := optionalStringBounds(body, "root", 0, 0)
	if err != nil {
		return err
	}
	full, err := optionalBool(body, "full")
	if err != nil {
		return err
	}
	var requested []string
	if hasRoots {
		requested = roots
	} else if rootValue != nil && *rootValue != "" {
		requested = []string{*rootValue}
	}
	isFull := full != nil && *full
	scan, err := s.musicSvc.StartScan(r.Context(), requested, isFull)
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.scan", Payload: map[string]any{"scanId": scan.ID}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"scan": scan})
	return nil
}

func (s *Server) handleMusicScanGet(w http.ResponseWriter, r *http.Request) error {
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	stateValue, err := musicQueryEnum(r, "state", []string{"matched", "unresolved", "registered", "skipped"})
	if err != nil {
		return err
	}
	limit, err := musicQueryInt(r, "limit", 1, 500, 100)
	if err != nil {
		return err
	}
	state := ""
	if stateValue != nil {
		state = *stateValue
	}
	result, err := s.musicSvc.GetScan(r.Context(), r.PathValue("id"), page, state, limit)
	if err != nil {
		return err
	}
	if result == nil {
		return apierr.NotFound("Scan not found")
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicScanMatchAll(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	reviewed, err := requiredBool(body, "reviewed")
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	scan, err := s.musicSvc.RequestScanMatch(r.Context(), id, reviewed)
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.match", Payload: map[string]any{"scanId": id}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"request": "match", "scan": scan})
	return nil
}

func (s *Server) handleMusicScanFinalize(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	reviewed, err := requiredBool(body, "reviewed")
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	scan, err := s.musicSvc.RequestScanFinalize(r.Context(), id, reviewed)
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.finalize", Payload: map[string]any{"scanId": id}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"request": "finalize", "scan": scan})
	return nil
}

func parseReviewedFilesBody(body map[string]any, requireReviewed bool, consentMessage string) ([]string, bool, bool, error) {
	fileIDs, _, err := musicStringArray(body, "fileIds", 0, 0)
	if err != nil {
		return nil, false, false, err
	}
	all, err := optionalBool(body, "all")
	if err != nil {
		return nil, false, false, err
	}
	reviewed := false
	if requireReviewed {
		if _, present := body["reviewed"]; !present {
			return nil, false, false, validationError("reviewed", "Invalid input: expected boolean, received undefined")
		}
		value, err := requiredBool(body, "reviewed")
		if err != nil {
			return nil, false, false, err
		}
		if !value {
			return nil, false, false, apierr.BadRequest(consentMessage, nil)
		}
		reviewed = true
	}
	return fileIDs, all != nil && *all, reviewed, nil
}

func (s *Server) handleMusicScanDiscover(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	fileIDs, all, _, err := parseReviewedFilesBody(body, true, "Discovery requires reviewed: true.")
	if err != nil {
		return err
	}
	result, err := s.musicSvc.DiscoverFiles(r.Context(), r.PathValue("id"), fileIDs, all)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, result)
	return nil
}

func (s *Server) handleMusicScanFingerprint(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	fileIDs, all, _, err := parseReviewedFilesBody(body, true, "Fingerprinting requires reviewed: true.")
	if err != nil {
		return err
	}
	result, err := s.musicSvc.FingerprintSelected(r.Context(), r.PathValue("id"), fileIDs, all)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, result)
	return nil
}

func (s *Server) handleMusicScanRegister(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	fileIDs, _, err := musicStringArray(body, "fileIds", 0, 0)
	if err != nil {
		return err
	}
	reviewed, err := requiredBool(body, "reviewed")
	if err != nil {
		return err
	}
	if !reviewed {
		return apierr.BadRequest("Registration requires reviewed: true.", nil)
	}
	if fileIDs == nil {
		fileIDs = []string{}
	}
	result, err := s.musicSvc.RegisterScanFiles(r.Context(), r.PathValue("id"), fileIDs)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicScanSkip(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	fileID, err := requireString(body, "fileId", 1, 0)
	if err != nil {
		return err
	}
	if err := s.musicSvc.SkipScanFile(r.Context(), r.PathValue("id"), fileID); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true})
	return nil
}

func (s *Server) handleMusicScanCancel(w http.ResponseWriter, r *http.Request) error {
	scan, err := s.musicSvc.CancelScan(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if scan == nil {
		return apierr.NotFound("Scan not found")
	}
	writeJSON(w, http.StatusOK, map[string]any{"scan": scan})
	return nil
}

func (s *Server) handleMusicScanCorrectionsSearch(w http.ResponseWriter, r *http.Request) error {
	queryString, err := queryRequiredString(r, "query")
	if err != nil {
		return err
	}
	if len([]rune(queryString)) > 200 {
		return validationError("query", "Too big: expected string to have <=200 characters")
	}
	limit, err := musicQueryInt(r, "limit", 1, 25, 10)
	if err != nil {
		return err
	}
	albums, err := s.musicSvc.SearchMusicBrainzAlbums(r.Context(), queryString, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"albums": albums})
	return nil
}

func (s *Server) handleMusicScanCorrectionsApply(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	fileIDs, _, err := musicStringArray(body, "fileIds", 1, 0)
	if err != nil {
		return err
	}
	releaseGroup, err := optionalStringBounds(body, "releaseGroupId", 0, 0)
	if err != nil {
		return err
	}
	input := music.CorrectionInput{FileIDs: fileIDs}
	if releaseGroup != nil {
		input.ReleaseGroupID = *releaseGroup
	}
	if rawLocal, present := body["local"]; present && rawLocal != nil {
		localMap, ok := rawLocal.(map[string]any)
		if !ok {
			return validationError("local", fmt.Sprintf("Invalid input: expected object, received %s", jsonTypeName(rawLocal)))
		}
		local := &music.CorrectionLocal{}
		artistName, err := requireString(localMap, "artistName", 1, 0)
		if err != nil {
			return prefixValidation(err, "local")
		}
		local.ArtistName = artistName
		albumTitle, err := requireString(localMap, "albumTitle", 1, 0)
		if err != nil {
			return prefixValidation(err, "local")
		}
		local.AlbumTitle = albumTitle
		year, err := musicOptionalYear(localMap, "year")
		if err != nil {
			return prefixValidation(err, "local")
		}
		local.Year = year
		rawTracks, present := localMap["tracks"]
		if !present {
			return validationError("local.tracks", "Invalid input: expected array, received undefined")
		}
		trackList, ok := rawTracks.([]any)
		if !ok {
			return validationError("local.tracks", fmt.Sprintf("Invalid input: expected array, received %s", jsonTypeName(rawTracks)))
		}
		if len(trackList) < 1 {
			return validationError("local.tracks", "Too small: expected array to have >=1 items")
		}
		for i, item := range trackList {
			trackMap, ok := item.(map[string]any)
			if !ok {
				return validationError(fmt.Sprintf("local.tracks.%d", i), fmt.Sprintf("Invalid input: expected object, received %s", jsonTypeName(item)))
			}
			title, err := requireString(trackMap, "title", 1, 0)
			if err != nil {
				return prefixValidation(err, fmt.Sprintf("local.tracks.%d", i))
			}
			disc, err := musicOptionalInt(trackMap, "disc", 1, math.MaxInt32)
			if err != nil {
				return prefixValidation(err, fmt.Sprintf("local.tracks.%d", i))
			}
			number, err := musicOptionalInt(trackMap, "number", 1, math.MaxInt32)
			if err != nil {
				return prefixValidation(err, fmt.Sprintf("local.tracks.%d", i))
			}
			local.Tracks = append(local.Tracks, music.CorrectionLocalTrack{Title: title, Disc: disc, Number: number})
		}
		input.Local = local
	}
	if _, err := optionalBool(body, "reviewed"); err != nil {
		return err
	}
	result, err := s.musicSvc.ApplyCorrection(r.Context(), r.PathValue("id"), input)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

// ── AcoustID / MusicBrainz ────────────────────────────────────────────────

func (s *Server) handleMusicAcoustidGet(w http.ResponseWriter, r *http.Request) error {
	status, err := s.musicSvc.AcoustidStatus(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (s *Server) handleMusicAcoustidPut(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	apiKey, err := requireString(body, "apiKey", 1, 200)
	if err != nil {
		return err
	}
	if err := s.musicSvc.SaveAcoustidKey(r.Context(), apiKey); err != nil {
		return err
	}
	status, err := s.musicSvc.AcoustidStatus(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (s *Server) handleMusicAcoustidDelete(w http.ResponseWriter, r *http.Request) error {
	if err := s.musicSvc.ClearAcoustidKey(r.Context()); err != nil {
		return err
	}
	status, err := s.musicSvc.AcoustidStatus(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (s *Server) handleMusicMusicBrainzGet(w http.ResponseWriter, r *http.Request) error {
	status, err := s.musicSvc.MusicbrainzStatus(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (s *Server) handleMusicMusicBrainzPut(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	baseURL, err := requireString(body, "baseUrl", 1, 2048)
	if err != nil {
		return err
	}
	if err := s.musicSvc.SaveMusicbrainzBase(r.Context(), baseURL); err != nil {
		return err
	}
	status, err := s.musicSvc.MusicbrainzStatus(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

func (s *Server) handleMusicMusicBrainzDelete(w http.ResponseWriter, r *http.Request) error {
	if err := s.musicSvc.ResetMusicbrainzBase(r.Context()); err != nil {
		return err
	}
	status, err := s.musicSvc.MusicbrainzStatus(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, status)
	return nil
}

// ── Edits ─────────────────────────────────────────────────────────────────

func (s *Server) handleMusicEditsList(w http.ResponseWriter, r *http.Request) error {
	page, err := musicQueryInt(r, "page", 1, 0, 1)
	if err != nil {
		return err
	}
	limit, err := musicQueryInt(r, "limit", 1, 500, 100)
	if err != nil {
		return err
	}
	result, err := s.musicSvc.ListEditJobs(r.Context(), page, limit)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicEditsPreview(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	fileIDs, present, err := musicStringArray(body, "fileIds", 1, 0)
	if err != nil {
		return err
	}
	if !present {
		return validationError("fileIds", "Invalid input: expected array, received undefined")
	}
	overrides, err := parseTagOverrides(body)
	if err != nil {
		return err
	}
	plan, err := s.musicSvc.PreviewEdits(r.Context(), fileIDs, overrides)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, plan)
	return nil
}

func (s *Server) handleMusicEditsApply(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	fileIDs, present, err := musicStringArray(body, "fileIds", 1, 0)
	if err != nil {
		return err
	}
	if !present {
		return validationError("fileIds", "Invalid input: expected array, received undefined")
	}
	planHash, err := requireString(body, "planHash", 1, 0)
	if err != nil {
		return err
	}
	overrides, err := parseTagOverrides(body)
	if err != nil {
		return err
	}
	reviewed, err := requiredBool(body, "reviewed")
	if err != nil {
		return err
	}
	if !reviewed {
		return apierr.BadRequest("Applying edits requires reviewed: true.", nil)
	}
	jobID, err := s.musicSvc.CreateEditJob(r.Context(), fileIDs, planHash, overrides)
	if err != nil {
		return err
	}
	if _, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "music.edit", Payload: map[string]any{"jobId": jobID}, Category: "user"}); err != nil {
		return err
	}
	writeJSON(w, http.StatusAccepted, map[string]any{"job": map[string]any{"id": jobID}})
	return nil
}

func (s *Server) handleMusicEditGet(w http.ResponseWriter, r *http.Request) error {
	result, err := s.musicSvc.GetEditJob(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	if result == nil {
		return apierr.NotFound("Edit job not found")
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleMusicEditRollback(w http.ResponseWriter, r *http.Request) error {
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	reviewed, err := requiredBool(body, "reviewed")
	if err != nil {
		return err
	}
	if !reviewed {
		return apierr.BadRequest("Rollback requires reviewed: true.", nil)
	}
	result, err := s.musicSvc.RollbackEditJob(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

var _ = json.Number("")
