// Package search ports packages/core/src/search/service.ts.
package search

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/catalog"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/evaluation"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/indexers"
	"github.com/faaaaq/whydah/internal/metadata"
	"github.com/faaaaq/whydah/internal/quality"
	"github.com/faaaaq/whydah/internal/release"
	"github.com/faaaaq/whydah/internal/settings"
)

// Catalog is the catalog dependency used by search.
type Catalog interface {
	GetItem(ctx context.Context, id string) (catalog.Item, error)
	Episodes(ctx context.Context, itemID string, season *int) ([]catalog.EpisodeRow, error)
	AbsoluteMap(ctx context.Context, itemID string) (map[int]catalog.AbsoluteEpisode, error)
	SeasonOffsets(ctx context.Context, itemID string) (map[int]int, error)
	QualityProfiles(ctx context.Context) ([]catalog.QualityProfile, error)
	CustomFormats(ctx context.Context) ([]catalog.CustomFormat, error)
}

// IndexerSearcher is the indexer search dependency.
type IndexerSearcher interface {
	Search(ctx context.Context, kind string, request indexers.SearchRequest) (indexers.SearchOutcome, error)
}

// MetadataProvider is the metadata lookup dependency.
type MetadataProvider interface {
	GetMovie(ctx context.Context, ids metadata.ExternalIds, priority metadata.Priority) (*metadata.MetadataItem, error)
	GetSeries(ctx context.Context, ids metadata.ExternalIds, priority metadata.Priority) (*metadata.MetadataItem, error)
}

// SettingsLoader loads application settings.
type SettingsLoader interface {
	Load(ctx context.Context, force bool) (settings.Settings, error)
}

// Options configures the search service.
type Options struct {
	DB       *whydahdb.Raw
	Logger   *slog.Logger
	Catalog  Catalog
	Indexers IndexerSearcher
	Metadata MetadataProvider
	Settings SettingsLoader
	Now      func() int64
}

// SearchHit is one evaluated search result.
type SearchHit struct {
	Release    release.ParsedRelease       `json:"release"`
	Raw        indexers.Result             `json:"raw"`
	Evaluation evaluation.EvaluationResult `json:"evaluation"`
}

// SearchResponse is returned by /library/:id/search.
type SearchResponse struct {
	ItemID     string                 `json:"itemId"`
	Title      string                 `json:"title"`
	Hits       []SearchHit            `json:"hits"`
	Errors     []indexers.SearchError `json:"errors"`
	SearchedAt int64                  `json:"searchedAt"`
}

// SearchOptions are per-request options for SearchForItem.
type SearchOptions struct {
	Manual  bool
	Season  *int
	Episode *int
	Scope   string
	Limit   *int
}

// AnnouncedReleaseEvaluation is returned by EvaluateAnnouncedRelease.
type AnnouncedReleaseEvaluation struct {
	Item       catalog.Item                `json:"item"`
	Evaluation evaluation.EvaluationResult `json:"evaluation"`
	Target     *evaluation.EpisodeTarget   `json:"target"`
	EpisodeIDs []string                    `json:"episodeIds"`
	Season     *int                        `json:"season,omitempty"`
	Label      string                      `json:"label"`
}

// MissingEpisode is one episode input for SelectLatestMissing.
type MissingEpisode struct {
	SeasonNumber  int
	EpisodeNumber int
	AirDate       *int64
}

// Service evaluates indexer results for library items.
type Service struct {
	db       *whydahdb.Raw
	logger   *slog.Logger
	catalog  Catalog
	indexers IndexerSearcher
	metadata MetadataProvider
	settings SettingsLoader
	now      func() int64
}

// NewService creates a search service.
func NewService(opts Options) *Service {
	now := opts.Now
	if now == nil {
		now = func() int64 { return time.Now().UnixMilli() }
	}
	return &Service{
		db: opts.DB, logger: opts.Logger, catalog: opts.Catalog, indexers: opts.Indexers,
		metadata: opts.Metadata, settings: opts.Settings, now: now,
	}
}

