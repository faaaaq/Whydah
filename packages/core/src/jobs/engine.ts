import type { Db } from "../db/index.js";
import { isTransient } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import type { EventBus } from "../lib/events.js";
import {
  CATEGORY_PRIORITY,
  type EnqueueOptions,
  type JobCategory,
  type JobContext,
  type JobDefinition,
  type JobRow,
  type JobStatus,
} from "./types.js";

interface RunningJob {
  controller: AbortController;
  startedAt: number;
  timeout: NodeJS.Timeout;
}

export interface JobEngineOptions {
  db: Db;
  logger: Logger;
  events?: EventBus;
  /** Number of jobs processed concurrently. */
  concurrency?: number;
  /** Per-resource concurrency caps, e.g. { ffprobe: 1 }. */
  resourceLimits?: Record<string, number>;
  /** Poll interval when idle. */
  pollIntervalMs?: number;
  /** Heartbeat interval; jobs whose heartbeat is stale are requeued. */
  heartbeatMs?: number;
  /** Callback for queue-depth observability. */
  onStateChange?: () => void;
}

/**
 * PostgreSQL/SQLite-backed job queue.
 *
 * Guarantees:
 *  - priority + FIFO ordering within priority
 *  - dedupe via unique active dedupe_key (enqueue is a no-op on conflict)
 *  - retries with exponential backoff + jitter for transient errors
 *  - timeouts and cooperative cancellation
 *  - resource locks (per-resource concurrency caps)
 *  - crash recovery: jobs stuck `running` past timeout are requeued
 */
export class JobEngine {
  private readonly definitions = new Map<string, JobDefinition<never>>();
  private readonly running = new Map<string, RunningJob>();
  private readonly activeByResource = new Map<string, number>();
  private readonly queuedHints = new Map<string, Set<string>>();
  private timer?: NodeJS.Timeout;
  private heartbeatTimer?: NodeJS.Timeout;
  private stopped = true;
  private readonly concurrency: number;
  private readonly resourceLimits: Record<string, number>;
  private readonly pollIntervalMs: number;
  private readonly heartbeatMs: number;

  constructor(private readonly opts: JobEngineOptions) {
    this.concurrency = opts.concurrency ?? 4;
    this.resourceLimits = opts.resourceLimits ?? {};
    this.pollIntervalMs = opts.pollIntervalMs ?? 750;
    this.heartbeatMs = opts.heartbeatMs ?? 15_000;
  }

  register<P>(def: JobDefinition<P>): void {
    if (this.definitions.has(def.type)) {
      throw new Error(`Job type already registered: ${def.type}`);
    }
    this.definitions.set(def.type, def as unknown as JobDefinition<never>);
  }

  registerAll(defs: JobDefinition<never>[]): void {
    for (const d of defs) this.register(d);
  }

  get types(): string[] {
    return [...this.definitions.keys()];
  }

  /** Enqueues a job. Returns the job id, or null when deduplicated. */
  async enqueue<P>(type: string, options: EnqueueOptions<P> = {}): Promise<string | null> {
    const def = this.definitions.get(type);
    if (!def) throw new Error(`Unknown job type: ${type}`);
    const category: JobCategory = options.category ?? def.category ?? "normal";
    const priority = options.priority ?? def.priority ?? CATEGORY_PRIORITY[category];
    const resources = options.resources ?? def.resources ?? [];
    const dedupeKey =
      options.dedupeKey ??
      (def.dedupeKey ? (def.dedupeKey as (p: P) => string | null)(options.payload as P) : null);

    if (dedupeKey && !options.allowCompletedDuplicate) {
      const existing = await this.opts.db.raw.get<{ id: string }>(
        `SELECT id FROM jobs WHERE dedupe_key = ? AND status IN ('queued', 'running') LIMIT 1`,
        [dedupeKey],
      );
      if (existing) return null;
    }

    const id = ulid();
    const now = Date.now();
    try {
      await this.opts.db.raw.run(
        `INSERT INTO jobs
          (id, type, category, priority, status, dedupe_key, payload, attempts, max_attempts,
           timeout_ms, resources, run_at)
         VALUES (?, ?, ?, ?, 'queued', ?, ?, 0, ?, ?, ?, ?)`,
        [
          id,
          type,
          category,
          priority,
          dedupeKey ?? null,
          options.payload === undefined ? null : JSON.stringify(options.payload),
          options.maxAttempts ?? def.maxAttempts ?? 3,
          options.timeoutMs ?? def.timeoutMs ?? 300_000,
          JSON.stringify(resources),
          options.runAt ?? now,
        ],
      );
    } catch (err) {
      // Unique active dedupe key raced with another enqueue.
      if (/unique|duplicate/i.test(String(err))) return null;
      throw err;
    }
    this.opts.onStateChange?.();
    this.wake();
    return id;
  }

