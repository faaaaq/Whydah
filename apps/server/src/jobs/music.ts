import type { JobDefinition } from "@whydah/core";
import type { Container } from "../container.js";

/**
 * Background job definitions for the music module. Every durable step (scan
 * walk, Match All, finalize, edits) is a job so the HTTP request never owns
 * long-running work.
 */
export function musicJobDefinitions(c: Container): JobDefinition<never>[] {
  return [
    {
      type: "music.scan",
      category: "user",
      timeoutMs: 60 * 60_000,
      dedupeKey: (p: { scanId: string }) => `music-scan:${p.scanId}`,
      async run(ctx) {
        const payload = ctx.payload as { scanId: string };
        await c.music.runScanWalk(payload.scanId);
        return { scanId: payload.scanId };
      },
    },
    {
      type: "music.match",
      category: "user",
      timeoutMs: 60 * 60_000,
      dedupeKey: (p: { scanId: string }) => `music-match:${p.scanId}`,
      async run(ctx) {
        const payload = ctx.payload as { scanId: string };
        return c.music.runMatchAll(payload.scanId);
      },
    },
    {
      type: "music.finalize",
      category: "user",
      timeoutMs: 60 * 60_000,
      dedupeKey: (p: { scanId: string }) => `music-finalize:${p.scanId}`,
      async run(ctx) {
        const payload = ctx.payload as { scanId: string };
        return c.music.runFinalize(payload.scanId);
      },
    },
    {
      type: "music.discover",
      category: "user",
      timeoutMs: 30 * 60_000,
      dedupeKey: (p: { scanId: string }) => `music-discover:${p.scanId}`,
      async run(ctx) {
        const payload = ctx.payload as { scanId: string; fileIds?: string[]; all?: boolean };
        return c.music.discoverFiles(payload.scanId, { fileIds: payload.fileIds, all: payload.all });
      },
    },
    {
      type: "music.edit",
      category: "user",
      timeoutMs: 60 * 60_000,
      dedupeKey: (p: { jobId: string }) => `music-edit:${p.jobId}`,
      async run(ctx) {
        const payload = ctx.payload as { jobId: string };
        return c.music.runEditJob(payload.jobId, async (done) => {
          await ctx.setProgress(Math.min(99, done));
        });
      },
    },
    {
      type: "music.convert",
      category: "normal",
      timeoutMs: 60 * 60_000,
      dedupeKey: () => "music-convert-queue",
      async run(ctx) {
        const result = await c.music.conversions.processQueue({ maxJobs: 25 });
        await ctx.setProgress(100);
        return result;
      },
    },
    {
      type: "music.acquire",
      category: "user",
      timeoutMs: 60 * 60_000,
      dedupeKey: () => "music-acquire-queue",
      async run(ctx) {
        const result = await c.music.acquisition.runQueue({ maxMs: 45 * 60_000 });
        await ctx.setProgress(100);
        return result;
      },
    },
    {
      type: "music.monitor",
      category: "normal",
      timeoutMs: 20 * 60_000,
      dedupeKey: () => "music-monitor",
      async run() {
        const result = await c.music.acquisition.runMonitor({ manual: false });
        if (result.queued > 0) await c.jobs.enqueue("music.acquire", { payload: {}, category: "user" });
        return result;
      },
    },
    {
      type: "music.wanted",
      category: "normal",
      timeoutMs: 30 * 60_000,
      dedupeKey: () => "music-wanted",
      async run(ctx) {
        const payload = ctx.payload as { manual?: boolean };
        const result = await c.music.acquisition.runWanted({ manual: !!payload?.manual });
        if (result.queued > 0) await c.jobs.enqueue("music.acquire", { payload: {}, category: "user" });
        return result;
      },
    },
  ];
}
