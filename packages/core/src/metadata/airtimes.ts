import { HttpError, httpRequest } from "../lib/http.js";
import { isValidTimeZone } from "../lib/zoned-time.js";

const TVMAZE_BASE = "https://api.tvmaze.com";

export interface SeriesAirTime {
  /** Local network air time, HH:MM (24-hour). */
  time: string;
  /** IANA zone for that time, e.g. America/New_York. */
  timezone: string;
  showName?: string;
}

interface TvMazeShow {
  name?: string;
  schedule?: { time?: string | null } | null;
  network?: { country?: { timezone?: string | null } | null } | null;
  webChannel?: { country?: { timezone?: string | null } | null } | null;
}

/**
 * Translate a TVMaze show payload into the schedule Whydah stores. TVMaze is
 * used only as a schedule source: TMDB remains the metadata authority, and
 * season/episode numbering still comes from TMDB.
 */
export function parseTvMazeAirTime(payload: unknown): SeriesAirTime | null {
  if (!payload || typeof payload !== "object") return null;
  const show = payload as TvMazeShow;
  const time = show.schedule?.time?.trim();
  if (!time || !/^([01]\d|2[0-3]):[0-5]\d$/.test(time)) return null;
  const timezone = show.network?.country?.timezone ?? show.webChannel?.country?.timezone ?? null;
  if (!timezone || !isValidTimeZone(timezone)) return null;
  return { time, timezone, showName: show.name };
}

/**
 * Look up a series' network air time by TVDB or IMDb id. Returns null when
 * TVMaze has no schedule (streaming-only shows often lack a timezone) or the
 * show is not listed.
 */
export async function fetchSeriesAirTime(
  ids: { tvdb?: number | null; imdb?: string | null },
  signal?: AbortSignal,
): Promise<SeriesAirTime | null> {
  const urls: string[] = [];
  if (ids.tvdb) urls.push(`${TVMAZE_BASE}/lookup/shows?thetvdb=${encodeURIComponent(String(ids.tvdb))}`);
  if (ids.imdb) urls.push(`${TVMAZE_BASE}/lookup/shows?imdb=${encodeURIComponent(ids.imdb)}`);
  for (const url of urls) {
    try {
      const res = await httpRequest<TvMazeShow>(url, {
        timeoutMs: 15_000,
        retries: 1,
        signal,
        headers: { accept: "application/json" },
      });
      const airTime = parseTvMazeAirTime(res.data);
      if (airTime) return airTime;
    } catch (err) {
      // A missing mapping on the primary id should not prevent an IMDb lookup;
      // transient failures must propagate so the backfill can retry later.
      if (err instanceof HttpError && err.statusCode === 404) continue;
      throw err;
    }
  }
  return null;
}
