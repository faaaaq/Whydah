package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/auth"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/httpclient"
	"github.com/faaaaq/whydah/internal/importer"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/naming"
	"github.com/faaaaq/whydah/internal/release"
)

func optionalEpisodeIDs(body map[string]any) ([]string, error) {
	return parseOptionalStringArray(body, "episodeIds")
}

func parseImportMode(body map[string]any) (string, error) {
	mode, err := optionalEnum(body, "mode", []string{"hardlink", "copy", "move"})
	if err != nil {
		return "", err
	}
	if mode == nil {
		return "hardlink", nil
	}
	return *mode, nil
}

func (s *Server) handleImportFile(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	sourcePath, err := requireString(body, "sourcePath", 1, 0)
	if err != nil {
		return err
	}
	itemID, err := requireString(body, "itemId", 0, 0)
	if err != nil {
		return err
	}
	episodeIDs, err := optionalEpisodeIDs(body)
	if err != nil {
		return err
	}
	versionID, err := nullableStringField(body, "versionId")
	if err != nil {
		return err
	}
	mode, err := parseImportMode(body)
	if err != nil {
		return err
	}
	removeSource, err := optionalBool(body, "removeSource")
	if err != nil {
		return err
	}
	isUpgrade, err := optionalBool(body, "isUpgrade")
	if err != nil {
		return err
	}
	if s.importerSvc == nil {
		return apierr.New("internal_error", "Import service is not available", http.StatusInternalServerError, nil)
	}
	result, err := s.importerSvc.ImportFile(r.Context(), importer.ImportFileInput{
		SourcePath: sourcePath, ItemID: itemID, EpisodeIDs: episodeIDs, VersionID: versionID, Mode: mode,
		RemoveSource: removeSource != nil && *removeSource, IsUpgrade: isUpgrade != nil && *isUpgrade,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func (s *Server) handleImportDirectory(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	contentPath, err := requireString(body, "contentPath", 1, 0)
	if err != nil {
		return err
	}
	itemID, err := requireString(body, "itemId", 0, 0)
	if err != nil {
		return err
	}
	episodeIDs, err := optionalEpisodeIDs(body)
	if err != nil {
		return err
	}
	versionID, err := nullableStringField(body, "versionId")
	if err != nil {
		return err
	}
	mode, err := parseImportMode(body)
	if err != nil {
		return err
	}
	removeSource, err := optionalBool(body, "removeSource")
	if err != nil {
		return err
	}
	if s.importerSvc == nil || s.settings == nil {
		return apierr.New("internal_error", "Import service is not available", http.StatusInternalServerError, nil)
	}
	loaded, err := s.settings.Load(r.Context(), false)
	if err != nil {
		return err
	}
	result, err := s.importerSvc.ImportDirectory(r.Context(), importer.ImportDirectoryInput{
		ContentPath: contentPath, ItemID: itemID, EpisodeIDs: episodeIDs, VersionID: versionID, Mode: mode,
		RemoveSource: removeSource != nil && *removeSource, VideoExtensions: loaded.Scanning.VideoExtensions,
	})
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, result)
	return nil
}

func namingYear(value *int) *int64 {
	if value == nil {
		return nil
	}
	converted := int64(*value)
	return &converted
}

func (s *Server) handleImportPreview(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	itemID, err := requireString(body, "itemId", 0, 0)
	if err != nil {
		return err
	}
	episodeIDs, err := optionalEpisodeIDs(body)
	if err != nil {
		return err
	}
	sourcePath, err := requireString(body, "sourcePath", 0, 0)
	if err != nil {
		return err
	}
	if s.importerSvc == nil {
		return apierr.New("internal_error", "Import service is not available", http.StatusInternalServerError, nil)
	}
	item, err := s.catalogService().GetItem(r.Context(), itemID)
	if err != nil {
		return err
	}
	namingCfg, err := s.importerSvc.NamingConfigFor(r.Context(), item.RootFolderID)
	if err != nil {
		return err
	}
	parsed := release.ParseReleaseName(sourcePath, release.ParseContext{})
	ctxNaming := naming.Context{
		Title: item.Title, Year: namingYear(item.Year), ImdbID: item.IMDBID, TmdbID: item.TMDBID,
		TvdbID: item.TVDBID, Release: importer.NamingRelease(parsed),
	}
	if item.Kind == "movie" {
		writeJSON(w, http.StatusOK, naming.PlanMoviePath(ctxNaming, namingCfg))
		return nil
	}
	chosen := []catalog.EpisodeRow{}
	if len(episodeIDs) > 0 {
		episodes, err := s.catalogService().Episodes(r.Context(), item.ID, nil)
		if err != nil {
			return err
		}
		wanted := map[string]bool{}
		for _, id := range episodeIDs {
			wanted[id] = true
		}
		for _, episode := range episodes {
			if wanted[episode.ID] {
				chosen = append(chosen, episode)
			}
		}
	}
	season := 0
	episode := 0
	var episodeTitle *string
	var absolute *int
	if len(chosen) > 0 {
		season = chosen[0].SeasonNumber
		episode = chosen[0].EpisodeNumber
		episodeTitle = chosen[0].Title
		if chosen[0].AbsoluteNumber != nil {
			absolute = chosen[0].AbsoluteNumber
		}
	} else {
		if parsed.Season != nil {
			season = *parsed.Season
		}
		if len(parsed.Episodes) > 0 {
			episode = parsed.Episodes[0]
		}
		if len(parsed.AbsoluteEpisodes) > 0 {
			value := parsed.AbsoluteEpisodes[0]
			absolute = &value
		}
	}
	if absolute == nil && len(chosen) > 0 && len(parsed.AbsoluteEpisodes) > 0 {
		value := parsed.AbsoluteEpisodes[0]
		absolute = &value
	}
	if absolute == nil && len(chosen) == 0 && episodeTitle == nil && len(parsed.Episodes) > 0 {
		if parsed.Episodes[0] != episode {
			value := parsed.Episodes[0]
			episode = value
		}
	}
	ctxNaming.Season = &season
	ctxNaming.Episode = &episode
	ctxNaming.EpisodeTitle = episodeTitle
	ctxNaming.Absolute = absolute
	writeJSON(w, http.StatusOK, naming.PlanEpisodePath(ctxNaming, namingCfg))
	return nil
}

func (s *Server) handleImportNamingPreview(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	if s.importerSvc == nil {
		return apierr.New("internal_error", "Import service is not available", http.StatusInternalServerError, nil)
	}
	namingCfg, err := s.importerSvc.NamingConfigFor(r.Context(), nil)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"movie": naming.PreviewNaming(namingCfg, "movie"), "episode": naming.PreviewNaming(namingCfg, "episode"),
	})
	return nil
}

