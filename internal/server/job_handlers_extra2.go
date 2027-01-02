package server

import (
	"compress/gzip"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/artwork"
	"github.com/faaaaq/whydah/internal/downloads"
	"github.com/faaaaq/whydah/internal/httpclient"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/importer"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/seeding"
	"github.com/faaaaq/whydah/internal/settings"
	"github.com/faaaaq/whydah/internal/storage"
	"github.com/faaaaq/whydah/internal/transcode"
)

func WatchSyncResultZero() map[string]any {
	return map[string]any{"synced": 0, "failed": 0, "skipped": 0}
}

func (s *Server) loadSettings(ctx context.Context) (settings.Settings, error) {
	if s.settings == nil {
		return settings.Settings{
			Scanning: settings.Scanning{
				VideoExtensions:    []string{".mkv", ".mp4", ".avi", ".m4v", ".mov", ".ts", ".m2ts", ".webm", ".wmv"},
				DiscoveryBatchSize: 500,
			},
			MkvCleaner: settings.MkvCleaner{PurgeTitlesOnImport: true},
			Retention:  settings.Retention{ActivityDays: 90, ReleaseDecisionsDays: 180, AnnouncementsDays: 30, FileHistoryDays: 180},
			Jobs:       settings.Jobs{WorkerCount: 4, HistoryRetentionDays: 30},
		}, nil
	}
	return s.settings.Load(ctx, false)
}

