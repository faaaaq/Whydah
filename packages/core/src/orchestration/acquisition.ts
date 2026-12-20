import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import type { EventBus } from "../lib/events.js";
import type { ProviderRegistry } from "../providers/registry.js";
import type { AddDownloadRequest, DownloadClientAdapter, EngineDownload } from "../downloads/types.js";
import { ulid } from "../lib/ids.js";
import { badRequest, notFound, WhydahError } from "../lib/errors.js";
import type { ParsedRelease } from "../release/types.js";
import type { IndexerService } from "../indexers/service.js";
import type { SettingsStore } from "../lib/settings.js";
import { evaluateAudioPolicy } from "../evaluation/audioPolicy.js";
import { parseReleaseName } from "../release/parser.js";
import { infoHashFromTorrent } from "../downloads/torrent.js";
import { translateDownloadPath } from "../downloads/paths.js";
import { usesAnimeAudioPolicy } from "../modules/kinds.js";

/**
 * `when` is a reserved SQL keyword, so the routing-rule column must stay quoted
 * on both SQLite and PostgreSQL.
 */
export const DOWNLOAD_ROUTING_RULES_SQL =
  `SELECT "when" AS "when", prefer, client_id, sort_order FROM download_routing_rules WHERE enabled = 1 ORDER BY sort_order`;

/**
 * Acquisition: grab decisions → client routing → download tracking.
 *
 * Every grab records: why (decision + reasons), where it came from (indexer),
 * and which client was chosen and why. That trace is what the Activity screen
 * shows.
 */

export interface GrabResult {
  grabId: string;
  downloadId: string;
  clientId: string;
  clientName: string;
  downloadIdExternal: string;
}

interface ClientRow {
  id: string;
  name: string;
  kind: "torrent" | "usenet";
  engine: string;
  priority: number;
  category: string | null;
  download_dir: string | null;
  enabled: number;
}

