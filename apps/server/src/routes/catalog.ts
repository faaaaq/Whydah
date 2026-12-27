import type { FastifyInstance } from "fastify";
import { mkdir, realpath, rename, stat } from "node:fs/promises";
import { basename, dirname, extname, isAbsolute, join, resolve, sep } from "node:path";
import { z } from "zod";
import { badRequest, notFound, planEpisodePath, planMoviePath, planSeriesFolder, resolutionFromDimensions, ulid, fileMatchesTranscodeScope, transcodeScopeLabel, type ItemKind, type PersonCredit, type TranscodeScopeRecord } from "@whydah/core";
import { guard, parse } from "../http.js";
import { assertReadablePath, UPLOAD_TOKEN, uploadPath } from "../storage-paths.js";
import { dispatchMethod } from "./dispatch.js";

const kindSchema = z.enum(["movie", "series", "anime"]);

interface AnalysisRow {
  size: number | null;
  video: string | null;
  hdr: string | null;
  audio: string | null;
  subtitles: string | null;
  container: string | null;
  duration_ms: number | null;
  bitrate: number | null;
  audio_languages: string | null;
}

export interface MediaSummary {
  resolution: number | null;
  width: number | null;
  height: number | null;
  dynamicRange: string[];
  videoCodec: string | null;
  audio: { codec: string; channels: number; language: string | null }[];
  audioLanguages: string[];
  subtitles: { codec: string; language: string | null; forced: boolean }[];
  subtitleLanguages: string[];
  container: string | null;
  durationMs: number | null;
  bitrate: number | null;
  sizeBytes: number | null;
}

/** Turns a media_analysis row into the player-facing facts the UI shows. */
function summarizeMedia(row: AnalysisRow): MediaSummary {
  const parse = <T>(value: string | null): T | null => {
    if (!value) return null;
    try {
      return JSON.parse(value) as T;
    } catch {
      return null;
    }
  };
  const video = parse<{ codec?: string | null; width?: number | null; height?: number | null }>(row.video);
  const hdr = parse<string[]>(row.hdr) ?? [];
  const audio = parse<{ codec?: string; channels?: number; language?: string | null }[]>(row.audio) ?? [];
  const subtitles = parse<{ codec?: string; language?: string | null; forced?: boolean }[]>(row.subtitles) ?? [];
  const declaredLanguages = parse<string[]>(row.audio_languages) ?? [];
  const unique = (values: (string | null | undefined)[]) => [...new Set(values.filter((v): v is string => !!v && v !== "und"))];
  const audioLanguages = unique([...declaredLanguages, ...audio.map((stream) => stream.language)]);
  return {
    resolution: resolutionFromDimensions(video?.width, video?.height) || null,
    width: video?.width ?? null,
    height: video?.height ?? null,
    dynamicRange: hdr,
    videoCodec: video?.codec ?? null,
    audio: audio.map((stream) => ({ codec: stream.codec ?? "unknown", channels: stream.channels ?? 0, language: stream.language ?? null })),
    audioLanguages,
    subtitles: subtitles.map((stream) => ({ codec: stream.codec ?? "unknown", language: stream.language ?? null, forced: !!stream.forced })),
    subtitleLanguages: unique(subtitles.map((stream) => stream.language)),
    container: row.container,
    durationMs: row.duration_ms,
    bitrate: row.bitrate,
    sizeBytes: row.size,
  };
}

