import { normalizeTitle } from "../evaluation/matcher.js";

/**
 * Episode-title matching for files whose SxxEyy numbering is wrong but whose
 * episode name is correct (common in repacks). We only override a confident,
 * unique title match; ambiguous or generic titles are left alone.
 */

const QUALITY_WORDS = new Set([
  "480p", "576p", "720p", "1080p", "2160p", "4k", "uhd", "hdr", "hdr10", "hdr10+", "dv", "dolby", "vision",
  "web", "webdl", "web-dl", "webrip", "bluray", "blu-ray", "bdrip", "brrip", "remux", "hdtv", "dvdrip",
  "x264", "x265", "h264", "h265", "hevc", "avc", "av1", "xvid", "divx", "10bit", "8bit",
  "aac", "ac3", "eac3", "ddp", "dd", "dts", "truehd", "atmos", "flac", "opus", "mp3",
  "proper", "repack",
]);

/** Pulls the episode title that follows a season/episode or absolute marker. */
export function extractEpisodeTitle(fileName: string): string | null {
  let text = fileName.replace(/\.[A-Za-z0-9]{2,5}$/, "");
  let rest: string | undefined;
  const sxe = /[Ss]\d{1,2}[Ee](?:\d{1,3})((?:[-–]?[Ee]?\d{1,3})*)/.exec(text);
  if (sxe) {
    rest = text.slice((sxe.index ?? 0) + sxe[0].length);
  } else {
    // "Show - 05 - Title", "[Group] Show - 05 Title", "Show 05 Title".
    const absolute = /(?:^|[\s._-])[-–]?\s*(\d{1,4})(?:v\d)?\s*[-–.]\s+(.+)$/.exec(text);
    if (absolute) rest = absolute[2];
  }
  if (!rest) return null;
  rest = rest
    .replace(/^[\s._\-–]+/, "")
    .replace(/^\[([^\]]+)\]/, "$1")
    .replace(/\[[^\]]*\]/g, " ")
    .trim();
  if (!rest) return null;
  const tokens = rest.split(/[.\s_]+/).filter(Boolean);
  const kept: string[] = [];
  for (const token of tokens) {
    const clean = token.replace(/^[-–]+|[-–]+$/g, "");
    const lower = clean.toLowerCase();
    if (!clean) continue;
    // A trailing "-GROUP" on the last title word.
    if (kept.length > 0 && /^[A-Z0-9]{2,15}$/.test(clean) && /[A-Z]/.test(clean) && !/[a-z]/.test(clean)) break;
    if (QUALITY_WORDS.has(lower)) break;
    if (/^\d{3,4}p$/.test(lower)) break;
    if (QUALITY_WORDS.has(lower.replace(/\./g, ""))) break;
    kept.push(clean);
  }
  const title = kept.join(" ").replace(/[-–.]+$/, "").replace(/-[A-Z0-9]{2,15}$/, "").trim();
  return title.length >= 3 ? title : null;
}

export interface EpisodeTitleCandidate {
  id: string;
  season: number;
  episode: number;
  title: string;
}

export interface EpisodeTitleMatch {
  episode: EpisodeTitleCandidate;
  score: number;
  candidate: string;
  title: string;
}

const STOPWORDS = new Set(["the", "and", "a", "an", "of", "to", "in", "on", "for", "with", "is", "it", "at", "by"]);

function significantTokens(text: string): Set<string> {
  return new Set(normalizeTitle(text).split(" ").filter((word) => word.length >= 3 && !STOPWORDS.has(word)));
}

function similarity(left: string, right: string): number {
  const a = normalizeTitle(left);
  const b = normalizeTitle(right);
  if (!a || !b) return 0;
  if (a === b) return 1;
  if (a.length >= 8 && b.length >= 8 && (a.includes(b) || b.includes(a))) return 0.92;
  const ta = significantTokens(left);
  const tb = significantTokens(right);
  if (ta.size === 0 || tb.size === 0) return 0;
  const overlap = [...ta].filter((word) => tb.has(word)).length;
  if (overlap === 0) return 0;
  const containment = overlap / Math.min(ta.size, tb.size);
  const jaccard = overlap / (ta.size + tb.size - overlap);
  // A single shared distinctive word is too weak unless the titles are long.
  if (overlap === 1 && Math.min(ta.size, tb.size) === 1) return Math.min(containment * 0.9, 0.8);
  return Math.max(jaccard, containment * 0.97);
}

/** Finds a unique, confident title match across the item's episodes. */
export function matchEpisodeByTitle(
  candidates: string[],
  episodes: EpisodeTitleCandidate[],
  minScore = 0.85,
): EpisodeTitleMatch | null {
  const cleaned = [...new Set(candidates.map((c) => c.trim()).filter((c) => c.length >= 3))];
  if (cleaned.length === 0) return null;
  const scored: EpisodeTitleMatch[] = [];
  for (const candidate of cleaned) {
    let best: EpisodeTitleMatch | null = null;
    for (const episode of episodes) {
      if (!episode.title) continue;
      const score = similarity(candidate, episode.title);
      if (!best || score > best.score) best = { episode, score, candidate, title: episode.title };
    }
    if (best && best.score >= minScore) scored.push(best);
  }
  if (scored.length === 0) return null;
  scored.sort((a, b) => b.score - a.score);
  const top = scored[0]!;
  // The same episode may be reached by several candidates; that is agreement.
  const rivals = scored.filter((match) => match.episode.id !== top.episode.id && match.score >= top.score - 0.05);
  if (rivals.length > 0) return null;
  // Another episode sharing the same title (even if it was not this candidate's
  // best row) makes the title ambiguous.
  const duplicates = episodes.filter(
    (episode) => episode.id !== top.episode.id && similarity(top.candidate, episode.title) >= top.score - 0.02,
  );
  if (duplicates.length > 0) return null;
  return top;
}
