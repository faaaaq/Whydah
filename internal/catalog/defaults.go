// Package catalog ports packages/core/src/catalog (ConfigService defaults and
// CRUD) plus seedDefaults used at container startup.
package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// QualityDefinition is one quality tier.
type QualityDefinition struct {
	ID        int    `json:"id"`
	Name      string `json:"name"`
	Rank      int    `json:"rank"`
	MinSizeMb int    `json:"minSizeMb"`
	MaxSizeMb int    `json:"maxSizeMb"`
}

// DefaultQualities mirrors DEFAULT_QUALITIES (definitions.ts).
var DefaultQualities = []QualityDefinition{
	{0, "Unknown", 0, 0, 0},
	{1, "SDTV", 1, 30, 1500},
	{2, "DVD", 2, 100, 3000},
	{3, "WEBRip-480p", 3, 100, 2500},
	{4, "HDTV-720p", 4, 300, 6000},
	{5, "WEBRip-720p", 5, 300, 8000},
	{6, "WEB-DL-720p", 6, 300, 10000},
	{7, "Bluray-720p", 7, 1000, 15000},
	{8, "HDTV-1080p", 8, 500, 12000},
	{9, "WEBRip-1080p", 9, 500, 20000},
	{10, "WEB-DL-1080p", 10, 500, 25000},
	{11, "Bluray-1080p", 11, 2000, 40000},
	{12, "Remux-1080p", 12, 8000, 120000},
	{13, "HDTV-2160p", 13, 2000, 40000},
	{14, "WEBRip-2160p", 14, 2000, 60000},
	{15, "WEB-DL-2160p", 15, 2000, 80000},
	{16, "Bluray-2160p", 16, 4000, 120000},
	{17, "Remux-2160p", 17, 15000, 300000},
}

// QualityProfile mirrors the Node QualityProfile view.
type QualityProfile struct {
	ID                 string         `json:"id"`
	Name               string         `json:"name"`
	Items              []int          `json:"items"`
	CutoffQualityID    *int           `json:"cutoffQualityId"`
	UpgradeAllowed     bool           `json:"upgradeAllowed"`
	MinSizeMb          *int           `json:"minSizeMb"`
	MaxSizeMb          *int           `json:"maxSizeMb"`
	CustomFormatScores map[string]int `json:"customFormatScores"`
}

// DefaultProfiles mirrors DEFAULT_PROFILES (profiles.ts).
var DefaultProfiles = []QualityProfile{
	{Name: "HD-1080p", Items: []int{9, 10, 11, 12, 8}, CutoffQualityID: intPtr(11), UpgradeAllowed: true, CustomFormatScores: map[string]int{}},
	{Name: "Ultra-HD", Items: []int{17, 16, 15, 14, 13, 12, 11, 10, 9}, CutoffQualityID: intPtr(16), UpgradeAllowed: true, CustomFormatScores: map[string]int{}},
	{Name: "Anime - Dual Audio 1080p", Items: []int{11, 10, 9, 12}, CutoffQualityID: intPtr(11), UpgradeAllowed: true, CustomFormatScores: map[string]int{}},
	{Name: "Any", Items: []int{}, CutoffQualityID: nil, UpgradeAllowed: false, CustomFormatScores: map[string]int{}},
}

func intPtr(v int) *int { return &v }

// CustomFormat mirrors the Node CustomFormat view.
type CustomFormat struct {
	ID           string          `json:"id"`
	Name         string          `json:"name"`
	IncludeWhen  json.RawMessage `json:"includeWhen"`
	ExcludeWhen  json.RawMessage `json:"excludeWhen"`
	ScoreDefault int             `json:"scoreDefault"`
}

type builtinFormat struct {
	key     string
	name    string
	score   int
	include string
	exclude string
}

