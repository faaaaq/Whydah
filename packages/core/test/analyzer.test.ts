import { describe, expect, it } from "vitest";
import { parseFfprobe, normalizeLanguage, resolutionFromDimensions } from "../src/scan/analyzer.js";

const dualAudioProbe = {
  streams: [
    { index: 0, codec_type: "video", codec_name: "hevc", width: 1920, height: 1080, avg_frame_rate: "24000/1001", color_transfer: "smpte2084", color_primaries: "bt2020", bits_per_raw_sample: "10" },
    { index: 1, codec_type: "audio", codec_name: "eac3", channels: 2, tags: { language: "jpn" }, disposition: { default: 1 } },
    { index: 2, codec_type: "audio", codec_name: "aac", channels: 2, tags: { language: "eng", title: "English Dub" } },
    { index: 3, codec_type: "subtitle", codec_name: "ass", tags: { language: "eng" }, disposition: { forced: 0 } },
  ],
  format: { format_name: "matroska,webm", duration: "1440.5", bit_rate: "8000000" },
};

describe("ffprobe parsing", () => {
  it("extracts dual audio, HDR and subtitles", () => {
    const result = parseFfprobe(dualAudioProbe, "test");
    expect(result.videoCodec).toBe("hevc");
    expect(result.resolution).toBe(1080);
    expect(result.hdr).toContain("hdr10");
    expect(result.audio).toHaveLength(2);
    expect(result.audioLanguages.sort()).toEqual(["en", "ja"]);
    expect(result.audioLanguageConfidence).toBe("verified");
    expect(result.subtitles[0]?.language).toBe("en");
    expect(result.durationMs).toBe(1_440_500);
  });

  it("marks language as unknown when streams have no tags", () => {
    const result = parseFfprobe(
      { streams: [{ index: 0, codec_type: "video", codec_name: "h264", height: 720 }, { index: 1, codec_type: "audio", codec_name: "aac", channels: 2 }], format: {} },
      "test",
    );
    expect(result.audioLanguages).toEqual([]);
    expect(result.audioLanguageConfidence).toBe("unknown");
  });

  it("derives resolution from width for scope/aspect-ratio files", () => {
    expect(resolutionFromDimensions(1920, 800)).toBe(1080);
    expect(resolutionFromDimensions(3840, 1600)).toBe(2160);
    expect(resolutionFromDimensions(1280, 720)).toBe(720);
    expect(resolutionFromDimensions(720, 480)).toBe(480);
    expect(resolutionFromDimensions(null, null)).toBe(0);
  });

  it("normalizes ISO 639-2 language codes", () => {
    expect(normalizeLanguage("jpn")).toBe("ja");
    expect(normalizeLanguage("eng")).toBe("en");
    expect(normalizeLanguage("tur")).toBe("tr");
    expect(normalizeLanguage("tu")).toBe("tr");
    expect(normalizeLanguage("nld")).toBe("nl");
    expect(normalizeLanguage("ces")).toBe("cs");
    expect(normalizeLanguage("und")).toBeNull();
  });
});
