package importer

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/catalog"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/evaluation"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/naming"
	"github.com/faaaaq/whydah/internal/quality"
	"github.com/faaaaq/whydah/internal/release"
	"github.com/faaaaq/whydah/internal/scan"
)

// Catalog is the catalog dependency for imports.
type Catalog interface {
	GetItem(ctx context.Context, id string) (catalog.Item, error)
	RootFolders(ctx context.Context) ([]catalog.RootFolder, error)
	NamingConfigs(ctx context.Context) ([]catalog.NamingConfig, error)
	Versions(ctx context.Context, itemID string) ([]catalog.VersionWithFile, error)
	AbsoluteMap(ctx context.Context, itemID string) (map[int]catalog.AbsoluteEpisode, error)
	SeasonOffsets(ctx context.Context, itemID string) (map[int]int, error)
}

// Analyzer probes media files.
type Analyzer interface {
	Analyze(path string, timeoutMs int) (scan.AnalysisResult, error)
}

// Options configures the import service.
type Options struct {
	DB         *whydahdb.Raw
	Logger     *slog.Logger
	Events     *events.Bus
	Catalog    Catalog
	Analyzer   Analyzer
	AnimeAudio func(ctx context.Context) (AnimeAudioConfig, error)
	Now        func() int64
}

// Service imports downloaded files into the library.
type Service struct {
	db         *whydahdb.Raw
	logger     *slog.Logger
	events     *events.Bus
	catalog    Catalog
	analyzer   Analyzer
	animeAudio func(ctx context.Context) (AnimeAudioConfig, error)
	now        func() int64
}

// NewService creates an import service.
func NewService(opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return &Service{
		db: opts.DB, logger: opts.Logger, events: opts.Events, catalog: opts.Catalog,
		analyzer: opts.Analyzer, animeAudio: opts.AnimeAudio, now: now,
	}
}

func namingValue(value *string, fallback string) string {
	if value == nil {
		return fallback
	}
	return *value
}

// NamingConfigFor resolves the naming preset for a root folder.
func (s *Service) NamingConfigFor(ctx context.Context, rootFolderID *string) (naming.Config, error) {
	roots, err := s.catalog.RootFolders(ctx)
	if err != nil {
		return naming.Config{}, err
	}
	var root *catalog.RootFolder
	for i := range roots {
		if rootFolderID != nil && roots[i].ID == *rootFolderID {
			root = &roots[i]
			break
		}
	}
	configs, err := s.catalog.NamingConfigs(ctx)
	if err != nil {
		return naming.Config{}, err
	}
	presetName := "plex"
	if root != nil && root.NamingPreset != nil {
		presetName = *root.NamingPreset
	}
	var preset *catalog.NamingConfig
	for i := range configs {
		if configs[i].Preset == presetName {
			preset = &configs[i]
			break
		}
	}
	if preset == nil && len(configs) > 0 {
		preset = &configs[0]
	}
	if preset == nil {
		return naming.Config{}, apierr.New("no_naming", "No naming configuration is defined", 400, nil)
	}
	return naming.Config{
		MovieFolder:      namingValue(preset.MovieFolder, "{Movie Title} ({Release Year})"),
		MovieFile:        namingValue(preset.MovieFile, "{Movie Title} ({Release Year}) [{Quality Full}]"),
		EditionSuffix:    namingValue(preset.EditionSuffix, ""),
		SeriesFolder:     namingValue(preset.SeriesFolder, "{Series Title} ({Release Year})"),
		SeasonFolder:     namingValue(preset.SeasonFolder, "Season {season}"),
		EpisodeFile:      namingValue(preset.EpisodeFile, "{Series Title} - S{season:00}E{episode:00}"),
		MultiEpisodeFile: namingValue(preset.MultiEpisodeFile, "{Series Title} - S{season:00}E{episode:00}-E{episodeEnd:00}"),
		SpecialsFolder:   namingValue(preset.SpecialsFolder, "Specials"),
	}, nil
}

// ImportFileInput is the input for ImportFile.
type ImportFileInput struct {
	SourcePath        string
	ItemID            string
	EpisodeIDs        []string
	VersionID         *string
	Mode              string
	RemoveSource      bool
	IsUpgrade         bool
	ForceEpisodeIDs   bool
	SeasonOverride    *int
	EnforceAnimeAudio bool
}

