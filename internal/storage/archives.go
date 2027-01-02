package storage

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"syscall"
	"time"
)

// UnpackFailure is one failed archive extraction.
type UnpackFailure struct {
	Archive string `json:"archive"`
	Error   string `json:"error"`
}

// UnpackSkip is one skipped archive extraction.
type UnpackSkip struct {
	Archive string `json:"archive"`
	Reason  string `json:"reason"`
}

// UnpackResult is returned by UnpackArchives.
type UnpackResult struct {
	Extracted []string        `json:"extracted"`
	Failed    []UnpackFailure `json:"failed"`
	Skipped   []UnpackSkip    `json:"skipped"`
}

// UnpackOptions configures the 7z command.
type UnpackOptions struct {
	Command []string
}

var (
	archiveExtPattern = regexp.MustCompile(`(?i)\.(rar|7z|zip|tar|tgz|tar\.gz)$`)
	rVolumePattern    = regexp.MustCompile(`\.r\d{2}$`)
	sevenZPartPattern = regexp.MustCompile(`\.7z\.\d{3}$`)
	rarPartPattern    = regexp.MustCompile(`\.part(\d+)\.rar$`)
)

func isFirstVolume(name string) bool {
	lower := strings.ToLower(name)
	if !archiveExtPattern.MatchString(lower) {
		return false
	}
	if rVolumePattern.MatchString(lower) {
		return false
	}
	if sevenZPartPattern.MatchString(lower) {
		return strings.HasSuffix(lower, ".001")
	}
	if match := rarPartPattern.FindStringSubmatch(lower); len(match) > 1 {
		return match[1] == "1"
	}
	return true
}

func isInsideRoot(root, path string) bool {
	rel, err := filepath.Rel(root, path)
	if err != nil {
		return false
	}
	return rel != "" && rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator)) && !filepath.IsAbs(rel)
}

func collectArchives(root string, depth int) []string {
	if depth > 3 {
		return []string{}
	}
	out := []string{}
	entries, err := os.ReadDir(root)
	if err != nil {
		return out
	}
	for _, entry := range entries {
		full := filepath.Join(root, entry.Name())
		if entry.IsDir() {
			out = append(out, collectArchives(full, depth+1)...)
		} else if entry.Type().IsRegular() && isFirstVolume(entry.Name()) {
			out = append(out, full)
		}
	}
	return out
}

var drivePrefix = regexp.MustCompile(`^[A-Za-z]:`)

