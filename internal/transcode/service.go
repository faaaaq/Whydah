package transcode

import (
	"bufio"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/importer"
	"github.com/faaaaq/whydah/internal/quality"
	"github.com/faaaaq/whydah/internal/release"
	"github.com/faaaaq/whydah/internal/scan"
)

// TranscodeVideoCodec values.
const (
	CodecH264 = "h264"
	CodecHEVC = "hevc"
	CodecAV1  = "av1"
)

// Transcode profile types mirroring service.ts.
type (
	TranscodeVideoCodec   string
	TranscodeResolution   string
	TranscodeRateControl  string
	TranscodePreset       string
	TranscodeAudioMode    string
	TranscodeHardwareMode string
)

// TranscodeProfile is a stored transcode profile.
type TranscodeProfile struct {
	ID               string `json:"id"`
	Name             string `json:"name"`
	VideoCodec       string `json:"videoCodec"`
	Resolution       string `json:"resolution"`
	RateControl      string `json:"rateControl"`
	VideoBitrateKbps *int64 `json:"videoBitrateKbps"`
	Quality          *int64 `json:"quality"`
	Preset           string `json:"preset"`
	AudioMode        string `json:"audioMode"`
	AudioBitrateKbps *int64 `json:"audioBitrateKbps"`
	Hardware         string `json:"hardware"`
	AssignedCount    *int64 `json:"assignedCount,omitempty"`
}

// TranscodeProfileInput is the save input for a profile.
type TranscodeProfileInput struct {
	ID               *string `json:"id,omitempty"`
	Name             string  `json:"name"`
	VideoCodec       string  `json:"videoCodec"`
	Resolution       string  `json:"resolution"`
	RateControl      string  `json:"rateControl"`
	VideoBitrateKbps *int64  `json:"videoBitrateKbps"`
	Quality          *int64  `json:"quality"`
	Preset           string  `json:"preset"`
	AudioMode        string  `json:"audioMode"`
	AudioBitrateKbps *int64  `json:"audioBitrateKbps"`
	Hardware         string  `json:"hardware"`
}

// EncoderChoice is the selected encoder and hardware mode.
type EncoderChoice struct {
	Encoder  string `json:"encoder"`
	Hardware string `json:"hardware"`
	Warning  string `json:"warning,omitempty"`
}

// HardwareProbe holds detected encoders and devices.
type HardwareProbe struct {
	Encoders map[string]bool
	Nvidia   bool
	Dri      bool
	Intel    bool
	Amd      bool
}

// TranscodeSummary reports per-run file counts and warnings.
type TranscodeSummary struct {
	Transcoded int      `json:"transcoded"`
	Skipped    int      `json:"skipped"`
	Failed     int      `json:"failed"`
	Warnings   []string `json:"warnings"`
}

// PrepareOptions configures PrepareForImport.
type PrepareOptions struct {
	RootPath        string
	Profile         TranscodeProfile
	VideoExtensions []string
	Signal          context.Context
	JobID           string
	Logger          *slog.Logger
	OnProgress      func(float64)
}

// PrepareResult is returned by PrepareForImport.
type PrepareResult struct {
	OutputPath *string
	Summary    TranscodeSummary
	Cleanup    func() error
}

// ExistingTranscodeFile identifies a library file to transcode.
type ExistingTranscodeFile struct {
	ID            string
	Path          string
	ParsedRelease *string
}

// ExistingTranscodeOutcome is the per-file result.
type ExistingTranscodeOutcome struct {
	ID         string  `json:"id"`
	Path       string  `json:"path"`
	NewPath    *string `json:"newPath"`
	Status     string  `json:"status"`
	Warning    string  `json:"warning,omitempty"`
	SizeBefore int64   `json:"sizeBefore"`
	SizeAfter  *int64  `json:"sizeAfter"`
}

// ExistingTranscodeResult is returned by TranscodeExistingFiles.
type ExistingTranscodeResult struct {
	TranscodeSummary
	Files []ExistingTranscodeOutcome `json:"files"`
}

// ExistingFilesOptions configures TranscodeExistingFiles.
type ExistingFilesOptions struct {
	Files      []ExistingTranscodeFile
	Profile    TranscodeProfile
	Signal     context.Context
	JobID      string
	OnProgress func(float64)
}

// BuildArgsInput configures BuildFfmpegArgs.
type BuildArgsInput struct {
	Profile    TranscodeProfile
	InputPath  string
	OutputPath string
	Analysis   scan.AnalysisResult
	Choice     EncoderChoice
}

// Analyzer probes media files.
type Analyzer interface {
	Analyze(path string, timeoutMs int) (scan.AnalysisResult, error)
}

// Options configures Service.
type Options struct {
	DB         *whydahdb.Raw
	Logger     *slog.Logger
	Analyzer   Analyzer
	FFmpegPath string
}

// Service ports TranscodeService.
type Service struct {
	db         *whydahdb.Raw
	logger     *slog.Logger
	analyzer   Analyzer
	ffmpegPath string
}

// NewService creates a transcode service.
func NewService(opts Options) *Service {
	logger := opts.Logger
	if logger == nil {
		logger = slog.Default()
	}
	return &Service{db: opts.DB, logger: logger, analyzer: opts.Analyzer, ffmpegPath: opts.FFmpegPath}
}

func (s *Service) ffmpeg() string {
	if s.ffmpegPath != "" {
		return s.ffmpegPath
	}
	if env := os.Getenv("WHYDAH_FFMPEG_PATH"); env != "" {
		return env
	}
	return "ffmpeg"
}

