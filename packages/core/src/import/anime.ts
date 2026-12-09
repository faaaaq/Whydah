import type { ParsedRelease } from "../release/types.js";

/**
 * Maps a parsed anime release to provider (season, episode) pairs.
 *
 * Fansub releases usually use absolute numbering ("Show - 27") while the
 * provider may expose several seasons. Direct SxxEyy matching is handled by the
 * caller; this fills the gap using provider absolute numbers and season
 * offsets. Releases that still cannot be placed (e.g. a "2nd Season" label on
 * a single-season provider) return no pairs rather than a wrong episode.
 */
export function animeEpisodePairs(
  parsed: Pick<ParsedRelease, "season" | "episodes" | "absoluteEpisodes">,
  absoluteMap: Map<number, { season: number; episode: number }>,
  seasonOffsets: Map<number, number>,
): { season: number; episode: number }[] {
  const numbers = new Set<number>();
  if (parsed.absoluteEpisodes.length > 0) {
    for (const absolute of parsed.absoluteEpisodes) numbers.add(absolute);
  } else if (parsed.season !== undefined) {
    const offset = seasonOffsets.get(parsed.season);
    if (offset === undefined) return [];
    for (const episode of parsed.episodes) numbers.add(offset + episode);
  } else {
    for (const episode of parsed.episodes) numbers.add(episode);
  }
  const pairs: { season: number; episode: number }[] = [];
  const seen = new Set<string>();
  for (const absolute of numbers) {
    const mapped = absoluteMap.get(absolute);
    if (!mapped) continue;
    const key = `${mapped.season}:${mapped.episode}`;
    if (seen.has(key)) continue;
    seen.add(key);
    pairs.push(mapped);
  }
  return pairs;
}
