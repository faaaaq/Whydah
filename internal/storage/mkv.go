package storage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"sync"
	"time"
)

// MkvTrackName is one named track.
type MkvTrackName struct {
	Position int    `json:"position"`
	Type     string `json:"type"`
	Name     string `json:"name"`
}

// MkvTitleInfo is the MKV metadata inspection result.
type MkvTitleInfo struct {
	SegmentTitle *string        `json:"segmentTitle"`
	TagTitles    []string       `json:"tagTitles"`
	TrackNames   []MkvTrackName `json:"trackNames"`
}

// MkvCleanOutcome is returned by MkvTitleCleaner.PurgeFile.
type MkvCleanOutcome struct {
	Path           string   `json:"path"`
	Status         string   `json:"status"`
	Removed        []string `json:"removed"`
	HardlinkBroken bool     `json:"hardlinkBroken"`
	Error          *string  `json:"error,omitempty"`
}

// MkvCleanOptions configures title cleanup.
type MkvCleanOptions struct {
	TrackNames bool
}

// IsMkvPath reports whether path has an .mkv extension.
func IsMkvPath(path string) bool {
	return strings.ToLower(filepath.Ext(path)) == ".mkv"
}

// ParseMkvIdentification parses mkvmerge -J output.
func ParseMkvIdentification(stdout string) *MkvTitleInfo {
	var root map[string]any
	if err := json.Unmarshal([]byte(stdout), &root); err != nil || root == nil {
		return nil
	}
	container, ok := root["container"].(map[string]any)
	if !ok || container == nil {
		return nil
	}
	props, _ := container["properties"].(map[string]any)
	var segmentTitle *string
	if props != nil {
		for _, key := range []string{"title", "segment_title"} {
			if value, ok := props[key].(string); ok && strings.TrimSpace(value) != "" {
				trimmed := strings.TrimSpace(value)
				segmentTitle = &trimmed
				break
			}
		}
	}
	trackNames := []MkvTrackName{}
	if tracks, ok := root["tracks"].([]any); ok {
		for index, rawTrack := range tracks {
			track, ok := rawTrack.(map[string]any)
			if !ok {
				continue
			}
			trackProps, ok := track["properties"].(map[string]any)
			if !ok {
				continue
			}
			rawName, ok := trackProps["track_name"].(string)
			if !ok || strings.TrimSpace(rawName) == "" {
				continue
			}
			position := index + 1
			if number, ok := trackProps["number"].(float64); ok && number > 0 {
				position = int(number)
			}
			trackType := "unknown"
			if value, ok := track["type"].(string); ok {
				trackType = value
			}
			trackNames = append(trackNames, MkvTrackName{Position: position, Type: trackType, Name: strings.TrimSpace(rawName)})
		}
	}
	return &MkvTitleInfo{SegmentTitle: segmentTitle, TagTitles: []string{}, TrackNames: trackNames}
}

var (
	mkvSimpleTagPattern = regexp.MustCompile(`(?is)<Simple\b[^>]*>([\s\S]*?)</Simple>`)
	mkvNameTitlePattern = regexp.MustCompile(`(?i)<Name>\s*TITLE\s*</Name>`)
	mkvStringPattern    = regexp.MustCompile(`(?is)<String\b[^>]*>([\s\S]*?)</String>`)
	xmlNumericEntity    = regexp.MustCompile(`&#(\d+);`)
)

func decodeXML(value string) string {
	value = strings.ReplaceAll(value, "&lt;", "<")
	value = strings.ReplaceAll(value, "&gt;", ">")
	value = strings.ReplaceAll(value, "&quot;", `"`)
	value = strings.ReplaceAll(value, "&apos;", "'")
	value = xmlNumericEntity.ReplaceAllStringFunc(value, func(match string) string {
		var code int
		_, _ = fmt.Sscanf(match, "&#%d;", &code)
		return string(rune(code))
	})
	return strings.ReplaceAll(value, "&amp;", "&")
}

// ParseMkvTagsXml extracts TITLE values from mkvpropedit/mkvextract tag XML.
func ParseMkvTagsXml(xmlText string) []string {
	titles := []string{}
	for _, match := range mkvSimpleTagPattern.FindAllStringSubmatch(xmlText, -1) {
		if len(match) < 2 {
			continue
		}
		body := match[1]
		if !mkvNameTitlePattern.MatchString(body) {
			continue
		}
		if value := mkvStringPattern.FindStringSubmatch(body); len(value) > 1 {
			trimmed := strings.TrimSpace(value[1])
			if trimmed != "" {
				titles = append(titles, decodeXML(trimmed))
			} else {
				titles = append(titles, "TITLE")
			}
		} else {
			titles = append(titles, "TITLE")
		}
	}
	return titles
}

