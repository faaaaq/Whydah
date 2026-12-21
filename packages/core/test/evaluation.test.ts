import { describe, expect, it } from "vitest";
import { parseReleaseName } from "../src/release/parser.js";
import { evaluateRelease } from "../src/evaluation/engine.js";
import { matchEpisodes, matchTitle } from "../src/evaluation/matcher.js";
import { BUILTIN_CUSTOM_FORMATS } from "../src/quality/customFormats.js";
import type { QualityProfile } from "../src/quality/profiles.js";

const formats = BUILTIN_CUSTOM_FORMATS.map((f, i) => ({ ...f, id: `cf${i}` }));
const profile: QualityProfile = {
  id: "p1",
  name: "Anime 1080p",
  items: [11, 10, 9],
  cutoffQualityId: 11,
  upgradeAllowed: true,
  minSizeMb: null,
  maxSizeMb: null,
  customFormatScores: {},
};

describe("evaluation engine", () => {
  it("scores a release that starts with the title above a title buried inside it", () => {
    const prefixed = matchTitle("Dexter Resurrection Rule Number One", { titles: ["Dexter: Resurrection"], year: 2025 });
    expect(prefixed.score).toBe(85);
    expect(prefixed.reason).toMatch(/starts with known title/);

    const embedded = matchTitle("Pat Irwin-Dexter Resurrection Volume 2", { titles: ["Dexter: Resurrection"], year: 2025 });
    expect(embedded.score).toBe(70);
    expect(embedded.reason).toMatch(/contains known title/);
  });

  it("rejects Japanese-only audio when dub-or-dual is required", () => {
    const release = { ...parseReleaseName("[SubsPlease] Frieren - 12 (1080p).mkv", { anime: true }), sizeBytes: 1_400_000_000 };
    const res = evaluateRelease({
      candidate: { release },
      mediaType: "anime",
      title: { titles: ["Sousou no Frieren", "Frieren: Beyond Journey's End"] },
      episodes: { season: 1, episodes: [12], absoluteNumbers: new Map([[12, { season: 1, episode: 12 }]]) },
      profile,
      customFormats: formats,
      releaseProfile: { audioPolicy: "english-dub-or-dual" },
    });
    expect(res.accepted).toBe(false);
    expect(res.reasons.find((r) => r.rule === "Audio policy")?.detail).toMatch(/Japanese-only/);
  });

  it("accepts dual audio and explains the score", () => {
    const release = { ...parseReleaseName("[EMBER] Frieren - 12 [1080p] [Dual-Audio].mkv", { anime: true }), sizeBytes: 1_400_000_000 };
    const res = evaluateRelease({
      candidate: { release },
      mediaType: "anime",
      title: { titles: ["Sousou no Frieren"] },
      episodes: { season: 1, episodes: [12] },
      profile,
      customFormats: formats,
      releaseProfile: { audioPolicy: "english-dub-or-dual" },
    });
    expect(res.accepted).toBe(true);
    expect(res.formatScore).toBeGreaterThan(0);
    expect(res.summary).toMatch(/Accepted/);
  });

  it("rejects packs that cover more than the missing episodes", () => {
    const seasonPack = parseReleaseName("Show S02 1080p WEB-DL-GRP");
    const partial = matchEpisodes(seasonPack, { season: 2, episodes: [10, 11, 12], seasonPackAllowed: false });
    expect(partial.matched).toBe(false);
    expect(partial.reason).toMatch(/only part of the season/);

    const whole = matchEpisodes(seasonPack, { season: 2, episodes: [10, 11, 12], seasonPackAllowed: true });
    expect(whole.matched).toBe(true);

    const batch = parseReleaseName("[Erai-raws] Meng Qi Shi Shen - Huanxi Zhui Hun - 01 ~ 12 [1080p][BATCH]");
    expect(batch.isBatch).toBe(true);
    expect(matchEpisodes(batch, { season: 24, episodes: [1], seasonPackAllowed: true, completeSeriesAllowed: false }).matched).toBe(false);
  });

  it("whole-series searches accept complete packs but not single episodes", () => {
    const target = { season: 1, episodes: [], seasonPackAllowed: false, completeSeriesAllowed: true };
    const complete = parseReleaseName("Show Complete Series S01-S05 1080p WEB-DL-GRP");
    expect(complete.isCompleteSeries).toBe(true);
    expect(matchEpisodes(complete, target).matched).toBe(true);

    const single = parseReleaseName("Show S03E04 1080p WEB-DL-GRP");
    expect(matchEpisodes(single, target).matched).toBe(false);
  });

  it("season searches accept season packs and episodes from that season only", () => {
    const target = { season: 2, episodes: [1, 2, 3], seasonPackAllowed: true, completeSeriesAllowed: false };
    expect(matchEpisodes(parseReleaseName("Show S02 1080p WEB-DL-GRP"), target).matched).toBe(true);
    expect(matchEpisodes(parseReleaseName("Show S02E02 1080p WEB-DL-GRP"), target).matched).toBe(true);
    expect(matchEpisodes(parseReleaseName("Show S03E01 1080p WEB-DL-GRP"), target).matched).toBe(false);
  });

  it("rejects TV episodes when searching for a movie", () => {
    const release = { ...parseReleaseName("The Batman S01E13 The Clayface of Tragedy 1080p WEB-DL-GRP"), sizeBytes: 2_000_000_000 };
    const res = evaluateRelease({
      candidate: { release },
      mediaType: "movie",
      title: { titles: ["Clayface"], year: 2026 },
      profile,
      customFormats: formats,
    });
    expect(res.accepted).toBe(false);
    expect(res.reasons.find((r) => r.rule === "Media type")?.status).toBe("fail");
  });

  it("rejects a non-upgrade", () => {
    const release = { ...parseReleaseName("Movie.2020.1080p.WEB-DL.x264-GRP"), sizeBytes: 2_000_000_000 };
    const res = evaluateRelease({
      candidate: { release },
      mediaType: "movie",
      title: { titles: ["Movie"], year: 2020 },
      profile,
      customFormats: formats,
      existing: { qualityRank: 11, formatScore: 0 },
    });
    expect(res.accepted).toBe(false);
    expect(res.reasons.find((r) => r.rule === "Upgrade")?.status).toBe("fail");
  });
});

describe("anime season offsets", () => {
  it("maps a fan season/episode to the provider's absolute episode", () => {
    const release = { ...parseReleaseName("[Erai-raws] Sousou no Frieren 2nd Season - 08 [1080p]"), sizeBytes: 1 };
    const target = {
      season: 1,
      episodes: [20],
      absoluteNumbers: new Map([[20, { season: 1, episode: 20 }]]),
      seasonOffsets: new Map([
        [1, 0],
        [2, 12],
      ]),
    };
    const match = matchEpisodes(release, target);
    expect(match.matched).toBe(true);
    expect(match.episodes).toEqual([20]);
    expect(match.reason).toContain("abs 20");
  });
});
