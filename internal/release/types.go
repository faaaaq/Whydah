// Package release ports packages/core/src/release/parser.ts.
package release

// MediaType values.
const (
	MediaMovie  = "movie"
	MediaSeries = "series"
	MediaAnime  = "anime"
)

// AudioLanguageEvidence describes one inferred audio language.
type AudioLanguageEvidence struct {
	Language   string `json:"language"`
	Source     string `json:"source"`
	Confidence string `json:"confidence"`
	Detail     string `json:"detail,omitempty"`
}

// ParsedRelease mirrors ParsedRelease in release/types.ts.
type ParsedRelease struct {
	Title             string                  `json:"title"`
	CleanTitle        string                  `json:"cleanTitle"`
	Year              *int                    `json:"year,omitempty"`
	MediaType         string                  `json:"mediaType"`
	Season            *int                    `json:"season,omitempty"`
	Episodes          []int                   `json:"episodes"`
	AbsoluteEpisodes  []int                   `json:"absoluteEpisodes"`
	IsSeasonPack      bool                    `json:"isSeasonPack"`
	IsBatch           bool                    `json:"isBatch"`
	IsCompleteSeries  bool                    `json:"isCompleteSeries"`
	Edition           *string                 `json:"edition,omitempty"`
	Resolution        int                     `json:"resolution"`
	Source            string                  `json:"source"`
	VideoCodec        string                  `json:"videoCodec"`
	AudioCodec        string                  `json:"audioCodec"`
	AudioChannels     *string                 `json:"audioChannels,omitempty"`
	Hdr               string                  `json:"hdr"`
	IsRemux           bool                    `json:"isRemux"`
	IsProper          bool                    `json:"isProper"`
	IsRepack          bool                    `json:"isRepack"`
	IsReal            bool                    `json:"isReal"`
	IsUncensored      bool                    `json:"isUncensored,omitempty"`
	IsCensored        bool                    `json:"isCensored,omitempty"`
	IsDualAudio       bool                    `json:"isDualAudio"`
	IsMultiAudio      bool                    `json:"isMultiAudio"`
	AudioLanguages    []AudioLanguageEvidence `json:"audioLanguages"`
	SubtitleLanguages []string                `json:"subtitleLanguages"`
	ReleaseGroup      *string                 `json:"releaseGroup,omitempty"`
	Container         *string                 `json:"container,omitempty"`
	SizeBytes         int64                   `json:"sizeBytes"`
	PublishDate       *int64                  `json:"publishDate,omitempty"`
	DownloadURL       *string                 `json:"downloadUrl,omitempty"`
	MagnetURL         *string                 `json:"magnetUrl,omitempty"`
	InfoHash          *string                 `json:"infoHash,omitempty"`
	NzbURL            *string                 `json:"nzbUrl,omitempty"`
	IndexerID         *string                 `json:"indexerId,omitempty"`
	IndexerName       *string                 `json:"indexerName,omitempty"`
	IndexerFlags      []string                `json:"indexerFlags,omitempty"`
	Categories        []int                   `json:"categories,omitempty"`
	Freeleech         bool                    `json:"freeleech"`
	Attributes        map[string]string       `json:"attributes,omitempty"`
}

// ParseContext is the optional context for ParseReleaseName.
type ParseContext struct {
	KnownTitles []string
	MediaType   string
	Anime       bool
}

// EpisodeInfo is the output of ExtractEpisodes.
type EpisodeInfo struct {
	Season           *int
	Episodes         []int
	Absolute         []int
	IsSeasonPack     bool
	IsCompleteSeries bool
	Daily            bool
}

// TitleInfo is the output of ExtractTitle.
type TitleInfo struct {
	Title string
	Year  *int
}