// SelectLatestMissing picks the most recently aired missing episode's season.
func SelectLatestMissing(episodes []MissingEpisode) *EpisodeTarget {
	if len(episodes) == 0 {
		return nil
	}
	sorted := append([]MissingEpisode{}, episodes...)
	sort.SliceStable(sorted, func(i, j int) bool {
		ai, aj := int64(0), int64(0)
		if sorted[i].AirDate != nil {
			ai = *sorted[i].AirDate
		}
		if sorted[j].AirDate != nil {
			aj = *sorted[j].AirDate
		}
		if ai != aj {
			return aj < ai
		}
		if sorted[i].SeasonNumber != sorted[j].SeasonNumber {
			return sorted[i].SeasonNumber > sorted[j].SeasonNumber
		}
		return sorted[i].EpisodeNumber > sorted[j].EpisodeNumber
	})
	latest := sorted[0]
	numbers := []int{}
	for _, episode := range episodes {
		if episode.SeasonNumber == latest.SeasonNumber {
			numbers = append(numbers, episode.EpisodeNumber)
		}
	}
	sort.Ints(numbers)
	return &EpisodeTarget{Season: latest.SeasonNumber, Episodes: numbers}
}

// EpisodeTarget aliases the evaluation target for convenience.
type EpisodeTarget = evaluation.EpisodeTarget

func isEpisodicKind(kind string) bool        { return kind != "movie" }
func usesAbsoluteNumbering(kind string) bool { return kind == "anime" }
func usesAnimeAudioPolicy(kind string) bool  { return kind == "anime" }

func (s *Service) evaluationSetup(ctx context.Context, item catalog.Item) (quality.QualityProfile, []quality.CustomFormat, *evaluation.ReleaseProfileInput, error) {
	profiles, err := s.catalog.QualityProfiles(ctx)
	if err != nil {
		return quality.QualityProfile{}, nil, nil, err
	}
	var selected *catalog.QualityProfile
	if item.QualityProfileID != nil {
		for i := range profiles {
			if profiles[i].ID == *item.QualityProfileID {
				selected = &profiles[i]
				break
			}
		}
	}
	if selected == nil {
		for i := range profiles {
			if len(profiles[i].Items) == 0 {
				selected = &profiles[i]
				break
			}
		}
	}
	profile := defaultProfile()
	if selected != nil {
		profile = convertProfile(*selected)
	}
	rawFormats, err := s.catalog.CustomFormats(ctx)
	if err != nil {
		return quality.QualityProfile{}, nil, nil, err
	}
	formats := convertFormats(rawFormats)
	releaseProfile, err := s.releaseProfileFor(ctx, item)
	if err != nil {
		return quality.QualityProfile{}, nil, nil, err
	}
	if usesAnimeAudioPolicy(item.Kind) && s.settings != nil &&
		(releaseProfile == nil || releaseProfile.AudioPolicy == nil || releaseProfile.AudioPolicy.IsAny()) {
		loaded, err := s.settings.Load(ctx, false)
		if err != nil {
			return quality.QualityProfile{}, nil, nil, err
		}
		policyName := loaded.Anime.AudioPolicy
		if policyName == "" {
			policyName = evaluation.AudioAny
		}
		policy := evaluation.NamedAudioPolicy(policyName)
		if releaseProfile == nil {
			releaseProfile = &evaluation.ReleaseProfileInput{}
		}
		releaseProfile.AudioPolicy = &policy
		releaseProfile.AllowUnverifiedAudio = loaded.Anime.AllowUnverifiedAudio
	}
	return profile, formats, releaseProfile, nil
}

func defaultProfile() quality.QualityProfile {
	return quality.QualityProfile{
		ID: "none", Name: "Any", Items: []int{}, UpgradeAllowed: false, CustomFormatScores: map[string]int{},
	}
}

