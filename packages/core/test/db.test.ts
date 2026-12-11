import { describe, expect, it } from "vitest";
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { createHash } from "node:crypto";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createSqliteDb } from "../src/db/sqlite.js";
import { migrate, loadMigrations } from "../src/db/migrate.js";
import { seedDefaults } from "../src/catalog/config.js";
import { CatalogService } from "../src/catalog/items.js";
import { CatalogService as _C } from "../src/catalog/items.js";
import { DOWNLOAD_ROUTING_RULES_SQL } from "../src/orchestration/acquisition.js";

const dir = new URL("../drizzle", import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, "$1");

describe("migrations", () => {
  it("apply cleanly and are idempotent", async () => {
    const db = createSqliteDb(":memory:");
    const first = await migrate(db, dir);
    expect(first.length).toBeGreaterThan(0);
    const second = await migrate(db, dir);
    expect(second).toEqual([]);
    const tables = await db.raw.all<{ name: string }>(`SELECT name FROM sqlite_master WHERE type = 'table'`);
    const names = tables.map((t) => t.name);
    for (const required of ["library_items", "episodes", "media_files", "jobs", "users", "downloads", "release_decisions"]) {
      expect(names).toContain(required);
    }
    await db.close();
  });

  it("accepts legacy CRLF checksums but rejects real edits", async () => {
    const tmp = mkdtempSync(join(tmpdir(), "whydah-migrate-"));
    const file = join(tmp, "0001_test.sql");
    const sql = "CREATE TABLE legacy_test (id INTEGER PRIMARY KEY);\nINSERT INTO legacy_test (id) VALUES (1);\n";
    writeFileSync(file, sql);
    const db = createSqliteDb(":memory:");
    await migrate(db, tmp);

    const canonical = createHash("sha256").update(sql).digest("hex").slice(0, 16);
    const legacy = createHash("sha256").update(sql.replace(/\n/g, "\r\n")).digest("hex").slice(0, 16);
    await db.raw.run(`UPDATE schema_meta SET value = ? WHERE key = ?`, [legacy, "migration:0001_test.sql"]);

    await expect(migrate(db, tmp)).resolves.toEqual([]);
    const healed = await db.raw.get<{ value: string }>(`SELECT value FROM schema_meta WHERE key = ?`, ["migration:0001_test.sql"]);
    expect(healed?.value).toBe(canonical);

    writeFileSync(file, `${sql}\nCREATE TABLE real_edit (id INTEGER);\n`);
    await expect(migrate(db, tmp)).rejects.toThrow(/checksum mismatch/);
    await db.close();
    rmSync(tmp, { recursive: true, force: true });
  });

  it("has a PostgreSQL variant for every migration", () => {
    const sqlite = loadMigrations(dir, "sqlite").map((m) => m.name);
    const pg = loadMigrations(dir, "postgres").map((m) => m.name);
    expect(pg).toEqual(sqlite);
  });

  it("serializes concurrent transactions and recovers after a rollback", async () => {
    const db = createSqliteDb(":memory:");
    await migrate(db, dir);
    const order: string[] = [];
    const sleep = (ms: number) => new Promise((resolve) => setTimeout(resolve, ms));
    const results = await Promise.allSettled([
      db.raw.transaction(async () => { order.push("a-start"); await sleep(20); order.push("a-end"); }),
      db.raw.transaction(async () => { order.push("b-start"); await sleep(1); order.push("b-end"); throw new Error("rollback"); }),
      db.raw.transaction(async () => { order.push("c-start"); await sleep(1); order.push("c-end"); }),
    ]);
    expect(order).toEqual(["a-start", "a-end", "b-start", "b-end", "c-start", "c-end"]);
    expect(results.map((r) => r.status)).toEqual(["fulfilled", "rejected", "fulfilled"]);
    await expect(db.raw.transaction(async () => undefined)).resolves.toBeUndefined();
    await db.close();
  });

  it("reads routing rules despite the reserved when column", async () => {
    const db = createSqliteDb(":memory:");
    await migrate(db, dir);
    await db.raw.run(
      `INSERT INTO download_routing_rules (id, name, "when", prefer, client_id, sort_order, enabled) VALUES (?, ?, ?, ?, NULL, 0, 1)`,
      ["rule-1", "Freeleech to torrents", JSON.stringify({ freeleech: true }), "torrent"],
    );
    const rows = await db.raw.all<{ when: string; prefer: string }>(DOWNLOAD_ROUTING_RULES_SQL);
    expect(rows).toHaveLength(1);
    expect(JSON.parse(rows[0]!.when)).toEqual({ freeleech: true });
    expect(rows[0]!.prefer).toBe("torrent");
    await db.close();
  });

  it("seed defaults are idempotent", async () => {
    const db = createSqliteDb(":memory:");
    await migrate(db, dir);
    await seedDefaults(db);
    await seedDefaults(db);
    const profiles = await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM quality_profiles`);
    expect(profiles?.n).toBe(4);
    const formats = await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM custom_formats`);
    expect(formats?.n).toBeGreaterThan(5);
    const policies = await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM seeding_policies`);
    expect(policies?.n).toBe(3);
    await db.close();
  });
});

describe("catalog", () => {
  async function setup() {
    const db = createSqliteDb(":memory:");
    await migrate(db, dir);
    await db.raw.run(`INSERT INTO root_folders (id, path, category) VALUES (?, ?, 'mixed')`, ["root", "/tmp/test-root"]);
    const catalog = new CatalogService({ db });
    const { item } = await catalog.add({
      kind: "series",
      metadata: {
        provider: "test",
        kind: "series",
        ids: { tmdb: 100, tvdb: 200 },
        title: "Test Show",
        alternateTitles: [],
        images: [],
        genres: [],
        year: 2020,
        seasons: 2,
      },
      rootFolderId: "root",
      qualityProfileId: "profile",
    });
    return { db, catalog, item };
  }

  it("adds items and rejects duplicates", async () => {
    const { db, catalog } = await setup();
    expect((await catalog.list({ kind: "series" })).total).toBe(1);
    await expect(
      catalog.add({
        kind: "series",
        metadata: { provider: "test", kind: "series", ids: { tmdb: 100 }, title: "Test Show", alternateTitles: [], images: [], genres: [] },
        rootFolderId: "root",
        qualityProfileId: "profile",
      }),
    ).rejects.toThrow(/already in the library/);
    await db.close();
  });

  it("rejects a root folder from another library kind", async () => {
    const { db, catalog } = await setup();
    await db.raw.run(`INSERT INTO root_folders (id, path, category) VALUES (?, ?, 'anime')`, ["root-anime", "/tmp/anime"]);
    await expect(
      catalog.add({
        kind: "movie",
        metadata: { provider: "test", kind: "movie", ids: { tmdb: 500 }, title: "A Movie", alternateTitles: [], images: [], genres: [] },
        rootFolderId: "root-anime",
        qualityProfileId: "profile",
      }),
    ).rejects.toThrow(/choose a movies root folder/);
    const item = (await catalog.add({
      kind: "movie",
      metadata: { provider: "test", kind: "movie", ids: { tmdb: 501 }, title: "A Movie", alternateTitles: [], images: [], genres: [] },
      rootFolderId: "root",
      qualityProfileId: "profile",
    })).item;
    expect(item.rootFolderId).toBe("root");
    await expect(catalog.update(item.id, { rootFolderId: "root-anime" })).rejects.toThrow(/choose a movies root folder/);
    await db.close();
  });

  it("syncs episodes, tracks files and preserves user mappings", async () => {
    const { db, catalog, item } = await setup();
    await catalog.syncEpisodes(item.id, [
      { season: 1, episode: 1, title: "Pilot", airDate: "2020-01-01" },
      { season: 1, episode: 2, title: "Second", airDate: "2020-01-08" },
    ]);
    let episodes = await catalog.episodes(item.id);
    expect(episodes).toHaveLength(2);
    // Re-sync is idempotent
    await catalog.syncEpisodes(item.id, [{ season: 1, episode: 1, title: "Pilot" }]);
    episodes = await catalog.episodes(item.id);
    expect(episodes).toHaveLength(2);
    // File presence
    await catalog.setHasFile(episodes[0]!.id, true);
    expect((await catalog.episodes(item.id))[0]!.hasFile).toBe(true);
    // User override wins over provider sync
    await catalog.overrideEpisodeMapping(item.id, episodes[1]!.id, { season: 1, episode: 5, absolute: 5 });
    await catalog.syncEpisodes(item.id, [{ season: 1, episode: 5, title: "Provider" }]);
    const after = await catalog.episodes(item.id);
    expect(after.find((e) => e.id === episodes[1]!.id)?.mappingSource).toBe("user");
    await db.close();
  });

  it("bulk monitoring scopes future episodes and the current season", async () => {
    const { db, catalog } = await setup();
    const show = await catalog.add({
      kind: "series",
      metadata: { provider: "test", kind: "series", ids: { tmdb: 404 }, title: "Scope Show", alternateTitles: [], images: [], genres: [], status: "Returning Series" },
      rootFolderId: "root",
      qualityProfileId: "profile",
      monitored: false,
    });
    const day = 86_400_000;
    const today = new Date();
    today.setUTCHours(0, 0, 0, 0);
    await catalog.syncEpisodes(show.item.id, [
      { season: 1, episode: 1, airDate: new Date(today.getTime() - 365 * day).toISOString() },
      { season: 2, episode: 1, airDate: new Date(today.getTime() - 7 * day).toISOString() },
      { season: 2, episode: 2, airDate: new Date(today.getTime() + 7 * day).toISOString() },
      { season: 3, episode: 1, airDate: new Date(today.getTime() + 30 * day).toISOString() },
    ]);

    const future = await catalog.updateMany([show.item.id], { episodeMonitoring: "future" });
    expect(future).toMatchObject({ updated: 1, episodes: 2 });
    expect((await catalog.get(show.item.id)).monitored).toBe(true);
    let episodes = await catalog.episodes(show.item.id);
    expect(Object.fromEntries(episodes.map((e) => [`${e.seasonNumber}x${e.episodeNumber}`, e.monitored]))).toEqual({
      "1x1": false,
      "2x1": false,
      "2x2": true,
      "3x1": true,
    });
    expect(Object.fromEntries((await catalog.seasons(show.item.id)).map((s) => [s.seasonNumber, s.monitored]))).toEqual({
      1: false,
      2: true,
      3: true,
    });

    const current = await catalog.updateMany([show.item.id], { episodeMonitoring: "current-season-and-future" });
    expect(current).toMatchObject({ updated: 1, episodes: 3 });
    episodes = await catalog.episodes(show.item.id);
    expect(episodes.filter((e) => e.monitored).map((e) => `${e.seasonNumber}x${e.episodeNumber}`)).toEqual(["2x1", "2x2", "3x1"]);

    const all = await catalog.updateMany([show.item.id], { episodeMonitoring: "all" });
    expect(all).toMatchObject({ updated: 1, episodes: 4 });
    expect((await catalog.episodes(show.item.id)).every((e) => e.monitored)).toBe(true);

    // Between seasons, the upcoming season is the current one.
    const upcoming = await catalog.add({
      kind: "series",
      metadata: { provider: "test", kind: "series", ids: { tmdb: 405 }, title: "Upcoming Show", alternateTitles: [], images: [], genres: [], status: "Returning Series" },
      rootFolderId: "root",
      qualityProfileId: "profile",
      monitored: false,
    });
    await catalog.syncEpisodes(upcoming.item.id, [
      { season: 1, episode: 1, airDate: new Date(today.getTime() - 30 * day).toISOString() },
      { season: 1, episode: 2, airDate: new Date(today.getTime() - 23 * day).toISOString() },
      { season: 2, episode: 1, airDate: new Date(today.getTime() + 10 * day).toISOString() },
    ]);
    const between = await catalog.updateMany([upcoming.item.id], { episodeMonitoring: "current-season-and-future" });
    expect(between).toMatchObject({ updated: 1, episodes: 1 });
    expect((await catalog.episodes(upcoming.item.id)).filter((e) => e.monitored).map((e) => `${e.seasonNumber}x${e.episodeNumber}`)).toEqual(["2x1"]);
    await db.close();
  });

  it("bulk-updates monitoring and applies the import policy", async () => {
    const { db, catalog } = await setup();
    const airing = await catalog.add({
      kind: "series",
      metadata: { provider: "test", kind: "series", ids: { tmdb: 401 }, title: "Returning Show", alternateTitles: [], images: [], genres: [], status: "Returning Series" },
      rootFolderId: "root",
      qualityProfileId: "profile",
      monitored: false,
    });
    const ended = await catalog.add({
      kind: "series",
      metadata: { provider: "test", kind: "series", ids: { tmdb: 402 }, title: "Ended Show", alternateTitles: [], images: [], genres: [], status: "Ended" },
      rootFolderId: "root",
      qualityProfileId: "profile",
      monitored: true,
    });
    const movie = await catalog.add({
      kind: "movie",
      metadata: { provider: "test", kind: "movie", ids: { tmdb: 403 }, title: "Movie", alternateTitles: [], images: [], genres: [] },
      rootFolderId: "root",
      qualityProfileId: "profile",
      monitored: true,
    });

    const bulk = await catalog.updateMany([airing.item.id, ended.item.id], {
      monitored: true,
      qualityProfileId: "other",
      releaseProfileId: "no-h265",
    });
    expect(bulk.updated).toBe(2);
    expect((await catalog.get(airing.item.id)).monitored).toBe(true);
    expect((await catalog.get(ended.item.id)).qualityProfileId).toBe("other");
    expect((await catalog.get(ended.item.id)).releaseProfileId).toBe("no-h265");
    await catalog.updateMany([ended.item.id], { releaseProfileId: null });
    expect((await catalog.get(ended.item.id)).releaseProfileId).toBeNull();

    const result = await catalog.applyMonitoringPolicy("airing");
    expect(result).toEqual({ total: 4, monitored: 1, unmonitored: 3 });
    expect((await catalog.get(airing.item.id)).monitored).toBe(true);
    expect((await catalog.get(ended.item.id)).monitored).toBe(false);
    expect((await catalog.get(movie.item.id)).monitored).toBe(false);
    await db.close();
  });

  it("deletes the whole item folder, including untracked extras", async () => {
    const base = mkdtempSync(join(tmpdir(), "whydah-delete-"));
    const root = join(base, "Movies");
    const movieFolder = join(root, "Movie A");
    const otherFolder = join(root, "Movie B");
    mkdirSync(movieFolder, { recursive: true });
    mkdirSync(otherFolder, { recursive: true });
    writeFileSync(join(movieFolder, "movie.mkv"), "video");
    writeFileSync(join(movieFolder, "extra.srt"), "subtitle");
    writeFileSync(join(otherFolder, "other.mkv"), "other");

    const db = createSqliteDb(":memory:");
    await migrate(db, dir);
    await db.raw.run(`INSERT INTO root_folders (id, path, category) VALUES (?, ?, 'movies')`, ["root-delete", root]);
    const catalog = new CatalogService({ db });
    const movie = await catalog.add({
      kind: "movie",
      metadata: { provider: "test", kind: "movie", ids: { tmdb: 7001 }, title: "Movie A", alternateTitles: [], images: [], genres: [] },
      rootFolderId: "root-delete",
      qualityProfileId: "profile",
    });
    await db.raw.run(
      `INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at) VALUES (?, ?, 5, ?, ?, 'ok', ?, ?)`,
      ["file-a", join(movieFolder, "movie.mkv"), Date.now(), movie.item.id, Date.now(), Date.now()],
    );

    const result = await catalog.remove(movie.item.id, { deleteFiles: true });
    expect(result.deletedFolders).toEqual([movieFolder]);
    expect(existsSync(movieFolder)).toBe(false);
    expect(existsSync(otherFolder)).toBe(true);
    expect((await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM library_items`))?.n).toBe(0);
    await db.close();
    rmSync(base, { recursive: true, force: true });
  });

  it("does not delete a shared top-level folder in a mixed root", async () => {
    const base = mkdtempSync(join(tmpdir(), "whydah-delete-shared-"));
    const categoryFolder = join(base, "Movies");
    const movieFolder = join(categoryFolder, "Movie A");
    const otherFolder = join(categoryFolder, "Movie B");
    mkdirSync(movieFolder, { recursive: true });
    mkdirSync(otherFolder, { recursive: true });
    writeFileSync(join(movieFolder, "movie.mkv"), "video");
    writeFileSync(join(otherFolder, "other.mkv"), "other");

    const db = createSqliteDb(":memory:");
    await migrate(db, dir);
    await db.raw.run(`INSERT INTO root_folders (id, path, category) VALUES (?, ?, 'mixed')`, ["root-mixed", base]);
    const catalog = new CatalogService({ db });
    const movie = await catalog.add({
      kind: "movie",
      metadata: { provider: "test", kind: "movie", ids: { tmdb: 7002 }, title: "Movie A", alternateTitles: [], images: [], genres: [] },
      rootFolderId: "root-mixed",
      qualityProfileId: "profile",
    });
    await db.raw.run(
      `INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at) VALUES (?, ?, 5, ?, ?, 'ok', ?, ?)`,
      ["file-a2", join(movieFolder, "movie.mkv"), Date.now(), movie.item.id, Date.now(), Date.now()],
    );
    await db.raw.run(
      `INSERT INTO media_files (id, path, size, mtime, item_id, status, added_at, last_seen_at) VALUES (?, ?, 5, ?, ?, 'ok', ?, ?)`,
      ["file-b2", join(otherFolder, "other.mkv"), Date.now(), "other-item", Date.now(), Date.now()],
    );

    const result = await catalog.remove(movie.item.id, { deleteFiles: true });
    expect(result.deletedFolders).toEqual([movieFolder]);
    expect(existsSync(categoryFolder)).toBe(true);
    expect(existsSync(movieFolder)).toBe(false);
    expect(existsSync(otherFolder)).toBe(true);
    await db.close();
    rmSync(base, { recursive: true, force: true });
  });

  it("treats a series with future episodes as airing", async () => {
    const { db, catalog } = await setup();
    const ended = await catalog.add({
      kind: "series",
      metadata: { provider: "test", kind: "series", ids: { tmdb: 501 }, title: "Future Episodes", alternateTitles: [], images: [], genres: [], status: "Ended" },
      rootFolderId: "root",
      qualityProfileId: "profile",
      monitored: false,
    });
    await catalog.syncEpisodes(ended.item.id, [
      { season: 1, episode: 1, title: "Later", airDate: new Date(Date.now() + 86_400_000).toISOString() },
    ]);
    await catalog.applyMonitoringPolicy("airing");
    expect((await catalog.get(ended.item.id)).monitored).toBe(true);
    await db.close();
  });

  it("tracks independent movie versions", async () => {
    const { db, catalog } = await setup();
    const { item } = await catalog.add({
      kind: "movie",
      metadata: { provider: "test", kind: "movie", ids: { tmdb: 300 }, title: "Movie", alternateTitles: [], images: [], genres: [] },
      rootFolderId: "root",
      qualityProfileId: "profile",
      versions: [{ name: "Theatrical" }, { name: "Director's Cut" }],
    });
    const versions = await catalog.versions(item.id);
    expect(versions.map((v) => v.name)).toEqual(["Theatrical", "Director's Cut"]);
    expect(versions.every((v) => !v.hasFile)).toBe(true);
    await catalog.updateVersion(versions[1]!.id, { isPreferred: true });
    const after = await catalog.versions(item.id);
    expect(after.find((v) => v.name === "Director's Cut")?.isPreferred).toBe(true);
    expect(after.find((v) => v.name === "Theatrical")?.isPreferred).toBe(false);
    await db.close();
  });

  it("computes missing episodes and the calendar", async () => {
    const { db, catalog, item } = await setup();
    await catalog.syncEpisodes(item.id, [
      { season: 1, episode: 1, airDate: "2020-01-01" },
      { season: 1, episode: 2, airDate: new Date().toISOString() },
    ]);
    await db.raw.run(`UPDATE library_items SET airs_time = ?, airs_timezone = ? WHERE id = ?`, [
      "22:00",
      "America/New_York",
      item.id,
    ]);
    const missing = await catalog.missing();
    expect(missing).toHaveLength(2);
    const cal = await catalog.calendar(Date.now() - 86_400_000 * 365 * 10, Date.now() + 86_400_000);
    expect(cal.filter((c) => c.season !== undefined).length).toBe(2);
    expect(cal.find((c) => c.episode === 1)).toMatchObject({
      timeKnown: true,
      date: Date.UTC(2020, 0, 2, 3),
    });
    expect(cal.find((c) => c.episode === 2)?.seriesFinale).toBe(true);
    await db.close();
  });

  it("calendar carries movie release windows and library/monitored filters", async () => {
    const { db, catalog } = await setup();
    const movie = await catalog.add({
      kind: "movie",
      metadata: {
        provider: "test", kind: "movie", ids: { tmdb: 601 }, title: "Window Movie", alternateTitles: [], images: [], genres: [],
        releaseDates: { theatrical: "2030-01-02", digital: "2030-02-03", physical: "2030-03-04" },
      },
      rootFolderId: "root",
      qualityProfileId: "profile",
      monitored: true,
    });
    await catalog.add({
      kind: "movie",
      metadata: { provider: "test", kind: "movie", ids: { tmdb: 602 }, title: "Unmonitored Movie", alternateTitles: [], images: [], genres: [] },
      rootFolderId: "root",
      qualityProfileId: "profile",
      monitored: false,
    });
    const from = Date.UTC(2030, 0, 1);
    const to = Date.UTC(2030, 3, 1);
    const all = await catalog.calendar(from, to, { kinds: ["movie"] });
    expect(all.filter((e) => e.itemId === movie.item.id).map((e) => e.releaseType)).toEqual(["theatrical", "digital", "physical"]);
    expect(all.find((e) => e.releaseType === "theatrical")?.timeKnown).toBe(false);
    const monitored = await catalog.calendar(from, to, { kinds: ["movie"], monitoredOnly: true });
    expect(monitored.some((e) => e.title === "Unmonitored Movie")).toBe(false);
    await db.close();
  });
});

void _C;

describe("folder hints", async () => {
  const { parseFolderHint } = await import("../src/import/library-sync.js");
  it("reads tmdb/tvdb/imdb ids and years", () => {
    expect(parseFolderHint("12 Years a Slave (2013) [tmdb-76203]")).toMatchObject({ ids: { tmdb: 76203 }, title: "12 Years a Slave", year: 2013 });
    expect(parseFolderHint("XG DAYS (2023) [tvdb-431183]").ids).toEqual({ tvdb: 431183 });
    expect(parseFolderHint("Movie (2001) [imdbid-tt0123456]").ids).toEqual({ imdb: "tt0123456" });
  });
  it("keeps bracketed words that are part of the title", () => {
    expect(parseFolderHint("[Oshi no Ko] (2023)").title).toBe("[Oshi no Ko]");
  });
  it("flags empty id markers as needing a lookup", () => {
    expect(parseFolderHint("Am I The A-hole! (2025) [tmdb-]").needsLookup).toBe(true);
    expect(parseFolderHint("Movie (2020) [tmdb-42]").needsLookup).toBe(false);
  });
});
