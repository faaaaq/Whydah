package music

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/security/secretbox"
	"github.com/faaaaq/whydah/internal/settings"
)

var audioMIME = map[string]string{
	".flac": "audio/flac", ".mp3": "audio/mpeg", ".m4a": "audio/mp4", ".mp4": "audio/mp4",
	".aac": "audio/aac", ".ogg": "audio/ogg", ".oga": "audio/ogg", ".opus": "audio/ogg",
	".wav": "audio/wav", ".aif": "audio/aiff", ".aiff": "audio/aiff", ".wma": "audio/x-ms-wma",
	".alac": "audio/mp4",
}

// AudioContentType mirrors audioContentType.
func AudioContentType(path string) string {
	if value, ok := audioMIME[strings.ToLower(filepath.Ext(path))]; ok {
		return value
	}
	return "application/octet-stream"
}

// Deps configures a MusicService.
type Deps struct {
	DB          *db.Raw
	Logger      *slog.Logger
	Secrets     *secretbox.Box
	Settings    *settings.Store
	ConfigDir   string
	StorageDir  string
	FFmpegPath  string
	FFprobePath string
	FpcalcPath  string
	YtdlpPath   string
}

// Service mirrors MusicService.
type Service struct {
	Deps            Deps
	Scanner         *Scanner
	Catalog         *MusicCatalog
	Brainz          *MusicBrainzClient
	Library         *MusicLibrary
	Matcher         *MusicMatcher
	Organizer       *Organizer
	Artwork         *ArtworkService
	Acquisition     *AcquisitionService
	Profiles        *ProfileStore
	StreamCache     *StreamCache
	Streaming       *StreamingService
	Conversions     *ConversionService
	Playlists       *PlaylistService
	ArtistDiscovery *ArtistDiscovery
	Discography     *DiscographyService
}

// NewService creates a MusicService and wires all sub-services.
func NewService(deps Deps) *Service {
	logger := deps.Logger
	if logger == nil {
		logger = slog.Default()
	}
	storageDir := deps.StorageDir
	if storageDir == "" {
		storageDir = os.Getenv("WHYDAH_STORAGE_DIR")
	}
	if storageDir == "" {
		storageDir = "/storage"
	}
	deps.StorageDir = storageDir
	if deps.FpcalcPath == "" {
		deps.FpcalcPath = os.Getenv("WHYDAH_FPCALC_PATH")
	}
	if deps.YtdlpPath == "" {
		deps.YtdlpPath = os.Getenv("WHYDAH_YTDLP_PATH")
	}
	s := &Service{Deps: deps}
	s.Scanner = NewScanner(logger, deps.FFprobePath)
	s.Catalog = NewMusicCatalog(deps.DB, logger)
	s.Brainz = NewMusicBrainzClient(deps.DB, logger)
	s.Library = NewMusicLibrary(deps.DB, logger)
	s.Matcher = NewMusicMatcher(deps.DB, s.Catalog, s.Brainz, logger)
	s.Organizer = NewOrganizer(deps.DB, s.Library, logger, deps.FFmpegPath, deps.FFprobePath)
	s.Artwork = NewArtworkService(deps.DB, deps.ConfigDir, logger, deps.FFmpegPath)
	s.Profiles = NewProfileStore(deps.DB)
	s.StreamCache = NewStreamCache(deps.DB, logger, storageDir, deps.FFmpegPath)
	s.Streaming = NewStreamingService(logger, s.StreamCache, deps.FFmpegPath)
	s.Acquisition = NewAcquisitionService(AcquisitionDeps{
		DB: deps.DB, Logger: logger, Secrets: deps.Secrets, Settings: deps.Settings, Catalog: s.Catalog, Library: s.Library,
		StorageDir: storageDir, FFmpegPath: deps.FFmpegPath, FFprobePath: deps.FFprobePath, YtdlpPath: deps.YtdlpPath,
		GetIntegration:    func(ctx context.Context, kind string) (any, error) { return s.GetIntegration(ctx, kind) },
		SaveIntegration:   func(ctx context.Context, kind string, value any) error { return s.SaveIntegration(ctx, kind, value) },
		DeleteIntegration: func(ctx context.Context, kind string) error { return s.DeleteIntegration(ctx, kind) },
		EnsureMusicRoots:  func(ctx context.Context) ([]MusicRoot, error) { return s.EnsureMusicRoots(ctx) },
		WantedAlbums: func(ctx context.Context, page, limit int) (map[string]any, error) {
			return s.WantedAlbums(ctx, page, limit)
		},
		ProfileForImport: s.profileForImport,
		ConvertForImport: func(ctx context.Context, sourcePath, destinationPath string, profile MusicQualityProfile) error {
			return s.Streaming.ConvertToFile(ctx, sourcePath, destinationPath, profile)
		},
	})
	s.Conversions = NewConversionService(deps.DB, logger, s.Library, s.Profiles, s.Streaming, deps.Settings, deps.FFprobePath, deps.FFmpegPath)
	s.Playlists = NewPlaylistService(deps.DB)
	var searchTidal func(ctx context.Context, query string, limit int) ([]TidalTrackSearchItem, error)
	if os.Getenv("WHYDAH_TIDAL_PROVIDER") == "" {
		searchTidal = func(ctx context.Context, query string, limit int) ([]TidalTrackSearchItem, error) {
			return s.Acquisition.TidalSearchTrackDetails(ctx, query, limit)
		}
	}
	s.ArtistDiscovery = &ArtistDiscovery{DB: deps.DB, Logger: logger, SearchTidalTracks: searchTidal}
	var tidalAccess TidalDiscographyAccess
	if os.Getenv("WHYDAH_TIDAL_PROVIDER") == "" {
		tidalAccess = s.Acquisition.DiscographyAccess()
	}
	s.Discography = &DiscographyService{DB: deps.DB, Catalog: s.Catalog, Brainz: s.Brainz, Tidal: tidalAccess, Logger: logger}
	return s
}

func (s *Service) profileForImport(ctx context.Context, format string, albumID string) (*MusicQualityProfile, error) {
	if s.Deps.Settings == nil {
		return nil, nil
	}
	prefs, err := s.Deps.Settings.Load(ctx, false)
	if err != nil {
		return nil, err
	}
	albumOverride := ""
	if albumID != "" {
		row, err := queryMapOne(ctx, s.Deps.DB, `SELECT download_profile FROM music_albums WHERE id = ?`, albumID)
		if err != nil {
			return nil, err
		}
		if row != nil {
			albumOverride = valString(row, "download_profile")
		}
	}
	legacy := map[string]string{"mp3": "mp3-maximum", "flac": "lossless-archive", "m4a": "aac-high", "opus": "opus-maximum", "source": "original"}
	explicit := ""
	if format != "" {
		if mapped, ok := legacy[format]; ok {
			explicit = mapped
		} else {
			explicit = format
		}
	}
	if explicit == "" {
		explicit = albumOverride
	}
	profile, err := s.Profiles.Resolve(ctx, explicit, prefs.Music.DownloadProfile)
	if err != nil {
		return nil, err
	}
	return &profile, nil
}

// ConfigDir mirrors configDir getter.
func (s *Service) ConfigDir() string { return s.Deps.ConfigDir }

// Init mirrors MusicService.init.
func (s *Service) Init(ctx context.Context) error {
	s.StreamCache.Prune(ctx)
	saved, err := s.GetIntegration(ctx, "musicbrainz")
	if err != nil {
		if s.Deps.Logger != nil {
			s.Deps.Logger.Warn("could not load musicbrainz base URL", "err", err)
		}
		return nil
	}
	base := ""
	if saved != nil {
		switch value := saved.(type) {
		case string:
			base = value
		case map[string]any:
			base = valString(value, "baseUrl")
		}
	}
	if base != "" {
		if err := s.Brainz.SetBase(base); err != nil {
			_ = s.Brainz.SetBase("")
		}
	} else {
		_ = s.Brainz.SetBase("")
	}
	return nil
}

// GetIntegration mirrors getIntegration.
func (s *Service) GetIntegration(ctx context.Context, kind string) (any, error) {
	if s.Deps.Secrets == nil {
		return nil, nil
	}
	row, err := queryMapOne(ctx, s.Deps.DB, `SELECT settings_enc FROM music_integrations WHERE kind = ?`, kind)
	if err != nil {
		return nil, nil
	}
	if row == nil {
		return nil, nil
	}
	raw, ok := row["settings_enc"]
	if !ok || raw == nil {
		return nil, nil
	}
	enc := anyToString(raw)
	if enc == "" {
		return nil, nil
	}
	var value any
	if err := s.Deps.Secrets.DecryptJSON(enc, &value); err != nil {
		return nil, nil
	}
	return value, nil
}

// SaveIntegration mirrors saveIntegration.
func (s *Service) SaveIntegration(ctx context.Context, kind string, value any) error {
	if s.Deps.Secrets == nil {
		return nil
	}
	enc, err := s.Deps.Secrets.EncryptJSON(value)
	if err != nil {
		return err
	}
	_, err = s.Deps.DB.Exec(ctx,
		`INSERT INTO music_integrations (kind, settings_enc, updated_at) VALUES (?, ?, ?)
		 ON CONFLICT(kind) DO UPDATE SET settings_enc = excluded.settings_enc, updated_at = excluded.updated_at`,
		kind, enc, nowMs())
	return err
}

// DeleteIntegration mirrors deleteIntegration.
func (s *Service) DeleteIntegration(ctx context.Context, kind string) error {
	_, err := s.Deps.DB.Exec(ctx, `DELETE FROM music_integrations WHERE kind = ?`, kind)
	return err
}

