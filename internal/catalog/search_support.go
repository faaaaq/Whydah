package catalog

import (
	"context"
	"database/sql"
	"errors"

	"github.com/faaaaq/whydah/internal/apierr"
)

// Item is the lookup shape used by search and announcements.
type Item struct {
	ID               string
	Kind             string
	Title            string
	Year             *int
	Monitored        bool
	RootFolderID     *string
	TMDBID           *int64
	TVDBID           *int64
	IMDBID           *string
	QualityProfileID *string
	ReleaseProfileID *string
}

// GetItem fetches the search-relevant fields of a library item.
func (s *Service) GetItem(ctx context.Context, id string) (Item, error) {
	var item Item
	var year, tmdbID, tvdbID sql.NullInt64
	var imdb, qualityProfile, releaseProfile, rootFolder sql.NullString
	var monitored int64
	err := s.db.QueryRow(ctx,
		`SELECT id, kind, title, year, monitored, root_folder_id, tmdb_id, tvdb_id, imdb_id, quality_profile_id, release_profile_id
		 FROM library_items WHERE id = ?`, id).
		Scan(&item.ID, &item.Kind, &item.Title, &year, &monitored, &rootFolder, &tmdbID, &tvdbID, &imdb, &qualityProfile, &releaseProfile)
	if errors.Is(err, sql.ErrNoRows) {
		return item, apierr.NotFound("Library item")
	}
	if err != nil {
		return item, err
	}
	item.Monitored = monitored != 0
	if year.Valid {
		value := int(year.Int64)
		item.Year = &value
	}
	if tmdbID.Valid {
		value := tmdbID.Int64
		item.TMDBID = &value
	}
	if tvdbID.Valid {
		value := tvdbID.Int64
		item.TVDBID = &value
	}
	if imdb.Valid {
		value := imdb.String
		item.IMDBID = &value
	}
	if qualityProfile.Valid {
		value := qualityProfile.String
		item.QualityProfileID = &value
	}
	if releaseProfile.Valid {
		value := releaseProfile.String
		item.ReleaseProfileID = &value
	}
	if rootFolder.Valid {
		value := rootFolder.String
		item.RootFolderID = &value
	}
	return item, nil
}

// SetHasFile marks an episode as having an imported media file.
func (s *Service) SetHasFile(ctx context.Context, episodeID string, hasFile bool) error {
	value := 0
	if hasFile {
		value = 1
	}
	_, err := s.db.Exec(ctx, `UPDATE episodes SET has_file = ? WHERE id = ?`, value, episodeID)
	return err
}

// AbsoluteEpisode maps an absolute number to a season/episode pair.
type AbsoluteEpisode struct {
	Season  int
	Episode int
}

// AbsoluteMap mirrors CatalogService.absoluteMap in catalog/items.ts.
func (s *Service) AbsoluteMap(ctx context.Context, itemID string) (map[int]AbsoluteEpisode, error) {
	rows, err := s.db.Query(ctx,
		`SELECT absolute_number, season_number, episode_number FROM episodes WHERE item_id = ? ORDER BY season_number, episode_number`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	result := map[int]AbsoluteEpisode{}
	running := 0
	for rows.Next() {
		var absolute sql.NullInt64
		var season, episode int
		if err := rows.Scan(&absolute, &season, &episode); err != nil {
			return nil, err
		}
		running++
		key := running
		if absolute.Valid && absolute.Int64 != 0 {
			key = int(absolute.Int64)
		} else if absolute.Valid {
			key = int(absolute.Int64)
		}
		result[key] = AbsoluteEpisode{Season: season, Episode: episode}
	}
	return result, rows.Err()
}

// SeasonOffsets mirrors CatalogService.seasonOffsets in catalog/items.ts.
func (s *Service) SeasonOffsets(ctx context.Context, itemID string) (map[int]int, error) {
	rows, err := s.db.Query(ctx,
		`SELECT season_number, COUNT(*) AS n FROM episodes WHERE item_id = ? GROUP BY season_number ORDER BY season_number`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	offsets := map[int]int{}
	running := 0
	for rows.Next() {
		var season int
		var count int
		if err := rows.Scan(&season, &count); err != nil {
			return nil, err
		}
		offsets[season] = running
		running += count
	}
	return offsets, rows.Err()
}
