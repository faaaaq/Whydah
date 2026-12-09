import type { Db } from "../db/index.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import type { JobEngine } from "./engine.js";

/** Minimal 5-field cron parser (minute hour dom month dow). Supports `*`, step (`*` + `/n`), lists and ranges. */
export function nextRun(cron: string, from = new Date()): Date {
  const [min, hour, dom, mon, dow] = cron.trim().split(/\s+/);
  if (!min || !hour || !dom || !mon || !dow) throw new Error(`Invalid cron: ${cron}`);
  const match = (field: string, value: number, minV: number, maxV: number): boolean => {
    for (const part of field.split(",")) {
      if (part === "*") return true;
      const [range, stepRaw] = part.split("/");
      const step = stepRaw ? Number(stepRaw) : 1;
      if (!range || Number.isNaN(step) || step <= 0) continue;
      if (range === "*") {
        if ((value - minV) % step === 0) return true;
      } else if (range.includes("-")) {
        const [a, b] = range.split("-").map(Number);
        if (a === undefined || b === undefined) continue;
        if (value >= a && value <= b && (value - a) % step === 0) return true;
      } else if (Number(range) === value) {
        return true;
      }
    }
    return false;
  };

  const d = new Date(from.getTime() + 60_000);
  d.setSeconds(0, 0);
  for (let i = 0; i < 60 * 24 * 366 * 4; i++) {
    if (
      match(min, d.getMinutes(), 0, 59) &&
      match(hour, d.getHours(), 0, 23) &&
      match(dom, d.getDate(), 1, 31) &&
      match(mon, d.getMonth() + 1, 1, 12) &&
      match(dow, d.getDay(), 0, 6)
    ) {
      return d;
    }
    d.setTime(d.getTime() + 60_000);
  }
  throw new Error(`Cron never fires: ${cron}`);
}

export interface ScheduleSpec {
  jobType: string;
  cron: string;
  payload?: unknown;
  category?: "critical" | "user" | "high" | "normal" | "low" | "maintenance";
}

/**
 * Drives periodic jobs. Persisted in the `schedules` table so the next run time
 * survives restarts; a missed run (app was down) fires once on boot.
 */
export class Scheduler {
  private timer?: NodeJS.Timeout;

  constructor(
    private readonly deps: { db: Db; jobs: JobEngine; logger: Logger; intervalMs?: number },
  ) {}

  async ensure(spec: ScheduleSpec): Promise<void> {
    const existing = await this.deps.db.raw.get<{ id: string; cron: string }>(
      `SELECT id, cron FROM schedules WHERE job_type = ?`,
      [spec.jobType],
    );
    const next = nextRun(spec.cron).getTime();
    if (existing) {
      if (existing.cron !== spec.cron) {
        await this.deps.db.raw.run(`UPDATE schedules SET cron = ?, next_run_at = ? WHERE id = ?`, [
          spec.cron,
          next,
          existing.id,
        ]);
      }
      return;
    }
    await this.deps.db.raw.run(
      `INSERT INTO schedules (id, job_type, cron, payload, enabled, next_run_at) VALUES (?, ?, ?, ?, 1, ?)`,
      [ulid(), spec.jobType, spec.cron, JSON.stringify(spec.payload ?? null), next],
    );
  }

  /** Enables a previously disabled schedule without changing its cron. */
  async enable(jobType: string): Promise<void> {
    await this.deps.db.raw.run(`UPDATE schedules SET enabled = 1 WHERE job_type = ?`, [jobType]);
  }

  /** Disables future runs while keeping the schedule row for later re-enable. */
  async disable(jobType: string): Promise<void> {
    await this.deps.db.raw.run(`UPDATE schedules SET enabled = 0 WHERE job_type = ?`, [jobType]);
  }

  start(): void {
    if (this.timer) return;
    const tick = async () => {
      try {
        const due = await this.deps.db.raw.all<{
          id: string;
          job_type: string;
          cron: string;
          payload: string | null;
        }>(
          `SELECT id, job_type, cron, payload FROM schedules WHERE enabled = 1 AND next_run_at <= ?`,
          [Date.now()],
        );
        for (const row of due) {
          const next = nextRun(row.cron).getTime();
          await this.deps.db.raw.run(
            `UPDATE schedules SET last_run_at = ?, next_run_at = ? WHERE id = ?`,
            [Date.now(), next, row.id],
          );
          const payload = row.payload ? JSON.parse(row.payload) : undefined;
          await this.deps.jobs.enqueue(row.job_type, { payload });
          this.deps.logger.debug({ jobType: row.job_type }, "scheduled job enqueued");
        }
      } catch (err) {
        this.deps.logger.error({ err }, "scheduler tick failed");
      }
    };
    this.timer = setInterval(() => void tick(), this.deps.intervalMs ?? 30_000);
    setTimeout(() => void tick(), 2_000);
  }

  stop(): void {
    if (this.timer) clearInterval(this.timer);
    this.timer = undefined;
  }
}
