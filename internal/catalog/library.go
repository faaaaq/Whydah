package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/metadata"
)

// AddItemVersion is one edition to create alongside a library item.
type AddItemVersion struct {
	Name             string
	QualityProfileID *string
}

// AddItemInput mirrors CatalogService.add (catalog/items.ts).
type AddItemInput struct {
	Kind             string
	Metadata         metadata.MetadataItem
	RootFolderID     string
	QualityProfileID string
	ReleaseProfileID *string
	Monitored        *bool
	ContentCategory  string
	Versions         []AddItemVersion
}

// AddItemResult is the result of adding a library item.
type AddItemResult struct {
	ID      string
	Created bool
}

// FoundItem is a lightweight lookup result returned by FindByExternal.
type FoundItem struct {
	ID    string
	Title string
	Kind  string
}

func parseMetadataDateMs(value string) any {
	value = strings.TrimSpace(value)
	if value == "" {
		return nil
	}
	layouts := []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02T15:04:05.999999999Z0700",
		"2006-01-02T15:04:05Z0700",
		"2006-01-02T15:04:05",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		parsed, err := time.Parse(layout, value)
		if err == nil {
			return parsed.UnixMilli()
		}
	}
	return nil
}

func jsonSliceString[T any](items []T) string {
	if items == nil {
		items = []T{}
	}
	encoded, err := json.Marshal(items)
	if err != nil {
		return "[]"
	}
	return string(encoded)
}

// FindByExternal finds an existing library item by external ids.
func (s *Service) FindByExternal(ctx context.Context, ext metadata.ExternalIds) (*FoundItem, error) {
	lookup := func(column string, value any) (*FoundItem, error) {
		var item FoundItem
		err := s.db.QueryRow(ctx, `SELECT id, title, kind FROM library_items WHERE `+column+` = ? LIMIT 1`, value).
			Scan(&item.ID, &item.Title, &item.Kind)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, nil
		}
		if err != nil {
			return nil, err
		}
		return &item, nil
	}
	if ext.Tmdb != 0 {
		if item, err := lookup("tmdb_id", ext.Tmdb); err != nil || item != nil {
			return item, err
		}
	}
	if ext.Tvdb != 0 {
		if item, err := lookup("tvdb_id", ext.Tvdb); err != nil || item != nil {
			return item, err
		}
	}
	if ext.Imdb != "" {
		if item, err := lookup("imdb_id", ext.Imdb); err != nil || item != nil {
			return item, err
		}
	}
	return nil, nil
}

func (s *Service) assertRootCompatible(ctx context.Context, kind, rootFolderID string) error {
	var path, category string
	err := s.db.QueryRow(ctx, `SELECT path, category FROM root_folders WHERE id = ?`, rootFolderID).Scan(&path, &category)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.BadRequest("Root folder not found", nil)
	}
	if err != nil {
		return err
	}
	expected := "series"
	switch kind {
	case "movie":
		expected = "movies"
	case "anime":
		expected = "anime"
	}
	if category != "mixed" && category != expected {
		return apierr.BadRequest(`"`+path+`" is set up for `+category+`; choose a `+expected+` root folder for `+kind+` items`, nil)
	}
	return nil
}

func intPtrOrNil(v int) any {
	if v == 0 {
		return nil
	}
	return v
}

func stringPtrOrNil(v string) any {
	if v == "" {
		return nil
	}
	return v
}

func intValuePtr(p *int) any {
	if p == nil {
		return nil
	}
	return *p
}

func floatValuePtr(p *float64) any {
	if p == nil {
		return nil
	}
	return *p
}