var (
	codecs      = []string{"h264", "hevc", "av1"}
	resolutions = []string{"source", "2160p", "1440p", "1080p", "720p", "480p"}
	presets     = []string{"fast", "medium", "slow"}
	audioModes  = []string{"copy", "aac", "opus"}
	hardwares   = []string{"auto", "cpu", "nvenc", "qsv", "vaapi"}
)

var targetHeight = map[string]int{"2160p": 2160, "1440p": 1440, "1080p": 1080, "720p": 720, "480p": 480}

func contains(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func qualityLimit(codec string) int64 {
	if codec == CodecAV1 {
		return 63
	}
	return 51
}

// TranscodeTargetPath mirrors transcodeTargetPath in service.ts.
func TranscodeTargetPath(sourcePath string) string {
	ext := nodeExtname(sourcePath)
	if ext == "" {
		return sourcePath + ".mkv"
	}
	if strings.ToLower(ext) == ".mkv" {
		return sourcePath
	}
	return sourcePath[:len(sourcePath)-len(ext)] + ".mkv"
}

func nodeExtname(path string) string {
	base := filepath.Base(path)
	if base == "." || base == ".." {
		return ""
	}
	index := strings.LastIndexByte(base, '.')
	if index <= 0 {
		return ""
	}
	return base[index:]
}

// ValidateTranscodeProfile mirrors validateTranscodeProfile in service.ts.
func ValidateTranscodeProfile(input TranscodeProfileInput) (TranscodeProfileInput, error) {
	name := strings.TrimSpace(input.Name)
	if name == "" {
		return input, apierr.BadRequest("Transcode profile name is required", nil)
	}
	if len([]rune(name)) > 80 {
		return input, apierr.BadRequest("Transcode profile name must be 80 characters or fewer", nil)
	}
	if !contains(codecs, input.VideoCodec) {
		return input, apierr.BadRequest("Unknown transcode video codec", nil)
	}
	if !contains(resolutions, input.Resolution) {
		return input, apierr.BadRequest("Unknown transcode resolution", nil)
	}
	if !contains(presets, input.Preset) {
		return input, apierr.BadRequest("Unknown transcode preset", nil)
	}
	if !contains(audioModes, input.AudioMode) {
		return input, apierr.BadRequest("Unknown transcode audio mode", nil)
	}
	if !contains(hardwares, input.Hardware) {
		return input, apierr.BadRequest("Unknown transcode hardware mode", nil)
	}
	var videoBitrate *int64
	var qualityValue *int64
	switch input.RateControl {
	case "bitrate":
		if input.VideoBitrateKbps == nil || *input.VideoBitrateKbps < 100 || *input.VideoBitrateKbps > 200_000 {
			return input, apierr.BadRequest("Video bitrate must be between 100 and 200000 kbps", nil)
		}
		videoBitrate = input.VideoBitrateKbps
	case "quality":
		max := qualityLimit(input.VideoCodec)
		if input.Quality == nil || *input.Quality < 0 || *input.Quality > max {
			return input, apierr.BadRequest(fmt.Sprintf("Quality must be between 0 and %d for %s", max, input.VideoCodec), nil)
		}
		qualityValue = input.Quality
	default:
		return input, apierr.BadRequest("Unknown transcode rate control", nil)
	}
	var audioBitrate *int64
	if input.AudioMode != "copy" {
		if input.AudioBitrateKbps != nil && (*input.AudioBitrateKbps < 32 || *input.AudioBitrateKbps > 512) {
			return input, apierr.BadRequest("Audio bitrate must be between 32 and 512 kbps", nil)
		}
		if input.AudioBitrateKbps != nil {
			audioBitrate = input.AudioBitrateKbps
		} else {
			fallback := int64(192)
			if input.AudioMode == "opus" {
				fallback = 128
			}
			audioBitrate = &fallback
		}
	}
	input.Name = name
	input.VideoBitrateKbps = videoBitrate
	input.Quality = qualityValue
	input.AudioBitrateKbps = audioBitrate
	return input, nil
}

var encoderLine = regexp.MustCompile(`^\s*[VASD.]{6}\s+(\S+)`)

// ParseEncoderList mirrors parseEncoderList in service.ts.
func ParseEncoderList(output string) map[string]bool {
	found := map[string]bool{}
	for _, line := range strings.Split(output, "\n") {
		line = strings.TrimSuffix(line, "\r")
		match := encoderLine.FindStringSubmatch(line)
		if len(match) > 1 {
			found[match[1]] = true
		}
	}
	return found
}

func existsSync(path string) bool {
	_, err := os.Stat(path)
	return err == nil
}

func readVendor(render string) string {
	raw, err := os.ReadFile("/sys/class/drm/" + render + "/device/vendor")
	if err != nil {
		return ""
	}
	return strings.ToLower(strings.TrimSpace(string(raw)))
}

// DetectHardware mirrors detectHardware in service.ts.
func DetectHardware(ffmpegPath string) HardwareProbe {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, ffmpegPath, "-hide_banner", "-encoders")
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	_ = cmd.Run()
	encoders := ParseEncoderList(stdout.String() + "\n" + stderr.String())
	render := ""
	for _, entry := range []string{"renderD128", "card0"} {
		if existsSync("/dev/dri/" + entry) {
			render = entry
			break
		}
	}
	vendor := ""
	if render != "" {
		vendor = readVendor(render)
	}
	return HardwareProbe{
		Encoders: encoders,
		Nvidia:   existsSync("/dev/nvidia0"),
		Dri:      render != "",
		Intel:    vendor == "0x8086",
		Amd:      vendor == "0x1002",
	}
}

func cpuEncoder(codec string, available map[string]bool) string {
	switch codec {
	case CodecH264:
		return "libx264"
	case CodecHEVC:
		return "libx265"
	}
	if available["libsvtav1"] {
		return "libsvtav1"
	}
	if available["libaom-av1"] {
		return "libaom-av1"
	}
	return ""
}

