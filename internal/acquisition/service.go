// Package acquisition ports the download-refresh half of
// packages/core/src/orchestration/acquisition.ts. Grab routing/search is added
// alongside the search and announcement slices.
package acquisition

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/downloads"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/settings"
)

// TorrentFetcher fetches a torrent using an indexer session.
type TorrentFetcher interface {
	FetchTorrent(ctx context.Context, indexerID, rawURL string) ([]byte, error)
}

// SettingsLoader loads application settings.
type SettingsLoader interface {
	Load(ctx context.Context, force bool) (settings.Settings, error)
}

// Options configures the acquisition service.
type Options struct {
	DB              *db.Raw
	Logger          *slog.Logger
	Events          *events.Bus
	Clients         *downloads.Registry
	Indexers        TorrentFetcher
	Settings        SettingsLoader
	DefaultCategory func(ctx context.Context) string
}

// Service refreshes tracked downloads and adopts orphaned torrents.
type Service struct {
	db              *db.Raw
	logger          *slog.Logger
	events          *events.Bus
	clients         *downloads.Registry
	indexers        TorrentFetcher
	settings        SettingsLoader
	defaultCategory func(ctx context.Context) string
}

// NewService creates an acquisition service.
func NewService(opts Options) *Service {
	return &Service{
		db: opts.DB, logger: opts.Logger, events: opts.Events, clients: opts.Clients,
		indexers: opts.Indexers, settings: opts.Settings, defaultCategory: opts.DefaultCategory,
	}
}

// RefreshResult is returned by /downloads/refresh.
type RefreshResult struct {
	Updated   int      `json:"updated"`
	Completed []string `json:"completed"`
}

