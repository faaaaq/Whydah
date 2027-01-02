package music

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/settings"
)

// SecretCipher mirrors the SecretBox JSON helpers used by Node.
type SecretCipher interface {
	EncryptJSON(value any) (string, error)
	DecryptJSON(payload string, target any) error
}

// MusicRoot mirrors ensureMusicRoots result entries.
type MusicRoot struct {
	ID   string `json:"id"`
	Path string `json:"path"`
}

// AcquisitionDeps mirrors AcquisitionDeps.
type AcquisitionDeps struct {
	DB          *db.Raw
	Logger      *slog.Logger
	Secrets     SecretCipher
	Settings    *settings.Store
	Catalog     *MusicCatalog
	Library     *MusicLibrary
	StorageDir  string
	FFmpegPath  string
	FFprobePath string
	YtdlpPath   string

	GetIntegration    func(ctx context.Context, kind string) (any, error)
	SaveIntegration   func(ctx context.Context, kind string, value any) error
	DeleteIntegration func(ctx context.Context, kind string) error
	EnsureMusicRoots  func(ctx context.Context) ([]MusicRoot, error)
	WantedAlbums      func(ctx context.Context, page, limit int) (map[string]any, error)
	ProfileForImport  func(ctx context.Context, format string, albumID string) (*MusicQualityProfile, error)
	ConvertForImport  func(ctx context.Context, sourcePath, destinationPath string, profile MusicQualityProfile) error
}

