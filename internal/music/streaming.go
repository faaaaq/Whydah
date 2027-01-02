package music

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
)

type semaphore struct {
	slots chan struct{}
}

func newSemaphore(limit int) *semaphore { return &semaphore{slots: make(chan struct{}, limit)} }

func (s *semaphore) acquire(timeout time.Duration) (func(), error) {
	select {
	case s.slots <- struct{}{}:
		var once sync.Once
		return func() { once.Do(func() { <-s.slots }) }, nil
	case <-time.After(timeout):
		return nil, apierr.New("music_transcode_busy", "All streaming transcoders are busy. Retry shortly.", http.StatusServiceUnavailable, map[string]any{"retryAfter": 2})
	}
}

// StreamSourceInfo mirrors StreamSourceInfo.
type StreamSourceInfo struct {
	FileID       string
	FileSha256   string
	AbsolutePath string
	Format       string
	BitrateKbps  int
	DurationMs   int64
}

// PlaybackPlan mirrors PlaybackPlan.
type PlaybackPlan struct {
	Mode          string
	Codec         string
	BitrateKbps   int
	ContentType   string
	FilePath      string
	Stream        io.ReadCloser
	RangeSeekable bool
	Release       func()
}

// StreamRequestOptions mirrors StreamRequestOptions.
type StreamRequestOptions struct {
	Format     string
	MaxBitRate int
	TimeOffset float64
	Compat     string
}

// StreamPrefs mirrors StreamPrefs.
type StreamPrefs struct {
	StreamingQuality string
	CacheLimitMb     int
}

func qualityTarget(quality string) (codec string, bitrate int, direct bool) {
	switch quality {
	case "original":
		return "", 0, true
	case "data-saver":
		return "opus", 64, false
	case "high":
		return "opus", 128, false
	case "premium":
		return "opus", 160, false
	default:
		return "opus", 96, false
	}
}

func formatFamily(format string) string {
	ext := strings.TrimPrefix(strings.ToLower(format), ".")
	switch ext {
	case "m4a", "mp4", "aac", "alac":
		return "aac"
	case "ogg", "oga", "opus":
		return "opus"
	case "aif", "aiff", "wav":
		return "wav"
	default:
		return ext
	}
}

// StreamingService mirrors MusicStreamingService.
type StreamingService struct {
	Logger     *slog.Logger
	Cache      *StreamCache
	FFmpegPath string
	sem        *semaphore
}

// NewStreamingService creates a streaming service.
func NewStreamingService(logger *slog.Logger, cache *StreamCache, ffmpegPath string) *StreamingService {
	return &StreamingService{Logger: logger, Cache: cache, FFmpegPath: ffmpegPath, sem: newSemaphore(4)}
}

type cmdReadCloser struct {
	cmd     *exec.Cmd
	pipe    io.ReadCloser
	release func()
	once    sync.Once
}

func (c *cmdReadCloser) Read(p []byte) (int, error) { return c.pipe.Read(p) }
func (c *cmdReadCloser) Close() error {
	var err error
	c.once.Do(func() {
		err = c.pipe.Close()
		if c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}
		c.release()
	})
	return err
}

func (s *StreamingService) spawnPipe(ctx context.Context, info StreamSourceInfo, codec string, bitrateKbps int, timeOffsetSeconds float64) (io.ReadCloser, func(), error) {
	release, err := s.sem.acquire(2 * time.Second)
	if err != nil {
		return nil, nil, err
	}
	bin := s.FFmpegPath
	if bin == "" {
		bin = "ffmpeg"
	}
	baseArgs := BuildStreamFfmpegArgs(codec, bitrateKbps, timeOffsetSeconds)
	args := make([]string, len(baseArgs))
	for i, arg := range baseArgs {
		if arg == "pipe:0" {
			args[i] = info.AbsolutePath
		} else {
			args[i] = arg
		}
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		release()
		return nil, nil, apierr.New("music_transcode_failed", "Could not start FFmpeg: "+err.Error(), http.StatusInternalServerError, nil)
	}
	if err := cmd.Start(); err != nil {
		release()
		return nil, nil, apierr.New("music_transcode_failed", "Could not start FFmpeg: "+err.Error(), http.StatusInternalServerError, nil)
	}
	var releaseOnce sync.Once
	onceRelease := func() { releaseOnce.Do(release) }
	go func() {
		_ = cmd.Wait()
		onceRelease()
	}()
	stream := &cmdReadCloser{cmd: cmd, pipe: stdout, release: onceRelease}
	return stream, onceRelease, nil
}

func (s *StreamingService) livePlan(ctx context.Context, info StreamSourceInfo, codec string, bitrateKbps int, timeOffsetSeconds float64, mode string) (PlaybackPlan, error) {
	stream, release, err := s.spawnPipe(ctx, info, codec, bitrateKbps, timeOffsetSeconds)
	if err != nil {
		return PlaybackPlan{}, err
	}
	if timeOffsetSeconds > 0 {
		s.Cache.CountOffset()
	} else {
		s.Cache.CountLive()
	}
	return PlaybackPlan{
		Mode: mode, Codec: codec, BitrateKbps: bitrateKbps, ContentType: StreamContentType(codec),
		Stream: stream, RangeSeekable: false, Release: release,
	}, nil
}

