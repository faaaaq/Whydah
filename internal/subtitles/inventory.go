package subtitles

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"path/filepath"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/importer"
	"github.com/faaaaq/whydah/internal/scan"
)

// SubtitleRequirementMode controls whether a track flag is required/allowed.
type SubtitleRequirementMode = string

// Subtitle requirement modes.
const (
	RequirementAny   SubtitleRequirementMode = "any"
	RequirementOnly  SubtitleRequirementMode = "only"
	RequirementNever SubtitleRequirementMode = "never"
)

// SubtitleLanguageRequirement is one profile language rule.
type SubtitleLanguageRequirement struct {
	Language        string `json:"language"`
	Forced          string `json:"forced"`
	HearingImpaired string `json:"hearingImpaired"`
}

// SubtitleProfile is a persisted subtitle language profile.
type SubtitleProfile struct {
	ID        string                        `json:"id"`
	Name      string                        `json:"name"`
	Languages []SubtitleLanguageRequirement `json:"languages"`
	IsDefault bool                          `json:"isDefault"`
}

// SubtitleTrack is an embedded or external subtitle track for a media file.
type SubtitleTrack struct {
	ID                 string   `json:"id"`
	MediaFileID        string   `json:"mediaFileId"`
	Kind               string   `json:"kind"`
	Path               *string  `json:"path"`
	StreamIndex        *int     `json:"streamIndex"`
	Language           *string  `json:"language"`
	Format             string   `json:"format"`
	Title              *string  `json:"title"`
	Forced             bool     `json:"forced"`
	Default            bool     `json:"default"`
	HearingImpaired    bool     `json:"hearingImpaired"`
	Origin             string   `json:"origin"`
	ProviderID         *string  `json:"providerId"`
	ProviderSubtitleID *string  `json:"providerSubtitleId"`
	ProviderFileID     *string  `json:"providerFileId"`
	ReleaseName        *string  `json:"releaseName"`
	Score              *float64 `json:"score"`
	Present            bool     `json:"present"`
}

// SubtitleTarget is the media file context for subtitle inventory.
type SubtitleTarget struct {
	MediaFileID   string  `json:"mediaFileId"`
	ItemID        string  `json:"itemId"`
	ItemKind      string  `json:"itemKind"`
	Title         string  `json:"title"`
	Year          *int    `json:"year"`
	ImdbID        *string `json:"imdbId,omitempty"`
	TmdbID        *int    `json:"tmdbId,omitempty"`
	TvdbID        *int    `json:"tvdbId,omitempty"`
	MediaPath     string  `json:"mediaPath"`
	EpisodeID     *string `json:"episodeId,omitempty"`
	SeasonNumber  *int    `json:"seasonNumber,omitempty"`
	EpisodeNumber *int    `json:"episodeNumber,omitempty"`
	EpisodeTitle  *string `json:"episodeTitle,omitempty"`
}

// SubtitleFileInventory is the subtitle coverage of one media file.
type SubtitleFileInventory struct {
	Target          SubtitleTarget                `json:"target"`
	Tracks          []SubtitleTrack               `json:"tracks"`
	Missing         []SubtitleLanguageRequirement `json:"missing"`
	Profile         SubtitleProfile               `json:"profile"`
	AutoDownload    bool                          `json:"autoDownload"`
	AutoUpgrade     bool                          `json:"autoUpgrade"`
	AnalysisPending bool                          `json:"analysisPending"`
}

type fileRow struct {
	ID               string
	Path             string
	ItemID           string
	EpisodeID        sql.NullString
	AnalysisID       sql.NullString
	Kind             string
	Title            string
	Year             sql.NullInt64
	ImdbID           sql.NullString
	TmdbID           sql.NullInt64
	TvdbID           sql.NullInt64
	SeasonNumber     sql.NullInt64
	EpisodeNumber    sql.NullInt64
	EpisodeTitle     sql.NullString
	SubtitleAuto     int64
	SubtitleUpgrade  int64
	ProfileID        sql.NullString
	ProfileName      sql.NullString
	ProfileLanguages sql.NullString
	ProfileIsDefault sql.NullInt64
}