// AcquisitionJobView mirrors AcquisitionJobView.
type AcquisitionJobView struct {
	ID             string `json:"id"`
	DedupKey       string `json:"dedupKey"`
	SourceURL      string `json:"sourceUrl"`
	SourceKind     string `json:"sourceKind"`
	Title          string `json:"title"`
	Root           string `json:"root"`
	Format         string `json:"format"`
	AudioSource    string `json:"audioSource"`
	State          string `json:"state"`
	TrackCount     int    `json:"trackCount"`
	CompletedCount int    `json:"completedCount"`
	Error          string `json:"error"`
	AcknowledgedAt *int64 `json:"acknowledgedAt"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
}

// AcquireInput mirrors startAcquisition input.
type AcquireInput struct {
	DedupKey    string
	SourceURL   string
	SourceKind  string
	Title       string
	Root        string
	Format      string
	AudioSource string
	Tracks      []AcquireTrackInput
	Reviewed    *bool
}

// AlbumAcquireInput mirrors startAlbumAcquisition opts.
type AlbumAcquireInput struct {
	Root        string
	Format      string
	AudioSource string
	Reviewed    *bool
}

// AcquisitionService mirrors MusicAcquisitionService.
type AcquisitionService struct {
	Deps           AcquisitionDeps
	YouTube        AudioSource
	youtubeDefault *YouTubeAudioSource
	tidalOverride  AudioSource
	nativeTidal    *TidalClient
	externalTidal  *ExternalTidalProvider
}

// NewAcquisitionService creates the acquisition service.
func NewAcquisitionService(deps AcquisitionDeps) *AcquisitionService {
	yt := NewYouTubeAudioSource(deps.YtdlpPath)
	return &AcquisitionService{Deps: deps, youtubeDefault: yt, YouTube: yt}
}

// ConfigureSources mirrors configureSources.
func (s *AcquisitionService) ConfigureSources(youtube, tidal AudioSource) {
	if youtube != nil {
		s.YouTube = youtube
	} else {
		s.YouTube = s.youtubeDefault
	}
	if tidal != nil {
		s.tidalOverride = tidal
	}
}

func (s *AcquisitionService) db() *db.Raw { return s.Deps.DB }

func (s *AcquisitionService) downloadsRoot() string {
	base := s.Deps.StorageDir
	if base == "" {
		base = "/storage"
	}
	return filepath.Join(base, "downloads", "music-acquisitions")
}

func (s *AcquisitionService) loadTidalData(ctx context.Context) (*TidalIntegrationData, error) {
	if s.Deps.GetIntegration == nil {
		return nil, nil
	}
	value, err := s.Deps.GetIntegration(ctx, "tidal")
	if err != nil || value == nil {
		return nil, err
	}
	if data, ok := value.(*TidalIntegrationData); ok {
		return data, nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil, err
	}
	var data TidalIntegrationData
	if err := json.Unmarshal(encoded, &data); err != nil {
		return nil, err
	}
	return &data, nil
}

func (s *AcquisitionService) tidalStore() TidalStore {
	return tidalStoreFuncs{
		load: func(ctx context.Context) (*TidalIntegrationData, error) { return s.loadTidalData(ctx) },
		save: func(ctx context.Context, data *TidalIntegrationData) error {
			if data == nil {
				if s.Deps.DeleteIntegration == nil {
					return nil
				}
				return s.Deps.DeleteIntegration(ctx, "tidal")
			}
			if s.Deps.SaveIntegration == nil {
				return nil
			}
			return s.Deps.SaveIntegration(ctx, "tidal", data)
		},
	}
}

type tidalStoreFuncs struct {
	load func(context.Context) (*TidalIntegrationData, error)
	save func(context.Context, *TidalIntegrationData) error
}

func (t tidalStoreFuncs) Load(ctx context.Context) (*TidalIntegrationData, error) {
	return t.load(ctx)
}
func (t tidalStoreFuncs) Save(ctx context.Context, data *TidalIntegrationData) error {
	return t.save(ctx, data)
}

func (s *AcquisitionService) isExternalTidal() bool {
	return strings.TrimSpace(os.Getenv("WHYDAH_TIDAL_PROVIDER")) != ""
}

func (s *AcquisitionService) externalProvider() *ExternalTidalProvider {
	script := strings.TrimSpace(os.Getenv("WHYDAH_TIDAL_PROVIDER"))
	if script == "" {
		return nil
	}
	if s.externalTidal == nil {
		configDir := os.Getenv("WHYDAH_TIDAL_CONFIG_DIR")
		if configDir == "" {
			storage := s.Deps.StorageDir
			if storage == "" {
				storage = "/storage"
			}
			configDir = filepath.Join(storage, "..", "config", "music", "tidal")
		}
		s.externalTidal = NewExternalTidalProvider(script, os.Getenv("WHYDAH_TIDAL_PYTHON"), configDir)
	}
	return s.externalTidal
}

func (s *AcquisitionService) tidalClient() *TidalClient {
	if s.nativeTidal == nil {
		s.nativeTidal = NewTidalClient(s.tidalStore())
	}
	return s.nativeTidal
}

func (s *AcquisitionService) tidalSource() AudioSource {
	if s.tidalOverride != nil {
		return s.tidalOverride
	}
	if s.isExternalTidal() {
		return s.externalProvider()
	}
	return &TidalAudioSource{Client: s.tidalClient()}
}

func externalErrorText(err error, sourceName, action string) string {
	detail := strings.TrimSpace(err.Error())
	redactRe := regexp.MustCompile(`(?i)(access_token|refresh_token|authorization|device_code)=([^&\s]+)`)
	detail = redactRe.ReplaceAllString(detail, "$1=[redacted]")
	if len(detail) > 600 {
		detail = detail[:600]
	}
	if detail == "" {
		detail = "The provider returned no diagnostic detail."
	}
	message := detail
	if sourceName != "" && action != "" {
		message = sourceName + " " + action + " failed: " + detail
	}
	lower := strings.ToLower(message)
	if strings.Contains(lower, "session") || strings.Contains(lower, "log in") || strings.Contains(lower, "login") || strings.Contains(lower, "authoriz") {
		return message + " Open Settings > Music to verify or reconnect the source, or choose another download source."
	}
	return message + " Review the source settings and provider response, then try again."
}

// TidalStatus mirrors tidalStatus.
func (s *AcquisitionService) TidalStatus(ctx context.Context) (TidalStatus, error) {
	if s.isExternalTidal() {
		provider := s.externalProvider()
		payload, err := provider.Status(ctx)
		if err != nil {
			return TidalStatus{Available: true, LoggedIn: false, TokenPresent: false, Quality: provider.GetQuality(), VerificationState: "unavailable", Detail: externalErrorText(err, "", "")}, nil
		}
		verificationState := "not_checked"
		if anyToString(payload["verification_state"]) == "verified" {
			verificationState = "verified"
		} else if anyToString(payload["verification_state"]) == "failed" {
			verificationState = "failed"
		}
		available := true
		if value, ok := payload["available"].(bool); ok {
			available = value
		}
		detail := anyToString(payload["detail"])
		if detail == "" {
			detail = "External TIDAL provider"
		}
		quality := firstNonEmpty(anyToString(payload["quality"]), provider.GetQuality())
		return TidalStatus{
			Available: available, LoggedIn: false, TokenPresent: anyBool(payload["token_present"]),
			Quality: quality, VerificationState: verificationState, Detail: detail,
		}, nil
	}
	return s.tidalClient().Status(ctx)
}

// TidalVerify mirrors tidalVerify.
func (s *AcquisitionService) TidalVerify(ctx context.Context) (TidalStatus, error) {
	if s.isExternalTidal() {
		provider := s.externalProvider()
		payload, err := provider.Verify(ctx)
		if err != nil {
			return TidalStatus{Available: true, LoggedIn: false, TokenPresent: true, Quality: provider.GetQuality(), VerificationState: "failed", Detail: externalErrorText(err, "", "")}, nil
		}
		state := "not_checked"
		if anyToString(payload["verification_state"]) == "verified" {
			state = "verified"
		} else if anyToString(payload["verification_state"]) == "failed" {
			state = "failed"
		}
		var verifiedAt *int64
		if value := anyInt64(payload["verified_at"]); value != 0 {
			verifiedAt = &value
		}
		quality := firstNonEmpty(anyToString(payload["quality"]), provider.GetQuality())
		return TidalStatus{
			Available: true, LoggedIn: state == "verified", TokenPresent: anyBool(payload["token_present"]),
			Quality: quality, VerificationState: state, VerifiedAt: verifiedAt, Detail: anyToString(payload["detail"]),
		}, nil
	}
	return s.tidalClient().Verify(ctx)
}

// TidalBeginLogin mirrors tidalBeginLogin.
func (s *AcquisitionService) TidalBeginLogin(ctx context.Context) (TidalBeginLoginResult, error) {
	if s.isExternalTidal() {
		payload, err := s.externalProvider().BeginLogin(ctx)
		if err != nil {
			return TidalBeginLoginResult{}, err
		}
		return TidalBeginLoginResult{
			Started: anyBool(payload["started"]), Reason: anyToString(payload["reason"]), Error: anyToString(payload["error"]),
		}, nil
	}
	return s.tidalClient().BeginLogin(ctx), nil
}

// TidalLoginStatus mirrors tidalLoginStatus.
func (s *AcquisitionService) TidalLoginStatus(ctx context.Context) (any, error) {
	if s.isExternalTidal() {
		payload, err := s.externalProvider().LoginStatus(ctx)
		if err != nil {
			return map[string]any{"phase": "done", "result": "failed", "error": externalErrorText(err, "", ""), "lines": []any{}}, nil
		}
		return payload, nil
	}
	return s.tidalClient().LoginStatus(), nil
}

// TidalDisconnect mirrors tidalDisconnect.
func (s *AcquisitionService) TidalDisconnect(ctx context.Context) error {
	if s.isExternalTidal() {
		return s.externalProvider().Disconnect(ctx)
	}
	return s.tidalClient().Disconnect(ctx)
}

// IsExternalTidalProvider mirrors isExternalTidalProvider.
func (s *AcquisitionService) IsExternalTidalProvider() bool { return s.isExternalTidal() }

func (s *AcquisitionService) requireNativeTidal() (*TidalClient, error) {
	if s.isExternalTidal() {
		return nil, tidalErr("tidal_external", "TIDAL discography is only available with the native TIDAL connection.")
	}
	return s.tidalClient(), nil
}

func (s *AcquisitionService) TidalSearchArtists(ctx context.Context, query string) ([]TidalArtistSummary, error) {
	client, err := s.requireNativeTidal()
	if err != nil {
		return nil, err
	}
	return client.SearchArtists(ctx, query, 10)
}

func (s *AcquisitionService) TidalSearchTrackDetails(ctx context.Context, query string, limit int) ([]TidalTrackSearchItem, error) {
	client, err := s.requireNativeTidal()
	if err != nil {
		return nil, err
	}
	return client.SearchTrackDetails(ctx, query, limit)
}

func (s *AcquisitionService) TidalArtistAlbums(ctx context.Context, artistID string) ([]TidalAlbumSummary, error) {
	client, err := s.requireNativeTidal()
	if err != nil {
		return nil, err
	}
	return client.GetArtistAlbums(ctx, artistID)
}

func (s *AcquisitionService) TidalAlbum(ctx context.Context, albumID string) (TidalAlbumDetail, error) {
	client, err := s.requireNativeTidal()
	if err != nil {
		return TidalAlbumDetail{}, err
	}
	return client.GetAlbum(ctx, albumID)
}

// SetTidalQuality mirrors setTidalQuality.
func (s *AcquisitionService) SetTidalQuality(ctx context.Context, quality string) error {
	if s.isExternalTidal() {
		s.externalProvider().SetQuality(quality)
		return nil
	}
	client := s.tidalClient()
	client.SetQuality(quality)
	data, err := s.loadTidalData(ctx)
	if err != nil {
		return err
	}
	if data == nil {
		data = &TidalIntegrationData{}
	}
	data.Quality = client.GetQuality()
	if s.Deps.SaveIntegration != nil {
		return s.Deps.SaveIntegration(ctx, "tidal", data)
	}
	return nil
}

func (s *AcquisitionService) effectiveAudioSource(ctx context.Context) (string, error) {
	if s.Deps.Settings == nil {
		return "automatic", nil
	}
	prefs, err := s.Deps.Settings.Load(ctx, false)
	if err != nil {
		return "", err
	}
	data, err := s.loadTidalData(ctx)
	if err != nil {
		return "", err
	}
	quality := prefs.Music.TidalQuality
	if data != nil && data.Quality != "" {
		quality = data.Quality
	}
	if !s.isExternalTidal() {
		s.tidalClient().SetQuality(quality)
	} else {
		s.externalProvider().SetQuality(quality)
	}
	return prefs.Music.DownloadSource, nil
}

// SourceFor mirrors sourceFor.
func (s *AcquisitionService) SourceFor(ctx context.Context, preference string) (AudioSource, error) {
	if _, err := s.effectiveAudioSource(ctx); err != nil {
		return nil, err
	}
	normalized := strings.ToLower(strings.TrimSpace(preference))
	if normalized == "automatic" {
		normalized = ""
	}
	if normalized == "youtube" {
		return s.YouTube, nil
	}
	if normalized == "tidal" {
		return s.tidalSource(), nil
	}
	if normalized != "" {
		return nil, apierr.New("music_acquisition_source", "Unknown audio source: "+preference, http.StatusBadRequest, nil)
	}
	effective := "automatic"
	if s.Deps.Settings != nil {
		prefs, err := s.Deps.Settings.Load(ctx, false)
		if err != nil {
			return nil, err
		}
		effective = prefs.Music.DownloadSource
	}
	if effective == "youtube" {
		return s.YouTube, nil
	}
	if effective == "tidal" {
		return s.tidalSource(), nil
	}
	return NewPriorityAudioSource(s.tidalSource(), s.YouTube), nil
}

func (s *AcquisitionService) mapJob(row map[string]any) AcquisitionJobView {
	sourceKind := valString(row, "source_kind")
	if sourceKind == "" {
		sourceKind = "link"
	}
	state := valString(row, "state")
	if state == "" {
		state = "queued"
	}
	return AcquisitionJobView{
		ID: valString(row, "id"), DedupKey: valString(row, "dedup_key"), SourceURL: valString(row, "source_url"),
		SourceKind: sourceKind, Title: valString(row, "title"), Root: valString(row, "root"),
		Format: valString(row, "format"), AudioSource: valString(row, "audio_source"), State: state,
		TrackCount: rowInt(row, "track_count"), CompletedCount: rowInt(row, "completed_count"),
		Error: valString(row, "error"), AcknowledgedAt: nullableInt64(row, "acknowledged_at"),
		CreatedAt: anyInt64(row["created_at"]), UpdatedAt: anyInt64(row["updated_at"]),
	}
}

// ResolveRoot mirrors resolveRoot.
func (s *AcquisitionService) ResolveRoot(ctx context.Context, rootInput string) (string, error) {
	roots, err := s.Deps.EnsureMusicRoots(ctx)
	if err != nil {
		return "", err
	}
	if len(roots) == 0 {
		return "", apierr.New("music_root_invalid", "No music roots are configured.", http.StatusBadRequest, nil)
	}
	requested := strings.TrimSpace(rootInput)
	if requested == "" {
		return roots[0].Path, nil
	}
	for _, root := range roots {
		if root.Path == requested || root.ID == requested {
			return root.Path, nil
		}
	}
	normalized, err := filepath.Abs(requested)
	if err != nil {
		normalized = requested
	}
	for _, root := range roots {
		rootAbs, err := filepath.Abs(root.Path)
		if err != nil {
			rootAbs = root.Path
		}
		if normalized == rootAbs || strings.HasPrefix(normalized, rootAbs+string(os.PathSeparator)) {
			return normalized, nil
		}
	}
	return "", apierr.New("music_root_invalid", "Not a configured music root: "+requested, http.StatusBadRequest, nil)
}

func normalizeAudioSourcePreference(value string) (string, error) {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" || normalized == "automatic" {
		return "", nil
	}
	if normalized == "tidal" || normalized == "youtube" {
		return normalized, nil
	}
	return "", apierr.New("music_acquisition_source", "Unknown audio source: "+value, http.StatusBadRequest, nil)
}

// StartAcquisition mirrors startAcquisition.
func (s *AcquisitionService) StartAcquisition(ctx context.Context, input AcquireInput) (AcquisitionJobView, error) {
	if len(input.Tracks) == 0 {
		return AcquisitionJobView{}, apierr.New("music_nothing_to_do", "At least one track is required.", http.StatusBadRequest, nil)
	}
	if len(input.Tracks) > 100 {
		return AcquisitionJobView{}, apierr.New("music_acquisition_limit", "At most 100 tracks can be queued at once.", http.StatusBadRequest, nil)
	}
	root, err := s.ResolveRoot(ctx, input.Root)
	if err != nil {
		return AcquisitionJobView{}, err
	}
	audioSource, err := normalizeAudioSourcePreference(input.AudioSource)
	if err != nil {
		return AcquisitionJobView{}, err
	}
	dedupKey := input.DedupKey
	if dedupKey == "" && input.SourceURL != "" {
		dedupKey = "url:" + input.SourceURL
	}
	if len(dedupKey) > 300 {
		dedupKey = dedupKey[:300]
	}
	if dedupKey != "" {
		active, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_jobs WHERE dedup_key = ? AND state IN ('queued','running') ORDER BY created_at DESC LIMIT 1`, dedupKey)
		if err != nil {
			return AcquisitionJobView{}, err
		}
		if active != nil {
			if valString(active, "audio_source") != audioSource {
				return AcquisitionJobView{}, apierr.New("music_acquisition_source_conflict", "An active job for this request uses a different download source.", http.StatusConflict, nil)
			}
			return s.mapJob(active), nil
		}
	}
	jobID := ids.NewULID()
	now := nowMs()
	sourceKind := input.SourceKind
	if sourceKind == "" {
		sourceKind = "link"
	}
	format := strings.TrimSpace(input.Format)
	if _, err := s.db().Exec(ctx,
		`INSERT INTO music_acquisition_jobs (id, dedup_key, source_url, source_kind, title, root, format, audio_source, state, track_count, completed_count, error, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?, 0, '', ?, ?)`,
		jobID, dedupKey, input.SourceURL, sourceKind, input.Title, root, format, audioSource, len(input.Tracks), now, now); err != nil {
		return AcquisitionJobView{}, err
	}
	for i, track := range input.Tracks {
		title := strings.TrimSpace(track.Title)
		artist := strings.TrimSpace(track.Artist)
		album := strings.TrimSpace(track.Album)
		if album == "" {
			album = "Singles"
		}
		albumArtist := strings.TrimSpace(track.AlbumArtist)
		if albumArtist == "" {
			albumArtist = artist
		}
		if title == "" || artist == "" {
			return AcquisitionJobView{}, apierr.New("music_track_invalid", fmt.Sprintf("Track %d needs a title and artist.", i+1), http.StatusBadRequest, nil)
		}
		searchQuery := strings.TrimSpace(track.SearchQuery)
		if searchQuery == "" {
			searchQuery = strings.TrimSpace(albumArtist + " " + title)
		}
		sourceURL := strings.TrimSpace(track.SourceURL)
		if searchQuery == "" && sourceURL == "" {
			return AcquisitionJobView{}, apierr.New("music_track_invalid", fmt.Sprintf("Track %d needs a search query or source URL.", i+1), http.StatusBadRequest, nil)
		}
		trackNumber := track.TrackNumber
		if trackNumber < 1 {
			trackNumber = i + 1
		}
		discNumber := track.DiscNumber
		if discNumber < 1 {
			discNumber = 1
		}
		duration := track.DurationMs
		if duration < 0 {
			duration = 0
		}
		var year any
		if track.Year != nil {
			year = *track.Year
		}
		var targetAlbumID, targetTrackID any
		if track.TargetAlbumID != "" {
			targetAlbumID = track.TargetAlbumID
		}
		if track.TargetTrackID != "" {
			targetTrackID = track.TargetTrackID
		}
		if _, err := s.db().Exec(ctx,
			`INSERT INTO music_acquisition_tracks (id, job_id, position, title, artist, album, album_artist, year, track_number, disc_number, duration_ms, cover_url, source_url, search_query, version_qualifiers,
			   target_album_id, target_track_id, recording_id, release_group_id, state, error, created_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'queued', '', ?, ?)`,
			ids.NewULID(), jobID, i+1, title, artist, album, albumArtist, year, trackNumber, discNumber, duration,
			track.CoverURL, sourceURL, searchQuery, strings.Join(AudioVersionQualifiers(title), ","),
			targetAlbumID, targetTrackID, track.RecordingID, track.ReleaseGroupID, now, now); err != nil {
			return AcquisitionJobView{}, err
		}
	}
	row, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_jobs WHERE id = ?`, jobID)
	if err != nil || row == nil {
		return AcquisitionJobView{}, err
	}
	return s.mapJob(row), nil
}

// StartAlbumAcquisition mirrors startAlbumAcquisition.
func (s *AcquisitionService) StartAlbumAcquisition(ctx context.Context, albumID string, opts AlbumAcquireInput) (AcquisitionJobView, error) {
	if opts.Reviewed != nil && !*opts.Reviewed {
		return AcquisitionJobView{}, apierr.New("music_review_required", "Queuing an album download requires reviewed: true.", http.StatusBadRequest, nil)
	}
	albumRow, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_albums WHERE id = ?`, albumID)
	if err != nil {
		return AcquisitionJobView{}, err
	}
	if albumRow == nil {
		return AcquisitionJobView{}, apierr.New("music_album_not_found", "Album not found", http.StatusNotFound, nil)
	}
	artistRow, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_artists WHERE id = ?`, valString(albumRow, "artist_id"))
	if err != nil {
		return AcquisitionJobView{}, err
	}
	if artistRow == nil {
		return AcquisitionJobView{}, apierr.New("music_artist_not_found", "Artist not found", http.StatusNotFound, nil)
	}
	album := mapAlbum(albumRow)
	artist := mapArtist(artistRow)
	trackRows, err := queryMaps(ctx, s.db(), `SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc ASC, number ASC`, albumID)
	if err != nil {
		return AcquisitionJobView{}, err
	}
	if len(trackRows) == 0 {
		return AcquisitionJobView{}, apierr.New("music_nothing_to_do", "This album has no tracks loaded yet.", http.StatusBadRequest, nil)
	}
	var tidalStatus *TidalStatus
	if status, err := s.TidalStatus(ctx); err == nil {
		tidalStatus = &status
	}
	useTidalTrackIDs := tidalStatus != nil && tidalStatus.TokenPresent && opts.AudioSource != "youtube"
	inputs := []AcquireTrackInput{}
	for _, trackRow := range trackRows {
		track := mapTrack(trackRow)
		existing, err := queryMapOne(ctx, s.db(), `SELECT COUNT(*) AS n FROM music_files WHERE track_id = ? AND variant_role = 'primary'`, track.ID)
		if err != nil {
			return AcquisitionJobView{}, err
		}
		if existing != nil && rowInt(existing, "n") > 0 {
			continue
		}
		sourceURL := ""
		if useTidalTrackIDs && track.TidalID != "" {
			sourceURL = "https://tidal.com/browse/track/" + track.TidalID
		}
		releaseGroupID := ""
		if !strings.HasPrefix(album.MusicBrainzID, "local-") {
			releaseGroupID = album.MusicBrainzID
		}
		inputs = append(inputs, AcquireTrackInput{
			TargetAlbumID: album.ID, TargetTrackID: track.ID, RecordingID: track.RecordingID,
			TrackMusicBrainzID: track.MusicBrainzID, ReleaseGroupID: releaseGroupID,
			Title: track.Title, Artist: artist.Name, Album: album.Title, AlbumArtist: artist.Name,
			Year: album.Year, TrackNumber: track.Number, DiscNumber: track.Disc, DurationMs: track.DurationMs,
			CoverURL: album.CoverURL, SourceURL: sourceURL, SearchQuery: artist.Name + " " + track.Title,
		})
	}
	if len(inputs) == 0 {
		return AcquisitionJobView{}, apierr.New("music_nothing_to_do", "Every track on this album already has a file.", http.StatusBadRequest, nil)
	}
	if len(inputs) > 100 {
		inputs = inputs[:100]
	}
	sourceURL := ""
	if !strings.HasPrefix(album.MusicBrainzID, "local-") {
		sourceURL = "https://musicbrainz.org/release-group/" + album.MusicBrainzID
	}
	return s.StartAcquisition(ctx, AcquireInput{
		DedupKey: "album:" + album.ID, SourceURL: sourceURL, SourceKind: "album",
		Title: artist.Name + " — " + album.Title, Root: opts.Root, Format: opts.Format, AudioSource: opts.AudioSource,
		Tracks: inputs, Reviewed: opts.Reviewed,
	})
}

// ListAcquisitions mirrors listAcquisitions.
func (s *AcquisitionService) ListAcquisitions(ctx context.Context, page, limit int) (map[string]any, error) {
	if limit < 1 {
		limit = 25
	}
	if limit > 100 {
		limit = 100
	}
	if page < 1 {
		page = 1
	}
	totalRow, err := queryMapOne(ctx, s.db(), `SELECT COUNT(*) AS n FROM music_acquisition_jobs`)
	if err != nil {
		return nil, err
	}
	rows, err := queryMaps(ctx, s.db(), `SELECT * FROM music_acquisition_jobs ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, limit, (page-1)*limit)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		job := s.mapJob(row)
		item := structToMap(job)
		item["needsAttention"] = job.State == "failed" && job.AcknowledgedAt == nil
		items = append(items, item)
	}
	total := 0
	if totalRow != nil {
		total = rowInt(totalRow, "n")
	}
	return map[string]any{"items": items, "total": total}, nil
}

