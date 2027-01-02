package transcode

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/faaaaq/whydah/internal/scan"
	"github.com/faaaaq/whydah/internal/testutil"
)

func TestMain(m *testing.M) {
	if os.Getenv("WHYDAH_FAKE_FFMPEG") == "1" {
		args := os.Args[1:]
		if len(args) >= 2 && args[0] == "-hide_banner" && args[1] == "-encoders" {
			fmt.Println(" V....D libx264  H.264")
			os.Exit(0)
		}
		if os.Getenv("WHYDAH_FAKE_FFMPEG_FAIL") == "1" {
			fmt.Fprintln(os.Stderr, "fake ffmpeg failure")
			os.Exit(1)
		}
		input := ""
		output := ""
		if len(args) > 0 {
			output = args[len(args)-1]
		}
		for i := 0; i < len(args)-1; i++ {
			if args[i] == "-i" {
				input = args[i+1]
			}
		}
		if input == "" || output == "" {
			fmt.Fprintln(os.Stderr, "fake ffmpeg: missing input or output")
			os.Exit(1)
		}
		data, err := os.ReadFile(input)
		if err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		if err := os.WriteFile(output, data, 0o644); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		fmt.Println("out_time_us=1000000")
		fmt.Println("progress=end")
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func strp(value string) *string { return &value }
func intp(value int) *int       { return &value }
func i64p(value int64) *int64   { return &value }

func testAnalysis(overrides func(*scan.AnalysisResult)) scan.AnalysisResult {
	result := scan.AnalysisResult{
		VideoCodec: strp("hevc"), Width: intp(3840), Height: intp(2160), Resolution: 2160,
		Hdr: []string{}, Audio: []scan.AudioStream{}, Subtitles: []scan.SubtitleStream{},
		Container: strp("matroska"), DurationMs: i64p(60_000), Bitrate: i64p(20_000_000),
		AudioLanguages: []string{}, AudioLanguageConfidence: "unknown", Titles: []string{},
		AnalyzedAt: 1, AnalyzerVersion: "test",
	}
	if overrides != nil {
		overrides(&result)
	}
	return result
}

func testProfile(overrides func(*TranscodeProfile)) TranscodeProfile {
	profile := TranscodeProfile{
		ID: "p1", Name: "1080p H.264", VideoCodec: "h264", Resolution: "1080p",
		RateControl: "quality", VideoBitrateKbps: nil, Quality: i64p(20),
		Preset: "medium", AudioMode: "copy", AudioBitrateKbps: nil, Hardware: "auto",
	}
	if overrides != nil {
		overrides(&profile)
	}
	return profile
}

func TestBuildFfmpegArgs(t *testing.T) {
	cpu := BuildFfmpegArgs(BuildArgsInput{
		Profile: testProfile(nil), InputPath: "/in/file.mkv", OutputPath: "/out/file.mkv.part",
		Analysis: testAnalysis(nil), Choice: EncoderChoice{Encoder: "libx264", Hardware: "cpu"},
	})
	joined := strings.Join(cpu, " ")
	for _, want := range []string{"-vf scale=-2:1080", "-c:v libx264", "-preset medium", "-crf 20", "-c:a copy", "-c:s copy", "-c:t copy", "-map_metadata 0", "-f matroska"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("cpu args missing %q: %v", want, cpu)
		}
	}
	nvenc := BuildFfmpegArgs(BuildArgsInput{
		Profile: testProfile(func(p *TranscodeProfile) {
			p.RateControl = "bitrate"
			p.VideoBitrateKbps = i64p(8000)
			p.Quality = nil
		}),
		InputPath: "/in.mkv", OutputPath: "/out.mkv.part",
		Analysis: testAnalysis(func(a *scan.AnalysisResult) {
			a.Height = intp(1080)
			a.VideoCodec = strp("h264")
		}),
		Choice: EncoderChoice{Encoder: "h264_nvenc", Hardware: "nvenc"},
	})
	joined = strings.Join(nvenc, " ")
	for _, want := range []string{"-c:v h264_nvenc", "-preset p4", "-rc vbr", "-b:v 8000k", "-maxrate 12000k"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("nvenc args missing %q: %v", want, nvenc)
		}
	}
	if strings.Contains(joined, "-vf") {
		t.Fatalf("nvenc args should not scale: %v", nvenc)
	}
	vaapi := BuildFfmpegArgs(BuildArgsInput{
		Profile: testProfile(func(p *TranscodeProfile) {
			p.VideoCodec = "hevc"
			p.Quality = i64p(23)
		}),
		InputPath: "/in.mkv", OutputPath: "/out.mkv.part",
		Analysis: testAnalysis(nil),
		Choice:   EncoderChoice{Encoder: "hevc_vaapi", Hardware: "vaapi"},
	})
	joined = strings.Join(vaapi, " ")
	for _, want := range []string{"-vaapi_device /dev/dri/renderD128", "scale=-2:1080,format=nv12,hwupload", "-c:v hevc_vaapi", "-qp 23"} {
		if !strings.Contains(joined, want) {
			t.Fatalf("vaapi args missing %q: %v", want, vaapi)
		}
	}
	qsv := BuildFfmpegArgs(BuildArgsInput{
		Profile: testProfile(nil), InputPath: "/in.mkv", OutputPath: "/out.mkv.part",
		Analysis: testAnalysis(func(a *scan.AnalysisResult) {
			a.VideoCodec = strp("h264")
			a.Height = intp(1080)
		}),
		Choice: EncoderChoice{Encoder: "h264_qsv", Hardware: "qsv"},
	})
	joined = strings.Join(qsv, " ")
	if !strings.Contains(joined, "-c:v h264_qsv") || !strings.Contains(joined, "-global_quality 20") {
		t.Fatalf("qsv args = %v", qsv)
	}
	av1 := BuildFfmpegArgs(BuildArgsInput{
		Profile: testProfile(func(p *TranscodeProfile) {
			p.VideoCodec = "av1"
			p.Quality = i64p(30)
		}),
		InputPath: "/in.mkv", OutputPath: "/out.mkv.part",
		Analysis: testAnalysis(nil),
		Choice:   EncoderChoice{Encoder: "libaom-av1", Hardware: "cpu"},
	})
	joined = strings.Join(av1, " ")
	if !strings.Contains(joined, "-c:v libaom-av1") || !strings.Contains(joined, "-cpu-used 6") {
		t.Fatalf("av1 args = %v", av1)
	}
}

