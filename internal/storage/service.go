package storage

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/ids"
)

// Root is a configured root folder view consumed by the storage service.
type Root struct {
	ID             string
	Path           string
	Category       string
	FreeSpaceMinGb *float64
	QuotaGb        *float64
	Capabilities   json.RawMessage
}

// ServiceOptions configures the StorageService.
type ServiceOptions struct {
	DB               *db.Raw
	Events           *events.Bus
	Roots            func(ctx context.Context) ([]Root, error)
	SaveCapabilities func(ctx context.Context, id string, capabilities any) error
}

// Service probes roots and reports storage usage.
type Service struct {
	db               *db.Raw
	events           *events.Bus
	roots            func(ctx context.Context) ([]Root, error)
	saveCapabilities func(ctx context.Context, id string, capabilities any) error
	mu               sync.Mutex
	lastAvailability map[string]bool
}

// NewService creates a StorageService.
func NewService(opts ServiceOptions) *Service {
	return &Service{
		db: opts.DB, events: opts.Events, roots: opts.Roots, saveCapabilities: opts.SaveCapabilities,
		lastAvailability: map[string]bool{},
	}
}

// RootCapabilities mirrors the Node RootCapabilities probe result.
type RootCapabilities struct {
	CheckedAt  int64   `json:"checkedAt"`
	Exists     bool    `json:"exists"`
	Readable   bool    `json:"readable"`
	Writable   bool    `json:"writable"`
	Executable bool    `json:"executable"`
	Hardlink   bool    `json:"hardlink"`
	Rename     bool    `json:"rename"`
	Symlink    bool    `json:"symlink"`
	Error      *string `json:"error,omitempty"`
}

func fileModeOctal(info os.FileInfo) string {
	return fmt.Sprintf("%03o", uint32(info.Mode().Perm()))
}

// ProbeRootCapabilities mirrors probeRootCapabilities.
func (s *Service) ProbeRootCapabilities(path string) RootCapabilities {
	result := RootCapabilities{CheckedAt: time.Now().UnixMilli()}
	info, err := os.Stat(path)
	if err != nil {
		message := err.Error()
		result.Error = &message
		return result
	}
	result.Exists = true
	if !info.IsDir() {
		message := "Path is not a directory"
		result.Error = &message
		return result
	}
	result.Readable, result.Writable, result.Executable = accessChecks(path)
	if !result.Writable || !result.Executable {
		message := "Folder is not writable and traversable by the Whydah user"
		result.Error = &message
		return result
	}
	dir, err := os.MkdirTemp(path, ".whydah-probe-")
	if err != nil {
		message := err.Error()
		result.Error = &message
		return result
	}
	defer func() { _ = os.RemoveAll(dir) }()
	first := filepath.Join(dir, "a")
	second := filepath.Join(dir, "b")
	third := filepath.Join(dir, "c")
	linkPath := filepath.Join(dir, "d")
	if err := os.WriteFile(first, []byte("whydah"), 0o644); err != nil {
		message := err.Error()
		result.Error = &message
		return result
	}
	if err := os.Link(first, second); err == nil {
		result.Hardlink = true
	}
	if err := os.Rename(first, third); err == nil {
		result.Rename = true
	}
	if err := os.Symlink(third, linkPath); err == nil {
		result.Symlink = true
	}
	return result
}

