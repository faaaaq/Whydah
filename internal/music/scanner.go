package music

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// Scan limits mirror scanner.ts.
const (
	MaxScanFiles = 100_000
	MaxScanDepth = 24
)

// WalkEntry mirrors WalkEntry.
type WalkEntry struct {
	Root         string `json:"root"`
	RelativePath string `json:"relativePath"`
	AbsolutePath string `json:"absolutePath"`
	SizeBytes    int64  `json:"sizeBytes"`
	ModifiedAt   int64  `json:"modifiedAt"`
}

// ObservedFile mirrors ObservedFile.
type ObservedFile struct {
	WalkEntry
	Sha256 string      `json:"sha256"`
	Tags   TagDocument `json:"tags"`
}

// Scanner mirrors MusicScanner.
type Scanner struct {
	Logger      *slog.Logger
	FFprobePath string
}

// NewScanner creates a Scanner.
func NewScanner(logger *slog.Logger, ffprobePath string) *Scanner {
	return &Scanner{Logger: logger, FFprobePath: ffprobePath}
}

// Walk walks roots and returns audio entries.
func (s *Scanner) Walk(ctx context.Context, roots []string) []WalkEntry {
	entries := []WalkEntry{}
	for _, root := range roots {
		rootAbs, err := filepath.Abs(root)
		if err != nil {
			continue
		}
		info, err := os.Lstat(rootAbs)
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		s.walkDir(ctx, rootAbs, rootAbs, &entries, 0)
		if len(entries) >= MaxScanFiles {
			break
		}
	}
	if len(entries) > MaxScanFiles {
		entries = entries[:MaxScanFiles]
	}
	return entries
}

func (s *Scanner) walkDir(ctx context.Context, root, dir string, out *[]WalkEntry, depth int) {
	if depth > MaxScanDepth || len(*out) >= MaxScanFiles {
		return
	}
	items, err := os.ReadDir(dir)
	if err != nil {
		if s.Logger != nil {
			s.Logger.Warn("music scan could not read directory", "err", err, "dir", dir)
		}
		return
	}
	sort.Slice(items, func(i, j int) bool { return items[i].Name() < items[j].Name() })
	for _, item := range items {
		if len(*out) >= MaxScanFiles || ctx.Err() != nil {
			return
		}
		name := item.Name()
		if strings.HasPrefix(name, ".") {
			continue
		}
		full := filepath.Join(dir, name)
		info, err := os.Lstat(full)
		if err != nil || info.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if info.IsDir() {
			s.walkDir(ctx, root, full, out, depth+1)
			continue
		}
		if !info.Mode().IsRegular() || !isAudioPath(full) {
			continue
		}
		rel, err := filepath.Rel(root, full)
		if err != nil {
			continue
		}
		rel = filepath.ToSlash(rel)
		if rel == "" || rel == "." || strings.HasPrefix(rel, "..") {
			continue
		}
		*out = append(*out, WalkEntry{
			Root: root, RelativePath: rel, AbsolutePath: full,
			SizeBytes: info.Size(), ModifiedAt: info.ModTime().UnixMilli(),
		})
	}
}

// HashFile returns the SHA-256 hex digest of path.
func (s *Scanner) HashFile(path string) (string, error) {
	file, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer file.Close()
	hash := sha256.New()
	if _, err := io.Copy(hash, file); err != nil {
		return "", err
	}
	return hex.EncodeToString(hash.Sum(nil)), nil
}

// Observe probes tags and hashes a walked entry.
func (s *Scanner) Observe(ctx context.Context, entry WalkEntry) (ObservedFile, error) {
	tags, err := ProbeTags(ctx, entry.AbsolutePath, ToolOptions{FFprobePath: s.FFprobePath})
	if err != nil {
		return ObservedFile{}, err
	}
	digest, err := s.HashFile(entry.AbsolutePath)
	if err != nil {
		return ObservedFile{}, err
	}
	return ObservedFile{WalkEntry: entry, Sha256: digest, Tags: tags}, nil
}

// ResolveInsideRoot resolves relativePath inside root and rejects escapes.
func ResolveInsideRoot(root, relativePath string) (string, error) {
	rootAbs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	full := filepath.Join(rootAbs, filepath.FromSlash(relativePath))
	fullAbs, err := filepath.Abs(full)
	if err != nil {
		return "", err
	}
	if fullAbs != rootAbs && !strings.HasPrefix(fullAbs, rootAbs+string(os.PathSeparator)) {
		return "", &pathEscapeError{}
	}
	return fullAbs, nil
}

type pathEscapeError struct{}

func (*pathEscapeError) Error() string { return "Path escapes the music root" }

// IsPathEscape reports whether err is a root escape error.
func IsPathEscape(err error) bool {
	_, ok := err.(*pathEscapeError)
	return ok
}
