// Package indexers ports packages/core/src/indexers: torznab/newznab, Nyaa
// and IPTorrents adapters plus the IndexerService persistence layer.
package indexers

import "context"

// Limits is the caps limit block.
type Limits struct {
	Default int `json:"default"`
	Max     int `json:"max"`
}

// Caps describes an indexer's search capabilities.
type Caps struct {
	Search       bool     `json:"search"`
	TvSearch     bool     `json:"tvSearch"`
	MovieSearch  bool     `json:"movieSearch"`
	MusicSearch  bool     `json:"musicSearch"`
	BookSearch   bool     `json:"bookSearch"`
	AnimeSearch  bool     `json:"animeSearch,omitempty"`
	TvRss        bool     `json:"tvRss"`
	MovieRss     bool     `json:"movieRss"`
	Categories   []int    `json:"categories"`
	Limits       *Limits  `json:"limits,omitempty"`
	SearchParams []string `json:"searchParams,omitempty"`
}

// Config is an indexer row. SecretSettings is only populated for internal
// service calls and is never serialized.
type Config struct {
	ID             string         `json:"id"`
	Name           string         `json:"name"`
	Kind           string         `json:"kind"`
	BaseURL        string         `json:"baseUrl"`
	APIKey         *string        `json:"apiKey,omitempty"`
	Categories     any            `json:"categories"`
	Settings       any            `json:"settings"`
	Priority       int            `json:"priority"`
	Enabled        bool           `json:"enabled"`
	EnableMovies   bool           `json:"enableMovies"`
	EnableTv       bool           `json:"enableTv"`
	EnableAnime    bool           `json:"enableAnime"`
	Health         any            `json:"health"`
	LastTestAt     *int64         `json:"lastTestAt"`
	HasCredentials bool           `json:"hasCredentials"`
	SecretSettings map[string]any `json:"-"`
	Caps           any            `json:"-"`
}

// Secrets are the encrypted per-indexer settings.
type Secrets map[string]any

// SearchRequest is passed to indexer adapters.
type SearchRequest struct {
	Query           string
	MediaType       string
	ImdbID          string
	TvdbID          string
	TmdbID          string
	AnidbID         string
	Season          *int
	Episode         *int
	Categories      []int
	Limit           *int
	Offset          *int
	AbsoluteEpisode *int
	PackType        string
}

// Result is one indexer search result.
type Result struct {
	Title           string            `json:"title"`
	GUID            string            `json:"guid"`
	DownloadURL     string            `json:"downloadUrl,omitempty"`
	InfoURL         string            `json:"infoUrl,omitempty"`
	MagnetURL       string            `json:"magnetUrl,omitempty"`
	InfoHash        string            `json:"infoHash,omitempty"`
	Size            int64             `json:"size"`
	PublishDate     int64             `json:"publishDate"`
	Categories      []int             `json:"categories"`
	IndexerID       string            `json:"indexerId"`
	IndexerName     string            `json:"indexerName"`
	IndexerPriority int               `json:"indexerPriority"`
	Seeders         *int              `json:"seeders,omitempty"`
	Leechers        *int              `json:"leechers,omitempty"`
	Grabs           *int              `json:"grabs,omitempty"`
	Freeleech       bool              `json:"freeleech"`
	Flags           []string          `json:"flags"`
	Attributes      map[string]string `json:"attributes"`
}

// TestResult is the adapter health check result.
type TestResult struct {
	OK    bool   `json:"ok"`
	Caps  *Caps  `json:"caps,omitempty"`
	Error string `json:"error,omitempty"`
}

// Adapter is an indexer adapter.
type Adapter interface {
	Caps(ctx context.Context) (Caps, error)
	Test(ctx context.Context) TestResult
	Search(ctx context.Context, request SearchRequest) ([]Result, error)
	RSS(ctx context.Context, categories []int) ([]Result, error)
}

// TorrentFetcher downloads a .torrent file with the adapter's session.
type TorrentFetcher interface {
	FetchTorrent(ctx context.Context, rawURL string) ([]byte, error)
}

// TitleResolver looks up a single best result by title.
type TitleResolver interface {
	ResolveByTitle(ctx context.Context, title string) (*Result, error)
}

// SaveInput is the service.save input.
type SaveInput struct {
	ID           *string
	Name         string
	Kind         string
	BaseURL      string
	APIKey       *string
	Categories   any
	Settings     any
	SettingsSet  bool
	Secrets      Secrets
	SecretsSet   bool
	Priority     int
	Enabled      *bool
	EnableMovies *bool
	EnableTv     *bool
	EnableAnime  *bool
}

var _ = context.Background
