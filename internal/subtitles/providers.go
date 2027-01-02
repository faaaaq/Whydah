package subtitles

import "context"

// SearchOptions are the provider-independent search filters.
type SearchOptions struct {
	ImdbID        *string `json:"imdbId,omitempty"`
	TmdbID        *int    `json:"tmdbId,omitempty"`
	TvdbID        *int    `json:"tvdbId,omitempty"`
	Title         *string `json:"title,omitempty"`
	Year          *int    `json:"year,omitempty"`
	Language      string  `json:"language"`
	SeasonNumber  *int    `json:"seasonNumber,omitempty"`
	EpisodeNumber *int    `json:"episodeNumber,omitempty"`
	VideoHash     *string `json:"videoHash,omitempty"`
	VideoSize     *int64  `json:"videoSize,omitempty"`
	Limit         *int    `json:"limit,omitempty"`
	Page          *int    `json:"page,omitempty"`
	ProviderID    *string `json:"providerId,omitempty"`
}

// SubtitleProviderAdapter is implemented by subtitle providers.
type SubtitleProviderAdapter interface {
	ID() string
	Name() string
	Search(ctx context.Context, opts SearchOptions) ([]SubtitleSearchResult, error)
	Download(ctx context.Context, id, providerID string) (SubtitleDownload, error)
	Test(ctx context.Context) error
}
