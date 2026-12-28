package catalog

import (
	"context"
	"database/sql"
	"encoding/json"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/ids"
)

// ReleaseProfileView mirrors ReleaseProfileView.
type ReleaseProfileView struct {
	ID                   string   `json:"id"`
	Name                 string   `json:"name"`
	Category             string   `json:"category"`
	RequiredTerms        []string `json:"requiredTerms"`
	IgnoredTerms         []string `json:"ignoredTerms"`
	PreferredGroups      []string `json:"preferredGroups"`
	BlockedGroups        []string `json:"blockedGroups"`
	AudioPolicy          string   `json:"audioPolicy"`
	SubtitleLanguage     *string  `json:"subtitleLanguage"`
	AllowUnverifiedAudio bool     `json:"allowUnverifiedAudio"`
	PreferredSources     []string `json:"preferredSources"`
	PreferredCodecs      []string `json:"preferredCodecs"`
	BatchPreference      *string  `json:"batchPreference"`
}

func parseStringList(raw sql.NullString) []string {
	if !raw.Valid || raw.String == "" {
		return []string{}
	}
	var list []string
	if err := json.Unmarshal([]byte(raw.String), &list); err != nil {
		return []string{}
	}
	if list == nil {
		return []string{}
	}
	return list
}

func audioPolicyValue(raw sql.NullString) string {
	value := "any"
	if raw.Valid && raw.String != "" {
		value = raw.String
	}
	if !strings.HasPrefix(value, "{") {
		return value
	}
	var parsed struct {
		Policy string `json:"policy"`
	}
	if err := json.Unmarshal([]byte(value), &parsed); err == nil && parsed.Policy != "" {
		return parsed.Policy
	}
	return "any"
}

// ReleaseProfiles lists release profiles ordered by name.
func (s *Service) ReleaseProfiles(ctx context.Context) ([]ReleaseProfileView, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, category, required_terms, ignored_terms, preferred_groups, blocked_groups, audio_policy, subtitle_language, allow_unverified_audio, preferred_sources, preferred_codecs, batch_preference FROM release_profiles ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []ReleaseProfileView{}
	for rows.Next() {
		var view ReleaseProfileView
		var category, audioPolicy, subtitleLang, batch sql.NullString
		var required, ignored, preferredGroups, blocked, sources, codecs sql.NullString
		var allowUnverified int64
		if err := rows.Scan(&view.ID, &view.Name, &category, &required, &ignored, &preferredGroups, &blocked, &audioPolicy, &subtitleLang, &allowUnverified, &sources, &codecs, &batch); err != nil {
			return nil, err
		}
		view.Category = category.String
		if view.Category == "" {
			view.Category = "general"
		}
		view.RequiredTerms = parseStringList(required)
		view.IgnoredTerms = parseStringList(ignored)
		view.PreferredGroups = parseStringList(preferredGroups)
		view.BlockedGroups = parseStringList(blocked)
		view.AudioPolicy = audioPolicyValue(audioPolicy)
		if subtitleLang.Valid {
			v := subtitleLang.String
			view.SubtitleLanguage = &v
		}
		view.AllowUnverifiedAudio = allowUnverified != 0
		view.PreferredSources = parseStringList(sources)
		view.PreferredCodecs = parseStringList(codecs)
		if batch.Valid {
			v := batch.String
			view.BatchPreference = &v
		}
		out = append(out, view)
	}
	return out, rows.Err()
}

func stringSliceJSON(value any) string {
	if list, ok := value.([]any); ok {
		stringsOut := make([]string, 0, len(list))
		for _, item := range list {
			if s, ok := item.(string); ok {
				stringsOut = append(stringsOut, s)
			}
		}
		encoded, _ := json.Marshal(stringsOut)
		return string(encoded)
	}
	if value == nil {
		return "[]"
	}
	encoded, _ := json.Marshal(value)
	return string(encoded)
}

