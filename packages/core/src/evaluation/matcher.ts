import type { ParsedRelease } from "../release/types.js";

export function normalizeTitle(title: string): string {
  return title.toLowerCase().normalize("NFKD").replace(/[\u0300-\u036f]/g, "").replace(/&/g, " and ").replace(/[^a-z0-9]+/g, " ").trim();
}
const ROMAJI_PAIRS: [string, string][] = [["ou", "o"], ["oo", "o"], ["uu", "u"], ["aa", "a"], ["ee", "e"], ["shi", "si"], ["chi", "ti"], ["tsu", "tu"], ["fu", "hu"], ["ji", "zi"]];
export function romanizedKey(title: string): string {
  let t = normalizeTitle(title).replace(/\s+/g, "");
  for (const [from, to] of ROMAJI_PAIRS) t = t.split(from).join(to);
  return t;
}
export interface TitleTarget { titles: string[]; year?: number | null; aliases?: string[]; }
export interface TitleMatch { matched: boolean; score: number; matchedTitle?: string; yearMatched?: boolean; reason: string; }
export function matchTitle(releaseTitle: string, target: TitleTarget, releaseYear?: number): TitleMatch {
  const candidates = [...new Set([...target.titles, ...(target.aliases ?? [])])].filter(Boolean);
  const rel = normalizeTitle(releaseTitle); const relKey = romanizedKey(releaseTitle); const relWords = new Set(rel.split(" ").filter(Boolean));
  let best: TitleMatch = { matched: false, score: 0, reason: "no title candidates" };
  for (const candidate of candidates) {
    const norm = normalizeTitle(candidate);
    if (!norm) continue;
    let score = 0; let reason = "";
    if (rel === norm) { score = 100; reason = "exact title match"; }
    else if (relKey === romanizedKey(candidate)) { score = 85; reason = "title match ignoring romanization"; }
    else if (rel.includes(norm) && norm.length >= 4) { const prefix = rel.startsWith(`${norm} `); score = prefix ? 85 : 70; reason = prefix ? "release title starts with known title" : "release title contains known title"; }
    else {
      const words = norm.split(" ").filter((w) => w.length >= 3);
      const overlap = words.filter((w) => relWords.has(w)).length / Math.max(1, words.length);
      const fanShort = relWords.size === 1 && words.length <= 4 && words.some((w) => relWords.has(w) && w.length >= 5);
      if (fanShort) { score = 75; reason = `release title is a distinctive word of "${candidate}"`; }
      else if (words.length > 0 && overlap >= 0.8) { score = words.length === 1 ? 75 : 65; reason = `${Math.round(overlap * 100)}% of title words present`; }
      else if (overlap >= 0.5) { score = 45; reason = `${Math.round(overlap * 100)}% of title words present`; }
    }
    if (score === 0) continue;
    let yearMatched: boolean | undefined;
    if (target.year && releaseYear) {
      yearMatched = Math.abs(target.year - releaseYear) <= 1;
      score = yearMatched ? Math.min(100, score + 5) : Math.max(0, score - 30);
      reason += yearMatched ? ", year matches" : `, year mismatch (${releaseYear} vs ${target.year})`;
    }
    if (score > best.score) best = { matched: score >= 55, score, matchedTitle: candidate, yearMatched, reason };
  }
  return best;
}
export interface EpisodeTarget { season: number; episodes: number[]; absoluteNumbers?: Map<number, { season: number; episode: number }>; seasonOffsets?: Map<number, number>; seasonPackAllowed?: boolean; completeSeriesAllowed?: boolean; }
export interface EpisodeMatch { matched: boolean; season?: number; episodes: number[]; isSeasonPack: boolean; reason: string; }
export function matchEpisodes(release: ParsedRelease, target: EpisodeTarget): EpisodeMatch {
  const wanted = new Set(target.episodes.map((e) => `${target.season}:${e}`));
  if (release.isCompleteSeries) {
    if (!target.completeSeriesAllowed) { return { matched: false, episodes: [], isSeasonPack: true, reason: "complete-series pack rejected: only part of the item is missing" }; }
    return { matched: true, season: target.season, episodes: target.episodes, isSeasonPack: true, reason: "complete-series pack (whole item missing)" };
  }
  if (release.isBatch) {
    if (release.season !== undefined && release.season === target.season && target.seasonPackAllowed) { return { matched: true, season: target.season, episodes: target.episodes, isSeasonPack: true, reason: "batch pack (whole season missing)" }; }
    if (target.completeSeriesAllowed) { return { matched: true, season: target.season, episodes: target.episodes, isSeasonPack: true, reason: "batch pack (whole item missing)" }; }
    return { matched: false, episodes: [], isSeasonPack: true, reason: "batch/pack rejected: it covers more than the missing episodes" };
  }
  if (release.isSeasonPack) {
    if (release.season !== undefined && release.season === target.season) {
      if (!target.seasonPackAllowed) { return { matched: false, episodes: [], isSeasonPack: true, reason: "season pack rejected: only part of the season is missing" }; }
      return { matched: true, season: target.season, episodes: target.episodes, isSeasonPack: true, reason: "season pack (whole season missing)" };
    }
    return { matched: false, episodes: [], isSeasonPack: true, reason: `season pack S${release.season ?? "?"} ≠ S${target.season}` };
  }
  const found: number[] = []; let via: string[] = [];
  for (const ep of release.episodes) {
    if (release.season !== undefined && wanted.has(`${release.season}:${ep}`)) { found.push(ep); via.push(`S${release.season}E${ep}`); continue; }
    if (release.season === undefined && target.episodes.includes(ep)) { found.push(ep); via.push(`E${ep} (unmarked season)`); continue; }
    if (release.season !== undefined && target.seasonOffsets && target.absoluteNumbers) {
      const offset = target.seasonOffsets.get(release.season);
      if (offset !== undefined) { const absolute = offset + ep; const mapped = target.absoluteNumbers.get(absolute); if (mapped && wanted.has(`${mapped.season}:${mapped.episode}`)) { found.push(mapped.episode); via.push(`S${release.season}E${ep}=abs ${absolute}`); continue; } }
    }
    if (target.absoluteNumbers?.has(ep)) { const { season, episode } = target.absoluteNumbers.get(ep)!; if (wanted.has(`${season}:${episode}`)) { found.push(episode); via.push(`abs ${ep}→S${season}E${episode}`); } }
  }
  if (found.length === 0) { return { matched: false, episodes: [], isSeasonPack: false, reason: "release episodes do not match any requested episode" }; }
  return { matched: true, season: target.season, episodes: [...new Set(found)], isSeasonPack: false, reason: `matched ${via.join(", ")}` };
}
