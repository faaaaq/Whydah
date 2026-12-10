import { beforeEach, describe, expect, it } from "vitest";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { buildApp } from "./app.js";
import { createContainer, type Container } from "./container.js";
import { registerJobs } from "./jobs/index.js";
import type { FastifyInstance } from "fastify";

let container: Container;
let app: FastifyInstance;
let session: { cookie: string; csrf: string };

async function setup() {
  const dir = mkdtempSync(join(tmpdir(), "whydah-test-"));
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
  app = await buildApp(container, { logger: false, serveStatic: false });
  const res = await app.inject({ method: "POST", url: "/api/v1/auth/setup", payload: { username: "admin", password: "adminadmin" } });
  expect(res.statusCode).toBe(200);
  const body = res.json();
  const setCookie = res.headers["set-cookie"];
  const cookieHeader = Array.isArray(setCookie) ? setCookie[0]! : String(setCookie);
  session = { cookie: cookieHeader.split(";")[0]!, csrf: body.csrfToken };
}

function call(method: "GET" | "POST" | "PATCH" | "DELETE" | "PUT", url: string, payload?: unknown, extraHeaders: Record<string, string> = {}) {
  return app.inject({
    method,
    url: `/api/v1${url}`,
    headers: { cookie: session.cookie, "x-whydah-csrf": session.csrf, ...extraHeaders },
    payload: payload as never,
  });
}

beforeEach(async () => {
  await setup();
});

