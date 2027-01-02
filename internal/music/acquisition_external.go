package music

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// ExternalTidalProvider mirrors ExternalTidalProvider.
type ExternalTidalProvider struct {
	Script    string
	Python    string
	ConfigDir string
	quality   string
}

// NewExternalTidalProvider creates an external provider.
func NewExternalTidalProvider(script, python, configDir string) *ExternalTidalProvider {
	return &ExternalTidalProvider{Script: script, Python: python, ConfigDir: configDir, quality: DefaultTidalQuality}
}

func (p *ExternalTidalProvider) Name() string { return "TIDAL" }
func (p *ExternalTidalProvider) Owns(id string) bool {
	return tidalTrackURLPattern.MatchString(id) || tidalAlbumURLPattern.MatchString(id)
}
func (p *ExternalTidalProvider) Available(ctx context.Context) (bool, error) {
	return p.Script != "", nil
}

func (p *ExternalTidalProvider) SetQuality(quality string) {
	value := strings.ToUpper(strings.TrimSpace(quality))
	if tidalQualities[value] {
		p.quality = value
	} else {
		p.quality = DefaultTidalQuality
	}
}
func (p *ExternalTidalProvider) GetQuality() string { return p.quality }

func externalShort(value any) string {
	text := strings.TrimSpace(anyToString(value))
	runes := []rune(text)
	if len(runes) > 300 {
		text = string(runes[:300])
	}
	return text
}

func (p *ExternalTidalProvider) run(ctx context.Context, args []string, timeout time.Duration) (map[string]any, error) {
	_ = os.MkdirAll(p.ConfigDir, 0o755)
	isPython := strings.HasSuffix(strings.ToLower(p.Script), ".py")
	bin := p.Script
	argv := args
	if isPython {
		bin = p.Python
		if bin == "" {
			bin = os.Getenv("WHYDAH_TIDAL_PYTHON")
		}
		if bin == "" {
			bin = "python3"
		}
		argv = append([]string{p.Script}, args...)
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	cmd := exec.CommandContext(runCtx, bin, argv...)
	cmd.Env = []string{
		"PATH=" + os.Getenv("PATH"),
		"XDG_CONFIG_HOME=" + p.ConfigDir,
		"HOME=" + p.ConfigDir,
		"REELSCAREY_TIDAL_QUALITY=" + p.quality,
		"WHYDAH_TIDAL_QUALITY=" + p.quality,
		"PYTHONNOUSERSITE=1",
		"PYTHONWARNINGS=ignore",
	}
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		message := strings.TrimSpace(stderr.String())
		if message == "" {
			message = err.Error()
		}
		return nil, errors.New(externalShort(message))
	}
	if stdout.Len() > 4*1024*1024 {
		return nil, errors.New("The TIDAL provider produced too much output.")
	}
	var parsed map[string]any
	if err := json.Unmarshal([]byte(stdout.String()), &parsed); err != nil {
		return nil, errors.New("The TIDAL provider returned an unreadable result.")
	}
	return parsed, nil
}

func (p *ExternalTidalProvider) Status(ctx context.Context) (map[string]any, error) {
	return p.run(ctx, []string{"status"}, 25*time.Second)
}
func (p *ExternalTidalProvider) Verify(ctx context.Context) (map[string]any, error) {
	return p.run(ctx, []string{"verify"}, 80*time.Second)
}
func (p *ExternalTidalProvider) BeginLogin(ctx context.Context) (map[string]any, error) {
	return p.run(ctx, []string{"login-begin"}, 40*time.Second)
}
func (p *ExternalTidalProvider) LoginStatus(ctx context.Context) (map[string]any, error) {
	return p.run(ctx, []string{"login-status"}, 25*time.Second)
}
func (p *ExternalTidalProvider) Disconnect(ctx context.Context) error { return nil }

func (p *ExternalTidalProvider) Search(ctx context.Context, query string, limit int) ([]AudioCandidate, error) {
	trimmed := strings.TrimSpace(query)
	if trimmed == "" || len([]rune(trimmed)) > 300 || strings.ContainsAny(trimmed, "\x00\t\n\r") {
		return nil, errors.New("TIDAL search needs a query between 1 and 300 characters.")
	}
	capped := limit
	if capped < 1 {
		capped = 1
	}
	if capped > 25 {
		capped = 25
	}
	payload, err := p.run(ctx, []string{"search", trimmed, strconv.Itoa(capped)}, 50*time.Second)
	if err != nil {
		return nil, err
	}
	if payload["error"] != nil && anyToString(payload["error"]) != "" {
		return nil, errors.New(externalShort(payload["error"]))
	}
	rows := objList(payload["candidates"])
	out := []AudioCandidate{}
	for _, row := range rows {
		id := anyToString(row["id"])
		title := strings.TrimSpace(anyToString(row["title"]))
		channel := anyToString(firstAny(row["artist"], row["channel"]))
		if tidalTrackURLPattern.MatchString(id) && title != "" {
			out = append(out, AudioCandidate{ID: id, Title: title, Channel: channel, DurationSeconds: int(numVal(row["duration_seconds"]))})
		}
		if len(out) >= capped {
			break
		}
	}
	return out, nil
}

func (p *ExternalTidalProvider) Download(ctx context.Context, id, directory, format string) (AudioFile, error) {
	if !tidalTrackURLPattern.MatchString(id) {
		return AudioFile{}, errors.New("Only single TIDAL track links can be downloaded here.")
	}
	_ = os.MkdirAll(directory, 0o755)
	payload, err := p.run(ctx, []string{"download", id, directory}, 25*time.Minute)
	if err != nil {
		return AudioFile{}, err
	}
	if !anyBool(payload["ok"]) {
		message := externalShort(payload["error"])
		if message == "" {
			message = "The TIDAL download failed."
		}
		return AudioFile{}, errors.New(message)
	}
	filePath := anyToString(payload["path"])
	if filePath == "" {
		return AudioFile{}, errors.New("The TIDAL download left no file path.")
	}
	return AudioFile{Path: filePath, Format: strings.ToLower(anyToString(payload["format"]))}, nil
}

func (p *ExternalTidalProvider) Inspect(ctx context.Context, rawURL string) (AudioInspection, error) {
	if !p.Owns(rawURL) {
		return AudioInspection{}, errors.New("Only TIDAL track and album links are supported.")
	}
	payload, err := p.run(ctx, []string{"inspect", rawURL}, 50*time.Second)
	if err != nil {
		return AudioInspection{}, err
	}
	if payload["error"] != nil && anyToString(payload["error"]) != "" {
		return AudioInspection{}, errors.New(externalShort(payload["error"]))
	}
	kind := ""
	if anyToString(payload["kind"]) == "album" {
		kind = "album"
	} else if anyToString(payload["kind"]) == "track" {
		kind = "track"
	}
	if kind == "" {
		return AudioInspection{}, errors.New("The TIDAL provider returned an unrecognized link.")
	}
	entries := []AudioCandidate{}
	for _, entry := range objList(payload["entries"]) {
		id := anyToString(entry["id"])
		if tidalTrackURLPattern.MatchString(id) {
			entries = append(entries, AudioCandidate{
				ID: id, Title: anyToString(entry["title"]), Channel: anyToString(entry["channel"]),
				DurationSeconds: int(numVal(entry["duration_seconds"])),
			})
			if len(entries) >= 100 {
				break
			}
		}
	}
	return AudioInspection{Kind: kind, Title: anyToString(payload["title"]), Channel: anyToString(payload["channel"]), Entries: entries}, nil
}

var _ = filepath.Separator
