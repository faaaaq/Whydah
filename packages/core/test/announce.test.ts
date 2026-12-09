import { describe, expect, it } from "vitest";
import { FILTER_PRESETS, evaluateFilter, type FilterNode } from "../src/announce/filter.js";
import { parseReleaseName } from "../src/release/parser.js";
import { conditionsMatch } from "../src/automation/engine.js";

const dualAnime = parseReleaseName("[EMBER] Frieren - 12 [1080p] [Dual-Audio].mkv", { anime: true });
const japAnime = parseReleaseName("[SubsPlease] Frieren - 12 (1080p).mkv", { anime: true });
const movie4k = parseReleaseName("Movie.2024.2160p.WEB-DL.DV.HDR.x265-GRP");

describe("announcement filters", () => {
  const preset = FILTER_PRESETS.find((p) => p.key === "anime-dual-1080")!.filter as FilterNode;

  it("matches dual-audio anime at 1080p", () => {
    const result = evaluateFilter(preset, { release: { ...dualAnime, categories: [5070] } });
    expect(result.matched).toBe(true);
    expect(result.score).toBeGreaterThan(0);
  });

  it("rejects Japanese-only releases and explains why", () => {
    const result = evaluateFilter(preset, { release: { ...japAnime, categories: [5070] } });
    expect(result.matched).toBe(false);
    expect(result.reason).toMatch(/Rejected/);
    expect(result.conditions.some((c) => !c.passed)).toBe(true);
  });

  it("supports nested OR groups", () => {
    const filter: FilterNode = {
      type: "group",
      logic: "or",
      children: [
        { type: "condition", field: "resolution", operator: "is", value: 2160 },
        { type: "condition", field: "freeleech", operator: "is", value: true },
      ],
    };
    expect(evaluateFilter(filter, { release: { ...movie4k, freeleech: false } }).matched).toBe(true);
    expect(evaluateFilter(filter, { release: { ...japAnime, resolution: 720, freeleech: false } }).matched).toBe(false);
  });

  it("evaluates the 4K HDR preset", () => {
    const hdrPreset = FILTER_PRESETS.find((p) => p.key === "movies-2160-hdr")!.filter as FilterNode;
    expect(evaluateFilter(hdrPreset, { release: { ...movie4k, categories: [2040] } }).matched).toBe(true);
  });
});

describe("automation conditions", () => {
  it("matches flat contexts with numeric and string operators", () => {
    const node = {
      type: "group" as const,
      logic: "and" as const,
      children: [
        { type: "condition" as const, field: "kind", operator: "is" as const, value: "anime" },
        { type: "condition" as const, field: "size", operator: "greaterThan" as const, value: 1_000_000_000 },
      ],
    };
    expect(conditionsMatch(node, { kind: "Anime", size: 2_000_000_000 })).toBe(true);
    expect(conditionsMatch(node, { kind: "anime", size: 10 })).toBe(false);
  });
});
