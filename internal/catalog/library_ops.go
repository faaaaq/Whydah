package catalog

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/storage"
)

// Nullable is an optional JSON field that may be null or omitted.
type Nullable[T any] struct {
	Set   bool
	Value *T
}

func placeholdersFor(n int) string {
	if n <= 0 {
		return ""
	}
	parts := make([]string, n)
	for i := range parts {
		parts[i] = "?"
	}
	return strings.Join(parts, ", ")
}

func uniqueStrings(values []string) []string {
	seen := map[string]bool{}
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

// SetKindMonitoring updates monitored for every item of a kind and returns
// how many rows existed before the update.
func (s *Service) SetKindMonitoring(ctx context.Context, kind string, monitored bool) (int, error) {
	var count int
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) FROM library_items WHERE kind = ?`, kind).Scan(&count); err != nil {
		return 0, err
	}
	value := 0
	if monitored {
		value = 1
	}
	if _, err := s.db.Exec(ctx, `UPDATE library_items SET monitored = ?, updated_at = ? WHERE kind = ?`, value, time.Now().UnixMilli(), kind); err != nil {
		return 0, err
	}
	return count, nil
}

// SearchableItem is a monitored item returned by SearchableMonitored.
type SearchableItem struct {
	ID    string `json:"id"`
	Title string `json:"title"`
	Kind  string `json:"kind"`
}

// SearchableMonitored mirrors CatalogService.searchableMonitored.
func (s *Service) SearchableMonitored(ctx context.Context, kinds []string, now int64, minimumAvailability string) ([]SearchableItem, error) {
	unique := uniqueStrings(kinds)
	if len(unique) == 0 {
		return []SearchableItem{}, nil
	}
	availability := minimumAvailability
	if availability == "" {
		availability = "released"
	}
	movieWhere := "COALESCE(i.digital_release_date, i.physical_release_date, i.theatrical_release_date, 0) <= ?"
	params := make([]any, 0, len(unique)+2)
	for _, kind := range unique {
		params = append(params, kind)
	}
	switch availability {
	case "announced":
		movieWhere = "1 = 1"
	case "inCinemas":
		movieWhere = "COALESCE(i.theatrical_release_date, 0) <= ?"
		params = append(params, now)
	default:
		params = append(params, now)
	}
	params = append(params, now)
	rows, err := s.db.Query(ctx,
		`SELECT i.id, i.title, i.kind FROM library_items i
		 WHERE i.monitored = 1 AND i.kind IN (`+placeholdersFor(len(unique))+`)
		   AND (
		     (i.kind = 'movie' AND `+movieWhere+`)
		     OR EXISTS (
		       SELECT 1 FROM episodes e
		       WHERE e.item_id = i.id AND e.monitored = 1 AND e.has_file = 0
		         AND (e.air_date IS NULL OR e.air_date <= ?)
		     )
		   )
		 ORDER BY i.title`, params...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SearchableItem{}
	for rows.Next() {
		var item SearchableItem
		if err := rows.Scan(&item.ID, &item.Title, &item.Kind); err != nil {
			return nil, err
		}
		out = append(out, item)
	}
	return out, rows.Err()
}

// BulkUpdateInput mirrors the PATCH /library/bulk body.
type BulkUpdateInput struct {
	IDs               []string
	Monitored         *bool
	EpisodeMonitoring *string
	QualityProfileID  Nullable[string]
	ReleaseProfileID  Nullable[string]
	RootFolderID      Nullable[string]
	Tags              *[]string
}

// BulkUpdateResult reports updated items (and episodes when requested).
type BulkUpdateResult struct {
	Updated  int  `json:"updated"`
	Episodes *int `json:"episodes,omitempty"`
}

func (s *Service) assertRootCompatibleKinds(ctx context.Context, kinds []string, rootFolderID string) error {
	var path, category string
	err := s.db.QueryRow(ctx, `SELECT path, category FROM root_folders WHERE id = ?`, rootFolderID).Scan(&path, &category)
	if errors.Is(err, sql.ErrNoRows) {
		return apierr.BadRequest("Root folder not found", nil)
	}
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	for _, kind := range kinds {
		if seen[kind] {
			continue
		}
		seen[kind] = true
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
	}
	return nil
}

// UpdateMany mirrors CatalogService.updateMany.
func (s *Service) UpdateMany(ctx context.Context, input BulkUpdateInput) (BulkUpdateResult, error) {
	unique := uniqueStrings(input.IDs)
	if len(unique) == 0 {
		return BulkUpdateResult{Updated: 0}, nil
	}
	if input.RootFolderID.Set && input.RootFolderID.Value != nil && *input.RootFolderID.Value != "" {
		kinds := []string{}
		for offset := 0; offset < len(unique); offset += 400 {
			end := offset + 400
			if end > len(unique) {
				end = len(unique)
			}
			chunk := unique[offset:end]
			args := make([]any, len(chunk))
			for i, id := range chunk {
				args[i] = id
			}
			rows, err := s.db.Query(ctx, `SELECT DISTINCT kind FROM library_items WHERE id IN (`+placeholdersFor(len(chunk))+`)`, args...)
			if err != nil {
				return BulkUpdateResult{}, err
			}
			for rows.Next() {
				var kind string
				if err := rows.Scan(&kind); err != nil {
					rows.Close()
					return BulkUpdateResult{}, err
				}
				kinds = append(kinds, kind)
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return BulkUpdateResult{}, err
			}
			rows.Close()
		}
		if err := s.assertRootCompatibleKinds(ctx, kinds, *input.RootFolderID.Value); err != nil {
			return BulkUpdateResult{}, err
		}
	}
	sets := []string{}
	args := []any{}
	addSet := func(column string, value any) {
		sets = append(sets, column+" = ?")
		args = append(args, value)
	}
	if input.EpisodeMonitoring != nil {
		addSet("monitored", 1)
	} else if input.Monitored != nil {
		if *input.Monitored {
			addSet("monitored", 1)
		} else {
			addSet("monitored", 0)
		}
	}
	if input.QualityProfileID.Set {
		if input.QualityProfileID.Value == nil {
			addSet("quality_profile_id", nil)
		} else {
			addSet("quality_profile_id", *input.QualityProfileID.Value)
		}
	}
	if input.ReleaseProfileID.Set {
		if input.ReleaseProfileID.Value == nil {
			addSet("release_profile_id", nil)
		} else {
			addSet("release_profile_id", *input.ReleaseProfileID.Value)
		}
	}
	if input.RootFolderID.Set {
		if input.RootFolderID.Value == nil {
			addSet("root_folder_id", nil)
		} else {
			addSet("root_folder_id", *input.RootFolderID.Value)
		}
	}
	if input.Tags != nil {
		addSet("tags", jsonSliceString(*input.Tags))
	}
	if len(sets) == 0 {
		return BulkUpdateResult{Updated: 0}, nil
	}
	now := time.Now().UnixMilli()
	today := time.UnixMilli(now).UTC()
	todayStart := time.Date(today.Year(), today.Month(), today.Day(), 0, 0, 0, 0, time.UTC).UnixMilli()
	addSet("updated_at", now)
	setClause := strings.Join(sets, ", ")
	updated := 0
	episodes := 0
	err := s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		for offset := 0; offset < len(unique); offset += 400 {
			end := offset + 400
			if end > len(unique) {
				end = len(unique)
			}
			chunk := unique[offset:end]
			ph := placeholdersFor(len(chunk))
			chunkArgs := make([]any, len(chunk))
			for i, id := range chunk {
				chunkArgs[i] = id
			}
			var before int
			if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM library_items WHERE id IN (`+ph+`)`, chunkArgs...).Scan(&before); err != nil {
				return err
			}
			updateArgs := make([]any, 0, len(args)+len(chunkArgs))
			updateArgs = append(updateArgs, args...)
			updateArgs = append(updateArgs, chunkArgs...)
			if _, err := tx.Exec(ctx, `UPDATE library_items SET `+setClause+` WHERE id IN (`+ph+`)`, updateArgs...); err != nil {
				return err
			}
			updated += before
			if input.EpisodeMonitoring != nil {
				count, err := applyEpisodeMonitoring(ctx, tx, chunk, *input.EpisodeMonitoring, now, todayStart)
				if err != nil {
					return err
				}
				episodes += count
			}
		}
		return nil
	})
	if err != nil {
		return BulkUpdateResult{}, err
	}
	result := BulkUpdateResult{Updated: updated}
	if input.EpisodeMonitoring != nil {
		value := episodes
		result.Episodes = &value
	}
	return result, nil
}

