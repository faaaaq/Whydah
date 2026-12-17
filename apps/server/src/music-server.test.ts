import { spawnSync } from "node:child_process";
import { createHash } from "node:crypto";
import { mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { FastifyInstance } from "fastify";
import { buildApp } from "./app.js";
import { createContainer, type Container } from "./container.js";
import { registerJobs } from "./jobs/index.js";

function hasTool(bin: string): boolean {
  try {
    return spawnSync(bin, ["-version"], { stdio: "ignore" }).status === 0;
  } catch {
    return false;
  }
}
const ffmpegAvailable = hasTool("ffmpeg") && hasTool("ffprobe");

let container: Container;
let app: FastifyInstance;
let session: { cookie: string; csrf: string };
let tempDir: string;
let previousModules: string | undefined;
let previousStorage: string | undefined;

function call(method: "GET" | "POST" | "PUT" | "DELETE", url: string, payload?: unknown) {
  return app.inject({
    method,
    url: `/api/v1${url}`,
    headers: { cookie: session.cookie, "x-whydah-csrf": session.csrf },
    payload: payload as never,
  });
}

function subsonic(query: Record<string, string | number | undefined>, extra: { headers?: Record<string, string> } = {}) {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value !== undefined) params.set(key, String(value));
  }
  return app.inject({ method: "GET", url: `/rest/ping.view?${params.toString()}`, headers: extra.headers });
}

function subsonicAction(action: string, query: Record<string, string | number | undefined>, extra: { headers?: Record<string, string> } = {}) {
  const params = new URLSearchParams();
  for (const [key, value] of Object.entries(query)) {
    if (value !== undefined) params.set(key, String(value));
  }
  return app.inject({ method: "GET", url: `/rest/${action}.view?${params.toString()}`, headers: extra.headers });
}

beforeEach(async () => {
  previousModules = process.env.WHYDAH_MODULES;
  previousStorage = process.env.WHYDAH_STORAGE_DIR;
  process.env.WHYDAH_MODULES = "core,music,music-server";
  tempDir = mkdtempSync(join(tmpdir(), "whydah-music-server-"));
  process.env.WHYDAH_STORAGE_DIR = join(tempDir, "storage");
  mkdirSync(join(tempDir, "storage"), { recursive: true });
  container = await createContainer({
    host: "127.0.0.1",
    port: 0,
    dataDir: join(tempDir, "data"),
    configDir: join(tempDir, "config"),
    db: { driver: "sqlite", url: join(tempDir, "test.db") },
    logLevel: "silent",
    vpnIsolated: false,
    ffprobePath: "ffprobe",
    ffmpegPath: "ffmpeg",
    mkvpropeditPath: "mkvpropedit",
    mkvmergePath: "mkvmerge",
    mkvextractPath: "mkvextract",
    staticDir: undefined,
  });
  container.jobs.registerAll(registerJobs(container));
  app = await buildApp(container, { logger: false, serveStatic: false });
  const res = await app.inject({ method: "POST", url: "/api/v1/auth/setup", payload: { username: "admin", password: "adminadmin" } });
  const body = res.json();
  const setCookie = res.headers["set-cookie"];
  const cookie = (Array.isArray(setCookie) ? setCookie[0]! : String(setCookie)).split(";")[0]!;
  session = { cookie, csrf: body.csrfToken };
});

afterEach(async () => {
  await app.close();
  await container.db.close();
  if (previousModules === undefined) delete process.env.WHYDAH_MODULES;
  else process.env.WHYDAH_MODULES = previousModules;
  if (previousStorage === undefined) delete process.env.WHYDAH_STORAGE_DIR;
  else process.env.WHYDAH_STORAGE_DIR = previousStorage;
  rmSync(tempDir, { recursive: true, force: true });
});

async function enableServer(): Promise<void> {
  const res = await call("PUT", "/music/server", { enabled: true, revision: 1 });
  expect(res.statusCode).toBe(200);
}

async function createListener(opts: { streamQuality?: string } = {}): Promise<{ id: string; username: string; password: string; fileId?: string; albumId?: string; artistId?: string }> {
  const userRes = await call("POST", "/users", { username: "listener", password: "password123", role: "user" });
  expect([200, 201]).toContain(userRes.statusCode);
  const userId = userRes.json().id as string;
  const created = await call("POST", "/music/server/users", { userId, username: "listener", ...(opts.streamQuality ? { streamQuality: opts.streamQuality } : {}) });
  expect(created.statusCode).toBe(201);
  const password = created.json().password as string;
  return { id: created.json().user.id, username: "listener", password };
}

