package music

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

var ytVideoIDPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{11}$`)

var ytAudioExts = map[string]bool{".mp3": true, ".flac": true, ".m4a": true, ".opus": true, ".ogg": true, ".oga": true, ".webm": true, ".wav": true, ".aac": true}

func ytBaseArgs() []string {
	return []string{"--ignore-config", "--no-cache-dir", "--no-cookies", "--no-cookies-from-browser", "--no-warnings", "--no-progress"}
}

// BuildYtDlpSearchArgs mirrors buildYtDlpSearchArgs.
func BuildYtDlpSearchArgs(query string, limit int) []string {
	args := ytBaseArgs()
	args = append(args, "--skip-download", "--flat-playlist", "--dump-single-json", "--playlist-end", itoa(limit), "--", "ytsearch"+itoa(limit)+":"+query)
	return args
}

// BuildYtDlpDownloadArgs mirrors buildYtDlpDownloadArgs.
func BuildYtDlpDownloadArgs(videoID, directory, format string) []string {
	args := ytBaseArgs()
	args = append(args, "--no-playlist", "--no-overwrites", "--restrict-filenames")
	if format == "" || format == "source" {
		args = append(args, "-f", "bestaudio/best")
	} else {
		args = append(args, "-x", "--audio-format", format, "--audio-quality", "0")
	}
	args = append(args, "-o", filepath.Join(directory, "%(id)s.%(ext)s"), "--", "https://www.youtube.com/watch?v="+videoID)
	return args
}

// YouTubeAudioSource mirrors YouTubeAudioSource.
type YouTubeAudioSource struct {
	Executable string
}

// NewYouTubeAudioSource creates a YouTube source.
func NewYouTubeAudioSource(executable string) *YouTubeAudioSource {
	if executable == "" {
		executable = os.Getenv("WHYDAH_YTDLP_PATH")
	}
	if executable == "" {
		executable = "yt-dlp"
	}
	return &YouTubeAudioSource{Executable: executable}
}

func (y *YouTubeAudioSource) Name() string        { return "YouTube" }
func (y *YouTubeAudioSource) Owns(id string) bool { return ytVideoIDPattern.MatchString(id) }

func (y *YouTubeAudioSource) Available(ctx context.Context) (bool, error) {
	runCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	if err := exec.CommandContext(runCtx, y.Executable, "--version").Run(); err != nil {
		return false, nil
	}
	return true, nil
}

func ytEnv() []string {
	env := append([]string{}, os.Environ()...)
	return append(env, "YTDLP_NO_PLUGINS=1")
}

func ytRun(ctx context.Context, bin string, args []string, timeout time.Duration) (string, string, error) {
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, args...)
	cmd.Env = ytEnv()
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	return stdout.String(), stderr.String(), err
}

func (y *YouTubeAudioSource) Search(ctx context.Context, query string, limit int) ([]AudioCandidate, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" || len([]rune(trimmed)) > 300 || strings.ContainsAny(trimmed, "\x00\t\n\r") || regexp.MustCompile(`[\x00-\x1f\x7f]`).MatchString(trimmed) {
		return nil, errors.New("YouTube search needs a query between 1 and 300 characters.")
	}
	capped := limit
	if capped < 1 {
		capped = 1
	}
	if capped > 25 {
		capped = 25
	}
	stdout, stderr, err := ytRun(ctx, y.Executable, BuildYtDlpSearchArgs(trimmed, capped), 45*time.Second)
	if err != nil {
		message := err.Error()
		if strings.TrimSpace(stderr) != "" {
			message = stderr
		}
		message = strings.TrimSpace(message)
		if len(message) > 400 {
			message = message[:400]
		}
		return nil, errors.New("YouTube search failed: " + message)
	}
	var parsed struct {
		Entries []map[string]any `json:"entries"`
	}
	if err := json.Unmarshal([]byte(stdout), &parsed); err != nil {
		return nil, errors.New("YouTube search returned an unreadable result.")
	}
	candidates := []AudioCandidate{}
	for _, entry := range parsed.Entries {
		id := valString(entry, "id")
		title := strings.TrimSpace(valString(entry, "title"))
		if !ytVideoIDPattern.MatchString(id) || title == "" {
			continue
		}
		channel := firstNonEmpty(valString(entry, "channel"), valString(entry, "uploader"))
		candidates = append(candidates, AudioCandidate{
			ID: id, Title: title, Channel: channel, DurationSeconds: int(numVal(entry["duration"])),
		})
	}
	return candidates, nil
}

func (y *YouTubeAudioSource) Download(ctx context.Context, id, directory, format string) (AudioFile, error) {
	if !ytVideoIDPattern.MatchString(id) {
		return AudioFile{}, errors.New("Not a valid YouTube video id.")
	}
	dir, err := filepath.Abs(directory)
	if err != nil {
		return AudioFile{}, errors.New("The download staging directory is not available.")
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return AudioFile{}, errors.New("The download staging directory is not available.")
	}
	_, stderr, err := ytRun(ctx, y.Executable, BuildYtDlpDownloadArgs(id, dir, format), 15*time.Minute)
	if err != nil {
		message := err.Error()
		if strings.TrimSpace(stderr) != "" {
			message = stderr
		}
		message = strings.TrimSpace(message)
		if len(message) > 400 {
			message = message[:400]
		}
		return AudioFile{}, errors.New("YouTube download failed: " + message)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return AudioFile{}, err
	}
	audio := []string{}
	for _, entry := range entries {
		if entry.IsDir() || strings.HasSuffix(entry.Name(), ".part") {
			continue
		}
		ext := strings.ToLower(filepath.Ext(entry.Name()))
		if ytAudioExts[ext] {
			audio = append(audio, entry.Name())
		}
	}
	if len(audio) != 1 {
		return AudioFile{}, fmt.Errorf("YouTube download did not leave exactly one audio file (found %d).", len(audio))
	}
	full := filepath.Join(dir, audio[0])
	return AudioFile{Path: full, Format: strings.TrimPrefix(strings.ToLower(filepath.Ext(audio[0])), ".")}, nil
}

func (y *YouTubeAudioSource) Inspect(ctx context.Context, rawURL string) (AudioInspection, error) {
	return AudioInspection{}, errors.New("YouTube cannot inspect links")
}