// EnsureMusicRoots mirrors ensureMusicRoots.
func (s *Service) EnsureMusicRoots(ctx context.Context) ([]MusicRoot, error) {
	rows, err := queryMaps(ctx, s.Deps.DB, `SELECT id, path FROM root_folders WHERE category = 'music' ORDER BY path ASC`)
	if err != nil {
		return nil, err
	}
	if len(rows) > 0 {
		out := make([]MusicRoot, 0, len(rows))
		for _, row := range rows {
			out = append(out, MusicRoot{ID: valString(row, "id"), Path: valString(row, "path")})
		}
		return out, nil
	}
	path := filepath.Join(s.Deps.StorageDir, "Music")
	id := ids.NewULID()
	if _, err := s.Deps.DB.Exec(ctx, `INSERT INTO root_folders (id, path, category, naming_preset) VALUES (?, ?, 'music', 'music')`, id, path); err != nil {
		return nil, err
	}
	return []MusicRoot{{ID: id, Path: path}}, nil
}

// Preferences mirrors preferences.
func (s *Service) Preferences(ctx context.Context) (settings.Music, error) {
	if s.Deps.Settings == nil {
		return settings.Music{}, nil
	}
	loaded, err := s.Deps.Settings.Load(ctx, false)
	if err != nil {
		return settings.Music{}, err
	}
	return loaded.Music, nil
}

// UpdatePreferences mirrors updatePreferences.
func (s *Service) UpdatePreferences(ctx context.Context, patch map[string]any) (settings.Music, error) {
	if s.Deps.Settings == nil {
		return settings.Music{}, nil
	}
	updated, err := s.Deps.Settings.Update(ctx, map[string]any{"music": patch})
	if err != nil {
		return settings.Music{}, err
	}
	return updated.Music, nil
}

// FpcalcAvailable mirrors fpcalcAvailable.
func (s *Service) FpcalcAvailable(ctx context.Context) bool {
	bin := resolveToolPath(s.Deps.FpcalcPath, "WHYDAH_FPCALC_PATH", "", "fpcalc")
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	return exec.CommandContext(runCtx, bin, "-version").Run() == nil
}

// AcoustidStatus mirrors AcoustidStatus shape.
type AcoustidStatus struct {
	Configured           bool   `json:"configured"`
	UpdatedAt            int64  `json:"updatedAt"`
	FingerprintAvailable bool   `json:"fingerprintAvailable"`
	Message              string `json:"message"`
}

// AcoustidStatus mirrors acoustidStatus.
func (s *Service) AcoustidStatus(ctx context.Context) (AcoustidStatus, error) {
	saved, err := s.GetIntegration(ctx, "acoustid")
	if err != nil {
		return AcoustidStatus{}, err
	}
	apiKey := ""
	updatedAt := int64(0)
	if value, ok := saved.(map[string]any); ok {
		apiKey = valString(value, "apiKey")
		updatedAt = anyInt64(value["updatedAt"])
	}
	configured := apiKey != ""
	available := s.FpcalcAvailable(ctx)
	message := "Save an AcoustID application key to enable audio fingerprint matching."
	if configured {
		if available {
			message = "AcoustID and fpcalc are ready."
		} else {
			message = "The AcoustID key is saved, but fpcalc (Chromaprint) is not installed on the server."
		}
	}
	if !configured {
		updatedAt = 0
	}
	return AcoustidStatus{Configured: configured, UpdatedAt: updatedAt, FingerprintAvailable: available, Message: message}, nil
}

// SaveAcoustidKey mirrors saveAcoustidKey.
func (s *Service) SaveAcoustidKey(ctx context.Context, apiKey string) error {
	trimmed := strings.TrimSpace(apiKey)
	if trimmed == "" || len(trimmed) > 200 || strings.ContainsAny(trimmed, "\r\n") {
		return apierr.New("music_acoustid_invalid", "Enter a valid AcoustID application key.", http.StatusBadRequest, nil)
	}
	return s.SaveIntegration(ctx, "acoustid", map[string]any{"apiKey": trimmed, "updatedAt": nowMs()})
}

// ClearAcoustidKey mirrors clearAcoustidKey.
func (s *Service) ClearAcoustidKey(ctx context.Context) error {
	return s.DeleteIntegration(ctx, "acoustid")
}

// MusicbrainzStatus mirrors musicbrainzStatus.
func (s *Service) MusicbrainzStatus(ctx context.Context) (MbStatus, error) {
	return s.Brainz.Status(ctx)
}

// SaveMusicbrainzBase mirrors saveMusicbrainzBase.
func (s *Service) SaveMusicbrainzBase(ctx context.Context, raw string) error {
	normalized, err := NormalizeMusicBrainzBaseURL(raw)
	if err != nil {
		message := err.Error()
		if mbErr, ok := err.(*MusicBrainzError); ok {
			message = mbErr.Message
		}
		return apierr.New("musicbrainz_invalid_url", message, http.StatusBadRequest, nil)
	}
	if err := s.SaveIntegration(ctx, "musicbrainz", normalized); err != nil {
		return err
	}
	return s.Brainz.SetBase(normalized)
}

// ResetMusicbrainzBase mirrors resetMusicbrainzBase.
func (s *Service) ResetMusicbrainzBase(ctx context.Context) error {
	if err := s.DeleteIntegration(ctx, "musicbrainz"); err != nil {
		return err
	}
	return s.Brainz.SetBase("")
}

// ListAliases mirrors listAliases.
func (s *Service) ListAliases(ctx context.Context) (map[string]any, error) {
	rows, err := queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_artist_aliases ORDER BY group_key ASC, name ASC`)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, map[string]any{
			"id": valString(row, "id"), "groupKey": valString(row, "group_key"),
			"name": valString(row, "name"), "normalized": valString(row, "normalized"),
		})
	}
	return map[string]any{"items": items, "total": len(rows)}, nil
}

// AddAlias mirrors addAlias.
func (s *Service) AddAlias(ctx context.Context, groupKey, name string) (map[string]any, error) {
	group := strings.ToLower(strings.TrimSpace(groupKey))
	display := strings.TrimSpace(name)
	if group == "" || len([]rune(group)) > 100 || display == "" || len([]rune(display)) > 200 {
		return nil, apierr.New("music_alias_invalid", "Enter an alias group and artist name.", http.StatusBadRequest, nil)
	}
	normalized := NormalizeMatchName(display)
	if normalized == "" {
		return nil, apierr.New("music_alias_invalid", "That alias has no comparable name.", http.StatusBadRequest, nil)
	}
	existing, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_artist_aliases WHERE normalized = ?`, normalized)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return nil, apierr.New("music_alias_exists", `"`+display+`" is already in the alias group "`+valString(existing, "group_key")+`".`, http.StatusConflict, nil)
	}
	id := ids.NewULID()
	if _, err := s.Deps.DB.Exec(ctx, `INSERT INTO music_artist_aliases (id, group_key, name, normalized, created_at) VALUES (?, ?, ?, ?, ?)`, id, group, display, normalized, nowMs()); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "groupKey": group, "name": display, "normalized": normalized}, nil
}

// DeleteAlias mirrors deleteAlias.
func (s *Service) DeleteAlias(ctx context.Context, id string) (map[string]any, error) {
	existing, err := queryMapOne(ctx, s.Deps.DB, `SELECT id FROM music_artist_aliases WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if existing == nil {
		return map[string]any{"deleted": false}, nil
	}
	if _, err := s.Deps.DB.Exec(ctx, `DELETE FROM music_artist_aliases WHERE id = ?`, id); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true}, nil
}

// RefreshArtistMetadata mirrors refreshArtistMetadata.
func (s *Service) RefreshArtistMetadata(ctx context.Context, artistID string) (map[string]any, error) {
	row, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_artists WHERE id = ?`, artistID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apierr.New("music_artist_not_found", "Artist not found", http.StatusNotFound, nil)
	}
	mbid := valString(row, "musicbrainz_id")
	if !uuidLikePattern.MatchString(mbid) {
		matched, err := s.Matcher.MatchLocalArtist(ctx, artistID)
		if err != nil {
			var mbErr *MusicBrainzError
			if errors.As(err, &mbErr) {
				return map[string]any{"updated": false, "albumsUpdated": 0, "message": mbErr.Message}, nil
			}
			return nil, err
		}
		return map[string]any{"updated": matched.Matched, "albumsUpdated": matched.AlbumsLinked, "message": matched.Message}, nil
	}
	mb, err := s.Brainz.GetArtist(ctx, mbid)
	if err != nil {
		var mbErr *MusicBrainzError
		if errors.As(err, &mbErr) {
			return map[string]any{"updated": false, "albumsUpdated": 0, "message": mbErr.Message}, nil
		}
		return nil, err
	}
	if mb == nil {
		return nil, apierr.New("music_artist_not_found", "MusicBrainz does not know this artist.", http.StatusNotFound, nil)
	}
	sortName := mb.SortName
	if sortName == "" {
		sortName = mb.Name
	}
	if _, err := s.Deps.DB.Exec(ctx,
		`UPDATE music_artists SET name = ?, sort_name = ?, disambiguation = ?, country = ?, artist_type = ?, overview = ?, updated_at = ? WHERE id = ?`,
		mb.Name, sortName, mb.Disambiguation, mb.Country, mb.Type, mb.Overview, nowMs(), artistID); err != nil {
		return nil, err
	}
	releases, err := s.Brainz.GetArtistReleaseGroups(ctx, mbid)
	if err != nil {
		var mbErr *MusicBrainzError
		if errors.As(err, &mbErr) {
			return map[string]any{"updated": false, "albumsUpdated": 0, "message": mbErr.Message}, nil
		}
		return nil, err
	}
	byID := map[string]MbAlbum{}
	for _, release := range releases {
		byID[release.MusicBrainzID] = release
	}
	albums, err := queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_albums WHERE artist_id = ?`, artistID)
	if err != nil {
		return nil, err
	}
	albumsUpdated := 0
	for _, album := range albums {
		release, ok := byID[valString(album, "musicbrainz_id")]
		if !ok {
			continue
		}
		if _, err := s.Deps.DB.Exec(ctx,
			`UPDATE music_albums SET title = ?, primary_type = ?, secondary_types = ?, year = ?, release_date = ?, cover_url = COALESCE(NULLIF(cover_url, ''), ?), updated_at = ? WHERE id = ?`,
			release.Title, release.PrimaryType, release.SecondaryTypes, release.Year, release.ReleaseDate, release.CoverURL, nowMs(), valString(album, "id")); err != nil {
			return nil, err
		}
		albumsUpdated++
	}
	return map[string]any{"updated": true, "albumsUpdated": albumsUpdated, "message": fmt.Sprintf("Refreshed %s and %d catalog album(s).", mb.Name, albumsUpdated)}, nil
}

// MatchLocalArtists mirrors matchLocalArtists.
func (s *Service) MatchLocalArtists(ctx context.Context, onProgress func(int)) (map[string]any, error) {
	rows, err := queryMaps(ctx, s.Deps.DB, `SELECT id FROM music_artists WHERE musicbrainz_id LIKE 'local-artist:%' ORDER BY lower(name) ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	checked, matched, albumsLinked := 0, 0, 0
	warnings := []string{}
	for _, row := range rows {
		result, err := s.Matcher.MatchLocalArtist(ctx, valString(row, "id"))
		if err == nil {
			if result.Matched {
				matched++
				albumsLinked += result.AlbumsLinked
			}
		} else {
			var mbErr *MusicBrainzError
			if errors.As(err, &mbErr) && (mbErr.Code == "music_rate_limited" || mbErr.Code == "musicbrainz_unavailable") {
				warnings = append(warnings, mbErr.Message)
				break
			}
			if s.Deps.Logger != nil {
				s.Deps.Logger.Warn("local artist MusicBrainz matching failed", "err", err, "artistId", valString(row, "id"))
			}
		}
		checked++
		if checked%5 == 0 && onProgress != nil {
			onProgress(checked)
		}
	}
	remaining := len(rows) - checked
	if remaining < 0 {
		remaining = 0
	}
	message := ""
	if len(warnings) > 0 {
		message = fmt.Sprintf("Matched %d of %d checked local artists; %d remaining. %s", matched, checked, remaining, warnings[0])
	} else {
		word := "s"
		if len(rows) == 1 {
			word = ""
		}
		albumWord := "s"
		if albumsLinked == 1 {
			albumWord = ""
		}
		message = fmt.Sprintf("Matched %d of %d local artist%s to MusicBrainz; linked %d catalog album%s.", matched, len(rows), word, albumsLinked, albumWord)
	}
	return map[string]any{
		"checked": checked, "matched": matched, "albumsLinked": albumsLinked, "remaining": remaining,
		"warnings": warnings, "message": message,
	}, nil
}