async function registerFixture(): Promise<{ fileId: string; albumId: string; artistId: string }> {
  const musicRoot = join(tempDir, "storage", "Music");
  mkdirSync(musicRoot, { recursive: true });
  const fixture = join(musicRoot, "fixture.flac");
  const made = spawnSync(
    "ffmpeg",
    [
      "-y", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=1",
      "-metadata", "artist=Subsonic Artist", "-metadata", "album_artist=Subsonic Artist",
      "-metadata", "album=Subsonic Album", "-metadata", "title=Subsonic Song",
      "-metadata", "track=1/1", "-metadata", "disc=1", "-metadata", "date=2020",
      fixture,
    ],
    { encoding: "utf8" },
  );
  if (made.status !== 0) throw new Error(made.stderr);
  await call("POST", "/music/roots", { path: musicRoot });
  const scanRes = await call("POST", "/music/scans", { roots: [musicRoot] });
  const scanId = scanRes.json().scan.id as string;
  await container.music.runScanWalk(scanId);
  await container.music.runFinalize(scanId);
  const files = (await call("GET", "/music/files")).json() as { items: Array<{ id: string; albumId: string; artistId: string; trackId: string }> };
  return { fileId: files.items[0]!.id, albumId: files.items[0]!.albumId, artistId: files.items[0]!.artistId };
}

describe("music server administration", () => {
  it("manages settings with revisions and named/legacy credentials", async () => {
    const settings = await call("GET", "/music/server");
    expect(settings.json().settings).toEqual({ enabled: false, revision: 1 });
    const stale = await call("PUT", "/music/server", { enabled: true, revision: 99 });
    expect(stale.statusCode).toBe(409);
    await enableServer();
    const after = (await call("GET", "/music/server")).json();
    expect(after.settings.enabled).toBe(true);

    const emptyUsers = await call("GET", "/music/server/users");
    expect(emptyUsers.json().users).toEqual([]);
    expect(emptyUsers.json().tokenConfigured).toBe(false);

    const listener = await createListener();
    expect(listener.password).toHaveLength(20);
    const row = await container.db.raw.get<{ password_enc: string }>(`SELECT password_enc FROM music_server_users WHERE id = ?`, [listener.id]);
    expect(row?.password_enc).toMatch(/^v1:/);

    const token = await call("POST", "/music/server/token");
    expect(token.statusCode).toBe(200);
    expect(token.json().token).toHaveLength(20);
    const list = await call("GET", "/music/server/users");
    expect(list.json().tokenConfigured).toBe(true);
    expect(JSON.stringify(list.json())).not.toContain(listener.password);
  });
});