var matroskaFormatPattern = regexp.MustCompile(`(?i)matroska|webm`)

// ParseFfprobeIdentification parses ffprobe JSON as an MKV fallback.
func ParseFfprobeIdentification(stdout string) *MkvTitleInfo {
	var root map[string]any
	if err := json.Unmarshal([]byte(stdout), &root); err != nil || root == nil {
		return nil
	}
	format, ok := root["format"].(map[string]any)
	if !ok || format == nil {
		return nil
	}
	formatName, _ := format["format_name"].(string)
	if formatName != "" && !matroskaFormatPattern.MatchString(formatName) {
		return nil
	}
	var segmentTitle *string
	if tags, ok := format["tags"].(map[string]any); ok {
		if title, ok := tags["title"].(string); ok && strings.TrimSpace(title) != "" {
			trimmed := strings.TrimSpace(title)
			segmentTitle = &trimmed
		}
	}
	trackNames := []MkvTrackName{}
	if streams, ok := root["streams"].([]any); ok {
		for index, rawStream := range streams {
			stream, ok := rawStream.(map[string]any)
			if !ok {
				continue
			}
			tags, _ := stream["tags"].(map[string]any)
			name := ""
			if tags != nil {
				if title, ok := tags["title"].(string); ok {
					name = strings.TrimSpace(title)
				}
			}
			if name == "" {
				continue
			}
			streamIndex := index
			if idx, ok := stream["index"].(float64); ok {
				streamIndex = int(idx)
			}
			codecType := "unknown"
			if value, ok := stream["codec_type"].(string); ok {
				codecType = value
			}
			trackNames = append(trackNames, MkvTrackName{Position: streamIndex + 1, Type: codecType, Name: name})
		}
	}
	return &MkvTitleInfo{SegmentTitle: segmentTitle, TagTitles: []string{}, TrackNames: trackNames}
}

// BuildMkvPurgeArgs mirrors buildMkvPurgeArgs.
func BuildMkvPurgeArgs(info MkvTitleInfo, options MkvCleanOptions) []string {
	args := []string{}
	if info.SegmentTitle != nil && *info.SegmentTitle != "" {
		args = append(args, "--edit", "info", "--delete", "title")
	}
	if len(info.TagTitles) > 0 {
		args = append(args, "--tags", "all:")
	}
	if options.TrackNames {
		for _, track := range info.TrackNames {
			args = append(args, "--edit", fmt.Sprintf("track:@%d", track.Position), "--delete", "name")
		}
	}
	return args
}

type mkvExecResult struct {
	stdout string
	stderr string
	code   int
}

func runMkvTool(bin string, args []string, timeoutMs int) (mkvExecResult, error) {
	if timeoutMs <= 0 {
		timeoutMs = 120_000
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(timeoutMs)*time.Millisecond)
	defer cancel()
	cmd := exec.CommandContext(ctx, bin, args...)
	var stdout, stderr strings.Builder
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err == nil {
		return mkvExecResult{stdout: stdout.String(), stderr: stderr.String(), code: 0}, nil
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return mkvExecResult{stdout: stdout.String(), stderr: stderr.String(), code: exitErr.ExitCode()}, nil
	}
	return mkvExecResult{}, err
}

func firstLine(text string) string {
	trimmed := strings.TrimSpace(text)
	if idx := strings.IndexAny(trimmed, "\r\n"); idx >= 0 {
		return trimmed[:idx]
	}
	return trimmed
}

// MkvTitleCleaner removes embedded MKV title metadata using mkvtoolnix.
type MkvTitleCleaner struct {
	logger          *slog.Logger
	mkvpropeditPath string
	mkvmergePath    string
	mkvextractPath  string
	ffprobePath     string
	timeoutMs       int
	mu              sync.Mutex
	pathLocks       map[string]*sync.Mutex
	toolMissing     bool
	tagsProbeFailed bool
}

// MkvCleanerOptions configures MkvTitleCleaner.
type MkvCleanerOptions struct {
	Logger          *slog.Logger
	MkvpropeditPath string
	MkvmergePath    string
	MkvextractPath  string
	FFprobePath     string
	TimeoutMs       int
}

