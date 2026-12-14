import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { existsSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { FastifyInstance } from "fastify";
import { buildApp } from "./app.js";
import { createContainer, type Container } from "./container.js";
import { registerJobs } from "./jobs/index.js";
import type { SubtitleProviderAdapter } from "@whydah/core";

let container: Container;
let app: FastifyInstance;
let session: { cookie: string; csrf: string };
let previousModules: string | undefined;
let mediaDir: string;
let mediaPath: string;

function call(method: "GET" | "POST" | "PATCH" | "PUT" | "DELETE", url: string, payload?: unknown, cookie = session.cookie, csrf = session.csrf) {
  return app.inject({
    method,
    url: `/api/v1${url}`,
    headers: { cookie, "x-whydah-csrf": csrf, ...(method === "PUT" ? { "content-type": "application/octet-stream" } : {}) },
    payload: payload as never,
  });
}

beforeEach(async () => {
  previousModules = process.env.WHYDAH_MODULES;
  process.env.WHYDAH_MODULES = "core,subtitles";
  const dir = mkdtempSync(join(tmpdir(), "whydah-subtitle-routes-"));
  mediaDir = mkdtempSync(join(tmpdir(), "whydah-subtitle-media-"));
  mediaPath = join(mediaDir, "Example.Show.S01E01.mkv");
  writeFileSync(mediaPath, "video");
  container = await createContainer({
    host: "127.0.0.1",
    port: 0,
    dataDir: dir,
    configDir: dir,
    db: { driver: "sqlite", url: join(dir, "test.db") },
    logLevel: "silent",
    vpnIsolated: false,
    ffprobePath: "ffprobe",
    ffmpegPath: "ffmpeg",
    mkvpropeditPath: "mkvpropedit",
    mkvmergePath: "mkvmerge",
    mkvextractPath: "mkvextract",
    staticDir: undefined,
  });
  container.jobs.registerAll(registerJobs(container) as never[]);
  await container.db.raw.run(`INSERT INTO library_items (id, kind, title, sort_title, tmdb_id, imdb_id, added_at, updated_at) VALUES ('item1', 'series', 'Example Show', 'Example Show', 100, 'tt100', 0, 0)`);
  await container.db.raw.run(`INSERT INTO episodes (id, item_id, season_number, episode_number, title) VALUES ('ep1', 'item1', 1, 1, 'Pilot')`);
  await container.db.raw.run(
    `INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, status, added_at, last_seen_at) VALUES ('mf1', ?, 5, 0, 'item1', 'ep1', 'ok', 0, 0)`,
    [mediaPath],
  );
  const provider: SubtitleProviderAdapter = {
    id: "opensubtitles",
    name: "OpenSubtitles",
    search: async () => [
      { id: "first", fileId: 1, providerId: "opensubtitles", language: "en", format: "srt", flags: [], release: "First", movieName: "Example Show", bytes: 0, downloadUrl: "" },
      { id: "second", fileId: 2, providerId: "opensubtitles", language: "en", format: "srt", flags: [], release: "Second", movieName: "Example Show", bytes: 0, downloadUrl: "" },
    ],
    download: async () => { throw new Error("not used"); },
    test: async () => undefined,
  };
  container.subtitles.registerAdapter(provider);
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
});

describe("subtitle management routes", () => {
  it("searches an exact file and persists the selected result in the download job", async () => {
    const wanted = await call("GET", "/subtitles/wanted");
    expect(wanted.statusCode).toBe(200);
    expect(wanted.json().items).toHaveLength(1);
    expect(wanted.json().items[0].target).toMatchObject({ mediaFileId: "mf1", episodeId: "ep1", seasonNumber: 1, episodeNumber: 1 });

    const searched = await call("POST", "/subtitles/search", { mediaFileId: "mf1" });
    expect(searched.statusCode).toBe(200);
    const results = searched.json().results;
    expect(results.map((result: { fileId: number }) => result.fileId)).toEqual([1, 2]);
    expect(results[0].searchId).not.toBe(results[1].searchId);

    const queued = await call("POST", "/subtitles/download", { mediaFileId: "mf1", searchId: results[1].searchId });
    expect(queued.statusCode).toBe(200);
    expect(queued.json().queued).toBe(true);
    const job = await container.db.raw.get<{ payload: string }>(`SELECT payload FROM jobs WHERE type = 'subtitle.download'`);
    const payload = JSON.parse(job!.payload);
    expect(payload.result).toMatchObject({ id: "second", fileId: 2 });
    expect(payload.target).toMatchObject({ mediaFileId: "mf1", episodeId: "ep1" });

    const history = await call("GET", "/subtitles/history");
    expect(history.json().items.some((row: { action: string; status: string }) => row.action === "search" && row.status === "completed")).toBe(true);
  });

  it("uploads and deletes only external sidecars and records history", async () => {
    const uploaded = await call("PUT", "/subtitles/upload?mediaFileId=mf1&language=fr&format=srt&forced=true", Buffer.from("1\n00:00:01,000 --> 00:00:02,000\nBonjour"));
    expect(uploaded.statusCode).toBe(200);
    const sidecar = join(mediaDir, "Example.Show.S01E01.fr.forced.srt");
    expect(existsSync(sidecar)).toBe(true);
    expect(readFileSync(sidecar, "utf8")).toContain("Bonjour");

    const inventory = await call("GET", "/library/item1/subtitles");
    const track = inventory.json().files[0].tracks.find((entry: { language: string }) => entry.language === "fr");
    expect(track).toMatchObject({ kind: "external", forced: true });
    const deleted = await call("DELETE", `/subtitles/tracks/${track.id}`);
    expect(deleted.statusCode).toBe(200);
    expect(existsSync(sidecar)).toBe(false);

    const history = await call("GET", "/subtitles/history");
    expect(history.json().items.some((row: { action: string }) => row.action === "upload")).toBe(true);
    expect(history.json().items.some((row: { action: string }) => row.action === "delete")).toBe(true);
  });

  it("redacts paths from read-only users and blocks their mutations", async () => {
    const adminView = await call("GET", "/library/item1/subtitles");
    expect(adminView.json().files[0].target.mediaPath).toBe(mediaPath);

    await container.auth.createUser({ username: "viewer", password: "viewerpass", role: "user", accessScope: "full" });
    const login = await app.inject({ method: "POST", url: "/api/v1/auth/login", payload: { username: "viewer", password: "viewerpass" } });
    const loginBody = login.json();
    const setCookie = login.headers["set-cookie"];
    const viewerCookie = (Array.isArray(setCookie) ? setCookie[0]! : String(setCookie)).split(";")[0]!;
    const viewer = await call("GET", "/library/item1/subtitles", undefined, viewerCookie, loginBody.csrfToken);
    expect(viewer.statusCode).toBe(200);
    expect(viewer.json().files[0].target.mediaPath).toBeNull();
    const denied = await call("POST", "/subtitles/search", { mediaFileId: "mf1" }, viewerCookie, loginBody.csrfToken);
    expect(denied.statusCode).toBe(403);
  });

  it("creates and assigns SDH language profiles", async () => {
    const created = await call("POST", "/subtitles/profiles", {
      name: "English SDH",
      languages: [{ language: "en", forced: "any", hearingImpaired: "only" }],
      isDefault: true,
    });
    expect(created.statusCode).toBe(200);
    const profileId = created.json().profile.id;
    const defaultView = await call("GET", "/library/item1/subtitles");
    expect(defaultView.json().files[0].profile.name).toBe("English SDH");
    const assigned = await call("PATCH", "/library/item1/subtitles", { profileId, autoDownload: true });
    expect(assigned.statusCode).toBe(200);
    expect(assigned.json()).toMatchObject({ subtitleProfileId: profileId, subtitleAuto: true });
    const files = await call("GET", "/library/item1/subtitles");
    expect(files.json().files[0].profile.languages[0].hearingImpaired).toBe("only");
    expect(files.json().files[0].autoDownload).toBe(true);
  });
});