describe("subsonic endpoint", () => {
  it("requires an enabled server and valid credentials", async () => {
    const disabled = await subsonic({ u: "listener", p: "password123", v: "1.16.1", c: "test", f: "json" });
    expect(disabled.json()["subsonic-response"].error.code).toBe(40);

    await enableServer();
    await createListener();
    const bad = await subsonic({ u: "listener", p: "wrong-password", v: "1.16.1", c: "test", f: "json" });
    expect(bad.json()["subsonic-response"].error.code).toBe(40);
    const missing = await subsonic({ u: "listener", v: "1.16.1", c: "test", f: "json" });
    expect(missing.json()["subsonic-response"].error.code).toBe(40);
  });

  it("returns JSON and XML envelopes with the supported API version", async () => {
    await enableServer();
    const listener = await createListener();
    const json = await subsonic({ u: listener.username, p: listener.password, v: "1.16.1", c: "test", f: "json" });
    expect(json.json()["subsonic-response"]).toMatchObject({ status: "ok", version: "1.16.1", type: "Whydah", openSubsonic: true });

    const xml = await subsonic({ u: listener.username, p: listener.password, v: "1.16.1", c: "test" });
    expect(String(xml.headers["content-type"])).toContain("application/xml");
    expect(xml.body).toContain('xmlns="http://subsonic.org/restapi"');
    expect(xml.body).toContain('status="ok"');

    const salt = "abc123";
    const token = createHash("md5").update(listener.password + salt).digest("hex");
    const md5 = await subsonic({ u: listener.username, t: token, s: salt, v: "1.16.1", c: "test", f: "json" });
    expect(md5.json()["subsonic-response"].status).toBe("ok");

    const unknown = await subsonicAction("notARealAction", { u: listener.username, p: listener.password, f: "json" });
    expect(unknown.json()["subsonic-response"].error.code).toBe(0);
  });

  it("reports module-disabled /rest requests as failed", async () => {
    await app.close();
    await container.db.close();
    // Re-create the container without music-server.
    process.env.WHYDAH_MODULES = "core,music";
    tempDir = mkdtempSync(join(tmpdir(), "whydah-music-server-off-"));
    process.env.WHYDAH_STORAGE_DIR = join(tempDir, "storage");
    mkdirSync(join(tempDir, "storage"), { recursive: true });
    container = await createContainer({
      host: "127.0.0.1", port: 0, dataDir: join(tempDir, "data"), configDir: join(tempDir, "config"),
      db: { driver: "sqlite", url: join(tempDir, "test.db") }, logLevel: "silent", vpnIsolated: false,
      ffprobePath: "ffprobe", ffmpegPath: "ffmpeg", mkvpropeditPath: "mkvpropedit", mkvmergePath: "mkvmerge", mkvextractPath: "mkvextract", staticDir: undefined,
    });
    app = await buildApp(container, { logger: false, serveStatic: false });
    const res = await subsonic({ u: "x", p: "y", v: "1.16.1", c: "test", f: "json" });
    expect(res.json()["subsonic-response"].error.message).toContain("disabled");
  });

  it.skipIf(!ffmpegAvailable)("browses, searches, streams with range, and records per-user state", async () => {
    await enableServer();
    const listener = await createListener({ streamQuality: "original" });
    const fixture = await registerFixture();
    const auth = { u: listener.username, p: listener.password, v: "1.16.1", c: "test", f: "json" };

    const ping = await subsonicAction("ping", auth);
    expect(ping.json()["subsonic-response"].status).toBe("ok");

    const artistsRes = await subsonicAction("getArtists", auth);
    const artists = artistsRes.json()["subsonic-response"].artists;
    const artist = artists.index[0].artist[0];
    expect(artist.name).toBe("Subsonic Artist");
    expect(artist.id).toBe(`ar${fixture.artistId}`);

    const artistRes = await subsonicAction("getArtist", { ...auth, id: artist.id });
    expect(artistRes.json()["subsonic-response"].artist.album[0].name).toBe("Subsonic Album");

    const albumRes = await subsonicAction("getAlbum", { ...auth, id: `al${fixture.albumId}` });
    const album = albumRes.json()["subsonic-response"].album;
    expect(album.song[0].title).toBe("Subsonic Song");
    expect(album.song[0].id).toBe(`tr${fixture.fileId}`);
    expect(album.song[0].suffix).toBe("flac");

    const search = await subsonicAction("search3", { ...auth, query: "Subsonic" });
    expect(search.json()["subsonic-response"].searchResult3.song).toHaveLength(1);

    const directory = await subsonicAction("getMusicDirectory", { ...auth, id: "1" });
    expect(directory.json()["subsonic-response"].directory.child[0].title).toBe("Subsonic Artist");

    const indexes = await subsonicAction("getIndexes", auth);
    expect(indexes.json()["subsonic-response"].indexes.index[0].name).toBe("S");

    const albumList = await subsonicAction("getAlbumList2", { ...auth, type: "alphabeticalByName", size: 10 });
    expect(albumList.json()["subsonic-response"].albumList2.album).toHaveLength(1);

    // Range stream as the original file (per-account original quality).
    const rangeStream = await subsonicAction("stream", { ...auth, id: `tr${fixture.fileId}` }, { headers: { range: "bytes=0-99" } });
    expect(rangeStream.statusCode).toBe(206);
    expect(String(rangeStream.headers["content-range"])).toMatch(/^bytes 0-99\/\d+$/);
    expect(rangeStream.headers["content-length"]).toBe("100");

    // Star, rate, scrobble, now-playing.
    const star = await subsonicAction("star", { ...auth, id: `tr${fixture.fileId}` });
    expect(star.json()["subsonic-response"].status).toBe("ok");
    const starred = await subsonicAction("getStarred2", auth);
    expect(starred.json()["subsonic-response"].starred2.song[0].id).toBe(`tr${fixture.fileId}`);
    const rating = await subsonicAction("setrating", { ...auth, id: `tr${fixture.fileId}`, rating: 5 });
    expect(rating.json()["subsonic-response"].status).toBe("ok");
    const songRes = await subsonicAction("getSong", { ...auth, id: `tr${fixture.fileId}` });
    expect(songRes.json()["subsonic-response"].song).toMatchObject({ starred: expect.any(String), userRating: 5, playCount: 0 });

    const nowPlaying = await subsonicAction("scrobble", { ...auth, id: `tr${fixture.fileId}`, submission: "false", time: Date.now() });
    expect(nowPlaying.json()["subsonic-response"].status).toBe("ok");
    const playing = await subsonicAction("getNowPlaying", auth);
    expect(playing.json()["subsonic-response"].nowPlaying.entry[0].username).toBe("listener");
    const scrobble = await subsonicAction("scrobble", { ...auth, id: `tr${fixture.fileId}`, submission: "true", time: Math.floor(Date.now() / 1000) });
    expect(scrobble.json()["subsonic-response"].status).toBe("ok");
    const played = await subsonicAction("getSong", { ...auth, id: `tr${fixture.fileId}` });
    expect(played.json()["subsonic-response"].song).toMatchObject({ playCount: 1, userRating: 5 });
    const unstar = await subsonicAction("unstar", { ...auth, id: `tr${fixture.fileId}` });
    expect(unstar.json()["subsonic-response"].status).toBe("ok");

    // Playlists and queues.
    const created = await subsonicAction("createplaylist", { ...auth, name: "Favorites", songId: `tr${fixture.fileId}` });
    const playlist = created.json()["subsonic-response"].playlist;
    expect(playlist.name).toBe("Favorites");
    expect(playlist.entry).toHaveLength(1);
    const list = await subsonicAction("getPlaylists", auth);
    expect(list.json()["subsonic-response"].playlists.playlist[0].id).toBe(playlist.id);
    const fetched = await subsonicAction("getPlaylist", { ...auth, id: playlist.id });
    expect(fetched.json()["subsonic-response"].playlist.entry[0].id).toBe(`tr${fixture.fileId}`);
    const updated = await subsonicAction("updateplaylist", { ...auth, playlistId: playlist.id, name: "Favourites" });
    expect(updated.json()["subsonic-response"].status).toBe("ok");
    const deleted = await subsonicAction("deleteplaylist", { ...auth, id: playlist.id });
    expect(deleted.json()["subsonic-response"].status).toBe("ok");

    const saveQueue = await subsonicAction("saveplayqueuebyindex", { ...auth, id: `tr${fixture.fileId}`, currentIndex: 0, position: 5000 });
    expect(saveQueue.json()["subsonic-response"].status).toBe("ok");
    const queue = await subsonicAction("getPlayQueueByIndex", auth);
    expect(queue.json()["subsonic-response"].playQueueByIndex).toMatchObject({ currentIndex: 0, position: 5000 });
    expect(queue.json()["subsonic-response"].playQueueByIndex.entry[0].id).toBe(`tr${fixture.fileId}`);

    const user = await subsonicAction("getUser", auth);
    expect(user.json()["subsonic-response"].user).toMatchObject({ username: "listener", downloadRole: true, playlistRole: true });
  });

  it.skipIf(!ffmpegAvailable)("enforces roles, legacy token limits, and transcoded streams", async () => {
    await enableServer();
    const listener = await createListener();
    const fixture = await registerFixture();
    const auth = { u: listener.username, p: listener.password, v: "1.16.1", c: "test", f: "json" };

    // Default streaming quality converts to Opus; no range for live conversion.
    const stream = await subsonicAction("stream", { ...auth, id: `tr${fixture.fileId}` });
    expect(stream.statusCode).toBe(200);
    expect(String(stream.headers["content-type"])).toContain("audio/ogg");
    expect(stream.headers["accept-ranges"]).toBe("none");

    // Revoke download permission.
    const updated = await call("PUT", `/music/server/users/${listener.id}`, { downloadRole: false });
    expect(updated.statusCode).toBe(200);
    const denied = await subsonicAction("stream", { ...auth, id: `tr${fixture.fileId}` });
    expect(denied.json()["subsonic-response"].error.code).toBe(50);

    // Legacy shared token: runs reads, refuses per-user state writes.
    const tokenRes = await call("POST", "/music/server/token");
    const token = tokenRes.json().token as string;
    const legacyAuth = { u: "legacy-client", p: token, v: "1.16.1", c: "test", f: "json" };
    const legacyPing = await subsonicAction("ping", legacyAuth);
    expect(legacyPing.json()["subsonic-response"].status).toBe("ok");
    const legacyStar = await subsonicAction("star", { ...legacyAuth, id: `tr${fixture.fileId}` });
    expect(legacyStar.json()["subsonic-response"].error.code).toBe(50);
    const legacyQueue = await subsonicAction("getPlayQueue", legacyAuth);
    expect(legacyQueue.json()["subsonic-response"].playQueue.entry).toEqual([]);

    // Disabling the shared token rejects it.
    await call("DELETE", "/music/server/token");
    const afterDelete = await subsonicAction("ping", legacyAuth);
    expect(afterDelete.json()["subsonic-response"].error.code).toBe(40);
  });
});