// RefreshAlbumMetadata mirrors refreshAlbumMetadata.
func (s *Service) RefreshAlbumMetadata(ctx context.Context, albumID string) (map[string]any, error) {
	row, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_albums WHERE id = ?`, albumID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apierr.New("music_album_not_found", "Album not found", http.StatusNotFound, nil)
	}
	mbid := valString(row, "musicbrainz_id")
	if !uuidLikePattern.MatchString(mbid) {
		return map[string]any{"updated": false, "tracksLoaded": 0, "message": "This album has a local tag-derived identity, not a MusicBrainz ID."}, nil
	}
	detail, err := s.Brainz.GetReleaseGroup(ctx, mbid)
	if err != nil {
		return nil, err
	}
	if detail == nil {
		return nil, apierr.New("music_album_not_found", "MusicBrainz does not know this release group.", http.StatusNotFound, nil)
	}
	if _, err := s.Deps.DB.Exec(ctx,
		`UPDATE music_albums SET title = ?, primary_type = ?, secondary_types = ?, year = ?, release_date = ?, cover_url = COALESCE(NULLIF(cover_url, ''), ?), updated_at = ? WHERE id = ?`,
		detail.Album.Title, detail.Album.PrimaryType, detail.Album.SecondaryTypes, detail.Album.Year, detail.Album.ReleaseDate, detail.Album.CoverURL, nowMs(), albumID); err != nil {
		return nil, err
	}
	tracks, err := s.Brainz.GetReleaseGroupTracks(ctx, mbid)
	if err != nil {
		return nil, err
	}
	tracksLoaded := 0
	if len(tracks) > 0 {
		if err := s.Catalog.ReplaceTracks(ctx, albumID, tracks); err != nil {
			return nil, err
		}
		tracksLoaded = len(tracks)
	}
	message := "Refreshed " + detail.Album.Title
	if tracksLoaded > 0 {
		message += fmt.Sprintf(" and loaded %d tracks", tracksLoaded)
	}
	message += "."
	return map[string]any{"updated": true, "tracksLoaded": tracksLoaded, "message": message}, nil
}

// SearchArtists mirrors searchArtists.
func (s *Service) SearchArtists(ctx context.Context, query string, page int) (SearchArtistsResult, error) {
	return s.Brainz.SearchArtists(ctx, query, page, 25)
}

// AddArtistFromMusicBrainz mirrors addArtistFromMusicBrainz.
func (s *Service) AddArtistFromMusicBrainz(ctx context.Context, mbid string, monitored *bool) (map[string]any, error) {
	mb, err := s.Brainz.GetArtist(ctx, mbid)
	if err != nil {
		return nil, err
	}
	if mb == nil {
		return nil, apierr.New("music_artist_not_found", "MusicBrainz does not know that artist.", http.StatusNotFound, nil)
	}
	artist, created, err := s.Catalog.AddArtistFromMusicBrainz(ctx, *mb, monitored)
	if err != nil {
		return nil, err
	}
	return map[string]any{"artist": artist, "created": created}, nil
}

// LoadAlbumFromMusicBrainz mirrors loadAlbumFromMusicBrainz.
func (s *Service) LoadAlbumFromMusicBrainz(ctx context.Context, artistID, releaseGroupID string, monitored *bool) (map[string]any, error) {
	artistRow, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_artists WHERE id = ?`, artistID)
	if err != nil {
		return nil, err
	}
	if artistRow == nil {
		return nil, apierr.New("music_artist_not_found", "Artist not found", http.StatusNotFound, nil)
	}
	result, err := s.Brainz.GetReleaseGroup(ctx, releaseGroupID)
	if err != nil {
		return nil, err
	}
	if result == nil {
		return nil, apierr.New("music_album_not_found", "MusicBrainz does not know that release group.", http.StatusNotFound, nil)
	}
	tracks, err := s.Brainz.GetReleaseGroupTracks(ctx, releaseGroupID)
	if err != nil {
		return nil, err
	}
	album, created, err := s.Catalog.AddAlbumFromMusicBrainz(ctx, mapArtist(artistRow), result.Album, tracks, monitored)
	if err != nil {
		return nil, err
	}
	return map[string]any{"album": album, "created": created}, nil
}

// ArtistDiscography mirrors artistDiscography.
func (s *Service) ArtistDiscography(ctx context.Context, artistID string, force ...bool) (DiscographyResult, error) {
	return s.Discography.List(ctx, artistID, force...)
}

// AddAlbumFromTidal mirrors addAlbumFromTidal.
func (s *Service) AddAlbumFromTidal(ctx context.Context, artistID, tidalID string, monitored *bool) (map[string]any, error) {
	row, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_artists WHERE id = ?`, artistID)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apierr.New("music_artist_not_found", "Artist not found", http.StatusNotFound, nil)
	}
	detail, err := s.Acquisition.TidalAlbum(ctx, tidalID)
	if err != nil {
		return nil, apierr.New("music_tidal_error", err.Error(), http.StatusBadGateway, nil)
	}
	tracks := make([]TidalTrackInput, 0, len(detail.Tracks))
	for _, track := range detail.Tracks {
		tracks = append(tracks, TidalTrackInput{TidalID: track.TidalID, Title: track.Title, Disc: track.Disc, Number: track.Number, DurationMs: track.DurationMs})
	}
	input := TidalAlbumInput{TidalID: detail.Album.TidalID, Title: detail.Album.Title, PrimaryType: detail.Album.PrimaryType, Year: detail.Album.Year, ReleaseDate: detail.Album.ReleaseDate, CoverURL: detail.Album.CoverURL}
	album, created, loaded, linked, err := s.Catalog.AddAlbumFromTidal(ctx, mapArtist(row), input, tracks, monitored)
	if err != nil {
		return nil, err
	}
	return map[string]any{"album": album, "created": created, "tracksLoaded": loaded, "tracksLinked": linked}, nil
}

// StartScan mirrors startScan.
func (s *Service) StartScan(ctx context.Context, requestedRoots []string, full bool) (ScanRow, error) {
	configured, err := s.EnsureMusicRoots(ctx)
	if err != nil {
		return ScanRow{}, err
	}
	roots := []string{}
	if len(requestedRoots) > 0 {
		byPath := map[string]MusicRoot{}
		byID := map[string]MusicRoot{}
		for _, root := range configured {
			byPath[root.Path] = root
			byID[root.ID] = root
		}
		for _, requested := range requestedRoots {
			hit, ok := byPath[requested]
			if !ok {
				hit, ok = byID[requested]
			}
			if !ok {
				return ScanRow{}, apierr.New("music_root_invalid", "Not a configured music root: "+requested, http.StatusBadRequest, nil)
			}
			found := false
			for _, existing := range roots {
				if existing == hit.Path {
					found = true
					break
				}
			}
			if !found {
				roots = append(roots, hit.Path)
			}
		}
	} else {
		for _, root := range configured {
			roots = append(roots, root.Path)
		}
	}
	if len(roots) == 0 {
		return ScanRow{}, apierr.New("music_root_invalid", "No music roots are configured.", http.StatusBadRequest, nil)
	}
	id := ids.NewULID()
	now := nowMs()
	rootsJSON, _ := json.Marshal(roots)
	if _, err := s.Deps.DB.Exec(ctx,
		`INSERT INTO music_scans (id, roots, state, full_scan, phase, message, request, requested_at, created_at, updated_at)
		 VALUES (?, ?, 'scanning', ?, 'scanning', '', '', ?, ?, ?)`,
		id, string(rootsJSON), boolToInt(full), now, now, now); err != nil {
		return ScanRow{}, err
	}
	row, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_scans WHERE id = ?`, id)
	if err != nil || row == nil {
		return ScanRow{}, err
	}
	return mapScanRow(row), nil
}

func boolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// ListScans mirrors listScans.
func (s *Service) ListScans(ctx context.Context, page, limit int) (map[string]any, error) {
	if limit < 1 {
		limit = 20
	}
	if limit > 100 {
		limit = 100
	}
	if page < 1 {
		page = 1
	}
	totalRow, err := queryMapOne(ctx, s.Deps.DB, `SELECT COUNT(*) AS n FROM music_scans`)
	if err != nil {
		return nil, err
	}
	rows, err := queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_scans ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, limit, (page-1)*limit)
	if err != nil {
		return nil, err
	}
	items := make([]ScanRow, 0, len(rows))
	for _, row := range rows {
		items = append(items, mapScanRow(row))
	}
	total := 0
	if totalRow != nil {
		total = rowInt(totalRow, "n")
	}
	return map[string]any{"items": items, "total": total}, nil
}

// GetScan mirrors getScan.
func (s *Service) GetScan(ctx context.Context, id string, page int, state string, limit int) (map[string]any, error) {
	row, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_scans WHERE id = ?`, id)
	if err != nil || row == nil {
		return nil, err
	}
	if limit < 1 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	if page < 1 {
		page = 1
	}
	clauses := []string{"scan_id = ?"}
	params := []any{id}
	if state == "matched" || state == "unresolved" || state == "registered" || state == "skipped" {
		clauses = append(clauses, "state = ?")
		params = append(params, state)
	}
	where := strings.Join(clauses, " AND ")
	totalRow, err := queryMapOne(ctx, s.Deps.DB, `SELECT COUNT(*) AS n FROM music_scan_files WHERE `+where, params...)
	if err != nil {
		return nil, err
	}
	args := append(append([]any{}, params...), limit, (page-1)*limit)
	files, err := queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_scan_files WHERE `+where+` ORDER BY relative_path ASC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	fileItems := make([]ScanFileRow, 0, len(files))
	for _, file := range files {
		fileItems = append(fileItems, mapScanFileRow(file))
	}
	total := 0
	if totalRow != nil {
		total = rowInt(totalRow, "n")
	}
	return map[string]any{"scan": mapScanRow(row), "files": fileItems, "total": total}, nil
}

// CancelScan mirrors cancelScan.
func (s *Service) CancelScan(ctx context.Context, id string) (*ScanRow, error) {
	if _, err := s.Deps.DB.Exec(ctx,
		`UPDATE music_scans SET state = 'cancelled', phase = 'cancelled', message = 'Scan cancelled.', work_owner = '', work_until = NULL, updated_at = ?
		 WHERE id = ? AND state NOT IN ('completed','failed','cancelled')`, nowMs(), id); err != nil {
		return nil, err
	}
	row, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_scans WHERE id = ?`, id)
	if err != nil || row == nil {
		return nil, err
	}
	scan := mapScanRow(row)
	return &scan, nil
}

// SkipScanFile mirrors skipScanFile.
func (s *Service) SkipScanFile(ctx context.Context, scanID, fileID string) error {
	_, err := s.Deps.DB.Exec(ctx, `UPDATE music_scan_files SET state = 'skipped', updated_at = ? WHERE scan_id = ? AND id = ?`, nowMs(), scanID, fileID)
	return err
}

// RunScanWalk mirrors runScanWalk.
func (s *Service) RunScanWalk(ctx context.Context, scanID string) error {
	scanRow, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_scans WHERE id = ?`, scanID)
	if err != nil || scanRow == nil {
		return err
	}
	scan := mapScanRow(scanRow)
	started := nowMs()
	workOwner := fmt.Sprintf("scan-%s-%d", scanID, started)
	if _, err := s.Deps.DB.Exec(ctx,
		`UPDATE music_scans SET phase = 'scanning', work_owner = ?, work_until = ?, updated_at = ? WHERE id = ?`,
		workOwner, started+300_000, started, scanID); err != nil {
		return err
	}
	fail := func(err error) error {
		message := truncateString(err.Error(), 500)
		_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scans SET state = 'failed', phase = 'failed', error = ?, message = ?, work_owner = '', work_until = NULL, updated_at = ? WHERE id = ?`, message, "The scan did not finish.", nowMs(), scanID)
		return err
	}
	entries := s.Scanner.Walk(ctx, scan.Roots)
	if _, err := s.Deps.DB.Exec(ctx, `UPDATE music_scans SET progress_total = ?, message = ?, updated_at = ? WHERE id = ?`, len(entries), fmt.Sprintf("Scanning %d audio files.", len(entries)), nowMs(), scanID); err != nil {
		return fail(err)
	}
	done, matched, unresolved, skipped := 0, 0, 0, 0
	for _, entry := range entries {
		if nowMs() > started+25*60_000 {
			break
		}
		current, err := queryMapOne(ctx, s.Deps.DB, `SELECT state FROM music_scans WHERE id = ?`, scanID)
		if err != nil {
			return fail(err)
		}
		if current != nil && valString(current, "state") == "cancelled" {
			return nil
		}
		existingFile, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_files WHERE root = ? AND relative_path = ?`, entry.Root, entry.RelativePath)
		if err != nil {
			return fail(err)
		}
		if !scan.FullScan && existingFile != nil && anyInt64(existingFile["size_bytes"]) == entry.SizeBytes {
			var observed map[string]any
			if json.Unmarshal([]byte(valString(existingFile, "tag_json")), &observed) == nil {
				if rawMtime, ok := observed["_mtime"]; ok && rawMtime != nil {
					if anyInt64(rawMtime) == entry.ModifiedAt {
						if _, err := s.insertScanFile(ctx, scanID, entry, "", nil, "skipped", ""); err != nil {
							return fail(err)
						}
						skipped++
						done++
						continue
					}
				}
			}
		}
		observed, err := s.Scanner.Observe(ctx, entry)
		if err != nil {
			if _, insertErr := s.insertScanFile(ctx, scanID, entry, "", nil, "unresolved", truncateString(err.Error(), 500)); insertErr != nil {
				return fail(insertErr)
			}
			unresolved++
			done++
			continue
		}
		tags := observed.Tags
		scanFileRow, err := s.insertScanFile(ctx, scanID, entry, observed.Sha256, &tags, "unresolved", "")
		if err != nil {
			return fail(err)
		}
		scanFile := mapScanFileRow(scanFileRow)
		matchedResult, matchErr := s.Matcher.MatchLocally(ctx, scanFile)
		if matchErr != nil && s.Deps.Logger != nil {
			s.Deps.Logger.Warn("music local matching failed", "err", matchErr, "path", entry.RelativePath)
		}
		if matchErr == nil && matchedResult != nil {
			if _, err := s.Deps.DB.Exec(ctx,
				`UPDATE music_scan_files SET artist_id = ?, album_id = ?, track_id = ?, state = 'matched', error = '', updated_at = ? WHERE id = ?`,
				matchedResult.ArtistID, matchedResult.AlbumID, matchedResult.TrackID, nowMs(), scanFile.ID); err != nil {
				return fail(err)
			}
			matched++
		} else {
			unresolved++
			if _, err := s.Deps.DB.Exec(ctx, `UPDATE music_scan_files SET error = ?, updated_at = ? WHERE id = ?`, "No saved catalog album or complete tags match this file.", nowMs(), scanFile.ID); err != nil {
				return fail(err)
			}
		}
		done++
		if done%10 == 0 || done == len(entries) {
			if _, err := s.Deps.DB.Exec(ctx,
				`UPDATE music_scans SET progress_done = ?, current_path = ?, file_count = ?, matched_count = ?, unresolved_count = ?, skipped_count = ?, updated_at = ?, work_until = ? WHERE id = ?`,
				done, entry.RelativePath, done, matched, unresolved, skipped, nowMs(), nowMs()+300_000, scanID); err != nil {
				return fail(err)
			}
		}
	}
	if _, err := s.Deps.DB.Exec(ctx,
		`UPDATE music_scans SET state = 'review', phase = 'ready', progress_done = ?, file_count = ?, matched_count = ?, unresolved_count = ?, skipped_count = ?,
		   message = ?, work_owner = '', work_until = NULL, updated_at = ? WHERE id = ?`,
		done, done, matched, unresolved, skipped,
		fmt.Sprintf("%d files scanned: %d matched, %d unresolved, %d skipped.", done, matched, unresolved, skipped), nowMs(), scanID); err != nil {
		return fail(err)
	}
	return nil
}

func (s *Service) insertScanFile(ctx context.Context, scanID string, entry WalkEntry, sha256 string, tags *TagDocument, state, errorText string) (map[string]any, error) {
	existing, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_scan_files WHERE scan_id = ? AND root = ? AND relative_path = ?`, scanID, entry.Root, entry.RelativePath)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}
	id := ids.NewULID()
	now := nowMs()
	tagJSON := "{}"
	if tags != nil {
		copyDoc := *tags
		mtime := entry.ModifiedAt
		copyDoc.Mtime = &mtime
		if encoded, err := json.Marshal(copyDoc); err == nil {
			tagJSON = string(encoded)
		}
	}
	format, durationMs, bitrate, sampleRate, channels := "", int64(0), 0, 0, 0
	tagArtist, tagAlbumArtist, tagAlbum, tagTitle := "", "", "", ""
	tagMBArtist, tagMBAlbum, tagMBReleaseGroup, tagMBTrack, tagMBRecording := "", "", "", "", ""
	var tagTrack, tagDisc, tagYear any
	if tags != nil {
		format, durationMs, bitrate, sampleRate, channels = tags.Format, tags.DurationMs, tags.Bitrate, tags.SampleRate, tags.Channels
		tagArtist, tagAlbumArtist, tagAlbum, tagTitle = tags.Artist, tags.AlbumArtist, tags.Album, tags.Title
		tagMBArtist, tagMBAlbum, tagMBReleaseGroup, tagMBTrack, tagMBRecording = tags.MusicbrainzArtistID, tags.MusicbrainzAlbumID, tags.MusicbrainzReleaseGroupID, tags.MusicbrainzTrackID, tags.MusicbrainzRecordingID
		if tags.Track != nil {
			tagTrack = *tags.Track
		}
		if tags.Disc != nil {
			tagDisc = *tags.Disc
		}
		if tags.Year != nil {
			tagYear = *tags.Year
		}
	}
	if _, err := s.Deps.DB.Exec(ctx,
		`INSERT INTO music_scan_files (id, scan_id, root, relative_path, size_bytes, modified_at, sha256, format, duration_ms, bitrate, sample_rate, channels,
		   tag_artist, tag_album_artist, tag_album, tag_title, tag_track, tag_disc, tag_year,
		   tag_musicbrainz_artist, tag_musicbrainz_album, tag_musicbrainz_release_group, tag_musicbrainz_track, tag_musicbrainz_recording,
		   tag_json, state, error, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		id, scanID, entry.Root, entry.RelativePath, entry.SizeBytes, entry.ModifiedAt,
		sha256, format, durationMs, bitrate, sampleRate, channels,
		tagArtist, tagAlbumArtist, tagAlbum, tagTitle, tagTrack, tagDisc, tagYear,
		tagMBArtist, tagMBAlbum, tagMBReleaseGroup, tagMBTrack, tagMBRecording,
		tagJSON, state, errorText, now, now); err != nil {
		return nil, err
	}
	return queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_scan_files WHERE id = ?`, id)
}

