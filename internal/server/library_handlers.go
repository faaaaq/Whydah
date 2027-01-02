package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
)

var validKinds = map[string]bool{"movie": true, "series": true, "anime": true}

type libraryItem struct {
	ID                    string   `json:"id"`
	Kind                  string   `json:"kind"`
	Title                 string   `json:"title"`
	SortTitle             string   `json:"sortTitle"`
	Year                  *int64   `json:"year"`
	TheatricalReleaseDate *int64   `json:"theatricalReleaseDate"`
	DigitalReleaseDate    *int64   `json:"digitalReleaseDate"`
	PhysicalReleaseDate   *int64   `json:"physicalReleaseDate"`
	Status                string   `json:"status"`
	Monitored             bool     `json:"monitored"`
	RootFolderID          *string  `json:"rootFolderId"`
	QualityProfileID      *string  `json:"qualityProfileId"`
	ReleaseProfileID      *string  `json:"releaseProfileId"`
	TranscodeProfileID    *string  `json:"transcodeProfileId"`
	SubtitleProfileID     *string  `json:"subtitleProfileId"`
	SubtitleAuto          bool     `json:"subtitleAuto"`
	SubtitleUpgrade       bool     `json:"subtitleUpgrade"`
	ContentCategory       string   `json:"contentCategory"`
	Overview              *string  `json:"overview"`
	Images                []any    `json:"images"`
	Tags                  []any    `json:"tags"`
	Genres                []any    `json:"genres"`
	Studios               []any    `json:"studios"`
	Rating                *float64 `json:"rating"`
	IMDBRating            *float64 `json:"imdbRating"`
	RTRating              *float64 `json:"rtRating"`
	Votes                 *int64   `json:"votes"`
	TMDBID                *int64   `json:"tmdbId"`
	TVDBID                *int64   `json:"tvdbId"`
	AnidbID               *int64   `json:"anidbId"`
	IMDBID                *string  `json:"imdbId"`
	RuntimeMs             *int64   `json:"runtimeMs"`
	ExpiresAt             *int64   `json:"expiresAt"`
	CleanupWatchedAt      *int64   `json:"cleanupWatchedAt"`
	CleanupDays           *int64   `json:"cleanupDays"`
	AddedAt               int64    `json:"addedAt"`
	UpdatedAt             int64    `json:"updatedAt"`
	FileCount             *int64   `json:"fileCount,omitempty"`
	EpisodeCount          *int64   `json:"episodeCount,omitempty"`
	MissingCount          *int64   `json:"missingCount,omitempty"`
}

type scannerIface interface{ Scan(...any) error }

func parseJSONArray(raw sql.NullString) ([]any, error) {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
		return []any{}, nil
	}
	var list []any
	if err := json.Unmarshal([]byte(raw.String), &list); err != nil {
		return nil, err
	}
	if list == nil {
		return []any{}, nil
	}
	return list, nil
}

func nullInt64Ptr(v sql.NullInt64) *int64 {
	if !v.Valid {
		return nil
	}
	value := v.Int64
	return &value
}

func nullStringPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	value := v.String
	return &value
}

