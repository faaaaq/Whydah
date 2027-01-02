// Package scan ports packages/core/src/scan (media analyzer and library scanner).
package scan

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// AnalyzerVersion is the current analyzer cache version.
const AnalyzerVersion = "ffprobe-2"

// ResolutionFromDimensions mirrors resolutionFromDimensions.
func ResolutionFromDimensions(width, height *int) int {
	w, h := 0, 0
	if width != nil {
		w = *width
	}
	if height != nil {
		h = *height
	}
	if w >= 3000 || h >= 2000 {
		return 2160
	}
	if w >= 1800 || h >= 1000 {
		return 1080
	}
	if w >= 1200 || h >= 700 {
		return 720
	}
	if w != 0 || h != 0 {
		return 480
	}
	return 0
}

// AnalysisIdentity identifies a media file on disk.
type AnalysisIdentity struct {
	Path  string `json:"path"`
	Size  int64  `json:"size"`
	Mtime int64  `json:"mtime"`
	Dev   string `json:"dev"`
	Inode string `json:"inode"`
}

// AudioStream is one audio stream from ffprobe.
type AudioStream struct {
	Index         int     `json:"index"`
	Codec         string  `json:"codec"`
	Channels      int     `json:"channels"`
	ChannelLayout *string `json:"channelLayout,omitempty"`
	Language      *string `json:"language"`
	Title         *string `json:"title"`
	Default       bool    `json:"default"`
}

// SubtitleStream is one subtitle stream from ffprobe.
type SubtitleStream struct {
	Index           int     `json:"index"`
	Codec           string  `json:"codec"`
	Language        *string `json:"language"`
	Title           *string `json:"title"`
	Forced          bool    `json:"forced"`
	Default         bool    `json:"default"`
	HearingImpaired bool    `json:"hearingImpaired"`
}

// AnalysisResult is the parsed media analysis.
type AnalysisResult struct {
	VideoCodec              *string          `json:"videoCodec"`
	Width                   *int             `json:"width"`
	Height                  *int             `json:"height"`
	Resolution              int              `json:"resolution"`
	FrameRate               *float64         `json:"frameRate"`
	BitDepth                *int             `json:"bitDepth"`
	Hdr                     []string         `json:"hdr"`
	Audio                   []AudioStream    `json:"audio"`
	Subtitles               []SubtitleStream `json:"subtitles"`
	Container               *string          `json:"container"`
	DurationMs              *int64           `json:"durationMs"`
	Bitrate                 *int64           `json:"bitrate"`
	AudioLanguages          []string         `json:"audioLanguages"`
	AudioLanguageConfidence string           `json:"audioLanguageConfidence"`
	Titles                  []string         `json:"titles"`
	AnalyzedAt              int64            `json:"analyzedAt"`
	AnalyzerVersion         string           `json:"analyzerVersion"`
}

// CacheLookup is the result of MediaAnalyzer.Lookup.
type CacheLookup struct {
	Cached   *AnalysisResult  `json:"cached"`
	Identity AnalysisIdentity `json:"identity"`
	Reason   string           `json:"reason"`
}

