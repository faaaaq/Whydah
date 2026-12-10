import { basename } from "node:path";
import type { Db } from "../db/index.js";
import { isEpisodicKind, usesAbsoluteNumbering } from "../modules/kinds.js";
import type { Logger } from "../lib/logger.js";
import type { CatalogService, ItemKind, LibraryItem } from "../catalog/items.js";
import type { MetadataService } from "../metadata/service.js";
import type { ExternalIds } from "../metadata/types.js";
import type { LibraryScanner } from "../scan/scanner.js";
import { matchTitle } from "../evaluation/matcher.js";
import { parseReleaseName } from "../release/parser.js";
import { ulid } from "../lib/ids.js";
import { shouldMonitorImport, type ImportMonitoringPolicy } from "./monitoring.js";

/**
 * Library synchronisation: makes the catalog reflect what is on disk.
 *
 * For existing libraries (thousands of files) this is metadata-first:
 *   1. Read folder names for external ids (`[tmdb-123]`, `[tvdbid-45]`) — free.
 *   2. Folders without ids are searched once against TMDB, cached, and skipped
 *      on later runs (`library_folder_hints`).
 *   3. New items are added with their episodes from the cached metadata.
 *   4. Files are matched by their folder to the item and by filename to an
 *      episode. No ffprobe runs in this pipeline.
 */
export interface SyncOptions {
  rootFolderId: string;
  path: string;
  kind: ItemKind;
  qualityProfileId: string;
  /** Cap on new metadata lookups per run (rate-limit friendly). */
  maxLookups: number;
  /** Monitoring policy for items first discovered by this scan. */
  monitorNewItems?: ImportMonitoringPolicy;
  /** Video extensions and symlink handling from Settings → Scanning. */
  videoExtensions?: string[];
  followSymlinks?: boolean;
  signal?: AbortSignal;
  onProgress?: (p: { folders: number; added: number; linked: number }) => void;
}

export interface SyncResult {
  folders: number;
  added: number;
  linked: number;
  unresolvedFolders: string[];
  lookupLimited: boolean;
}

const TMDB_ID = /\[(?:tmdb|tmdbid)[-_=](\d+)\]/i;
/** `[tmdb-]` marks a known-but-missing id: treat the folder as "needs a lookup". */
const TMDB_ID_EMPTY = /\[(?:tmdb|tmdbid)[-_=]\s*\]/i;
const TVDB_ID = /\[(?:tvdb|tvdbid)[-_=](\d+)\]/i;
const IMDB_ID = /\[(?:imdb|imdbid)[-_=](tt\d+)\]/i;
const YEAR_IN_NAME = /\((\d{4})\)/;

export function parseFolderHint(folderName: string): { ids: ExternalIds; title: string; year?: number; needsLookup: boolean } {
  const ids: ExternalIds = {};
  const tmdb = TMDB_ID.exec(folderName);
  if (tmdb) ids.tmdb = Number(tmdb[1]);
  const needsLookup = TMDB_ID_EMPTY.test(folderName);
  const tvdb = TVDB_ID.exec(folderName);
  if (tvdb) ids.tvdb = Number(tvdb[1]);
  const imdb = IMDB_ID.exec(folderName);
  if (imdb) ids.imdb = imdb[1]!;
  // Only strip id-shaped brackets; titles like "[Oshi no Ko]" must survive.
  const withoutIds = folderName.replace(/\[[^\]]*(?:tmdb|tvdb|imdb)[^\]]*\]/gi, " ").replace(/\s{2,}/g, " ").trim();
  const year = YEAR_IN_NAME.exec(withoutIds)?.[1];
  const title = withoutIds.replace(YEAR_IN_NAME, "").replace(/\s{2,}/g, " ").trim();
  return { ids, title, year: year ? Number(year) : undefined, needsLookup };
}