func requestExternalJSON(ctx context.Context, rawURL string, apiKey string, timeout time.Duration) (any, error) {
	response, err := httpclient.Request(ctx, rawURL, httpclient.Options{
		Headers: map[string]string{"x-api-key": apiKey},
		Timeout: timeout,
	})
	if err != nil {
		var httpErr *httpclient.Error
		if ok := errorAs(err, &httpErr); ok {
			status := httpErr.Status
			if status == 0 {
				status = http.StatusBadGateway
			}
			return nil, apierr.New(httpErr.Code, httpErr.Message, status, nil)
		}
		return nil, err
	}
	return response.Data, nil
}

func errorAs(err error, target **httpclient.Error) bool {
	if typed, ok := err.(*httpclient.Error); ok {
		*target = typed
		return true
	}
	return false
}

func decodeExternalData(data any, target any) error {
	encoded, err := json.Marshal(data)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, target)
}

func validateImportURL(raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return validationError("url", "Invalid URL")
	}
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return validationError("url", "Invalid URL")
	}
	return nil
}

func (s *Server) handleImportSuccessorBase(w http.ResponseWriter, r *http.Request, mode string) (string, string, map[string]any, error) {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleAdmin); err != nil {
		return "", "", nil, err
	}
	body, err := decodeObject(r)
	if err != nil {
		return "", "", nil, err
	}
	rawURL, err := requireString(body, "url", 1, 0)
	if err != nil {
		return "", "", nil, err
	}
	if err := validateImportURL(rawURL); err != nil {
		return "", "", nil, err
	}
	apiKey, err := requireString(body, "apiKey", 1, 0)
	if err != nil {
		return "", "", nil, err
	}
	return strings.TrimRight(rawURL, "/"), apiKey, body, nil
}

type sonarrSeason struct {
	SeasonNumber int  `json:"seasonNumber"`
	Monitored    bool `json:"monitored"`
}

type sonarrSeries struct {
	Title            string         `json:"title"`
	TvdbID           int            `json:"tvdbId"`
	ImdbID           *string        `json:"imdbId"`
	Year             *int           `json:"year"`
	Monitored        *bool          `json:"monitored"`
	RootFolderPath   string         `json:"rootFolderPath"`
	QualityProfileID int            `json:"qualityProfileId"`
	Seasons          []sonarrSeason `json:"seasons"`
}

type sonarrProfile struct {
	ID   int    `json:"id"`
	Name string `json:"name"`
}

