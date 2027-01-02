import type { Db } from "../db/index.js";

/** External music discovery data is cached briefly to avoid re-querying providers on every page visit. */
export const MUSIC_DISCOVERY_TTL_MS = {
  topTracks: 6 * 60 * 60_000,
  search: 15 * 60_000,
  empty: 15 * 60_000,
  discography: 60 * 60_000,
  charts: 60 * 60_000,
} as const;

export async function readMusicDiscoveryCache<T>(db: Db, key: string): Promise<T | null> {
  try {
    const row = await db.raw.get<{ payload: string; expires_at: number }>(
      `SELECT payload, expires_at FROM music_discovery_cache WHERE key = ?`, [key],
    );
    if (!row || Number(row.expires_at) <= Date.now()) return null;
    return JSON.parse(String(row.payload)) as T;
  } catch {
    return null;
  }
}

export async function writeMusicDiscoveryCache<T>(db: Db, key: string, value: T, ttlMs: number): Promise<void> {
  try {
    const now = Date.now();
    await db.raw.run(
      `INSERT INTO music_discovery_cache (key, payload, expires_at, created_at) VALUES (?, ?, ?, ?)
       ON CONFLICT(key) DO UPDATE SET payload = excluded.payload, expires_at = excluded.expires_at, created_at = excluded.created_at`,
      [key, JSON.stringify(value), now + ttlMs, now],
    );
  } catch {
    // The cache is best-effort: provider data should still load if the cache table is unavailable.
  }
}

/**
 * Returns a cached provider response, or loads and stores it. `ttlMs` may depend
 * on the value so empty/failed lookups expire much sooner than successful ones.
 */
export async function cachedMusicDiscovery<T>(
  db: Db,
  key: string,
  ttlMs: number | ((value: T) => number),
  force: boolean,
  load: () => Promise<T>,
): Promise<T> {
  if (!force) {
    const cached = await readMusicDiscoveryCache<T>(db, key);
    if (cached !== null) return cached;
  }
  const value = await load();
  const ttl = typeof ttlMs === "number" ? ttlMs : ttlMs(value);
  await writeMusicDiscoveryCache(db, key, value, ttl);
  return value;
}