func (s *Server) runDownloadImport(ctx *jobs.JobContext) (any, error) {
	payload := payloadMap(ctx)
	downloadID := payloadString(payload, "downloadId")
	var clientID, externalID, title, grabID sql.NullString
	var infoRaw sql.NullString
	err := s.db.QueryRow(ctx.Ctx, `SELECT client_id, external_id, title, info, grab_id FROM downloads WHERE id = ?`, downloadID).
		Scan(&clientID, &externalID, &title, &infoRaw, &grabID)
	if errors.Is(err, sql.ErrNoRows) {
		return map[string]any{"skipped": "download row not found"}, nil
	}
	if err != nil {
		return nil, err
	}
	if s.downloadSvc == nil {
		return map[string]any{"skipped": "download client not configured"}, nil
	}
	adapter, ok := s.downloadSvc.TryGet(clientID.String)
	if !ok || adapter == nil {
		return map[string]any{"skipped": "download client not configured"}, nil
	}
	engineDownload, err := adapter.Get(ctx.Ctx, externalID.String)
	if err != nil {
		return nil, err
	}
	if engineDownload == nil {
		return map[string]any{"skipped": "download no longer exists in client"}, nil
	}
	var info struct {
		ContentPath string `json:"contentPath"`
	}
	if infoRaw.Valid && infoRaw.String != "" {
		_ = json.Unmarshal([]byte(infoRaw.String), &info)
	}
	var remotePath, localPath sql.NullString
	err = s.db.QueryRow(ctx.Ctx, `SELECT remote_path, local_path FROM download_clients WHERE id = ?`, clientID.String).Scan(&remotePath, &localPath)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	var reportedPath *string
	if engineDownload.ContentPath != nil && *engineDownload.ContentPath != "" {
		value := *engineDownload.ContentPath
		reportedPath = &value
	} else if info.ContentPath != "" {
		value := info.ContentPath
		reportedPath = &value
	} else if engineDownload.SavePath != nil && *engineDownload.SavePath != "" {
		value := *engineDownload.SavePath
		reportedPath = &value
	}
	if reportedPath == nil {
		return map[string]any{"skipped": "client did not report a content path"}, nil
	}
	var remotePtr, localPtr *string
	if remotePath.Valid {
		remotePtr = &remotePath.String
	}
	if localPath.Valid {
		localPtr = &localPath.String
	}
	contentPath := downloads.TranslateDownloadPath(*reportedPath, remotePtr, localPtr)
	var itemID, releaseRaw, sourceRaw sql.NullString
	if grabID.Valid && grabID.String != "" {
		err := s.db.QueryRow(ctx.Ctx,
			`SELECT item_id, release, source FROM release_decisions WHERE id = (SELECT decision_id FROM grabs WHERE id = ?)`, grabID.String).
			Scan(&itemID, &releaseRaw, &sourceRaw)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
	}
	if !itemID.Valid || itemID.String == "" {
		return map[string]any{"skipped": "download is not linked to a library item"}, nil
	}
	loaded, err := s.loadSettings(ctx.Ctx)
	if err != nil {
		return nil, err
	}
	var parsed struct {
		Season   *int  `json:"season"`
		Episodes []int `json:"episodes"`
	}
	if releaseRaw.Valid && releaseRaw.String != "" {
		_ = json.Unmarshal([]byte(releaseRaw.String), &parsed)
	}
	episodeIDs := []string{}
	if len(parsed.Episodes) > 0 {
		season := 0
		if parsed.Season != nil {
			season = *parsed.Season
		}
		placeholders := strings.TrimRight(strings.Repeat("?,", len(parsed.Episodes)), ",")
		args := []any{itemID.String, season}
		for _, episode := range parsed.Episodes {
			args = append(args, episode)
		}
		rows, err := s.db.Query(ctx.Ctx, `SELECT e.id FROM episodes e WHERE e.item_id = ? AND e.season_number = ? AND e.episode_number IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err == nil {
				episodeIDs = append(episodeIDs, id)
			}
		}
		rows.Close()
	}
	unpacked := storage.UnpackArchives(contentPath, s.logger, storage.UnpackOptions{})
	if len(unpacked.Extracted) > 0 || len(unpacked.Failed) > 0 || len(unpacked.Skipped) > 0 {
		details := []string{}
		if len(unpacked.Extracted) > 0 {
			details = append(details, fmt.Sprintf("%d archive(s) extracted", len(unpacked.Extracted)))
		}
		if len(unpacked.Failed) > 0 {
			parts := []string{}
			for _, failure := range unpacked.Failed {
				parts = append(parts, failure.Archive+": "+failure.Error)
			}
			details = append(details, "failed: "+strings.Join(parts, "; "))
		}
		if len(unpacked.Skipped) > 0 {
			parts := []string{}
			for _, skip := range unpacked.Skipped {
				parts = append(parts, skip.Archive+": "+skip.Reason)
			}
			details = append(details, "skipped: "+strings.Join(parts, "; "))
		}
		level := "info"
		if len(unpacked.Failed) > 0 || len(unpacked.Skipped) > 0 {
			level = "warn"
		}
		s.insertActivityJob(ctx.Ctx, level, "import", fmt.Sprintf(`Archive unpack for "%s"`, title.String), strings.Join(details, " · "), nil, nil)
	}
	importPath := contentPath
	for _, extracted := range unpacked.Extracted {
		if extracted == contentPath {
			importPath = filepath.Dir(contentPath)
			break
		}
	}
	if s.importerSvc == nil {
		return nil, apierr.New("internal_error", "Import service is not available", 500, nil)
	}
	var transcodeSummary *transcode.TranscodeSummary
	var transcodeProfileName string
	var transcodeCleanup func() error
	if s.transcodeSvc != nil {
		if profile, profileErr := s.transcodeSvc.ProfileForItem(ctx.Ctx, itemID.String); profileErr == nil && profile != nil {
			transcodeProfileName = profile.Name
			prepared, prepareErr := s.transcodeSvc.PrepareForImport(transcode.PrepareOptions{
				RootPath: importPath, Profile: *profile, VideoExtensions: loaded.Scanning.VideoExtensions,
				Signal: ctx.Ctx, JobID: ctx.JobID, Logger: ctx.Logger,
				OnProgress: func(percent float64) { _ = ctx.SetProgress(math.Min(89, percent*0.9)) },
			})
			if prepareErr != nil {
				if ctx.Ctx.Err() != nil {
					return nil, prepareErr
				}
				transcodeSummary = &transcode.TranscodeSummary{
					Failed: 1, Warnings: []string{"Transcode failed: " + prepareErr.Error()},
				}
				if s.logger != nil {
					s.logger.Warn("transcode failed; importing originals", "err", prepareErr, "profile", profile.Name)
				}
			} else {
				summary := prepared.Summary
				transcodeSummary = &summary
				transcodeCleanup = prepared.Cleanup
				if prepared.OutputPath != nil {
					importPath = *prepared.OutputPath
				}
				if summary.Transcoded > 0 {
					_ = ctx.SetProgress(90)
				}
			}
		}
	}
	enforceAnime := !sourceRaw.Valid || sourceRaw.String != "manual"
	result, importErr := s.importerSvc.ImportDirectory(ctx.Ctx, importer.ImportDirectoryInput{
		ContentPath: importPath, ItemID: itemID.String, EpisodeIDs: episodeIDs, Mode: "hardlink",
		VideoExtensions: loaded.Scanning.VideoExtensions, EnforceAnimeAudio: enforceAnime,
	})
	if transcodeCleanup != nil {
		cleanupErr := transcodeCleanup()
		if importErr == nil && cleanupErr != nil {
			return nil, cleanupErr
		}
	}
	if importErr != nil {
		return nil, importErr
	}
	_ = ctx.SetProgress(100)
	status := "failed"
	if len(result.Imported) > 0 {
		status = "imported"
	}
	if _, err := s.db.Exec(ctx.Ctx, `UPDATE downloads SET status = ? WHERE id = ?`, status, downloadID); err != nil {
		return nil, err
	}
	if transcodeSummary != nil && (transcodeSummary.Transcoded > 0 || transcodeSummary.Failed > 0 || transcodeSummary.Skipped > 0) {
		level := "info"
		if transcodeSummary.Failed > 0 {
			level = "warn"
		}
		parts := []string{}
		if transcodeSummary.Transcoded > 0 {
			parts = append(parts, fmt.Sprintf("%d transcoded", transcodeSummary.Transcoded))
		}
		if transcodeSummary.Skipped > 0 {
			parts = append(parts, fmt.Sprintf("%d already compliant", transcodeSummary.Skipped))
		}
		if transcodeSummary.Failed > 0 {
			parts = append(parts, fmt.Sprintf("%d kept original", transcodeSummary.Failed))
		}
		message := transcodeProfileName + ": " + strings.Join(parts, " · ")
		if len(transcodeSummary.Warnings) > 0 {
			warnings := transcodeSummary.Warnings
			if len(warnings) > 3 {
				warnings = warnings[:3]
			}
			message += " · " + strings.Join(warnings, "; ")
		}
		s.insertActivityJob(ctx.Ctx, level, "import", fmt.Sprintf(`Transcode for "%s"`, title.String), message, nil, nil)
	}
	if len(result.Imported) == 0 {
		message := strings.Join(result.Skipped, "; ")
		if message == "" {
			message = "no video files found"
		}
		s.insertActivityJob(ctx.Ctx, "error", "import", fmt.Sprintf(`Import failed for "%s"`, title.String), message, nil, nil)
	} else if loaded.MkvCleaner.PurgeTitlesOnImport {
		seen := map[string]bool{}
		cleanPaths := []string{}
		for _, imported := range result.Imported {
			if !seen[imported.Path] && storage.IsMkvPath(imported.Path) {
				seen[imported.Path] = true
				cleanPaths = append(cleanPaths, imported.Path)
			}
		}
		if len(cleanPaths) > 0 {
			_, _ = s.enqueueEngineJob(ctx.Ctx, "media.clean_titles", map[string]any{
				"itemId": itemID.String, "paths": cleanPaths, "source": "import",
			}, "low", nil, nil)
		}
	}
	response := map[string]any{"imported": result.Imported, "skipped": result.Skipped}
	if transcodeSummary != nil {
		response["transcoded"] = transcodeSummary.Transcoded
		response["transcodeSkipped"] = transcodeSummary.Skipped
		response["transcodeFailed"] = transcodeSummary.Failed
	}
	return response, nil
}

func hostFromURL(raw string) string {
	if raw == "" {
		return ""
	}
	parsed, err := url.Parse(raw)
	if err != nil {
		return ""
	}
	return parsed.Hostname()
}

func (s *Server) runSeedingCheck(ctx *jobs.JobContext) (any, error) {
	if s.downloadSvc == nil {
		return map[string]any{"checked": 0, "acted": 0}, nil
	}
	catalogPolicies, err := s.catalogService().SeedingPolicies(ctx.Ctx)
	if err != nil {
		return nil, err
	}
	policies := make([]seeding.Policy, 0, len(catalogPolicies))
	for _, policy := range catalogPolicies {
		policies = append(policies, seeding.FromCatalog(policy))
	}
	type trackedRow struct{ id string }
	tracked := map[string]trackedRow{}
	rows, err := s.db.Query(ctx.Ctx, `SELECT id, client_id, external_id FROM downloads WHERE kind = 'torrent' AND status IN ('seeding','completed','imported')`)
	if err != nil {
		return nil, err
	}
	for rows.Next() {
		var id, clientID, externalID string
		if err := rows.Scan(&id, &clientID, &externalID); err != nil {
			rows.Close()
			return nil, err
		}
		tracked[clientID+":"+strings.ToLower(externalID)] = trackedRow{id: id}
	}
	rows.Close()
	checkedCount, acted := 0, 0
	for _, adapter := range s.downloadSvc.List() {
		if adapter.Kind() != "torrent" {
			continue
		}
		if err := ctx.CheckCancelled(); err != nil {
			return nil, err
		}
		torrents, err := adapter.List(ctx.Ctx)
		if err != nil {
			if s.logger != nil {
				s.logger.Warn("seeding check could not list torrents", "err", err, "clientId", adapter.ID())
			}
			continue
		}
		for _, dl := range torrents {
			if err := ctx.CheckCancelled(); err != nil {
				return nil, err
			}
			if dl.State != downloads.StateSeeding {
				continue
			}
			checkedCount++
			trackerHosts := []string{}
			if dl.Trackers != nil {
				for _, tracker := range *dl.Trackers {
					if host := hostFromURL(tracker.URL); host != "" {
						trackerHosts = append(trackerHosts, host)
					}
				}
			}
			if dl.TrackerURL != "" {
				if host := hostFromURL(dl.TrackerURL); host != "" {
					trackerHosts = append(trackerHosts, host)
				}
			}
			privacy := dl.TrackerPrivacy
			if privacy == "" {
				if dl.IsPrivate != nil && *dl.IsPrivate {
					privacy = "private"
				} else {
					privacy = "public"
				}
			}
			if privacy == "unknown" {
				if provider, ok := adapter.(downloads.TrackersProvider); ok {
					if urls, err := provider.Trackers(ctx.Ctx, dl.ID); err == nil {
						allURLs := []string{}
						classes := []string{}
						for _, tracker := range urls {
							if strings.HasPrefix(tracker.URL, "**") {
								continue
							}
							allURLs = append(allURLs, tracker.URL)
							classes = append(classes, downloads.ClassifyTrackerPrivacy(tracker.URL))
						}
						private := false
						for _, class := range classes {
							if class == "private" {
								private = true
								break
							}
						}
						if private {
							privacy = "private"
						} else {
							privacy = "public"
						}
						trackerHosts = []string{}
						for _, rawURL := range allURLs {
							if host := hostFromURL(rawURL); host != "" {
								trackerHosts = append(trackerHosts, host)
							}
						}
					}
				}
			}
			ratio := 0.0
			if dl.Ratio != nil {
				ratio = *dl.Ratio
			}
			seedingHours := 0.0
			if dl.SeedingTimeSeconds != nil {
				seedingHours = float64(*dl.SeedingTimeSeconds) / 3600
			}
			uploaded := 0.0
			if dl.Uploaded != nil {
				uploaded = float64(*dl.Uploaded)
			}
			state := seeding.State{
				InfoHash: dl.ID, Ratio: ratio, SeedingTimeHours: seedingHours, UploadedBytes: uploaded,
				IsPrivate: privacy != "public", Category: dl.Category, TrackerHosts: trackerHosts,
			}
			policy := seeding.SelectPolicy(policies, state)
			evaluationResult := seeding.EvaluatePolicy(policy, state)
			row, hasRow := tracked[adapter.ID()+":"+strings.ToLower(dl.ID)]
			if hasRow {
				var policyID any
				if policy != nil {
					policyID = policy.ID
				}
				policyState, _ := json.Marshal(map[string]any{
					"satisfied": evaluationResult.Satisfied, "reason": evaluationResult.Reason, "evaluatedAt": s.nowMillis(),
				})
				_, _ = s.db.Exec(ctx.Ctx, `UPDATE downloads SET seeding_policy_id = ?, policy_state = ? WHERE id = ?`, policyID, string(policyState), row.id)
			}
			if evaluationResult.Satisfied && policy != nil && policy.Action != "keep" {
				if policy.Action == "remove" {
					_ = adapter.Remove(ctx.Ctx, dl.ID, false)
				} else {
					_ = adapter.Pause(ctx.Ctx, []string{dl.ID})
				}
				acted++
				downloadID := dl.ID
				if hasRow {
					downloadID = row.id
				}
				if s.events != nil {
					s.events.Emit(ctx.Ctx, "seeding.limit.reached", map[string]any{"downloadId": downloadID, "policyId": policy.ID})
				}
				s.insertActivityJob(ctx.Ctx, "info", "seeding", fmt.Sprintf(`Seeding policy applied to "%s"`, dl.Title), evaluationResult.Reason, nil, nil)
			}
		}
	}
	return map[string]any{"checked": checkedCount, "acted": acted}, nil
}

func (s *Server) nowMillis() int64 { return time.Now().UnixMilli() }

func parseMovieDate(value string) any {
	if strings.TrimSpace(value) == "" {
		return nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339, "2006-01-02T15:04:05.999999999Z0700", "2006-01-02T15:04:05Z0700", "2006-01-02T15:04:05", "2006-01-02 15:04:05", "2006-01-02"} {
		if parsed, err := time.Parse(layout, strings.TrimSpace(value)); err == nil {
			return parsed.UnixMilli()
		}
	}
	return nil
}

func (s *Server) runMovieReleaseDates(ctx *jobs.JobContext) (any, error) {
	if s.metadataSvc == nil {
		return map[string]any{"checked": 0, "updated": 0}, nil
	}
	rows, err := s.db.Query(ctx.Ctx,
		`SELECT id, tmdb_id FROM library_items
		 WHERE kind = 'movie' AND tmdb_id IS NOT NULL
		   AND theatrical_release_date IS NULL AND digital_release_date IS NULL AND physical_release_date IS NULL
		 LIMIT 3000`)
	if err != nil {
		return nil, err
	}
	type row struct {
		id   string
		tmdb int
	}
	list := []row{}
	for rows.Next() {
		var entry row
		if err := rows.Scan(&entry.id, &entry.tmdb); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, entry)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	updated := 0
	for i, entry := range list {
		if err := ctx.CheckCancelled(); err != nil {
			return nil, err
		}
		dates, err := s.metadataSvc.GetMovieReleaseDates(ctx.Ctx, metadata.ExternalIds{Tmdb: entry.tmdb}, metadata.PriorityRefresh)
		if err != nil {
			return nil, err
		}
		if dates == nil {
			continue
		}
		if _, err := s.db.Exec(ctx.Ctx,
			`UPDATE library_items SET theatrical_release_date = ?, digital_release_date = ?, physical_release_date = ?, updated_at = ? WHERE id = ?`,
			parseMovieDate(dates.Theatrical), parseMovieDate(dates.Digital), parseMovieDate(dates.Physical), s.nowMillis(), entry.id); err != nil {
			return nil, err
		}
		updated++
		if i%25 == 0 {
			_ = ctx.SetProgress(float64(i) / float64(maxInt(1, len(list))) * 100)
		}
	}
	if len(list) > 0 {
		s.insertActivityJob(ctx.Ctx, "info", "metadata", "Movie release dates refreshed", fmt.Sprintf("%d of %d movies updated", updated, len(list)), nil, nil)
	}
	return map[string]any{"checked": len(list), "updated": updated}, nil
}

func (s *Server) runSeriesAirTimes(ctx *jobs.JobContext) (any, error) {
	rows, err := s.db.Query(ctx.Ctx,
		`SELECT id, title, tvdb_id, imdb_id FROM library_items
		 WHERE kind != 'movie' AND airs_checked_at IS NULL AND (tvdb_id IS NOT NULL OR imdb_id IS NOT NULL) LIMIT 3000`)
	if err != nil {
		return nil, err
	}
	type row struct {
		id, title string
		tvdb      sql.NullInt64
		imdb      sql.NullString
	}
	list := []row{}
	for rows.Next() {
		var entry row
		if err := rows.Scan(&entry.id, &entry.title, &entry.tvdb, &entry.imdb); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, entry)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	found, checkedCount, failed := 0, 0, 0
	for i, entry := range list {
		if err := ctx.CheckCancelled(); err != nil {
			return nil, err
		}
		ids := metadata.ExternalIds{}
		if entry.tvdb.Valid {
			ids.Tvdb = int(entry.tvdb.Int64)
		}
		if entry.imdb.Valid {
			ids.Imdb = entry.imdb.String
		}
		airTime, err := metadata.FetchSeriesAirTime(ctx.Ctx, ids)
		if err != nil {
			failed++
			if s.logger != nil {
				s.logger.Warn("series air-time lookup failed", "err", err, "itemId", entry.id, "title", entry.title)
			}
			continue
		}
		var timeValue, timezoneValue any
		if airTime != nil {
			timeValue = airTime.Time
			timezoneValue = airTime.Timezone
		}
		now := s.nowMillis()
		if _, err := s.db.Exec(ctx.Ctx,
			`UPDATE library_items SET airs_time = ?, airs_timezone = ?, airs_checked_at = ?, updated_at = ? WHERE id = ?`,
			timeValue, timezoneValue, now, now, entry.id); err != nil {
			return nil, err
		}
		checkedCount++
		if airTime != nil {
			found++
		}
		if i%25 == 0 {
			_ = ctx.SetProgress(float64(i) / float64(maxInt(1, len(list))) * 100)
		}
		if i < len(list)-1 {
			if err := ctx.Sleep(550); err != nil {
				return nil, err
			}
		}
	}
	if checkedCount > 0 {
		s.insertActivityJob(ctx.Ctx, "info", "metadata", "Series air times refreshed", fmt.Sprintf("%d of %d series have a broadcast time", found, checkedCount), nil, nil)
	}
	return map[string]any{"checked": checkedCount, "found": found, "failed": failed}, nil
}

func (s *Server) runSystemBackup(ctx *jobs.JobContext) (any, error) {
	dir := filepath.Join(s.cfg.DataDir, "backups")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	stamp := time.Now().UTC().Format("2006-01-02T15:04:05.000Z")
	stamp = strings.NewReplacer(":", "-", ".", "-").Replace(stamp)
	if s.cfg.DB.Driver == "postgres" {
		file := filepath.Join(dir, "whydah-"+stamp+".jsonl.gz")
		rows, err := s.db.Query(ctx.Ctx, `SELECT tablename AS name FROM pg_tables WHERE schemaname = 'public'`)
		if err != nil {
			return nil, err
		}
		tables := []string{}
		for rows.Next() {
			var name string
			if err := rows.Scan(&name); err != nil {
				rows.Close()
				return nil, err
			}
			tables = append(tables, name)
		}
		rows.Close()
		lines := []string{}
		for _, table := range tables {
			data, err := s.queryMaps(ctx.Ctx, `SELECT * FROM `+table)
			if err != nil {
				return nil, err
			}
			for _, row := range data {
				line, _ := json.Marshal(map[string]any{"table": table, "row": row})
				lines = append(lines, string(line))
			}
		}
		out, err := os.Create(file)
		if err != nil {
			return nil, err
		}
		writer := gzip.NewWriter(out)
		if _, err := writer.Write([]byte(strings.Join(lines, "\n"))); err != nil {
			writer.Close()
			out.Close()
			return nil, err
		}
		if err := writer.Close(); err != nil {
			out.Close()
			return nil, err
		}
		if err := out.Close(); err != nil {
			return nil, err
		}
		if _, err := s.db.Exec(ctx.Ctx, `INSERT INTO backups (id, at, path, kind, status) VALUES (?, ?, ?, 'db', 'ok')`, ids.NewULID(), s.nowMillis(), file); err != nil {
			return nil, err
		}
		return map[string]any{"path": file, "tables": len(tables)}, nil
	}
	file := filepath.Join(dir, "whydah-"+stamp+".db")
	escaped := strings.ReplaceAll(file, "'", "''")
	if _, err := s.db.Exec(ctx.Ctx, `VACUUM INTO '`+escaped+`'`); err != nil {
		return nil, err
	}
	if _, err := s.db.Exec(ctx.Ctx, `INSERT INTO backups (id, at, path, kind, status) VALUES (?, ?, ?, 'db', 'ok')`, ids.NewULID(), s.nowMillis(), file); err != nil {
		return nil, err
	}
	return map[string]any{"path": file}, nil
}

func (s *Server) runMaintenanceCleanup(ctx *jobs.JobContext) (any, error) {
	loaded, err := s.loadSettings(ctx.Ctx)
	if err != nil {
		return nil, err
	}
	now := s.nowMillis()
	cutoff := func(days int) int64 { return now - int64(days)*86_400_000 }
	statements := []struct {
		sql  string
		args []any
	}{
		{`DELETE FROM activity WHERE at < ?`, []any{cutoff(loaded.Retention.ActivityDays)}},
		{`DELETE FROM release_decisions WHERE created_at < ?`, []any{cutoff(loaded.Retention.ReleaseDecisionsDays)}},
		{`DELETE FROM announcements WHERE at < ?`, []any{cutoff(loaded.Retention.AnnouncementsDays)}},
		{`DELETE FROM jobs WHERE status IN ('completed','cancelled') AND finished_at < ?`, []any{cutoff(loaded.Jobs.HistoryRetentionDays)}},
		{`DELETE FROM metadata_cache WHERE expires_at < ?`, []any{now - 7*86_400_000}},
		{`DELETE FROM music_discovery_cache WHERE expires_at < ?`, []any{now}},
		{`DELETE FROM file_history WHERE at < ?`, []any{cutoff(loaded.Retention.FileHistoryDays)}},
		{`DELETE FROM events_outbox WHERE processed_at IS NOT NULL AND processed_at < ?`, []any{cutoff(7)}},
		{`DELETE FROM sessions WHERE expires_at < ?`, []any{now}},
	}
	for _, statement := range statements {
		if _, err := s.db.Exec(ctx.Ctx, statement.sql, statement.args...); err != nil {
			return nil, err
		}
	}
	root := uploadRoot(s.storageDir())
	if entries, err := os.ReadDir(root); err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			dir := filepath.Join(root, entry.Name())
			if info, err := os.Stat(dir); err == nil && now-info.ModTime().UnixMilli() > 7*86_400_000 {
				_ = os.RemoveAll(dir)
			}
		}
	}
	imageCache := map[string]any{"deleted": 0, "freedBytes": int64(0)}
	if s.artworkSvc != nil {
		if pruned, err := s.artworkSvc.PruneImageCache(ctx.Ctx, artwork.ImageCachePruneOptions{}); err == nil {
			imageCache = map[string]any{"deleted": pruned.Deleted, "freedBytes": pruned.FreedBytes}
		} else if s.logger != nil {
			s.logger.Warn("image cache prune failed", "error", err)
		}
	}
	return map[string]any{"ok": true, "imageCache": imageCache}, nil
}

func (s *Server) runBackfillDetails(ctx *jobs.JobContext) (any, error) {
	if s.metadataSvc == nil {
		return map[string]any{"updated": 0, "total": 0}, nil
	}
	rows, err := s.db.Query(ctx.Ctx, `SELECT id, kind, tmdb_id, tvdb_id, imdb_id FROM library_items WHERE genres IS NULL LIMIT 2000`)
	if err != nil {
		return nil, err
	}
	type row struct {
		id, kind   string
		tmdb, tvdb sql.NullInt64
		imdb       sql.NullString
	}
	list := []row{}
	for rows.Next() {
		var entry row
		if err := rows.Scan(&entry.id, &entry.kind, &entry.tmdb, &entry.tvdb, &entry.imdb); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, entry)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	updated := 0
	for i, entry := range list {
		if err := ctx.CheckCancelled(); err != nil {
			return nil, err
		}
		ids := metadata.ExternalIds{}
		if entry.tmdb.Valid {
			ids.Tmdb = int(entry.tmdb.Int64)
		}
		if entry.tvdb.Valid {
			ids.Tvdb = int(entry.tvdb.Int64)
		}
		if entry.imdb.Valid {
			ids.Imdb = entry.imdb.String
		}
		var meta *metadata.MetadataItem
		if entry.kind == "movie" {
			meta, err = s.metadataSvc.GetMovie(ctx.Ctx, ids, metadata.PriorityRefresh)
		} else {
			meta, err = s.metadataSvc.GetSeries(ctx.Ctx, ids, metadata.PriorityRefresh)
		}
		if err != nil {
			return nil, err
		}
		if meta != nil {
			genres := meta.Genres
			if genres == nil {
				genres = []string{}
			}
			studios := append([]string{}, meta.Studios...)
			studios = append(studios, meta.Networks...)
			if studios == nil {
				studios = []string{}
			}
			genresJSON, _ := json.Marshal(genres)
			studiosJSON, _ := json.Marshal(studios)
			var rating, votes any
			if meta.Rating != nil {
				rating = *meta.Rating
			}
			if meta.Votes != nil {
				votes = *meta.Votes
			}
			if _, err := s.db.Exec(ctx.Ctx, `UPDATE library_items SET genres = ?, studios = ?, rating = ?, votes = ? WHERE id = ?`,
				string(genresJSON), string(studiosJSON), rating, votes, entry.id); err != nil {
				return nil, err
			}
			updated++
		}
		if i%10 == 0 {
			_ = ctx.SetProgress(float64(i+1) / float64(maxInt(1, len(list))) * 100)
		}
	}
	return map[string]any{"updated": updated, "total": len(list)}, nil
}

func (s *Server) runWatchSync(ctx *jobs.JobContext) (any, error) {
	if s.modules != nil && !s.modules.IsEnabled("playback") {
		return map[string]any{"skipped": "Playback tracking is disabled"}, nil
	}
	payload := payloadMap(ctx)
	var connectionID *string
	if id := payloadString(payload, "id"); id != "" {
		connectionID = &id
	}
	recorded := 0
	if s.mediaServerSvc != nil {
		count, err := s.mediaServerSvc.SyncHistory(ctx.Ctx, connectionID)
		if err != nil {
			return nil, err
		}
		recorded = count
	}
	if s.modules != nil && s.modules.IsEnabled("requests") && s.requestsSvc != nil {
		_, _ = s.requestsSvc.RefreshAvailability(ctx.Ctx)
	}
	var sharing int
	if err := s.db.QueryRow(ctx.Ctx, `SELECT COUNT(*) FROM media_server_connections WHERE enabled = 1 AND share_watched = 1`).Scan(&sharing); err == nil && sharing > 0 {
		_, _ = s.enqueueEngineJob(ctx.Ctx, "watch.state_sync", map[string]any{}, "normal", nil, nil)
	}
	return map[string]any{"recorded": recorded}, nil
}

func (s *Server) cleanupWatchedForItem(ctx context.Context, itemID string) (bool, error) {
	var watched sql.NullInt64
	err := s.db.QueryRow(ctx, `SELECT MAX(watched_at) FROM watch_history WHERE item_id = ? AND completed = 1`, itemID).Scan(&watched)
	if errors.Is(err, sql.ErrNoRows) || !watched.Valid {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	return true, nil
}

func (s *Server) runCleanupWatchedItems(ctx *jobs.JobContext) (any, error) {
	if s.modules != nil && !s.modules.IsEnabled("playback") {
		return map[string]any{"skipped": "Playback tracking is disabled"}, nil
	}
	rows, err := s.db.Query(ctx.Ctx, `SELECT id, cleanup_days FROM library_items WHERE cleanup_days IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	type row struct {
		id          string
		cleanupDays int64
	}
	list := []row{}
	for rows.Next() {
		var entry row
		if err := rows.Scan(&entry.id, &entry.cleanupDays); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, entry)
	}
	rows.Close()
	removed := 0
	now := s.nowMillis()
	for _, entry := range list {
		var watched sql.NullInt64
		if err := s.db.QueryRow(ctx.Ctx, `SELECT MAX(watched_at) FROM watch_history WHERE item_id = ? AND completed = 1`, entry.id).Scan(&watched); err != nil || !watched.Valid {
			continue
		}
		if now < watched.Int64+entry.cleanupDays*86_400_000 {
			continue
		}
		if _, err := s.catalogService().Remove(ctx.Ctx, entry.id, true); err != nil && s.logger != nil {
			s.logger.Warn("watched item cleanup failed", "err", err, "itemId", entry.id)
		}
		removed++
	}
	return map[string]any{"removed": removed}, nil
}

func (s *Server) runExpireItems(ctx *jobs.JobContext) (any, error) {
	rows, err := s.db.Query(ctx.Ctx, `SELECT id, title FROM library_items WHERE expires_at IS NOT NULL AND expires_at <= ?`, s.nowMillis())
	if err != nil {
		return nil, err
	}
	type row struct{ id, title string }
	list := []row{}
	for rows.Next() {
		var entry row
		if err := rows.Scan(&entry.id, &entry.title); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, entry)
	}
	rows.Close()
	removed := 0
	for _, entry := range list {
		if _, err := s.catalogService().Remove(ctx.Ctx, entry.id, true); err != nil && s.logger != nil {
			s.logger.Warn("expired item removal failed", "err", err, "itemId", entry.id)
		}
		removed++
	}
	return map[string]any{"removed": removed}, nil
}

