import type { ParsedRelease } from "../release/types.js";
import { resolveQuality, type QualityDefinition } from "./definitions.js";

/**
 * Quality profile: an ordered allow-list of qualities, a cutoff, size limits,
 * and custom-format score overrides. Profile inheritance is expressed as
 * `parentId` — child profiles inherit qualities/format scores and override only
 * the fields they set.
 */
export interface QualityProfile {
  id: string;
  name: string;
  parentId?: string | null;
  /** Quality ids allowed, best-first order. */
  items: number[];
  cutoffQualityId: number | null;
  upgradeAllowed: boolean;
  minSizeMb: number | null;
  maxSizeMb: number | null;
  customFormatScores: Record<string, number>;
  minCustomFormatScore?: number | null;
}

export function resolveProfile(
  profile: QualityProfile,
  all: Map<string, QualityProfile>,
  seen = new Set<string>(),
): QualityProfile {
  if (!profile.parentId || seen.has(profile.id)) return profile;
  seen.add(profile.id);
  const parent = all.get(profile.parentId);
  if (!parent) return profile;
  const merged = resolveProfile(parent, all, seen);
  return {
    ...merged,
    ...profile,
    items: profile.items.length ? profile.items : merged.items,
    customFormatScores: { ...merged.customFormatScores, ...profile.customFormatScores },
  };
}

export interface ProfileEvaluation {
  qualityId: number;
  qualityName: string;
  qualityRank: number;
  qualityAllowed: boolean;
  formatScore: number;
  sizeBytes: number;
  sizeAllowed: boolean;
  meetsMinFormatScore: boolean;
}

export function evaluateProfile(
  profile: QualityProfile,
  release: ParsedRelease,
  formatScores: Record<string, number>,
  qualities: QualityDefinition[] = [],
): ProfileEvaluation {
  const q = resolveQuality(release, qualities.length ? qualities : undefined);
  const allowed = profile.items.length === 0 || profile.items.includes(q.id);
  const sizeMb = release.sizeBytes / (1024 * 1024);
  const sizeAllowed =
    release.sizeBytes === 0 ||
    ((profile.minSizeMb == null || sizeMb >= profile.minSizeMb) &&
      (profile.maxSizeMb == null || sizeMb <= profile.maxSizeMb));
  const formatScore = Object.values(formatScores).reduce((a, b) => a + b, 0);
  const minScore = profile.minCustomFormatScore ?? null;
  return {
    qualityId: q.id,
    qualityName: q.name,
    qualityRank: q.rank,
    qualityAllowed: allowed,
    formatScore,
    sizeBytes: release.sizeBytes,
    sizeAllowed,
    meetsMinFormatScore: minScore == null || formatScore >= minScore,
  };
}

/** True when `candidate` is a genuine upgrade over the existing quality. */
export function isUpgrade(
  profile: QualityProfile,
  candidateRank: number,
  existingRank: number,
  candidateFormatScore: number,
  existingFormatScore: number,
  qualities: QualityDefinition[],
): boolean {
  if (!profile.upgradeAllowed) return false;
  const cutoff = profile.cutoffQualityId;
  if (cutoff != null) {
    const cutoffDef = qualities.find((q) => q.id === cutoff);
    if (cutoffDef && existingRank >= cutoffDef.rank) return false; // already at/above cutoff
  }
  if (candidateRank !== existingRank) return candidateRank > existingRank;
  return candidateFormatScore > existingFormatScore;
}

export const DEFAULT_PROFILES: Omit<QualityProfile, "id">[] = [
  {
    name: "HD-1080p",
    items: [9, 10, 11, 12, 8],
    cutoffQualityId: 11,
    upgradeAllowed: true,
    minSizeMb: null,
    maxSizeMb: null,
    customFormatScores: {},
  },
  {
    name: "Ultra-HD",
    items: [17, 16, 15, 14, 13, 12, 11, 10, 9],
    cutoffQualityId: 16,
    upgradeAllowed: true,
    minSizeMb: null,
    maxSizeMb: null,
    customFormatScores: {},
  },
  {
    name: "Anime – Dual Audio 1080p",
    items: [11, 10, 9, 12],
    cutoffQualityId: 11,
    upgradeAllowed: true,
    minSizeMb: null,
    maxSizeMb: null,
    customFormatScores: {},
    minCustomFormatScore: 0,
  },
  {
    name: "Any",
    items: [],
    cutoffQualityId: null,
    upgradeAllowed: false,
    minSizeMb: null,
    maxSizeMb: null,
    customFormatScores: {},
  },
];
