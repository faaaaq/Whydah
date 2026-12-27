import type { Db } from "../db/index.js";
import { ulid } from "../lib/ids.js";
import { badRequest, notFound } from "../lib/errors.js";
import type { EventBus } from "../lib/events.js";
import type { Logger } from "../lib/logger.js";
import type { MetadataItem } from "../metadata/types.js";
import { isStillAiringStatus, type ImportMonitoringPolicy } from "../import/monitoring.js";
import { normalizeSortTitle } from "../lib/sort-title.js";
import { zonedWallTimeToUtc } from "../lib/zoned-time.js";
import { deleteItemFiles } from "../storage/delete-item-files.js";

export type ItemKind = "movie" | "series" | "anime";
export type EpisodeMonitoringMode = "all" | "future" | "current-season-and-future";
function currentSeasonFor(rows: { season_number: number; min_air: number | null; max_air: number | null }[], now: number): number | null {
  const sorted = [...rows].sort((a, b) => a.season_number - b.season_number);
  const dated = sorted.filter((row) => row.min_air !== null && row.max_air !== null);
  const airing = dated.filter((row) => Number(row.min_air) <= now && Number(row.max_air) >= now);
  if (airing.length > 0) return airing[airing.length - 1]!.season_number;
  return sorted[sorted.length - 1]?.season_number ?? null;
}
export interface LibraryItem { id: string; kind: ItemKind; title: string; sortTitle: string; year: number | null; theatricalReleaseDate: number | null; digitalReleaseDate: number | null; physicalReleaseDate: number | null; status: string; monitored: boolean; rootFolderId: string | null; qualityProfileId: string | null; releaseProfileId: string | null; transcodeProfileId: string | null; subtitleProfileId: string | null; subtitleAuto: boolean; subtitleUpgrade: boolean; contentCategory: string; overview: string | null; images: { url: string; type: string; language?: string }[]; tags: string[]; genres: string[]; studios: string[]; rating: number | null; imdbRating: number | null; rtRating: number | null; votes: number | null; tmdbId: number | null; tvdbId: number | null; anidbId: number | null; imdbId: string | null; runtimeMs: number | null; expiresAt: number | null; cleanupWatchedAt: number | null; cleanupDays: number | null; addedAt: number; updatedAt: number; }
export interface ItemVersion { id: string; itemId: string; name: string; kind: "edition" | "variant"; qualityProfileId: string | null; releaseProfileId: string | null; monitored: boolean; isPreferred: boolean; createdAt: number; }
export interface EpisodeRow { id: string; itemId: string; seasonNumber: number; episodeNumber: number; absoluteNumber: number | null; airDate: number | null; title: string | null; monitored: boolean; hasFile: boolean; mappingSource: string; }
export interface AddItemInput { kind: ItemKind; metadata: MetadataItem; rootFolderId: string; qualityProfileId: string; releaseProfileId?: string | null; monitored?: boolean; searchOnAdd?: boolean; versions?: { name: string; qualityProfileId?: string }[]; contentCategory?: string; }
function dateMs(value: string | undefined): number | null { if (!value) return null; const ms = new Date(value).getTime(); return Number.isFinite(ms) ? ms : null; }
export interface CalendarEvent { kind: ItemKind; itemId: string; title: string; date: number; monitored: boolean; hasFile: boolean; poster?: string; season?: number; episode?: number; episodeTitle?: string; seasonFinale?: boolean; seriesFinale?: boolean; releaseType?: "theatrical" | "digital" | "physical"; timeKnown: boolean; status: string; }
function posterOf(images: string | null): string | undefined {
  try { const list = images ? JSON.parse(images) : []; return Array.isArray(list) ? list.find((i) => i?.type === "poster")?.url : undefined; } catch { return undefined; }
}

