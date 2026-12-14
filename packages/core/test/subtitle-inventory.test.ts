import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createSqliteDb } from "../src/db/sqlite.js";
import type { Db } from "../src/db/index.js";
import { migrate } from "../src/db/migrate.js";
import { SubtitleInventoryService, missingRequirements, type SubtitleProfile, type SubtitleTrack } from "../src/subtitles/inventory.js";
import type { MediaAnalyzer } from "../src/scan/analyzer.js";
import type { Logger } from "../src/lib/logger.js";

const migrations = new URL("../drizzle", import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, "$1");
let db: Db;
let service: SubtitleInventoryService;
let mediaDir: string;
let episodePath: string;

beforeEach(async () => {
  db = createSqliteDb(":memory:");
  await migrate(db, migrations);
  service = new SubtitleInventoryService({ db, logger: {} as Logger, analyzer: {} as MediaAnalyzer });
  mediaDir = mkdtempSync(join(tmpdir(), "whydah-subtitle-inventory-"));
  episodePath = join(mediaDir, "Example.Show.S01E01.mkv");
  writeFileSync(episodePath, "video");

  await db.raw.run(`INSERT INTO library_items (id, kind, title, sort_title, subtitle_auto, added_at, updated_at) VALUES ('item1', 'series', 'Example Show', 'Example Show', 0, 0, 0)`);
  await db.raw.run(`INSERT INTO episodes (id, item_id, season_number, episode_number, title) VALUES ('ep1', 'item1', 1, 1, 'Pilot')`);
  await db.raw.run(`INSERT INTO episodes (id, item_id, season_number, episode_number, title) VALUES ('ep2', 'item1', 1, 2, 'Second')`);
  await db.raw.run(
    `INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, status, added_at, last_seen_at) VALUES ('mf1', ?, 5, 0, 'item1', 'ep1', 'ok', 0, 0)`,
    [episodePath],
  );
  const secondPath = join(mediaDir, "Example.Show.S01E02.mkv");
  writeFileSync(secondPath, "video");
  await db.raw.run(
    `INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, status, added_at, last_seen_at) VALUES ('mf2', ?, 5, 0, 'item1', 'ep2', 'ok', 0, 0)`,
    [secondPath],
  );
});

afterEach(async () => {
  await db.close();
  rmSync(mediaDir, { recursive: true, force: true });
});

describe("subtitle inventory", () => {
  it("tracks sidecars and embedded streams, marks stale files, and resolves exact targets", async () => {
    const english = join(mediaDir, "Example.Show.S01E01.en.srt");
    const forced = join(mediaDir, "Example.Show.S01E01.eng.forced.ass");
    writeFileSync(english, "1\n00:00:01,000 --> 00:00:02,000\nHello");
    writeFileSync(forced, "[Script Info]");
    await db.raw.run(
      `INSERT INTO media_analysis (id, path, size, mtime, analyzer_version, subtitles, analyzed_at)
       VALUES ('analysis1', ?, 5, 0, 'test', ?, 0)`,
      [episodePath, JSON.stringify([{ index: 4, codec: "subrip", language: "eng", title: "English SDH", default: 1, hearingImpaired: 1 }])],
    );

    await service.refreshMediaFile("mf1");
    const tracks = await service.listTracks("mf1");
    expect(tracks).toHaveLength(3);
    expect(tracks.find((track) => track.path === english)).toMatchObject({ language: "en", kind: "external", forced: false });
    expect(tracks.find((track) => track.path === forced)).toMatchObject({ language: "en", forced: true, format: "ass" });
    expect(tracks.find((track) => track.kind === "embedded")).toMatchObject({ language: "en", streamIndex: 4, default: true, hearingImpaired: true });

    const target = await service.getTarget("mf1");
    expect(target).toMatchObject({ mediaFileId: "mf1", itemId: "item1", episodeId: "ep1", seasonNumber: 1, episodeNumber: 1, episodeTitle: "Pilot" });
    expect(await service.getTarget("missing")).toBeNull();

    rmSync(english);
    await service.refreshMediaFile("mf1");
    expect((await service.listTracks("mf1")).some((track) => track.path === english)).toBe(false);
  });

  it("derives wanted rows from full-language coverage and per-item opt-in", async () => {
    writeFileSync(join(mediaDir, "Example.Show.S01E01.en.srt"), "subtitle");
    await service.refreshMediaFile("mf1");
    await service.refreshMediaFile("mf2");

    expect((await service.listItem("item1"))[0]?.missing).toEqual([]);
    expect((await service.listItem("item1"))[1]?.missing).toEqual([{ language: "en", forced: "any", hearingImpaired: "any" }]);
    expect((await service.listWanted({ autoOnly: true }))).toEqual([]);

    await db.raw.run(`UPDATE library_items SET subtitle_auto = 1 WHERE id = 'item1'`);
    const wanted = await service.listWanted({ autoOnly: true });
    expect(wanted.map((file) => file.target.mediaFileId)).toEqual(["mf2"]);
    expect(await service.listWanted({ language: "fr" })).toEqual([]);

    await service.recordHistory({ mediaFileId: "mf2", itemId: "item1", episodeId: "ep2", action: "search", status: "completed", language: "en", detail: "No results" });
    expect(await db.raw.get(`SELECT action, status, language FROM subtitle_history WHERE media_file_id = 'mf2'`)).toMatchObject({ action: "search", status: "completed", language: "en" });
  });

  it("does not treat forced or unknown-language tracks as full subtitles", () => {
    const profile: SubtitleProfile = {
      id: "profile",
      name: "English full",
      isDefault: false,
      languages: [{ language: "en", forced: "any", hearingImpaired: "any" }],
    };
    const track = (overrides: Partial<SubtitleTrack>): SubtitleTrack => ({
      id: "track", mediaFileId: "mf", kind: "external", path: null, streamIndex: null,
      language: "en", format: "srt", title: null, forced: false, default: false,
      hearingImpaired: false, origin: "import", providerId: null, providerSubtitleId: null,
      providerFileId: null, releaseName: null, score: null, present: true, ...overrides,
    });
    expect(missingRequirements(profile, [track({ forced: true })])).toHaveLength(1);
    expect(missingRequirements(profile, [track({ language: null })])).toHaveLength(1);
    expect(missingRequirements(profile, [track({})])).toEqual([]);

    const sdhOnly = { ...profile, languages: [{ language: "en" as const, forced: "any" as const, hearingImpaired: "only" as const }] };
    expect(missingRequirements(sdhOnly, [track({})])).toHaveLength(1);
    expect(missingRequirements(sdhOnly, [track({ hearingImpaired: true })])).toEqual([]);
  });
});