func parseEvidence(raw string) any {
	if raw == "" {
		return map[string]any{}
	}
	var parsed any
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return map[string]any{}
	}
	return parsed
}

// GetAcquisition mirrors getAcquisition.
func (s *AcquisitionService) GetAcquisition(ctx context.Context, id string) (map[string]any, error) {
	row, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_jobs WHERE id = ?`, id)
	if err != nil || row == nil {
		return nil, err
	}
	tracks, err := queryMaps(ctx, s.db(), `SELECT * FROM music_acquisition_tracks WHERE job_id = ? ORDER BY position ASC`, id)
	if err != nil {
		return nil, err
	}
	trackItems := make([]map[string]any, 0, len(tracks))
	for _, track := range tracks {
		trackItems = append(trackItems, map[string]any{
			"id": valString(track, "id"), "position": rowInt(track, "position"), "title": valString(track, "title"),
			"artist": valString(track, "artist"), "album": valString(track, "album"), "albumArtist": valString(track, "album_artist"),
			"durationMs": anyInt64(track["duration_ms"]), "trackNumber": defaultInt(rowInt(track, "track_number"), 1),
			"discNumber": defaultInt(rowInt(track, "disc_number"), 1), "state": valString(track, "state"),
			"error": valString(track, "error"), "sourceUrl": valString(track, "source_url"),
			"selectedSourceId": valString(track, "selected_source_id"), "selectedSourceUrl": valString(track, "selected_source_url"),
			"musicFileId": nullableString(track, "music_file_id"), "importJobId": nullableString(track, "import_job_id"),
			"evidence": parseEvidence(valString(track, "candidate_evidence_json")),
		})
	}
	return map[string]any{"job": s.mapJob(row), "tracks": trackItems}, nil
}

// RetryAcquisition mirrors retryAcquisition.
func (s *AcquisitionService) RetryAcquisition(ctx context.Context, id string) (AcquisitionJobView, error) {
	row, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_jobs WHERE id = ?`, id)
	if err != nil {
		return AcquisitionJobView{}, err
	}
	if row == nil {
		return AcquisitionJobView{}, apierr.New("music_acquisition_not_found", "Acquisition job not found", http.StatusNotFound, nil)
	}
	state := valString(row, "state")
	if state == "queued" || state == "running" {
		return AcquisitionJobView{}, apierr.New("music_acquisition_active", "This job is still running.", http.StatusConflict, nil)
	}
	failed, err := queryMapOne(ctx, s.db(), `SELECT COUNT(*) AS n FROM music_acquisition_tracks WHERE job_id = ? AND state = 'failed'`, id)
	if err != nil {
		return AcquisitionJobView{}, err
	}
	if failed == nil || rowInt(failed, "n") == 0 {
		return AcquisitionJobView{}, apierr.New("music_nothing_to_do", "There are no failed tracks to retry.", http.StatusBadRequest, nil)
	}
	now := nowMs()
	if _, err := s.db().Exec(ctx, `UPDATE music_acquisition_tracks SET state = 'queued', error = '', updated_at = ? WHERE job_id = ? AND state = 'failed'`, now, id); err != nil {
		return AcquisitionJobView{}, err
	}
	if _, err := s.db().Exec(ctx, `UPDATE music_acquisition_jobs SET state = 'queued', error = '', acknowledged_at = NULL, updated_at = ? WHERE id = ?`, now, id); err != nil {
		return AcquisitionJobView{}, err
	}
	updated, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_jobs WHERE id = ?`, id)
	if err != nil || updated == nil {
		return AcquisitionJobView{}, err
	}
	return s.mapJob(updated), nil
}

// RetryTrack mirrors retryTrack.
func (s *AcquisitionService) RetryTrack(ctx context.Context, jobID, trackID string, sourceURL string, reviewed *bool) (AcquisitionJobView, error) {
	if reviewed != nil && !*reviewed {
		return AcquisitionJobView{}, apierr.New("music_review_required", "Retrying a track requires reviewed: true.", http.StatusBadRequest, nil)
	}
	job, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_jobs WHERE id = ?`, jobID)
	if err != nil {
		return AcquisitionJobView{}, err
	}
	if job == nil {
		return AcquisitionJobView{}, apierr.New("music_acquisition_not_found", "Acquisition job not found", http.StatusNotFound, nil)
	}
	state := valString(job, "state")
	if state == "queued" || state == "running" {
		return AcquisitionJobView{}, apierr.New("music_acquisition_active", "This job is still running.", http.StatusConflict, nil)
	}
	track, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_tracks WHERE id = ? AND job_id = ?`, trackID, jobID)
	if err != nil {
		return AcquisitionJobView{}, err
	}
	if track == nil {
		return AcquisitionJobView{}, apierr.New("music_acquisition_track_not_found", "Track not found", http.StatusNotFound, nil)
	}
	if valString(track, "state") != "failed" {
		return AcquisitionJobView{}, apierr.New("music_acquisition_state", "Only failed tracks can be retried.", http.StatusConflict, nil)
	}
	trimmed := strings.TrimSpace(sourceURL)
	if trimmed != "" && (len(trimmed) > 2048 || strings.ContainsAny(trimmed, "\x00\r\n")) {
		return AcquisitionJobView{}, apierr.New("music_track_invalid", "The replacement source URL is invalid.", http.StatusBadRequest, nil)
	}
	now := nowMs()
	if trimmed != "" {
		_, err = s.db().Exec(ctx, `UPDATE music_acquisition_tracks SET state = 'queued', error = '', import_job_id = NULL, source_url = ?, updated_at = ? WHERE id = ?`, trimmed, now, trackID)
	} else {
		_, err = s.db().Exec(ctx, `UPDATE music_acquisition_tracks SET state = 'queued', error = '', import_job_id = NULL, updated_at = ? WHERE id = ?`, now, trackID)
	}
	if err != nil {
		return AcquisitionJobView{}, err
	}
	if _, err := s.db().Exec(ctx, `UPDATE music_acquisition_jobs SET state = 'queued', error = '', acknowledged_at = NULL, updated_at = ? WHERE id = ?`, now, jobID); err != nil {
		return AcquisitionJobView{}, err
	}
	updated, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_jobs WHERE id = ?`, jobID)
	if err != nil || updated == nil {
		return AcquisitionJobView{}, err
	}
	return s.mapJob(updated), nil
}