// SaveReleaseProfile upserts a release profile from a decoded JSON object.
func (s *Service) SaveReleaseProfile(ctx context.Context, input map[string]any) (string, error) {
	id := ids.NewULID()
	if value, ok := input["id"].(string); ok && value != "" {
		id = value
	}
	name, _ := input["name"].(string)
	if strings.TrimSpace(name) == "" {
		return "", apierr.BadRequest("Release profile name is required", nil)
	}
	audioPolicy := input["audioPolicy"]
	if policy, ok := audioPolicy.(string); ok {
		switch policy {
		case "any", "english-dub", "dual-audio", "english-dub-or-dual", "japanese-subs":
		default:
			return "", apierr.BadRequest(`Unknown audio policy "`+policy+`"`, nil)
		}
	}
	var audioValue any
	switch policy := audioPolicy.(type) {
	case nil:
		audioValue = "any"
	case string:
		audioValue = policy
	default:
		encoded, _ := json.Marshal(policy)
		audioValue = string(encoded)
	}
	category := "general"
	if value, ok := input["category"].(string); ok && value != "" {
		category = value
	}
	var subtitleLanguage, batchPreference any
	if value, ok := input["subtitleLanguage"].(string); ok {
		subtitleLanguage = value
	}
	if value, ok := input["batchPreference"].(string); ok {
		batchPreference = value
	}
	allowUnverified := 0
	if value, ok := input["allowUnverifiedAudio"].(bool); ok && value {
		allowUnverified = 1
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO release_profiles (id, name, category, required_terms, ignored_terms, preferred_groups, blocked_groups, audio_policy, subtitle_language, allow_unverified_audio, preferred_sources, preferred_codecs, batch_preference)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, category = excluded.category, required_terms = excluded.required_terms, ignored_terms = excluded.ignored_terms,
		   preferred_groups = excluded.preferred_groups, blocked_groups = excluded.blocked_groups, audio_policy = excluded.audio_policy,
		   subtitle_language = excluded.subtitle_language, allow_unverified_audio = excluded.allow_unverified_audio,
		   preferred_sources = excluded.preferred_sources, preferred_codecs = excluded.preferred_codecs, batch_preference = excluded.batch_preference`,
		id, name, category,
		stringSliceJSON(input["requiredTerms"]), stringSliceJSON(input["ignoredTerms"]),
		stringSliceJSON(input["preferredGroups"]), stringSliceJSON(input["blockedGroups"]),
		audioValue, subtitleLanguage, allowUnverified,
		stringSliceJSON(input["preferredSources"]), stringSliceJSON(input["preferredCodecs"]), batchPreference); err != nil {
		return "", err
	}
	return id, nil
}

// DeleteReleaseProfile deletes a release profile.
func (s *Service) DeleteReleaseProfile(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM release_profiles WHERE id = ?`, id)
	return err
}

// SeedingPolicies lists policies ordered by priority DESC.
func (s *Service) SeedingPolicies(ctx context.Context) ([]SeedingPolicy, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, enabled, applies_to, match, conditions, action, priority FROM seeding_policies ORDER BY priority DESC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []SeedingPolicy{}
	for rows.Next() {
		var p SeedingPolicy
		var enabled int64
		var matchRaw, conditionsRaw sql.NullString
		if err := rows.Scan(&p.ID, &p.Name, &enabled, &p.AppliesTo, &matchRaw, &conditionsRaw, &p.Action, &p.Priority); err != nil {
			return nil, err
		}
		p.Enabled = enabled != 0
		if matchRaw.Valid && matchRaw.String != "" {
			p.Match = json.RawMessage(matchRaw.String)
		}
		if conditionsRaw.Valid && conditionsRaw.String != "" {
			p.Conditions = json.RawMessage(conditionsRaw.String)
		}
		out = append(out, p)
	}
	return out, rows.Err()
}

