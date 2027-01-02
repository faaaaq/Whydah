package music

import "context"

// AudioCandidate mirrors acquisition/types.ts.
type AudioCandidate struct {
	ID              string `json:"id"`
	Title           string `json:"title"`
	Channel         string `json:"channel"`
	DurationSeconds int    `json:"durationSeconds"`
}

// AudioFile mirrors acquisition/types.ts.
type AudioFile struct {
	Path   string `json:"path"`
	Format string `json:"format"`
}

// AudioInspection mirrors acquisition/types.ts.
type AudioInspection struct {
	Kind    string           `json:"kind"`
	Title   string           `json:"title"`
	Channel string           `json:"channel"`
	Entries []AudioCandidate `json:"entries"`
}

// AudioSource mirrors acquisition/types.ts.
type AudioSource interface {
	Name() string
	Available(ctx context.Context) (bool, error)
	Search(ctx context.Context, query string, limit int) ([]AudioCandidate, error)
	Download(ctx context.Context, id, directory, format string) (AudioFile, error)
	Inspect(ctx context.Context, rawURL string) (AudioInspection, error)
	Owns(id string) bool
}

// AudioMatchRequest mirrors AudioMatchRequest.
type AudioMatchRequest struct {
	Title      string
	Artist     string
	Version    string
	DurationMs int64
}

// CandidateDecision mirrors CandidateDecision.
type CandidateDecision struct {
	Candidate                 AudioCandidate `json:"candidate"`
	Score                     int            `json:"score"`
	Reasons                   []string       `json:"reasons"`
	Eligible                  bool           `json:"eligible"`
	DurationDifferenceSeconds *int           `json:"durationDifferenceSeconds,omitempty"`
}

// CandidateSelection mirrors CandidateSelection.
type CandidateSelection struct {
	Chosen    *AudioCandidate     `json:"chosen"`
	Reason    string              `json:"reason"`
	Decisions []CandidateDecision `json:"decisions"`
}

// AcquireTrackInput mirrors AcquireTrackInput.
type AcquireTrackInput struct {
	TargetAlbumID      string `json:"targetAlbumId,omitempty"`
	TargetTrackID      string `json:"targetTrackId,omitempty"`
	RecordingID        string `json:"recordingId,omitempty"`
	TrackMusicBrainzID string `json:"trackMusicBrainzId,omitempty"`
	ReleaseGroupID     string `json:"releaseGroupId,omitempty"`
	Title              string `json:"title"`
	Artist             string `json:"artist"`
	Album              string `json:"album,omitempty"`
	AlbumArtist        string `json:"albumArtist,omitempty"`
	Year               *int   `json:"year,omitempty"`
	TrackNumber        int    `json:"trackNumber,omitempty"`
	DiscNumber         int    `json:"discNumber,omitempty"`
	DurationMs         int64  `json:"durationMs,omitempty"`
	CoverURL           string `json:"coverUrl,omitempty"`
	SourceURL          string `json:"sourceUrl,omitempty"`
	SearchQuery        string `json:"searchQuery,omitempty"`
}

// AudioSourcePreference mirrors AudioSourcePreference.
type AudioSourcePreference string