// Availability is one checkAvailability result.
type Availability struct {
	Path  string `json:"path"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// CheckAvailability probes configured roots and records transitions.
func (s *Service) CheckAvailability(ctx context.Context) ([]Availability, error) {
	if s.roots == nil {
		return []Availability{}, nil
	}
	roots, err := s.roots(ctx)
	if err != nil {
		return nil, err
	}
	results := make([]Availability, 0, len(roots))
	for _, root := range roots {
		ok := false
		errorMessage := ""
		info, statErr := os.Stat(root.Path)
		if statErr != nil {
			errorMessage = statErr.Error()
		} else if info.IsDir() {
			ok = true
		} else {
			errorMessage = "Path is not a directory"
		}
		s.mu.Lock()
		previous, hadPrevious := s.lastAvailability[root.Path]
		previousFalse := hadPrevious && !previous
		s.mu.Unlock()
		if ok && (len(root.Capabilities) == 0 || previousFalse) {
			capabilities := s.ProbeRootCapabilities(root.Path)
			if s.saveCapabilities != nil {
				if err := s.saveCapabilities(ctx, root.ID, capabilities); err != nil {
					return nil, err
				}
			}
		}
		now := time.Now().UnixMilli()
		if !ok && !previousFalse {
			message := errorMessage
			if message == "" {
				message = "The root folder cannot be reached"
			}
			if _, err := s.db.Exec(ctx,
				`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'error', 'storage', ?, ?)`,
				ids.NewULID(), now, "Storage unavailable: "+root.Path, message); err != nil {
				return nil, err
			}
			if s.events != nil {
				eventError := errorMessage
				if eventError == "" {
					eventError = "unreachable"
				}
				s.events.Emit(ctx, "storage.unavailable", map[string]any{"path": root.Path, "error": eventError})
			}
		} else if ok && previousFalse {
			if _, err := s.db.Exec(ctx,
				`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'storage', ?, ?)`,
				ids.NewULID(), now, "Storage available again: "+root.Path, "The root folder is reachable."); err != nil {
				return nil, err
			}
			if s.events != nil {
				s.events.Emit(ctx, "storage.available", map[string]any{"path": root.Path})
			}
		}
		s.mu.Lock()
		s.lastAvailability[root.Path] = ok
		s.mu.Unlock()
		results = append(results, Availability{Path: root.Path, OK: ok, Error: errorMessage})
	}
	return results, nil
}

// OverviewRoot is one root entry in the storage overview.
type OverviewRoot struct {
	ID           string   `json:"id"`
	Path         string   `json:"path"`
	Category     string   `json:"category"`
	TotalBytes   *int64   `json:"totalBytes"`
	FreeBytes    *int64   `json:"freeBytes"`
	UsedBytes    *int64   `json:"usedBytes"`
	LibraryBytes int64    `json:"libraryBytes"`
	QuotaBytes   *float64 `json:"quotaBytes"`
	BelowMinimum bool     `json:"belowMinimum"`
	Error        string   `json:"error,omitempty"`
}

// KindUsage is one byKind entry.
type KindUsage struct {
	Kind  string `json:"kind"`
	Bytes int64  `json:"bytes"`
	Files int64  `json:"files"`
}

// QualityUsage is one byQuality entry.
type QualityUsage struct {
	Quality string `json:"quality"`
	Bytes   int64  `json:"bytes"`
	Files   int64  `json:"files"`
}

// Overview is the storage overview response.
type Overview struct {
	Roots             []OverviewRoot `json:"roots"`
	ByKind            []KindUsage    `json:"byKind"`
	ByQuality         []QualityUsage `json:"byQuality"`
	TotalLibraryBytes int64          `json:"totalLibraryBytes"`
}

// Overview mirrors StorageService.overview.
func (s *Service) Overview(ctx context.Context) (Overview, error) {
	if s.roots == nil {
		return Overview{Roots: []OverviewRoot{}, ByKind: []KindUsage{}, ByQuality: []QualityUsage{}}, nil
	}
	roots, err := s.roots(ctx)
	if err != nil {
		return Overview{}, err
	}
	type itemRow struct {
		id, kind string
		root     *string
	}
	items := map[string]itemRow{}
	itemRows, err := s.db.Query(ctx, `SELECT id, root_folder_id, kind FROM library_items`)
	if err != nil {
		return Overview{}, err
	}
	for itemRows.Next() {
		var row itemRow
		var root sql.NullString
		if err := itemRows.Scan(&row.id, &root, &row.kind); err != nil {
			itemRows.Close()
			return Overview{}, err
		}
		if root.Valid {
			value := root.String
			row.root = &value
		}
		items[row.id] = row
	}
	if err := itemRows.Err(); err != nil {
		itemRows.Close()
		return Overview{}, err
	}
	itemRows.Close()

	libraryByRoot := map[string]int64{}
	kindOrder := []string{}
	kindTotals := map[string]*KindUsage{}
	usageRows, err := s.db.Query(ctx, `SELECT item_id, SUM(size) AS bytes, COUNT(*) AS files FROM media_files
		WHERE item_id IS NOT NULL AND status != 'missing' GROUP BY item_id`)
	if err != nil {
		return Overview{}, err
	}
	for usageRows.Next() {
		var itemID string
		var bytes, files sql.NullInt64
		if err := usageRows.Scan(&itemID, &bytes, &files); err != nil {
			usageRows.Close()
			return Overview{}, err
		}
		item, ok := items[itemID]
		if !ok {
			continue
		}
		byteValue, fileValue := bytes.Int64, files.Int64
		if item.root != nil {
			libraryByRoot[*item.root] += byteValue
		}
		entry, exists := kindTotals[item.kind]
		if !exists {
			entry = &KindUsage{Kind: item.kind}
			kindTotals[item.kind] = entry
			kindOrder = append(kindOrder, item.kind)
		}
		entry.Bytes += byteValue
		entry.Files += fileValue
	}
	if err := usageRows.Err(); err != nil {
		usageRows.Close()
		return Overview{}, err
	}
	usageRows.Close()

	qualityTotals := map[string]*QualityUsage{}
	qualityRows, err := s.db.Query(ctx, `SELECT quality_json AS quality, SUM(size) AS bytes, COUNT(*) AS files FROM media_files
		WHERE status != 'missing' GROUP BY quality_json`)
	if err != nil {
		return Overview{}, err
	}
	for qualityRows.Next() {
		var quality sql.NullString
		var bytes, files sql.NullInt64
		if err := qualityRows.Scan(&quality, &bytes, &files); err != nil {
			qualityRows.Close()
			return Overview{}, err
		}
		key := "unknown"
		if quality.Valid && quality.String != "" {
			key = quality.String
		}
		entry := qualityTotals[key]
		if entry == nil {
			entry = &QualityUsage{Quality: key}
			qualityTotals[key] = entry
		}
		entry.Bytes += bytes.Int64
		entry.Files += files.Int64
	}
	if err := qualityRows.Err(); err != nil {
		qualityRows.Close()
		return Overview{}, err
	}
	qualityRows.Close()

	byKind := make([]KindUsage, 0, len(kindOrder))
	var totalLibraryBytes int64
	for _, kind := range kindOrder {
		entry := kindTotals[kind]
		byKind = append(byKind, *entry)
		totalLibraryBytes += entry.Bytes
	}
	byQuality := make([]QualityUsage, 0, len(qualityTotals))
	for _, entry := range qualityTotals {
		byQuality = append(byQuality, *entry)
	}
	sort.SliceStable(byQuality, func(i, j int) bool { return byQuality[i].Bytes > byQuality[j].Bytes })

	rootStats := make([]OverviewRoot, 0, len(roots))
	for _, root := range roots {
		rootStats = append(rootStats, s.overviewForRoot(ctx, root, libraryByRoot[root.ID]))
	}
	return Overview{Roots: rootStats, ByKind: byKind, ByQuality: byQuality, TotalLibraryBytes: totalLibraryBytes}, nil
}

func (s *Service) overviewForRoot(ctx context.Context, root Root, libraryBytes int64) OverviewRoot {
	entry := OverviewRoot{ID: root.ID, Path: root.Path, Category: root.Category, LibraryBytes: libraryBytes}
	total, free, err := statfs(root.Path)
	if err != nil {
		entry.Error = err.Error()
		return entry
	}
	totalValue := int64(total)
	freeValue := int64(free)
	usedValue := totalValue - freeValue
	entry.TotalBytes = &totalValue
	entry.FreeBytes = &freeValue
	entry.UsedBytes = &usedValue
	if root.FreeSpaceMinGb != nil {
		minimum := *root.FreeSpaceMinGb
		if float64(freeValue) < minimum*1024*1024*1024 {
			entry.BelowMinimum = true
			if s.events != nil {
				s.events.Emit(ctx, "disk.low", map[string]any{
					"path": root.Path, "freeBytes": freeValue, "thresholdBytes": minimum * 1024 * 1024 * 1024,
				})
			}
		}
	}
	if root.QuotaGb != nil && *root.QuotaGb != 0 {
		quota := *root.QuotaGb * 1024 * 1024 * 1024
		entry.QuotaBytes = &quota
	}
	return entry
}

// ProcessIdentity describes the running user.
type ProcessIdentity struct {
	UID      *int   `json:"uid"`
	GID      *int   `json:"gid"`
	Platform string `json:"platform"`
}

// PermissionRoot is one root entry in permissions output.
type PermissionRoot struct {
	ID         string  `json:"id"`
	Path       string  `json:"path"`
	Category   string  `json:"category"`
	Exists     bool    `json:"exists"`
	Readable   bool    `json:"readable"`
	Writable   bool    `json:"writable"`
	Executable bool    `json:"executable"`
	OwnerUID   *int    `json:"ownerUid"`
	OwnerGID   *int    `json:"ownerGid"`
	Mode       *string `json:"mode"`
	Error      string  `json:"error,omitempty"`
}

// Permissions is the permissions response.
type Permissions struct {
	Process ProcessIdentity  `json:"process"`
	Roots   []PermissionRoot `json:"roots"`
}

// Permissions mirrors StorageService.permissions.
func (s *Service) Permissions(ctx context.Context) (Permissions, error) {
	if s.roots == nil {
		return Permissions{Process: processIdentity(), Roots: []PermissionRoot{}}, nil
	}
	roots, err := s.roots(ctx)
	if err != nil {
		return Permissions{}, err
	}
	uid, gid := processIDs()
	infoList := make([]PermissionRoot, 0, len(roots))
	for _, root := range roots {
		info := PermissionRoot{ID: root.ID, Path: root.Path, Category: root.Category}
		stat, err := os.Stat(root.Path)
		if err != nil {
			info.Error = err.Error()
			infoList = append(infoList, info)
			continue
		}
		info.Exists = true
		ownerUID, ownerGID := ownerIDs(stat)
		info.OwnerUID, info.OwnerGID = ownerUID, ownerGID
		mode := fileModeOctal(stat)
		info.Mode = &mode
		info.Readable, info.Writable, info.Executable = accessChecks(root.Path)
		infoList = append(infoList, info)
	}
	identification := processIdentity()
	identification.UID = uid
	identification.GID = gid
	return Permissions{Process: identification, Roots: infoList}, nil
}

// DuplicateFile is one file in a duplicate group.
type DuplicateFile struct {
	ID   string `json:"id"`
	Path string `json:"path"`
	Size int64  `json:"size"`
}

// DuplicateGroup groups files sharing an episode or movie identity.
type DuplicateGroup struct {
	Key   string          `json:"key"`
	Files []DuplicateFile `json:"files"`
}

// Duplicates lists files grouped by episode or movie identity with >1 files.
func (s *Service) Duplicates(ctx context.Context) ([]DuplicateGroup, error) {
	rows, err := s.db.Query(ctx, `SELECT id, path, size, episode_id, item_id FROM media_files WHERE status != 'missing' AND item_id IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	order := []string{}
	groups := map[string][]DuplicateFile{}
	for rows.Next() {
		var id, path string
		var size int64
		var episodeID, itemID sql.NullString
		if err := rows.Scan(&id, &path, &size, &episodeID, &itemID); err != nil {
			return nil, err
		}
		key := ""
		if episodeID.Valid && episodeID.String != "" {
			key = episodeID.String
		} else {
			key = fmt.Sprintf("movie:%s:%d", itemID.String, size)
		}
		if _, exists := groups[key]; !exists {
			order = append(order, key)
		}
		groups[key] = append(groups[key], DuplicateFile{ID: id, Path: path, Size: size})
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := []DuplicateGroup{}
	for _, key := range order {
		if len(groups[key]) > 1 {
			out = append(out, DuplicateGroup{Key: key, Files: groups[key]})
		}
	}
	return out, nil
}