var languageMap = map[string]string{
	"eng": "en", "en": "en", "english": "en", "jpn": "ja", "jp": "ja", "ja": "ja", "japanese": "ja",
	"spa": "es", "es": "es", "spanish": "es", "fre": "fr", "fra": "fr", "fr": "fr", "french": "fr",
	"ger": "de", "deu": "de", "de": "de", "german": "de", "ita": "it", "it": "it", "italian": "it",
	"por": "pt", "pt": "pt", "portuguese": "pt", "rus": "ru", "ru": "ru", "russian": "ru",
	"chi": "zh", "zho": "zh", "zh": "zh", "chinese": "zh", "kor": "ko", "ko": "ko", "korean": "ko",
	"tur": "tr", "tr": "tr", "turkish": "tr", "tu": "tr", "dut": "nl", "nld": "nl", "nl": "nl", "dutch": "nl",
	"cze": "cs", "ces": "cs", "cs": "cs", "czech": "cs", "slo": "sk", "slk": "sk", "sk": "sk", "slovak": "sk",
	"slv": "sl", "sl": "sl", "slovenian": "sl", "swe": "sv", "sv": "sv", "swedish": "sv",
	"nor": "no", "no": "no", "norwegian": "no", "dan": "da", "da": "da", "danish": "da",
	"fin": "fi", "fi": "fi", "finnish": "fi", "ice": "is", "isl": "is", "is": "is", "icelandic": "is",
	"pol": "pl", "pl": "pl", "polish": "pl", "hun": "hu", "hu": "hu", "hungarian": "hu",
	"rum": "ro", "ron": "ro", "ro": "ro", "romanian": "ro", "bul": "bg", "bg": "bg", "bulgarian": "bg",
	"ukr": "uk", "uk": "uk", "ukrainian": "uk", "ell": "el", "gre": "el", "el": "el", "greek": "el",
	"heb": "he", "he": "he", "hebrew": "he", "ara": "ar", "ar": "ar", "arabic": "ar",
	"hin": "hi", "hi": "hi", "hindi": "hi", "tha": "th", "th": "th", "thai": "th",
	"vie": "vi", "vi": "vi", "vietnamese": "vi", "ind": "id", "id": "id", "indonesian": "id",
	"may": "ms", "msa": "ms", "ms": "ms", "malay": "ms", "fil": "tl", "tl": "tl", "filipino": "tl",
	"est": "et", "et": "et", "estonian": "et", "lav": "lv", "lv": "lv", "latvian": "lv",
	"lit": "lt", "lt": "lt", "lithuanian": "lt", "hrv": "hr", "hr": "hr", "croatian": "hr",
	"srp": "sr", "sr": "sr", "serbian": "sr", "bos": "bs", "bs": "bs", "bosnian": "bs",
	"mkd": "mk", "mk": "mk", "macedonian": "mk", "sqi": "sq", "alb": "sq", "sq": "sq", "albanian": "sq",
	"cat": "ca", "ca": "ca", "catalan": "ca", "baq": "eu", "eus": "eu", "eu": "eu", "basque": "eu",
	"glg": "gl", "gl": "gl", "galician": "gl",
}

// NormalizeLanguage mirrors normalizeLanguage.
func NormalizeLanguage(code *string) *string {
	if code == nil {
		return nil
	}
	key := strings.ToLower(strings.TrimSpace(*code))
	if key == "" || key == "und" {
		return nil
	}
	if mapped, ok := languageMap[key]; ok {
		return &mapped
	}
	runes := []rune(key)
	if len(runes) > 2 {
		runes = runes[:2]
	}
	value := string(runes)
	return &value
}

type ffprobeStream struct {
	Index            int               `json:"index"`
	CodecType        *string           `json:"codec_type"`
	CodecName        *string           `json:"codec_name"`
	Width            *int              `json:"width"`
	Height           *int              `json:"height"`
	AvgFrameRate     *string           `json:"avg_frame_rate"`
	RFrameRate       *string           `json:"r_frame_rate"`
	BitsPerRawSample *string           `json:"bits_per_raw_sample"`
	PixFmt           *string           `json:"pix_fmt"`
	Channels         *int              `json:"channels"`
	ChannelLayout    *string           `json:"channel_layout"`
	Tags             map[string]string `json:"tags"`
	Disposition      map[string]int    `json:"disposition"`
	ColorTransfer    *string           `json:"color_transfer"`
	ColorPrimaries   *string           `json:"color_primaries"`
	SideDataList     []struct {
		SideDataType string `json:"side_data_type"`
	} `json:"side_data_list"`
}

type ffprobeFormat struct {
	FormatName *string           `json:"format_name"`
	Duration   *string           `json:"duration"`
	BitRate    *string           `json:"bit_rate"`
	Tags       map[string]string `json:"tags"`
}

type ffprobeOutput struct {
	Streams []ffprobeStream `json:"streams"`
	Format  *ffprobeFormat  `json:"format"`
}

var (
	doviSideData = regexp.MustCompile(`(?i)dovi|dolby vision`)
	dolbyVision  = regexp.MustCompile(`(?i)dolbyvision`)
	pqTransfer   = regexp.MustCompile(`(?i)smpte2084|pq`)
	bt2020       = regexp.MustCompile(`(?i)bt2020`)
	hdr10Plus    = regexp.MustCompile(`(?i)hdr10\+`)
	hlgTransfer  = regexp.MustCompile(`(?i)arib-std-b67|hlg`)
)

func stringPointerValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func parseRate(rate *string) *float64 {
	if rate == nil || *rate == "" {
		return nil
	}
	parts := strings.Split(*rate, "/")
	if len(parts) < 2 {
		return nil
	}
	a, errA := parseFloatJS(parts[0])
	b, errB := parseFloatJS(parts[1])
	if errA != nil || errB != nil || a == 0 || b == 0 {
		return nil
	}
	v := a / b
	if math.IsNaN(v) || math.IsInf(v, 0) || v <= 0 || v >= 1000 {
		return nil
	}
	rounded := math.Round(v*1000) / 1000
	return &rounded
}

func parseFloatJS(text string) (float64, error) {
	trimmed := strings.TrimSpace(text)
	if trimmed == "" {
		return 0, nil
	}
	return strconv.ParseFloat(trimmed, 64)
}

func strconvParseFloat(text string) (float64, error) {
	return strconv.ParseFloat(text, 64)
}

// ParseFfprobe parses ffprobe JSON output into an AnalysisResult.
func ParseFfprobe(data any, analyzerVersion string) AnalysisResult {
	encoded, _ := json.Marshal(data)
	var root ffprobeOutput
	_ = json.Unmarshal(encoded, &root)
	streams := root.Streams
	var video *ffprobeStream
	for i := range streams {
		if stringPointerValue(streams[i].CodecType) == "video" {
			video = &streams[i]
			break
		}
	}
	titles := []string{}
	seenTitles := map[string]bool{}
	addTitle := func(title string) {
		trimmed := strings.TrimSpace(title)
		if trimmed != "" && !seenTitles[trimmed] {
			seenTitles[trimmed] = true
			titles = append(titles, trimmed)
		}
	}
	if root.Format != nil {
		addTitle(root.Format.Tags["title"])
	}
	if video != nil {
		addTitle(video.Tags["title"])
	}
	hdr := []string{}
	if video != nil {
		transfer := stringPointerValue(video.ColorTransfer)
		primaries := stringPointerValue(video.ColorPrimaries)
		hasDovi := false
		hasHdr10Plus := false
		for _, side := range video.SideDataList {
			if doviSideData.MatchString(side.SideDataType) {
				hasDovi = true
			}
			if hdr10Plus.MatchString(side.SideDataType) {
				hasHdr10Plus = true
			}
		}
		if hasDovi || dolbyVision.MatchString(stringPointerValue(video.CodecName)) {
			hdr = append(hdr, "dolby_vision")
		}
		if pqTransfer.MatchString(transfer) || bt2020.MatchString(primaries) {
			hdr = append(hdr, "hdr10")
		}
		if hasHdr10Plus {
			hdr = append(hdr, "hdr10_plus")
		}
		if hlgTransfer.MatchString(transfer) {
			hdr = append(hdr, "hlg")
		}
	}
	audio := []AudioStream{}
	for i := range streams {
		stream := streams[i]
		if stringPointerValue(stream.CodecType) != "audio" {
			continue
		}
		codec := stringPointerValue(stream.CodecName)
		if codec == "" {
			codec = "unknown"
		}
		channels := 0
		if stream.Channels != nil {
			channels = *stream.Channels
		}
		entry := AudioStream{
			Index: stream.Index, Codec: codec, Channels: channels,
			ChannelLayout: stream.ChannelLayout,
			Default:       stream.Disposition["default"] == 1,
		}
		if value, ok := stream.Tags["language"]; ok {
			entry.Language = NormalizeLanguage(&value)
		}
		if value, ok := stream.Tags["title"]; ok {
			entry.Title = &value
		}
		audio = append(audio, entry)
	}
	subtitles := []SubtitleStream{}
	for i := range streams {
		stream := streams[i]
		if stringPointerValue(stream.CodecType) != "subtitle" {
			continue
		}
		codec := stringPointerValue(stream.CodecName)
		if codec == "" {
			codec = "unknown"
		}
		entry := SubtitleStream{
			Index: stream.Index, Codec: codec,
			Forced:          stream.Disposition["forced"] == 1,
			Default:         stream.Disposition["default"] == 1,
			HearingImpaired: stream.Disposition["hearing_impaired"] == 1,
		}
		if value, ok := stream.Tags["language"]; ok {
			entry.Language = NormalizeLanguage(&value)
		}
		if value, ok := stream.Tags["title"]; ok {
			entry.Title = &value
		}
		subtitles = append(subtitles, entry)
	}
	audioLanguages := []string{}
	seenLanguages := map[string]bool{}
	for _, entry := range audio {
		if entry.Language != nil && *entry.Language != "" && !seenLanguages[*entry.Language] {
			seenLanguages[*entry.Language] = true
			audioLanguages = append(audioLanguages, *entry.Language)
		}
	}
	confidence := "unknown"
	if len(audioLanguages) > 0 {
		confidence = "verified"
	}
	var durationMs *int64
	var bitrate *int64
	var container *string
	if root.Format != nil {
		container = root.Format.FormatName
		if root.Format.Duration != nil {
			raw := strings.TrimSpace(*root.Format.Duration)
			var duration float64
			var err error
			if raw == "" {
				duration = 0
			} else {
				duration, err = strconvParseFloat(raw)
			}
			if err == nil && !math.IsNaN(duration) && !math.IsInf(duration, 0) {
				value := int64(math.Round(duration * 1000))
				durationMs = &value
			}
		}
		if root.Format.BitRate != nil && *root.Format.BitRate != "" {
			if parsed, err := strconvParseFloat(strings.TrimSpace(*root.Format.BitRate)); err == nil && !math.IsNaN(parsed) && !math.IsInf(parsed, 0) {
				value := int64(parsed)
				bitrate = &value
			}
		}
	}
	var width, height *int
	var videoCodec *string
	var frameRate *float64
	var bitDepth *int
	if video != nil {
		width = video.Width
		height = video.Height
		videoCodec = video.CodecName
		frameRate = parseRate(video.AvgFrameRate)
		if frameRate == nil {
			frameRate = parseRate(video.RFrameRate)
		}
		if video.BitsPerRawSample != nil && *video.BitsPerRawSample != "" {
			if parsed, err := strconvParseFloat(strings.TrimSpace(*video.BitsPerRawSample)); err == nil && !math.IsNaN(parsed) {
				value := int(parsed)
				bitDepth = &value
			}
		}
	}
	return AnalysisResult{
		VideoCodec: videoCodec, Width: width, Height: height,
		Resolution: ResolutionFromDimensions(width, height), FrameRate: frameRate, BitDepth: bitDepth,
		Hdr: hdr, Audio: audio, Subtitles: subtitles, Container: container, DurationMs: durationMs,
		Bitrate: bitrate, AudioLanguages: audioLanguages, AudioLanguageConfidence: confidence,
		Titles: titles, AnalyzedAt: time.Now().UnixMilli(), AnalyzerVersion: analyzerVersion,
	}
}

