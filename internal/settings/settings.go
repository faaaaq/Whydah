// Package settings mirrors the JSON key/value SettingsStore used by the Node
// core. Only the auth/setup fields needed by the current Go vertical slice are
// strongly typed; unknown keys are preserved when updating.
package settings

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/db"
)

func nowMillis() int64 { return time.Now().UnixMilli() }

// Auth holds the auth section of the settings object.
type Auth struct {
	SessionIdleMinutes  int
	SessionAbsoluteDays int
	RequireAuth         bool
}

// MetadataTTL holds the metadata cache TTLs (minutes).
type MetadataTTL struct {
	Search   int
	Item     int
	Trending int
	Artwork  int
}

// Metadata holds the metadata settings section.
type Metadata struct {
	CacheTTLMinutes           MetadataTTL
	CircuitBreakerThreshold   int
	CircuitBreakerCooldownSec int
}

// RequestLists holds the request list settings section.
type RequestLists struct {
	TraktClientID string
}

// Library holds the library settings section.
type Library struct {
	ImportMonitoring    string
	MinimumAvailability string
}

// Scanning holds the scanning settings section.
type Scanning struct {
	VideoExtensions    []string
	DiscoveryBatchSize int
	FollowSymlinks     bool
}

// MkvCleaner holds the MKV title cleaner settings.
type MkvCleaner struct {
	PurgeTitlesOnImport bool
	PurgeTrackTitles    bool
}

// Retention holds data retention settings.
type Retention struct {
	ActivityDays         int
	ReleaseDecisionsDays int
	AnnouncementsDays    int
	FileHistoryDays      int
}

// Jobs holds job runner settings.
type Jobs struct {
	WorkerCount          int
	HistoryRetentionDays int
	ResourceLimits       map[string]int
}

// Anime holds the anime acquisition settings section.
type Anime struct {
	AudioPolicy          string
	AllowUnverifiedAudio bool
}

// Downloads holds the downloads settings section.
type Downloads struct {
	Category string
}

// Subtitles holds the subtitles settings section.
type Subtitles struct {
	DefaultProfileID   string
	AutoDownload       bool
	AutoUpgrade        bool
	BatchLimit         int
	DailyDownloadLimit int
	SearchCacheMinutes int
	UpgradeMinScore    float64
}

// Music holds the music settings section (settingsSchema.music).
type Music struct {
	AllowLossless         bool     `json:"allowLossless"`
	MinBitrate            int      `json:"minBitrate"`
	PreferredFormats      []string `json:"preferredFormats"`
	DownloadProfile       string   `json:"downloadProfile"`
	StreamingQuality      string   `json:"streamingQuality"`
	OriginalRetention     string   `json:"originalRetention"`
	FallbackPolicy        string   `json:"fallbackPolicy"`
	TranscodingEnabled    bool     `json:"transcodingEnabled"`
	CacheLimitMb          int      `json:"cacheLimitMb"`
	MaxConversions        int      `json:"maxConversions"`
	DownloadSource        string   `json:"downloadSource"`
	TidalQuality          string   `json:"tidalQuality"`
	DefaultRoot           string   `json:"defaultRoot"`
	ScheduleEnabled       bool     `json:"scheduleEnabled"`
	ScheduleIntervalHours int      `json:"scheduleIntervalHours"`
	ScheduleMode          string   `json:"scheduleMode"`
	MonitorEnabled        bool     `json:"monitorEnabled"`
	MonitorIntervalHours  int      `json:"monitorIntervalHours"`
}

// Settings is the parsed subset of settings needed by the Go server.
type Settings struct {
	FirstRunComplete bool
	Modules          map[string]bool
	Auth             Auth
	Metadata         Metadata
	RequestLists     RequestLists
	Library          Library
	Scanning         Scanning
	Anime            Anime
	Downloads        Downloads
	MkvCleaner       MkvCleaner
	Retention        Retention
	Jobs             Jobs
	Subtitles        Subtitles
	Music            Music
}

// Store reads and updates the settings table.
type Store struct {
	db    *db.Raw
	mu    sync.Mutex
	cache *Settings
}

