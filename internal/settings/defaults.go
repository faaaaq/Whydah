package settings

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/faaaaq/whydah/internal/db"
)

// Defaults returns the full settings schema defaults from
// packages/core/src/lib/settings.ts (settingsSchema).
func Defaults() map[string]any {
	return map[string]any{
		"instanceName":     "Whydah",
		"theme":            "dark",
		"dateFormat":       "iso",
		"firstRunComplete": false,
		"modules":          map[string]any{},
		"mediaAnalysis": map[string]any{
			"enabled": true, "concurrency": 1, "timeoutMs": 60000,
			"analyzeOnImport": true, "reanalysisPolicy": "on_change",
			"allowUnverifiedAudio": false, "cacheRetentionDays": 180,
		},
		"scanning": map[string]any{
			"reconciliationIntervalMin": 360, "discoveryBatchSize": 500,
			"followSymlinks":  false,
			"videoExtensions": []any{".mkv", ".mp4", ".avi", ".m4v", ".mov", ".ts", ".m2ts", ".webm", ".wmv"},
		},
		"library": map[string]any{
			"importMonitoring": "airing", "minimumAvailability": "released",
		},
		"anime": map[string]any{
			"audioPolicy": "any", "allowUnverifiedAudio": false,
		},
		"metadata": map[string]any{
			"cacheTtlMinutes": map[string]any{
				"search": 60, "item": 10080, "trending": 360, "artwork": 43200,
			},
			"circuitBreakerThreshold": 5, "circuitBreakerCooldownSec": 120,
		},
		"mkvCleaner": map[string]any{
			"purgeTitlesOnImport": true, "purgeTrackTitles": false,
		},
		"requestLists": map[string]any{
			"traktClientId": "",
		},
		"subtitles": map[string]any{
			"defaultProfileId": "default-english", "autoDownload": false,
			"autoUpgrade": false, "batchLimit": 5, "dailyDownloadLimit": 5,
			"searchCacheMinutes": 15, "upgradeMinScore": 70,
		},
		"music": map[string]any{
			"allowLossless": true, "minBitrate": 0,
			"preferredFormats":      []any{"FLAC", "ALAC", "MP3"},
			"downloadProfile":       "original",
			"streamingQuality":      "balanced",
			"originalRetention":     "keep",
			"fallbackPolicy":        "best",
			"transcodingEnabled":    true,
			"cacheLimitMb":          512,
			"maxConversions":        2,
			"downloadSource":        "automatic",
			"tidalQuality":          "HI_RES_LOSSLESS",
			"defaultRoot":           "Music",
			"scheduleEnabled":       false,
			"scheduleIntervalHours": 24,
			"scheduleMode":          "search",
			"monitorEnabled":        false,
			"monitorIntervalHours":  24,
		},
		"transcode": map[string]any{
			"concurrency": 1,
		},
		"jobs": map[string]any{
			"workerCount": 4,
			"resourceLimits": map[string]any{
				"ffprobe": 1, "metadata": 4, "disk_io": 2, "network": 6,
			},
			"historyRetentionDays": 30,
		},
		"retention": map[string]any{
			"activityDays": 90, "releaseDecisionsDays": 180,
			"announcementsDays": 30, "fileHistoryDays": 180,
		},
		"auth": map[string]any{
			"sessionIdleMinutes": 60 * 24 * 7, "sessionAbsoluteDays": 30, "requireAuth": true,
		},
		"seeding": map[string]any{
			"publicTrackerAction": "pause", "pausePublicOnComplete": true, "checkIntervalSec": 60,
		},
		"downloads": map[string]any{
			"completionPollSeconds": 15, "maxImportRetries": 3, "category": "whydah",
		},
		"network": map[string]any{
			"allowPrivateUrls": true,
		},
		"discovery": map[string]any{
			"enabled": true, "region": "US", "language": "en-US",
		},
		"backups": map[string]any{
			"enabled": false, "intervalHours": 24, "retention": 7,
		},
	}
}

// filterToSchema drops keys not present in the defaults template (recursively
// for nested objects), mirroring zod object stripping. Record fields
// (modules, jobs.resourceLimits) keep arbitrary keys.
func filterToSchema(value any, template any) any {
	valueMap, valueIsMap := value.(map[string]any)
	templateMap, templateIsMap := template.(map[string]any)
	if !valueIsMap || !templateIsMap {
		return value
	}
	out := map[string]any{}
	for key, templateValue := range templateMap {
		if key == "modules" || key == "resourceLimits" {
			if v, ok := valueMap[key]; ok {
				out[key] = v
			} else {
				out[key] = templateValue
			}
			continue
		}
		if v, ok := valueMap[key]; ok {
			out[key] = filterToSchema(v, templateValue)
		} else {
			out[key] = templateValue
		}
	}
	return out
}

func normalizeNumber(value any) any {
	switch v := value.(type) {
	case json.Number:
		if i, err := v.Int64(); err == nil {
			return i
		}
		if f, err := v.Float64(); err == nil {
			return f
		}
		return v.String()
	case float64:
		if v == float64(int64(v)) {
			return int64(v)
		}
		return v
	default:
		return value
	}
}

func normalizeNumbers(value any) any {
	switch v := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			out[key] = normalizeNumbers(item)
		}
		return out
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			out[i] = normalizeNumbers(item)
		}
		return out
	default:
		return normalizeNumber(value)
	}
}

// Full returns the complete settings object (defaults deep-merged with stored
// values), matching SettingsStore.load().
func (s *Store) Full(ctx context.Context) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := s.loadRaw(ctx)
	if err != nil {
		return nil, err
	}
	defaults := Defaults()
	merged := deepMerge(defaults, raw)
	filtered, _ := filterToSchema(merged, defaults).(map[string]any)
	if filtered == nil {
		filtered = merged
	}
	normalized, _ := normalizeNumbers(filtered).(map[string]any)
	if normalized == nil {
		normalized = filtered
	}
	if _, err := parse(normalized); err != nil {
		return nil, err
	}
	// Keep typed parse in sync with the cache used by Load().
	if parsed, perr := parse(normalized); perr == nil {
		s.cache = &parsed
	}
	return normalized, nil
}

// UpdateFull deep-merges patch into stored settings, persists schema keys,
// and returns the complete settings object.
func (s *Store) UpdateFull(ctx context.Context, patch map[string]any) (map[string]any, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	defaults := Defaults()
	raw, err := s.loadRaw(ctx)
	if err != nil {
		return nil, err
	}
	merged := deepMerge(deepMerge(defaults, raw), patch)
	filtered, _ := filterToSchema(merged, defaults).(map[string]any)
	if filtered == nil {
		filtered = merged
	}
	normalized, _ := normalizeNumbers(filtered).(map[string]any)
	if normalized == nil {
		normalized = filtered
	}
	parsed, err := parse(normalized)
	if err != nil {
		return nil, fmt.Errorf("settings: %w", err)
	}
	if err := s.persist(ctx, normalized); err != nil {
		return nil, err
	}
	s.cache = &parsed
	return normalized, nil
}

func (s *Store) persist(ctx context.Context, merged map[string]any) error {
	return s.db.Tx(ctx, func(tx *db.Raw) error {
		now := nowMillis()
		for key, value := range merged {
			encoded, err := json.Marshal(value)
			if err != nil {
				return err
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
				 ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
				key, string(encoded), now,
			); err != nil {
				return err
			}
		}
		return nil
	})
}