// AcknowledgeAcquisition mirrors acknowledgeAcquisition.
func (s *AcquisitionService) AcknowledgeAcquisition(ctx context.Context, id string) (AcquisitionJobView, error) {
	row, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_jobs WHERE id = ?`, id)
	if err != nil {
		return AcquisitionJobView{}, err
	}
	if row == nil {
		return AcquisitionJobView{}, apierr.New("music_acquisition_not_found", "Acquisition job not found", http.StatusNotFound, nil)
	}
	state := valString(row, "state")
	if state != "failed" && state != "completed" {
		return AcquisitionJobView{}, apierr.New("music_acquisition_state", "Only finished jobs can be acknowledged.", http.StatusConflict, nil)
	}
	now := nowMs()
	if _, err := s.db().Exec(ctx, `UPDATE music_acquisition_jobs SET acknowledged_at = ?, updated_at = ? WHERE id = ?`, now, now, id); err != nil {
		return AcquisitionJobView{}, err
	}
	updated, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_jobs WHERE id = ?`, id)
	if err != nil || updated == nil {
		return AcquisitionJobView{}, err
	}
	return s.mapJob(updated), nil
}

func (s *AcquisitionService) refreshJob(ctx context.Context, jobID string) {
	row, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_jobs WHERE id = ?`, jobID)
	if err != nil || row == nil {
		return
	}
	counts, err := queryMaps(ctx, s.db(), `SELECT state, COUNT(*) AS n FROM music_acquisition_tracks WHERE job_id = ? GROUP BY state`, jobID)
	if err != nil {
		return
	}
	byState := map[string]int{}
	total := 0
	for _, entry := range counts {
		n := rowInt(entry, "n")
		byState[valString(entry, "state")] = n
		total += n
	}
	completed := byState["completed"]
	pending := byState["queued"] + byState["downloading"] + byState["importing"]
	state := "failed"
	errorText := ""
	if pending > 0 {
		state = "running"
	} else if completed == total && total > 0 {
		state = "completed"
	} else if completed > 0 {
		state = "failed"
		errorText = fmt.Sprintf("%d of %d tracks completed. Retry the failed tracks.", completed, total)
	} else {
		state = "failed"
		errorText = "No tracks completed."
	}
	_, _ = s.db().Exec(ctx, `UPDATE music_acquisition_jobs SET state = ?, completed_count = ?, error = ?, updated_at = ? WHERE id = ?`, state, completed, errorText, nowMs(), jobID)
}

// RunQueue mirrors runQueue.
func (s *AcquisitionService) RunQueue(ctx context.Context, maxMs int64, maxTracks int) (map[string]any, error) {
	started := nowMs()
	if maxMs <= 0 {
		maxMs = 30 * 60_000
	}
	if maxTracks <= 0 {
		maxTracks = 200
	}
	s.reconcileStale(ctx)
	processed, completed, failed := 0, 0, 0
	for processed < maxTracks && nowMs()-started < maxMs {
		if _, err := s.db().Exec(ctx,
			`UPDATE music_acquisition_tracks SET state = 'downloading', error = '', updated_at = ?
			 WHERE id = (SELECT id FROM music_acquisition_tracks WHERE state = 'queued' ORDER BY id ASC LIMIT 1) AND state = 'queued'`, nowMs()); err != nil {
			return nil, err
		}
		row, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_tracks WHERE state = 'downloading' ORDER BY updated_at DESC, id DESC LIMIT 1`)
		if err != nil {
			return nil, err
		}
		if row == nil {
			break
		}
		ok, err := s.processTrack(ctx, row)
		if err != nil {
			ok = false
		}
		processed++
		if ok {
			completed++
		} else {
			failed++
		}
		s.refreshJob(ctx, valString(row, "job_id"))
	}
	remainingRow, err := queryMapOne(ctx, s.db(), `SELECT COUNT(*) AS n FROM music_acquisition_tracks WHERE state IN ('queued','downloading','importing')`)
	if err != nil {
		return nil, err
	}
	remaining := 0
	if remainingRow != nil {
		remaining = rowInt(remainingRow, "n")
	}
	return map[string]any{"processed": processed, "completed": completed, "failed": failed, "remaining": remaining}, nil
}

func (s *AcquisitionService) reconcileStale(ctx context.Context) {
	now := nowMs()
	cutoff := now - 2*60*60*1000
	_, _ = s.db().Exec(ctx,
		`UPDATE music_acquisition_tracks SET state = 'failed', error = 'The download did not finish. Retry the failed tracks.', updated_at = ?
		 WHERE state IN ('downloading','importing') AND updated_at < ?`, now, cutoff)
}