type radarrMovie struct {
	Title     string `json:"title"`
	TmdbID    int    `json:"tmdbId"`
	Year      *int   `json:"year"`
	Monitored *bool  `json:"monitored"`
}

func (s *Server) existingExternalIDs(ctx context.Context, kind, column string, limit int) (map[int64]bool, error) {
	rows, err := s.db.Query(ctx, `SELECT `+column+` FROM library_items WHERE kind = ? AND `+column+` IS NOT NULL LIMIT ?`, kind, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := map[int64]bool{}
	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		out[id] = true
	}
	return out, rows.Err()
}

func (s *Server) handleImportSonarrPreview(w http.ResponseWriter, r *http.Request) error {
	baseURL, apiKey, _, err := s.handleImportSuccessorBase(w, r, "sonarr")
	if err != nil {
		return err
	}
	data, err := requestExternalJSON(r.Context(), baseURL+"/api/v3/series", apiKey, 30*time.Second)
	if err != nil {
		return err
	}
	series := []sonarrSeries{}
	if err := decodeExternalData(data, &series); err != nil {
		return err
	}
	profileData, err := requestExternalJSON(r.Context(), baseURL+"/api/v3/qualityprofile", apiKey, 30*time.Second)
	if err != nil {
		return err
	}
	profiles := []sonarrProfile{}
	if err := decodeExternalData(profileData, &profiles); err != nil {
		return err
	}
	existing, err := s.existingExternalIDs(r.Context(), "series", "tvdb_id", 5000)
	if err != nil {
		return err
	}
	profileNames := map[int]string{}
	for _, profile := range profiles {
		profileNames[profile.ID] = profile.Name
	}
	already := 0
	items := []map[string]any{}
	for i, entry := range series {
		present := existing[int64(entry.TvdbID)]
		if present {
			already++
		}
		if i >= 500 {
			continue
		}
		profileName, ok := profileNames[entry.QualityProfileID]
		if !ok {
			profileName = strconv.Itoa(entry.QualityProfileID)
		}
		monitoredSeasons := []int{}
		for _, season := range entry.Seasons {
			if season.Monitored {
				monitoredSeasons = append(monitoredSeasons, season.SeasonNumber)
			}
		}
		item := map[string]any{
			"title": entry.Title, "tvdbId": entry.TvdbID,
			"rootFolderPath": entry.RootFolderPath, "qualityProfile": profileName,
			"monitoredSeasons": monitoredSeasons, "alreadyPresent": present,
		}
		if entry.Year != nil {
			item["year"] = *entry.Year
		}
		if entry.Monitored != nil {
			item["monitored"] = *entry.Monitored
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"profiles": profiles, "total": len(series), "alreadyPresent": already, "items": items,
	})
	return nil
}

func truthyMonitored(value *bool) bool {
	if value == nil {
		return true
	}
	return *value
}

func (s *Server) handleImportSonarrCommit(w http.ResponseWriter, r *http.Request) error {
	baseURL, apiKey, body, err := s.handleImportSuccessorBase(w, r, "sonarr")
	if err != nil {
		return err
	}
	rootFolderID, err := requireString(body, "rootFolderId", 0, 0)
	if err != nil {
		return err
	}
	qualityProfileID, err := requireString(body, "qualityProfileId", 0, 0)
	if err != nil {
		return err
	}
	includeMonitored := true
	if value, err := optionalBool(body, "includeMonitored"); err != nil {
		return err
	} else if value != nil {
		includeMonitored = *value
	}
	seasonMonitoring := "preserve"
	if value, err := optionalEnum(body, "seasonMonitoring", []string{"preserve", "all", "none"}); err != nil {
		return err
	} else if value != nil {
		seasonMonitoring = *value
	}
	data, err := requestExternalJSON(r.Context(), baseURL+"/api/v3/series", apiKey, 60*time.Second)
	if err != nil {
		return err
	}
	series := []sonarrSeries{}
	if err := decodeExternalData(data, &series); err != nil {
		return err
	}
	existing, err := s.existingExternalIDs(r.Context(), "series", "tvdb_id", 5000)
	if err != nil {
		return err
	}
	imported := []string{}
	skipped := []string{}
	for _, entry := range series {
		if existing[int64(entry.TvdbID)] {
			skipped = append(skipped, entry.Title)
			continue
		}
		if !truthyMonitored(entry.Monitored) && !includeMonitored {
			skipped = append(skipped, entry.Title)
			continue
		}
		var meta *metadata.MetadataItem
		meta, err = s.metadataSvc.GetSeries(r.Context(), metadata.ExternalIds{Tvdb: entry.TvdbID}, metadata.PriorityImport)
		if err != nil || meta == nil {
			skipped = append(skipped, fmt.Sprintf("%s (metadata unavailable)", entry.Title))
			continue
		}
		monitored := truthyMonitored(entry.Monitored)
		result, addErr := s.catalogService().AddItem(r.Context(), catalog.AddItemInput{
			Kind: "series", Metadata: *meta, RootFolderID: rootFolderID, QualityProfileID: qualityProfileID, Monitored: &monitored,
		})
		if addErr != nil {
			skipped = append(skipped, fmt.Sprintf("%s (%s)", entry.Title, addErr.Error()))
			continue
		}
		if seasonMonitoring == "preserve" {
			syncErr := false
			for _, season := range entry.Seasons {
				if err := s.catalogService().SetSeasonMonitoring(r.Context(), result.ID, season.SeasonNumber, season.Monitored); err != nil {
					skipped = append(skipped, fmt.Sprintf("%s (%s)", entry.Title, err.Error()))
					syncErr = true
					break
				}
			}
			if syncErr {
				continue
			}
		}
		imported = append(imported, entry.Title)
	}
	ctxAuth, _ := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	target := fmt.Sprintf("%d series", len(imported))
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "import.sonarr", &target, nil, "")
	writeJSON(w, http.StatusOK, map[string]any{"imported": imported, "skipped": skipped})
	return nil
}

