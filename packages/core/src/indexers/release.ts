import { parseReleaseName } from "../release/parser.js";
import { normalizeTitle } from "../evaluation/matcher.js";
import type { IndexerResult as Result } from "./types.js";
import type { ParsedRelease } from "../release/types.js";
import type { IndexerResult } from "./types.js";

/**
 * Converts a normalized indexer result into the canonical release model used
 * by search, evaluation, announcements and automation. Kept separate from any
 * adapter so no provider-specific type leaks into the evaluation engine.
 */
export function toParsedRelease(result: IndexerResult, knownTitles: string[] = []): ParsedRelease {
  const anime = result.categories.some((c) => c === 5070 || (c >= 5000 && c < 6000));
  const parsed = parseReleaseName(result.title, { knownTitles, anime });
  return {
    ...parsed,
    sizeBytes: result.size,
    publishDate: result.publishDate,
    downloadUrl: result.downloadUrl,
    magnetUrl: result.magnetUrl,
    infoHash: result.infoHash,
    indexerId: result.indexerId,
    indexerName: result.indexerName,
    indexerFlags: result.flags,
    categories: result.categories,
    freeleech: result.freeleech,
    attributes: {
      ...result.attributes,
      ...(result.seeders !== undefined ? { seeders: String(result.seeders) } : {}),
      ...(result.leechers !== undefined ? { peers: String(result.leechers) } : {}),
    },
  };
}

/** Picks the result whose title matches best (used for IRC → download lookup). */
export function bestTitleMatch(results: Result[], title: string): Result | null {
  const wanted = normalizeTitle(title);
  if (!wanted) return results[0] ?? null;
  let best: { result: Result; score: number } | null = null;
  for (const result of results) {
    const candidate = normalizeTitle(result.title);
    let score = 0;
    if (candidate === wanted) score = 100;
    else if (candidate.includes(wanted) || wanted.includes(candidate)) score = 80;
    else {
      const a = new Set(candidate.split(" "));
      const words = wanted.split(" ").filter(Boolean);
      const overlap = words.filter((w) => a.has(w)).length / Math.max(1, words.length);
      if (overlap >= 0.7) score = Math.round(overlap * 60);
    }
    if (score > 0 && (!best || score > best.score)) best = { result, score };
  }
  return best?.result ?? null;
}