// ImportFileResult is the result of ImportFile.
type ImportFileResult struct {
	Path   string `json:"path"`
	Action string `json:"action"`
}

type episodeInfo struct {
	ID             string
	SeasonNumber   int
	EpisodeNumber  int
	AbsoluteNumber *int
	Title          *string
}

// ImportDirectoryInput is the input for ImportDirectory.
type ImportDirectoryInput struct {
	ContentPath       string
	ItemID            string
	EpisodeIDs        []string
	VersionID         *string
	Mode              string
	RemoveSource      bool
	VideoExtensions   []string
	ForceEpisodeIDs   bool
	SeasonOverride    *int
	EnforceAnimeAudio bool
}

// ImportDirectoryResult is the result of ImportDirectory.
type ImportDirectoryResult struct {
	Imported []ImportFileResult `json:"imported"`
	Skipped  []string           `json:"skipped"`
}

func intPtr(v int) *int { return &v }

func probedDynamicRange(hdr []string) string {
	for _, value := range hdr {
		if value == "dolby_vision" {
			return "DV"
		}
	}
	for _, value := range hdr {
		if value == "hdr10_plus" {
			return "HDR10+"
		}
	}
	for _, value := range hdr {
		if value == "hdr10" {
			return "HDR10"
		}
	}
	for _, value := range hdr {
		if value == "hlg" {
			return "HLG"
		}
	}
	return "SDR"
}

func permissionHint(err error, directory string) error {
	if err == nil {
		return nil
	}
	if os.IsPermission(err) || strings.Contains(strings.ToLower(err.Error()), "permission denied") || strings.Contains(strings.ToLower(err.Error()), "access is denied") {
		return apierr.New("permission_denied",
			fmt.Sprintf("Permission denied writing to %s. Whydah is running as uid unknown, gid unknown; make the folder writable and traversable by that user/group (Settings → Storage → Permissions).", directory),
			500, map[string]any{"path": directory, "uid": "unknown", "gid": "unknown", "code": "EACCES"})
	}
	return err
}

func isCrossDeviceError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "cross-device") || strings.Contains(text, "different disk") ||
		strings.Contains(text, "different drive") || strings.Contains(text, "exdev")
}

func shouldFallbackHardlink(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "cross-device") || strings.Contains(text, "different disk") ||
		strings.Contains(text, "different drive") || strings.Contains(text, "exdev") ||
		strings.Contains(text, "operation not permitted") || strings.Contains(text, "permission denied") ||
		strings.Contains(text, "too many links") || strings.Contains(text, "not supported") ||
		strings.Contains(text, "unsupported") || strings.Contains(text, "privilege")
}

