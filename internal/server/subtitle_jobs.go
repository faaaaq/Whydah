package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/jobs"
	"github.com/faaaaq/whydah/internal/notifications"
	"github.com/faaaaq/whydah/internal/subtitles"
)

func (s *Server) configureSubtitleProviders(ctx context.Context) error {
	if s.subtitleSvc == nil {
		return nil
	}
	if s.modules != nil && !s.modules.IsEnabled("subtitles") {
		s.subtitleSvc.ClearAdapters()
		return nil
	}
	if s.db == nil {
		return nil
	}
	rows, err := s.db.Query(ctx, `SELECT kind, api_key_enc, settings_enc FROM subtitle_providers WHERE enabled = 1 ORDER BY id`)
	if err != nil {
		return err
	}
	defer rows.Close()
	adapters := []subtitles.SubtitleProviderAdapter{}
	for rows.Next() {
		var kind string
		var apiKeyEnc, settingsEnc sql.NullString
		if err := rows.Scan(&kind, &apiKeyEnc, &settingsEnc); err != nil {
			return err
		}
		apiKey, err := s.decryptSubtitleString(apiKeyEnc)
		if err != nil {
			return err
		}
		account, err := s.decryptSubtitleAccount(settingsEnc)
		if err != nil {
			return err
		}
		if kind == "opensubtitles" && apiKey != "" {
			username, _ := account["username"].(string)
			password, _ := account["password"].(string)
			adapters = append(adapters, subtitles.NewOpenSubtitlesAdapter(subtitles.OpenSubtitlesOptions{
				APIKey: apiKey, Logger: s.logger, Username: username, Password: password,
			}))
		}
	}
	if err := rows.Err(); err != nil {
		return err
	}
	s.subtitleSvc.ReplaceAdapters(adapters)
	return nil
}

func subtitlePayloadMap(value any) map[string]any {
	if object, ok := value.(map[string]any); ok {
		return object
	}
	if value == nil {
		return nil
	}
	encoded, err := json.Marshal(value)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(encoded, &out); err != nil {
		return nil
	}
	return out
}

func (s *Server) onMediaImportedForSubtitles(ctx context.Context, event events.Envelope) error {
	payload := subtitlePayloadMap(event.Payload)
	if payload == nil {
		return nil
	}
	itemID, _ := payload["itemId"].(string)
	if itemID == "" {
		return nil
	}
	mediaFileID, _ := payload["mediaFileId"].(string)
	if s.subtitleInventory == nil || mediaFileID == "" {
		return nil
	}
	if err := s.subtitleInventory.RefreshMediaFile(ctx, mediaFileID); err != nil {
		if s.logger != nil {
			s.logger.Warn("could not refresh subtitle inventory after import", "err", err, "mediaFileId", mediaFileID)
		}
		return nil
	}
	if s.settings == nil {
		return nil
	}
	loaded, err := s.settings.Load(ctx, false)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("could not load settings for subtitle automation", "err", err)
		}
		return nil
	}
	if !loaded.Subtitles.AutoDownload {
		return nil
	}
	var auto int
	if err := s.db.QueryRow(ctx, `SELECT subtitle_auto FROM library_items WHERE id = ?`, itemID).Scan(&auto); err != nil || auto == 0 {
		return nil
	}
	if _, err := jobs.Enqueue(ctx, s.db, jobs.EnqueueInput{
		Type: "subtitle.wanted", Category: "normal",
		Payload: map[string]any{"itemIds": []string{itemID}, "manual": false},
	}); err != nil && s.logger != nil {
		s.logger.Warn("could not enqueue subtitle wanted job after import", "err", err)
	}
	return nil
}

func subtitleReleaseName(result subtitles.SubtitleSearchResult) string {
	if result.Release != nil {
		return *result.Release
	}
	if result.FileName != nil {
		return *result.FileName
	}
	return result.MovieName
}