// DeleteSeedingPolicy deletes a policy.
func (s *Service) DeleteSeedingPolicy(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM seeding_policies WHERE id = ?`, id)
	return err
}

// NamingConfig mirrors a naming_configs row (raw snake_case, like Node raw.all).
type NamingConfig struct {
	ID               string  `json:"id"`
	Name             string  `json:"name"`
	Preset           string  `json:"preset"`
	MovieFolder      *string `json:"movie_folder"`
	MovieFile        *string `json:"movie_file"`
	EditionSuffix    *string `json:"edition_suffix"`
	SeriesFolder     *string `json:"series_folder"`
	SeasonFolder     *string `json:"season_folder"`
	EpisodeFile      *string `json:"episode_file"`
	MultiEpisodeFile *string `json:"multi_episode_file"`
	SpecialsFolder   *string `json:"specials_folder"`
}

func nullStrPtr(v sql.NullString) *string {
	if !v.Valid {
		return nil
	}
	value := v.String
	return &value
}

// NamingConfigs lists naming configs ordered by name.
func (s *Service) NamingConfigs(ctx context.Context) ([]NamingConfig, error) {
	rows, err := s.db.Query(ctx, `SELECT id, name, preset, movie_folder, movie_file, edition_suffix, series_folder, season_folder, episode_file, multi_episode_file, specials_folder FROM naming_configs ORDER BY name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []NamingConfig{}
	for rows.Next() {
		var c NamingConfig
		var movieFolder, movieFile, editionSuffix, seriesFolder, seasonFolder, episodeFile, multiEpisode, specials sql.NullString
		if err := rows.Scan(&c.ID, &c.Name, &c.Preset, &movieFolder, &movieFile, &editionSuffix, &seriesFolder, &seasonFolder, &episodeFile, &multiEpisode, &specials); err != nil {
			return nil, err
		}
		c.MovieFolder = nullStrPtr(movieFolder)
		c.MovieFile = nullStrPtr(movieFile)
		c.EditionSuffix = nullStrPtr(editionSuffix)
		c.SeriesFolder = nullStrPtr(seriesFolder)
		c.SeasonFolder = nullStrPtr(seasonFolder)
		c.EpisodeFile = nullStrPtr(episodeFile)
		c.MultiEpisodeFile = nullStrPtr(multiEpisode)
		c.SpecialsFolder = nullStrPtr(specials)
		out = append(out, c)
	}
	return out, rows.Err()
}

func strField(input map[string]any, key string) any {
	if value, ok := input[key].(string); ok {
		return value
	}
	return nil
}

// SaveNamingConfig upserts a naming config from a decoded JSON object.
func (s *Service) SaveNamingConfig(ctx context.Context, input map[string]any) (string, error) {
	id := ids.NewULID()
	if value, ok := input["id"].(string); ok && value != "" {
		id = value
	}
	name, _ := input["name"].(string)
	preset := "custom"
	if value, ok := input["preset"].(string); ok && value != "" {
		preset = value
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO naming_configs (id, name, preset, movie_folder, movie_file, edition_suffix, series_folder, season_folder, episode_file, multi_episode_file, specials_folder)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, preset = excluded.preset, movie_folder = excluded.movie_folder, movie_file = excluded.movie_file,
		   edition_suffix = excluded.edition_suffix, series_folder = excluded.series_folder, season_folder = excluded.season_folder,
		   episode_file = excluded.episode_file, multi_episode_file = excluded.multi_episode_file, specials_folder = excluded.specials_folder`,
		id, name, preset,
		strField(input, "movieFolder"), strField(input, "movieFile"), strField(input, "editionSuffix"),
		strField(input, "seriesFolder"), strField(input, "seasonFolder"), strField(input, "episodeFile"),
		strField(input, "multiEpisodeFile"), strField(input, "specialsFolder")); err != nil {
		return "", err
	}
	return id, nil
}