// RequestScanMatch mirrors requestScanMatch.
func (s *Service) RequestScanMatch(ctx context.Context, scanID string, reviewed bool) (ScanRow, error) {
	if !reviewed {
		return ScanRow{}, apierr.New("music_review_required", "Matching requires reviewed: true.", http.StatusBadRequest, nil)
	}
	row, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_scans WHERE id = ?`, scanID)
	if err != nil {
		return ScanRow{}, err
	}
	if row == nil {
		return ScanRow{}, apierr.New("music_scan_not_found", "Scan not found", http.StatusNotFound, nil)
	}
	state := valString(row, "state")
	if state == "scanning" || state == "completed" || state == "failed" || state == "cancelled" {
		return ScanRow{}, apierr.New("music_scan_state", "This scan is not waiting for review.", http.StatusConflict, nil)
	}
	now := nowMs()
	if _, err := s.Deps.DB.Exec(ctx, `UPDATE music_scans SET request = 'match', requested_at = ?, phase = 'queued', state = 'review', message = 'Match queued.', updated_at = ? WHERE id = ?`, now, now, scanID); err != nil {
		return ScanRow{}, err
	}
	updated, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_scans WHERE id = ?`, scanID)
	if err != nil || updated == nil {
		return ScanRow{}, err
	}
	return mapScanRow(updated), nil
}

// RequestScanFinalize mirrors requestScanFinalize.
func (s *Service) RequestScanFinalize(ctx context.Context, scanID string, reviewed bool) (ScanRow, error) {
	if !reviewed {
		return ScanRow{}, apierr.New("music_review_required", "Finalizing requires reviewed: true.", http.StatusBadRequest, nil)
	}
	row, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_scans WHERE id = ?`, scanID)
	if err != nil {
		return ScanRow{}, err
	}
	if row == nil {
		return ScanRow{}, apierr.New("music_scan_not_found", "Scan not found", http.StatusNotFound, nil)
	}
	matched, err := queryMapOne(ctx, s.Deps.DB, `SELECT COUNT(*) AS n FROM music_scan_files WHERE scan_id = ? AND state = 'matched'`, scanID)
	if err != nil {
		return ScanRow{}, err
	}
	if matched == nil || rowInt(matched, "n") == 0 {
		return ScanRow{}, apierr.New("music_nothing_to_do", "There are no matched files to finalize.", http.StatusBadRequest, nil)
	}
	now := nowMs()
	if _, err := s.Deps.DB.Exec(ctx, `UPDATE music_scans SET request = 'finalize', requested_at = ?, phase = 'queued', state = 'review', message = 'Finalize queued.', updated_at = ? WHERE id = ?`, now, now, scanID); err != nil {
		return ScanRow{}, err
	}
	updated, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_scans WHERE id = ?`, scanID)
	if err != nil || updated == nil {
		return ScanRow{}, err
	}
	return mapScanRow(updated), nil
}