const fileSelect = `
  SELECT mf.id, mf.path, mf.item_id, mf.episode_id, mf.analysis_id,
    li.kind, li.title, li.year, li.imdb_id, li.tmdb_id, li.tvdb_id,
    li.subtitle_auto, li.subtitle_upgrade,
    e.season_number, e.episode_number, e.title,
    COALESCE(sp.id, dp.id),
    COALESCE(sp.name, dp.name),
    COALESCE(sp.languages, dp.languages),
    COALESCE(sp.is_default, dp.is_default)
  FROM media_files mf
  JOIN library_items li ON li.id = mf.item_id
  LEFT JOIN episodes e ON e.id = mf.episode_id
  LEFT JOIN subtitle_profiles sp ON sp.id = li.subtitle_profile_id
  LEFT JOIN subtitle_profiles dp ON dp.id = COALESCE(
    (SELECT id FROM subtitle_profiles WHERE is_default = 1 ORDER BY updated_at DESC LIMIT 1),
    'default-english'
  )
  WHERE mf.status = 'ok' AND mf.item_id IS NOT NULL`

type rowScanner interface {
	Scan(dest ...any) error
}

func scanFileRow(scanner rowScanner) (fileRow, error) {
	var row fileRow
	err := scanner.Scan(
		&row.ID, &row.Path, &row.ItemID, &row.EpisodeID, &row.AnalysisID,
		&row.Kind, &row.Title, &row.Year, &row.ImdbID, &row.TmdbID, &row.TvdbID,
		&row.SubtitleAuto, &row.SubtitleUpgrade,
		&row.SeasonNumber, &row.EpisodeNumber, &row.EpisodeTitle,
		&row.ProfileID, &row.ProfileName, &row.ProfileLanguages, &row.ProfileIsDefault,
	)
	return row, err
}

// InventoryOptions configures a SubtitleInventoryService.
type InventoryOptions struct {
	DB       *db.Raw
	Logger   *slog.Logger
	Analyzer *scan.MediaAnalyzer
}

// InventoryService tracks subtitle sidecars and embedded streams per media file.
type InventoryService struct {
	db       *db.Raw
	logger   *slog.Logger
	analyzer *scan.MediaAnalyzer
}

// NewInventoryService creates a subtitle inventory service.
func NewInventoryService(opts InventoryOptions) *InventoryService {
	return &InventoryService{db: opts.DB, logger: opts.Logger, analyzer: opts.Analyzer}
}

// GetTarget resolves the media file subtitle target.
func (s *InventoryService) GetTarget(ctx context.Context, mediaFileID string) (*SubtitleTarget, error) {
	row, err := scanFileRow(s.db.QueryRow(ctx, fileSelect+" AND mf.id = ?", mediaFileID))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	target := targetFromRow(row)
	return &target, nil
}

