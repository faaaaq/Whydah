package scan

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	whydahdb "github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/release"
)

// ScanOptions configures LibraryScanner.Scan.
type ScanOptions struct {
	RootFolderID    string
	Path            string
	Kind            string
	VideoExtensions []string
	BatchSize       int
	FollowSymlinks  bool
	OnProgress      func(progress ScanProgress)
}

// ScanProgress is emitted per scanned file.
type ScanProgress struct {
	Scanned   int    `json:"scanned"`
	Added     int    `json:"added"`
	Changed   int    `json:"changed"`
	Unchanged int    `json:"unchanged"`
	Removed   int    `json:"removed"`
	Unmapped  int    `json:"unmapped"`
	Path      string `json:"path"`
}

// ScanResult is returned by LibraryScanner.Scan.
type ScanResult struct {
	Scanned    int   `json:"scanned"`
	Added      int   `json:"added"`
	Changed    int   `json:"changed"`
	Unchanged  int   `json:"unchanged"`
	Removed    int   `json:"removed"`
	Unmapped   int   `json:"unmapped"`
	DurationMs int64 `json:"durationMs"`
}

// LibraryScanner walks root folders and indexes video files.
type LibraryScanner struct {
	db     *whydahdb.Raw
	logger *slog.Logger
	now    func() int64
}

// NewLibraryScanner creates a scanner.
func NewLibraryScanner(raw *whydahdb.Raw, logger *slog.Logger) *LibraryScanner {
	return &LibraryScanner{db: raw, logger: logger, now: func() int64 { return time.Now().UnixMilli() }}
}

type scannedFile struct {
	path  string
	size  int64
	mtime int64
	dev   string
	inode string
}

type existingFile struct {
	id     string
	path   string
	size   int64
	mtime  int64
	status string
}

func fsErrorCode(err error) string {
	if errors.Is(err, fs.ErrNotExist) {
		return "ENOENT"
	}
	if errors.Is(err, fs.ErrPermission) {
		return "EACCES"
	}
	if os.IsTimeout(err) {
		return "ETIMEDOUT"
	}
	text := strings.ToLower(err.Error())
	switch {
	case strings.Contains(text, "input/output error") || strings.Contains(text, "i/o error"):
		return "EIO"
	case strings.Contains(text, "stale"):
		return "ESTALE"
	case strings.Contains(text, "not connected"):
		return "ENOTCONN"
	case strings.Contains(text, "connection reset"):
		return "ECONNRESET"
	case strings.Contains(text, "broken pipe"):
		return "EPIPE"
	case strings.Contains(text, "network is unreachable"):
		return "ENETUNREACH"
	case strings.Contains(text, "host is unreachable"):
		return "EHOSTUNREACH"
	case strings.Contains(text, "network is down"):
		return "ENETDOWN"
	case strings.Contains(text, "host is down"):
		return "EHOSTDOWN"
	}
	return ""
}

func isTransientFSError(err error) bool {
	switch fsErrorCode(err) {
	case "ESTALE", "EIO", "ETIMEDOUT", "ENOTCONN", "ECONNRESET", "EPIPE", "ENETUNREACH", "EHOSTUNREACH", "ENETDOWN", "EHOSTDOWN":
		return true
	}
	return false
}

func escapeLikePattern(value string) string {
	value = strings.ReplaceAll(value, "%", `\%`)
	return strings.ReplaceAll(value, "_", `\_`)
}

func scanParse(path, kind string) release.ParsedRelease {
	name := filepath.Base(path)
	mediaType := kind
	if kind == "movie" {
		mediaType = "movie"
	}
	return release.ParseReleaseName(name, release.ParseContext{Anime: kind == "anime", MediaType: mediaType})
}