// BuiltinCustomFormats mirrors BUILTIN_CUSTOM_FORMATS (customFormats.ts).
var BuiltinCustomFormats = []builtinFormat{
	{"dual-audio", "Dual Audio", 50, `{"kind":"dualAudio","expected":true}`, ""},
	{"english-dub", "English Dub", 40, `{"kind":"language","languages":["en"]}`, `{"kind":"dualAudio","expected":true}`},
	{"japanese-audio", "Japanese Audio", 0, `{"kind":"language","languages":["ja"]}`, ""},
	{"uncensored", "Uncensored", 25, `{"kind":"uncensored","expected":true}`, ""},
	{"x265", "HEVC / x265", 20, `{"kind":"videoCodec","values":["x265"]}`, ""},
	{"x264", "AVC / x264", 0, `{"kind":"videoCodec","values":["x264"]}`, ""},
	{"dolby-vision", "Dolby Vision", 30, `{"kind":"hdr","values":["dolby_vision"]}`, ""},
	{"hdr10", "HDR10", 20, `{"kind":"hdr","values":["hdr10","hdr10_plus"]}`, ""},
	{"atmos", "Atmos / TrueHD", 15, `{"kind":"audioCodec","values":["truehd"]}`, ""},
	{"multi-audio", "Multi Audio", 10, `{"kind":"multiAudio","expected":true}`, ""},
	{"remux", "Remux", 35, `{"kind":"source","values":["remux"]}`, ""},
	{"season-batch", "Season Pack", 5, `{"kind":"releaseTitle","pattern":"\\b(complete|batch|S\\d{2})\\b"}`, ""},
}

// SeedingPolicy mirrors SeedingPolicyDef.
type SeedingPolicy struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Enabled    bool            `json:"enabled"`
	AppliesTo  string          `json:"appliesTo"`
	Match      json.RawMessage `json:"match"`
	Conditions json.RawMessage `json:"conditions"`
	Action     string          `json:"action"`
	Priority   int             `json:"priority"`
}

var defaultSeedingPolicies = []SeedingPolicy{
	{Name: "Public trackers - pause on completion", Enabled: true, AppliesTo: "public", Action: "pause", Priority: 50},
	{Name: "Private trackers - ratio 2.0 OR 48h", Enabled: true, AppliesTo: "private", Conditions: json.RawMessage(`{"logic":"any","items":[{"metric":"ratio","value":2},{"metric":"time","value":48}]}`), Action: "pause", Priority: 20},
	{Name: "Private trackers - minimum 7 days", Enabled: false, AppliesTo: "private", Conditions: json.RawMessage(`{"logic":"all","items":[{"metric":"time","value":168}]}`), Action: "pause", Priority: 30},
}

// NamingPreset mirrors NAMING_PRESETS.
type NamingPreset struct {
	Preset           string `json:"preset"`
	Name             string `json:"name"`
	MovieFolder      string `json:"movieFolder"`
	MovieFile        string `json:"movieFile"`
	EditionSuffix    string `json:"editionSuffix"`
	SeriesFolder     string `json:"seriesFolder"`
	SeasonFolder     string `json:"seasonFolder"`
	EpisodeFile      string `json:"episodeFile"`
	MultiEpisodeFile string `json:"multiEpisodeFile"`
	SpecialsFolder   string `json:"specialsFolder"`
}