func (s *AcquisitionService) reuseRecording(ctx context.Context, track map[string]any) (string, error) {
	targetTrackID := valString(track, "target_track_id")
	if targetTrackID != "" {
		rows, err := queryMaps(ctx, s.db(), `SELECT id FROM music_files WHERE track_id = ? AND variant_role = 'primary' LIMIT 2`, targetTrackID)
		if err != nil {
			return "", err
		}
		if len(rows) == 1 {
			return valString(rows[0], "id"), nil
		}
		if len(rows) > 1 {
			return "", apierr.New("music_acquisition_review", "More than one local file matches this track; resolve it before downloading.", http.StatusConflict, nil)
		}
	}
	recordingID := valString(track, "recording_id")
	if IsGenuineMusicBrainzID(recordingID) {
		releaseGroupID := valString(track, "release_group_id")
		var rows []map[string]any
		var err error
		if releaseGroupID != "" {
			rows, err = queryMaps(ctx, s.db(), `SELECT f.id FROM music_files f JOIN music_tracks t ON t.id = f.track_id JOIN music_albums al ON al.id = t.album_id
			 WHERE t.recording_id = ? AND al.musicbrainz_id = ? AND f.variant_role = 'primary' LIMIT 2`, recordingID, releaseGroupID)
		} else {
			rows, err = queryMaps(ctx, s.db(), `SELECT f.id FROM music_files f JOIN music_tracks t ON t.id = f.track_id
			 WHERE t.recording_id = ? AND f.variant_role = 'primary' LIMIT 2`, recordingID)
		}
		if err != nil {
			return "", err
		}
		if len(rows) == 1 {
			return valString(rows[0], "id"), nil
		}
		if len(rows) > 1 {
			return "", apierr.New("music_acquisition_review", "More than one local recording matches this request; choose a source explicitly.", http.StatusConflict, nil)
		}
	}
	return "", nil
}

func (s *AcquisitionService) failTrack(ctx context.Context, trackID, message, attemptID string) bool {
	now := nowMs()
	if len(message) > 1000 {
		message = message[:1000]
	}
	_, _ = s.db().Exec(ctx, `UPDATE music_acquisition_tracks SET state = 'failed', error = ?, updated_at = ? WHERE id = ?`, message, now, trackID)
	if attemptID != "" {
		outcome := message
		if len(outcome) > 500 {
			outcome = outcome[:500]
		}
		_, _ = s.db().Exec(ctx, `UPDATE music_acquisition_attempts SET outcome = ? WHERE id = ?`, outcome, attemptID)
	}
	return false
}

func insideDir(directory, filePath string) bool {
	dir, err1 := filepath.Abs(directory)
	full, err2 := filepath.Abs(filePath)
	if err1 != nil || err2 != nil {
		return false
	}
	if full == dir {
		return true
	}
	return strings.HasPrefix(full, dir+string(os.PathSeparator))
}

var bareVideoID = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

