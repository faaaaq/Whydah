// Package importlists ports packages/core/src/catalog/import-lists.ts.
package importlists

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/catalog"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/metadata"
)

// List is an import list view.
type List struct {
	ID              string         `json:"id"`
	Kind            string         `json:"kind"`
	Name            string         `json:"name"`
	Settings        map[string]any `json:"settings"`
	AutoMonitor     bool           `json:"autoMonitor"`
	SyncIntervalMin int            `json:"syncIntervalMin"`
	Enabled         bool           `json:"enabled"`
	LastSyncAt      *int64         `json:"lastSyncAt"`
}

// Options configures the import list service.
type Options struct {
	DB       *db.Raw
	Logger   *slog.Logger
	Metadata *metadata.Service
	Catalog  *catalog.Service
}

// Service manages TMDB import lists.
type Service struct {
	db       *db.Raw
	logger   *slog.Logger
	metadata *metadata.Service
	catalog  *catalog.Service
}

// NewService creates an import list service.
func NewService(opts Options) *Service {
	return &Service{db: opts.DB, logger: opts.Logger, metadata: opts.Metadata, catalog: opts.Catalog}
}

type listRow struct {
	id, kind, name string
	settingsEnc    sql.NullString
	autoMonitor    int
	syncInterval   int
	enabled        int
	lastSyncAt     sql.NullInt64
}

func scanListRow(scanner interface{ Scan(...any) error }) (listRow, error) {
	var row listRow
	err := scanner.Scan(&row.id, &row.kind, &row.name, &row.settingsEnc, &row.autoMonitor, &row.syncInterval, &row.enabled, &row.lastSyncAt)
	return row, err
}

func mapList(row listRow) List {
	settings := map[string]any{}
	if row.settingsEnc.Valid && row.settingsEnc.String != "" {
		var parsed map[string]any
		if json.Unmarshal([]byte(row.settingsEnc.String), &parsed) == nil && parsed != nil {
			settings = parsed
		}
	}
	var lastSync *int64
	if row.lastSyncAt.Valid && row.lastSyncAt.Int64 != 0 {
		value := row.lastSyncAt.Int64
		lastSync = &value
	}
	return List{
		ID: row.id, Kind: row.kind, Name: row.name, Settings: settings,
		AutoMonitor: row.autoMonitor != 0, SyncIntervalMin: row.syncInterval,
		Enabled: row.enabled != 0, LastSyncAt: lastSync,
	}
}

// List lists import lists ordered by name.
func (s *Service) List(ctx context.Context) ([]List, error) {
	rows, err := s.db.Query(ctx, `SELECT id, kind, name, settings_enc, auto_monitor, sync_interval_min, enabled, last_sync_at FROM import_lists ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []List{}
	for rows.Next() {
		row, err := scanListRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, mapList(row))
	}
	return out, rows.Err()
}

// SaveInput is the service.save input.
type SaveInput struct {
	ID              *string
	Kind            string
	Name            string
	Settings        map[string]any
	AutoMonitor     bool
	SyncIntervalMin int
	Enabled         *bool
}

// Save upserts an import list.
func (s *Service) Save(ctx context.Context, input SaveInput) (List, error) {
	if strings.TrimSpace(input.Name) == "" {
		return List{}, apierr.BadRequest("List name is required", nil)
	}
	id := ""
	if input.ID != nil {
		id = strings.TrimSpace(*input.ID)
	}
	if id == "" {
		id = ids.NewULID()
	}
	settings := input.Settings
	if settings == nil {
		settings = map[string]any{}
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		return List{}, err
	}
	interval := input.SyncIntervalMin
	if interval == 0 {
		interval = 1440
	}
	enabled := 1
	if input.Enabled != nil && !*input.Enabled {
		enabled = 0
	}
	autoMonitor := 0
	if input.AutoMonitor {
		autoMonitor = 1
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO import_lists (id, kind, name, settings_enc, auto_monitor, sync_interval_min, enabled, last_sync_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, NULL)
		 ON CONFLICT(id) DO UPDATE SET kind = excluded.kind, name = excluded.name, settings_enc = excluded.settings_enc,
		   auto_monitor = excluded.auto_monitor, sync_interval_min = excluded.sync_interval_min, enabled = excluded.enabled`,
		id, input.Kind, strings.TrimSpace(input.Name), string(encoded), autoMonitor, interval, enabled); err != nil {
		return List{}, err
	}
	row, err := scanListRow(s.db.QueryRow(ctx, `SELECT id, kind, name, settings_enc, auto_monitor, sync_interval_min, enabled, last_sync_at FROM import_lists WHERE id = ?`, id))
	if err != nil {
		return List{}, err
	}
	return mapList(row), nil
}