func (s *Server) handleImportRadarrPreview(w http.ResponseWriter, r *http.Request) error {
	baseURL, apiKey, _, err := s.handleImportSuccessorBase(w, r, "radarr")
	if err != nil {
		return err
	}
	data, err := requestExternalJSON(r.Context(), baseURL+"/api/v3/movie", apiKey, 60*time.Second)
	if err != nil {
		return err
	}
	rawMovies := []map[string]any{}
	if err := decodeExternalData(data, &rawMovies); err != nil {
		return err
	}
	existing, err := s.existingExternalIDs(r.Context(), "movie", "tmdb_id", 10000)
	if err != nil {
		return err
	}
	already := 0
	items := []map[string]any{}
	for i, raw := range rawMovies {
		tmdbID := int64(0)
		if value, ok := raw["tmdbId"].(float64); ok {
			tmdbID = int64(value)
		}
		present := existing[tmdbID]
		if present {
			already++
		}
		if i >= 500 {
			continue
		}
		copyMap := map[string]any{}
		for key, value := range raw {
			copyMap[key] = value
		}
		copyMap["alreadyPresent"] = present
		items = append(items, copyMap)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"total": len(rawMovies), "alreadyPresent": already, "items": items,
	})
	return nil
}

func (s *Server) handleImportRadarrCommit(w http.ResponseWriter, r *http.Request) error {
	baseURL, apiKey, body, err := s.handleImportSuccessorBase(w, r, "radarr")
	if err != nil {
		return err
	}
	rootFolderID, err := requireString(body, "rootFolderId", 0, 0)
	if err != nil {
		return err
	}
	qualityProfileID, err := requireString(body, "qualityProfileId", 0, 0)
	if err != nil {
		return err
	}
	includeMonitored := true
	if value, err := optionalBool(body, "includeMonitored"); err != nil {
		return err
	} else if value != nil {
		includeMonitored = *value
	}
	data, err := requestExternalJSON(r.Context(), baseURL+"/api/v3/movie", apiKey, 60*time.Second)
	if err != nil {
		return err
	}
	movies := []radarrMovie{}
	if err := decodeExternalData(data, &movies); err != nil {
		return err
	}
	existing, err := s.existingExternalIDs(r.Context(), "movie", "tmdb_id", 10000)
	if err != nil {
		return err
	}
	imported := []string{}
	skipped := []string{}
	for _, movie := range movies {
		if existing[int64(movie.TmdbID)] || (!truthyMonitored(movie.Monitored) && !includeMonitored) {
			skipped = append(skipped, movie.Title)
			continue
		}
		meta, err := s.metadataSvc.GetMovie(r.Context(), metadata.ExternalIds{Tmdb: movie.TmdbID}, metadata.PriorityImport)
		if err != nil || meta == nil {
			skipped = append(skipped, fmt.Sprintf("%s (metadata unavailable)", movie.Title))
			continue
		}
		monitored := truthyMonitored(movie.Monitored)
		if _, err := s.catalogService().AddItem(r.Context(), catalog.AddItemInput{
			Kind: "movie", Metadata: *meta, RootFolderID: rootFolderID, QualityProfileID: qualityProfileID, Monitored: &monitored,
		}); err != nil {
			skipped = append(skipped, fmt.Sprintf("%s (%s)", movie.Title, err.Error()))
			continue
		}
		imported = append(imported, movie.Title)
	}
	ctxAuth, _ := s.auth.RequireRole(authFrom(r), auth.RoleAdmin)
	target := fmt.Sprintf("%d movies", len(imported))
	s.auth.Audit(r.Context(), &ctxAuth.UserID, "import.radarr", &target, nil, "")
	writeJSON(w, http.StatusOK, map[string]any{"imported": imported, "skipped": skipped})
	return nil
}