func convertProfile(profile catalog.QualityProfile) quality.QualityProfile {
	out := quality.QualityProfile{
		ID: profile.ID, Name: profile.Name, Items: append([]int{}, profile.Items...),
		CutoffQualityID: profile.CutoffQualityID, UpgradeAllowed: profile.UpgradeAllowed,
		CustomFormatScores: map[string]int{},
	}
	if profile.MinSizeMb != nil {
		value := float64(*profile.MinSizeMb)
		out.MinSizeMb = &value
	}
	if profile.MaxSizeMb != nil {
		value := float64(*profile.MaxSizeMb)
		out.MaxSizeMb = &value
	}
	for key, value := range profile.CustomFormatScores {
		out.CustomFormatScores[key] = value
	}
	return out
}

func convertFormats(raw []catalog.CustomFormat) []quality.CustomFormat {
	out := make([]quality.CustomFormat, 0, len(raw))
	for _, format := range raw {
		include := quality.FormatSpec{Kind: "all", Specs: []quality.FormatSpec{}}
		if len(format.IncludeWhen) > 0 && string(format.IncludeWhen) != "null" {
			var parsed quality.FormatSpec
			if err := json.Unmarshal(format.IncludeWhen, &parsed); err == nil {
				include = parsed
			}
		}
		var exclude *quality.FormatSpec
		if len(format.ExcludeWhen) > 0 && string(format.ExcludeWhen) != "null" {
			var parsed quality.FormatSpec
			if err := json.Unmarshal(format.ExcludeWhen, &parsed); err == nil {
				exclude = &parsed
			}
		}
		out = append(out, quality.CustomFormat{
			ID: format.ID, Name: format.Name, IncludeWhen: include, ExcludeWhen: exclude, ScoreDefault: format.ScoreDefault,
		})
	}
	return out
}

