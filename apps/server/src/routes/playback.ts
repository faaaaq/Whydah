import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { badRequest } from "@whydah/core";
import { guard, parse } from "../http.js";

interface PlaybackRow {
  id: string;
  provider_user: string | null;
  username: string | null;
  state: string;
  position_ms: number | null;
  duration_ms: number | null;
  last_seen_at: number | null;
  watched_at: number;
  connection_name: string | null;
  item_id: string;
  title: string;
  kind: string;
  images: string | null;
  season_number: number | null;
  episode_number: number | null;
  episode_title: string | null;
  session_json: string | null;
}

const mapRow = (row: PlaybackRow) => ({
  id: row.id,
  user: row.username ?? row.provider_user ?? "Unknown",
  state: row.state,
  positionMs: row.position_ms === null ? null : Number(row.position_ms),
  durationMs: row.duration_ms === null ? null : Number(row.duration_ms),
  lastSeenAt: row.last_seen_at === null ? Number(row.watched_at) : Number(row.last_seen_at),
  watchedAt: Number(row.watched_at),
  connection: row.connection_name,
  itemId: row.item_id,
  title: row.title,
  kind: row.kind,
  poster: row.images ? (JSON.parse(row.images) as { type: string; url: string }[]).find((image) => image.type === "poster")?.url ?? null : null,
  seasonNumber: row.season_number === null ? null : Number(row.season_number),
  episodeNumber: row.episode_number === null ? null : Number(row.episode_number),
  episodeTitle: row.episode_title,
  session: row.session_json ? JSON.parse(row.session_json) : null,
});

const PLAYBACK_SELECT = `
  SELECT w.id, w.provider_user, u.username, w.state, w.position_ms, w.duration_ms, w.last_seen_at, w.watched_at,
         c.name AS connection_name, li.id AS item_id, li.title, li.kind, li.images,
         COALESCE(e.season_number, w.season_number) AS season_number,
         COALESCE(e.episode_number, w.episode_number) AS episode_number,
         e.title AS episode_title, w.session_json
  FROM watch_history w
  JOIN library_items li ON li.id = w.item_id
  LEFT JOIN episodes e ON e.id = w.episode_id
  LEFT JOIN users u ON u.id = w.user_id
  LEFT JOIN media_server_connections c ON c.id = w.connection_id
`;

