package server

import (
	"context"
	"crypto/sha1"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/evaluation"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/importer"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/librarysync"
	"github.com/faaaaq/whydah/internal/release"
	"github.com/faaaaq/whydah/internal/storage"
)

func constDedupe(key string) *string { return &key }

func (s *Server) enqueueEngineJob(ctx context.Context, jobType string, payload any, category string, dedupeKey *string, resources []string) (string, error) {
	if s.jobsEngine != nil {
		return s.jobsEngine.Enqueue(ctx, jobType, jobs.EnqueueOptions{
			Payload: payload, Category: category, DedupeKey: dedupeKey, Resources: resources,
		})
	}
	return jobs.Enqueue(ctx, s.db, jobs.EnqueueInput{
		Type: jobType, Payload: payload, Category: category, DedupeKey: dedupeKey, Resources: resources,
	})
}

func (s *Server) insertActivityJob(ctx context.Context, level, category, title, message string, itemID *string, jobID *string) {
	var itemValue, jobValue any
	if itemID != nil {
		itemValue = *itemID
	}
	if jobID != nil {
		jobValue = *jobID
	}
	_, _ = s.db.Exec(ctx,
		`INSERT INTO activity (id, at, level, category, title, message, item_id, job_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ids.NewULID(), time.Now().UnixMilli(), level, category, title, message, itemValue, jobValue)
}

func payloadStrings(payload map[string]any, key string) []string {
	raw, ok := payload[key]
	if !ok || raw == nil {
		return nil
	}
	switch typed := raw.(type) {
	case []string:
		return append([]string{}, typed...)
	case []any:
		out := make([]string, 0, len(typed))
		for _, entry := range typed {
			if text, ok := entry.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

func payloadFloat(payload map[string]any, key string) (float64, bool) {
	value, ok := payload[key]
	if !ok || value == nil {
		return 0, false
	}
	switch typed := value.(type) {
	case float64:
		return typed, true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	case int:
		return float64(typed), true
	case string:
		parsed, err := strconv.ParseFloat(typed, 64)
		return parsed, err == nil
	}
	return 0, false
}

func (s *Server) matchUnmappedFiles(ctx context.Context) (int, error) {
	rows, err := s.db.Query(ctx,
		`SELECT id, path, kind, parsed_title, parsed_year, parsed_season, parsed_episode, parsed_absolute
		 FROM media_files WHERE status = 'unmapped' OR (status = 'ok' AND item_id IS NULL) LIMIT 500`)
	if err != nil {
		return 0, err
	}
	type fileRow struct {
		id, path                                                string
		kind, parsedTitle                                       sql.NullString
		parsedYear, parsedSeason, parsedEpisode, parsedAbsolute sql.NullInt64
	}
	files := []fileRow{}
	for rows.Next() {
		var file fileRow
		if err := rows.Scan(&file.id, &file.path, &file.kind, &file.parsedTitle, &file.parsedYear, &file.parsedSeason, &file.parsedEpisode, &file.parsedAbsolute); err != nil {
			rows.Close()
			return 0, err
		}
		files = append(files, file)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	if len(files) == 0 {
		return 0, nil
	}
	itemRows, err := s.db.Query(ctx, `SELECT id, kind, title, year FROM library_items`)
	if err != nil {
		return 0, err
	}
	type itemRow struct {
		id, kind, title string
		year            *int
	}
	items := []itemRow{}
	for itemRows.Next() {
		var item itemRow
		var year sql.NullInt64
		if err := itemRows.Scan(&item.id, &item.kind, &item.title, &year); err != nil {
			itemRows.Close()
			return 0, err
		}
		if year.Valid {
			value := int(year.Int64)
			item.year = &value
		}
		items = append(items, item)
	}
	if err := itemRows.Err(); err != nil {
		itemRows.Close()
		return 0, err
	}
	itemRows.Close()
	matchedCount := 0
	for _, file := range files {
		title := file.parsedTitle.String
		if !file.parsedTitle.Valid || title == "" {
			title = release.ParseReleaseName(file.path, release.ParseContext{}).CleanTitle
		}
		var fileYear *int
		if file.parsedYear.Valid {
			value := int(file.parsedYear.Int64)
			fileYear = &value
		}
		var bestID string
		bestScore := 0
		for _, item := range items {
			match := evaluation.MatchTitle(title, evaluation.TitleTarget{Titles: []string{item.title}, Year: item.year}, fileYear)
			if match.Matched && (bestID == "" || match.Score > bestScore) {
				bestID = item.id
				bestScore = match.Score
			}
		}
		if bestID == "" {
			continue
		}
		var episodeID any
		if file.parsedSeason.Valid && file.parsedEpisode.Valid {
			var id string
			if err := s.db.QueryRow(ctx,
				`SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
				bestID, file.parsedSeason.Int64, file.parsedEpisode.Int64).Scan(&id); err == nil {
				episodeID = id
			}
		} else if file.parsedAbsolute.Valid {
			var id string
			if err := s.db.QueryRow(ctx, `SELECT id FROM episodes WHERE item_id = ? AND absolute_number = ?`, bestID, file.parsedAbsolute.Int64).Scan(&id); err == nil {
				episodeID = id
			}
		}
		if candidate := importer.ExtractEpisodeTitle(file.path); candidate != nil {
			epRows, err := s.db.Query(ctx, `SELECT id, season_number, episode_number, title FROM episodes WHERE item_id = ? AND title IS NOT NULL`, bestID)
			if err == nil {
				candidates := []importer.EpisodeTitleCandidate{}
				for epRows.Next() {
					var id string
					var season, episode int
					var epTitle sql.NullString
					if scanErr := epRows.Scan(&id, &season, &episode, &epTitle); scanErr == nil {
						candidates = append(candidates, importer.EpisodeTitleCandidate{ID: id, Season: season, Episode: episode, Title: epTitle.String})
					}
				}
				epRows.Close()
				if match := importer.MatchEpisodeByTitle([]string{*candidate}, candidates, 0); match != nil {
					episodeID = match.Episode.ID
				}
			}
		}
		var already string
		if err := s.db.QueryRow(ctx, `SELECT id FROM media_files WHERE id = ? AND status = 'ok' AND item_id = ?`, file.id, bestID).Scan(&already); err == nil {
			continue
		}
		if _, err := s.db.Exec(ctx, `UPDATE media_files SET item_id = ?, episode_id = ?, status = 'ok' WHERE id = ?`, bestID, episodeID, file.id); err != nil {
			return matchedCount, err
		}
		if episodeID != nil {
			if _, err := s.db.Exec(ctx, `UPDATE episodes SET has_file = 1 WHERE id = ?`, episodeID); err != nil {
				return matchedCount, err
			}
		}
		matchedCount++
	}
	return matchedCount, nil
}