func (s *Server) performSubtitleDownload(ctx context.Context, target subtitles.SubtitleTarget, result subtitles.SubtitleSearchResult, replace bool, jobID string) (map[string]any, error) {
	action := "download"
	label := "downloaded"
	if replace {
		action = "upgrade"
		label = "upgraded"
	}
	releaseName := subtitleReleaseName(result)
	run := func() (map[string]any, error) {
		downloaded, err := s.subtitleSvc.Download(ctx, result, target.MediaPath, &subtitles.DownloadOptions{
			Language: &result.Language, Replace: replace,
		})
		if err != nil {
			return nil, err
		}
		if err := s.subtitleInventory.RefreshMediaFile(ctx, target.MediaFileID); err != nil {
			return nil, err
		}
		providerFileID := subtitleSelectedID(result)
		var scoreValue any
		if result.Score != nil {
			scoreValue = *result.Score
		}
		if _, err := s.db.Exec(ctx,
			`UPDATE subtitle_tracks SET origin = 'provider', provider_id = ?, provider_subtitle_id = ?, provider_file_id = ?, release_name = ?, score = ? WHERE path = ?`,
			result.ProviderID, result.ID, providerFileID, releaseName, scoreValue, downloaded.Path); err != nil {
			return nil, err
		}
		var quota map[string]any
		if downloaded.Subtitle.Remaining != nil {
			var requests any
			if downloaded.Subtitle.Requests != nil {
				requests = *downloaded.Subtitle.Requests
			}
			var resetTime any
			if downloaded.Subtitle.ResetTime != nil {
				resetTime = *downloaded.Subtitle.ResetTime
			}
			var resetTimeUTC any
			if downloaded.Subtitle.ResetTimeUTC != nil {
				resetTimeUTC = *downloaded.Subtitle.ResetTimeUTC
			}
			quota = map[string]any{
				"remaining": *downloaded.Subtitle.Remaining, "requests": requests,
				"resetTime": resetTime, "resetTimeUtc": resetTimeUTC,
				"updatedAt": time.Now().UnixMilli(),
			}
			encoded, err := json.Marshal(quota)
			if err != nil {
				return nil, err
			}
			if _, err := s.db.Exec(ctx, `UPDATE subtitle_providers SET quota_json = ? WHERE id = ?`, string(encoded), result.ProviderID); err != nil {
				return nil, err
			}
		}
		var detail *string
		if quota != nil {
			text := fmt.Sprintf("%d downloads remaining", *downloaded.Subtitle.Remaining)
			detail = &text
		}
		if err := s.subtitleInventory.RecordHistory(ctx, subtitles.HistoryRecordInput{
			MediaFileID: &target.MediaFileID, ItemID: &target.ItemID, EpisodeID: target.EpisodeID,
			Action: action, Status: "completed", ProviderID: &result.ProviderID,
			Language: &result.Language, Flags: result.Flags, ReleaseName: &releaseName,
			Path: &downloaded.Path, JobID: &jobID, Detail: detail,
		}); err != nil {
			return nil, err
		}
		if _, err := s.db.Exec(ctx,
			`INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, 'info', 'subtitle', ?, ?, ?)`,
			ids.NewULID(), time.Now().UnixMilli(),
			fmt.Sprintf("Subtitle %s for %q", label, target.Title),
			fmt.Sprintf("%s · %s", result.Language, releaseName), target.ItemID); err != nil {
			return nil, err
		}
		if s.events != nil {
			s.events.Emit(ctx, "subtitle.downloaded", map[string]any{
				"itemId": target.ItemID, "mediaFileId": target.MediaFileID,
				"path": downloaded.Path, "language": result.Language,
			})
		}
		if s.notificationSvc != nil {
			s.notificationSvc.NotifyTrigger(ctx, "subtitle", notifications.Message{
				Title:   fmt.Sprintf("Subtitle %s for %s", label, target.Title),
				Message: fmt.Sprintf("%s · %s", result.Language, releaseName),
			})
		}
		var remaining any
		if downloaded.Subtitle.Remaining != nil {
			remaining = *downloaded.Subtitle.Remaining
		}
		return map[string]any{"downloaded": true, "path": downloaded.Path, "remaining": remaining}, nil
	}
	resultValue, err := run()
	if err != nil {
		message := err.Error()
		_ = s.subtitleInventory.RecordHistory(ctx, subtitles.HistoryRecordInput{
			MediaFileID: &target.MediaFileID, ItemID: &target.ItemID, EpisodeID: target.EpisodeID,
			Action: action, Status: "failed", ProviderID: &result.ProviderID,
			Language: &result.Language, Flags: result.Flags, ReleaseName: &releaseName,
			JobID: &jobID, Detail: &message,
		})
		if s.events != nil {
			s.events.Emit(ctx, "subtitle.failed", map[string]any{
				"itemId": target.ItemID, "mediaFileId": target.MediaFileID, "error": message,
			})
		}
		return nil, err
	}
	return resultValue, nil
}