// RunMatchAll mirrors runMatchAll.
func (s *Service) RunMatchAll(ctx context.Context, scanID string) (MatchOutcome, error) {
	scanRow, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_scans WHERE id = ?`, scanID)
	if err != nil {
		return MatchOutcome{}, err
	}
	if scanRow == nil {
		return MatchOutcome{}, apierr.New("music_scan_not_found", "Scan not found", http.StatusNotFound, nil)
	}
	warnings := []string{}
	_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scans SET phase = 'matching', message = 'Matching saved catalog and tags.', current_path = '', updated_at = ? WHERE id = ?`, nowMs(), scanID)
	matchedTotal, unresolvedTotal, deferredTotal := 0, 0, 0
	local, err := s.Matcher.MatchScanFiles(ctx, scanID, MatchScanFilesOpts{ProviderDiscovery: false, Limit: 2000})
	if err != nil {
		return MatchOutcome{}, err
	}
	matchedTotal += local.Matched
	unresolvedTotal = local.Remaining
	deferredTotal += local.Deferred
	acoustidKey := ""
	if value, err := s.GetIntegration(ctx, "acoustid"); err == nil {
		if m, ok := value.(map[string]any); ok {
			acoustidKey = valString(m, "apiKey")
		}
	}
	if acoustidKey != "" && s.FpcalcAvailable(ctx) {
		_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scans SET phase = 'fingerprinting', message = 'Matching unresolved files by audio fingerprint.', updated_at = ? WHERE id = ?`, nowMs(), scanID)
		fp, err := s.RunFingerprintBatch(ctx, scanID, nil, false, 20)
		if err == nil {
			matchedTotal += rowInt(fp, "matched")
			if list, ok := fp["warnings"].([]string); ok {
				warnings = append(warnings, list...)
			}
		}
	}
	_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scans SET phase = 'matching', message = 'Discovering music catalog entries.', updated_at = ? WHERE id = ?`, nowMs(), scanID)
	discovery, err := s.Matcher.MatchScanFiles(ctx, scanID, MatchScanFilesOpts{ProviderDiscovery: true, Limit: 200})
	if err != nil {
		return MatchOutcome{}, err
	}
	matchedTotal += discovery.Matched
	warnings = append(warnings, discovery.Warnings...)
	unresolvedTotal = discovery.Remaining
	if err := s.refreshScanCounts(ctx, scanID); err != nil {
		return MatchOutcome{}, err
	}
	message := fmt.Sprintf("Matched %d files; %d unresolved remain.", matchedTotal, unresolvedTotal)
	if len(warnings) > 0 {
		message = "Matching paused: " + warnings[0]
	}
	_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scans SET state = 'review', phase = 'ready', request = '', message = ?, work_owner = '', work_until = NULL, updated_at = ? WHERE id = ?`, message, nowMs(), scanID)
	return MatchOutcome{Matched: matchedTotal, Unresolved: unresolvedTotal, Remaining: unresolvedTotal, Deferred: deferredTotal, Warnings: warnings}, nil
}

func (s *Service) refreshScanCounts(ctx context.Context, scanID string) error {
	counts, err := queryMaps(ctx, s.Deps.DB, `SELECT state, COUNT(*) AS n FROM music_scan_files WHERE scan_id = ? GROUP BY state`, scanID)
	if err != nil {
		return err
	}
	byState := map[string]int{}
	total := 0
	for _, row := range counts {
		n := rowInt(row, "n")
		byState[valString(row, "state")] = n
		total += n
	}
	_, err = s.Deps.DB.Exec(ctx,
		`UPDATE music_scans SET file_count = ?, matched_count = ?, unresolved_count = ?, registered_count = ?, skipped_count = ?, updated_at = ? WHERE id = ?`,
		total, byState["matched"], byState["unresolved"], byState["registered"], byState["skipped"], nowMs(), scanID)
	return err
}

// RunFingerprintBatch mirrors runFingerprintBatch.
func (s *Service) RunFingerprintBatch(ctx context.Context, scanID string, fileIDs []string, all bool, limit int) (map[string]any, error) {
	apiKey := ""
	if value, err := s.GetIntegration(ctx, "acoustid"); err == nil {
		if m, ok := value.(map[string]any); ok {
			apiKey = valString(m, "apiKey")
		}
	}
	warnings := []string{}
	if apiKey == "" {
		return nil, apierr.New("music_acoustid_unconfigured", "No AcoustID application key is saved.", http.StatusBadRequest, nil)
	}
	if !s.FpcalcAvailable(ctx) {
		return nil, apierr.New("music_fpcalc_unavailable", "fpcalc (Chromaprint) is not installed on this server.", http.StatusServiceUnavailable, nil)
	}
	if limit < 1 {
		limit = 20
	}
	if limit > 50 {
		limit = 50
	}
	rows, err := queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_scan_files WHERE scan_id = ? AND state = 'unresolved' ORDER BY relative_path ASC LIMIT ?`, scanID, limit)
	if err != nil {
		return nil, err
	}
	if len(fileIDs) > 0 {
		allowed := map[string]bool{}
		for _, id := range fileIDs {
			allowed[id] = true
		}
		filtered := rows[:0]
		for _, row := range rows {
			if allowed[valString(row, "id")] {
				filtered = append(filtered, row)
			}
		}
		rows = filtered
	}
	fingerprinted, matched, providerCalls := 0, 0, 0
	for _, row := range rows {
		file := mapScanFileRow(row)
		_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scans SET current_path = ?, updated_at = ? WHERE id = ?`, file.RelativePath, nowMs(), scanID)
		breakLoop := false
		runErr := func() error {
			absolute, err := ResolveInsideRoot(file.Root, file.RelativePath)
			if err != nil {
				return err
			}
			cached, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_fingerprints WHERE root = ? AND relative_path = ? AND size_bytes = ? AND modified_at = ?`, file.Root, file.RelativePath, file.SizeBytes, file.ModifiedAt)
			if err != nil {
				return err
			}
			var fingerprint string
			var duration int
			if cached != nil {
				fingerprint = valString(cached, "fingerprint")
				duration = int(roundFloat(float64(anyInt64(cached["duration_ms"])) / 1000))
			} else {
				computed, err := ComputeFingerprint(ctx, absolute, s.Deps.FpcalcPath)
				if err != nil {
					return err
				}
				fingerprint = computed.Fingerprint
				duration = computed.Duration
				if _, err := s.Deps.DB.Exec(ctx,
					`INSERT INTO music_fingerprints (id, root, relative_path, size_bytes, modified_at, duration_ms, fingerprint, created_at)
					 VALUES (?, ?, ?, ?, ?, ?, ?, ?)
					 ON CONFLICT(root, relative_path) DO UPDATE SET size_bytes = excluded.size_bytes, modified_at = excluded.modified_at, duration_ms = excluded.duration_ms, fingerprint = excluded.fingerprint, created_at = excluded.created_at`,
					ids.NewULID(), file.Root, file.RelativePath, file.SizeBytes, file.ModifiedAt, int64(duration)*1000, fingerprint, nowMs()); err != nil {
					_, _ = s.Deps.DB.Exec(ctx, `DELETE FROM music_fingerprints WHERE root = ? AND relative_path = ?`, file.Root, file.RelativePath)
					if _, err := s.Deps.DB.Exec(ctx,
						`INSERT INTO music_fingerprints (id, root, relative_path, size_bytes, modified_at, duration_ms, fingerprint, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
						ids.NewULID(), file.Root, file.RelativePath, file.SizeBytes, file.ModifiedAt, int64(duration)*1000, fingerprint, nowMs()); err != nil {
						return err
					}
				}
			}
			fingerprinted++
			providerCalls++
			lookup, err := LookupAcoustID(ctx, apiKey, fingerprint, float64(duration), AcoustIDLookupOpts{})
			if err != nil {
				return err
			}
			confidentGroups := lookup.ConfidentReleaseGroups
			if len(confidentGroups) > 1 {
				tagged := file.TagMusicbrainzReleaseGroup
				if tagged != "" {
					found := false
					for _, g := range confidentGroups {
						if g == tagged {
							found = true
							break
						}
					}
					if found {
						confidentGroups = []string{tagged}
					}
				}
				if len(confidentGroups) > 1 {
					if file.TagAlbum != "" {
						narrowed := []string{}
						limitGroups := confidentGroups
						if len(limitGroups) > 5 {
							limitGroups = limitGroups[:5]
						}
						for _, group := range limitGroups {
							detail, err := s.Brainz.GetReleaseGroup(ctx, group)
							if err == nil && detail != nil && NormalizeMatchName(detail.Album.Title) == NormalizeMatchName(file.TagAlbum) {
								narrowed = append(narrowed, group)
							}
						}
						if len(narrowed) == 1 {
							confidentGroups = narrowed
						} else {
							confidentGroups = []string{}
						}
					} else {
						confidentGroups = []string{}
					}
				}
			}
			if len(confidentGroups) != 1 {
				message := "AcoustID did not name one confident release group."
				if len(confidentGroups) > 1 {
					message = "AcoustID matched several release groups; disambiguate with tags or review."
				}
				_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scan_files SET error = ?, updated_at = ? WHERE id = ?`, message, nowMs(), file.ID)
				return nil
			}
			resolved, err := s.resolveReleaseGroupForFile(ctx, confidentGroups[0], file)
			if err != nil {
				return err
			}
			if resolved != nil {
				_, _ = s.Deps.DB.Exec(ctx,
					`UPDATE music_scan_files SET artist_id = ?, album_id = ?, track_id = ?, state = 'matched', error = '', updated_at = ? WHERE id = ?`,
					resolved.ArtistID, resolved.AlbumID, resolved.TrackID, nowMs(), file.ID)
				matched++
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(350 * time.Millisecond):
			}
			return nil
		}()
		if runErr != nil {
			var apiErr *apierr.Error
			rateLimited := false
			if errors.As(runErr, &apiErr) && (apiErr.Code == "music_acoustid_rate_limited" || apiErr.Code == "music_rate_limited") {
				warnings = append(warnings, apiErr.Message)
				rateLimited = true
			}
			var mbErr *MusicBrainzError
			if errors.As(runErr, &mbErr) && mbErr.Code == "music_rate_limited" {
				warnings = append(warnings, mbErr.Message)
				rateLimited = true
			}
			if rateLimited {
				breakLoop = true
			} else {
				_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scan_files SET error = ?, updated_at = ? WHERE id = ?`, truncateString(runErr.Error(), 500), nowMs(), file.ID)
			}
		}
		if breakLoop {
			break
		}
	}
	remainingRow, err := queryMapOne(ctx, s.Deps.DB, `SELECT COUNT(*) AS n FROM music_scan_files WHERE scan_id = ? AND state = 'unresolved'`, scanID)
	if err != nil {
		return nil, err
	}
	remaining := 0
	if remainingRow != nil {
		remaining = rowInt(remainingRow, "n")
	}
	if err := s.refreshScanCounts(ctx, scanID); err != nil {
		return nil, err
	}
	return map[string]any{"matched": matched, "fingerprinted": fingerprinted, "providerCalls": providerCalls, "warnings": warnings, "remaining": remaining}, nil
}

func (s *Service) resolveReleaseGroupForFile(ctx context.Context, releaseGroupID string, file ScanFileRow) (*matchedIdentity, error) {
	detail, err := s.Brainz.GetReleaseGroup(ctx, releaseGroupID)
	if err != nil || detail == nil {
		return nil, err
	}
	tracks, err := s.Brainz.GetReleaseGroupTracks(ctx, releaseGroupID)
	if err != nil || len(tracks) == 0 {
		return nil, err
	}
	var artist MusicArtist
	if detail.Artist != nil {
		artist, _, err = s.Catalog.AddArtistFromMusicBrainz(ctx, *detail.Artist, nil)
	} else {
		name := firstNonEmpty(detail.Album.ArtistName, file.TagAlbumArtist, file.TagArtist, "Unknown Artist")
		artist, err = s.Catalog.FindOrCreateLocalArtist(ctx, name, "", "", nil)
	}
	if err != nil {
		return nil, err
	}
	album, _, err := s.Catalog.AddAlbumFromMusicBrainz(ctx, artist, detail.Album, tracks, nil)
	if err != nil {
		return nil, err
	}
	savedRows, err := queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc, number, id`, album.ID)
	if err != nil {
		return nil, err
	}
	mapped := make([]MusicTrack, 0, len(savedRows))
	for _, row := range savedRows {
		mapped = append(mapped, mapTrack(row))
	}
	match := MatchTrackInAlbum(mapped, file)
	var trackID *string
	if match.TrackID != nil {
		id := *match.TrackID
		trackID = &id
	}
	if trackID == nil && file.TagMusicbrainzRecording != "" {
		for _, track := range mapped {
			if track.RecordingID == file.TagMusicbrainzRecording {
				id := track.ID
				trackID = &id
				break
			}
		}
	}
	if trackID == nil && len(mapped) > 0 {
		id := mapped[0].ID
		trackID = &id
	}
	if trackID == nil {
		return nil, nil
	}
	return &matchedIdentity{ArtistID: artist.ID, AlbumID: album.ID, TrackID: *trackID}, nil
}

// FingerprintSelected mirrors fingerprintSelected.
func (s *Service) FingerprintSelected(ctx context.Context, scanID string, fileIDs []string, all bool) (map[string]any, error) {
	return s.RunFingerprintBatch(ctx, scanID, fileIDs, all, 20)
}

// DiscoverFiles mirrors discoverFiles.
func (s *Service) DiscoverFiles(ctx context.Context, scanID string, fileIDs []string, all bool) (MatchOutcome, error) {
	opts := MatchScanFilesOpts{ProviderDiscovery: true, Limit: 200}
	if !all {
		opts.FileIDs = fileIDs
	}
	return s.Matcher.MatchScanFiles(ctx, scanID, opts)
}

// SearchMusicBrainzAlbums mirrors searchMusicBrainzAlbums.
func (s *Service) SearchMusicBrainzAlbums(ctx context.Context, query string, limit int) ([]map[string]any, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" {
		return []map[string]any{}, nil
	}
	return s.Brainz.SearchReleaseGroupSummaries(ctx, trimmed, limit)
}

// CorrectionLocalTrack mirrors applyCorrection local track input.
type CorrectionLocalTrack struct {
	Title  string `json:"title"`
	Disc   *int   `json:"disc,omitempty"`
	Number *int   `json:"number,omitempty"`
}

// CorrectionLocal mirrors applyCorrection local input.
type CorrectionLocal struct {
	ArtistName string                 `json:"artistName"`
	AlbumTitle string                 `json:"albumTitle"`
	Year       *int                   `json:"year,omitempty"`
	Tracks     []CorrectionLocalTrack `json:"tracks"`
}

// CorrectionInput mirrors applyCorrection input.
type CorrectionInput struct {
	FileIDs        []string
	ReleaseGroupID string
	Local          *CorrectionLocal
}

