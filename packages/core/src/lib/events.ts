import type { Db } from "../db/index.js";
import type { Logger } from "./logger.js";
import { ulid } from "./ids.js";

/**
 * Event bus with a persisted outbox.
 *
 * Domain modules publish typed events. Listeners (automation rules,
 * notifications, module reactions) run synchronously-ish in-process after the
 * transaction that wrote the outbox row commits, so a listener failure never
 * rolls back the originating operation. Unprocessed outbox rows are replayed by
 * the worker on boot, which makes event handling crash-safe.
 */

export type EventMap = {
  "movie.added": { itemId: string };
  "series.added": { itemId: string };
  "item.deleted": { itemId: string; kind: string };
  "item.updated": { itemId: string };
  "episode.aired": { itemId: string; episodeId: string };
  "release.discovered": { releaseTitle: string; source: string; itemId?: string };
  "release.evaluated": { itemId?: string; accepted: boolean; releaseTitle: string };
  "release.grabbed": { grabId: string; itemId?: string; releaseTitle: string; clientId: string };
  "download.started": { downloadId: string; grabId?: string };
  "download.completed": { downloadId: string; grabId?: string; title: string };
  "download.failed": { downloadId: string; grabId?: string; reason: string };
  "media.imported": { mediaFileId: string; itemId?: string; path: string; upgrade: boolean };
  "media.analysis.completed": { mediaFileId?: string; path: string };
  "upgrade.available": { itemId: string; releaseTitle: string };
  "indexer.unavailable": { indexerId: string; name: string; reason: string };
  "vpn.disconnected": { provider: string; since: number };
  "vpn.connected": { provider: string; publicIp?: string };
  "disk.low": { path: string; freeBytes: number; thresholdBytes: number };
  "storage.unavailable": { path: string; error: string };
  "storage.available": { path: string };
  "storage.threshold": { rootFolderId: string; usedBytes: number; quotaBytes: number };
  "seeding.limit.reached": { downloadId: string; policyId: string };
  "metadata.refreshed": { itemId: string; provider: string };
  "subtitle.downloaded": { itemId: string; mediaFileId: string; path: string; language: string };
  "subtitle.uploaded": { itemId: string; mediaFileId: string; path: string; language: string };
  "subtitle.deleted": { itemId: string; mediaFileId: string; path: string; language?: string };
  "subtitle.failed": { itemId: string; mediaFileId?: string; error: string };
  "job.failed": { jobId: string; type: string; error: string };
  "announcement.matched": { announcementId: string; filterId: string; releaseTitle: string };
  "automation.triggered": { ruleId: string; event: string };
  "auth.login": { userId: string; ip?: string };
  "system.started": { version: string };
};

export type EventName = keyof EventMap;
export type EventEnvelope<N extends EventName = EventName> = {
  id: string;
  type: N;
  payload: EventMap[N];
  at: number;
};

export type EventListener<N extends EventName = EventName> = (
  event: EventEnvelope<N>,
) => void | Promise<void>;

export class EventBus {
  private readonly listeners = new Map<EventName | "*", Set<EventListener>>();
  private readonly db?: Db;
  private readonly logger?: Logger;

  constructor(opts: { db?: Db; logger?: Logger } = {}) {
    this.db = opts.db;
    this.logger = opts.logger;
  }

  on<N extends EventName>(type: N, listener: EventListener<N>): () => void {
    const set = this.listeners.get(type) ?? new Set<EventListener>();
    set.add(listener as EventListener);
    this.listeners.set(type, set);
    return () => set.delete(listener as EventListener);
  }

  onAny(listener: EventListener): () => void {
    return this.on("*" as never, listener as EventListener);
  }

  /** Persists the event (if a DB is attached) then dispatches it. */
  async emit<N extends EventName>(type: N, payload: EventMap[N]): Promise<EventEnvelope<N>> {
    const event: EventEnvelope<N> = { id: ulid(), type, payload, at: Date.now() };
    if (this.db) {
      try {
        await this.db.raw.run(
          `INSERT INTO events_outbox (id, at, type, payload) VALUES (?, ?, ?, ?)`,
          [event.id, event.at, type, JSON.stringify(payload)],
        );
      } catch (err) {
        this.logger?.warn({ err, type }, "failed to persist event to outbox");
      }
    }
    await this.dispatch(event);
    return event;
  }

  /** Dispatch without persisting — used when replaying the outbox. */
  async dispatch<N extends EventName>(event: EventEnvelope<N>): Promise<void> {
    const handlers = [...(this.listeners.get(event.type) ?? []), ...(this.listeners.get("*") ?? [])];
    for (const handler of handlers) {
      try {
        await handler(event as EventEnvelope);
      } catch (err) {
        this.logger?.error({ err, type: event.type, id: event.id }, "event listener failed");
      }
    }
    if (this.db) {
      try {
        await this.db.raw.run(`UPDATE events_outbox SET processed_at = ? WHERE id = ?`, [
          Date.now(),
          event.id,
        ]);
      } catch {
        /* replay will re-deliver; handlers must be idempotent */
      }
    }
  }

  /** Replays unprocessed outbox rows (crash recovery). */
  async replayPending(limit = 200): Promise<number> {
    if (!this.db) return 0;
    const rows = await this.db.raw.all<{ id: string; at: number; type: string; payload: string }>(
      `SELECT id, at, type, payload FROM events_outbox WHERE processed_at IS NULL ORDER BY at LIMIT ?`,
      [limit],
    );
    for (const row of rows) {
      await this.dispatch({
        id: row.id,
        at: row.at,
        type: row.type as EventName,
        payload: JSON.parse(row.payload),
      } as EventEnvelope);
    }
    return rows.length;
  }
}
