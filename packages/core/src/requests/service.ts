import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import type { MetadataService } from "../metadata/service.js";
import type { CatalogService } from "../catalog/items.js";
import type { ConfigService } from "../catalog/config.js";
import type { JobEngine } from "../jobs/engine.js";
import type { NotificationService } from "../notifications/service.js";
import { ulid } from "../lib/ids.js";
import { badRequest, notFound } from "../lib/errors.js";

export type RequestStatus = "pending" | "approved" | "rejected" | "available";

interface RequestRow {
  id: string;
  user_id: string;
  kind: "movie" | "series" | "anime";
  tmdb_id: number | null;
  tvdb_id: number | null;
  imdb_id: string | null;
  title: string;
  year: number | null;
  seasons_json: string | null;
  note: string | null;
  status: RequestStatus;
  item_id: string | null;
  decided_by: string | null;
  decided_at: number | null;
  cleanup_days: number | null;
  created_at: number;
}

export interface MediaRequest {
  id: string;
  userId: string;
  username?: string;
  kind: "movie" | "series" | "anime";
  tmdbId: number | null;
  tvdbId: number | null;
  imdbId: string | null;
  title: string;
  year: number | null;
  seasons: number[];
  note: string | null;
  status: RequestStatus;
  itemId: string | null;
  decidedBy: string | null;
  decidedAt: number | null;
  cleanupDays: number | null;
  createdAt: number;
}

export interface CreateRequestInput {
  userId: string;
  kind: "movie" | "series" | "anime";
  tmdbId?: number;
  tvdbId?: number;
  imdbId?: string;
  title: string;
  year?: number;
  seasons?: number[];
  note?: string;
  cleanupDays?: number;
}