// MediaAnalyzer probes and caches media analysis.
type MediaAnalyzer struct {
	db              *whydahdb.Raw
	logger          *slog.Logger
	ffprobePath     string
	analyzerVersion string
	mu              sync.Mutex
	inflight        map[string]*probeCall
}

type probeCall struct {
	done   chan struct{}
	result AnalysisResult
	err    error
}

// AnalyzerOptions configures MediaAnalyzer.
type AnalyzerOptions struct {
	DB              *whydahdb.Raw
	Logger          *slog.Logger
	FFprobePath     string
	AnalyzerVersion string
}

// NewMediaAnalyzer creates an analyzer.
func NewMediaAnalyzer(opts AnalyzerOptions) *MediaAnalyzer {
	version := opts.AnalyzerVersion
	if version == "" {
		version = AnalyzerVersion
	}
	ffprobe := opts.FFprobePath
	if ffprobe == "" {
		ffprobe = "ffprobe"
	}
	return &MediaAnalyzer{
		db: opts.DB, logger: opts.Logger, ffprobePath: ffprobe, analyzerVersion: version,
		inflight: map[string]*probeCall{},
	}
}

// Version returns the analyzer cache version.
func (a *MediaAnalyzer) Version() string { return a.analyzerVersion }

// Identity stats the file and returns its identity.
func (a *MediaAnalyzer) Identity(path string) (AnalysisIdentity, error) {
	info, err := os.Stat(path)
	if err != nil {
		return AnalysisIdentity{}, err
	}
	dev, inode := identityDevInode(info)
	return AnalysisIdentity{
		Path: path, Size: info.Size(), Mtime: info.ModTime().UnixMilli(),
		Dev: dev, Inode: inode,
	}, nil
}