func hardwareEncoder(codec, hardware string) string {
	return codec + "_" + hardware
}

// ChooseEncoder mirrors chooseEncoder in service.ts.
func ChooseEncoder(profile TranscodeProfile, probe HardwareProbe) *EncoderChoice {
	hardwareAvailable := func(hardware string) bool {
		if !probe.Encoders[hardwareEncoder(profile.VideoCodec, hardware)] {
			return false
		}
		switch hardware {
		case "nvenc":
			return probe.Nvidia
		case "qsv":
			return probe.Dri && probe.Intel
		default:
			return probe.Dri && (probe.Intel || probe.Amd)
		}
	}
	cpu := func(warning string) *EncoderChoice {
		encoder := cpuEncoder(profile.VideoCodec, probe.Encoders)
		if encoder == "" {
			return nil
		}
		choice := &EncoderChoice{Encoder: encoder, Hardware: "cpu"}
		if warning != "" {
			choice.Warning = warning
		}
		return choice
	}
	switch profile.Hardware {
	case "cpu":
		return cpu("")
	case "auto":
		if hardwareAvailable("nvenc") {
			return &EncoderChoice{Encoder: hardwareEncoder(profile.VideoCodec, "nvenc"), Hardware: "nvenc"}
		}
		if hardwareAvailable("qsv") {
			return &EncoderChoice{Encoder: hardwareEncoder(profile.VideoCodec, "qsv"), Hardware: "qsv"}
		}
		if hardwareAvailable("vaapi") {
			return &EncoderChoice{Encoder: hardwareEncoder(profile.VideoCodec, "vaapi"), Hardware: "vaapi"}
		}
		return cpu("No supported hardware encoder was found; using CPU.")
	default:
		if hardwareAvailable(profile.Hardware) {
			return &EncoderChoice{Encoder: hardwareEncoder(profile.VideoCodec, profile.Hardware), Hardware: profile.Hardware}
		}
		return cpu(strings.ToUpper(profile.Hardware) + " is unavailable; using CPU.")
	}
}

// NormalizeVideoCodec mirrors normalizeVideoCodec in service.ts. It accepts a
// string, *string or nil for convenience.
func NormalizeVideoCodec(value any) string {
	text := ""
	switch typed := value.(type) {
	case string:
		text = typed
	case *string:
		if typed != nil {
			text = *typed
		}
	case nil:
		return ""
	default:
		return ""
	}
	switch text {
	case "h264", "avc":
		return CodecH264
	case "hevc", "h265":
		return CodecHEVC
	case "av1":
		return CodecAV1
	default:
		return ""
	}
}

// ShouldSkip mirrors shouldSkip in service.ts.
func ShouldSkip(profile TranscodeProfile, analysis scan.AnalysisResult) bool {
	if NormalizeVideoCodec(analysis.VideoCodec) != profile.VideoCodec {
		return false
	}
	limit, hasTarget := targetHeight[profile.Resolution]
	if profile.Resolution == "source" {
		hasTarget = false
	}
	if hasTarget {
		height := 0
		if analysis.Height != nil {
			height = *analysis.Height
		}
		if height > limit {
			return false
		}
	}
	if profile.RateControl == "bitrate" {
		if analysis.Bitrate == nil || *analysis.Bitrate == 0 || profile.VideoBitrateKbps == nil || *profile.VideoBitrateKbps == 0 {
			return false
		}
		return float64(*analysis.Bitrate) <= float64(*profile.VideoBitrateKbps)*1000*1.05
	}
	return false
}

func bitrateArgs(kbps int64) []string {
	maxRate := int64(math.Round(float64(kbps) * 1.5))
	return []string{"-b:v", fmt.Sprintf("%dk", kbps), "-maxrate", fmt.Sprintf("%dk", maxRate), "-bufsize", fmt.Sprintf("%dk", kbps*2)}
}

func nvencPreset(preset string) string {
	switch preset {
	case "fast":
		return "p2"
	case "slow":
		return "p6"
	default:
		return "p4"
	}
}

func svtPreset(preset string) string {
	switch preset {
	case "fast":
		return "10"
	case "slow":
		return "5"
	default:
		return "7"
	}
}

func aomCpuUsed(preset string) string {
	switch preset {
	case "fast":
		return "8"
	case "slow":
		return "4"
	default:
		return "6"
	}
}

