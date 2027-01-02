package artwork

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/ids"
)

const (
	maxCachedImageBytes      = 25 << 20
	imageCacheMaxAge         = 180 * 24 * time.Hour
	imageCacheMaxBytes int64 = 512 << 20
)

// ImageCachePruneOptions controls which cached cover images are removed.
type ImageCachePruneOptions struct {
	MaxAge   time.Duration
	MaxBytes int64
}

// ImageCachePruneResult reports how many cached images were removed.
type ImageCachePruneResult struct {
	Deleted    int   `json:"deleted"`
	FreedBytes int64 `json:"freedBytes"`
}

// ImageData is a cached remote cover image ready to serve.
type ImageData struct {
	Data []byte
	MIME string
	Key  string
}

type cachedImageRow struct {
	path        string
	contentType sql.NullString
}

func cachedImageKey(rawURL string) string {
	sum := sha256.Sum256([]byte(rawURL))
	return hex.EncodeToString(sum[:])
}

// CachedImage returns a disk-cached cover image, fetching it once from an
// allowlisted public artwork host. Stable URLs are served with immutable
// browser caching by the HTTP layer, so returning to a page does not
// re-download covers or depend on the upstream host being reachable.
func (s *Service) CachedImage(ctx context.Context, rawURL string) (*ImageData, error) {
	parsed, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || parsed.Scheme != "https" || parsed.Host == "" {
		return nil, apierr.BadRequest("Image URL is not allowed", nil)
	}
	if !s.imageHosts[strings.ToLower(parsed.Hostname())] {
		return nil, apierr.BadRequest("Image URL is not allowed", nil)
	}
	canonical := parsed.String()
	key := cachedImageKey(canonical)

	row, err := s.cachedImageRow(ctx, key)
	if err != nil {
		return nil, err
	}
	if row != nil {
		data, readErr := os.ReadFile(row.path)
		if readErr == nil && len(data) > 0 {
			mime := cachedImageMIME(data, row.contentType.String)
			if mime == "" {
				mime = "application/octet-stream"
			}
			return &ImageData{Data: data, MIME: mime, Key: key}, nil
		}
	}

	data, mime, fetchErr := s.fetchCachedImage(ctx, canonical)
	if fetchErr != nil {
		s.logger.Warn("could not fetch cached image", "url", canonical, "error", fetchErr)
		return nil, apierr.New("image_unavailable", "Could not fetch image", http.StatusBadGateway, nil)
	}
	dir := filepath.Join(s.configDir, "artwork", "cache")
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return nil, err
	}
	filePath := filepath.Join(dir, key)
	tmpPath := filePath + "." + ids.NewULID() + ".tmp"
	if err := os.WriteFile(tmpPath, data, 0o644); err != nil {
		return nil, err
	}
	if err := os.Rename(tmpPath, filePath); err != nil {
		_ = os.Remove(tmpPath)
		return nil, err
	}
	now := s.nowMs()
	if _, err := s.db.Exec(ctx, `INSERT INTO artwork_cache (id, url_hash, url, path, content_type, size, fetched_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(url_hash) DO UPDATE SET url = excluded.url, path = excluded.path, content_type = excluded.content_type,
		  size = excluded.size, fetched_at = excluded.fetched_at`,
		ids.NewULID(), key, canonical, filePath, mime, len(data), now); err != nil {
		return nil, err
	}
	return &ImageData{Data: data, MIME: mime, Key: key}, nil
}

func (s *Service) cachedImageRow(ctx context.Context, key string) (*cachedImageRow, error) {
	var row cachedImageRow
	err := s.db.QueryRow(ctx, `SELECT path, content_type FROM artwork_cache WHERE url_hash = ?`, key).Scan(&row.path, &row.contentType)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &row, nil
}

// PruneImageCache removes cover cache entries older than MaxAge and the oldest
// remaining entries until cached bytes fit within MaxBytes.
func (s *Service) PruneImageCache(ctx context.Context, opts ImageCachePruneOptions) (ImageCachePruneResult, error) {
	result := ImageCachePruneResult{}
	if opts.MaxAge <= 0 {
		opts.MaxAge = imageCacheMaxAge
	}
	if opts.MaxBytes <= 0 {
		opts.MaxBytes = imageCacheMaxBytes
	}
	rows, err := s.db.Query(ctx, `SELECT id, path, size, fetched_at FROM artwork_cache ORDER BY fetched_at DESC`)
	if err != nil {
		return result, err
	}
	type cacheRow struct {
		id        string
		path      string
		size      sql.NullInt64
		fetchedAt int64
	}
	entries := []cacheRow{}
	for rows.Next() {
		var row cacheRow
		if err := rows.Scan(&row.id, &row.path, &row.size, &row.fetchedAt); err != nil {
			rows.Close()
			return result, err
		}
		entries = append(entries, row)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return result, err
	}
	rows.Close()
	now := s.nowMs()
	var keptBytes int64
	for _, row := range entries {
		size := row.size.Int64
		if !row.size.Valid || size < 0 {
			if info, err := os.Stat(row.path); err == nil {
				size = info.Size()
			} else {
				size = 0
			}
		}
		expired := opts.MaxAge > 0 && row.fetchedAt < now-opts.MaxAge.Milliseconds()
		overBudget := opts.MaxBytes > 0 && keptBytes+size > opts.MaxBytes
		if !expired && !overBudget {
			keptBytes += size
			continue
		}
		_ = os.Remove(row.path)
		if _, err := s.db.Exec(ctx, `DELETE FROM artwork_cache WHERE id = ?`, row.id); err != nil {
			return result, err
		}
		result.Deleted++
		result.FreedBytes += size
	}
	return result, nil
}

func (s *Service) fetchCachedImage(ctx context.Context, rawURL string) ([]byte, string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", err
	}
	req.Header.Set("User-Agent", "Whydah/1.5")
	req.Header.Set("Accept", "image/*")
	client := s.imageClient
	if client == nil {
		client = s.client
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", fmt.Errorf("upstream status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxCachedImageBytes+1))
	if err != nil {
		return nil, "", err
	}
	if len(data) == 0 || len(data) > maxCachedImageBytes {
		return nil, "", errors.New("image is empty or too large")
	}
	mime := cachedImageMIME(data, resp.Header.Get("Content-Type"))
	if mime == "" {
		return nil, "", errors.New("response is not an image")
	}
	return data, mime, nil
}

func cachedImageMIME(data []byte, declared string) string {
	declared = strings.ToLower(strings.TrimSpace(strings.Split(declared, ";")[0]))
	if strings.HasPrefix(declared, "image/") {
		return declared
	}
	detected := http.DetectContentType(data)
	if strings.HasPrefix(detected, "image/") {
		return detected
	}
	return ""
}
