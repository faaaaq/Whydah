import { describe, expect, it } from "vitest";
import { NAMING_PRESETS } from "../src/catalog/config.js";
import { planEpisodePath, planMoviePath, planSeriesFolder, renderTemplate, sanitizeSegment, previewNaming } from "../src/import/naming.js";
import { parseReleaseName } from "../src/release/parser.js";

const plex = NAMING_PRESETS.find((p) => p.preset === "plex")!;
const naming = {
  movieFolder: plex.movieFolder,
  movieFile: plex.movieFile,
  editionSuffix: plex.editionSuffix,
  seriesFolder: plex.seriesFolder,
  seasonFolder: plex.seasonFolder,
  episodeFile: plex.episodeFile,
  multiEpisodeFile: plex.multiEpisodeFile,
  specialsFolder: plex.specialsFolder,
};

describe("naming templates", () => {
  it("renders tokens and drops empty optional sections", () => {
    expect(renderTemplate("{Movie Title} ({Release Year})", { title: "Heat", year: 1995 })).toBe("Heat (1995)");
    expect(renderTemplate("{Movie Title} ({Release Year})", { title: "Heat" })).toBe("Heat");
    expect(renderTemplate("{Title} - {Edition} [{Quality Full}]", { title: "X" } as never)).toBe("X");
  });

  it("keeps separators between populated tokens but drops them around empty ones", () => {
    expect(renderTemplate("{Title} - {Episode Title}", { title: "Show", episodeTitle: "Pilot" })).toBe("Show - Pilot");
    expect(renderTemplate("{Title} - {Episode Title}", { title: "Show" })).toBe("Show");
  });

  it("omits parser placeholders when a value is unknown", () => {
    const release = { ...parseReleaseName("Movie.2024.1080p.WEB-DL-GRP"), sizeBytes: 1 };
    expect(release.videoCodec).toBe("unknown");
    const rendered = renderTemplate(
      "{Movie Title} ({Release Year}) - {Edition} {Quality Full}{[MediaInfo VideoCodec]}{[MediaInfo AudioCodec]}",
      { title: "Movie", year: 2024, release },
    );
    expect(rendered).not.toMatch(/unknown/i);
    expect(rendered).toContain("WEB-DL-1080p");
  });

  it("plans a Plex movie path with edition", () => {
    const release = { ...parseReleaseName("Movie.2024.2160p.BluRay.x265-GRP"), sizeBytes: 1 };
    const plan = planMoviePath({ title: "Movie", year: 2024, edition: "Extended", release }, naming);
    expect(plan.folder).toBe("Movie (2024)");
    expect(plan.fileName).toContain("Extended");
    expect(plan.fileName).toContain("2160p");
  });

  it("renders video format (resolution + SDR/HDR) and metadata IDs", () => {
    const sdr = { ...parseReleaseName("Movie.2024.1080p.WEB-DL.x264-GRP"), sizeBytes: 1 };
    const hdr = { ...parseReleaseName("Movie.2024.2160p.BluRay.HDR10.x265-GRP"), sizeBytes: 1 };
    const dv = { ...parseReleaseName("Movie.2024.2160p.BluRay.DV.x265-GRP"), sizeBytes: 1 };
    expect(renderTemplate("{Video Format}", { title: "Movie", release: sdr })).toBe("1080p SDR");
    expect(renderTemplate("{Video Format}", { title: "Movie", release: hdr })).toBe("2160p HDR10");
    expect(renderTemplate("{Video Format}", { title: "Movie", release: dv })).toBe("2160p DV");
    expect(renderTemplate("{Resolution} {Dynamic Range}", { title: "Movie", release: hdr })).toBe("2160p HDR10");
    // ffprobe results override release-name guesses.
    expect(
      renderTemplate("{Video Format} {Video Codec} {Audio Codec}", {
        title: "Movie",
        release: sdr,
        resolution: 2160,
        videoDynamicRange: "HDR10",
        videoCodec: "hevc",
        audioCodec: "eac3",
      }),
    ).toBe("2160p HDR10 hevc eac3");

    const withIds = planMoviePath({ title: "Movie", year: 2024, tmdbId: 12345, release: hdr }, naming);
    expect(withIds.folder).toBe("Movie (2024) [tmdbid-12345]");
    expect(withIds.fileName).toContain("2160p HDR10");
    const noIds = planMoviePath({ title: "Movie", year: 2024, release: hdr }, naming);
    expect(noIds.folder).toBe("Movie (2024)");
  });

  it("plans a season folder and zero-padded episode name", () => {
    const plan = planEpisodePath(
      { title: "Show: The Series", year: 2020, tvdbId: 98765, season: 2, episode: 7, episodeTitle: "Chapter/One", release: { ...parseReleaseName("Show.S02E07.1080p.WEB-DL.x264"), sizeBytes: 1 } },
      naming,
    );
    expect(plan.folder).toBe("Show The Series (2020) [tvdbid-98765]/Season 02");
    expect(plan.fileName).toMatch(/Show The Series - S02E07 - ChapterOne - 1080p SDR/);
    expect(plan.fileName).not.toContain("/");
    expect(plan.fileName).not.toContain(":");
  });

  it("plans just the series root folder for pre-creation", () => {
    expect(planSeriesFolder({ title: "Show: The Series", year: 2020, tvdbId: 98765 }, naming)).toBe("Show The Series (2020) [tvdbid-98765]");
  });

  it("puts specials in the specials folder", () => {
    const plan = planEpisodePath({ title: "Show", season: 0, episode: 3 }, naming);
    expect(plan.folder).toContain("Specials");
  });

  it("strips illegal filesystem characters", () => {
    expect(sanitizeSegment('a<b>c:d"e/f\g|h?i*j')).toBe("abcdefghij");
  });

  it("produces a settings preview", () => {
    const preview = previewNaming(naming, "episode");
    expect(preview.folder).toMatch(/Season 01$/);
  });
});