func scanLibraryItem(row scannerIface, withCounts bool) (libraryItem, error) {
	var item libraryItem
	var year, theatrical, digital, physical sql.NullInt64
	var status, contentCategory sql.NullString
	var monitored, subtitleAuto, subtitleUpgrade int64
	var rootFolder, quality, release, transcode, subtitleProfile, overview sql.NullString
	var imagesRaw, tagsRaw, genresRaw, studiosRaw sql.NullString
	var rating, imdbRating, rtRating sql.NullFloat64
	var votes, tmdbID, tvdbID, anidbID, runtimeMs, expiresAt, cleanupWatched, cleanupDays sql.NullInt64
	var imdbID sql.NullString
	dest := []any{
		&item.ID, &item.Kind, &item.Title, &item.SortTitle, &year,
		&theatrical, &digital, &physical,
		&status, &monitored, &rootFolder, &quality, &release,
		&transcode, &subtitleProfile, &subtitleAuto, &subtitleUpgrade,
		&contentCategory, &overview, &imagesRaw, &tagsRaw, &genresRaw, &studiosRaw,
		&rating, &imdbRating, &rtRating, &votes,
		&tmdbID, &tvdbID, &anidbID, &imdbID,
		&runtimeMs, &expiresAt, &cleanupWatched, &cleanupDays,
		&item.AddedAt, &item.UpdatedAt,
	}
	var fileCount, episodeCount, missingCount sql.NullInt64
	if withCounts {
		dest = append(dest, &fileCount, &episodeCount, &missingCount)
	}
	if err := row.Scan(dest...); err != nil {
		return item, err
	}
	item.Year = nullInt64Ptr(year)
	item.TheatricalReleaseDate = nullInt64Ptr(theatrical)
	item.DigitalReleaseDate = nullInt64Ptr(digital)
	item.PhysicalReleaseDate = nullInt64Ptr(physical)
	item.Status = status.String
	item.Monitored = monitored != 0
	item.RootFolderID = nullStringPtr(rootFolder)
	item.QualityProfileID = nullStringPtr(quality)
	item.ReleaseProfileID = nullStringPtr(release)
	item.TranscodeProfileID = nullStringPtr(transcode)
	item.SubtitleProfileID = nullStringPtr(subtitleProfile)
	item.SubtitleAuto = subtitleAuto != 0
	item.SubtitleUpgrade = subtitleUpgrade != 0
	item.ContentCategory = contentCategory.String
	item.Overview = nullStringPtr(overview)
	images, err := parseJSONArray(imagesRaw)
	if err != nil {
		return item, err
	}
	tags, err := parseJSONArray(tagsRaw)
	if err != nil {
		return item, err
	}
	genres, err := parseJSONArray(genresRaw)
	if err != nil {
		return item, err
	}
	studios, err := parseJSONArray(studiosRaw)
	if err != nil {
		return item, err
	}
	item.Images, item.Tags, item.Genres, item.Studios = images, tags, genres, studios
	if rating.Valid {
		v := rating.Float64
		item.Rating = &v
	}
	if imdbRating.Valid {
		v := imdbRating.Float64
		item.IMDBRating = &v
	}
	if rtRating.Valid {
		v := rtRating.Float64
		item.RTRating = &v
	}
	item.Votes = nullInt64Ptr(votes)
	item.TMDBID = nullInt64Ptr(tmdbID)
	item.TVDBID = nullInt64Ptr(tvdbID)
	item.AnidbID = nullInt64Ptr(anidbID)
	item.IMDBID = nullStringPtr(imdbID)
	item.RuntimeMs = nullInt64Ptr(runtimeMs)
	item.ExpiresAt = nullInt64Ptr(expiresAt)
	item.CleanupWatchedAt = nullInt64Ptr(cleanupWatched)
	item.CleanupDays = nullInt64Ptr(cleanupDays)
	if withCounts {
		fc, ec, mc := fileCount.Int64, episodeCount.Int64, missingCount.Int64
		item.FileCount, item.EpisodeCount, item.MissingCount = &fc, &ec, &mc
	}
	return item, nil
}

const libraryItemColumns = `i.id, i.kind, i.title, i.sort_title, i.year,
  i.theatrical_release_date, i.digital_release_date, i.physical_release_date,
  i.status, i.monitored, i.root_folder_id, i.quality_profile_id, i.release_profile_id,
  i.transcode_profile_id, i.subtitle_profile_id, i.subtitle_auto, i.subtitle_upgrade,
  i.content_category, i.overview, i.images, i.tags, i.genres, i.studios,
  i.rating, i.imdb_rating, i.rt_rating, i.votes, i.tmdb_id, i.tvdb_id, i.anidb_id, i.imdb_id,
  i.runtime_ms, i.expires_at, i.cleanup_watched_at, i.cleanup_days, i.added_at, i.updated_at`

func (s *Server) getLibraryItem(ctx context.Context, id string) (libraryItem, error) {
	row := s.db.QueryRow(ctx, `SELECT `+libraryItemColumns+` FROM library_items i WHERE i.id = ?`, id)
	item, err := scanLibraryItem(row, false)
	if errors.Is(err, sql.ErrNoRows) {
		return item, apierr.NotFound("Library item")
	}
	return item, err
}

