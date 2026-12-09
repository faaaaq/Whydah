import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { badRequest, notFound, ulid } from "@whydah/core";
import { guard, parse } from "../http.js";

interface UnmatchedRow {
  id: string;
  path: string;
  size: number;
  kind: string | null;
  parsed_title: string | null;
  parsed_year: number | null;
  parsed_season: number | null;
  parsed_episode: number | null;
  parsed_absolute: number | null;
  parsed_release: string | null;
  status: string;
  last_seen_at: number;
}

const asUnmatched = (row: UnmatchedRow) => {
  let cleanTitle: string | null = null;
  if (row.parsed_release) {
    try {
      cleanTitle = (JSON.parse(row.parsed_release) as { cleanTitle?: string }).cleanTitle ?? null;
    } catch {
      cleanTitle = null;
    }
  }
  return {
    id: row.id,
    path: row.path,
    size: Number(row.size),
    kind: row.kind,
    parsedTitle: row.parsed_title,
    cleanTitle,
    parsedYear: row.parsed_year === null ? null : Number(row.parsed_year),
    parsedSeason: row.parsed_season === null ? null : Number(row.parsed_season),
    parsedEpisode: row.parsed_episode === null ? null : Number(row.parsed_episode),
    parsedAbsolute: row.parsed_absolute === null ? null : Number(row.parsed_absolute),
    status: row.status,
    lastSeenAt: Number(row.last_seen_at),
  };
};

/**
 * Unmatched media review. Files here are on disk but not linked to a library
 * item; the automatic matcher runs during scans, and this surface is the
 * manual fallback.
 */
export async function mediaFileRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  app.get("/media-files/unmatched", async (req) => {
    guard(req, "admin");
    const q = parse(
      z.object({
        search: z.string().optional(),
        includeIgnored: z.enum(["true", "false"]).optional(),
        limit: z.coerce.number().min(1).max(500).default(100),
        offset: z.coerce.number().min(0).default(0),
      }),
      req.query,
    );
    const includeIgnored = q.includeIgnored === "true";
    const search = q.search?.trim() ?? "";
    const where: string[] = ["(status = 'unmapped' OR (status = 'ok' AND item_id IS NULL))"];
    const params: unknown[] = [];
    if (includeIgnored) where[0] = "(status = 'unmapped' OR (status = 'ok' AND item_id IS NULL) OR status = 'ignored')";
    if (search) {
      where.push("(path LIKE ? OR parsed_title LIKE ?)");
      params.push(`%${search}%`, `%${search}%`);
    }
    const clause = where.join(" AND ");
    const [rows, total, unmatched, ignored] = await Promise.all([
      c.db.raw.all<UnmatchedRow>(
        `SELECT id, path, size, kind, parsed_title, parsed_year, parsed_season, parsed_episode, parsed_absolute, parsed_release, status, last_seen_at
         FROM media_files WHERE ${clause} ORDER BY path LIMIT ? OFFSET ?`,
        [...params, q.limit, q.offset],
      ),
      c.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM media_files WHERE ${clause}`, params),
      c.db.raw.get<{ n: number }>(
        `SELECT COUNT(*) AS n FROM media_files WHERE (status = 'unmapped' OR (status = 'ok' AND item_id IS NULL))${search ? " AND (path LIKE ? OR parsed_title LIKE ?)" : ""}`,
        search ? [`%${search}%`, `%${search}%`] : [],
      ),
      c.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM media_files WHERE status = 'ignored'`),
    ]);
    return {
      items: rows.map(asUnmatched),
      total: Number(total?.n ?? 0),
      unmatchedCount: Number(unmatched?.n ?? 0),
      ignoredCount: Number(ignored?.n ?? 0),
    };
  });

  app.post("/media-files/match-all", async (req) => {
    guard(req, "admin");
    const jobId = await c.jobs.enqueue("library.match_unmapped", { payload: {}, category: "user" });
    return { jobId };
  });

  app.post("/media-files/:id/match", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(
      z.object({
        itemId: z.string().min(1),
        season: z.number().int().min(0).optional(),
        episode: z.number().int().min(0).optional(),
        absolute: z.number().int().min(1).optional(),
      }),
      req.body,
    );
    const file = await c.db.raw.get<UnmatchedRow>(
      `SELECT id, path, size, kind, parsed_title, parsed_year, parsed_season, parsed_episode, parsed_absolute, status, last_seen_at
       FROM media_files WHERE id = ?`,
      [id],
    );
    if (!file) throw notFound("Media file");
    const item = await c.catalog.get(body.itemId);
    if (!c.modules.kindEnabled(item.kind)) throw badRequest("That library kind is disabled");
    let episodeId: string | null = null;
    let episodeLabel: string | null = null;
    if (item.kind !== "movie") {
      const season = body.season ?? (file.parsed_season === null ? undefined : Number(file.parsed_season));
      const episode = body.episode ?? (file.parsed_episode === null ? undefined : Number(file.parsed_episode));
      const absolute = body.absolute ?? (file.parsed_absolute === null ? undefined : Number(file.parsed_absolute));
      if (season !== undefined && episode !== undefined) {
        const row = await c.db.raw.get<{ id: string; title: string | null }>(
          `SELECT id, title FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
          [item.id, season, episode],
        );
        if (!row) throw notFound(`Episode S${String(season).padStart(2, "0")}E${String(episode).padStart(2, "0")} for this item`);
        episodeId = row.id;
        episodeLabel = `S${String(season).padStart(2, "0")}E${String(episode).padStart(2, "0")}${row.title ? ` · ${row.title}` : ""}`;
      } else if (absolute !== undefined) {
        const row = await c.db.raw.get<{ id: string; season_number: number; episode_number: number; title: string | null }>(
          `SELECT id, season_number, episode_number, title FROM episodes WHERE item_id = ? AND absolute_number = ?`,
          [item.id, absolute],
        );
        if (!row) throw notFound(`Absolute episode ${absolute} for this item`);
        episodeId = row.id;
        episodeLabel = `S${String(row.season_number).padStart(2, "0")}E${String(row.episode_number).padStart(2, "0")}${row.title ? ` · ${row.title}` : ""}`;
      }
    }
    await c.db.raw.transaction(async () => {
      await c.db.raw.run(`UPDATE media_files SET item_id = ?, episode_id = ?, status = 'ok' WHERE id = ?`, [item.id, episodeId, file.id]);
      if (episodeId) await c.db.raw.run(`UPDATE episodes SET has_file = 1 WHERE id = ?`, [episodeId]);
      await c.db.raw.run(
        `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'library', ?, ?)`,
        [ulid(), Date.now(), "Manually matched media", `${file.path} → ${item.title}${episodeLabel ? ` ${episodeLabel}` : ""}`],
      );
    });
    return { ok: true, itemId: item.id, episodeId };
  });

  app.post("/media-files/:id/ignore", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const row = await c.db.raw.get<{ id: string }>(`SELECT id FROM media_files WHERE id = ?`, [id]);
    if (!row) throw notFound("Media file");
    await c.db.raw.run(`UPDATE media_files SET status = 'ignored' WHERE id = ?`, [id]);
    return { ok: true };
  });

  app.post("/media-files/:id/restore", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const row = await c.db.raw.get<{ id: string; status: string }>(`SELECT id, status FROM media_files WHERE id = ?`, [id]);
    if (!row) throw notFound("Media file");
    if (row.status !== "ignored") throw badRequest("This file is not ignored");
    await c.db.raw.run(`UPDATE media_files SET status = 'unmapped' WHERE id = ?`, [id]);
    return { ok: true };
  });
}