export async function catalogRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;
  const assertKind = (kind: string) => {
    if (!c.modules.kindEnabled(kind)) throw badRequest(`The ${kind} module is not enabled in this deployment`);
  };
  /**
   * Queue ffprobe for files that have no analysis yet. The job engine dedupes
   * active jobs; failed jobs are skipped for six hours so a polled page cannot
   * retry a broken file every few seconds.
   */
  const queueAnalysis = async (files: { id: string; path: string }[]): Promise<Set<string>> => {
    const cutoff = Date.now() - 6 * 3_600_000;
    const failed = new Set<string>();
    for (const file of files) {
      const key = `analyze:${file.path}`;
      const row = await c.db.raw.get<{ id: string }>(
        `SELECT id FROM jobs WHERE dedupe_key = ? AND status = 'failed' AND run_at > ? LIMIT 1`,
        [key, cutoff],
      );
      if (row) {
        failed.add(key);
        continue;
      }
      await c.jobs
        .enqueue("media.analyze", { payload: { path: file.path, mediaFileId: file.id }, category: "user" })
        .catch(() => undefined);
    }
    return failed;
  };

  /** Expected item folder from the root's naming preset, without touching disk. */
  const plannedItemFolder = async (item: {
    id: string;
    kind: string;
    title: string;
    year: number | null;
    tmdbId: number | null;
    tvdbId: number | null;
    imdbId: string | null;
    rootFolderId: string | null;
  }): Promise<{ folder: string; relativePath: string }> => {
    if (!item.rootFolderId) throw badRequest("This item has no root folder");
    const root = (await c.appConfig.rootFolders()).find((entry) => entry.id === item.rootFolderId);
    if (!root) throw badRequest("The item's root folder no longer exists");
    // Existing files define the real folder; never create a second folder from
    // a naming preset that has changed since the item was imported.
    const existing = await c.db.raw.get<{ path: string; parsed_season: number | null }>(
      `SELECT path, parsed_season FROM media_files WHERE item_id = ? AND status != 'missing' ORDER BY size DESC LIMIT 1`,
      [item.id],
    );
    if (existing) {
      const parent = dirname(existing.path);
      const parentName = basename(parent);
      const folder = item.kind !== "movie" && (/^season\s+\d+$/i.test(parentName) || /^specials$/i.test(parentName))
        ? dirname(parent)
        : parent;
      return {
        folder,
        relativePath: folder.startsWith(root.path + sep) ? folder.slice(root.path.length + 1) : folder,
      };
    }
    const naming = await c.importer.namingConfigFor(item.rootFolderId);
    const context = { title: item.title, year: item.year, tmdbId: item.tmdbId, tvdbId: item.tvdbId, imdbId: item.imdbId };
    const relativePath = item.kind === "movie" ? planMoviePath(context, naming).folder : planSeriesFolder(context, naming);
    if (!relativePath) throw badRequest("The root folder's naming preset produced an empty folder name");
    const folder = join(root.path, relativePath);
    // Defense in depth: the planner sanitizes to one segment, but never allow a
    // preset to escape the configured root.
    const resolvedRoot = resolve(root.path);
    const resolvedFolder = resolve(folder);
    if (resolvedFolder !== resolvedRoot && !resolvedFolder.startsWith(resolvedRoot + sep)) {
      throw badRequest("The naming preset produced a folder outside the root folder");
    }
    return { folder, relativePath };
  };

  const folderExists = async (folder: string): Promise<boolean> => {
    try {
      const info = await stat(folder);
      if (!info.isDirectory()) throw badRequest("A file already exists at the expected folder path");
      return true;
    } catch (error) {
      if ((error as NodeJS.ErrnoException).code === "ENOENT") return false;
      throw error;
    }
  };

  app.get("/library", async (req) => {
    guard(req);
    const q = parse(
      z.object({
        kind: kindSchema.optional(),
        monitored: z.enum(["true", "false"]).optional(),
        search: z.string().optional(),
        tag: z.string().optional(),
        sort: z.enum(["title", "addedAt", "year"]).optional(),
        statusGroup: z.enum(["released", "upcoming", "airing", "completed"]).optional(),
        limit: z.coerce.number().min(1).max(10_000).default(100),
        offset: z.coerce.number().min(0).default(0),
      }),
      req.query,
    );
    if (q.kind) assertKind(q.kind);
    return c.catalog.list({
      ...q,
      kinds: q.kind ? undefined : c.modules.libraryKindIds(),
      monitored: q.monitored ? q.monitored === "true" : undefined,
    });
  });

  app.get("/library/:id", async (req) => {
    const auth = guard(req);
    const { id } = req.params as { id: string };
    const item = await c.catalog.get(id);
    if (!c.modules.kindEnabled(item.kind)) throw notFound("Library item");
    const [versions, seasons, files, analysis, pendingFile] = await Promise.all([
      c.catalog.versions(id),
      item.kind === "movie" ? Promise.resolve([]) : c.catalog.seasons(id),
      c.db.raw.all(`SELECT id, path, size, status, parsed_season, parsed_episode, parsed_absolute FROM media_files WHERE item_id = ?`, [id]),
      c.db.raw.get<AnalysisRow>(
        `SELECT mf.size, ma.video, ma.hdr, ma.audio, ma.subtitles, ma.container, ma.duration_ms, ma.bitrate, ma.audio_languages
         FROM media_files mf JOIN media_analysis ma ON ma.id = mf.analysis_id
         WHERE mf.item_id = ? AND mf.status != 'missing' AND mf.analysis_id IS NOT NULL
         ORDER BY mf.size DESC LIMIT 1`,
        [id],
      ),
      item.kind === "movie"
        ? c.db.raw.get<{ id: string; path: string }>(
            `SELECT id, path FROM media_files
             WHERE item_id = ? AND status != 'missing' AND analysis_id IS NULL
             ORDER BY size DESC LIMIT 1`,
            [id],
          )
        : Promise.resolve(null),
    ]);
    // Media details come from a real ffprobe pass. Analyze the primary movie
    // file on first view so the read-only page has facts to show; the job is
    // deduped, and the UI polls until the result lands.
    const failedAnalysis = !analysis && pendingFile ? await queueAnalysis([pendingFile]) : new Set<string>();
    // Normal users get a media-focused read-only view; filesystem paths are
    // admin-only so library browsing never leaks the storage layout.
    const isAdmin = auth.role === "admin";
    return {
      item,
      versions: isAdmin ? versions : versions.map((version) => ({ ...version, filePath: null })),
      seasons,
      files: isAdmin ? files : files.map((file) => ({ ...file, path: null })),
      mediaInfo: analysis ? summarizeMedia(analysis) : null,
      analysisPending: !analysis && !!pendingFile && !failedAnalysis.has(`analyze:${pendingFile.path}`),
    };
  });

  app.get("/library/:id/folder", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const item = await c.catalog.get(id);
    const plan = await plannedItemFolder(item);
    return { path: plan.folder, relativePath: plan.relativePath, exists: await folderExists(plan.folder) };
  });

  app.post("/library/:id/folder", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const item = await c.catalog.get(id);
    const plan = await plannedItemFolder(item);
    const existed = await folderExists(plan.folder);
    if (!existed) await mkdir(plan.folder, { recursive: true });
    return { path: plan.folder, relativePath: plan.relativePath, exists: true, created: !existed };
  });

  app.get("/library/:id/franchise", async (req) => {
    guard(req);
    const { id } = req.params as { id: string };
    const item = await c.catalog.get(id);
    if (item.kind !== "movie") return { collection: null, parts: [] };
    const metadata = await c.metadata.getMovie({ tmdb: item.tmdbId ?? undefined, imdb: item.imdbId ?? undefined }, "user").catch(() => null);
    const collectionRef = metadata?.collection;
    if (!collectionRef) return { collection: null, parts: [] };
    const collection = await c.metadata.getCollection(collectionRef.id, "user").catch(() => null);
    if (!collection) return { collection: null, parts: [] };
    const tmdbIds = collection.parts.map((part) => part.tmdbId);
    const owned = new Map<number, string>();
    if (tmdbIds.length > 0) {
      const rows = await c.db.raw.all<{ id: string; tmdb_id: number }>(
        `SELECT id, tmdb_id FROM library_items WHERE kind = 'movie' AND tmdb_id IN (${tmdbIds.map(() => "?").join(",")})`,
        tmdbIds,
      );
      for (const row of rows) owned.set(Number(row.tmdb_id), row.id);
    }
    return {
      collection: {
        id: collection.id,
        name: collection.name,
        overview: collection.overview,
        poster: collection.poster,
        backdrop: collection.backdrop,
      },
      parts: collection.parts.map((part) => ({
        ...part,
        inLibrary: owned.has(part.tmdbId),
        libraryItemId: owned.get(part.tmdbId) ?? null,
        isCurrent: owned.get(part.tmdbId) === item.id,
      })),
    };
  });

  const artworkKind = z.enum(["poster", "fanart"]);
  app.get("/library/:id/artwork", async (req) => {
    guard(req);
    const { id } = req.params as { id: string };
    const item = await c.catalog.get(id);
    if (!c.modules.kindEnabled(item.kind)) throw notFound("Library item");
    const [overrides, options] = await Promise.all([
      c.artwork.list(id),
      c.metadata.getArtwork(
        { tmdb: item.tmdbId ?? undefined, tvdb: item.tvdbId ?? undefined, imdb: item.imdbId ?? undefined },
        item.kind === "movie" ? "movie" : "series",
      ),
    ]);
    return { overrides, options };
  });

  app.get("/library/:id/artwork/:kind", async (req, reply) => {
    guard(req);
    const { id } = req.params as { id: string; kind: string };
    const kind = artworkKind.parse((req.params as { kind: string }).kind);
    const file = await c.artwork.file(id, kind);
    if (!file) throw notFound("Artwork");
    return reply.type(file.mime).header("cache-control", "private, max-age=31536000, immutable").send(file.data);
  });

  app.post("/library/:id/artwork", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ kind: artworkKind, url: z.string().url() }), req.body);
    return c.artwork.saveUrl(id, body.kind, body.url);
  });

  app.post("/library/:id/artwork/overlay", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({
      resolution: z.boolean().default(true),
      hdr: z.boolean().default(true),
      audio: z.boolean().default(true),
      codec: z.boolean().default(true),
      position: z.enum(["top-right", "bottom-right", "top-left", "bottom-left"]).default("top-right"),
      size: z.enum(["small", "normal", "large"]).default("normal"),
      rating: z.enum(["none", "tmdb", "imdb", "rt"]).default("none"),
    }), req.body ?? {});
    return c.artwork.setOverlay(id, body);
  });

  app.post("/library/overlays", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({
      itemIds: z.array(z.string()).max(10_000).optional(),
      resolution: z.boolean().default(true),
      hdr: z.boolean().default(true),
      audio: z.boolean().default(true),
      codec: z.boolean().default(true),
      position: z.enum(["top-right", "bottom-right", "top-left", "bottom-left"]).default("top-right"),
      size: z.enum(["small", "normal", "large"]).default("normal"),
      rating: z.enum(["none", "tmdb", "imdb", "rt"]).default("none"),
    }), req.body ?? {});
    const jobId = await c.jobs.enqueue("artwork.overlays", {
      payload: {
        itemIds: body.itemIds,
        options: { resolution: body.resolution, hdr: body.hdr, audio: body.audio, codec: body.codec, position: body.position, size: body.size, rating: body.rating },
      },
      category: "user",
    });
    return { jobId };
  });

  app.put("/library/:id/artwork/:kind", { bodyLimit: 30 * 1024 * 1024 }, async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string; kind: string };
    const kind = artworkKind.parse((req.params as { kind: string }).kind);
    const chunks: Buffer[] = [];
    let size = 0;
    for await (const chunk of req.raw) {
      const buffer = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk as Uint8Array);
      size += buffer.length;
      if (size > 30 * 1024 * 1024) throw badRequest("Artwork file is too large (max 30 MB)");
      chunks.push(buffer);
    }
    if (chunks.length === 0) throw badRequest("Artwork upload is empty");
    return c.artwork.saveBuffer(id, kind, Buffer.concat(chunks));
  });

  app.delete("/library/:id/artwork/:kind", async (req) => {
    guard(req, "admin");
    const { id, kind } = req.params as { id: string; kind: string };
    await c.artwork.reset(id, artworkKind.parse(kind));
    return { ok: true };
  });

  const planRenames = async (itemIds?: string[], kinds?: string[]) => {
    const rows = await c.db.raw.all<{
      file_id: string;
      path: string;
      parsed_season: number | null;
      parsed_episode: number | null;
      parsed_absolute: number | null;
      parsed_release: string | null;
      item_id: string;
      kind: string;
      title: string;
      year: number | null;
      tmdb_id: number | null;
      tvdb_id: number | null;
      imdb_id: string | null;
      root_folder_id: string | null;
      episode_title: string | null;
    }>(
      `SELECT f.id AS file_id, f.path, f.parsed_season, f.parsed_episode, f.parsed_absolute, f.parsed_release,
              i.id AS item_id, i.kind, i.title, i.year, i.tmdb_id, i.tvdb_id, i.imdb_id, i.root_folder_id,
              e.title AS episode_title
       FROM media_files f
       JOIN library_items i ON i.id = f.item_id
       LEFT JOIN episodes e ON e.item_id = f.item_id AND e.season_number = f.parsed_season AND e.episode_number = f.parsed_episode
       WHERE f.status != 'missing' AND f.item_id IS NOT NULL
       ${itemIds?.length ? `AND i.id IN (${itemIds.map(() => "?").join(",")})` : ""}
       ${kinds?.length ? `AND i.kind IN (${kinds.map(() => "?").join(",")})` : ""}
       ORDER BY i.title, f.path
       LIMIT 5000`,
      [...(itemIds ?? []), ...(kinds ?? [])],
    );
    const changes: { fileId: string; itemId: string; title: string; kind: string; oldPath: string; newPath: string }[] = [];
    for (const row of rows) {
      const naming = await c.importer.namingConfigFor(row.root_folder_id);
      const release = row.parsed_release ? JSON.parse(row.parsed_release) : null;
      const ctx = {
        title: row.title,
        year: row.year,
        tmdbId: row.tmdb_id,
        tvdbId: row.tvdb_id,
        imdbId: row.imdb_id,
        season: row.parsed_season ?? undefined,
        episode: row.parsed_episode ?? undefined,
        absolute: row.parsed_absolute ?? undefined,
        episodeTitle: row.episode_title,
        release,
        qualityName: release ? undefined : null,
      };
      const plan = row.kind === "movie" ? planMoviePath(ctx, naming) : planEpisodePath(ctx, naming);
      if (!plan.fileName) continue;
      const newPath = join(dirname(row.path), `${plan.fileName}${extname(row.path)}`);
      if (newPath !== row.path) changes.push({ fileId: row.file_id, itemId: row.item_id, title: row.title, kind: row.kind, oldPath: row.path, newPath });
    }
    return changes;
  };

  app.post("/library/rename/preview", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ itemIds: z.array(z.string()).max(10_000).optional(), kinds: z.array(z.enum(["movie", "series", "anime"])).optional() }).default({}), req.body ?? {});
    const changes = await planRenames(body.itemIds, body.kinds);
    return { changes, total: changes.length };
  });

  app.post("/library/rename/apply", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ itemIds: z.array(z.string()).max(10_000).optional(), kinds: z.array(z.enum(["movie", "series", "anime"])).optional() }).default({}), req.body ?? {});
    const changes = await planRenames(body.itemIds, body.kinds);
    let renamed = 0;
    const skipped: string[] = [];
    const errors: { path: string; error: string }[] = [];
    for (const change of changes) {
      try {
        if (await stat(change.newPath).then(() => true).catch(() => false)) {
          skipped.push(`${change.oldPath} → target already exists`);
          continue;
        }
        await rename(change.oldPath, change.newPath);
        await c.db.raw.run(`UPDATE media_files SET path = ? WHERE id = ?`, [change.newPath, change.fileId]);
        renamed++;
      } catch (err) {
        errors.push({ path: change.oldPath, error: (err as Error).message });
      }
    }
    await c.db.raw.run(
      `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, ?, 'library', 'Bulk rename', ?)`,
      [ulid(), Date.now(), errors.length ? "warn" : "info", `${renamed} renamed · ${skipped.length} skipped · ${errors.length} failed`],
    );
    return { renamed, skipped: skipped.length, failed: errors.length, skippedExamples: skipped.slice(0, 20), errors: errors.slice(0, 20) };
  });

  app.get("/collections", async (req) => {
    guard(req);
    return c.collections.list();
  });

  app.post("/collections", async (req) => {
    guard(req, "user");
    const body = parse(z.object({
      id: z.string().optional(),
      name: z.string().min(1),
      description: z.string().nullable().optional(),
      rules: z.object({
        kinds: z.array(kindSchema).optional(),
        yearFrom: z.number().int().optional(),
        yearTo: z.number().int().optional(),
        tags: z.array(z.string()).optional(),
        genres: z.array(z.string()).optional(),
        studios: z.array(z.string()).optional(),
        minRating: z.number().optional(),
        monitored: z.boolean().optional(),
      }).nullable().optional(),
    }), req.body);
    return c.collections.save(body);
  });

  app.delete("/collections/:id", async (req) => {
    guard(req, "user");
    await dispatchMethod(c.collections, "remove", (req.params as { id: string }).id);
    return { ok: true };
  });

  app.get("/collections/:id", async (req) => {
    guard(req);
    return c.collections.get((req.params as { id: string }).id);
  });

  app.post("/collections/:id/items", async (req) => {
    guard(req, "user");
    const body = parse(z.object({ itemIds: z.array(z.string()).min(1).max(10_000) }), req.body);
    return c.collections.addItems((req.params as { id: string }).id, body.itemIds);
  });

  app.delete("/collections/:id/items/:itemId", async (req) => {
    guard(req, "user");
    const { id, itemId } = req.params as { id: string; itemId: string };
    await c.collections.removeItem(id, itemId);
    return { ok: true };
  });

  app.post("/library", async (req) => {
    guard(req, "user");
    const body = parse(
      z.object({
        kind: kindSchema,
        tmdbId: z.number().optional(),
        tvdbId: z.number().optional(),
        imdbId: z.string().optional(),
        rootFolderId: z.string(),
        qualityProfileId: z.string(),
        releaseProfileId: z.string().nullable().optional(),
        monitored: z.boolean().optional(),
        searchOnAdd: z.boolean().optional(),
        versions: z.array(z.object({ name: z.string(), qualityProfileId: z.string().optional() })).optional(),
        seasonMonitoring: z.enum(["all", "first", "none", "future"]).default("all"),
      }),
      req.body,
    );
    assertKind(body.kind);
    const metadata = await c.metadata[
      body.kind === "movie" ? "getMovie" : "getSeries"
    ]({ tmdb: body.tmdbId, tvdb: body.tvdbId, imdb: body.imdbId }, "user");
    if (!metadata) throw notFound("Metadata for this item");
    const result = await c.catalog.add({
      kind: body.kind,
      metadata,
      rootFolderId: body.rootFolderId,
      qualityProfileId: body.qualityProfileId,
      releaseProfileId: body.releaseProfileId ?? null,
      monitored: body.monitored,
      versions: body.versions,
    });
    if (body.kind !== "movie") {
      const seasonCount = metadata.seasons ?? 1;
      for (let s = 1; s <= Math.min(seasonCount, 50); s++) {
        const episodes = await c.metadata.getEpisodes(metadata.ids, s);
        if (episodes.length === 0) continue;
        await c.catalog.syncEpisodes(result.item.id, episodes.map((e) => ({ season: e.season, episode: e.episode, title: e.title, airDate: e.airDate })));
        const monitor =
          body.seasonMonitoring === "all" ||
          (body.seasonMonitoring === "first" && s === 1) ||
          (body.seasonMonitoring === "future" && episodes.some((e) => e.airDate && new Date(e.airDate).getTime() > Date.now()));
        if (!monitor) await c.catalog.setSeasonMonitoring(result.item.id, s, false);
      }
      if (body.kind === "anime") await c.catalog.recomputeAnimeAbsolute(result.item.id);
    }
    if (body.searchOnAdd) {
      await c.jobs.enqueue("search.item", { payload: { itemId: result.item.id }, category: "user" });
    }
    await c.db.raw.run(`INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, 'info', 'library', ?, ?, ?)`, [
      `${Date.now()}${Math.random().toString(36).slice(2, 8)}`, Date.now(), "Added to library", `${result.item.title}${result.item.year ? ` (${result.item.year})` : ""}`, result.item.id,
    ]);
    return result;
  });

  app.post("/library/monitoring", async (req) => {
    guard(req, "user");
    const body = parse(z.object({ kind: kindSchema, monitored: z.boolean() }), req.body);
    assertKind(body.kind);
    const result = await c.catalog.setKindMonitoring(body.kind, body.monitored);
    await c.auth.audit(req.auth!.userId, "library.set_kind_monitoring", body.kind, { monitored: body.monitored, ...result });
    return result;
  });

  app.patch("/library/bulk", async (req) => {
    guard(req, "user");
    const body = parse(
      z
        .object({
          ids: z.array(z.string().min(1)).min(1).max(10_000),
          monitored: z.boolean().optional(),
          episodeMonitoring: z.enum(["all", "future", "current-season-and-future"]).optional(),
          qualityProfileId: z.string().nullable().optional(),
          releaseProfileId: z.string().nullable().optional(),
          rootFolderId: z.string().nullable().optional(),
          tags: z.array(z.string()).optional(),
        })
        .refine(
          (v) =>
            v.monitored !== undefined ||
            v.episodeMonitoring !== undefined ||
            v.qualityProfileId !== undefined ||
            v.releaseProfileId !== undefined ||
            v.rootFolderId !== undefined ||
            v.tags !== undefined,
          { message: "Nothing to update" },
        ),
      req.body,
    );
    const result = await c.catalog.updateMany(body.ids, body);
    await c.auth.audit(req.auth!.userId, "library.bulk_update", `${result.updated} items`, {
      monitored: body.monitored,
      episodeMonitoring: body.episodeMonitoring,
      qualityProfileId: body.qualityProfileId,
      releaseProfileId: body.releaseProfileId,
      rootFolderId: body.rootFolderId,
    });
    return result;
  });

  // Queue one background search pass over every monitored item in the selected
  // libraries. Series/anime only qualify when they have an aired missing
  // episode; movies are included so monitored upgrades are considered.
  app.post("/library/search-monitored", async (req) => {
    guard(req, "user");
    const body = parse(
      z.object({ kinds: z.array(kindSchema).min(1).max(3).optional() }).default({}),
      req.body ?? {},
    );
    const kinds: ItemKind[] = (body.kinds?.length ? [...new Set(body.kinds)] : c.modules.libraryKindIds()).filter(
      (kind) => c.modules.kindEnabled(kind),
    );
    if (kinds.length === 0) {
      await c.auth.audit(req.auth!.userId, "library.search_monitored", "", { jobId: null, count: 0 });
      return { jobId: null, count: 0, kinds };
    }
    const eligible = await c.catalog.searchableMonitored(kinds, Date.now(), {
      minimumAvailability: (await c.settings.load()).library.minimumAvailability,
    });
    if (eligible.length === 0) {
      await c.auth.audit(req.auth!.userId, "library.search_monitored", kinds.join(","), { jobId: null, count: 0 });
      return { jobId: null, count: 0, kinds };
    }
    const jobId = await c.jobs.enqueue("search.monitored", { payload: { kinds }, category: "user" });
    await c.auth.audit(req.auth!.userId, "library.search_monitored", kinds.join(","), { jobId, count: eligible.length });
    return { jobId, count: eligible.length, kinds };
  });

  app.post("/library/apply-monitoring-policy", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ policy: z.enum(["unmonitored", "airing", "monitored"]) }), req.body);
    const result = await c.catalog.applyMonitoringPolicy(body.policy);
    await c.db.raw.run(
      `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'library', ?, ?)`,
      [
        `${Date.now()}${Math.random().toString(36).slice(2, 8)}`,
        Date.now(),
        "Monitoring policy applied",
        `${result.total} items: ${result.monitored} monitored, ${result.unmonitored} unmonitored`,
      ],
    );
    await c.auth.audit(req.auth!.userId, "library.apply_monitoring_policy", body.policy, result);
    return result;
  });

  app.patch("/library/:id", async (req) => {
    guard(req, "user");
    const { id } = req.params as { id: string };
    const body = parse(
      z.object({
        monitored: z.boolean().optional(),
        qualityProfileId: z.string().optional(),
        releaseProfileId: z.string().nullable().optional(),
        transcodeProfileId: z.string().nullable().optional(),
        subtitleProfileId: z.string().nullable().optional(),
        subtitleAuto: z.boolean().optional(),
        subtitleUpgrade: z.boolean().optional(),
        rootFolderId: z.string().optional(),
        tags: z.array(z.string()).optional(),
        title: z.string().optional(),
        expiresAt: z.number().nullable().optional(),
        cleanupDays: z.number().int().min(1).max(3650).nullable().optional(),
      }),
      req.body,
    );
    if (body.transcodeProfileId && !(await c.transcode.get(body.transcodeProfileId))) {
      throw badRequest("Transcode profile not found");
    }
    return c.catalog.update(id, body);
  });

  app.delete("/library/:id", async (req) => {
    guard(req, "user");
    const { id } = req.params as { id: string };
    const { deleteFiles } = parse(z.object({ deleteFiles: z.enum(["true", "false"]).default("false") }), req.query);
    if (deleteFiles === "true") guard(req, "admin");
    const result = (await dispatchMethod<{ deletedFiles: string[]; deletedFolders: string[] }>(c.catalog, "remove", id, { deleteFiles: deleteFiles === "true" }))!;
    await c.auth.audit(req.auth!.userId, "library.delete", id, {
      deleteFiles,
      deletedFiles: result.deletedFiles.length,
      deletedFolders: result.deletedFolders.length,
    });
    return result;
  });

  app.get("/library/:id/versions", async (req) => {
    guard(req);
    const { id } = req.params as { id: string };
    return c.catalog.versions(id);
  });

  app.post("/library/:id/versions", async (req) => {
    guard(req, "user");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ name: z.string().min(1), qualityProfileId: z.string().nullable().optional(), monitored: z.boolean().optional() }), req.body);
    return c.catalog.addVersion(id, body);
  });

  app.patch("/versions/:id", async (req) => {
    guard(req, "user");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ monitored: z.boolean().optional(), qualityProfileId: z.string().nullable().optional(), isPreferred: z.boolean().optional() }), req.body);
    return c.catalog.updateVersion(id, body);
  });

  app.delete("/versions/:id", async (req) => {
    guard(req, "user");
    await c.catalog.removeVersion((req.params as { id: string }).id);
    return { ok: true };
  });

  app.get("/library/:id/seasons", async (req) => {
    guard(req);
    return c.catalog.seasons((req.params as { id: string }).id);
  });

  app.put("/library/:id/seasons/:season", async (req) => {
    guard(req, "user");
    const { id, season } = req.params as { id: string; season: string };
    const body = parse(z.object({ monitored: z.boolean() }), req.body);
    await c.catalog.setSeasonMonitoring(id, Number(season), body.monitored);
    return { ok: true };
  });

  app.get("/library/:id/episodes", async (req) => {
    guard(req);
    const { id } = req.params as { id: string };
    const season = (req.query as { season?: string }).season;
    const [episodes, files] = await Promise.all([
      c.catalog.episodes(id, season ? Number(season) : undefined),
      c.db.raw.all<AnalysisRow & { episode_id: string; media_file_id: string; path: string; analysis_id: string | null }>(
        `SELECT mf.episode_id, mf.id AS media_file_id, mf.path, mf.analysis_id, mf.size,
                ma.video, ma.hdr, ma.audio, ma.subtitles, ma.container, ma.duration_ms, ma.bitrate, ma.audio_languages
         FROM media_files mf LEFT JOIN media_analysis ma ON ma.id = mf.analysis_id
         WHERE mf.item_id = ? AND mf.episode_id IS NOT NULL AND mf.status != 'missing'
         ORDER BY mf.size DESC`,
        [id],
      ),
    ]);
    const byEpisode = new Map<string, { media: MediaSummary | null; sizeBytes: number | null; pending: { id: string; path: string } | null }>();
    for (const file of files) {
      if (byEpisode.has(file.episode_id)) continue;
      byEpisode.set(file.episode_id, {
        media: file.analysis_id ? summarizeMedia(file) : null,
        sizeBytes: file.size,
        pending: file.analysis_id ? null : { id: file.media_file_id, path: file.path },
      });
    }
    // Analyze the files in the season being viewed. Deduped per path; capped so
    // one request can never enqueue the whole library.
    const pending = [...byEpisode.values()].flatMap((entry) => (entry.pending ? [entry.pending] : [])).slice(0, 60);
    const failedAnalysis = pending.length > 0 ? await queueAnalysis(pending) : new Set<string>();
    return episodes.map((episode) => {
      const entry = byEpisode.get(episode.id);
      const pendingPath = entry?.pending?.path;
      return {
        ...episode,
        mediaInfo: entry?.media ?? null,
        fileSizeBytes: entry?.sizeBytes ?? null,
        mediaPending: !!pendingPath && !failedAnalysis.has(`analyze:${pendingPath}`),
      };
    });
  });

  app.patch("/library/:id/episodes", async (req) => {
    guard(req, "user");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ episodes: z.array(z.object({ season: z.number(), episode: z.number() })), monitored: z.boolean() }), req.body);
    await c.catalog.setEpisodeMonitoring(id, body.episodes, body.monitored);
    return { ok: true };
  });

  app.patch("/library/:id/episodes/:episodeId/mapping", async (req) => {
    guard(req, "user");
    const { id, episodeId } = req.params as { id: string; episodeId: string };
    const body = parse(z.object({ season: z.number(), episode: z.number(), absolute: z.number().optional() }), req.body);
    await c.catalog.overrideEpisodeMapping(id, episodeId, body);
    return { ok: true };
  });

  app.get("/wanted/missing", async (req) => {
    guard(req);
    return c.catalog.missing(Number((req.query as { limit?: string }).limit ?? 100));
  });

  app.get("/calendar", async (req) => {
    guard(req);
    const q = parse(
      z.object({
        from: z.coerce.number().optional(),
        to: z.coerce.number().optional(),
        kinds: z.string().optional(),
        monitored: z.enum(["true", "false"]).optional(),
      }),
      req.query,
    );
    const from = q.from ?? Date.now() - 7 * 86_400_000;
    const to = q.to ?? Date.now() + 30 * 86_400_000;
    const allowed = c.modules.libraryKindIds();
    const kinds = q.kinds
      ? q.kinds.split(",").filter((k): k is (typeof allowed)[number] => (allowed as readonly string[]).includes(k))
      : allowed;
    if (kinds.length === 0) return [];
    return c.catalog.calendar(from, to, { kinds, monitoredOnly: q.monitored === "true" });
  });

  // One-time / repeatable backfill for Radarr-style movie release windows.
  app.post("/library/backfill-release-dates", async (req) => {
    guard(req, "admin");
    const jobId = await c.jobs.enqueue("metadata.movie_release_dates", { payload: {}, category: "user" });
    return { jobId };
  });

  app.post("/library/backfill-details", async (req) => {
    guard(req, "admin");
    const jobId = await c.jobs.enqueue("metadata.backfill_details", { payload: {}, category: "user" });
    return { jobId };
  });

  app.post("/library/backfill-ratings", async (req) => {
    guard(req, "admin");
    const jobId = await c.jobs.enqueue("metadata.external_ratings", { payload: {}, category: "user" });
    return { jobId };
  });

  // Series broadcast times (TVMaze) make date-only episode air dates render at
  // the viewer's local time instead of without a time.
  app.post("/library/backfill-air-times", async (req) => {
    guard(req, "admin");
    const jobId = await c.jobs.enqueue("metadata.series_air_times", { payload: {}, category: "user" });
    return { jobId };
  });

  // Interactive search: evaluated results with full explanations. `scope`
  // selects whole-series packs, a season (packs + episodes), or one episode.
  app.get("/library/:id/search", async (req) => {
    guard(req);
    const q = parse(
      z.object({
        season: z.coerce.number().optional(),
        episode: z.coerce.number().optional(),
        scope: z.enum(["auto", "series", "season", "episode"]).optional(),
      }),
      req.query,
    );
    if (q.scope === "season" && q.season === undefined) return { error: "Season scope needs a season number" };
    if (q.scope === "episode" && (q.season === undefined || q.episode === undefined)) {
      return { error: "Episode scope needs a season and episode number" };
    }
    return c.search.searchForItem((req.params as { id: string }).id, {
      manual: true,
      season: q.season,
      episode: q.episode,
      scope: q.scope,
    });
  });

  app.post("/library/:id/search", async (req) => {
    guard(req, "user");
    const body = parse(
      z
        .object({
          season: z.number().optional(),
          episode: z.number().optional(),
          scope: z.enum(["auto", "series", "season", "episode"]).optional(),
        })
        .default({}),
      req.body ?? {},
    );
    if (body.scope === "season" && body.season === undefined) return { error: "Season scope needs a season number" };
    if (body.scope === "episode" && (body.season === undefined || body.episode === undefined)) {
      return { error: "Episode scope needs a season and episode number" };
    }
    const jobId = await c.jobs.enqueue("search.item", { payload: { itemId: (req.params as { id: string }).id, ...body }, category: "user" });
    return { jobId };
  });

  // Manually supplied .torrent / magnet / URL for an item. The user chose the
  // release, so indexer evaluation is skipped; routing, VPN gating, tracking and
  // import remain the normal pipeline.
  app.post("/library/:id/manual-torrent", async (req) => {
    guard(req, "user");
    const id = (req.params as { id: string }).id;
    const body = parse(
      z
        .object({
          title: z.string().max(500).optional(),
          torrentBase64: z.string().max(30_000_000).optional(),
          magnet: z.string().max(20_000).optional(),
          url: z.string().url().max(20_000).optional(),
          season: z.number().int().min(0).max(2000).optional(),
          episode: z.number().int().min(0).max(10_000).optional(),
        })
        .refine((b) => [b.torrentBase64, b.magnet, b.url].filter(Boolean).length === 1, {
          message: "Provide exactly one of a .torrent file, magnet link, or URL",
        }),
      req.body,
    );
    let source: { type: "file" | "magnet" | "url"; value: string | Uint8Array };
    if (body.torrentBase64) {
      const bytes = new Uint8Array(Buffer.from(body.torrentBase64, "base64"));
      if (bytes.byteLength === 0 || bytes.byteLength > 20 * 1024 * 1024) throw badRequest("Invalid .torrent size");
      if (bytes[0] !== 0x64) throw badRequest("That file is not a valid .torrent");
      source = { type: "file", value: bytes };
    } else if (body.magnet) {
      if (!/^magnet:\?/i.test(body.magnet)) throw badRequest("Invalid magnet link");
      source = { type: "magnet", value: body.magnet };
    } else {
      source = { type: "url", value: body.url! };
    }
    const item = await c.catalog.get(id).catch(() => null);
    if (!item) throw notFound("Library item");
    return c.acquisition.grabManualTorrent(id, {
      title: body.title?.trim() || item.title,
      source,
      season: body.season,
      episode: body.episode,
    });
  });

  // Manual import of an existing file/folder from the server filesystem.
  app.post("/library/:id/manual-import", async (req) => {
    guard(req, "user");
    const id = (req.params as { id: string }).id;
    const body = parse(
      z
        .object({
          path: z.string().min(1).max(4096).optional(),
          uploadToken: z.string().min(8).max(64).optional(),
          mode: z.enum(["hardlink", "copy", "move"]).default("hardlink"),
          season: z.number().int().min(0).max(2000).optional(),
          episode: z.number().int().min(0).max(10_000).optional(),
        })
        .refine((b) => [b.path, b.uploadToken].filter(Boolean).length === 1, {
          message: "Provide a server path or an upload token",
        }),
      req.body,
    );
    const item = await c.catalog.get(id).catch(() => null);
    if (!item) throw notFound("Library item");
    let source: string;
    let mode = body.mode;
    if (body.uploadToken) {
      if (!UPLOAD_TOKEN.test(body.uploadToken)) throw badRequest("Invalid upload token");
      source = uploadPath(body.uploadToken);
      // Uploaded files are a staging copy; move them into the library.
      mode = "move";
    } else {
      if (!isAbsolute(body.path!)) throw badRequest("Use an absolute path on the server");
      source = (await realpath(resolve(body.path!)).catch(() => null)) ?? "";
      if (!source) throw badRequest("That path does not exist on the server");
      try {
        assertReadablePath(source);
      } catch {
        throw badRequest("That path is restricted");
      }
    }
    const info = await stat(source).catch(() => null);
    if (!info) throw badRequest("That path does not exist on the server");
    if (info.isFile()) {
      const settings = await c.settings.load();
      if (!settings.scanning.videoExtensions.some((ext) => source.toLowerCase().endsWith(ext))) {
        throw badRequest("Only video files can be imported");
      }
    } else if (!info.isDirectory()) {
      throw badRequest("Path is not a file or folder");
    }
    const jobId = await c.jobs.enqueue("import.manual", {
      payload: {
        itemId: id,
        path: source,
        mode,
        season: body.season,
        episode: body.episode,
      },
      category: "user",
    });
    return { jobId, path: source };
  });

  // Bulk whole-item transcode for the library selection bar. Every selected
  // item uses its own profile; items without one (or without files) are skipped.
  app.post("/library/transcode", async (req) => {
    guard(req, "user");
    const body = parse(z.object({ ids: z.array(z.string().min(1)).max(10_000) }), req.body);
    const ids = [...new Set(body.ids)];
    const empty = { items: ids.length, queued: 0, alreadyQueued: 0, skippedNoProfile: 0, skippedNoFiles: 0, files: 0 };
    if (ids.length === 0) return empty;
    const settings = await c.settings.load();
    const videoExtensions = settings.scanning.videoExtensions;
    const chunks: string[][] = [];
    for (let i = 0; i < ids.length; i += 400) chunks.push(ids.slice(i, i + 400));
    const items: { id: string; title: string; transcode_profile_id: string | null }[] = [];
    const filesByItem = new Map<string, { id: string; path: string }[]>();
    for (const chunk of chunks) {
      const placeholders = chunk.map(() => "?").join(",");
      items.push(
        ...(await c.db.raw.all<{ id: string; title: string; transcode_profile_id: string | null }>(
          `SELECT id, title, transcode_profile_id FROM library_items WHERE id IN (${placeholders})`,
          chunk,
        )),
      );
      const fileRows = await c.db.raw.all<{ id: string; item_id: string; path: string }>(
        `SELECT id, item_id, path FROM media_files WHERE item_id IN (${placeholders}) AND status != 'missing'`,
        chunk,
      );
      for (const row of fileRows) {
        const list = filesByItem.get(row.item_id) ?? [];
        list.push({ id: row.id, path: row.path });
        filesByItem.set(row.item_id, list);
      }
    }
    let queued = 0;
    let alreadyQueued = 0;
    let skippedNoProfile = 0;
    let skippedNoFiles = 0;
    let files = 0;
    for (const item of items) {
      if (!item.transcode_profile_id) {
        skippedNoProfile += 1;
        continue;
      }
      const selected = (filesByItem.get(item.id) ?? []).filter((file) =>
        videoExtensions.some((ext) => file.path.toLowerCase().endsWith(ext.toLowerCase())),
      );
      if (selected.length === 0) {
        skippedNoFiles += 1;
        continue;
      }
      const jobId = await c.jobs.enqueue("transcode.item", {
        payload: { itemId: item.id, fileIds: selected.map((file) => file.id), scopeLabel: "all files" },
        category: "user",
      });
      if (jobId) {
        queued += 1;
        files += selected.length;
      } else {
        alreadyQueued += 1;
      }
    }
    if (queued > 0) {
      await c.db.raw.run(
        `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'library', ?, ?)`,
        [
          ulid(),
          Date.now(),
          "Transcode queued for selected items",
          `${queued} item${queued === 1 ? "" : "s"} · ${files} file${files === 1 ? "" : "s"} queued${
            skippedNoProfile ? ` · ${skippedNoProfile} without a profile skipped` : ""
          }${skippedNoFiles ? ` · ${skippedNoFiles} without files skipped` : ""}`,
        ],
      );
    }
    await c.auth.audit(req.auth!.userId, "library.bulk_transcode", `${ids.length} items`, {
      queued,
      alreadyQueued,
      skippedNoProfile,
      skippedNoFiles,
      files,
    });
    return { items: items.length, queued, alreadyQueued, skippedNoProfile, skippedNoFiles, files };
  });

  // Re-encode existing files for one item. `scope` selects the whole item
  // (movie/show), one season, or one episode. Each file is replaced only after
  // its transcode succeeds.
  app.post("/library/:id/transcode", async (req) => {
    guard(req, "user");
    const id = (req.params as { id: string }).id;
    const item = await c.catalog.get(id).catch(() => null);
    if (!item) throw notFound("Library item");
    const body = parse(
      z
        .object({
          scope: z.enum(["item", "season", "episode"]).default("item"),
          season: z.number().int().min(0).max(2000).optional(),
          episode: z.number().int().min(0).max(10_000).optional(),
        })
        .refine((value) => value.scope !== "season" || value.season !== undefined, { message: "Season scope needs a season number" })
        .refine((value) => value.scope !== "episode" || (value.season !== undefined && value.episode !== undefined), {
          message: "Episode scope needs a season and episode number",
        }),
      req.body ?? {},
    );
    if (body.scope !== "item" && item.kind === "movie") throw badRequest("Movies are transcoded as a whole item");
    const profile = await c.transcode.profileForItem(id);
    if (!profile) throw badRequest("Set a transcode profile on this item first");
    const settings = await c.settings.load();
    const rows = await c.db.raw.all<TranscodeScopeRecord>(
      `SELECT mf.id, mf.path, mf.parsed_release, mf.parsed_season, mf.parsed_episode,
              e.season_number AS ep_season, e.episode_number AS ep_episode
       FROM media_files mf LEFT JOIN episodes e ON e.id = mf.episode_id
       WHERE mf.item_id = ? AND mf.status != 'missing'`,
      [id],
    );
    const files = rows.filter(
      (row) =>
        settings.scanning.videoExtensions.some((ext) => row.path.toLowerCase().endsWith(ext.toLowerCase())) &&
        fileMatchesTranscodeScope(row, body.scope, body.season, body.episode),    );
    const scopeLabel = transcodeScopeLabel(body.scope, body.season, body.episode);
    if (files.length === 0) return { jobId: null, queued: false, files: 0, profile: profile.name, scope: scopeLabel };
    const jobId = await c.jobs.enqueue("transcode.item", {
      payload: { itemId: id, fileIds: files.map((file) => file.id), scopeLabel },
      category: "user",
    });
    await c.auth.audit(req.auth!.userId, "library.transcode", id, {
      files: files.length,
      jobId,
      profile: profile.name,
      scope: scopeLabel,
    });
    return { jobId, queued: jobId !== null, files: files.length, profile: profile.name, scope: scopeLabel };
  });

  // Purge embedded MKV title metadata from every file of one item. The job
  // edits headers with mkvpropedit and detaches hardlinked seeding copies first.
  app.post("/library/:id/purge-titles", async (req) => {
    guard(req, "user");
    const id = (req.params as { id: string }).id;
    const item = await c.catalog.get(id).catch(() => null);
    if (!item) throw notFound("Library item");
    const rows = await c.db.raw.all<{ path: string }>(
      `SELECT path FROM media_files WHERE item_id = ? AND status != 'missing' AND LOWER(path) LIKE '%.mkv'`,
      [id],
    );
    if (rows.length === 0) return { jobId: null, queued: false, files: 0 };
    const paths = rows.map((row) => row.path);
    const jobId = await c.jobs.enqueue("media.clean_titles", {
      payload: { itemId: id, paths, source: "manual" },
      category: "user",
    });
    await c.auth.audit(req.auth!.userId, "library.purge_titles", id, { files: paths.length, jobId });
    return { jobId, queued: jobId !== null, files: paths.length };
  });

  // Grab a specific release from an interactive search.
  app.post("/library/:id/grab", async (req) => {
    guard(req, "user");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ release: z.record(z.string(), z.unknown()) }), req.body);
    return c.acquisition.grabParsed(id, body.release as never, "manual");
  });

  app.get("/discover/search", async (req) => {
    guard(req);
    const q = parse(z.object({ query: z.string().min(1), kind: kindSchema }), req.query);
    assertKind(q.kind);
    const results = await c.metadata.search(q.query, q.kind, "user");
    // Mark titles already in the library so browsing/request surfaces do not
    // offer to add or request something the user already has.
    const tmdbIds = [...new Set(results.map((result) => result.ids.tmdb).filter((id): id is number => typeof id === "number"))];
    const tvdbIds = [...new Set(results.map((result) => result.ids.tvdb).filter((id): id is number => typeof id === "number"))];
    const owned = new Set<string>();
    const itemIds = new Map<string, string>();
    if (tmdbIds.length > 0 || tvdbIds.length > 0) {
      const clauses: string[] = [];
      const params: number[] = [];
      if (tmdbIds.length > 0) {
        clauses.push(`tmdb_id IN (${tmdbIds.map(() => "?").join(",")})`);
        params.push(...tmdbIds);
      }
      if (tvdbIds.length > 0) {
        clauses.push(`tvdb_id IN (${tvdbIds.map(() => "?").join(",")})`);
        params.push(...tvdbIds);
      }
      const rows = await c.db.raw.all<{ id: string; kind: string; tmdb_id: number | null; tvdb_id: number | null }>(
        `SELECT id, kind, tmdb_id, tvdb_id FROM library_items WHERE ${clauses.join(" OR ")}`,
        params,
      );
      for (const row of rows) {
        if (row.tmdb_id) {
          owned.add(`${row.kind}:${row.tmdb_id}`);
          itemIds.set(`${row.kind}:${row.tmdb_id}`, row.id);
        }
        if (row.tvdb_id) {
          owned.add(`${row.kind}:${row.tvdb_id}`);
          itemIds.set(`${row.kind}:${row.tvdb_id}`, row.id);
        }
      }
    }
    return results.map((result) => {
      const key = result.ids.tmdb
        ? `${result.kind}:${result.ids.tmdb}`
        : result.ids.tvdb
          ? `${result.kind}:${result.ids.tvdb}`
          : null;
      return key && owned.has(key)
        ? { ...result, inLibrary: true, libraryItemId: itemIds.get(key) ?? null }
        : { ...result, inLibrary: false };
    });
  });

  // Full metadata for a title the user has not added yet. Browsing surfaces
  // (Discover, recommendations, person credits) open this before offering any
  // add/request action.
  app.get("/discover/details", async (req) => {
    guard(req);
    const q = parse(
      z.object({
        kind: kindSchema,
        tmdbId: z.coerce.number().int().positive().optional(),
        tvdbId: z.coerce.number().int().positive().optional(),
        imdbId: z.string().min(1).optional(),
      }),
      req.query,
    );
    assertKind(q.kind);
    if (!q.tmdbId && !q.tvdbId && !q.imdbId) throw badRequest("A metadata id is required");
    const ids = { tmdb: q.tmdbId, tvdb: q.tvdbId, imdb: q.imdbId };
    const [item, credits, library] = await Promise.all([
      q.kind === "movie" ? c.metadata.getMovie(ids) : c.metadata.getSeries(ids),
      c.metadata.getCredits(ids, q.kind === "movie" ? "movie" : "series").catch(() => null),
      c.db.raw.get<{ id: string }>(
        `SELECT id FROM library_items
         WHERE (tmdb_id IS NOT NULL AND tmdb_id = ?) OR (tvdb_id IS NOT NULL AND tvdb_id = ?) OR (imdb_id IS NOT NULL AND imdb_id = ?)
         LIMIT 1`,
        [q.tmdbId ?? null, q.tvdbId ?? null, q.imdbId ?? null],
      ),
    ]);
    if (!item) throw notFound("Title");
    return { item, credits, inLibrary: !!library, libraryItemId: library?.id ?? null };
  });

  app.get("/discover/trending", async (req) => {
    guard(req);
    const q = parse(z.object({ kind: kindSchema.default("movie"), window: z.enum(["day", "week"]).default("week") }), req.query);
    assertKind(q.kind);
    return c.metadata.trending(q.kind, q.window);
  });

  app.get("/discover/people", async (req) => {
    guard(req);
    const q = parse(z.object({ query: z.string().optional(), page: z.coerce.number().int().min(1).max(100).default(1) }), req.query);
    const results = q.query?.trim()
      ? await c.metadata.searchPeople(q.query.trim(), q.page)
      : await c.metadata.popularPeople(q.page);
    return { results, page: q.page, hasMore: results.length >= 20 };
  });

  app.get("/discover/ignored", async (req) => {
    guard(req);
    return c.db.raw.all<{ tmdb_id: number; kind: string }>(
      `SELECT tmdb_id, kind FROM discover_ignored_titles WHERE user_id = ? ORDER BY created_at DESC`,
      [req.auth!.userId],
    ).then((rows) => rows.map((row) => ({ tmdbId: Number(row.tmdb_id), kind: row.kind })));
  });

  app.post("/discover/ignored", async (req) => {
    guard(req, "user");
    const body = parse(z.object({ tmdbId: z.number().int().positive(), kind: z.enum(["movie", "series", "anime"]) }), req.body);
    await c.db.raw.run(
      `INSERT INTO discover_ignored_titles (id, user_id, tmdb_id, kind, created_at) VALUES (?, ?, ?, ?, ?)
       ON CONFLICT(user_id, tmdb_id, kind) DO NOTHING`,
      [ulid(), req.auth!.userId, body.tmdbId, body.kind, Date.now()],
    );
    return { ok: true };
  });

  app.delete("/discover/ignored/:tmdbId", async (req) => {
    guard(req, "user");
    const tmdbId = Number((req.params as { tmdbId: string }).tmdbId);
    const kind = (req.query as { kind?: string }).kind;
    if (!Number.isFinite(tmdbId) || tmdbId <= 0) throw badRequest("Invalid TMDB id");
    if (kind) {
      await c.db.raw.run(`DELETE FROM discover_ignored_titles WHERE user_id = ? AND tmdb_id = ? AND kind = ?`, [req.auth!.userId, tmdbId, kind]);
    } else {
      await c.db.raw.run(`DELETE FROM discover_ignored_titles WHERE user_id = ? AND tmdb_id = ?`, [req.auth!.userId, tmdbId]);
    }
    return { ok: true };
  });

  app.get("/people/:id", async (req) => {
    guard(req);
    const id = Number((req.params as { id: string }).id);
    if (!Number.isFinite(id) || id <= 0) throw badRequest("Invalid person id");
    const person = await c.metadata.getPerson(id);
    if (!person) throw notFound("Person");
    const ids = [...new Set([...person.movies, ...person.shows].map((credit) => credit.tmdbId))];
    if (ids.length > 0) {
      const rows = await c.db.raw.all<{ id: string; kind: string; tmdb_id: number }>(
        `SELECT id, kind, tmdb_id FROM library_items WHERE tmdb_id IN (${ids.map(() => "?").join(",")})`,
        ids,
      );
      const owned = new Map(rows.map((row) => [Number(row.tmdb_id), row]));
      const annotate = (credit: PersonCredit) => {
        const row = owned.get(credit.tmdbId);
        return row ? { ...credit, inLibrary: true, libraryItemId: row.id, libraryKind: row.kind } : credit;
      };
      person.movies = person.movies.map(annotate);
      person.shows = person.shows.map(annotate);
    }
    return person;
  });

  app.get("/library/:id/credits", async (req) => {
    guard(req);
    const { id } = req.params as { id: string };
    const item = await c.catalog.get(id);
    if (!c.modules.kindEnabled(item.kind)) throw notFound("Library item");
    const credits = await c.metadata.getCredits(
      { tmdb: item.tmdbId ?? undefined, tvdb: item.tvdbId ?? undefined, imdb: item.imdbId ?? undefined },
      item.kind === "movie" ? "movie" : "series",
    );
    return credits ?? { cast: [], crew: [] };
  });

  app.get("/library/:id/recommendations", async (req) => {
    guard(req);
    const { id } = req.params as { id: string };
    const item = await c.catalog.get(id);
    if (!c.modules.kindEnabled(item.kind)) throw notFound("Library item");
    return c.metadata.recommendations(
      { tmdb: item.tmdbId ?? undefined, tvdb: item.tvdbId ?? undefined, imdb: item.imdbId ?? undefined },
      item.kind === "movie" ? "movie" : "series",
    );
  });
}
