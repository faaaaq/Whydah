import { beforeEach, describe, expect, it } from "vitest";
import { createSqliteDb } from "../src/db/sqlite.js";
import { migrate } from "../src/db/migrate.js";
import { JobEngine } from "../src/jobs/engine.js";
import { silentLogger } from "../src/lib/logger.js";
import { transient } from "../src/lib/errors.js";
import type { Db } from "../src/db/index.js";

let db: Db;
let engine: JobEngine;

beforeEach(async () => {
  db = createSqliteDb(":memory:");
  await migrate(db, new URL("../drizzle", import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, "$1"));
  engine = new JobEngine({ db, logger: silentLogger, concurrency: 4, pollIntervalMs: 20 });
});

async function waitFor(fn: () => Promise<boolean>, timeout = 5000) {
  const start = Date.now();
  while (Date.now() - start < timeout) {
    if (await fn()) return;
    await new Promise((r) => setTimeout(r, 25));
  }
  throw new Error("timeout waiting for condition");
}

const status = async (id: string) =>
  (await db.raw.get<{ status: string }>(`SELECT status FROM jobs WHERE id = ?`, [id]))?.status;

describe("job engine", () => {
  it("runs a job to completion", async () => {
    engine.register({ type: "noop", run: async () => "done" });
    engine.start();
    const id = await engine.enqueue("noop");
    await waitFor(async () => (await status(id!)) === "completed");
    await engine.stop();
  });

  it("deduplicates by key", async () => {
    let runs = 0;
    engine.register({
      type: "dedupe",
      dedupeKey: () => "same",
      run: async () => {
        runs++;
        await new Promise((r) => setTimeout(r, 100));
      },
    });
    const a = await engine.enqueue("dedupe");
    const b = await engine.enqueue("dedupe");
    expect(a).toBeTruthy();
    expect(b).toBeNull();
    engine.start();
    await waitFor(async () => (await status(a!)) === "completed");
    expect(runs).toBe(1);
    await engine.stop();
  });

  it("retries transient failures with backoff then succeeds", async () => {
    let attempts = 0;
    engine.register({
      type: "flaky",
      maxAttempts: 3,
      run: async () => {
        attempts++;
        if (attempts < 3) throw transient("boom", "temporary");
      },
    });
    engine.start();
    const id = await engine.enqueue("flaky");
    await waitFor(async () => (await status(id!)) === "completed", 8000);
    expect(attempts).toBe(3);
    await engine.stop();
  });

  it("fails permanently on non-transient errors", async () => {
    engine.register({ type: "bad", maxAttempts: 3, run: async () => { throw new Error("nope"); } });
    engine.start();
    const id = await engine.enqueue("bad");
    await waitFor(async () => (await status(id!)) === "failed");
    await engine.stop();
  });

  it("respects resource concurrency limits", async () => {
    let concurrent = 0;
    let maxConcurrent = 0;
    engine = new JobEngine({ db, logger: silentLogger, concurrency: 4, pollIntervalMs: 20, resourceLimits: { ffprobe: 1 } });
    engine.register({
      type: "probe",
      resources: ["ffprobe"],
      run: async () => {
        concurrent++;
        maxConcurrent = Math.max(maxConcurrent, concurrent);
        await new Promise((r) => setTimeout(r, 80));
        concurrent--;
      },
    });
    engine.start();
    await engine.enqueue("probe");
    await engine.enqueue("probe");
    await engine.enqueue("probe");
    await waitFor(async () => (await db.raw.get<{ n: number }>(`SELECT COUNT(*) n FROM jobs WHERE status='completed'`))!.n === 3);
    expect(maxConcurrent).toBe(1);
    await engine.stop();
  });

  it("runs higher priority first", async () => {
    const order: string[] = [];
    engine = new JobEngine({ db, logger: silentLogger, concurrency: 1, pollIntervalMs: 20 });
    engine.register({ type: "p", run: async (ctx) => { order.push((ctx.payload as { n: string }).n); } });
    await engine.enqueue("p", { payload: { n: "low" }, category: "low" });
    await engine.enqueue("p", { payload: { n: "critical" }, category: "critical" });
    await engine.enqueue("p", { payload: { n: "normal" }, category: "normal" });
    engine.start();
    await waitFor(async () => (await db.raw.get<{ n: number }>(`SELECT COUNT(*) n FROM jobs WHERE status='completed'`))!.n === 3);
    expect(order).toEqual(["critical", "normal", "low"]);
    await engine.stop();
  });

  it("cancels a running job", async () => {
    engine.register({
      type: "long",
      run: async (ctx) => {
        for (let i = 0; i < 100; i++) {
          ctx.checkCancelled();
          await ctx.sleep(50);
        }
      },
    });
    engine.start();
    const id = await engine.enqueue("long");
    await waitFor(async () => (await status(id!)) === "running");
    await engine.cancel(id!);
    await waitFor(async () => (await status(id!)) === "cancelled");
    await engine.stop();
  });
});