func (s *Server) handleModules(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	kinds := s.modules.LibraryKindsForModules()
	writeJSON(w, http.StatusOK, map[string]any{
		"modules": s.modules.All(),
		"capabilities": map[string]any{
			"libraryKinds":              kinds,
			"embeddedEngines":           s.modules.IsEnabled("embedded-engines"),
			"vpn":                       s.modules.IsEnabled("vpn"),
			"restartRequiredForChanges": true,
		},
	})
	return nil
}

func (s *Server) handleGetSettings(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	full, err := s.settings.Full(r.Context())
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, full)
	return nil
}

func (s *Server) handlePatchSettings(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	if err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	updated, err := s.settings.UpdateFull(r.Context(), body)
	if err != nil {
		// Node's zod schema validation surfaces as validation_error.
		var apiErr *apierr.Error
		if errors.As(err, &apiErr) {
			return apiErr
		}
		return apierr.Validation([]map[string]string{{"path": "", "message": err.Error()}})
	}
	keys := make([]string, 0, len(body))
	for key := range body {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	target := strings.Join(keys, ",")
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "settings.update", &target, nil, s.clientIP(r))
	writeJSON(w, http.StatusOK, updated)
	return nil
}

func (s *Server) handleListLibrary(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	query := r.URL.Query()
	kind := query.Get("kind")
	if kind != "" {
		if !validKinds[kind] {
			return validationError("kind", `Invalid option: expected one of ["movie","series","anime"]`)
		}
		if !s.modules.KindEnabled(kind) {
			return apierr.BadRequest("The "+kind+" module is not enabled in this deployment", nil)
		}
	}
	monitoredParam := query.Get("monitored")
	if monitoredParam != "" && monitoredParam != "true" && monitoredParam != "false" {
		return validationError("monitored", `Invalid option: expected one of ["true","false"]`)
	}
	sortParam := query.Get("sort")
	if sortParam != "" && sortParam != "title" && sortParam != "addedAt" && sortParam != "year" {
		return validationError("sort", `Invalid option: expected one of ["title","addedAt","year"]`)
	}
	statusGroup := query.Get("statusGroup")
	if statusGroup != "" {
		switch statusGroup {
		case "released", "upcoming", "airing", "completed":
		default:
			return validationError("statusGroup", `Invalid option: expected one of ["released","upcoming","airing","completed"]`)
		}
	}
	limit := 100
	if raw := query.Get("limit"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 1 || parsed > 10000 {
			return validationError("limit", "Too small: expected number to be >=1")
		}
		limit = parsed
	}
	offset := 0
	if raw := query.Get("offset"); raw != "" {
		parsed, err := strconv.Atoi(raw)
		if err != nil || parsed < 0 {
			return validationError("offset", "Too small: expected number to be >=0")
		}
		offset = parsed
	}

	where := []string{}
	var params []any
	if kind != "" {
		where = append(where, `i.kind = ?`)
		params = append(params, kind)
	} else {
		kinds := s.modules.LibraryKindsForModules()
		if len(kinds) > 0 {
			placeholders := make([]string, len(kinds))
			for i, descriptor := range kinds {
				placeholders[i] = "?"
				params = append(params, descriptor.ID)
			}
			where = append(where, `i.kind IN (`+strings.Join(placeholders, ",")+`)`)
		}
	}
	if monitoredParam != "" {
		where = append(where, `i.monitored = ?`)
		if monitoredParam == "true" {
			params = append(params, 1)
		} else {
			params = append(params, 0)
		}
	}
	if search := query.Get("search"); search != "" {
		where = append(where, `(LOWER(i.title) LIKE ? OR LOWER(i.sort_title) LIKE ?)`)
		like := "%" + strings.ToLower(search) + "%"
		params = append(params, like, like)
	}
	if tag := query.Get("tag"); tag != "" {
		where = append(where, `i.tags LIKE ?`)
		params = append(params, `%"`+tag+`%"`)
	}
	switch statusGroup {
	case "released":
		where = append(where, `i.kind = 'movie' AND LOWER(i.status) = 'released'`)
	case "upcoming":
		where = append(where, `i.kind = 'movie' AND LOWER(i.status) != 'released'`)
	case "airing":
		where = append(where, `i.kind != 'movie' AND LOWER(i.status) IN ('returning series','continuing','in production','planned','pilot','upcoming','running','ongoing','airing')`)
	case "completed":
		where = append(where, `i.kind != 'movie' AND LOWER(i.status) IN ('ended','canceled','cancelled')`)
	}
	clause := ""
	if len(where) > 0 {
		clause = "WHERE " + strings.Join(where, " AND ")
	}
	sortClause := "i.sort_title ASC"
	switch sortParam {
	case "addedAt":
		sortClause = "i.added_at DESC"
	case "year":
		sortClause = "i.year DESC, i.sort_title"
	}
	args := append(append([]any{}, params...), limit, offset)
	rows, err := s.db.Query(r.Context(),
		`SELECT `+libraryItemColumns+`,
			(SELECT COUNT(*) FROM media_files f WHERE f.item_id = i.id AND f.status != 'missing') AS file_count,
			(SELECT COUNT(*) FROM episodes e WHERE e.item_id = i.id AND i.kind != 'movie') AS episode_count,
			(SELECT COUNT(*) FROM episodes e WHERE e.item_id = i.id AND e.has_file = 0 AND e.monitored = 1 AND i.kind != 'movie') AS missing_count
		 FROM library_items i `+clause+` ORDER BY `+sortClause+` LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return err
	}
	defer rows.Close()
	items := []libraryItem{}
	for rows.Next() {
		item, err := scanLibraryItem(rows, true)
		if err != nil {
			return err
		}
		items = append(items, item)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	var total int64
	if err := s.db.QueryRow(r.Context(), `SELECT COUNT(*) AS n FROM library_items i `+clause, params...).Scan(&total); err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": total})
	return nil
}

type itemVersion struct {
	ID               string  `json:"id"`
	ItemID           string  `json:"itemId"`
	Name             string  `json:"name"`
	Kind             string  `json:"kind"`
	QualityProfileID *string `json:"qualityProfileId"`
	ReleaseProfileID *string `json:"releaseProfileId"`
	Monitored        bool    `json:"monitored"`
	IsPreferred      bool    `json:"isPreferred"`
	CreatedAt        int64   `json:"createdAt"`
	HasFile          bool    `json:"hasFile"`
	FilePath         *string `json:"filePath"`
	Size             *int64  `json:"size"`
}

type seasonSummary struct {
	SeasonNumber int64 `json:"seasonNumber"`
	Monitored    bool  `json:"monitored"`
	EpisodeCount int64 `json:"episodeCount"`
	FileCount    int64 `json:"fileCount"`
}

type mediaFileRow struct {
	ID             string  `json:"id"`
	Path           *string `json:"path"`
	Size           int64   `json:"size"`
	Status         string  `json:"status"`
	ParsedSeason   *int64  `json:"parsed_season"`
	ParsedEpisode  *int64  `json:"parsed_episode"`
	ParsedAbsolute *int64  `json:"parsed_absolute"`
}

func (s *Server) handleGetLibraryItem(w http.ResponseWriter, r *http.Request) error {
	ctxAuth, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly)
	if err != nil {
		return err
	}
	id := r.PathValue("id")
	item, err := s.getLibraryItem(r.Context(), id)
	if err != nil {
		return err
	}
	if !s.modules.KindEnabled(item.Kind) {
		return apierr.NotFound("Library item")
	}
	isAdmin := ctxAuth.Role == auth.RoleAdmin
	ctx := r.Context()

	versionRows, err := s.db.Query(ctx,
		`SELECT v.id, v.item_id, v.name, v.kind, v.quality_profile_id, v.release_profile_id, v.monitored, v.is_preferred, v.created_at,
			(SELECT f.path FROM media_files f WHERE f.version_id = v.id AND f.status != 'missing' ORDER BY f.size DESC LIMIT 1),
			(SELECT f.size FROM media_files f WHERE f.version_id = v.id AND f.status != 'missing' ORDER BY f.size DESC LIMIT 1)
		 FROM item_versions v WHERE v.item_id = ? ORDER BY v.created_at`, id)
	if err != nil {
		return err
	}
	versions := []itemVersion{}
	for versionRows.Next() {
		var v itemVersion
		var quality, release, filePath sql.NullString
		var monitored, preferred int64
		var size sql.NullInt64
		if err := versionRows.Scan(&v.ID, &v.ItemID, &v.Name, &v.Kind, &quality, &release, &monitored, &preferred, &v.CreatedAt, &filePath, &size); err != nil {
			versionRows.Close()
			return err
		}
		v.QualityProfileID = nullStringPtr(quality)
		v.ReleaseProfileID = nullStringPtr(release)
		v.Monitored = monitored != 0
		v.IsPreferred = preferred != 0
		v.HasFile = filePath.Valid && filePath.String != ""
		v.Size = nullInt64Ptr(size)
		if isAdmin {
			v.FilePath = nullStringPtr(filePath)
		}
		versions = append(versions, v)
	}
	if err := versionRows.Err(); err != nil {
		versionRows.Close()
		return err
	}
	versionRows.Close()

	seasons := []seasonSummary{}
	if item.Kind != "movie" {
		rows, err := s.db.Query(ctx,
			`SELECT s.season_number, s.monitored,
				(SELECT COUNT(*) FROM episodes e WHERE e.item_id = s.item_id AND e.season_number = s.season_number),
				(SELECT COUNT(*) FROM episodes e WHERE e.item_id = s.item_id AND e.season_number = s.season_number AND e.has_file = 1)
			 FROM seasons s WHERE s.item_id = ? ORDER BY s.season_number`, id)
		if err != nil {
			return err
		}
		for rows.Next() {
			var season seasonSummary
			var monitored int64
			if err := rows.Scan(&season.SeasonNumber, &monitored, &season.EpisodeCount, &season.FileCount); err != nil {
				rows.Close()
				return err
			}
			season.Monitored = monitored != 0
			seasons = append(seasons, season)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
	}

	fileRows, err := s.db.Query(ctx, `SELECT id, path, size, status, parsed_season, parsed_episode, parsed_absolute FROM media_files WHERE item_id = ?`, id)
	if err != nil {
		return err
	}
	files := []mediaFileRow{}
	for fileRows.Next() {
		var f mediaFileRow
		var path sql.NullString
		var season, episode, absolute sql.NullInt64
		if err := fileRows.Scan(&f.ID, &path, &f.Size, &f.Status, &season, &episode, &absolute); err != nil {
			fileRows.Close()
			return err
		}
		if isAdmin {
			f.Path = nullStringPtr(path)
		}
		f.ParsedSeason = nullInt64Ptr(season)
		f.ParsedEpisode = nullInt64Ptr(episode)
		f.ParsedAbsolute = nullInt64Ptr(absolute)
		files = append(files, f)
	}
	if err := fileRows.Err(); err != nil {
		fileRows.Close()
		return err
	}
	fileRows.Close()

	var analysisSize sql.NullInt64
	var videoJSON, hdrJSON, audioJSON, subtitlesJSON, container, audioLangs sql.NullString
	var durationMs, bitrate sql.NullInt64
	analysisErr := s.db.QueryRow(ctx,
		`SELECT mf.size, ma.video, ma.hdr, ma.audio, ma.subtitles, ma.container, ma.duration_ms, ma.bitrate, ma.audio_languages
		 FROM media_files mf JOIN media_analysis ma ON ma.id = mf.analysis_id
		 WHERE mf.item_id = ? AND mf.status != 'missing' AND mf.analysis_id IS NOT NULL
		 ORDER BY mf.size DESC LIMIT 1`, id).Scan(&analysisSize, &videoJSON, &hdrJSON, &audioJSON, &subtitlesJSON, &container, &durationMs, &bitrate, &audioLangs)
	var mediaInfo any
	hasAnalysis := analysisErr == nil
	if hasAnalysis {
		mediaInfo = summarizeMedia(analysisSize, videoJSON, hdrJSON, audioJSON, subtitlesJSON, container, durationMs, bitrate, audioLangs)
	} else if !errors.Is(analysisErr, sql.ErrNoRows) {
		return analysisErr
	}

	analysisPending := false
	if item.Kind == "movie" && !hasAnalysis {
		var pendingID, pendingPath string
		err := s.db.QueryRow(ctx,
			`SELECT id, path FROM media_files WHERE item_id = ? AND status != 'missing' AND analysis_id IS NULL ORDER BY size DESC LIMIT 1`, id).Scan(&pendingID, &pendingPath)
		if err == nil && pendingPath != "" {
			failed, queueErr := s.queueAnalysisDedup(ctx, []analysisFile{{ID: pendingID, Path: pendingPath}})
			if queueErr != nil {
				return queueErr
			}
			analysisPending = !failed["analyze:"+pendingPath]
		} else if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"item":            item,
		"versions":        versions,
		"seasons":         seasons,
		"files":           files,
		"mediaInfo":       mediaInfo,
		"analysisPending": analysisPending,
	})
	return nil
}

func resolutionFromDimensions(width, height int) *int {
	if width >= 3800 {
		value := 2160
		return &value
	}
	if height >= 1000 || width >= 1900 {
		value := 1080
		return &value
	}
	if height >= 700 {
		value := 720
		return &value
	}
	if width > 0 || height > 0 {
		value := 480
		return &value
	}
	return nil
}

func summarizeMedia(size sql.NullInt64, videoJSON, hdrJSON, audioJSON, subtitlesJSON, container sql.NullString, durationMs, bitrate sql.NullInt64, audioLangs sql.NullString) map[string]any {
	parseObj := func(raw sql.NullString) map[string]any {
		if !raw.Valid || raw.String == "" {
			return nil
		}
		var obj map[string]any
		if err := json.Unmarshal([]byte(raw.String), &obj); err != nil {
			return nil
		}
		return obj
	}
	parseList := func(raw sql.NullString) []any {
		if !raw.Valid || raw.String == "" {
			return nil
		}
		var list []any
		if err := json.Unmarshal([]byte(raw.String), &list); err != nil {
			return nil
		}
		return list
	}
	video := parseObj(videoJSON)
	hdr := parseList(hdrJSON)
	audioRaw := parseList(audioJSON)
	subsRaw := parseList(subtitlesJSON)
	declared := parseList(audioLangs)

	intFrom := func(obj map[string]any, key string) *int {
		if obj == nil {
			return nil
		}
		switch v := obj[key].(type) {
		case float64:
			value := int(v)
			return &value
		case int:
			return &v
		}
		return nil
	}
	strFrom := func(obj map[string]any, key string) any {
		if obj == nil {
			return nil
		}
		if value, ok := obj[key].(string); ok && value != "" {
			return value
		}
		return nil
	}
	widthPtr := intFrom(video, "width")
	heightPtr := intFrom(video, "height")
	width, height := 0, 0
	if widthPtr != nil {
		width = *widthPtr
	}
	if heightPtr != nil {
		height = *heightPtr
	}
	var resolution any
	if res := resolutionFromDimensions(width, height); res != nil {
		resolution = *res
	}
	audio := []map[string]any{}
	audioLanguagesSet := map[string]bool{}
	var audioLanguages []string
	addLang := func(value string) {
		if value != "" && value != "und" && !audioLanguagesSet[value] {
			audioLanguagesSet[value] = true
			audioLanguages = append(audioLanguages, value)
		}
	}
	for _, item := range declared {
		if s, ok := item.(string); ok {
			addLang(s)
		}
	}
	for _, item := range audioRaw {
		stream, _ := item.(map[string]any)
		codec := "unknown"
		if value, ok := stream["codec"].(string); ok && value != "" {
			codec = value
		}
		channels := 0
		if value, ok := stream["channels"].(float64); ok {
			channels = int(value)
		}
		var language any
		if value, ok := stream["language"].(string); ok && value != "" {
			language = value
			addLang(value)
		}
		audio = append(audio, map[string]any{"codec": codec, "channels": channels, "language": language})
	}
	subtitles := []map[string]any{}
	subtitleLanguagesSet := map[string]bool{}
	var subtitleLanguages []string
	for _, item := range subsRaw {
		stream, _ := item.(map[string]any)
		codec := "unknown"
		if value, ok := stream["codec"].(string); ok && value != "" {
			codec = value
		}
		var language any
		if value, ok := stream["language"].(string); ok && value != "" {
			language = value
			if value != "und" && !subtitleLanguagesSet[value] {
				subtitleLanguagesSet[value] = true
				subtitleLanguages = append(subtitleLanguages, value)
			}
		}
		forced := false
		if value, ok := stream["forced"].(bool); ok {
			forced = value
		}
		subtitles = append(subtitles, map[string]any{"codec": codec, "language": language, "forced": forced})
	}
	if hdr == nil {
		hdr = []any{}
	}
	if audioLanguages == nil {
		audioLanguages = []string{}
	}
	if subtitleLanguages == nil {
		subtitleLanguages = []string{}
	}
	var widthValue, heightValue any
	if widthPtr != nil {
		widthValue = *widthPtr
	}
	if heightPtr != nil {
		heightValue = *heightPtr
	}
	var videoCodec any = strFrom(video, "codec")
	var containerValue any
	if container.Valid && container.String != "" {
		containerValue = container.String
	}
	var sizeValue, durationValue, bitrateValue any
	if size.Valid {
		sizeValue = size.Int64
	}
	if durationMs.Valid {
		durationValue = durationMs.Int64
	}
	if bitrate.Valid {
		bitrateValue = bitrate.Int64
	}
	return map[string]any{
		"resolution":        resolution,
		"width":             widthValue,
		"height":            heightValue,
		"dynamicRange":      hdr,
		"videoCodec":        videoCodec,
		"audio":             audio,
		"audioLanguages":    audioLanguages,
		"subtitles":         subtitles,
		"subtitleLanguages": subtitleLanguages,
		"container":         containerValue,
		"durationMs":        durationValue,
		"bitrate":           bitrateValue,
		"sizeBytes":         sizeValue,
	}
}

type jobStats struct {
	Queued        int64          `json:"queued"`
	Running       int64          `json:"running"`
	Failed        int64          `json:"failed"`
	ByType        []jobTypeStats `json:"byType"`
	ResourceUsage map[string]any `json:"resourceUsage"`
}

type jobTypeStats struct {
	Type    string `json:"type"`
	Queued  int64  `json:"queued"`
	Running int64  `json:"running"`
	Failed  int64  `json:"failed"`
}

func (s *Server) jobsStats(ctx context.Context) (jobStats, error) {
	stats := jobStats{ByType: []jobTypeStats{}, ResourceUsage: map[string]any{}}
	rows, err := s.db.Query(ctx, `SELECT type, status, COUNT(*) as n FROM jobs
		WHERE status IN ('queued','running') OR (status = 'failed' AND acknowledged_at IS NULL)
		GROUP BY type, status`)
	if err != nil {
		return stats, err
	}
	defer rows.Close()
	byType := map[string]*jobTypeStats{}
	for rows.Next() {
		var typ, status string
		var n int64
		if err := rows.Scan(&typ, &status, &n); err != nil {
			return stats, err
		}
		entry, ok := byType[typ]
		if !ok {
			entry = &jobTypeStats{Type: typ}
			byType[typ] = entry
		}
		switch status {
		case "queued":
			entry.Queued = n
			stats.Queued += n
		case "running":
			entry.Running = n
			stats.Running += n
		case "failed":
			entry.Failed = n
			stats.Failed += n
		}
	}
	if err := rows.Err(); err != nil {
		return stats, err
	}
	for _, entry := range byType {
		stats.ByType = append(stats.ByType, *entry)
	}
	sort.Slice(stats.ByType, func(i, j int) bool { return stats.ByType[i].Type < stats.ByType[j].Type })
	return stats, nil
}

func (s *Server) handleSystemHealth(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	ctx := r.Context()
	dbOK := true
	var okValue int
	if err := s.db.QueryRow(ctx, `SELECT 1 AS ok`).Scan(&okValue); err != nil {
		dbOK = false
	}
	stats, err := s.jobsStats(ctx)
	if err != nil {
		return err
	}
	vpnStatus, err := s.vpnStatus(ctx, false)
	if err != nil {
		return err
	}
	type healthRow struct {
		id     string
		name   string
		health sql.NullString
	}
	collect := func(query string) ([]map[string]any, error) {
		rows, err := s.db.Query(ctx, query)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		out := []map[string]any{}
		for rows.Next() {
			var row healthRow
			if err := rows.Scan(&row.id, &row.name, &row.health); err != nil {
				return nil, err
			}
			var health any
			if row.health.Valid && row.health.String != "" {
				var parsed any
				if err := json.Unmarshal([]byte(row.health.String), &parsed); err == nil {
					health = parsed
				}
			}
			out = append(out, map[string]any{"id": row.id, "name": row.name, "health": health})
		}
		return out, rows.Err()
	}
	indexers, err := collect(`SELECT id, name, health FROM indexers WHERE enabled = 1`)
	if err != nil {
		return err
	}
	clients, err := collect(`SELECT id, name, health FROM download_clients WHERE enabled = 1`)
	if err != nil {
		return err
	}
	alerts := []map[string]any{}
	if !dbOK {
		alerts = append(alerts, map[string]any{"severity": "fatal", "message": "The database is unavailable. Searches, imports and the UI cannot make progress."})
	}
	healthOKFalse := func(items []map[string]any) bool {
		if len(items) == 0 {
			return false
		}
		for _, item := range items {
			health, _ := item["health"].(map[string]any)
			if health == nil {
				return false
			}
			okValue, isBool := health["ok"].(bool)
			if !isBool || okValue {
				return false
			}
		}
		return true
	}
	if healthOKFalse(clients) {
		alerts = append(alerts, map[string]any{"severity": "fatal", "message": "Every enabled download client is unhealthy. Grabs will fail until one reconnects."})
	}
	if healthOKFalse(indexers) {
		alerts = append(alerts, map[string]any{"severity": "warning", "message": "Every enabled indexer is unhealthy. Searches will return no results."})
	}
	var storageResponse any
	if s.storageSvc != nil {
		if overview, overviewErr := s.storageSvc.Overview(ctx); overviewErr == nil {
			roots := make([]map[string]any, 0, len(overview.Roots))
			for _, root := range overview.Roots {
				entry := map[string]any{"path": root.Path, "freeBytes": root.FreeBytes, "belowMinimum": root.BelowMinimum}
				if root.Error != "" {
					entry["error"] = root.Error
					alerts = append(alerts, map[string]any{"severity": "fatal", "message": "Library root " + root.Path + " is unavailable: " + root.Error})
				} else if root.BelowMinimum {
					alerts = append(alerts, map[string]any{"severity": "warning", "message": "Library root " + root.Path + " is below its minimum free space."})
				} else if root.FreeBytes != nil && *root.FreeBytes < 5*1024*1024*1024 {
					alerts = append(alerts, map[string]any{"severity": "warning", "message": "Library root " + root.Path + " has less than 5 GB free."})
				}
				roots = append(roots, entry)
			}
			storageResponse = map[string]any{"roots": roots}
		}
	}
	if s.modules.IsEnabled("vpn") && vpnStatusState(vpnStatus) != "connected" {
		alerts = append(alerts, map[string]any{"severity": "warning", "message": "VPN is not connected. Download engines remain blocked by the killswitch."})
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"uptimeMs":        time.Since(s.startedAt).Milliseconds(),
		"database":        map[string]any{"ok": dbOK, "driver": s.cfg.DB.Driver},
		"jobs":            stats,
		"vpn":             vpnStatus,
		"metadata":        s.metadataService().Health(),
		"indexers":        indexers,
		"downloadClients": clients,
		"storage":         storageResponse,
		"alerts":          alerts,
		"memory":          map[string]any{"rss": 0, "heapTotal": 0, "heapUsed": 0, "external": 0, "arrayBuffers": 0},
	})
	return nil
}