type seasonRangeRow struct {
	ItemID string
	Season int
	MinAir *int64
	MaxAir *int64
}

func currentSeasonForRows(rows []seasonRangeRow, now int64) *int {
	sorted := append([]seasonRangeRow{}, rows...)
	sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Season < sorted[j].Season })
	dated := []seasonRangeRow{}
	for _, row := range sorted {
		if row.MinAir != nil && row.MaxAir != nil {
			dated = append(dated, row)
		}
	}
	airing := []seasonRangeRow{}
	for _, row := range dated {
		if *row.MinAir <= now && *row.MaxAir >= now {
			airing = append(airing, row)
		}
	}
	if len(airing) > 0 {
		value := airing[len(airing)-1].Season
		return &value
	}
	if len(sorted) == 0 {
		return nil
	}
	value := sorted[len(sorted)-1].Season
	return &value
}

func applyEpisodeMonitoring(ctx context.Context, tx *whydahdb.Raw, ids []string, mode string, now, todayStart int64) (int, error) {
	if len(ids) == 0 {
		return 0, nil
	}
	args := make([]any, len(ids))
	for i, id := range ids {
		args[i] = id
	}
	rows, err := tx.Query(ctx, `SELECT id FROM library_items WHERE kind != 'movie' AND id IN (`+placeholdersFor(len(ids))+`)`, args...)
	if err != nil {
		return 0, err
	}
	itemIDs := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return 0, err
		}
		itemIDs = append(itemIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	if len(itemIDs) == 0 {
		return 0, nil
	}
	itemArgs := make([]any, len(itemIDs))
	for i, id := range itemIDs {
		itemArgs[i] = id
	}
	itemPH := placeholdersFor(len(itemIDs))
	switch mode {
	case "all":
		if _, err := tx.Exec(ctx, `UPDATE episodes SET monitored = 1 WHERE item_id IN (`+itemPH+`)`, itemArgs...); err != nil {
			return 0, err
		}
	case "future":
		updateArgs := append([]any{todayStart}, itemArgs...)
		if _, err := tx.Exec(ctx,
			`UPDATE episodes SET monitored = CASE WHEN air_date IS NOT NULL AND air_date >= ? THEN 1 ELSE 0 END
			 WHERE item_id IN (`+itemPH+`)`, updateArgs...); err != nil {
			return 0, err
		}
	default:
		rangesByItem := map[string][]seasonRangeRow{}
		rangeRows, err := tx.Query(ctx,
			`SELECT item_id, season_number, MIN(air_date), MAX(air_date)
			 FROM episodes
			 WHERE item_id IN (`+itemPH+`) AND season_number > 0
			 GROUP BY item_id, season_number ORDER BY item_id, season_number`, itemArgs...)
		if err != nil {
			return 0, err
		}
		for rangeRows.Next() {
			var itemID string
			var season int
			var minAir, maxAir sql.NullInt64
			if err := rangeRows.Scan(&itemID, &season, &minAir, &maxAir); err != nil {
				rangeRows.Close()
				return 0, err
			}
			row := seasonRangeRow{ItemID: itemID, Season: season}
			if minAir.Valid {
				value := minAir.Int64
				row.MinAir = &value
			}
			if maxAir.Valid {
				value := maxAir.Int64
				row.MaxAir = &value
			}
			rangesByItem[itemID] = append(rangesByItem[itemID], row)
		}
		if err := rangeRows.Err(); err != nil {
			rangeRows.Close()
			return 0, err
		}
		rangeRows.Close()
		for _, itemID := range itemIDs {
			currentSeason := currentSeasonForRows(rangesByItem[itemID], now)
			var seasonValue any
			if currentSeason != nil {
				seasonValue = *currentSeason
			}
			if _, err := tx.Exec(ctx,
				`UPDATE episodes SET monitored = CASE
				   WHEN (season_number > 0 AND season_number = ?) OR (air_date IS NOT NULL AND air_date >= ?)
				   THEN 1 ELSE 0 END
				 WHERE item_id = ?`, seasonValue, todayStart, itemID); err != nil {
				return 0, err
			}
		}
	}
	if _, err := tx.Exec(ctx,
		`UPDATE seasons SET monitored = CASE WHEN EXISTS (
		   SELECT 1 FROM episodes e
		   WHERE e.item_id = seasons.item_id AND e.season_number = seasons.season_number AND e.monitored = 1
		 ) THEN 1 ELSE 0 END
		 WHERE item_id IN (`+itemPH+`)`, itemArgs...); err != nil {
		return 0, err
	}
	var count int
	if err := tx.QueryRow(ctx, `SELECT COUNT(*) FROM episodes WHERE item_id IN (`+itemPH+`) AND monitored = 1`, itemArgs...).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}