// ApplyCorrection mirrors applyCorrection.
func (s *Service) ApplyCorrection(ctx context.Context, scanID string, input CorrectionInput) (map[string]any, error) {
	if len(input.FileIDs) == 0 {
		return nil, apierr.New("music_nothing_to_do", "Select files to correct.", http.StatusBadRequest, nil)
	}
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(input.FileIDs)), ",")
	args := []any{scanID}
	for _, id := range input.FileIDs {
		args = append(args, id)
	}
	rows, err := queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_scan_files WHERE scan_id = ? AND id IN (`+placeholders+`) AND state = 'unresolved'`, args...)
	if err != nil {
		return nil, err
	}
	if len(rows) == 0 {
		return map[string]any{"matched": 0, "remaining": 0}, nil
	}
	matched := 0
	if input.ReleaseGroupID != "" {
		detail, err := s.Brainz.GetReleaseGroup(ctx, input.ReleaseGroupID)
		if err != nil {
			return nil, err
		}
		if detail == nil {
			return nil, apierr.New("music_album_not_found", "MusicBrainz does not know that release group.", http.StatusNotFound, nil)
		}
		tracks, err := s.Brainz.GetReleaseGroupTracks(ctx, input.ReleaseGroupID)
		if err != nil {
			return nil, err
		}
		if len(tracks) == 0 {
			return nil, apierr.New("music_album_not_found", "That release group has no tracks.", http.StatusNotFound, nil)
		}
		var artist MusicArtist
		if detail.Artist != nil {
			artist, _, err = s.Catalog.AddArtistFromMusicBrainz(ctx, *detail.Artist, nil)
		} else {
			name := firstNonEmpty(detail.Album.ArtistName, valString(rows[0], "tag_album_artist"), "Unknown Artist")
			artist, err = s.Catalog.FindOrCreateLocalArtist(ctx, name, "", "", nil)
		}
		if err != nil {
			return nil, err
		}
		album, _, err := s.Catalog.AddAlbumFromMusicBrainz(ctx, artist, detail.Album, tracks, nil)
		if err != nil {
			return nil, err
		}
		savedRows, err := queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc, number, id`, album.ID)
		if err != nil {
			return nil, err
		}
		savedTracks := make([]MusicTrack, 0, len(savedRows))
		for _, row := range savedRows {
			savedTracks = append(savedTracks, mapTrack(row))
		}
		for _, row := range rows {
			file := mapScanFileRow(row)
			match := MatchTrackInAlbum(savedTracks, file)
			if match.TrackID != nil {
				if _, err := s.Deps.DB.Exec(ctx,
					`UPDATE music_scan_files SET artist_id = ?, album_id = ?, track_id = ?, state = 'matched', error = '', updated_at = ? WHERE id = ?`,
					artist.ID, album.ID, *match.TrackID, nowMs(), file.ID); err != nil {
					return nil, err
				}
				matched++
			}
		}
	} else if input.Local != nil {
		local := input.Local
		if local.ArtistName == "" || local.AlbumTitle == "" || len(local.Tracks) == 0 {
			return nil, apierr.New("music_correction_invalid", "Local metadata needs an artist, album and track list.", http.StatusBadRequest, nil)
		}
		for rowIndex, row := range rows {
			file := mapScanFileRow(row)
			trackIndex := -1
			for index, track := range local.Tracks {
				if track.Number != nil && file.TagTrack != nil && *track.Number == *file.TagTrack {
					trackIndex = index
					break
				}
				if track.Title != "" && NormalizeMatchName(track.Title) == NormalizeMatchName(file.TagTitle) {
					trackIndex = index
					break
				}
			}
			if trackIndex < 0 && rowIndex < len(local.Tracks) {
				trackIndex = rowIndex
			}
			if trackIndex < 0 {
				continue
			}
			track := local.Tracks[trackIndex]
			artistName := file.TagArtist
			if artistName == "" {
				artistName = local.ArtistName
			}
			disc := 1
			if track.Disc != nil {
				disc = *track.Disc
			} else if file.TagDisc != nil && *file.TagDisc != 0 {
				disc = *file.TagDisc
			}
			number := trackIndex + 1
			if track.Number != nil {
				number = *track.Number
			} else if file.TagTrack != nil && *file.TagTrack != 0 {
				number = *file.TagTrack
			}
			year := local.Year
			if year == nil {
				year = file.TagYear
			}
			resultArtist, resultAlbum, resultTrack, err := s.Catalog.EnsureLocalTrackFromTags(ctx, LocalTrackIdentityInput{
				ArtistName: artistName, AlbumArtist: local.ArtistName, AlbumTitle: local.AlbumTitle,
				Title: track.Title, Disc: disc, Number: number, DurationMs: file.DurationMs, Year: year,
			}, false)
			if err != nil {
				return nil, err
			}
			if _, err := s.Deps.DB.Exec(ctx,
				`UPDATE music_scan_files SET artist_id = ?, album_id = ?, track_id = ?, state = 'matched', error = '', updated_at = ? WHERE id = ?`,
				resultArtist.ID, resultAlbum.ID, resultTrack.ID, nowMs(), file.ID); err != nil {
				return nil, err
			}
			matched++
		}
	} else {
		return nil, apierr.New("music_correction_invalid", "Provide a MusicBrainz release group or local metadata.", http.StatusBadRequest, nil)
	}
	if err := s.refreshScanCounts(ctx, scanID); err != nil {
		return nil, err
	}
	remainingRow, err := queryMapOne(ctx, s.Deps.DB, `SELECT COUNT(*) AS n FROM music_scan_files WHERE scan_id = ? AND state = 'unresolved'`, scanID)
	if err != nil {
		return nil, err
	}
	remaining := 0
	if remainingRow != nil {
		remaining = rowInt(remainingRow, "n")
	}
	return map[string]any{"matched": matched, "remaining": remaining}, nil
}

