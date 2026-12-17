import { createReadStream } from "node:fs";
import { stat } from "node:fs/promises";
import type { FastifyInstance, FastifyReply, FastifyRequest } from "fastify";
import {
  MusicServerData,
  MusicServerService,
  MusicServerState,
  markKey,
  type MusicServerAuthUser,
  type PlaybackSnapshot,
  type SubsonicAlbum,
  type SubsonicArtist,
  type SubsonicSong,
  WhydahError,
} from "@whydah/core";
import type { Container } from "../container.js";

const API_VERSION = "1.16.1";
const SERVER_VERSION = process.env.WHYDAH_VERSION ?? "1.2.15";
const ONE_PIXEL_PNG = Buffer.from(
  "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII=",
  "base64",
);

class SubsonicError extends Error {
  constructor(
    readonly code: number,
    message: string,
    readonly httpStatus = 200,
    readonly headers?: Record<string, string>,
  ) {
    super(message);
  }
}

interface Elem {
  __elem: true;
  tag: string;
  attrs: Record<string, unknown>;
  children?: Record<string, unknown>;
}

function elem(tag: string, attrs: Record<string, unknown>, children?: Record<string, unknown>): Elem {
  return { __elem: true, tag, attrs, children };
}

function isElem(value: unknown): value is Elem {
  return !!value && typeof value === "object" && (value as { __elem?: boolean }).__elem === true;
}

function xmlEscape(value: string): string {
  return value
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&apos;");
}

function primitiveString(value: unknown): string {
  if (typeof value === "boolean") return value ? "true" : "false";
  return String(value);
}

function attrsXml(attrs: Record<string, unknown>): string {
  let out = "";
  for (const [key, value] of Object.entries(attrs)) {
    if (value === undefined || value === null) continue;
    out += ` ${key}="${xmlEscape(primitiveString(value))}"`;
  }
  return out;
}

function toXml(name: string, value: unknown): string {
  if (value === undefined || value === null) return "";
  if (Array.isArray(value)) return value.map((item) => toXml(name, item)).join("");
  if (isElem(value)) {
    const children = value.children ? Object.entries(value.children).map(([key, child]) => toXml(key, child)).join("") : "";
    const tag = value.tag || name;
    return children ? `<${tag}${attrsXml(value.attrs)}>${children}</${tag}>` : `<${tag}${attrsXml(value.attrs)}/>`;
  }
  if (typeof value === "object") {
    const inner = Object.entries(value as Record<string, unknown>).map(([key, child]) => toXml(key, child)).join("");
    return `<${name}>${inner}</${name}>`;
  }
  return `<${name}>${xmlEscape(primitiveString(value))}</${name}>`;
}

function toJson(value: unknown): unknown {
  if (Array.isArray(value)) return value.map(toJson);
  if (isElem(value)) {
    const out: Record<string, unknown> = {};
    for (const [key, attr] of Object.entries(value.attrs)) {
      if (attr !== undefined && attr !== null) out[key] = attr;
    }
    if (value.children) {
      for (const [key, child] of Object.entries(value.children)) out[key] = toJson(child);
    }
    return out;
  }
  if (value && typeof value === "object") {
    const out: Record<string, unknown> = {};
    for (const [key, child] of Object.entries(value as Record<string, unknown>)) {
      if (child !== undefined) out[key] = toJson(child);
    }
    return out;
  }
  return value;
}

function iso(ms: number): string {
  return new Date(ms).toISOString();
}

function parseSubsonicId(raw: string | undefined | null, expected?: "ar" | "al" | "tr"): string | null {
  if (!raw) return null;
  const value = String(raw).trim();
  if (!value) return null;
  let rest = value;
  if (/^(ar|al|tr)/i.test(value)) {
    const prefix = value.slice(0, 2).toLowerCase();
    if (expected && prefix !== expected) return null;
    rest = value.slice(2);
  }
  if (!/^[A-Za-z0-9_-]{4,80}$/.test(rest)) return null;
  return rest;
}

function parseRequestId(raw: string | string[] | undefined, expected?: "ar" | "al" | "tr"): string | null {
  const value = Array.isArray(raw) ? raw[0] : raw;
  return parseSubsonicId(value, expected);
}