// MonitoringPolicyResult reports ApplyMonitoringPolicy counts.
type MonitoringPolicyResult struct {
	Total       int `json:"total"`
	Monitored   int `json:"monitored"`
	Unmonitored int `json:"unmonitored"`
}

// ApplyMonitoringPolicy mirrors CatalogService.applyMonitoringPolicy.
func (s *Service) ApplyMonitoringPolicy(ctx context.Context, policy string) (MonitoringPolicyResult, error) {
	now := time.Now().UnixMilli()
	rows, err := s.db.Query(ctx,
		`SELECT i.id, i.kind, i.status,
		   (SELECT MAX(e.air_date) FROM episodes e WHERE e.item_id = i.id) AS max_air
		 FROM library_items i`)
	if err != nil {
		return MonitoringPolicyResult{}, err
	}
	type row struct {
		id     string
		kind   string
		status string
		maxAir sql.NullInt64
	}
	all := []row{}
	for rows.Next() {
		var r row
		var status sql.NullString
		if err := rows.Scan(&r.id, &r.kind, &status, &r.maxAir); err != nil {
			rows.Close()
			return MonitoringPolicyResult{}, err
		}
		r.status = status.String
		all = append(all, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return MonitoringPolicyResult{}, err
	}
	rows.Close()
	monitored := []string{}
	off := []string{}
	for _, r := range all {
		future := r.maxAir.Valid && r.maxAir.Int64 > now
		var desired bool
		switch policy {
		case "monitored":
			desired = true
		case "unmonitored":
			desired = false
		default:
			desired = r.kind != "movie" && (isStillAiring(r.status) || future)
		}
		if desired {
			monitored = append(monitored, r.id)
		} else {
			off = append(off, r.id)
		}
	}
	err = s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		for _, pair := range []struct {
			value int
			list  []string
		}{{1, monitored}, {0, off}} {
			for offset := 0; offset < len(pair.list); offset += 400 {
				end := offset + 400
				if end > len(pair.list) {
					end = len(pair.list)
				}
				chunk := pair.list[offset:end]
				args := make([]any, 0, len(chunk)+2)
				args = append(args, pair.value, now)
				for _, id := range chunk {
					args = append(args, id)
				}
				if _, err := tx.Exec(ctx,
					`UPDATE library_items SET monitored = ?, updated_at = ? WHERE id IN (`+placeholdersFor(len(chunk))+`)`, args...); err != nil {
					return err
				}
			}
		}
		return nil
	})
	if err != nil {
		return MonitoringPolicyResult{}, err
	}
	return MonitoringPolicyResult{Total: len(all), Monitored: len(monitored), Unmonitored: len(off)}, nil
}