func TestEncoderSelection(t *testing.T) {
	encoders := ParseEncoderList(" V....D libx264  H.264\n V....D h264_nvenc  NVIDIA")
	want := map[string]bool{"libx264": true, "h264_nvenc": true}
	if !reflect.DeepEqual(encoders, want) {
		t.Fatalf("encoders = %v", encoders)
	}
	cpuProbe := HardwareProbe{Encoders: map[string]bool{
		"libx264": true, "libx265": true, "libsvtav1": true,
		"h264_nvenc": true, "hevc_nvenc": true, "av1_nvenc": true,
		"h264_qsv": true, "h264_vaapi": true,
	}}
	gpuProbe := cpuProbe
	gpuProbe.Nvidia = true
	choice := ChooseEncoder(testProfile(nil), gpuProbe)
	if choice == nil || choice.Encoder != "h264_nvenc" || choice.Hardware != "nvenc" {
		t.Fatalf("auto nvenc choice = %+v", choice)
	}
	cpu := ChooseEncoder(testProfile(func(p *TranscodeProfile) { p.Hardware = "cpu" }), cpuProbe)
	if cpu == nil || cpu.Encoder != "libx264" || cpu.Hardware != "cpu" {
		t.Fatalf("cpu choice = %+v", cpu)
	}
	missing := ChooseEncoder(testProfile(func(p *TranscodeProfile) { p.Hardware = "vaapi" }), cpuProbe)
	if missing == nil || missing.Encoder != "libx264" || missing.Hardware != "cpu" || !strings.Contains(strings.ToLower(missing.Warning), "unavailable") {
		t.Fatalf("vaapi fallback = %+v", missing)
	}
}