export async function subsonicRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: Container }).container;
  const auth = c.musicServerAuth as MusicServerService;
  const data = c.musicServerData as MusicServerData;
  const state = c.musicServerState as MusicServerState;
  const failures = new Map<string, { count: number; resetAt: number }>();

  function paramsOf(req: FastifyRequest): Record<string, unknown> {
    const query = (req.query ?? {}) as Record<string, unknown>;
    const body = req.body && typeof req.body === "object" ? (req.body as Record<string, unknown>) : {};
    return { ...query, ...body };
  }

  function sendEnvelope(reply: FastifyReply, format: "json" | "xml", payload: Record<string, unknown> | null, error?: { code: number; message: string }): FastifyReply {
    reply.header("cache-control", "no-store");
    if (format === "json") {
      const base: Record<string, unknown> = {
        status: error ? "failed" : "ok",
        version: API_VERSION,
        type: "Whydah",
        serverVersion: SERVER_VERSION,
        openSubsonic: true,
      };
      if (error) base.error = { code: error.code, message: error.message };
      else if (payload) Object.assign(base, toJson(payload) as Record<string, unknown>);
      reply.header("content-type", "application/json; charset=utf-8");
      return reply.send({ "subsonic-response": base });
    }
    let xml = `<subsonic-response xmlns="http://subsonic.org/restapi" status="${error ? "failed" : "ok"}" version="${API_VERSION}" type="Whydah" serverVersion="${xmlEscape(SERVER_VERSION)}" openSubsonic="true">`;
    if (error) xml += `<error code="${error.code}" message="${xmlEscape(error.message)}"/>`;
    else if (payload) xml += Object.entries(payload).map(([key, value]) => toXml(key, value)).join("");
    xml += "</subsonic-response>";
    reply.header("content-type", "application/xml; charset=utf-8");
    return reply.send(xml);
  }

  function flag(user: MusicServerAuthUser, role: keyof Pick<MusicServerAuthUser, "adminRole" | "settingsRole" | "downloadRole" | "uploadRole" | "playlistRole" | "coverArtRole" | "shareRole">): boolean {
    return user.adminRole || user[role];
  }

  function requireRole(user: MusicServerAuthUser, role: Parameters<typeof flag>[1]): void {
    if (!flag(user, role)) throw new SubsonicError(50, "The user is not authorized for this operation.");
  }

  function requireNamed(user: MusicServerAuthUser): void {
    if (user.legacy) throw new SubsonicError(50, "This action requires a named music server account.");
  }

  function listParam(params: Record<string, unknown>, name: string): string[] {
    const value = params[name];
    if (value === undefined || value === null) return [];
    const raw = Array.isArray(value) ? value : [value];
    const out: string[] = [];
    for (const item of raw) {
      for (const part of String(item).split(",")) {
        const trimmed = part.trim();
        if (trimmed) out.push(trimmed);
      }
    }
    return out;
  }

  function boolParam(params: Record<string, unknown>, name: string, fallback: boolean): boolean {
    const value = params[name];
    if (value === undefined || value === null || value === "") return fallback;
    return ["true", "1", "yes"].includes(String(value).toLowerCase());
  }

  function intParam(params: Record<string, unknown>, name: string, fallback: number, min: number, max: number): number {
    const value = Number(params[name]);
    if (!Number.isFinite(value)) return fallback;
    return Math.min(max, Math.max(min, Math.trunc(value)));
  }

  // ── Element builders (decorated with the caller's playback snapshot) ─────

  function songElem(song: SubsonicSong, snap: PlaybackSnapshot): Elem {
    const mark = snap.marks.get(markKey("song", song.fileId));
    return elem("song", {
      id: `tr${song.fileId}`,
      parent: `al${song.albumId}`,
      isDir: false,
      title: song.title,
      album: song.album,
      artist: song.artist,
      track: song.track,
      year: song.year ?? undefined,
      coverArt: `al${song.albumId}`,
      size: song.sizeBytes,
      contentType: song.contentType,
      suffix: song.suffix,
      duration: song.durationSec,
      bitRate: song.bitrate,
      path: song.path,
      playCount: snap.songPlayCount.get(song.fileId) ?? 0,
      played: snap.songPlayed.get(song.fileId) ? iso(snap.songPlayed.get(song.fileId)!) : undefined,
      discNumber: song.disc,
      starred: mark?.starredAt ? iso(mark.starredAt) : undefined,
      userRating: mark?.rating ? mark.rating : undefined,
      albumId: `al${song.albumId}`,
      artistId: `ar${song.artistId}`,
      type: "music",
      mediaType: "song",
    });
  }

  function albumElem(album: SubsonicAlbum, snap: PlaybackSnapshot): Elem {
    const mark = snap.marks.get(markKey("album", album.albumId));
    return elem("album", {
      id: `al${album.albumId}`,
      name: album.name,
      artist: album.artistName,
      artistId: `ar${album.artistId}`,
      coverArt: album.coverArt,
      songCount: album.songCount,
      duration: album.durationSec,
      created: iso(album.created),
      year: album.year ?? undefined,
      playCount: snap.albumPlayCount.get(album.albumId) ?? 0,
      played: snap.albumPlayed.get(album.albumId) ? iso(snap.albumPlayed.get(album.albumId)!) : undefined,
      starred: mark?.starredAt ? iso(mark.starredAt) : undefined,
      userRating: mark?.rating ? mark.rating : undefined,
    });
  }

  function artistElem(artist: SubsonicArtist, snap: PlaybackSnapshot): Elem {
    const mark = snap.marks.get(markKey("artist", artist.artistId));
    return elem("artist", {
      id: `ar${artist.artistId}`,
      name: artist.name,
      albumCount: artist.albumCount,
      starred: mark?.starredAt ? iso(mark.starredAt) : undefined,
      userRating: mark?.rating ? mark.rating : undefined,
    });
  }

  function groupArtists(artists: SubsonicArtist[], snap: PlaybackSnapshot): Array<{ letter: string; artists: Elem[] }> {
    const groups = new Map<string, Elem[]>();
    for (const artist of artists) {
      const first = artist.name.trim().charAt(0).toUpperCase();
      const letter = /^[A-Z]$/.test(first) ? first : "#";
      const list = groups.get(letter) ?? [];
      list.push(artistElem(artist, snap));
      groups.set(letter, list);
    }
    const letters = [...groups.keys()].sort((a, b) => (a === "#" ? 1 : b === "#" ? -1 : a.localeCompare(b)));
    return letters.map((letter) => ({ letter, artists: groups.get(letter)! }));
  }

  function sendRangeFile(req: FastifyRequest, reply: FastifyReply, info: { absolutePath: string; contentType: string; sizeBytes: number }): FastifyReply {
    reply.header("accept-ranges", "bytes");
    reply.header("content-type", info.contentType);
    reply.header("cache-control", "private, max-age=3600");
    reply.header("content-encoding", "identity");
    const range = req.headers.range;
    if (range) {
      const match = /^bytes=(\d*)-(\d*)$/.exec(String(range).trim());
      if (!match) return reply.status(416).header("content-range", `bytes */${info.sizeBytes}`).send();
      let start: number;
      let end: number;
      if (match[1] === "") {
        const suffix = Number(match[2]);
        if (!Number.isFinite(suffix) || suffix <= 0) return reply.status(416).header("content-range", `bytes */${info.sizeBytes}`).send();
        start = Math.max(0, info.sizeBytes - suffix);
        end = info.sizeBytes - 1;
      } else {
        start = Number(match[1]);
        end = match[2] === "" ? info.sizeBytes - 1 : Math.min(Number(match[2]), info.sizeBytes - 1);
      }
      if (!Number.isFinite(start) || !Number.isFinite(end) || start > end || start >= info.sizeBytes) {
        return reply.status(416).header("content-range", `bytes */${info.sizeBytes}`).send();
      }
      reply.status(206).header("content-range", `bytes ${start}-${end}/${info.sizeBytes}`).header("content-length", String(end - start + 1));
      return reply.send(createReadStream(info.absolutePath, { start, end }));
    }
    reply.header("content-length", String(info.sizeBytes));
    return reply.send(createReadStream(info.absolutePath));
  }

  async function handleStream(req: FastifyRequest, reply: FastifyReply, user: MusicServerAuthUser, params: Record<string, unknown>, download: boolean): Promise<FastifyReply> {
    requireRole(user, "downloadRole");
    const fileId = parseSubsonicId(String(params.id ?? ""), "tr");
    if (!fileId) throw new SubsonicError(0, "A valid song ID is required.");
    const song = await data.getSongByFileId(fileId);
    if (!song) throw new SubsonicError(70, "Song file not found.");
    let info;
    try {
      info = await c.music.streamInfo(fileId);
    } catch {
      throw new SubsonicError(70, "Song file not found.");
    }
    const prefs = await c.music.preferences();
    const formatParam = params.format ? String(params.format) : undefined;
    const maxBitRate = Number(params.maxBitRate) > 0 ? Number(params.maxBitRate) : undefined;
    const timeOffset = Number(params.timeOffset) > 0 ? Number(params.timeOffset) : undefined;
    let effectiveFormat = formatParam;
    let effectiveBitrate = maxBitRate;
    if (!effectiveFormat && !effectiveBitrate) {
      const quality = user.streamQuality || prefs.streamingQuality;
      const map: Record<string, { codec?: string; bitrate?: number }> = {
        "data-saver": { codec: "opus", bitrate: 64 },
        balanced: { codec: "opus", bitrate: 96 },
        auto: { codec: "opus", bitrate: 96 },
        high: { codec: "opus", bitrate: 128 },
        premium: { codec: "opus", bitrate: 160 },
        original: { codec: "raw", bitrate: undefined },
      };
      const target = map[quality] ?? { codec: "opus", bitrate: 96 };
      effectiveFormat = target.codec;
      effectiveBitrate = target.bitrate;
    }
    let plan;
    try {
      plan = await c.music.streaming.open(
        {
          fileId: info.file.id,
          fileSha256: info.file.sha256,
          absolutePath: info.absolutePath,
          format: info.file.format || info.absolutePath.split(".").pop() || "",
          bitrateKbps: info.file.bitrate,
          durationMs: info.file.durationMs,
        },
        { format: effectiveFormat, maxBitRate: effectiveBitrate, timeOffset },
        { streamingQuality: prefs.streamingQuality, cacheLimitMb: prefs.cacheLimitMb },
      );
    } catch (err) {
      if (err instanceof WhydahError && err.code === "music_transcode_busy") {
        reply.header("retry-after", "2");
        throw new SubsonicError(50, "All transcoders are busy. Try again shortly.", 200, { "retry-after": "2" });
      }
      throw err;
    }
    const ext = plan.codec === "aac" ? "m4a" : plan.codec === "opus" || plan.codec === "ogg" ? "opus" : plan.codec;
    const filename = `${song.artist} - ${song.title}.${ext}`.replace(/["\\\r\n]/g, "_");
    reply.header("content-disposition", `${download ? "attachment" : "inline"}; filename="${filename}"`);
    if (plan.filePath) {
      const size = (await stat(plan.filePath)).size;
      return sendRangeFile(req, reply, { absolutePath: plan.filePath, contentType: plan.contentType, sizeBytes: size });
    }
    if (!plan.stream) throw new SubsonicError(0, "The stream could not be opened.");
    reply.raw.on("close", () => plan.release?.());
    plan.stream.on("close", () => plan.release?.());
    plan.stream.on("error", () => plan.release?.());
    reply.header("content-type", plan.contentType);
    reply.header("cache-control", "no-store");
    reply.header("accept-ranges", "none");
    reply.header("content-encoding", "identity");
    reply.status(200);
    return reply.send(plan.stream);
  }

  async function handle(req: FastifyRequest, reply: FastifyReply): Promise<void> {
    const params = paramsOf(req);
    const formatValue = String(params.f ?? params.format ?? "").toLowerCase();
    const format: "json" | "xml" = formatValue === "json" ? "json" : "xml";
    const wildcard = String((req.params as Record<string, string>)["*"] ?? "");
    const action = wildcard.replace(/\.view$/i, "").toLowerCase();
    try {
      if (!c.modules.isEnabled("music-server") || !c.modules.isEnabled("music")) {
        sendEnvelope(reply, format, null, { code: 0, message: "The music server is disabled." });
        return;
      }
      if (!action || action.includes("/")) throw new SubsonicError(0, "Unknown Subsonic action.");
      const u = params.u !== undefined ? String(params.u) : "";
      const p = params.p !== undefined ? String(params.p) : undefined;
      const t = params.t !== undefined ? String(params.t) : undefined;
      const s = params.s !== undefined ? String(params.s) : undefined;
      if (!u || (!p && !(t && s))) throw new SubsonicError(40, "Wrong username or password.");
      const ip = req.ip ?? "unknown";
      const now = Date.now();
      const bucket = failures.get(ip);
      if (bucket && bucket.resetAt > now && bucket.count >= 60) {
        throw new SubsonicError(50, "Too many failed sign-in attempts. Wait a minute and try again.");
      }
      if (bucket && bucket.resetAt <= now) failures.delete(ip);
      const user = await auth.authenticate({ u, p, t, s });
      if (!user) {
        const entry = failures.get(ip);
        if (!entry || entry.resetAt <= now) failures.set(ip, { count: 1, resetAt: now + 60_000 });
        else entry.count++;
        throw new SubsonicError(40, "Wrong username or password.");
      }
      const snap = await state.snapshot(user.id);
      const client = String(params.c ?? "").slice(0, 200);
      const payload = await dispatch(action, params, user, snap, client, req, reply);
      if (reply.sent) return;
      sendEnvelope(reply, format, payload ?? {});
    } catch (err) {
      if (reply.sent) return;
      if (err instanceof SubsonicError) {
        for (const [header, value] of Object.entries(err.headers ?? {})) reply.header(header, value);
        sendEnvelope(reply, format, null, { code: err.code, message: err.message });
        return;
      }
      if (err instanceof WhydahError) {
        const code = err.status === 404 ? 70 : err.status === 400 ? 10 : err.status === 403 ? 50 : 0;
        sendEnvelope(reply, format, null, { code, message: err.message });
        return;
      }
      req.log.error({ err, action }, "subsonic action failed");
      sendEnvelope(reply, format, null, { code: 0, message: "An internal error occurred." });
    }
  }

  async function dispatch(
    action: string,
    params: Record<string, unknown>,
    user: MusicServerAuthUser,
    snap: PlaybackSnapshot,
    client: string,
    req: FastifyRequest,
    reply: FastifyReply,
  ): Promise<Record<string, unknown> | null> {
    switch (action) {
      case "ping":
        return {};
      case "getlicense":
        return { license: elem("license", { valid: true }) };
      case "getmusicfolders":
        return { musicFolders: { musicFolder: [elem("musicFolder", { id: 1, name: "Music" })] } };
      case "getopensubsonicextensions":
        return {
          openSubsonicExtensions: [
            { name: "transcodeOffset", versions: [1] },
            { name: "topSongsByArtistId", versions: [1] },
            { name: "indexBasedQueue", versions: [1] },
          ],
        };
      case "getscanstatus":
        return { scanStatus: elem("scanStatus", { scanning: false, count: await data.playableSongCount() }) };
      case "startscan":
        requireRole(user, "settingsRole");
        return { scanStatus: elem("scanStatus", { scanning: false, count: await data.playableSongCount() }) };
      case "getartists":
      case "getindexes": {
        const artists = await data.listArtists(undefined, 5000, 0);
        const groups = groupArtists(artists, snap);
        if (action === "getartists") {
          return {
            artists: {
              ignoredArticles: "The",
              index: groups.map((group) => elem("index", { name: group.letter }, { artist: group.artists })),
            },
          };
        }
        return {
          indexes: {
            lastModified: iso(Date.now()),
            ignoredArticles: "The",
            index: groups.map((group) => elem("index", { name: group.letter }, { artist: group.artists })),
          },
        };
      }
      case "getartist": {
        const artistId = parseRequestId(params.id as string, "ar");
        if (!artistId) throw new SubsonicError(0, "A valid artist ID is required.");
        const artist = await data.getArtist(artistId);
        if (!artist) throw new SubsonicError(70, "Artist not found.");
        return {
          artist: elem("artist", artistElem(artist, snap).attrs, { album: artist.albums.map((album) => albumElem(album, snap)) }),
        };
      }
      case "getmusicdirectory": {
        const rawId = String(params.id ?? "");
        if (rawId === "1" || rawId.toLowerCase() === "root") {
          const artists = await data.listArtists(undefined, 5000, 0);
          return {
            directory: elem("directory", { id: 1, name: "Music", childCount: artists.length }, {
              child: artists.map((artist) => {
                const mark = snap.marks.get(markKey("artist", artist.artistId));
                return elem("child", {
                  id: `ar${artist.artistId}`,
                  parent: 1,
                  isDir: true,
                  title: artist.name,
                  albumCount: artist.albumCount,
                  starred: mark?.starredAt ? iso(mark.starredAt) : undefined,
                  userRating: mark?.rating ? mark.rating : undefined,
                });
              }),
            }),
          };
        }
        const artistId = parseSubsonicId(rawId, "ar");
        if (artistId) {
          const artist = await data.getArtist(artistId);
          if (!artist) throw new SubsonicError(70, "Directory not found.");
          return {
            directory: elem("directory", { id: `ar${artist.artistId}`, name: artist.name, parent: 1 }, {
              child: artist.albums.map((album) => {
                const attrs = albumElem(album, snap).attrs;
                return elem("child", { ...attrs, parent: `ar${artist.artistId}`, isDir: true, title: attrs.name, name: undefined, id: attrs.id, coverArt: attrs.coverArt, albumCount: undefined });
              }),
            }),
          };
        }
        const albumId = parseSubsonicId(rawId, "al");
        if (albumId) {
          const albums = await data.getAlbumsByIds([albumId]);
          if (albums.length === 0) throw new SubsonicError(70, "Directory not found.");
          const songs = await data.listAlbumSongs(albumId);
          return {
            directory: elem("directory", { id: `al${albumId}`, name: albums[0]!.name, parent: `ar${albums[0]!.artistId}`, playCount: snap.albumPlayCount.get(albumId) ?? 0 }, {
              child: songs.map((song) => {
                const songAttrs = songElem(song, snap).attrs;
                return elem("child", songAttrs);
              }),
            }),
          };
        }
        throw new SubsonicError(0, "A valid directory ID is required.");
      }
      case "getalbum": {
        const albumId = parseRequestId(params.id as string, "al");
        if (!albumId) throw new SubsonicError(0, "A valid album ID is required.");
        const albums = await data.getAlbumsByIds([albumId]);
        if (albums.length === 0) throw new SubsonicError(70, "Album not found.");
        const songs = await data.listAlbumSongs(albumId);
        const album = albums[0]!;
        return {
          album: elem("album", { ...albumElem(album, snap).attrs, songCount: songs.length, duration: songs.reduce((sum, song) => sum + song.durationSec, 0) }, {
            song: songs.map((song) => songElem(song, snap)),
          }),
        };
      }
      case "getalbumlist":
      case "getalbumlist2": {
        const type = String(params.type ?? "alphabeticalByName");
        const size = intParam(params, "size", 50, 1, 500);
        const offset = intParam(params, "offset", 0, 0, 1_000_000);
        let albums: SubsonicAlbum[];
        if (["starred", "highest", "frequent", "recent"].includes(type)) {
          const ids = await state.statefulAlbumIds(user.id, type, size, offset);
          albums = ids.length ? await data.getAlbumsByIds(ids) : [];
        } else {
          const sort = ["newest", "byYear", "alphabeticalByName", "alphabeticalByArtist", "random"].includes(type) ? type : "alphabeticalByName";
          albums = (await data.listAlbums({ sort, limit: size, offset })).items;
        }
        const key = action === "getalbumlist" ? "albumList" : "albumList2";
        return { [key]: { album: albums.map((album) => albumElem(album, snap)) } };
      }
      case "getartistinfo":
      case "getartistinfo2": {
        const artistId = parseRequestId(params.id as string, "ar");
        if (!artistId) throw new SubsonicError(0, "A valid artist ID is required.");
        const row = await c.db.raw.get<{ name: string; overview: string; musicbrainz_id: string }>(`SELECT name, overview, musicbrainz_id FROM music_artists WHERE id = ?`, [artistId]);
        if (!row) throw new SubsonicError(70, "Artist not found.");
        const key = action === "getartistinfo" ? "artistInfo" : "artistInfo2";
        return {
          [key]: {
            biography: row.overview ?? "",
            musicBrainzId: row.musicbrainz_id && !row.musicbrainz_id.startsWith("local-") ? row.musicbrainz_id : undefined,
            similarArtist: [],
          },
        };
      }
      case "getalbuminfo":
      case "getalbuminfo2": {
        const albumId = parseRequestId(params.id as string, "al");
        if (!albumId) throw new SubsonicError(0, "A valid album ID is required.");
        const row = await c.db.raw.get<{ title: string; musicbrainz_id: string; cover_url: string }>(`SELECT title, musicbrainz_id, cover_url FROM music_albums WHERE id = ?`, [albumId]);
        if (!row) throw new SubsonicError(70, "Album not found.");
        const key = action === "getalbuminfo" ? "albumInfo" : "albumInfo2";
        return {
          [key]: {
            notes: "",
            musicBrainzId: row.musicbrainz_id && !row.musicbrainz_id.startsWith("local-") ? row.musicbrainz_id : undefined,
            imageUrl: row.cover_url || undefined,
          },
        };
      }
      case "getgenres":
        return { genres: { genre: [] } };
      case "getsong": {
        const fileId = parseRequestId(params.id as string, "tr");
        if (!fileId) throw new SubsonicError(0, "A valid song ID is required.");
        const song = await data.getSongByFileId(fileId);
        if (!song) throw new SubsonicError(70, "Song not found.");
        return { song: songElem(song, snap) };
      }
      case "search":
      case "search2":
      case "search3": {
        const query = String(params.query ?? "").trim();
        if (!query) throw new SubsonicError(0, "A search query is required.");
        const songCount = intParam(params, "songCount", 50, 0, 500);
        const albumCount = intParam(params, "albumCount", 20, 0, 200);
        const artistCount = intParam(params, "artistCount", 20, 0, 200);
        const result = await data.search(query, { songCount, albumCount, artistCount });
        const key = action === "search3" ? "searchResult3" : "searchResult2";
        return {
          [key]: {
            artist: result.artists.map((artist) => artistElem(artist, snap)),
            album: result.albums.map((album) => albumElem(album, snap)),
            song: result.songs.map((song) => songElem(song, snap)),
          },
        };
      }
      case "getrandomsongs": {
        const size = intParam(params, "size", 50, 1, 500);
        const songs = await data.listSongs({ order: "random", limit: size, offset: 0 });
        return { randomSongs: { song: songs.items.map((song) => songElem(song, snap)) } };
      }
      case "gettopsongs": {
        const count = intParam(params, "count", 50, 1, 500);
        const artistId = params.id ? parseSubsonicId(String(params.id), "ar") : null;
        const artistName = params.artist !== undefined ? String(params.artist) : undefined;
        if (!artistId && !artistName) return { topSongs: { song: [] } };
        const songs = await data.topSongs({ artistId: artistId ?? undefined, artistName, count });
        return { topSongs: { song: songs.map((song) => songElem(song, snap)) } };
      }
      case "getsongs": {
        const size = intParam(params, "size", 500, 1, 500);
        const offset = intParam(params, "offset", 0, 0, 1_000_000);
        const songs = await data.listSongs({ limit: size, offset });
        return { songs: { song: songs.items.map((song) => songElem(song, snap)) } };
      }
      case "getsongsbygenre":
        return { songsByGenre: { song: [] } };
      case "getsimilarsongs":
        return { similarSongs: { song: [] } };
      case "getsimilarsongs2":
        return { similarSongs2: { song: [] } };
      case "getsonicsimilartracks":
        return { sonicSimilarTracks: [] };
      case "getlyrics":
        return { lyrics: {} };
      case "getlyricsbysongid":
        return { lyricsList: { structuredLyrics: [] } };
      case "stream":
        return handleStream(req, reply, user, params, false).then(() => null);
      case "download":
        return handleStream(req, reply, user, params, true).then(() => null);
      case "getcoverart": {
        requireRole(user, "coverArtRole");
        const albumId = parseSubsonicId(String(params.id ?? ""), "al");
        if (!albumId) throw new SubsonicError(0, "A valid cover ID is required.");
        const bytes = await c.music.artwork.getAlbumCover(albumId);
        if (!bytes) throw new SubsonicError(70, "Cover art not found.");
        reply.header("content-type", detectImage(bytes));
        reply.header("cache-control", "private, max-age=86400");
        reply.send(bytes);
        return null;
      }
      case "getavatar":
        requireRole(user, "coverArtRole");
        reply.header("content-type", "image/png");
        reply.header("cache-control", "public, max-age=86400");
        reply.header("x-content-type-options", "nosniff");
        reply.send(ONE_PIXEL_PNG);
        return null;
      case "getshares":
        requireRole(user, "shareRole");
        return { shares: {} };
      case "getpodcasts":
      case "getnewestpodcasts":
        return { podcasts: { channel: [] } };
      case "getinternetradiostations":
        return { internetRadioStations: { internetRadioStation: [] } };
      case "getchatmessages":
        return { chatMessages: {} };
      case "getvideos":
        return { videos: {} };
      case "getbookmarks":
        return { bookmarks: {} };
      case "getplaylists": {
        requireRole(user, "playlistRole");
        const playlists = await state.listPlaylists(user.id);
        return {
          playlists: {
            playlist: playlists.map((playlist) =>
              elem("playlist", {
                id: playlist.id,
                name: playlist.name,
                comment: playlist.comment,
                owner: playlist.owner,
                public: playlist.public,
                songCount: playlist.songCount,
                duration: playlist.durationSec,
                created: iso(playlist.created),
                changed: iso(playlist.changed),
              }),
            ),
          },
        };
      }
      case "getplaylist": {
        requireRole(user, "playlistRole");
        const id = String(params.id ?? "").trim();
        if (!id) throw new SubsonicError(10, "A playlist ID is required.");
        const result = await state.getPlaylist(user.id, id);
        if (!result) throw new SubsonicError(70, "Playlist not found.");
        const songs: Elem[] = [];
        for (const fileId of result.fileIds) {
          const song = await data.getSongByFileId(fileId);
          if (song) songs.push(songElem(song, snap));
        }
        const playlist = result.playlist;
        return {
          playlist: elem("playlist", {
            id: playlist.id,
            name: playlist.name,
            comment: playlist.comment,
            owner: playlist.owner,
            public: playlist.public,
            songCount: songs.length,
            duration: songs.reduce((sum, song) => sum + Number(song.attrs.duration ?? 0), 0),
            created: iso(playlist.created),
            changed: iso(playlist.changed),
          }, { entry: songs }),
        };
      }
      case "createplaylist": {
        requireRole(user, "playlistRole");
        requireNamed(user);
        const playlistId = params.playlistId ? String(params.playlistId) : "";
        const songIds = listParam(params, "songId").map((raw) => parseSubsonicId(raw, "tr")).filter((value): value is string => !!value);
        if (playlistId) {
          const result = await state.updatePlaylist(user.id, playlistId, {
            name: params.name !== undefined ? String(params.name) : undefined,
            comment: params.comment !== undefined ? String(params.comment) : undefined,
            public: params.public !== undefined ? boolParam(params, "public", false) : undefined,
            replaceFileIds: params.songId !== undefined ? songIds : undefined,
          });
          return { playlist: await playlistResponse(user, snap, result.playlist.id) };
        }
        if (["songIdToAdd", "songIdToRemove", "songIndexToRemove"].some((key) => params[key] !== undefined)) {
          throw new SubsonicError(10, "Creation does not accept add/remove parameters.");
        }
        const name = String(params.name ?? "").trim();
        if (!name) throw new SubsonicError(10, "Playlist name is required.");
        const created = await state.createPlaylist(user.id, {
          name,
          comment: params.comment !== undefined ? String(params.comment) : "",
          public: boolParam(params, "public", false),
          fileIds: songIds,
        });
        return { playlist: await playlistResponse(user, snap, created.playlist.id) };
      }
      case "updateplaylist": {
        requireRole(user, "playlistRole");
        requireNamed(user);
        const id = String(params.playlistId ?? params.id ?? "").trim();
        if (!id) throw new SubsonicError(10, "A playlist ID is required.");
        const addFileIds = listParam(params, "songIdToAdd").map((raw) => parseSubsonicId(raw, "tr")).filter((value): value is string => !!value);
        const removeFileIds = listParam(params, "songIdToRemove").map((raw) => parseSubsonicId(raw, "tr")).filter((value): value is string => !!value);
        const removeIndices = listParam(params, "songIndexToRemove").map((raw) => Number(raw));
        await state.updatePlaylist(user.id, id, {
          name: params.name !== undefined ? String(params.name) : undefined,
          comment: params.comment !== undefined ? String(params.comment) : undefined,
          public: params.public !== undefined ? boolParam(params, "public", false) : undefined,
          addFileIds,
          removeFileIds,
          removeIndices: removeIndices.length ? removeIndices : undefined,
        });
        return {};
      }
      case "deleteplaylist": {
        requireRole(user, "playlistRole");
        requireNamed(user);
        const id = String(params.id ?? "").trim();
        if (!id) throw new SubsonicError(10, "A playlist ID is required.");
        await state.deletePlaylist(user.id, id);
        return {};
      }
      case "getplayqueue":
      case "getplayqueuebyindex": {
        const queue = await state.getQueue(user.id);
        const entries: Elem[] = [];
        for (const entry of queue.entries) {
          const song = await data.getSongByFileId(entry.fileId);
          if (song) entries.push(songElem(song, snap));
        }
        const byIndex = action === "getplayqueuebyindex";
        const attributes: Record<string, unknown> = {
          changed: iso(queue.changedAt || 0),
          changedBy: queue.changedBy,
        };
        if (queue.entries.length > 0) {
          attributes.position = queue.positionMs;
          attributes.username = user.username;
          if (byIndex) attributes.currentIndex = queue.currentIndex;
          else if (queue.currentIndex >= 0 && queue.entries[queue.currentIndex]) attributes.current = `tr${queue.entries[queue.currentIndex]!.fileId}`;
        }
        const key = byIndex ? "playQueueByIndex" : "playQueue";
        return { [key]: elem(byIndex ? "playQueueByIndex" : "playQueue", attributes, { entry: entries }) };
      }
      case "saveplayqueue":
      case "saveplayqueuebyindex": {
        requireNamed(user);
        const ids = listParam(params, "id").map((raw) => parseSubsonicId(raw, "tr")).filter((value): value is string => !!value);
        if (ids.length === 0) throw new SubsonicError(10, "At least one song ID is required.");
        const position = Number(params.position ?? 0);
        if (!Number.isFinite(position) || position < 0) throw new SubsonicError(10, "Position must be non-negative.");
        let currentIndex = -1;
        if (action === "saveplayqueuebyindex") {
          const rawIndex = params.currentIndex ?? params.index;
          if (rawIndex !== undefined) {
            currentIndex = Number(rawIndex);
            if (!Number.isInteger(currentIndex) || currentIndex < 0 || currentIndex >= ids.length) {
              throw new SubsonicError(10, "currentIndex is out of range.");
            }
          }
        } else if (params.current !== undefined) {
          const currentFileId = parseSubsonicId(String(params.current), "tr");
          currentIndex = currentFileId ? ids.indexOf(currentFileId) : -1;
          if (currentIndex < 0) throw new SubsonicError(10, "The current song must be part of the queue.");
        }
        await state.saveQueue(user.id, { fileIds: ids, currentIndex, positionMs: position, changedBy: client });
        return {};
      }
      case "getnowplaying": {
        const entries = await state.listNowPlaying();
        const out: Elem[] = [];
        for (const entry of entries) {
          const song = await data.getSongByFileId(entry.fileId);
          if (!song) continue;
          const attrs = songElem(song, snap).attrs;
          out.push(elem("entry", { ...attrs, username: entry.username, minutesAgo: Math.max(0, Math.floor((Date.now() - entry.startedAt) / 60_000)) }));
        }
        return { nowPlaying: { entry: out } };
      }
      case "getstarred":
      case "getstarred2": {
        const songIds: string[] = [];
        const albumIds: string[] = [];
        const artistIds: string[] = [];
        for (const mark of snap.marks.values()) {
          if (!mark.starredAt) continue;
          if (mark.kind === "song") songIds.push(mark.objectId);
          else if (mark.kind === "album") albumIds.push(mark.objectId);
          else artistIds.push(mark.objectId);
        }
        const songs: Elem[] = [];
        for (const fileId of songIds) {
          const song = await data.getSongByFileId(fileId);
          if (song) songs.push(songElem(song, snap));
        }
        const albums = (await data.getAlbumsByIds(albumIds)).map((album) => albumElem(album, snap));
        const artists = (await data.getArtistsByIds(artistIds)).map((artist) => artistElem(artist, snap));
        const key = action === "getstarred" ? "starred" : "starred2";
        return { [key]: { artist: artists, album: albums, song: songs } };
      }
      case "star":
      case "unstar": {
        requireNamed(user);
        const targets: Array<{ kind: "song" | "album" | "artist"; objectId: string }> = [];
        for (const raw of listParam(params, "id")) {
          const value = String(raw);
          if (/^al/i.test(value)) {
            const id = parseSubsonicId(value, "al");
            if (id) targets.push({ kind: "album", objectId: id });
          } else if (/^ar/i.test(value)) {
            const id = parseSubsonicId(value, "ar");
            if (id) targets.push({ kind: "artist", objectId: id });
          } else {
            const id = parseSubsonicId(value, "tr");
            if (id) targets.push({ kind: "song", objectId: id });
          }
        }
        for (const raw of listParam(params, "songId")) {
          const id = parseSubsonicId(raw, "tr");
          if (id) targets.push({ kind: "song", objectId: id });
        }
        for (const raw of listParam(params, "albumId")) {
          const id = parseSubsonicId(raw, "al");
          if (id) targets.push({ kind: "album", objectId: id });
        }
        for (const raw of listParam(params, "artistId")) {
          const id = parseSubsonicId(raw, "ar");
          if (id) targets.push({ kind: "artist", objectId: id });
        }
        const unique = [...new Map(targets.map((target) => [`${target.kind}:${target.objectId}`, target])).values()];
        if (unique.length === 0 || unique.length > 500) throw new SubsonicError(10, "Provide between 1 and 500 items.");
        try {
          await state.setStarredBatch(user.id, unique, action === "star");
        } catch (err) {
          throw mapStateError(err);
        }
        return {};
      }
      case "setrating": {
        requireNamed(user);
        const rawId = params.id !== undefined ? String(params.id) : "";
        if (!rawId || rawId.includes(",")) throw new SubsonicError(10, "Provide exactly one item id.");
        let kind: "song" | "album" | "artist" = "song";
        let objectId: string | null;
        if (/^al/i.test(rawId)) {
          kind = "album";
          objectId = parseSubsonicId(rawId, "al");
        } else if (/^ar/i.test(rawId)) {
          kind = "artist";
          objectId = parseSubsonicId(rawId, "ar");
        } else {
          objectId = parseSubsonicId(rawId, "tr");
        }
        if (!objectId) throw new SubsonicError(10, "A valid item id is required.");
        if (params.rating === undefined) throw new SubsonicError(10, "A rating is required.");
        const rating = Number(params.rating);
        try {
          await state.setRating(user.id, kind, objectId, rating);
        } catch (err) {
          throw mapStateError(err);
        }
        return {};
      }
      case "scrobble": {
        requireNamed(user);
        if (!user.scrobblingEnabled) throw new SubsonicError(50, "Scrobbling is disabled for this account.");
        const ids = listParam(params, "id").map((raw) => parseSubsonicId(raw, "tr")).filter((value): value is string => !!value);
        if (ids.length === 0 || ids.length > 500) throw new SubsonicError(10, "Provide between 1 and 500 song IDs.");
        const times = listParam(params, "time");
        if (times.length > 0 && times.length !== ids.length) throw new SubsonicError(10, "Provide one time value per song ID.");
        const submission = boolParam(params, "submission", true);
        const items = ids.map((fileId, index) => {
          let timeMs = times[index] !== undefined ? Number(times[index]) : Date.now();
          if (!Number.isFinite(timeMs)) timeMs = Date.now();
          if (timeMs > 100_000_000_000) timeMs = Math.round(timeMs);
          else timeMs = timeMs * 1000;
          return { fileId, playedAtMs: timeMs };
        });
        try {
          await state.scrobbleBatch(user.id, items, submission, client);
        } catch (err) {
          throw mapStateError(err);
        }
        return {};
      }
      case "getuser": {
        return {
          user: elem("user", {
            username: user.username,
            scrobblingEnabled: user.scrobblingEnabled,
            adminRole: user.adminRole,
            settingsRole: user.settingsRole,
            downloadRole: user.downloadRole,
            uploadRole: user.uploadRole,
            playlistRole: user.playlistRole,
            coverArtRole: user.coverArtRole,
            shareRole: user.shareRole,
            folder: "1",
          }),
        };
      }
      default:
        throw new SubsonicError(0, "This Subsonic action is not implemented.");
    }
  }

  async function playlistResponse(user: MusicServerAuthUser, snap: PlaybackSnapshot, playlistId: string): Promise<Elem> {
    const result = await state.getPlaylist(user.id, playlistId);
    if (!result) throw new SubsonicError(70, "Playlist not found.");
    const songs: Elem[] = [];
    for (const fileId of result.fileIds) {
      const song = await data.getSongByFileId(fileId);
      if (song) songs.push(songElem(song, snap));
    }
    const playlist = result.playlist;
    return elem(
      "playlist",
      {
        id: playlist.id,
        name: playlist.name,
        comment: playlist.comment,
        owner: playlist.owner,
        public: playlist.public,
        songCount: songs.length,
        duration: songs.reduce((sum, song) => sum + Number(song.attrs.duration ?? 0), 0),
        created: iso(playlist.created),
        changed: iso(playlist.changed),
      },
      { entry: songs },
    );
  }

  function mapStateError(err: unknown): SubsonicError {
    if (err instanceof WhydahError) {
      if (err.status === 404) return new SubsonicError(70, err.message);
      if (err.status === 400) return new SubsonicError(10, err.message);
      if (err.status === 401 || err.status === 403) return new SubsonicError(50, err.message);
      return new SubsonicError(0, err.message);
    }
    return new SubsonicError(0, err instanceof Error ? err.message : "An internal error occurred.");
  }

  function detectImage(bytes: Buffer): string {
    if (bytes.length >= 8 && bytes[0] === 0x89 && bytes[1] === 0x50) return "image/png";
    if (bytes.length >= 3 && bytes[0] === 0xff && bytes[1] === 0xd8) return "image/jpeg";
    if (bytes.length >= 12 && bytes.subarray(8, 12).toString("ascii") === "WEBP") return "image/webp";
    return "application/octet-stream";
  }

  app.route({
    method: ["GET", "POST"],
    url: "/rest/*",
    handler: handle,
  });
}
