import { beforeEach, describe, expect, it } from "vitest";
import { createSqliteDb } from "../src/db/sqlite.js";
import { migrate } from "../src/db/migrate.js";
import { silentLogger } from "../src/lib/logger.js";
import { CatalogService } from "../src/catalog/items.js";
import { ConfigService } from "../src/catalog/config.js";
import { SearchService } from "../src/search/service.js";
import { AcquisitionService } from "../src/orchestration/acquisition.js";
import { AnnouncementService, type AnnounceSourceRecord } from "../src/announce/service.js";
import { parseReleaseName } from "../src/release/parser.js";
import type { Db } from "../src/db/index.js";
import type { IndexerService } from "../src/indexers/service.js";

let db: Db;
let catalog: CatalogService;
let search: SearchService;
let acquisition: AcquisitionService;

const ITEM = "item-abbott";
const EPISODE = "ep-s06e08";

async function addSeries(airDate = Date.now() - 86_400_000) {
  await db.raw.run(
    `INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, quality_profile_id, added_at, updated_at)
     VALUES (?, 'series', 'Abbott Elementary', 'abbott elementary', 2021, 'continuing', 1, 'hd', ?, ?)`,
    [ITEM, Date.now(), Date.now()],
  );
  await db.raw.run(
    `INSERT INTO episodes (id, item_id, season_number, episode_number, air_date, title, monitored, has_file, mapping_source, mapping_confidence)
     VALUES (?, ?, 6, 8, ?, 'Parents', 1, 0, 'provider', 'high')`,
    [EPISODE, ITEM, airDate],
  );
}

beforeEach(async () => {
  db = createSqliteDb(":memory:");
  await migrate(db, new URL("../drizzle", import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, "$1"));
  catalog = new CatalogService({ db, logger: silentLogger });
  const config = new ConfigService(db);
  await config.saveQualityProfile({
    id: "hd",
    name: "HD-1080p",
    items: [10],
    cutoffQualityId: 10,
    upgradeAllowed: false,
  });
  search = new SearchService({
    db,
    logger: silentLogger,
    catalog,
    config,
    indexers: {} as IndexerService,
  });
  acquisition = new AcquisitionService({
    db,
    logger: silentLogger,
    clients: {} as never,
    defaultCategory: async () => "tv",
  });
});

