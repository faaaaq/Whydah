/**
 * Seeding policy engine (spec §13).
 *
 * Policies are ordered; the first enabled policy whose `match` applies to a
 * torrent governs it. Conditions combine with AND/OR and can express:
 *   "stop after ratio 2.0", "stop after 48h",
 *   "ratio 1.5 OR 72h", "ratio 2.0 AND 48h".
 *
 * Public vs private tracker handling is explicit: a policy scoped to public
 * trackers can never apply to a private torrent and vice versa, which prevents
 * the classic mistake of pausing a private-tracker torrent that must seed.
 */

export type SeedMetric = "ratio" | "time" | "uploaded";

export interface SeedCondition {
  metric: SeedMetric;
  /** ratio (e.g. 2.0), time in hours, or uploaded bytes. */
  value: number;
}

export interface SeedingPolicyDef {
  id: string;
  name: string;
  enabled: boolean;
  /** Scope of torrents this policy governs. */
  appliesTo: "any" | "public" | "private" | "category" | "tracker" | "torrent";
  /** Extra matcher for category/tracker/torrent scopes. */
  match?: {
    categories?: string[];
    trackers?: string[]; // tracker hostnames
    infoHashes?: string[];
  } | null;
  conditions: {
    logic: "all" | "any";
    items: SeedCondition[];
  } | null;
  action: "pause" | "stop" | "remove" | "keep";
  priority: number;
}

export interface TorrentSeedState {
  infoHash: string;
  ratio: number;
  seedingTimeHours: number;
  uploadedBytes: number;
  isPrivate: boolean;
  category?: string;
  trackerHosts?: string[];
}

export interface PolicyEvaluation {
  policy: SeedingPolicyDef | null;
  satisfied: boolean;
  reason: string;
  conditions: { condition: SeedCondition; met: boolean; current: number }[];
}

export function policyApplies(policy: SeedingPolicyDef, torrent: TorrentSeedState): { applies: boolean; reason: string } {
  if (!policy.enabled) return { applies: false, reason: "policy disabled" };
  switch (policy.appliesTo) {
    case "any":
      return { applies: true, reason: "applies to all torrents" };
    case "public":
      return torrent.isPrivate
        ? { applies: false, reason: "public policy never applies to private torrents" }
        : { applies: true, reason: "public tracker" };
    case "private":
      return torrent.isPrivate
        ? { applies: true, reason: "private tracker" }
        : { applies: false, reason: "private policy never applies to public torrents" };
    case "category": {
      const hit = !!torrent.category && (policy.match?.categories ?? []).includes(torrent.category);
      return { applies: hit, reason: hit ? `category ${torrent.category}` : "category does not match" };
    }
    case "tracker": {
      const hosts = policy.match?.trackers ?? [];
      const hit = (torrent.trackerHosts ?? []).some((h) => hosts.some((t) => h.includes(t)));
      return { applies: hit, reason: hit ? "tracker matches" : "tracker does not match" };
    }
    case "torrent": {
      const hit = (policy.match?.infoHashes ?? []).includes(torrent.infoHash);
      return { applies: hit, reason: hit ? "torrent-specific policy" : "not the target torrent" };
    }
    default:
      return { applies: false, reason: "unknown scope" };
  }
}

function current(predicate: SeedCondition, t: TorrentSeedState): number {
  switch (predicate.metric) {
    case "ratio":
      return t.ratio;
    case "time":
      return t.seedingTimeHours;
    case "uploaded":
      return t.uploadedBytes;
  }
}

/** Returns the governing policy (highest priority applicable) for a torrent. */
export function selectPolicy(policies: SeedingPolicyDef[], torrent: TorrentSeedState): SeedingPolicyDef | null {
  const applicable = policies
    .filter((p) => policyApplies(p, torrent).applies)
    .sort((a, b) => b.priority - a.priority);
  // Specific scopes outrank generic ones at equal priority.
  const specificity = (p: SeedingPolicyDef) => (p.appliesTo === "any" ? 0 : p.appliesTo === "public" || p.appliesTo === "private" ? 1 : 2);
  applicable.sort((a, b) => b.priority - a.priority || specificity(b) - specificity(a));
  return applicable[0] ?? null;
}

export function evaluatePolicy(policy: SeedingPolicyDef | null, torrent: TorrentSeedState): PolicyEvaluation {
  if (!policy) {
    return { policy: null, satisfied: false, reason: "No seeding policy applies; torrent is left alone", conditions: [] };
  }
  if (!policy.conditions || policy.conditions.items.length === 0) {
    return { policy, satisfied: true, reason: `Policy "${policy.name}" has no conditions; applies immediately`, conditions: [] };
  }
  const results = policy.conditions.items.map((condition) => {
    const value = current(condition, torrent);
    return { condition, met: value >= condition.value, current: value };
  });
  const satisfied =
    policy.conditions.logic === "all" ? results.every((r) => r.met) : results.some((r) => r.met);
  const describe = (r: (typeof results)[number]) =>
    `${r.condition.metric} ${formatMetric(r.current, r.condition.metric)} ${r.met ? "≥" : "<"} ${formatMetric(r.condition.value, r.condition.metric)}`;
  const reason = satisfied
    ? `Policy "${policy.name}" satisfied: ${results.filter((r) => r.met).map(describe).join(policy.conditions.logic === "all" ? " and " : " or ")}`
    : `Policy "${policy.name}" not yet satisfied (${policy.conditions.logic.toUpperCase()}): ${results.map(describe).join(", ")}`;
  return { policy, satisfied, reason, conditions: results };
}

function formatMetric(value: number, metric: SeedMetric): string {
  if (metric === "ratio") return value.toFixed(2);
  if (metric === "time") return `${value.toFixed(1)}h`;
  return `${(value / 1024 ** 3).toFixed(2)} GiB`;
}

/** Built-in defaults seeded on first run (spec §13 examples). */
export const DEFAULT_SEEDING_POLICIES: Omit<SeedingPolicyDef, "id">[] = [
  {
    name: "Public trackers – pause on completion",
    enabled: true,
    appliesTo: "public",
    conditions: null,
    action: "pause",
    priority: 50,
  },
  {
    name: "Private trackers – ratio 2.0 OR 48h",
    enabled: true,
    appliesTo: "private",
    conditions: { logic: "any", items: [{ metric: "ratio", value: 2.0 }, { metric: "time", value: 48 }] },
    action: "pause",
    priority: 20,
  },
  {
    name: "Private trackers – minimum 7 days",
    enabled: false,
    appliesTo: "private",
    conditions: { logic: "all", items: [{ metric: "time", value: 168 }] },
    action: "pause",
    priority: 30,
  },
];
