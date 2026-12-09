import type { ParsedRelease } from "../release/types.js";

/**
 * Announcement filter engine (spec §12). A filter is a nested AND/OR tree of
 * conditions evaluated against a parsed release. The same engine powers the
 * announcement simulation view, so what a user tests is exactly what runs.
 */

export type FilterField =
  | "title"
  | "releaseName"
  | "releaseGroup"
  | "resolution"
  | "source"
  | "videoCodec"
  | "audioCodec"
  | "hdr"
  | "audioLanguage"
  | "dualAudio"
  | "subtitleLanguage"
  | "season"
  | "episode"
  | "category"
  | "tracker"
  | "size"
  | "freeleech"
  | "age"
  | "uncensored"
  | "batch"
  | "seeders";

export type FilterOperator =
  | "is"
  | "isNot"
  | "contains"
  | "notContains"
  | "matches"
  | "greaterThan"
  | "lessThan"
  | "in"
  | "notIn";

export interface FilterCondition {
  type: "condition";
  field: FilterField;
  operator: FilterOperator;
  value: string | number | boolean | (string | number)[];
  /** Optional human label for the builder UI. */
  label?: string;
}

export interface FilterGroup {
  type: "group";
  logic: "and" | "or";
  children: FilterNode[];
  negate?: boolean;
}

export type FilterNode = FilterCondition | FilterGroup;

export interface FilterContext {
  release: ParsedRelease;
  tracker?: string;
  indexer?: string;
  ageDays?: number;
  seeders?: number;
}

export interface ConditionResult {
  node: FilterCondition;
  passed: boolean;
  actual: string;
  expected: string;
}

export interface FilterResult {
  matched: boolean;
  score: number;
  conditions: ConditionResult[];
  reason: string;
}

function fieldValue(ctx: FilterContext, field: FilterField): string | number | boolean | string[] {
  const r = ctx.release;
  switch (field) {
    case "title":
      return r.cleanTitle;
    case "releaseName":
      return r.title;
    case "releaseGroup":
      return r.releaseGroup ?? "";
    case "resolution":
      return r.resolution;
    case "source":
      return r.source;
    case "videoCodec":
      return r.videoCodec;
    case "audioCodec":
      return r.audioCodec;
    case "hdr":
      return r.hdr;
    case "audioLanguage":
      return r.audioLanguages.map((l) => l.language);
    case "dualAudio":
      return r.isDualAudio;
    case "subtitleLanguage":
      return r.subtitleLanguages;
    case "season":
      return r.season ?? -1;
    case "episode":
      return r.episodes[0] ?? -1;
    case "category":
      return (r.categories ?? []).join(",");
    case "tracker":
      return ctx.tracker ?? r.indexerName ?? "";
    case "size":
      return r.sizeBytes;
    case "freeleech":
      return r.freeleech;
    case "age":
      return ctx.ageDays ?? 0;
    case "uncensored":
      return !!r.isUncensored;
    case "batch":
      return r.isBatch || r.isSeasonPack;
    case "seeders":
      return ctx.seeders ?? 0;
  }
}

