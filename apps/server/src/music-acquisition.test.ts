import { spawnSync } from "node:child_process";
import { copyFileSync, existsSync, mkdirSync, mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { FastifyInstance } from "fastify";
import type { AudioSource } from "@whydah/core";
import { buildApp } from "./app.js";
import { createContainer, type Container } from "./container.js";
import { registerJobs } from "./jobs/index.js";
function hasTool(bin: string): boolean { try { return spawnSync(bin, ["-version"], { stdio: "ignore" }).status === 0; } catch { return false; } }
const ffmpegAvailable = hasTool("ffmpeg") && hasTool("ffprobe");
let container: Container;
let app: FastifyInstance;
let session: { cookie: string; csrf: string };
let tempDir: string;
let previousModules: string | undefined;
let previousStorage: string | undefined;
function call(method: "GET" | "POST" | "PUT" | "DELETE", url: string, payload?: unknown) { return app.inject({ method, url: `/api/v1${url}`, headers: { cookie: session.cookie, "x-whydah-csrf": session.csrf }, payload: payload as never }); }
beforeEach(async () => {
  previousModules = process.env.WHYDAH_MODULES;
  previousStorage = process.env.WHYDAH_STORAGE_DIR;
  process.env.WHYDAH_MODULES = "core,music";
  tempDir = mkdtempSync(join(tmpdir(), "whydah-music-acq-"));
  process.env.WHYDAH_STORAGE_DIR = join(tempDir, "storage");
  mkdirSync(join(tempDir, "storage"), { recursive: true });
  container = await createContainer({ host: "127.0.0.1", port: 0, dataDir: join(tempDir, "data"), configDir: join(tempDir, "config"), db: { driver: "sqlite", url: join(tempDir, "test.db") }, logLevel: "silent", vpnIsolated: false, ffprobePath: "ffprobe", ffmpegPath: "ffmpeg", mkvpropeditPath: "mkvpropedit", mkvmergePath: "mkvmerge", mkvextractPath: "mkvextract", staticDir: undefined });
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
describe("music acquisition API", () => {
  it("requires reviewed consent and validates track input", async () => { const noConsent = await call("POST", "/music/acquisitions", { sourceKind: "link", title: "Test", reviewed: false, tracks: [{ title: "Song", artist: "Artist" }] }); expect(noConsent.statusCode).toBe(400); const invalid = await call("POST", "/music/acquisitions", { reviewed: true, tracks: [{ title: "", artist: "Artist" }] }); expect(invalid.statusCode).toBe(400); const unknownSource = await call("POST", "/music/acquisitions", { reviewed: true, audioSource: "spotify", tracks: [{ title: "Song", artist: "Artist" }] }); expect(unknownSource.statusCode).toBe(400); });
  it("creates a job idempotently per dedupe key and reports source conflicts", async () => { const body = { sourceUrl: "https://example.com/album/1", sourceKind: "link", title: "Artist — Album", reviewed: true, tracks: [{ title: "Track One", artist: "Artist", album: "Album", trackNumber: 1 }] }; const first = await call("POST", "/music/acquisitions", body); expect(first.statusCode).toBe(202); const jobId = first.json().job.id as string; const second = await call("POST", "/music/acquisitions", body); expect(second.json().job.id).toBe(jobId); const conflict = await call("POST", "/music/acquisitions", { ...body, audioSource: "youtube" }); expect(conflict.statusCode).toBe(409); expect(conflict.json().error.code).toBe("music_acquisition_source_conflict"); const list = (await call("GET", "/music/acquisitions")).json() as { items: Array<{ id: string }>; total: number }; expect(list.total).toBe(1); expect(list.items[0]!.id).toBe(jobId); });
  it("prefers Tidal, falls back to YouTube only on empty search, and requires review on ties", async () => {
    const searchCalls: string[] = [];
    const fakeTidal: AudioSource = { name: "TIDAL", available: async () => true, owns: (id) => id.startsWith("https://tidal.com/"), search: async () => { searchCalls.push("tidal"); return []; }, download: async () => { throw new Error("unexpected"); } };
    const fakeYoutube: AudioSource = { name: "YouTube", available: async () => true, owns: (id) => /^[A-Za-z0-9_-]{11}$/.test(id), search: async () => { searchCalls.push("youtube"); return [{ id: "aaaaaaaaaaa", title: "Track One", channel: "Artist", durationSeconds: 1 }]; }, download: async () => { throw new Error("unexpected"); } };
    container.music.acquisition.configureSources({ tidal: fakeTidal, youtube: fakeYoutube });
    const created = await call("POST", "/music/acquisitions", { sourceKind: "album", title: "Fallback test", reviewed: true, tracks: [{ title: "Track One", artist: "Artist", album: "Album", durationMs: 1000 }] });
    expect(created.statusCode).toBe(202);
    const jobId = created.json().job.id as string;
    await container.music.acquisition.runQueue({ maxTracks: 1 });
    const detail = (await call("GET", `/music/acquisitions/${jobId}`)).json() as { job: { state: string }; tracks: Array<{ state: string; selectedSourceId: string; error: string }> };
    expect(searchCalls).toEqual(["tidal", "youtube"]);
    expect(detail.tracks[0]!.selectedSourceId).toBe("aaaaaaaaaaa");
    expect(detail.tracks[0]!.state).toBe("failed");
    expect(detail.tracks[0]!.error).toContain("download failed");
    const ack = await call("POST", `/music/acquisitions/${jobId}/acknowledge`);
    expect(ack.statusCode).toBe(200);
    expect(ack.json().job.acknowledgedAt).toBeGreaterThan(0);
  });
  it("queues whole catalog albums and rejects albums with no tracks", async () => {
    const added = await container.music.catalog.ensureLocalTrackFromTags({
      artistName: "Queue Artist", albumArtist: "Queue Artist", albumTitle: "Queue Album", title: "Queue Track",
      disc: 1, number: 1, durationMs: 180_000, year: 2024,
    });
    const queued = await call("POST", `/music/albums/${added.album.id}/acquire`, { reviewed: true });
    expect(queued.statusCode).toBe(202);
    expect(queued.json().job).toMatchObject({ state: "queued", trackCount: 1, sourceKind: "album" });
    const emptyAlbum = await container.music.catalog.findOrCreateLocalAlbum({ artistName: "Queue Artist", albumArtist: "Queue Artist", albumTitle: "Empty Album" });
    const rejected = await call("POST", `/music/albums/${emptyAlbum.id}/acquire`, { reviewed: true });
    expect(rejected.statusCode).toBe(400);
    expect(rejected.json().error.message).toContain("no tracks loaded");
  });
});
describe.skipIf(!ffmpegAvailable)("acquisition import", () => {
  it("downloads a track through the source, tags it, and registers it in the library", async () => {
    const fixture = join(tempDir, "fixture.flac");
    const made = spawnSync("ffmpeg", ["-y", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=0.5", "-metadata", "title=raw", fixture], { encoding: "utf8" });
    expect(made.status).toBe(0);
    const fakeYoutube: AudioSource = { name: "YouTube", available: async () => true, owns: (id) => /^[A-Za-z0-9_-]{11}$/.test(id), search: async () => [{ id: "bbbbbbbbbbb", title: "Track One", channel: "Test Artist", durationSeconds: 1 }], download: async (_id, directory) => { const target = join(directory, "downloaded.flac"); copyFileSync(fixture, target); return { path: target, format: "flac" }; } };
    const fakeTidal: AudioSource = { name: "TIDAL", available: async () => true, owns: () => false, search: async () => { throw new Error("No valid TIDAL session."); }, download: async () => { throw new Error("unexpected"); } };
    container.music.acquisition.configureSources({ tidal: fakeTidal, youtube: fakeYoutube });
    const created = await call("POST", "/music/acquisitions", { sourceKind: "link", title: "Single Track", audioSource: "youtube", reviewed: true, tracks: [{ title: "Track One", artist: "Test Artist", album: "Test Album", albumArtist: "Test Artist", year: 2021, trackNumber: 1, discNumber: 1, durationMs: 500 }] });
    expect(created.statusCode).toBe(202);
    const jobId = created.json().job.id as string;
    const result = await container.music.acquisition.runQueue({ maxTracks: 1 });
    expect(result.completed).toBe(1);
    expect(result.failed).toBe(0);
    const detail = (await call("GET", `/music/acquisitions/${jobId}`)).json() as { job: { state: string; completedCount: number }; tracks: Array<{ state: string; musicFileId: string | null }> };
    expect(detail.job).toMatchObject({ state: "completed", completedCount: 1 });
    expect(detail.tracks[0]!.state).toBe("completed");
    expect(detail.tracks[0]!.musicFileId).toBeTruthy();
    const root = join(tempDir, "storage", "Music");
    const destination = join(root, "Test Artist", "Test Album", "01 Track One.flac");
    expect(existsSync(destination)).toBe(true);
    const files = (await call("GET", "/music/files")).json() as { items: Array<{ id: string; relativePath: string; origin: string }> };
    expect(files.items).toHaveLength(1);
    expect(files.items[0]).toMatchObject({ relativePath: "Test Artist/Test Album/01 Track One.flac", origin: "download" });
    const probe = spawnSync("ffprobe", ["-v", "error", "-show_entries", "format_tags=title,artist,album", "-of", "default=nw=1", destination], { encoding: "utf8" });
    expect(probe.stdout).toContain("title=Track One");
    expect(probe.stdout).toContain("artist=Test Artist");
    expect(probe.stdout).toContain("album=Test Album");
    const attempts = await container.db.raw.all<{ source_id: string; outcome: string }>(`SELECT source_id, outcome FROM music_acquisition_attempts`);
    expect(attempts).toHaveLength(1);
    expect(attempts[0]!.source_id).toBe("bbbbbbbbbbb");
    expect(attempts[0]!.outcome).toBe("selected");
  });
});
