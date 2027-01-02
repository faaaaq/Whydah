// Package subtitles ports packages/core/src/subtitles: subtitle file naming
// and atomic writes, the OpenSubtitles provider adapter, search/download
// orchestration, and inventory/profile tracking.
package subtitles

// SubtitleProviderKind identifies a subtitle provider implementation.
type SubtitleProviderKind = string

// Subtitle flags.
const (
	FlagForced  = "forced"
	FlagSDH     = "sdh"
	FlagCC      = "cc"
	FlagDefault = "default"
)

// SubtitleDownload is the response from a provider download operation.
type SubtitleDownload struct {
	Language     string   `json:"language"`
	Format       string   `json:"format"`
	Flags        []string `json:"flags"`
	DownloadURL  string   `json:"downloadUrl"`
	ProviderID   string   `json:"providerId"`
	FileName     *string  `json:"fileName,omitempty"`
	Requests     *int     `json:"requests,omitempty"`
	Remaining    *int     `json:"remaining,omitempty"`
	Message      *string  `json:"message,omitempty"`
	ResetTime    *string  `json:"resetTime,omitempty"`
	ResetTimeUTC *string  `json:"resetTimeUtc,omitempty"`
}

// SubtitleProvider describes configured provider metadata.
type SubtitleProvider struct {
	ID        string         `json:"id"`
	Name      string         `json:"name"`
	Kind      string         `json:"kind"`
	APIKeyEnc *string        `json:"apiKeyEnc,omitempty"`
	Enabled   bool           `json:"enabled"`
	Settings  map[string]any `json:"settings,omitempty"`
}

// SubtitleSearchResult is one subtitle search hit.
type SubtitleSearchResult struct {
	ID                string   `json:"id"`
	ProviderID        string   `json:"providerId"`
	FileID            *int     `json:"fileId,omitempty"`
	SearchID          *string  `json:"searchId,omitempty"`
	FileName          *string  `json:"fileName,omitempty"`
	Release           *string  `json:"release,omitempty"`
	Language          string   `json:"language"`
	Format            string   `json:"format"`
	Flags             []string `json:"flags"`
	MovieName         string   `json:"movieName"`
	MovieYear         *int     `json:"movieYear,omitempty"`
	SeasonNumber      *int     `json:"seasonNumber,omitempty"`
	EpisodeNumber     *int     `json:"episodeNumber,omitempty"`
	DownloadCount     *int     `json:"downloadCount,omitempty"`
	Score             *float64 `json:"score,omitempty"`
	HearingImpaired   *bool    `json:"hearingImpaired,omitempty"`
	ForeignPartsOnly  *bool    `json:"foreignPartsOnly,omitempty"`
	AITranslated      *bool    `json:"aiTranslated,omitempty"`
	MachineTranslated *bool    `json:"machineTranslated,omitempty"`
	VideoHash         *string  `json:"videoHash,omitempty"`
	Bytes             int64    `json:"bytes"`
	DownloadURL       string   `json:"downloadUrl"`
}

// OpenSubtitlesConfig holds OpenSubtitles provider settings.
type OpenSubtitlesConfig struct {
	APIKey    string   `json:"apiKey"`
	Languages []string `json:"languages"`
	MinScore  float64  `json:"minScore"`
}

// SubtitleServiceConfig holds service-level defaults.
type SubtitleServiceConfig struct {
	Providers       []SubtitleProvider `json:"providers"`
	DefaultLanguage string             `json:"defaultLanguage"`
	AutoDownload    bool               `json:"autoDownload"`
}
