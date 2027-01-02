// Package librarysync ports packages/core/src/import/library-sync.ts.
package librarysync

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/catalog"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/evaluation"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/importer"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/release"
	"github.com/faaaaq/whydah/internal/scan"
)

// Catalog is the catalog dependency for library sync.
type Catalog interface {
	FindByExternal(ctx context.Context, ext metadata.ExternalIds) (*catalog.FoundItem, error)
	GetItem(ctx context.Context, id string) (catalog.Item, error)
	AddItem(ctx context.Context, input catalog.AddItemInput) (catalog.AddItemResult, error)
	UpdateItem(ctx context.Context, id string, patch catalog.UpdateItemInput) error
	SyncEpisodes(ctx context.Context, itemID string, episodes []catalog.SyncEpisodeInput) (int, int, error)
	RecomputeAnimeAbsolute(ctx context.Context, itemID string) (int, error)
	AbsoluteMap(ctx context.Context, itemID string) (map[int]catalog.AbsoluteEpisode, error)
}

// Metadata is the metadata dependency for library sync.
type Metadata interface {
	Search(ctx context.Context, query string, kind metadata.Kind, priority metadata.Priority) []metadata.SearchResult
	GetMovie(ctx context.Context, ids metadata.ExternalIds, priority metadata.Priority) (*metadata.MetadataItem, error)
	GetSeries(ctx context.Context, ids metadata.ExternalIds, priority metadata.Priority) (*metadata.MetadataItem, error)
	GetEpisodes(ctx context.Context, ids metadata.ExternalIds, season int, priority metadata.Priority) ([]metadata.EpisodeMetadata, error)
}

// Scanner scans root folders.
type Scanner interface {
	Scan(ctx context.Context, opts scan.ScanOptions) (scan.ScanResult, error)
}

// Options configures LibrarySync.
type Options struct {
	DB       *whydahdb.Raw
	Logger   *slog.Logger
	Catalog  Catalog
	Metadata Metadata
	Scanner  Scanner
	Now      func() int64
}

// SyncOptions configures SyncRoot.
type SyncOptions struct {
	RootFolderID     string
	Path             string
	Kind             string
	QualityProfileID string
	MaxLookups       int
	MonitorNewItems  string
	VideoExtensions  []string
	FollowSymlinks   bool
	OnProgress       func(folders, added, linked int)
}

// SyncResult mirrors SyncResult.
type SyncResult struct {
	Folders           int      `json:"folders"`
	Added             int      `json:"added"`
	Linked            int      `json:"linked"`
	UnresolvedFolders []string `json:"unresolvedFolders"`
	LookupLimited     bool     `json:"lookupLimited"`
}

// FolderHint is the parsed folder name hint.
type FolderHint struct {
	IDs         metadata.ExternalIds
	Title       string
	Year        *int
	NeedsLookup bool
}

