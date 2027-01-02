package music

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// StreamCacheStats mirrors StreamCacheStats.
type StreamCacheStats struct {
	Entries      int   `json:"entries"`
	SizeBytes    int64 `json:"sizeBytes"`
	LimitBytes   int64 `json:"limitBytes"`
	Hits         int64 `json:"hits"`
	Misses       int64 `json:"misses"`
	Direct       int64 `json:"direct"`
	Live         int64 `json:"live"`
	Offset       int64 `json:"offset"`
	ActiveFills  int64 `json:"activeFills"`
	FillFailures int64 `json:"fillFailures"`
}

// StreamCache mirrors MusicStreamCache.
type StreamCache struct {
	DB           *db.Raw
	Logger       *slog.Logger
	StorageDir   string
	FFmpegPath   string
	Root         string
	mu           sync.Mutex
	hits         int64
	misses       int64
	direct       int64
	live         int64
	offset       int64
	fillFailures int64
	activeFills  int64
	inflight     map[string]bool
}

// NewStreamCache creates a stream cache.
func NewStreamCache(raw *db.Raw, logger *slog.Logger, storageDir, ffmpegPath string) *StreamCache {
	if storageDir == "" {
		storageDir = "/storage"
	}
	return &StreamCache{
		DB: raw, Logger: logger, StorageDir: storageDir, FFmpegPath: ffmpegPath,
		Root: filepath.Join(storageDir, ".whydah-stream-cache"), inflight: map[string]bool{},
	}
}

var profileKeyPattern = regexp.MustCompile(`(?i)^[a-z0-9]+-\d{1,4}$`)

func validProfileKey(key string) bool {
	return len(key) <= 64 && profileKeyPattern.MatchString(key)
}

// ProfileKey mirrors MusicStreamCache.profileKey.
func StreamProfileKey(codec string, bitrateKbps int) string {
	return codec + "-" + anyToString(int64(maxInt(0, int(roundFloat(float64(bitrateKbps))))))
}

func roundFloat(value float64) float64 {
	if value >= 0 {
		return float64(int64(value + 0.5))
	}
	return float64(int64(value - 0.5))
}

// CountDirect mirrors countDirect.
func (c *StreamCache) CountDirect() { c.mu.Lock(); c.direct++; c.mu.Unlock() }

// CountLive mirrors countLive.
func (c *StreamCache) CountLive() { c.mu.Lock(); c.live++; c.mu.Unlock() }

// CountOffset mirrors countOffset.
func (c *StreamCache) CountOffset() { c.mu.Lock(); c.offset++; c.mu.Unlock() }

func (c *StreamCache) entryPath(fileID, profileKey string) string {
	return filepath.Join(fileID, profileKey+".cache")
}

// Get mirrors MusicStreamCache.get.
func (c *StreamCache) Get(ctx context.Context, fileID, profileKey, sourceSha string) (string, error) {
	if !validProfileKey(profileKey) {
		return "", nil
	}
	row, err := queryMapOne(ctx, c.DB, `SELECT * FROM music_stream_cache WHERE file_id = ? AND profile_key = ?`, fileID, profileKey)
	if err != nil {
		return "", err
	}
	if row == nil {
		c.mu.Lock()
		c.misses++
		c.mu.Unlock()
		return "", nil
	}
	full := filepath.Join(c.Root, filepath.FromSlash(valString(row, "relative_path")))
	valid := valString(row, "source_sha256") == sourceSha
	if valid {
		if info, err := os.Stat(full); err != nil || !info.Mode().IsRegular() {
			valid = false
		}
	}
	if !valid {
		_, _ = c.DB.Exec(ctx, `DELETE FROM music_stream_cache WHERE id = ?`, valString(row, "id"))
		_ = os.Remove(full)
		c.mu.Lock()
		c.misses++
		c.mu.Unlock()
		return "", nil
	}
	_, _ = c.DB.Exec(ctx, `UPDATE music_stream_cache SET last_used_at = ? WHERE id = ?`, nowMs(), valString(row, "id"))
	c.mu.Lock()
	c.hits++
	c.mu.Unlock()
	return full, nil
}

func (c *StreamCache) evict(ctx context.Context, limitBytes int64, keepID string) {
	totalRow, err := queryMapOne(ctx, c.DB, `SELECT SUM(size_bytes) AS total FROM music_stream_cache`)
	if err != nil {
		return
	}
	total := int64(0)
	if totalRow != nil {
		total = anyInt64(totalRow["total"])
	}
	if total <= limitBytes {
		return
	}
	rows, err := queryMaps(ctx, c.DB, `SELECT * FROM music_stream_cache WHERE id != ? ORDER BY last_used_at ASC, id ASC`, keepID)
	if err != nil {
		return
	}
	for _, row := range rows {
		if total <= limitBytes {
			break
		}
		_, _ = c.DB.Exec(ctx, `DELETE FROM music_stream_cache WHERE id = ?`, valString(row, "id"))
		_ = os.Remove(filepath.Join(c.Root, filepath.FromSlash(valString(row, "relative_path"))))
		total -= anyInt64(row["size_bytes"])
	}
}

