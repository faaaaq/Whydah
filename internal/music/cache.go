package music

import (
	"context"
	"encoding/json"
	"time"

	"github.com/faaaaq/whydah/internal/db"
)

// External music discovery lookups (Deezer, iTunes, TIDAL) are cached briefly
// so revisiting an artist or discovery page does not re-query providers.
const (
	musicDiscoveryTopTTL         = 6 * time.Hour
	musicDiscoverySearchTTL      = 15 * time.Minute
	musicDiscoveryEmptyTTL       = 15 * time.Minute
	musicDiscoveryDiscographyTTL = time.Hour
	musicDiscoveryChartTTL       = time.Hour
)

func readDiscoveryCache[T any](ctx context.Context, raw *db.Raw, key string) (T, bool) {
	var value T
	if raw == nil {
		return value, false
	}
	var payload string
	var expiresAt int64
	if err := raw.QueryRow(ctx, `SELECT payload, expires_at FROM music_discovery_cache WHERE key = ?`, key).Scan(&payload, &expiresAt); err != nil {
		return value, false
	}
	if expiresAt <= time.Now().UnixMilli() {
		return value, false
	}
	if json.Unmarshal([]byte(payload), &value) != nil {
		return value, false
	}
	return value, true
}

func writeDiscoveryCache(ctx context.Context, raw *db.Raw, key string, value any, ttl time.Duration) {
	if raw == nil {
		return
	}
	payload, err := json.Marshal(value)
	if err != nil {
		return
	}
	now := time.Now().UnixMilli()
	_, _ = raw.Exec(ctx, `INSERT INTO music_discovery_cache (key, payload, expires_at, created_at) VALUES (?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET payload = excluded.payload, expires_at = excluded.expires_at, created_at = excluded.created_at`,
		key, string(payload), now+ttl.Milliseconds(), now)
}

func discoveryCache[T any](ctx context.Context, raw *db.Raw, key string, force bool, ttl func(T) time.Duration, load func() (T, error)) (T, error) {
	var zero T
	if !force {
		if cached, ok := readDiscoveryCache[T](ctx, raw, key); ok {
			return cached, nil
		}
	}
	value, err := load()
	if err != nil {
		return zero, err
	}
	writeDiscoveryCache(ctx, raw, key, value, ttl(value))
	return value, nil
}