func emptyIfNil[T any](list []T) []T {
	if list == nil {
		return []T{}
	}
	return list
}

// Lookup checks the analysis cache for a path.
func (a *MediaAnalyzer) Lookup(path, policy string) (CacheLookup, error) {
	identity, err := a.Identity(path)
	if err != nil {
		return CacheLookup{}, err
	}
	if policy == "always" {
		return CacheLookup{Cached: nil, Identity: identity, Reason: "miss"}, nil
	}
	var analyzerVersion, videoRaw, audioRaw, subtitlesRaw, container, hdrRaw, audioLanguagesRaw, audioConfidence sql.NullString
	var rowSize, rowMtime, durationMs, bitrate, analyzedAt sql.NullInt64
	err = a.db.QueryRow(context.Background(),
		`SELECT analyzer_version, size, mtime, video, audio, subtitles, container, duration_ms, bitrate, hdr, audio_languages, audio_language_confidence, analyzed_at
		 FROM media_analysis WHERE path = ? ORDER BY analyzed_at DESC LIMIT 1`, path).
		Scan(&analyzerVersion, &rowSize, &rowMtime, &videoRaw, &audioRaw, &subtitlesRaw, &container, &durationMs, &bitrate, &hdrRaw, &audioLanguagesRaw, &audioConfidence, &analyzedAt)
	if errors.Is(err, sql.ErrNoRows) {
		return CacheLookup{Cached: nil, Identity: identity, Reason: "miss"}, nil
	}
	if err != nil {
		return CacheLookup{}, err
	}
	unchanged := rowSize.Valid && rowSize.Int64 == identity.Size && rowMtime.Valid && rowMtime.Int64 == identity.Mtime
	if policy == "on_change" && !unchanged {
		return CacheLookup{Cached: nil, Identity: identity, Reason: "changed"}, nil
	}
	if policy == "on_version" && analyzerVersion.String != a.analyzerVersion {
		return CacheLookup{Cached: nil, Identity: identity, Reason: "version_changed"}, nil
	}
	var video struct {
		Codec     *string  `json:"codec"`
		Width     *int     `json:"width"`
		Height    *int     `json:"height"`
		FrameRate *float64 `json:"frameRate"`
		BitDepth  *int     `json:"bitDepth"`
	}
	if videoRaw.Valid && strings.TrimSpace(videoRaw.String) != "" {
		_ = json.Unmarshal([]byte(videoRaw.String), &video)
	}
	var audio []AudioStream
	if audioRaw.Valid && strings.TrimSpace(audioRaw.String) != "" {
		_ = json.Unmarshal([]byte(audioRaw.String), &audio)
	}
	var subtitles []SubtitleStream
	if subtitlesRaw.Valid && strings.TrimSpace(subtitlesRaw.String) != "" {
		_ = json.Unmarshal([]byte(subtitlesRaw.String), &subtitles)
	}
	var hdr []string
	if hdrRaw.Valid && strings.TrimSpace(hdrRaw.String) != "" {
		_ = json.Unmarshal([]byte(hdrRaw.String), &hdr)
	}
	var audioLanguages []string
	if audioLanguagesRaw.Valid && strings.TrimSpace(audioLanguagesRaw.String) != "" {
		_ = json.Unmarshal([]byte(audioLanguagesRaw.String), &audioLanguages)
	}
	var containerValue *string
	if container.Valid {
		value := container.String
		containerValue = &value
	}
	var durationValue, bitrateValue *int64
	if durationMs.Valid {
		value := durationMs.Int64
		durationValue = &value
	}
	if bitrate.Valid {
		value := bitrate.Int64
		bitrateValue = &value
	}
	confidence := "unknown"
	if audioConfidence.Valid && audioConfidence.String != "" {
		confidence = audioConfidence.String
	}
	cached := &AnalysisResult{
		VideoCodec: video.Codec, Width: video.Width, Height: video.Height,
		Resolution: ResolutionFromDimensions(video.Width, video.Height), FrameRate: video.FrameRate, BitDepth: video.BitDepth,
		Hdr: emptyIfNil(hdr), Audio: emptyIfNil(audio), Subtitles: emptyIfNil(subtitles), Container: containerValue,
		DurationMs: durationValue, Bitrate: bitrateValue, AudioLanguages: emptyIfNil(audioLanguages),
		AudioLanguageConfidence: confidence, Titles: []string{}, AnalyzedAt: analyzedAt.Int64, AnalyzerVersion: analyzerVersion.String,
	}
	return CacheLookup{Cached: cached, Identity: identity, Reason: "hit"}, nil
}

