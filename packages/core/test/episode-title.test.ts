import { describe, expect, it } from "vitest";
import { extractEpisodeTitle, matchEpisodeByTitle } from "../src/import/episode-title.js";

const episodes = [
  { id: "e1", season: 1, episode: 1, title: "The Real Episode Title" },
  { id: "e2", season: 1, episode: 2, title: "A Completely Different Name" },
  { id: "e3", season: 1, episode: 3, title: "The Real Episode Title" },
];

describe("episode title extraction", () => {
  it("reads the title after SxxEyy and after an absolute marker", () => {
    expect(extractEpisodeTitle("Show.S02E05.The.Real.Title.1080p.WEB-DL.x264-GRP.mkv")).toBe("The Real Title");
    expect(extractEpisodeTitle("Show - 05 - The Real Title.mkv")).toBe("The Real Title");
  });

  it("returns nothing when the filename has no episode title", () => {
    expect(extractEpisodeTitle("Show.S02E05.1080p.WEB-DL.x264-GRP.mkv")).toBeNull();
  });
});

describe("episode title matching", () => {
  it("matches a title that appears in a different episode's numbering", () => {
    const matched = matchEpisodeByTitle(["A Completely Different Name"], episodes);
    expect(matched?.episode.id).toBe("e2");
  });

  it("rejects ambiguous titles shared by several episodes", () => {
    expect(matchEpisodeByTitle(["The Real Episode Title"], episodes)).toBeNull();
  });

  it("rejects weak overlap", () => {
    expect(matchEpisodeByTitle(["Real"], episodes)).toBeNull();
  });
});
