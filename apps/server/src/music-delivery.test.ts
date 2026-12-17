import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, rmSync } from "node:fs";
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

beforeEach(async () => {
  previousModules = process.env.WHYDAH_MODULES;
  previousStorage = process.env.WHYDAH_STORAGE_DIR;
  process.env.WHYDAH_MODULES = "core,music";
  tempDir = mkdtempSync(join(tmpdir(), "whydah-music-delivery-"));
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

describe("music profiles API", () => {
  it("lists builtins, validates and manages custom profiles", async () => {
    const list = (await call("GET", "/music/profiles")).json() as { profiles: Array<{ key: string; builtin: boolean }> };
    expect(list.profiles.filter((profile) => profile.builtin)).toHaveLength(12);

    const bad = await call("POST", "/music/profiles", { name: "Bad", codec: "mp3", bitrateKbps: 999 });
    expect(bad.statusCode).toBe(400);
    const reserved = await call("POST", "/music/profiles", { name: "Original", codec: "mp3", bitrateKbps: 192 });
    expect(reserved.statusCode).toBe(400);

    const created = await call("POST", "/music/profiles", { name: "My Opus", codec: "opus", bitrateKbps: 160, keepOriginal: true });
    expect(created.statusCode).toBe(201);
    const profile = created.json().profile as { key: string; name: string; bitrateKbps: number };
    expect(profile.key).toMatch(/^custom-/);
    const duplicate = await call("POST", "/music/profiles", { name: "my opus", codec: "opus", bitrateKbps: 128 });
    expect(duplicate.statusCode).toBe(409);

    await call("PUT", "/music/preferences", { downloadProfile: profile.key });
    const updated = await call("PUT", `/music/profiles/${profile.key}`, { name: "My Opus 2", codec: "opus", bitrateKbps: 192 });
    expect(updated.statusCode).toBe(200);
    expect(updated.json().profile.name).toBe("My Opus 2");

    const removed = await call("DELETE", `/music/profiles/${profile.key}`);
    expect(removed.json().deleted).toBe(true);
    const prefs = (await call("GET", "/music/preferences")).json() as { preferences: { downloadProfile: string } };
    expect(prefs.preferences.downloadProfile).toBe("original");
    const builtinDelete = await call("DELETE", "/music/profiles/original");
    expect(builtinDelete.statusCode).toBe(400);
  });
});

describe.skipIf(!ffmpegAvailable)("music delivery", () => {
  async function registerFixture(): Promise<{ fileId: string; musicRoot: string; trackId: string }> {
    const musicRoot = join(tempDir, "storage", "Music");
    mkdirSync(musicRoot, { recursive: true });
    const fixture = join(musicRoot, "fixture.flac");
    const made = spawnSync(
      "ffmpeg",
      [
        "-y", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=2",
        "-metadata", "artist=Delivery Artist", "-metadata", "album_artist=Delivery Artist",
        "-metadata", "album=Delivery Album", "-metadata", "title=Delivery Track",
        "-metadata", "track=1/1", "-metadata", "disc=1", "-metadata", "date=2022",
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
    const files = (await call("GET", "/music/files")).json() as { items: Array<{ id: string; trackId: string }> };
    const file = files.items[0]!;
    return { fileId: file.id, musicRoot, trackId: file.trackId };
  }

  it("streams converted audio, caches it, and exports a chosen profile", async () => {
    const { fileId } = await registerFixture();
    const stream = await app.inject({
      method: "GET",
      url: `/api/v1/music/files/${fileId}/stream?format=opus&maxBitRate=96`,
      headers: { cookie: session.cookie },
    });
    expect(stream.statusCode).toBe(200);
    expect(stream.headers["content-type"]).toContain("audio/ogg");
    expect(stream.rawPayload.length).toBeGreaterThan(100);

    const unauthenticated = await app.inject({
      method: "GET",
      url: `/api/v1/music/files/${fileId}/stream`,
    });
    expect(unauthenticated.statusCode).toBe(401);

    const tokenRes = await call("GET", "/music/stream-token");
    expect(tokenRes.statusCode).toBe(200);
    const streamToken = tokenRes.json().token as string;
    expect(streamToken).toBeTruthy();
    const tokenStream = await app.inject({
      method: "GET",
      url: `/api/v1/music/files/${fileId}/stream?stream_token=${encodeURIComponent(streamToken)}`,
    });
    expect(tokenStream.statusCode).toBe(200);
    expect(tokenStream.headers["content-type"]).toContain("audio/ogg");
    expect(tokenStream.rawPayload.length).toBeGreaterThan(100);
    const forged = await app.inject({
      method: "GET",
      url: `/api/v1/music/files/${fileId}/stream?stream_token=forged`,
    });
    expect(forged.statusCode).toBe(401);

    const exportMp3 = await app.inject({
      method: "GET",
      url: `/api/v1/music/files/${fileId}/export?profile=mp3-maximum`,
      headers: { cookie: session.cookie },
    });
    expect(exportMp3.statusCode).toBe(200);
    expect(exportMp3.headers["content-type"]).toContain("audio/mpeg");
    expect(String(exportMp3.headers["content-disposition"])).toContain(".mp3");
    expect(exportMp3.rawPayload.length).toBeGreaterThan(1000);

    const exportOriginal = await app.inject({
      method: "GET",
      url: `/api/v1/music/files/${fileId}/export?profile=original`,
      headers: { cookie: session.cookie, range: "bytes=0-49" },
    });
    expect(exportOriginal.statusCode).toBe(206);
    expect(exportOriginal.headers["content-length"]).toBe("50");

    const cache = (await call("GET", "/music/cache")).json() as { limitBytes: number; entries: number };
    expect(cache.limitBytes).toBe(512 * 1024 * 1024);
    const cleared = await call("DELETE", "/music/cache");
    expect(cleared.statusCode).toBe(200);
  });

  it("queues a library conversion, publishes a variant, and leaves the original primary", async () => {
    const { fileId, trackId } = await registerFixture();
    const queued = await call("POST", "/music/conversions", { fileId, profile: "opus-high", kind: "library" });
    expect(queued.statusCode).toBe(202);
    const duplicate = await call("POST", "/music/conversions", { fileId, profile: "opus-high", kind: "library" });
    expect(duplicate.json().deduplicated).toBe(true);

    const result = await container.music.conversions.processQueue({ maxJobs: 5 });
    expect(result.completed).toBe(1);
    expect(result.failed).toBe(0);

    const files = (await call("GET", "/music/files")).json() as { items: Array<{ id: string; trackId: string; variantRole: string; variantProfile: string; relativePath: string }> };
    const variant = files.items.find((file) => file.variantRole === "variant");
    expect(variant).toBeTruthy();
    expect(variant!.variantProfile).toBe("opus-high");
    expect(variant!.trackId).toBe(trackId);
    expect(variant!.relativePath).toMatch(/\[opus-high\]\.opus$/);
    expect(existsSync(join(tempDir, "storage", "Music", variant!.relativePath))).toBe(true);
    const original = files.items.find((file) => file.id === fileId);
    expect(original?.variantRole).toBe("primary");

    const jobs = (await call("GET", "/music/conversions")).json() as { items: Array<{ state: string; message: string; outputFileId: string }> };
    expect(jobs.items[0]).toMatchObject({ state: "completed", outputFileId: variant!.id });

    const preview = await call("POST", "/music/optimize/preview", { profile: "opus-balanced", all: true });
    expect(preview.statusCode).toBe(200);
    const body = preview.json() as { entries: Array<{ fileId: string; eligible: boolean }>; eligible: number };
    expect(body.entries.some((entry) => entry.fileId === fileId && entry.eligible)).toBe(true);
    const apply = await call("POST", "/music/optimize/apply", { profile: "opus-balanced", fileIds: [fileId] });
    expect(apply.json().queued).toBe(1);
    await container.music.conversions.processQueue({ maxJobs: 5 });
  });

  it("manages admin playlists with revision checks", async () => {
    const { trackId } = await registerFixture();
    const created = await call("POST", "/music/playlists", { name: "Road Trip", trackId });
    expect(created.statusCode).toBe(201);
    let playlist = created.json().playlist as { id: string; revision: number; tracks: Array<{ id: string }> };
    expect(playlist.tracks).toHaveLength(1);
    const firstRevision = playlist.revision;

    const duplicateAdd = await call("POST", `/music/playlists/${playlist.id}/tracks`, { trackId, revision: firstRevision });
    expect(duplicateAdd.statusCode).toBe(409);

    const list = (await call("GET", "/music/playlists")).json() as { items: Array<{ id: string; trackCount: number }> };
    expect(list.items[0]).toMatchObject({ id: playlist.id, trackCount: 1 });

    const renamed = await call("PUT", `/music/playlists/${playlist.id}`, { name: "Road Trip 2", revision: firstRevision });
    expect(renamed.statusCode).toBe(200);
    playlist = renamed.json().playlist;
    const stale = await call("PUT", `/music/playlists/${playlist.id}`, { name: "Stale", revision: firstRevision });
    expect(stale.statusCode).toBe(409);

    const removedTrack = await call("DELETE", `/music/playlists/${playlist.id}/tracks`, { trackId, revision: playlist.revision });
    expect(removedTrack.statusCode).toBe(200);
    expect(removedTrack.json().playlist.tracks).toHaveLength(0);

    const deleted = await call("DELETE", `/music/playlists/${playlist.id}`, { revision: removedTrack.json().playlist.revision });
    expect(deleted.statusCode).toBe(200);
  });
});
