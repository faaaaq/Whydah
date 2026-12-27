import type { QualityDefinition } from "./definitions.js";

export interface QualityProfile { id: string; name: string; parentId?: string | null; items: number[]; cutoffQualityId: number | null; upgradeAllowed: boolean; minSizeMb: number | null; maxSizeMb: number | null; customFormatScores: Record<string, number>; minCustomFormatScore?: number | null; }
export function resolveProfile(profile: QualityProfile, all: Map<string, QualityProfile>, seen = new Set<string>()): QualityProfile {
  if (!profile.parentId || seen.has(profile.id)) return profile;
  seen.add(profile.id);
  const parent = all.get(profile.parentId);
  if (!parent) return profile;
  const merged = resolveProfile(parent, all, seen);
  return { ...merged, ...profile, items: profile.items.length ? profile.items : merged.items, customFormatScores: { ...merged.customFormatScores, ...profile.customFormatScores } };
}
export function isUpgrade(profile: QualityProfile, candidateRank: number, existingRank: number, candidateFormatScore: number, existingFormatScore: number, qualities: QualityDefinition[]): boolean {
  if (!profile.upgradeAllowed) return false;
  const cutoff = profile.cutoffQualityId;
  if (cutoff != null) { const cutoffDef = qualities.find((q) => q.id === cutoff); if (cutoffDef && existingRank >= cutoffDef.rank) return false; }
  if (candidateRank !== existingRank) return candidateRank > existingRank;
  return candidateFormatScore > existingFormatScore;
}
export const DEFAULT_PROFILES: Omit<QualityProfile, "id">[] = [
  { name: "HD-1080p", items: [9, 10, 11, 12, 8], cutoffQualityId: 11, upgradeAllowed: true, minSizeMb: null, maxSizeMb: null, customFormatScores: {} },
  { name: "Ultra-HD", items: [17, 16, 15, 14, 13, 12, 11, 10, 9], cutoffQualityId: 16, upgradeAllowed: true, minSizeMb: null, maxSizeMb: null, customFormatScores: {} },
  { name: "Anime – Dual Audio 1080p", items: [11, 10, 9, 12], cutoffQualityId: 11, upgradeAllowed: true, minSizeMb: null, maxSizeMb: null, customFormatScores: {}, minCustomFormatScore: 0 },
  { name: "Any", items: [], cutoffQualityId: null, upgradeAllowed: false, minSizeMb: null, maxSizeMb: null, customFormatScores: {} },
];