describe("API", () => {
  it("reports first-run state and requires auth", async () => {
    const status = await app.inject({ method: "GET", url: "/api/v1/auth/status" });
    expect(status.json()).toMatchObject({ firstRun: false, authenticated: false });
    const denied = await app.inject({ method: "GET", url: "/api/v1/library" });
    expect(denied.statusCode).toBe(401);
    const ok = await call("GET", "/library");
    expect(ok.statusCode).toBe(200);
    expect(ok.json()).toEqual({ items: [], total: 0 });
  });

  it("rejects mutations without a CSRF token", async () => {
    const res = await app.inject({
      method: "POST",
      url: "/api/v1/config/root-folders",
      headers: { cookie: session.cookie },
      payload: { path: "/media/movies", category: "movies" },
    });
    expect(res.statusCode).toBe(403);
  });

  it("manages root folders, profiles and seeding policy evaluation", async () => {
    const created = await call("POST", "/config/root-folders", { path: "/media/movies", category: "movies", namingPreset: "plex" });
    expect(created.statusCode).toBe(200);
    const folders = (await call("GET", "/config/root-folders")).json();
    expect(folders).toHaveLength(1);
    expect(folders[0].path).toBe("/media/movies");

    const profiles = (await call("GET", "/config/quality-profiles")).json();
    expect(profiles.length).toBeGreaterThanOrEqual(4);

    const evalPublic = await call("POST", "/seeding/evaluate", { infoHash: "a", ratio: 0, seedingTimeHours: 0, isPrivate: false });
    expect(evalPublic.json().satisfied).toBe(true);
    const evalPrivate = await call("POST", "/seeding/evaluate", { infoHash: "b", ratio: 0.5, seedingTimeHours: 10, isPrivate: true });
    expect(evalPrivate.json().satisfied).toBe(false);
    const evalPrivateTime = await call("POST", "/seeding/evaluate", { infoHash: "b", ratio: 0.5, seedingTimeHours: 50, isPrivate: true });
    expect(evalPrivateTime.json().satisfied).toBe(true);
  });

  it("accepts chunked manual-import uploads", async () => {
    const storage = mkdtempSync(join(tmpdir(), "whydah-upload-"));
    const previous = process.env.WHYDAH_STORAGE_DIR;
    process.env.WHYDAH_STORAGE_DIR = storage;
    try {
      const token = "chunktest123";
      const path = "Show.S01E01.mkv";
      const first = await call("PUT", `/files/uploads/${token}/chunk?path=${encodeURIComponent(path)}&index=0&total=2`, Buffer.from("hello "), { "content-type": "application/octet-stream" });
      expect(first.statusCode, first.body).toBe(200);
      expect(first.json().complete).toBe(false);
      const second = await call("PUT", `/files/uploads/${token}/chunk?path=${encodeURIComponent(path)}&index=1&total=2`, Buffer.from("world"), { "content-type": "application/octet-stream" });
      expect(second.statusCode).toBe(200);
      expect(second.json().complete).toBe(true);
      expect(await import("node:fs/promises").then(({ readFile }) => readFile(second.json().path, "utf8"))).toBe("hello world");
    } finally {
      if (previous === undefined) delete process.env.WHYDAH_STORAGE_DIR;
      else process.env.WHYDAH_STORAGE_DIR = previous;
      await import("node:fs/promises").then(({ rm }) => rm(storage, { recursive: true, force: true }));
    }
  });

  it("probes root folder capabilities when saved", async () => {
    const root = mkdtempSync(join(tmpdir(), "whydah-root-"));
    const created = await call("POST", "/config/root-folders", { path: root, category: "mixed" });
    expect(created.statusCode).toBe(200);
    expect(created.json().capabilities).toMatchObject({ exists: true, writable: true, rename: true });
    const listed = (await call("GET", "/config/root-folders")).json();
    expect(listed.find((entry: { id: string }) => entry.id === created.json().id).capabilities).toMatchObject({ exists: true });
  });

  it("manages transcode profiles and per-item assignment", async () => {
    const now = Date.now();
    await container.db.raw.run(
      `INSERT INTO library_items (id, kind, title, sort_title, added_at, updated_at) VALUES (?, 'series', 'Transcode Test', 'transcode test', ?, ?)`,
      ["item-transcode-test", now, now],
    );
    const created = await call("POST", "/config/transcode-profiles", {
      name: "1080p HEVC 4 Mbps",
      videoCodec: "hevc",
      resolution: "1080p",
      rateControl: "bitrate",
      videoBitrateKbps: 4000,
      quality: null,
      preset: "medium",
      audioMode: "copy",
      audioBitrateKbps: null,
      hardware: "auto",
    });
    expect(created.statusCode).toBe(200);
    const profile = created.json();
    expect(profile.id).toBeTruthy();
    expect(profile.assignedCount).toBe(0);

    const assigned = await call("PATCH", "/library/item-transcode-test", { transcodeProfileId: profile.id });
    expect(assigned.statusCode).toBe(200);
    expect(assigned.json().transcodeProfileId).toBe(profile.id);
    const listed = (await call("GET", "/config/transcode-profiles")).json();
    expect(listed.find((entry: { id: string }) => entry.id === profile.id).assignedCount).toBe(1);

    const blocked = await call("DELETE", `/config/transcode-profiles/${profile.id}`);
    expect(blocked.statusCode).toBe(400);
    await call("PATCH", "/library/item-transcode-test", { transcodeProfileId: null });
    const removed = await call("DELETE", `/config/transcode-profiles/${profile.id}`);
    expect(removed.statusCode).toBe(200);
  });

  it("validates input with zod", async () => {
    const res = await call("POST", "/indexers", { name: "" });
    expect(res.statusCode).toBe(400);
    expect(res.json().error.code).toBe("validation_error");
  });

  it("queues and runs a library scan through the job engine", async () => {
    const root = mkdtempSync(join(tmpdir(), "whydah-scan-"));
    const folder = (await call("POST", "/config/root-folders", { path: root, category: "movies" })).json();
    const scan = await call("POST", "/system/scan", { rootFolderId: folder.id });
    expect(scan.json().jobId).toBeTruthy();
    container.jobs.start();
    const jobId = scan.json().jobId as string;
    const deadline = Date.now() + 15_000;
    let status = "queued";
    while (Date.now() < deadline) {
      const row = await container.db.raw.get<{ status: string }>(`SELECT status FROM jobs WHERE id = ?`, [jobId]);
      status = row?.status ?? status;
      if (status === "completed" || status === "failed") break;
      await new Promise((r) => setTimeout(r, 100));
    }
    await container.jobs.stop();
    expect(status).toBe("completed");
    const activity = (await call("GET", "/activity")).json();
    expect(activity.some((a: { title: string }) => /Library scan/.test(a.title))).toBe(true);
    const feed = (await call("GET", "/system/activity-feed")).json();
    expect(feed.stats).toBeDefined();
    expect(Array.isArray(feed.active)).toBe(true);
    expect(feed.recentJobs.some((j: { type: string }) => j.type === "scan.library")).toBe(true);
    expect(feed.activity.some((a: { title: string }) => /Library scan/.test(a.title))).toBe(true);
  });

  it("queues a monitored-library search", async () => {
    await container.db.raw.run(`INSERT INTO root_folders (id, path, category) VALUES (?, ?, 'mixed')`, ["root", "/tmp/test-root"]);
    const show = await container.catalog.add({
      kind: "series",
      metadata: { provider: "test", kind: "series", ids: { tmdb: 9901 }, title: "Searchable Show", alternateTitles: [], images: [], genres: [], status: "Returning Series" },
      rootFolderId: "root",
      qualityProfileId: "profile",
      monitored: true,
    });
    await container.catalog.syncEpisodes(show.item.id, [
      { season: 1, episode: 1, airDate: new Date(Date.now() - 86_400_000).toISOString() },
    ]);
    const res = await call("POST", "/library/search-monitored", { kinds: ["series"] });
    expect(res.statusCode).toBe(200);
    expect(res.json().count).toBe(1);
    const jobId = res.json().jobId as string;
    expect(jobId).toBeTruthy();
    const jobs = (await call("GET", "/system/jobs")).json();
    expect(jobs.jobs.some((j: { id: string; type: string }) => j.id === jobId && j.type === "search.monitored")).toBe(true);
  });

  it("returns a dashboard aggregate", async () => {
    const res = await call("GET", "/dashboard");
    expect(res.statusCode).toBe(200);
    const body = res.json();
    expect(body.counts).toEqual({ movie: 0, series: 0, anime: 0 });
    expect(body.jobs).toBeDefined();
    expect(body.vpn).toBeDefined();
  });

  it("reports enabled modules and library capabilities", async () => {
    const res = await call("GET", "/modules");
    expect(res.statusCode).toBe(200);
    const body = res.json();
    expect(body.modules.find((module: { id: string }) => module.id === "core").enabled).toBe(true);
    expect(body.modules.find((module: { id: string }) => module.id === "anime").enabled).toBe(true);
    expect(body.modules.find((module: { id: string }) => module.id === "embedded-engines").available).toBe(false);
    expect(body.capabilities.libraryKinds.map((kind: { id: string }) => kind.id)).toEqual(["movie", "series", "anime"]);
  });

  it("validates and stores download-client path mappings", async () => {
    const incomplete = await call("POST", "/config/download-clients", {
      name: "Remote SAB",
      kind: "usenet",
      engine: "sabnzbd",
      url: "http://127.0.0.1:1",
      apiKey: "test",
      remotePath: "/downloads",
    });
    expect(incomplete.statusCode).toBe(400);

    const saved = await call("POST", "/config/download-clients", {
      name: "Remote SAB",
      kind: "usenet",
      engine: "sabnzbd",
      url: "http://127.0.0.1:1",
      apiKey: "test",
      category: "whydah",
      downloadDir: "/downloads",
      remotePath: "/downloads",
      localPath: "/storage/downloads",
    });
    expect(saved.statusCode).toBe(200);
    const id = saved.json().id as string;
    const list = (await call("GET", "/config/download-clients")).json();
    const row = list.find((client: { id: string }) => client.id === id);
    expect(row).toMatchObject({
      downloadDir: "/downloads",
      remotePath: "/downloads",
      localPath: "/storage/downloads",
    });
    await call("DELETE", `/config/download-clients/${id}`);

    const detect = await call("POST", "/config/download-clients/detect", {
      engine: "sabnzbd",
      url: "http://127.0.0.1:1",
      apiKey: "test",
    });
    expect(detect.statusCode).toBe(200);
    expect(detect.json().ok).toBe(false);
  });

  it("lists indexers, downloads, announcements and storage without erroring", async () => {
    for (const url of ["/indexers", "/downloads", "/announcements/filters", "/announcements/presets", "/storage", "/automation/catalog", "/automation/rules", "/notifications", "/system/health", "/vpn/status", "/import/naming/preview", "/trackers", "/modules"]) {
      const res = await call("GET", url);
      expect(res.statusCode, url).toBe(200);
    }
  });
});

