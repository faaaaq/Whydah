// Package metadata ports packages/core/src/metadata (service + TMDB/TVDB
// providers) with the same caching, rate limiting, and circuit breaker
// behaviour.
package metadata

import "context"

// Kind identifies the library item kind a metadata lookup targets.
type Kind string

const (
	KindMovie  Kind = "movie"
	KindSeries Kind = "series"
	KindAnime  Kind = "anime"
)

// Capability describes an operation a metadata provider supports.
type Capability string

const (
	CapabilitySearch   Capability = "search"
	CapabilityMovie    Capability = "movie"
	CapabilitySeries   Capability = "series"
	CapabilityEpisodes Capability = "episodes"
	CapabilitySeason   Capability = "season"
	CapabilityTrending Capability = "trending"
	CapabilityDiscover Capability = "discover"
	CapabilityAnime    Capability = "anime"
	CapabilityCredits  Capability = "credits"
	CapabilityPeople   Capability = "people"
)

// Priority controls queue ordering for provider calls.
type Priority string

const (
	PriorityUser        Priority = "user"
	PriorityImport      Priority = "import"
	PriorityMatching    Priority = "matching"
	PriorityNewItem     Priority = "newItem"
	PriorityRefresh     Priority = "refresh"
	PriorityArtwork     Priority = "artwork"
	PriorityMaintenance Priority = "maintenance"
)

var priorityWeight = map[Priority]int{
	PriorityUser:        0,
	PriorityImport:      1,
	PriorityMatching:    2,
	PriorityNewItem:     3,
	PriorityRefresh:     4,
	PriorityArtwork:     5,
	PriorityMaintenance: 6,
}

// ImageRef is an artwork reference.
type ImageRef struct {
	URL      string `json:"url"`
	Type     string `json:"type"`
	Language string `json:"language,omitempty"`
	Width    int    `json:"width,omitempty"`
	Height   int    `json:"height,omitempty"`
}

// ExternalIds holds provider ids for a title.
type ExternalIds struct {
	Tmdb    int    `json:"tmdb,omitempty"`
	Tvdb    int    `json:"tvdb,omitempty"`
	Anidb   int    `json:"anidb,omitempty"`
	Imdb    string `json:"imdb,omitempty"`
	Mal     int    `json:"mal,omitempty"`
	AniList int    `json:"aniList,omitempty"`
}

// AlternateTitle is a localized/alternate title.
type AlternateTitle struct {
	Title    string `json:"title"`
	Language string `json:"language,omitempty"`
}

// MovieReleaseDates holds date strings by release type.
type MovieReleaseDates struct {
	Theatrical string `json:"theatrical,omitempty"`
	Digital    string `json:"digital,omitempty"`
	Physical   string `json:"physical,omitempty"`
}

// CollectionRef is the collection reference attached to a movie.
type CollectionRef struct {
	ID       int    `json:"id"`
	Name     string `json:"name"`
	Poster   string `json:"poster,omitempty"`
	Backdrop string `json:"backdrop,omitempty"`
}

// MetadataItem is the normalized title metadata returned by providers.
type MetadataItem struct {
	Provider        string             `json:"provider"`
	Kind            Kind               `json:"kind"`
	IDs             ExternalIds        `json:"ids"`
	Title           string             `json:"title"`
	OriginalTitle   string             `json:"originalTitle,omitempty"`
	SortTitle       string             `json:"sortTitle,omitempty"`
	AlternateTitles []AlternateTitle   `json:"alternateTitles"`
	Year            *int               `json:"year,omitempty"`
	Status          string             `json:"status,omitempty"`
	Overview        string             `json:"overview,omitempty"`
	RuntimeMinutes  *int               `json:"runtimeMinutes,omitempty"`
	Genres          []string           `json:"genres"`
	Networks        []string           `json:"networks,omitempty"`
	Studios         []string           `json:"studios,omitempty"`
	Rating          *float64           `json:"rating,omitempty"`
	Votes           *int               `json:"votes,omitempty"`
	Certification   string             `json:"certification,omitempty"`
	ReleaseDate     string             `json:"releaseDate,omitempty"`
	ReleaseDates    *MovieReleaseDates `json:"releaseDates,omitempty"`
	FirstAirDate    string             `json:"firstAirDate,omitempty"`
	Images          []ImageRef         `json:"images"`
	Seasons         *int               `json:"seasons,omitempty"`
	EpisodeCount    *int               `json:"episodeCount,omitempty"`
	AnimeType       string             `json:"animeType,omitempty"`
	Collection      *CollectionRef     `json:"collection,omitempty"`
}

// MetadataCollectionPart is one movie in a collection.
type MetadataCollectionPart struct {
	TmdbID   int      `json:"tmdbId"`
	Title    string   `json:"title"`
	Year     *int     `json:"year,omitempty"`
	Poster   string   `json:"poster,omitempty"`
	Overview string   `json:"overview,omitempty"`
	Rating   *float64 `json:"rating,omitempty"`
	Votes    *int     `json:"votes,omitempty"`
}

// MetadataCollection is a movie collection.
type MetadataCollection struct {
	ID       int                      `json:"id"`
	Name     string                   `json:"name"`
	Overview string                   `json:"overview,omitempty"`
	Poster   string                   `json:"poster,omitempty"`
	Backdrop string                   `json:"backdrop,omitempty"`
	Parts    []MetadataCollectionPart `json:"parts"`
}

// EpisodeMetadata is one episode's metadata.
type EpisodeMetadata struct {
	Provider       string      `json:"provider"`
	IDs            ExternalIds `json:"ids"`
	Season         int         `json:"season"`
	Episode        int         `json:"episode"`
	Absolute       *int        `json:"absolute,omitempty"`
	Title          string      `json:"title"`
	Overview       string      `json:"overview,omitempty"`
	AirDate        string      `json:"airDate,omitempty"`
	RuntimeMinutes *int        `json:"runtimeMinutes,omitempty"`
	Images         []ImageRef  `json:"images"`
}

