import { ulid } from "@whydah/core";
import type { Container } from "./container.js";
import { mediaGet, mediaRequest } from "./media-http.js";

interface Connection {
  id: string;
  provider: string;
  name: string;
  url: string;
  resolve_ip: string | null;
  token_enc: string | null;
  share_watched: number;
}

interface WatchRow {
  id: string;
  item_id: string;
  episode_id: string | null;
  user_id: string;
  watched_at: number;
  kind: string;
  title: string;
  tmdb_id: number | null;
  tvdb_id: number | null;
  imdb_id: string | null;
  season_number: number | null;
  episode_number: number | null;
}

interface Target {
  connection: Connection;
  providerUserId: string;
}

const MAX_ATTEMPTS = 3;
const MAX_PER_TARGET = 500;

/**
 * Jellyplex-Watch replacement: copies completed plays from a connection marked
 * "share watched" to the other enabled servers, for users whose media accounts
 * are linked across servers. Idempotent per (play, target, target user).
 */
export async function syncWatchedState(c: Container): Promise<{ synced: number; failed: number; skipped: number }> {
  const connections = await c.db.raw.all<Connection>(
    `SELECT id, provider, name, url, resolve_ip, token_enc, share_watched FROM media_server_connections WHERE enabled = 1 ORDER BY name`,
  );
  const sources = connections.filter((connection) => Number(connection.share_watched) !== 0);
  let synced = 0;
  let failed = 0;
  let skipped = 0;
  for (const source of sources) {
    const targets = connections.filter((connection) => connection.id !== source.id);
    if (targets.length === 0) continue;
    const rows = await c.db.raw.all<WatchRow>(
      `SELECT w.id, w.item_id, w.episode_id, w.user_id, w.watched_at,
         li.kind, li.title, li.tmdb_id, li.tvdb_id, li.imdb_id,
         e.season_number, e.episode_number
       FROM watch_history w
       JOIN library_items li ON li.id = w.item_id
       LEFT JOIN episodes e ON e.id = w.episode_id
       WHERE w.completed = 1 AND w.connection_id = ? AND w.user_id IS NOT NULL
       ORDER BY w.watched_at DESC LIMIT 500`,
      [source.id],
    );
    for (const target of targets) {
      const resolved: Target[] = [];
      for (const row of rows) {
        if (resolved.length >= MAX_PER_TARGET) break;
        const identity = await c.db.raw.get<{ provider_user_id: string }>(
          `SELECT provider_user_id FROM user_media_identities WHERE user_id = ? AND connection_id = ?`,
          [row.user_id, target.id],
        );
        if (!identity) {
          skipped++;
          continue;
        }
        const log = await c.db.raw.get<{ status: string; attempts: number }>(
          `SELECT status, attempts FROM watch_sync_log WHERE watch_id = ? AND target_connection_id = ? AND target_user_id = ?`,
          [row.id, target.id, identity.provider_user_id],
        );
        if (log?.status === "ok" || Number(log?.attempts ?? 0) >= MAX_ATTEMPTS) {
          skipped++;
          continue;
        }
        resolved.push({ connection: target, providerUserId: identity.provider_user_id });
        try {
          const targetItemId = await resolveTargetItem(c, target, row);
          if (!targetItemId) throw new Error("Item is not present on the target server");
          await markWatched(c, target, identity.provider_user_id, targetItemId);
          await logSync(c, row, source, target, identity.provider_user_id, targetItemId, null);
          synced++;
        } catch (err) {
          await logSync(c, row, source, target, identity.provider_user_id, null, (err as Error).message);
          failed++;
        }
      }
    }
  }
  if (synced || failed) c.logger.info({ synced, failed, skipped }, "watched-state sync finished");
  return { synced, failed, skipped };
}

async function resolveTargetItem(c: Container, target: Connection, row: WatchRow): Promise<string | null> {
  const token = c.secrets.decrypt(target.token_enc) ?? "";
  const base = target.url.replace(/\/$/, "");
  if (target.provider === "plex") return resolvePlexItem(base, token, target.resolve_ip, row);
  return resolveEmbyItem(base, token, target.resolve_ip, target.provider, row);
}

function matchesIds(providerIds: Record<string, string> | undefined, row: WatchRow): boolean {
  if (!providerIds) return false;
  const lower = Object.fromEntries(Object.entries(providerIds).map(([key, value]) => [key.toLowerCase(), String(value)]));
  const tmdb = Number(lower.tmdb ?? lower.tmdbid ?? 0);
  const tvdb = Number(lower.tvdb ?? lower.tvdbid ?? 0);
  const imdb = lower.imdb ?? lower.imdbid ?? "";
  return (!!row.tmdb_id && tmdb === row.tmdb_id) || (!!row.tvdb_id && tvdb === row.tvdb_id) || (!!row.imdb_id && imdb === row.imdb_id);
}

async function resolveEmbyItem(
  base: string,
  token: string,
  resolveIp: string | null,
  provider: string,
  row: WatchRow,
): Promise<string | null> {
  const headers = { "x-emby-token": token };
  const include = row.kind === "movie" ? "Movie" : "Series";
  const search = await mediaGet(
    `${base}/Items?Recursive=true&IncludeItemTypes=${include}&SearchTerm=${encodeURIComponent(row.title)}&Limit=25&Fields=ProviderIds&api_key=${encodeURIComponent(token)}`,
    resolveIp,
    headers,
  );
  if (!search.ok) throw new Error(`Target server search failed (${search.status})`);
  const found = (await search.json()) as { Items?: { Id: string; ProviderIds?: Record<string, string> }[] };
  const matched = (found.Items ?? []).find((item) => matchesIds(item.ProviderIds, row));
  if (!matched) return null;
  if (row.kind === "movie") return matched.Id;
  if (row.season_number === null || row.episode_number === null) return null;
  const episodes = await mediaGet(
    `${base}/Items?ParentId=${encodeURIComponent(matched.Id)}&Recursive=true&IncludeItemTypes=Episode&Limit=5000&Fields=ProviderIds,ParentIndexNumber,IndexNumber&api_key=${encodeURIComponent(token)}`,
    resolveIp,
    headers,
  );
  if (!episodes.ok) throw new Error(`Target episode lookup failed (${episodes.status})`);
  const body = (await episodes.json()) as { Items?: { Id: string; ParentIndexNumber?: number; IndexNumber?: number }[] };
  return (
    (body.Items ?? []).find(
      (episode) => Number(episode.ParentIndexNumber) === row.season_number && Number(episode.IndexNumber) === row.episode_number,
    )?.Id ?? null
  );
}