func (s *Server) runRequestsCleanupWatched(ctx *jobs.JobContext) (any, error) {
	if s.modules != nil && !s.modules.IsEnabled("requests") {
		return map[string]any{"skipped": "Requests module is disabled"}, nil
	}
	if s.modules != nil && !s.modules.IsEnabled("playback") {
		return map[string]any{"skipped": "Playback tracking is disabled"}, nil
	}
	rows, err := s.db.Query(ctx.Ctx,
		`SELECT r.id, r.item_id, r.cleanup_days FROM media_requests r
		 WHERE r.status = 'available' AND r.cleanup_days IS NOT NULL AND r.item_id IS NOT NULL`)
	if err != nil {
		return nil, err
	}
	type row struct {
		id, itemID  string
		cleanupDays int64
	}
	list := []row{}
	for rows.Next() {
		var entry row
		if err := rows.Scan(&entry.id, &entry.itemID, &entry.cleanupDays); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, entry)
	}
	rows.Close()
	removed := 0
	now := s.nowMillis()
	for _, entry := range list {
		var watched sql.NullInt64
		if err := s.db.QueryRow(ctx.Ctx, `SELECT MAX(watched_at) FROM watch_history WHERE item_id = ? AND completed = 1`, entry.itemID).Scan(&watched); err != nil || !watched.Valid {
			continue
		}
		if now < watched.Int64+entry.cleanupDays*86_400_000 {
			continue
		}
		if _, err := s.catalogService().Remove(ctx.Ctx, entry.itemID, true); err != nil && s.logger != nil {
			s.logger.Warn("watched request cleanup failed", "err", err, "itemId", entry.itemID)
		}
		_, _ = s.db.Exec(ctx.Ctx, `UPDATE media_requests SET status = 'rejected', note = 'Deleted after watching' WHERE id = ?`, entry.id)
		removed++
	}
	return map[string]any{"removed": removed}, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