// SearchResult is a normalized search/trending/discover result.
type SearchResult struct {
	Provider      string      `json:"provider"`
	IDs           ExternalIds `json:"ids"`
	Title         string      `json:"title"`
	OriginalTitle string      `json:"originalTitle,omitempty"`
	Year          *int        `json:"year,omitempty"`
	Overview      string      `json:"overview,omitempty"`
	Poster        string      `json:"poster,omitempty"`
	Kind          Kind        `json:"kind"`
	Popularity    *float64    `json:"popularity,omitempty"`
}

// CastMember is one cast credit.
type CastMember struct {
	TmdbPersonID *int   `json:"tmdbPersonId,omitempty"`
	Name         string `json:"name"`
	Character    string `json:"character,omitempty"`
	Order        int    `json:"order"`
	ProfileURL   string `json:"profileUrl,omitempty"`
}

// CrewMember is one crew credit.
type CrewMember struct {
	TmdbPersonID *int   `json:"tmdbPersonId,omitempty"`
	Name         string `json:"name"`
	Job          string `json:"job"`
	Department   string `json:"department,omitempty"`
	ProfileURL   string `json:"profileUrl,omitempty"`
}

// TitleCredits holds cast and crew for a title.
type TitleCredits struct {
	Cast []CastMember `json:"cast"`
	Crew []CrewMember `json:"crew"`
}

// PersonSearchResult is a person search result.
type PersonSearchResult struct {
	Provider           string   `json:"provider"`
	TmdbID             int      `json:"tmdbId"`
	Name               string   `json:"name"`
	ProfileURL         string   `json:"profileUrl,omitempty"`
	KnownForDepartment string   `json:"knownForDepartment,omitempty"`
	KnownFor           []string `json:"knownFor"`
	Popularity         *float64 `json:"popularity,omitempty"`
}

// PersonCredit is one credit on a person's filmography.
type PersonCredit struct {
	TmdbID        int    `json:"tmdbId"`
	MediaType     string `json:"mediaType"`
	Title         string `json:"title"`
	Year          *int   `json:"year,omitempty"`
	Character     string `json:"character,omitempty"`
	VoteCount     *int   `json:"voteCount,omitempty"`
	ReleaseDate   string `json:"releaseDate,omitempty"`
	Poster        string `json:"poster,omitempty"`
	InLibrary     bool   `json:"inLibrary,omitempty"`
	LibraryItemID string `json:"libraryItemId,omitempty"`
	LibraryKind   string `json:"libraryKind,omitempty"`
}

// PersonDetails is a person with combined credits.
type PersonDetails struct {
	Provider           string         `json:"provider"`
	TmdbID             int            `json:"tmdbId"`
	Name               string         `json:"name"`
	Biography          string         `json:"biography,omitempty"`
	Birthday           string         `json:"birthday,omitempty"`
	Deathday           string         `json:"deathday,omitempty"`
	PlaceOfBirth       string         `json:"placeOfBirth,omitempty"`
	KnownForDepartment string         `json:"knownForDepartment,omitempty"`
	ProfileURL         string         `json:"profileUrl,omitempty"`
	Popularity         *float64       `json:"popularity,omitempty"`
	Movies             []PersonCredit `json:"movies"`
	Shows              []PersonCredit `json:"shows"`
}

// Provider is the base metadata provider contract.
type Provider interface {
	ID() string
	Version() string
	Label() string
	Capabilities() []Capability
	DefaultPriority() int
	Search(ctx context.Context, query string, kind Kind) ([]SearchResult, error)
	GetMovie(ctx context.Context, ids ExternalIds) (*MetadataItem, error)
	GetSeries(ctx context.Context, ids ExternalIds) (*MetadataItem, error)
	GetEpisodes(ctx context.Context, ids ExternalIds, season int) ([]EpisodeMetadata, error)
}

// Optional provider capabilities.
type CollectionProvider interface {
	GetCollection(ctx context.Context, collectionID int) (*MetadataCollection, error)
}

type ReleaseDatesProvider interface {
	GetMovieReleaseDates(ctx context.Context, ids ExternalIds) (*MovieReleaseDates, error)
}

type TrendingProvider interface {
	Trending(ctx context.Context, kind Kind, window string) ([]SearchResult, error)
}

type PopularProvider interface {
	Popular(ctx context.Context, kind Kind) ([]SearchResult, error)
}

type DiscoverProvider interface {
	Discover(ctx context.Context, params map[string]string) ([]SearchResult, error)
}

type RecommendationsProvider interface {
	Recommendations(ctx context.Context, ids ExternalIds, kind Kind) ([]SearchResult, error)
}

type ArtworkProvider interface {
	GetArtwork(ctx context.Context, ids ExternalIds, kind Kind) ([]ImageRef, error)
}

type CreditsProvider interface {
	GetCredits(ctx context.Context, ids ExternalIds, kind Kind) (*TitleCredits, error)
}

type PeopleSearchProvider interface {
	SearchPeople(ctx context.Context, query string, page int) ([]PersonSearchResult, error)
}

type PopularPeopleProvider interface {
	PopularPeople(ctx context.Context, page int) ([]PersonSearchResult, error)
}

type PersonProvider interface {
	GetPerson(ctx context.Context, tmdbID int) (*PersonDetails, error)
}

func hasCapability(provider Provider, capability Capability) bool {
	for _, candidate := range provider.Capabilities() {
		if candidate == capability {
			return true
		}
	}
	return false
}

func intPtr(v int) *int           { return &v }
func floatPtr(v float64) *float64 { return &v }