export function evaluateCondition(cond: FilterCondition, ctx: FilterContext): ConditionResult {
  const actual = fieldValue(ctx, cond.field);
  const expected = cond.value;
  const asArray = (v: unknown): (string | number)[] => (Array.isArray(v) ? v : [v as string | number]);
  const str = (v: unknown) => String(v ?? "").toLowerCase();
  let passed = false;
  switch (cond.operator) {
    case "is":
      passed = Array.isArray(actual) ? asArray(expected).some((e) => actual.includes(String(e))) : str(actual) === str(expected);
      break;
    case "isNot":
      passed = Array.isArray(actual) ? !asArray(expected).some((e) => actual.includes(String(e))) : str(actual) !== str(expected);
      break;
    case "contains":
      passed = Array.isArray(actual) ? actual.some((a) => str(a).includes(str(expected))) : str(actual).includes(str(expected));
      break;
    case "notContains":
      passed = Array.isArray(actual) ? !actual.some((a) => str(a).includes(str(expected))) : !str(actual).includes(str(expected));
      break;
    case "matches":
      try {
        passed = new RegExp(String(expected), "i").test(Array.isArray(actual) ? actual.join(" ") : String(actual));
      } catch {
        passed = false;
      }
      break;
    case "greaterThan":
      passed = Number(actual) > Number(expected);
      break;
    case "lessThan":
      passed = Number(actual) < Number(expected);
      break;
    case "in":
      passed = asArray(expected).map(String).includes(str(actual));
      break;
    case "notIn":
      passed = !asArray(expected).map(String).includes(str(actual));
      break;
  }
  return {
    node: cond,
    passed,
    actual: Array.isArray(actual) ? actual.join(", ") : String(actual),
    expected: Array.isArray(expected) ? expected.join(", ") : String(expected),
  };
}

export function evaluateFilter(node: FilterNode, ctx: FilterContext): FilterResult {
  const conditions: ConditionResult[] = [];
  const walk = (n: FilterNode): boolean => {
    if (n.type === "condition") {
      const result = evaluateCondition(n, ctx);
      conditions.push(result);
      return result.passed;
    }
    const results = n.children.map(walk);
    const value = n.logic === "and" ? results.every(Boolean) : results.some(Boolean);
    return n.negate ? !value : value;
  };
  const matched = walk(node);
  const passed = conditions.filter((c) => c.passed).length;
  const score = conditions.length ? Math.round((passed / conditions.length) * 100) : 0;
  const failed = conditions.filter((c) => !c.passed);
  const reason = matched
    ? `Matched ${passed}/${conditions.length} conditions`
    : failed.length
      ? `Rejected: ${failed.slice(0, 3).map((f) => `${f.node.field} ${f.node.operator} ${f.expected} (was ${f.actual})`).join("; ")}`
      : "No conditions";
  return { matched, score, conditions, reason };
}

/** Preset templates shown when creating a filter (spec §12 UX). */
export const FILTER_PRESETS = [
  {
    key: "anime-dual-1080",
    name: "Anime – dual audio, 1080p+",
    description: "Dual-audio anime at 1080p or better, uncensored preferred.",
    filter: {
      type: "group",
      logic: "and",
      children: [
        { type: "condition", field: "category", operator: "in", value: ["5070"] },
        { type: "condition", field: "dualAudio", operator: "is", value: true },
        { type: "condition", field: "resolution", operator: "greaterThan", value: 719 },
      ],
    } satisfies FilterNode,
  },
  {
    key: "movies-2160-hdr",
    name: "Movies – 4K HDR",
    description: "2160p HDR/DV movie releases.",
    filter: {
      type: "group",
      logic: "and",
      children: [
        { type: "condition", field: "category", operator: "in", value: ["2040", "2045"] },
        { type: "condition", field: "resolution", operator: "is", value: 2160 },
        { type: "condition", field: "hdr", operator: "in", value: ["hdr10", "dolby_vision", "hdr10_plus"] },
      ],
    } satisfies FilterNode,
  },
  {
    key: "tv-weekly-1080",
    name: "TV – weekly 1080p WEB",
    description: "New 1080p WEB episodes.",
    filter: {
      type: "group",
      logic: "and",
      children: [
        { type: "condition", field: "category", operator: "in", value: ["5030", "5040"] },
        { type: "condition", field: "resolution", operator: "is", value: 1080 },
        { type: "condition", field: "age", operator: "lessThan", value: 7 },
      ],
    } satisfies FilterNode,
  },
  {
    key: "freeleech-only",
    name: "Freeleech only",
    description: "Only grab freeleech releases.",
    filter: { type: "condition", field: "freeleech", operator: "is", value: true } satisfies FilterNode,
  },
] as const;
