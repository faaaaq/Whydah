import { describe, expect, it } from "vitest";
import { animeEpisodePairs } from "../src/import/anime.js";

const absoluteMap = new Map<number, { season: number; episode: number }>([
  [1, { season: 1, episode: 1 }],
  [12, { season: 1, episode: 12 }],
  [13, { season: 2, episode: 1 }],
  [28, { season: 2, episode: 16 }],
]);
const seasonOffsets = new Map<number, number>([
  [1, 0],
  [2, 12],
]);

describe("anime import mapping", () => {
  it("maps absolute-numbered releases to provider seasons", () => {
    expect(animeEpisodePairs({ season: undefined, episodes: [28], absoluteEpisodes: [28] }, absoluteMap, seasonOffsets)).toEqual([
      { season: 2, episode: 16 },
    ]);
  });

  it("treats a bare episode number with no season as absolute", () => {
    expect(animeEpisodePairs({ season: undefined, episodes: [13], absoluteEpisodes: [] }, absoluteMap, seasonOffsets)).toEqual([
      { season: 2, episode: 1 },
    ]);
  });

  it("uses season offsets when a fan season marker disagrees with the provider", () => {
    // Provider models this as S1E28 (single-season absolute); a fan "S2E16"
    // maps through the offset of season 2.
    expect(animeEpisodePairs({ season: 2, episodes: [16], absoluteEpisodes: [] }, absoluteMap, seasonOffsets)).toEqual([
      { season: 2, episode: 16 },
    ]);
  });

  it("returns no pairs when the provider has no matching season", () => {
    expect(animeEpisodePairs({ season: 3, episodes: [1], absoluteEpisodes: [] }, absoluteMap, seasonOffsets)).toEqual([]);
  });

  it("deduplicates multi-episode overlaps", () => {
    expect(animeEpisodePairs({ season: undefined, episodes: [13, 13], absoluteEpisodes: [13] }, absoluteMap, seasonOffsets)).toEqual([
      { season: 2, episode: 1 },
    ]);
  });
});