func parseStringList(raw sql.NullString) []string {
	if !raw.Valid || strings.TrimSpace(raw.String) == "" {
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

func (s *Service) releaseProfileFor(ctx context.Context, item catalog.Item) (*evaluation.ReleaseProfileInput, error) {
	if item.ReleaseProfileID == nil || *item.ReleaseProfileID == "" {
		return nil, nil
	}
	var required, ignored, preferredGroups, blockedGroups, audioPolicy, preferredSources, preferredCodecs sql.NullString
	var allowUnverified int64
	err := s.db.QueryRow(ctx,
		`SELECT required_terms, ignored_terms, preferred_groups, blocked_groups, audio_policy, allow_unverified_audio, preferred_sources, preferred_codecs
		 FROM release_profiles WHERE id = ?`, *item.ReleaseProfileID).
		Scan(&required, &ignored, &preferredGroups, &blockedGroups, &audioPolicy, &allowUnverified, &preferredSources, &preferredCodecs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	policy := evaluation.NamedAudioPolicy(evaluation.AudioAny)
	if audioPolicy.Valid && strings.TrimSpace(audioPolicy.String) != "" {
		raw := strings.TrimSpace(audioPolicy.String)
		if strings.HasPrefix(raw, "{") {
			var parsed evaluation.AudioPolicy
			if json.Unmarshal([]byte(raw), &parsed) == nil && parsed.Kind != "" {
				policy = parsed
			}
		} else {
			policy = evaluation.NamedAudioPolicy(raw)
		}
	}
	return &evaluation.ReleaseProfileInput{
		RequiredTerms: parseStringList(required), IgnoredTerms: parseStringList(ignored),
		PreferredGroups: parseStringList(preferredGroups), BlockedGroups: parseStringList(blockedGroups),
		AudioPolicy: &policy, AllowUnverifiedAudio: allowUnverified != 0,
		PreferredSources: parseStringList(preferredSources), PreferredCodecs: parseStringList(preferredCodecs),
	}, nil
}

func (s *Service) knownTitles(ctx context.Context, item catalog.Item) []string {
	titles := []string{item.Title}
	seen := map[string]bool{item.Title: true}
	add := func(value string) {
		if value != "" && !seen[value] {
			seen[value] = true
			titles = append(titles, value)
		}
	}
	if s.metadata == nil {
		return titles
	}
	ext := metadata.ExternalIds{}
	if item.TMDBID != nil && *item.TMDBID != 0 {
		ext.Tmdb = int(*item.TMDBID)
	}
	if item.TVDBID != nil && *item.TVDBID != 0 {
		ext.Tvdb = int(*item.TVDBID)
	}
	if item.IMDBID != nil {
		ext.Imdb = *item.IMDBID
	}
	var meta *metadata.MetadataItem
	var err error
	if item.Kind == "movie" {
		meta, err = s.metadata.GetMovie(ctx, ext, metadata.PriorityMatching)
	} else {
		meta, err = s.metadata.GetSeries(ctx, ext, metadata.PriorityMatching)
	}
	if err == nil && meta != nil {
		add(meta.OriginalTitle)
		for _, alternate := range meta.AlternateTitles {
			add(alternate.Title)
		}
	}
	return titles
}

func convertAbsoluteMap(source map[int]catalog.AbsoluteEpisode) map[int]evaluation.EpisodePoint {
	if source == nil {
		return nil
	}
	out := make(map[int]evaluation.EpisodePoint, len(source))
	for key, value := range source {
		out[key] = evaluation.EpisodePoint{Season: value.Season, Episode: value.Episode}
	}
	return out
}

func (s *Service) absoluteTargetData(ctx context.Context, itemID string, target *evaluation.EpisodeTarget) error {
	absolute, err := s.catalog.AbsoluteMap(ctx, itemID)
	if err != nil {
		return err
	}
	offsets, err := s.catalog.SeasonOffsets(ctx, itemID)
	if err != nil {
		return err
	}
	target.AbsoluteNumbers = convertAbsoluteMap(absolute)
	target.SeasonOffsets = offsets
	return nil
}

// SearchForItem searches indexers for a library item and evaluates hits.
func (s *Service) SearchForItem(ctx context.Context, itemID string, opts SearchOptions) (SearchResponse, error) {
	item, err := s.catalog.GetItem(ctx, itemID)
	if err != nil {
		return SearchResponse{}, err
	}
	profile, formats, releaseProfile, err := s.evaluationSetup(ctx, item)
	if err != nil {
		return SearchResponse{}, err
	}
	kind := item.Kind
	var episodes *evaluation.EpisodeTarget
	var absoluteEpisode *int
	if isEpisodicKind(kind) {
		scope := opts.Scope
		if scope == "" {
			scope = "auto"
		}
		if scope == "series" {
			allEpisodes, err := s.catalog.Episodes(ctx, itemID, nil)
			if err != nil {
				return SearchResponse{}, err
			}
			firstSeason := 1
			if len(allEpisodes) > 0 {
				firstSeason = allEpisodes[0].SeasonNumber
				for _, episode := range allEpisodes {
					if episode.SeasonNumber < firstSeason {
						firstSeason = episode.SeasonNumber
					}
				}
			}
			episodes = &evaluation.EpisodeTarget{Season: firstSeason, Episodes: []int{}, SeasonPackAllowed: false, CompleteSeriesAllowed: true}
		} else if scope == "season" {
			if opts.Season != nil {
				season := *opts.Season
				allEpisodes, err := s.catalog.Episodes(ctx, itemID, nil)
				if err != nil {
					return SearchResponse{}, err
				}
				numbers := []int{}
				for _, episode := range allEpisodes {
					if episode.SeasonNumber == season {
						numbers = append(numbers, episode.EpisodeNumber)
					}
				}
				episodes = &evaluation.EpisodeTarget{Season: season, Episodes: numbers, SeasonPackAllowed: true, CompleteSeriesAllowed: false}
				if usesAbsoluteNumbering(kind) {
					if err := s.absoluteTargetData(ctx, itemID, episodes); err != nil {
						return SearchResponse{}, err
					}
				}
			}
		} else if scope == "episode" || (opts.Season != nil && opts.Episode != nil) {
			if opts.Season == nil || opts.Episode == nil {
				episodes = nil
			} else {
				season := *opts.Season
				episode := *opts.Episode
				var offsets map[int]int
				if usesAbsoluteNumbering(kind) {
					offsets, err = s.catalog.SeasonOffsets(ctx, itemID)
					if err != nil {
						return SearchResponse{}, err
					}
				}
				episodes = &evaluation.EpisodeTarget{
					Season: season, Episodes: []int{episode}, SeasonOffsets: offsets,
					SeasonPackAllowed: false, CompleteSeriesAllowed: false,
				}
				if usesAbsoluteNumbering(kind) {
					var absolute sql.NullInt64
					rowErr := s.db.QueryRow(ctx,
						`SELECT absolute_number FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
						itemID, season, episode).Scan(&absolute)
					if rowErr == nil && absolute.Valid {
						value := int(absolute.Int64)
						absoluteEpisode = &value
					} else if offsets != nil {
						value := offsets[season] + episode
						absoluteEpisode = &value
					}
				}
			}
		} else {
			now := s.now()
			allEpisodes, err := s.catalog.Episodes(ctx, itemID, nil)
			if err != nil {
				return SearchResponse{}, err
			}
			missing := []catalog.EpisodeRow{}
			for _, episode := range allEpisodes {
				if episode.Monitored && !episode.HasFile && (episode.AirDate == nil || *episode.AirDate <= now) {
					missing = append(missing, episode)
				}
			}
			if len(missing) > 0 {
				input := make([]MissingEpisode, 0, len(missing))
				for _, episode := range missing {
					input = append(input, MissingEpisode{SeasonNumber: episode.SeasonNumber, EpisodeNumber: episode.EpisodeNumber, AirDate: episode.AirDate})
				}
				latest := SelectLatestMissing(input)
				season := latest.Season
				episodes = &evaluation.EpisodeTarget{
					Season: season, Episodes: latest.Episodes,
				}
				if usesAbsoluteNumbering(kind) {
					if err := s.absoluteTargetData(ctx, itemID, episodes); err != nil {
						return SearchResponse{}, err
					}
				}
				seasonEpisodeCount := 0
				seasonMissingCount := 0
				for _, episode := range allEpisodes {
					if episode.SeasonNumber == season {
						seasonEpisodeCount++
					}
				}
				for _, episode := range missing {
					if episode.SeasonNumber == season {
						seasonMissingCount++
					}
				}
				episodes.SeasonPackAllowed = seasonEpisodeCount > 0 && seasonMissingCount == seasonEpisodeCount
				episodes.CompleteSeriesAllowed = len(allEpisodes) > 0 && len(missing) == len(allEpisodes)
				if usesAbsoluteNumbering(kind) && episodes.SeasonOffsets != nil && len(latest.Episodes) > 0 {
					value := episodes.SeasonOffsets[season] + latest.Episodes[0]
					absoluteEpisode = &value
				}
			} else {
				episodes = &evaluation.EpisodeTarget{Season: 0, Episodes: []int{}, SeasonPackAllowed: false, CompleteSeriesAllowed: false}
			}
		}
	}
	request := indexers.SearchRequest{Query: item.Title, MediaType: kind}
	if item.IMDBID != nil {
		request.ImdbID = *item.IMDBID
	}
	if item.TVDBID != nil {
		request.TvdbID = strconv.FormatInt(*item.TVDBID, 10)
	}
	if item.TMDBID != nil {
		request.TmdbID = strconv.FormatInt(*item.TMDBID, 10)
	}
	if opts.Scope != "series" && episodes != nil {
		season := episodes.Season
		request.Season = &season
	}
	if opts.Scope != "season" && opts.Scope != "series" && episodes != nil && len(episodes.Episodes) > 0 {
		episode := episodes.Episodes[0]
		request.Episode = &episode
	}
	if usesAbsoluteNumbering(kind) {
		request.AbsoluteEpisode = absoluteEpisode
	}
	if opts.Scope == "series" {
		request.PackType = "series"
	} else if opts.Scope == "season" {
		request.PackType = "season"
	}
	limit := 100
	if opts.Limit != nil {
		limit = *opts.Limit
	}
	request.Limit = &limit
	outcome, err := s.indexers.Search(ctx, kind, request)
	if err != nil {
		return SearchResponse{}, err
	}
	knownTitles := s.knownTitles(ctx, item)
	hits := []SearchHit{}
	for _, raw := range outcome.Results {
		parsed := indexers.ToParsedRelease(raw, knownTitles)
		if parsed.CleanTitle == "" {
			continue
		}
		indexerID := raw.IndexerID
		priority := raw.IndexerPriority
		ageDays := float64(s.now()-raw.PublishDate) / 86_400_000
		var evalOptions *evaluation.EvaluationOptions
		if releaseProfile != nil {
			allowed := releaseProfile.AllowUnverifiedAudio
			evalOptions = &evaluation.EvaluationOptions{AllowUnverifiedAudio: &allowed}
		}
		result := evaluation.EvaluateRelease(evaluation.EvaluationInput{
			Candidate: evaluation.ReleaseCandidate{
				Release: parsed, IndexerID: &indexerID, IndexerPriority: &priority, AgeDays: &ageDays,
			},
			MediaType: kind, Title: evaluation.TitleTarget{Titles: knownTitles, Year: item.Year},
			Episodes: episodes, Profile: profile, CustomFormats: formats, ReleaseProfile: releaseProfile, Options: evalOptions,
		})
		hits = append(hits, SearchHit{Release: parsed, Raw: raw, Evaluation: result})
	}
	if err := s.persistDecisions(ctx, itemID, episodes, hits); err != nil {
		return SearchResponse{}, err
	}
	visible := hits
	if opts.Scope == "series" {
		visible = []SearchHit{}
		for _, hit := range hits {
			if hit.Release.IsCompleteSeries || hit.Release.IsBatch || hit.Release.IsSeasonPack {
				visible = append(visible, hit)
			}
		}
	}
	sort.SliceStable(visible, func(i, j int) bool {
		if visible[i].Evaluation.Accepted != visible[j].Evaluation.Accepted {
			return visible[i].Evaluation.Accepted
		}
		return visible[i].Evaluation.Score > visible[j].Evaluation.Score
	})
	errorsList := outcome.Errors
	if errorsList == nil {
		errorsList = []indexers.SearchError{}
	}
	return SearchResponse{
		ItemID: itemID, Title: item.Title, Hits: visible, Errors: errorsList, SearchedAt: s.now(),
	}, nil
}

func (s *Service) persistDecisions(ctx context.Context, itemID string, episodes *evaluation.EpisodeTarget, hits []SearchHit) error {
	if len(hits) == 0 {
		return nil
	}
	now := s.now()
	limit := len(hits)
	if limit > 300 {
		limit = 300
	}
	return s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		for _, hit := range hits[:limit] {
			q := quality.ResolveQuality(hit.Release, nil)
			payload := map[string]any{
				"title":    hit.Release.Title,
				"size":     hit.Release.SizeBytes,
				"quality":  q.Name,
				"episodes": hit.Release.Episodes,
				"audio":    hit.Release.AudioLanguages,
			}
			if episodes != nil {
				payload["season"] = episodes.Season
			}
			if hit.Release.ReleaseGroup != nil {
				payload["releaseGroup"] = *hit.Release.ReleaseGroup
			}
			releaseJSON, _ := json.Marshal(payload)
			reasonsJSON, _ := json.Marshal(hit.Evaluation.Reasons)
			accepted := 0
			if hit.Evaluation.Accepted {
				accepted = 1
			}
			if _, err := tx.Exec(ctx,
				`INSERT INTO release_decisions (id, item_id, episode_id, version_id, source, indexer_id, release, score, accepted, reasons, created_at)
				 VALUES (?, ?, NULL, NULL, ?, ?, ?, ?, ?, ?, ?)`,
				ids.NewULID(), itemID, "search", hit.Raw.IndexerID, string(releaseJSON),
				hit.Evaluation.Score, accepted, string(reasonsJSON), now); err != nil {
				return err
			}
		}
		return nil
	})
}

// EvaluateAnnouncedRelease evaluates an announced release against a library item.
func (s *Service) EvaluateAnnouncedRelease(ctx context.Context, itemID string, rel release.ParsedRelease) (*AnnouncedReleaseEvaluation, error) {
	item, err := s.catalog.GetItem(ctx, itemID)
	if err != nil {
		return nil, err
	}
	if !item.Monitored {
		return nil, nil
	}
	target, err := s.announcedTarget(ctx, item, rel)
	if err != nil {
		return nil, err
	}
	if target == nil {
		return nil, nil
	}
	profile, formats, releaseProfile, err := s.evaluationSetup(ctx, item)
	if err != nil {
		return nil, err
	}
	knownTitles := s.knownTitles(ctx, item)
	ageDays := 0.0
	if rel.PublishDate != nil {
		ageDays = float64(s.now()-*rel.PublishDate) / 86_400_000
	}
	var evalOptions *evaluation.EvaluationOptions
	if releaseProfile != nil {
		allowed := releaseProfile.AllowUnverifiedAudio
		evalOptions = &evaluation.EvaluationOptions{AllowUnverifiedAudio: &allowed}
	}
	result := evaluation.EvaluateRelease(evaluation.EvaluationInput{
		Candidate: evaluation.ReleaseCandidate{Release: rel, IndexerID: rel.IndexerID, AgeDays: &ageDays},
		MediaType: item.Kind, Title: evaluation.TitleTarget{Titles: knownTitles, Year: item.Year},
		Episodes: target.episodes, Profile: profile, CustomFormats: formats, ReleaseProfile: releaseProfile, Options: evalOptions,
	})
	return &AnnouncedReleaseEvaluation{
		Item: item, Evaluation: result, Target: target.episodes, EpisodeIDs: target.episodeIDs,
		Season: target.season, Label: target.label,
	}, nil
}

type announcedTargetResult struct {
	episodes   *evaluation.EpisodeTarget
	episodeIDs []string
	season     *int
	label      string
}

func (s *Service) announcedTarget(ctx context.Context, item catalog.Item, rel release.ParsedRelease) (*announcedTargetResult, error) {
	if item.Kind == "movie" {
		if rel.MediaType != release.MediaMovie {
			return nil, nil
		}
		var path string
		err := s.db.QueryRow(ctx, `SELECT path FROM media_files WHERE item_id = ? AND status != 'missing' LIMIT 1`, item.ID).Scan(&path)
		if err == nil {
			return nil, nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return nil, err
		}
		return &announcedTargetResult{episodeIDs: []string{}, label: item.Title}, nil
	}
	all, err := s.catalog.Episodes(ctx, item.ID, nil)
	if err != nil {
		return nil, err
	}
	if len(all) == 0 {
		return nil, nil
	}
	missing := []catalog.EpisodeRow{}
	for _, episode := range all {
		if episode.Monitored && !episode.HasFile {
			missing = append(missing, episode)
		}
	}
	if len(missing) == 0 {
		return nil, nil
	}
	if rel.IsCompleteSeries || rel.IsBatch || rel.IsSeasonPack {
		var season *int
		if !rel.IsCompleteSeries {
			season = rel.Season
		}
		if season == nil && !rel.IsCompleteSeries {
			return nil, nil
		}
		scopeAll := all
		scopeMissing := missing
		if season != nil {
			scopeAll = []catalog.EpisodeRow{}
			for _, episode := range all {
				if episode.SeasonNumber == *season {
					scopeAll = append(scopeAll, episode)
				}
			}
			scopeMissing = []catalog.EpisodeRow{}
			for _, episode := range missing {
				if episode.SeasonNumber == *season {
					scopeMissing = append(scopeMissing, episode)
				}
			}
		}
		if len(scopeMissing) == 0 {
			return nil, nil
		}
		targetSeason := scopeMissing[0].SeasonNumber
		if season != nil {
			targetSeason = *season
		}
		numbers := make([]int, 0, len(scopeMissing))
		episodeIDs := make([]string, 0, len(scopeMissing))
		for _, episode := range scopeMissing {
			numbers = append(numbers, episode.EpisodeNumber)
			episodeIDs = append(episodeIDs, episode.ID)
		}
		target := &evaluation.EpisodeTarget{
			Season: targetSeason, Episodes: numbers,
			SeasonPackAllowed:     !rel.IsCompleteSeries && len(scopeMissing) == len(scopeAll),
			CompleteSeriesAllowed: rel.IsCompleteSeries && len(missing) == len(all),
		}
		if usesAbsoluteNumbering(item.Kind) {
			if err := s.absoluteTargetData(ctx, item.ID, target); err != nil {
				return nil, err
			}
		}
		label := "complete series"
		if !rel.IsCompleteSeries {
			label = fmt.Sprintf("S%02d pack", *season)
		}
		return &announcedTargetResult{episodes: target, episodeIDs: episodeIDs, season: &targetSeason, label: label}, nil
	}
	matched := []catalog.EpisodeRow{}
	hasMatched := func(id string) bool {
		for _, episode := range matched {
			if episode.ID == id {
				return true
			}
		}
		return false
	}
	for _, episodeNumber := range rel.Episodes {
		var row *catalog.EpisodeRow
		if rel.Season != nil {
			for i := range missing {
				if missing[i].SeasonNumber == *rel.Season && missing[i].EpisodeNumber == episodeNumber {
					row = &missing[i]
					break
				}
			}
		}
		if row == nil {
			for i := range missing {
				if missing[i].AbsoluteNumber != nil && *missing[i].AbsoluteNumber == episodeNumber {
					row = &missing[i]
					break
				}
			}
		}
		if row == nil {
			for i := range missing {
				if missing[i].SeasonNumber == 1 && missing[i].EpisodeNumber == episodeNumber {
					row = &missing[i]
					break
				}
			}
		}
		if row != nil && !hasMatched(row.ID) {
			matched = append(matched, *row)
		}
	}
	if len(matched) == 0 {
		return nil, nil
	}
	season := matched[0].SeasonNumber
	numbers := []int{}
	episodeIDs := []string{}
	for _, episode := range matched {
		episodeIDs = append(episodeIDs, episode.ID)
		if episode.SeasonNumber == season {
			numbers = append(numbers, episode.EpisodeNumber)
		}
	}
	target := &evaluation.EpisodeTarget{Season: season, Episodes: numbers, SeasonPackAllowed: false, CompleteSeriesAllowed: false}
	if usesAbsoluteNumbering(item.Kind) {
		if err := s.absoluteTargetData(ctx, item.ID, target); err != nil {
			return nil, err
		}
	}
	formattedEpisodes := make([]string, 0, len(numbers))
	for _, number := range numbers {
		formattedEpisodes = append(formattedEpisodes, fmt.Sprintf("%02d", number))
	}
	label := fmt.Sprintf("S%02dE%s", season, strings.Join(formattedEpisodes, ", E"))
	return &announcedTargetResult{episodes: target, episodeIDs: episodeIDs, season: &season, label: label}, nil
}