func (s *Server) downloadsToday(ctx context.Context) (int, error) {
	now := time.Now().UTC()
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, time.UTC).UnixMilli()
	var count int64
	err := s.db.QueryRow(ctx,
		`SELECT COUNT(*) FROM subtitle_history WHERE action IN ('download', 'upgrade') AND status = 'completed' AND created_at >= ?`, start).Scan(&count)
	return int(count), err
}

func subtitleQuotaExhausted(err error) bool {
	var apiErr *apierr.Error
	if !errors.As(err, &apiErr) {
		return false
	}
	details, ok := apiErr.Details.(map[string]any)
	if !ok {
		return false
	}
	remaining, exists := details["remaining"]
	if !exists || remaining == nil {
		return false
	}
	switch value := remaining.(type) {
	case int:
		return value == 0
	case int64:
		return value == 0
	case float64:
		return value == 0
	case json.Number:
		parsed, err := value.Float64()
		return err == nil && parsed == 0
	}
	return false
}

func subtitleEligible(result subtitles.SubtitleSearchResult, requirement subtitles.SubtitleLanguageRequirement) bool {
	forced := (result.ForeignPartsOnly != nil && *result.ForeignPartsOnly) || containsSubtitleFlag(result.Flags, subtitles.FlagForced)
	hearingImpaired := (result.HearingImpaired != nil && *result.HearingImpaired) || containsSubtitleFlag(result.Flags, subtitles.FlagSDH) || containsSubtitleFlag(result.Flags, subtitles.FlagCC)
	if requirement.Forced == "only" && !forced {
		return false
	}
	if requirement.Forced != "only" && forced {
		return false
	}
	if requirement.HearingImpaired == "only" && !hearingImpaired {
		return false
	}
	if requirement.HearingImpaired == "never" && hearingImpaired {
		return false
	}
	return true
}

func containsSubtitleFlag(flags []string, flag string) bool {
	for _, candidate := range flags {
		if candidate == flag {
			return true
		}
	}
	return false
}

func subtitleSearchOptions(target subtitles.SubtitleTarget, language string) subtitles.SearchOptions {
	title := target.Title
	return subtitles.SearchOptions{
		ImdbID: target.ImdbID, TmdbID: target.TmdbID, TvdbID: target.TvdbID, Title: &title,
		Year: target.Year, SeasonNumber: target.SeasonNumber, EpisodeNumber: target.EpisodeNumber,
		Language: language,
	}
}

func subtitlePayloadItemIDs(payload map[string]any) []string {
	if payload == nil {
		return nil
	}
	value, exists := payload["itemIds"]
	if !exists || value == nil {
		return nil
	}
	switch list := value.(type) {
	case []string:
		return append([]string{}, list...)
	case []any:
		out := make([]string, 0, len(list))
		for _, entry := range list {
			if text, ok := entry.(string); ok {
				out = append(out, text)
			}
		}
		return out
	}
	return nil
}

