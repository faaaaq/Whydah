import type { ParsedRelease } from "../release/types.js";

/**
 * Quality ladder. Higher `rank` = better. Size limits are per-rank and user
 * editable (stored in quality_definitions); these are the defaults.
 */
export interface QualityDefinition {
  id: number;
  name: string;
  rank: number;
  minSizeMb: number;
  maxSizeMb: number;
  /** Predicate against a parsed release. */
  match: (r: ParsedRelease) => boolean;
}

/** Source tiers used when the release name does not state an explicit codec. */
const SOURCE_ORDER = ["hdtv", "sdtv", "dvd", "webrip", "webdl", "bluray"];

function matchBy(
  r: ParsedRelease,
  resolution: number,
  sources: string[],
  opts: { remux?: boolean; maxResolution?: boolean } = {},
): boolean {
  const resOk = opts.maxResolution ? r.resolution <= resolution : r.resolution === resolution;
  if (!resOk) return false;
  if (opts.remux !== undefined && r.isRemux !== opts.remux) return false;
  if (sources.includes(r.source)) return true;
  // Unknown source: accept when the name carries no source at all so a
  // "[1080p]" WEB release still lands in the 1080p tier.
  if (r.source === "unknown") {
    const tier = sources[0]!;
    return SOURCE_ORDER.indexOf(tier) <= SOURCE_ORDER.indexOf("webdl") && resolution >= 720;
  }
  return false;
}

export const DEFAULT_QUALITIES: QualityDefinition[] = [
  {
    id: 0,
    name: "Unknown",
    rank: 0,
    minSizeMb: 0,
    maxSizeMb: 0,
    match: () => true,
  },
  {
    id: 1,
    name: "SDTV",
    rank: 1,
    minSizeMb: 30,
    maxSizeMb: 1_500,
    match: (r) => matchBy(r, 480, ["hdtv", "sdtv"], { maxResolution: true }),
  },
  {
    id: 2,
    name: "DVD",
    rank: 2,
    minSizeMb: 100,
    maxSizeMb: 3_000,
    match: (r) => matchBy(r, 480, ["dvd"], { maxResolution: true }),
  },
  {
    id: 3,
    name: "WEBRip-480p",
    rank: 3,
    minSizeMb: 100,
    maxSizeMb: 2_500,
    match: (r) => matchBy(r, 480, ["webrip"], { maxResolution: true }),
  },
  {
    id: 4,
    name: "HDTV-720p",
    rank: 4,
    minSizeMb: 300,
    maxSizeMb: 6_000,
    match: (r) => matchBy(r, 720, ["hdtv", "sdtv"]),
  },
  {
    id: 5,
    name: "WEBRip-720p",
    rank: 5,
    minSizeMb: 300,
    maxSizeMb: 8_000,
    match: (r) => matchBy(r, 720, ["webrip"]),
  },
  {
    id: 6,
    name: "WEB-DL-720p",
    rank: 6,
    minSizeMb: 300,
    maxSizeMb: 10_000,
    match: (r) => matchBy(r, 720, ["webdl"]),
  },
  {
    id: 7,
    name: "Bluray-720p",
    rank: 7,
    minSizeMb: 1_000,
    maxSizeMb: 15_000,
    match: (r) => matchBy(r, 720, ["bluray"], { remux: false }),
  },
  {
    id: 8,
    name: "HDTV-1080p",
    rank: 8,
    minSizeMb: 500,
    maxSizeMb: 12_000,
    match: (r) => matchBy(r, 1080, ["hdtv", "sdtv"]),
  },
  {
    id: 9,
    name: "WEBRip-1080p",
    rank: 9,
    minSizeMb: 500,
    maxSizeMb: 20_000,
    match: (r) => matchBy(r, 1080, ["webrip"]),
  },
  {
    id: 10,
    name: "WEB-DL-1080p",
    rank: 10,
    minSizeMb: 500,
    maxSizeMb: 25_000,
    match: (r) => matchBy(r, 1080, ["webdl"]),
  },
  {
    id: 11,
    name: "Bluray-1080p",
    rank: 11,
    minSizeMb: 2_000,
    maxSizeMb: 40_000,
    match: (r) => matchBy(r, 1080, ["bluray"], { remux: false }),
  },
  {
    id: 12,
    name: "Remux-1080p",
    rank: 12,
    minSizeMb: 8_000,
    maxSizeMb: 120_000,
    match: (r) => matchBy(r, 1080, ["bluray", "remux"], { remux: true }),
  },
  {
    id: 13,
    name: "HDTV-2160p",
    rank: 13,
    minSizeMb: 2_000,
    maxSizeMb: 40_000,
    match: (r) => matchBy(r, 2160, ["hdtv", "sdtv"]),
  },
  {
    id: 14,
    name: "WEBRip-2160p",
    rank: 14,
    minSizeMb: 2_000,
    maxSizeMb: 60_000,
    match: (r) => matchBy(r, 2160, ["webrip"]),
  },
  {
    id: 15,
    name: "WEB-DL-2160p",
    rank: 15,
    minSizeMb: 2_000,
    maxSizeMb: 80_000,
    match: (r) => matchBy(r, 2160, ["webdl"]),
  },
  {
    id: 16,
    name: "Bluray-2160p",
    rank: 16,
    minSizeMb: 4_000,
    maxSizeMb: 120_000,
    match: (r) => matchBy(r, 2160, ["bluray"], { remux: false }),
  },
  {
    id: 17,
    name: "Remux-2160p",
    rank: 17,
    minSizeMb: 15_000,
    maxSizeMb: 300_000,
    match: (r) => matchBy(r, 2160, ["bluray", "remux"], { remux: true }),
  },
];

/** Highest-ranking quality that matches the release. */
export function resolveQuality(release: ParsedRelease, defs = DEFAULT_QUALITIES): QualityDefinition {
  const matched = defs.filter((d) => d.id > 0 && d.match(release));
  return matched.sort((a, b) => b.rank - a.rank)[0] ?? defs[0]!;
}

export function qualityById(id: number, defs = DEFAULT_QUALITIES): QualityDefinition | undefined {
  return defs.find((d) => d.id === id);
}