export class AcquisitionService {
  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      events?: EventBus;
      clients: ProviderRegistry<DownloadClientAdapter>;
      defaultCategory: () => Promise<string>;
      /** Optional: lets private trackers' .torrent files be fetched with a session. */
      indexers?: IndexerService;
      settings?: SettingsStore;
    },
  ) {}

  /** Grabs a parsed release for an item (from search, RSS, announcements). */
  async grabParsed(
    itemId: string,
    release: ParsedRelease,
    source: "manual" | "search" | "announcement" | "automation" | "rss",
    extra: {
      episodeIds?: string[];
      versionId?: string;
      evaluationReasons?: unknown;
      score?: number;
      season?: number;
      /** Manually uploaded .torrent bytes or a user-supplied magnet/URL. */
      torrentSource?: AddDownloadRequest["source"];
    } = {},
  ): Promise<GrabResult> {
    if (!release.downloadUrl && !release.magnetUrl && !release.infoHash && !extra.torrentSource) {
      throw badRequest("Release has no download link (magnet, torrent or NZB)");
    }
    // Manual grabs are an explicit override; automatic sources must honour the
    // global anime audio policy, even when they bypass interactive search.
    if (source !== "manual" && this.deps.settings) {
      const item = await this.deps.db.raw.get<{ kind: string }>(`SELECT kind FROM library_items WHERE id = ?`, [itemId]);
      if (item && usesAnimeAudioPolicy(item.kind)) {
        const settings = await this.deps.settings.load();
        if (settings.anime.audioPolicy !== "any") {
          const audio = evaluateAudioPolicy(settings.anime.audioPolicy, release.audioLanguages, {
            allowUnverified: settings.anime.allowUnverifiedAudio,
            titleText: release.title,
          });
          if (!audio.satisfied) {
            throw new WhydahError("audio_policy_blocked", audio.reason, { status: 409, details: audio });
          }
        }
      }
    }
    const kind: "torrent" | "usenet" = release.nzbUrl || release.downloadUrl?.includes("nzb") ? "usenet" : "torrent";
    const client = await this.route(release, kind);

    const decisionId = ulid();
    const grabId = ulid();
    const now = Date.now();
    await this.deps.db.raw.run(
      `INSERT INTO release_decisions (id, item_id, episode_id, version_id, source, indexer_id, release, score, accepted, reasons, created_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, ?)`,
      [
        decisionId, itemId, extra.episodeIds?.[0] ?? null, extra.versionId ?? null, source, release.indexerId ?? null,
        JSON.stringify({ title: release.title, size: release.sizeBytes, quality: release.resolution, group: release.releaseGroup, audio: release.audioLanguages }),
        extra.score ?? 0, JSON.stringify(extra.evaluationReasons ?? []), now,
      ],
    );

    let added;
    try {
      added = await this.addToClient(client, release, kind, ["whydah", itemId], extra.torrentSource);
    } catch (err) {
      await this.deps.db.raw.run(
        `INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status, failure_reason) VALUES (?, ?, ?, NULL, ?, 'failed', ?)`,
        [grabId, decisionId, client.id, now, (err as Error).message],
      );
      await this.activity("error", "grab", `Failed to add "${release.title}"`, (err as Error).message, itemId, grabId);
      throw err;
    }

    // The engine may already hold this exact torrent (e.g. a failed import was
    // retried by a later search, or two searches raced). Reuse the existing
    // download row instead of violating the (client_id, external_id) key.
    const existingDownload = await this.deps.db.raw.get<{ id: string; grab_id: string | null }>(
      `SELECT id, grab_id FROM downloads WHERE client_id = ? AND external_id = ?`,
      [client.id, added.id],
    );
    if (existingDownload) {
      return {
        grabId: existingDownload.grab_id ?? grabId,
        downloadId: existingDownload.id,
        clientId: client.id,
        clientName: client.name,
        downloadIdExternal: added.id,
      };
    }

    const downloadRowId = ulid();
    await this.deps.db.raw.transaction(async () => {
      await this.deps.db.raw.run(
        `INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status) VALUES (?, ?, ?, ?, ?, 'queued')`,
        [grabId, decisionId, client.id, added.id, now],
      );
      await this.deps.db.raw.run(
        `INSERT INTO downloads (id, grab_id, client_id, external_id, title, kind, size, status, category, last_update_at)
         VALUES (?, ?, ?, ?, ?, ?, ?, 'downloading', ?, ?)`,
        [downloadRowId, grabId, client.id, added.id, release.title, kind, release.sizeBytes, client.category ?? null, now],
      );
    });
    await this.activity(
      "info",
      "grab",
      `Grabbed "${release.title}"`,
      `via ${release.indexerName ?? "manual"} → ${client.name}`,
      itemId,
      grabId,
    );
    await this.deps.events?.emit("release.grabbed", { grabId, itemId, releaseTitle: release.title, clientId: client.id });
    return {
      grabId,
      downloadId: downloadRowId,
      clientId: client.id,
      clientName: client.name,
      downloadIdExternal: added.id,
    };
  }

  /**
   * Adds a user-supplied .torrent/magnet/URL for a specific library item. It
   * skips indexer evaluation (the user chose the release) but otherwise uses
   * the normal routing, tracking and import pipeline.
   */
  async grabManualTorrent(
    itemId: string,
    input: {
      title: string;
      source: AddDownloadRequest["source"];
      season?: number;
      episode?: number;
    },
  ): Promise<GrabResult> {
    const item = await this.deps.db.raw.get<{ id: string; kind: "movie" | "series" | "anime" }>(
      `SELECT id, kind FROM library_items WHERE id = ?`,
      [itemId],
    );
    if (!item) throw notFound("Library item");
    const release: ParsedRelease = {
      ...parseReleaseName(input.title),
      title: input.title,
      sizeBytes: 0,
      freeleech: false,
    };
    if (input.source.type === "file" && input.source.value instanceof Uint8Array) {
      const hash = infoHashFromTorrent(input.source.value);
      if (!hash) throw badRequest("That file is not a valid .torrent");
      release.infoHash = hash;
    } else if (input.source.type === "magnet" && typeof input.source.value === "string") {
      release.magnetUrl = input.source.value;
    } else if (input.source.type === "url" && typeof input.source.value === "string") {
      release.downloadUrl = input.source.value;
    }
    let episodeIds: string[] | undefined;
    if (item.kind !== "movie" && input.season !== undefined && input.episode !== undefined) {
      const episode = await this.deps.db.raw.get<{ id: string }>(
        `SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
        [itemId, input.season, input.episode],
      );
      if (episode) episodeIds = [episode.id];
    }
    return this.grabParsed(itemId, release, "manual", {
      episodeIds,
      season: input.season,
      torrentSource: input.source,
      evaluationReasons: [{ rule: "Manual torrent", status: "pass", detail: "User-supplied .torrent or link" }],
      score: 0,
    });
  }

  /**
   * Grabs a release without linking it to a library item (Autobrr-style).
   * The release is downloaded now; the import job matches it to the library
   * afterwards (or it stays available for manual import).
   */
  async grabStandalone(
    release: ParsedRelease,
    source: "announcement" | "manual" | "automation" = "announcement",
    opts: { clientId?: string; score?: number; reasons?: unknown } = {},
  ): Promise<GrabResult> {
    if (!release.downloadUrl && !release.magnetUrl && !release.infoHash) {
      throw badRequest("Release has no download link (magnet, torrent or NZB)");
    }
    const kind: "torrent" | "usenet" = release.nzbUrl || release.downloadUrl?.includes("nzb") ? "usenet" : "torrent";
    const client = opts.clientId ? await this.clientById(opts.clientId, kind) : await this.route(release, kind);

    const decisionId = ulid();
    const grabId = ulid();
    const now = Date.now();
    await this.deps.db.raw.run(
      `INSERT INTO release_decisions (id, item_id, episode_id, version_id, source, indexer_id, release, score, accepted, reasons, created_at)
       VALUES (?, NULL, NULL, NULL, ?, ?, ?, ?, 1, ?, ?)`,
      [
        decisionId, source, release.indexerId ?? null,
        JSON.stringify({ title: release.title, size: release.sizeBytes, quality: release.resolution, group: release.releaseGroup, audio: release.audioLanguages, standalone: true }),
        opts.score ?? 0, JSON.stringify(opts.reasons ?? []), now,
      ],
    );
    let added;
    try {
      added = await this.addToClient(client, release, kind, ["whydah", "announcement"]);
    } catch (err) {
      await this.deps.db.raw.run(
        `INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status, failure_reason) VALUES (?, ?, ?, NULL, ?, 'failed', ?)`,
        [grabId, decisionId, client.id, now, (err as Error).message],
      );
      throw err;
    }
    const downloadRowId = ulid();
    await this.deps.db.raw.transaction(async () => {
      await this.deps.db.raw.run(
        `INSERT INTO grabs (id, decision_id, download_client_id, download_id, added_at, status) VALUES (?, ?, ?, ?, ?, 'queued')`,
        [grabId, decisionId, client.id, added.id, now],
      );
      await this.deps.db.raw.run(
        `INSERT INTO downloads (id, grab_id, client_id, external_id, title, kind, size, status, category, last_update_at)
         VALUES (?, ?, ?, ?, ?, ?, ?, 'downloading', ?, ?)`,
        [downloadRowId, grabId, client.id, added.id, release.title, kind, release.sizeBytes, client.category ?? null, now],
      );
    });
    await this.activity("info", "grab", `Grabbed "${release.title}"`, `announcement → ${client.name}`, release.indexerId ?? undefined, grabId);
    await this.deps.events?.emit("release.grabbed", { grabId, itemId: undefined, releaseTitle: release.title, clientId: client.id });
    return {
      grabId,
      downloadId: downloadRowId,
      clientId: client.id,
      clientName: client.name,
      downloadIdExternal: added.id,
    };
  }

  /**
   * Adds a release to a client. Private trackers require their session for the
   * .torrent download, so when the indexer adapter can fetch bytes we upload a
   * file; otherwise the URL goes to the client directly.
   */
  private async addToClient(
    client: ClientRow,
    release: ParsedRelease,
    kind: "torrent" | "usenet",
    tags: string[],
    torrentSource?: AddDownloadRequest["source"],
  ): Promise<{ id: string }> {
    const adapter = this.deps.clients.get(client.id);
    const base = {
      kind,
      title: release.title,
      category: client.category ?? (await this.deps.defaultCategory()),
      tags,
      savePath: client.download_dir ?? undefined,
    };
    if (torrentSource) return adapter.add({ ...base, source: torrentSource });
    if (release.magnetUrl) return adapter.add({ ...base, source: { type: "magnet", value: release.magnetUrl } });
    const url = release.nzbUrl ?? release.downloadUrl;
    if (!url) throw badRequest("Release has no download link (magnet, torrent or NZB)");
    if (kind === "torrent" && release.indexerId && this.deps.indexers?.adapterFor) {
      try {
        const bytes = await this.deps.indexers.fetchTorrent(release.indexerId, url);
        if (bytes && bytes.byteLength > 0) {
          return adapter.add({ ...base, source: { type: "file", value: bytes } });
        }
      } catch (err) {
        this.deps.logger.warn({ err, indexer: release.indexerId }, "could not fetch torrent with the indexer session; falling back to URL");
      }
    }
    return adapter.add({ ...base, source: { type: "url", value: url } });
  }

  private async clientById(id: string, kind: "torrent" | "usenet"): Promise<ClientRow> {
    const row = await this.deps.db.raw.get<ClientRow>(`SELECT * FROM download_clients WHERE id = ? AND enabled = 1`, [id]);
    if (!row) throw new WhidahMissingClient(kind);
    return row;
  }

  /**
   * Client routing: user routing rules first (category/freeleech/kind), then
   * client priority. A client is only chosen if it is enabled and healthy.
   */
  private async route(release: ParsedRelease, kind: "torrent" | "usenet"): Promise<ClientRow> {
    const clients = await this.deps.db.raw.all<ClientRow>(`SELECT * FROM download_clients WHERE enabled = 1 AND kind = ? ORDER BY priority ASC`, [kind]);
    if (clients.length === 0) {
      throw new WhidahMissingClient(kind);
    }
    const rules = await this.deps.db.raw.all<{ when: string | null; prefer: string; client_id: string | null; sort_order: number }>(
      DOWNLOAD_ROUTING_RULES_SQL,
    );
    for (const rule of rules) {
      const when = rule.when ? (JSON.parse(rule.when) as Record<string, unknown>) : {};
      if (when.kind && when.kind !== kind) continue;
      if (when.freeleech && !release.freeleech) continue;
      if (when.indexerId && when.indexerId !== release.indexerId) continue;
      if (when.resolution && when.resolution !== release.resolution) continue;
      if (rule.client_id) {
        const target = clients.find((c) => c.id === rule.client_id);
        if (target) return target;
      }
      const preferred = clients.find((c) => c.kind === rule.prefer);
      if (preferred) return preferred;
    }
    return clients[0]!;
  }

  /** Refreshes the downloads table from the engines (called by a polling job). */
  async refreshDownloads(): Promise<{ updated: number; completed: string[] }> {
    await this.adoptOrphanedTorrents();
    const rows = await this.deps.db.raw.all<{
      id: string;
      client_id: string;
      external_id: string;
      status: string;
      title: string;
      last_update_at: number | null;
    }>(
      `SELECT id, client_id, external_id, status, title, last_update_at FROM downloads WHERE status IN ('downloading','queued','paused','stalled','seeding','moving')`,
    );
    let updated = 0;
    const completed: string[] = [];
    const byClient = new Map<
      string,
      { id: string; client_id: string; external_id: string; status: string; title: string; last_update_at: number | null }[]
    >();
    for (const row of rows) byClient.set(row.client_id, [...(byClient.get(row.client_id) ?? []), row]);
    for (const [clientId, items] of byClient) {
      const adapter = this.deps.clients.tryGet(clientId);
      if (!adapter) continue;
      const mapping = await this.deps.db.raw.get<{ remote_path: string | null; local_path: string | null }>(
        `SELECT remote_path, local_path FROM download_clients WHERE id = ?`,
        [clientId],
      );
      let engineList;
      try {
        engineList = await adapter.list();
      } catch (err) {
        this.deps.logger.warn({ clientId, err }, "could not refresh downloads from client");
        continue;
      }
      const byId = new Map(engineList.map((d) => [d.id, d]));
      for (const item of items) {
        const d = byId.get(item.external_id);
        if (!d) {
          // The torrent was removed from the engine (or the engine lost it).
          // Keep a grace period so a brief client outage does not fail rows.
          const stale = Date.now() - (item.last_update_at ?? 0);
          if (stale < 10 * 60_000) continue;
          await this.deps.db.raw.run(
            `UPDATE downloads SET status = 'missing', speed = 0, eta = NULL, last_update_at = ? WHERE id = ?`,
            [Date.now(), item.id],
          );
          await this.deps.db.raw.run(
            `UPDATE grabs SET status = 'failed', failure_reason = ? WHERE id = (SELECT grab_id FROM downloads WHERE id = ?)`,
            [`download is no longer present in ${adapter.label}`, item.id],
          );
          await this.activity(
            "warn",
            "download",
            `Download missing: "${item.title}"`,
            `No longer present in ${adapter.label}. It was removed outside Whydah or the client lost it; the library entry was not changed.`,
          );
          await this.deps.events?.emit("download.failed", { downloadId: item.id, reason: "missing from client" });
          updated++;
          continue;
        }
        // A public-tracker policy may pause at 100% before the next refresh.
        // Treat any fully-downloaded state as completed so the import job still
        // runs; otherwise paused-at-100% torrents never reach the library.
        const finished = d.progress >= 1 && d.state !== "failed";
        const status = finished ? "completed" : d.state;
        const contentPath = d.contentPath
          ? translateDownloadPath(d.contentPath, { remotePath: mapping?.remote_path, localPath: mapping?.local_path })
          : undefined;
        const savePath = d.savePath
          ? translateDownloadPath(d.savePath, { remotePath: mapping?.remote_path, localPath: mapping?.local_path })
          : undefined;
        await this.deps.db.raw.run(
          `UPDATE downloads SET downloaded = ?, uploaded = ?, ratio = ?, speed = ?, eta = ?, status = ?, info = ?, last_update_at = ? WHERE id = ?`,
          [d.downloaded, d.uploaded ?? 0, Math.round((d.ratio ?? 0) * 100), d.downSpeed, d.eta ?? null, status, JSON.stringify({ progress: d.progress, savePath, contentPath, isPrivate: d.isPrivate, seedingTimeSeconds: d.seedingTimeSeconds }), Date.now(), item.id],
        );
        updated++;
        if (finished && item.status !== "completed") {
          completed.push(item.id);
          await this.deps.db.raw.run(`UPDATE grabs SET status = 'completed' WHERE id = (SELECT grab_id FROM downloads WHERE id = ?)`, [item.id]);
          await this.deps.events?.emit("download.completed", { downloadId: item.id, title: d.title });
        }
        if (d.state === "failed") {
          await this.deps.db.raw.run(`UPDATE grabs SET status = 'failed', failure_reason = ? WHERE id = (SELECT grab_id FROM downloads WHERE id = ?)`, [d.error ?? "download failed", item.id]);
          await this.deps.events?.emit("download.failed", { downloadId: item.id, reason: d.error ?? "download failed" });
        }
      }
    }
    return { updated, completed };
  }

  /**
   * Recovers torrents that older add logic left in the client without a
   * downloads row: qBittorrent accepted a URL grab but its id could not be
   * resolved, so the grab was recorded as failed even though the torrent was
   * added and started seeding. Whydah tags those torrents with the library
   * item id, and the unrelated failed grab still holds the release decision
   * needed for import. Adopting them puts them back into refresh/import/
   * seeding-policy tracking.
   */
  private async adoptOrphanedTorrents(): Promise<void> {
    for (const adapter of this.deps.clients.list()) {
      if (adapter.kind !== "torrent") continue;
      let engineList: EngineDownload[];
      try {
        engineList = await adapter.list();
      } catch {
        continue;
      }
      if (engineList.length === 0) continue;
      const tracked = await this.deps.db.raw.all<{ external_id: string }>(
        `SELECT external_id FROM downloads WHERE client_id = ?`,
        [adapter.id],
      );
      const trackedIds = new Set(tracked.map((row) => row.external_id.toLowerCase()));
      const orphans = engineList.filter(
        (d) =>
          !trackedIds.has(d.id.toLowerCase()) &&
          (d.tags ?? []).some((tag) => tag.toLowerCase() === "whydah") &&
          (d.tags ?? []).some((tag) => tag.toLowerCase() !== "whydah" && tag.toLowerCase() !== "announcement"),
      );
      if (orphans.length === 0) continue;
      const failedGrabs = await this.deps.db.raw.all<{
        id: string;
        added_at: number | string;
        item_id: string | null;
        release: string | null;
      }>(
        `SELECT g.id, g.added_at, d.item_id, d.release
           FROM grabs g JOIN release_decisions d ON d.id = g.decision_id
          WHERE g.status = 'failed' AND g.download_id IS NULL
            AND g.failure_reason LIKE 'Torrent was added but could not be located%'
            AND d.item_id IS NOT NULL
          ORDER BY g.added_at DESC LIMIT 500`,
      );
      if (failedGrabs.length === 0) continue;
      const client = await this.deps.db.raw.get<{ category: string | null }>(
        `SELECT category FROM download_clients WHERE id = ?`,
        [adapter.id],
      );
      for (const orphan of orphans) {
        const itemTags = new Set(
          (orphan.tags ?? [])
            .filter((tag) => tag.toLowerCase() !== "whydah" && tag.toLowerCase() !== "announcement")
            .map((tag) => tag.toLowerCase()),
        );
        if (itemTags.size === 0) continue;
        const addedAt = orphan.addedAt ?? Date.now();
        let match: (typeof failedGrabs)[number] | null = null;
        let bestDelta = 30 * 60_000;
        for (const grab of failedGrabs) {
          if (!grab.item_id || !itemTags.has(grab.item_id.toLowerCase())) continue;
          const delta = Math.abs(Number(grab.added_at) - addedAt);
          if (delta <= bestDelta) {
            match = grab;
            bestDelta = delta;
          }
        }
        if (!match) continue;
        failedGrabs.splice(failedGrabs.indexOf(match), 1);
        let title = orphan.title;
        try {
          const parsed = match.release ? (JSON.parse(match.release) as { title?: string }) : null;
          if (parsed?.title) title = parsed.title;
        } catch {
          // Keep the client's torrent name when the decision release is malformed.
        }
        await this.deps.db.raw.transaction(async () => {
          await this.deps.db.raw.run(
            `UPDATE grabs SET download_id = ?, status = 'queued', failure_reason = NULL WHERE id = ?`,
            [orphan.id, match!.id],
          );
          await this.deps.db.raw.run(
            `INSERT INTO downloads (id, grab_id, client_id, external_id, title, kind, size, downloaded, uploaded, ratio, speed, eta, status, category, last_update_at)
             VALUES (?, ?, ?, ?, ?, 'torrent', ?, ?, ?, ?, 0, NULL, 'queued', ?, ?)`,
            [
              ulid(), match!.id, adapter.id, orphan.id, title,
              orphan.size ?? 0, orphan.downloaded ?? 0, orphan.uploaded ?? 0,
              Math.round((orphan.ratio ?? 0) * 100),
              client?.category ?? orphan.category ?? null, Date.now(),
            ],
          );
        });
        await this.activity(
          "info",
          "download",
          `Recovered untracked torrent "${title}"`,
          `Adopted from ${adapter.label} after an interrupted grab; import and seeding rules now apply.`,
          match.item_id ?? undefined,
        );
      }
    }
  }

  async grabById(downloadId: string): Promise<{ grab: Record<string, unknown> | undefined; download: Record<string, unknown> | undefined }> {
    const download = await this.deps.db.raw.get<Record<string, unknown>>(`SELECT * FROM downloads WHERE id = ?`, [downloadId]);
    if (!download) throw notFound("Download");
    const grab = await this.deps.db.raw.get<Record<string, unknown>>(`SELECT * FROM grabs WHERE id = ?`, [download.grab_id]);
    return { grab, download };
  }

  /**
   * Release titles already downloading for an item. A repeated automatic
   * search must not re-grab the same release while its download is in flight;
   * qBittorrent would reject the duplicate and the item would show as failed.
   */
  async activeReleaseTitles(itemId: string): Promise<Set<string>> {
    const rows = await this.deps.db.raw.all<{ title: string }>(
      `SELECT d.title FROM downloads d
         JOIN grabs g ON g.id = d.grab_id
         JOIN release_decisions rd ON rd.id = g.decision_id
        WHERE rd.item_id = ? AND d.status IN ('queued','downloading','completed','paused','stalled','moving')`,
      [itemId],
    );
    return new Set(rows.map((r) => r.title.trim().toLowerCase()));
  }

  /**
   * Whether an episode already has an active (or completed but not yet
   * imported) grab. Announcements can arrive in bursts for the same episode
   * with different release names, so title dedupe alone would grab all of them.
   */
  async hasActiveEpisode(itemId: string, episodeIds: string[]): Promise<boolean> {
    if (episodeIds.length === 0) return false;
    const placeholders = episodeIds.map(() => "?").join(", ");
    const row = await this.deps.db.raw.get<{ id: string }>(
      `SELECT d.id FROM downloads d
         JOIN grabs g ON g.id = d.grab_id
         JOIN release_decisions rd ON rd.id = g.decision_id
        WHERE rd.item_id = ? AND rd.episode_id IN (${placeholders})
          AND d.status IN ('queued','downloading','completed','paused','stalled','moving')
        LIMIT 1`,
      [itemId, ...episodeIds],
    );
    return !!row;
  }

  private async activity(level: string, category: string, title: string, message: string, itemId?: string, grabId?: string): Promise<void> {
    await this.deps.db.raw.run(
      `INSERT INTO activity (id, at, level, category, title, message, item_id, grab_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
      [ulid(), Date.now(), level, category, title, message, itemId ?? null, grabId ?? null],
    );
  }
}

export class WhidahMissingClient extends WhydahError {
  constructor(kind: "torrent" | "usenet") {
    super(
      "no_download_client",
      `No ${kind === "torrent" ? "torrent" : "Usenet"} download client is configured. Add one in Settings → Download Clients.`,
      { status: 400 },
    );
  }
}