export class RequestService {
  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      metadata: MetadataService;
      catalog: CatalogService;
      config: ConfigService;
      jobs: JobEngine;
      notifications?: NotificationService;
    },
  ) {}

  private map(row: RequestRow): MediaRequest {
    return {
      id: row.id,
      userId: row.user_id,
      kind: row.kind,
      tmdbId: row.tmdb_id,
      tvdbId: row.tvdb_id,
      imdbId: row.imdb_id,
      title: row.title,
      year: row.year,
      seasons: row.seasons_json ? (JSON.parse(row.seasons_json) as number[]) : [],
      note: row.note,
      status: row.status,
      itemId: row.item_id,
      decidedBy: row.decided_by,
      decidedAt: row.decided_at,
      cleanupDays: row.cleanup_days,
      createdAt: Number(row.created_at),
    };
  }

  async list(userId?: string): Promise<MediaRequest[]> {
    const rows = await this.deps.db.raw.all<RequestRow & { username: string | null }>(
      `SELECT r.*, u.username FROM media_requests r LEFT JOIN users u ON u.id = r.user_id
       ${userId ? "WHERE r.user_id = ?" : ""}
       ORDER BY CASE r.status WHEN 'pending' THEN 0 ELSE 1 END, r.created_at DESC`,
      userId ? [userId] : [],
    );
    return rows.map((row) => ({ ...this.map(row), username: row.username ?? undefined }));
  }

  async create(input: CreateRequestInput, opts: { silent?: boolean } = {}): Promise<MediaRequest> {
    const user = await this.deps.db.raw.get<{ username: string; request_auto_approve: number; request_auto_monitor: number; request_auto_search: number; access_scope: string }>(
      `SELECT username, request_auto_approve, request_auto_monitor, request_auto_search, access_scope FROM users WHERE id = ?`,
      [input.userId],
    );
    if (!user) throw notFound("User");
    const id = ulid();
    const now = Date.now();
    await this.deps.db.raw.run(
      `INSERT INTO media_requests (id, user_id, kind, tmdb_id, tvdb_id, imdb_id, title, year, seasons_json, note, status, cleanup_days, created_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?)`,
      [
        id,
        input.userId,
        input.kind,
        input.tmdbId ?? null,
        input.tvdbId ?? null,
        input.imdbId ?? null,
        input.title,
        input.year ?? null,
        input.seasons?.length ? JSON.stringify(input.seasons) : null,
        input.note ?? null,
        input.cleanupDays ?? null,
        now,
      ],
    );
    if (!opts.silent) {
      await this.deps.notifications
        ?.notifyTrigger("request.submitted", {
          title: "New media request",
          message: `${user.username} requested ${input.title}${input.year ? ` (${input.year})` : ""}.`,
          level: "info",
        })
        .catch((error) => this.deps.logger.warn({ err: error, requestId: id }, "request notification failed"));
    }
    if (user.request_auto_approve) {
      await this.approve(id, input.userId, { automatic: true, silent: opts.silent });
    }
    const row = await this.deps.db.raw.get<RequestRow>(`SELECT * FROM media_requests WHERE id = ?`, [id]);
    return this.map(row!);
  }

  async approve(id: string, adminId: string, opts: { automatic?: boolean; silent?: boolean; cleanupDays?: number } = {}): Promise<MediaRequest> {
    const row = await this.deps.db.raw.get<RequestRow>(`SELECT * FROM media_requests WHERE id = ?`, [id]);
    if (!row) throw notFound("Request");
    if (row.status !== "pending") return this.map(row);
    const user = await this.deps.db.raw.get<{ request_auto_monitor: number; request_auto_search: number }>(
      `SELECT request_auto_monitor, request_auto_search FROM users WHERE id = ?`,
      [row.user_id],
    );
    const ids = { tmdb: row.tmdb_id ?? undefined, tvdb: row.tvdb_id ?? undefined, imdb: row.imdb_id ?? undefined };
    const metadata = row.kind === "movie" ? await this.deps.metadata.getMovie(ids, "newItem") : await this.deps.metadata.getSeries(ids, "newItem");
    if (!metadata) throw badRequest("Could not fetch metadata for this request");
    const roots = await this.deps.config.rootFolders();
    const category = row.kind === "movie" ? "movies" : "series";
    const root = roots.find((folder) => folder.category === category) ?? roots[0];
    const profiles = await this.deps.config.qualityProfiles();
    const usable = profiles.filter((candidate) => candidate.items.length > 0);
    const profile =
      row.kind === "anime"
        ? usable.find((candidate) => /anime/i.test(candidate.name)) ?? usable.find((candidate) => !/anime/i.test(candidate.name)) ?? profiles[0]
        : usable.find((candidate) => /1080p/i.test(candidate.name) && !/anime/i.test(candidate.name)) ?? usable.find((candidate) => !/anime/i.test(candidate.name)) ?? profiles[0];
    if (!root || !profile) throw badRequest("Add a root folder and quality profile before approving requests");
    const added = await this.deps.catalog.add({
      kind: row.kind,
      metadata,
      rootFolderId: root.id,
      qualityProfileId: profile.id,
      monitored: Number(user?.request_auto_monitor ?? 1) !== 0,
    });
    const seasons = row.seasons_json ? (JSON.parse(row.seasons_json) as number[]) : [];
    if (row.kind !== "movie" && seasons.length > 0) {
      const existing = await this.deps.catalog.seasons(added.item.id);
      for (const season of existing) {
        if (!seasons.includes(season.seasonNumber)) await this.deps.catalog.setSeasonMonitoring(added.item.id, season.seasonNumber, false);
      }
    }
    await this.deps.db.raw.run(
      `UPDATE media_requests SET status = 'approved', item_id = ?, decided_by = ?, decided_at = ?, cleanup_days = COALESCE(?, cleanup_days) WHERE id = ?`,
      [added.item.id, adminId, Date.now(), opts.cleanupDays ?? null, id],
    );
    // The approver decides cleanup; the requester never sets it.
    if (opts.cleanupDays) await this.deps.catalog.update(added.item.id, { cleanupDays: opts.cleanupDays });
    if (Number(user?.request_auto_search ?? 1) !== 0) {
      await this.deps.jobs.enqueue("search.item", { payload: { itemId: added.item.id }, category: "user" });
    }
    await this.deps.db.raw.run(
      `INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, 'info', 'request', ?, ?, ?)`,
      [ulid(), Date.now(), `Request approved: ${row.title}`, opts.automatic ? "Automatically approved by the user's policy" : `Approved by ${adminId}`, added.item.id],
    );
    if (!opts.silent) {
      await this.deps.notifications
        ?.notifyUser(row.user_id, {
          title: "Request approved",
          message: `${row.title}${row.year ? ` (${row.year})` : ""} was approved and added to the library.`,
          level: "success",
        })
        .catch((error) => this.deps.logger.warn({ err: error, requestId: id }, "request notification failed"));
    }
    return this.map((await this.deps.db.raw.get<RequestRow>(`SELECT * FROM media_requests WHERE id = ?`, [id]))!);
  }

  async reject(id: string, adminId: string, note?: string): Promise<MediaRequest> {
    const row = await this.deps.db.raw.get<RequestRow>(`SELECT * FROM media_requests WHERE id = ?`, [id]);
    if (!row) throw notFound("Request");
    await this.deps.db.raw.run(`UPDATE media_requests SET status = 'rejected', decided_by = ?, decided_at = ?, note = COALESCE(?, note) WHERE id = ?`, [
      adminId,
      Date.now(),
      note ?? null,
      id,
    ]);
    await this.deps.notifications
      ?.notifyUser(row.user_id, {
        title: "Request rejected",
        message: `${row.title}${row.year ? ` (${row.year})` : ""} was rejected.${note ? ` Note: ${note}` : ""}`,
        level: "warning",
      })
      .catch((error) => this.deps.logger.warn({ err: error, requestId: id }, "request notification failed"));
    return this.map((await this.deps.db.raw.get<RequestRow>(`SELECT * FROM media_requests WHERE id = ?`, [id]))!);
  }

  async remove(id: string): Promise<void> {
    await this.deps.db.raw.run(`DELETE FROM media_requests WHERE id = ?`, [id]);
  }

  async refreshAvailability(): Promise<number> {
    const rows = await this.deps.db.raw.all<{ id: string; item_id: string; user_id: string; title: string; year: number | null }>(
      `SELECT id, item_id, user_id, title, year FROM media_requests WHERE status = 'approved' AND item_id IS NOT NULL`,
    );
    let changed = 0;
    for (const row of rows) {
      const file = await this.deps.db.raw.get<{ id: string }>(
        `SELECT f.id FROM media_files f WHERE f.item_id = ? AND f.status != 'missing' LIMIT 1`,
        [row.item_id],
      );
      if (!file) continue;
      await this.deps.db.raw.run(`UPDATE media_requests SET status = 'available' WHERE id = ?`, [row.id]);
      await this.deps.db.raw.run(`UPDATE library_items SET cleanup_watched_at = NULL WHERE id = ?`, [row.item_id]);
      await this.deps.notifications
        ?.notifyUser(row.user_id, {
          title: "Request available",
          message: `${row.title}${row.year ? ` (${row.year})` : ""} is now available in the library.`,
          level: "success",
        })
        .catch((error) => this.deps.logger.warn({ err: error, requestId: row.id }, "request notification failed"));
      changed++;
    }
    return changed;
  }
}