describe("native trackers and announcements", () => {
  it("creates native indexers with encrypted credentials", async () => {
    const nyaa = await call("POST", "/indexers", { name: "Nyaa", kind: "nyaa", baseUrl: "https://nyaa.si", settings: { category: "1_2" } });
    expect(nyaa.statusCode).toBe(200);
    expect(nyaa.json().kind).toBe("nyaa");
    expect(nyaa.json().hasCredentials).toBe(false);

    const ipt = await call("POST", "/indexers", {
      name: "IPTorrents",
      kind: "iptorrents",
      settings: { username: "someone" },
      secrets: { password: "hunter2", rssUrl: "https://iptorrents.com/rss.php?pid=secret" },
    });
    expect(ipt.statusCode).toBe(200);
    expect(ipt.json().hasCredentials).toBe(true);
    // Secrets never appear in listing output.
    const list = (await call("GET", "/indexers")).json();
    const serialized = JSON.stringify(list);
    expect(serialized).not.toContain("hunter2");
    expect(serialized).not.toContain("pid=secret");
  });

  it("manages announcement sources and filters bound to them", async () => {
    const nyaa = (await call("POST", "/indexers", { name: "Nyaa", kind: "nyaa" })).json();
    const source = await call("POST", "/announcements/sources", {
      name: "Nyaa feed",
      kind: "rss",
      settings: { indexerId: nyaa.id },
    });
    expect(source.statusCode).toBe(200);
    const sources = (await call("GET", "/announcements/sources")).json();
    expect(sources).toHaveLength(1);
    expect(sources[0].kind).toBe("rss");

    const filter = await call("POST", "/announcements/filters", {
      name: "Anime 1080p",
      sourceIds: [sources[0].id],
      filter: { type: "condition", field: "resolution", operator: "greaterThan", value: 719 },
      action: { type: "grab" },
      dryRun: true,
    });
    expect(filter.statusCode).toBe(200);
    const filters = (await call("GET", "/announcements/filters")).json();
    expect(filters[0].sourceIds).toEqual([sources[0].id]);
    expect(filters[0].dryRun).toBe(true);
  });

  it("validates IRC sources and parses announce lines", async () => {
    const bad = await call("POST", "/announcements/sources", { name: "IRC", kind: "irc", settings: { channels: ["#x"] } });
    expect(bad.statusCode).toBe(400);
    const parsed = await call("POST", "/announcements/parse-line", { text: "New: [TV] Show.S01E01.1080p-GRP [1.4 GB]" });
    expect(parsed.json().title).toBe("Show.S01E01.1080p-GRP");
    expect(parsed.json().category).toBe("TV");
  });

  it("serves Torznab caps through the proxy", async () => {
    const res = await app.inject({
      method: "GET",
      url: "/api/v1/proxy/torznab?t=caps&apikey=" + encodeURIComponent("invalid"),
    });
    // Invalid key is rejected by auth before reaching the route.
    expect([401, 403]).toContain(res.statusCode);
  });
});
