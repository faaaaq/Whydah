import { describe, expect, it } from "vitest";
import { selectLatestMissing } from "../src/search/service.js";

describe("search target selection", () => {
  it("prefers the most recently aired missing episode over an old backlog", () => {
    const target = selectLatestMissing([
      { seasonNumber: 1, episodeNumber: 1, airDate: Date.UTC(1990, 0, 1) },
      { seasonNumber: 37, episodeNumber: 5, airDate: Date.UTC(2025, 10, 1) },
      { seasonNumber: 38, episodeNumber: 9, airDate: Date.UTC(2026, 11, 1) },
      { seasonNumber: 38, episodeNumber: 10, airDate: Date.UTC(2026, 11, 8) },
    ]);
    expect(target).toEqual({ season: 38, episodes: [9, 10] });
  });

  it("returns null with no missing episodes", () => {
    expect(selectLatestMissing([])).toBeNull();
  });
});