// BuildFfmpegArgs mirrors buildFfmpegArgs in service.ts.
func BuildFfmpegArgs(input BuildArgsInput) []string {
	profile := input.Profile
	analysis := input.Analysis
	choice := input.Choice
	args := []string{
		"-hide_banner", "-loglevel", "error", "-progress", "pipe:1", "-nostats", "-y",
		"-i", input.InputPath,
		"-map", "0:v:0", "-map", "0:a?", "-map", "0:s?", "-map", "0:t?",
		"-map_metadata", "0", "-map_chapters", "0",
	}
	limit, hasTarget := targetHeight[profile.Resolution]
	if profile.Resolution == "source" {
		hasTarget = false
	}
	scale := ""
	if hasTarget {
		height := 0
		if analysis.Height != nil {
			height = *analysis.Height
		}
		if height > limit {
			scale = fmt.Sprintf("scale=-2:%d", limit)
		}
	}
	if choice.Hardware == "vaapi" {
		filters := []string{}
		if scale != "" {
			filters = append(filters, scale)
		}
		filters = append(filters, "format=nv12", "hwupload")
		args = append(args, "-vaapi_device", "/dev/dri/renderD128", "-vf", strings.Join(filters, ","))
	} else if scale != "" {
		args = append(args, "-vf", scale)
	}
	args = append(args, "-c:v", choice.Encoder)
	if choice.Hardware == "nvenc" {
		args = append(args, "-preset", nvencPreset(profile.Preset))
	}
	if choice.Hardware == "qsv" {
		args = append(args, "-preset", profile.Preset)
	}
	if choice.Hardware == "cpu" {
		switch choice.Encoder {
		case "libx264", "libx265":
			args = append(args, "-preset", profile.Preset)
		case "libsvtav1":
			args = append(args, "-preset", svtPreset(profile.Preset))
		case "libaom-av1":
			args = append(args, "-cpu-used", aomCpuUsed(profile.Preset), "-row-mt", "1")
		}
	}
	quality := int64(23)
	if profile.Quality != nil {
		quality = *profile.Quality
	}
	if profile.RateControl == "bitrate" {
		if choice.Hardware == "nvenc" {
			args = append(args, "-rc", "vbr")
		}
		if choice.Hardware == "vaapi" {
			args = append(args, "-rc_mode", "VBR")
		}
		kbps := int64(6000)
		if profile.VideoBitrateKbps != nil {
			kbps = *profile.VideoBitrateKbps
		}
		args = append(args, bitrateArgs(kbps)...)
	} else {
		switch choice.Hardware {
		case "nvenc":
			args = append(args, "-rc", "vbr", "-cq", strconv.FormatInt(quality, 10), "-b:v", "0")
		case "qsv":
			args = append(args, "-global_quality", strconv.FormatInt(quality, 10))
		case "vaapi":
			args = append(args, "-qp", strconv.FormatInt(quality, 10))
		default:
			args = append(args, "-crf", strconv.FormatInt(quality, 10))
		}
	}
	if profile.AudioMode == "copy" {
		args = append(args, "-c:a", "copy")
	} else {
		codec := "aac"
		if profile.AudioMode == "opus" {
			codec = "libopus"
		}
		audioBitrate := int64(192)
		if profile.AudioBitrateKbps != nil {
			audioBitrate = *profile.AudioBitrateKbps
		}
		args = append(args, "-c:a", codec, "-b:a", fmt.Sprintf("%dk", audioBitrate))
	}
	args = append(args, "-c:s", "copy", "-c:t", "copy", "-max_muxing_queue_size", "4096", "-f", "matroska", input.OutputPath)
	return args
}

var progressPattern = regexp.MustCompile(`^out_time_us=(\d+)`)

func progressPercent(line string, durationMs int64) (float64, bool) {
	match := progressPattern.FindStringSubmatch(strings.TrimSpace(line))
	if len(match) < 2 || durationMs <= 0 {
		return 0, false
	}
	value, err := strconv.ParseFloat(match[1], 64)
	if err != nil {
		return 0, false
	}
	percent := (value / 1000 / float64(durationMs)) * 100
	if percent < 0 {
		percent = 0
	}
	if percent > 99 {
		percent = 99
	}
	return percent, true
}

func cancelledError(ctx context.Context) error {
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return nil
}

func runFfmpeg(ctx context.Context, bin string, args []string, durationMs int64, onProgress func(float64)) error {
	if err := cancelledError(ctx); err != nil {
		return err
	}
	cmd := exec.CommandContext(ctx, bin, args...)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	var wg sync.WaitGroup
	wg.Add(2)
	var errBuf strings.Builder
	var errMu sync.Mutex
	go func() {
		defer wg.Done()
		scanner := bufio.NewScanner(stdout)
		for scanner.Scan() {
			if onProgress == nil {
				continue
			}
			if percent, ok := progressPercent(scanner.Text(), durationMs); ok {
				onProgress(percent)
			}
		}
	}()
	go func() {
		defer wg.Done()
		reader := bufio.NewReader(stderr)
		chunk := make([]byte, 4096)
		for {
			n, readErr := reader.Read(chunk)
			if n > 0 {
				errMu.Lock()
				errBuf.Write(chunk[:n])
				if errBuf.Len() > 8000 {
					text := errBuf.String()
					errBuf.Reset()
					errBuf.WriteString(text[len(text)-8000:])
				}
				errMu.Unlock()
			}
			if readErr != nil {
				return
			}
		}
	}()
	waitErr := cmd.Wait()
	wg.Wait()
	if err := cancelledError(ctx); err != nil {
		return err
	}
	if waitErr == nil {
		return nil
	}
	errMu.Lock()
	text := strings.TrimSpace(errBuf.String())
	errMu.Unlock()
	if text != "" {
		lines := strings.Split(strings.ReplaceAll(text, "\r\n", "\n"), "\n")
		if len(lines) > 3 {
			lines = lines[len(lines)-3:]
		}
		if joined := strings.Join(lines, " "); joined != "" {
			return errors.New(joined)
		}
	}
	code := -1
	var exitErr *exec.ExitError
	if errors.As(waitErr, &exitErr) {
		code = exitErr.ExitCode()
	}
	return fmt.Errorf("ffmpeg exited with code %d", code)
}

func safeRelative(root, file string) string {
	rel, err := filepath.Rel(root, file)
	if err != nil || rel == "" || strings.HasPrefix(rel, "..") {
		return filepath.Base(file)
	}
	resolved := filepath.Clean(filepath.Join(root, rel))
	resolvedFile := filepath.Clean(file)
	absResolved, errA := filepath.Abs(resolved)
	absFile, errB := filepath.Abs(resolvedFile)
	if errA != nil || errB != nil || absResolved != absFile {
		return filepath.Base(file)
	}
	return rel
}

