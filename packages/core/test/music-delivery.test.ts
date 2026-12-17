import { describe, expect, it } from "vitest";
import {
  BUILTIN_MUSIC_PROFILES,
  isLosslessFormat,
  profileContentType,
  profileFileExtension,
  type MusicQualityProfile,
} from "../src/music/profiles.js";
import {
  buildMusicFfmpegArgs,
  buildStreamFfmpegArgs,
  decideConversion,
  outputCodec,
  streamContentType,
} from "../src/music/transcode.js";

function profile(key: string): MusicQualityProfile {
  const found = BUILTIN_MUSIC_PROFILES.find((entry) => entry.key === key);
  if (!found) throw new Error(`missing ${key}`);
  return found;
}

describe("music quality profiles", () => {
  it("lists the twelve builtin profiles in fixed order", () => {
    expect(BUILTIN_MUSIC_PROFILES.map((entry) => entry.key)).toEqual([
      "original",
      "lossless-archive",
      "lossless-opus",
      "opus-economy",
      "opus-balanced",
      "opus-high",
      "opus-premium",
      "opus-maximum",
      "mp3-compatible",
      "mp3-maximum",
      "aac-compatible",
      "aac-high",
    ]);
    expect(BUILTIN_MUSIC_PROFILES.every((entry) => entry.builtin)).toBe(true);
  });

  it("maps codecs to file extensions and content types", () => {
    expect(profileFileExtension(profile("lossless-archive"))).toBe(".flac");
    expect(profileFileExtension(profile("mp3-maximum"))).toBe(".mp3");
    expect(profileFileExtension(profile("aac-high"))).toBe(".m4a");
    expect(profileFileExtension(profile("opus-high"))).toBe(".opus");
    expect(profileFileExtension(profile("original"))).toBe("");
    expect(profileContentType(profile("aac-high"))).toBe("audio/mp4");
    expect(isLosslessFormat("FLAC")).toBe(true);
    expect(isLosslessFormat("mp3")).toBe(false);
  });
});

describe("music conversion decisions", () => {
  it("keeps originals and satisfied sources unchanged", () => {
    expect(decideConversion("flac", 900, profile("original")).needed).toBe(false);
    expect(decideConversion("flac", 900, profile("lossless-archive")).needed).toBe(false);
    expect(decideConversion("opus", 96, profile("opus-premium")).needed).toBe(false);
    expect(decideConversion("mp3", 320, profile("mp3-maximum")).needed).toBe(false);
  });

  it("converts when the target codec or bitrate needs it", () => {
    expect(decideConversion("flac", 900, profile("opus-high")).needed).toBe(true);
    // A lossy source already within the bitrate cap stays direct (no upscaling).
    expect(decideConversion("mp3", 128, profile("mp3-maximum")).needed).toBe(false);
    expect(decideConversion("mp3", 320, profile("mp3-compatible")).needed).toBe(true);
    expect(decideConversion("mp3", 128, profile("lossless-archive")).needed).toBe(true);
  });

  it("fails closed for requireLossless profiles against lossy sources", () => {
    const custom: MusicQualityProfile = {
      key: "custom-flac-only",
      name: "FLAC only",
      codec: "flac",
      container: "flac",
      bitrateKbps: 0,
      requireLossless: true,
      compressionLevel: 8,
      builtin: false,
    };
    const decision = decideConversion("mp3", 320, custom);
    expect(decision.needed).toBe(false);
    expect(decision.skipped).toBe("lossless_required");
  });
});

describe("music ffmpeg arguments", () => {
  it("builds conversion args per codec with metadata preserved", () => {
    const mp3 = buildMusicFfmpegArgs("in.flac", "out.mp3", profile("mp3-maximum"), { preserveMetadata: true });
    expect(mp3).toContain("libmp3lame");
    expect(mp3).toContain("320k");
    expect(mp3).toContain("-map_metadata");
    expect(mp3[mp3.length - 1]).toBe("out.mp3");

    const flac = buildMusicFfmpegArgs("in.flac", "out.flac", profile("lossless-archive"), { preserveMetadata: true });
    expect(flac).toContain("-compression_level");
    expect(flac).toContain("8");
    expect(flac).toContain("-c:v");

    const aac = buildMusicFfmpegArgs("in.flac", "out.m4a", profile("aac-high"), { preserveMetadata: true });
    expect(aac).toContain("aac");
    expect(aac).toContain("256k");
    expect(aac).toContain("+faststart");

    const opus = buildMusicFfmpegArgs("in.flac", "out.opus", profile("opus-high"), { preserveMetadata: true });
    expect(opus).toContain("libopus");
    expect(opus).toContain("128k");
  });

  it("builds streaming args with stdin/stdout and optional output seeking", () => {
    expect(buildStreamFfmpegArgs("opus", 96, 30).slice(0, 9)).toEqual(["-hide_banner", "-loglevel", "error", "-nostdin", "-i", "pipe:0", "-ss", "30", "-vn"]);
    expect(buildStreamFfmpegArgs("mp3", 999)).toContain("320k");
    expect(buildStreamFfmpegArgs("flac", 0).join(" ")).toContain("-c:a flac -f flac pipe:1");
    expect(outputCodec("m4a")).toBe("aac");
    expect(outputCodec("oga")).toBe("opus");
    expect(outputCodec("aiff")).toBe("wav");
    expect(streamContentType("mp3")).toBe("audio/mpeg");
  });
});
