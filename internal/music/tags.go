package music

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

// ToolOptions mirrors ToolOptions.
type ToolOptions struct {
	FFprobePath string
	FFmpegPath  string
}

func formatName(raw string) string {
	first := strings.ToLower(strings.TrimSpace(strings.Split(raw, ",")[0]))
	switch first {
	case "mov", "mp4", "m4a", "3gp":
		return "m4a"
	case "ogg":
		return "ogg"
	case "matroska", "webm":
		return "webm"
	default:
		return first
	}
}

var pairPattern = regexp.MustCompile(`^\s*(\d+)(?:\s*/\s*(\d+))?`)
var yearPattern = regexp.MustCompile(`(\d{4})`)
var tagKeyNormalizer = regexp.MustCompile(`[\s-]+`)

func parsePair(value string) (*int, *int) {
	if value == "" {
		return nil, nil
	}
	match := pairPattern.FindStringSubmatch(value)
	if match == nil {
		return nil, nil
	}
	first, _ := strconv.Atoi(match[1])
	second := 0
	if match[2] != "" {
		second, _ = strconv.Atoi(match[2])
	}
	var valueOut, totalOut *int
	if first > 0 {
		valueOut = &first
	}
	if second > 0 {
		totalOut = &second
	}
	return valueOut, totalOut
}

func parseYear(value string) *int {
	if value == "" {
		return nil
	}
	match := yearPattern.FindStringSubmatch(value)
	if match == nil {
		return nil
	}
	year, _ := strconv.Atoi(match[1])
	if year < 1000 || year > 2999 {
		return nil
	}
	return &year
}

func normaliseTagKey(key string) string {
	return strings.ToLower(tagKeyNormalizer.ReplaceAllString(key, "_"))
}

type probePayload struct {
	Format struct {
		FormatName string            `json:"format_name"`
		Duration   json.RawMessage   `json:"duration"`
		BitRate    json.RawMessage   `json:"bit_rate"`
		Tags       map[string]string `json:"tags"`
	} `json:"format"`
	Streams []struct {
		CodecType  string            `json:"codec_type"`
		SampleRate json.RawMessage   `json:"sample_rate"`
		Channels   json.RawMessage   `json:"channels"`
		BitRate    json.RawMessage   `json:"bit_rate"`
		Tags       map[string]string `json:"tags"`
	} `json:"streams"`
}

func rawNumber(raw json.RawMessage) float64 {
	if len(raw) == 0 || string(raw) == "null" {
		return 0
	}
	var num float64
	if err := json.Unmarshal(raw, &num); err == nil {
		return num
	}
	var text string
	if err := json.Unmarshal(raw, &text); err == nil {
		parsed, _ := strconv.ParseFloat(strings.TrimSpace(text), 64)
		return parsed
	}
	return 0
}

// ParseProbeJSON mirrors parseProbeJson.
func ParseProbeJSON(raw string) (TagDocument, error) {
	var parsed probePayload
	if err := json.Unmarshal([]byte(raw), &parsed); err != nil {
		return TagDocument{}, err
	}
	tags := map[string]string{}
	var audio *struct {
		CodecType  string            `json:"codec_type"`
		SampleRate json.RawMessage   `json:"sample_rate"`
		Channels   json.RawMessage   `json:"channels"`
		BitRate    json.RawMessage   `json:"bit_rate"`
		Tags       map[string]string `json:"tags"`
	}
	for i := range parsed.Streams {
		if parsed.Streams[i].CodecType == "audio" {
			audio = &parsed.Streams[i]
			break
		}
	}
	if audio != nil {
		for key, value := range audio.Tags {
			tags[normaliseTagKey(key)] = value
		}
	}
	for key, value := range parsed.Format.Tags {
		tags[normaliseTagKey(key)] = value
	}
	durationSec := rawNumber(parsed.Format.Duration)
	bitrateBps := rawNumber(parsed.Format.BitRate)
	if bitrateBps == 0 && audio != nil {
		bitrateBps = rawNumber(audio.BitRate)
	}
	track, trackTotal := parsePair(firstNonEmpty(tags["track"], tags["tracknumber"]))
	disc, discTotal := parsePair(firstNonEmpty(tags["disc"], tags["discnumber"]))
	artist := tags["artist"]
	albumArtist := firstNonEmpty(tags["album_artist"], tags["albumartist"], artist)
	durationMs := int64(0)
	if durationSec > 0 {
		durationMs = int64(durationSec*1000 + 0.5)
	}
	bitrate := 0
	if bitrateBps > 0 {
		bitrate = int(bitrateBps/1000 + 0.5)
	}
	doc := TagDocument{
		Format:                    formatName(parsed.Format.FormatName),
		DurationMs:                durationMs,
		Bitrate:                   bitrate,
		Artist:                    artist,
		AlbumArtist:               albumArtist,
		Album:                     tags["album"],
		Title:                     tags["title"],
		Track:                     track,
		TrackTotal:                trackTotal,
		Disc:                      disc,
		DiscTotal:                 discTotal,
		Year:                      parseYear(firstNonEmpty(tags["date"], tags["year"], tags["originaldate"])),
		MusicbrainzArtistID:       tags["musicbrainz_artistid"],
		MusicbrainzAlbumArtistID:  tags["musicbrainz_albumartistid"],
		MusicbrainzAlbumID:        tags["musicbrainz_albumid"],
		MusicbrainzReleaseGroupID: tags["musicbrainz_releasegroupid"],
		MusicbrainzTrackID:        tags["musicbrainz_trackid"],
		MusicbrainzRecordingID:    tags["musicbrainz_recordingid"],
		Raw:                       tags,
		ParserVersion:             TagParserVersion,
	}
	if audio != nil {
		doc.SampleRate = int(rawNumber(audio.SampleRate))
		doc.Channels = int(rawNumber(audio.Channels))
	}
	return doc, nil
}

