import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { WhydahError } from "../lib/errors.js";

const execFileAsync = promisify(execFile);
const ACOUSTID_URL = "https://api.acoustid.org/v2/lookup";

export interface FingerprintResult {
  duration: number;
  fingerprint: string;
}

export interface AcoustIdMatch {
  score: number;
  recordingId: string;
  title: string;
  artist: string;
  durationMs: number;
  releaseGroupIds: string[];
}

export interface AcoustIdResult {
  matches: AcoustIdMatch[];
  /** Distinct release groups from matches with score >= 0.85. */
  confidentReleaseGroups: string[];
}

export function acoustidScoresConfident(match: { score: number }): boolean {
  return match.score >= 0.85;
}

export async function computeFingerprint(filePath: string, fpcalcPath?: string): Promise<FingerprintResult> {
  const bin = fpcalcPath ?? process.env.WHYDAH_FPCALC_PATH ?? "fpcalc";
  try {
    const { stdout } = await execFileAsync(bin, ["-json", "-length", "120", filePath], {
      timeout: 60_000,
      maxBuffer: 256 * 1024,
      windowsHide: true,
    });
    const parsed = JSON.parse(stdout) as { duration?: number; fingerprint?: string };
    if (!parsed.fingerprint || !parsed.duration) {
      throw new WhydahError("music_fpcalc_failed", "fpcalc returned no usable fingerprint.", { status: 502 });
    }
    return { duration: Math.round(Number(parsed.duration)), fingerprint: String(parsed.fingerprint) };
  } catch (err) {
    if (err instanceof WhydahError) throw err;
    const code = (err as NodeJS.ErrnoException).code;
    if (code === "ENOENT") {
      throw new WhydahError("music_fpcalc_unavailable", "fpcalc (Chromaprint) is not installed on this server.", { status: 503 });
    }
    throw new WhydahError(
      "music_fpcalc_failed",
      `fpcalc could not fingerprint this file: ${err instanceof Error ? err.message : String(err)}`,
      { status: 502 },
    );
  }
}

export async function lookupAcoustId(
  apiKey: string,
  fingerprint: string,
  durationSeconds: number,
  opts: { fetchImpl?: typeof fetch; signal?: AbortSignal } = {},
): Promise<AcoustIdResult> {
  if (!apiKey) throw new WhydahError("music_acoustid_unconfigured", "No AcoustID application key is saved.", { status: 400 });
  const params = new URLSearchParams({
    client: apiKey,
    duration: String(Math.max(1, Math.round(durationSeconds))),
    fingerprint,
    meta: "recordings+releasegroups",
  });
  const fetchImpl = opts.fetchImpl ?? fetch;
  let response: Response;
  try {
    response = await fetchImpl(`${ACOUSTID_URL}?${params.toString()}`, {
      headers: { accept: "application/json", "user-agent": "Whydah/1.2" },
      redirect: "error",
      signal: opts.signal ?? AbortSignal.timeout(20_000),
    });
  } catch (err) {
    throw new WhydahError("music_acoustid_unavailable", `AcoustID could not be reached: ${err instanceof Error ? err.message : String(err)}`, { status: 502 });
  }
  if (response.status === 429) {
    const retry = Number(response.headers.get("retry-after") ?? 0);
    throw new WhydahError("music_acoustid_rate_limited", "AcoustID is rate limiting requests; try again shortly.", { status: 429, details: { retryAfter: retry || 15 } });
  }
  if (response.status === 400 || response.status === 401 || response.status === 403) {
    throw new WhydahError("music_acoustid_invalid_key", "AcoustID rejected the saved application key.", { status: 400 });
  }
  if (!response.ok) {
    throw new WhydahError("music_acoustid_unavailable", `AcoustID returned HTTP ${response.status}.`, { status: 502 });
  }
  const text = await response.text();
  if (Buffer.byteLength(text) > 2 * 1024 * 1024) {
    throw new WhydahError("music_acoustid_unavailable", "AcoustID response exceeded the size limit.", { status: 502 });
  }
  let parsed: {
    status?: string;
    error?: { message?: string };
    results?: Array<{
      score?: number;
      recordings?: Array<{
        id?: string;
        title?: string;
        duration?: number;
        artists?: Array<{ name?: string }>;
        releasegroups?: Array<{ id?: string }>;
      }>;
    }>;
  };
  try {
    parsed = JSON.parse(text) as typeof parsed;
  } catch {
    throw new WhydahError("music_acoustid_unavailable", "AcoustID returned an unreadable response.", { status: 502 });
  }
  if (parsed.status !== "ok") {
    const message = parsed.error?.message || "AcoustID returned an error";
    throw new WhydahError("music_acoustid_unavailable", message, { status: 502 });
  }
  const matches: AcoustIdMatch[] = [];
  for (const result of (parsed.results ?? []).slice(0, 100)) {
    const score = Number(result.score ?? 0);
    for (const recording of (result.recordings ?? []).slice(0, 100)) {
      if (!recording.id) continue;
      const releaseGroupIds = (recording.releasegroups ?? [])
        .map((group) => group.id)
        .filter((id): id is string => !!id)
        .slice(0, 100);
      matches.push({
        score,
        recordingId: recording.id,
        title: recording.title ?? "",
        artist: (recording.artists ?? []).map((artist) => artist.name ?? "").filter(Boolean).join(", "),
        durationMs: Math.round((Number(recording.duration) || 0) * 1000),
        releaseGroupIds,
      });
    }
  }
  const confident = matches.filter(acoustidScoresConfident);
  const confidentReleaseGroups = [...new Set(confident.flatMap((match) => match.releaseGroupIds))];
  return { matches, confidentReleaseGroups };
}