// CleanupDuplicate is one duplicate cleanup suggestion.
type CleanupDuplicate struct {
	Keep   string `json:"keep"`
	Remove string `json:"remove"`
	Size   int64  `json:"size"`
}

// CleanupPreview is the cleanup preview response.
type CleanupPreview struct {
	Unmapped   []map[string]any   `json:"unmapped"`
	Missing    []map[string]any   `json:"missing"`
	Duplicates []CleanupDuplicate `json:"duplicates"`
}

func queryMapRows(ctx context.Context, raw *db.Raw, query string) ([]map[string]any, error) {
	rows, err := raw.Query(ctx, query)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for i, column := range columns {
			if bytes, ok := values[i].([]byte); ok {
				row[column] = string(bytes)
			} else {
				row[column] = values[i]
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// CleanupPreview mirrors StorageService.cleanupPreview.
func (s *Service) CleanupPreview(ctx context.Context) (CleanupPreview, error) {
	unmapped, err := queryMapRows(ctx, s.db, `SELECT id, path, size FROM media_files WHERE status = 'unmapped'`)
	if err != nil {
		return CleanupPreview{}, err
	}
	missing, err := queryMapRows(ctx, s.db, `SELECT id, path FROM media_files WHERE status = 'missing'`)
	if err != nil {
		return CleanupPreview{}, err
	}
	groups, err := s.Duplicates(ctx)
	if err != nil {
		return CleanupPreview{}, err
	}
	duplicates := make([]CleanupDuplicate, 0, len(groups))
	for _, group := range groups {
		sorted := append([]DuplicateFile{}, group.Files...)
		sort.SliceStable(sorted, func(i, j int) bool { return sorted[i].Size > sorted[j].Size })
		removePaths := make([]string, 0, len(sorted)-1)
		var totalSize int64
		for _, file := range sorted[1:] {
			removePaths = append(removePaths, file.Path)
			totalSize += file.Size
		}
		duplicates = append(duplicates, CleanupDuplicate{Keep: sorted[0].Path, Remove: strings.Join(removePaths, ", "), Size: totalSize})
	}
	return CleanupPreview{Unmapped: unmapped, Missing: missing, Duplicates: duplicates}, nil
}

// ForecastEntry is one root forecast.
type ForecastEntry struct {
	Root                string   `json:"root"`
	GrowthBytesPerDay   float64  `json:"growthBytesPerDay"`
	DaysUntilFull       *float64 `json:"daysUntilFull"`
	InsufficientHistory bool     `json:"insufficientHistory"`
}

// Forecast estimates growth per root from recent added files.
func (s *Service) Forecast(ctx context.Context, days int) ([]ForecastEntry, error) {
	if days <= 0 {
		days = 30
	}
	overview, err := s.Overview(ctx)
	if err != nil {
		return nil, err
	}
	var oldest sql.NullInt64
	if err := s.db.QueryRow(ctx, `SELECT MIN(added_at) AS oldest FROM media_files`).Scan(&oldest); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	now := time.Now().UnixMilli()
	historyDays := 0.0
	if oldest.Valid && oldest.Int64 != 0 {
		historyDays = float64(now-oldest.Int64) / 86_400_000
	}
	out := make([]ForecastEntry, 0, len(overview.Roots))
	if historyDays < float64(days) {
		for _, root := range overview.Roots {
			out = append(out, ForecastEntry{Root: root.Path, GrowthBytesPerDay: 0, DaysUntilFull: nil, InsufficientHistory: true})
		}
		return out, nil
	}
	since := now - int64(days)*86_400_000
	rows, err := s.db.Query(ctx, `SELECT i.root_folder_id, SUM(f.size) AS bytes
		FROM media_files f JOIN library_items i ON i.id = f.item_id
		WHERE f.added_at >= ? AND f.status != 'missing'
		GROUP BY i.root_folder_id`, since)
	if err != nil {
		return nil, err
	}
	byRoot := map[string]int64{}
	for rows.Next() {
		var rootID sql.NullString
		var bytes sql.NullInt64
		if err := rows.Scan(&rootID, &bytes); err != nil {
			rows.Close()
			return nil, err
		}
		if rootID.Valid {
			byRoot[rootID.String] = bytes.Int64
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	for _, root := range overview.Roots {
		perDay := float64(byRoot[root.ID]) / float64(days)
		var daysUntil *float64
		if perDay > 0 && root.FreeBytes != nil {
			value := float64(0)
			raw := float64(*root.FreeBytes) / perDay
			// JS Math.round
			value = float64(int64(raw + 0.5))
			daysUntil = &value
		}
		out = append(out, ForecastEntry{Root: root.Path, GrowthBytesPerDay: perDay, DaysUntilFull: daysUntil, InsufficientHistory: false})
	}
	return out, nil
}
