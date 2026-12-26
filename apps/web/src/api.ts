import { QueryClient, useMutation, useQuery, useQueryClient } from "@tanstack/react-query";

/** API client: cookie session + CSRF header for mutations. */
const CSRF_KEY = "whydah-csrf";

export function setCsrf(token: string | null) {
  if (token) sessionStorage.setItem(CSRF_KEY, token);
  else sessionStorage.removeItem(CSRF_KEY);
}

export function getCsrf(): string | null {
  return sessionStorage.getItem(CSRF_KEY);
}

export class ApiError extends Error {
  constructor(
    readonly code: string,
    message: string,
    readonly status: number,
    readonly details?: unknown,
  ) {
    super(message);
  }
}

// A password change revokes every session, including the current one. While
// the new session is being established, 401s from in-flight polls are expected
// and must not bounce the person to the sign-in page.
let authTransitions = 0;

/** Runs `work` without treating a 401 as "signed out". */
export async function duringAuthTransition<T>(work: () => Promise<T>): Promise<T> {
  authTransitions++;
  try {
    return await work();
  } finally {
    authTransitions--;
  }
}

export async function api<T = unknown>(path: string, init: { method?: string; body?: unknown; raw?: boolean } = {}): Promise<T> {
  const method = init.method ?? "GET";
  const headers: Record<string, string> = {};
  if (init.body !== undefined) headers["content-type"] = "application/json";
  if (method !== "GET" && method !== "HEAD") {
    const csrf = getCsrf();
    if (csrf) headers["x-whydah-csrf"] = csrf;
  }
  const fallbackSession = localStorage.getItem("whydah-session-fallback");
  if (fallbackSession) headers["x-whydah-session"] = fallbackSession;
  const res = await fetch(`/api/v1${path}`, {
    method,
    headers,
    credentials: "same-origin",
    body: init.body === undefined ? undefined : JSON.stringify(init.body),
  });
  const text = await res.text();
  const data = text ? JSON.parse(text) : undefined;
  if (!res.ok) {
    const err = data?.error ?? {};
    if (res.status === 401 && authTransitions === 0) window.dispatchEvent(new CustomEvent("whydah:unauthorized"));
    throw new ApiError(err.code ?? "request_failed", err.message ?? `HTTP ${res.status}`, res.status, err.details);
  }
  return data as T;
}

/** Raw streaming upload with progress (browser → staging area). */
export function apiUpload<T = unknown>(
  path: string,
  file: Blob,
  onProgress?: (loaded: number, total: number) => void,
): Promise<T> {
  return new Promise((resolve, reject) => {
    const xhr = new XMLHttpRequest();
    xhr.open("PUT", `/api/v1${path}`);
    xhr.setRequestHeader("content-type", "application/octet-stream");
    const csrf = getCsrf();
    if (csrf) xhr.setRequestHeader("x-whydah-csrf", csrf);
    const fallbackSession = localStorage.getItem("whydah-session-fallback");
    if (fallbackSession) xhr.setRequestHeader("x-whydah-session", fallbackSession);
    xhr.upload.onprogress = (event) => {
      if (event.lengthComputable) onProgress?.(event.loaded, event.total);
    };
    xhr.onload = () => {
      let data: { error?: { code?: string; message?: string; details?: unknown } } | undefined;
      try {
        data = xhr.responseText ? JSON.parse(xhr.responseText) : undefined;
      } catch {
        /* non-JSON error body */
      }
      if (xhr.status >= 200 && xhr.status < 300) {
        resolve((data ?? {}) as T);
        return;
      }
      if (xhr.status === 401) window.dispatchEvent(new CustomEvent("whydah:unauthorized"));
      reject(new ApiError(data?.error?.code ?? "upload_failed", data?.error?.message ?? `Upload failed (HTTP ${xhr.status})`, xhr.status, data?.error?.details));
    };
    xhr.onerror = () => reject(new ApiError("upload_failed", "Upload failed — connection lost", 0));
    xhr.ontimeout = () => reject(new ApiError("upload_failed", "Upload timed out", 0));
    xhr.send(file);
  });
}

