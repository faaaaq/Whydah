package music

import "strings"

// TagParserVersion matches TAG_PARSER_VERSION in packages/core/src/music/types.ts.
const TagParserVersion = 2

var audioExtensions = map[string]bool{
	".mp3": true, ".flac": true, ".m4a": true, ".mp4": true, ".ogg": true, ".opus": true,
	".wav": true, ".aiff": true, ".aif": true, ".wma": true, ".alac": true,
}

// MusicArtist mirrors types.ts MusicArtist.
type MusicArtist struct {
	ID             string `json:"id"`
	MusicBrainzID  string `json:"musicbrainzId"`
	Name           string `json:"name"`
	SortName       string `json:"sortName"`
	Disambiguation string `json:"disambiguation"`
	Country        string `json:"country"`
	ArtistType     string `json:"artistType"`
	Overview       string `json:"overview"`
	ImageURL       string `json:"imageUrl"`
	Monitored      bool   `json:"monitored"`
	Status         string `json:"status"`
	CreatedAt      int64  `json:"createdAt"`
	UpdatedAt      int64  `json:"updatedAt"`
}

// MusicAlbum mirrors types.ts MusicAlbum.
type MusicAlbum struct {
	ID               string   `json:"id"`
	ArtistID         string   `json:"artistId"`
	MusicBrainzID    string   `json:"musicbrainzId"`
	TidalID          string   `json:"tidalId"`
	Title            string   `json:"title"`
	PrimaryType      string   `json:"primaryType"`
	SecondaryTypes   string   `json:"secondaryTypes"`
	Year             *int     `json:"year"`
	ReleaseDate      string   `json:"releaseDate"`
	CoverURL         string   `json:"coverUrl"`
	Monitored        bool     `json:"monitored"`
	Status           string   `json:"status"`
	DownloadProfile  *string  `json:"downloadProfile"`
	AllowLossless    *bool    `json:"allowLossless"`
	MinBitrate       *int     `json:"minBitrate"`
	PreferredFormats []string `json:"preferredFormats"`
	Revision         int      `json:"revision"`
	CreatedAt        int64    `json:"createdAt"`
	UpdatedAt        int64    `json:"updatedAt"`
}

// MusicTrack mirrors types.ts MusicTrack.
type MusicTrack struct {
	ID            string `json:"id"`
	AlbumID       string `json:"albumId"`
	MusicBrainzID string `json:"musicbrainzId"`
	TidalID       string `json:"tidalId"`
	RecordingID   string `json:"recordingId"`
	Disc          int    `json:"disc"`
	Number        int    `json:"number"`
	Title         string `json:"title"`
	DurationMs    int64  `json:"durationMs"`
	Rating        int    `json:"rating"`
	CreatedAt     int64  `json:"createdAt"`
	UpdatedAt     int64  `json:"updatedAt"`
}

// MusicFile mirrors types.ts MusicFile.
type MusicFile struct {
	ID             string  `json:"id"`
	ArtistID       string  `json:"artistId"`
	AlbumID        string  `json:"albumId"`
	TrackID        *string `json:"trackId"`
	Root           string  `json:"root"`
	RelativePath   string  `json:"relativePath"`
	SizeBytes      int64   `json:"sizeBytes"`
	Sha256         string  `json:"sha256"`
	Format         string  `json:"format"`
	Bitrate        int     `json:"bitrate"`
	SampleRate     int     `json:"sampleRate"`
	Channels       int     `json:"channels"`
	DurationMs     int64   `json:"durationMs"`
	TagJSON        string  `json:"tagJson"`
	ImportedAt     int64   `json:"importedAt"`
	Origin         string  `json:"origin"`
	SourceName     string  `json:"sourceName"`
	VariantRole    string  `json:"variantRole"`
	VariantProfile string  `json:"variantProfile"`
}

// ScanFileRow mirrors types.ts ScanFileRow.
type ScanFileRow struct {
	ID                         string  `json:"id"`
	ScanID                     string  `json:"scanId"`
	Root                       string  `json:"root"`
	RelativePath               string  `json:"relativePath"`
	SizeBytes                  int64   `json:"sizeBytes"`
	ModifiedAt                 int64   `json:"modifiedAt"`
	Sha256                     string  `json:"sha256"`
	Format                     string  `json:"format"`
	DurationMs                 int64   `json:"durationMs"`
	Bitrate                    int     `json:"bitrate"`
	SampleRate                 int     `json:"sampleRate"`
	Channels                   int     `json:"channels"`
	TagArtist                  string  `json:"tagArtist"`
	TagAlbumArtist             string  `json:"tagAlbumArtist"`
	TagAlbum                   string  `json:"tagAlbum"`
	TagTitle                   string  `json:"tagTitle"`
	TagTrack                   *int    `json:"tagTrack"`
	TagDisc                    *int    `json:"tagDisc"`
	TagYear                    *int    `json:"tagYear"`
	TagMusicbrainzArtist       string  `json:"tagMusicbrainzArtist"`
	TagMusicbrainzAlbum        string  `json:"tagMusicbrainzAlbum"`
	TagMusicbrainzReleaseGroup string  `json:"tagMusicbrainzReleaseGroup"`
	TagMusicbrainzTrack        string  `json:"tagMusicbrainzTrack"`
	TagMusicbrainzRecording    string  `json:"tagMusicbrainzRecording"`
	TagJSON                    string  `json:"tagJson"`
	ArtistID                   *string `json:"artistId"`
	AlbumID                    *string `json:"albumId"`
	TrackID                    *string `json:"trackId"`
	Ambiguous                  bool    `json:"ambiguous"`
	State                      string  `json:"state"`
	Error                      string  `json:"error"`
}