// AddItem mirrors CatalogService.add: it validates the root folder, inserts
// the library item (and any editions) in one transaction.
func (s *Service) AddItem(ctx context.Context, input AddItemInput) (AddItemResult, error) {
	meta := input.Metadata
	existing, err := s.FindByExternal(ctx, meta.IDs)
	if err != nil {
		return AddItemResult{}, err
	}
	if existing != nil {
		return AddItemResult{}, apierr.BadRequest(`"`+existing.Title+`" is already in the library`, map[string]any{"itemId": existing.ID})
	}
	if meta.Title == "" {
		return AddItemResult{}, apierr.BadRequest("Metadata has no title", nil)
	}
	if err := s.assertRootCompatible(ctx, input.Kind, input.RootFolderID); err != nil {
		return AddItemResult{}, err
	}
	sortTitle := meta.SortTitle
	if sortTitle == "" {
		sortTitle = meta.Title
	}
	sortTitle = metadata.NormalizeSortTitle(sortTitle)
	status := meta.Status
	if status == "" {
		status = "released"
	}
	monitored := 1
	if input.Monitored != nil && !*input.Monitored {
		monitored = 0
	}
	contentCategory := input.ContentCategory
	if contentCategory == "" {
		if input.Kind == "anime" {
			contentCategory = "anime"
		} else {
			contentCategory = "general"
		}
	}
	var theatrical, digital, physical any
	if meta.ReleaseDates != nil {
		theatrical = parseMetadataDateMs(meta.ReleaseDates.Theatrical)
		digital = parseMetadataDateMs(meta.ReleaseDates.Digital)
		physical = parseMetadataDateMs(meta.ReleaseDates.Physical)
	}
	var overview any
	if meta.Overview != "" {
		overview = meta.Overview
	}
	var runtimeMs any
	if meta.RuntimeMinutes != nil && *meta.RuntimeMinutes != 0 {
		runtimeMs = *meta.RuntimeMinutes * 60_000
	}
	var releaseProfile any
	if input.ReleaseProfileID != nil {
		releaseProfile = *input.ReleaseProfileID
	}
	imagesJSON := jsonSliceString(meta.Images)
	genresJSON := jsonSliceString(meta.Genres)
	studiosJSON := jsonSliceString(meta.Studios)
	id := ids.NewULID()
	now := time.Now().UnixMilli()
	err = s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO library_items
			   (id, kind, title, sort_title, year, theatrical_release_date, digital_release_date, physical_release_date,
			    status, monitored, root_folder_id, quality_profile_id, release_profile_id, content_category, overview,
			    images, tags, genres, studios, rating, votes, tmdb_id, tvdb_id, anidb_id, imdb_id, runtime_ms, added_at, updated_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '[]', ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
			id, input.Kind, meta.Title, sortTitle, intValuePtr(meta.Year), theatrical, digital, physical,
			status, monitored, input.RootFolderID, input.QualityProfileID, releaseProfile, contentCategory, overview,
			imagesJSON, genresJSON, studiosJSON, floatValuePtr(meta.Rating), intValuePtr(meta.Votes),
			intPtrOrNil(meta.IDs.Tmdb), intPtrOrNil(meta.IDs.Tvdb), intPtrOrNil(meta.IDs.Anidb), stringPtrOrNil(meta.IDs.Imdb),
			runtimeMs, now, now); err != nil {
			return err
		}
		for _, version := range input.Versions {
			qualityID := any(input.QualityProfileID)
			if version.QualityProfileID != nil {
				qualityID = *version.QualityProfileID
			}
			preferred := 0
			if len(input.Versions) == 1 {
				preferred = 1
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO item_versions (id, item_id, name, kind, quality_profile_id, release_profile_id, monitored, is_preferred, created_at)
				 VALUES (?, ?, ?, 'edition', ?, ?, 1, ?, ?)`,
				ids.NewULID(), id, version.Name, qualityID, releaseProfile, preferred, now); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return AddItemResult{}, err
	}
	return AddItemResult{ID: id, Created: true}, nil
}

// UpdateItemInput mirrors the mutable item fields used by CatalogService.update.
// RootFolderID, CleanupDays and Monitored are the fields used by requests.
type UpdateItemInput struct {
	Monitored             *bool
	QualityProfileID      *string
	ReleaseProfileID      *string
	ClearReleaseProfile   bool
	TranscodeProfileID    *string
	ClearTranscodeProfile bool
	SubtitleProfileID     *string
	ClearSubtitleProfile  bool
	SubtitleAuto          *bool
	SubtitleUpgrade       *bool
	RootFolderID          *string
	Tags                  *[]string
	Title                 *string
	ExpiresAt             *int64
	ClearExpiresAt        bool
	CleanupDays           *int64
	ClearCleanupDays      bool
}

// UpdateItem updates mutable library item fields and returns the updated
// item id. Root folder compatibility is validated like the Node service.
func (s *Service) UpdateItem(ctx context.Context, id string, patch UpdateItemInput) error {
	now := time.Now().UnixMilli()
	sets := []string{}
	args := []any{}
	addSet := func(column string, value any) {
		sets = append(sets, column+" = ?")
		args = append(args, value)
	}
	if patch.RootFolderID != nil {
		if *patch.RootFolderID != "" {
			var kind string
			err := s.db.QueryRow(ctx, `SELECT kind FROM library_items WHERE id = ?`, id).Scan(&kind)
			if errors.Is(err, sql.ErrNoRows) {
				return apierr.BadRequest("Library item not found", nil)
			}
			if err != nil {
				return err
			}
			if err := s.assertRootCompatible(ctx, kind, *patch.RootFolderID); err != nil {
				return err
			}
		}
		addSet("root_folder_id", *patch.RootFolderID)
	}
	if patch.Monitored != nil {
		if *patch.Monitored {
			addSet("monitored", 1)
		} else {
			addSet("monitored", 0)
		}
	}
	if patch.QualityProfileID != nil {
		addSet("quality_profile_id", *patch.QualityProfileID)
	}
	if patch.ReleaseProfileID != nil {
		addSet("release_profile_id", *patch.ReleaseProfileID)
	} else if patch.ClearReleaseProfile {
		addSet("release_profile_id", nil)
	}
	if patch.TranscodeProfileID != nil {
		addSet("transcode_profile_id", *patch.TranscodeProfileID)
	} else if patch.ClearTranscodeProfile {
		addSet("transcode_profile_id", nil)
	}
	if patch.SubtitleProfileID != nil {
		addSet("subtitle_profile_id", *patch.SubtitleProfileID)
	} else if patch.ClearSubtitleProfile {
		addSet("subtitle_profile_id", nil)
	}
	if patch.SubtitleAuto != nil {
		if *patch.SubtitleAuto {
			addSet("subtitle_auto", 1)
		} else {
			addSet("subtitle_auto", 0)
		}
	}
	if patch.SubtitleUpgrade != nil {
		if *patch.SubtitleUpgrade {
			addSet("subtitle_upgrade", 1)
		} else {
			addSet("subtitle_upgrade", 0)
		}
	}
	if patch.Tags != nil {
		tagsJSON := jsonSliceString(*patch.Tags)
		addSet("tags", tagsJSON)
	}
	if patch.Title != nil {
		addSet("title", *patch.Title)
		addSet("sort_title", metadata.NormalizeSortTitle(*patch.Title))
	}
	if patch.ExpiresAt != nil {
		addSet("expires_at", *patch.ExpiresAt)
	} else if patch.ClearExpiresAt {
		addSet("expires_at", nil)
	}
	if patch.CleanupDays != nil {
		addSet("cleanup_days", *patch.CleanupDays)
	} else if patch.ClearCleanupDays {
		addSet("cleanup_days", nil)
	}
	if len(sets) == 0 {
		return nil
	}
	addSet("updated_at", now)
	args = append(args, id)
	_, err := s.db.Exec(ctx, `UPDATE library_items SET `+strings.Join(sets, ", ")+` WHERE id = ?`, args...)
	return err
}

// SeasonRow is one season summary returned by CatalogService.seasons.
type SeasonRow struct {
	SeasonNumber int  `json:"seasonNumber"`
	Monitored    bool `json:"monitored"`
	EpisodeCount int  `json:"episodeCount"`
	FileCount    int  `json:"fileCount"`
}

// Seasons lists seasons for a library item with episode/file counts.
func (s *Service) Seasons(ctx context.Context, itemID string) ([]SeasonRow, error) {
	rows, err := s.db.Query(ctx,
		`SELECT s.season_number, s.monitored,
		   (SELECT COUNT(*) FROM episodes e WHERE e.item_id = s.item_id AND e.season_number = s.season_number) AS episode_count,
		   (SELECT COUNT(*) FROM episodes e WHERE e.item_id = s.item_id AND e.season_number = s.season_number AND e.has_file = 1) AS file_count
		 FROM seasons s WHERE s.item_id = ? ORDER BY s.season_number`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeasonRow{}
	for rows.Next() {
		var row SeasonRow
		var monitored int64
		if err := rows.Scan(&row.SeasonNumber, &monitored, &row.EpisodeCount, &row.FileCount); err != nil {
			return nil, err
		}
		row.Monitored = monitored != 0
		out = append(out, row)
	}
	return out, rows.Err()
}

// SetSeasonMonitoring updates a season and its episodes' monitored flag.
func (s *Service) SetSeasonMonitoring(ctx context.Context, itemID string, seasonNumber int, monitored bool) error {
	value := 0
	if monitored {
		value = 1
	}
	return s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		if _, err := tx.Exec(ctx,
			`INSERT INTO seasons (id, item_id, season_number, monitored) VALUES (?, ?, ?, ?)
			 ON CONFLICT(item_id, season_number) DO UPDATE SET monitored = excluded.monitored`,
			ids.NewULID(), itemID, seasonNumber, value); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE episodes SET monitored = ? WHERE item_id = ? AND season_number = ?`, value, itemID, seasonNumber)
		return err
	})
}