export const queryClient = new QueryClient({
  defaultOptions: {
    queries: { retry: 1, staleTime: 15_000, refetchOnWindowFocus: false },
  },
});

export function useApi<T>(key: unknown[], path: string | null, opts: { refetchInterval?: number; enabled?: boolean } = {}) {
  return useQuery<T>({
    queryKey: key,
    queryFn: () => api<T>(path!),
    enabled: (opts.enabled ?? true) && !!path,
    refetchInterval: opts.refetchInterval,
  });
}

export function useMutate<TVars = unknown, TResult = unknown>(
  fn: (vars: TVars) => Promise<TResult>,
  opts: { invalidate?: unknown[][]; onSuccess?: (result: TResult, variables: TVars) => void; onError?: (err: Error) => void } = {},
) {
  const qc = useQueryClient();
  return useMutation({
    mutationFn: fn,
    onSuccess: (result, variables) => {
      for (const key of opts.invalidate ?? []) void qc.invalidateQueries({ queryKey: key });
      opts.onSuccess?.(result, variables);
    },
    onError: opts.onError,
  });
}

// ── Shared types (mirror the API responses) ───────────────────────────────

export interface AuthStatus {
  firstRun: boolean;
  authenticated: boolean;
  csrfToken?: string;
  oidcEnabled?: boolean;
  oidcLabel?: string;
  user: { id: string; username: string; role: string; accessScope?: "full" | "limited" | "requests" } | null;
}

export interface LibraryItem {
  id: string;
  kind: "movie" | "series" | "anime";
  title: string;
  sortTitle?: string;
  year: number | null;
  monitored: boolean;
  status: string;
  overview: string | null;
  images: { url: string; type: string }[];
  tags: string[];
  tmdbId: number | null;
  tvdbId: number | null;
  imdbId: string | null;
  expiresAt: number | null;
  cleanupDays?: number | null;
  addedAt: number;
  fileCount?: number;
  episodeCount?: number;
  missingCount?: number;
  qualityProfileId: string | null;
  releaseProfileId: string | null;
  transcodeProfileId: string | null;
  subtitleProfileId: string | null;
  subtitleAuto: boolean;
  subtitleUpgrade: boolean;
  rootFolderId: string | null;
}

export interface DecisionReason {
  rule: string;
  status: "pass" | "fail" | "info" | "skip";
  detail: string;
  scoreDelta?: number;
}

export interface EvaluationResult {
  accepted: boolean;
  score: number;
  qualityName: string;
  formatScore: number;
  reasons: DecisionReason[];
  summary: string;
  isUpgrade: boolean;
}

export interface SearchHit {
  release: {
    title: string;
    cleanTitle: string;
    sizeBytes: number;
    releaseGroup?: string;
    resolution: number;
    source: string;
    videoCodec: string;
    audioCodec: string;
    hdr: string;
    isDualAudio: boolean;
    isBatch: boolean;
    isSeasonPack: boolean;
    freeleech: boolean;
    indexerName?: string;
    indexerId?: string;
    magnetUrl?: string;
    downloadUrl?: string;
    audioLanguages: { language: string; confidence: string }[];
  };
  raw: { guid: string; title: string; seeders?: number; publishDate: number; infoUrl?: string };
  evaluation: EvaluationResult;
}

export interface JobRow {
  acknowledged_at?: number | null;
  id: string;
  type: string;
  category: string;
  status: string;
  priority: number;
  attempts: number;
  max_attempts: number;
  run_at: number;
  started_at: number | null;
  finished_at: number | null;
  heartbeat_at?: number | null;
  progress: number | null;
  error: string | null;
  result?: unknown;
  payload?: unknown;
  dedupe_key?: string | null;
}

export interface JobStats {
  queued: number;
  running: number;
  failed: number;
  byType: { type: string; queued: number; running: number; failed: number }[];
  resourceUsage: Record<string, { active: number; limit: number | null }>;
}

