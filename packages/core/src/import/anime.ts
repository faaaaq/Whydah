import type { ParsedRelease } from "../release/types.js";

export function animeEpisodePairs(parsed: Pick<ParsedRelease, "season" | "episodes" | "absoluteEpisodes">, absoluteMap: Map<number, { season: number; episode: number }>, seasonOffsets: Map<number, number>): { season: number; episode: number }[] {
  const numbers = new Set<number>();
  if (parsed.absoluteEpisodes.length > 0) { for (const absolute of parsed.absoluteEpisodes) numbers.add(absolute); }
  else if (parsed.season !== undefined) { const offset = seasonOffsets.get(parsed.season); if (offset === undefined) return []; for (const episode of parsed.episodes) numbers.add(offset + episode); }
  else { for (const episode of parsed.episodes) numbers.add(episode); }
  const pairs: { season: number; episode: number }[] = []; const seen = new Set<string>();
  for (const absolute of numbers) { const mapped = absoluteMap.get(absolute); if (!mapped) continue; const key = `${mapped.season}:${mapped.episode}`; if (seen.has(key)) continue; seen.add(key); pairs.push(mapped); }
  return pairs;
}