func (s *Server) handleImportHistory(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleReadonly); err != nil {
		return err
	}
	rows, err := s.queryMaps(r.Context(),
		`SELECT fh.*, mf.item_id FROM file_history fh LEFT JOIN media_files mf ON mf.id = fh.media_file_id ORDER BY fh.at DESC LIMIT 200`)
	if err != nil {
		return err
	}
	writeJSON(w, http.StatusOK, rows)
	return nil
}

func (s *Server) handleManualImport(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.auth.RequireRole(authFrom(r), auth.RoleUser); err != nil {
		return err
	}
	body, err := decodeObject(r)
	if err != nil {
		return err
	}
	pathValue, err := optionalString(body, "path")
	if err != nil {
		return err
	}
	if pathValue != nil {
		if jsLen(*pathValue) < 1 {
			return validationError("path", "Too small: expected string to have >=1 characters")
		}
		if jsLen(*pathValue) > 4096 {
			return validationError("path", "Too big: expected string to have <=4096 characters")
		}
	}
	uploadToken, err := optionalString(body, "uploadToken")
	if err != nil {
		return err
	}
	if uploadToken != nil {
		length := jsLen(*uploadToken)
		if length < 8 || length > 64 {
			return validationError("uploadToken", "Invalid input: expected string length between 8 and 64")
		}
	}
	mode, err := parseImportMode(body)
	if err != nil {
		return err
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
	if pathValue != nil && *pathValue != "" {
		provided++
	}
	if uploadToken != nil && *uploadToken != "" {
		provided++
	}
	if provided != 1 {
		return validationError("", "Provide a server path or an upload token")
	}
	item, err := s.getLibraryItem(r.Context(), r.PathValue("id"))
	if err != nil {
		return err
	}
	_ = item
	var source string
	if uploadToken != nil && *uploadToken != "" {
		if !uploadTokenPattern.MatchString(*uploadToken) {
			return apierr.BadRequest("Invalid upload token", nil)
		}
		source = uploadPath(s.storageDir(), *uploadToken)
		mode = "move"
	} else {
		rawPath := *pathValue
		if !(strings.HasPrefix(rawPath, "/") || (len(rawPath) > 2 && rawPath[1] == ':' && (rawPath[2] == '\\' || rawPath[2] == '/'))) {
			return apierr.BadRequest("Use an absolute path on the server", nil)
		}
		resolved, err := filepath.EvalSymlinks(rawPath)
		if err != nil || resolved == "" {
			return apierr.BadRequest("That path does not exist on the server", nil)
		}
		source = resolved
		if isBlockedPath(source) {
			return apierr.BadRequest("That path is restricted", nil)
		}
	}
	info, err := os.Stat(source)
	if err != nil {
		return apierr.BadRequest("That path does not exist on the server", nil)
	}
	if info.Mode().IsRegular() {
		if s.settings == nil {
			return apierr.New("internal_error", "Settings are not available", http.StatusInternalServerError, nil)
		}
		loaded, err := s.settings.Load(r.Context(), false)
		if err != nil {
			return err
		}
		lowerSource := strings.ToLower(source)
		matched := false
		for _, extension := range loaded.Scanning.VideoExtensions {
			if strings.HasSuffix(lowerSource, strings.ToLower(extension)) {
				matched = true
				break
			}
		}
		if !matched {
			return apierr.BadRequest("Only video files can be imported", nil)
		}
	} else if !info.IsDir() {
		return apierr.BadRequest("Path is not a file or folder", nil)
	}
	payload := map[string]any{"itemId": r.PathValue("id"), "path": source, "mode": mode}
	if season != nil {
		payload["season"] = *season
	}
	if episode != nil {
		payload["episode"] = *episode
	}
	jobID, err := jobs.Enqueue(r.Context(), s.db, jobs.EnqueueInput{Type: "import.manual", Payload: payload, Category: "user"})
	if err != nil {
		return err
	}
	var jobValue any
	if jobID != "" {
		jobValue = jobID
	}
	writeJSON(w, http.StatusOK, map[string]any{"jobId": jobValue, "path": source})
	return nil
}
