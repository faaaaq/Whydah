import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { guard, parse } from "../http.js";

/** Library import: from disk, and from Sonarr/Radarr via their APIs. */
export async function importRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  app.post("/import/file", async (req) => {
    guard(req, "user");
    const body = parse(
      z.object({
        sourcePath: z.string().min(1),
        itemId: z.string(),
        episodeIds: z.array(z.string()).optional(),
        versionId: z.string().nullable().optional(),
        mode: z.enum(["hardlink", "copy", "move"]).default("hardlink"),
        removeSource: z.boolean().default(false),
        isUpgrade: z.boolean().default(false),
      }),
      req.body,
    );
    return c.importer.importFile(body);
  });

  app.post("/import/directory", async (req) => {
    guard(req, "user");
    const body = parse(
      z.object({
        contentPath: z.string().min(1),
        itemId: z.string(),
        episodeIds: z.array(z.string()).optional(),
        versionId: z.string().nullable().optional(),
        mode: z.enum(["hardlink", "copy", "move"]).default("hardlink"),
        removeSource: z.boolean().default(false),
      }),
      req.body,
    );
    const settings = await c.settings.load();
    return c.importer.importDirectory({ ...body, videoExtensions: settings.scanning.videoExtensions });
  });

  // Preview the destination path without touching the filesystem.
  app.post("/import/preview", async (req) => {
    guard(req, "readonly");
    const body = parse(z.object({ itemId: z.string(), episodeIds: z.array(z.string()).optional(), sourcePath: z.string() }), req.body);
    const item = await c.catalog.get(body.itemId);
    const naming = await c.importer.namingConfigFor(item.rootFolderId);
    const { parseReleaseName, planMoviePath, planEpisodePath } = await import("@whydah/core");
    const parsed = parseReleaseName(body.sourcePath);
    if (item.kind === "movie") {
      return planMoviePath({ title: item.title, year: item.year, imdbId: item.imdbId, tmdbId: item.tmdbId, release: parsed }, naming);
    }
    const episodes = body.episodeIds?.length ? await c.catalog.episodes(item.id) : [];
    const chosen = episodes.filter((e) => body.episodeIds!.includes(e.id));
    return planEpisodePath(
      {
        title: item.title,
        year: item.year,
        tvdbId: item.tvdbId,
        season: chosen[0]?.seasonNumber ?? parsed.season ?? 0,
        episode: chosen[0]?.episodeNumber ?? parsed.episodes[0] ?? 0,
        episodeTitle: chosen[0]?.title ?? null,
        absolute: chosen[0]?.absoluteNumber ?? parsed.absoluteEpisodes[0] ?? null,
        release: parsed,
      },
      naming,
    );
  });

  app.get("/import/naming/preview", async (req) => {
    guard(req);
    const { previewNaming } = await import("@whydah/core");
    const naming = await c.importer.namingConfigFor(null);
    return { movie: previewNaming(naming, "movie"), episode: previewNaming(naming, "episode") };
  });

  // ── Sonarr / Radarr migration (preview then commit) ────────────────────
  app.post("/import/sonarr/preview", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ url: z.string().url(), apiKey: z.string().min(1) }), req.body);
    const { httpRequest } = await import("@whydah/core");
    const series = await httpRequest<{ title: string; tvdbId: number; imdbId?: string; year?: number; monitored?: boolean; rootFolderPath: string; qualityProfileId: number; seasons?: { seasonNumber: number; monitored: boolean }[] }[]>(
      `${body.url.replace(/\/$/, "")}/api/v3/series`,
      { headers: { "x-api-key": body.apiKey }, timeoutMs: 30_000 },
    );
    const profiles = await httpRequest<{ id: number; name: string }[]>(`${body.url.replace(/\/$/, "")}/api/v3/qualityprofile`, {
      headers: { "x-api-key": body.apiKey },
      timeoutMs: 30_000,
    });
    const existing = await c.catalog.list({ kind: "series", limit: 5000 });
    const existingTvdb = new Set(existing.items.map((i) => i.tvdbId));
    return {
      profiles: profiles.data,
      total: series.data.length,
      alreadyPresent: series.data.filter((s) => existingTvdb.has(s.tvdbId)).length,
      items: series.data.slice(0, 500).map((s) => ({
        title: s.title,
        tvdbId: s.tvdbId,
        year: s.year,
        monitored: s.monitored,
        rootFolderPath: s.rootFolderPath,
        qualityProfile: profiles.data.find((p) => p.id === s.qualityProfileId)?.name ?? String(s.qualityProfileId),
        monitoredSeasons: (s.seasons ?? []).filter((x) => x.monitored).map((x) => x.seasonNumber),
        alreadyPresent: existingTvdb.has(s.tvdbId),
      })),
    };
  });

  app.post("/import/sonarr/commit", async (req) => {
    guard(req, "admin");
    const body = parse(
      z.object({
        url: z.string().url(),
        apiKey: z.string().min(1),
        rootFolderId: z.string(),
        qualityProfileId: z.string(),
        includeMonitored: z.boolean().default(true),
        seasonMonitoring: z.enum(["preserve", "all", "none"]).default("preserve"),
      }),
      req.body,
    );
    const { httpRequest } = await import("@whydah/core");
    const series = await httpRequest<{ title: string; tvdbId: number; year?: number; monitored?: boolean; seasons?: { seasonNumber: number; monitored: boolean }[] }[]>(
      `${body.url.replace(/\/$/, "")}/api/v3/series`,
      { headers: { "x-api-key": body.apiKey }, timeoutMs: 60_000 },
    );
    const existing = await c.catalog.list({ kind: "series", limit: 5000 });
    const existingTvdb = new Set(existing.items.map((i) => i.tvdbId));
    const imported: string[] = [];
    const skipped: string[] = [];
    for (const s of series.data) {
      if (existingTvdb.has(s.tvdbId)) {
        skipped.push(s.title);
        continue;
      }
      if (!s.monitored && !body.includeMonitored) {
        skipped.push(s.title);
        continue;
      }
      const meta = await c.metadata.getSeries({ tvdb: s.tvdbId }, "import").catch(() => null);
      if (!meta) {
        skipped.push(`${s.title} (metadata unavailable)`);
        continue;
      }
      try {
        const { item } = await c.catalog.add({
          kind: "series",
          metadata: meta,
          rootFolderId: body.rootFolderId,
          qualityProfileId: body.qualityProfileId,
          monitored: s.monitored ?? true,
        });
        // Preserve Sonarr's per-season monitoring unless overridden.
        if (body.seasonMonitoring === "preserve") {
          for (const season of s.seasons ?? []) {
            await c.catalog.setSeasonMonitoring(item.id, season.seasonNumber, season.monitored);
          }
        }
        imported.push(s.title);
      } catch (err) {
        skipped.push(`${s.title} (${(err as Error).message})`);
      }
    }
    await c.auth.audit(req.auth!.userId, "import.sonarr", `${imported.length} series`);
    return { imported, skipped };
  });

  app.post("/import/radarr/preview", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ url: z.string().url(), apiKey: z.string().min(1) }), req.body);
    const { httpRequest } = await import("@whydah/core");
    const movies = await httpRequest<{ title: string; tmdbId: number; year?: number; monitored?: boolean; hasFile?: boolean; qualityProfileId?: number }[]>(
      `${body.url.replace(/\/$/, "")}/api/v3/movie`,
      { headers: { "x-api-key": body.apiKey }, timeoutMs: 60_000 },
    );
    const existing = await c.catalog.list({ kind: "movie", limit: 10000 });
    const existingTmdb = new Set(existing.items.map((i) => i.tmdbId));
    return {
      total: movies.data.length,
      alreadyPresent: movies.data.filter((m) => existingTmdb.has(m.tmdbId)).length,
      items: movies.data.slice(0, 500).map((m) => ({ ...m, alreadyPresent: existingTmdb.has(m.tmdbId) })),
    };
  });

  app.post("/import/radarr/commit", async (req) => {
    guard(req, "admin");
    const body = parse(
      z.object({ url: z.string().url(), apiKey: z.string().min(1), rootFolderId: z.string(), qualityProfileId: z.string(), includeMonitored: z.boolean().default(true) }),
      req.body,
    );
    const { httpRequest } = await import("@whydah/core");
    const movies = await httpRequest<{ title: string; tmdbId: number; year?: number; monitored?: boolean }[]>(
      `${body.url.replace(/\/$/, "")}/api/v3/movie`,
      { headers: { "x-api-key": body.apiKey }, timeoutMs: 60_000 },
    );
    const existing = await c.catalog.list({ kind: "movie", limit: 10000 });
    const existingTmdb = new Set(existing.items.map((i) => i.tmdbId));
    const imported: string[] = [];
    const skipped: string[] = [];
    for (const m of movies.data) {
      if (existingTmdb.has(m.tmdbId) || (!m.monitored && !body.includeMonitored)) {
        skipped.push(m.title);
        continue;
      }
      const meta = await c.metadata.getMovie({ tmdb: m.tmdbId }, "import").catch(() => null);
      if (!meta) {
        skipped.push(`${m.title} (metadata unavailable)`);
        continue;
      }
      try {
        await c.catalog.add({ kind: "movie", metadata: meta, rootFolderId: body.rootFolderId, qualityProfileId: body.qualityProfileId, monitored: m.monitored ?? true });
        imported.push(m.title);
      } catch (err) {
        skipped.push(`${m.title} (${(err as Error).message})`);
      }
    }
    await c.auth.audit(req.auth!.userId, "import.radarr", `${imported.length} movies`);
    return { imported, skipped };
  });

  app.get("/import/history", async (req) => {
    guard(req);
    return c.db.raw.all(
      `SELECT fh.*, mf.item_id FROM file_history fh LEFT JOIN media_files mf ON mf.id = fh.media_file_id ORDER BY fh.at DESC LIMIT 200`,
    );
  });
}

