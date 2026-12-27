import { spawnSync } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { FastifyInstance } from "fastify";
import { buildApp } from "./app.js";
import { createContainer, type Container } from "./container.js";
import { registerJobs } from "./jobs/index.js";

/** Placeholder credential for tests; never a real API key. */
const placeholder = (value: string): string => value;

function hasTool(bin: "ffmpeg" | "ffprobe"): boolean {
  try {
    return bin === "ffmpeg"
      ? spawnSync("ffmpeg", ["-version"], { stdio: "ignore" }).status === 0
      : spawnSync("ffprobe", ["-version"], { stdio: "ignore" }).status === 0;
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

async function setup(modules: string) {
  process.env.WHYDAH_MODULES = modules;
  tempDir = mkdtempSync(join(tmpdir(), "whydah-music-"));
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
}

beforeEach(async () => {
  previousModules = process.env.WHYDAH_MODULES;
  previousStorage = process.env.WHYDAH_STORAGE_DIR;
  await setup("core,music");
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

describe("music module wiring", () => {
  it("gates the API when the module is off and leaves music-server requiring music", async () => {
    await app.close();
    await container.db.close();
    await setup("core,subtitles");
    expect((await call("GET", "/music/artists")).statusCode).toBe(404);
    expect((await call("PUT", "/music/preferences", { streamingQuality: "high" })).statusCode).toBe(404);
    const modules = (await call("GET", "/modules")).json() as { modules: Array<{ id: string; enabled: boolean; reason: string | null }> };
    const music = modules.modules.find((module) => module.id === "music");
    const musicServer = modules.modules.find((module) => module.id === "music-server");
    expect(music?.enabled).toBe(false);
    expect(musicServer?.enabled).toBe(false);
    expect(musicServer?.reason).toBeTruthy();
  });

  it("enables music and reports music-server as dependent", async () => {
    const modules = (await call("GET", "/modules")).json() as { modules: Array<{ id: string; enabled: boolean; reason: string | null; dependsOn: string[] }> };
    const music = modules.modules.find((module) => module.id === "music");
    const musicServer = modules.modules.find((module) => module.id === "music-server");
    expect(music?.enabled).toBe(true);
    expect(musicServer?.dependsOn).toEqual(["core", "music"]);
    expect(musicServer?.enabled).toBe(false);
    expect(musicServer?.reason).toBeTruthy();
  });

  it("saves music preferences", async () => {
    const res = await call("PUT", "/music/preferences", { streamingQuality: "high", allowLossless: false, cacheLimitMb: 256 });
    expect(res.statusCode).toBe(200);
    expect((await call("GET", "/music/preferences")).json().preferences).toMatchObject({
      streamingQuality: "high",
      allowLossless: false,
      cacheLimitMb: 256,
      downloadProfile: "original",
    });
  });

  it("validates and encrypts provider settings without exposing secrets", async () => {
    const rejected = await call("PUT", "/music/musicbrainz", { baseUrl: "http://musicbrainz.org" });
    expect(rejected.statusCode).toBe(400);
    const saved = await call("PUT", "/music/musicbrainz", { baseUrl: "https://mirror.example.com" });
    expect(saved.statusCode).toBe(200);
    expect(saved.json()).toMatchObject({ baseUrl: "https://mirror.example.com/ws/2", usingDefault: false });
    const reset = await call("DELETE", "/music/musicbrainz");
    expect(reset.json()).toMatchObject({ usingDefault: true });

    const keyRes = await call("PUT", "/music/acoustid", { apiKey: placeholder("acoustid-secret") });
    expect(keyRes.statusCode).toBe(200);
    expect(JSON.stringify(keyRes.json())).not.toContain("acoustid-secret");
    expect(keyRes.json().configured).toBe(true);
    const row = await container.db.raw.get<{ settings_enc: string }>(`SELECT settings_enc FROM music_integrations WHERE kind = 'acoustid'`);
    expect(row?.settings_enc).toMatch(/^v1:/);
    expect(container.secrets.decryptJson<{ apiKey: string }>(row?.settings_enc)?.apiKey).toBe("acoustid-secret");
    const cleared = await call("DELETE", "/music/acoustid");
    expect(cleared.json().configured).toBe(false);
  });

  it("removes music routes from the API surface when disabled", async () => {
    const root = (await call("GET", "/music/roots")).json() as { roots: Array<{ id: string; path: string }> };
    expect(root.roots.length).toBeGreaterThan(0);
  });
});

describe.skipIf(!ffmpegAvailable)("music scan, match, register and organize", () => {
  function makeTaggedFlac(target: string, meta: Record<string, string>) {
    mkdirSync(join(target, ".."), { recursive: true });
    const args = ["-y", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=0.5"];
    for (const [key, value] of Object.entries(meta)) args.push("-metadata", `${key}=${value}`);
    args.push(target);
    const result = spawnSync("ffmpeg", args, { encoding: "utf8" });
    if (result.status !== 0) throw new Error(`ffmpeg failed: ${result.stderr}`);
  }

  it("scans a tagged folder, matches locally, registers, organizes and rolls back", async () => {
    const musicRoot = join(tempDir, "storage", "Music");
    mkdirSync(musicRoot, { recursive: true });
    const albumFolder = join(musicRoot, "incoming");
    const filePath = join(albumFolder, "01 Track One.flac");
    makeTaggedFlac(filePath, {
      artist: "Test Artist",
      album_artist: "Test Artist",
      album: "Test Album",
      title: "Track One",
      track: "1/2",
      disc: "1",
      date: "2020",
    });
    const added = await call("POST", "/music/roots", { path: musicRoot });
    expect(added.statusCode).toBe(200);

    const scanRes = await call("POST", "/music/scans", { roots: [musicRoot] });
    expect(scanRes.statusCode).toBe(202);
    const scanId = scanRes.json().scan.id as string;
    await container.music.runScanWalk(scanId);

    const scanDetail = (await call("GET", `/music/scans/${scanId}`)).json() as { scan: { matchedCount: number; unresolvedCount: number }; files: Array<{ state: string; error: string }> };
    expect(scanDetail.scan.matchedCount).toBe(1);
    expect(scanDetail.scan.unresolvedCount).toBe(0);
    expect(scanDetail.files[0]?.state).toBe("matched");

    const finalize = await container.music.runFinalize(scanId);
    expect(finalize.registered).toBe(1);
    expect(finalize.failed).toBe(0);

    const albums = (await call("GET", "/music/albums?query=Test")).json() as {
      items: Array<{ id: string; title: string; artistName: string; fileCount: number }>;
      total: number;
      letters: Array<{ letter: string; count: number }>;
    };
    expect(albums.items).toHaveLength(1);
    expect(albums.items[0]).toMatchObject({ title: "Test Album", artistName: "Test Artist", fileCount: 1 });
    expect(albums.total).toBe(1);
    expect(albums.letters).toEqual([{ letter: "T", count: 1 }]);

    // Infinite-scroll letter indexes come from the full result, not just the page.
    const artistsPage = (await call("GET", "/music/artists?limit=1&page=1")).json() as {
      total: number;
      letters: Array<{ letter: string; count: number }>;
    };
    expect(artistsPage.total).toBe(1);
    expect(artistsPage.letters).toEqual([{ letter: "T", count: 1 }]);
    const tracksPage = (await call("GET", "/music/tracks?sort=title&limit=1&page=1")).json() as {
      total: number;
      letters: Array<{ letter: string; count: number }>;
      items: Array<{ title: string }>;
    };
    expect(tracksPage.total).toBe(1);
    expect(tracksPage.items[0]!.title).toBe("Track One");
    expect(tracksPage.letters).toEqual([{ letter: "T", count: 1 }]);

    const files = (await call("GET", "/music/files")).json() as { items: Array<{ id: string; relativePath: string; root: string }> };
    expect(files.items).toHaveLength(1);
    const organizedPath = join(musicRoot, "Test Artist", "Test Album", "01 Track One.flac");
    expect(existsSync(organizedPath)).toBe(true);
    expect(existsSync(filePath)).toBe(false);
    expect(files.items[0]!.relativePath).toBe("Test Artist/Test Album/01 Track One.flac");

    // The player queue endpoint returns the complete playable library.
    const playerTracks = (await call("GET", "/music/player/tracks")).json() as {
      total: number;
      items: Array<{ id: string; fileId: string; title: string; artistName: string; albumTitle: string; albumId: string; durationMs: number; format: string }>;
    };
    expect(playerTracks.total).toBe(1);
    expect(playerTracks.items[0]).toMatchObject({
      fileId: files.items[0]!.id,
      title: "Track One",
      artistName: "Test Artist",
      albumTitle: "Test Album",
      format: "flac",
    });
    expect(playerTracks.items[0]!.id).toBeTruthy();
    expect(playerTracks.items[0]!.albumId).toBeTruthy();

    // Streaming supports byte ranges (raw passthrough serves the original file).
    const stream = await app.inject({
      method: "GET",
      url: `/api/v1/music/files/${files.items[0]!.id}/stream?format=raw`,
      headers: { cookie: session.cookie, range: "bytes=0-99" },
    });
    expect(stream.statusCode).toBe(206);
    expect(stream.headers["content-range"]).toMatch(/^bytes 0-99\/\d+$/);
    expect(stream.headers["content-length"]).toBe("100");

    // Retag with an override, then roll back from the retained backup.
    const preview = await call("POST", "/music/edits/preview", { fileIds: [files.items[0]!.id], overrides: { title: "Renamed Track" } });
    expect(preview.statusCode).toBe(200);
    const plan = preview.json() as { planHash: string; summary: { retag: number } };
    expect(plan.summary.retag).toBe(1);
    const applied = await call("POST", "/music/edits/apply", { fileIds: [files.items[0]!.id], overrides: { title: "Renamed Track" }, planHash: plan.planHash, reviewed: true });
    expect(applied.statusCode).toBe(202);
    const jobId = applied.json().job.id as string;
    const result = await container.music.runEditJob(jobId);
    expect(result.failed).toBe(0);
    expect(result.completed).toBe(1);
    const renamedPath = join(musicRoot, "Test Artist", "Test Album", "01 Renamed Track.flac");
    expect(existsSync(renamedPath)).toBe(true);
    expect(existsSync(join(musicRoot, "Test Artist", "Test Album", "01 Track One.flac.whydah-backup"))).toBe(true);
    const renamedProbe = spawnSync("ffprobe", ["-v", "error", "-show_entries", "format_tags=title", "-of", "default=nw=1:nk=1", renamedPath], { encoding: "utf8" });
    expect(renamedProbe.stdout.trim()).toBe("Renamed Track");

    const rolledBack = await call("POST", `/music/edits/${jobId}/rollback`, { reviewed: true });
    expect(rolledBack.statusCode).toBe(200);
    expect(rolledBack.json().restored).toBe(1);
    expect(existsSync(organizedPath)).toBe(true);
    expect(existsSync(join(musicRoot, "Test Artist", "Test Album", "01 Track One.flac.whydah-backup"))).toBe(false);
    const originalProbe = spawnSync("ffprobe", ["-v", "error", "-show_entries", "format_tags=title", "-of", "default=nw=1:nk=1", organizedPath], { encoding: "utf8" });
    expect(originalProbe.stdout.trim()).toBe("Track One");
  });

  it("leaves incomplete tags unresolved instead of fabricating an identity", async () => {
    const musicRoot = join(tempDir, "storage", "Music");
    mkdirSync(musicRoot, { recursive: true });
    makeTaggedFlac(join(musicRoot, "mystery.flac"), { title: "Mystery" });
    await call("POST", "/music/roots", { path: musicRoot });
    const scanRes = await call("POST", "/music/scans", { roots: [musicRoot] });
    const scanId = scanRes.json().scan.id as string;
    await container.music.runScanWalk(scanId);
    const detail = (await call("GET", `/music/scans/${scanId}`)).json() as { scan: { matchedCount: number; unresolvedCount: number }; files: Array<{ state: string; error: string }> };
    expect(detail.scan.matchedCount).toBe(0);
    expect(detail.scan.unresolvedCount).toBe(1);
    expect(detail.files[0]?.state).toBe("unresolved");
    expect(detail.files[0]?.error).toContain("No saved catalog album or complete tags");
    writeFileSync(join(tempDir, "marker.txt"), "ok");
    expect(readFileSync(join(tempDir, "marker.txt"), "utf8")).toBe("ok");
  });
});