func (s *AcquisitionService) processTrack(ctx context.Context, track map[string]any) (bool, error) {
	trackID := valString(track, "id")
	jobID := valString(track, "job_id")
	job, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_acquisition_jobs WHERE id = ?`, jobID)
	if err != nil {
		return s.failTrack(ctx, trackID, "The acquisition job no longer exists.", ""), nil
	}
	if job == nil {
		return s.failTrack(ctx, trackID, "The acquisition job no longer exists.", ""), nil
	}
	reused, err := s.reuseRecording(ctx, track)
	if err != nil {
		return s.failTrack(ctx, trackID, errorText(err), ""), nil
	}
	if reused != "" {
		_, _ = s.db().Exec(ctx, `UPDATE music_acquisition_tracks SET state = 'completed', error = '', music_file_id = ?, updated_at = ? WHERE id = ?`, reused, nowMs(), trackID)
		return true, nil
	}
	source, err := s.SourceFor(ctx, valString(job, "audio_source"))
	if err != nil {
		return s.failTrack(ctx, trackID, errorText(err), ""), nil
	}
	staging := filepath.Join(s.downloadsRoot(), jobID, trackID)
	_ = os.RemoveAll(staging)
	if err := os.MkdirAll(staging, 0o700); err != nil {
		return s.failTrack(ctx, trackID, errorText(err), ""), nil
	}
	sourceID := strings.TrimSpace(valString(track, "source_url"))
	explicitSource := strings.TrimSpace(valString(job, "audio_source"))
	if explicitSource != "" && valString(job, "source_kind") == "deezer_album" && strings.Contains(strings.ToLower(sourceID), "deezer.com/") {
		sourceID = ""
	}
	if sourceID != "" && !source.Owns(sourceID) {
		if !bareVideoID.MatchString(sourceID) && !strings.Contains(strings.ToLower(sourceID), "tidal.com/") {
			sourceID = ""
		}
	}
	evidenceJSON := "{}"
	if sourceID == "" {
		query := strings.TrimSpace(valString(track, "search_query"))
		if query == "" {
			query = strings.TrimSpace(valString(track, "artist") + " " + valString(track, "title"))
		}
		candidates, err := source.Search(ctx, query, 10)
		if err != nil {
			return s.failTrack(ctx, trackID, externalErrorText(err, source.Name(), "search"), ""), nil
		}
		request := AudioMatchRequest{
			Title: valString(track, "title"), Artist: valString(track, "artist"),
			Version: valString(track, "version_qualifiers"), DurationMs: anyInt64(track["duration_ms"]),
		}
		selection := EvaluateAudioCandidates(candidates, request)
		encoded, _ := json.Marshal(map[string]any{"reason": selection.Reason, "decisions": selection.Decisions})
		evidenceJSON = string(encoded)
		if len(evidenceJSON) > 256*1024 {
			return s.failTrack(ctx, trackID, "The candidate evidence was too large to record.", ""), nil
		}
		_, _ = s.db().Exec(ctx, `UPDATE music_acquisition_tracks SET candidate_evidence_json = ?, updated_at = ? WHERE id = ?`, evidenceJSON, nowMs(), trackID)
		if selection.Chosen == nil {
			return s.failTrack(ctx, trackID, "Selection needs review: "+selection.Reason, ""), nil
		}
		sourceID = selection.Chosen.ID
	} else {
		evidenceJSON = `{"reason":"Explicit source id","decisions":[]}`
	}
	attemptID := ids.NewULID()
	selectedURL := sourceID
	if !strings.HasPrefix(sourceID, "http") {
		selectedURL = "https://www.youtube.com/watch?v=" + sourceID
	}
	_, _ = s.db().Exec(ctx, `UPDATE music_acquisition_tracks SET selected_source_id = ?, selected_source_url = ?, updated_at = ? WHERE id = ?`, sourceID, selectedURL, nowMs(), trackID)
	_, _ = s.db().Exec(ctx, `INSERT INTO music_acquisition_attempts (id, track_id, attempted_at, source_id, source_url, outcome, evidence_json) VALUES (?, ?, ?, ?, ?, 'selected', ?)`, attemptID, trackID, nowMs(), sourceID, selectedURL, evidenceJSON)
	downloaded, err := source.Download(ctx, sourceID, staging, "source")
	if err != nil {
		return s.failTrack(ctx, trackID, externalErrorText(err, source.Name(), "download"), attemptID), nil
	}
	if !insideDir(staging, downloaded.Path) {
		return s.failTrack(ctx, trackID, "The provider download left its dedicated folder; nothing was imported.", attemptID), nil
	}
	info, err := os.Lstat(downloaded.Path)
	if err != nil || !info.Mode().IsRegular() {
		return s.failTrack(ctx, trackID, "The provider download produced no audio file.", attemptID), nil
	}
	importedFileID, _, err := s.importDownloadedFile(ctx, job, track, downloaded.Path)
	if err != nil {
		return s.failTrack(ctx, trackID, errorText(err), ""), nil
	}
	_, _ = s.db().Exec(ctx, `UPDATE music_acquisition_tracks SET state = 'completed', error = '', music_file_id = ?, updated_at = ? WHERE id = ?`, importedFileID, nowMs(), trackID)
	_ = os.RemoveAll(staging)
	return true, nil
}

func stagingRandomName(ext string) string {
	return ".whydah-music-" + randomHex(8) + ext
}

func (s *AcquisitionService) importDownloadedFile(ctx context.Context, job, track map[string]any, downloadedPath string) (string, string, error) {
	root, err := s.ResolveRoot(ctx, valString(job, "root"))
	if err != nil {
		return "", "", err
	}
	probed, err := ProbeTags(ctx, downloadedPath, ToolOptions{FFprobePath: s.Deps.FFprobePath})
	if err != nil {
		return "", "", err
	}
	workingPath := downloadedPath
	conversionTemp := ""
	if s.Deps.Settings != nil {
		prefs, err := s.Deps.Settings.Load(ctx, false)
		if err == nil && prefs.Music.TranscodingEnabled && s.Deps.ProfileForImport != nil && s.Deps.ConvertForImport != nil {
			var profile *MusicQualityProfile
			var err error
			targetAlbumID := valString(track, "target_album_id")
			profile, err = s.Deps.ProfileForImport(ctx, valString(job, "format"), targetAlbumID)
			if err != nil && s.Deps.Logger != nil {
				s.Deps.Logger.Warn("music import profile resolution failed; keeping the original file", "err", err)
			}
			if err == nil && profile != nil && profile.Codec != CodecOriginal {
				decision := DecideConversion(probed.Format, probed.Bitrate, *profile)
				if decision.Needed {
					extForProfile := ".opus"
					switch profile.Codec {
					case CodecFLAC:
						extForProfile = ".flac"
					case CodecMP3:
						extForProfile = ".mp3"
					case CodecAAC:
						extForProfile = ".m4a"
					}
					tempPath := filepath.Join(filepath.Dir(downloadedPath), ".whydah-music-import-"+randomHex(6)+extForProfile)
					if convErr := s.Deps.ConvertForImport(ctx, downloadedPath, tempPath, *profile); convErr != nil {
						if s.Deps.Logger != nil {
							s.Deps.Logger.Warn("music import conversion failed; keeping the original file", "err", convErr)
						}
					} else {
						conversionTemp = tempPath
						workingPath = tempPath
					}
				}
			}
		} else if err != nil && s.Deps.Logger != nil {
			s.Deps.Logger.Warn("music import profile resolution failed; keeping the original file", "err", err)
		}
	}
	defer func() {
		if conversionTemp != "" {
			_ = os.Remove(conversionTemp)
		}
	}()
	ext := strings.ToLower(filepath.Ext(workingPath))
	if ext == "" {
		ext = "." + probed.Format
	}
	disc := defaultInt(rowInt(track, "disc_number"), 1)
	number := defaultInt(rowInt(track, "track_number"), 1)
	var year *int
	if track["year"] != nil {
		value := anyInt(track["year"])
		year = &value
	}
	maxDisc := 1
	trackTotal := 0
	recordingID := valString(track, "recording_id")
	targetAlbumID := valString(track, "target_album_id")
	targetTrackID := valString(track, "target_track_id")
	var artistID, artistName, albumID, albumTitle, trackID, trackTitle, trackMBID string
	if targetAlbumID != "" && targetTrackID != "" {
		albumRow, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_albums WHERE id = ?`, targetAlbumID)
		if err != nil {
			return "", "", err
		}
		trackRow, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_tracks WHERE id = ?`, targetTrackID)
		if err != nil {
			return "", "", err
		}
		var artistRow map[string]any
		if albumRow != nil {
			artistRow, err = queryMapOne(ctx, s.db(), `SELECT * FROM music_artists WHERE id = ?`, valString(albumRow, "artist_id"))
			if err != nil {
				return "", "", err
			}
		}
		if albumRow == nil || trackRow == nil || artistRow == nil {
			return "", "", errors.New("The target catalog album or track no longer exists.")
		}
		album := mapAlbum(albumRow)
		artist := mapArtist(artistRow)
		mappedTrack := mapTrack(trackRow)
		artistID, artistName, albumID, albumTitle = artist.ID, artist.Name, album.ID, album.Title
		trackID, trackTitle = mappedTrack.ID, mappedTrack.Title
		disc, number = mappedTrack.Disc, mappedTrack.Number
		if album.Year != nil {
			year = album.Year
		}
		trackMBID = mappedTrack.MusicBrainzID
		if mappedTrack.RecordingID != "" {
			recordingID = mappedTrack.RecordingID
		}
		stats, err := queryMapOne(ctx, s.db(), `SELECT MAX(disc) AS max_disc, COUNT(*) AS count FROM music_tracks WHERE album_id = ?`, albumID)
		if err != nil {
			return "", "", err
		}
		if stats != nil {
			if value := rowInt(stats, "max_disc"); value > 0 {
				maxDisc = value
			}
			trackTotal = rowInt(stats, "count")
		}
	} else {
		duration := anyInt64(track["duration_ms"])
		if duration == 0 {
			duration = probed.DurationMs
		}
		resultArtist, resultAlbum, resultTrack, err := s.Deps.Catalog.EnsureLocalTrackFromTags(ctx, LocalTrackIdentityInput{
			ArtistName: valString(track, "artist"), AlbumArtist: firstNonEmpty(valString(track, "album_artist"), valString(track, "artist")),
			AlbumTitle: valString(track, "album"), Title: valString(track, "title"), Disc: disc, Number: number,
			DurationMs: duration, Year: year, CoverURL: valString(track, "cover_url"), RecordingID: recordingID,
			ReleaseGroupMbID: valString(track, "release_group_id"),
		}, false)
		if err != nil {
			return "", "", err
		}
		artistID, artistName, albumID, albumTitle = resultArtist.ID, resultArtist.Name, resultAlbum.ID, resultAlbum.Title
		trackID, trackTitle = resultTrack.ID, resultTrack.Title
		disc, number = resultTrack.Disc, resultTrack.Number
		if resultAlbum.Year != nil {
			year = resultAlbum.Year
		}
		trackMBID = resultTrack.MusicBrainzID
		if resultTrack.RecordingID != "" {
			recordingID = resultTrack.RecordingID
		}
		stats, err := queryMapOne(ctx, s.db(), `SELECT MAX(disc) AS max_disc, COUNT(*) AS count FROM music_tracks WHERE album_id = ?`, albumID)
		if err != nil {
			return "", "", err
		}
		if stats != nil {
			if value := rowInt(stats, "max_disc"); value > 0 {
				maxDisc = value
			}
			trackTotal = rowInt(stats, "count")
		}
	}
	prefix := fmt.Sprintf("%02d", number)
	if maxDisc > 1 {
		prefix = fmt.Sprintf("%d-%02d", disc, number)
	}
	destinationRelative := SafeName(artistName) + "/" + SafeName(albumTitle) + "/" + prefix + " " + SafeName(trackTitle) + ext
	destinationDir := filepath.Join(root, SafeName(artistName), SafeName(albumTitle))
	if err := os.MkdirAll(destinationDir, 0o755); err != nil {
		return "", "", err
	}
	destinationAbsoluteBase := filepath.Join(root, filepath.FromSlash(destinationRelative))
	existingFile, err := s.Deps.Library.FindFileByPath(ctx, root, destinationRelative)
	if err != nil {
		return "", "", err
	}
	downloadBytes, err := os.ReadFile(downloadedPath)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(downloadBytes)
	downloadSha := hex.EncodeToString(sum[:])
	if existingFile != nil && existingFile.Sha256 == downloadSha {
		return existingFile.ID, existingFile.AlbumID, nil
	}
	counter := 2
	destinationAbsolute := destinationAbsoluteBase
	for {
		if _, err := os.Lstat(destinationAbsolute); err != nil {
			break
		}
		if counter > 99 {
			return "", "", errors.New("Could not find a free destination filename.")
		}
		base := strings.TrimSuffix(filepath.Base(destinationRelative), ext)
		destinationRelative = SafeName(artistName) + "/" + SafeName(albumTitle) + "/" + base + " (" + itoa(counter) + ")" + ext
		destinationAbsolute = filepath.Join(root, filepath.FromSlash(destinationRelative))
		counter++
	}
	stagePath := filepath.Join(destinationDir, stagingRandomName(ext))
	defer os.Remove(stagePath)
	releaseGroup := valString(track, "release_group_id")
	trackArtist := firstNonEmpty(valString(track, "artist"), artistName)
	fields := TagWriteFields{
		Artist:      strPtr(trackArtist),
		AlbumArtist: strPtr(firstNonEmpty(valString(track, "album_artist"), valString(track, "artist"), artistName)),
		Album:       strPtr(albumTitle), Title: strPtr(trackTitle), Track: intPtr(number), Disc: intPtr(disc),
	}
	if trackTotal > 0 {
		fields.TrackTotal = intPtr(trackTotal)
	}
	if maxDisc > 1 {
		fields.DiscTotal = intPtr(maxDisc)
	}
	if year != nil {
		fields.Year = intPtr(*year)
	}
	if IsGenuineMusicBrainzID(releaseGroup) {
		fields.MusicbrainzReleaseGroupID = strPtr(releaseGroup)
	}
	if IsGenuineMusicBrainzID(trackMBID) {
		fields.MusicbrainzTrackID = strPtr(trackMBID)
	}
	if IsGenuineMusicBrainzID(recordingID) {
		fields.MusicbrainzRecordingID = strPtr(recordingID)
	}
	if artistRow, err := queryMapOne(ctx, s.db(), `SELECT musicbrainz_id FROM music_artists WHERE id = ?`, artistID); err == nil && artistRow != nil {
		if mbid := valString(artistRow, "musicbrainz_id"); IsGenuineMusicBrainzID(mbid) {
			fields.MusicbrainzArtistID = strPtr(mbid)
		}
	}
	if err := WriteTags(ctx, workingPath, stagePath, fields, ToolOptions{FFmpegPath: s.Deps.FFmpegPath}); err != nil {
		return "", "", err
	}
	stagedDoc, err := ProbeTags(ctx, stagePath, ToolOptions{FFprobePath: s.Deps.FFprobePath})
	if err != nil {
		return "", "", err
	}
	if mismatch := VerifyTagDocument(stagedDoc, fields); mismatch != nil {
		return "", "", errors.New("The written tags did not verify: " + *mismatch)
	}
	if err := publishExclusive(stagePath, destinationAbsolute); err != nil {
		return "", "", err
	}
	stagedBytes, err := os.ReadFile(destinationAbsolute)
	if err != nil {
		return "", "", err
	}
	mtime := nowMs()
	if info, err := os.Lstat(destinationAbsolute); err == nil {
		mtime = info.ModTime().UnixMilli()
	}
	stagedDoc.Mtime = &mtime
	sum = sha256.Sum256(stagedBytes)
	file, err := s.Deps.Library.RegisterFile(ctx, RegisterFileInput{
		ArtistID: artistID, AlbumID: albumID, TrackID: &trackID, Root: root,
		RelativePath: destinationRelative, SizeBytes: int64(len(stagedBytes)), Sha256: hex.EncodeToString(sum[:]),
		Tags: stagedDoc, Origin: "download", SourceName: filepath.Base(downloadedPath),
	}, true)
	if err != nil {
		return "", "", err
	}
	return file.ID, albumID, nil
}

// LinkPreview mirrors linkPreview.
func (s *AcquisitionService) LinkPreview(ctx context.Context, input string) (LinkPreview, error) {
	provider, _ := DetectLink(input)
	if provider == "youtube" {
		if preview, err := PreviewLink(ctx, input, LinkDeps{Tidal: s.tidalSource(), YoutubedlpPath: s.Deps.YtdlpPath}); err == nil {
			return preview, nil
		}
	}
	return PreviewLink(ctx, input, LinkDeps{YoutubedlpPath: s.Deps.YtdlpPath})
}

// LinkAcquisitionInput mirrors createLinkAcquisition input.
type LinkAcquisitionInput struct {
	URL          string
	TrackIndices []int
	Root         string
	Format       string
	AudioSource  string
	Reviewed     *bool
}

// CreateLinkAcquisition mirrors createLinkAcquisition.
func (s *AcquisitionService) CreateLinkAcquisition(ctx context.Context, input LinkAcquisitionInput) (AcquisitionJobView, error) {
	if input.Reviewed != nil && !*input.Reviewed {
		return AcquisitionJobView{}, apierr.New("music_review_required", "Creating a link download requires reviewed: true.", http.StatusBadRequest, nil)
	}
	preview, err := s.LinkPreview(ctx, input.URL)
	if err != nil {
		return AcquisitionJobView{}, err
	}
	indices := []int{}
	if len(input.TrackIndices) > 0 {
		seen := map[int]bool{}
		for _, index := range input.TrackIndices {
			if index >= 0 && index < len(preview.Tracks) && !seen[index] {
				seen[index] = true
				indices = append(indices, index)
			}
		}
	} else {
		for i := range preview.Tracks {
			indices = append(indices, i)
		}
	}
	if len(indices) == 0 {
		return AcquisitionJobView{}, apierr.New("music_nothing_to_do", "Select at least one track to download.", http.StatusBadRequest, nil)
	}
	tracks := make([]AcquireTrackInput, 0, len(indices))
	for _, index := range indices {
		tracks = append(tracks, previewTrackToInput(preview.Tracks[index]))
	}
	dedupKey := ""
	if preview.SourceURL != "" {
		dedupKey = "url:" + preview.SourceURL
	} else {
		title := strings.ToLower(preview.Title)
		if len(title) > 200 {
			title = title[:200]
		}
		dedupKey = "search:" + title
	}
	sourceKind := preview.Provider + "_" + preview.Kind
	if preview.Provider == "search" {
		sourceKind = "search"
	}
	return s.StartAcquisition(ctx, AcquireInput{
		DedupKey: dedupKey, SourceURL: preview.SourceURL, SourceKind: sourceKind, Title: preview.Title,
		Root: input.Root, Format: input.Format, AudioSource: input.AudioSource, Tracks: tracks, Reviewed: input.Reviewed,
	})
}

var tidalSourceURLPattern = regexp.MustCompile(`^https://(?:www\.)?tidal\.com/`)