// ScanRow mirrors types.ts ScanRow.
type ScanRow struct {
	ID              string   `json:"id"`
	Roots           []string `json:"roots"`
	State           string   `json:"state"`
	FullScan        bool     `json:"fullScan"`
	Phase           string   `json:"phase"`
	ProgressTotal   int      `json:"progressTotal"`
	ProgressDone    int      `json:"progressDone"`
	CurrentPath     string   `json:"currentPath"`
	Message         string   `json:"message"`
	FileCount       int      `json:"fileCount"`
	MatchedCount    int      `json:"matchedCount"`
	UnresolvedCount int      `json:"unresolvedCount"`
	RegisteredCount int      `json:"registeredCount"`
	SkippedCount    int      `json:"skippedCount"`
	Request         string   `json:"request"`
	RequestedAt     *int64   `json:"requestedAt"`
	WorkOwner       string   `json:"workOwner"`
	WorkUntil       *int64   `json:"workUntil"`
	Error           string   `json:"error"`
	CreatedAt       int64    `json:"createdAt"`
	UpdatedAt       int64    `json:"updatedAt"`
}

// TagDocument mirrors types.ts TagDocument.
type TagDocument struct {
	Format                    string            `json:"format"`
	DurationMs                int64             `json:"durationMs"`
	Bitrate                   int               `json:"bitrate"`
	SampleRate                int               `json:"sampleRate"`
	Channels                  int               `json:"channels"`
	Artist                    string            `json:"artist"`
	AlbumArtist               string            `json:"albumArtist"`
	Album                     string            `json:"album"`
	Title                     string            `json:"title"`
	Track                     *int              `json:"track"`
	TrackTotal                *int              `json:"trackTotal"`
	Disc                      *int              `json:"disc"`
	DiscTotal                 *int              `json:"discTotal"`
	Year                      *int              `json:"year"`
	MusicbrainzArtistID       string            `json:"musicbrainzArtistId"`
	MusicbrainzAlbumArtistID  string            `json:"musicbrainzAlbumArtistId"`
	MusicbrainzAlbumID        string            `json:"musicbrainzAlbumId"`
	MusicbrainzReleaseGroupID string            `json:"musicbrainzReleaseGroupId"`
	MusicbrainzTrackID        string            `json:"musicbrainzTrackId"`
	MusicbrainzRecordingID    string            `json:"musicbrainzRecordingId"`
	Raw                       map[string]string `json:"raw"`
	ParserVersion             int               `json:"parserVersion"`
	Mtime                     *int64            `json:"_mtime,omitempty"`
}

// TagWriteFields mirrors types.ts TagWriteFields.
type TagWriteFields struct {
	Artist                    *string `json:"artist,omitempty"`
	AlbumArtist               *string `json:"albumArtist,omitempty"`
	Album                     *string `json:"album,omitempty"`
	Title                     *string `json:"title,omitempty"`
	Track                     *int    `json:"track,omitempty"`
	TrackTotal                *int    `json:"trackTotal,omitempty"`
	Disc                      *int    `json:"disc,omitempty"`
	DiscTotal                 *int    `json:"discTotal,omitempty"`
	Year                      *int    `json:"year,omitempty"`
	MusicbrainzArtistID       *string `json:"musicbrainzArtistId,omitempty"`
	MusicbrainzAlbumID        *string `json:"musicbrainzAlbumId,omitempty"`
	MusicbrainzReleaseGroupID *string `json:"musicbrainzReleaseGroupId,omitempty"`
	MusicbrainzTrackID        *string `json:"musicbrainzTrackId,omitempty"`
	MusicbrainzRecordingID    *string `json:"musicbrainzRecordingId,omitempty"`
}

func strPtr(v string) *string { return &v }
func intPtr(v int) *int       { return &v }

func isAudioPath(path string) bool {
	ext := strings.ToLower(extOf(path))
	return audioExtensions[ext]
}

func extOf(path string) string {
	idx := strings.LastIndexAny(path, "/\\")
	name := path
	if idx >= 0 {
		name = path[idx+1:]
	}
	dot := strings.LastIndex(name, ".")
	if dot <= 0 {
		return ""
	}
	return name[dot:]
}