// Analyze runs ffprobe and persists the result, sharing in-flight probes.
func (a *MediaAnalyzer) Analyze(path string, timeoutMs int) (AnalysisResult, error) {
	a.mu.Lock()
	if existing, ok := a.inflight[path]; ok {
		a.mu.Unlock()
		<-existing.done
		return existing.result, existing.err
	}
	call := &probeCall{done: make(chan struct{})}
	a.inflight[path] = call
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		delete(a.inflight, path)
		a.mu.Unlock()
		close(call.done)
	}()
	result, err := a.runProbe(path, timeoutMs)
	if err != nil {
		call.err = err
		return result, err
	}
	if err := a.persist(path, result); err != nil {
		call.err = err
		return AnalysisResult{}, err
	}
	call.result = result
	return result, nil
}

func (a *MediaAnalyzer) persist(path string, result AnalysisResult) error {
	identity, err := a.Identity(path)
	if err != nil {
		return err
	}
	videoJSON, _ := json.Marshal(map[string]any{
		"codec": result.VideoCodec, "width": result.Width, "height": result.Height,
		"frameRate": result.FrameRate, "bitDepth": result.BitDepth,
	})
	audioJSON, _ := json.Marshal(emptyIfNil(result.Audio))
	subtitlesJSON, _ := json.Marshal(emptyIfNil(result.Subtitles))
	hdrJSON, _ := json.Marshal(emptyIfNil(result.Hdr))
	languagesJSON, _ := json.Marshal(emptyIfNil(result.AudioLanguages))
	var container any
	if result.Container != nil {
		container = *result.Container
	}
	var duration, bitrate any
	if result.DurationMs != nil {
		duration = *result.DurationMs
	}
	if result.Bitrate != nil {
		bitrate = *result.Bitrate
	}
	analysisID := ids.NewULID()
	ctx := context.Background()
	return a.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		if _, err := tx.Exec(ctx, `DELETE FROM media_analysis WHERE path = ?`, path); err != nil {
			return err
		}
		if _, err := tx.Exec(ctx,
			`INSERT INTO media_analysis (id, path, size, mtime, dev, inode, analyzer_version, video, audio, subtitles, container, duration_ms, bitrate, hdr, audio_languages, audio_language_confidence, completeness, analyzed_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'full', ?)`,
			analysisID, path, identity.Size, identity.Mtime, identity.Dev, identity.Inode, a.analyzerVersion,
			string(videoJSON), string(audioJSON), string(subtitlesJSON), container, duration, bitrate,
			string(hdrJSON), string(languagesJSON), result.AudioLanguageConfidence, result.AnalyzedAt); err != nil {
			return err
		}
		_, err := tx.Exec(ctx, `UPDATE media_files SET analysis_id = (SELECT id FROM media_analysis WHERE path = ?) WHERE path = ?`, path, path)
		return err
	})
}

func (a *MediaAnalyzer) runProbe(path string, timeoutMs int) (AnalysisResult, error) {
	if timeoutMs <= 0 {
		timeoutMs = 60_000
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, a.ffprobePath, "-v", "error", "-print_format", "json", "-show_format", "-show_streams", path)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		message := err.Error()
		if ctx.Err() == context.DeadlineExceeded {
			message = "ffprobe timed out"
		}
		if a.logger != nil {
			a.logger.Warn("ffprobe failed", "path", path, "err", message, "stderr", truncateString(stderr.String(), 400))
		}
		return AnalysisResult{}, apierr.New("ffprobe_failed", fmt.Sprintf("ffprobe failed for %s: %s", path, message), 503, nil)
	}
	var data any
	if err := json.Unmarshal([]byte(stdout.String()), &data); err != nil {
		return AnalysisResult{}, apierr.New("ffprobe_parse", fmt.Sprintf("Could not parse ffprobe output for %s: %s", path, err.Error()), 503, nil)
	}
	return ParseFfprobe(data, a.analyzerVersion), nil
}

func truncateString(value string, limit int) string {
	if len(value) <= limit {
		return value
	}
	return value[:limit]
}