var (
	tmdbIDPattern      = regexp.MustCompile(`(?i)\[(?:tmdb|tmdbid)[-_=](\d+)\]`)
	tmdbIDEmptyPattern = regexp.MustCompile(`(?i)\[(?:tmdb|tmdbid)[-_=]\s*\]`)
	tvdbIDPattern      = regexp.MustCompile(`(?i)\[(?:tvdb|tvdbid)[-_=](\d+)\]`)
	imdbIDPattern      = regexp.MustCompile(`(?i)\[(?:imdb|imdbid)[-_=](tt\d+)\]`)
	yearNamePattern    = regexp.MustCompile(`\((\d{4})\)`)
	idBracketPattern   = regexp.MustCompile(`(?i)\[[^\]]*(?:tmdb|tvdb|imdb)[^\]]*\]`)
	multiSpacePattern  = regexp.MustCompile(`\s{2,}`)
	folderSeasonRegex  = regexp.MustCompile(`(?i)[/\\]season[ ._-]*(\d+)[/\\]`)
	sxeFallbackRegex   = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])S\d{2,4}E(\d+)(?:[^0-9]|$)`)
	epFallbackRegex    = regexp.MustCompile(`(?i)(?:^|[^A-Za-z0-9])(?:E|EP|EPISODE)[ ._-]*(\d+)(?:[^0-9]|$)`)
)

// ParseFolderHint mirrors parseFolderHint.
func ParseFolderHint(folderName string) FolderHint {
	ids := metadata.ExternalIds{}
	if match := tmdbIDPattern.FindStringSubmatch(folderName); len(match) > 1 {
		ids.Tmdb, _ = strconv.Atoi(match[1])
	}
	needsLookup := tmdbIDEmptyPattern.MatchString(folderName)
	if match := tvdbIDPattern.FindStringSubmatch(folderName); len(match) > 1 {
		ids.Tvdb, _ = strconv.Atoi(match[1])
	}
	if match := imdbIDPattern.FindStringSubmatch(folderName); len(match) > 1 {
		ids.Imdb = match[1]
	}
	withoutIDs := strings.TrimSpace(multiSpacePattern.ReplaceAllString(idBracketPattern.ReplaceAllString(folderName, " "), " "))
	var year *int
	if match := yearNamePattern.FindStringSubmatch(withoutIDs); len(match) > 1 {
		if parsed, err := strconv.Atoi(match[1]); err == nil {
			year = &parsed
		}
	}
	title := strings.TrimSpace(multiSpacePattern.ReplaceAllString(yearNamePattern.ReplaceAllString(withoutIDs, ""), " "))
	return FolderHint{IDs: ids, Title: title, Year: year, NeedsLookup: needsLookup}
}

// Service syncs library folders into catalog items.
type Service struct {
	db       *whydahdb.Raw
	logger   *slog.Logger
	catalog  Catalog
	metadata Metadata
	scanner  Scanner
	now      func() int64
}

// NewService creates a library sync service.
func NewService(opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return &Service{db: opts.DB, logger: opts.Logger, catalog: opts.Catalog, metadata: opts.Metadata, scanner: opts.Scanner, now: now}
}

// SyncRoot scans and links a root folder.
func (s *Service) SyncRoot(ctx context.Context, opts SyncOptions) (SyncResult, error) {
	extensions := opts.VideoExtensions
	if len(extensions) == 0 {
		extensions = []string{".mkv", ".mp4", ".avi", ".m4v", ".mov", ".ts", ".m2ts", ".webm", ".wmv"}
	}
	scanResult, err := s.scanner.Scan(ctx, scan.ScanOptions{
		RootFolderID: opts.RootFolderID, Path: opts.Path, Kind: opts.Kind, VideoExtensions: extensions,
		BatchSize: 500, FollowSymlinks: opts.FollowSymlinks,
	})
	if err != nil {
		return SyncResult{}, err
	}
	if s.logger != nil {
		s.logger.Info("library scan complete", "root", opts.Path, "scanned", scanResult.Scanned, "added", scanResult.Added)
	}
	rows, err := s.db.Query(ctx, `SELECT path FROM media_files WHERE path LIKE ? AND status != 'missing'`, opts.Path+"%")
	if err != nil {
		return SyncResult{}, err
	}
	folderCounts := map[string]int{}
	folderOrder := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			rows.Close()
			return SyncResult{}, err
		}
		if len(path) <= len(opts.Path)+1 {
			continue
		}
		rel := path[len(opts.Path)+1:]
		top := strings.SplitN(strings.ReplaceAll(rel, `\`, "/"), "/", 2)[0]
		if top == "" {
			continue
		}
		if _, exists := folderCounts[top]; !exists {
			folderOrder = append(folderOrder, top)
		}
		folderCounts[top]++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return SyncResult{}, err
	}
	rows.Close()
	result := SyncResult{Folders: len(folderOrder), UnresolvedFolders: []string{}}
	lookups := 0
	for _, folder := range folderOrder {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		top := strings.SplitN(strings.ReplaceAll(folder, `\`, "/"), "/", 2)[0]
		if top == "" {
			continue
		}
		hint := ParseFolderHint(top)
		item, err := s.findItem(ctx, opts.Kind, hint.IDs, top)
		if err != nil {
			return result, err
		}
		if item == nil {
			resolved, limited, err := s.resolveFolder(ctx, top, hint, opts)
			if err != nil {
				return result, err
			}
			if limited {
				result.LookupLimited = true
				result.UnresolvedFolders = append(result.UnresolvedFolders, top)
				continue
			}
			if resolved == nil {
				result.UnresolvedFolders = append(result.UnresolvedFolders, top)
				continue
			}
			if opts.MaxLookups > 0 && lookups >= opts.MaxLookups {
				result.LookupLimited = true
				result.UnresolvedFolders = append(result.UnresolvedFolders, top)
				continue
			}
			lookups++
			created, err := s.createItem(ctx, *resolved, opts, top)
			if err != nil {
				if s.logger != nil {
					s.logger.Warn("could not add library item from folder", "folder", top, "err", err)
				}
				created = nil
			}
			if created != nil {
				item = created
				result.Added++
			}
		}
		if item == nil {
			continue
		}
		linked, err := s.linkFiles(ctx, *item, top, opts.Path)
		if err != nil {
			return result, err
		}
		result.Linked += linked
		if opts.Kind != "movie" {
			addedSeasons, err := s.ensureFileSeasons(ctx, *item)
			if err != nil {
				return result, err
			}
			if addedSeasons {
				extra, err := s.linkFiles(ctx, *item, top, opts.Path)
				if err != nil {
					return result, err
				}
				result.Linked += extra
			}
		}
		if opts.OnProgress != nil {
			opts.OnProgress(result.Folders, result.Added, result.Linked)
		}
	}
	stillRows, err := s.db.Query(ctx, `SELECT id, path FROM media_files WHERE status = 'unmapped' AND path LIKE ? LIMIT 5000`, opts.Path+"%")
	if err != nil {
		return result, err
	}
	type unmappedRow struct{ id, path string }
	unmapped := []unmappedRow{}
	for stillRows.Next() {
		var row unmappedRow
		if err := stillRows.Scan(&row.id, &row.path); err != nil {
			stillRows.Close()
			return result, err
		}
		unmapped = append(unmapped, row)
	}
	if err := stillRows.Err(); err != nil {
		stillRows.Close()
		return result, err
	}
	stillRows.Close()
	for _, file := range unmapped {
		if err := ctx.Err(); err != nil {
			return result, err
		}
		if len(file.path) <= len(opts.Path)+1 {
			continue
		}
		rel := file.path[len(opts.Path)+1:]
		top := strings.SplitN(strings.ReplaceAll(rel, `\`, "/"), "/", 2)[0]
		if top == "" {
			continue
		}
		hint := ParseFolderHint(top)
		item, err := s.findItem(ctx, opts.Kind, hint.IDs, top)
		if err != nil {
			return result, err
		}
		if item == nil {
			continue
		}
		status, err := s.linkFile(ctx, *item, file.path, file.id)
		if err != nil {
			return result, err
		}
		if status == "linked" {
			result.Linked++
		}
	}
	return result, nil
}

func (s *Service) createItem(ctx context.Context, meta metadata.MetadataItem, opts SyncOptions, folder string) (*catalog.Item, error) {
	existing, err := s.catalog.FindByExternal(ctx, metadata.ExternalIds{Tmdb: meta.IDs.Tmdb, Tvdb: meta.IDs.Tvdb, Imdb: meta.IDs.Imdb})
	if err != nil {
		return nil, err
	}
	if existing != nil {
		item, err := s.catalog.GetItem(ctx, existing.ID)
		if err != nil {
			return nil, err
		}
		return &item, nil
	}
	policy := opts.MonitorNewItems
	if policy == "" {
		policy = "airing"
	}
	monitored := importer.ShouldMonitorImport(meta.Status, opts.Kind, policy)
	result, err := s.catalog.AddItem(ctx, catalog.AddItemInput{
		Kind: opts.Kind, Metadata: meta, RootFolderID: opts.RootFolderID,
		QualityProfileID: opts.QualityProfileID, Monitored: &monitored,
	})
	if err != nil {
		return nil, err
	}
	futureEpisode := false
	if opts.Kind != "movie" {
		seasons := 1
		if meta.Seasons != nil {
			seasons = *meta.Seasons
		}
		if seasons > 60 {
			seasons = 60
		}
		for season := 1; season <= seasons; season++ {
			episodes, err := s.metadata.GetEpisodes(ctx, meta.IDs, season, metadata.PriorityImport)
			if err != nil {
				continue
			}
			if len(episodes) == 0 {
				continue
			}
			inputs := make([]catalog.SyncEpisodeInput, 0, len(episodes))
			for _, episode := range episodes {
				if episode.AirDate != "" {
					if parsed, ok := parseAirDate(episode.AirDate); ok && parsed > s.now() {
						futureEpisode = true
					}
				}
				title := episode.Title
				var airDate *string
				if episode.AirDate != "" {
					value := episode.AirDate
					airDate = &value
				}
				inputs = append(inputs, catalog.SyncEpisodeInput{
					Season: episode.Season, Episode: episode.Episode, Title: &title,
					AirDate: airDate, Absolute: episode.Absolute,
				})
			}
			if _, _, err := s.catalog.SyncEpisodes(ctx, result.ID, inputs); err != nil {
				return nil, err
			}
		}
	}
	item, err := s.catalog.GetItem(ctx, result.ID)
	if err != nil {
		return nil, err
	}
	if policy == "airing" && !item.Monitored && futureEpisode {
		monitoredTrue := true
		if err := s.catalog.UpdateItem(ctx, item.ID, catalog.UpdateItemInput{Monitored: &monitoredTrue}); err != nil {
			return nil, err
		}
		item.Monitored = true
	}
	if opts.Kind == "anime" {
		if _, err := s.catalog.RecomputeAnimeAbsolute(ctx, item.ID); err != nil {
			return nil, err
		}
	}
	if err := s.rememberHint(ctx, folder, item.ID); err != nil {
		return nil, err
	}
	return &item, nil
}

func parseAirDate(value string) (int64, bool) {
	value = strings.TrimSpace(value)
	if value == "" {
		return 0, false
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999999Z0700", "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, value); err == nil {
			return parsed.UnixMilli(), true
		}
	}
	return 0, false
}

func hasExternalIDs(ids metadata.ExternalIds) bool {
	return ids.Tmdb != 0 || ids.Tvdb != 0 || ids.Imdb != ""
}

func (s *Service) findItem(ctx context.Context, kind string, ids metadata.ExternalIds, folder string) (*catalog.Item, error) {
	if found, err := s.catalog.FindByExternal(ctx, ids); err != nil {
		return nil, err
	} else if found != nil {
		item, err := s.catalog.GetItem(ctx, found.ID)
		if err != nil {
			return nil, err
		}
		return &item, nil
	}
	if hasExternalIDs(ids) {
		return nil, nil
	}
	var rememberedItemID string
	err := s.db.QueryRow(ctx, `SELECT item_id FROM library_folder_hints WHERE folder = ?`, folder).Scan(&rememberedItemID)
	if err == nil {
		item, getErr := s.catalog.GetItem(ctx, rememberedItemID)
		if getErr == nil {
			return &item, nil
		}
		if !errors.Is(getErr, sql.ErrNoRows) && !isNotFound(getErr) {
			return nil, getErr
		}
	} else if !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	hint := ParseFolderHint(folder)
	rows, err := s.db.Query(ctx, `SELECT id FROM library_items WHERE kind = ? ORDER BY title LIMIT 2000`, kind)
	if err != nil {
		return nil, err
	}
	idsList := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		idsList = append(idsList, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, id := range idsList {
		item, err := s.catalog.GetItem(ctx, id)
		if err != nil {
			continue
		}
		match := evaluation.MatchTitle(hint.Title, evaluation.TitleTarget{Titles: []string{item.Title}, Year: item.Year}, hint.Year)
		if match.Matched {
			return &item, nil
		}
	}
	return nil, nil
}

func isNotFound(err error) bool {
	return err != nil && strings.Contains(err.Error(), "not found")
}

func (s *Service) resolveFolder(ctx context.Context, folder string, hint FolderHint, opts SyncOptions) (*metadata.MetadataItem, bool, error) {
	var meta *metadata.MetadataItem
	var err error
	if hasExternalIDs(hint.IDs) {
		if opts.Kind == "movie" {
			meta, err = s.metadata.GetMovie(ctx, hint.IDs, metadata.PriorityImport)
		} else {
			meta, err = s.metadata.GetSeries(ctx, hint.IDs, metadata.PriorityImport)
		}
		if err != nil {
			return nil, false, err
		}
	} else {
		results := s.metadata.Search(ctx, hint.Title, metadata.Kind(opts.Kind), metadata.PriorityImport)
		type scoredResult struct {
			result metadata.SearchResult
			score  int
		}
		scored := []scoredResult{}
		for _, result := range results {
			titles := []string{result.Title}
			if result.OriginalTitle != "" {
				titles = append(titles, result.OriginalTitle)
			}
			match := evaluation.MatchTitle(hint.Title, evaluation.TitleTarget{Titles: titles, Year: result.Year}, hint.Year)
			if match.Matched {
				scored = append(scored, scoredResult{result: result, score: match.Score})
			}
		}
		if len(scored) == 0 {
			return nil, false, nil
		}
		sort.SliceStable(scored, func(i, j int) bool { return scored[i].score > scored[j].score })
		best := scored[0].result
		if opts.Kind == "movie" {
			meta, err = s.metadata.GetMovie(ctx, best.IDs, metadata.PriorityImport)
		} else {
			meta, err = s.metadata.GetSeries(ctx, best.IDs, metadata.PriorityImport)
		}
		if err != nil {
			return nil, false, err
		}
	}
	if meta == nil {
		return nil, false, nil
	}
	return meta, false, nil
}

func (s *Service) ensureFileSeasons(ctx context.Context, item catalog.Item) (bool, error) {
	rows, err := s.db.Query(ctx, `SELECT path, parsed_season FROM media_files WHERE item_id = ?`, item.ID)
	if err != nil {
		return false, err
	}
	fileSeasons := map[int]bool{}
	seasonOrder := []int{}
	addSeason := func(season int) {
		if !fileSeasons[season] {
			fileSeasons[season] = true
			seasonOrder = append(seasonOrder, season)
		}
	}
	for rows.Next() {
		var path string
		var parsedSeason sql.NullInt64
		if err := rows.Scan(&path, &parsedSeason); err != nil {
			rows.Close()
			return false, err
		}
		if parsedSeason.Valid {
			addSeason(int(parsedSeason.Int64))
			continue
		}
		if match := folderSeasonRegex.FindStringSubmatch(path); len(match) > 1 {
			if season, err := strconv.Atoi(match[1]); err == nil {
				addSeason(season)
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, err
	}
	rows.Close()
	if len(seasonOrder) == 0 {
		return false, nil
	}
	existing := map[int]bool{}
	existingRows, err := s.db.Query(ctx, `SELECT DISTINCT season_number FROM episodes WHERE item_id = ?`, item.ID)
	if err != nil {
		return false, err
	}
	for existingRows.Next() {
		var season int
		if err := existingRows.Scan(&season); err != nil {
			existingRows.Close()
			return false, err
		}
		existing[season] = true
	}
	if err := existingRows.Err(); err != nil {
		existingRows.Close()
		return false, err
	}
	existingRows.Close()
	added := false
	ids := metadata.ExternalIds{}
	if item.TMDBID != nil {
		ids.Tmdb = int(*item.TMDBID)
	}
	if item.TVDBID != nil {
		ids.Tvdb = int(*item.TVDBID)
	}
	for _, season := range seasonOrder {
		if existing[season] {
			continue
		}
		episodes, err := s.metadata.GetEpisodes(ctx, ids, season, metadata.PriorityImport)
		if err != nil || len(episodes) == 0 {
			continue
		}
		inputs := make([]catalog.SyncEpisodeInput, 0, len(episodes))
		for _, episode := range episodes {
			title := episode.Title
			var airDate *string
			if episode.AirDate != "" {
				value := episode.AirDate
				airDate = &value
			}
			inputs = append(inputs, catalog.SyncEpisodeInput{
				Season: episode.Season, Episode: episode.Episode, Title: &title, AirDate: airDate, Absolute: episode.Absolute,
			})
		}
		if _, _, err := s.catalog.SyncEpisodes(ctx, item.ID, inputs); err != nil {
			continue
		}
		existing[season] = true
		added = true
	}
	return added, nil
}

func (s *Service) animeAbsoluteFallback(ctx context.Context, item catalog.Item, seasonNumber, episodeNumber int) (*string, error) {
	if item.Kind != "anime" {
		return nil, nil
	}
	rows, err := s.db.Query(ctx, `SELECT DISTINCT season_number FROM episodes WHERE item_id = ? ORDER BY season_number`, item.ID)
	if err != nil {
		return nil, err
	}
	maxSeason := 0
	for rows.Next() {
		var season int
		if err := rows.Scan(&season); err != nil {
			rows.Close()
			return nil, err
		}
		if season > maxSeason {
			maxSeason = season
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	if maxSeason == 0 || seasonNumber <= maxSeason {
		return nil, nil
	}
	offsetRows, err := s.db.Query(ctx,
		`SELECT parsed_season, MAX(parsed_episode) AS max_episode FROM media_files
		 WHERE item_id = ? AND parsed_season IS NOT NULL AND parsed_season < ?
		 GROUP BY parsed_season ORDER BY parsed_season`, item.ID, seasonNumber)
	if err != nil {
		return nil, err
	}
	offset := 0
	for offsetRows.Next() {
		var parsedSeason sql.NullInt64
		var maxEpisode sql.NullInt64
		if err := offsetRows.Scan(&parsedSeason, &maxEpisode); err != nil {
			offsetRows.Close()
			return nil, err
		}
		if maxEpisode.Valid {
			offset += int(maxEpisode.Int64)
		}
	}
	if err := offsetRows.Err(); err != nil {
		offsetRows.Close()
		return nil, err
	}
	offsetRows.Close()
	absolute := offset + episodeNumber
	absoluteMap, err := s.catalog.AbsoluteMap(ctx, item.ID)
	if err != nil {
		return nil, err
	}
	target, ok := absoluteMap[absolute]
	if !ok {
		return nil, nil
	}
	var episodeID string
	err = s.db.QueryRow(ctx,
		`SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
		item.ID, target.Season, target.Episode).Scan(&episodeID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &episodeID, nil
}