// Open mirrors MusicStreamingService.open.
func (s *StreamingService) Open(ctx context.Context, info StreamSourceInfo, opts StreamRequestOptions, prefs StreamPrefs) (PlaybackPlan, error) {
	sourceExt := strings.ToLower(filepath.Ext(info.AbsolutePath))
	format := info.Format
	if format == "" {
		format = strings.TrimPrefix(sourceExt, ".")
	}
	sourceFamily := formatFamily(format)
	sourceLossless := IsLosslessFormat(format)
	playable := ClientPlayableSuffixes[sourceExt]
	timeOffset := opts.TimeOffset
	if timeOffset < 0 {
		timeOffset = 0
	}
	timeOffset = float64(int64(timeOffset))
	requestedCodec := ""
	requestedBitrate := 0
	explicitFormat := strings.ToLower(strings.TrimSpace(opts.Format))
	explicitRate := opts.MaxBitRate
	if explicitFormat == "raw" {
		requestedCodec = ""
	} else if explicitFormat != "" {
		requestedCodec = OutputCodec(explicitFormat)
		if explicitRate > 0 {
			requestedBitrate = minInt(320, explicitRate)
		} else if requestedCodec == "flac" || requestedCodec == "wav" {
			requestedBitrate = 0
		} else {
			requestedBitrate = 192
		}
	} else if explicitRate > 0 {
		requestedCodec = sourceFamily
		requestedBitrate = minInt(320, explicitRate)
	} else if opts.Compat == "mp3" {
		requestedCodec = "mp3"
		requestedBitrate = 192
	} else {
		codec, bitrate, direct := qualityTarget(prefs.StreamingQuality)
		if !direct {
			requestedCodec = codec
			requestedBitrate = bitrate
		}
	}
	if !playable && requestedCodec == "" && explicitFormat != "raw" {
		requestedCodec = "aac"
		requestedBitrate = 192
	}
	directSatisfies := requestedCodec == "" || (requestedCodec == sourceFamily && (sourceLossless || requestedBitrate <= 0 || info.BitrateKbps <= requestedBitrate) && (requestedCodec != "opus" || sourceFamily == "opus"))
	if directSatisfies && timeOffset == 0 {
		s.Cache.CountDirect()
		contentType := "audio/ogg"
		switch sourceExt {
		case ".flac":
			contentType = "audio/flac"
		case ".mp3":
			contentType = "audio/mpeg"
		case ".m4a", ".mp4":
			contentType = "audio/mp4"
		case ".wav":
			contentType = "audio/wav"
		case ".aif", ".aiff":
			contentType = "audio/aiff"
		}
		codec := sourceFamily
		if sourceFamily == "aac" {
			codec = "aac"
		}
		return PlaybackPlan{Mode: "direct", Codec: codec, BitrateKbps: info.BitrateKbps, ContentType: contentType, FilePath: info.AbsolutePath, RangeSeekable: true}, nil
	}
	codec := requestedCodec
	if codec == "" {
		switch sourceFamily {
		case "mp3":
			codec = "mp3"
		case "aac":
			codec = "aac"
		default:
			codec = "opus"
		}
	}
	bitrate := requestedBitrate
	if bitrate == 0 {
		if codec == "flac" {
			bitrate = 0
		} else {
			bitrate = 192
		}
	}
	if timeOffset > 0 {
		return s.livePlan(ctx, info, codec, bitrate, timeOffset, "offset-live")
	}
	profileKey := StreamProfileKey(codec, bitrate)
	cached, err := s.Cache.Get(ctx, info.FileID, profileKey, info.FileSha256)
	if err != nil {
		return PlaybackPlan{}, err
	}
	if cached != "" {
		return PlaybackPlan{Mode: "cache-hit", Codec: codec, BitrateKbps: bitrate, ContentType: StreamContentType(codec), FilePath: cached, RangeSeekable: true}, nil
	}
	s.Cache.Ensure(info.FileID, profileKey, codec, bitrate, info.AbsolutePath, info.FileSha256, prefs.CacheLimitMb)
	return s.livePlan(ctx, info, codec, bitrate, 0, "live")
}

// ConvertToFile mirrors MusicStreamingService.convertToFile.
func (s *StreamingService) ConvertToFile(ctx context.Context, sourcePath, destinationPath string, profile MusicQualityProfile) error {
	release, err := s.sem.acquire(10 * time.Second)
	if err != nil {
		return err
	}
	defer release()
	bin := s.FFmpegPath
	if bin == "" {
		bin = "ffmpeg"
	}
	args := BuildMusicFfmpegArgs(sourcePath, destinationPath, profile, MusicFfmpegOptions{PreserveMetadata: true})
	runCtx, cancel := context.WithTimeout(ctx, time.Hour)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, args...)
	var stderr strings.Builder
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return apierr.New("music_transcode_failed", "FFmpeg conversion failed: "+message, http.StatusInternalServerError, nil)
	}
	return nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

var _ = os.ErrNotExist