describe("announcement library acquisition", () => {
  it("evaluates an announced episode and returns the missing episode target", async () => {
    await addSeries();
    const release = { ...parseReleaseName("Abbott Elementary S06E08 1080p WEB h264-ETHEL"), sizeBytes: 1_500_000_000 };

    const result = await search.evaluateAnnouncedRelease(ITEM, release);

    expect(result).not.toBeNull();
    expect(result!.evaluation.accepted).toBe(true);
    expect(result!.label).toBe("S06E08");
    expect(result!.season).toBe(6);
    expect(result!.episodeIds).toEqual([EPISODE]);
  });

  it("targets a monitored missing episode announced before its scheduled air date", async () => {
    await addSeries(Date.now() + 3 * 86_400_000);
    const release = { ...parseReleaseName("Abbott Elementary S06E08 1080p WEB h264-ETHEL"), sizeBytes: 1_500_000_000 };

    const result = await search.evaluateAnnouncedRelease(ITEM, release);

    expect(result).not.toBeNull();
    expect(result!.evaluation.accepted).toBe(true);
    expect(result!.label).toBe("S06E08");
    expect(result!.episodeIds).toEqual([EPISODE]);
  });

  it("rejects a release that the item's quality profile does not allow", async () => {
    await addSeries();
    const release = { ...parseReleaseName("Abbott Elementary S06E08 720p WEB h264-ETHEL"), sizeBytes: 700_000_000 };

    const result = await search.evaluateAnnouncedRelease(ITEM, release);

    expect(result).not.toBeNull();
    expect(result!.evaluation.accepted).toBe(false);
    expect(result!.evaluation.summary).toMatch(/not in quality profile/i);
  });

  it("ignores an episode that is already on disk", async () => {
    await addSeries();
    await db.raw.run(`UPDATE episodes SET has_file = 1 WHERE id = ?`, [EPISODE]);
    const release = { ...parseReleaseName("Abbott Elementary S06E08 1080p WEB h264-ETHEL"), sizeBytes: 1_500_000_000 };

    expect(await search.evaluateAnnouncedRelease(ITEM, release)).toBeNull();
  });

  it("ignores an episode that is not monitored", async () => {
    await addSeries();
    await db.raw.run(`UPDATE episodes SET monitored = 0 WHERE id = ?`, [EPISODE]);
    const release = { ...parseReleaseName("Abbott Elementary S06E08 1080p WEB h264-ETHEL"), sizeBytes: 1_500_000_000 };

    expect(await search.evaluateAnnouncedRelease(ITEM, release)).toBeNull();
  });

  it("evaluates movies against their item profile", async () => {
    await db.raw.run(
      `INSERT INTO library_items (id, kind, title, sort_title, year, status, monitored, quality_profile_id, added_at, updated_at)
       VALUES ('item-movie', 'movie', 'A Movie', 'a movie', 2024, 'released', 1, 'hd', ?, ?)`,
      [Date.now(), Date.now()],
    );
    const release = { ...parseReleaseName("A.Movie.2024.1080p.WEB-DL.h264-GRP"), sizeBytes: 4_000_000_000 };

    const result = await search.evaluateAnnouncedRelease("item-movie", release);

    expect(result).not.toBeNull();
    expect(result!.evaluation.accepted).toBe(true);
    expect(result!.target).toBeNull();
    expect(result!.episodeIds).toEqual([]);
  });

  it("detects an episode that already has an active grab so a burst grabs once", async () => {
    await addSeries();
    const now = Date.now();
    await db.raw.run(
      `INSERT INTO release_decisions (id, item_id, episode_id, source, release, score, accepted, created_at)
       VALUES ('decision-1', ?, ?, 'announcement', '{}', 100, 1, ?)`,
      [ITEM, EPISODE, now],
    );
    await db.raw.run(
      `INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status)
       VALUES ('grab-1', 'decision-1', 'client-1', 'external-1', ?, 'queued')`,
      [now],
    );
    await db.raw.run(
      `INSERT INTO downloads (id, grab_id, client_id, external_id, title, kind, status, last_update_at)
       VALUES ('download-1', 'grab-1', 'client-1', 'external-1', 'Abbott Elementary S06E08 1080p WEB h264-ETHEL', 'torrent', 'downloading', ?)`,
      [now],
    );

    expect(await acquisition.hasActiveEpisode(ITEM, [EPISODE])).toBe(true);

    await db.raw.run(`UPDATE downloads SET status = 'imported' WHERE id = 'download-1'`);
    expect(await acquisition.hasActiveEpisode(ITEM, [EPISODE])).toBe(false);
  });

  it("grabs the first announce for a missing episode and skips the rest of the burst", async () => {
    await addSeries();
    const indexers = {
      adapterFor: async () => ({
        resolveByTitle: async (title: string) => ({
          title,
          guid: `guid:${title}`,
          downloadUrl: "https://tracker.example/download/1",
          size: 1_500_000_000,
          publishDate: Date.now(),
          categories: [5030],
          indexerId: "idx",
          indexerName: "IPTorrents",
          indexerPriority: 25,
          freeleech: false,
          flags: [],
          attributes: {},
        }),
      }),
    } as unknown as IndexerService;
    const active = new Set<string>();
    const grabs: { itemId: string; title: string; episodeIds?: string[] }[] = [];
    const fakeAcquisition = {
      hasActiveEpisode: async (_itemId: string, ids: string[]) => ids.some((id) => active.has(id)),
      activeReleaseTitles: async () => new Set<string>(),
      grabParsed: async (itemId: string, release: { title: string }, _source: string, extra: { episodeIds?: string[] }) => {
        grabs.push({ itemId, title: release.title, episodeIds: extra.episodeIds });
        for (const id of extra.episodeIds ?? []) active.add(id);
        return {};
      },
    } as unknown as AcquisitionService;
    const announcements = new AnnouncementService({
      db,
      logger: silentLogger,
      secrets: {} as never,
      indexers,
      acquisition: fakeAcquisition,
      search,
    });
    const source: AnnounceSourceRecord = {
      id: "source-ipt",
      kind: "irc",
      name: "IPTorrents IRC",
      indexerId: "idx",
      settings: { host: "irc.example", channels: ["#announce"], indexerId: "idx" },
      enabled: true,
      status: "connected",
      lastEventAt: null,
      lastError: null,
    };
    await announcements.saveFilter({
      name: "IPT acquire",
      sourceIds: [source.id],
      filter: {
        type: "group",
        logic: "and",
        children: [{ type: "condition", field: "resolution", operator: "greaterThan", value: 0 }],
      },
      action: { type: "acquire" },
    });

    await announcements.handleIrcLine(source, "New: [TV] Abbott.Elementary.S06E08.1080p.WEB.h264-ETHEL [1.4 GB]");
    await announcements.handleIrcLine(source, "New: [TV] Abbott.Elementary.S06E08.1080p.HEVC.x265-MeGusta [1.4 GB]");

    expect(grabs).toHaveLength(1);
    expect(grabs[0]!.itemId).toBe(ITEM);
    expect(grabs[0]!.episodeIds).toEqual([EPISODE]);
  });

  it("grabs a pre-air announce whose release name includes the episode title", async () => {
    await addSeries(Date.now() + 3 * 86_400_000);
    const indexers = {
      adapterFor: async () => ({
        resolveByTitle: async (title: string) => ({
          title,
          guid: `guid:${title}`,
          downloadUrl: "https://tracker.example/download/1",
          size: 1_500_000_000,
          publishDate: Date.now(),
          categories: [5030],
          indexerId: "idx",
          indexerName: "IPTorrents",
          indexerPriority: 25,
          freeleech: false,
          flags: [],
          attributes: {},
        }),
      }),
    } as unknown as IndexerService;
    const grabs: { itemId: string; title: string; episodeIds?: string[] }[] = [];
    const fakeAcquisition = {
      hasActiveEpisode: async () => false,
      activeReleaseTitles: async () => new Set<string>(),
      grabParsed: async (itemId: string, release: { title: string }, _source: string, extra: { episodeIds?: string[] }) => {
        grabs.push({ itemId, title: release.title, episodeIds: extra.episodeIds });
        return {};
      },
    } as unknown as AcquisitionService;
    const announcements = new AnnouncementService({
      db,
      logger: silentLogger,
      secrets: {} as never,
      indexers,
      acquisition: fakeAcquisition,
      search,
    });
    const source: AnnounceSourceRecord = {
      id: "source-ipt",
      kind: "irc",
      name: "IPTorrents IRC",
      indexerId: "idx",
      settings: { host: "irc.example", channels: ["#announce"], indexerId: "idx" },
      enabled: true,
      status: "connected",
      lastEventAt: null,
      lastError: null,
    };
    await announcements.saveFilter({
      name: "IPT acquire",
      sourceIds: [source.id],
      filter: {
        type: "group",
        logic: "and",
        children: [{ type: "condition", field: "resolution", operator: "greaterThan", value: 0 }],
      },
      action: { type: "acquire" },
    });

    await announcements.handleIrcLine(source, "New: [TV] Abbott.Elementary.S06E08.Parents.1080p.WEB.h264-ETHEL [1.4 GB]");

    expect(grabs).toHaveLength(1);
    expect(grabs[0]!.itemId).toBe(ITEM);
    expect(grabs[0]!.episodeIds).toEqual([EPISODE]);
  });

  it("does not auto-match episode releases when nothing aired is missing", async () => {
    await addSeries(Date.now() + 3 * 86_400_000);
    const indexers = {
      search: async () => ({
        results: [{
          title: "Abbott Elementary S06E08 1080p WEB h264-ETHEL",
          guid: "guid:1",
          downloadUrl: "https://tracker.example/download/1",
          size: 1_500_000_000,
          publishDate: Date.now(),
          categories: [5030],
          indexerId: "idx",
          indexerName: "IPTorrents",
          indexerPriority: 25,
          freeleech: false,
          flags: [],
          attributes: {},
        }],
        errors: [],
      }),
    } as unknown as IndexerService;
    const config = new ConfigService(db);
    const searchWithIndexers = new SearchService({
      db,
      logger: silentLogger,
      catalog,
      config,
      indexers,
    });

    const response = await searchWithIndexers.searchForItem(ITEM);

    expect(response.hits).toHaveLength(1);
    expect(response.hits[0]!.evaluation.accepted).toBe(false);
  });

  it("queues a scoped search when the announced release does not pass the profile", async () => {
    await addSeries();
    const searches: { itemId: string; season?: number; episode?: number; scope?: string }[] = [];
    const fakeAcquisition = {
      hasActiveEpisode: async () => false,
      activeReleaseTitles: async () => new Set<string>(),
      grabParsed: async () => {
        throw new Error("should not grab a rejected release");
      },
    } as unknown as AcquisitionService;
    const announcements = new AnnouncementService({
      db,
      logger: silentLogger,
      secrets: {} as never,
      indexers: {} as IndexerService,
      acquisition: fakeAcquisition,
      search,
      requestSearch: async (itemId, opts) => {
        searches.push({ itemId, ...opts });
      },
    });
    const source: AnnounceSourceRecord = {
      id: "source-ipt",
      kind: "irc",
      name: "IPTorrents IRC",
      indexerId: "idx",
      settings: { host: "irc.example", channels: ["#announce"], indexerId: "idx" },
      enabled: true,
      status: "connected",
      lastEventAt: null,
      lastError: null,
    };
    await announcements.saveFilter({
      name: "IPT acquire",
      sourceIds: [source.id],
      filter: {
        type: "group",
        logic: "and",
        children: [{ type: "condition", field: "resolution", operator: "greaterThan", value: 0 }],
      },
      action: { type: "acquire" },
    });

    await announcements.handleIrcLine(source, "New: [TV] Abbott.Elementary.S06E08.720p.WEB.h264-ETHEL [700 MB]");

    expect(searches).toEqual([{ itemId: ITEM, season: 6, episode: 8, scope: "episode" }]);
  });
});