func (s *Service) linkFiles(ctx context.Context, item catalog.Item, folder, rootPath string) (int, error) {
	pattern := rootPath + string(filepath.Separator) + folder + string(filepath.Separator) + "%"
	rows, err := s.db.Query(ctx, `SELECT id, path FROM media_files WHERE path LIKE ?`, pattern)
	if err != nil {
		return 0, err
	}
	type mediaRow struct{ id, path string }
	files := []mediaRow{}
	for rows.Next() {
		var row mediaRow
		if err := rows.Scan(&row.id, &row.path); err != nil {
			rows.Close()
			return 0, err
		}
		files = append(files, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	linked := 0
	for _, file := range files {
		status, err := s.linkFile(ctx, item, file.path, file.id)
		if err != nil {
			return linked, err
		}
		if status == "linked" {
			linked++
		}
	}
	return linked, nil
}

func (s *Service) linkFile(ctx context.Context, item catalog.Item, filePath, mediaFileID string) (string, error) {
	var previousItemID, previousEpisodeID sql.NullString
	err := s.db.QueryRow(ctx, `SELECT item_id, episode_id FROM media_files WHERE id = ?`, mediaFileID).Scan(&previousItemID, &previousEpisodeID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	parsed := release.ParseReleaseName(filepath.Base(filePath), release.ParseContext{Anime: item.Kind == "anime", KnownTitles: []string{item.Title}})
	var seasonNumber *int
	if parsed.Season != nil {
		value := *parsed.Season
		seasonNumber = &value
	} else if match := folderSeasonRegex.FindStringSubmatch(filePath); len(match) > 1 {
		if season, err := strconv.Atoi(match[1]); err == nil {
			seasonNumber = &season
		}
	}
	episodeNumbers := parsed.Episodes
	if len(episodeNumbers) == 0 {
		if match := sxeFallbackRegex.FindStringSubmatch(filepath.Base(filePath)); len(match) > 1 {
			if number, err := strconv.Atoi(match[1]); err == nil {
				episodeNumbers = []int{number}
			}
		} else if match := epFallbackRegex.FindStringSubmatch(filepath.Base(filePath)); len(match) > 1 {
			if number, err := strconv.Atoi(match[1]); err == nil {
				episodeNumbers = []int{number}
			}
		}
	}
	episodeIDs := []string{}
	if item.Kind != "movie" && len(episodeNumbers) > 0 {
		for _, episodeNumber := range episodeNumbers {
			var episodeID *string
			if seasonNumber != nil {
				var id string
				err := s.db.QueryRow(ctx, `SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
					item.ID, *seasonNumber, episodeNumber).Scan(&id)
				if err == nil {
					episodeID = &id
				}
				if episodeID == nil {
					fallback, fallbackErr := s.animeAbsoluteFallback(ctx, item, *seasonNumber, episodeNumber)
					if fallbackErr != nil {
						return "", fallbackErr
					}
					episodeID = fallback
				}
			}
			if episodeID != nil {
				episodeIDs = append(episodeIDs, *episodeID)
			}
		}
	} else if item.Kind != "movie" && len(parsed.AbsoluteEpisodes) > 0 {
		for _, absolute := range parsed.AbsoluteEpisodes {
			var id string
			err := s.db.QueryRow(ctx, `SELECT id FROM episodes WHERE item_id = ? AND absolute_number = ?`, item.ID, absolute).Scan(&id)
			if err == nil {
				episodeIDs = append(episodeIDs, id)
			}
		}
	}
	var episodeID any
	if len(episodeIDs) > 0 {
		episodeID = episodeIDs[0]
	}
	if item.Kind != "movie" && episodeID == nil {
		if _, err := s.db.Exec(ctx, `UPDATE media_files SET item_id = ?, episode_id = NULL, status = 'ok' WHERE id = ?`, item.ID, mediaFileID); err != nil {
			return "", err
		}
		if previousEpisodeID.Valid && previousEpisodeID.String != "" {
			var stillLinked string
			err := s.db.QueryRow(ctx, `SELECT id FROM media_files WHERE episode_id = ? AND status = 'ok' LIMIT 1`, previousEpisodeID.String).Scan(&stillLinked)
			if errors.Is(err, sql.ErrNoRows) {
				_, _ = s.db.Exec(ctx, `UPDATE episodes SET has_file = 0 WHERE id = ?`, previousEpisodeID.String)
			}
		}
		return "no-episode", nil
	}
	parsedJSON, _ := json.Marshal(parsed)
	now := s.now()
	err = s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		if _, err := tx.Exec(ctx, `UPDATE media_files SET item_id = ?, episode_id = ?, status = 'ok', parsed_release = ? WHERE id = ?`,
			item.ID, episodeID, string(parsedJSON), mediaFileID); err != nil {
			return err
		}
		for _, episode := range episodeIDs {
			if _, err := tx.Exec(ctx, `UPDATE episodes SET has_file = 1 WHERE id = ?`, episode); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO file_history (id, media_file_id, action, from_path, to_path, reason, at) VALUES (?, ?, 'imported', ?, ?, ?, ?)`,
			ids.NewULID(), mediaFileID, filePath, filePath, "linked from library scan", now)
		return err
	})
	if err != nil {
		return "", err
	}
	if previousEpisodeID.Valid && previousEpisodeID.String != "" && (episodeID == nil || previousEpisodeID.String != episodeID.(string)) {
		var stillLinked string
		err := s.db.QueryRow(ctx, `SELECT id FROM media_files WHERE episode_id = ? AND status = 'ok' AND id != ? LIMIT 1`,
			previousEpisodeID.String, mediaFileID).Scan(&stillLinked)
		if errors.Is(err, sql.ErrNoRows) {
			_, _ = s.db.Exec(ctx, `UPDATE episodes SET has_file = 0 WHERE id = ?`, previousEpisodeID.String)
		}
	}
	return "linked", nil
}

func (s *Service) rememberHint(ctx context.Context, folder, itemID string) error {
	_, err := s.db.Exec(ctx,
		`INSERT INTO library_folder_hints (folder, item_id, created_at) VALUES (?, ?, ?)
		 ON CONFLICT(folder) DO UPDATE SET item_id = excluded.item_id`,
		folder, itemID, s.now())
	return err
}

var _ = fmt.Sprintf