func cleanupStaleTranscodeDirs(parent string) {
	root := filepath.Join(parent, ".whydah-transcode")
	entries, err := os.ReadDir(root)
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-24 * time.Hour).UnixMilli()
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		full := filepath.Join(root, entry.Name())
		info, err := os.Stat(full)
		if err == nil && info.ModTime().UnixMilli() < cutoff {
			_ = os.RemoveAll(full)
		}
	}
}

func copyFile(source, destination string) error {
	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.Create(destination)
	if err != nil {
		return err
	}
	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()
		return err
	}
	return out.Close()
}

func linkOrCopy(source, destination string) error {
	if err := os.MkdirAll(filepath.Dir(destination), 0o755); err != nil {
		return err
	}
	if err := os.Link(source, destination); err == nil {
		return nil
	}
	return copyFile(source, destination)
}

func scanProfile(row interface{ Scan(...any) error }, withAssigned bool) (TranscodeProfile, error) {
	var profile TranscodeProfile
	var bitrate, qualityValue, audioBitrate, assigned sql.NullInt64
	dest := []any{
		&profile.ID, &profile.Name, &profile.VideoCodec, &profile.Resolution, &profile.RateControl,
		&bitrate, &qualityValue, &profile.Preset, &profile.AudioMode, &audioBitrate, &profile.Hardware,
	}
	if withAssigned {
		dest = append(dest, &assigned)
	}
	if err := row.Scan(dest...); err != nil {
		return profile, err
	}
	if bitrate.Valid {
		value := bitrate.Int64
		profile.VideoBitrateKbps = &value
	}
	if qualityValue.Valid {
		value := qualityValue.Int64
		profile.Quality = &value
	}
	if audioBitrate.Valid {
		value := audioBitrate.Int64
		profile.AudioBitrateKbps = &value
	}
	if withAssigned && assigned.Valid {
		value := assigned.Int64
		profile.AssignedCount = &value
	}
	return profile, nil
}

const profileRows = `tp.id, tp.name, tp.video_codec, tp.resolution, tp.rate_control, tp.video_bitrate_kbps, tp.quality, tp.preset, tp.audio_mode, tp.audio_bitrate_kbps, tp.hardware`
const profileRowsWithCount = profileRows + `, (SELECT COUNT(*) FROM library_items li WHERE li.transcode_profile_id = tp.id)`