func copyAtomic(source, target string) error {
	tmp := target + ".part"
	sourceFile, err := os.Open(source)
	if err != nil {
		return err
	}
	defer sourceFile.Close()
	info, _ := sourceFile.Stat()
	mode := os.FileMode(0o644)
	if info != nil {
		mode = info.Mode().Perm()
	}
	targetFile, err := os.OpenFile(tmp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	if _, err := io.Copy(targetFile, sourceFile); err != nil {
		targetFile.Close()
		_ = os.Remove(tmp)
		return err
	}
	if err := targetFile.Close(); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, target); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func transferFile(source, target, mode string, replace bool) (string, error) {
	backup := fmt.Sprintf("%s.whydah-old-%d", target, time.Now().UnixMilli())
	if replace {
		if err := os.Rename(target, backup); err != nil {
			return "", err
		}
	}
	restore := func() {
		if replace {
			_ = os.Rename(backup, target)
		}
	}
	cleanup := func() {
		if replace {
			_ = os.Remove(backup)
		}
	}
	switch mode {
	case "hardlink":
		if err := os.Link(source, target); err != nil {
			restore()
			cleanup()
			return "", err
		}
		cleanup()
		return "hardlink", nil
	case "copy":
		if err := copyAtomic(source, target); err != nil {
			restore()
			cleanup()
			return "", err
		}
		cleanup()
		return "copy", nil
	case "move":
		if err := os.Rename(source, target); err != nil {
			if !isCrossDeviceError(err) {
				restore()
				cleanup()
				return "", err
			}
			if err := copyAtomic(source, target); err != nil {
				restore()
				cleanup()
				return "", err
			}
			_ = os.Remove(source)
		}
		cleanup()
		return "move", nil
	default:
		restore()
		cleanup()
		return "", apierr.BadRequest("Unknown import mode", nil)
	}
}

func (s *Service) importSidecars(sourcePath, targetPath, mode string) {
	ext := filepath.Ext(targetPath)
	targetBase := targetPath
	if len(ext) > 0 {
		targetBase = targetPath[:len(targetPath)-len(ext)]
	}
	sourceBase := strings.TrimSuffix(filepath.Base(sourcePath), filepath.Ext(sourcePath))
	for _, sidecar := range DiscoverSidecarFiles(sourcePath) {
		suffix := SubtitleSuffix(filepath.Base(sidecar), sourceBase)
		if suffix == nil {
			continue
		}
		target := targetBase + *suffix
		if _, err := os.Stat(target); err == nil {
			continue
		}
		if _, err := transferFile(sidecar, target, mode, false); err != nil {
			if mode == "hardlink" && shouldFallbackHardlink(err) {
				if _, copyErr := transferFile(sidecar, target, "copy", false); copyErr != nil && s.logger != nil {
					s.logger.Warn("could not import subtitle sidecar", "err", copyErr, "sidecar", sidecar)
				}
			} else if s.logger != nil {
				s.logger.Warn("could not import subtitle sidecar", "err", err, "sidecar", sidecar)
			}
		}
	}
}

func (s *Service) episodesByID(ctx context.Context, idsList []string) ([]episodeInfo, error) {
	out := []episodeInfo{}
	for _, episodeID := range idsList {
		var info episodeInfo
		var absolute sql.NullInt64
		var title sql.NullString
		err := s.db.QueryRow(ctx,
			`SELECT id, season_number, episode_number, absolute_number, title FROM episodes WHERE id = ?`, episodeID).
			Scan(&info.ID, &info.SeasonNumber, &info.EpisodeNumber, &absolute, &title)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if absolute.Valid {
			value := int(absolute.Int64)
			info.AbsoluteNumber = &value
		}
		if title.Valid {
			value := title.String
			info.Title = &value
		}
		out = append(out, info)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].SeasonNumber != out[j].SeasonNumber {
			return out[i].SeasonNumber < out[j].SeasonNumber
		}
		return out[i].EpisodeNumber < out[j].EpisodeNumber
	})
	return out, nil
}

