package server

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/acquisition"
	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/importer"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/librarysync"
	"github.com/faaaaq/whydah/internal/scan"
	"github.com/faaaaq/whydah/internal/search"
	"github.com/faaaaq/whydah/internal/storage"
	"github.com/faaaaq/whydah/internal/transcode"
)

func payloadMap(ctx *jobs.JobContext) map[string]any {
	if object, ok := ctx.Payload.(map[string]any); ok {
		return object
	}
	return map[string]any{}
}

func payloadString(payload map[string]any, key string) string {
	value, ok := payload[key]
	if !ok || value == nil {
		return ""
	}
	switch typed := value.(type) {
	case string:
		return typed
	case json.Number:
		return typed.String()
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	default:
		return fmt.Sprint(typed)
	}
}

func payloadIntPtr(payload map[string]any, key string) *int {
	value, ok := payload[key]
	if !ok || value == nil {
		return nil
	}
	switch typed := value.(type) {
	case float64:
		v := int(typed)
		return &v
	case json.Number:
		if parsed, err := typed.Int64(); err == nil {
			v := int(parsed)
			return &v
		}
	case int:
		v := typed
		return &v
	case string:
		if parsed, err := strconv.Atoi(typed); err == nil {
			return &parsed
		}
	}
	return nil
}

func payloadBool(payload map[string]any, key string) bool {
	value, ok := payload[key]
	if !ok {
		return false
	}
	boolean, ok := value.(bool)
	return ok && boolean
}

func errorCode(err error) *string {
	if err == nil {
		return nil
	}
	var apiErr *apierr.Error
	if errorsAs(err, &apiErr) {
		value := apiErr.Code
		return &value
	}
	return nil
}

func errorsAs(err error, target **apierr.Error) bool {
	if typed, ok := err.(*apierr.Error); ok {
		*target = typed
		return true
	}
	return false
}

func searchFailureHint(code *string, message string) *string {
	if code != nil {
		switch *code {
		case "no_download_client":
			value := "Add an enabled download client in Settings → Download Clients, then retry the search."
			return &value
		case "no_indexer":
			value := "Add or enable an indexer in Settings → Indexers, then retry the search."
			return &value
		}
	}
	lower := strings.ToLower(message)
	if strings.Contains(lower, "database is locked") || strings.Contains(lower, "transaction") {
		value := "Retry the job. If the database stays busy, check for another process using the same database file."
		return &value
	}
	return nil
}