func TestSkipLogicAndValidation(t *testing.T) {
	if ShouldSkip(testProfile(func(p *TranscodeProfile) { p.Resolution = "source" }), testAnalysis(func(a *scan.AnalysisResult) {
		a.VideoCodec = strp("h264")
		a.Height = intp(1080)
	})) {
		t.Fatal("source quality profile should not skip")
	}
	if ShouldSkip(testProfile(func(p *TranscodeProfile) { p.Resolution = "720p" }), testAnalysis(func(a *scan.AnalysisResult) {
		a.VideoCodec = strp("h264")
		a.Height = intp(1080)
	})) {
		t.Fatal("larger source must not skip")
	}
	if !ShouldSkip(testProfile(func(p *TranscodeProfile) {
		p.VideoCodec = "hevc"
		p.Resolution = "source"
		p.RateControl = "bitrate"
		p.VideoBitrateKbps = i64p(8000)
	}), testAnalysis(func(a *scan.AnalysisResult) { a.Bitrate = i64p(7_000_000) })) {
		t.Fatal("same codec and lower bitrate should skip")
	}
	if got := NormalizeVideoCodec("h265"); got != "hevc" {
		t.Fatalf("normalize = %q", got)
	}
	if _, err := ValidateTranscodeProfile(TranscodeProfileInput{
		Name: "P", VideoCodec: "h264", Resolution: "1080p", RateControl: "bitrate",
		VideoBitrateKbps: i64p(0), Preset: "medium", AudioMode: "copy", Hardware: "auto",
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "bitrate") {
		t.Fatalf("invalid bitrate error = %v", err)
	}
	if _, err := ValidateTranscodeProfile(TranscodeProfileInput{
		Name: "P", VideoCodec: "av1", Resolution: "1080p", RateControl: "quality",
		Quality: i64p(64), Preset: "medium", AudioMode: "copy", Hardware: "auto",
	}); err == nil || !strings.Contains(strings.ToLower(err.Error()), "quality") {
		t.Fatalf("invalid quality error = %v", err)
	}
	validated, err := ValidateTranscodeProfile(TranscodeProfileInput{
		Name: "P", VideoCodec: "h264", Resolution: "1080p", RateControl: "quality",
		Quality: i64p(20), Preset: "medium", AudioMode: "opus", AudioBitrateKbps: nil, Hardware: "auto",
	})
	if err != nil || validated.AudioBitrateKbps == nil || *validated.AudioBitrateKbps != 128 {
		t.Fatalf("opus default audio bitrate = %+v err=%v", validated, err)
	}
}

func TestTargetPathAndScope(t *testing.T) {
	cases := map[string]string{
		"/movies/Film.mkv":    "/movies/Film.mkv",
		"/movies/Film.MKV":    "/movies/Film.MKV",
		"/movies/Film.mp4":    "/movies/Film.mkv",
		"/tv/Show S01E01.avi": "/tv/Show S01E01.mkv",
		"/movies/Film":        "/movies/Film.mkv",
	}
	for input, want := range cases {
		if got := TranscodeTargetPath(input); got != want {
			t.Fatalf("TargetPath(%q) = %q want %q", input, got, want)
		}
	}
	row := func(overrides func(*ScopeRecord)) ScopeRecord {
		record := ScopeRecord{ID: "f1", Path: "/tv/Show/Season 2/Show - S02E03.mkv", ParsedSeason: intp(2), ParsedEpisode: intp(3), EpSeason: intp(2), EpEpisode: intp(3)}
		if overrides != nil {
			overrides(&record)
		}
		return record
	}
	if !FileMatchesTranscodeScope(row(nil), ScopeItem, nil, nil) {
		t.Fatal("item scope should match")
	}
	if !FileMatchesTranscodeScope(row(nil), ScopeSeason, intp(2), nil) || FileMatchesTranscodeScope(row(nil), ScopeSeason, intp(1), nil) {
		t.Fatal("season matching failed")
	}
	if !FileMatchesTranscodeScope(row(nil), ScopeEpisode, intp(2), intp(3)) ||
		FileMatchesTranscodeScope(row(nil), ScopeEpisode, intp(2), intp(4)) ||
		FileMatchesTranscodeScope(row(nil), ScopeEpisode, intp(1), intp(3)) {
		t.Fatal("episode matching failed")
	}
	multi := row(func(r *ScopeRecord) {
		release := `{"season":2,"episodes":[3,4]}`
		r.ParsedRelease = &release
		r.ParsedEpisode = intp(3)
	})
	if !FileMatchesTranscodeScope(multi, ScopeEpisode, intp(2), intp(4)) {
		t.Fatal("multi-episode release failed")
	}
	unlinked := row(func(r *ScopeRecord) {
		r.EpSeason = nil
		r.EpEpisode = nil
		r.ParsedSeason = intp(0)
		r.ParsedEpisode = intp(1)
	})
	if !FileMatchesTranscodeScope(unlinked, ScopeSeason, intp(0), nil) ||
		!FileMatchesTranscodeScope(unlinked, ScopeEpisode, intp(0), intp(1)) {
		t.Fatal("parsed fallback failed")
	}
	if TranscodeScopeLabel(ScopeItem, nil, nil) != "all files" ||
		TranscodeScopeLabel(ScopeSeason, intp(2), nil) != "Season 2" ||
		TranscodeScopeLabel(ScopeSeason, intp(0), nil) != "Specials" ||
		TranscodeScopeLabel(ScopeEpisode, intp(2), intp(3)) != "S02E03" {
		t.Fatal("scope labels failed")
	}
}

type fakeAnalyzer struct {
	result scan.AnalysisResult
	err    error
}

func (a fakeAnalyzer) Analyze(path string, timeoutMs int) (scan.AnalysisResult, error) {
	return a.result, a.err
}

func discardLogger() *slog.Logger {
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func TestServiceProfileCRUD(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	service := NewService(Options{DB: raw, Logger: discardLogger()})
	ctx := context.Background()
	quality := int64(22)
	created, err := service.Save(ctx, TranscodeProfileInput{
		Name: "  1080p  ", VideoCodec: "h264", Resolution: "1080p", RateControl: "quality",
		Quality: &quality, Preset: "medium", AudioMode: "copy", Hardware: "auto",
	})
	if err != nil {
		t.Fatalf("save profile: %v", err)
	}
	if created.ID == "" || created.Name != "1080p" || created.Quality == nil || *created.Quality != 22 || created.AssignedCount == nil || *created.AssignedCount != 0 {
		t.Fatalf("created profile = %+v", created)
	}
	listed, err := service.List(ctx)
	if err != nil || len(listed) != 1 || listed[0].ID != created.ID {
		t.Fatalf("list profiles = %+v err=%v", listed, err)
	}
	now := int64(1)
	if _, err := raw.Exec(ctx, `INSERT INTO library_items (id, kind, title, sort_title, transcode_profile_id, added_at, updated_at) VALUES ('item', 'movie', 'M', 'm', ?, ?, ?)`, created.ID, now, now); err != nil {
		t.Fatal(err)
	}
	assigned, err := service.ProfileForItem(ctx, "item")
	if err != nil || assigned == nil || assigned.ID != created.ID || assigned.AssignedCount != nil {
		t.Fatalf("profile for item = %+v err=%v", assigned, err)
	}
	if err := service.Delete(ctx, created.ID); err == nil {
		t.Fatal("assigned profile should not delete")
	}
	if _, err := raw.Exec(ctx, `UPDATE library_items SET transcode_profile_id = NULL WHERE id = 'item'`); err != nil {
		t.Fatal(err)
	}
	if err := service.Delete(ctx, created.ID); err != nil {
		t.Fatalf("delete profile: %v", err)
	}
	missing, err := service.Get(ctx, created.ID)
	if err != nil || missing != nil {
		t.Fatalf("missing profile = %+v err=%v", missing, err)
	}
	if err := service.Delete(ctx, created.ID); err == nil {
		t.Fatal("deleting missing profile should fail")
	}
}

func TestPrepareForImportStaging(t *testing.T) {
	root := t.TempDir()
	download := filepath.Join(root, "Show")
	if err := os.MkdirAll(download, 0o755); err != nil {
		t.Fatal(err)
	}
	video := filepath.Join(download, "Show.S01E01.mkv")
	if err := os.WriteFile(video, []byte("not-a-real-video"), 0o644); err != nil {
		t.Fatal(err)
	}
	sidecar := filepath.Join(download, "Show.S01E01.srt")
	if err := os.WriteFile(sidecar, []byte("1\n00:00:00,000 --> 00:00:01,000\nHi\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WHYDAH_FAKE_FFMPEG", "1")
	service := NewService(Options{
		DB:         nil,
		Logger:     discardLogger(),
		FFmpegPath: executable,
		Analyzer: fakeAnalyzer{result: testAnalysis(func(a *scan.AnalysisResult) {
			a.DurationMs = i64p(1000)
		})},
	})
	options := PrepareOptions{
		RootPath: download, Profile: testProfile(nil), VideoExtensions: []string{".mkv"},
		Signal: context.Background(), JobID: "test-job", Logger: discardLogger(),
		OnProgress: func(float64) {},
	}
	prepared, err := service.PrepareForImport(options)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	if prepared.Summary.Transcoded != 1 || prepared.OutputPath == nil {
		t.Fatalf("prepared = %+v", prepared.Summary)
	}
	if _, err := os.Stat(filepath.Join(*prepared.OutputPath, "Show.S01E01.mkv")); err != nil {
		t.Fatalf("mirror video missing: %v", err)
	}
	if _, err := os.Stat(filepath.Join(*prepared.OutputPath, "Show.S01E01.srt")); err != nil {
		t.Fatalf("mirror sidecar missing: %v", err)
	}
	if _, err := os.Stat(video); err != nil {
		t.Fatalf("original video missing: %v", err)
	}
	if err := prepared.Cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(*prepared.OutputPath); !os.IsNotExist(err) {
		t.Fatalf("mirror not cleaned: %v", err)
	}
	t.Setenv("WHYDAH_FAKE_FFMPEG_FAIL", "1")
	failedOptions := options
	failedOptions.JobID = "test-job-failed"
	failedOptions.OnProgress = nil
	failed, err := service.PrepareForImport(failedOptions)
	if err != nil {
		t.Fatalf("failed prepare returned error: %v", err)
	}
	if failed.Summary.Transcoded != 0 || failed.Summary.Failed != 1 || failed.OutputPath != nil {
		t.Fatalf("failed prepare = %+v output=%v", failed.Summary, failed.OutputPath)
	}
}

func TestTranscodeExistingFilesRecordsDatabase(t *testing.T) {
	raw := testutil.MigratedSQLite(t)
	root := t.TempDir()
	movie := filepath.Join(root, "Film.mp4")
	if err := os.WriteFile(movie, []byte("source-video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "Film.en.srt"), []byte("subtitle"), 0o644); err != nil {
		t.Fatal(err)
	}
	parsed := `{"title":"Film","cleanTitle":"Film","mediaType":"movie","episodes":[],"absoluteEpisodes":[],"isSeasonPack":false,"isBatch":false,"isCompleteSeries":false,"resolution":2160,"source":"bluray","videoCodec":"x265","audioCodec":"dts","hdr":"hdr10","isRemux":false,"isProper":false,"isRepack":false,"isReal":false,"isDualAudio":false,"isMultiAudio":false,"audioLanguages":[],"subtitleLanguages":[]}`
	ctx := context.Background()
	if _, err := raw.Exec(ctx,
		`INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at, parsed_release)
		 VALUES ('file1', ?, 12, 1, NULL, 'ok', 1, 1, ?)`, movie, parsed); err != nil {
		t.Fatalf("insert media file: %v", err)
	}
	executable, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("WHYDAH_FAKE_FFMPEG", "1")
	service := NewService(Options{
		DB: raw, Logger: discardLogger(), FFmpegPath: executable,
		Analyzer: fakeAnalyzer{result: testAnalysis(func(a *scan.AnalysisResult) { a.DurationMs = i64p(1000) })},
	})
	result, err := service.TranscodeExistingFiles(ExistingFilesOptions{
		Files:   []ExistingTranscodeFile{{ID: "file1", Path: movie, ParsedRelease: &parsed}},
		Profile: testProfile(func(p *TranscodeProfile) { p.Hardware = "cpu" }),
		Signal:  context.Background(), JobID: "job1",
	})
	if err != nil {
		t.Fatalf("transcode existing: %v", err)
	}
	if result.Transcoded != 1 || result.Failed != 0 || len(result.Files) != 1 || result.Files[0].Status != "transcoded" {
		t.Fatalf("result = %+v", result)
	}
	target := filepath.Join(root, "Film.mkv")
	if _, err := os.Stat(target); err != nil {
		t.Fatalf("target missing: %v", err)
	}
	if _, err := os.Stat(movie); !os.IsNotExist(err) {
		t.Fatalf("original still exists: %v", err)
	}
	if _, err := os.Stat(filepath.Join(root, "Film.en.srt")); err != nil {
		t.Fatalf("sidecar removed: %v", err)
	}
	var storedPath, storedRelease, qualityJSON string
	if err := raw.QueryRow(ctx, `SELECT path, parsed_release, quality_json FROM media_files WHERE id = 'file1'`).
		Scan(&storedPath, &storedRelease, &qualityJSON); err != nil {
		t.Fatalf("read media file: %v", err)
	}
	if storedPath != target || !strings.Contains(storedRelease, `"container":"mkv"`) ||
		!strings.Contains(storedRelease, `"videoCodec":"x264"`) || !strings.Contains(storedRelease, `"resolution":1080`) {
		t.Fatalf("stored media file = %s %s", storedPath, storedRelease)
	}
	var quality struct {
		ID   int    `json:"id"`
		Name string `json:"name"`
		Rank int    `json:"rank"`
	}
	if err := json.Unmarshal([]byte(qualityJSON), &quality); err != nil || quality.Name == "" {
		t.Fatalf("quality json = %s err=%v", qualityJSON, err)
	}
	var historyAction, historyReason string
	if err := raw.QueryRow(ctx, `SELECT action, reason FROM file_history WHERE media_file_id = 'file1'`).
		Scan(&historyAction, &historyReason); err != nil {
		t.Fatalf("read file history: %v", err)
	}
	if historyAction != "transcoded" || historyReason != "Transcode profile: 1080p H.264" {
		t.Fatalf("file history = %s %s", historyAction, historyReason)
	}
}