// NamingPresets mirrors NAMING_PRESETS (config.ts).
var NamingPresets = []NamingPreset{
	{
		Preset: "plex", Name: "Plex",
		MovieFolder:      "{Movie Title} ({Release Year}) {TmdbTag}",
		MovieFile:        "{Movie Title} ({Release Year})[ - {Edition}] - {Video Format}[ {Video Codec}][ {Audio Codec}]",
		EditionSuffix:    " - {Edition}",
		SeriesFolder:     "{Series Title} ({Release Year}) {TvdbTag}",
		SeasonFolder:     "Season {season}",
		EpisodeFile:      "{Series Title} - S{season:00}E{episode:00}[ - {Episode Title}] - {Video Format}",
		MultiEpisodeFile: "{Series Title} - S{season:00}E{episode:00}-E{episodeEnd:00}[ - {Episode Title}] - {Video Format}",
		SpecialsFolder:   "Specials",
	},
	{
		Preset: "jellyfin", Name: "Jellyfin",
		MovieFolder:      "{Movie Title} ({Release Year}) {TmdbTag}",
		MovieFile:        "{Movie Title} ({Release Year})[ - {Edition}] - {Video Format}[ {Video Codec}][ {Audio Codec}]",
		EditionSuffix:    " - {Edition}",
		SeriesFolder:     "{Series Title} ({Release Year}) {TvdbTag}",
		SeasonFolder:     "Season {season}",
		EpisodeFile:      "{Series Title} S{season:00}E{episode:00}[ - {Episode Title}] - {Video Format}",
		MultiEpisodeFile: "{Series Title} S{season:00}E{episode:00}-E{episodeEnd:00}[ - {Episode Title}] - {Video Format}",
		SpecialsFolder:   "Specials",
	},
	{
		Preset: "emby", Name: "Emby",
		MovieFolder:      "{Movie Title} ({Release Year}) {TmdbTag}",
		MovieFile:        "{Movie Title} ({Release Year})[ - {Edition}] - {Video Format}[ {Video Codec}][ {Audio Codec}]",
		EditionSuffix:    " - {Edition}",
		SeriesFolder:     "{Series Title} ({Release Year}) {TvdbTag}",
		SeasonFolder:     "Season {season}",
		EpisodeFile:      "{Series Title} S{season:00}E{episode:00}[ - {Episode Title}] - {Video Format}",
		MultiEpisodeFile: "{Series Title} S{season:00}E{episode:00}-E{episodeEnd:00}[ - {Episode Title}] - {Video Format}",
		SpecialsFolder:   "Specials",
	},
}

// Service is the ConfigService port.
type Service struct{ db *db.Raw }

// NewService creates a config service.
func NewService(raw *db.Raw) *Service { return &Service{db: raw} }