  async cancel(jobId: string): Promise<boolean> {
    const running = this.running.get(jobId);
    if (running) {
      running.controller.abort(new Error("cancelled"));
      await this.opts.db.raw.run(
        `UPDATE jobs SET status = 'cancelled', finished_at = ?, error = ? WHERE id = ?`,
        [Date.now(), "Cancelled by user", jobId],
      );
      return true;
    }
    const res = await this.opts.db.raw.get<{ id: string }>(
      `SELECT id FROM jobs WHERE id = ? AND status = 'queued'`,
      [jobId],
    );
    if (!res) return false;
    await this.opts.db.raw.run(
      `UPDATE jobs SET status = 'cancelled', finished_at = ?, error = ? WHERE id = ?`,
      [Date.now(), "Cancelled by user", jobId],
    );
    this.opts.onStateChange?.();
    return true;
  }

  /** Cancels every queued/running job of a type (used by pause toggles). */
  async cancelType(type: string): Promise<number> {
    const rows = await this.opts.db.raw.all<{ id: string }>(
      `SELECT id FROM jobs WHERE type = ? AND status IN ('queued','running')`,
      [type],
    );
    for (const r of rows) await this.cancel(r.id);
    return rows.length;
  }

  start(): void {
    if (!this.stopped) return;
    this.stopped = false;
    this.recoverStuck();
    this.timer = setInterval(() => void this.tick(), this.pollIntervalMs);
    this.heartbeatTimer = setInterval(() => void this.heartbeat(), this.heartbeatMs);
    this.wake();
  }

  async stop(graceMs = 20_000): Promise<void> {
    this.stopped = true;
    if (this.timer) clearInterval(this.timer);
    if (this.heartbeatTimer) clearInterval(this.heartbeatTimer);
    const deadline = Date.now() + graceMs;
    for (const [id, r] of this.running) {
      r.controller.abort(new Error("shutdown"));
      void id;
    }
    while (this.running.size > 0 && Date.now() < deadline) {
      await new Promise((r) => setTimeout(r, 50));
    }
    // Anything still running is marked queued again so it resumes after restart.
    for (const id of this.running.keys()) {
      await this.opts.db.raw.run(
        `UPDATE jobs SET status = 'queued', started_at = NULL WHERE id = ? AND status = 'running'`,
        [id],
      );
    }
  }

  private wake(): void {
    if (this.stopped) return;
    setTimeout(() => void this.tick(), 0);
  }

  private async tick(): Promise<void> {
    if (this.stopped) return;
    if (this.running.size >= this.concurrency) return;
    const free = this.concurrency - this.running.size;
    for (let i = 0; i < free; i++) {
      const job = await this.claimNext();
      if (!job) break;
      void this.execute(job);
    }
  }

  private resourcesFree(job: JobRow): boolean {
    const resources: string[] = job.resources ? JSON.parse(job.resources) : [];
    for (const r of resources) {
      const limit = this.resourceLimits[r] ?? Infinity;
      if ((this.activeByResource.get(r) ?? 0) >= limit) return false;
    }
    return true;
  }

