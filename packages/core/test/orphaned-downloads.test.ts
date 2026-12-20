import { beforeEach, describe, expect, it } from "vitest";
import { createSqliteDb } from "../src/db/sqlite.js";
import { migrate } from "../src/db/migrate.js";
import { silentLogger } from "../src/lib/logger.js";
import { AcquisitionService } from "../src/orchestration/acquisition.js";
import type { Db } from "../src/db/index.js";
import type { DownloadClientAdapter, EngineDownload } from "../src/downloads/types.js";

let db: Db;

const ITEM = "item-1";
const ORPHAN_HASH = "eeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeeee";

beforeEach(async () => {
  db = createSqliteDb(":memory:");
  await migrate(db, new URL("../drizzle", import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, "$1"));
});

describe("untracked torrent recovery", () => {
  it("adopts a whydah-tagged engine torrent whose earlier URL add was recorded as failed", async () => {
    const now = Date.now();
    await db.raw.run(
      `INSERT INTO release_decisions (id, item_id, source, release, accepted, reasons, created_at)
       VALUES (?, ?, 'announcement', ?, 1, '[]', ?)`,
      ["dec-1", ITEM, JSON.stringify({ title: "Black Clover S02E10 1080p CR WEB-DL", season: 2, episodes: [10] }), now],
    );
    await db.raw.run(
      `INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status, failure_reason)
       VALUES (?, ?, 'qbt', NULL, ?, 'failed', ?)`,
      ["grab-1", "dec-1", now, "Torrent was added but could not be located in qBittorrent"],
    );
    const orphan: EngineDownload = {
      id: ORPHAN_HASH,
      title: "Black.Clover.2017.S02E10.1080p.CR.WEB-DL.DUAL.DDP2.0.H.264-AnoZu.mkv",
      kind: "torrent",
      state: "seeding",
      size: 1_825_361_101,
      downloaded: 1_825_361_101,
      uploaded: 0,
      ratio: 0,
      downSpeed: 0,
      upSpeed: 0,
      progress: 1,
      category: "whydah",
      tags: [ITEM, "whydah"],
      savePath: "/storage/downloads",
      contentPath: "/storage/downloads/Black.Clover.2017.S02E10.1080p.CR.WEB-DL.DUAL.DDP2.0.H.264-AnoZu.mkv",
      seedingTimeSeconds: 10,
      isPrivate: false,
      isPublic: true,
      trackerUrl: "https://tracker.nekobt.to/api/tracker/public/announce",
      addedAt: now,
    };
    const adapter = {
      id: "qbt",
      version: "1.0.0",
      label: "qBittorrent",
      kind: "torrent",
      list: async () => [orphan],
      get: async () => orphan,
    } as unknown as DownloadClientAdapter;
    const registry = {
      list: () => [adapter],
      tryGet: (id: string) => (id === "qbt" ? adapter : undefined),
    };
    const acquisition = new AcquisitionService({
      db,
      logger: silentLogger,
      clients: registry as never,
      defaultCategory: async () => "whydah",
    });

    const result = await acquisition.refreshDownloads();

    const row = await db.raw.get<{ id: string; grab_id: string; external_id: string; title: string; status: string }>(
      `SELECT id, grab_id, external_id, title, status FROM downloads WHERE external_id = ?`,
      [ORPHAN_HASH],
    );
    expect(row).toBeTruthy();
    expect(row!.grab_id).toBe("grab-1");
    expect(row!.title).toBe("Black Clover S02E10 1080p CR WEB-DL");
    expect(row!.status).toBe("completed");
    expect(result.completed).toEqual([row!.id]);
    const grab = await db.raw.get<{ download_id: string; status: string; failure_reason: string | null }>(
      `SELECT download_id, status, failure_reason FROM grabs WHERE id = 'grab-1'`,
    );
    expect(grab).toEqual({ download_id: ORPHAN_HASH, status: "completed", failure_reason: null });
  });
});