// SeedDefaults mirrors seedDefaults(): quality profiles/definitions, custom
// formats, seeding policies, metadata providers, naming configs. Tracker
// catalog seeding is deferred to the indexers slice.
func SeedDefaults(ctx context.Context, raw *db.Raw, enabledKinds []string) error {
	count := func(table string) (int64, error) {
		var n int64
		err := raw.QueryRow(ctx, `SELECT COUNT(*) AS n FROM `+table).Scan(&n)
		return n, err
	}
	// Quality profiles.
	n, err := count("quality_profiles")
	if err != nil {
		return err
	}
	if n == 0 {
		includeAnime := enabledKinds == nil || contains(enabledKinds, "anime")
		for _, p := range DefaultProfiles {
			if !includeAnime && strings.Contains(strings.ToLower(p.Name), "anime") {
				continue
			}
			if err := insertProfile(ctx, raw, p); err != nil {
				return err
			}
		}
	} else if contains(enabledKinds, "anime") {
		var existing string
		err := raw.QueryRow(ctx, `SELECT id FROM quality_profiles WHERE LOWER(name) LIKE '%anime%' LIMIT 1`).Scan(&existing)
		if errors.Is(err, sql.ErrNoRows) {
			for _, p := range DefaultProfiles {
				if strings.Contains(strings.ToLower(p.Name), "anime") {
					if err := insertProfile(ctx, raw, p); err != nil {
						return err
					}
				}
			}
		}
	}
	if n, err := count("custom_formats"); err != nil {
		return err
	} else if n == 0 {
		for _, f := range BuiltinCustomFormats {
			var exclude any
			if f.exclude != "" {
				exclude = f.exclude
			}
			if _, err := raw.Exec(ctx, `INSERT INTO custom_formats (id, name, include_when, exclude_when, score_default, builtin_key) VALUES (?, ?, ?, ?, ?, ?)`, ids.NewULID(), f.name, f.include, exclude, f.score, f.key); err != nil {
				return err
			}
		}
	}
	if n, err := count("quality_definitions"); err != nil {
		return err
	} else if n == 0 {
		for _, q := range DefaultQualities {
			if _, err := raw.Exec(ctx, `INSERT INTO quality_definitions (id, name, sort_order, min_size_mb, max_size_mb) VALUES (?, ?, ?, ?, ?)`, q.ID, q.Name, q.Rank, q.MinSizeMb, q.MaxSizeMb); err != nil {
				return err
			}
		}
	}
	if n, err := count("seeding_policies"); err != nil {
		return err
	} else if n == 0 {
		for _, p := range defaultSeedingPolicies {
			var match, conditions any
			if len(p.Match) > 0 {
				match = string(p.Match)
			}
			if len(p.Conditions) > 0 {
				conditions = string(p.Conditions)
			}
			if _, err := raw.Exec(ctx, `INSERT INTO seeding_policies (id, name, applies_to, match, conditions, action, priority, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`, ids.NewULID(), p.Name, p.AppliesTo, match, conditions, p.Action, p.Priority, boolInt(p.Enabled)); err != nil {
				return err
			}
		}
	}
	if n, err := count("metadata_providers"); err != nil {
		return err
	} else if n == 0 {
		for _, entry := range []struct {
			kind, name string
			priority   int
		}{{"tmdb", "TMDB", 10}, {"tvdb", "TheTVDB", 20}} {
			if _, err := raw.Exec(ctx, `INSERT INTO metadata_providers (id, kind, name, enabled, priority) VALUES (?, ?, ?, 1, ?)`, ids.NewULID(), entry.kind, entry.name, entry.priority); err != nil {
				return err
			}
		}
	}
	if n, err := count("tracker_catalog"); err != nil {
		return err
	} else if n == 0 {
		type trackerSeed struct {
			slug, name, kind, website, description, authKind, invitation, baseURL string
		}
		seeds := []trackerSeed{
			{"nyaa", "Nyaa.si", "public", "https://nyaa.si", "Anime tracker with native support in Whydah: HTML search (seeders and sizes included) plus the RSS feed for announcements. No account required.", "", "", "https://nyaa.si"},
			{"iptorrents", "IPTorrents", "private", "https://iptorrents.com", "Private general tracker with native support: Whydah signs in with your account, searches the torrent list, fetches .torrent files with your session, and can poll your personal RSS feed for announcements.", "cookie", "invitation only", "https://iptorrents.com"},
			{"yts", "YTS", "public", "https://yts.mx", "Public movie-only tracker with a Torznab feed.", "api_key", "", "https://yts.mx/api/v2/torznab"},
			{"thepiratebay", "The Pirate Bay", "public", "https://thepiratebay.org", "Long-running public index. Use a public Torznab proxy to expose it.", "api_key", "", ""},
			{"eztv", "EZTV", "public", "https://eztv.re", "TV-only public tracker; RSS/Torznab via a proxy.", "api_key", "", ""},
			{"nyaa", "Nyaa.si", "public", "https://nyaa.si", "Anime-focused public tracker (subs and dubs). Best exposed through a Torznab proxy.", "api_key", "", ""},
			{"animetosho", "AnimeTosho", "public", "https://animetosho.org", "Anime release aggregator with NZB and Torznab-style feeds.", "api_key", "", "https://animetosho.org/feed/torznab"},
			{"private-tracker", "Private tracker (generic Torznab)", "private", "", "Template for any private tracker exposing a Torznab/Newznab API. Enter your own API key and respect the tracker's ratio rules.", "api_key", "invitation only", ""},
			{"usenet-generic", "Usenet indexer (generic Newznab)", "private", "", "Template for Newznab-compatible Usenet indexers.", "api_key", "", ""},
		}
		now := time.Now().UnixMilli()
		for _, seed := range seeds {
			definitionKind := "torznab"
			switch seed.slug {
			case "nyaa":
				definitionKind = "nyaa"
			case "iptorrents":
				definitionKind = "iptorrents"
			case "usenet-generic":
				definitionKind = "newznab"
			}
			definition, err := json.Marshal(map[string]any{"kind": definitionKind, "baseUrl": seed.baseURL})
			if err != nil {
				return err
			}
			authKind := any(nil)
			if seed.authKind != "" {
				authKind = seed.authKind
			}
			invitation := any(nil)
			if seed.invitation != "" {
				invitation = seed.invitation
			}
			website := any(nil)
			if seed.website != "" {
				website = seed.website
			}
			if _, err := raw.Exec(ctx,
				`INSERT INTO tracker_catalog (id, slug, name, type, website, description, categories, auth_kind, invitation, definition, updated_at)
				 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ids.NewULID(), seed.slug, seed.name, seed.kind, website, seed.description,
				`["movies","tv","anime"]`, authKind, invitation, string(definition), now); err != nil {
				return err
			}
		}
	}
	if n, err := count("naming_configs"); err != nil {
		return err
	} else if n == 0 {
		for _, preset := range NamingPresets {
			if _, err := raw.Exec(ctx, `INSERT INTO naming_configs (id, name, preset, movie_folder, movie_file, edition_suffix, series_folder, season_folder, episode_file, multi_episode_file, specials_folder) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
				ids.NewULID(), preset.Name, preset.Preset, preset.MovieFolder, preset.MovieFile, preset.EditionSuffix, preset.SeriesFolder, preset.SeasonFolder, preset.EpisodeFile, preset.MultiEpisodeFile, preset.SpecialsFolder); err != nil {
				return err
			}
		}
	}
	return nil
}