func parseLeadingInt(value string) *int {
	trimmed := strings.TrimSpace(value)
	sign := 1
	if strings.HasPrefix(trimmed, "-") {
		sign = -1
		trimmed = trimmed[1:]
	} else if strings.HasPrefix(trimmed, "+") {
		trimmed = trimmed[1:]
	}
	digits := ""
	for _, char := range trimmed {
		if char >= '0' && char <= '9' {
			digits += string(char)
		} else {
			break
		}
	}
	if digits == "" {
		return nil
	}
	parsed, err := strconv.Atoi(digits)
	if err != nil {
		return nil
	}
	valueInt := sign * parsed
	return &valueInt
}

func (s *Server) runExternalRatings(ctx *jobs.JobContext) (any, error) {
	key := strings.TrimSpace(os.Getenv("WHYDAH_OMDB_KEY"))
	if key == "" {
		return map[string]any{"updated": 0, "skipped": "WHYDAH_OMDB_KEY is not configured"}, nil
	}
	rows, err := s.db.Query(ctx.Ctx, `SELECT id, imdb_id FROM library_items WHERE imdb_id IS NOT NULL AND (imdb_rating IS NULL OR rt_rating IS NULL) LIMIT 1000`)
	if err != nil {
		return nil, err
	}
	type row struct{ id, imdb string }
	list := []row{}
	for rows.Next() {
		var entry row
		if err := rows.Scan(&entry.id, &entry.imdb); err != nil {
			rows.Close()
			return nil, err
		}
		list = append(list, entry)
	}
	rows.Close()
	updated, failed := 0, 0
	retriesZero := 0
	for i, entry := range list {
		if err := ctx.CheckCancelled(); err != nil {
			return nil, err
		}
		rawURL := "https://www.omdbapi.com/?apikey=" + url.QueryEscape(key) + "&i=" + url.QueryEscape(entry.imdb) + "&tomatoes=true"
		response, err := httpclient.Request(ctx.Ctx, rawURL, httpclient.Options{Timeout: 15 * time.Second, Retries: &retriesZero})
		if err != nil {
			failed++
			continue
		}
		var data struct {
			Response   string `json:"Response"`
			IMDBRating string `json:"imdbRating"`
			Ratings    []struct {
				Source string `json:"Source"`
				Value  string `json:"Value"`
			} `json:"Ratings"`
		}
		encoded, _ := json.Marshal(response.Data)
		if json.Unmarshal(encoded, &data) != nil {
			failed++
			continue
		}
		if data.Response != "False" {
			var imdbValue any
			if parsed, err := strconv.ParseFloat(strings.TrimSpace(data.IMDBRating), 64); err == nil {
				imdbValue = parsed
			}
			var rtValue any
			for _, rating := range data.Ratings {
				if rating.Source == "Rotten Tomatoes" {
					if parsed := parseLeadingInt(rating.Value); parsed != nil {
						rtValue = *parsed
					}
					break
				}
			}
			if _, err := s.db.Exec(ctx.Ctx, `UPDATE library_items SET imdb_rating = ?, rt_rating = ? WHERE id = ?`, imdbValue, rtValue, entry.id); err != nil {
				return nil, err
			}
			updated++
		} else {
			failed++
		}
		if i%10 == 0 {
			_ = ctx.SetProgress(float64(i+1) / float64(maxInt(1, len(list))) * 100)
		}
	}
	return map[string]any{"updated": updated, "failed": failed, "total": len(list)}, nil
}