func (s *Server) runSubtitleWanted(ctx context.Context, payload map[string]any, jobID string) (map[string]any, error) {
	if s.settings == nil {
		return nil, apierr.New("internal_error", "Settings are not available", http.StatusInternalServerError, nil)
	}
	manual := false
	if payload != nil {
		if value, ok := payload["manual"].(bool); ok && value {
			manual = true
		}
	}
	loaded, err := s.settings.Load(ctx, false)
	if err != nil {
		return nil, err
	}
	settings := loaded.Subtitles
	if !manual && !settings.AutoDownload {
		return map[string]any{"skipped": "Automatic subtitle downloads are disabled"}, nil
	}
	itemIDs := subtitlePayloadItemIDs(payload)
	var selectedItems map[string]bool
	if len(itemIDs) > 0 {
		selectedItems = map[string]bool{}
		for _, id := range itemIDs {
			selectedItems[id] = true
		}
	}
	limit := 500
	candidates, err := s.subtitleInventory.ListWanted(ctx, subtitles.ListWantedOptions{
		AutoOnly: !manual, Limit: &limit,
	})
	if err != nil {
		return nil, err
	}
	filtered := candidates[:0]
	for _, file := range candidates {
		if selectedItems != nil && !selectedItems[file.Target.ItemID] {
			continue
		}
		filtered = append(filtered, file)
	}
	candidates = filtered
	alreadyDownloaded, err := s.downloadsToday(ctx)
	if err != nil {
		return nil, err
	}
	maxDownloads := settings.BatchLimit
	remainingCap := settings.DailyDownloadLimit - alreadyDownloaded
	if remainingCap < 0 {
		remainingCap = 0
	}
	if remainingCap < maxDownloads {
		maxDownloads = remainingCap
	}
	downloaded, searched, skipped := 0, 0, 0
	aborted := func() bool { return ctx.Err() != nil }
	for _, file := range candidates {
		if aborted() || downloaded >= maxDownloads {
			break
		}
		for _, requirement := range file.Missing {
			if aborted() || downloaded >= maxDownloads {
				break
			}
			found, searchErr := s.subtitleSvc.Search(ctx, subtitleSearchOptions(file.Target, requirement.Language))
			if searchErr != nil {
				message := searchErr.Error()
				_ = s.subtitleInventory.RecordHistory(ctx, subtitles.HistoryRecordInput{
					MediaFileID: &file.Target.MediaFileID, ItemID: &file.Target.ItemID, EpisodeID: file.Target.EpisodeID,
					Action: "search", Status: "failed", Language: &requirement.Language, JobID: &jobID, Detail: &message,
				})
				skipped++
				if subtitleQuotaExhausted(searchErr) {
					return map[string]any{"searched": searched, "downloaded": downloaded, "skipped": skipped, "quotaExhausted": true}, nil
				}
				continue
			}
			rankedAll := subtitles.ScoreSubtitleResults(found, subtitles.ScoreOptions{
				MediaName: file.Target.MediaPath, Forced: requirement.Forced, HearingImpaired: requirement.HearingImpaired,
			})
			ranked := make([]subtitles.SubtitleSearchResult, 0, len(rankedAll))
			for _, result := range rankedAll {
				if subtitleEligible(result, requirement) {
					ranked = append(ranked, result)
				}
			}
			searched++
			detail := fmt.Sprintf("%d eligible results", len(ranked))
			_ = s.subtitleInventory.RecordHistory(ctx, subtitles.HistoryRecordInput{
				MediaFileID: &file.Target.MediaFileID, ItemID: &file.Target.ItemID, EpisodeID: file.Target.EpisodeID,
				Action: "search", Status: "completed", Language: &requirement.Language, JobID: &jobID, Detail: &detail,
			})
			if len(ranked) == 0 {
				skipped++
				continue
			}
			if _, downloadErr := s.performSubtitleDownload(ctx, file.Target, ranked[0], false, jobID); downloadErr != nil {
				skipped++
				if subtitleQuotaExhausted(downloadErr) {
					return map[string]any{"searched": searched, "downloaded": downloaded, "skipped": skipped, "quotaExhausted": true}, nil
				}
				continue
			}
			downloaded++
		}
	}
	return map[string]any{"searched": searched, "downloaded": downloaded, "skipped": skipped}, nil
}

