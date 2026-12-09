import { describe, expect, it } from "vitest";
import { parseReleaseName } from "../src/release/parser.js";
import { evaluateAudioPolicy } from "../src/evaluation/audioPolicy.js";

describe("release parser — scene naming", () => {
  it("parses a standard 1080p WEB-DL episode", () => {
    const r = parseReleaseName("Severance.S02E03.1080p.WEB-DL.DDP5.1.H.264-NTb");
    expect(r.cleanTitle).toBe("Severance");
    expect(r.season).toBe(2);
    expect(r.episodes).toEqual([3]);
    expect(r.resolution).toBe(1080);
    expect(r.source).toBe("webdl");
    expect(r.videoCodec).toBe("x264");
    expect(r.audioCodec).toBe("eac3");
    expect(r.releaseGroup).toBe("NTb");
    expect(r.mediaType).toBe("series");
  });

  it("parses a movie with edition and year", () => {
    const r = parseReleaseName("Blade.Runner.2049.2017.Directors.Cut.2160p.UHD.BluRay.REMUX.DV.HDR.HEVC.TrueHD.7.1.Atmos-FraMeSToR");
    expect(r.cleanTitle).toBe("Blade Runner 2049");
    expect(r.year).toBe(2017);
    expect(r.edition).toBe("Directors Cut");
    expect(r.resolution).toBe(2160);
    expect(r.hdr).toBe("dolby_vision");
    expect(r.isRemux).toBe(true);
    expect(r.mediaType).toBe("movie");
    expect(r.releaseGroup).toBe("FraMeSToR");
  });

  it("parses multi-episode ranges", () => {
    const r = parseReleaseName("The.Bear.S03E01-E03.1080p.WEB-DL.DDP5.1.H.264-NTb");
    expect(r.season).toBe(3);
    expect(r.episodes).toEqual([1, 2, 3]);
  });

  it("parses 1x02 style", () => {
    const r = parseReleaseName("Doctor Who 1x05 720p HDTV x264");
    expect(r.season).toBe(1);
    expect(r.episodes).toEqual([5]);
  });

  it("parses season packs", () => {
    const r = parseReleaseName("The.Wire.S01.1080p.BluRay.x265");
    expect(r.season).toBe(1);
    expect(r.isSeasonPack).toBe(true);
  });

  it("parses daily shows", () => {
    const r = parseReleaseName("The.Daily.Show.2024.05.12.720p.WEB.h264");
    expect(r.season).toBe(2024);
    expect(r.episodes.length).toBe(1);
  });
});