func contains(list []string, value string) bool {
	for _, item := range list {
		if item == value {
			return true
		}
	}
	return false
}

func boolInt(v bool) int {
	if v {
		return 1
	}
	return 0
}

func insertProfile(ctx context.Context, raw *db.Raw, p QualityProfile) error {
	items, _ := json.Marshal(p.Items)
	scores, _ := json.Marshal(p.CustomFormatScores)
	var cutoff, minSize, maxSize any
	if p.CutoffQualityID != nil {
		cutoff = *p.CutoffQualityID
	}
	if p.MinSizeMb != nil {
		minSize = *p.MinSizeMb
	}
	if p.MaxSizeMb != nil {
		maxSize = *p.MaxSizeMb
	}
	_, err := raw.Exec(ctx, `INSERT INTO quality_profiles (id, name, cutoff_quality_id, upgrade_allowed, items, min_size_mb, max_size_mb, custom_format_scores) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
		ids.NewULID(), p.Name, cutoff, boolInt(p.UpgradeAllowed), string(items), minSize, maxSize, string(scores))
	return err
}

// RootFolder mirrors the root_folders view.
type RootFolder struct {
	ID             string          `json:"id"`
	Path           string          `json:"path"`
	Category       string          `json:"category"`
	FreeSpaceMinGb *float64        `json:"freeSpaceMinGb"`
	QuotaGb        *float64        `json:"quotaGb"`
	NamingPreset   *string         `json:"namingPreset"`
	Capabilities   json.RawMessage `json:"capabilities"`
}

// RootFolders lists root folders ordered by path.
func (s *Service) RootFolders(ctx context.Context) ([]RootFolder, error) {
	rows, err := s.db.Query(ctx, `SELECT id, path, category, free_space_min_gb, quota_gb, naming_preset, capabilities FROM root_folders ORDER BY path`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []RootFolder{}
	for rows.Next() {
		var f RootFolder
		var freeMin, quota sql.NullFloat64
		var preset, capabilities sql.NullString
		if err := rows.Scan(&f.ID, &f.Path, &f.Category, &freeMin, &quota, &preset, &capabilities); err != nil {
			return nil, err
		}
		if freeMin.Valid {
			v := freeMin.Float64
			f.FreeSpaceMinGb = &v
		}
		if quota.Valid {
			v := quota.Float64
			f.QuotaGb = &v
		}
		if preset.Valid {
			v := preset.String
			f.NamingPreset = &v
		}
		if capabilities.Valid && capabilities.String != "" {
			f.Capabilities = json.RawMessage(capabilities.String)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SaveRootFolderInput is the save input.
type SaveRootFolderInput struct {
	ID             *string
	Path           string
	Category       string
	FreeSpaceMinGb *float64
	QuotaGb        *float64
	NamingPreset   *string
}

// SaveRootFolder upserts a root folder and returns its id.
func (s *Service) SaveRootFolder(ctx context.Context, input SaveRootFolderInput) (string, error) {
	if strings.TrimSpace(input.Path) == "" {
		return "", apierr.BadRequest("Root folder path is required", nil)
	}
	if !isAbsolutePath(input.Path) {
		return "", apierr.BadRequest("Root folder must be an absolute path", nil)
	}
	id := ids.NewULID()
	if input.ID != nil && *input.ID != "" {
		id = *input.ID
	}
	var freeMin, quota, preset any
	if input.FreeSpaceMinGb != nil {
		freeMin = *input.FreeSpaceMinGb
	}
	if input.QuotaGb != nil {
		quota = *input.QuotaGb
	}
	if input.NamingPreset != nil {
		preset = *input.NamingPreset
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO root_folders (id, path, category, free_space_min_gb, quota_gb, naming_preset, capabilities) VALUES (?, ?, ?, ?, ?, ?, NULL)
		 ON CONFLICT(id) DO UPDATE SET path = excluded.path, category = excluded.category, free_space_min_gb = excluded.free_space_min_gb, quota_gb = excluded.quota_gb, naming_preset = excluded.naming_preset, capabilities = NULL`,
		id, strings.TrimSpace(input.Path), input.Category, freeMin, quota, preset); err != nil {
		return "", err
	}
	return id, nil
}