func firstNonEmpty(values ...string) string {
	for _, value := range values {
		if value != "" {
			return value
		}
	}
	return ""
}

func runTool(ctx context.Context, bin string, args []string, timeout time.Duration) ([]byte, []byte, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, args...)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.Bytes(), stderr.Bytes(), err
}

func resolveToolPath(optsPath, envPrimary, envFallback, fallback string) string {
	if optsPath != "" {
		return optsPath
	}
	if value := os.Getenv(envPrimary); value != "" {
		return value
	}
	if value := os.Getenv(envFallback); value != "" {
		return value
	}
	return fallback
}

// ProbeTags mirrors probeTags.
func ProbeTags(ctx context.Context, filePath string, opts ToolOptions) (TagDocument, error) {
	bin := resolveToolPath(opts.FFprobePath, "WHYDAH_FFPROBE_PATH", "FFPROBE_PATH", "ffprobe")
	args := []string{
		"-v", "error",
		"-show_entries",
		"format=format_name,duration,bit_rate:format_tags:stream=codec_type,sample_rate,channels,bit_rate:stream_tags",
		"-of", "json",
		filePath,
	}
	stdout, stderr, err := runTool(ctx, bin, args, 20*time.Second)
	if err != nil {
		message := strings.TrimSpace(string(stderr))
		if message == "" {
			message = err.Error()
		}
		return TagDocument{}, fmt.Errorf("ffprobe: %s", message)
	}
	return ParseProbeJSON(string(stdout))
}

// BuildWriteTagsArgs mirrors buildWriteTagsArgs.
func BuildWriteTagsArgs(sourcePath, stagePath string, fields TagWriteFields) []string {
	args := []string{"-y", "-v", "error", "-i", sourcePath, "-c", "copy", "-map_metadata", "0", "-fflags", "+bitexact"}
	set := func(key string, value *string) {
		if value != nil {
			args = append(args, "-metadata", key+"="+*value)
		}
	}
	set("artist", fields.Artist)
	set("album_artist", fields.AlbumArtist)
	set("album", fields.Album)
	set("title", fields.Title)
	if fields.Track != nil {
		trackValue := strconv.Itoa(*fields.Track)
		if fields.TrackTotal != nil && *fields.TrackTotal > 0 {
			trackValue = fmt.Sprintf("%d/%d", *fields.Track, *fields.TrackTotal)
		}
		set("track", strPtr(trackValue))
	}
	if fields.Disc != nil {
		discValue := strconv.Itoa(*fields.Disc)
		if fields.DiscTotal != nil && *fields.DiscTotal > 0 {
			discValue = fmt.Sprintf("%d/%d", *fields.Disc, *fields.DiscTotal)
		}
		set("disc", strPtr(discValue))
	}
	if fields.Year != nil && *fields.Year > 0 {
		set("date", strPtr(strconv.Itoa(*fields.Year)))
	}
	setMB := func(key string, value *string) {
		if value != nil && IsGenuineMusicBrainzID(*value) {
			set(key, value)
		}
	}
	setMB("musicbrainz_artistid", fields.MusicbrainzArtistID)
	setMB("musicbrainz_albumid", fields.MusicbrainzAlbumID)
	setMB("musicbrainz_releasegroupid", fields.MusicbrainzReleaseGroupID)
	setMB("musicbrainz_trackid", fields.MusicbrainzTrackID)
	setMB("musicbrainz_recordingid", fields.MusicbrainzRecordingID)
	ext := strings.ToLower(filepath.Ext(stagePath))
	if ext == ".mp3" {
		args = append(args, "-id3v2_version", "3")
	}
	if ext == ".m4a" || ext == ".mp4" {
		args = append(args, "-movflags", "use_metadata_tags")
	}
	args = append(args, stagePath)
	return args
}