// RemoveResult lists files and folders removed with an item.
type RemoveResult struct {
	DeletedFiles   []string `json:"deletedFiles"`
	DeletedFolders []string `json:"deletedFolders"`
}

type itemBasics struct {
	id           string
	title        string
	kind         string
	rootFolderID *string
}

func (s *Service) getItemBasics(ctx context.Context, id string) (itemBasics, error) {
	var out itemBasics
	var root sql.NullString
	err := s.db.QueryRow(ctx, `SELECT id, title, kind, root_folder_id FROM library_items WHERE id = ?`, id).
		Scan(&out.id, &out.title, &out.kind, &root)
	if errors.Is(err, sql.ErrNoRows) {
		return out, apierr.NotFound("Library item")
	}
	if err != nil {
		return out, err
	}
	if root.Valid {
		value := root.String
		out.rootFolderID = &value
	}
	return out, nil
}

// Remove mirrors CatalogService.remove, optionally deleting files from disk.
func (s *Service) Remove(ctx context.Context, id string, deleteFiles bool) (RemoveResult, error) {
	item, err := s.getItemBasics(ctx, id)
	if err != nil {
		return RemoveResult{}, err
	}
	rows, err := s.db.Query(ctx, `SELECT path FROM media_files WHERE item_id = ?`, id)
	if err != nil {
		return RemoveResult{}, err
	}
	filePaths := []string{}
	for rows.Next() {
		var path string
		if err := rows.Scan(&path); err != nil {
			rows.Close()
			return RemoveResult{}, err
		}
		filePaths = append(filePaths, path)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return RemoveResult{}, err
	}
	rows.Close()
	deletedFolders := []string{}
	if deleteFiles {
		rootRows, err := s.db.Query(ctx, `SELECT id, path FROM root_folders`)
		if err != nil {
			return RemoveResult{}, err
		}
		type rootFolder struct{ id, path string }
		roots := []rootFolder{}
		for rootRows.Next() {
			var root rootFolder
			if err := rootRows.Scan(&root.id, &root.path); err != nil {
				rootRows.Close()
				return RemoveResult{}, err
			}
			roots = append(roots, root)
		}
		if err := rootRows.Err(); err != nil {
			rootRows.Close()
			return RemoveResult{}, err
		}
		rootRows.Close()
		rootPaths := []string{}
		itemRoot := ""
		for _, root := range roots {
			if item.rootFolderID != nil && root.id == *item.rootFolderID {
				itemRoot = root.path
				break
			}
		}
		if itemRoot != "" {
			rootPaths = append(rootPaths, itemRoot)
			for _, root := range roots {
				if item.rootFolderID != nil && root.id == *item.rootFolderID {
					continue
				}
				rootPaths = append(rootPaths, root.path)
			}
		} else {
			for _, root := range roots {
				rootPaths = append(rootPaths, root.path)
			}
		}
		otherRows, err := s.db.Query(ctx, `SELECT path FROM media_files WHERE item_id IS NOT NULL AND item_id != ?`, id)
		if err != nil {
			return RemoveResult{}, err
		}
		otherPaths := []string{}
		for otherRows.Next() {
			var path string
			if err := otherRows.Scan(&path); err != nil {
				otherRows.Close()
				return RemoveResult{}, err
			}
			otherPaths = append(otherPaths, path)
		}
		if err := otherRows.Err(); err != nil {
			otherRows.Close()
			return RemoveResult{}, err
		}
		otherRows.Close()
		deleted, err := storage.DeleteItemFiles(filePaths, rootPaths, otherPaths)
		if err != nil {
			return RemoveResult{}, apierr.BadRequest(err.Error(), nil)
		}
		deletedFolders = deleted.DeletedFolders
		now := time.Now().UnixMilli()
		for _, path := range filePaths {
			if _, err := s.db.Exec(ctx,
				`INSERT INTO file_history (id, media_file_id, action, from_path, reason, at) VALUES (?, NULL, 'deleted', ?, ?, ?)`,
				ids.NewULID(), path, fmt.Sprintf("Item %s removed with files", item.title), now); err != nil {
				return RemoveResult{}, err
			}
		}
	}
	err = s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		for _, stmt := range []string{
			`DELETE FROM episodes WHERE item_id = ?`,
			`DELETE FROM seasons WHERE item_id = ?`,
			`DELETE FROM item_versions WHERE item_id = ?`,
			`DELETE FROM anime_mappings WHERE item_id = ?`,
		} {
			if _, err := tx.Exec(ctx, stmt, id); err != nil {
				return err
			}
		}
		if deleteFiles {
			if _, err := tx.Exec(ctx, `DELETE FROM media_files WHERE item_id = ?`, id); err != nil {
				return err
			}
		} else {
			if _, err := tx.Exec(ctx, `UPDATE media_files SET item_id = NULL, episode_id = NULL, status = 'unmapped' WHERE item_id = ?`, id); err != nil {
				return err
			}
		}
		_, err := tx.Exec(ctx, `DELETE FROM library_items WHERE id = ?`, id)
		return err
	})
	if err != nil {
		return RemoveResult{}, err
	}
	result := RemoveResult{DeletedFiles: []string{}, DeletedFolders: deletedFolders}
	if deleteFiles {
		result.DeletedFiles = filePaths
	}
	if result.DeletedFolders == nil {
		result.DeletedFolders = []string{}
	}
	return result, nil
}