async function resolvePlexItem(
  base: string,
  token: string,
  resolveIp: string | null,
  row: WatchRow,
): Promise<string | null> {
  const query = encodeURIComponent(row.title);
  const search = await mediaGet(`${base}/library/search?query=${query}&X-Plex-Token=${encodeURIComponent(token)}`, resolveIp, { accept: "application/json" });
  if (search.status === 404) throw new Error("This Plex server does not support library search");
  if (!search.ok) throw new Error(`Target server search failed (${search.status})`);
  const body = (await search.json()) as {
    MediaContainer?: {
      Hub?: { Metadata?: PlexMeta[] }[];
      Metadata?: PlexMeta[];
    };
  };
  const metas = [...(body.MediaContainer?.Metadata ?? []), ...(body.MediaContainer?.Hub ?? []).flatMap((hub) => hub.Metadata ?? [])];
  const guids = (meta: PlexMeta) => [meta.guid, ...(meta.Guid ?? []).map((entry) => entry.id)].filter((value): value is string => !!value);
  const hasId = (meta: PlexMeta) => {
    const values = guids(meta);
    return (
      (!!row.tmdb_id && values.some((value) => value.includes(String(row.tmdb_id)) && /themoviedb|tmdb/i.test(value))) ||
      (!!row.tvdb_id && values.some((value) => value.includes(String(row.tvdb_id)) && /thetvdb|tvdb/i.test(value))) ||
      (!!row.imdb_id && values.some((value) => value.includes(row.imdb_id!)))
    );
  };
  if (row.kind === "movie") {
    return metas.find((meta) => meta.type === "movie" && hasId(meta))?.ratingKey ?? null;
  }
  const show = metas.find((meta) => meta.type === "show" && hasId(meta)) ?? metas.find((meta) => meta.type === "show" && meta.title === row.title);
  if (!show || row.season_number === null || row.episode_number === null) return null;
  const leaves = await mediaGet(`${base}/library/metadata/${show.ratingKey}/allLeaves?X-Plex-Token=${encodeURIComponent(token)}`, resolveIp, { accept: "application/json" });
  if (!leaves.ok) throw new Error(`Target episode lookup failed (${leaves.status})`);
  const episodes = (await leaves.json()) as { MediaContainer?: { Metadata?: PlexMeta[] } };
  return (
    (episodes.MediaContainer?.Metadata ?? []).find(
      (episode) => Number(episode.parentIndex) === row.season_number && Number(episode.index) === row.episode_number,
    )?.ratingKey ?? null
  );
}

interface PlexMeta {
  ratingKey?: string;
  type?: string;
  title?: string;
  guid?: string;
  parentIndex?: number;
  index?: number;
  Guid?: { id: string }[];
}

async function markWatched(c: Container, target: Connection, providerUserId: string, itemId: string): Promise<void> {
  const token = c.secrets.decrypt(target.token_enc) ?? "";
  const base = target.url.replace(/\/$/, "");
  const result =
    target.provider === "plex"
      ? await (async () => {
          const url = `${base}/:/scrobble?identifier=com.plexapp.plugins.library&key=${encodeURIComponent(itemId)}&X-Plex-Token=${encodeURIComponent(token)}`;
          const put = await mediaRequest("PUT", url, target.resolve_ip, { accept: "application/json" });
          if (put.ok) return put;
          // Older Plex builds only accept GET for scrobble.
          return mediaRequest("GET", url, target.resolve_ip, { accept: "application/json" });
        })()
      : await mediaRequest(
          "POST",
          `${base}/Users/${encodeURIComponent(providerUserId)}/PlayedItems/${encodeURIComponent(itemId)}?api_key=${encodeURIComponent(token)}`,
          target.resolve_ip,
          { "x-emby-token": token },
        );
  if (!result.ok) throw new Error(`Target server rejected the update (${result.status})`);
}

async function logSync(
  c: Container,
  row: WatchRow,
  source: Connection,
  target: Connection,
  targetUserId: string,
  targetItemId: string | null,
  error: string | null,
): Promise<void> {
  const now = Date.now();
  await c.db.raw.run(
    `INSERT INTO watch_sync_log (id, watch_id, source_connection_id, target_connection_id, target_user_id, target_item_id, status, error, attempts, synced_at, last_attempt_at)
     VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)
     ON CONFLICT(watch_id, target_connection_id, target_user_id) DO UPDATE SET
       status = excluded.status, error = excluded.error, target_item_id = excluded.target_item_id,
       attempts = watch_sync_log.attempts + 1, synced_at = excluded.synced_at, last_attempt_at = excluded.last_attempt_at`,
    [
      ulid(),
      row.id,
      source.id,
      target.id,
      targetUserId,
      targetItemId,
      error ? "error" : "ok",
      error ? error.slice(0, 500) : null,
      error ? null : now,
      now,
    ],
  );
}