func (s *Server) jobDefinitions() []jobs.JobDefinition {
	const searchItemDedupe = "search:"
	definitions := []jobs.JobDefinition{
		{
			Type: "search.item", Category: "user", TimeoutMs: 300_000,
			DedupeKey: func(payload map[string]any) *string {
				itemID := payloadString(payload, "itemId")
				scope := "auto"
				if value := payloadString(payload, "scope"); value != "" {
					scope = value
				}
				season := "all"
				if value := payloadString(payload, "season"); value != "" {
					season = value
				}
				episode := "all"
				if value := payloadString(payload, "episode"); value != "" {
					episode = value
				}
				key := searchItemDedupe + itemID + ":" + scope + ":" + season + ":" + episode
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				payload := payloadMap(ctx)
				itemID := payloadString(payload, "itemId")
				if s.searchSvc == nil {
					return nil, apierr.New("internal_error", "Search service is not available", 500, nil)
				}
				season := payloadIntPtr(payload, "season")
				episode := payloadIntPtr(payload, "episode")
				scope := payloadString(payload, "scope")
				result, err := s.searchSvc.SearchForItem(ctx.Ctx, itemID, search.SearchOptions{
					Manual: false, Season: season, Episode: episode, Scope: scope,
				})
				if err != nil {
					return nil, err
				}
				var best *search.SearchHit
				for i := range result.Hits {
					if result.Hits[i].Evaluation.Accepted {
						best = &result.Hits[i]
						break
					}
				}
				if best != nil && s.acquisitionSvc != nil {
					active, err := s.acquisitionSvc.ActiveReleaseTitles(ctx.Ctx, itemID)
					if err != nil {
						return nil, err
					}
					if active[strings.ToLower(strings.TrimSpace(best.Release.Title))] {
						return map[string]any{"grabbed": nil, "skipped": "release already downloading"}, nil
					}
					if _, err := s.acquisitionSvc.GrabParsed(ctx.Ctx, itemID, best.Release, "search", acquisition.GrabExtra{
						EvaluationReasons: best.Evaluation.Reasons, Score: best.Evaluation.Score, Season: season,
					}); err != nil {
						return nil, err
					}
					return map[string]any{"grabbed": best.Release.Title, "score": best.Evaluation.Score}, nil
				}
				return map[string]any{"grabbed": nil, "evaluated": len(result.Hits), "errors": result.Errors}, nil
			},
		},
		{
			Type: "search.monitored", Category: "user", TimeoutMs: 3_600_000,
			DedupeKey: func(payload map[string]any) *string {
				kinds := []string{}
				if list, ok := payload["kinds"].([]any); ok {
					for _, entry := range list {
						if text, ok := entry.(string); ok {
							kinds = append(kinds, text)
						}
					}
				}
				sortStrings(kinds)
				joined := strings.Join(kinds, ",")
				if joined == "" {
					joined = "all"
				}
				key := "search.monitored:" + joined
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				payload := payloadMap(ctx)
				kinds := []string{}
				if list, ok := payload["kinds"].([]any); ok {
					for _, entry := range list {
						if text, ok := entry.(string); ok {
							kinds = append(kinds, text)
						}
					}
				}
				if len(kinds) == 0 && s.modules != nil {
					for _, descriptor := range s.modules.LibraryKindsForModules() {
						kinds = append(kinds, descriptor.ID)
					}
				}
				filtered := kinds[:0]
				for _, kind := range kinds {
					if s.modules == nil || s.modules.KindEnabled(kind) {
						filtered = append(filtered, kind)
					}
				}
				kinds = filtered
				if len(kinds) == 0 {
					return map[string]any{"searched": 0, "grabbed": 0, "failed": 0, "skipped": 0, "failures": []any{}}, nil
				}
				scheduled := payloadBool(payload, "scheduled")
				minimumAvailability := "released"
				if s.settings != nil {
					if loaded, err := s.settings.Load(ctx.Ctx, false); err == nil {
						minimumAvailability = loaded.Library.MinimumAvailability
					}
				}
				rows, err := s.catalogService().SearchableMonitored(ctx.Ctx, kinds, time.Now().UnixMilli(), minimumAvailability)
				if err != nil {
					return nil, err
				}
				searched, grabbed, failed, skipped := 0, 0, 0, 0
				failures := []map[string]any{}
				for i, row := range rows {
					if err := ctx.CheckCancelled(); err != nil {
						return nil, err
					}
					func() {
						defer func() {
							if recovered := recover(); recovered != nil {
								failed++
							}
						}()
						result, err := s.searchSvc.SearchForItem(ctx.Ctx, row.ID, search.SearchOptions{Manual: false})
						if err != nil {
							failed++
							message := err.Error()
							code := errorCode(err)
							hint := searchFailureHint(code, message)
							entry := map[string]any{"itemId": row.ID, "title": row.Title, "code": code, "error": message, "hint": hint}
							failures = append(failures, entry)
							return
						}
						searched++
						var best *search.SearchHit
						for hitIndex := range result.Hits {
							if result.Hits[hitIndex].Evaluation.Accepted {
								best = &result.Hits[hitIndex]
								break
							}
						}
						if best != nil && s.acquisitionSvc != nil {
							active, err := s.acquisitionSvc.ActiveReleaseTitles(ctx.Ctx, row.ID)
							if err == nil && active[strings.ToLower(strings.TrimSpace(best.Release.Title))] {
								skipped++
								return
							}
							if _, err := s.acquisitionSvc.GrabParsed(ctx.Ctx, row.ID, best.Release, "search", acquisition.GrabExtra{
								EvaluationReasons: best.Evaluation.Reasons, Score: best.Evaluation.Score,
							}); err == nil {
								grabbed++
							} else {
								failed++
								code := errorCode(err)
								message := err.Error()
								failures = append(failures, map[string]any{
									"itemId": row.ID, "title": row.Title, "code": code, "error": message,
									"hint": searchFailureHint(code, message),
								})
							}
						}
					}()
					percent := float64(i+1) / float64(maxInt(1, len(rows))) * 100
					if percent > 99 {
						percent = 99
					}
					_ = ctx.SetProgress(percent)
				}
				if len(rows) > 0 && (!scheduled || grabbed > 0 || failed > 0) {
					level := "info"
					title := "Monitored searches finished"
					if failed > 0 {
						level = "warn"
						title = "Monitored searches finished with failures"
					}
					message := fmt.Sprintf("%d searched, %d grabbed", searched, grabbed)
					if skipped > 0 {
						message += fmt.Sprintf(", %d already downloading", skipped)
					}
					if failed > 0 {
						message += fmt.Sprintf(", %d failed", failed)
					}
					failureLines := []string{}
					for i, failure := range failures {
						if i >= 15 {
							break
						}
						line := fmt.Sprintf(" %s - %s", failure["title"], failure["error"])
						if failure["hint"] != nil && failure["hint"] != "" {
							line += fmt.Sprintf("\n  Fix: %s", failure["hint"])
						}
						failureLines = append(failureLines, line)
					}
					if len(failureLines) > 0 {
						message += "\n\nFailures:\n" + strings.Join(failureLines, "\n")
					}
					_, _ = s.db.Exec(ctx.Ctx,
						`INSERT INTO activity (id, at, level, category, title, message, job_id) VALUES (?, ?, ?, 'search', ?, ?, ?)`,
						ids.NewULID(), time.Now().UnixMilli(), level, title, message, ctx.JobID)
				}
				return map[string]any{"checked": len(rows), "searched": searched, "grabbed": grabbed, "skipped": skipped, "failed": failed, "failures": failures}, nil
			},
		},
		{
			Type: "media.analyze", Category: "high", TimeoutMs: 120_000, Resources: []string{"ffprobe"},
			DedupeKey: func(payload map[string]any) *string {
				key := "analyze:" + payloadString(payload, "path")
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				path := payloadString(payloadMap(ctx), "path")
				if s.analyzerSvc == nil {
					return nil, apierr.New("internal_error", "Media analyzer is not available", 500, nil)
				}
				result, err := s.analyzerSvc.Analyze(path, 60_000)
				if err != nil {
					return nil, err
				}
				if s.events != nil {
					s.events.Emit(ctx.Ctx, "media.analysis.completed", map[string]any{"path": path})
				}
				return map[string]any{"audioLanguages": result.AudioLanguages, "resolution": result.Resolution, "hdr": result.Hdr}, nil
			},
		},
		{
			Type: "transcode.item", Category: "normal", MaxAttempts: 1, TimeoutMs: 7 * 24 * 3_600_000, Resources: []string{"transcode"},
			DedupeKey: func(payload map[string]any) *string {
				key := "transcode:item:" + payloadString(payload, "itemId")
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				payload := payloadMap(ctx)
				itemID := payloadString(payload, "itemId")
				item, err := s.catalogService().GetItem(ctx.Ctx, itemID)
				if err != nil {
					return nil, err
				}
				if s.transcodeSvc == nil {
					return nil, apierr.New("internal_error", "Transcode service is not available", http.StatusInternalServerError, nil)
				}
				profile, err := s.transcodeSvc.ProfileForItem(ctx.Ctx, itemID)
				if err != nil {
					return nil, err
				}
				if profile == nil {
					return nil, fmt.Errorf(`Item "%s" has no transcode profile`, item.Title)
				}
				videoExtensions, err := s.videoExtensionsFor(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				fileIDs, hasFileIDs := payloadStringSlice(payload, "fileIds")
				emptyResult := map[string]any{"files": 0, "transcoded": 0, "skipped": 0, "failed": 0}
				if hasFileIDs && len(fileIDs) == 0 {
					return emptyResult, nil
				}
				query := `SELECT id, path, parsed_release FROM media_files WHERE item_id = ? AND status != 'missing'`
				args := []any{itemID}
				if hasFileIDs {
					query += ` AND id IN (` + questionPlaceholders(len(fileIDs)) + `)`
					args = append(args, stringArgs(fileIDs)...)
				}
				query += ` ORDER BY path`
				rows, err := s.db.Query(ctx.Ctx, query, args...)
				if err != nil {
					return nil, err
				}
				files := []transcode.ExistingTranscodeFile{}
				for rows.Next() {
					var id, path string
					var parsedRelease sql.NullString
					if err := rows.Scan(&id, &path, &parsedRelease); err != nil {
						rows.Close()
						return nil, err
					}
					if !matchesVideoExtension(path, videoExtensions) {
						continue
					}
					entry := transcode.ExistingTranscodeFile{ID: id, Path: path}
					if parsedRelease.Valid {
						value := parsedRelease.String
						entry.ParsedRelease = &value
					}
					files = append(files, entry)
				}
				if err := rows.Err(); err != nil {
					rows.Close()
					return nil, err
				}
				rows.Close()
				if len(files) == 0 {
					return emptyResult, nil
				}
				result, err := s.transcodeSvc.TranscodeExistingFiles(transcode.ExistingFilesOptions{
					Files: files, Profile: *profile, Signal: ctx.Ctx, JobID: ctx.JobID,
					OnProgress: func(percent float64) {
						if percent > 99 {
							percent = 99
						}
						_ = ctx.SetProgress(percent)
					},
				})
				if err != nil {
					return nil, err
				}
				_ = ctx.SetProgress(100)
				parts := []string{fmt.Sprintf("%d transcoded", result.Transcoded)}
				if result.Skipped > 0 {
					parts = append(parts, fmt.Sprintf("%d already compliant", result.Skipped))
				}
				if result.Failed > 0 {
					parts = append(parts, fmt.Sprintf("%d kept original", result.Failed))
				}
				scopeSuffix := ""
				if label := payloadString(payload, "scopeLabel"); label != "" && label != "all files" {
					scopeSuffix = " — " + label
				}
				title := fmt.Sprintf(`Transcode existing files for "%s"%s`, item.Title, scopeSuffix)
				message := profile.Name + ": " + strings.Join(parts, " · ")
				if len(result.Warnings) > 0 {
					sample := result.Warnings
					if len(sample) > 3 {
						sample = sample[:3]
					}
					message += " · " + strings.Join(sample, "; ")
				}
				level := "info"
				if result.Failed > 0 {
					level = "warn"
				}
				if _, err := s.db.Exec(ctx.Ctx,
					`INSERT INTO activity (id, at, level, category, title, message, item_id, job_id) VALUES (?, ?, ?, 'library', ?, ?, ?, ?)`,
					ids.NewULID(), time.Now().UnixMilli(), level, title, message, itemID, ctx.JobID); err != nil {
					return nil, err
				}
				warnings := result.Warnings
				if warnings == nil {
					warnings = []string{}
				}
				if len(warnings) > 20 {
					warnings = warnings[:20]
				}
				return map[string]any{
					"files": len(result.Files), "transcoded": result.Transcoded, "skipped": result.Skipped,
					"failed": result.Failed, "warnings": warnings,
				}, nil
			},
		},
		{
			Type: "scan.library", Category: "user", TimeoutMs: 3_600_000,
			DedupeKey: func(payload map[string]any) *string {
				key := "scan:" + payloadString(payload, "rootFolderId")
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				payload := payloadMap(ctx)
				if s.scannerSvc == nil {
					return nil, apierr.New("internal_error", "Library scanner is not available", 500, nil)
				}
				loaded, err := s.loadSettings(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				batchSize := loaded.Scanning.DiscoveryBatchSize
				if batchSize <= 0 {
					batchSize = 500
				}
				scanOptions := scanOptionsFromPayload(payload, loaded.Scanning.VideoExtensions, func(progress float64) {
					if progress > 99 {
						progress = 99
					}
					_ = ctx.SetProgress(progress)
				})
				scanOptions.BatchSize = batchSize
				scanOptions.FollowSymlinks = loaded.Scanning.FollowSymlinks
				result, err := s.scannerSvc.Scan(ctx.Ctx, scanOptions)
				if err != nil {
					return nil, err
				}
				synced := librarysync.SyncResult{UnresolvedFolders: []string{}}
				if s.librarySyncSvc != nil {
					qualityProfileID := ""
					if profiles, err := s.catalogService().QualityProfiles(ctx.Ctx); err == nil && len(profiles) > 0 {
						qualityProfileID = profiles[0].ID
					}
					synced, err = s.librarySyncSvc.SyncRoot(ctx.Ctx, librarysync.SyncOptions{
						RootFolderID: payloadString(payload, "rootFolderId"), Path: payloadString(payload, "path"),
						Kind: payloadString(payload, "kind"), QualityProfileID: qualityProfileID, MaxLookups: 500,
						MonitorNewItems: loaded.Library.ImportMonitoring, VideoExtensions: loaded.Scanning.VideoExtensions,
						FollowSymlinks: loaded.Scanning.FollowSymlinks,
						OnProgress:     func(folders, added, linked int) { _ = ctx.SetProgress(90) },
					})
					if err != nil {
						return nil, err
					}
				}
				message := fmt.Sprintf("%d files scanned, %d added, %d changed, %d missing · %d library items added, %d files linked",
					result.Scanned, result.Added, result.Changed, result.Removed, synced.Added, synced.Linked)
				if len(synced.UnresolvedFolders) > 0 {
					message += fmt.Sprintf(", %d folders unresolved", len(synced.UnresolvedFolders))
				}
				s.insertActivityJob(ctx.Ctx, "info", "scan", "Library scan finished", message, nil, nil)
				return map[string]any{
					"scanned": result.Scanned, "added": result.Added, "changed": result.Changed,
					"unchanged": result.Unchanged, "removed": result.Removed, "unmapped": result.Unmapped,
					"durationMs": result.DurationMs, "matched": synced.Linked, "sync": synced,
				}, nil
			},
		},
		{
			Type: "import.manual", Category: "normal", TimeoutMs: 6 * 3_600_000,
			DedupeKey: func(payload map[string]any) *string {
				key := "import.manual:" + payloadString(payload, "itemId") + ":" + payloadString(payload, "path")
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				payload := payloadMap(ctx)
				itemID := payloadString(payload, "itemId")
				path := payloadString(payload, "path")
				mode := payloadString(payload, "mode")
				if mode == "" {
					mode = "hardlink"
				}
				season := payloadIntPtr(payload, "season")
				episode := payloadIntPtr(payload, "episode")
				var episodeIDs []string
				if season != nil && episode != nil {
					var episodeID string
					err := s.db.QueryRow(ctx.Ctx,
						`SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
						itemID, *season, *episode).Scan(&episodeID)
					if err != nil {
						return nil, fmt.Errorf("No episode S%dE%d for this item", *season, *episode)
					}
					episodeIDs = []string{episodeID}
				}
				info, err := os.Stat(path)
				if err != nil {
					return nil, err
				}
				if s.importerSvc == nil {
					return nil, apierr.New("internal_error", "Import service is not available", 500, nil)
				}
				videoExtensions := []string{".mkv", ".mp4", ".avi", ".m4v", ".mov", ".ts", ".m2ts", ".webm", ".wmv"}
				if s.settings != nil {
					if loaded, err := s.settings.Load(ctx.Ctx, false); err == nil && len(loaded.Scanning.VideoExtensions) > 0 {
						videoExtensions = loaded.Scanning.VideoExtensions
					}
				}
				result := importer.ImportDirectoryResult{Imported: []importer.ImportFileResult{}, Skipped: []string{}}
				if info.Mode().IsRegular() {
					imported, err := s.importerSvc.ImportFile(ctx.Ctx, importer.ImportFileInput{
						SourcePath: path, ItemID: itemID, EpisodeIDs: episodeIDs, Mode: mode,
						RemoveSource: mode == "move", ForceEpisodeIDs: len(episodeIDs) > 0, SeasonOverride: season,
					})
					if err != nil {
						return nil, err
					}
					result.Imported = append(result.Imported, imported)
				} else {
					imported, err := s.importerSvc.ImportDirectory(ctx.Ctx, importer.ImportDirectoryInput{
						ContentPath: path, ItemID: itemID, Mode: mode, RemoveSource: mode == "move",
						VideoExtensions: videoExtensions, SeasonOverride: season,
					})
					if err != nil {
						return nil, err
					}
					result = imported
				}
				if len(result.Imported) == 0 && len(result.Skipped) == 0 {
					_, _ = s.db.Exec(ctx.Ctx,
						`INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, 'warn', 'import', ?, ?, ?)`,
						ids.NewULID(), time.Now().UnixMilli(), "Manual import found no video files", path, itemID)
				}
				if len(result.Imported) > 0 || len(result.Skipped) > 0 {
					level := "info"
					if len(result.Skipped) > 0 {
						level = "warn"
					}
					plural := "s"
					if len(result.Imported) == 1 {
						plural = ""
					}
					message := fmt.Sprintf("%d file%s imported", len(result.Imported), plural)
					if len(result.Skipped) > 0 {
						message += fmt.Sprintf(", %d skipped\n%s", len(result.Skipped), strings.Join(result.Skipped[:minInt(8, len(result.Skipped))], "\n"))
					}
					s.insertActivityJob(ctx.Ctx, level, "import", "Manual import finished", message, &itemID, nil)
				}
				loaded, err := s.loadSettings(ctx.Ctx)
				if err == nil && loaded.MkvCleaner.PurgeTitlesOnImport && len(result.Imported) > 0 {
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
							"itemId": itemID, "paths": cleanPaths, "source": "import",
						}, "low", nil, nil)
					}
				}
				_ = ctx.SetProgress(100)
				return result, nil
			},
		},
		{
			Type: "import_list.sync", Category: "user", TimeoutMs: 1_800_000,
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.importListSvc == nil {
					return nil, apierr.New("internal_error", "Import list service is not available", 500, nil)
				}
				payload := payloadMap(ctx)
				if id := payloadString(payload, "id"); id != "" {
					return s.importListSvc.Sync(ctx.Ctx, id)
				}
				return map[string]any{"synced": s.importListSvc.SyncDue(ctx.Ctx)}, nil
			},
		},
		{
			Type: "request_list.sync", Category: "user", TimeoutMs: 1_800_000,
			DedupeKey: func(payload map[string]any) *string {
				if value := payloadString(payload, "listId"); value != "" {
					return &value
				}
				key := "request-lists"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.modules != nil && !s.modules.IsEnabled("requests") {
					return map[string]any{"skipped": "Requests module is disabled"}, nil
				}
				if s.requestListsSvc == nil {
					return nil, apierr.New("internal_error", "Request list service is not available", 500, nil)
				}
				payload := payloadMap(ctx)
				if listID := payloadString(payload, "listId"); listID != "" {
					return s.requestListsSvc.Sync(ctx.Ctx, listID)
				}
				synced, err := s.requestListsSvc.SyncDue(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				return map[string]any{"synced": synced}, nil
			},
		},
		{
			Type: "announcements.poll", Category: "high", TimeoutMs: 300_000,
			DedupeKey: func(map[string]any) *string {
				key := "announcements.poll"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.announceSvc == nil {
					return nil, apierr.New("internal_error", "Announcement service is not available", 500, nil)
				}
				return s.announceSvc.Poll(ctx.Ctx)
			},
		},
		{
			Type: "downloads.refresh", Category: "high", TimeoutMs: 120_000,
			DedupeKey: func(map[string]any) *string {
				key := "downloads.refresh"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.acquisitionSvc == nil {
					return map[string]any{"updated": 0, "completed": []string{}}, nil
				}
				result, err := s.acquisitionSvc.Refresh(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				for _, downloadID := range result.Completed {
					var profileID string
					hasProfile := false
					err := s.db.QueryRow(ctx.Ctx,
						`SELECT tp.id FROM downloads d
						 JOIN grabs g ON g.id = d.grab_id
						 JOIN release_decisions rd ON rd.id = g.decision_id
						 JOIN library_items li ON li.id = rd.item_id
						 JOIN transcode_profiles tp ON tp.id = li.transcode_profile_id
						 WHERE d.id = ?`, downloadID).Scan(&profileID)
					if err == nil {
						hasProfile = true
					}
					var resources []string
					if hasProfile {
						resources = []string{"transcode"}
					}
					_, _ = s.enqueueEngineJob(ctx.Ctx, "download.import", map[string]any{"downloadId": downloadID}, "high", nil, resources)
				}
				return result, nil
			},
		},
		{
			Type: "vpn.health", Category: "high", TimeoutMs: 60_000,
			DedupeKey: func(map[string]any) *string {
				key := "vpn.health"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.modules != nil && !s.modules.IsEnabled("vpn") {
					return map[string]any{"state": "disabled", "verified": false}, nil
				}
				if s.vpnSvc == nil {
					return map[string]any{"state": "disabled", "verified": false}, nil
				}
				status, err := s.vpnSvc.Status(ctx.Ctx, true)
				if err != nil {
					return nil, err
				}
				return map[string]any{"state": status.Status.State, "verified": status.IsolationVerified}, nil
			},
		},
		{
			Type: "vpn.port_forward", Category: "normal", TimeoutMs: 120_000,
			DedupeKey: func(map[string]any) *string {
				key := "vpn.port_forward"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.modules != nil && !s.modules.IsEnabled("vpn") {
					return map[string]any{"renewed": false, "port": nil, "expiresAt": nil}, nil
				}
				if s.vpnPortForward == nil {
					return map[string]any{"renewed": false, "port": nil, "expiresAt": nil}, nil
				}
				result, err := s.vpnPortForward.EnsureFresh(ctx.Ctx)
				if err != nil {
					return nil, err
				}
				if result == nil {
					return map[string]any{"renewed": false, "port": nil, "expiresAt": nil}, nil
				}
				return map[string]any{"renewed": true, "port": result.Port, "expiresAt": result.ExpiresAt}, nil
			},
		},
		{
			Type: "subtitle.download", Category: "user", TimeoutMs: 120_000,
			DedupeKey: func(payload map[string]any) *string {
				target := subtitlePayloadMap(payload["target"])
				result := subtitlePayloadMap(payload["result"])
				mediaFileID := payloadString(target, "mediaFileId")
				selected := payloadString(result, "fileId")
				if selected == "" {
					selected = payloadString(result, "id")
				}
				key := "subtitle:" + mediaFileID + ":" + selected
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.subtitleSvc == nil || s.subtitleInventory == nil {
					return nil, apierr.New("internal_error", "Subtitle service is not available", 500, nil)
				}
				return s.handleSubtitleDownloadJobDefinition(ctx)
			},
		},
		{
			Type: "subtitle.inventory", Category: "maintenance", TimeoutMs: 15 * 60_000,
			DedupeKey: func(payload map[string]any) *string {
				value := "all"
				if raw, ok := payload["mediaFileId"]; ok && raw != nil {
					value = payloadString(payload, "mediaFileId")
				} else if raw, ok := payload["itemId"]; ok && raw != nil {
					value = payloadString(payload, "itemId")
				}
				key := "subtitle-inventory:" + value
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.subtitleInventory == nil {
					return nil, apierr.New("internal_error", "Subtitle service is not available", 500, nil)
				}
				return s.handleSubtitleInventoryJobDefinition(ctx)
			},
		},
		{
			Type: "subtitle.wanted", Category: "normal", TimeoutMs: 30 * 60_000,
			DedupeKey: func(map[string]any) *string {
				key := "subtitle-wanted"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.subtitleSvc == nil || s.subtitleInventory == nil {
					return nil, apierr.New("internal_error", "Subtitle service is not available", 500, nil)
				}
				return s.handleSubtitleWantedJobDefinition(ctx)
			},
		},
		{
			Type: "subtitle.upgrades", Category: "normal", TimeoutMs: 30 * 60_000,
			DedupeKey: func(map[string]any) *string {
				key := "subtitle-upgrades"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.subtitleSvc == nil || s.subtitleInventory == nil {
					return nil, apierr.New("internal_error", "Subtitle service is not available", 500, nil)
				}
				return s.handleSubtitleUpgradesJobDefinition(ctx)
			},
		},
	}
	definitions = append(definitions, s.extraJobDefinitions()...)
	if s.musicSvc != nil && (s.modules == nil || s.modules.IsEnabled("music")) {
		definitions = append(definitions, s.musicJobDefinitions()...)
	}
	if s.modules != nil && !s.modules.IsEnabled("subtitles") {
		filtered := make([]jobs.JobDefinition, 0, len(definitions))
		for _, definition := range definitions {
			if !strings.HasPrefix(definition.Type, "subtitle.") {
				filtered = append(filtered, definition)
			}
		}
		definitions = filtered
	}
	return definitions
}

func (s *Server) musicJobDefinitions() []jobs.JobDefinition {
	dedupe := func(prefix, field string) func(map[string]any) *string {
		return func(payload map[string]any) *string {
			key := prefix + payloadString(payload, field)
			return &key
		}
	}
	const (
		hourMs = 60 * 60_000
	)
	return []jobs.JobDefinition{
		{
			Type: "music.scan", Category: "user", TimeoutMs: hourMs,
			DedupeKey: dedupe("music-scan:", "scanId"),
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.musicSvc == nil {
					return nil, apierr.New("internal_error", "Music service is not available", 500, nil)
				}
				payload := payloadMap(ctx)
				scanID := payloadString(payload, "scanId")
				if err := s.musicSvc.RunScanWalk(ctx.Ctx, scanID); err != nil {
					return nil, err
				}
				return map[string]any{"scanId": scanID}, nil
			},
		},
		{
			Type: "music.match", Category: "user", TimeoutMs: hourMs,
			DedupeKey: dedupe("music-match:", "scanId"),
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.musicSvc == nil {
					return nil, apierr.New("internal_error", "Music service is not available", 500, nil)
				}
				payload := payloadMap(ctx)
				return s.musicSvc.RunMatchAll(ctx.Ctx, payloadString(payload, "scanId"))
			},
		},
		{
			Type: "music.finalize", Category: "user", TimeoutMs: hourMs,
			DedupeKey: dedupe("music-finalize:", "scanId"),
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.musicSvc == nil {
					return nil, apierr.New("internal_error", "Music service is not available", 500, nil)
				}
				payload := payloadMap(ctx)
				return s.musicSvc.RunFinalize(ctx.Ctx, payloadString(payload, "scanId"))
			},
		},
		{
			Type: "music.match_artists", Category: "user", TimeoutMs: hourMs,
			DedupeKey: func(map[string]any) *string {
				key := "music-match-artists"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.musicSvc == nil {
					return nil, apierr.New("internal_error", "Music service is not available", 500, nil)
				}
				return s.musicSvc.MatchLocalArtists(ctx.Ctx, func(done int) { _ = ctx.SetProgress(float64(done)) })
			},
		},
		{
			Type: "music.discover", Category: "user", TimeoutMs: 30 * 60_000,
			DedupeKey: dedupe("music-discover:", "scanId"),
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.musicSvc == nil {
					return nil, apierr.New("internal_error", "Music service is not available", 500, nil)
				}
				payload := payloadMap(ctx)
				fileIDs := []string{}
				if list, ok := payload["fileIds"].([]any); ok {
					for _, entry := range list {
						if text, ok := entry.(string); ok {
							fileIDs = append(fileIDs, text)
						}
					}
				}
				return s.musicSvc.DiscoverFiles(ctx.Ctx, payloadString(payload, "scanId"), fileIDs, payloadBool(payload, "all"))
			},
		},
		{
			Type: "music.edit", Category: "user", TimeoutMs: hourMs,
			DedupeKey: dedupe("music-edit:", "jobId"),
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.musicSvc == nil {
					return nil, apierr.New("internal_error", "Music service is not available", 500, nil)
				}
				payload := payloadMap(ctx)
				return s.musicSvc.RunEditJob(ctx.Ctx, payloadString(payload, "jobId"), func(done int) {
					percent := float64(done)
					if percent > 99 {
						percent = 99
					}
					_ = ctx.SetProgress(percent)
				})
			},
		},
		{
			Type: "music.convert", Category: "normal", TimeoutMs: hourMs,
			DedupeKey: func(map[string]any) *string {
				key := "music-convert-queue"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.musicSvc == nil {
					return nil, apierr.New("internal_error", "Music service is not available", 500, nil)
				}
				result, err := s.musicSvc.Conversions.ProcessQueue(ctx.Ctx, 25)
				_ = ctx.SetProgress(100)
				return result, err
			},
		},
		{
			Type: "music.acquire", Category: "user", TimeoutMs: hourMs,
			DedupeKey: func(map[string]any) *string {
				key := "music-acquire-queue"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.musicSvc == nil {
					return nil, apierr.New("internal_error", "Music service is not available", 500, nil)
				}
				result, err := s.musicSvc.Acquisition.RunQueue(ctx.Ctx, 45*60_000, 0)
				_ = ctx.SetProgress(100)
				return result, err
			},
		},
		{
			Type: "music.monitor", Category: "normal", TimeoutMs: 20 * 60_000,
			DedupeKey: func(map[string]any) *string {
				key := "music-monitor"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.musicSvc == nil {
					return nil, apierr.New("internal_error", "Music service is not available", 500, nil)
				}
				result, err := s.musicSvc.Acquisition.RunMonitor(ctx.Ctx, false)
				if err != nil {
					return nil, err
				}
				if queued, _ := result["queued"].(int); queued > 0 {
					_, _ = jobs.Enqueue(ctx.Ctx, s.db, jobs.EnqueueInput{Type: "music.acquire", Payload: map[string]any{}, Category: "user"})
				}
				return result, nil
			},
		},
		{
			Type: "music.wanted", Category: "normal", TimeoutMs: 30 * 60_000,
			DedupeKey: func(map[string]any) *string {
				key := "music-wanted"
				return &key
			},
			Run: func(ctx *jobs.JobContext) (any, error) {
				if s.musicSvc == nil {
					return nil, apierr.New("internal_error", "Music service is not available", 500, nil)
				}
				payload := payloadMap(ctx)
				result, err := s.musicSvc.Acquisition.RunWanted(ctx.Ctx, payloadBool(payload, "manual"))
				if err != nil {
					return nil, err
				}
				if queued, _ := result["queued"].(int); queued > 0 {
					_, _ = jobs.Enqueue(ctx.Ctx, s.db, jobs.EnqueueInput{Type: "music.acquire", Payload: map[string]any{}, Category: "user"})
				}
				return result, nil
			},
		},
	}
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

func maxInt(a, b int) int {
	if a > b {
		return a
	}
	return b
}

func scanOptionsFromPayload(payload map[string]any, videoExtensions []string, onProgress func(float64)) scan.ScanOptions {
	kind := payloadString(payload, "kind")
	if kind == "" {
		kind = "series"
	}
	var progress func(scan.ScanProgress)
	if onProgress != nil {
		progress = func(p scan.ScanProgress) {
			percent := float64(p.Scanned) / float64(maxInt(1, p.Scanned+50)) * 100
			onProgress(percent)
		}
	}
	return scan.ScanOptions{
		RootFolderID: payloadString(payload, "rootFolderId"), Path: payloadString(payload, "path"),
		Kind: kind, VideoExtensions: videoExtensions, BatchSize: 500, FollowSymlinks: false,
		OnProgress: progress,
	}
}