var boolMap = map[string]bool{"true": true, "1": true}

func (s *Server) runArtworkOverlays(ctx *jobs.JobContext) (any, error) {
	payload := payloadMap(ctx)
	itemIDs := payloadStrings(payload, "itemIds")
	options := map[string]any{}
	if raw, ok := payload["options"].(map[string]any); ok {
		options = raw
	}
	boolOption := func(key string) bool {
		value, ok := options[key]
		if !ok {
			return false
		}
		boolean, ok := value.(bool)
		return ok && boolean
	}
	idsList := []string{}
	if len(itemIDs) > 0 {
		placeholders := strings.TrimRight(strings.Repeat("?,", len(itemIDs)), ",")
		args := make([]any, 0, len(itemIDs))
		for _, id := range itemIDs {
			args = append(args, id)
		}
		rows, err := s.db.Query(ctx.Ctx, `SELECT id FROM library_items WHERE id IN (`+placeholders+`)`, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err == nil {
				idsList = append(idsList, id)
			}
		}
		rows.Close()
	} else {
		rows, err := s.db.Query(ctx.Ctx, `SELECT id FROM library_items WHERE kind IN ('movie', 'series', 'anime') ORDER BY title`)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err == nil {
				idsList = append(idsList, id)
			}
		}
		rows.Close()
	}
	applied, skipped := 0, 0
	failures := []string{}
	overlayOptions := artwork.OverlayOptions{
		Resolution: boolOption("resolution"), HDR: boolOption("hdr"),
		Audio: boolOption("audio"), Codec: boolOption("codec"),
	}
	for i, itemID := range idsList {
		if err := ctx.CheckCancelled(); err != nil {
			return nil, err
		}
		if s.artworkSvc == nil {
			skipped++
			continue
		}
		if _, err := s.artworkSvc.SetOverlay(ctx.Ctx, itemID, overlayOptions); err != nil {
			skipped++
			if len(failures) < 10 {
				failures = append(failures, itemID)
			}
		} else {
			applied++
		}
		if i%10 == 0 {
			_ = ctx.SetProgress(float64(i+1) / float64(maxInt(1, len(idsList))) * 100)
		}
	}
	level := "info"
	if len(failures) > 0 {
		level = "warn"
	}
	s.insertActivityJob(ctx.Ctx, level, "library", "Poster overlays applied", fmt.Sprintf("%d posters updated · %d skipped", applied, skipped), nil, nil)
	return map[string]any{"applied": applied, "skipped": skipped, "failures": failures}, nil
}

var _ = regexp.MustCompile