func (s *Service) episodesByNumbers(ctx context.Context, itemID string, season int, episodes []int) ([]episodeInfo, error) {
	if len(episodes) == 0 {
		return []episodeInfo{}, nil
	}
	placeholders := strings.TrimRight(strings.Repeat("?,", len(episodes)), ",")
	args := []any{itemID, season}
	for _, episode := range episodes {
		args = append(args, episode)
	}
	rows, err := s.db.Query(ctx,
		`SELECT id, season_number, episode_number, absolute_number, title FROM episodes
		 WHERE item_id = ? AND season_number = ? AND episode_number IN (`+placeholders+`)
		 ORDER BY episode_number`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []episodeInfo{}
	for rows.Next() {
		var info episodeInfo
		var absolute sql.NullInt64
		var title sql.NullString
		if err := rows.Scan(&info.ID, &info.SeasonNumber, &info.EpisodeNumber, &absolute, &title); err != nil {
			return nil, err
		}
		if absolute.Valid {
			value := int(absolute.Int64)
			info.AbsoluteNumber = &value
		}
		if title.Valid {
			value := title.String
			info.Title = &value
		}
		out = append(out, info)
	}
	return out, rows.Err()
}

type existingTargetRow struct {
	path          string
	versionID     *string
	parsedSeason  *int
	parsedEpisode *int
	addedAt       int64
}

func (s *Service) existingTargetDir(ctx context.Context, itemID, kind, rootPath, plannedDir string, season, episode *int, versionID *string) (*string, error) {
	rows, err := s.db.Query(ctx,
		`SELECT path, version_id, parsed_season, parsed_episode, added_at FROM media_files
		 WHERE item_id = ? AND status != 'missing' ORDER BY added_at DESC`, itemID)
	if err != nil {
		return nil, err
	}
	items := []existingTargetRow{}
	for rows.Next() {
		var row existingTargetRow
		var versionIDRaw sql.NullString
		var parsedSeason, parsedEpisode sql.NullInt64
		if err := rows.Scan(&row.path, &versionIDRaw, &parsedSeason, &parsedEpisode, &row.addedAt); err != nil {
			rows.Close()
			return nil, err
		}
		if versionIDRaw.Valid {
			value := versionIDRaw.String
			row.versionID = &value
		}
		if parsedSeason.Valid {
			value := int(parsedSeason.Int64)
			row.parsedSeason = &value
		}
		if parsedEpisode.Valid {
			value := int(parsedEpisode.Int64)
			row.parsedEpisode = &value
		}
		items = append(items, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if len(items) == 0 {
		return nil, nil
	}
	prefix := rootPath + string(os.PathSeparator)
	validDir := func(dir string) *string {
		if dir != rootPath && strings.HasPrefix(dir, prefix) {
			value := dir
			return &value
		}
		return nil
	}
	if kind == "movie" {
		var chosen = items[0]
		if versionID != nil && *versionID != "" {
			for _, row := range items {
				if row.versionID != nil && *row.versionID == *versionID {
					chosen = row
					break
				}
			}
		}
		return validDir(filepath.Dir(chosen.path)), nil
	}
	targetSeason, targetEpisode := 0, 0
	if season != nil {
		targetSeason = *season
	}
	if episode != nil {
		targetEpisode = *episode
	}
	type parsedRow struct {
		path    string
		season  *int
		episode *int
		addedAt int64
	}
	parsed := make([]parsedRow, 0, len(items))
	for _, row := range items {
		parsedRelease := release.ParseReleaseName(row.path, release.ParseContext{})
		rowSeason := row.parsedSeason
		if rowSeason == nil {
			rowSeason = parsedRelease.Season
		}
		rowEpisode := row.parsedEpisode
		if rowEpisode == nil && len(parsedRelease.Episodes) > 0 {
			value := parsedRelease.Episodes[0]
			rowEpisode = &value
		}
		parsed = append(parsed, parsedRow{path: row.path, season: rowSeason, episode: rowEpisode, addedAt: row.addedAt})
	}
	sameSeason := []parsedRow{}
	for _, row := range parsed {
		if row.season != nil && *row.season == targetSeason && row.episode != nil {
			sameSeason = append(sameSeason, row)
		}
	}
	if len(sameSeason) > 0 {
		sort.SliceStable(sameSeason, func(i, j int) bool {
			di := *sameSeason[i].episode - targetEpisode
			if di < 0 {
				di = -di
			}
			dj := *sameSeason[j].episode - targetEpisode
			if dj < 0 {
				dj = -dj
			}
			if di != dj {
				return di < dj
			}
			return sameSeason[i].addedAt > sameSeason[j].addedAt
		})
		return validDir(filepath.Dir(sameSeason[0].path)), nil
	}
	recent := parsed[0]
	rel, err := filepath.Rel(rootPath, recent.path)
	if err != nil {
		return nil, nil
	}
	parts := []string{}
	for _, part := range strings.Split(rel, string(os.PathSeparator)) {
		if part != "" {
			parts = append(parts, part)
		}
	}
	if len(parts) >= 2 {
		showDir := filepath.Join(rootPath, parts[0])
		dir := showDir
		if len(parts) != 2 {
			dir = filepath.Join(showDir, filepath.Base(plannedDir))
		}
		return validDir(dir), nil
	}
	return nil, nil
}

func probedFromAnalysis(analysis *scan.AnalysisResult) (resolution *int, videoDynamicRange, videoCodec, audioCodec, audioChannels *string) {
	if analysis == nil {
		return
	}
	resolution = intPtr(scan.ResolutionFromDimensions(analysis.Width, analysis.Height))
	rangeValue := probedDynamicRange(analysis.Hdr)
	videoDynamicRange = &rangeValue
	if analysis.VideoCodec != nil {
		value := *analysis.VideoCodec
		videoCodec = &value
	}
	if len(analysis.Audio) > 0 {
		first := analysis.Audio[0]
		codec := first.Codec
		audioCodec = &codec
		if first.ChannelLayout != nil {
			value := *first.ChannelLayout
			audioChannels = &value
		} else if first.Channels != 0 {
			value := strconv.Itoa(first.Channels)
			audioChannels = &value
		}
	}
	return
}

// NamingRelease maps a parsed release to naming tokens.
func NamingRelease(parsed release.ParsedRelease) *naming.Release {
	resolved := quality.ResolveQuality(parsed, nil)
	channels := ""
	if parsed.AudioChannels != nil {
		channels = *parsed.AudioChannels
	}
	group := ""
	if parsed.ReleaseGroup != nil {
		group = *parsed.ReleaseGroup
	}
	return &naming.Release{
		Resolution: parsed.Resolution, HDR: parsed.Hdr, VideoCodec: parsed.VideoCodec,
		AudioCodec: parsed.AudioCodec, AudioChannels: channels, ReleaseGroup: group,
		QualityName: resolved.Name,
	}
}

func (s *Service) importFile(ctx context.Context, input ImportFileInput) (ImportFileResult, error) {
	item, err := s.catalog.GetItem(ctx, input.ItemID)
	if err != nil {
		return ImportFileResult{}, err
	}
	roots, err := s.catalog.RootFolders(ctx)
	if err != nil {
		return ImportFileResult{}, err
	}
	var root *catalog.RootFolder
	for i := range roots {
		if item.RootFolderID != nil && roots[i].ID == *item.RootFolderID {
			root = &roots[i]
			break
		}
	}
	if root == nil {
		return ImportFileResult{}, apierr.BadRequest(fmt.Sprintf(`Item "%s" has no root folder configured`, item.Title), nil)
	}
	namingCfg, err := s.NamingConfigFor(ctx, item.RootFolderID)
	if err != nil {
		return ImportFileResult{}, err
	}
	srcStat, err := os.Stat(input.SourcePath)
	if err != nil {
		return ImportFileResult{}, err
	}
	if !srcStat.Mode().IsRegular() {
		return ImportFileResult{}, apierr.BadRequest("Source is not a file", nil)
	}
	var analysis *scan.AnalysisResult
	if s.analyzer != nil {
		result, analyzeErr := s.analyzer.Analyze(input.SourcePath, 60_000)
		if analyzeErr != nil {
			if s.logger != nil {
				s.logger.Warn("media analysis failed; falling back to release-name naming", "err", analyzeErr, "path", input.SourcePath)
			}
		} else {
			analysis = &result
		}
	}
	probedResolution, probedRange, probedVideoCodec, probedAudioCodec, probedAudioChannels := probedFromAnalysis(analysis)
	parsed := release.ParseReleaseName(input.SourcePath, release.ParseContext{})
	if input.SeasonOverride != nil && parsed.Season == nil {
		value := *input.SeasonOverride
		parsed.Season = &value
	}
	if input.EnforceAnimeAudio && item.Kind == "anime" && analysis != nil && s.animeAudio != nil {
		config, cfgErr := s.animeAudio(ctx)
		if cfgErr == nil && config.Policy != "" && config.Policy != "any" {
			verdict := AnimeAudioVerdict(analysis.AudioLanguages, parsed.AudioLanguages, config, input.SourcePath)
			if !verdict.Satisfied {
				return ImportFileResult{}, apierr.New("anime_audio_rejected", verdict.Reason+" (verified from the downloaded file)", 409, verdict)
			}
		}
	}
	episodes := []episodeInfo{}
	if len(input.EpisodeIDs) > 0 {
		episodes, err = s.episodesByID(ctx, input.EpisodeIDs)
		if err != nil {
			return ImportFileResult{}, err
		}
	}
	isEpisodic := item.Kind != "movie"
	usesAbsolute := item.Kind == "anime"
	if !input.ForceEpisodeIDs && isEpisodic && parsed.Season != nil && len(parsed.Episodes) > 0 {
		own, err := s.episodesByNumbers(ctx, item.ID, *parsed.Season, parsed.Episodes)
		if err != nil {
			return ImportFileResult{}, err
		}
		if len(own) > 0 {
			episodes = own
		}
	}
	if !input.ForceEpisodeIDs && usesAbsolute && len(episodes) == 0 && len(parsed.Episodes) > 0 {
		absoluteMap, err := s.catalog.AbsoluteMap(ctx, item.ID)
		if err != nil {
			return ImportFileResult{}, err
		}
		seasonOffsets, err := s.catalog.SeasonOffsets(ctx, item.ID)
		if err != nil {
			return ImportFileResult{}, err
		}
		mapped := []episodeInfo{}
		for _, pair := range AnimeEpisodePairs(parsed.Season, parsed.Episodes, parsed.AbsoluteEpisodes, absoluteMap, seasonOffsets) {
			rows, err := s.episodesByNumbers(ctx, item.ID, pair.Season, []int{pair.Episode})
			if err != nil {
				return ImportFileResult{}, err
			}
			mapped = append(mapped, rows...)
		}
		if len(mapped) > 0 {
			episodes = mapped
		}
	}
	if !input.ForceEpisodeIDs && isEpisodic && len(parsed.Episodes) <= 1 {
		candidates := []string{}
		if fromFile := ExtractEpisodeTitle(filepath.Base(input.SourcePath)); fromFile != nil {
			candidates = append(candidates, *fromFile)
		}
		if analysis != nil {
			for _, title := range analysis.Titles {
				if extracted := ExtractEpisodeTitle(title); extracted != nil {
					candidates = append(candidates, *extracted)
				} else {
					candidates = append(candidates, title)
				}
			}
		}
		filtered := []string{}
		for _, candidate := range candidates {
			if evaluation.NormalizeTitle(candidate) != evaluation.NormalizeTitle(item.Title) {
				filtered = append(filtered, candidate)
			}
		}
		if len(filtered) > 0 {
			rows, err := s.db.Query(ctx, `SELECT id, season_number, episode_number, title FROM episodes WHERE item_id = ? AND title IS NOT NULL`, item.ID)
			if err != nil {
				return ImportFileResult{}, err
			}
			candidatesEpisodes := []EpisodeTitleCandidate{}
			for rows.Next() {
				var id string
				var seasonNumber, episodeNumber int
				var title sql.NullString
				if err := rows.Scan(&id, &seasonNumber, &episodeNumber, &title); err != nil {
					rows.Close()
					return ImportFileResult{}, err
				}
				candidatesEpisodes = append(candidatesEpisodes, EpisodeTitleCandidate{ID: id, Season: seasonNumber, Episode: episodeNumber, Title: title.String})
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return ImportFileResult{}, err
			}
			rows.Close()
			matched := MatchEpisodeByTitle(filtered, candidatesEpisodes, 0.85)
			if matched != nil {
				already := false
				for _, episode := range episodes {
					if episode.ID == matched.Episode.ID {
						already = true
					}
				}
				if !already {
					if s.logger != nil {
						s.logger.Info("episode title matched a different episode; correcting numbering",
							"item", item.Title, "file", filepath.Base(input.SourcePath), "candidate", matched.Candidate,
							"matchedTitle", matched.Title, "to", fmt.Sprintf("%dx%d", matched.Episode.Season, matched.Episode.Episode))
					}
					updated, err := s.episodesByID(ctx, []string{matched.Episode.ID})
					if err != nil {
						return ImportFileResult{}, err
					}
					episodes = updated
				}
			}
		}
	}
	var yearPtr *int64
	if item.Year != nil {
		value := int64(*item.Year)
		yearPtr = &value
	}
	ctxNaming := naming.Context{
		Title: item.Title, Year: yearPtr, ImdbID: item.IMDBID, TmdbID: item.TMDBID, TvdbID: item.TVDBID,
		Release: NamingRelease(parsed), Resolution: probedResolution,
		VideoDynamicRange: probedRange, VideoCodec: probedVideoCodec, AudioCodec: probedAudioCodec, AudioChannels: probedAudioChannels,
	}
	var plan naming.PlannedPath
	if item.Kind == "movie" {
		versions, err := s.catalog.Versions(ctx, item.ID)
		if err != nil {
			return ImportFileResult{}, err
		}
		if input.VersionID != nil {
			for _, version := range versions {
				if version.ID == *input.VersionID {
					name := version.Name
					ctxNaming.Edition = &name
					break
				}
			}
		}
		plan = naming.PlanMoviePath(ctxNaming, namingCfg)
	} else {
		season := 0
		episode := 0
		var episodeEnd *int
		var episodeTitle *string
		var absolute *int
		var first *episodeInfo
		if len(episodes) > 0 {
			first = &episodes[0]
		}
		if first != nil {
			season = first.SeasonNumber
			episode = first.EpisodeNumber
			episodeTitle = first.Title
		} else {
			if parsed.Season != nil {
				season = *parsed.Season
			}
			if len(parsed.Episodes) > 0 {
				episode = parsed.Episodes[0]
			}
		}
		if len(episodes) > 1 {
			value := episodes[len(episodes)-1].EpisodeNumber
			episodeEnd = &value
		}
		if first != nil && first.AbsoluteNumber != nil {
			absolute = first.AbsoluteNumber
		} else if len(parsed.AbsoluteEpisodes) > 0 {
			value := parsed.AbsoluteEpisodes[0]
			absolute = &value
		}
		ctxNaming.Season = &season
		ctxNaming.Episode = &episode
		ctxNaming.EpisodeEnd = episodeEnd
		ctxNaming.EpisodeTitle = episodeTitle
		ctxNaming.Absolute = absolute
		plan = naming.PlanEpisodePath(ctxNaming, namingCfg)
	}
	ext := regexpExt(input.SourcePath)
	if ext == "" {
		ext = ".mkv"
	}
	rootPath, err := filepath.Abs(root.Path)
	if err != nil {
		return ImportFileResult{}, err
	}
	plannedDir := filepath.Join(rootPath, filepath.FromSlash(plan.Folder))
	var seasonForExisting, episodeForExisting *int
	if item.Kind != "movie" {
		seasonForExisting = ctxNaming.Season
		episodeForExisting = ctxNaming.Episode
	}
	existingDir, err := s.existingTargetDir(ctx, item.ID, item.Kind, rootPath, plannedDir, seasonForExisting, episodeForExisting, input.VersionID)
	if err != nil {
		return ImportFileResult{}, err
	}
	targetDir := plannedDir
	if existingDir != nil {
		targetDir = *existingDir
	}
	targetPath := filepath.Join(targetDir, plan.FileName+ext)
	targetPath, err = filepath.Abs(targetPath)
	if err != nil {
		return ImportFileResult{}, err
	}
	rel, relErr := filepath.Rel(rootPath, targetPath)
	if relErr != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(os.PathSeparator)) || filepath.IsAbs(rel) {
		return ImportFileResult{}, apierr.New("path_escape", fmt.Sprintf("Refusing to write outside root folder: %s", targetPath), 400, nil)
	}
	if err := os.MkdirAll(filepath.Dir(targetPath), 0o755); err != nil {
		return ImportFileResult{}, permissionHint(err, filepath.Dir(targetPath))
	}
	var existing bool
	if _, err := os.Stat(targetPath); err == nil {
		existing = true
	} else if !errors.Is(err, os.ErrNotExist) {
		return ImportFileResult{}, err
	}
	if existing && !input.IsUpgrade {
		return ImportFileResult{}, apierr.New("conflict", fmt.Sprintf("Target file already exists: %s", rel), 409, nil)
	}
	action, err := transferFile(input.SourcePath, targetPath, input.Mode, existing)
	if err != nil {
		if input.Mode == "hardlink" && shouldFallbackHardlink(err) {
			if s.logger != nil {
				s.logger.Info("hardlink unavailable; copying instead", "source", input.SourcePath, "err", err)
			}
			action, err = transferFile(input.SourcePath, targetPath, "copy", existing)
		}
	}
	if err != nil {
		return ImportFileResult{}, permissionHint(err, filepath.Dir(targetPath))
	}
	s.importSidecars(input.SourcePath, targetPath, input.Mode)
	now := s.now()
	mediaFileID := ids.NewULID()
	size := srcStat.Size()
	mtime := srcStat.ModTime().UnixMilli()
	var episodeID any
	if len(episodes) > 0 {
		episodeID = episodes[0].ID
	}
	var versionIDValue any
	if input.VersionID != nil {
		versionIDValue = *input.VersionID
	}
	parsedJSON, _ := json.Marshal(parsed)
	relativePath, _ := filepath.Rel(rootPath, targetPath)
	err = s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		var priorID string
		err := tx.QueryRow(ctx, `SELECT id FROM media_files WHERE path = ?`, targetPath).Scan(&priorID)
		if err == nil {
			if _, err := tx.Exec(ctx,
				`UPDATE media_files SET size = ?, mtime = ?, item_id = ?, episode_id = ?, version_id = ?, status = 'ok', last_seen_at = ? WHERE id = ?`,
				size, mtime, item.ID, episodeID, versionIDValue, now, priorID); err != nil {
				return err
			}
		} else if errors.Is(err, sql.ErrNoRows) {
			if _, err := tx.Exec(ctx,
				`INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, version_id, kind, parsed_release, status, added_at, last_seen_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'ok', ?, ?)`,
				mediaFileID, targetPath, size, mtime, item.ID, episodeID, versionIDValue, item.Kind, string(parsedJSON), now, now); err != nil {
				return err
			}
		} else {
			return err
		}
		for _, episode := range episodes {
			if _, err := tx.Exec(ctx, `UPDATE episodes SET has_file = 1 WHERE id = ?`, episode.ID); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO file_history (id, media_file_id, action, from_path, to_path, reason, at) VALUES (?, ?, 'imported', ?, ?, ?, ?)`,
			mediaFileID, mediaFileID, input.SourcePath, targetPath, fmt.Sprintf("%s import (%s)", action, item.Title), now); err != nil {
			return err
		}
		title := "Imported media"
		if input.IsUpgrade {
			title = "Upgraded media"
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, 'info', 'import', ?, ?, ?)`,
			ids.NewULID(), now, title, fmt.Sprintf("%s → %s", item.Title, relativePath), item.ID); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return ImportFileResult{}, err
	}
	if s.events != nil {
		s.events.Emit(ctx, "media.imported", map[string]any{
			"mediaFileId": mediaFileID, "itemId": item.ID, "path": targetPath, "upgrade": input.IsUpgrade,
		})
	}
	if input.RemoveSource {
		if err := os.Remove(input.SourcePath); err != nil && s.logger != nil {
			s.logger.Warn("could not remove source after import", "err", err, "path", input.SourcePath)
		}
	}
	return ImportFileResult{Path: targetPath, Action: action}, nil
}

// ImportFile imports one media file.
func (s *Service) ImportFile(ctx context.Context, input ImportFileInput) (ImportFileResult, error) {
	return s.importFile(ctx, input)
}

// ImportDirectory imports all matching video files in a directory.
func (s *Service) ImportDirectory(ctx context.Context, input ImportDirectoryInput) (ImportDirectoryResult, error) {
	info, err := os.Stat(input.ContentPath)
	if err != nil {
		return ImportDirectoryResult{}, err
	}
	files, err := CollectVideoFiles(input.ContentPath, input.VideoExtensions)
	if err != nil {
		return ImportDirectoryResult{}, err
	}
	result := ImportDirectoryResult{Imported: []ImportFileResult{}, Skipped: []string{}}
	for _, file := range files {
		imported, err := s.importFile(ctx, ImportFileInput{
			SourcePath: file, ItemID: input.ItemID, EpisodeIDs: input.EpisodeIDs,
			VersionID: input.VersionID, Mode: input.Mode, RemoveSource: input.RemoveSource,
			ForceEpisodeIDs: input.ForceEpisodeIDs, SeasonOverride: input.SeasonOverride,
			EnforceAnimeAudio: input.EnforceAnimeAudio,
		})
		if err != nil {
			if isTransientImportError(err) {
				return result, apierr.New("storage_io_transient",
					fmt.Sprintf("Could not import %s: %s", filepath.Base(file), err.Error()), 503, nil)
			}
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s: %s", file, err.Error()))
			continue
		}
		result.Imported = append(result.Imported, imported)
	}
	if input.RemoveSource && len(result.Skipped) == 0 && info.IsDir() {
		_ = os.RemoveAll(input.ContentPath)
	}
	return result, nil
}

func isTransientImportError(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	return strings.Contains(text, "input/output error") || strings.Contains(text, "i/o error") ||
		strings.Contains(text, "stale file") || strings.Contains(text, "timed out") ||
		strings.Contains(text, "network is unreachable") || strings.Contains(text, "host is unreachable")
}

var extPattern = regexp.MustCompile(`\.[A-Za-z0-9]{2,5}$`)

func regexpExt(path string) string {
	return extPattern.FindString(path)
}