func archiveErrors(output, archive, root string) *string {
	archiveAbs, _ := filepath.Abs(archive)
	rootAbs, _ := filepath.Abs(root)
	for _, line := range regexp.MustCompile(`\r?\n`).Split(output, -1) {
		if !strings.HasPrefix(line, "Path = ") {
			continue
		}
		entry := strings.TrimSpace(strings.TrimPrefix(line, "Path = "))
		if entry == "" {
			continue
		}
		entryAbs, _ := filepath.Abs(entry)
		if entryAbs == archiveAbs {
			continue
		}
		normalized := strings.ReplaceAll(entry, `\`, "/")
		if strings.HasPrefix(normalized, "/") || drivePrefix.MatchString(normalized) {
			message := "refusing absolute path in archive: " + entry
			return &message
		}
		for _, part := range strings.Split(normalized, "/") {
			if part == ".." {
				message := "refusing path traversal in archive: " + entry
				return &message
			}
		}
		target, _ := filepath.Abs(filepath.Join(rootAbs, filepath.FromSlash(normalized)))
		if target != rootAbs && !isInsideRoot(rootAbs, target) {
			message := "refusing path outside the download folder: " + entry
			return &message
		}
	}
	return nil
}

type limitedBuffer struct {
	buf bytes.Buffer
	max int
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.max <= 0 {
		l.max = 16 * 1024 * 1024
	}
	remaining := l.max - l.buf.Len()
	if remaining > 0 {
		if len(p) > remaining {
			l.buf.Write(p[:remaining])
		} else {
			l.buf.Write(p)
		}
	}
	return len(p), nil
}

func (l *limitedBuffer) String() string { return l.buf.String() }

func commandNotFound(err error) bool {
	if err == nil {
		return false
	}
	return errors.Is(err, exec.ErrNotFound) || errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOENT) ||
		strings.Contains(strings.ToLower(err.Error()), "executable file not found")
}

func runSevenZip(command []string, args []string, timeout time.Duration) (string, error) {
	if len(command) == 0 {
		command = []string{"7z"}
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	fullArgs := append(append([]string{}, command[1:]...), args...)
	cmd := exec.CommandContext(ctx, command[0], fullArgs...)
	var stdout, stderr limitedBuffer
	stdout.max = 16 * 1024 * 1024
	stderr.max = 16 * 1024 * 1024
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("command timed out")
		}
		message := err.Error()
		if stderrText := strings.TrimSpace(stderr.String()); stderrText != "" {
			message = stderrText
		}
		return stdout.String(), fmt.Errorf("%s", message)
	}
	return stdout.String(), nil
}

// UnpackArchives mirrors unpackArchives in storage/archives.ts.
func UnpackArchives(path string, logger *slog.Logger, opts UnpackOptions) UnpackResult {
	command := opts.Command
	if len(command) == 0 {
		sevenZip := strings.TrimSpace(os.Getenv("WHYDAH_7Z"))
		if sevenZip == "" {
			sevenZip = "7z"
		}
		command = []string{sevenZip}
	}
	result := UnpackResult{Extracted: []string{}, Failed: []UnpackFailure{}, Skipped: []UnpackSkip{}}
	root := path
	initial := []string{}
	info, err := os.Stat(path)
	if err != nil {
		return result
	}
	if info.Mode().IsRegular() {
		if !isFirstVolume(filepath.Base(path)) {
			return result
		}
		root = filepath.Dir(path)
		initial = []string{path}
	} else if !info.IsDir() {
		return result
	}
	processed := map[string]bool{}
	queue := initial
	if len(queue) == 0 {
		queue = collectArchives(root, 0)
	}
	for pass := 0; pass < 4 && len(queue) > 0; pass++ {
		for _, archive := range queue {
			if processed[archive] {
				continue
			}
			processed[archive] = true
			if len(result.Extracted)+len(result.Failed)+len(result.Skipped) >= 80 {
				break
			}
			listed, err := runSevenZip(command, []string{"l", "-slt", "-p", archive}, 120*time.Second)
			if err != nil {
				message := err.Error()
				if len(message) > 500 {
					message = message[:500]
				}
				result.Failed = append(result.Failed, UnpackFailure{Archive: archive, Error: message})
				if logger != nil {
					logger.Warn("archive extraction failed", "archive", archive, "err", err.Error())
				}
				continue
			}
			if unsafe := archiveErrors(listed, archive, root); unsafe != nil {
				result.Skipped = append(result.Skipped, UnpackSkip{Archive: archive, Reason: *unsafe})
				continue
			}
			if _, err := runSevenZip(command, []string{"x", "-y", "-p", "-o" + filepath.Dir(archive), archive}, 1800*time.Second); err != nil {
				message := err.Error()
				if len(message) > 500 {
					message = message[:500]
				}
				result.Failed = append(result.Failed, UnpackFailure{Archive: archive, Error: message})
				if logger != nil {
					logger.Warn("archive extraction failed", "archive", archive, "err", err.Error())
				}
				continue
			}
			result.Extracted = append(result.Extracted, archive)
		}
		if len(result.Extracted) == 0 {
			break
		}
		all := collectArchives(root, 0)
		queue = queue[:0]
		for _, file := range all {
			if !processed[file] {
				queue = append(queue, file)
			}
		}
	}
	return result
}
