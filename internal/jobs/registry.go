package jobs

import (
	"crypto/sha1"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"sort"
	"strconv"
	"strings"
)

// Definition mirrors the job definitions registered by the Node job runner
// that affect queue-row creation (category/timeout/resources/dedupe key).
type Definition struct {
	Category    string
	MaxAttempts int
	TimeoutMs   int
	Resources   []string
	DedupeKey   func(payload map[string]any) *string
}

var definitions = map[string]Definition{
	"search.item": {
		Category: "user", TimeoutMs: 300_000,
		DedupeKey: func(payload map[string]any) *string {
			itemID := valueString(payload["itemId"])
			scope := optionalString(payload, "scope", "auto")
			season := optionalString(payload, "season", "all")
			episode := optionalString(payload, "episode", "all")
			key := "search:" + itemID + ":" + scope + ":" + season + ":" + episode
			return &key
		},
	},
	"search.monitored": {
		Category: "user", TimeoutMs: 3_600_000,
		DedupeKey: func(payload map[string]any) *string {
			kinds := valueStrings(payload["kinds"])
			sort.Strings(kinds)
			joined := strings.Join(kinds, ",")
			if joined == "" {
				joined = "all"
			}
			key := "search.monitored:" + joined
			return &key
		},
	},
	"media.analyze": {
		Category: "high", TimeoutMs: 120_000, Resources: []string{"ffprobe"},
		DedupeKey: func(payload map[string]any) *string {
			key := "analyze:" + valueString(payload["path"])
			return &key
		},
	},
	"media.clean_titles": {
		Category: "normal", TimeoutMs: 6 * 3_600_000, Resources: []string{"disk_io"},
		DedupeKey: func(payload map[string]any) *string {
			paths := valueStrings(payload["paths"])
			if len(paths) == 0 {
				return nil
			}
			sort.Strings(paths)
			sum := sha1.Sum([]byte(strings.Join(paths, "\n")))
			key := "clean:" + hex.EncodeToString(sum[:])
			return &key
		},
	},
	"metadata.movie_release_dates": {
		Category: "normal", TimeoutMs: 3_600_000,
		DedupeKey: func(map[string]any) *string {
			key := "metadata.movie_release_dates"
			return &key
		},
	},
	"metadata.series_air_times": {
		Category: "normal", TimeoutMs: 3_600_000,
		DedupeKey: func(map[string]any) *string {
			key := "metadata.series_air_times"
			return &key
		},
	},
	"metadata.backfill_details": {
		Category: "normal", TimeoutMs: 6 * 3_600_000,
	},
	"metadata.external_ratings": {
		Category: "normal", TimeoutMs: 3 * 3_600_000,
	},
	"artwork.overlays": {
		Category: "user", TimeoutMs: 6 * 3_600_000,
	},
	"request_list.sync": {
		Category: "user", TimeoutMs: 1_800_000,
		DedupeKey: func(payload map[string]any) *string {
			key := valueString(payload["listId"])
			if key == "" {
				return nil
			}
			return &key
		},
	},
	"library.match_unmapped": {
		Category: "user", TimeoutMs: 15 * 60_000,
		DedupeKey: func(map[string]any) *string {
			key := "match-unmapped"
			return &key
		},
	},
	"library.sync": {
		Category: "user", TimeoutMs: 24 * 3_600_000,
		DedupeKey: func(payload map[string]any) *string {
			rootID := valueString(payload["rootFolderId"])
			key := "sync:" + rootID
			return &key
		},
	},
	"watch.state_sync": {
		Category: "normal", TimeoutMs: 10 * 60_000,
		DedupeKey: func(map[string]any) *string {
			key := "watch-state-sync"
			return &key
		},
	},
	"watch.sync": {
		Category: "normal", TimeoutMs: 30 * 60_000,
	},
	"subtitle.download": {
		Category: "user", TimeoutMs: 120_000,
		DedupeKey: func(payload map[string]any) *string {
			mediaFileID := ""
			if target, ok := payload["target"].(map[string]any); ok {
				mediaFileID = valueString(target["mediaFileId"])
			}
			selected := ""
			if result, ok := payload["result"].(map[string]any); ok {
				if value, exists := result["fileId"]; exists && value != nil {
					selected = valueString(value)
				} else {
					selected = valueString(result["id"])
				}
			}
			key := "subtitle:" + mediaFileID + ":" + selected
			return &key
		},
	},
	"subtitle.inventory": {
		Category: "maintenance", TimeoutMs: 15 * 60_000,
		DedupeKey: func(payload map[string]any) *string {
			key := "subtitle-inventory:" + nullishPayloadString(payload, "all", "mediaFileId", "itemId")
			return &key
		},
	},
	"subtitle.wanted": {
		Category: "normal", TimeoutMs: 30 * 60_000,
		DedupeKey: func(map[string]any) *string {
			key := "subtitle-wanted"
			return &key
		},
	},
	"subtitle.upgrades": {
		Category: "normal", TimeoutMs: 30 * 60_000,
		DedupeKey: func(map[string]any) *string {
			key := "subtitle-upgrades"
			return &key
		},
	},
	"scan.library": {
		Category: "user", TimeoutMs: 3_600_000,
		DedupeKey: func(payload map[string]any) *string {
			key := "scan:" + valueString(payload["rootFolderId"])
			return &key
		},
	},
	"import.manual": {
		Category: "normal", TimeoutMs: 6 * 3_600_000,
		DedupeKey: func(payload map[string]any) *string {
			key := "import.manual:" + valueString(payload["itemId"]) + ":" + valueString(payload["path"])
			return &key
		},
	},
	"system.backup": {
		Category: "user", TimeoutMs: 600_000,
		DedupeKey: func(map[string]any) *string {
			key := "system.backup"
			return &key
		},
	},
	"import_list.sync": {
		Category: "user", TimeoutMs: 1_800_000,
	},
	"transcode.item": {
		Category: "normal", MaxAttempts: 1, TimeoutMs: 7 * 24 * 3_600_000, Resources: []string{"transcode"},
		DedupeKey: func(payload map[string]any) *string {
			key := "transcode:item:" + valueString(payload["itemId"])
			return &key
		},
	},
}

func payloadObject(payload any) map[string]any {
	if payload == nil {
		return nil
	}
	if object, ok := payload.(map[string]any); ok {
		return object
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil
	}
	var out map[string]any
	if err := json.Unmarshal(encoded, &out); err != nil {
		return nil
	}
	return out
}

func valueString(value any) string {
	switch v := value.(type) {
	case nil:
		return ""
	case string:
		return v
	case int:
		return strconv.Itoa(v)
	case int64:
		return strconv.FormatInt(v, 10)
	case float64:
		return strconv.FormatFloat(v, 'f', -1, 64)
	case json.Number:
		return v.String()
	case bool:
		return strconv.FormatBool(v)
	default:
		return fmt.Sprint(v)
	}
}

func nullishPayloadString(payload map[string]any, fallback string, fields ...string) string {
	for _, field := range fields {
		if value, ok := payload[field]; ok && value != nil {
			return valueString(value)
		}
	}
	return fallback
}

func optionalString(payload map[string]any, field, fallback string) string {
	if payload == nil {
		return fallback
	}
	value, ok := payload[field]
	if !ok || value == nil {
		return fallback
	}
	return valueString(value)
}

func valueStrings(value any) []string {
	switch list := value.(type) {
	case []string:
		return append([]string{}, list...)
	case []any:
		out := make([]string, 0, len(list))
		for _, item := range list {
			if str, ok := item.(string); ok {
				out = append(out, str)
			}
		}
		return out
	default:
		return nil
	}
}
