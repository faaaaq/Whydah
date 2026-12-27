import { createReadStream, createWriteStream } from "node:fs";
import { mkdir, rename, rm, stat, unlink } from "node:fs/promises";
import { basename, dirname, extname, join } from "node:path";
import { Transform } from "node:stream";
import { pipeline } from "node:stream/promises";
import type { FastifyInstance, FastifyReply, FastifyRequest } from "fastify";
import { z } from "zod";
import { badRequest, MediaMonkeyImporter, notFound, profileContentType, profileFileExtension, unauthorized, ulid } from "@whydah/core";
import { guard, parse, SESSION_COOKIE } from "../http.js";
import { createMusicStreamToken } from "../stream-token.js";
import { dispatchMethod } from "./dispatch.js";

const pageQuery = z.object({
  page: z.coerce.number().int().min(1).default(1),
  limit: z.coerce.number().int().min(1).max(500).default(100),
});

const MMDB_TOKEN = /^[a-zA-Z0-9_-]{8,80}$/;
const MMDB_CHUNK_BYTES = 32 * 1024 * 1024;
const MMDB_MAX_BYTES = 512 * 1024 * 1024;
const MMDB_MAX_CHUNKS = 256;

function mmdbTempPath(configDir: string, token: string): string {
  return join(configDir, "tmp", "media-monkey", `${token}.db`);
}

async function sendAudio(
  req: FastifyRequest,
  reply: FastifyReply,
  info: { absolutePath: string; contentType: string; sizeBytes: number },
): Promise<FastifyReply> {
  reply.header("accept-ranges", "bytes");
  reply.header("content-type", info.contentType);
  reply.header("cache-control", "private, max-age=3600");
  // Avoid global compression buffering audio streams / breaking range lengths.
  reply.header("content-encoding", "identity");
  const range = req.headers.range;
  if (range) {
    const match = /^bytes=(\d*)-(\d*)$/.exec(range.trim());
    if (!match) {
      return reply.status(416).header("content-range", `bytes */${info.sizeBytes}`).send();
    }
    let start: number;
    let end: number;
    if (match[1] === "") {
      const suffix = Number(match[2]);
      if (!Number.isFinite(suffix) || suffix <= 0) {
        return reply.status(416).header("content-range", `bytes */${info.sizeBytes}`).send();
      }
      start = Math.max(0, info.sizeBytes - suffix);
      end = info.sizeBytes - 1;
    } else {
      start = Number(match[1]);
      end = match[2] === "" ? info.sizeBytes - 1 : Math.min(Number(match[2]), info.sizeBytes - 1);
    }
    if (!Number.isFinite(start) || !Number.isFinite(end) || start > end || start >= info.sizeBytes) {
      return reply.status(416).header("content-range", `bytes */${info.sizeBytes}`).send();
    }
    reply
      .status(206)
      .header("content-range", `bytes ${start}-${end}/${info.sizeBytes}`)
      .header("content-length", String(end - start + 1));
    return reply.send(createReadStream(info.absolutePath, { start, end }));
  }
  reply.header("content-length", String(info.sizeBytes));
  return reply.send(createReadStream(info.absolutePath));
}