// ItemVersion is one edition/variant row.
type ItemVersion struct {
	ID               string  `json:"id"`
	ItemID           string  `json:"itemId"`
	Name             string  `json:"name"`
	Kind             string  `json:"kind"`
	QualityProfileID *string `json:"qualityProfileId"`
	ReleaseProfileID *string `json:"releaseProfileId"`
	Monitored        bool    `json:"monitored"`
	IsPreferred      bool    `json:"isPreferred"`
	CreatedAt        int64   `json:"createdAt"`
}

// VersionWithFile adds file info to ItemVersion.
type VersionWithFile struct {
	ItemVersion
	HasFile  bool    `json:"hasFile"`
	FilePath *string `json:"filePath"`
	Size     *int64  `json:"size"`
}

func scanItemVersion(scanner interface{ Scan(...any) error }) (ItemVersion, error) {
	var version ItemVersion
	var quality, release sql.NullString
	var monitored, preferred int64
	if err := scanner.Scan(&version.ID, &version.ItemID, &version.Name, &version.Kind, &quality, &release, &monitored, &preferred, &version.CreatedAt); err != nil {
		return version, err
	}
	if quality.Valid {
		value := quality.String
		version.QualityProfileID = &value
	}
	if release.Valid {
		value := release.String
		version.ReleaseProfileID = &value
	}
	version.Monitored = monitored != 0
	version.IsPreferred = preferred != 0
	return version, nil
}