func (s *Server) extraJobDefinitions() []jobs.JobDefinition {
	return []jobs.JobDefinition{
		{
			Type: "library.sync", Category: "user", TimeoutMs: 24 * 3_600_000,
			DedupeKey: func(payload map[string]any) *string {
				key := "sync:" + payloadString(payload, "rootFolderId")
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.librarySyncSvc == nil {
					return nil, apierr.New("internal_error", "Library sync service is not available", 500, nil)
				}
				payload := payloadMap(ctx)
				loaded, err := s.loadSettings(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				result, err := s.librarySyncSvc.SyncRoot(ctx.Ctx, librarysync.SyncOptions{
					RootFolderID: payloadString(payload, "rootFolderId"), Path: payloadString(payload, "path"),
					Kind: payloadString(payload, "kind"), QualityProfileID: payloadString(payload, "qualityProfileId"),
					MaxLookups: 5000, MonitorNewItems: loaded.Library.ImportMonitoring,
					VideoExtensions: loaded.Scanning.VideoExtensions, FollowSymlinks: loaded.Scanning.FollowSymlinks,
				})
				if err != nil {
					return nil, err
				}
				message := fmt.Sprintf("%d folders · %d items added · %d files linked", result.Folders, result.Added, result.Linked)
				if len(result.UnresolvedFolders) > 0 {
					message += fmt.Sprintf(" · %d unresolved", len(result.UnresolvedFolders))
				}
				s.insertActivityJob(ctx.Ctx, "info", "scan", "Library sync finished", message, nil, nil)
				return result, nil
			},
		},
		{
			Type: "library.match_unmapped", Category: "user", TimeoutMs: 15 * 60_000,
			DedupeKey: func(map[string]any) *string { return constDedupe("match-unmapped") },
			Run: func(ctx *jobs.JobContext) (any, error) {
				matched, err := s.matchUnmappedFiles(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				plural := "s"
				if matched == 1 {
					plural = ""
				}
				s.insertActivityJob(ctx.Ctx, "info", "library", "Unmatched media review", fmt.Sprintf("%d file%s matched to library items", matched, plural), nil, nil)
				return map[string]any{"matched": matched}, nil
			},
		},
		{
			Type: "media.clean_titles", Category: "normal", TimeoutMs: 6 * 3_600_000, Resources: []string{"disk_io"},
			DedupeKey: func(payload map[string]any) *string {
				paths := payloadStrings(payload, "paths")
				if len(paths) == 0 {
					return nil
				}
				sort.Strings(paths)
				sum := sha1.Sum([]byte(strings.Join(paths, "\n")))
				key := "clean:" + hex.EncodeToString(sum[:])
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				payload := payloadMap(ctx)
				paths := payloadStrings(payload, "paths")
				loaded, err := s.loadSettings(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				if s.mkvCleaner == nil {
					return nil, apierr.New("internal_error", "MKV title cleaner is not available", 500, nil)
				}
				results := make([]storage.MkvCleanOutcome, 0, len(paths))
				for i, path := range paths {
					if err := ctx.CheckCancelled(); err != nil {
						return nil, err
					}
					results = append(results, s.mkvCleaner.PurgeFile(path, storage.MkvCleanOptions{TrackNames: loaded.MkvCleaner.PurgeTrackTitles}))
					_ = ctx.SetProgress(float64(i+1) / float64(maxInt(1, len(paths))) * 100)
				}
				purged, failed, unchanged, skipped, detached := 0, 0, 0, 0, 0
				failures := []map[string]any{}
				for _, result := range results {
					switch result.Status {
					case "purged":
						purged++
						if result.HardlinkBroken {
							detached++
						}
					case "failed":
						failed++
						if len(failures) < 20 {
							entry := map[string]any{"path": result.Path}
							if result.Error != nil {
								entry["error"] = *result.Error
							}
							failures = append(failures, entry)
						}
					case "unchanged":
						unchanged++
					case "skipped":
						skipped++
					}
				}
				manual := payloadString(payload, "source") == "manual"
				var itemID *string
				if value := payloadString(payload, "itemId"); value != "" {
					itemID = &value
				}
				if purged > 0 || failed > 0 || manual {
					plural := "s"
					if len(results) == 1 {
						plural = ""
					}
					summary := fmt.Sprintf("%d of %d file%s checked - no embedded title metadata found", len(results), len(results), plural)
					if purged > 0 {
						summary = fmt.Sprintf("%d of %d file%s cleaned", purged, len(results), plural)
						if detached > 0 {
							summary += fmt.Sprintf("; %d detached from seeding copies", detached)
						}
					}
					parts := []string{summary}
					if purged > 0 && unchanged > 0 {
						parts = append(parts, fmt.Sprintf("%d already clean", unchanged))
					}
					if skipped > 0 {
						parts = append(parts, fmt.Sprintf("%d skipped (not an MKV file)", skipped))
					}
					if failed > 0 {
						lines := []string{}
						for _, failure := range failures {
							message, _ := failure["error"].(string)
							if message == "" {
								message = "unknown error"
							}
							lines = append(lines, fmt.Sprintf(" %s: %s", failure["path"], message))
						}
						parts = append(parts, "Failures:\n"+strings.Join(lines, "\n"))
					}
					level, title, category := "info", "MKV title check finished", "import"
					if manual {
						category = "library"
					}
					if failed > 0 {
						level, title = "warn", "MKV title cleanup finished with errors"
					} else if purged > 0 {
						title = "MKV titles cleaned"
					}
					jobID := ctx.JobID
					s.insertActivityJob(ctx.Ctx, level, category, title, strings.Join(parts, "\n"), itemID, &jobID)
				}
				return map[string]any{
					"files": len(results), "purged": purged, "unchanged": unchanged, "skipped": skipped,
					"failed": failed, "failures": failures,
				}, nil
			},
		},
		{
			Type: "download.import", Category: "high", TimeoutMs: 43_200_000,
			DedupeKey: func(payload map[string]any) *string {
				key := "import:" + payloadString(payload, "downloadId")
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runDownloadImport(ctx)
			},
		},
		{
			Type: "seeding.check", Category: "normal", TimeoutMs: 120_000,
			DedupeKey: func(map[string]any) *string { return constDedupe("seeding.check") },
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runSeedingCheck(ctx)
			},
		},
		{
			Type: "metadata.movie_release_dates", Category: "normal", TimeoutMs: 3_600_000,
			DedupeKey: func(map[string]any) *string { return constDedupe("metadata.movie_release_dates") },
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runMovieReleaseDates(ctx)
			},
		},
		{
			Type: "metadata.series_air_times", Category: "normal", TimeoutMs: 3_600_000,
			DedupeKey: func(map[string]any) *string { return constDedupe("metadata.series_air_times") },
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runSeriesAirTimes(ctx)
			},
		},
		{
			Type: "system.backup", Category: "user", TimeoutMs: 600_000,
			DedupeKey: func(map[string]any) *string { return constDedupe("system.backup") },
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runSystemBackup(ctx)
			},
		},
		{
			Type: "scan.reconcile", Category: "maintenance", TimeoutMs: 3_600_000,
			DedupeKey: func(map[string]any) *string { return constDedupe("scan.reconcile") },
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.scannerSvc == nil {
					return map[string]any{"roots": 0, "files": 0}, nil
				}
				loaded, err := s.loadSettings(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				roots, err := s.catalogService().RootFolders(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				total := 0
				for _, root := range roots {
					if err := ctx.CheckCancelled(); err != nil {
						return nil, err
					}
					kind := "series"
					if root.Category == "movies" {
						kind = "movie"
					} else if root.Category == "anime" {
						kind = "anime"
					}
					result, err := s.scannerSvc.Scan(ctx.Ctx, scanOptionsFromPayload(map[string]any{
						"rootFolderId": root.ID, "path": root.Path, "kind": kind,
					}, loaded.Scanning.VideoExtensions, nil))
					if err != nil {
						return nil, err
					}
					total += result.Scanned
				}
				return map[string]any{"roots": len(roots), "files": total}, nil
			},
		},
		{
			Type: "storage.check", Category: "maintenance", TimeoutMs: 60_000,
			DedupeKey: func(map[string]any) *string { return constDedupe("storage.check") },
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.storageSvc == nil {
					return map[string]any{"checked": 0, "unavailable": 0}, nil
				}
				roots, err := s.storageSvc.CheckAvailability(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				unavailable := 0
				for _, root := range roots {
					if !root.OK {
						unavailable++
					}
				}
				return map[string]any{"checked": len(roots), "unavailable": unavailable}, nil
			},
		},
		{
			Type: "maintenance.cleanup", Category: "maintenance", TimeoutMs: 300_000,
			DedupeKey: func(map[string]any) *string { return constDedupe("maintenance.cleanup") },
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runMaintenanceCleanup(ctx)
			},
		},
		{
			Type: "metadata.backfill_details", Category: "normal", TimeoutMs: 6 * 3_600_000,
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runBackfillDetails(ctx)
			},
		},
		{
			Type: "watch.sync", Category: "normal", TimeoutMs: 30 * 60_000,
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runWatchSync(ctx)
			},
		},
		{
			Type: "watch.state_sync", Category: "normal", TimeoutMs: 10 * 60_000,
			DedupeKey: func(map[string]any) *string { return constDedupe("watch-state-sync") },
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.modules != nil && !s.modules.IsEnabled("playback") {
					return map[string]any{"skipped": "Playback tracking is disabled"}, nil
				}
				if s.mediaServerSvc == nil {
					return WatchSyncResultZero(), nil
				}
				return s.mediaServerSvc.SyncWatchedState(ctx.Ctx)
			},
		},
		{
			Type: "watch.sessions", Category: "normal", TimeoutMs: 5 * 60_000,
			DedupeKey: func(map[string]any) *string { return constDedupe("watch-sessions") },
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.modules != nil && !s.modules.IsEnabled("playback") {
					return map[string]any{"skipped": "Playback tracking is disabled"}, nil
				}
				if s.mediaServerSvc == nil {
					return map[string]any{"recorded": 0}, nil
				}
				recorded, err := s.mediaServerSvc.SyncPlaybackSessions(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				return map[string]any{"recorded": recorded}, nil
			},
		},
		{
			Type: "maintenance.cleanup_watched_items", Category: "normal", TimeoutMs: 30 * 60_000,
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runCleanupWatchedItems(ctx)
			},
		},
		{
			Type: "maintenance.expire_items", Category: "normal", TimeoutMs: 30 * 60_000,
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runExpireItems(ctx)
			},
		},
		{
			Type: "requests.cleanup_watched", Category: "normal", TimeoutMs: 30 * 60_000,
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runRequestsCleanupWatched(ctx)
			},
		},
		{
			Type: "metadata.external_ratings", Category: "normal", TimeoutMs: 3 * 3_600_000,
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runExternalRatings(ctx)
			},
		},
		{
			Type: "artwork.overlays", Category: "user", TimeoutMs: 6 * 3_600_000,
			Run: func(ctx *jobs.JobContext) (any, error) {
				return s.runArtworkOverlays(ctx)
			},
		},
	}
}