// RegisterScanFiles mirrors registerScanFiles.
func (s *Service) RegisterScanFiles(ctx context.Context, scanID string, fileIDs []string) (map[string]any, error) {
	var rows []map[string]any
	var err error
	if len(fileIDs) > 0 {
		placeholders := strings.TrimSuffix(strings.Repeat("?,", len(fileIDs)), ",")
		args := []any{scanID}
		for _, id := range fileIDs {
			args = append(args, id)
		}
		rows, err = queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_scan_files WHERE scan_id = ? AND id IN (`+placeholders+`) AND state = 'matched'`, args...)
	} else {
		rows, err = queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_scan_files WHERE scan_id = ? AND state = 'matched'`, scanID)
	}
	if err != nil {
		return nil, err
	}
	registered, failed := 0, 0
	errorsList := []string{}
	for _, row := range rows {
		file := mapScanFileRow(row)
		if file.ArtistID == nil || file.AlbumID == nil || file.TrackID == nil {
			continue
		}
		err := func() error {
			tags := TagDocument{
				Format: file.Format, DurationMs: file.DurationMs, Bitrate: file.Bitrate, SampleRate: file.SampleRate,
				Channels: file.Channels, Artist: file.TagArtist, AlbumArtist: file.TagAlbumArtist, Album: file.TagAlbum,
				Title: file.TagTitle, Track: file.TagTrack, Disc: file.TagDisc, Year: file.TagYear,
				MusicbrainzArtistID: file.TagMusicbrainzArtist, MusicbrainzAlbumID: file.TagMusicbrainzAlbum,
				MusicbrainzReleaseGroupID: file.TagMusicbrainzReleaseGroup, MusicbrainzTrackID: file.TagMusicbrainzTrack,
				MusicbrainzRecordingID: file.TagMusicbrainzRecording, Raw: map[string]string{}, ParserVersion: TagParserVersion,
			}
			if json.Unmarshal([]byte(file.TagJSON), &tags) != nil || tags.Format == "" {
				tags = TagDocument{
					Format: file.Format, DurationMs: file.DurationMs, Bitrate: file.Bitrate, SampleRate: file.SampleRate,
					Channels: file.Channels, Artist: file.TagArtist, AlbumArtist: file.TagAlbumArtist, Album: file.TagAlbum,
					Title: file.TagTitle, Track: file.TagTrack, Disc: file.TagDisc, Year: file.TagYear,
					MusicbrainzArtistID: file.TagMusicbrainzArtist, MusicbrainzAlbumID: file.TagMusicbrainzAlbum,
					MusicbrainzReleaseGroupID: file.TagMusicbrainzReleaseGroup, MusicbrainzTrackID: file.TagMusicbrainzTrack,
					MusicbrainzRecordingID: file.TagMusicbrainzRecording, Raw: map[string]string{}, ParserVersion: TagParserVersion,
				}
			}
			absolute, err := ResolveInsideRoot(file.Root, file.RelativePath)
			if err != nil {
				return err
			}
			info, err := os.Lstat(absolute)
			if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
				return errors.New("The file is not a regular file.")
			}
			if info.Size() != file.SizeBytes {
				return errors.New("The file changed size since it was scanned.")
			}
			digest, err := s.Scanner.HashFile(absolute)
			if err != nil {
				return err
			}
			if file.Sha256 != "" && digest != file.Sha256 {
				return errors.New("The file changed since it was scanned.")
			}
			tags.Mtime = &file.ModifiedAt
			if _, err := s.Library.RegisterFile(ctx, RegisterFileInput{
				ArtistID: *file.ArtistID, AlbumID: *file.AlbumID, TrackID: file.TrackID, Root: file.Root,
				RelativePath: file.RelativePath, SizeBytes: file.SizeBytes, Sha256: digest, Tags: tags, Origin: "existing",
			}, true); err != nil {
				return err
			}
			if _, err := s.Deps.DB.Exec(ctx, `UPDATE music_scan_files SET state = 'registered', error = '', updated_at = ? WHERE id = ?`, nowMs(), file.ID); err != nil {
				return err
			}
			return nil
		}()
		if err != nil {
			failed++
			message := err.Error()
			errorsList = append(errorsList, file.RelativePath+": "+message)
			_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scan_files SET error = ?, updated_at = ? WHERE id = ?`, truncateString(message, 500), nowMs(), file.ID)
		} else {
			registered++
		}
	}
	if err := s.refreshScanCounts(ctx, scanID); err != nil {
		return nil, err
	}
	return map[string]any{"registered": registered, "failed": failed, "errors": errorsList}, nil
}

// RunFinalize mirrors runFinalize.
func (s *Service) RunFinalize(ctx context.Context, scanID string) (map[string]any, error) {
	_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scans SET phase = 'organizing', message = 'Registering matched files.', updated_at = ? WHERE id = ?`, nowMs(), scanID)
	reg, err := s.RegisterScanFiles(ctx, scanID, []string{})
	if err != nil {
		return nil, err
	}
	cohort, err := queryMaps(ctx, s.Deps.DB,
		`SELECT sf.id AS scan_file_id, f.id AS file_id FROM music_scan_files sf
		 JOIN music_files f ON f.root = sf.root AND f.relative_path = sf.relative_path
		 WHERE sf.scan_id = ? AND sf.state = 'registered'`, scanID)
	if err != nil {
		return nil, err
	}
	fileIDs := make([]string, 0, len(cohort))
	for _, row := range cohort {
		fileIDs = append(fileIDs, valString(row, "file_id"))
	}
	var editJobID any
	registered := rowInt(reg, "registered")
	message := fmt.Sprintf("%d files registered.", registered)
	if len(fileIDs) > 0 {
		plan, err := s.Organizer.Preview(ctx, fileIDs, nil, "")
		if err != nil {
			return nil, err
		}
		actionable := []EditPlanEntry{}
		for _, entry := range plan.Entries {
			if entry.Action != "none" {
				actionable = append(actionable, entry)
			}
		}
		if len(actionable) > 0 {
			planToApply := plan
			planToApply.Entries = actionable
			jobID, err := s.Organizer.CreateJob(ctx, planToApply)
			if err != nil {
				return nil, err
			}
			editJobID = jobID
			result, err := s.Organizer.RunJob(ctx, jobID, nil)
			if err != nil {
				return nil, err
			}
			if rowInt(result, "failed") > 0 {
				message = fmt.Sprintf("%d registered, %d files could not be organized: %s", registered, rowInt(result, "failed"), valString(result, "error"))
			} else {
				message = fmt.Sprintf("%d registered and organized.", registered)
			}
		} else {
			message = fmt.Sprintf("%d files were already in place.", registered)
		}
	}
	failed := rowInt(reg, "failed")
	if failed > 0 {
		_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scans SET state = 'review', phase = 'ready', request = '', message = ?, work_owner = '', work_until = NULL, updated_at = ? WHERE id = ?`, message, nowMs(), scanID)
	} else {
		_, _ = s.Deps.DB.Exec(ctx, `UPDATE music_scans SET state = 'completed', phase = 'completed', request = '', message = ?, work_owner = '', work_until = NULL, updated_at = ? WHERE id = ?`, message, nowMs(), scanID)
	}
	if err := s.refreshScanCounts(ctx, scanID); err != nil {
		return nil, err
	}
	return map[string]any{"registered": registered, "failed": failed, "editJobId": editJobID, "message": message}, nil
}

// WantedAlbums mirrors wantedAlbums.
func (s *Service) WantedAlbums(ctx context.Context, page, limit int) (map[string]any, error) {
	if limit < 1 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	if page < 1 {
		page = 1
	}
	offset := (page - 1) * limit
	where := `al.monitored = 1 AND NOT EXISTS (SELECT 1 FROM music_files f WHERE f.album_id = al.id AND f.variant_role = 'primary')`
	totalRow, err := queryMapOne(ctx, s.Deps.DB, `SELECT COUNT(*) AS n FROM music_albums al WHERE `+where)
	if err != nil {
		return nil, err
	}
	rows, err := queryMaps(ctx, s.Deps.DB,
		`SELECT al.*, a.name AS artist_name,
		   (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id) AS track_count,
		   (SELECT COUNT(*) FROM music_files f WHERE f.album_id = al.id) AS file_count
		 FROM music_albums al JOIN music_artists a ON a.id = al.artist_id
		 WHERE `+where+`
		 ORDER BY lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC
		 LIMIT ? OFFSET ?`, limit, offset)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		album := mapAlbum(row)
		item := structToMap(album)
		item["artistName"] = valString(row, "artist_name")
		item["trackCount"] = rowInt(row, "track_count")
		item["fileCount"] = rowInt(row, "file_count")
		items = append(items, item)
	}
	total := 0
	if totalRow != nil {
		total = rowInt(totalRow, "n")
	}
	return map[string]any{"items": items, "total": total}, nil
}

// DeleteFile mirrors deleteFile.
func (s *Service) DeleteFile(ctx context.Context, fileID string) (map[string]any, error) {
	file, err := s.Library.GetFile(ctx, fileID)
	if err != nil {
		return nil, err
	}
	if file == nil {
		return map[string]any{"deleted": false, "file": nil}, nil
	}
	if _, err := s.Library.DeleteFileRow(ctx, fileID); err != nil {
		return nil, err
	}
	return map[string]any{"deleted": true, "file": file}, nil
}

// StreamInfo mirrors streamInfo result.
type StreamInfo struct {
	File         MusicFile
	AbsolutePath string
	ContentType  string
	SizeBytes    int64
}

// StreamInfo mirrors streamInfo.
func (s *Service) StreamInfo(ctx context.Context, fileID string) (StreamInfo, error) {
	file, err := s.Library.GetFile(ctx, fileID)
	if err != nil {
		return StreamInfo{}, err
	}
	if file == nil {
		return StreamInfo{}, apierr.New("music_file_not_found", "Music file not found", http.StatusNotFound, nil)
	}
	absolute, err := ResolveInsideRoot(file.Root, file.RelativePath)
	if err != nil {
		return StreamInfo{}, apierr.New("music_file_missing", "The registered audio file is missing or unreadable.", http.StatusNotFound, nil)
	}
	info, err := os.Lstat(absolute)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 {
		return StreamInfo{}, apierr.New("music_file_missing", "The registered audio file is missing or unreadable.", http.StatusNotFound, nil)
	}
	return StreamInfo{File: *file, AbsolutePath: absolute, ContentType: AudioContentType(absolute), SizeBytes: info.Size()}, nil
}

// PreviewEdits mirrors previewEdits.
func (s *Service) PreviewEdits(ctx context.Context, fileIDs []string, overrides *TagWriteFields) (EditPlan, error) {
	if len(fileIDs) == 0 {
		return EditPlan{}, apierr.New("music_nothing_to_do", "Select files to edit.", http.StatusBadRequest, nil)
	}
	return s.Organizer.Preview(ctx, fileIDs, overrides, "")
}

// CreateEditJob mirrors createEditJob.
func (s *Service) CreateEditJob(ctx context.Context, fileIDs []string, planHash string, overrides *TagWriteFields) (string, error) {
	plan, err := s.Organizer.Preview(ctx, fileIDs, overrides, "")
	if err != nil {
		return "", err
	}
	if planHash != "" && plan.PlanHash != planHash {
		return "", apierr.New("music_plan_changed", "The edit plan changed; preview it again before applying.", http.StatusConflict, nil)
	}
	filtered := plan
	filtered.Entries = []EditPlanEntry{}
	for _, entry := range plan.Entries {
		if entry.Action != "none" {
			filtered.Entries = append(filtered.Entries, entry)
		}
	}
	if len(filtered.Entries) == 0 {
		return "", apierr.New("music_nothing_to_do", "All selected files are already in place.", http.StatusBadRequest, nil)
	}
	return s.Organizer.CreateJob(ctx, filtered)
}

// RunEditJob mirrors runEditJob.
func (s *Service) RunEditJob(ctx context.Context, jobID string, onProgress func(int)) (map[string]any, error) {
	return s.Organizer.RunJob(ctx, jobID, onProgress)
}

// RollbackEditJob mirrors rollbackEditJob.
func (s *Service) RollbackEditJob(ctx context.Context, jobID string) (map[string]any, error) {
	return s.Organizer.Rollback(ctx, jobID)
}

// ListEditJobs mirrors listEditJobs.
func (s *Service) ListEditJobs(ctx context.Context, page, limit int) (map[string]any, error) {
	if limit < 1 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	if page < 1 {
		page = 1
	}
	totalRow, err := queryMapOne(ctx, s.Deps.DB, `SELECT COUNT(*) AS n FROM music_edit_jobs`)
	if err != nil {
		return nil, err
	}
	rows, err := queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_edit_jobs ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, limit, (page-1)*limit)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, editJobSummary(row))
	}
	total := 0
	if totalRow != nil {
		total = rowInt(totalRow, "n")
	}
	return map[string]any{"items": items, "total": total}, nil
}

// GetEditJob mirrors getEditJob.
func (s *Service) GetEditJob(ctx context.Context, id string) (map[string]any, error) {
	job, err := queryMapOne(ctx, s.Deps.DB, `SELECT * FROM music_edit_jobs WHERE id = ?`, id)
	if err != nil || job == nil {
		return nil, err
	}
	files, err := queryMaps(ctx, s.Deps.DB, `SELECT * FROM music_edit_files WHERE job_id = ? ORDER BY created_at ASC, id ASC`, id)
	if err != nil {
		return nil, err
	}
	fileItems := make([]map[string]any, 0, len(files))
	for _, row := range files {
		fileItems = append(fileItems, map[string]any{
			"id": valString(row, "id"), "fileId": valString(row, "file_id"), "relativePath": valString(row, "relative_path"),
			"sourcePath": valString(row, "source_path"), "destinationPath": valString(row, "destination_path"),
			"action": valString(row, "action"), "state": valString(row, "state"), "phase": valString(row, "phase"),
			"error": valString(row, "error"), "backupPath": nullableString(row, "backup_path"),
			"previousPath": nullableString(row, "previous_path"), "sha256Before": valString(row, "sha256_before"),
			"sha256After": valString(row, "sha256_after"), "createdAt": anyInt64(row["created_at"]),
			"updatedAt": anyInt64(row["updated_at"]),
		})
	}
	return map[string]any{"job": editJobSummary(job), "files": fileItems}, nil
}

var _ = sql.ErrNoRows
var _ = strconv.Itoa