export class LibrarySync {
  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      catalog: CatalogService;
      metadata: MetadataService;
      scanner: LibraryScanner;
    },
  ) {}

  async syncRoot(opts: SyncOptions): Promise<SyncResult> {
    // Stage 0/1: discover + cheap filename parsing (no probing).
    const scan = await this.deps.scanner.scan({
      rootFolderId: opts.rootFolderId,
      path: opts.path,
      kind: opts.kind,
      videoExtensions: opts.videoExtensions ?? [".mkv", ".mp4", ".avi", ".m4v", ".mov", ".ts", ".m2ts", ".webm", ".wmv"],
      batchSize: 500,
      followSymlinks: opts.followSymlinks ?? false,
      signal: opts.signal,
    });
    this.deps.logger.info({ root: opts.path, ...scan }, "library scan complete");

    // Folder grouping is done in JS: path separators differ between SQLite
    // (/) and PostgreSQL (same here) but functions like substr/length are not
    // portable, and 20k paths are cheap to reduce in memory.
    const pathRows = await this.deps.db.raw.all<{ path: string }>(
      `SELECT path FROM media_files WHERE path LIKE ? AND status != 'missing'`,
      [`${opts.path}%`],
    );
    const folderCounts = new Map<string, number>();
    for (const row of pathRows) {
      const rel = row.path.slice(opts.path.length + 1);
      const top = rel.split(/[/\\]/)[0];
      if (!top) continue;
      folderCounts.set(top, (folderCounts.get(top) ?? 0) + 1);
    }
    const folders = [...folderCounts.entries()].map(([folder, n]) => ({ folder, n }));

    let added = 0;
    let linked = 0;
    let lookups = 0;
    let lookupLimited = false;
    const unresolvedFolders: string[] = [];

    for (const entry of folders) {
      opts.signal?.throwIfAborted();
      // Top-level folder under the root is the library entry.
      const top = entry.folder.split(/[/\\]/)[0];
      if (!top) continue;
      const hint = parseFolderHint(top);
      let item: LibraryItem | null = await this.findItem(opts.kind, hint.ids, top);
      if (!item) {
        const resolved = await this.resolveFolder(top, hint, opts);
        if (resolved === "limited") {
          lookupLimited = true;
          unresolvedFolders.push(top);
          continue;
        }
        if (resolved === "unresolved") {
          unresolvedFolders.push(top);
          continue;
        }
        lookups++;
        item = await this.createItem(resolved, opts, top);
        if (item) added++;
      }
      if (!item) continue;
      linked += await this.linkFiles(item, top, opts.path, opts.kind);
      if (isEpisodicKind(opts.kind)) {
        // Relink first so files wrongly attached to a same-named show move to
        // this folder's item; then fetch any seasons those files reveal.
        const addedSeasons = await this.ensureFileSeasons(item, opts);
        if (addedSeasons) linked += await this.linkFiles(item, top, opts.path, opts.kind);
      }
      opts.onProgress?.({ folders: folders.length, added, linked });
    }

    // Existing (already tracked) files that are not linked yet.
    const stillUnmapped = await this.deps.db.raw.all<{ id: string; path: string }>(
      `SELECT id, path FROM media_files WHERE status = 'unmapped' AND path LIKE ? LIMIT 5000`,
      [`${opts.path}%`],
    );
    for (const file of stillUnmapped) {
      opts.signal?.throwIfAborted();
      const rel = file.path.slice(opts.path.length + 1);
      const top = rel.split(/[/\\]/)[0];
      if (!top) continue;
      const hint = parseFolderHint(top);
      const item = await this.findItem(opts.kind, hint.ids, top);
      if (!item) continue;
      if ((await this.linkFile(item, file.path, file.id)) === "linked") linked++;
    }

    return { folders: folders.length, added, linked, unresolvedFolders, lookupLimited };
  }

  /** Adds an item from cached/remote metadata and syncs its episodes. */
  async createItem(meta: NonNullable<Awaited<ReturnType<MetadataService["getSeries"]>>>, opts: SyncOptions, folder: string): Promise<LibraryItem | null> {
    const existing = await this.deps.catalog.findByExternal({ tmdb: meta.ids.tmdb, tvdb: meta.ids.tvdb, imdb: meta.ids.imdb });
    if (existing) return existing;
    try {
      const policy = opts.monitorNewItems ?? "airing";
      const { item } = await this.deps.catalog.add({
        kind: opts.kind,
        metadata: meta,
        rootFolderId: opts.rootFolderId,
        qualityProfileId: opts.qualityProfileId,
        monitored: shouldMonitorImport(meta, opts.kind, policy),
      });
      // Movies share TMDB's numeric namespace with TV; fetching "episodes" for
      // a movie id creates a completely unrelated show's episode list.
      let futureEpisode = false;
      if (isEpisodicKind(opts.kind)) {
        const seasons = Math.min(meta.seasons ?? 1, 60);
        for (let s = 1; s <= seasons; s++) {
          const episodes = await this.deps.metadata.getEpisodes(meta.ids, s, "import");
          if (episodes.length === 0) continue;
          if (episodes.some((e) => e.airDate && new Date(e.airDate).getTime() > Date.now())) futureEpisode = true;
          await this.deps.catalog.syncEpisodes(
            item.id,
            episodes.map((e) => ({ season: e.season, episode: e.episode, title: e.title, airDate: e.airDate, absolute: e.absolute })),
          );
        }
      }
      // A provider may mark a show ended while still listing future episodes;
      // treat that as airing for the default policy.
      if (policy === "airing" && !item.monitored && futureEpisode) {
        await this.deps.catalog.update(item.id, { monitored: true });
      }
      if (usesAbsoluteNumbering(opts.kind)) await this.deps.catalog.recomputeAnimeAbsolute(item.id);
      await this.rememberHint(folder, item.id);
      return item;
    } catch (err) {
      this.deps.logger.warn({ folder, err }, "could not add library item from folder");
      return null;
    }
  }

  private async findItem(kind: ItemKind, ids: ExternalIds, folder: string): Promise<LibraryItem | null> {
    const byIds = await this.deps.catalog.findByExternal(ids);
    if (byIds) return byIds;
    // An explicit id in the folder name is authoritative. Do not title-match a
    // different show with the same name (e.g. UK vs US "Ghosts"/"The Circle");
    // return null so resolveFolder fetches the exact id and creates it.
    if (ids.tmdb || ids.tvdb || ids.imdb) return null;
    const remembered = await this.deps.db.raw.get<{ item_id: string }>(`SELECT item_id FROM library_folder_hints WHERE folder = ?`, [folder]);
    if (remembered) {
      const row = await this.deps.db.raw.get<Record<string, unknown>>(`SELECT * FROM library_items WHERE id = ?`, [remembered.item_id]);
      if (row) return this.deps.catalog.get(String(row.id));
    }
    // Title match against existing items (e.g. an item added manually).
    const { title, year } = parseFolderHint(folder);
    const existing = await this.deps.catalog.list({ kind, limit: 2000 });
    for (const item of existing.items) {
      if (matchTitle(title, { titles: [item.title], year: item.year }, year).matched) return item;
    }
    return null;
  }

  private async resolveFolder(
    folder: string,
    hint: { ids: ExternalIds; title: string; year?: number },
    opts: SyncOptions,
  ): Promise<"limited" | "unresolved" | NonNullable<Awaited<ReturnType<MetadataService["getSeries"]>>>> {
    // With an external id we fetch directly; otherwise search by title once.
    let meta = null;
    if (hint.ids.tmdb || hint.ids.tvdb || hint.ids.imdb) {
      meta = opts.kind === "movie" ? await this.deps.metadata.getMovie(hint.ids, "import") : await this.deps.metadata.getSeries(hint.ids, "import");
    } else {
      const results = await this.deps.metadata.search(hint.title, opts.kind, "import");
      const best = results
        .map((r) => ({ r, m: matchTitle(hint.title, { titles: [r.title, r.originalTitle ?? ""], year: r.year }, hint.year) }))
        .filter((x) => x.m.matched)
        .sort((a, b) => b.m.score - a.m.score)[0];
      if (!best) return "unresolved";
      meta = opts.kind === "movie" ? await this.deps.metadata.getMovie(best.r.ids, "import") : await this.deps.metadata.getSeries(best.r.ids, "import");
    }
    if (!meta) return "unresolved";
    return meta;
  }

  /** Fetches metadata for seasons that exist on disk but not in the catalog. */
  private async ensureFileSeasons(item: LibraryItem, opts: SyncOptions): Promise<boolean> {
    const rows = await this.deps.db.raw.all<{ path: string; parsed_season: number | null }>(
      `SELECT path, parsed_season FROM media_files WHERE item_id = ?`,
      [item.id],
    );
    const fileSeasons = new Set<number>();
    for (const row of rows) {
      if (row.parsed_season !== null) {
        fileSeasons.add(Number(row.parsed_season));
        continue;
      }
      // Long-running shows use annual folder numbering (Season 196) that the
      // release parser intentionally ignores; the folder is authoritative.
      const fromFolder = /[/\\]season[ ._-]*(\d+)[/\\]/i.exec(row.path)?.[1];
      if (fromFolder) fileSeasons.add(Number(fromFolder));
    }
    if (fileSeasons.size === 0) return false;
    let added = false;
    const existing = new Set(
      (await this.deps.db.raw.all<{ season_number: number }>(`SELECT DISTINCT season_number FROM episodes WHERE item_id = ?`, [item.id]))
        .map((r) => Number(r.season_number)),
    );
    for (const season of fileSeasons) {
      if (existing.has(season)) continue;
      let episodes;
      try {
        episodes = await this.deps.metadata.getEpisodes({ tmdb: item.tmdbId ?? undefined, tvdb: item.tvdbId ?? undefined }, season, "import");
      } catch {
        // Providers often have no season matching a release's cour numbering.
        continue;
      }
      if (episodes.length === 0) continue;
      await this.deps.catalog.syncEpisodes(
        item.id,
        episodes.map((e) => ({ season: e.season, episode: e.episode, title: e.title, airDate: e.airDate, absolute: e.absolute })),
      );
      existing.add(season);
      added = true;
    }
    return added;
  }

  /**
   * Anime releases routinely split one metadata season into cours (S02 files
   * for TMDB's S01). If an exact season/episode match fails and the file season
   * is beyond the provider's seasons, map through the release-season offset to
   * the catalog's absolute episode position.
   */
  private async animeAbsoluteFallback(item: LibraryItem, seasonNumber: number, episodeNumber: number): Promise<string | null> {
    if (!usesAbsoluteNumbering(item.kind)) return null;
    const seasons = await this.deps.db.raw.all<{ season_number: number }>(
      `SELECT DISTINCT season_number FROM episodes WHERE item_id = ? ORDER BY season_number`,
      [item.id],
    );
    const maxSeason = Math.max(0, ...seasons.map((s) => Number(s.season_number)));
    if (maxSeason === 0 || seasonNumber <= maxSeason) return null;
    const offsets = await this.deps.db.raw.all<{ max_episode: number }>(
      `SELECT parsed_season, MAX(parsed_episode) AS max_episode
       FROM media_files WHERE item_id = ? AND parsed_season IS NOT NULL AND parsed_season < ?
       GROUP BY parsed_season ORDER BY parsed_season`,
      [item.id, seasonNumber],
    );
    let offset = 0;
    for (const row of offsets) offset += Number(row.max_episode ?? 0);
    const absolute = offset + episodeNumber;
    const map = await this.deps.catalog.absoluteMap(item.id);
    const target = map.get(absolute);
    if (!target) return null;
    const row = await this.deps.db.raw.get<{ id: string }>(
      `SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
      [item.id, target.season, target.episode],
    );
    return row?.id ?? null;
  }

  /** Links every file under a folder to the item and its episodes. */
  private async linkFiles(item: LibraryItem, folder: string, rootPath: string, kind: ItemKind): Promise<number> {
    // The folder -> item mapping is authoritative. Re-home files that an
    // earlier title match attached to a different item (e.g. two shows named
    // "Ghosts"); otherwise the correct item can never claim them.
    const files = await this.deps.db.raw.all<{ id: string; path: string }>(
      `SELECT id, path FROM media_files WHERE path LIKE ?`,
      [`${rootPath}/${folder}/%`],
    );
    let linked = 0;
    for (const file of files) {
      if ((await this.linkFile(item, file.path, file.id)) === "linked") linked++;
    }
    return linked;
  }

  /** Links one file to the item (and its episode when the filename says which). */
  async linkFile(item: LibraryItem, filePath: string, mediaFileId: string): Promise<"linked" | "no-episode"> {
    const previous = await this.deps.db.raw.get<{ item_id: string | null; episode_id: string | null }>(
      `SELECT item_id, episode_id FROM media_files WHERE id = ?`,
      [mediaFileId],
    );
    const parsed = parseReleaseName(basename(filePath), { anime: usesAbsoluteNumbering(item.kind), knownTitles: [item.title] });
    const folderSeason = /[/\\]season[ ._-]*(\d+)[/\\]/i.exec(filePath)?.[1];
    const seasonNumber = parsed.season ?? (folderSeason ? Number(folderSeason) : undefined);
    // The release parser deliberately caps normal season numbers; long-running
    // shows use annual folders (S196E04, S2022E01), so recover the episode.
    const fallbackEpisode = /(?:^|[^A-Za-z0-9])S\d{2,4}E(\d+)(?:[^0-9]|$)/i.exec(basename(filePath))?.[1]
      ?? /(?:^|[^A-Za-z0-9])(?:E|EP|EPISODE)[ ._-]*(\d+)(?:[^0-9]|$)/i.exec(basename(filePath))?.[1];
    const episodeNumbers = parsed.episodes.length > 0 ? parsed.episodes : fallbackEpisode ? [Number(fallbackEpisode)] : [];
    const episodeIds: string[] = [];
    if (isEpisodicKind(item.kind) && episodeNumbers.length > 0) {
      for (const episodeNumber of episodeNumbers) {
        const ep = seasonNumber !== undefined
          ? await this.deps.db.raw.get<{ id: string }>(`SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`, [item.id, seasonNumber, episodeNumber])
          : null;
        const fallback = ep?.id ?? (seasonNumber !== undefined ? await this.animeAbsoluteFallback(item, seasonNumber, episodeNumber) : null);
        if (fallback) episodeIds.push(fallback);
      }
    } else if (isEpisodicKind(item.kind) && parsed.absoluteEpisodes.length > 0) {
      for (const absolute of parsed.absoluteEpisodes) {
        const ep = await this.deps.db.raw.get<{ id: string }>(`SELECT id FROM episodes WHERE item_id = ? AND absolute_number = ?`, [item.id, absolute]);
        if (ep) episodeIds.push(ep.id);
      }
    }
    const episodeId = episodeIds[0] ?? null;
    if (isEpisodicKind(item.kind) && !episodeId) {
      // Link to the item anyway; the episode list shows it as an unmapped file.
      await this.deps.db.raw.run(`UPDATE media_files SET item_id = ?, episode_id = NULL, status = 'ok' WHERE id = ?`, [item.id, mediaFileId]);
      if (previous?.episode_id) {
        const stillLinked = await this.deps.db.raw.get<{ id: string }>(
          `SELECT id FROM media_files WHERE episode_id = ? AND status = 'ok' LIMIT 1`,
          [previous.episode_id],
        );
        if (!stillLinked) await this.deps.catalog.setHasFile(previous.episode_id, false);
      }
      return "no-episode";
    }
    await this.deps.db.raw.transaction(async () => {
      await this.deps.db.raw.run(`UPDATE media_files SET item_id = ?, episode_id = ?, status = 'ok', parsed_release = ? WHERE id = ?`, [
        item.id,
        episodeId,
        JSON.stringify(parsed),
        mediaFileId,
      ]);
      for (const id of episodeIds) await this.deps.catalog.setHasFile(id, true);
      await this.deps.db.raw.run(
        `INSERT INTO file_history (id, media_file_id, action, from_path, to_path, reason, at) VALUES (?, ?, 'imported', ?, ?, ?, ?)`,
        [ulid(), mediaFileId, filePath, filePath, "linked from library scan", Date.now()],
      );
    });
    if (previous?.episode_id && previous.episode_id !== episodeId) {
      const stillLinked = await this.deps.db.raw.get<{ id: string }>(
        `SELECT id FROM media_files WHERE episode_id = ? AND status = 'ok' AND id != ? LIMIT 1`,
        [previous.episode_id, mediaFileId],
      );
      if (!stillLinked) await this.deps.catalog.setHasFile(previous.episode_id, false);
    }
    return "linked";
  }

  private async rememberHint(folder: string, itemId: string): Promise<void> {
    await this.deps.db.raw.run(
      `INSERT INTO library_folder_hints (folder, item_id, created_at) VALUES (?, ?, ?) ON CONFLICT(folder) DO UPDATE SET item_id = excluded.item_id`,
      [folder, itemId, Date.now()],
    );
  }
}