// Versions lists versions for an item with media file details.
func (s *Service) Versions(ctx context.Context, itemID string) ([]VersionWithFile, error) {
	rows, err := s.db.Query(ctx,
		`SELECT v.id, v.item_id, v.name, v.kind, v.quality_profile_id, v.release_profile_id, v.monitored, v.is_preferred, v.created_at,
		   (SELECT f.path FROM media_files f WHERE f.version_id = v.id AND f.status != 'missing' ORDER BY f.size DESC LIMIT 1) AS file_path,
		   (SELECT f.size FROM media_files f WHERE f.version_id = v.id AND f.status != 'missing' ORDER BY f.size DESC LIMIT 1) AS file_size
		 FROM item_versions v WHERE v.item_id = ? ORDER BY v.created_at`, itemID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []VersionWithFile{}
	for rows.Next() {
		var version VersionWithFile
		var quality, release, filePath sql.NullString
		var monitored, preferred int64
		var size sql.NullInt64
		if err := rows.Scan(&version.ID, &version.ItemID, &version.Name, &version.Kind, &quality, &release, &monitored, &preferred, &version.CreatedAt, &filePath, &size); err != nil {
			return nil, err
		}
		if quality.Valid {
			value := quality.String
			version.QualityProfileID = &value
		}
		if release.Valid {
			value := release.String
			version.ReleaseProfileID = &value
		}
		version.Monitored = monitored != 0
		version.IsPreferred = preferred != 0
		if filePath.Valid && filePath.String != "" {
			version.HasFile = true
			value := filePath.String
			version.FilePath = &value
		}
		if size.Valid {
			value := size.Int64
			version.Size = &value
		}
		out = append(out, version)
	}
	return out, rows.Err()
}

// AddVersionInput is the body for POST /library/:id/versions.
type AddVersionInput struct {
	Name             string
	QualityProfileID *string
	Monitored        *bool
}

// AddVersion creates an edition on an item.
func (s *Service) AddVersion(ctx context.Context, itemID string, input AddVersionInput) (ItemVersion, error) {
	if _, err := s.getItemBasics(ctx, itemID); err != nil {
		return ItemVersion{}, err
	}
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return ItemVersion{}, apierr.BadRequest("Version name is required", nil)
	}
	qualityNode, releaseNode, err := s.itemProfileDefaults(ctx, itemID)
	if err != nil {
		return ItemVersion{}, err
	}
	var qualityValue any
	if input.QualityProfileID != nil {
		qualityValue = *input.QualityProfileID
	} else if qualityNode.Valid {
		qualityValue = qualityNode.String
	}
	var releaseValue any
	if releaseNode.Valid {
		releaseValue = releaseNode.String
	}
	monitored := 1
	if input.Monitored != nil && !*input.Monitored {
		monitored = 0
	}
	id := ids.NewULID()
	now := time.Now().UnixMilli()
	if _, err := s.db.Exec(ctx,
		`INSERT INTO item_versions (id, item_id, name, kind, quality_profile_id, release_profile_id, monitored, is_preferred, created_at)
		 VALUES (?, ?, ?, 'edition', ?, ?, ?, 0, ?)`,
		id, itemID, name, qualityValue, releaseValue, monitored, now); err != nil {
		return ItemVersion{}, err
	}
	row := s.db.QueryRow(ctx, `SELECT id, item_id, name, kind, quality_profile_id, release_profile_id, monitored, is_preferred, created_at FROM item_versions WHERE id = ?`, id)
	return scanItemVersion(row)
}

func (s *Service) itemProfileDefaults(ctx context.Context, itemID string) (sql.NullString, sql.NullString, error) {
	var quality, release sql.NullString
	err := s.db.QueryRow(ctx, `SELECT quality_profile_id, release_profile_id FROM library_items WHERE id = ?`, itemID).Scan(&quality, &release)
	return quality, release, err
}

// UpdateVersionInput is the PATCH /versions/:id body.
type UpdateVersionInput struct {
	Monitored        *bool
	QualityProfileID Nullable[string]
	IsPreferred      *bool
}

// UpdateVersion updates an edition.
func (s *Service) UpdateVersion(ctx context.Context, versionID string, patch UpdateVersionInput) (ItemVersion, error) {
	var itemID string
	err := s.db.QueryRow(ctx, `SELECT item_id FROM item_versions WHERE id = ?`, versionID).Scan(&itemID)
	if errors.Is(err, sql.ErrNoRows) {
		return ItemVersion{}, apierr.NotFound("Version")
	}
	if err != nil {
		return ItemVersion{}, err
	}
	if patch.Monitored != nil {
		value := 0
		if *patch.Monitored {
			value = 1
		}
		if _, err := s.db.Exec(ctx, `UPDATE item_versions SET monitored = ? WHERE id = ?`, value, versionID); err != nil {
			return ItemVersion{}, err
		}
	}
	if patch.QualityProfileID.Set {
		var value any
		if patch.QualityProfileID.Value != nil {
			value = *patch.QualityProfileID.Value
		}
		if _, err := s.db.Exec(ctx, `UPDATE item_versions SET quality_profile_id = ? WHERE id = ?`, value, versionID); err != nil {
			return ItemVersion{}, err
		}
	}
	if patch.IsPreferred != nil && *patch.IsPreferred {
		if _, err := s.db.Exec(ctx, `UPDATE item_versions SET is_preferred = 0 WHERE item_id = ?`, itemID); err != nil {
			return ItemVersion{}, err
		}
		if _, err := s.db.Exec(ctx, `UPDATE item_versions SET is_preferred = 1 WHERE id = ?`, versionID); err != nil {
			return ItemVersion{}, err
		}
	}
	row := s.db.QueryRow(ctx, `SELECT id, item_id, name, kind, quality_profile_id, release_profile_id, monitored, is_preferred, created_at FROM item_versions WHERE id = ?`, versionID)
	return scanItemVersion(row)
}