  private async claimNext(): Promise<JobRow | null> {
    const now = Date.now();
    // Take the highest-priority runnable candidates, then respect resource caps.
    const candidates = await this.opts.db.raw.all<JobRow>(
      `SELECT * FROM jobs
       WHERE status = 'queued' AND run_at <= ?
       ORDER BY priority DESC, run_at ASC, id ASC
       LIMIT 25`,
      [now],
    );
    for (const job of candidates) {
      if (!this.definitions.has(job.type)) {
        // Unknown job type (plugin removed). Fail it visibly rather than loop.
        await this.opts.db.raw.run(
          `UPDATE jobs SET status = 'failed', finished_at = ?, error = ? WHERE id = ? AND status = 'queued'`,
          [now, `Unknown job type: ${job.type}`, job.id],
        );
        continue;
      }
      if (!this.resourcesFree(job)) continue;
      const claimed = await this.opts.db.raw.get<JobRow>(
        `UPDATE jobs
         SET status = 'running', started_at = ?, heartbeat_at = ?, attempts = attempts + 1
         WHERE id = ? AND status = 'queued'
         RETURNING *`,
        [now, now, job.id],
      );
      // SQLite < 3.35 lacks RETURNING; fall back to select.
      const row =
        claimed ??
        (await this.opts.db.raw.get<JobRow>(`SELECT * FROM jobs WHERE id = ? AND status = 'running'`, [
          job.id,
        ]));
      if (!row) continue;
      const resources: string[] = row.resources ? JSON.parse(row.resources) : [];
      for (const r of resources) this.activeByResource.set(r, (this.activeByResource.get(r) ?? 0) + 1);
      return row;
    }
    return null;
  }

  private async execute(job: JobRow): Promise<void> {
    const def = this.definitions.get(job.type)!;
    const controller = new AbortController();
    const resources: string[] = job.resources ? JSON.parse(job.resources) : [];
    const logger = this.opts.logger.child({ jobId: job.id, jobType: job.type });
    const timeout = setTimeout(() => controller.abort(new Error("timeout")), job.timeout_ms);
    this.running.set(job.id, { controller, startedAt: Date.now(), timeout });
    this.opts.onStateChange?.();

    const ctx: JobContext = {
      jobId: job.id,
      type: job.type,
      attempt: job.attempts,
      payload: job.payload ? JSON.parse(job.payload) : undefined,
      logger,
      signal: controller.signal,
      setProgress: async (value) => {
        await this.opts.db.raw.run(`UPDATE jobs SET progress = ? WHERE id = ?`, [
          Math.max(0, Math.min(100, Math.round(value))),
          job.id,
        ]);
      },
      checkCancelled: () => {
        if (controller.signal.aborted) throw controller.signal.reason ?? new Error("cancelled");
      },
      sleep: (ms) =>
        new Promise<void>((resolve, reject) => {
          if (controller.signal.aborted) return reject(controller.signal.reason);
          const t = setTimeout(resolve, ms);
          controller.signal.addEventListener(
            "abort",
            () => {
              clearTimeout(t);
              reject(controller.signal.reason ?? new Error("cancelled"));
            },
            { once: true },
          );
        }),
    };

    try {
      logger.debug({ attempt: job.attempts }, "job started");
      const result = await (def.run as (c: JobContext) => Promise<unknown>)(ctx);
      if (controller.signal.aborted && String(controller.signal.reason?.message).includes("cancel")) {
        throw controller.signal.reason;
      }
      await this.opts.db.raw.run(
        `UPDATE jobs SET status = 'completed', finished_at = ?, progress = 100, result = ? WHERE id = ?`,
        [Date.now(), result === undefined ? null : JSON.stringify(result), job.id],
      );
      logger.debug({ durationMs: Date.now() - (job.started_at ?? Date.now()) }, "job completed");
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      const cancelled = controller.signal.aborted && /cancel|shutdown/.test(message);
      const timedOut = controller.signal.aborted && /timeout/.test(message);
      const retryable = !cancelled && (isTransient(err) || timedOut) && job.attempts < job.max_attempts;
      const now = Date.now();
      if (cancelled) {
        await this.opts.db.raw.run(
          `UPDATE jobs SET status = 'cancelled', finished_at = ?, error = ? WHERE id = ?`,
          [now, message, job.id],
        );
      } else if (retryable) {
        const backoff = Math.min(15 * 60_000, 1_000 * 2 ** (job.attempts - 1)) * (0.75 + Math.random() * 0.5);
        await this.opts.db.raw.run(
          `UPDATE jobs SET status = 'queued', run_at = ?, started_at = NULL, error = ? WHERE id = ?`,
          [now + backoff, message, job.id],
        );
        logger.warn({ err, retryInMs: Math.round(backoff) }, "job failed, will retry");
      } else {
        await this.opts.db.raw.run(
          `UPDATE jobs SET status = 'failed', finished_at = ?, error = ? WHERE id = ?`,
          [now, message, job.id],
        );
        logger.error({ err }, "job failed permanently");
        await this.opts.events?.emit("job.failed", { jobId: job.id, type: job.type, error: message });
      }
    } finally {
      clearTimeout(timeout);
      this.running.delete(job.id);
      for (const r of resources) {
        this.activeByResource.set(r, Math.max(0, (this.activeByResource.get(r) ?? 1) - 1));
      }
      this.opts.onStateChange?.();
      this.wake();
    }
  }