func previewTrackToInput(track PreviewTrack) AcquireTrackInput {
	sourceURL := ""
	if bareVideoID.MatchString(track.SourceURL) || tidalSourceURLPattern.MatchString(track.SourceURL) {
		sourceURL = track.SourceURL
	}
	artistName := track.Artist
	albumArtist := track.AlbumArtist
	if albumArtist == "" {
		albumArtist = derefString(PrimaryArtistName(artistName))
	}
	if albumArtist == "" {
		albumArtist = artistName
	}
	album := track.Album
	if album == "" {
		album = "Singles"
	}
	trackNumber := track.TrackNumber
	if trackNumber == 0 {
		trackNumber = track.Position
	}
	if trackNumber == 0 {
		trackNumber = 1
	}
	discNumber := track.DiscNumber
	if discNumber == 0 {
		discNumber = 1
	}
	searchQuery := strings.TrimSpace(track.SearchQuery)
	if searchQuery == "" {
		searchQuery = strings.TrimSpace(artistName + " " + track.Title)
	}
	return AcquireTrackInput{
		Title: track.Title, Artist: artistName, Album: album, AlbumArtist: albumArtist, Year: track.Year,
		TrackNumber: trackNumber, DiscNumber: discNumber, DurationMs: track.DurationMs, CoverURL: track.CoverURL,
		SourceURL: sourceURL, SearchQuery: searchQuery,
	}
}

// Charts mirrors charts.
func (s *AcquisitionService) Charts(ctx context.Context, limit int, force ...bool) (map[string]any, error) {
	chart, err := discoveryCache(ctx, s.db(), "charts:"+strconv.Itoa(limit), len(force) > 0 && force[0], func([]ChartTrack) time.Duration {
		return musicDiscoveryChartTTL
	}, func() ([]ChartTrack, error) {
		return FetchDeezerChart(ctx, limit, LinkDeps{})
	})
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(chart))
	for _, track := range chart {
		inLibrary, err := s.IsInLibrary(ctx, track.Artist, track.Title)
		if err != nil {
			return nil, err
		}
		item := structToMap(track)
		item["inLibrary"] = inLibrary
		out = append(out, item)
	}
	return map[string]any{"tracks": out}, nil
}

// IsInLibrary mirrors isInLibrary.
func (s *AcquisitionService) IsInLibrary(ctx context.Context, artist, title string) (bool, error) {
	rows, err := queryMaps(ctx, s.db(),
		`SELECT t.title, a.name AS artist_name FROM music_tracks t
		 JOIN music_albums al ON al.id = t.album_id JOIN music_artists a ON a.id = al.artist_id
		 WHERE EXISTS (SELECT 1 FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary')`)
	if err != nil {
		return false, err
	}
	titleKey := NormalizeMatchName(title)
	artistKey := NormalizeArtistName(artist, nil)
	for _, row := range rows {
		if NormalizeMatchName(valString(row, "title")) == titleKey && NormalizeArtistName(valString(row, "artist_name"), nil) == artistKey {
			return true, nil
		}
	}
	return false, nil
}

// MonitorSettings mirrors monitorSettings.
type MonitorSettings struct {
	Enabled       bool   `json:"enabled"`
	IntervalHours int    `json:"intervalHours"`
	NextRun       int64  `json:"nextRun"`
	LastRun       int64  `json:"lastRun"`
	LastError     string `json:"lastError"`
}

// MonitorSettingsResult mirrors monitorSettings.
func (s *AcquisitionService) MonitorSettings(ctx context.Context) (MonitorSettings, error) {
	row, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_monitor_settings WHERE id = 1`)
	if err != nil {
		return MonitorSettings{}, err
	}
	if row == nil {
		return MonitorSettings{IntervalHours: 24}, nil
	}
	interval := rowInt(row, "interval_hours")
	if interval == 0 {
		interval = 24
	}
	return MonitorSettings{
		Enabled: anyBool(row["enabled"]), IntervalHours: interval, NextRun: anyInt64(row["next_run"]),
		LastRun: anyInt64(row["last_run"]), LastError: valString(row, "last_error"),
	}, nil
}

// MonitorPatch mirrors updateMonitorSettings patch.
type MonitorPatch struct {
	Enabled       *bool
	IntervalHours *int
}

// UpdateMonitorSettings mirrors updateMonitorSettings.
func (s *AcquisitionService) UpdateMonitorSettings(ctx context.Context, patch MonitorPatch) (MonitorSettings, error) {
	current, err := s.MonitorSettings(ctx)
	if err != nil {
		return MonitorSettings{}, err
	}
	enabled := current.Enabled
	if patch.Enabled != nil {
		enabled = *patch.Enabled
	}
	intervalHours := current.IntervalHours
	if patch.IntervalHours != nil {
		intervalHours = *patch.IntervalHours
	}
	if intervalHours < 1 {
		intervalHours = 1
	}
	if intervalHours > 168 {
		intervalHours = 168
	}
	nextRun := int64(0)
	if enabled {
		nextRun = current.NextRun
		if nextRun == 0 {
			nextRun = nowMs() + int64(intervalHours)*3600_000
		}
	}
	if _, err := s.db().Exec(ctx, `UPDATE music_monitor_settings SET enabled = ?, interval_hours = ?, next_run = ?, updated_at = ? WHERE id = 1`, anyBoolToInt(enabled), intervalHours, nextRun, nowMs()); err != nil {
		return MonitorSettings{}, err
	}
	return s.MonitorSettings(ctx)
}

func anyBoolToInt(value bool) int {
	if value {
		return 1
	}
	return 0
}

// ListMonitorSources mirrors listMonitorSources.
func (s *AcquisitionService) ListMonitorSources(ctx context.Context) (map[string]any, error) {
	rows, err := queryMaps(ctx, s.db(), `SELECT * FROM music_monitor_sources ORDER BY created_at ASC, id ASC`)
	if err != nil {
		return nil, err
	}
	items := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		items = append(items, map[string]any{
			"id": valString(row, "id"), "url": valString(row, "url"), "title": valString(row, "title"),
			"kind": valString(row, "kind"), "provider": valString(row, "provider"), "enabled": anyBool(row["enabled"]),
			"lastChecked": anyInt64(row["last_checked"]), "lastError": valString(row, "last_error"),
			"createdAt": anyInt64(row["created_at"]), "updatedAt": anyInt64(row["updated_at"]),
		})
	}
	return map[string]any{"items": items, "total": len(items)}, nil
}

// AddMonitorSource mirrors addMonitorSource.
func (s *AcquisitionService) AddMonitorSource(ctx context.Context, url string) (map[string]any, error) {
	trimmed := strings.TrimSpace(url)
	if trimmed == "" || len(trimmed) > 2048 {
		return nil, apierr.New("music_monitor_url", "Enter a public playlist or artist link.", http.StatusBadRequest, nil)
	}
	preview, err := s.LinkPreview(ctx, trimmed)
	if err != nil {
		return nil, err
	}
	existing, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_monitor_sources WHERE url = ?`, trimmed)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}
	id := ids.NewULID()
	now := nowMs()
	title := preview.Title
	if len([]rune(title)) > 200 {
		title = string([]rune(title)[:200])
	}
	if _, err := s.db().Exec(ctx,
		`INSERT INTO music_monitor_sources (id, url, title, kind, provider, enabled, last_checked, last_error, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, 1, 0, '', ?, ?)`,
		id, trimmed, title, preview.Kind, preview.Provider, now, now); err != nil {
		return nil, err
	}
	return map[string]any{"id": id, "url": trimmed, "title": title, "kind": preview.Kind, "provider": preview.Provider, "enabled": true}, nil
}