// WriteTags mirrors writeTags.
func WriteTags(ctx context.Context, sourcePath, stagePath string, fields TagWriteFields, opts ToolOptions) error {
	bin := resolveToolPath(opts.FFmpegPath, "WHYDAH_FFMPEG_PATH", "FFMPEG_PATH", "ffmpeg")
	args := BuildWriteTagsArgs(sourcePath, stagePath, fields)
	_, stderr, err := runTool(ctx, bin, args, 90*time.Second)
	if err != nil {
		message := strings.TrimSpace(string(stderr))
		if message == "" {
			message = err.Error()
		}
		return fmt.Errorf("ffmpeg: %s", message)
	}
	return nil
}

type tagVerifyCheck struct {
	key      string
	expected string
}

func fieldsToVerify(fields TagWriteFields) []tagVerifyCheck {
	result := []tagVerifyCheck{}
	add := func(key string, value *string) {
		if value != nil {
			result = append(result, tagVerifyCheck{key: key, expected: *value})
		}
	}
	add("artist", fields.Artist)
	add("albumArtist", fields.AlbumArtist)
	add("album", fields.Album)
	add("title", fields.Title)
	if fields.Year != nil && *fields.Year > 0 {
		result = append(result, tagVerifyCheck{key: "year", expected: strconv.Itoa(*fields.Year)})
	}
	addMB := func(key string, value *string) {
		if value != nil && IsGenuineMusicBrainzID(*value) {
			result = append(result, tagVerifyCheck{key: key, expected: *value})
		}
	}
	addMB("musicbrainzArtistId", fields.MusicbrainzArtistID)
	addMB("musicbrainzAlbumId", fields.MusicbrainzAlbumID)
	addMB("musicbrainzReleaseGroupId", fields.MusicbrainzReleaseGroupID)
	return result
}

// VerifyTagDocument mirrors verifyTagDocument.
func VerifyTagDocument(doc TagDocument, fields TagWriteFields) *string {
	values := map[string]string{
		"artist": doc.Artist, "albumArtist": doc.AlbumArtist, "album": doc.Album, "title": doc.Title,
		"year": func() string {
			if doc.Year == nil {
				return ""
			}
			return strconv.Itoa(*doc.Year)
		}(),
		"musicbrainzArtistId":       doc.MusicbrainzArtistID,
		"musicbrainzAlbumId":        doc.MusicbrainzAlbumID,
		"musicbrainzReleaseGroupId": doc.MusicbrainzReleaseGroupID,
	}
	for _, check := range fieldsToVerify(fields) {
		actual := values[check.key]
		if check.key == "year" {
			if actual != check.expected {
				message := fmt.Sprintf("year expected %s, found %s", check.expected, actual)
				return &message
			}
			continue
		}
		if actual != check.expected {
			message := fmt.Sprintf("%s expected %q, found %q", check.key, check.expected, actual)
			return &message
		}
	}
	if fields.Track != nil && (doc.Track == nil || *doc.Track != *fields.Track) {
		found := ""
		if doc.Track != nil {
			found = strconv.Itoa(*doc.Track)
		}
		message := fmt.Sprintf("track expected %d, found %s", *fields.Track, found)
		return &message
	}
	if fields.Disc != nil && (doc.Disc == nil || *doc.Disc != *fields.Disc) {
		found := ""
		if doc.Disc != nil {
			found = strconv.Itoa(*doc.Disc)
		}
		message := fmt.Sprintf("disc expected %d, found %s", *fields.Disc, found)
		return &message
	}
	return nil
}

var _ = apierr.New