export interface ActivityFeed {
  stats: JobStats;
  active: JobRow[];
  recentJobs: JobRow[];
  activity: ActivityRow[];
  now: number;
}

export interface DownloadItem {
  id: string;
  clientId: string;
  clientName: string;
  title: string;
  kind: "torrent" | "usenet";
  state: string;
  size: number;
  downloaded: number;
  uploaded?: number;
  ratio?: number;
  downSpeed: number;
  upSpeed: number;
  eta?: number;
  progress: number;
  category?: string;
  isPrivate?: boolean;
  isPublic?: boolean;
  seedingTimeSeconds?: number;
  seeds?: number;
  leechers?: number;
  trackerUrl?: string;
  addedAt?: number;
  error?: string;
}

export interface Indexer {
  id: string;
  name: string;
  kind: string;
  baseUrl: string;
  priority: number;
  enabled: boolean;
  enableMovies: boolean;
  enableTv: boolean;
  enableAnime: boolean;
  health: { ok?: boolean; failures?: number; latencyMs?: number; error?: string | null; at?: number } | null;
  lastTestAt: number | null;
  hasApiKey?: boolean;
}

export interface VpnStatus {
  state: "disconnected" | "connecting" | "connected" | "error" | "reconnecting";
  publicIp?: string;
  provider: string | null;
  isolationVerified: boolean;
  lastError?: string;
}

export interface ActivityRow {
  id: string;
  at: number;
  level: string;
  category: string;
  title: string;
  message: string | null;
  item_id: string | null;
  item_kind?: "movie" | "series" | "anime" | null;
  grab_id: string | null;
  job_id?: string | null;
}

export interface HealthResponse {
  uptimeMs: number;
  database: { ok: boolean; driver: string };
  jobs: JobStats;
  vpn: VpnStatus;
  metadata: { provider: string; breaker: string; stats: { requests: number; cacheHits: number; failures: number; rateLimited: number } }[];
  indexers: { id: string; name: string; health: { ok?: boolean; latencyMs?: number; error?: string | null } | null }[];
  downloadClients: { id: string; name: string; health: { ok?: boolean; error?: string } | null }[];
}

export function formatBytes(bytes: number | null | undefined, digits = 1): string {
  if (bytes === null || bytes === undefined || !Number.isFinite(bytes)) return "—";
  if (bytes === 0) return "0 B";
  const units = ["B", "KiB", "MiB", "GiB", "TiB", "PiB"];
  const i = Math.min(units.length - 1, Math.floor(Math.log(bytes) / Math.log(1024)));
  return `${(bytes / 1024 ** i).toFixed(i === 0 ? 0 : digits)} ${units[i]}`;
}

export function formatSpeed(bytesPerSecond: number | undefined): string {
  if (!bytesPerSecond) return "—";
  return `${formatBytes(bytesPerSecond)}/s`;
}

export function formatDuration(seconds: number | undefined | null): string {
  if (seconds === null || seconds === undefined || !Number.isFinite(seconds)) return "—";
  const d = Math.floor(seconds / 86400);
  const h = Math.floor((seconds % 86400) / 3600);
  const m = Math.floor((seconds % 3600) / 60);
  if (d > 0) return `${d}d ${h}h`;
  if (h > 0) return `${h}h ${m}m`;
  return `${m}m`;
}

export function formatRelative(ts: number | null | undefined): string {
  if (!ts) return "—";
  const diff = Date.now() - ts;
  const abs = Math.abs(diff);
  const suffix = diff >= 0 ? "ago" : "from now";
  const units: [number, string][] = [
    [86_400_000, "d"],
    [3_600_000, "h"],
    [60_000, "m"],
  ];
  for (const [ms, label] of units) {
    if (abs >= ms) return `${Math.floor(abs / ms)}${label} ${suffix}`;
  }
  return diff >= 0 ? "just now" : "in a moment";
}

export function formatDate(ts: number | null | undefined): string {
  if (!ts) return "—";
  return new Date(ts).toLocaleDateString(undefined, { year: "numeric", month: "short", day: "numeric" });
}