  private async heartbeat(): Promise<void> {
    const now = Date.now();
    for (const id of this.running.keys()) {
      await this.opts.db.raw
        .run(`UPDATE jobs SET heartbeat_at = ? WHERE id = ?`, [now, id])
        .catch(() => undefined);
    }
    await this.recoverStuck();
  }

  /** Requeues jobs whose worker died (stale heartbeat past their timeout). */
  private async recoverStuck(): Promise<number> {
    const rows = await this.opts.db.raw.all<{ id: string }>(
      `SELECT id FROM jobs
       WHERE status = 'running'
         AND heartbeat_at IS NOT NULL
         AND heartbeat_at < (?)`,
      [Date.now() - Math.max(this.heartbeatMs * 3, 60_000)],
    ).catch(() => []);
    let recovered = 0;
    for (const r of rows) {
      if (this.running.has(r.id)) continue;
      await this.opts.db.raw.run(
        `UPDATE jobs SET status = 'queued', started_at = NULL, run_at = ? WHERE id = ? AND status = 'running'`,
        [Date.now(), r.id],
      );
      recovered++;
    }
    return recovered;
  }

  /** Snapshot for the dashboard. */
  async stats(): Promise<{
    queued: number;
    running: number;
    failed: number;
    byType: { type: string; queued: number; running: number; failed: number }[];
    resourceUsage: Record<string, { active: number; limit: number | null }>;
  }> {
    const rows = await this.opts.db.raw.all<{ type: string; status: JobStatus; n: number }>(
      `SELECT type, status, COUNT(*) as n FROM jobs
       WHERE status IN ('queued','running') OR (status = 'failed' AND acknowledged_at IS NULL)
       GROUP BY type, status`,
    );
    const byType = new Map<string, { type: string; queued: number; running: number; failed: number }>();
    let queued = 0;
    let running = 0;
    let failed = 0;
    for (const row of rows) {
      const entry = byType.get(row.type) ?? { type: row.type, queued: 0, running: 0, failed: 0 };
      if (row.status === "queued") {
        entry.queued = row.n;
        queued += row.n;
      } else if (row.status === "running") {
        entry.running = row.n;
        running += row.n;
      } else if (row.status === "failed") {
        entry.failed = row.n;
        failed += row.n;
      }
      byType.set(row.type, entry);
    }
    const resourceUsage: Record<string, { active: number; limit: number | null }> = {};
    for (const [r, active] of this.activeByResource) {
      resourceUsage[r] = { active, limit: this.resourceLimits[r] ?? null };
    }
    return {
      queued,
      running,
      failed,
      byType: [...byType.values()].sort((a, b) => a.type.localeCompare(b.type)),
      resourceUsage,
    };
  }
}