// NewStore creates a settings store backed by db.
func NewStore(raw *db.Raw) *Store { return &Store{db: raw} }

// Load returns settings, using the cache unless force is true.
func (s *Store) Load(ctx context.Context, force bool) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.cache != nil && !force {
		return *s.cache, nil
	}
	raw, err := s.loadRaw(ctx)
	if err != nil {
		return Settings{}, err
	}
	parsed, err := parse(raw)
	if err != nil {
		return Settings{}, err
	}
	s.cache = &parsed
	return parsed, nil
}

// Update deep-merges patch into the stored settings and persists the result.
func (s *Store) Update(ctx context.Context, patch map[string]any) (Settings, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	raw, err := s.loadRaw(ctx)
	if err != nil {
		return Settings{}, err
	}
	merged := deepMerge(raw, patch)
	parsed, err := parse(merged)
	if err != nil {
		return Settings{}, err
	}
	err = s.db.Tx(ctx, func(tx *db.Raw) error {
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
	if err != nil {
		return Settings{}, err
	}
	s.cache = &parsed
	return parsed, nil
}

func (s *Store) loadRaw(ctx context.Context) (map[string]any, error) {
	rows, err := s.db.Query(ctx, `SELECT key, value FROM settings`)
	if err != nil {
		return nil, fmt.Errorf("settings: load: %w", err)
	}
	defer rows.Close()
	out := map[string]any{}
	for rows.Next() {
		var key, value string
		if err := rows.Scan(&key, &value); err != nil {
			return nil, fmt.Errorf("settings: scan: %w", err)
		}
		var parsed any
		if err := json.Unmarshal([]byte(value), &parsed); err != nil {
			continue
		}
		out[key] = parsed
	}
	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("settings: rows: %w", err)
	}
	return out, nil
}

func parse(raw map[string]any) (Settings, error) {
	out := Settings{
		Modules: map[string]bool{},
		Auth: Auth{
			SessionIdleMinutes:  60 * 24 * 7,
			SessionAbsoluteDays: 30,
			RequireAuth:         true,
		},
		Metadata: Metadata{
			CacheTTLMinutes:           MetadataTTL{Search: 60, Item: 10080, Trending: 360, Artwork: 43200},
			CircuitBreakerThreshold:   5,
			CircuitBreakerCooldownSec: 120,
		},
		Library: Library{
			ImportMonitoring:    "airing",
			MinimumAvailability: "released",
		},
		Scanning: Scanning{
			VideoExtensions:    []string{".mkv", ".mp4", ".avi", ".m4v", ".mov", ".ts", ".m2ts", ".webm", ".wmv"},
			DiscoveryBatchSize: 500,
			FollowSymlinks:     false,
		},
		MkvCleaner: MkvCleaner{PurgeTitlesOnImport: true, PurgeTrackTitles: false},
		Retention: Retention{
			ActivityDays: 90, ReleaseDecisionsDays: 180, AnnouncementsDays: 30, FileHistoryDays: 180,
		},
		Jobs: Jobs{
			WorkerCount: 4, HistoryRetentionDays: 30,
			ResourceLimits: map[string]int{"ffprobe": 1, "metadata": 4, "disk_io": 2, "network": 6},
		},
		Anime: Anime{
			AudioPolicy:          "any",
			AllowUnverifiedAudio: false,
		},
		Downloads: Downloads{Category: "whydah"},
		Subtitles: Subtitles{
			DefaultProfileID:   "default-english",
			AutoDownload:       false,
			AutoUpgrade:        false,
			BatchLimit:         5,
			DailyDownloadLimit: 5,
			SearchCacheMinutes: 15,
			UpgradeMinScore:    70,
		},
		Music: Music{
			AllowLossless:         true,
			MinBitrate:            0,
			PreferredFormats:      []string{"FLAC", "ALAC", "MP3"},
			DownloadProfile:       "original",
			StreamingQuality:      "balanced",
			OriginalRetention:     "keep",
			FallbackPolicy:        "best",
			TranscodingEnabled:    true,
			CacheLimitMb:          512,
			MaxConversions:        2,
			DownloadSource:        "automatic",
			TidalQuality:          "HI_RES_LOSSLESS",
			DefaultRoot:           "Music",
			ScheduleEnabled:       false,
			ScheduleIntervalHours: 24,
			ScheduleMode:          "search",
			MonitorEnabled:        false,
			MonitorIntervalHours:  24,
		},
	}
	if value, ok := raw["firstRunComplete"]; ok {
		b, ok := value.(bool)
		if !ok {
			return Settings{}, errors.New("settings: firstRunComplete must be boolean")
		}
		out.FirstRunComplete = b
	}
	if value, ok := raw["modules"]; ok {
		mods, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: modules must be an object")
		}
		for key, v := range mods {
			b, ok := v.(bool)
			if !ok {
				return Settings{}, fmt.Errorf("settings: modules.%s must be boolean", key)
			}
			out.Modules[key] = b
		}
	}
	if value, ok := raw["auth"]; ok {
		auth, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: auth must be an object")
		}
		for key, v := range auth {
			switch key {
			case "sessionIdleMinutes":
				number, ok := intValue(v)
				if !ok {
					return Settings{}, errors.New("settings: auth.sessionIdleMinutes must be integer")
				}
				out.Auth.SessionIdleMinutes = number
			case "sessionAbsoluteDays":
				number, ok := intValue(v)
				if !ok {
					return Settings{}, errors.New("settings: auth.sessionAbsoluteDays must be integer")
				}
				out.Auth.SessionAbsoluteDays = number
			case "requireAuth":
				b, ok := v.(bool)
				if !ok {
					return Settings{}, errors.New("settings: auth.requireAuth must be boolean")
				}
				out.Auth.RequireAuth = b
			}
		}
	}
	if value, ok := raw["metadata"]; ok {
		meta, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: metadata must be an object")
		}
		if ttlRaw, ok := meta["cacheTtlMinutes"]; ok {
			ttl, ok := stringAnyMap(ttlRaw)
			if !ok {
				return Settings{}, errors.New("settings: metadata.cacheTtlMinutes must be an object")
			}
			for key, v := range ttl {
				number, ok := intValue(v)
				if !ok {
					return Settings{}, fmt.Errorf("settings: metadata.cacheTtlMinutes.%s must be integer", key)
				}
				switch key {
				case "search":
					out.Metadata.CacheTTLMinutes.Search = number
				case "item":
					out.Metadata.CacheTTLMinutes.Item = number
				case "trending":
					out.Metadata.CacheTTLMinutes.Trending = number
				case "artwork":
					out.Metadata.CacheTTLMinutes.Artwork = number
				}
			}
		}
		if v, ok := meta["circuitBreakerThreshold"]; ok {
			number, ok := intValue(v)
			if !ok {
				return Settings{}, errors.New("settings: metadata.circuitBreakerThreshold must be integer")
			}
			out.Metadata.CircuitBreakerThreshold = number
		}
		if v, ok := meta["circuitBreakerCooldownSec"]; ok {
			number, ok := intValue(v)
			if !ok {
				return Settings{}, errors.New("settings: metadata.circuitBreakerCooldownSec must be integer")
			}
			out.Metadata.CircuitBreakerCooldownSec = number
		}
	}
	if value, ok := raw["requestLists"]; ok {
		lists, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: requestLists must be an object")
		}
		if v, ok := lists["traktClientId"]; ok {
			str, ok := v.(string)
			if !ok {
				return Settings{}, errors.New("settings: requestLists.traktClientId must be string")
			}
			out.RequestLists.TraktClientID = str
		}
	}
	if value, ok := raw["anime"]; ok {
		anime, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: anime must be an object")
		}
		if v, ok := anime["audioPolicy"]; ok {
			str, ok := v.(string)
			if !ok {
				return Settings{}, errors.New("settings: anime.audioPolicy must be string")
			}
			out.Anime.AudioPolicy = str
		}
		if v, ok := anime["allowUnverifiedAudio"]; ok {
			b, ok := v.(bool)
			if !ok {
				return Settings{}, errors.New("settings: anime.allowUnverifiedAudio must be boolean")
			}
			out.Anime.AllowUnverifiedAudio = b
		}
	}
	if value, ok := raw["downloads"]; ok {
		downloads, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: downloads must be an object")
		}
		if v, ok := downloads["category"]; ok {
			str, ok := v.(string)
			if !ok {
				return Settings{}, errors.New("settings: downloads.category must be string")
			}
			out.Downloads.Category = str
		}
	}
	if value, ok := raw["subtitles"]; ok {
		subtitles, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: subtitles must be an object")
		}
		if v, ok := subtitles["defaultProfileId"]; ok {
			str, ok := v.(string)
			if !ok {
				return Settings{}, errors.New("settings: subtitles.defaultProfileId must be string")
			}
			out.Subtitles.DefaultProfileID = str
		}
		if v, ok := subtitles["autoDownload"]; ok {
			b, ok := v.(bool)
			if !ok {
				return Settings{}, errors.New("settings: subtitles.autoDownload must be boolean")
			}
			out.Subtitles.AutoDownload = b
		}
		if v, ok := subtitles["autoUpgrade"]; ok {
			b, ok := v.(bool)
			if !ok {
				return Settings{}, errors.New("settings: subtitles.autoUpgrade must be boolean")
			}
			out.Subtitles.AutoUpgrade = b
		}
		if v, ok := subtitles["batchLimit"]; ok {
			number, ok := intValue(v)
			if !ok {
				return Settings{}, errors.New("settings: subtitles.batchLimit must be integer")
			}
			out.Subtitles.BatchLimit = number
		}
		if v, ok := subtitles["dailyDownloadLimit"]; ok {
			number, ok := intValue(v)
			if !ok {
				return Settings{}, errors.New("settings: subtitles.dailyDownloadLimit must be integer")
			}
			out.Subtitles.DailyDownloadLimit = number
		}
		if v, ok := subtitles["searchCacheMinutes"]; ok {
			number, ok := intValue(v)
			if !ok {
				return Settings{}, errors.New("settings: subtitles.searchCacheMinutes must be integer")
			}
			out.Subtitles.SearchCacheMinutes = number
		}
		if v, ok := subtitles["upgradeMinScore"]; ok {
			number, ok := floatValue(v)
			if !ok {
				return Settings{}, errors.New("settings: subtitles.upgradeMinScore must be number")
			}
			out.Subtitles.UpgradeMinScore = number
		}
	}
	if value, ok := raw["music"]; ok {
		music, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: music must be an object")
		}
		for key, v := range music {
			switch key {
			case "allowLossless":
				b, ok := v.(bool)
				if !ok {
					return Settings{}, errors.New("settings: music.allowLossless must be boolean")
				}
				out.Music.AllowLossless = b
			case "minBitrate":
				number, ok := intValue(v)
				if !ok {
					return Settings{}, errors.New("settings: music.minBitrate must be integer")
				}
				out.Music.MinBitrate = number
			case "preferredFormats":
				list, ok := v.([]any)
				if !ok {
					if typed, okList := v.([]string); okList {
						out.Music.PreferredFormats = append([]string{}, typed...)
					} else {
						return Settings{}, errors.New("settings: music.preferredFormats must be an array")
					}
				} else {
					formats := make([]string, 0, len(list))
					for _, item := range list {
						str, ok := item.(string)
						if !ok {
							return Settings{}, errors.New("settings: music.preferredFormats must contain strings")
						}
						formats = append(formats, str)
					}
					out.Music.PreferredFormats = formats
				}
			case "downloadProfile":
				str, ok := v.(string)
				if !ok {
					return Settings{}, errors.New("settings: music.downloadProfile must be string")
				}
				out.Music.DownloadProfile = str
			case "streamingQuality":
				str, ok := v.(string)
				if !ok {
					return Settings{}, errors.New("settings: music.streamingQuality must be string")
				}
				out.Music.StreamingQuality = str
			case "originalRetention":
				str, ok := v.(string)
				if !ok {
					return Settings{}, errors.New("settings: music.originalRetention must be string")
				}
				out.Music.OriginalRetention = str
			case "fallbackPolicy":
				str, ok := v.(string)
				if !ok {
					return Settings{}, errors.New("settings: music.fallbackPolicy must be string")
				}
				out.Music.FallbackPolicy = str
			case "transcodingEnabled":
				b, ok := v.(bool)
				if !ok {
					return Settings{}, errors.New("settings: music.transcodingEnabled must be boolean")
				}
				out.Music.TranscodingEnabled = b
			case "cacheLimitMb":
				number, ok := intValue(v)
				if !ok {
					return Settings{}, errors.New("settings: music.cacheLimitMb must be integer")
				}
				out.Music.CacheLimitMb = number
			case "maxConversions":
				number, ok := intValue(v)
				if !ok {
					return Settings{}, errors.New("settings: music.maxConversions must be integer")
				}
				out.Music.MaxConversions = number
			case "downloadSource":
				str, ok := v.(string)
				if !ok {
					return Settings{}, errors.New("settings: music.downloadSource must be string")
				}
				out.Music.DownloadSource = str
			case "tidalQuality":
				str, ok := v.(string)
				if !ok {
					return Settings{}, errors.New("settings: music.tidalQuality must be string")
				}
				out.Music.TidalQuality = str
			case "defaultRoot":
				str, ok := v.(string)
				if !ok {
					return Settings{}, errors.New("settings: music.defaultRoot must be string")
				}
				out.Music.DefaultRoot = str
			case "scheduleEnabled":
				b, ok := v.(bool)
				if !ok {
					return Settings{}, errors.New("settings: music.scheduleEnabled must be boolean")
				}
				out.Music.ScheduleEnabled = b
			case "scheduleIntervalHours":
				number, ok := intValue(v)
				if !ok {
					return Settings{}, errors.New("settings: music.scheduleIntervalHours must be integer")
				}
				out.Music.ScheduleIntervalHours = number
			case "scheduleMode":
				str, ok := v.(string)
				if !ok {
					return Settings{}, errors.New("settings: music.scheduleMode must be string")
				}
				out.Music.ScheduleMode = str
			case "monitorEnabled":
				b, ok := v.(bool)
				if !ok {
					return Settings{}, errors.New("settings: music.monitorEnabled must be boolean")
				}
				out.Music.MonitorEnabled = b
			case "monitorIntervalHours":
				number, ok := intValue(v)
				if !ok {
					return Settings{}, errors.New("settings: music.monitorIntervalHours must be integer")
				}
				out.Music.MonitorIntervalHours = number
			}
		}
	}
	if value, ok := raw["library"]; ok {
		library, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: library must be an object")
		}
		if v, ok := library["importMonitoring"]; ok {
			str, ok := v.(string)
			if !ok {
				return Settings{}, errors.New("settings: library.importMonitoring must be string")
			}
			out.Library.ImportMonitoring = str
		}
		if v, ok := library["minimumAvailability"]; ok {
			str, ok := v.(string)
			if !ok {
				return Settings{}, errors.New("settings: library.minimumAvailability must be string")
			}
			out.Library.MinimumAvailability = str
		}
	}
	if value, ok := raw["mkvCleaner"]; ok {
		cleaner, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: mkvCleaner must be an object")
		}
		if v, ok := cleaner["purgeTitlesOnImport"]; ok {
			b, ok := v.(bool)
			if !ok {
				return Settings{}, errors.New("settings: mkvCleaner.purgeTitlesOnImport must be boolean")
			}
			out.MkvCleaner.PurgeTitlesOnImport = b
		}
		if v, ok := cleaner["purgeTrackTitles"]; ok {
			b, ok := v.(bool)
			if !ok {
				return Settings{}, errors.New("settings: mkvCleaner.purgeTrackTitles must be boolean")
			}
			out.MkvCleaner.PurgeTrackTitles = b
		}
	}
	if value, ok := raw["retention"]; ok {
		retention, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: retention must be an object")
		}
		for key, target := range map[string]*int{
			"activityDays": &out.Retention.ActivityDays, "releaseDecisionsDays": &out.Retention.ReleaseDecisionsDays,
			"announcementsDays": &out.Retention.AnnouncementsDays, "fileHistoryDays": &out.Retention.FileHistoryDays,
		} {
			if v, ok := retention[key]; ok {
				number, ok := intValue(v)
				if !ok {
					return Settings{}, fmt.Errorf("settings: retention.%s must be integer", key)
				}
				*target = number
			}
		}
	}
	if value, ok := raw["jobs"]; ok {
		jobsRaw, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: jobs must be an object")
		}
		if v, ok := jobsRaw["workerCount"]; ok {
			number, ok := intValue(v)
			if !ok {
				return Settings{}, errors.New("settings: jobs.workerCount must be integer")
			}
			out.Jobs.WorkerCount = number
		}
		if v, ok := jobsRaw["historyRetentionDays"]; ok {
			number, ok := intValue(v)
			if !ok {
				return Settings{}, errors.New("settings: jobs.historyRetentionDays must be integer")
			}
			out.Jobs.HistoryRetentionDays = number
		}
		if limitsRaw, ok := jobsRaw["resourceLimits"]; ok {
			limits, ok := stringAnyMap(limitsRaw)
			if !ok {
				return Settings{}, errors.New("settings: jobs.resourceLimits must be an object")
			}
			for key, v := range limits {
				number, ok := intValue(v)
				if !ok {
					return Settings{}, fmt.Errorf("settings: jobs.resourceLimits.%s must be integer", key)
				}
				out.Jobs.ResourceLimits[key] = number
			}
		}
	}
	if value, ok := raw["scanning"]; ok {
		scanning, ok := stringAnyMap(value)
		if !ok {
			return Settings{}, errors.New("settings: scanning must be an object")
		}
		if v, ok := scanning["videoExtensions"]; ok {
			list, ok := v.([]any)
			if !ok {
				if typed, okList := v.([]string); okList {
					out.Scanning.VideoExtensions = append([]string{}, typed...)
				} else {
					return Settings{}, errors.New("settings: scanning.videoExtensions must be an array")
				}
			} else {
				extensions := make([]string, 0, len(list))
				for _, item := range list {
					str, ok := item.(string)
					if !ok {
						return Settings{}, errors.New("settings: scanning.videoExtensions must contain strings")
					}
					extensions = append(extensions, str)
				}
				out.Scanning.VideoExtensions = extensions
			}
		}
		if v, ok := scanning["discoveryBatchSize"]; ok {
			number, ok := intValue(v)
			if !ok {
				return Settings{}, errors.New("settings: scanning.discoveryBatchSize must be integer")
			}
			out.Scanning.DiscoveryBatchSize = number
		}
		if v, ok := scanning["followSymlinks"]; ok {
			b, ok := v.(bool)
			if !ok {
				return Settings{}, errors.New("settings: scanning.followSymlinks must be boolean")
			}
			out.Scanning.FollowSymlinks = b
		}
	}
	return out, nil
}