// UpdateMonitorSource mirrors updateMonitorSource.
func (s *AcquisitionService) UpdateMonitorSource(ctx context.Context, id string, enabled *bool) (map[string]any, error) {
	row, err := queryMapOne(ctx, s.db(), `SELECT * FROM music_monitor_sources WHERE id = ?`, id)
	if err != nil {
		return nil, err
	}
	if row == nil {
		return nil, apierr.New("music_monitor_not_found", "Monitor source not found", http.StatusNotFound, nil)
	}
	value := anyBool(row["enabled"])
	if enabled != nil {
		value = *enabled
	}
	if _, err := s.db().Exec(ctx, `UPDATE music_monitor_sources SET enabled = ?, updated_at = ? WHERE id = ?`, anyBoolToInt(value), nowMs(), id); err != nil {
		return nil, err
	}
	out := map[string]any{}
	for key, item := range row {
		out[key] = item
	}
	out["enabled"] = value
	return out, nil
}

// DeleteMonitorSource mirrors deleteMonitorSource.
func (s *AcquisitionService) DeleteMonitorSource(ctx context.Context, id string) error {
	if _, err := s.db().Exec(ctx, `DELETE FROM music_monitor_seen WHERE source_id = ?`, id); err != nil {
		return err
	}
	_, err := s.db().Exec(ctx, `DELETE FROM music_monitor_sources WHERE id = ?`, id)
	return err
}

// RunMonitor mirrors runMonitor.
func (s *AcquisitionService) RunMonitor(ctx context.Context, manual bool) (map[string]any, error) {
	settings, err := s.MonitorSettings(ctx)
	if err != nil {
		return nil, err
	}
	if !manual {
		if !settings.Enabled {
			return map[string]any{"checked": 0, "queued": 0, "skipped": true}, nil
		}
		if settings.NextRun != 0 && settings.NextRun > nowMs() {
			return map[string]any{"checked": 0, "queued": 0, "skipped": true}, nil
		}
	}
	sources, err := queryMaps(ctx, s.db(), `SELECT * FROM music_monitor_sources WHERE enabled = 1 ORDER BY created_at ASC`)
	if err != nil {
		return nil, err
	}
	queued, checked := 0, 0
	lastError := ""
	for _, source := range sources {
		checked++
		sourceID := valString(source, "id")
		func() {
			preview, err := s.LinkPreview(ctx, valString(source, "url"))
			if err != nil {
				lastError = err.Error()
				_, _ = s.db().Exec(ctx, `UPDATE music_monitor_sources SET last_checked = ?, last_error = ?, updated_at = ? WHERE id = ?`, nowMs(), truncateString(lastError, 400), nowMs(), sourceID)
				return
			}
			tracks := preview.Tracks
			if len(tracks) > 50 {
				tracks = tracks[:50]
			}
			for _, track := range tracks {
				trackKey := NormalizeArtistName(track.Artist, nil) + "|" + NormalizeMatchName(track.Title)
				seen, err := queryMapOne(ctx, s.db(), `SELECT track_key FROM music_monitor_seen WHERE source_id = ? AND track_key = ?`, sourceID, trackKey)
				if err == nil && seen != nil {
					continue
				}
				_, _ = s.db().Exec(ctx, `INSERT INTO music_monitor_seen (source_id, track_key, first_seen) VALUES (?, ?, ?)`, sourceID, trackKey, nowMs())
				if queued >= 20 {
					continue
				}
				if inLibrary, err := s.IsInLibrary(ctx, track.Artist, track.Title); err == nil && inLibrary {
					continue
				}
				_, err = s.StartAcquisition(ctx, AcquireInput{
					DedupKey: "monitor:" + sourceID + ":" + trackKey, SourceURL: preview.SourceURL, SourceKind: "monitor",
					Title: preview.Title + " — " + track.Title, Tracks: []AcquireTrackInput{previewTrackToInput(track)}, Reviewed: boolPtr(true),
				})
				if err == nil {
					queued++
				}
			}
			_, _ = s.db().Exec(ctx, `UPDATE music_monitor_sources SET last_checked = ?, last_error = '', updated_at = ? WHERE id = ?`, nowMs(), nowMs(), sourceID)
		}()
	}
	intervalHours := settings.IntervalHours
	if intervalHours == 0 {
		intervalHours = 24
	}
	nextRun := nowMs() + int64(intervalHours)*3600_000
	if manual && !settings.Enabled {
		nextRun = 0
	}
	_, _ = s.db().Exec(ctx, `UPDATE music_monitor_settings SET last_run = ?, next_run = ?, last_error = ?, updated_at = ? WHERE id = 1`, nowMs(), nextRun, truncateString(lastError, 400), nowMs())
	return map[string]any{"checked": checked, "queued": queued, "skipped": false}, nil
}

func truncateString(value string, max int) string {
	if len(value) > max {
		return value[:max]
	}
	return value
}

// RunWanted mirrors runWanted.
func (s *AcquisitionService) RunWanted(ctx context.Context, manual bool) (map[string]any, error) {
	if s.Deps.Settings == nil {
		return map[string]any{"skipped": true, "queued": 0, "wanted": 0, "mode": "search"}, nil
	}
	prefs, err := s.Deps.Settings.Load(ctx, false)
	if err != nil {
		return nil, err
	}
	music := prefs.Music
	if !manual && !music.ScheduleEnabled {
		return map[string]any{"skipped": true, "queued": 0, "wanted": 0, "mode": music.ScheduleMode}, nil
	}
	wanted, err := s.Deps.WantedAlbums(ctx, 1, 200)
	if err != nil {
		return nil, err
	}
	total := rowInt(wanted, "total")
	if music.ScheduleMode != "download" {
		return map[string]any{"skipped": false, "queued": 0, "wanted": total, "mode": "search"}, nil
	}
	queued := 0
	items := []map[string]any{}
	switch list := wanted["items"].(type) {
	case []map[string]any:
		items = list
	case []any:
		for _, entry := range list {
			if m, ok := entry.(map[string]any); ok {
				items = append(items, m)
			}
		}
	default:
		if raw, ok := wanted["items"]; ok {
			encoded, _ := json.Marshal(raw)
			_ = json.Unmarshal(encoded, &items)
		}
	}
	if len(items) > 25 {
		items = items[:25]
	}
	for _, album := range items {
		albumID := valString(album, "id")
		_, err := s.StartAlbumAcquisition(ctx, albumID, AlbumAcquireInput{Format: music.DownloadProfile, AudioSource: "", Reviewed: boolPtr(true)})
		if err != nil {
			if s.Deps.Logger != nil {
				s.Deps.Logger.Warn("music wanted download could not queue album", "err", err, "albumId", albumID)
			}
			continue
		}
		queued++
	}
	return map[string]any{"skipped": false, "queued": queued, "wanted": total, "mode": "download"}, nil
}

// TidalDiscographyAccess wrapper implements TidalDiscographyAccess for the service.
type tidalAccess struct{ svc *AcquisitionService }

func (t tidalAccess) Status(ctx context.Context) (bool, string, error) {
	status, err := t.svc.TidalStatus(ctx)
	if err != nil {
		return false, "", err
	}
	connected := status.TokenPresent && status.VerificationState != "failed"
	message := status.Detail
	if message == "" {
		if connected {
			message = "TIDAL connected."
		} else {
			message = "TIDAL is not connected."
		}
	}
	return connected, message, nil
}
func (t tidalAccess) SearchArtists(ctx context.Context, name string, limit int) ([]TidalArtistSummary, error) {
	client, err := t.svc.requireNativeTidal()
	if err != nil {
		return nil, err
	}
	return client.SearchArtists(ctx, name, limit)
}
func (t tidalAccess) ArtistAlbums(ctx context.Context, artistID string) ([]TidalAlbumSummary, error) {
	return t.svc.TidalArtistAlbums(ctx, artistID)
}
func (t tidalAccess) Album(ctx context.Context, albumID string) (TidalAlbumDetail, error) {
	return t.svc.TidalAlbum(ctx, albumID)
}

// DiscographyAccess returns the TidalDiscographyAccess view.
func (s *AcquisitionService) DiscographyAccess() TidalDiscographyAccess {
	return tidalAccess{svc: s}
}

var _ = time.Second
var _ = math.Round