// Ensure mirrors MusicStreamCache.ensure (asynchronous fill).
func (c *StreamCache) Ensure(fileID, profileKey, codec string, bitrateKbps int, sourcePath, sourceSha string, limitMb int) {
	key := fileID + ":" + profileKey
	c.mu.Lock()
	if c.inflight[key] || c.activeFills >= 32 {
		c.mu.Unlock()
		return
	}
	c.inflight[key] = true
	c.activeFills++
	c.mu.Unlock()
	go func() {
		defer func() {
			c.mu.Lock()
			c.activeFills--
			delete(c.inflight, key)
			c.mu.Unlock()
		}()
		dir := filepath.Join(c.Root, fileID)
		rel := c.entryPath(fileID, profileKey)
		dest := filepath.Join(c.Root, rel)
		part := dest + ".part"
		if err := os.MkdirAll(dir, 0o755); err != nil {
			c.fail(profileKey, fileID, err)
			return
		}
		baseArgs := BuildStreamFfmpegArgs(codec, bitrateKbps, 0)
		args := make([]string, len(baseArgs))
		for i, arg := range baseArgs {
			switch arg {
			case "pipe:0":
				args[i] = sourcePath
			case "pipe:1":
				args[i] = part
			default:
				args[i] = arg
			}
		}
		bin := c.FFmpegPath
		if bin == "" {
			bin = "ffmpeg"
		}
		ctx, cancel := context.WithTimeout(context.Background(), 30*time.Minute)
		defer cancel()
		cmd := exec.CommandContext(ctx, bin, args...)
		if err := cmd.Run(); err != nil {
			c.fail(profileKey, fileID, err)
			_ = os.Remove(part)
			return
		}
		info, err := os.Stat(part)
		if err != nil || info.Size() <= 0 {
			c.fail(profileKey, fileID, errors.New("empty cache fill"))
			_ = os.Remove(part)
			return
		}
		if err := os.Rename(part, dest); err != nil {
			c.fail(profileKey, fileID, err)
			_ = os.Remove(part)
			return
		}
		now := nowMs()
		relSlash := filepath.ToSlash(rel)
		_, err = c.DB.Exec(context.Background(),
			`INSERT INTO music_stream_cache (id, file_id, profile_key, relative_path, size_bytes, source_sha256, codec, bitrate_kbps, created_at, last_used_at)
			 VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			 ON CONFLICT(file_id, profile_key) DO UPDATE SET relative_path = excluded.relative_path, size_bytes = excluded.size_bytes,
			   source_sha256 = excluded.source_sha256, codec = excluded.codec, bitrate_kbps = excluded.bitrate_kbps, last_used_at = excluded.last_used_at`,
			ids.NewULID(), fileID, profileKey, relSlash, info.Size(), sourceSha, codec, bitrateKbps, now, now)
		if err != nil {
			c.fail(profileKey, fileID, err)
			return
		}
		row, err := queryMapOne(context.Background(), c.DB, `SELECT id FROM music_stream_cache WHERE file_id = ? AND profile_key = ?`, fileID, profileKey)
		if err == nil && row != nil {
			limit := limitMb
			if limit < 64 {
				limit = 64
			}
			c.evict(context.Background(), int64(limit)*1024*1024, valString(row, "id"))
		}
	}()
}

func (c *StreamCache) fail(profileKey, fileID string, err error) {
	c.mu.Lock()
	c.fillFailures++
	c.mu.Unlock()
	if c.Logger != nil {
		c.Logger.Warn("music stream cache fill failed", "err", err, "fileId", fileID, "profileKey", profileKey)
	}
}

// Stats mirrors MusicStreamCache.stats.
func (c *StreamCache) Stats(ctx context.Context, limitMb int) (StreamCacheStats, error) {
	row, err := queryMapOne(ctx, c.DB, `SELECT COUNT(*) AS n, SUM(size_bytes) AS total FROM music_stream_cache`)
	if err != nil {
		return StreamCacheStats{}, err
	}
	entries := int64(0)
	total := int64(0)
	if row != nil {
		entries = int64(rowInt(row, "n"))
		total = anyInt64(row["total"])
	}
	if limitMb < 64 {
		limitMb = 64
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	return StreamCacheStats{
		Entries: int(entries), SizeBytes: total, LimitBytes: int64(limitMb) * 1024 * 1024,
		Hits: c.hits, Misses: c.misses, Direct: c.direct, Live: c.live, Offset: c.offset,
		ActiveFills: c.activeFills, FillFailures: c.fillFailures,
	}, nil
}

// Clear mirrors MusicStreamCache.clear.
func (c *StreamCache) Clear(ctx context.Context) error {
	if _, err := c.DB.Exec(ctx, `DELETE FROM music_stream_cache`); err != nil {
		return err
	}
	return os.RemoveAll(c.Root)
}

// Prune mirrors MusicStreamCache.prune.
func (c *StreamCache) Prune(ctx context.Context) {
	entries, err := os.ReadDir(c.Root)
	if err == nil {
		for _, entry := range entries {
			if !entry.IsDir() {
				continue
			}
			dir := filepath.Join(c.Root, entry.Name())
			files, _ := os.ReadDir(dir)
			for _, file := range files {
				if strings.HasSuffix(file.Name(), ".part") {
					_ = os.Remove(filepath.Join(dir, file.Name()))
				}
			}
		}
	}
	rows, err := queryMaps(ctx, c.DB, `SELECT * FROM music_stream_cache`)
	if err != nil {
		return
	}
	for _, row := range rows {
		fileRow, err := queryMapOne(ctx, c.DB, `SELECT id FROM music_files WHERE id = ?`, valString(row, "file_id"))
		cached := filepath.Join(c.Root, filepath.FromSlash(valString(row, "relative_path")))
		_, statErr := os.Stat(cached)
		if err != nil || fileRow == nil || statErr != nil {
			_, _ = c.DB.Exec(ctx, `DELETE FROM music_stream_cache WHERE id = ?`, valString(row, "id"))
			_ = os.Remove(cached)
		}
	}
}