/** Admin playback insight: currently active sessions and recent completed plays. */
export async function playbackRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  app.get("/playback", async (req) => {
    guard(req, "admin");
    if (!c.modules.isEnabled("playback")) throw badRequest("Playback tracking is disabled in this deployment");
    const q = parse(
      z.object({
        user: z.string().optional(),
        limit: z.coerce.number().min(1).max(500).default(100),
      }),
      req.query,
    );
    const now = Date.now();
    const [nowPlaying, recent, users] = await Promise.all([
      c.db.raw.all<PlaybackRow>(
        `${PLAYBACK_SELECT}
         WHERE w.completed = 0 AND w.state IN ('playing','paused') AND COALESCE(w.last_seen_at, w.watched_at) > ?
         ORDER BY w.last_seen_at DESC`,
        [now - 10 * 60_000],
      ),
      c.db.raw.all<PlaybackRow>(
        `${PLAYBACK_SELECT}
         WHERE w.completed = 1 AND (? IS NULL OR u.username = ? OR w.provider_user = ?)
         ORDER BY w.watched_at DESC LIMIT ?`,
        [q.user ?? null, q.user ?? null, q.user ?? null, q.limit],
      ),
      c.db.raw.all<{ name: string; plays: number; last_at: number }>(
        `SELECT COALESCE(u.username, w.provider_user, 'Unknown') AS name, COUNT(*) AS plays, MAX(w.watched_at) AS last_at
         FROM watch_history w LEFT JOIN users u ON u.id = w.user_id
         WHERE w.completed = 1 ${q.user ? "AND (u.username = ? OR w.provider_user = ?)" : ""}
         GROUP BY COALESCE(u.username, w.provider_user, 'Unknown')
         ORDER BY plays DESC`,
        q.user ? [q.user, q.user] : [],
      ),
    ]);
    return {
      nowPlaying: nowPlaying.map(mapRow),
      recent: recent.map(mapRow),
      users: users.map((user) => ({ name: user.name, plays: Number(user.plays), lastAt: Number(user.last_at) })),
      now,
    };
  });

  app.get("/playback/stats", async (req) => {
    guard(req, "admin");
    if (!c.modules.isEnabled("playback")) throw badRequest("Playback tracking is disabled in this deployment");
    const q = parse(z.object({ days: z.coerce.number().int().min(1).max(3650).optional() }), req.query);
    const since = q.days ? Date.now() - q.days * 86_400_000 : 0;
    const rows = await c.db.raw.all<{
      watched_at: number;
      duration_ms: number | null;
      file_duration: number | null;
      runtime_ms: number | null;
      item_id: string;
      title: string;
      kind: string;
      images: string | null;
      username: string;
    }>(
      `SELECT w.watched_at, w.duration_ms,
         (SELECT ma.duration_ms FROM media_files mf JOIN media_analysis ma ON ma.id = mf.analysis_id
          WHERE mf.status != 'missing' AND (mf.episode_id = w.episode_id OR (w.episode_id IS NULL AND mf.item_id = w.item_id))
          ORDER BY mf.size DESC LIMIT 1) AS file_duration,
         li.runtime_ms, li.id AS item_id, li.title, li.kind, li.images,
         COALESCE(u.username, w.provider_user, 'Unknown') AS username
       FROM watch_history w
       JOIN library_items li ON li.id = w.item_id
       LEFT JOIN episodes e ON e.id = w.episode_id
       LEFT JOIN users u ON u.id = w.user_id
       WHERE w.completed = 1 AND w.watched_at >= ?
       ORDER BY w.watched_at DESC`,
      [since],
    );
    const totals = { plays: 0, minutes: 0, users: 0, titles: 0, withDuration: 0 };
    const daily = new Map<string, { date: string; plays: number; minutes: number }>();
    const users = new Map<string, { name: string; plays: number; minutes: number; titles: Set<string>; lastAt: number }>();
    const libraries = new Map<string, { kind: string; plays: number; minutes: number }>();
    const items = new Map<string, { itemId: string; title: string; kind: string; poster: string | null; plays: number; minutes: number; lastAt: number }>();
    for (const row of rows) {
      const duration = Number(row.duration_ms ?? row.file_duration ?? row.runtime_ms ?? 0);
      const minutes = duration > 0 ? duration / 60_000 : 0;
      const at = Number(row.watched_at);
      totals.plays++;
      totals.minutes += minutes;
      if (duration > 0) totals.withDuration++;
      const date = new Date(at).toISOString().slice(0, 10);
      const day = daily.get(date) ?? { date, plays: 0, minutes: 0 };
      day.plays++;
      day.minutes += minutes;
      daily.set(date, day);
      const user = users.get(row.username) ?? { name: row.username, plays: 0, minutes: 0, titles: new Set<string>(), lastAt: 0 };
      user.plays++;
      user.minutes += minutes;
      user.titles.add(row.item_id);
      user.lastAt = Math.max(user.lastAt, at);
      users.set(row.username, user);
      const library = libraries.get(row.kind) ?? { kind: row.kind, plays: 0, minutes: 0 };
      library.plays++;
      library.minutes += minutes;
      libraries.set(row.kind, library);
      const poster = row.images ? (JSON.parse(row.images) as { type: string; url: string }[]).find((image) => image.type === "poster")?.url ?? null : null;
      const item = items.get(row.item_id) ?? { itemId: row.item_id, title: row.title, kind: row.kind, poster, plays: 0, minutes: 0, lastAt: 0 };
      item.plays++;
      item.minutes += minutes;
      item.lastAt = Math.max(item.lastAt, at);
      items.set(row.item_id, item);
    }
    totals.users = users.size;
    totals.titles = items.size;
    // Fill quiet days so the timeline is continuous. The chart is capped at one
    // year even for an all-time report; totals still cover the selected range.
    const firstPlay = rows.reduce((min, row) => Math.min(min, Number(row.watched_at)), Date.now());
    const chartStart = Math.max(q.days ? since : firstPlay, Date.now() - 365 * 86_400_000);
    const start = new Date(chartStart);
    start.setUTCHours(0, 0, 0, 0);
    const end = new Date();
    end.setUTCHours(0, 0, 0, 0);
    for (let time = start.getTime(); time <= end.getTime(); time += 86_400_000) {
      const date = new Date(time).toISOString().slice(0, 10);
      if (!daily.has(date)) daily.set(date, { date, plays: 0, minutes: 0 });
    }
    const chartFrom = new Date(chartStart).toISOString().slice(0, 10);
    return {
      rangeDays: q.days ?? null,
      totals: {
        plays: totals.plays,
        minutes: Math.round(totals.minutes),
        users: totals.users,
        titles: totals.titles,
        durationCoverage: totals.plays ? Math.round((totals.withDuration / totals.plays) * 100) : 0,
      },
      daily: [...daily.values()].filter((day) => day.date >= chartFrom).sort((a, b) => a.date.localeCompare(b.date)).map((day) => ({ ...day, minutes: Math.round(day.minutes) })),
      users: [...users.values()]
        .map((user) => ({ name: user.name, plays: user.plays, minutes: Math.round(user.minutes), titles: user.titles.size, lastAt: user.lastAt }))
        .sort((a, b) => b.minutes - a.minutes || b.plays - a.plays),
      libraries: [...libraries.values()].map((library) => ({ ...library, minutes: Math.round(library.minutes) })).sort((a, b) => b.plays - a.plays),
      top: [...items.values()].sort((a, b) => b.plays - a.plays || b.minutes - a.minutes).slice(0, 20).map((item) => ({ ...item, minutes: Math.round(item.minutes) })),
    };
  });

  app.get("/library/:id/playback", async (req) => {
    guard(req, "admin");
    if (!c.modules.isEnabled("playback")) throw badRequest("Playback tracking is disabled in this deployment");
    const { id } = req.params as { id: string };
    const rows = await c.db.raw.all<PlaybackRow>(
      `${PLAYBACK_SELECT} WHERE w.item_id = ? AND w.completed = 1 ORDER BY w.watched_at DESC LIMIT 500`,
      [id],
    );
    const byUser = new Map<string, { user: string; plays: number; lastAt: number; episodes: number }>();
    for (const row of rows) {
      const user = row.username ?? row.provider_user ?? "Unknown";
      const entry = byUser.get(user) ?? { user, plays: 0, lastAt: 0, episodes: 0 };
      entry.plays++;
      entry.episodes += row.episode_number !== null ? 1 : 0;
      entry.lastAt = Math.max(entry.lastAt, Number(row.watched_at));
      byUser.set(user, entry);
    }
    return { watchers: [...byUser.values()].sort((a, b) => b.lastAt - a.lastAt) };
  });
}