func stringAnyMap(v any) (map[string]any, bool) {
	switch typed := v.(type) {
	case map[string]any:
		return typed, true
	case map[string]bool:
		out := make(map[string]any, len(typed))
		for key, value := range typed {
			out[key] = value
		}
		return out, true
	default:
		return nil, false
	}
}

func intValue(v any) (int, bool) {
	switch n := v.(type) {
	case float64:
		if n != float64(int(n)) {
			return 0, false
		}
		return int(n), true
	case int:
		return n, true
	case int64:
		return int(n), true
	case json.Number:
		parsed, err := n.Int64()
		if err != nil {
			return 0, false
		}
		return int(parsed), true
	default:
		return 0, false
	}
}

func floatValue(v any) (float64, bool) {
	switch n := v.(type) {
	case float64:
		return n, true
	case int:
		return float64(n), true
	case int64:
		return float64(n), true
	case json.Number:
		parsed, err := n.Float64()
		if err != nil {
			return 0, false
		}
		return parsed, true
	default:
		return 0, false
	}
}

func deepMerge(base, patch map[string]any) map[string]any {
	out := make(map[string]any, len(base)+len(patch))
	for key, value := range base {
		out[key] = value
	}
	for key, value := range patch {
		if patchMap, ok := value.(map[string]any); ok {
			if baseMap, ok := out[key].(map[string]any); ok {
				out[key] = deepMerge(baseMap, patchMap)
				continue
			}
		}
		out[key] = value
	}
	return out
}