// Scan walks the root folder and updates media_files.
func (s *LibraryScanner) Scan(ctx context.Context, opts ScanOptions) (ScanResult, error) {
	started := s.now()
	extSet := map[string]bool{}
	for _, extension := range opts.VideoExtensions {
		extSet[strings.ToLower(extension)] = true
	}
	result := ScanResult{}
	seen := map[string]bool{}
	existingRows, err := s.db.Query(ctx,
		`SELECT id, path, size, mtime, status FROM media_files WHERE path LIKE ?`, escapeLikePattern(opts.Path)+"%")
	if err != nil {
		return result, err
	}
	existing := []existingFile{}
	byPath := map[string]existingFile{}
	for existingRows.Next() {
		var row existingFile
		var size, mtime sql.NullInt64
		var status sql.NullString
		if err := existingRows.Scan(&row.id, &row.path, &size, &mtime, &status); err != nil {
			existingRows.Close()
			return result, err
		}
		row.size, row.mtime, row.status = size.Int64, mtime.Int64, status.String
		existing = append(existing, row)
		byPath[row.path] = row
	}
	if err := existingRows.Err(); err != nil {
		existingRows.Close()
		return result, err
	}
	existingRows.Close()
	pending := []scannedFile{}
	flush := func() error {
		if len(pending) == 0 {
			return nil
		}
		now := s.now()
		err := s.db.Tx(ctx, func(tx *whydahdb.Raw) error {
			for _, file := range pending {
				prior, exists := byPath[file.path]
				parsed := scanParse(file.path, opts.Kind)
				var year, season, episode, absolute, group any
				if parsed.Year != nil {
					year = *parsed.Year
				}
				if parsed.Season != nil {
					season = *parsed.Season
				}
				if len(parsed.Episodes) > 0 {
					episode = parsed.Episodes[0]
				}
				if len(parsed.AbsoluteEpisodes) > 0 {
					absolute = parsed.AbsoluteEpisodes[0]
				}
				if parsed.ReleaseGroup != nil {
					group = *parsed.ReleaseGroup
				}
				parsedJSON, _ := json.Marshal(parsed)
				if !exists {
					var dev, inode any
					if file.dev != "" {
						dev = file.dev
					}
					if file.inode != "" {
						inode = file.inode
					}
					if _, err := tx.Exec(ctx,
						`INSERT INTO media_files (id, path, size, mtime, dev, inode, kind, parsed_title, parsed_year, parsed_season, parsed_episode, parsed_absolute, parsed_group, parsed_release, status, added_at, last_seen_at)
						 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'unmapped', ?, ?)`,
						ids.NewULID(), file.path, file.size, file.mtime, dev, inode, opts.Kind, parsed.CleanTitle, year, season, episode, absolute, group, string(parsedJSON), now, now); err != nil {
						return err
					}
					result.Added++
					result.Unmapped++
				} else if prior.size != file.size || prior.mtime != file.mtime {
					if _, err := tx.Exec(ctx,
						`UPDATE media_files SET size = ?, mtime = ?, dev = ?, inode = ?, last_seen_at = ?, status = CASE WHEN status = 'missing' THEN 'unmapped' ELSE status END WHERE id = ?`,
						file.size, file.mtime, file.dev, file.inode, now, prior.id); err != nil {
						return err
					}
					if _, err := tx.Exec(ctx, `UPDATE media_files SET analysis_id = NULL WHERE id = ?`, prior.id); err != nil {
						return err
					}
					result.Changed++
				} else {
					result.Unchanged++
					if _, err := tx.Exec(ctx, `UPDATE media_files SET last_seen_at = ? WHERE id = ?`, now, prior.id); err != nil {
						return err
					}
				}
			}
			return nil
		})
		if err != nil {
			return err
		}
		pending = pending[:0]
		return nil
	}
	var walk func(dir string) error
	walk = func(dir string) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		entries, err := os.ReadDir(dir)
		if err != nil {
			if dir == opts.Path {
				code := fsErrorCode(err)
				if isTransientFSError(err) || code == "ENOENT" {
					return apierr.New("storage_unavailable", fmt.Sprintf("Cannot read root folder %s: %s", dir, err.Error()), 503, map[string]any{"code": code})
				}
				return err
			}
			if isTransientFSError(err) {
				code := fsErrorCode(err)
				return apierr.New("storage_unavailable", fmt.Sprintf("Cannot read %s: %s", dir, err.Error()), 503, map[string]any{"code": code})
			}
			if s.logger != nil {
				s.logger.Warn("scan: unreadable directory", "dir", dir, "err", err)
			}
			return nil
		}
		for _, entry := range entries {
			full := filepath.Join(dir, entry.Name())
			if entry.Type()&os.ModeSymlink != 0 && !opts.FollowSymlinks {
				continue
			}
			if entry.IsDir() {
				if err := walk(full); err != nil {
					return err
				}
				continue
			}
			if !entry.Type().IsRegular() && !(entry.Type()&os.ModeSymlink != 0 && opts.FollowSymlinks) {
				continue
			}
			if !extSet[strings.ToLower(filepath.Ext(entry.Name()))] {
				continue
			}
			info, err := os.Stat(full)
			if err != nil {
				if s.logger != nil {
					s.logger.Debug("scan: stat failed", "file", full, "err", err)
				}
				continue
			}
			seen[full] = true
			dev, inode := identityDevInode(info)
			pending = append(pending, scannedFile{
				path: full, size: info.Size(), mtime: info.ModTime().UnixMilli(), dev: dev, inode: inode,
			})
			result.Scanned++
			if opts.BatchSize > 0 && len(pending) >= opts.BatchSize {
				if err := flush(); err != nil {
					return err
				}
			}
			if opts.OnProgress != nil {
				opts.OnProgress(ScanProgress{
					Scanned: result.Scanned, Added: result.Added, Changed: result.Changed,
					Unchanged: result.Unchanged, Removed: result.Removed, Unmapped: result.Unmapped, Path: full,
				})
			}
		}
		return nil
	}
	if err := walk(opts.Path); err != nil {
		return result, err
	}
	if err := flush(); err != nil {
		return result, err
	}
	for _, row := range existing {
		if !seen[row.path] && row.status != "missing" {
			if _, err := s.db.Exec(ctx, `UPDATE media_files SET status = 'missing' WHERE id = ?`, row.id); err != nil {
				return result, err
			}
			result.Removed++
		}
	}
	result.DurationMs = s.now() - started
	return result, nil
}