// NewMkvTitleCleaner creates a cleaner.
func NewMkvTitleCleaner(opts MkvCleanerOptions) *MkvTitleCleaner {
	return &MkvTitleCleaner{
		logger: opts.Logger, mkvpropeditPath: opts.MkvpropeditPath, mkvmergePath: opts.MkvmergePath,
		mkvextractPath: opts.MkvextractPath, ffprobePath: opts.FFprobePath, timeoutMs: opts.TimeoutMs,
		pathLocks: map[string]*sync.Mutex{},
	}
}

func (c *MkvTitleCleaner) lockPath(path string) func() {
	c.mu.Lock()
	lock, ok := c.pathLocks[path]
	if !ok {
		lock = &sync.Mutex{}
		c.pathLocks[path] = lock
	}
	c.mu.Unlock()
	lock.Lock()
	return lock.Unlock
}

func (c *MkvTitleCleaner) tool(name, fallback string) string {
	switch name {
	case "propedit":
		if c.mkvpropeditPath != "" {
			return c.mkvpropeditPath
		}
		return "mkvpropedit"
	case "merge":
		if c.mkvmergePath != "" {
			return c.mkvmergePath
		}
		return "mkvmerge"
	case "extract":
		if c.mkvextractPath != "" {
			return c.mkvextractPath
		}
		return "mkvextract"
	default:
		if c.ffprobePath != "" {
			return c.ffprobePath
		}
		return "ffprobe"
	}
}

// PurgeFile inspects and optionally strips title metadata from one MKV file.
func (c *MkvTitleCleaner) PurgeFile(path string, options MkvCleanOptions) MkvCleanOutcome {
	unlock := c.lockPath(path)
	defer unlock()
	return c.purgeUnlocked(path, options)
}

func errorString(value string) *string { return &value }

func (c *MkvTitleCleaner) purgeUnlocked(path string, options MkvCleanOptions) MkvCleanOutcome {
	result := MkvCleanOutcome{Path: path, Status: "unchanged", Removed: []string{}, HardlinkBroken: false}
	if !IsMkvPath(path) {
		result.Status = "skipped"
		result.Error = errorString("Not an MKV file")
		return result
	}
	info, err := os.Stat(path)
	if err != nil {
		result.Status = "failed"
		result.Error = errorString(err.Error())
		return result
	}
	if !info.Mode().IsRegular() {
		result.Status = "skipped"
		result.Error = errorString("Not a regular file")
		return result
	}
	c.mu.Lock()
	toolMissing := c.toolMissing
	c.mu.Unlock()
	if toolMissing {
		result.Status = "failed"
		result.Error = errorString("mkvtoolnix is not installed (mkvmerge/mkvpropedit not found)")
		return result
	}
	titles, err := c.inspect(path)
	if err != nil {
		result.Status = "failed"
		result.Error = errorString(err.Error())
		return result
	}
	args := BuildMkvPurgeArgs(titles, options)
	if len(args) == 0 {
		return result
	}
	if hardlinkCount(info) > 1 {
		if err := c.detachHardlink(path, info.Mode()); err != nil {
			result.Status = "failed"
			result.Error = errorString(err.Error())
			return result
		}
		result.HardlinkBroken = true
	}
	edited, err := runMkvTool(c.tool("propedit", ""), append([]string{path}, args...), c.timeoutMs)
	if err != nil {
		if commandNotFound(err) {
			c.mu.Lock()
			c.toolMissing = true
			c.mu.Unlock()
			result.Status = "failed"
			result.Error = errorString("mkvtoolnix is not installed (mkvpropedit not found)")
			return result
		}
		result.Status = "failed"
		result.Error = errorString(err.Error())
		return result
	}
	if edited.code >= 2 {
		detail := firstLine(edited.stderr)
		if detail == "" {
			detail = fmt.Sprintf("exit %d", edited.code)
		}
		result.Status = "failed"
		result.Error = errorString("mkvpropedit failed: " + detail)
		return result
	}
	result.Status = "purged"
	if titles.SegmentTitle != nil && *titles.SegmentTitle != "" {
		result.Removed = append(result.Removed, "segment title")
	}
	if len(titles.TagTitles) > 0 {
		result.Removed = append(result.Removed, "tags (contained a TITLE entry)")
	}
	if options.TrackNames {
		for _, track := range titles.TrackNames {
			result.Removed = append(result.Removed, fmt.Sprintf(`%s track name "%s"`, track.Type, track.Name))
		}
	}
	if c.logger != nil {
		c.logger.Info("purged MKV title metadata", "path", path, "removed", result.Removed, "hardlinkBroken", result.HardlinkBroken)
	}
	return result
}