// RemoveVersion detaches media files and deletes a version.
func (s *Service) RemoveVersion(ctx context.Context, versionID string) error {
	if _, err := s.db.Exec(ctx, `UPDATE media_files SET version_id = NULL WHERE version_id = ?`, versionID); err != nil {
		return err
	}
	_, err := s.db.Exec(ctx, `DELETE FROM item_versions WHERE id = ?`, versionID)
	return err
}

// EpisodeRow mirrors CatalogService.episodes output.
type EpisodeRow struct {
	ID             string  `json:"id"`
	ItemID         string  `json:"itemId"`
	SeasonNumber   int     `json:"seasonNumber"`
	EpisodeNumber  int     `json:"episodeNumber"`
	AbsoluteNumber *int    `json:"absoluteNumber"`
	AirDate        *int64  `json:"airDate"`
	Title          *string `json:"title"`
	Monitored      bool    `json:"monitored"`
	HasFile        bool    `json:"hasFile"`
	MappingSource  string  `json:"mappingSource"`
}

// Episodes lists episodes for an item, optionally filtered by season.
func (s *Service) Episodes(ctx context.Context, itemID string, season *int) ([]EpisodeRow, error) {
	query := `SELECT id, item_id, season_number, episode_number, absolute_number, air_date, title, monitored, has_file, mapping_source FROM episodes WHERE item_id = ?`
	args := []any{itemID}
	if season != nil {
		query += ` AND season_number = ?`
		args = append(args, *season)
	}
	query += ` ORDER BY season_number, episode_number`
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []EpisodeRow{}
	for rows.Next() {
		var episode EpisodeRow
		var absolute, airDate sql.NullInt64
		var title sql.NullString
		var monitored, hasFile int64
		if err := rows.Scan(&episode.ID, &episode.ItemID, &episode.SeasonNumber, &episode.EpisodeNumber, &absolute, &airDate, &title, &monitored, &hasFile, &episode.MappingSource); err != nil {
			return nil, err
		}
		if absolute.Valid && absolute.Int64 != 0 {
			value := int(absolute.Int64)
			episode.AbsoluteNumber = &value
		}
		if airDate.Valid && airDate.Int64 != 0 {
			value := airDate.Int64
			episode.AirDate = &value
		}
		if title.Valid {
			value := title.String
			episode.Title = &value
		}
		episode.Monitored = monitored != 0
		episode.HasFile = hasFile != 0
		out = append(out, episode)
	}
	return out, rows.Err()
}

// EpisodeRef identifies an episode within an item.
type EpisodeRef struct {
	Season  int `json:"season"`
	Episode int `json:"episode"`
}