// Remove deletes an import list.
func (s *Service) Remove(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM import_lists WHERE id = ?`, id)
	return err
}

// SyncResult reports one import list sync.
type SyncResult struct {
	Found   int `json:"found"`
	Added   int `json:"added"`
	Skipped int `json:"skipped"`
}

// Sync imports titles from the list's metadata feed.
func (s *Service) Sync(ctx context.Context, id string) (SyncResult, error) {
	row, err := scanListRow(s.db.QueryRow(ctx, `SELECT id, kind, name, settings_enc, auto_monitor, sync_interval_min, enabled, last_sync_at FROM import_lists WHERE id = ?`, id))
	if errors.Is(err, sql.ErrNoRows) {
		return SyncResult{}, apierr.NotFound("Import list")
	}
	if err != nil {
		return SyncResult{}, err
	}
	list := mapList(row)
	mediaKind := "series"
	if strings.HasSuffix(list.Kind, "movie") {
		mediaKind = "movie"
	}
	var results []metadata.SearchResult
	if strings.HasPrefix(list.Kind, "tmdb-trending") {
		results = s.metadata.Trending(ctx, metadata.Kind(mediaKind), "week")
	} else {
		results = s.metadata.Popular(ctx, metadata.Kind(mediaKind))
	}
	roots, err := s.catalog.RootFolders(ctx)
	if err != nil {
		return SyncResult{}, err
	}
	rootFolderID := ""
	if value, ok := list.Settings["rootFolderId"].(string); ok && value != "" {
		rootFolderID = value
	} else {
		wantedCategory := "series"
		if mediaKind == "movie" {
			wantedCategory = "movies"
		}
		for _, root := range roots {
			if root.Category == wantedCategory {
				rootFolderID = root.ID
				break
			}
		}
		if rootFolderID == "" && len(roots) > 0 {
			rootFolderID = roots[0].ID
		}
	}
	profiles, err := s.catalog.QualityProfiles(ctx)
	if err != nil {
		return SyncResult{}, err
	}
	qualityProfileID := ""
	if value, ok := list.Settings["qualityProfileId"].(string); ok && value != "" {
		qualityProfileID = value
	} else if len(profiles) > 0 {
		qualityProfileID = profiles[0].ID
	}
	if rootFolderID == "" || qualityProfileID == "" {
		return SyncResult{}, apierr.BadRequest("Add a root folder and quality profile before syncing an import list", nil)
	}
	owned := map[int]bool{}
	ownedRows, err := s.db.Query(ctx, `SELECT tmdb_id FROM library_items WHERE kind = ? AND tmdb_id IS NOT NULL`, mediaKind)
	if err != nil {
		return SyncResult{}, err
	}
	for ownedRows.Next() {
		var tmdb int
		if err := ownedRows.Scan(&tmdb); err != nil {
			ownedRows.Close()
			return SyncResult{}, err
		}
		owned[tmdb] = true
	}
	if err := ownedRows.Err(); err != nil {
		ownedRows.Close()
		return SyncResult{}, err
	}
	ownedRows.Close()
	added := 0
	skipped := 0
	for _, result := range results {
		if result.IDs.Tmdb == 0 || owned[result.IDs.Tmdb] {
			skipped++
			continue
		}
		var meta *metadata.MetadataItem
		if mediaKind == "movie" {
			meta, err = s.metadata.GetMovie(ctx, result.IDs, metadata.PriorityNewItem)
		} else {
			meta, err = s.metadata.GetSeries(ctx, result.IDs, metadata.PriorityNewItem)
		}
		if err != nil || meta == nil {
			skipped++
			continue
		}
		monitored := list.AutoMonitor
		if _, err := s.catalog.AddItem(ctx, catalog.AddItemInput{
			Kind: mediaKind, Metadata: *meta, RootFolderID: rootFolderID,
			QualityProfileID: qualityProfileID, Monitored: &monitored,
		}); err != nil {
			return SyncResult{}, err
		}
		owned[result.IDs.Tmdb] = true
		added++
	}
	now := time.Now().UnixMilli()
	if _, err := s.db.Exec(ctx, `UPDATE import_lists SET last_sync_at = ? WHERE id = ?`, now, id); err != nil {
		return SyncResult{}, err
	}
	message := strings.Join([]string{
		itoa(len(results)) + " titles",
		itoa(added) + " added",
		itoa(skipped) + " already in library",
	}, " · ")
	if _, err := s.db.Exec(ctx,
		`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'library', ?, ?)`,
		ids.NewULID(), now, "Import list: "+list.Name, message); err != nil {
		return SyncResult{}, err
	}
	if s.logger != nil {
		s.logger.Info("import list synced", "list", list.ID, "found", len(results), "added", added, "skipped", skipped)
	}
	return SyncResult{Found: len(results), Added: added, Skipped: skipped}, nil
}

func itoa(value int) string {
	return strconv.Itoa(value)
}

// SyncDue syncs enabled lists whose interval elapsed.
func (s *Service) SyncDue(ctx context.Context) int {
	rows, err := s.db.Query(ctx, `SELECT id, kind, name, settings_enc, auto_monitor, sync_interval_min, enabled, last_sync_at FROM import_lists WHERE enabled = 1`)
	if err != nil {
		return 0
	}
	list := []listRow{}
	for rows.Next() {
		row, err := scanListRow(rows)
		if err == nil {
			list = append(list, row)
		}
	}
	rows.Close()
	synced := 0
	now := time.Now().UnixMilli()
	for _, row := range list {
		due := !row.lastSyncAt.Valid || row.lastSyncAt.Int64 == 0 || now-row.lastSyncAt.Int64 >= int64(row.syncInterval)*60_000
		if !due {
			continue
		}
		if _, err := s.Sync(ctx, row.id); err != nil && s.logger != nil {
			s.logger.Warn("import list sync failed", "err", err, "list", row.id)
		}
		synced++
	}
	return synced
}