describe("release parser — anime naming", () => {
  it("parses fansub bracket format with absolute numbering", () => {
    const r = parseReleaseName("[SubsPlease] Sousou no Frieren - 12 (1080p) [ABCD1234].mkv", { anime: true });
    expect(r.cleanTitle).toBe("Sousou no Frieren");
    expect(r.releaseGroup).toBe("SubsPlease");
    expect(r.absoluteEpisodes).toEqual([12]);
    expect(r.mediaType).toBe("anime");
    expect(r.resolution).toBe(1080);
  });

  it("detects dual audio from tags", () => {
    const r = parseReleaseName("[EMBER] One Piece - 1071 [1080p] [Dual-Audio]", { anime: true });
    expect(r.isDualAudio).toBe(true);
    expect(r.audioLanguages.map((l) => l.language)).toContain("en");
    expect(r.audioLanguages.map((l) => l.language)).toContain("ja");
  });

  it("does not infer English for dual audio that names another language", () => {
    for (const title of [
      "Show - 01 [Dual Audio] [Jap/Spa]",
      "Show - 01 [Dual Audio] [Jap/Fin]",
      "Show - 01 [Dual Audio] Japanese/Spanish",
      "Show - 01 [Dual Audio] [JAP PT-BR]",
      "Show - 01 [Dual Audio] German",
    ]) {
      const r = parseReleaseName(title, { anime: true });
      expect(r.audioLanguages.map((l) => l.language)).not.toContain("en");
      const policy = evaluateAudioPolicy("english-dub-or-dual", r.audioLanguages, { allowUnverified: false, titleText: title });
      expect(policy.satisfied).toBe(false);
    }
  });

  it("ignores subtitle-language mentions when inferring dual audio", () => {
    const cases = [
      "[Trix] Paripi Koumei (Ya Boy Kongming!) [Dual Audio] [Multi Subs] (BD 1080p AV1) - VOSTFR/Spanish/English Subs",
      "Eureka Seven - [BD 1064p Dual Audio sub español spanish x265 10bit] 06",
    ];
    for (const title of cases) {
      const r = parseReleaseName(title, { anime: true });
      expect(r.audioLanguages.map((l) => l.language)).toEqual(expect.arrayContaining(["en", "ja"]));
    }
    const extraDub = parseReleaseName("[Obscurerips] Burn Up Excess (480p DVDrip) (Dual Audio) (also includes the Spanish dub)", { anime: true });
    expect(extraDub.audioLanguages.map((l) => l.language)).not.toContain("en");
    const german = parseReleaseName("[PBMC] Astro Boy - 52 (BD 1080p) Dual Audio (Japanese/German)", { anime: true });
    expect(german.audioLanguages.map((l) => l.language)).not.toContain("en");
  });

  it("keeps English when dual audio explicitly includes it", () => {
    for (const title of [
      "Show - 01 [Dual Audio] [Eng/Jap]",
      "Show - 01 [Dual Audio] [English/Spanish]",
      "Show - 01 [Dual Audio]",
    ]) {
      const r = parseReleaseName(title, { anime: true });
      expect(r.audioLanguages.map((l) => l.language)).toContain("en");
    }
  });

  it("does not treat a German dub tag as English", () => {
    const r = parseReleaseName("Show - 01 [German Dub] [1080p]", { anime: true });
    expect(r.audioLanguages.map((l) => l.language)).not.toContain("en");
    expect(r.audioLanguages.map((l) => l.language)).toContain("de");
  });

  it("does not treat a dual-subtitle tag as dual audio", () => {
    const r = parseReleaseName("[Group] Show - 01 [1080p] [Dual Sub]", { anime: true });
    expect(r.isDualAudio).toBe(false);
    expect(r.audioLanguages.map((l) => l.language)).not.toContain("en");
  });

  it("keeps slashes in release titles and reads audio language pairs", () => {
    const redline = parseReleaseName("[Trix] Redline (2009) [Dual Audio][Eng subs/dub - VOSTFR/VF] (BD 1080p AV1)", { anime: true });
    expect(redline.isDualAudio).toBe(true);
    expect(redline.audioLanguages.map((l) => l.language)).toEqual(expect.arrayContaining(["en", "ja"]));

    const pair = parseReleaseName("Frieren Beyond Journeys End S02 1080p BD Remux FLAC [JAP/ENG/SPA]-AF", { anime: true });
    expect(pair.audioLanguages.map((l) => l.language)).toEqual(expect.arrayContaining(["en", "ja"]));

    const tekken = parseReleaseName("[TekkenQ8] Your Name. (2016) [BD 1080p] [Dub - Japanese , English , Arabic] [Sub - English , Japanese , Arabic]", { anime: true });
    expect(tekken.audioLanguages.some((l) => l.language === "en")).toBe(true);
  });

  it("does not read subtitle language lists as audio", () => {
    const subs = parseReleaseName("[Zhushen] The Cat Returns 2002 [BD x264 1080p DTS-HD(5.1ch,Man,Can,Jap,Eng,Fre,Ger,Kor) Sub(Cht,Jap,Eng,Fre,Ger,Kor)].mkv", { anime: true });
    expect(subs.audioLanguages.map((l) => l.language)).toEqual(expect.arrayContaining(["en", "ja"]));

    const onlySubs = parseReleaseName("[Judas] Mushishi (Mushi-Shi) (Seasons 1-3 + Movie + Special) [BD 1080p][HEVC x265 10bit][Eng-Subs] (Batch)", { anime: true });
    expect(onlySubs.audioLanguages.map((l) => l.language)).not.toContain("en");
  });

  it("does not borrow a short known title from inside another show title", () => {
    const unrelated = parseReleaseName(
      "[Erai-raws] Meng Qi Shi Shen - Huanxi Zhui Hun - 01 ~ 12 [1080p][HEVC][BATCH][Multiple Subtitle]",
      { knownTitles: ["QI"] },
    );
    expect(unrelated.cleanTitle.toLowerCase()).not.toBe("qi");
    expect(unrelated.cleanTitle).toContain("Meng Qi Shi Shen");
    expect(unrelated.isBatch).toBe(true);

    const actual = parseReleaseName("[Panel] QI S24E01 1080p WEB-DL", { knownTitles: ["QI"] });
    expect(actual.cleanTitle).toBe("QI");
  });

  it("covers FuniDub, plural dubs and separator variants", () => {
    const funi = parseReleaseName("[Golumpa] Wise Man's Grandchild (Kenja no Mago) [FuniDub 1080p] Unofficial Batch", { anime: true });
    expect(funi.audioLanguages.some((l) => l.language === "en")).toBe(true);

    const dubs = parseReleaseName("(English Dubs) Show - 01 [1080p]", { anime: true });
    expect(dubs.audioLanguages.some((l) => l.language === "en")).toBe(true);

    for (const name of ["Show - 01 [Dual/Audio]", "Show - 01 [Dual+Audio]"]) {
      const r = parseReleaseName(name, { anime: true });
      expect(r.isDualAudio).toBe(true);
      expect(r.audioLanguages.map((l) => l.language)).toEqual(expect.arrayContaining(["en", "ja"]));
    }
  });

  it("detects english dub", () => {
    const r = parseReleaseName("Jujutsu Kaisen S02E01 1080p BluRay x264 Dual Audio [Eng Dub]");
    expect(r.audioLanguages.some((l) => l.language === "en")).toBe(true);
  });

  it("does not treat English subtitles as a dub", () => {
    const r = parseReleaseName("[HorribleSubs] Attack on Titan - 01 [1080p].mkv", { anime: true });
    const langs = r.audioLanguages.map((l) => l.language);
    expect(langs).toContain("ja");
    expect(langs).not.toContain("en");
    expect(r.subtitleLanguages).toContain("en");
  });

  it("detects uncensored", () => {
    const r = parseReleaseName("[Group] Title - 05 [Uncensored] [720p]", { anime: true });
    expect(r.isUncensored).toBe(true);
  });
});

describe("release parser — ordinal seasons", () => {
  it("parses '2nd Season - 08' as season 2 episode 8", () => {
    const r = parseReleaseName("[Erai-raws] Sousou no Frieren 2nd Season - 08 [1080p CR WEB-DL AVC AAC][MultiSub]");
    expect(r.season).toBe(2);
    expect(r.episodes).toEqual([8]);
    expect(r.isSeasonPack).toBe(false);
  });

  it("parses 'Season 2 - 08' and 'Season 2 Episode 8'", () => {
    expect(parseReleaseName("Show Season 2 - 08 1080p").episodes).toEqual([8]);
    expect(parseReleaseName("Show Season 2 Episode 8 1080p").episodes).toEqual([8]);
  });

  it("still detects real season packs", () => {
    expect(parseReleaseName("Show Season 2 1080p WEB-DL").isSeasonPack).toBe(true);
    expect(parseReleaseName("Show S02 1080p").isSeasonPack).toBe(true);
  });
});