func (s *Server) runSubtitleUpgrades(ctx context.Context, jobID string) (map[string]any, error) {
	if s.settings == nil {
		return nil, apierr.New("internal_error", "Settings are not available", http.StatusInternalServerError, nil)
	}
	loaded, err := s.settings.Load(ctx, false)
	if err != nil {
		return nil, err
	}
	settings := loaded.Subtitles
	if !settings.AutoUpgrade {
		return map[string]any{"skipped": "Automatic subtitle upgrades are disabled"}, nil
	}
	rows, err := s.db.Query(ctx, `SELECT id FROM library_items WHERE subtitle_upgrade = 1`)
	if err != nil {
		return nil, err
	}
	itemIDs := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			rows.Close()
			return nil, err
		}
		itemIDs = append(itemIDs, id)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	alreadyDownloaded, err := s.downloadsToday(ctx)
	if err != nil {
		return nil, err
	}
	maxDownloads := settings.BatchLimit
	remainingCap := settings.DailyDownloadLimit - alreadyDownloaded
	if remainingCap < 0 {
		remainingCap = 0
	}
	if remainingCap < maxDownloads {
		maxDownloads = remainingCap
	}
	searched, upgraded := 0, 0
	aborted := func() bool { return ctx.Err() != nil }
	for _, itemID := range itemIDs {
		if aborted() || upgraded >= maxDownloads {
			break
		}
		files, err := s.subtitleInventory.ListItem(ctx, itemID)
		if err != nil {
			return nil, err
		}
		for _, file := range files {
			for _, track := range file.Tracks {
				if aborted() || upgraded >= maxDownloads {
					break
				}
				if track.Kind != "external" || track.Origin != "provider" || track.ProviderID == nil || *track.ProviderID == "" ||
					track.Language == nil || *track.Language == "" {
					continue
				}
				requirement := subtitles.SubtitleLanguageRequirement{
					Language: *track.Language, Forced: "any", HearingImpaired: "any",
				}
				for _, entry := range file.Profile.Languages {
					if entry.Language == *track.Language {
						requirement = entry
						break
					}
				}
				searchOpts := subtitleSearchOptions(file.Target, *track.Language)
				searchOpts.ProviderID = track.ProviderID
				found, err := s.subtitleSvc.Search(ctx, searchOpts)
				if err != nil {
					return nil, err
				}
				searched++
				ranked := subtitles.ScoreSubtitleResults(found, subtitles.ScoreOptions{
					MediaName: file.Target.MediaPath, Forced: requirement.Forced, HearingImpaired: requirement.HearingImpaired,
				})
				var best *subtitles.SubtitleSearchResult
				for i := range ranked {
					if subtitleEligible(ranked[i], requirement) {
						best = &ranked[i]
						break
					}
				}
				if best == nil || best.Score == nil || *best.Score < settings.UpgradeMinScore {
					continue
				}
				trackScore := 0.0
				if track.Score != nil {
					trackScore = *track.Score
				}
				if *best.Score <= trackScore+10 {
					continue
				}
				if _, downloadErr := s.performSubtitleDownload(ctx, file.Target, *best, true, jobID); downloadErr != nil {
					if subtitleQuotaExhausted(downloadErr) {
						return map[string]any{"searched": searched, "upgraded": upgraded, "quotaExhausted": true}, nil
					}
					continue
				}
				upgraded++
			}
		}
	}
	return map[string]any{"searched": searched, "upgraded": upgraded}, nil
}

func decodeSubtitlePayloadStruct(value any, target any) error {
	encoded, err := json.Marshal(value)
	if err != nil {
		return err
	}
	return json.Unmarshal(encoded, target)
}

func (s *Server) handleSubtitleInventoryJobDefinition(ctx *jobs.JobContext) (any, error) {
	payload := payloadMap(ctx)
	idsList := []string{}
	if mediaFileID := payloadString(payload, "mediaFileId"); mediaFileID != "" {
		idsList = []string{mediaFileID}
	} else {
		itemID := payloadString(payload, "itemId")
		query := `SELECT id FROM media_files WHERE status = 'ok' AND item_id IS NOT NULL`
		args := []any{}
		if itemID != "" {
			query += ` AND item_id = ?`
			args = append(args, itemID)
		}
		rows, err := s.db.Query(ctx.Ctx, query, args...)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var id string
			if err := rows.Scan(&id); err != nil {
				rows.Close()
				return nil, err
			}
			idsList = append(idsList, id)
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return nil, err
		}
		rows.Close()
	}
	for _, id := range idsList {
		if ctx.Ctx.Err() != nil {
			break
		}
		if err := s.subtitleInventory.RefreshMediaFile(ctx.Ctx, id); err != nil {
			return nil, err
		}
	}
	return map[string]any{"refreshed": len(idsList)}, nil
}

func (s *Server) handleSubtitleDownloadJobDefinition(ctx *jobs.JobContext) (any, error) {
	payload := payloadMap(ctx)
	var target subtitles.SubtitleTarget
	if err := decodeSubtitlePayloadStruct(payload["target"], &target); err != nil {
		return nil, err
	}
	var result subtitles.SubtitleSearchResult
	if err := decodeSubtitlePayloadStruct(payload["result"], &result); err != nil {
		return nil, err
	}
	return s.performSubtitleDownload(ctx.Ctx, target, result, payloadBool(payload, "replace"), ctx.JobID)
}

func (s *Server) handleSubtitleWantedJobDefinition(ctx *jobs.JobContext) (any, error) {
	payload := payloadMap(ctx)
	if ctx.Payload == nil {
		payload = nil
	}
	return s.runSubtitleWanted(ctx.Ctx, payload, ctx.JobID)
}

func (s *Server) handleSubtitleUpgradesJobDefinition(ctx *jobs.JobContext) (any, error) {
	return s.runSubtitleUpgrades(ctx.Ctx, ctx.JobID)
}