// RefreshMediaFile rescans sidecars and embedded subtitle streams for a file.
func (s *InventoryService) RefreshMediaFile(ctx context.Context, mediaFileID string) error {
	target, err := s.GetTarget(ctx, mediaFileID)
	if err != nil {
		return err
	}
	now := time.Now().UnixMilli()
	if target == nil {
		_, err := s.db.Exec(ctx, `UPDATE subtitle_tracks SET present = 0, updated_at = ? WHERE media_file_id = ?`, now, mediaFileID)
		return err
	}
	sidecars := importer.DiscoverSidecarFiles(target.MediaPath)
	var subtitlesRaw sql.NullString
	err = s.db.QueryRow(ctx, `SELECT subtitles FROM media_analysis WHERE path = ? ORDER BY analyzed_at DESC LIMIT 1`, target.MediaPath).Scan(&subtitlesRaw)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	embedded := []embeddedSubtitle{}
	if subtitlesRaw.Valid {
		embedded = parseEmbedded(subtitlesRaw.String)
	}
	return s.db.Tx(ctx, func(tx *db.Raw) error {
		if _, err := tx.Exec(ctx, `UPDATE subtitle_tracks SET present = 0, updated_at = ? WHERE media_file_id = ?`, now, mediaFileID); err != nil {
			return err
		}
		for _, path := range sidecars {
			parsed := parseSidecar(path, target.MediaPath)
			var existingID string
			err := tx.QueryRow(ctx, `SELECT id FROM subtitle_tracks WHERE path = ?`, path).Scan(&existingID)
			if err == nil {
				if _, err := tx.Exec(ctx, `UPDATE subtitle_tracks SET media_file_id = ?, kind = 'external', language = ?, format = ?, forced = ?,
					is_default = ?, hearing_impaired = ?, present = 1, updated_at = ? WHERE id = ?`,
					mediaFileID, nullableString(parsed.language), parsed.format, boolInt(parsed.forced), boolInt(parsed.isDefault), boolInt(parsed.hearingImpaired), now, existingID); err != nil {
					return err
				}
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO subtitle_tracks (id, media_file_id, kind, path, language, format, forced, is_default, hearing_impaired, origin, present, updated_at)
				VALUES (?, ?, 'external', ?, ?, ?, ?, ?, ?, 'import', 1, ?)`,
				ids.NewULID(), mediaFileID, path, nullableString(parsed.language), parsed.format,
				boolInt(parsed.forced), boolInt(parsed.isDefault), boolInt(parsed.hearingImpaired), now); err != nil {
				return err
			}
		}
		for _, stream := range embedded {
			var existingID string
			err := tx.QueryRow(ctx, `SELECT id FROM subtitle_tracks WHERE media_file_id = ? AND kind = 'embedded' AND stream_index = ?`, mediaFileID, stream.streamIndex).Scan(&existingID)
			if err == nil {
				if _, err := tx.Exec(ctx, `UPDATE subtitle_tracks SET language = ?, format = ?, title = ?, forced = ?, is_default = ?, hearing_impaired = ?, present = 1, updated_at = ? WHERE id = ?`,
					nullableString(stream.language), stream.format, nullableString(stream.title),
					boolInt(stream.forced), boolInt(stream.defaultValue), boolInt(stream.hearingImpaired), now, existingID); err != nil {
					return err
				}
				continue
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
			if _, err := tx.Exec(ctx, `INSERT INTO subtitle_tracks (id, media_file_id, kind, stream_index, language, format, title, forced, is_default, hearing_impaired, origin, present, updated_at)
				VALUES (?, ?, 'embedded', ?, ?, ?, ?, ?, ?, ?, 'embedded', 1, ?)`,
				ids.NewULID(), mediaFileID, stream.streamIndex, nullableString(stream.language), stream.format,
				nullableString(stream.title), boolInt(stream.forced), boolInt(stream.defaultValue), boolInt(stream.hearingImpaired), now); err != nil {
				return err
			}
		}
		return nil
	})
}

const trackColumns = `id, media_file_id, kind, path, stream_index, language, format, title, forced, is_default, hearing_impaired, origin, provider_id, provider_subtitle_id, provider_file_id, release_name, score, present`

func scanTracks(rows *sql.Rows) ([]SubtitleTrack, error) {
	out := []SubtitleTrack{}
	for rows.Next() {
		var track SubtitleTrack
		var path, language, title, providerID, providerSubtitleID, providerFileID, releaseName sql.NullString
		var streamIndex, score sql.NullFloat64
		var forced, isDefault, hearingImpaired, present int64
		if err := rows.Scan(
			&track.ID, &track.MediaFileID, &track.Kind, &path, &streamIndex, &language, &track.Format, &title,
			&forced, &isDefault, &hearingImpaired, &track.Origin, &providerID, &providerSubtitleID,
			&providerFileID, &releaseName, &score, &present,
		); err != nil {
			return nil, err
		}
		track.Path = nullString(path)
		if streamIndex.Valid {
			value := int(streamIndex.Float64)
			track.StreamIndex = &value
		}
		track.Language = nullString(language)
		track.Title = nullString(title)
		track.Forced = forced != 0
		track.Default = isDefault != 0
		track.HearingImpaired = hearingImpaired != 0
		track.ProviderID = nullString(providerID)
		track.ProviderSubtitleID = nullString(providerSubtitleID)
		track.ProviderFileID = nullString(providerFileID)
		track.ReleaseName = nullString(releaseName)
		if score.Valid {
			value := score.Float64
			track.Score = &value
		}
		track.Present = present != 0
		out = append(out, track)
	}
	return out, rows.Err()
}

// ListTracks lists present subtitle tracks for a media file.
func (s *InventoryService) ListTracks(ctx context.Context, mediaFileID string) ([]SubtitleTrack, error) {
	rows, err := s.db.Query(ctx, `SELECT `+trackColumns+` FROM subtitle_tracks WHERE media_file_id = ? AND present = 1 ORDER BY kind, language, stream_index, path`, mediaFileID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanTracks(rows)
}

// ListItem lists subtitle inventory rows for a library item.
func (s *InventoryService) ListItem(ctx context.Context, itemID string) ([]SubtitleFileInventory, error) {
	rows, err := s.db.Query(ctx, fileSelect+` AND li.id = ? ORDER BY e.season_number, e.episode_number, mf.path`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fileRows, err := readFileRows(rows)
	if err != nil {
		return nil, err
	}
	return s.inventorize(ctx, fileRows)
}

func readFileRows(rows *sql.Rows) ([]fileRow, error) {
	out := []fileRow{}
	for rows.Next() {
		row, err := scanFileRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// ListWantedOptions filters wanted subtitle rows.
type ListWantedOptions struct {
	ItemID   string
	AutoOnly bool
	Kind     string
	Language string
	Limit    *int
	Offset   *int
}

// ListWanted returns inventorized files still missing profile languages.
func (s *InventoryService) ListWanted(ctx context.Context, opts ListWantedOptions) ([]SubtitleFileInventory, error) {
	conditions := []string{}
	args := []any{}
	if opts.ItemID != "" {
		conditions = append(conditions, `li.id = ?`)
		args = append(args, opts.ItemID)
	}
	if opts.AutoOnly {
		conditions = append(conditions, `li.subtitle_auto = 1`)
	}
	if opts.Kind != "" {
		conditions = append(conditions, `li.kind = ?`)
		args = append(args, opts.Kind)
	}
	query := fileSelect
	if len(conditions) > 0 {
		query += " AND " + strings.Join(conditions, " AND ")
	}
	query += ` ORDER BY li.sort_title, e.season_number, e.episode_number, mf.path`
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	fileRows, err := readFileRows(rows)
	if err != nil {
		return nil, err
	}
	inventorized, err := s.inventorize(ctx, fileRows)
	if err != nil {
		return nil, err
	}
	var missingLanguage *string
	if opts.Language != "" {
		missingLanguage = scan.NormalizeLanguage(&opts.Language)
	}
	wanted := []SubtitleFileInventory{}
	for _, file := range inventorized {
		if len(file.Missing) == 0 {
			continue
		}
		if missingLanguage != nil {
			found := false
			for _, requirement := range file.Missing {
				if requirement.Language == *missingLanguage {
					found = true
					break
				}
			}
			if !found {
				continue
			}
		}
		wanted = append(wanted, file)
	}
	offset := 0
	if opts.Offset != nil && *opts.Offset > 0 {
		offset = *opts.Offset
	}
	limit := 50
	if opts.Limit != nil {
		limit = *opts.Limit
	}
	if limit < 1 {
		limit = 1
	}
	if limit > 500 {
		limit = 500
	}
	if offset >= len(wanted) {
		return []SubtitleFileInventory{}, nil
	}
	end := offset + limit
	if end > len(wanted) {
		end = len(wanted)
	}
	return wanted[offset:end], nil
}

// HistoryRecordInput describes one subtitle history row.
type HistoryRecordInput struct {
	MediaFileID *string
	ItemID      *string
	EpisodeID   *string
	Action      string
	Status      string
	ProviderID  *string
	Language    *string
	Flags       []string
	ReleaseName *string
	Path        *string
	JobID       *string
	Detail      *string
}

// RecordHistory inserts a subtitle history entry.
func (s *InventoryService) RecordHistory(ctx context.Context, input HistoryRecordInput) error {
	var flagsValue any
	if input.Flags != nil {
		encoded, err := json.Marshal(input.Flags)
		if err != nil {
			return err
		}
		flagsValue = string(encoded)
	}
	_, err := s.db.Exec(ctx, `INSERT INTO subtitle_history (id, media_file_id, item_id, episode_id, action, status, provider_id, language, flags, release_name, path, job_id, detail, created_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		ids.NewULID(), nullableString(input.MediaFileID), nullableString(input.ItemID), nullableString(input.EpisodeID),
		input.Action, input.Status, nullableString(input.ProviderID), nullableString(input.Language), flagsValue,
		nullableString(input.ReleaseName), nullableString(input.Path), nullableString(input.JobID),
		nullableString(input.Detail), time.Now().UnixMilli())
	return err
}

func (s *InventoryService) inventorize(ctx context.Context, rows []fileRow) ([]SubtitleFileInventory, error) {
	idsList := make([]string, 0, len(rows))
	for _, row := range rows {
		idsList = append(idsList, row.ID)
	}
	tracks, err := s.loadTracks(ctx, idsList)
	if err != nil {
		return nil, err
	}
	out := make([]SubtitleFileInventory, 0, len(rows))
	for _, row := range rows {
		profile := profileFromRow(row)
		fileTracks := tracks[row.ID]
		if fileTracks == nil {
			fileTracks = []SubtitleTrack{}
		}
		out = append(out, SubtitleFileInventory{
			Target: targetFromRow(row), Tracks: fileTracks,
			Missing: MissingRequirements(profile, fileTracks), Profile: profile,
			AutoDownload: row.SubtitleAuto != 0, AutoUpgrade: row.SubtitleUpgrade != 0,
			AnalysisPending: !row.AnalysisID.Valid || row.AnalysisID.String == "",
		})
	}
	return out, nil
}

func (s *InventoryService) loadTracks(ctx context.Context, mediaFileIDs []string) (map[string][]SubtitleTrack, error) {
	result := map[string][]SubtitleTrack{}
	for index := 0; index < len(mediaFileIDs); index += 400 {
		end := index + 400
		if end > len(mediaFileIDs) {
			end = len(mediaFileIDs)
		}
		chunk := mediaFileIDs[index:end]
		if len(chunk) == 0 {
			continue
		}
		placeholders := make([]string, len(chunk))
		args := make([]any, len(chunk))
		for i, id := range chunk {
			placeholders[i] = "?"
			args[i] = id
		}
		rows, err := s.db.Query(ctx, `SELECT `+trackColumns+` FROM subtitle_tracks WHERE media_file_id IN (`+strings.Join(placeholders, ",")+`) AND present = 1 ORDER BY kind, language, stream_index, path`, args...)
		if err != nil {
			return nil, err
		}
		list, err := scanTracks(rows)
		rows.Close()
		if err != nil {
			return nil, err
		}
		for _, track := range list {
			current := result[track.MediaFileID]
			if current == nil {
				current = []SubtitleTrack{}
			}
			result[track.MediaFileID] = append(current, track)
		}
	}
	return result, nil
}

// MissingRequirements returns profile language requirements not satisfied by
// any present track.
func MissingRequirements(profile SubtitleProfile, tracks []SubtitleTrack) []SubtitleLanguageRequirement {
	missing := []SubtitleLanguageRequirement{}
	for _, requirement := range profile.Languages {
		satisfied := false
		for _, track := range tracks {
			if !track.Present {
				continue
			}
			if track.Language == nil || *track.Language != requirement.Language {
				continue
			}
			if track.Forced && requirement.Forced != RequirementOnly {
				continue
			}
			if requirement.Forced == RequirementOnly && !track.Forced {
				continue
			}
			if requirement.Forced == RequirementNever && track.Forced {
				continue
			}
			if requirement.HearingImpaired == RequirementOnly && !track.HearingImpaired {
				continue
			}
			if requirement.HearingImpaired == RequirementNever && track.HearingImpaired {
				continue
			}
			satisfied = true
			break
		}
		if !satisfied {
			missing = append(missing, requirement)
		}
	}
	return missing
}

func targetFromRow(row fileRow) SubtitleTarget {
	target := SubtitleTarget{
		MediaFileID: row.ID, ItemID: row.ItemID, ItemKind: row.Kind, Title: row.Title,
		MediaPath: row.Path,
	}
	if row.Year.Valid {
		value := int(row.Year.Int64)
		target.Year = &value
	}
	if row.ImdbID.Valid {
		value := row.ImdbID.String
		target.ImdbID = &value
	}
	if row.TmdbID.Valid {
		value := int(row.TmdbID.Int64)
		target.TmdbID = &value
	}
	if row.TvdbID.Valid {
		value := int(row.TvdbID.Int64)
		target.TvdbID = &value
	}
	if row.EpisodeID.Valid {
		value := row.EpisodeID.String
		target.EpisodeID = &value
	}
	if row.SeasonNumber.Valid {
		value := int(row.SeasonNumber.Int64)
		target.SeasonNumber = &value
	}
	if row.EpisodeNumber.Valid {
		value := int(row.EpisodeNumber.Int64)
		target.EpisodeNumber = &value
	}
	if row.EpisodeTitle.Valid {
		value := row.EpisodeTitle.String
		target.EpisodeTitle = &value
	}
	return target
}

func profileFromRow(row fileRow) SubtitleProfile {
	languagesText := ""
	if row.ProfileLanguages.Valid {
		languagesText = row.ProfileLanguages.String
	}
	return SubtitleProfile{
		ID: row.ProfileID.String, Name: row.ProfileName.String,
		Languages: parseRequirements(languagesText), IsDefault: row.ProfileIsDefault.Valid && row.ProfileIsDefault.Int64 != 0,
	}
}

func parseRequirements(value string) []SubtitleLanguageRequirement {
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return []SubtitleLanguageRequirement{{Language: "en", Forced: RequirementAny, HearingImpaired: RequirementAny}}
	}
	list, ok := parsed.([]any)
	if !ok {
		return []SubtitleLanguageRequirement{{Language: "en", Forced: RequirementAny, HearingImpaired: RequirementAny}}
	}
	out := []SubtitleLanguageRequirement{}
	for _, entry := range list {
		candidate, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		var rawLanguage *string
		if language, ok := candidate["language"].(string); ok {
			rawLanguage = &language
		}
		language := scan.NormalizeLanguage(rawLanguage)
		if language == nil {
			continue
		}
		out = append(out, SubtitleLanguageRequirement{
			Language: *language, Forced: requirementMode(candidate["forced"]),
			HearingImpaired: requirementMode(candidate["hearingImpaired"]),
		})
	}
	return out
}

func requirementMode(value any) string {
	if text, ok := value.(string); ok && (text == RequirementOnly || text == RequirementNever) {
		return text
	}
	return RequirementAny
}

type sidecarInfo struct {
	language        *string
	format          string
	forced          bool
	isDefault       bool
	hearingImpaired bool
}

func parseSidecar(path, mediaPath string) sidecarInfo {
	name := filepath.Base(path)
	mediaBase := filepath.Base(mediaPath)
	videoBase := strings.TrimSuffix(mediaBase, filepath.Ext(mediaBase))
	extension := strings.ToLower(filepath.Ext(name))
	tags := []string{}
	if strings.HasPrefix(name, videoBase+".") {
		end := len(name) - len(extension)
		if end > len(videoBase)+1 {
			tags = strings.Split(name[len(videoBase)+1:end], ".")
		}
	}
	filtered := tags[:0]
	for _, tag := range tags {
		if tag != "" {
			filtered = append(filtered, tag)
		}
	}
	tags = filtered
	var language *string
	forced, isDefault, hearingImpaired := false, false, false
	for _, tag := range tags {
		lower := strings.ToLower(tag)
		if lower == "forced" || lower == "foreign" {
			forced = true
		} else if lower == "sdh" || lower == "cc" || lower == "hi" {
			hearingImpaired = true
		} else if lower == "default" {
			isDefault = true
		} else if language == nil && len(lower) <= 3 {
			if normalized := scan.NormalizeLanguage(&lower); normalized != nil {
				language = normalized
			}
		}
	}
	format := ""
	if len(extension) > 0 {
		format = extension[1:]
	}
	return sidecarInfo{language: language, format: format, forced: forced, isDefault: isDefault, hearingImpaired: hearingImpaired}
}

type embeddedSubtitle struct {
	streamIndex     int
	language        *string
	format          string
	title           *string
	forced          bool
	defaultValue    bool
	hearingImpaired bool
}

func embeddedBoolOne(value any) bool {
	switch typed := value.(type) {
	case bool:
		return typed
	case json.Number:
		parsed, err := typed.Float64()
		return err == nil && parsed == 1
	case float64:
		return typed == 1
	case int:
		return typed == 1
	}
	return false
}

func parseEmbedded(value string) []embeddedSubtitle {
	out := []embeddedSubtitle{}
	if value == "" {
		return out
	}
	decoder := json.NewDecoder(strings.NewReader(value))
	decoder.UseNumber()
	var parsed any
	if err := decoder.Decode(&parsed); err != nil {
		return out
	}
	streams, ok := parsed.([]any)
	if !ok {
		return out
	}
	for _, entry := range streams {
		row, ok := entry.(map[string]any)
		if !ok {
			continue
		}
		indexNumber := numberValue(row["index"])
		if indexNumber == nil || *indexNumber != float64(int(*indexNumber)) {
			continue
		}
		streamIndex := int(*indexNumber)
		var rawLanguage *string
		if text, ok := row["language"].(string); ok {
			rawLanguage = &text
		}
		language := scan.NormalizeLanguage(rawLanguage)
		format := "unknown"
		if text, ok := row["codec"].(string); ok {
			format = text
		}
		var title *string
		if text, ok := row["title"].(string); ok {
			title = &text
		}
		out = append(out, embeddedSubtitle{
			streamIndex: streamIndex, language: language, format: format, title: title,
			forced:          embeddedBoolOne(row["forced"]),
			defaultValue:    embeddedBoolOne(row["default"]),
			hearingImpaired: embeddedBoolOne(row["hearingImpaired"]),
		})
	}
	return out
}

func nullString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	text := value.String
	return &text
}

func nullableString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
}

func boolInt(value bool) int {
	if value {
		return 1
	}
	return 0
}