func (c *MkvTitleCleaner) inspect(path string) (MkvTitleInfo, error) {
	identified, err := runMkvTool(c.tool("merge", ""), []string{"-J", path}, c.timeoutMs)
	if err != nil {
		if commandNotFound(err) {
			c.mu.Lock()
			c.toolMissing = true
			c.mu.Unlock()
			return MkvTitleInfo{}, errors.New("mkvtoolnix is not installed (mkvmerge not found)")
		}
		return MkvTitleInfo{}, err
	}
	if identified.code > 1 {
		detail := firstLine(identified.stderr)
		if detail == "" {
			detail = fmt.Sprintf("exit %d", identified.code)
		}
		return MkvTitleInfo{}, fmt.Errorf("mkvmerge could not identify %s: %s", filepath.Base(path), detail)
	}
	titleInfo := ParseMkvIdentification(identified.stdout)
	if titleInfo == nil {
		if c.logger != nil {
			c.logger.Debug("mkvmerge returned unusable JSON; falling back to ffprobe", "path", path)
		}
		titleInfo = c.inspectWithFfprobe(path)
	}
	if titleInfo == nil {
		return MkvTitleInfo{}, fmt.Errorf("Could not read the Matroska header of %s (mkvmerge JSON unusable and ffprobe fallback failed)", filepath.Base(path))
	}
	titleInfo.TagTitles = c.extractTagTitles(path)
	return *titleInfo, nil
}

func (c *MkvTitleCleaner) inspectWithFfprobe(path string) *MkvTitleInfo {
	probed, err := runMkvTool(c.tool("ffprobe", ""), []string{"-v", "error", "-print_format", "json", "-show_format", "-show_streams", path}, c.timeoutMs)
	if err != nil {
		if c.logger != nil {
			c.logger.Debug("ffprobe fallback could not run", "path", path, "err", err.Error())
		}
		return nil
	}
	if probed.code > 0 {
		if c.logger != nil {
			c.logger.Debug("ffprobe fallback failed", "path", path, "code", probed.code)
		}
		return nil
	}
	return ParseFfprobeIdentification(probed.stdout)
}

func (c *MkvTitleCleaner) extractTagTitles(path string) []string {
	c.mu.Lock()
	failed := c.tagsProbeFailed
	c.mu.Unlock()
	if failed {
		return []string{}
	}
	tmpDir := os.TempDir()
	outFile := filepath.Join(tmpDir, fmt.Sprintf("whydah-tags-%d-%d.xml", os.Getpid(), time.Now().UnixNano()))
	defer os.Remove(outFile)
	extracted, err := runMkvTool(c.tool("extract", ""), []string{"tags", path, outFile}, c.timeoutMs)
	if err != nil {
		if c.logger != nil {
			c.logger.Debug("could not run mkvextract for tag inspection", "path", path, "err", err.Error())
		}
		c.mu.Lock()
		c.tagsProbeFailed = true
		c.mu.Unlock()
		return []string{}
	}
	if extracted.code > 1 {
		if c.logger != nil {
			c.logger.Debug("could not extract MKV tags", "path", path, "code", extracted.code)
		}
		return []string{}
	}
	data, err := os.ReadFile(outFile)
	if err != nil {
		return []string{}
	}
	return ParseMkvTagsXml(string(data))
}

func (c *MkvTitleCleaner) detachHardlink(path string, mode os.FileMode) error {
	temp := fmt.Sprintf("%s.whydah-clean-%d", path, time.Now().UnixNano())
	source, err := os.Open(path)
	if err != nil {
		return err
	}
	defer source.Close()
	target, err := os.OpenFile(temp, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode.Perm())
	if err != nil {
		return err
	}
	if _, err := io.Copy(target, source); err != nil {
		target.Close()
		_ = os.Remove(temp)
		return err
	}
	if err := target.Close(); err != nil {
		_ = os.Remove(temp)
		return err
	}
	_ = os.Chmod(temp, mode.Perm())
	if err := os.Rename(temp, path); err != nil {
		if runtime.GOOS == "windows" {
			_ = os.Remove(path)
			if renameErr := os.Rename(temp, path); renameErr == nil {
				err = nil
			}
		}
	}
	if err != nil {
		_ = os.Remove(temp)
		return err
	}
	if c.logger != nil {
		c.logger.Info("detached MKV from hardlinked copy before editing metadata", "path", path)
	}
	return nil
}