// List returns all transcode profiles ordered by name.
func (s *Service) List(ctx context.Context) ([]TranscodeProfile, error) {
	rows, err := s.db.Query(ctx, `SELECT `+profileRowsWithCount+` FROM transcode_profiles tp ORDER BY tp.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []TranscodeProfile{}
	for rows.Next() {
		profile, err := scanProfile(rows, true)
		if err != nil {
			return nil, err
		}
		out = append(out, profile)
	}
	return out, rows.Err()
}

// Get returns one profile or nil when missing.
func (s *Service) Get(ctx context.Context, id string) (*TranscodeProfile, error) {
	profile, err := scanProfile(s.db.QueryRow(ctx, `SELECT `+profileRowsWithCount+` FROM transcode_profiles tp WHERE tp.id = ?`, id), true)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &profile, nil
}

// Save validates and upserts a profile.
func (s *Service) Save(ctx context.Context, input TranscodeProfileInput) (TranscodeProfile, error) {
	value, err := ValidateTranscodeProfile(input)
	if err != nil {
		return TranscodeProfile{}, err
	}
	id := ""
	if value.ID != nil && *value.ID != "" {
		id = *value.ID
	} else {
		id = ids.NewULID()
	}
	now := time.Now().UnixMilli()
	if _, err := s.db.Exec(ctx,
		`INSERT INTO transcode_profiles
		  (id, name, video_codec, resolution, rate_control, video_bitrate_kbps, quality, preset, audio_mode, audio_bitrate_kbps, hardware, created_at, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, video_codec = excluded.video_codec, resolution = excluded.resolution,
		   rate_control = excluded.rate_control, video_bitrate_kbps = excluded.video_bitrate_kbps, quality = excluded.quality,
		   preset = excluded.preset, audio_mode = excluded.audio_mode, audio_bitrate_kbps = excluded.audio_bitrate_kbps,
		   hardware = excluded.hardware, updated_at = excluded.updated_at`,
		id, value.Name, value.VideoCodec, value.Resolution, value.RateControl, value.VideoBitrateKbps, value.Quality,
		value.Preset, value.AudioMode, value.AudioBitrateKbps, value.Hardware, now, now); err != nil {
		return TranscodeProfile{}, err
	}
	profile, err := s.Get(ctx, id)
	if err != nil {
		return TranscodeProfile{}, err
	}
	if profile == nil {
		return TranscodeProfile{}, apierr.NotFound("Transcode profile")
	}
	return *profile, nil
}

// Delete removes a profile when it is not assigned.
func (s *Service) Delete(ctx context.Context, id string) error {
	profile, err := s.Get(ctx, id)
	if err != nil {
		return err
	}
	if profile == nil {
		return apierr.NotFound("Transcode profile")
	}
	var used int64
	if err := s.db.QueryRow(ctx, `SELECT COUNT(*) AS n FROM library_items WHERE transcode_profile_id = ?`, id).Scan(&used); err != nil {
		return err
	}
	if used > 0 {
		return apierr.BadRequest(fmt.Sprintf("Profile is assigned to %d item(s)", used), nil)
	}
	_, err = s.db.Exec(ctx, `DELETE FROM transcode_profiles WHERE id = ?`, id)
	return err
}

// ProfileForItem returns the profile assigned to a library item.
func (s *Service) ProfileForItem(ctx context.Context, itemID string) (*TranscodeProfile, error) {
	profile, err := scanProfile(s.db.QueryRow(ctx,
		`SELECT `+profileRows+` FROM library_items li JOIN transcode_profiles tp ON tp.id = li.transcode_profile_id WHERE li.id = ?`, itemID), false)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &profile, nil
}

// PrepareForImport transcodes a download folder into a staging mirror.
func (s *Service) PrepareForImport(options PrepareOptions) (PrepareResult, error) {
	rootInfo, err := os.Stat(options.RootPath)
	if err != nil {
		return PrepareResult{}, err
	}
	tempParent := filepath.Dir(options.RootPath)
	relBase := tempParent
	if rootInfo.IsDir() {
		relBase = options.RootPath
	}
	ctx := options.Signal
	if ctx == nil {
		ctx = context.Background()
	}
	logger := options.Logger
	if logger == nil {
		logger = s.logger
	}
	cleanupStaleTranscodeDirs(tempParent)
	tempDir := filepath.Join(tempParent, ".whydah-transcode", options.JobID)
	_ = os.RemoveAll(tempDir)
	if err := os.MkdirAll(tempDir, 0o755); err != nil {
		return PrepareResult{}, err
	}
	summary := TranscodeSummary{Warnings: []string{}}
	cleanup := func() error {
		_ = os.RemoveAll(tempDir)
		return nil
	}
	files, err := importer.CollectVideoFiles(options.RootPath, options.VideoExtensions)
	if err != nil {
		_ = cleanup()
		return PrepareResult{}, err
	}
	if len(files) == 0 {
		_ = cleanup()
		return PrepareResult{OutputPath: nil, Summary: summary, Cleanup: cleanup}, nil
	}
	probe := DetectHardware(s.ffmpeg())
	completed := 0
	run := func() error {
		for _, file := range files {
			if err := cancelledError(ctx); err != nil {
				return err
			}
			rel := safeRelative(relBase, file)
			ext := nodeExtname(file)
			originalOutput := filepath.Join(tempDir, rel)
			transcodedOutput := filepath.Join(tempDir, rel[:len(rel)-len(ext)]+".mkv")
			var analysis *scan.AnalysisResult
			if s.analyzer == nil {
				summary.Failed++
				summary.Warnings = append(summary.Warnings, fmt.Sprintf("%s: could not probe (analyzer is not available)", filepath.Base(file)))
			} else if result, analyzeErr := s.analyzer.Analyze(file, 120_000); analyzeErr != nil {
				summary.Failed++
				summary.Warnings = append(summary.Warnings, fmt.Sprintf("%s: could not probe (%s)", filepath.Base(file), analyzeErr.Error()))
			} else {
				analysis = &result
			}
			if analysis != nil && ShouldSkip(options.Profile, *analysis) {
				summary.Skipped++
				if err := linkOrCopy(file, originalOutput); err != nil {
					return err
				}
			} else if analysis != nil {
				choice := ChooseEncoder(options.Profile, probe)
				if choice == nil {
					summary.Failed++
					summary.Warnings = append(summary.Warnings, fmt.Sprintf("%s: no %s encoder is available", filepath.Base(file), options.Profile.VideoCodec))
					if err := linkOrCopy(file, originalOutput); err != nil {
						return err
					}
				} else {
					if choice.Warning != "" {
						summary.Warnings = append(summary.Warnings, choice.Warning)
					}
					percentFn := func(percent float64) {
						if options.OnProgress != nil {
							options.OnProgress(((float64(completed) + percent/100) / float64(len(files))) * 100)
						}
					}
					duration := int64(0)
					if analysis.DurationMs != nil {
						duration = *analysis.DurationMs
					}
					args := BuildFfmpegArgs(BuildArgsInput{
						Profile: options.Profile, InputPath: file, OutputPath: transcodedOutput + ".part",
						Analysis: *analysis, Choice: *choice,
					})
					runErr := runFfmpeg(ctx, s.ffmpeg(), args, duration, percentFn)
					if runErr == nil {
						if renameErr := os.Rename(transcodedOutput+".part", transcodedOutput); renameErr != nil {
							runErr = renameErr
						} else {
							summary.Transcoded++
						}
					}
					if runErr != nil {
						_ = os.Remove(transcodedOutput + ".part")
						if abortErr := cancelledError(ctx); abortErr != nil {
							return abortErr
						}
						handled := false
						if choice.Hardware != "cpu" {
							cpuProfile := options.Profile
							cpuProfile.Hardware = "cpu"
							cpuChoice := ChooseEncoder(cpuProfile, probe)
							if cpuChoice != nil {
								summary.Warnings = append(summary.Warnings, fmt.Sprintf("%s: %s failed; retrying on CPU", filepath.Base(file), choice.Hardware))
								cpuArgs := BuildFfmpegArgs(BuildArgsInput{
									Profile: options.Profile, InputPath: file, OutputPath: transcodedOutput + ".part",
									Analysis: *analysis, Choice: *cpuChoice,
								})
								retryErr := runFfmpeg(ctx, s.ffmpeg(), cpuArgs, duration, percentFn)
								if retryErr == nil {
									if renameErr := os.Rename(transcodedOutput+".part", transcodedOutput); renameErr != nil {
										retryErr = renameErr
									} else {
										summary.Transcoded++
										handled = true
									}
								}
								if retryErr != nil {
									_ = os.Remove(transcodedOutput + ".part")
									if abortErr := cancelledError(ctx); abortErr != nil {
										return abortErr
									}
									summary.Failed++
									summary.Warnings = append(summary.Warnings, fmt.Sprintf("%s: %s", filepath.Base(file), retryErr.Error()))
									if err := linkOrCopy(file, originalOutput); err != nil {
										return err
									}
									handled = true
								}
							}
						}
						if !handled {
							summary.Failed++
							summary.Warnings = append(summary.Warnings, fmt.Sprintf("%s: %s", filepath.Base(file), runErr.Error()))
							if err := linkOrCopy(file, originalOutput); err != nil {
								return err
							}
						}
					}
				}
			} else {
				if err := linkOrCopy(file, originalOutput); err != nil {
					return err
				}
			}
			for _, sidecar := range importer.DiscoverSidecarFiles(file) {
				sidecarRel := safeRelative(relBase, sidecar)
				target := filepath.Join(tempDir, sidecarRel)
				if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
					return err
				}
				_ = copyFile(sidecar, target)
			}
			completed++
			if options.OnProgress != nil {
				options.OnProgress((float64(completed) / float64(len(files))) * 100)
			}
		}
		return nil
	}
	if err := run(); err != nil {
		_ = cleanup()
		return PrepareResult{}, err
	}
	if summary.Transcoded == 0 {
		_ = cleanup()
		return PrepareResult{OutputPath: nil, Summary: summary, Cleanup: cleanup}, nil
	}
	if summary.Failed > 0 {
		logger.Warn("some files were imported without transcoding", "summary", summary, "profile", options.Profile.Name)
	}
	outputPath := tempDir
	return PrepareResult{OutputPath: &outputPath, Summary: summary, Cleanup: cleanup}, nil
}

type transcodeFileInfo struct {
	Size  int64
	Mtime int64
	Dev   string
	Inode string
}

func statTranscodeFile(path string) (*transcodeFileInfo, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	dev, inode := identityDevInode(info)
	return &transcodeFileInfo{
		Size: info.Size(), Mtime: info.ModTime().UnixMilli(), Dev: dev, Inode: inode,
	}, nil
}

// TranscodeExistingFiles re-encodes existing library files in place.
func (s *Service) TranscodeExistingFiles(options ExistingFilesOptions) (ExistingTranscodeResult, error) {
	summary := ExistingTranscodeResult{
		TranscodeSummary: TranscodeSummary{Warnings: []string{}},
		Files:            []ExistingTranscodeOutcome{},
	}
	if len(options.Files) == 0 {
		return summary, nil
	}
	ctx := options.Signal
	if ctx == nil {
		ctx = context.Background()
	}
	probe := DetectHardware(s.ffmpeg())
	total := len(options.Files)
	completed := 0
	reportProgress := func(fraction float64) {
		if options.OnProgress != nil {
			options.OnProgress(((float64(completed) + fraction) / float64(total)) * 100)
		}
	}
	fail := func(record ExistingTranscodeFile, sizeBefore int64, warning string) {
		summary.Failed++
		summary.Warnings = append(summary.Warnings, warning)
		summary.Files = append(summary.Files, ExistingTranscodeOutcome{
			ID: record.ID, Path: record.Path, NewPath: nil, Status: "failed", Warning: warning,
			SizeBefore: sizeBefore, SizeAfter: nil,
		})
	}
	for _, record := range options.Files {
		if err := cancelledError(ctx); err != nil {
			return summary, err
		}
		before, err := statTranscodeFile(record.Path)
		if err != nil || !isRegularFile(record.Path) {
			fail(record, 0, fmt.Sprintf("%s: file not found", filepath.Base(record.Path)))
			completed++
			reportProgress(0)
			continue
		}
		if s.analyzer == nil {
			fail(record, before.Size, fmt.Sprintf("%s: could not probe (analyzer is not available)", filepath.Base(record.Path)))
			completed++
			reportProgress(0)
			continue
		}
		analysis, analyzeErr := s.analyzer.Analyze(record.Path, 120_000)
		if analyzeErr != nil {
			fail(record, before.Size, fmt.Sprintf("%s: could not probe (%s)", filepath.Base(record.Path), analyzeErr.Error()))
			completed++
			reportProgress(0)
			continue
		}
		if ShouldSkip(options.Profile, analysis) {
			summary.Skipped++
			sizeAfter := before.Size
			newPath := record.Path
			summary.Files = append(summary.Files, ExistingTranscodeOutcome{
				ID: record.ID, Path: record.Path, NewPath: &newPath, Status: "skipped",
				SizeBefore: before.Size, SizeAfter: &sizeAfter,
			})
			completed++
			reportProgress(0)
			continue
		}
		target := TranscodeTargetPath(record.Path)
		if target != record.Path && existsSync(target) {
			fail(record, before.Size, fmt.Sprintf("%s: target already exists (%s)", filepath.Base(record.Path), filepath.Base(target)))
			completed++
			reportProgress(0)
			continue
		}
		choice := ChooseEncoder(options.Profile, probe)
		if choice == nil {
			fail(record, before.Size, fmt.Sprintf("%s: no %s encoder is available", filepath.Base(record.Path), options.Profile.VideoCodec))
			completed++
			reportProgress(0)
			continue
		}
		if choice.Warning != "" {
			summary.Warnings = append(summary.Warnings, choice.Warning)
		}
		temp := fmt.Sprintf("%s.whydah-transcode-%s.part", target, options.JobID)
		_ = os.Remove(temp)
		duration := int64(0)
		if analysis.DurationMs != nil {
			duration = *analysis.DurationMs
		}
		progressFn := func(percent float64) { reportProgress(percent / 100) }
		failure := ""
		runErr := runFfmpeg(ctx, s.ffmpeg(), BuildFfmpegArgs(BuildArgsInput{
			Profile: options.Profile, InputPath: record.Path, OutputPath: temp, Analysis: analysis, Choice: *choice,
		}), duration, progressFn)
		if runErr != nil {
			if abortErr := cancelledError(ctx); abortErr != nil {
				_ = os.Remove(temp)
				return summary, abortErr
			}
			if choice.Hardware != "cpu" {
				_ = os.Remove(temp)
				cpuProfile := options.Profile
				cpuProfile.Hardware = "cpu"
				cpuChoice := ChooseEncoder(cpuProfile, probe)
				if cpuChoice != nil {
					summary.Warnings = append(summary.Warnings, fmt.Sprintf("%s: %s failed; retrying on CPU", filepath.Base(record.Path), choice.Hardware))
					retryErr := runFfmpeg(ctx, s.ffmpeg(), BuildFfmpegArgs(BuildArgsInput{
						Profile: options.Profile, InputPath: record.Path, OutputPath: temp, Analysis: analysis, Choice: *cpuChoice,
					}), duration, progressFn)
					if retryErr != nil {
						if abortErr := cancelledError(ctx); abortErr != nil {
							_ = os.Remove(temp)
							return summary, abortErr
						}
						failure = retryErr.Error()
					}
				} else {
					failure = runErr.Error()
				}
			} else {
				failure = runErr.Error()
			}
		}
		if failure != "" {
			_ = os.Remove(temp)
			fail(record, before.Size, fmt.Sprintf("%s: %s", filepath.Base(record.Path), failure))
			completed++
			reportProgress(0)
			continue
		}
		if abortErr := cancelledError(ctx); abortErr != nil {
			_ = os.Remove(temp)
			return summary, abortErr
		}
		if target != record.Path && existsSync(target) {
			_ = os.Remove(temp)
			fail(record, before.Size, fmt.Sprintf("%s: target appeared during transcode (%s)", filepath.Base(record.Path), filepath.Base(target)))
			completed++
			reportProgress(0)
			continue
		}
		if err := os.Rename(temp, target); err != nil {
			_ = os.Remove(temp)
			fail(record, before.Size, fmt.Sprintf("%s: could not replace file (%s)", filepath.Base(record.Path), err.Error()))
			completed++
			reportProgress(0)
			continue
		}
		after, afterErr := statTranscodeFile(target)
		if afterErr == nil {
			afterErr = s.recordExistingTranscode(record, target, after, options.Profile, analysis)
		}
		if after == nil || afterErr != nil {
			if target != record.Path {
				_ = os.Remove(target)
			}
			message := "transcoded file is missing"
			if afterErr != nil && after != nil {
				message = afterErr.Error()
			}
			fail(record, before.Size, fmt.Sprintf("%s: %s", filepath.Base(record.Path), message))
			completed++
			reportProgress(0)
			continue
		}
		if target != record.Path {
			if err := os.Remove(record.Path); err != nil {
				summary.Warnings = append(summary.Warnings, fmt.Sprintf("%s: could not remove original (%s)", filepath.Base(record.Path), err.Error()))
			}
		}
		summary.Transcoded++
		sizeAfter := after.Size
		newPath := target
		summary.Files = append(summary.Files, ExistingTranscodeOutcome{
			ID: record.ID, Path: record.Path, NewPath: &newPath, Status: "transcoded",
			SizeBefore: before.Size, SizeAfter: &sizeAfter,
		})
		completed++
		reportProgress(0)
	}
	return summary, nil
}

func isRegularFile(path string) bool {
	info, err := os.Stat(path)
	return err == nil && info.Mode().IsRegular()
}

func (s *Service) recordExistingTranscode(record ExistingTranscodeFile, target string, after *transcodeFileInfo, profile TranscodeProfile, analysis scan.AnalysisResult) error {
	var parsed *release.ParsedRelease
	if record.ParsedRelease != nil && *record.ParsedRelease != "" {
		var value release.ParsedRelease
		if err := json.Unmarshal([]byte(*record.ParsedRelease), &value); err == nil {
			parsed = &value
		}
	}
	if parsed != nil {
		container := "mkv"
		parsed.Container = &container
		switch profile.VideoCodec {
		case CodecH264:
			parsed.VideoCodec = "x264"
		case CodecHEVC:
			parsed.VideoCodec = "x265"
		case CodecAV1:
			parsed.VideoCodec = "av1"
		}
		if profile.Resolution == "source" {
			parsed.Resolution = analysis.Resolution
		} else if value, err := strconv.Atoi(strings.TrimSuffix(profile.Resolution, "p")); err == nil {
			parsed.Resolution = value
		}
		if profile.AudioMode != "copy" {
			parsed.AudioCodec = profile.AudioMode
		}
	}
	var parsedValue any
	var qualityValue any
	if parsed != nil {
		encoded, err := json.Marshal(parsed)
		if err != nil {
			return err
		}
		parsedValue = string(encoded)
		qualityDef := quality.ResolveQuality(*parsed, nil)
		qualityEncoded, err := json.Marshal(struct {
			ID   int    `json:"id"`
			Name string `json:"name"`
			Rank int    `json:"rank"`
		}{qualityDef.ID, qualityDef.Name, qualityDef.Rank})
		if err != nil {
			return err
		}
		qualityValue = string(qualityEncoded)
	}
	now := time.Now().UnixMilli()
	ctx := context.Background()
	return s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
		if _, err := tx.Exec(ctx,
			`UPDATE media_files SET path = ?, size = ?, mtime = ?, dev = ?, inode = ?, parsed_release = ?, quality_json = ?, analysis_id = NULL, last_seen_at = ? WHERE id = ?`,
			target, after.Size, after.Mtime, after.Dev, after.Inode, parsedValue, qualityValue, now, record.ID); err != nil {
			return err
		}
		_, err := tx.Exec(ctx,
			`INSERT INTO file_history (id, media_file_id, action, from_path, to_path, reason, at) VALUES (?, ?, 'transcoded', ?, ?, ?, ?)`,
			ids.NewULID(), record.ID, record.Path, target, "Transcode profile: "+profile.Name, now)
		return err
	})
}