// SetEpisodeMonitoring toggles monitored for specific episodes.
func (s *Service) SetEpisodeMonitoring(ctx context.Context, itemID string, episodes []EpisodeRef, monitored bool) error {
	value := 0
	if monitored {
		value = 1
	}
	return s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		for _, episode := range episodes {
			if _, err := tx.Exec(ctx,
				`UPDATE episodes SET monitored = ? WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
				value, itemID, episode.Season, episode.Episode); err != nil {
				return err
			}
		}
		return nil
	})
}

// SyncEpisodeInput is one provider episode to upsert.
type SyncEpisodeInput struct {
	Season   int
	Episode  int
	Title    *string
	AirDate  *string
	Absolute *int
}

// SyncEpisodes upserts provider episodes and creates season rows.
func (s *Service) SyncEpisodes(ctx context.Context, itemID string, episodes []SyncEpisodeInput) (int, int, error) {
	added := 0
	updated := 0
	err := s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		seasonSet := map[int]bool{}
		seasons := []int{}
		for _, episode := range episodes {
			if !seasonSet[episode.Season] {
				seasonSet[episode.Season] = true
				seasons = append(seasons, episode.Season)
			}
			var existingID, mappingSource string
			err := tx.QueryRow(ctx,
				`SELECT id, mapping_source FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
				itemID, episode.Season, episode.Episode).Scan(&existingID, &mappingSource)
			var titleValue any
			if episode.Title != nil {
				titleValue = *episode.Title
			}
			var airDateValue any
			if episode.AirDate != nil && *episode.AirDate != "" {
				airDateValue = parseMetadataDateMs(*episode.AirDate)
			}
			absoluteValue := intValuePtr(episode.Absolute)
			if errors.Is(err, sql.ErrNoRows) {
				if _, err := tx.Exec(ctx,
					`INSERT INTO episodes (id, item_id, season_number, episode_number, absolute_number, air_date, title, monitored, has_file, mapping_source, mapping_confidence)
					 VALUES (?, ?, ?, ?, ?, ?, ?, 1, 0, 'provider', 'high')`,
					ids.NewULID(), itemID, episode.Season, episode.Episode, absoluteValue, airDateValue, titleValue); err != nil {
					return err
				}
				added++
				continue
			}
			if err != nil {
				return err
			}
			if mappingSource == "user" {
				continue
			}
			if _, err := tx.Exec(ctx,
				`UPDATE episodes SET title = COALESCE(?, title), air_date = COALESCE(?, air_date), absolute_number = COALESCE(?, absolute_number) WHERE id = ?`,
				titleValue, airDateValue, absoluteValue, existingID); err != nil {
				return err
			}
			updated++
		}
		for _, season := range seasons {
			if _, err := tx.Exec(ctx,
				`INSERT INTO seasons (id, item_id, season_number, monitored) VALUES (?, ?, ?, 1)
				 ON CONFLICT(item_id, season_number) DO NOTHING`,
				ids.NewULID(), itemID, season); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		return 0, 0, err
	}
	return added, updated, nil
}

// EpisodeMapping overrides an episode's numbering.
type EpisodeMapping struct {
	Season   int
	Episode  int
	Absolute *int
}

// OverrideEpisodeMapping sets a user mapping for an episode.
func (s *Service) OverrideEpisodeMapping(ctx context.Context, itemID, episodeID string, mapping EpisodeMapping) error {
	_, err := s.db.Exec(ctx,
		`UPDATE episodes SET season_number = ?, episode_number = ?, absolute_number = ?, mapping_source = 'user', mapping_confidence = 'verified'
		 WHERE id = ? AND item_id = ?`,
		mapping.Season, mapping.Episode, intValuePtr(mapping.Absolute), episodeID, itemID)
	return err
}

// RecomputeAnimeAbsolute fills missing absolute numbers in airing order.
func (s *Service) RecomputeAnimeAbsolute(ctx context.Context, itemID string) (int, error) {
	rows, err := s.db.Query(ctx, `SELECT id, absolute_number FROM episodes WHERE item_id = ? ORDER BY season_number, episode_number`, itemID)
	if err != nil {
		return 0, err
	}
	type row struct {
		id       string
		absolute sql.NullInt64
	}
	list := []row{}
	for rows.Next() {
		var r row
		if err := rows.Scan(&r.id, &r.absolute); err != nil {
			rows.Close()
			return 0, err
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	running := 0
	updated := 0
	for _, r := range list {
		running++
		if !r.absolute.Valid {
			if _, err := s.db.Exec(ctx, `UPDATE episodes SET absolute_number = ? WHERE id = ?`, running, r.id); err != nil {
				return 0, err
			}
			updated++
		}
	}
	return updated, nil
}

// MissingEpisode is one wanted episode row.
type MissingEpisode struct {
	ItemID  string `json:"itemId"`
	Title   string `json:"title"`
	Season  int    `json:"season"`
	Episode int    `json:"episode"`
	AirDate *int64 `json:"airDate"`
}

// Missing lists monitored, missing episodes ordered by air date.
func (s *Service) Missing(ctx context.Context, limit int) ([]MissingEpisode, error) {
	rows, err := s.db.Query(ctx,
		`SELECT e.item_id, i.title, e.season_number, e.episode_number, e.air_date
		 FROM episodes e JOIN library_items i ON i.id = e.item_id
		 WHERE e.monitored = 1 AND e.has_file = 0 AND i.monitored = 1
		 ORDER BY e.air_date DESC NULLS LAST LIMIT ?`, limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []MissingEpisode{}
	for rows.Next() {
		var row MissingEpisode
		var airDate sql.NullInt64
		if err := rows.Scan(&row.ItemID, &row.Title, &row.Season, &row.Episode, &airDate); err != nil {
			return nil, err
		}
		if airDate.Valid {
			value := airDate.Int64
			row.AirDate = &value
		}
		out = append(out, row)
	}
	return out, rows.Err()
}
