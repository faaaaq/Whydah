import { HttpError, httpRequest } from "../lib/http.js";
import { isValidTimeZone } from "../lib/zoned-time.js";

const TVMAZE_BASE = "https://api.tvmaze.com";
export interface SeriesAirTime { time: string; timezone: string; showName?: string; }
interface TvMazeShow { name?: string; schedule?: { time?: string | null } | null; network?: { country?: { timezone?: string | null } | null } | null; webChannel?: { country?: { timezone?: string | null } | null } | null; }
export function parseTvMazeAirTime(payload: unknown): SeriesAirTime | null {
  if (!payload || typeof payload !== "object") return null;
  const show = payload as TvMazeShow; const time = show.schedule?.time?.trim();
  if (!time || !/^([01]\d|2[0-3]):[0-5]\d$/.test(time)) return null;
  const timezone = show.network?.country?.timezone ?? show.webChannel?.country?.timezone ?? null;
  if (!timezone || !isValidTimeZone(timezone)) return null;
  return { time, timezone, showName: show.name };
}
export async function fetchSeriesAirTime(ids: { tvdb?: number | null; imdb?: string | null }, signal?: AbortSignal): Promise<SeriesAirTime | null> {
  const urls: string[] = [];
  if (ids.tvdb) urls.push(`${TVMAZE_BASE}/lookup/shows?thetvdb=${encodeURIComponent(String(ids.tvdb))}`);
  if (ids.imdb) urls.push(`${TVMAZE_BASE}/lookup/shows?imdb=${encodeURIComponent(ids.imdb)}`);
  for (const url of urls) {
    try {
      const res = await httpRequest<TvMazeShow>(url, { timeoutMs: 15_000, retries: 1, signal, headers: { accept: "application/json" } });
      const airTime = parseTvMazeAirTime(res.data);
      if (airTime) return airTime;
    } catch (err) { if (err instanceof HttpError && err.statusCode === 404) continue; throw err; }
  }
  return null;
}
