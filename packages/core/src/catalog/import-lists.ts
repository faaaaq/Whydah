import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import type { MetadataService } from "../metadata/service.js";
import type { CatalogService } from "../catalog/items.js";
import type { ConfigService } from "../catalog/config.js";
import { ulid } from "../lib/ids.js";
import { notFound, badRequest } from "../lib/errors.js";

export type ImportListKind = "tmdb-trending-movie" | "tmdb-trending-series" | "tmdb-popular-movie" | "tmdb-popular-series";

export interface ImportList {
  id: string;
  kind: ImportListKind;
  name: string;
  settings: { rootFolderId?: string; qualityProfileId?: string };
  autoMonitor: boolean;
  syncIntervalMin: number;
  enabled: boolean;
  lastSyncAt: number | null;
}

interface Row {
  id: string;
  kind: ImportListKind;
  name: string;
  settings_enc: string | null;
  auto_monitor: number;
  sync_interval_min: number;
  enabled: number;
  last_sync_at: number | null;
}

/** TMDB list sync: adds new titles to the library without a second add path. */
export class ImportListService {
  constructor(
    private readonly deps: { db: Db; logger: Logger; metadata: MetadataService; catalog: CatalogService; config: ConfigService },
  ) {}

  private map(row: Row): ImportList {
    let settings: ImportList["settings"] = {};
    try {
      settings = row.settings_enc ? JSON.parse(row.settings_enc) : {};
    } catch {
      settings = {};
    }
    return {
      id: row.id,
      kind: row.kind,
      name: row.name,
      settings,
      autoMonitor: !!row.auto_monitor,
      syncIntervalMin: Number(row.sync_interval_min),
      enabled: !!row.enabled,
      lastSyncAt: row.last_sync_at ? Number(row.last_sync_at) : null,
    };
  }

  async list(): Promise<ImportList[]> {
    return (await this.deps.db.raw.all<Row>(`SELECT * FROM import_lists ORDER BY name`)).map((row) => this.map(row));
  }

  async save(input: {
    id?: string;
    kind: ImportListKind;
    name: string;
    settings?: ImportList["settings"];
    autoMonitor?: boolean;
    syncIntervalMin?: number;
    enabled?: boolean;
  }): Promise<ImportList> {
    if (!input.name?.trim()) throw badRequest("List name is required");
    const id = input.id?.trim() || ulid();
    await this.deps.db.raw.run(
      `INSERT INTO import_lists (id, kind, name, settings_enc, auto_monitor, sync_interval_min, enabled, last_sync_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, NULL)
       ON CONFLICT(id) DO UPDATE SET kind = excluded.kind, name = excluded.name, settings_enc = excluded.settings_enc,
         auto_monitor = excluded.auto_monitor, sync_interval_min = excluded.sync_interval_min, enabled = excluded.enabled`,
      [
        id,
        input.kind,
        input.name.trim(),
        JSON.stringify(input.settings ?? {}),
        input.autoMonitor ? 1 : 0,
        input.syncIntervalMin ?? 1440,
        input.enabled === false ? 0 : 1,
      ],
    );
    const row = await this.deps.db.raw.get<Row>(`SELECT * FROM import_lists WHERE id = ?`, [id]);
    return this.map(row!);
  }

  async remove(id: string): Promise<void> {
    await this.deps.db.raw.run(`DELETE FROM import_lists WHERE id = ?`, [id]);
  }

  async sync(id: string): Promise<{ found: number; added: number; skipped: number }> {
    const row = await this.deps.db.raw.get<Row>(`SELECT * FROM import_lists WHERE id = ?`, [id]);
    if (!row) throw notFound("Import list");
    const list = this.map(row);
    const mediaKind = list.kind.endsWith("movie") ? "movie" : "series";
    const results = list.kind.startsWith("tmdb-trending")
      ? await this.deps.metadata.trending(mediaKind, "week")
      : await this.deps.metadata.popular(mediaKind);
    const roots = await this.deps.config.rootFolders();
    const rootFolderId =
      list.settings.rootFolderId ||
      roots.find((root) => root.category === (mediaKind === "movie" ? "movies" : "series"))?.id ||
      roots[0]?.id;
    const profiles = await this.deps.config.qualityProfiles();
    const qualityProfileId = list.settings.qualityProfileId || profiles[0]?.id;
    if (!rootFolderId || !qualityProfileId) throw badRequest("Add a root folder and quality profile before syncing an import list");

    const owned = new Set(
      (await this.deps.db.raw.all<{ tmdb_id: number }>(`SELECT tmdb_id FROM library_items WHERE kind = ? AND tmdb_id IS NOT NULL`, [mediaKind])).map(
        (item) => Number(item.tmdb_id),
      ),
    );
    let added = 0;
    let skipped = 0;
    for (const result of results) {
      if (!result.ids.tmdb || owned.has(result.ids.tmdb)) {
        skipped++;
        continue;
      }
      const metadata = mediaKind === "movie"
        ? await this.deps.metadata.getMovie(result.ids, "newItem")
        : await this.deps.metadata.getSeries(result.ids, "newItem");
      if (!metadata) {
        skipped++;
        continue;
      }
      await this.deps.catalog.add({
        kind: mediaKind,
        metadata,
        rootFolderId,
        qualityProfileId,
        monitored: list.autoMonitor,
      });
      owned.add(result.ids.tmdb);
      added++;
    }
    await this.deps.db.raw.run(`UPDATE import_lists SET last_sync_at = ? WHERE id = ?`, [Date.now(), id]);
    await this.deps.db.raw.run(
      `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'library', ?, ?)`,
      [ulid(), Date.now(), `Import list: ${list.name}`, `${results.length} titles · ${added} added · ${skipped} already in library`],
    );
    this.deps.logger.info({ list: list.id, found: results.length, added, skipped }, "import list synced");
    return { found: results.length, added, skipped };
  }

  async syncDue(): Promise<number> {
    const rows = await this.deps.db.raw.all<Row>(`SELECT * FROM import_lists WHERE enabled = 1`);
    let synced = 0;
    for (const row of rows) {
      const due = !row.last_sync_at || Date.now() - Number(row.last_sync_at) >= Number(row.sync_interval_min) * 60_000;
      if (!due) continue;
      await this.sync(row.id).catch((err: Error) => this.deps.logger.warn({ err, list: row.id }, "import list sync failed"));
      synced++;
    }
    return synced;
  }
}