export async function musicRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  // The whole API surface disappears when the module is disabled.
  app.addHook("preHandler", async () => {
    if (!c.modules.isEnabled("music")) throw notFound("Music module is disabled");
  });

  // ── Roots ────────────────────────────────────────────────────────────────
  app.get("/music/roots", async (req) => {
    guard(req, "readonly");
    return { roots: await c.music.ensureMusicRoots() };
  });

  app.post("/music/roots", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ path: z.string().min(1).max(1024) }), req.body ?? {});
    const path = body.path.trim();
    if (!path || (!path.startsWith("/") && !/^[A-Za-z]:[\\/]/.test(path))) {
      throw badRequest("Enter an absolute music folder path.");
    }
    const existing = await c.db.raw.get<{ id: string }>(`SELECT id FROM root_folders WHERE category = 'music' AND path = ?`, [path]);
    if (existing) return { id: existing.id, path };
    const id = ulid();
    await c.db.raw.run(`INSERT INTO root_folders (id, path, category, naming_preset) VALUES (?, ?, 'music', 'music')`, [id, path]);
    return { id, path };
  });

  // ── MusicBrainz metadata search ──────────────────────────────────────────
  app.get("/music/metadata/artists", async (req) => {
    guard(req, "admin");
    const query = parse(z.object({ query: z.string().min(1).max(200), page: z.coerce.number().int().min(1).default(1) }), req.query ?? {});
    return c.music.searchArtists(query.query, query.page);
  });

  app.get("/music/metadata/albums", async (req) => {
    guard(req, "admin");
    const query = parse(z.object({ query: z.string().min(1).max(200), limit: z.coerce.number().int().min(1).max(25).default(10) }), req.query ?? {});
    return { albums: await c.music.searchMusicBrainzAlbums(query.query, query.limit) };
  });

  // ── Artists ──────────────────────────────────────────────────────────────
  app.get("/music/artists", async (req) => {
    guard(req, "readonly");
    const query = parse(z.object({ query: z.string().optional(), page: z.coerce.number().int().min(1).default(1), limit: z.coerce.number().int().min(1).max(500).default(48) }), req.query ?? {});
    return c.music.catalog.listArtists(query);
  });

  app.post("/music/artists", async (req, reply) => {
    guard(req, "admin");
    const body = parse(z.object({ musicbrainzId: z.string().min(1).max(64), monitored: z.boolean().optional() }), req.body ?? {});
    const result = await c.music.addArtistFromMusicBrainz(body.musicbrainzId, { monitored: body.monitored });
    return reply.status(result.created ? 201 : 200).send(result);
  });

  app.get("/music/artists/:id", async (req) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const artist = await c.music.catalog.getArtist(id);
    if (!artist) throw notFound("Artist not found");
    return { artist };
  });

  app.delete("/music/artists/:id", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    return c.music.catalog.deleteArtist(id);
  });

  app.get("/music/artists/:id/tracks", async (req) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const query = parse(pageQuery, req.query ?? {});
    return c.music.catalog.listTracks({ artistId: id, ...query });
  });

  app.get("/music/artists/:id/top-tracks", async (req) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const query = parse(z.object({ limit: z.coerce.number().int().min(1).max(100).default(50) }), req.query ?? {});
    return c.music.artistDiscovery.topTracks(id, query.limit);
  });

  app.get("/music/artists/:id/image", async (req, reply) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const bytes = await c.music.artwork.getArtistImage(id);
    if (!bytes) throw notFound("Artist image not available");
    reply.header("content-type", detectImageType(bytes));
    reply.header("cache-control", "private, max-age=86400");
    return reply.send(bytes);
  });

  app.get("/music/artists/:id/discography", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    return { albums: await c.music.listAlbumsFromArtistDiscography(id) };
  });

  app.post("/music/artists/:id/albums", async (req, reply) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ musicbrainzId: z.string().min(1).max(64), monitored: z.boolean().optional() }), req.body ?? {});
    const result = await c.music.loadAlbumFromMusicBrainz(id, body.musicbrainzId, { monitored: body.monitored });
    return reply.status(result.created ? 201 : 200).send(result);
  });

  app.post("/music/artists/:id/refresh", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    return c.music.refreshArtistMetadata(id);
  });

  app.post("/music/albums/:id/refresh", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    return c.music.refreshAlbumMetadata(id);
  });

  app.get("/music/aliases", async (req) => {
    guard(req, "admin");
    return c.music.listAliases();
  });

  app.post("/music/aliases", async (req, reply) => {
    guard(req, "admin");
    const body = parse(z.object({ groupKey: z.string().min(1).max(100), name: z.string().min(1).max(200) }), req.body ?? {});
    const alias = await c.music.addAlias(body.groupKey, body.name);
    return reply.status(201).send({ alias });
  });

  app.delete("/music/aliases/:id", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    return c.music.deleteAlias(id);
  });

  // ── Albums ───────────────────────────────────────────────────────────────
  app.get("/music/albums", async (req) => {
    guard(req, "readonly");
    const query = parse(
      z.object({
        query: z.string().optional(),
        artistId: z.string().optional(),
        page: z.coerce.number().int().min(1).default(1),
        limit: z.coerce.number().int().min(1).max(500).default(48),
        sort: z.enum(["title", "artist", "newest"]).optional(),
      }),
      req.query ?? {},
    );
    return c.music.catalog.listAlbums(query);
  });

  app.get("/music/albums/:id", async (req) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const album = await c.music.catalog.getAlbum(id);
    if (!album) throw notFound("Album not found");
    return album;
  });

  app.delete("/music/albums/:id", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    return c.music.catalog.deleteAlbum(id);
  });

  app.get("/music/albums/:id/cover", async (req, reply) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const bytes = await c.music.artwork.getAlbumCover(id);
    if (!bytes) throw notFound("Cover art not available");
    reply.header("content-type", detectImageType(bytes));
    reply.header("cache-control", "private, max-age=86400");
    return reply.send(bytes);
  });

  // ── Tracks & files ───────────────────────────────────────────────────────
  app.get("/music/tracks", async (req) => {
    guard(req, "readonly");
    const query = parse(
      z.object({
        query: z.string().optional(),
        artistId: z.string().optional(),
        albumId: z.string().optional(),
        registered: z.coerce.boolean().optional(),
        sort: z.enum(["title", "artist", "album"]).optional(),
        page: z.coerce.number().int().min(1).default(1),
        limit: z.coerce.number().int().min(1).max(500).default(100),
      }),
      req.query ?? {},
    );
    return c.music.catalog.listTracks({ ...query, registeredOnly: query.registered });
  });

  app.get("/music/player/tracks", async (req) => {
    guard(req, "readonly");
    return c.music.catalog.playableTracks();
  });

  app.get("/music/files", async (req) => {
    guard(req, "readonly");
    const query = parse(
      z.object({
        query: z.string().optional(),
        page: z.coerce.number().int().min(1).default(1),
        limit: z.coerce.number().int().min(1).max(500).default(100),
      }),
      req.query ?? {},
    );
    return c.music.library.listFiles(query);
  });

  app.patch("/music/tracks/:id/rating", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ rating: z.number().int().min(0).max(100).multipleOf(10) }), req.body ?? {});
    return c.music.catalog.setTrackRating(id, body.rating);
  });

  // ── MediaMonkey import ───────────────────────────────────────────────────
  app.put("/music/import/media-monkey/chunks/:token", { bodyLimit: MMDB_CHUNK_BYTES }, async (req) => {
    guard(req, "admin");
    const token = (req.params as { token: string }).token;
    if (!MMDB_TOKEN.test(token)) throw badRequest("Invalid MediaMonkey upload token");
    const query = parse(
      z.object({
        index: z.coerce.number().int().min(0),
        total: z.coerce.number().int().min(1).max(MMDB_MAX_CHUNKS),
      }),
      req.query ?? {},
    );
    if (query.index >= query.total) throw badRequest("Invalid MediaMonkey upload chunk index");
    const dest = mmdbTempPath(c.music.configDir, token);
    const partial = `${dest}.part`;
    await mkdir(dirname(dest), { recursive: true });
    if (query.index === 0) {
      await rm(partial, { force: true }).catch(() => undefined);
    } else {
      const existing = await stat(partial).catch(() => null);
      if (!existing?.isFile()) throw badRequest("MediaMonkey upload chunk is out of order; restart the upload");
    }
    const body = req.body as NodeJS.ReadableStream | undefined;
    if (!body || typeof (body as { pipe?: unknown }).pipe !== "function") throw badRequest("Upload body is missing");
    let bytes = 0;
    const counter = new Transform({
      transform(chunk: Buffer, _encoding, callback) {
        bytes += chunk.length;
        if (bytes > MMDB_CHUNK_BYTES) callback(badRequest("MediaMonkey upload chunk is too large"));
        else callback(null, chunk);
      },
    });
    try {
      await pipeline(body, counter, createWriteStream(partial, { flags: query.index === 0 ? "w" : "a" }));
      const size = (await stat(partial)).size;
      if (size > MMDB_MAX_BYTES) throw badRequest("MediaMonkey database exceeds the 512 MB limit");
      if (query.index === query.total - 1) {
        await rename(partial, dest);
        return { ok: true, size, complete: true };
      }
      return { ok: true, size, complete: false };
    } catch (error) {
      await unlink(partial).catch(() => undefined);
      throw error;
    }
  });

  app.delete("/music/import/media-monkey/chunks/:token", async (req) => {
    guard(req, "admin");
    const token = (req.params as { token: string }).token;
    if (!MMDB_TOKEN.test(token)) throw badRequest("Invalid MediaMonkey upload token");
    const dest = mmdbTempPath(c.music.configDir, token);
    await rm(`${dest}.part`, { force: true }).catch(() => undefined);
    await rm(dest, { force: true }).catch(() => undefined);
    return { ok: true };
  });

  app.post("/music/import/media-monkey", async (req) => {
    guard(req, "admin");
    const body = parse(
      z.object({
        uploadId: z.string().regex(MMDB_TOKEN),
        importRatings: z.boolean().default(true),
        importPlaylists: z.boolean().default(true),
      }),
      req.body ?? {},
    );
    const file = mmdbTempPath(c.music.configDir, body.uploadId);
    const info = await stat(file).catch(() => null);
    if (!info?.isFile() || info.size === 0) throw badRequest("Upload a MediaMonkey MM.db database first");
    try {
      return await new MediaMonkeyImporter({ db: c.db }).importDatabase(file, {
        importRatings: body.importRatings,
        importPlaylists: body.importPlaylists,
      });
    } finally {
      await rm(file, { force: true }).catch(() => undefined);
    }
  });

  app.get("/music/stream-token", async (req) => {
    guard(req, "readonly");
    const sessionToken = req.cookies[SESSION_COOKIE] ?? (req.headers["x-whydah-session"] as string | undefined);
    if (!sessionToken) throw unauthorized("Sign in to authorize music playback");
    return createMusicStreamToken(c.secrets, sessionToken);
  });

  app.get("/music/files/:id/stream", async (req, reply) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const query = parse(
      z.object({
        format: z.string().max(20).optional(),
        maxBitRate: z.coerce.number().int().min(1).max(320).optional(),
        timeOffset: z.coerce.number().min(0).max(86400).optional(),
        compat: z.string().max(10).optional(),
        stream_id: z.string().max(64).optional(),
      }),
      req.query ?? {},
    );
    const info = await c.music.streamInfo(id);
    const prefs = await c.music.preferences();
    const plan = await c.music.streaming.open(
      {
        fileId: info.file.id,
        fileSha256: info.file.sha256,
        absolutePath: info.absolutePath,
        format: info.file.format || extname(info.absolutePath).slice(1),
        bitrateKbps: info.file.bitrate,
        durationMs: info.file.durationMs,
      },
      { format: query.format, maxBitRate: query.maxBitRate, timeOffset: query.timeOffset, compat: query.compat },
      { streamingQuality: prefs.streamingQuality, cacheLimitMb: prefs.cacheLimitMb },
    );
    reply.header("x-whydah-requested-format", query.format ?? "source");
    reply.header("x-whydah-delivered-format", `${plan.codec}${plan.bitrateKbps ? `-${plan.bitrateKbps}` : ""}`);
    reply.header("x-whydah-playback-path", plan.mode);
    if (plan.filePath) {
      return sendAudio(req, reply, {
        absolutePath: plan.filePath,
        contentType: plan.contentType,
        sizeBytes: (await stat(plan.filePath)).size,
      });
    }
    if (!plan.stream) throw new Error("Playback plan produced no stream");
    const stream = plan.stream;
    reply.raw.on("close", () => plan.release?.());
    stream.on("close", () => plan.release?.());
    stream.on("error", () => plan.release?.());
    reply.header("content-type", plan.contentType);
    reply.header("cache-control", "no-store");
    reply.header("accept-ranges", "none");
    reply.header("content-encoding", "identity");
    reply.status(200);
    return reply.send(stream);
  });

  app.get("/music/files/:id/export", async (req, reply) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const query = parse(z.object({ profile: z.string().max(80).optional() }), req.query ?? {});
    const info = await c.music.streamInfo(id);
    const prefs = await c.music.preferences();
    const profile = await c.music.profiles.resolve(query.profile, prefs.downloadProfile);
    const originalName = `${baseName(info.absolutePath)}`;
    if (profile.codec === "original") {
      reply.header("content-disposition", `attachment; filename="${originalName}"`);
      return sendAudio(req, reply, { absolutePath: info.absolutePath, contentType: info.contentType, sizeBytes: info.sizeBytes });
    }
    const tempDir = join(c.music.configDir, "tmp");
    await mkdir(tempDir, { recursive: true });
    const ext = profileFileExtension(profile);
    const tempPath = join(tempDir, `export-${id}-${Date.now()}${ext}`);
    await c.music.streaming.convertToFile(info.absolutePath, tempPath, profile);
    const size = (await stat(tempPath)).size;
    const filename = `${basename(info.absolutePath, extname(info.absolutePath))} [${profile.name}]${ext}`.replace(/"/g, "");
    reply.raw.on("close", () => { void unlink(tempPath).catch(() => undefined); });
    reply.header("content-disposition", `attachment; filename="${filename}"`);
    return sendAudio(req, reply, { absolutePath: tempPath, contentType: profileContentType(profile), sizeBytes: size });
  });

  // ── Delivery: profiles, conversions, cache, playlists ────────────────────
  app.get("/music/profiles", async (req) => {
    guard(req, "readonly");
    return { profiles: await c.music.profiles.list() };
  });

  app.post("/music/profiles", async (req, reply) => {
    guard(req, "admin");
    const body = parse(
      z.object({
        name: z.string().min(1).max(100),
        codec: z.enum(["original", "flac", "mp3", "aac", "opus"]),
        bitrateKbps: z.number().int().min(1).max(320).optional(),
        compressionLevel: z.number().int().min(0).max(8).optional(),
        vbr: z.boolean().optional(),
        requireLossless: z.boolean().optional(),
        keepOriginal: z.boolean().optional(),
      }),
      req.body ?? {},
    );
    const profile = await c.music.profiles.create(body);
    return reply.status(201).send({ profile });
  });

  app.put("/music/profiles/:key", async (req) => {
    guard(req, "admin");
    const { key } = req.params as { key: string };
    const existing = await c.music.profiles.find(key);
    if (!existing || existing.builtin) throw notFound("Custom music profile");
    const body = parse(
      z.object({
        name: z.string().min(1).max(100),
        codec: z.enum(["original", "flac", "mp3", "aac", "opus"]),
        bitrateKbps: z.number().int().min(1).max(320).optional(),
        compressionLevel: z.number().int().min(0).max(8).optional(),
        vbr: z.boolean().optional(),
        requireLossless: z.boolean().optional(),
        keepOriginal: z.boolean().optional(),
      }),
      req.body ?? {},
    );
    const profile = await c.music.profiles.create({ ...body, id: existing.id });
    return { profile };
  });

  app.delete("/music/profiles/:key", async (req) => {
    guard(req, "admin");
    const { key } = req.params as { key: string };
    const result = (await dispatchMethod<{ deleted: boolean; id: string | null }>(c.music.profiles, "remove", key)) ?? { deleted: false, id: null };
    if (result.deleted) {
      const prefs = await c.music.preferences();
      if (prefs.downloadProfile === key) await c.music.updatePreferences({ downloadProfile: "original" });
      await c.db.raw.run(`UPDATE music_albums SET download_profile = NULL WHERE download_profile = ?`, [key]);
    }
    return result;
  });

  app.get("/music/conversions", async (req) => {
    guard(req, "readonly");
    const query = parse(pageQuery, req.query ?? {});
    return c.music.conversions.listJobs(query.page, query.limit);
  });

  app.post("/music/conversions", async (req, reply) => {
    guard(req, "admin");
    const body = parse(z.object({ fileId: z.string().min(1), profile: z.string().min(1), kind: z.enum(["library", "download", "export"]).optional() }), req.body ?? {});
    const result = await c.music.conversions.enqueue(body.fileId, body.profile, body.kind ?? "library");
    await c.jobs.enqueue("music.convert", { payload: {}, category: "user" });
    return reply.status(202).send(result);
  });

  app.post("/music/conversions/:id/cancel", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    return { job: await c.music.conversions.cancel(id) };
  });

  app.post("/music/conversions/:id/retry", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const job = await c.music.conversions.retry(id);
    await c.jobs.enqueue("music.convert", { payload: {}, category: "user" });
    return { job };
  });

  app.post("/music/optimize/preview", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ profile: z.string().min(1), fileIds: z.array(z.string()).max(500).optional(), all: z.boolean().optional() }), req.body ?? {});
    return c.music.conversions.optimizePreview({ profileKey: body.profile, fileIds: body.fileIds, all: body.all });
  });

  app.post("/music/optimize/apply", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ profile: z.string().min(1), fileIds: z.array(z.string()).max(500).optional(), all: z.boolean().optional() }), req.body ?? {});
    const result = await c.music.conversions.optimizeApply({ profileKey: body.profile, fileIds: body.fileIds, all: body.all });
    if (result.queued > 0) await c.jobs.enqueue("music.convert", { payload: {}, category: "user" });
    return result;
  });

  app.get("/music/cache", async (req) => {
    guard(req, "admin");
    const prefs = await c.music.preferences();
    return c.music.streamCache.stats(prefs.cacheLimitMb);
  });

  app.delete("/music/cache", async (req) => {
    guard(req, "admin");
    await c.music.streamCache.clear();
    return { ok: true };
  });

  app.get("/music/playlists", async (req) => {
    guard(req, "readonly");
    return c.music.playlists.list();
  });

  app.post("/music/playlists", async (req, reply) => {
    guard(req, "admin");
    const body = parse(z.object({ name: z.string().min(1).max(100), trackId: z.string().optional() }), req.body ?? {});
    const playlist = await c.music.playlists.create(body);
    return reply.status(201).send({ playlist });
  });

  app.get("/music/playlists/:id", async (req) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const playlist = await c.music.playlists.get(id);
    if (!playlist) throw notFound("Playlist");
    return { playlist };
  });

  app.put("/music/playlists/:id", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ name: z.string().min(1).max(100), revision: z.number().int().min(1) }), req.body ?? {});
    return { playlist: await c.music.playlists.rename(id, body.name, body.revision) };
  });

  app.delete("/music/playlists/:id", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ revision: z.number().int().min(1) }), req.body ?? {});
    await c.music.playlists.delete(id, body.revision);
    return { ok: true };
  });

  app.post("/music/playlists/:id/tracks", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ trackId: z.string().min(1), revision: z.number().int().min(1) }), req.body ?? {});
    return { playlist: await c.music.playlists.addTrack(id, body.trackId, body.revision) };
  });

  app.delete("/music/playlists/:id/tracks", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ trackId: z.string().min(1), revision: z.number().int().min(1) }), req.body ?? {});
    return { playlist: await c.music.playlists.removeTrack(id, body.trackId, body.revision) };
  });

  app.put("/music/playlists/:id/tracks", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ trackIds: z.array(z.string()).max(10_000), revision: z.number().int().min(1) }), req.body ?? {});
    return { playlist: await c.music.playlists.reorder(id, body.trackIds, body.revision) };
  });

  app.get("/music/files/:id/stream-info", async (req) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const info = await c.music.streamInfo(id);
    return {
      fileId: info.file.id,
      format: info.file.format,
      codec: info.file.format,
      bitrate: info.file.bitrate,
      sizeBytes: info.sizeBytes,
      durationMs: info.file.durationMs,
      mode: "direct",
      rangeSeekable: true,
    };
  });

  app.delete("/music/files/:id", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    return c.music.deleteFile(id);
  });

  // ── Preferences ──────────────────────────────────────────────────────────
  app.get("/music/preferences", async (req) => {
    guard(req, "readonly");
    return { preferences: await c.music.preferences() };
  });

  app.put("/music/preferences", async (req) => {
    guard(req, "admin");
    const body = parse(
      z.object({
        allowLossless: z.boolean().optional(),
        minBitrate: z.number().int().min(0).max(320).optional(),
        preferredFormats: z.array(z.string()).optional(),
        downloadProfile: z.string().optional(),
        streamingQuality: z.enum(["auto", "data-saver", "balanced", "high", "premium", "original"]).optional(),
        originalRetention: z.enum(["keep", "delete", "ask"]).optional(),
        fallbackPolicy: z.enum(["best", "skip", "approve"]).optional(),
        transcodingEnabled: z.boolean().optional(),
        cacheLimitMb: z.number().int().min(64).max(4096).optional(),
        maxConversions: z.number().int().min(1).max(4).optional(),
        downloadSource: z.enum(["automatic", "tidal", "youtube"]).optional(),
        tidalQuality: z.enum(["LOW", "HIGH", "LOSSLESS", "HI_RES_LOSSLESS"]).optional(),
        defaultRoot: z.string().optional(),
        scheduleEnabled: z.boolean().optional(),
        scheduleIntervalHours: z.number().int().min(1).max(168).optional(),
        scheduleMode: z.enum(["search", "download"]).optional(),
        monitorEnabled: z.boolean().optional(),
        monitorIntervalHours: z.number().int().min(1).max(168).optional(),
      }).strict(),
      req.body ?? {},
    );
    const updated = await c.music.updatePreferences(body);
    if (body.tidalQuality) await c.music.acquisition.setTidalQuality(body.tidalQuality).catch(() => undefined);
    return { preferences: updated };
  });

  // ── Acquisition: Tidal / YouTube ─────────────────────────────────────────
  app.get("/music/tidal/status", async (req) => {
    guard(req, "admin");
    const status = await c.music.acquisition.tidalStatus();
    if (status.tokenPresent) return c.music.acquisition.tidalVerify();
    return status;
  });

  app.post("/music/tidal/verify", async (req) => {
    guard(req, "admin");
    return c.music.acquisition.tidalVerify();
  });

  app.get("/music/tidal/login", async (req) => {
    guard(req, "admin");
    return { login: await c.music.acquisition.tidalLoginStatus() };
  });

  app.post("/music/tidal/login", async (req, reply) => {
    guard(req, "admin");
    const result = await c.music.acquisition.tidalBeginLogin();
    return reply.status(202).send(result);
  });

  app.post("/music/tidal/disconnect", async (req) => {
    guard(req, "admin");
    await c.music.acquisition.tidalDisconnect();
    return { ok: true };
  });

  app.post("/music/tidal/quality", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ quality: z.enum(["LOW", "HIGH", "LOSSLESS", "HI_RES_LOSSLESS"]) }), req.body ?? {});
    await c.music.acquisition.setTidalQuality(body.quality);
    return { preferences: await c.music.updatePreferences({ tidalQuality: body.quality }) };
  });

  app.get("/music/acquisitions", async (req) => {
    guard(req, "readonly");
    const query = parse(z.object({ page: z.coerce.number().int().min(1).default(1), limit: z.coerce.number().int().min(1).max(100).default(25) }), req.query ?? {});
    return c.music.acquisition.listAcquisitions(query.page, query.limit);
  });

  app.post("/music/acquisitions", async (req, reply) => {
    guard(req, "admin");
    const body = parse(
      z.object({
        sourceUrl: z.string().max(2048).optional(),
        sourceKind: z.string().max(64).optional(),
        title: z.string().max(300).optional(),
        root: z.string().max(1024).optional(),
        format: z.string().max(64).optional(),
        audioSource: z.enum(["", "automatic", "tidal", "youtube"]).optional(),
        tracks: z
          .array(
            z.object({
              title: z.string().min(1).max(300),
              artist: z.string().min(1).max(300),
              album: z.string().max(300).optional(),
              albumArtist: z.string().max(300).optional(),
              year: z.number().int().nullable().optional(),
              trackNumber: z.number().int().min(1).max(999).optional(),
              discNumber: z.number().int().min(1).max(99).optional(),
              durationMs: z.number().int().min(0).optional(),
              coverUrl: z.string().max(2048).optional(),
              sourceUrl: z.string().max(2048).optional(),
              searchQuery: z.string().max(400).optional(),
            }),
          )
          .min(1)
          .max(100),
        reviewed: z.boolean(),
      }),
      req.body ?? {},
    );
    if (!body.reviewed) throw badRequest("Queuing a download requires reviewed: true.");
    const job = await c.music.acquisition.startAcquisition(body);
    await c.jobs.enqueue("music.acquire", { payload: {}, category: "user" });
    return reply.status(202).send({ job });
  });

  app.get("/music/acquisitions/:id", async (req) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const result = await c.music.acquisition.getAcquisition(id);
    if (!result) throw notFound("Acquisition job");
    return result;
  });

  app.post("/music/acquisitions/:id/retry", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const job = await c.music.acquisition.retryAcquisition(id);
    await c.jobs.enqueue("music.acquire", { payload: {}, category: "user" });
    return { job };
  });

  app.post("/music/acquisitions/:id/acknowledge", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const job = await c.music.acquisition.acknowledgeAcquisition(id);
    return { job };
  });

  app.post("/music/acquisitions/:id/tracks/:trackId/retry", async (req) => {
    guard(req, "admin");
    const { id, trackId } = req.params as { id: string; trackId: string };
    const body = parse(z.object({ sourceUrl: z.string().max(2048).optional(), reviewed: z.boolean() }), req.body ?? {});
    if (!body.reviewed) throw badRequest("Retrying a track requires reviewed: true.");
    const job = await c.music.acquisition.retryTrack(id, trackId, body);
    await c.jobs.enqueue("music.acquire", { payload: {}, category: "user" });
    return { job };
  });

  app.post("/music/albums/:id/acquire", async (req, reply) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(
      z.object({
        root: z.string().max(1024).optional(),
        format: z.string().max(64).optional(),
        audioSource: z.enum(["", "automatic", "tidal", "youtube"]).optional(),
        reviewed: z.boolean(),
      }),
      req.body ?? {},
    );
    if (!body.reviewed) throw badRequest("Queuing an album download requires reviewed: true.");
    const job = await c.music.acquisition.startAlbumAcquisition(id, body);
    await c.jobs.enqueue("music.acquire", { payload: {}, category: "user" });
    return reply.status(202).send({ job });
  });

  app.post("/music/links/preview", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ url: z.string().min(1).max(2048) }), req.body ?? {});
    return c.music.acquisition.linkPreview(body.url);
  });

  app.post("/music/links", async (req, reply) => {
    guard(req, "admin");
    const body = parse(
      z.object({
        url: z.string().min(1).max(2048),
        trackIndices: z.array(z.number().int().min(0)).max(200).optional(),
        root: z.string().max(1024).optional(),
        format: z.string().max(64).optional(),
        audioSource: z.enum(["", "automatic", "tidal", "youtube"]).optional(),
        reviewed: z.boolean(),
      }),
      req.body ?? {},
    );
    if (!body.reviewed) throw badRequest("Creating a link download requires reviewed: true.");
    const job = await c.music.acquisition.createLinkAcquisition(body);
    await c.jobs.enqueue("music.acquire", { payload: {}, category: "user" });
    return reply.status(202).send({ job });
  });

  app.get("/music/charts", async (req) => {
    guard(req, "admin");
    const query = parse(z.object({ limit: z.coerce.number().int().min(1).max(50).default(20) }), req.query ?? {});
    return c.music.acquisition.charts(query.limit);
  });

  app.get("/music/monitor", async (req) => {
    guard(req, "admin");
    return { settings: await c.music.acquisition.monitorSettings() };
  });

  app.put("/music/monitor", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ enabled: z.boolean().optional(), intervalHours: z.number().int().min(1).max(168).optional() }), req.body ?? {});
    return { settings: await c.music.acquisition.updateMonitorSettings(body) };
  });

  app.post("/music/monitor/run", async (req) => {
    guard(req, "admin");
    const result = await c.music.acquisition.runMonitor({ manual: true });
    await c.jobs.enqueue("music.acquire", { payload: {}, category: "user" });
    return result;
  });

  app.get("/music/monitor/sources", async (req) => {
    guard(req, "admin");
    return c.music.acquisition.listMonitorSources();
  });

  app.post("/music/monitor/sources", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ url: z.string().min(1).max(2048) }), req.body ?? {});
    return c.music.acquisition.addMonitorSource(body.url);
  });

  app.put("/music/monitor/sources/:id", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ enabled: z.boolean() }), req.body ?? {});
    return c.music.acquisition.updateMonitorSource(id, body);
  });

  app.delete("/music/monitor/sources/:id", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    await c.music.acquisition.deleteMonitorSource(id);
    return { ok: true };
  });

  app.post("/music/schedule/run", async (req) => {
    guard(req, "admin");
    const result = await c.music.acquisition.runWanted({ manual: true });
    if (result.queued > 0) await c.jobs.enqueue("music.acquire", { payload: {}, category: "user" });
    return result;
  });

  // ── Wanted ───────────────────────────────────────────────────────────────
  app.get("/music/wanted", async (req) => {
    guard(req, "readonly");
    const query = parse(z.object({ page: z.coerce.number().int().min(1).default(1), limit: z.coerce.number().int().min(1).max(200).default(50) }), req.query ?? {});
    return c.music.wantedAlbums(query.page, query.limit);
  });

  // ── Scans / import workflow ──────────────────────────────────────────────
  app.get("/music/scans", async (req) => {
    guard(req, "readonly");
    const query = parse(z.object({ page: z.coerce.number().int().min(1).default(1), limit: z.coerce.number().int().min(1).max(100).default(20) }), req.query ?? {});
    return c.music.listScans(query.page, query.limit);
  });

  app.post("/music/scans", async (req, reply) => {
    guard(req, "admin");
    const body = parse(
      z.object({ roots: z.array(z.string()).optional(), root: z.string().optional(), full: z.boolean().optional() }),
      req.body ?? {},
    );
    const roots = body.roots ?? (body.root ? [body.root] : undefined);
    const scan = await c.music.startScan({ roots, full: body.full });
    await c.jobs.enqueue("music.scan", { payload: { scanId: scan.id }, category: "user" });
    return reply.status(202).send({ scan });
  });

  app.get("/music/scans/:id", async (req) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const query = parse(
      z.object({
        page: z.coerce.number().int().min(1).default(1),
        state: z.enum(["matched", "unresolved", "registered", "skipped"]).optional(),
        limit: z.coerce.number().int().min(1).max(500).default(100),
      }),
      req.query ?? {},
    );
    const result = await c.music.getScan(id, query);
    if (!result) throw notFound("Scan not found");
    return result;
  });

  app.post("/music/scans/:id/match-all", async (req, reply) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ reviewed: z.boolean() }), req.body ?? {});
    const scan = await c.music.requestScanMatch(id, body.reviewed);
    await c.jobs.enqueue("music.match", { payload: { scanId: id }, category: "user" });
    return reply.status(202).send({ request: "match", scan });
  });

  app.post("/music/scans/:id/finalize", async (req, reply) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ reviewed: z.boolean() }), req.body ?? {});
    const scan = await c.music.requestScanFinalize(id, body.reviewed);
    await c.jobs.enqueue("music.finalize", { payload: { scanId: id }, category: "user" });
    return reply.status(202).send({ request: "finalize", scan });
  });

  app.post("/music/scans/:id/discover", async (req, reply) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ fileIds: z.array(z.string()).optional(), all: z.boolean().optional(), reviewed: z.boolean() }), req.body ?? {});
    if (!body.reviewed) throw badRequest("Discovery requires reviewed: true.");
    const result = await c.music.discoverFiles(id, { fileIds: body.fileIds, all: body.all });
    return reply.status(202).send(result);
  });

  app.post("/music/scans/:id/fingerprint", async (req, reply) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ fileIds: z.array(z.string()).optional(), all: z.boolean().optional(), reviewed: z.boolean() }), req.body ?? {});
    if (!body.reviewed) throw badRequest("Fingerprinting requires reviewed: true.");
    const result = await c.music.fingerprintSelected(id, { fileIds: body.fileIds, all: body.all });
    return reply.status(202).send(result);
  });

  app.post("/music/scans/:id/register", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ fileIds: z.array(z.string()).default([]), reviewed: z.boolean() }), req.body ?? {});
    if (!body.reviewed) throw badRequest("Registration requires reviewed: true.");
    return c.music.registerScanFiles(id, body.fileIds);
  });

  app.post("/music/scans/:id/skip", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ fileId: z.string().min(1) }), req.body ?? {});
    await c.music.skipScanFile(id, body.fileId);
    return { ok: true };
  });

  app.post("/music/scans/:id/cancel", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const scan = await c.music.cancelScan(id);
    if (!scan) throw notFound("Scan not found");
    return { scan };
  });

  app.get("/music/scans/:id/corrections", async (req) => {
    guard(req, "admin");
    const query = parse(z.object({ query: z.string().min(1).max(200), limit: z.coerce.number().int().min(1).max(25).default(10) }), req.query ?? {});
    return { albums: await c.music.searchMusicBrainzAlbums(query.query, query.limit) };
  });

  app.post("/music/scans/:id/corrections", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(
      z.object({
        fileIds: z.array(z.string()).min(1),
        releaseGroupId: z.string().optional(),
        local: z
          .object({
            artistName: z.string().min(1),
            albumTitle: z.string().min(1),
            year: z.number().int().nullable().optional(),
            tracks: z.array(z.object({ title: z.string().min(1), disc: z.number().int().positive().optional(), number: z.number().int().positive().optional() })).min(1),
          })
          .optional(),
        reviewed: z.boolean().optional(),
      }),
      req.body ?? {},
    );
    return c.music.applyCorrection(id, { fileIds: body.fileIds, releaseGroupId: body.releaseGroupId, local: body.local });
  });

  // ── Provider settings ────────────────────────────────────────────────────
  app.get("/music/acoustid", async (req) => {
    guard(req, "admin");
    return c.music.acoustidStatus();
  });

  app.put("/music/acoustid", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ apiKey: z.string().min(1).max(200) }), req.body ?? {});
    await c.music.saveAcoustidKey(body.apiKey);
    return c.music.acoustidStatus();
  });

  app.delete("/music/acoustid", async (req) => {
    guard(req, "admin");
    await c.music.clearAcoustidKey();
    return c.music.acoustidStatus();
  });

  app.get("/music/musicbrainz", async (req) => {
    guard(req, "admin");
    return c.music.musicbrainzStatus();
  });

  app.put("/music/musicbrainz", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ baseUrl: z.string().min(1).max(2048) }), req.body ?? {});
    await c.music.saveMusicbrainzBase(body.baseUrl);
    return c.music.musicbrainzStatus();
  });

  app.delete("/music/musicbrainz", async (req) => {
    guard(req, "admin");
    await c.music.resetMusicbrainzBase();
    return c.music.musicbrainzStatus();
  });

  // ── Edits / organize ─────────────────────────────────────────────────────
  app.get("/music/edits", async (req) => {
    guard(req, "readonly");
    const query = parse(pageQuery, req.query ?? {});
    return c.music.listEditJobs(query.page, query.limit);
  });

  app.post("/music/edits/preview", async (req) => {
    guard(req, "admin");
    const body = parse(
      z.object({
        fileIds: z.array(z.string()).min(1),
        overrides: z
          .object({
            artist: z.string().optional(),
            albumArtist: z.string().optional(),
            album: z.string().optional(),
            title: z.string().optional(),
            track: z.number().int().positive().optional(),
            trackTotal: z.number().int().positive().optional(),
            disc: z.number().int().positive().optional(),
            discTotal: z.number().int().positive().optional(),
            year: z.number().int().nullable().optional(),
          })
          .optional(),
      }),
      req.body ?? {},
    );
    return c.music.previewEdits(body.fileIds, body.overrides);
  });

  app.post("/music/edits/apply", async (req, reply) => {
    guard(req, "admin");
    const body = parse(
      z.object({
        fileIds: z.array(z.string()).min(1),
        planHash: z.string().min(1),
        overrides: z
          .object({
            artist: z.string().optional(),
            albumArtist: z.string().optional(),
            album: z.string().optional(),
            title: z.string().optional(),
            track: z.number().int().positive().optional(),
            trackTotal: z.number().int().positive().optional(),
            disc: z.number().int().positive().optional(),
            discTotal: z.number().int().positive().optional(),
            year: z.number().int().nullable().optional(),
          })
          .optional(),
        reviewed: z.boolean(),
      }),
      req.body ?? {},
    );
    if (!body.reviewed) throw badRequest("Applying edits requires reviewed: true.");
    const job = await c.music.createEditJob(body.fileIds, body.planHash, body.overrides);
    await c.jobs.enqueue("music.edit", { payload: { jobId: job.id }, category: "user" });
    return reply.status(202).send({ job });
  });

  app.get("/music/edits/:id", async (req) => {
    guard(req, "readonly");
    const { id } = req.params as { id: string };
    const job = await c.music.getEditJob(id);
    if (!job) throw notFound("Edit job not found");
    return job;
  });

  app.post("/music/edits/:id/rollback", async (req) => {
    guard(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ reviewed: z.boolean() }), req.body ?? {});
    if (!body.reviewed) throw badRequest("Rollback requires reviewed: true.");
    return c.music.rollbackEditJob(id);
  });

  // ── Music server (Subsonic) administration ────────────────────────────────
  const requireMusicServer = () => {
    if (!c.modules.isEnabled("music-server")) throw notFound("Music server module is disabled");
  };

  app.get("/music/server", async (req) => {
    guard(req, "admin");
    requireMusicServer();
    const settings = await c.musicServerAuth.settings();
    const list = await c.musicServerAuth.listUsers();
    return { settings, tokenConfigured: list.tokenConfigured, tokenHint: list.tokenHint };
  });

  app.put("/music/server", async (req) => {
    guard(req, "admin");
    requireMusicServer();
    const body = parse(z.object({ enabled: z.boolean().optional(), revision: z.number().int().min(1) }), req.body ?? {});
    const settings = await c.musicServerAuth.updateSettings(body);
    return { settings };
  });

  app.get("/music/server/users", async (req) => {
    guard(req, "admin");
    requireMusicServer();
    return c.musicServerAuth.listUsers();
  });

  const roleSchema = z.object({
    enabled: z.boolean().optional(),
    scrobblingEnabled: z.boolean().optional(),
    adminRole: z.boolean().optional(),
    settingsRole: z.boolean().optional(),
    downloadRole: z.boolean().optional(),
    uploadRole: z.boolean().optional(),
    playlistRole: z.boolean().optional(),
    coverArtRole: z.boolean().optional(),
    shareRole: z.boolean().optional(),
    streamQuality: z.enum(["", "auto", "data-saver", "balanced", "high", "premium", "original"]).optional(),
    downloadProfile: z.string().max(100).optional(),
  });

  app.post("/music/server/users", async (req, reply) => {
    guard(req, "admin");
    requireMusicServer();
    const body = parse(roleSchema.extend({ userId: z.string().min(1), username: z.string().min(1).max(64), password: z.string().max(200).optional() }), req.body ?? {});
    const result = await c.musicServerAuth.createUser(body);
    return reply.status(201).send(result);
  });

  app.put("/music/server/users/:id", async (req) => {
    guard(req, "admin");
    requireMusicServer();
    const { id } = req.params as { id: string };
    const body = parse(roleSchema.extend({ username: z.string().max(64).optional(), password: z.string().max(200).optional() }), req.body ?? {});
    return { user: await c.musicServerAuth.updateUser(id, body) };
  });

  app.delete("/music/server/users/:id", async (req) => {
    guard(req, "admin");
    requireMusicServer();
    const { id } = req.params as { id: string };
    return { deleted: await c.musicServerAuth.deleteUser(id) };
  });

  app.post("/music/server/users/:id/password", async (req) => {
    guard(req, "admin");
    requireMusicServer();
    const { id } = req.params as { id: string };
    return c.musicServerAuth.resetPassword(id);
  });

  app.post("/music/server/token", async (req) => {
    guard(req, "admin");
    requireMusicServer();
    return c.musicServerAuth.generateSharedToken();
  });

  app.delete("/music/server/token", async (req) => {
    guard(req, "admin");
    requireMusicServer();
    await c.musicServerAuth.deleteSharedToken();
    return { ok: true };
  });
}

function baseName(path: string): string {
  return basename(path);
}

function detectImageType(bytes: Buffer): string {
  if (bytes.length >= 8 && bytes[0] === 0x89 && bytes[1] === 0x50 && bytes[2] === 0x4e && bytes[3] === 0x47) return "image/png";
  if (bytes.length >= 3 && bytes[0] === 0xff && bytes[1] === 0xd8 && bytes[2] === 0xff) return "image/jpeg";
  if (bytes.length >= 12 && bytes.subarray(8, 12).toString("ascii") === "WEBP") return "image/webp";
  return "application/octet-stream";
}