func (s *Service) activity(ctx context.Context, level, category, title, message string, itemID, grabID *string) error {
	var itemValue, grabValue any
	if itemID != nil {
		itemValue = *itemID
	}
	if grabID != nil {
		grabValue = *grabID
	}
	_, err := s.db.Exec(ctx,
		`INSERT INTO activity (id, at, level, category, title, message, item_id, grab_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ids.NewULID(), time.Now().UnixMilli(), level, category, title, message, itemValue, grabValue)
	return err
}

// Refresh syncs tracked downloads from their clients and marks completed ones.
func (s *Service) Refresh(ctx context.Context) (RefreshResult, error) {
	if err := s.adoptOrphanedTorrents(ctx); err != nil {
		return RefreshResult{}, err
	}
	result := RefreshResult{Completed: []string{}}
	rows, err := s.db.Query(ctx,
		`SELECT id, client_id, external_id, status, title, last_update_at FROM downloads
		 WHERE status IN ('downloading','queued','paused','stalled','seeding','moving')`)
	if err != nil {
		return result, err
	}
	type downloadRow struct {
		id, clientID, externalID, status, title string
		lastUpdateAt                            sql.NullInt64
	}
	list := []downloadRow{}
	for rows.Next() {
		var row downloadRow
		if err := rows.Scan(&row.id, &row.clientID, &row.externalID, &row.status, &row.title, &row.lastUpdateAt); err != nil {
			rows.Close()
			return result, err
		}
		list = append(list, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	rows.Close()
	order := []string{}
	byClient := map[string][]downloadRow{}
	for _, row := range list {
		if _, exists := byClient[row.clientID]; !exists {
			order = append(order, row.clientID)
		}
		byClient[row.clientID] = append(byClient[row.clientID], row)
	}
	for _, clientID := range order {
		items := byClient[clientID]
		adapter, ok := s.clients.TryGet(clientID)
		if !ok {
			continue
		}
		var remotePath, localPath sql.NullString
		err := s.db.QueryRow(ctx, `SELECT remote_path, local_path FROM download_clients WHERE id = ?`, clientID).Scan(&remotePath, &localPath)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return result, err
		}
		var remotePtr, localPtr *string
		if remotePath.Valid {
			value := remotePath.String
			remotePtr = &value
		}
		if localPath.Valid {
			value := localPath.String
			localPtr = &value
		}
		engineList, err := adapter.List(ctx)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("could not refresh downloads from client", "clientId", clientID, "err", err)
			}
			continue
		}
		byID := map[string]downloads.Download{}
		for _, d := range engineList {
			byID[d.ID] = d
		}
		for _, item := range items {
			d, ok := byID[item.externalID]
			if !ok {
				stale := time.Now().UnixMilli() - item.lastUpdateAt.Int64
				if stale < 10*60_000 {
					continue
				}
				now := time.Now().UnixMilli()
				if _, err := s.db.Exec(ctx,
					`UPDATE downloads SET status = 'missing', speed = 0, eta = NULL, last_update_at = ? WHERE id = ?`, now, item.id); err != nil {
					return result, err
				}
				if _, err := s.db.Exec(ctx,
					`UPDATE grabs SET status = 'failed', failure_reason = ? WHERE id = (SELECT grab_id FROM downloads WHERE id = ?)`,
					fmt.Sprintf("download is no longer present in %s", adapter.Label()), item.id); err != nil {
					return result, err
				}
				if err := s.activity(ctx, "warn", "download", fmt.Sprintf(`Download missing: "%s"`, item.title),
					fmt.Sprintf("No longer present in %s. It was removed outside Whydah or the client lost it; the library entry was not changed.", adapter.Label()), nil, nil); err != nil {
					return result, err
				}
				if s.events != nil {
					s.events.Emit(ctx, "download.failed", map[string]any{"downloadId": item.id, "reason": "missing from client"})
				}
				result.Updated++
				continue
			}
			finished := d.Progress >= 1 && d.State != downloads.StateFailed
			status := string(d.State)
			if finished {
				status = string(downloads.StateCompleted)
			}
			info := map[string]any{"progress": d.Progress}
			if d.ContentPath != nil && *d.ContentPath != "" {
				info["contentPath"] = downloads.TranslateDownloadPath(*d.ContentPath, remotePtr, localPtr)
			}
			if d.SavePath != nil && *d.SavePath != "" {
				info["savePath"] = downloads.TranslateDownloadPath(*d.SavePath, remotePtr, localPtr)
			}
			if d.IsPrivate != nil {
				info["isPrivate"] = *d.IsPrivate
			}
			if d.SeedingTimeSeconds != nil {
				info["seedingTimeSeconds"] = *d.SeedingTimeSeconds
			}
			var infoBuf bytes.Buffer
			encoder := json.NewEncoder(&infoBuf)
			encoder.SetEscapeHTML(false)
			if err := encoder.Encode(info); err != nil {
				return result, err
			}
			infoJSON := strings.TrimSuffix(infoBuf.String(), "\n")
			var uploaded int64
			if d.Uploaded != nil {
				uploaded = *d.Uploaded
			}
			ratio := 0.0
			if d.Ratio != nil {
				ratio = *d.Ratio
			}
			var eta any
			if d.ETA != nil {
				eta = *d.ETA
			}
			now := time.Now().UnixMilli()
			if _, err := s.db.Exec(ctx,
				`UPDATE downloads SET downloaded = ?, uploaded = ?, ratio = ?, speed = ?, eta = ?, status = ?, info = ?, last_update_at = ? WHERE id = ?`,
				d.Downloaded, uploaded, roundRatio(ratio), d.DownSpeed, eta, status, infoJSON, now, item.id); err != nil {
				return result, err
			}
			result.Updated++
			if finished && item.status != "completed" {
				result.Completed = append(result.Completed, item.id)
				if _, err := s.db.Exec(ctx,
					`UPDATE grabs SET status = 'completed' WHERE id = (SELECT grab_id FROM downloads WHERE id = ?)`, item.id); err != nil {
					return result, err
				}
				if s.events != nil {
					s.events.Emit(ctx, "download.completed", map[string]any{"downloadId": item.id, "title": d.Title})
				}
			}
			if d.State == downloads.StateFailed {
				reason := d.Error
				if reason == "" {
					reason = "download failed"
				}
				if _, err := s.db.Exec(ctx,
					`UPDATE grabs SET status = 'failed', failure_reason = ? WHERE id = (SELECT grab_id FROM downloads WHERE id = ?)`, reason, item.id); err != nil {
					return result, err
				}
				if s.events != nil {
					s.events.Emit(ctx, "download.failed", map[string]any{"downloadId": item.id, "reason": reason})
				}
			}
		}
	}
	return result, nil
}

func roundRatio(ratio float64) int64 {
	return int64(ratio*100 + 0.5)
}

type failedGrab struct {
	id      string
	addedAt int64
	itemID  *string
	release *string
}

func hasWhydahTag(tags []string) bool {
	hasWhydah := false
	hasItem := false
	for _, tag := range tags {
		lower := strings.ToLower(tag)
		if lower == "whydah" {
			hasWhydah = true
		} else if lower != "announcement" {
			hasItem = true
		}
	}
	return hasWhydah && hasItem
}

func (s *Service) adoptOrphanedTorrents(ctx context.Context) error {
	if s.clients == nil {
		return nil
	}
	for _, adapter := range s.clients.List() {
		if adapter.Kind() != "torrent" {
			continue
		}
		engineList, err := adapter.List(ctx)
		if err != nil || len(engineList) == 0 {
			continue
		}
		rows, err := s.db.Query(ctx, `SELECT external_id FROM downloads WHERE client_id = ?`, adapter.ID())
		if err != nil {
			return err
		}
		tracked := map[string]bool{}
		for rows.Next() {
			var externalID string
			if err := rows.Scan(&externalID); err != nil {
				rows.Close()
				return err
			}
			tracked[strings.ToLower(externalID)] = true
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		rows.Close()
		orphans := []downloads.Download{}
		for _, d := range engineList {
			if tracked[strings.ToLower(d.ID)] || d.Tags == nil || !hasWhydahTag(*d.Tags) {
				continue
			}
			orphans = append(orphans, d)
		}
		if len(orphans) == 0 {
			continue
		}
		grabRows, err := s.db.Query(ctx,
			`SELECT g.id, g.added_at, d.item_id, d.release
			 FROM grabs g JOIN release_decisions d ON d.id = g.decision_id
			 WHERE g.status = 'failed' AND g.download_id IS NULL
			   AND g.failure_reason LIKE 'Torrent was added but could not be located%'
			   AND d.item_id IS NOT NULL
			 ORDER BY g.added_at DESC LIMIT 500`)
		if err != nil {
			return err
		}
		failedGrabs := []failedGrab{}
		for grabRows.Next() {
			var grab failedGrab
			var addedAt any
			var itemID, release sql.NullString
			if err := grabRows.Scan(&grab.id, &addedAt, &itemID, &release); err != nil {
				grabRows.Close()
				return err
			}
			grab.addedAt = numberToInt64(addedAt)
			if itemID.Valid {
				value := itemID.String
				grab.itemID = &value
			}
			if release.Valid {
				value := release.String
				grab.release = &value
			}
			failedGrabs = append(failedGrabs, grab)
		}
		if err := grabRows.Err(); err != nil {
			grabRows.Close()
			return err
		}
		grabRows.Close()
		if len(failedGrabs) == 0 {
			continue
		}
		var clientCategory sql.NullString
		err = s.db.QueryRow(ctx, `SELECT category FROM download_clients WHERE id = ?`, adapter.ID()).Scan(&clientCategory)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		for _, orphan := range orphans {
			itemTags := map[string]bool{}
			if orphan.Tags != nil {
				for _, tag := range *orphan.Tags {
					lower := strings.ToLower(tag)
					if lower != "whydah" && lower != "announcement" {
						itemTags[lower] = true
					}
				}
			}
			if len(itemTags) == 0 {
				continue
			}
			addedAt := time.Now().UnixMilli()
			if orphan.AddedAt != nil {
				addedAt = *orphan.AddedAt
			}
			matchIndex := -1
			bestDelta := int64(30 * 60_000)
			for i, grab := range failedGrabs {
				if grab.itemID == nil || !itemTags[strings.ToLower(*grab.itemID)] {
					continue
				}
				delta := grab.addedAt - addedAt
				if delta < 0 {
					delta = -delta
				}
				if delta <= bestDelta {
					matchIndex = i
					bestDelta = delta
				}
			}
			if matchIndex < 0 {
				continue
			}
			match := failedGrabs[matchIndex]
			failedGrabs = append(failedGrabs[:matchIndex], failedGrabs[matchIndex+1:]...)
			title := orphan.Title
			if match.release != nil && *match.release != "" {
				var parsed struct {
					Title string `json:"title"`
				}
				if json.Unmarshal([]byte(*match.release), &parsed) == nil && parsed.Title != "" {
					title = parsed.Title
				}
			}
			uploaded := int64(0)
			if orphan.Uploaded != nil {
				uploaded = *orphan.Uploaded
			}
			ratio := 0.0
			if orphan.Ratio != nil {
				ratio = *orphan.Ratio
			}
			categoryValue := any(nil)
			if clientCategory.Valid && clientCategory.String != "" {
				categoryValue = clientCategory.String
			} else if orphan.Category != nil {
				categoryValue = *orphan.Category
			}
			now := time.Now().UnixMilli()
			err := s.db.Tx(ctx, func(tx *db.Raw) error {
				if _, err := tx.Exec(ctx,
					`UPDATE grabs SET download_id = ?, status = 'queued', failure_reason = NULL WHERE id = ?`, orphan.ID, match.id); err != nil {
					return err
				}
				_, err := tx.Exec(ctx,
					`INSERT INTO downloads (id, grab_id, client_id, external_id, title, kind, size, downloaded, uploaded, ratio, speed, eta, status, category, last_update_at)
					 VALUES (?, ?, ?, ?, ?, 'torrent', ?, ?, ?, ?, 0, NULL, 'queued', ?, ?)`,
					ids.NewULID(), match.id, adapter.ID(), orphan.ID, title, orphan.Size, orphan.Downloaded, uploaded,
					roundRatio(ratio), categoryValue, now)
				return err
			})
			if err != nil {
				return err
			}
			if err := s.activity(ctx, "info", "download", fmt.Sprintf(`Recovered untracked torrent "%s"`, title),
				fmt.Sprintf("Adopted from %s after an interrupted grab; import and seeding rules now apply.", adapter.Label()), match.itemID, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func numberToInt64(value any) int64 {
	switch v := value.(type) {
	case int64:
		return v
	case float64:
		return int64(v)
	case int:
		return int64(v)
	case string:
		var parsed int64
		_, _ = fmt.Sscanf(v, "%d", &parsed)
		return parsed
	default:
		return 0
	}
}