func isAbsolutePath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	if len(p) >= 3 && p[1] == ':' && (p[2] == '/' || p[2] == '\\') {
		c := p[0]
		return (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
	}
	return false
}

// SaveRootCapabilities persists probe results.
func (s *Service) SaveRootCapabilities(ctx context.Context, id string, capabilities any) error {
	encoded, err := json.Marshal(capabilities)
	if err != nil {
		return err
	}
	_, err = s.db.Exec(ctx, `UPDATE root_folders SET capabilities = ? WHERE id = ?`, string(encoded), id)
	return err
}

// DeleteRootFolder deletes an unused root folder.
func (s *Service) DeleteRootFolder(ctx context.Context, id string) error {
	var used int64
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) AS n FROM library_items WHERE root_folder_id = ?`, id).Scan(&used); err != nil {
		return err
	}
	if used > 0 {
		return apierr.BadRequest("Root folder is in use by "+itoa(used)+" item(s)", nil)
	}
	_, err := s.db.Exec(ctx, `DELETE FROM root_folders WHERE id = ?`, id)
	return err
}

func itoa(v int64) string {
	if v == 0 {
		return "0"
	}
	neg := v < 0
	if neg {
		v = -v
	}
	var digits []byte
	for v > 0 {
		digits = append([]byte{byte('0' + v%10)}, digits...)
		v /= 10
	}
	if neg {
		return "-" + string(digits)
	}
	return string(digits)
}

// QualityDefinitions returns defaults with DB overrides applied.
func (s *Service) QualityDefinitions(ctx context.Context) ([]QualityDefinition, error) {
	overrides := map[int]QualityDefinition{}
	rows, err := s.db.Query(ctx, `SELECT id, min_size_mb, max_size_mb FROM quality_definitions`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id int
		var minSize, maxSize sql.NullInt64
		if err := rows.Scan(&id, &minSize, &maxSize); err != nil {
			return nil, err
		}
		entry := QualityDefinition{ID: id}
		if minSize.Valid {
			entry.MinSizeMb = int(minSize.Int64)
		}
		if maxSize.Valid {
			entry.MaxSizeMb = int(maxSize.Int64)
		}
		overrides[id] = entry
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	out := make([]QualityDefinition, len(DefaultQualities))
	for i, q := range DefaultQualities {
		out[i] = q
		if override, ok := overrides[q.ID]; ok {
			// Node: o?.min_size_mb ?? q.minSizeMb (null in DB keeps default
			// only when column is NULL; our seeded rows always set values).
			out[i].MinSizeMb = override.MinSizeMb
			out[i].MaxSizeMb = override.MaxSizeMb
		}
	}
	return out, nil
}

// SaveQualityDefinition upserts min/max sizes for a quality.
func (s *Service) SaveQualityDefinition(ctx context.Context, id int, minSizeMb, maxSizeMb *int) error {
	var base *QualityDefinition
	for i := range DefaultQualities {
		if DefaultQualities[i].ID == id {
			base = &DefaultQualities[i]
			break
		}
	}
	if base == nil {
		return apierr.NotFound("Quality definition")
	}
	minValue := base.MinSizeMb
	if minSizeMb != nil {
		minValue = *minSizeMb
	}
	maxValue := base.MaxSizeMb
	if maxSizeMb != nil {
		maxValue = *maxSizeMb
	}
	_, err := s.db.Exec(ctx, `INSERT INTO quality_definitions (id, name, source, resolution, modifier, sort_order, min_size_mb, max_size_mb) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(id) DO UPDATE SET min_size_mb = excluded.min_size_mb, max_size_mb = excluded.max_size_mb`,
		id, base.Name, nil, nil, nil, base.Rank, minValue, maxValue)
	return err
}

func mapProfileRow(row scannerIface) (QualityProfile, error) {
	var p QualityProfile
	var name string
	var cutoff, minSize, maxSize sql.NullInt64
	var upgrade int64
	var itemsRaw, scoresRaw sql.NullString
	if err := row.Scan(&p.ID, &name, &cutoff, &upgrade, &itemsRaw, &minSize, &maxSize, &scoresRaw); err != nil {
		return p, err
	}
	p.Name = name
	if cutoff.Valid {
		v := int(cutoff.Int64)
		p.CutoffQualityID = &v
	}
	p.UpgradeAllowed = upgrade != 0
	if minSize.Valid {
		v := int(minSize.Int64)
		p.MinSizeMb = &v
	}
	if maxSize.Valid {
		v := int(maxSize.Int64)
		p.MaxSizeMb = &v
	}
	p.Items = []int{}
	if itemsRaw.Valid && itemsRaw.String != "" {
		_ = json.Unmarshal([]byte(itemsRaw.String), &p.Items)
	}
	p.CustomFormatScores = map[string]int{}
	if scoresRaw.Valid && scoresRaw.String != "" {
		_ = json.Unmarshal([]byte(scoresRaw.String), &p.CustomFormatScores)
	}
	return p, nil
}

type scannerIface interface{ Scan(...any) error }

const profileColumns = `id, name, cutoff_quality_id, upgrade_allowed, items, min_size_mb, max_size_mb, custom_format_scores`

// QualityProfiles lists profiles ordered by name.
func (s *Service) QualityProfiles(ctx context.Context) ([]QualityProfile, error) {
	rows, err := s.db.Query(ctx, `SELECT `+profileColumns+` FROM quality_profiles ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []QualityProfile{}
	for rows.Next() {
		p, err := mapProfileRow(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// SaveQualityProfileInput is the save input.
type SaveQualityProfileInput struct {
	ID                 *string
	Name               string
	Items              []int
	CutoffQualityID    *int
	UpgradeAllowed     *bool
	MinSizeMb          *int
	MaxSizeMb          *int
	CustomFormatScores map[string]int
}

// SaveQualityProfile upserts a profile.
func (s *Service) SaveQualityProfile(ctx context.Context, input SaveQualityProfileInput) (QualityProfile, error) {
	id := ids.NewULID()
	if input.ID != nil && *input.ID != "" {
		id = *input.ID
	}
	if strings.TrimSpace(input.Name) == "" {
		return QualityProfile{}, apierr.BadRequest("Profile name is required", nil)
	}
	for _, item := range input.Items {
		found := false
		for _, q := range DefaultQualities {
			if q.ID == item {
				found = true
				break
			}
		}
		if !found {
			return QualityProfile{}, apierr.BadRequest("Profile contains unknown quality ids", nil)
		}
	}
	upgrade := 1
	if input.UpgradeAllowed != nil && !*input.UpgradeAllowed {
		upgrade = 0
	}
	itemsJSON, _ := json.Marshal(input.Items)
	if input.Items == nil {
		itemsJSON = []byte("[]")
	}
	scores := input.CustomFormatScores
	if scores == nil {
		scores = map[string]int{}
	}
	scoresJSON, _ := json.Marshal(scores)
	var cutoff, minSize, maxSize any
	if input.CutoffQualityID != nil {
		cutoff = *input.CutoffQualityID
	}
	if input.MinSizeMb != nil {
		minSize = *input.MinSizeMb
	}
	if input.MaxSizeMb != nil {
		maxSize = *input.MaxSizeMb
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO quality_profiles (id, name, cutoff_quality_id, upgrade_allowed, items, min_size_mb, max_size_mb, custom_format_scores, description)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, cutoff_quality_id = excluded.cutoff_quality_id, upgrade_allowed = excluded.upgrade_allowed,
		   items = excluded.items, min_size_mb = excluded.min_size_mb, max_size_mb = excluded.max_size_mb, custom_format_scores = excluded.custom_format_scores, description = excluded.description`,
		id, strings.TrimSpace(input.Name), cutoff, upgrade, string(itemsJSON), minSize, maxSize, string(scoresJSON), strings.TrimSpace(input.Name)); err != nil {
		return QualityProfile{}, err
	}
	return mapProfileRow(s.db.QueryRow(ctx, `SELECT `+profileColumns+` FROM quality_profiles WHERE id = ?`, id))
}

// DeleteQualityProfile deletes an unassigned profile.
func (s *Service) DeleteQualityProfile(ctx context.Context, id string) error {
	var used int64
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) AS n FROM library_items WHERE quality_profile_id = ?`, id).Scan(&used); err != nil {
		return err
	}
	if used > 0 {
		return apierr.BadRequest("Profile is assigned to "+itoa(used)+" item(s)", nil)
	}
	_, err := s.db.Exec(ctx, `DELETE FROM quality_profiles WHERE id = ?`, id)
	return err
}

// CustomFormats lists custom formats ordered by name.
func (s *Service) CustomFormats(ctx context.Context) ([]CustomFormat, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, include_when, exclude_when, score_default FROM custom_formats ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []CustomFormat{}
	for rows.Next() {
		var f CustomFormat
		var includeRaw, excludeRaw sql.NullString
		var score sql.NullInt64
		if err := rows.Scan(&f.ID, &f.Name, &includeRaw, &excludeRaw, &score); err != nil {
			return nil, err
		}
		if includeRaw.Valid && includeRaw.String != "" {
			f.IncludeWhen = json.RawMessage(includeRaw.String)
		} else {
			f.IncludeWhen = json.RawMessage(`{"kind":"all","specs":[]}`)
		}
		if excludeRaw.Valid && excludeRaw.String != "" {
			f.ExcludeWhen = json.RawMessage(excludeRaw.String)
		}
		if score.Valid {
			f.ScoreDefault = int(score.Int64)
		}
		out = append(out, f)
	}
	return out, rows.Err()
}

// SaveCustomFormatInput is the save input.
type SaveCustomFormatInput struct {
	ID           *string
	Name         string
	IncludeWhen  json.RawMessage
	ExcludeWhen  json.RawMessage
	ScoreDefault int
}

// SaveCustomFormat upserts a custom format.
func (s *Service) SaveCustomFormat(ctx context.Context, input SaveCustomFormatInput) (CustomFormat, error) {
	id := ids.NewULID()
	if input.ID != nil && *input.ID != "" {
		id = *input.ID
	}
	if strings.TrimSpace(input.Name) == "" {
		return CustomFormat{}, apierr.BadRequest("Custom format name is required", nil)
	}
	var exclude any
	if len(input.ExcludeWhen) > 0 {
		exclude = string(input.ExcludeWhen)
	}
	include := string(input.IncludeWhen)
	if include == "" {
		include = `{"kind":"all","specs":[]}`
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO custom_formats (id, name, include_when, exclude_when, score_default, builtin_key) VALUES (?, ?, ?, ?, ?, NULL)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, include_when = excluded.include_when, exclude_when = excluded.exclude_when, score_default = excluded.score_default`,
		id, strings.TrimSpace(input.Name), include, exclude, input.ScoreDefault); err != nil {
		return CustomFormat{}, err
	}
	return CustomFormat{ID: id, Name: strings.TrimSpace(input.Name), IncludeWhen: json.RawMessage(include), ExcludeWhen: input.ExcludeWhen, ScoreDefault: input.ScoreDefault}, nil
}

// DeleteCustomFormat deletes a custom format.
func (s *Service) DeleteCustomFormat(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM custom_formats WHERE id = ?`, id)
	return err
}
