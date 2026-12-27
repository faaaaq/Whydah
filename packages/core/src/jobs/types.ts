import type { Logger } from "../lib/logger.js";

export type JobStatus = "queued" | "running" | "completed" | "failed" | "cancelled";
export type JobCategory = "critical" | "user" | "high" | "normal" | "low" | "maintenance";
export const CATEGORY_PRIORITY: Record<JobCategory, number> = { critical: 10, user: 8, high: 6, normal: 5, low: 3, maintenance: 1 };
export interface JobContext<P = unknown> { jobId: string; type: string; attempt: number; payload: P; logger: Logger; signal: AbortSignal; setProgress(value: number): Promise<void>; checkCancelled(): void; sleep(ms: number): Promise<void>; }
export interface JobDefinition<P = unknown> { type: string; category?: JobCategory; priority?: number; maxAttempts?: number; timeoutMs?: number; resources?: string[]; dedupeKey?: (payload: P) => string | null; run(ctx: JobContext<P>): Promise<unknown>; }
export interface EnqueueOptions<P = unknown> { payload?: P; category?: JobCategory; priority?: number; runAt?: number; maxAttempts?: number; timeoutMs?: number; resources?: string[]; dedupeKey?: string | null; allowCompletedDuplicate?: boolean; }
export interface JobRow { id: string; type: string; category: string; priority: number; status: JobStatus; dedupe_key: string | null; payload: string | null; attempts: number; max_attempts: number; timeout_ms: number; resources: string | null; run_at: number; started_at: number | null; finished_at: number | null; heartbeat_at: number | null; progress: number | null; result: string | null; error: string | null; }