export class CatalogService {
  constructor(private readonly deps: { db: Db; events?: EventBus; logger?: Logger }) {}
  private get db() { return this.deps.db; }
  async list(filter: { kind?: ItemKind; kinds?: readonly string[]; monitored?: boolean; search?: string; rootFolderId?: string; tag?: string; limit?: number; offset?: number; sort?: "title" | "addedAt" | "year"; statusGroup?: "released" | "upcoming" | "airing" | "completed"; } = {}): Promise<{ items: (LibraryItem & { fileCount: number; episodeCount: number; missingCount: number })[]; total: number }> {
    const where: string[] = []; const params: unknown[] = [];
    if (filter.kind) { where.push(`i.kind = ?`); params.push(filter.kind); }
    else if (filter.kinds?.length) { where.push(`i.kind IN (${filter.kinds.map(() => "?").join(",")})`); params.push(...filter.kinds); }
    if (filter.monitored !== undefined) { where.push(`i.monitored = ?`); params.push(filter.monitored ? 1 : 0); }
    if (filter.rootFolderId) { where.push(`i.root_folder_id = ?`); params.push(filter.rootFolderId); }
    if (filter.search) { where.push(`(LOWER(i.title) LIKE ? OR LOWER(i.sort_title) LIKE ?)`); const q = `%${filter.search.toLowerCase()}%`; params.push(q, q); }
    if (filter.tag) { where.push(`i.tags LIKE ?`); params.push(`%"${filter.tag}"%`); }
    if (filter.statusGroup === "released") { where.push(`i.kind = 'movie' AND LOWER(i.status) = 'released'`); }
    else if (filter.statusGroup === "upcoming") { where.push(`i.kind = 'movie' AND LOWER(i.status) != 'released'`); }
    else if (filter.statusGroup === "airing") { where.push(`i.kind != 'movie' AND LOWER(i.status) IN ('returning series','continuing','in production','planned','pilot','upcoming','running','ongoing','airing')`); }
    else if (filter.statusGroup === "completed") { where.push(`i.kind != 'movie' AND LOWER(i.status) IN ('ended','canceled','cancelled')`); }
    const clause = where.length ? `WHERE ${where.join(" AND ")}` : "";
    const sort = filter.sort === "addedAt" ? "i.added_at DESC" : filter.sort === "year" ? "i.year DESC, i.sort_title" : "i.sort_title ASC";
    const rows = await this.db.raw.all<Record<string, unknown>>(
      `SELECT i.id, i.kind, i.title, i.sort_title, i.year,
         i.theatrical_release_date, i.digital_release_date, i.physical_release_date,
         i.status, i.monitored, i.root_folder_id, i.quality_profile_id, i.release_profile_id,
         i.transcode_profile_id, i.subtitle_profile_id, i.subtitle_auto, i.subtitle_upgrade,
         i.content_category, i.images, i.tmdb_id, i.tvdb_id, i.anidb_id, i.imdb_id,
         i.runtime_ms, i.expires_at, i.cleanup_watched_at, i.cleanup_days, i.added_at, i.updated_at,
         (SELECT COUNT(*) FROM media_files f WHERE f.item_id = i.id AND f.status != 'missing') AS file_count,
         (SELECT COUNT(*) FROM episodes e WHERE e.item_id = i.id AND i.kind != 'movie') AS episode_count,
         (SELECT COUNT(*) FROM episodes e WHERE e.item_id = i.id AND e.has_file = 0 AND e.monitored = 1 AND i.kind != 'movie') AS missing_count
       FROM library_items i ${clause}
       ORDER BY ${sort}
       LIMIT ? OFFSET ?`,
      [...params, filter.limit ?? 100, filter.offset ?? 0],
    );
    const total = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM library_items i ${clause}`, params);
    return { items: rows.map((r) => this.mapListItem(r)), total: total?.n ?? 0 };
  }
  private mapListItem(row: Record<string, unknown>): LibraryItem & { fileCount: number; episodeCount: number; missingCount: number } {
    const images = row.images ? (JSON.parse(String(row.images)) as { url: string; type: string }[]) : [];
    const poster = images.find((image) => image.type === "poster");
    return {
      id: String(row.id), kind: row.kind as ItemKind, title: String(row.title), sortTitle: String(row.sort_title), year: row.year ? Number(row.year) : null,
      theatricalReleaseDate: row.theatrical_release_date ? Number(row.theatrical_release_date) : null, digitalReleaseDate: row.digital_release_date ? Number(row.digital_release_date) : null, physicalReleaseDate: row.physical_release_date ? Number(row.physical_release_date) : null,
      status: String(row.status), monitored: !!row.monitored, rootFolderId: (row.root_folder_id as string) ?? null, qualityProfileId: (row.quality_profile_id as string) ?? null, releaseProfileId: (row.release_profile_id as string) ?? null,
      transcodeProfileId: (row.transcode_profile_id as string) ?? null, subtitleProfileId: (row.subtitle_profile_id as string) ?? null, subtitleAuto: !!row.subtitle_auto, subtitleUpgrade: !!row.subtitle_upgrade, contentCategory: String(row.content_category),
      overview: null, images: poster ? [poster] : [], tags: [], genres: [], studios: [], rating: null, imdbRating: null, rtRating: null, votes: null,
      tmdbId: row.tmdb_id ? Number(row.tmdb_id) : null, tvdbId: row.tvdb_id ? Number(row.tvdb_id) : null, anidbId: row.anidb_id ? Number(row.anidb_id) : null, imdbId: (row.imdb_id as string) ?? null,
      runtimeMs: row.runtime_ms ? Number(row.runtime_ms) : null, expiresAt: row.expires_at ? Number(row.expires_at) : null, cleanupWatchedAt: row.cleanup_watched_at ? Number(row.cleanup_watched_at) : null, cleanupDays: row.cleanup_days != null ? Number(row.cleanup_days) : null,
      addedAt: Number(row.added_at), updatedAt: Number(row.updated_at), fileCount: Number(row.file_count ?? 0), episodeCount: Number(row.episode_count ?? 0), missingCount: Number(row.missing_count ?? 0),
    };
  }
  async get(id: string): Promise<LibraryItem> {
    const row = await this.db.raw.get<Record<string, unknown>>(`SELECT * FROM library_items WHERE id = ?`, [id]);
    if (!row) throw notFound("Library item");
    return this.mapItem(row);
  }
  async findByExternal(ids: { tmdb?: number; tvdb?: number; imdb?: string }): Promise<LibraryItem | null> {
    if (ids.tmdb) { const row = await this.db.raw.get<Record<string, unknown>>(`SELECT * FROM library_items WHERE tmdb_id = ?`, [ids.tmdb]); if (row) return this.mapItem(row); }
    if (ids.tvdb) { const row = await this.db.raw.get<Record<string, unknown>>(`SELECT * FROM library_items WHERE tvdb_id = ?`, [ids.tvdb]); if (row) return this.mapItem(row); }
    if (ids.imdb) { const row = await this.db.raw.get<Record<string, unknown>>(`SELECT * FROM library_items WHERE imdb_id = ?`, [ids.imdb]); if (row) return this.mapItem(row); }
    return null;
  }
  async add(input: AddItemInput): Promise<{ item: LibraryItem; created: boolean }> {
    const meta = input.metadata;
    const existing = await this.findByExternal({ tmdb: meta.ids.tmdb, tvdb: meta.ids.tvdb, imdb: meta.ids.imdb });
    if (existing) { throw badRequest(`"${existing.title}" is already in the library`, { itemId: existing.id }); }
    if (!meta.title) throw badRequest("Metadata has no title");
    await this.assertRootCompatible(input.kind, input.rootFolderId);
    const id = ulid(); const now = Date.now();
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(
        `INSERT INTO library_items (id, kind, title, sort_title, year, theatrical_release_date, digital_release_date, physical_release_date, status, monitored, root_folder_id, quality_profile_id, release_profile_id, content_category, overview, images, tags, genres, studios, rating, votes, tmdb_id, tvdb_id, anidb_id, imdb_id, runtime_ms, added_at, updated_at)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        [id, input.kind, meta.title, normalizeSortTitle(meta.sortTitle ?? meta.title), meta.year ?? null, dateMs(meta.releaseDates?.theatrical), dateMs(meta.releaseDates?.digital), dateMs(meta.releaseDates?.physical), meta.status ?? "released", input.monitored === false ? 0 : 1, input.rootFolderId, input.qualityProfileId, input.releaseProfileId ?? null, input.contentCategory ?? (input.kind === "anime" ? "anime" : "general"), meta.overview ?? null, JSON.stringify(meta.images ?? []), JSON.stringify([]), JSON.stringify(meta.genres ?? []), JSON.stringify(meta.studios ?? []), meta.rating ?? null, meta.votes ?? null, meta.ids.tmdb ?? null, meta.ids.tvdb ?? null, meta.ids.anidb ?? null, meta.ids.imdb ?? null, meta.runtimeMinutes ? meta.runtimeMinutes * 60_000 : null, now, now],
      );
      for (const version of input.versions ?? []) {
        await this.db.raw.run(`INSERT INTO item_versions (id, item_id, name, kind, quality_profile_id, release_profile_id, monitored, is_preferred, created_at) VALUES (?, ?, ?, 'edition', ?, ?, 1, ?, ?)`, [ulid(), id, version.name, version.qualityProfileId ?? input.qualityProfileId, input.releaseProfileId ?? null, input.versions?.length === 1 ? 1 : 0, now]);
      }
    });
    await this.deps.events?.emit(input.kind === "movie" ? "movie.added" : "series.added", { itemId: id });
    return { item: await this.get(id), created: true };
  }
  private async assertRootCompatible(kind: string | string[], rootFolderId: string): Promise<void> {
    const root = await this.db.raw.get<{ path: string; category: string }>(`SELECT path, category FROM root_folders WHERE id = ?`, [rootFolderId]);
    if (!root) throw badRequest("Root folder not found");
    for (const entry of new Set(Array.isArray(kind) ? kind : [kind])) {
      const expected = entry === "movie" ? "movies" : entry === "series" ? "series" : "anime";
      if (root.category !== "mixed" && root.category !== expected) { throw badRequest(`"${root.path}" is set up for ${root.category}; choose a ${expected} root folder for ${entry} items`); }
    }
  }
  async update(id: string, patch: Partial<Pick<LibraryItem, "monitored" | "qualityProfileId" | "releaseProfileId" | "transcodeProfileId" | "subtitleProfileId" | "subtitleAuto" | "subtitleUpgrade" | "rootFolderId" | "tags" | "title" | "expiresAt" | "cleanupDays">>): Promise<LibraryItem> {
    if (patch.rootFolderId) {
      const row = await this.db.raw.get<{ kind: string }>(`SELECT kind FROM library_items WHERE id = ?`, [id]);
      if (!row) throw badRequest("Library item not found");
      await this.assertRootCompatible(row.kind, patch.rootFolderId);
    }
    const sets: string[] = []; const params: unknown[] = [];
    const map: Record<string, unknown> = {
      monitored: patch.monitored === undefined ? undefined : patch.monitored ? 1 : 0, quality_profile_id: patch.qualityProfileId, release_profile_id: patch.releaseProfileId, transcode_profile_id: patch.transcodeProfileId, subtitle_profile_id: patch.subtitleProfileId,
      subtitle_auto: patch.subtitleAuto === undefined ? undefined : patch.subtitleAuto ? 1 : 0, subtitle_upgrade: patch.subtitleUpgrade === undefined ? undefined : patch.subtitleUpgrade ? 1 : 0, root_folder_id: patch.rootFolderId,
      tags: patch.tags ? JSON.stringify(patch.tags) : undefined, title: patch.title, expires_at: patch.expiresAt, cleanup_days: patch.cleanupDays, sort_title: patch.title === undefined ? undefined : normalizeSortTitle(patch.title),
    };
    for (const [col, value] of Object.entries(map)) { if (value !== undefined) { sets.push(`${col} = ?`); params.push(value); } }
    if (sets.length) { sets.push(`updated_at = ?`); params.push(Date.now(), id); await this.db.raw.run(`UPDATE library_items SET ${sets.join(", ")} WHERE id = ?`, params); await this.deps.events?.emit("item.updated", { itemId: id }); }
    return this.get(id);
  }
  async setKindMonitoring(kind: ItemKind, monitored: boolean): Promise<{ updated: number }> {
    const before = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM library_items WHERE kind = ?`, [kind]);
    await this.db.raw.run(`UPDATE library_items SET monitored = ?, updated_at = ? WHERE kind = ?`, [monitored ? 1 : 0, Date.now(), kind]);
    return { updated: Number(before?.n ?? 0) };
  }
  async searchableMonitored(kinds: ItemKind[] = ["movie", "series", "anime"], now = Date.now(), opts: { minimumAvailability?: "announced" | "inCinemas" | "released" } = {}): Promise<{ id: string; title: string; kind: ItemKind }[]> {
    const unique = [...new Set(kinds)];
    if (unique.length === 0) return [];
    const placeholders = unique.map(() => "?").join(", ");
    const availability = opts.minimumAvailability ?? "released";
    const movieWhere = availability === "announced" ? "1 = 1" : availability === "inCinemas" ? "COALESCE(i.theatrical_release_date, 0) <= ?" : "COALESCE(i.digital_release_date, i.physical_release_date, i.theatrical_release_date, 0) <= ?";
    const params: unknown[] = [...unique];
    if (availability !== "announced") params.push(now);
    params.push(now);
    return this.db.raw.all<{ id: string; title: string; kind: ItemKind }>(
      `SELECT i.id, i.title, i.kind FROM library_items i
       WHERE i.monitored = 1 AND i.kind IN (${placeholders})
         AND (
           (i.kind = 'movie' AND ${movieWhere})
           OR EXISTS (
             SELECT 1 FROM episodes e
             WHERE e.item_id = i.id AND e.monitored = 1 AND e.has_file = 0
               AND (e.air_date IS NULL OR e.air_date <= ?)
           )
         )
       ORDER BY i.title`,
      params,
    );
  }
  async updateMany(ids: string[], patch: Partial<Pick<LibraryItem, "monitored" | "qualityProfileId" | "releaseProfileId" | "rootFolderId" | "tags">> & { episodeMonitoring?: EpisodeMonitoringMode; }): Promise<{ updated: number; episodes?: number }> {
    const unique = [...new Set(ids.filter(Boolean))];
    if (unique.length === 0) return { updated: 0 };
    if (patch.rootFolderId) {
      const kinds: string[] = [];
      for (let offset = 0; offset < unique.length; offset += 400) {
        const chunk = unique.slice(offset, offset + 400);
        const rows = await this.db.raw.all<{ kind: string }>(`SELECT DISTINCT kind FROM library_items WHERE id IN (${chunk.map(() => "?").join(", ")})`, chunk);
        kinds.push(...rows.map((row) => row.kind));
      }
      await this.assertRootCompatible(kinds, patch.rootFolderId);
    }
    const map: Record<string, unknown> = { monitored: patch.episodeMonitoring ? 1 : patch.monitored === undefined ? undefined : patch.monitored ? 1 : 0, quality_profile_id: patch.qualityProfileId, release_profile_id: patch.releaseProfileId, root_folder_id: patch.rootFolderId, tags: patch.tags ? JSON.stringify(patch.tags) : undefined };
    const sets: string[] = []; const params: unknown[] = [];
    for (const [col, value] of Object.entries(map)) { if (value !== undefined) { sets.push(`${col} = ?`); params.push(value); } }
    if (sets.length === 0) return { updated: 0 };
    sets.push(`updated_at = ?`);
    const now = Date.now(); const todayStart = new Date(now); todayStart.setUTCHours(0, 0, 0, 0);
    let updated = 0; let episodes = 0;
    await this.db.raw.transaction(async () => {
      for (let offset = 0; offset < unique.length; offset += 400) {
        const chunk = unique.slice(offset, offset + 400); const placeholders = chunk.map(() => "?").join(", ");
        const before = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM library_items WHERE id IN (${placeholders})`, chunk);
        await this.db.raw.run(`UPDATE library_items SET ${sets.join(", ")} WHERE id IN (${placeholders})`, [...params, now, ...chunk]);
        updated += Number(before?.n ?? 0);
        if (patch.episodeMonitoring) { episodes += await this.applyEpisodeMonitoring(chunk, patch.episodeMonitoring, now, todayStart.getTime()); }
      }
    });
    for (const id of unique) await this.deps.events?.emit("item.updated", { itemId: id });
    return patch.episodeMonitoring ? { updated, episodes } : { updated };
  }
  private async applyEpisodeMonitoring(ids: string[], mode: EpisodeMonitoringMode, now: number, todayStart: number): Promise<number> {
    const placeholders = ids.map(() => "?").join(", ");
    const eligible = await this.db.raw.all<{ id: string }>(`SELECT id FROM library_items WHERE kind != 'movie' AND id IN (${placeholders})`, ids);
    const itemIds = eligible.map((row) => row.id);
    if (itemIds.length === 0) return 0;
    const itemPlaceholders = itemIds.map(() => "?").join(", ");
    if (mode === "all") { await this.db.raw.run(`UPDATE episodes SET monitored = 1 WHERE item_id IN (${itemPlaceholders})`, itemIds); }
    else if (mode === "future") {
      await this.db.raw.run(`UPDATE episodes SET monitored = CASE WHEN air_date IS NOT NULL AND air_date >= ? THEN 1 ELSE 0 END
         WHERE item_id IN (${itemPlaceholders})`, [todayStart, ...itemIds]);
    } else {
      const ranges = await this.db.raw.all<{ item_id: string; season_number: number; min_air: number | null; max_air: number | null; }>(
        `SELECT item_id, season_number, MIN(air_date) AS min_air, MAX(air_date) AS max_air
         FROM episodes
         WHERE item_id IN (${itemPlaceholders}) AND season_number > 0
         GROUP BY item_id, season_number`,
        itemIds,
      );
      const byItem = new Map<string, { season_number: number; min_air: number | null; max_air: number | null }[]>();
      for (const row of ranges) byItem.set(row.item_id, [...(byItem.get(row.item_id) ?? []), row]);
      for (const itemId of itemIds) {
        const currentSeason = currentSeasonFor(byItem.get(itemId) ?? [], now);
        await this.db.raw.run(`UPDATE episodes SET monitored = CASE
             WHEN (season_number > 0 AND season_number = ?) OR (air_date IS NOT NULL AND air_date >= ?)
             THEN 1 ELSE 0 END
           WHERE item_id = ?`, [currentSeason, todayStart, itemId]);
      }
    }
    await this.db.raw.run(`UPDATE seasons SET monitored = CASE WHEN EXISTS (
         SELECT 1 FROM episodes e
         WHERE e.item_id = seasons.item_id AND e.season_number = seasons.season_number AND e.monitored = 1
       ) THEN 1 ELSE 0 END
       WHERE item_id IN (${itemPlaceholders})`, itemIds);
    const count = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM episodes WHERE item_id IN (${itemPlaceholders}) AND monitored = 1`, itemIds);
    return Number(count?.n ?? 0);
  }
  async applyMonitoringPolicy(policy: ImportMonitoringPolicy): Promise<{ total: number; monitored: number; unmonitored: number }> {
    const rows = await this.db.raw.all<{ id: string; kind: ItemKind; status: string | null; future: unknown }>(`SELECT i.id, i.kind, i.status,
         EXISTS(SELECT 1 FROM episodes e WHERE e.item_id = i.id AND e.air_date > ?) AS future
       FROM library_items i`, [Date.now()]);
    const monitored = new Set<string>();
    for (const row of rows) {
      const desired = policy === "monitored" ? true : policy === "unmonitored" ? false : row.kind !== "movie" && (isStillAiringStatus(row.status) || !!Number(row.future));
      if (desired) monitored.add(row.id);
    }
    const all = rows.map((r) => r.id); const off = all.filter((id) => !monitored.has(id)); const now = Date.now();
    await this.db.raw.transaction(async () => {
      for (const [value, list] of [[1, [...monitored]], [0, off]] as const) {
        for (let offset = 0; offset < list.length; offset += 400) {
          const chunk = list.slice(offset, offset + 400); if (chunk.length === 0) continue;
          const placeholders = chunk.map(() => "?").join(", ");
          await this.db.raw.run(`UPDATE library_items SET monitored = ?, updated_at = ? WHERE id IN (${placeholders})`, [value, now, ...chunk]);
        }
      }
    });
    for (const id of all) await this.deps.events?.emit("item.updated", { itemId: id });
    return { total: all.length, monitored: monitored.size, unmonitored: off.length };
  }
  async remove(id: string, opts: { deleteFiles: boolean }): Promise<{ deletedFiles: string[]; deletedFolders: string[] }> {
    const item = await this.get(id);
    const files = await this.db.raw.all<{ path: string }>(`SELECT path FROM media_files WHERE item_id = ?`, [id]);
    let deletedFolders: string[] = [];
    if (opts.deleteFiles) {
      const rootRows = await this.db.raw.all<{ id: string; path: string }>(`SELECT id, path FROM root_folders`);
      const itemRoot = rootRows.find((root) => root.id === item.rootFolderId)?.path;
      const roots = itemRoot ? [itemRoot, ...rootRows.filter((root) => root.id !== item.rootFolderId).map((root) => root.path)] : rootRows.map((root) => root.path);
      const others = await this.db.raw.all<{ path: string }>(`SELECT path FROM media_files WHERE item_id IS NOT NULL AND item_id != ?`, [id]);
      try { const deleted = await deleteItemFiles({ files: files.map((file) => file.path), roots, otherItemFiles: others.map((file) => file.path) }); deletedFolders = deleted.deletedFolders; }
      catch (err) { throw badRequest((err as Error).message); }
      for (const f of files) { await this.db.raw.run(`INSERT INTO file_history (id, media_file_id, action, from_path, reason, at) VALUES (?, NULL, 'deleted', ?, ?, ?)`, [ulid(), f.path, `Item ${item.title} removed with files`, Date.now()]); }
    }
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(`DELETE FROM episodes WHERE item_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM seasons WHERE item_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM item_versions WHERE item_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM anime_mappings WHERE item_id = ?`, [id]);
      if (opts.deleteFiles) await this.db.raw.run(`DELETE FROM media_files WHERE item_id = ?`, [id]);
      else await this.db.raw.run(`UPDATE media_files SET item_id = NULL, episode_id = NULL, status = 'unmapped' WHERE item_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM library_items WHERE id = ?`, [id]);
    });
    await this.deps.events?.emit("item.deleted", { itemId: id, kind: item.kind });
    return { deletedFiles: opts.deleteFiles ? files.map((f) => f.path) : [], deletedFolders };
  }
  async versions(itemId: string): Promise<(ItemVersion & { hasFile: boolean; filePath: string | null; size: number | null })[]> {
    const rows = await this.db.raw.all<Record<string, unknown>>(
      `SELECT v.*,
         (SELECT f.path FROM media_files f WHERE f.version_id = v.id AND f.status != 'missing' ORDER BY f.size DESC LIMIT 1) AS file_path,
         (SELECT f.size FROM media_files f WHERE f.version_id = v.id AND f.status != 'missing' ORDER BY f.size DESC LIMIT 1) AS file_size
       FROM item_versions v WHERE v.item_id = ? ORDER BY v.created_at`,
      [itemId],
    );
    return rows.map((r) => ({ ...this.mapVersion(r), hasFile: !!r.file_path, filePath: (r.file_path as string) ?? null, size: r.file_size !== null && r.file_size !== undefined ? Number(r.file_size) : null }));
  }
  async addVersion(itemId: string, input: { name: string; qualityProfileId?: string | null; monitored?: boolean }): Promise<ItemVersion> {
    await this.get(itemId);
    if (!input.name?.trim()) throw badRequest("Version name is required");
    const item = await this.get(itemId); const id = ulid();
    await this.db.raw.run(`INSERT INTO item_versions (id, item_id, name, kind, quality_profile_id, release_profile_id, monitored, is_preferred, created_at)
       VALUES (?, ?, ?, 'edition', ?, ?, ?, 0, ?)`, [id, itemId, input.name.trim(), input.qualityProfileId ?? item.qualityProfileId, item.releaseProfileId, input.monitored === false ? 0 : 1, Date.now()]);
    const row = await this.db.raw.get<Record<string, unknown>>(`SELECT * FROM item_versions WHERE id = ?`, [id]);
    return this.mapVersion(row!);
  }
  async updateVersion(versionId: string, patch: { monitored?: boolean; qualityProfileId?: string | null; isPreferred?: boolean }): Promise<ItemVersion> {
    const row = await this.db.raw.get<Record<string, unknown>>(`SELECT * FROM item_versions WHERE id = ?`, [versionId]);
    if (!row) throw notFound("Version");
    if (patch.monitored !== undefined) await this.db.raw.run(`UPDATE item_versions SET monitored = ? WHERE id = ?`, [patch.monitored ? 1 : 0, versionId]);
    if (patch.qualityProfileId !== undefined) await this.db.raw.run(`UPDATE item_versions SET quality_profile_id = ? WHERE id = ?`, [patch.qualityProfileId, versionId]);
    if (patch.isPreferred) { await this.db.raw.run(`UPDATE item_versions SET is_preferred = 0 WHERE item_id = ?`, [row.item_id]); await this.db.raw.run(`UPDATE item_versions SET is_preferred = 1 WHERE id = ?`, [versionId]); }
    return this.mapVersion((await this.db.raw.get<Record<string, unknown>>(`SELECT * FROM item_versions WHERE id = ?`, [versionId]))!);
  }
  async removeVersion(versionId: string): Promise<void> {
    await this.db.raw.run(`UPDATE media_files SET version_id = NULL WHERE version_id = ?`, [versionId]);
    await this.db.raw.run(`DELETE FROM item_versions WHERE id = ?`, [versionId]);
  }
  async seasons(itemId: string): Promise<{ seasonNumber: number; monitored: boolean; episodeCount: number; fileCount: number }[]> {
    const rows = await this.db.raw.all<{ season_number: number; monitored: number; episode_count: number; file_count: number }>(
      `SELECT s.season_number, s.monitored,
        (SELECT COUNT(*) FROM episodes e WHERE e.item_id = s.item_id AND e.season_number = s.season_number) AS episode_count,
        (SELECT COUNT(*) FROM episodes e WHERE e.item_id = s.item_id AND e.season_number = s.season_number AND e.has_file = 1) AS file_count
       FROM seasons s WHERE s.item_id = ? ORDER BY s.season_number`,
      [itemId],
    );
    return rows.map((r) => ({ seasonNumber: r.season_number, monitored: !!r.monitored, episodeCount: r.episode_count, fileCount: r.file_count }));
  }
  async setSeasonMonitoring(itemId: string, seasonNumber: number, monitored: boolean): Promise<void> {
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(`INSERT INTO seasons (id, item_id, season_number, monitored) VALUES (?, ?, ?, ?)
         ON CONFLICT(item_id, season_number) DO UPDATE SET monitored = excluded.monitored`, [ulid(), itemId, seasonNumber, monitored ? 1 : 0]);
      await this.db.raw.run(`UPDATE episodes SET monitored = ? WHERE item_id = ? AND season_number = ?`, [monitored ? 1 : 0, itemId, seasonNumber]);
    });
  }
  async episodes(itemId: string, season?: number): Promise<EpisodeRow[]> {
    const rows = await this.db.raw.all<Record<string, unknown>>(`SELECT * FROM episodes WHERE item_id = ? ${season !== undefined ? "AND season_number = ?" : ""} ORDER BY season_number, episode_number`, season !== undefined ? [itemId, season] : [itemId]);
    return rows.map((r) => ({ id: String(r.id), itemId: String(r.item_id), seasonNumber: Number(r.season_number), episodeNumber: Number(r.episode_number), absoluteNumber: r.absolute_number ? Number(r.absolute_number) : null, airDate: r.air_date ? Number(r.air_date) : null, title: (r.title as string) ?? null, monitored: !!r.monitored, hasFile: !!r.has_file, mappingSource: String(r.mapping_source) }));
  }
  async setEpisodeMonitoring(itemId: string, episodes: { season: number; episode: number }[], monitored: boolean): Promise<void> {
    for (const ep of episodes) { await this.db.raw.run(`UPDATE episodes SET monitored = ? WHERE item_id = ? AND season_number = ? AND episode_number = ?`, [monitored ? 1 : 0, itemId, ep.season, ep.episode]); }
  }
  async syncEpisodes(itemId: string, episodes: { season: number; episode: number; title?: string; airDate?: string; absolute?: number }[]): Promise<{ added: number; updated: number }> {
    let added = 0; let updated = 0;
    await this.db.raw.transaction(async () => {
      const seasons = new Set<number>();
      for (const ep of episodes) {
        seasons.add(ep.season);
        const existing = await this.db.raw.get<{ id: string; mapping_source: string }>(`SELECT id, mapping_source FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`, [itemId, ep.season, ep.episode]);
        const airDate = ep.airDate ? new Date(ep.airDate).getTime() : null;
        if (existing) {
          if (existing.mapping_source === "user") continue;
          await this.db.raw.run(`UPDATE episodes SET title = COALESCE(?, title), air_date = COALESCE(?, air_date), absolute_number = COALESCE(?, absolute_number) WHERE id = ?`, [ep.title ?? null, Number.isFinite(airDate) ? airDate : null, ep.absolute ?? null, existing.id]);
          updated++;
        } else {
          await this.db.raw.run(`INSERT INTO episodes (id, item_id, season_number, episode_number, absolute_number, air_date, title, monitored, has_file, mapping_source, mapping_confidence)
             VALUES (?, ?, ?, ?, ?, ?, ?, 1, 0, 'provider', 'high')`, [ulid(), itemId, ep.season, ep.episode, ep.absolute ?? null, Number.isFinite(airDate) ? airDate : null, ep.title ?? null]);
          added++;
        }
      }
      for (const s of seasons) { await this.db.raw.run(`INSERT INTO seasons (id, item_id, season_number, monitored) VALUES (?, ?, ?, 1) ON CONFLICT(item_id, season_number) DO NOTHING`, [ulid(), itemId, s]); }
    });
    return { added, updated };
  }
  async overrideEpisodeMapping(itemId: string, episodeId: string, mapping: { season: number; episode: number; absolute?: number }): Promise<void> {
    await this.db.raw.run(`UPDATE episodes SET season_number = ?, episode_number = ?, absolute_number = ?, mapping_source = 'user', mapping_confidence = 'verified' WHERE id = ? AND item_id = ?`, [mapping.season, mapping.episode, mapping.absolute ?? null, episodeId, itemId]);
  }
  async setHasFile(episodeId: string, hasFile: boolean): Promise<void> { await this.db.raw.run(`UPDATE episodes SET has_file = ? WHERE id = ?`, [hasFile ? 1 : 0, episodeId]); }
  async absoluteMap(itemId: string): Promise<Map<number, { season: number; episode: number }>> {
    const rows = await this.db.raw.all<{ absolute_number: number | null; season_number: number; episode_number: number }>(`SELECT absolute_number, season_number, episode_number FROM episodes WHERE item_id = ? ORDER BY season_number, episode_number`, [itemId]);
    const map = new Map<number, { season: number; episode: number }>(); let running = 0;
    for (const row of rows) { running++; map.set(row.absolute_number ?? running, { season: row.season_number, episode: row.episode_number }); }
    return map;
  }
  async seasonOffsets(itemId: string): Promise<Map<number, number>> {
    const rows = await this.db.raw.all<{ season_number: number; n: number }>(`SELECT season_number, COUNT(*) AS n FROM episodes WHERE item_id = ? GROUP BY season_number ORDER BY season_number`, [itemId]);
    const offsets = new Map<number, number>(); let running = 0;
    for (const row of rows) { offsets.set(row.season_number, running); running += Number(row.n); }
    return offsets;
  }
  async recomputeAnimeAbsolute(itemId: string): Promise<number> {
    const rows = await this.db.raw.all<{ id: string; absolute_number: number | null }>(`SELECT id, absolute_number FROM episodes WHERE item_id = ? ORDER BY season_number, episode_number`, [itemId]);
    let running = 0; let updated = 0;
    for (const row of rows) { running++; if (row.absolute_number === null) { await this.db.raw.run(`UPDATE episodes SET absolute_number = ? WHERE id = ?`, [running, row.id]); updated++; } }
    return updated;
  }
  async missing(limit = 100): Promise<{ itemId: string; title: string; season: number; episode: number; airDate: number | null }[]> {
    const rows = await this.db.raw.all<{ item_id: string; title: string; season_number: number; episode_number: number; air_date: number | null }>(`SELECT e.item_id, i.title, e.season_number, e.episode_number, e.air_date
       FROM episodes e JOIN library_items i ON i.id = e.item_id
       WHERE e.monitored = 1 AND e.has_file = 0 AND i.monitored = 1
       ORDER BY e.air_date DESC NULLS LAST LIMIT ?`, [limit]);
    return rows.map((r) => ({ itemId: r.item_id, title: r.title, season: r.season_number, episode: r.episode_number, airDate: r.air_date }));
  }
  async calendar(from: number, to: number, opts: { kinds?: ItemKind[]; monitoredOnly?: boolean } = {}): Promise<CalendarEvent[]> {
    const kinds = opts.kinds?.length ? opts.kinds : ["movie", "series", "anime"];
    const monitoredOnly = opts.monitoredOnly === true;
    const episodeRows = await this.db.raw.all<{ item_id: string; air_date: number; season_number: number; episode_number: number; episode_title: string | null; has_file: number; }>(
      `SELECT item_id, air_date, season_number, episode_number, title AS episode_title, has_file
       FROM episodes WHERE air_date BETWEEN ? AND ? ORDER BY air_date`,
      [from, to],
    );
    const itemIds = [...new Set(episodeRows.map((row) => row.item_id))];
    const items = new Map<string, { kind: ItemKind; title: string; status: string; monitored: number; images: string | null; airs_time: string | null; airs_timezone: string | null; }>();
    const seasonMax = new Map<string, number>(); const seriesMax = new Map<string, number>();
    if (itemIds.length > 0) {
      const placeholders = itemIds.map(() => "?").join(", ");
      const [itemRows, seasonRows] = await Promise.all([
        this.db.raw.all<{ id: string; kind: ItemKind; title: string; status: string; monitored: number; images: string | null; airs_time: string | null; airs_timezone: string | null }>(`SELECT id, kind, title, status, monitored, images, airs_time, airs_timezone FROM library_items WHERE id IN (${placeholders})`, itemIds),
        this.db.raw.all<{ item_id: string; season_number: number; max_episode: number }>(`SELECT item_id, season_number, MAX(episode_number) AS max_episode FROM episodes WHERE item_id IN (${placeholders}) GROUP BY item_id, season_number`, itemIds),
      ]);
      for (const row of itemRows) items.set(row.id, row);
      for (const row of seasonRows) {
        const season = Number(row.season_number);
        seasonMax.set(`${row.item_id}:${season}`, Number(row.max_episode));
        if (season > 0 && season > (seriesMax.get(row.item_id) ?? 0)) seriesMax.set(row.item_id, season);
      }
    }
    const movies = await this.db.raw.all<{ id: string; title: string; status: string; monitored: number; images: string | null; theatrical_release_date: number | null; digital_release_date: number | null; physical_release_date: number | null; file_count: number; }>(
      `SELECT i.id, i.title, i.status, i.monitored, i.images,
         i.theatrical_release_date, i.digital_release_date, i.physical_release_date,
         (SELECT COUNT(*) FROM media_files f WHERE f.item_id = i.id AND f.status != 'missing') AS file_count
       FROM library_items i
       WHERE i.kind = 'movie' AND (? = 0 OR i.monitored = 1)
         AND (
           (i.theatrical_release_date BETWEEN ? AND ?) OR
           (i.digital_release_date BETWEEN ? AND ?) OR
           (i.physical_release_date BETWEEN ? AND ?)
         )`,
      [monitoredOnly ? 1 : 0, from, to, from, to, from, to],
    );
    const events: CalendarEvent[] = [];
    const allowedKinds = new Set<string>(kinds);
    const posterCache = new Map<string, string | undefined>();
    for (const e of episodeRows) {
      const item = items.get(e.item_id);
      if (!item || !allowedKinds.has(item.kind) || (monitoredOnly && !item.monitored)) continue;
      const seasonFinale = e.season_number > 0 && e.episode_number >= (seasonMax.get(`${e.item_id}:${e.season_number}`) ?? 0);
      const seriesFinale = seasonFinale && e.season_number === (seriesMax.get(e.item_id) ?? 0) && !isStillAiringStatus(item.status);
      const rawDate = Number(e.air_date); const raw = new Date(rawDate);
      const hasExactTime = raw.getUTCHours() !== 0 || raw.getUTCMinutes() !== 0;
      const scheduled = !hasExactTime && item.airs_time && item.airs_timezone ? zonedWallTimeToUtc(rawDate, item.airs_time, item.airs_timezone) : null;
      const timeKnown = hasExactTime || scheduled !== null;
      const date = scheduled ?? rawDate;
      let poster = posterCache.get(e.item_id);
      if (!posterCache.has(e.item_id)) { poster = posterOf(item.images); posterCache.set(e.item_id, poster); }
      events.push({ kind: item.kind, itemId: e.item_id, title: item.title, date, monitored: !!item.monitored, hasFile: !!e.has_file, poster, season: e.season_number, episode: e.episode_number, episodeTitle: e.episode_title ?? undefined, seasonFinale, seriesFinale, timeKnown, status: item.status });
    }
    for (const m of movies) {
      const dates: [CalendarEvent["releaseType"], number | null][] = [["theatrical", m.theatrical_release_date], ["digital", m.digital_release_date], ["physical", m.physical_release_date]];
      for (const [releaseType, value] of dates) {
        if (value === null) continue;
        const date = Number(value);
        if (date < from || date > to) continue;
        events.push({ kind: "movie", itemId: m.id, title: m.title, date, monitored: !!m.monitored, hasFile: Number(m.file_count ?? 0) > 0, poster: posterOf(m.images), releaseType, timeKnown: false, status: m.status });
      }
    }
    return events.sort((a, b) => a.date - b.date || a.title.localeCompare(b.title));
  }
  private mapItem(row: Record<string, unknown>): LibraryItem & { fileCount?: number; episodeCount?: number; missingCount?: number } {
    return {
      id: String(row.id), kind: row.kind as ItemKind, title: String(row.title), sortTitle: String(row.sort_title), year: row.year ? Number(row.year) : null,
      theatricalReleaseDate: row.theatrical_release_date ? Number(row.theatrical_release_date) : null, digitalReleaseDate: row.digital_release_date ? Number(row.digital_release_date) : null, physicalReleaseDate: row.physical_release_date ? Number(row.physical_release_date) : null,
      status: String(row.status), monitored: !!row.monitored, rootFolderId: (row.root_folder_id as string) ?? null, qualityProfileId: (row.quality_profile_id as string) ?? null, releaseProfileId: (row.release_profile_id as string) ?? null,
      transcodeProfileId: (row.transcode_profile_id as string) ?? null, subtitleProfileId: (row.subtitle_profile_id as string) ?? null, subtitleAuto: !!row.subtitle_auto, subtitleUpgrade: !!row.subtitle_upgrade, contentCategory: String(row.content_category),
      overview: (row.overview as string) ?? null, images: row.images ? JSON.parse(String(row.images)) : [], tags: row.tags ? JSON.parse(String(row.tags)) : [], genres: row.genres ? JSON.parse(String(row.genres)) : [], studios: row.studios ? JSON.parse(String(row.studios)) : [],
      rating: row.rating != null ? Number(row.rating) : null, imdbRating: row.imdb_rating != null ? Number(row.imdb_rating) : null, rtRating: row.rt_rating != null ? Number(row.rt_rating) : null, votes: row.votes != null ? Number(row.votes) : null,
      tmdbId: row.tmdb_id ? Number(row.tmdb_id) : null, tvdbId: row.tvdb_id ? Number(row.tvdb_id) : null, anidbId: row.anidb_id ? Number(row.anidb_id) : null, imdbId: (row.imdb_id as string) ?? null,
      runtimeMs: row.runtime_ms ? Number(row.runtime_ms) : null, expiresAt: row.expires_at ? Number(row.expires_at) : null, cleanupWatchedAt: row.cleanup_watched_at ? Number(row.cleanup_watched_at) : null, cleanupDays: row.cleanup_days != null ? Number(row.cleanup_days) : null,
      addedAt: Number(row.added_at), updatedAt: Number(row.updated_at), ...(row.file_count !== undefined ? { fileCount: Number(row.file_count) } : {}), ...(row.episode_count !== undefined ? { episodeCount: Number(row.episode_count) } : {}), ...(row.missing_count !== undefined ? { missingCount: Number(row.missing_count) } : {}),
    };
  }
  private mapVersion(row: Record<string, unknown>): ItemVersion {
    return { id: String(row.id), itemId: String(row.item_id), name: String(row.name), kind: row.kind as "edition" | "variant", qualityProfileId: (row.quality_profile_id as string) ?? null, releaseProfileId: (row.release_profile_id as string) ?? null, monitored: !!row.monitored, isPreferred: !!row.is_preferred, createdAt: Number(row.created_at) };
  }
}
