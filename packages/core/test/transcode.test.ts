import { describe, expect, it } from "vitest";
import type { AnalysisResult, AudioStream, SubtitleStream } from "../src/scan/analyzer.js";
import {
  buildFfmpegArgs,
  chooseEncoder,
  normalizeVideoCodec,
  parseEncoderList,
  shouldSkip,
  transcodeTargetPath,
  validateTranscodeProfile,
  type HardwareProbe,
  type TranscodeProfile,
} from "../src/transcode/service.js";
import { fileMatchesTranscodeScope, transcodeScopeLabel } from "../src/transcode/scope.js";

function analysis(overrides: Partial<AnalysisResult> = {}): AnalysisResult {
  return {
    videoCodec: "hevc",
    width: 3840,
    height: 2160,
    resolution: 2160,
    frameRate: 23.976,
    bitDepth: 10,
    hdr: [],
    audio: [] as AudioStream[],
    subtitles: [] as SubtitleStream[],
    container: "matroska",
    durationMs: 60_000,
    bitrate: 20_000_000,
    audioLanguages: [],
    audioLanguageConfidence: "unknown",
    titles: [],
    analyzedAt: Date.now(),
    analyzerVersion: "test",
    ...overrides,
  };
}

function profile(overrides: Partial<TranscodeProfile> = {}): TranscodeProfile {
  return {
    id: "p1",
    name: "1080p H.264",
    videoCodec: "h264",
    resolution: "1080p",
    rateControl: "quality",
    videoBitrateKbps: null,
    quality: 20,
    preset: "medium",
    audioMode: "copy",
    audioBitrateKbps: null,
    hardware: "auto",
    ...overrides,
  };
}

const cpuProbe: HardwareProbe = {
  encoders: new Set(["libx264", "libx265", "libsvtav1", "h264_nvenc", "hevc_nvenc", "av1_nvenc", "h264_qsv", "h264_vaapi"]),
  nvidia: false,
  dri: false,
  intel: false,
  amd: false,
};

describe("transcode command builder", () => {
  it("builds a CPU H.264 quality encode with downscaling and stream copy", () => {
    const args = buildFfmpegArgs({
      profile: profile(),
      inputPath: "/in/file.mkv",
      outputPath: "/out/file.mkv.part",
      analysis: analysis(),
      choice: { encoder: "libx264", hardware: "cpu" },
    }).join(" ");
    expect(args).toContain("-vf scale=-2:1080");
    expect(args).toContain("-c:v libx264");
    expect(args).toContain("-preset medium");
    expect(args).toContain("-crf 20");
    expect(args).toContain("-c:a copy");
    expect(args).toContain("-c:s copy");
    expect(args).toContain("-c:t copy");
    expect(args).toContain("-map_metadata 0");
    expect(args).toContain("-f matroska");
  });

  it("builds NVENC bitrate args with a max rate", () => {
    const args = buildFfmpegArgs({
      profile: profile({ rateControl: "bitrate", videoBitrateKbps: 8000, quality: null }),
      inputPath: "/in.mkv",
      outputPath: "/out.mkv.part",
      analysis: analysis({ height: 1080, videoCodec: "h264" }),
      choice: { encoder: "h264_nvenc", hardware: "nvenc" },
    }).join(" ");
    expect(args).toContain("-c:v h264_nvenc");
    expect(args).toContain("-preset p4");
    expect(args).toContain("-rc vbr");
    expect(args).toContain("-b:v 8000k");
    expect(args).toContain("-maxrate 12000k");
    expect(args).not.toContain("-vf");
  });

  it("builds VAAPI upload and qp args", () => {
    const args = buildFfmpegArgs({
      profile: profile({ videoCodec: "hevc", rateControl: "quality", quality: 23 }),
      inputPath: "/in.mkv",
      outputPath: "/out.mkv.part",
      analysis: analysis(),
      choice: { encoder: "hevc_vaapi", hardware: "vaapi" },
    }).join(" ");
    expect(args).toContain("-vaapi_device /dev/dri/renderD128");
    expect(args).toContain("scale=-2:1080,format=nv12,hwupload");
    expect(args).toContain("-c:v hevc_vaapi");
    expect(args).toContain("-qp 23");
  });

  it("uses QSV global quality and an AV1 CPU fallback encoder", () => {
    const qsv = buildFfmpegArgs({
      profile: profile(),
      inputPath: "/in.mkv",
      outputPath: "/out.mkv.part",
      analysis: analysis({ videoCodec: "h264", height: 1080 }),
      choice: { encoder: "h264_qsv", hardware: "qsv" },
    }).join(" ");
    expect(qsv).toContain("-c:v h264_qsv");
    expect(qsv).toContain("-global_quality 20");
    const av1 = buildFfmpegArgs({
      profile: profile({ videoCodec: "av1", quality: 30 }),
      inputPath: "/in.mkv",
      outputPath: "/out.mkv.part",
      analysis: analysis(),
      choice: { encoder: "libaom-av1", hardware: "cpu" },
    }).join(" ");
    expect(av1).toContain("-c:v libaom-av1");
    expect(av1).toContain("-cpu-used 6");
  });
});

describe("encoder selection", () => {
  it("parses encoders and prefers GPU on auto when the device exists", () => {
    expect(parseEncoderList(" V....D libx264  H.264\n V....D h264_nvenc  NVIDIA")).toEqual(new Set(["libx264", "h264_nvenc"]));
    const choice = chooseEncoder(profile(), { ...cpuProbe, nvidia: true });
    expect(choice).toMatchObject({ encoder: "h264_nvenc", hardware: "nvenc" });
    const cpu = chooseEncoder(profile({ hardware: "cpu" }), cpuProbe);
    expect(cpu).toMatchObject({ encoder: "libx264", hardware: "cpu" });
    const missing = chooseEncoder(profile({ hardware: "vaapi" }), cpuProbe);
    expect(missing).toMatchObject({ encoder: "libx264", hardware: "cpu" });
    expect(missing?.warning).toMatch(/unavailable/i);
  });
});

describe("transcode skip logic and validation", () => {
  it("skips only when codec, resolution and bitrate already meet the target", () => {
    expect(shouldSkip(profile({ resolution: "source", rateControl: "quality" }), analysis({ videoCodec: "h264", height: 1080 }))).toBe(false);
    expect(shouldSkip(profile({ resolution: "720p" }), analysis({ videoCodec: "h264", height: 1080 }))).toBe(false);
    expect(shouldSkip(profile({ videoCodec: "hevc", resolution: "source", rateControl: "bitrate", videoBitrateKbps: 8000 }), analysis({ bitrate: 7_000_000 }))).toBe(true);
    expect(normalizeVideoCodec("h265")).toBe("hevc");
  });

  it("rejects invalid rate-control values", () => {
    expect(() => validateTranscodeProfile({ ...profile(), rateControl: "bitrate", videoBitrateKbps: 0 } as never)).toThrow(/bitrate/i);
    expect(() => validateTranscodeProfile({ ...profile(), videoCodec: "av1", quality: 64 } as never)).toThrow(/quality/i);
    expect(validateTranscodeProfile({ ...profile(), audioMode: "opus", audioBitrateKbps: null } as never).audioBitrateKbps).toBe(128);
  });
});

describe("transcode staging", () => {
  it.skipIf(process.platform === "win32")("transcodes a file, copies sidecars and cleans the mirror", async () => {
    const { mkdtempSync, mkdirSync, writeFileSync, chmodSync, existsSync, rmSync } = await import("node:fs");
    const { tmpdir } = await import("node:os");
    const { join } = await import("node:path");
    const { TranscodeService } = await import("../src/transcode/service.js");

    const root = mkdtempSync(join(tmpdir(), "whydah-transcode-"));
    const download = join(root, "Show");
    mkdirSync(download, { recursive: true });
    writeFileSync(join(download, "Show.S01E01.mkv"), "not-a-real-video");
    writeFileSync(join(download, "Show.S01E01.srt"), "1\n00:00:00,000 --> 00:00:01,000\nHi\n");
    const fake = join(root, "fake-ffmpeg");
    writeFileSync(fake, [
      "#!/bin/sh",
      'if [ "$1" = "-hide_banner" ] && [ "$2" = "-encoders" ]; then echo " V....D libx264  H.264"; exit 0; fi',
      'if [ "$FAKE_FFMPEG_FAIL" = "1" ]; then exit 1; fi',
      'in=""; out=""; prev=""',
      'for a in "$@"; do if [ "$prev" = "-i" ]; then in="$a"; fi; out="$a"; prev="$a"; done',
      'cp "$in" "$out"',
      'echo out_time_us=1000000',
      'echo progress=end',
      "exit 0",
    ].join("\n"));
    chmodSync(fake, 0o755);

    const service = new TranscodeService({
      db: {} as never,
      logger: { warn: () => undefined, info: () => undefined } as never,
      ffmpegPath: fake,
      analyzer: {
        analyze: async () => analysis({ videoCodec: "hevc", height: 2160, durationMs: 1000 }),
      },
    });
    const controller = new AbortController();
    const prepared = await service.prepareForImport({
      rootPath: download,
      profile: profile(),
      videoExtensions: [".mkv"],
      signal: controller.signal,
      jobId: "test-job",
      logger: { warn: () => undefined, info: () => undefined } as never,
      onProgress: () => undefined,
    });
    expect(prepared.summary.transcoded).toBe(1);
    expect(prepared.outputPath).toBeTruthy();
    expect(existsSync(join(prepared.outputPath!, "Show.S01E01.mkv"))).toBe(true);
    expect(existsSync(join(prepared.outputPath!, "Show.S01E01.srt"))).toBe(true);
    expect(existsSync(join(download, "Show.S01E01.mkv"))).toBe(true);
    await prepared.cleanup();
    expect(existsSync(prepared.outputPath!)).toBe(false);

    process.env.FAKE_FFMPEG_FAIL = "1";
    const failed = await service.prepareForImport({
      rootPath: download,
      profile: profile(),
      videoExtensions: [".mkv"],
      signal: controller.signal,
      jobId: "test-job-failed",
      logger: { warn: () => undefined, info: () => undefined } as never,
    });
    delete process.env.FAKE_FFMPEG_FAIL;
    expect(failed.summary.transcoded).toBe(0);
    expect(failed.summary.failed).toBe(1);
    expect(failed.outputPath).toBeNull();
    rmSync(root, { recursive: true, force: true });
  });

  it.skipIf(process.platform === "win32")("re-encodes an existing library file in place and records it", async () => {
    const { mkdtempSync, writeFileSync, chmodSync, existsSync, rmSync } = await import("node:fs");
    const { tmpdir } = await import("node:os");
    const { join } = await import("node:path");
    const { TranscodeService } = await import("../src/transcode/service.js");
    const root = mkdtempSync(join(tmpdir(), "whydah-transcode-existing-"));
    const movie = join(root, "Film.mp4");
    writeFileSync(movie, "source-video");
    writeFileSync(join(root, "Film.en.srt"), "subtitle");
    const fake = join(root, "fake-ffmpeg");
    writeFileSync(fake, [
      "#!/bin/sh",
      'if [ "$1" = "-hide_banner" ] && [ "$2" = "-encoders" ]; then echo " V....D libx264  H.264"; exit 0; fi',
      'in=""; out=""; prev=""',
      'for a in "$@"; do if [ "$prev" = "-i" ]; then in="$a"; fi; out="$a"; prev="$a"; done',
      'cp "$in" "$out"',
      'echo out_time_us=1000000',
      'echo progress=end',
      "exit 0",
    ].join("\n"));
    chmodSync(fake, 0o755);
    const runs: { sql: string; params: unknown[] }[] = [];
    const service = new TranscodeService({
      db: {
        raw: {
          transaction: async (fn: () => Promise<void>) => fn(),
          run: async (sql: string, params: unknown[]) => { runs.push({ sql, params }); },
        },
      } as never,
      logger: { warn: () => undefined, info: () => undefined } as never,
      ffmpegPath: fake,
      analyzer: { analyze: async () => analysis({ videoCodec: "hevc", height: 2160, durationMs: 1000 }) },
    });
    const result = await service.transcodeExistingFiles({
      files: [{
        id: "file1",
        path: movie,
        parsedRelease: JSON.stringify({
          title: "Film", cleanTitle: "Film", mediaType: "movie", episodes: [], absoluteEpisodes: [],
          isSeasonPack: false, isBatch: false, isCompleteSeries: false, resolution: 2160, source: "bluray",
          videoCodec: "x265", audioCodec: "dts", hdr: "hdr10", isRemux: false, isProper: false, isRepack: false,
          isReal: false, isDualAudio: false, isMultiAudio: false, audioLanguages: [], subtitleLanguages: [],
        }),
      }],
      profile: profile(),
      signal: new AbortController().signal,
      jobId: "job1",
    });
    expect(result.transcoded).toBe(1);
    expect(result.failed).toBe(0);
    const target = join(root, "Film.mkv");
    expect(existsSync(target)).toBe(true);
    expect(existsSync(movie)).toBe(false);
    expect(existsSync(join(root, "Film.en.srt"))).toBe(true);
    expect(runs.some((run) => run.sql.includes("UPDATE media_files") && run.params.includes(target))).toBe(true);
    expect(runs.some((run) => run.sql.includes("file_history"))).toBe(true);
    rmSync(root, { recursive: true, force: true });
  });
});

describe("existing-file transcode targets", () => {
  it("keeps MKV paths and converts other containers to MKV", () => {
    expect(transcodeTargetPath("/movies/Film.mkv")).toBe("/movies/Film.mkv");
    expect(transcodeTargetPath("/movies/Film.MKV")).toBe("/movies/Film.MKV");
    expect(transcodeTargetPath("/movies/Film.mp4")).toBe("/movies/Film.mkv");
    expect(transcodeTargetPath("/tv/Show S01E01.avi")).toBe("/tv/Show S01E01.mkv");
  });

  it("handles extensionless names without collapsing the base", () => {
    expect(transcodeTargetPath("/movies/Film")).toBe("/movies/Film.mkv");
  });
});

describe("existing-file scope matching", () => {
  function row(overrides: Partial<Parameters<typeof fileMatchesTranscodeScope>[0]> = {}) {
    return {
      id: "f1",
      path: "/tv/Show/Season 2/Show - S02E03.mkv",
      parsed_release: null,
      parsed_season: 2,
      parsed_episode: 3,
      ep_season: 2,
      ep_episode: 3,
      ...overrides,
    };
  }

  it("selects the whole item regardless of episode fields", () => {
    expect(fileMatchesTranscodeScope(row(), "item", undefined, undefined)).toBe(true);
  });

  it("matches a season and an episode from linked episode numbers", () => {
    expect(fileMatchesTranscodeScope(row(), "season", 2, undefined)).toBe(true);
    expect(fileMatchesTranscodeScope(row(), "season", 1, undefined)).toBe(false);
    expect(fileMatchesTranscodeScope(row(), "episode", 2, 3)).toBe(true);
    expect(fileMatchesTranscodeScope(row(), "episode", 2, 4)).toBe(false);
    expect(fileMatchesTranscodeScope(row(), "episode", 1, 3)).toBe(false);
  });

  it("includes both halves of a multi-episode release", () => {
    const multi = row({
      parsed_release: JSON.stringify({ season: 2, episodes: [3, 4] }),
      parsed_episode: 3,
    });
    expect(fileMatchesTranscodeScope(multi, "episode", 2, 4)).toBe(true);
  });

  it("falls back to the parsed season when no episode is linked", () => {
    const unlinked = row({ ep_season: null, ep_episode: null, parsed_season: 0, parsed_episode: 1 });
    expect(fileMatchesTranscodeScope(unlinked, "season", 0, undefined)).toBe(true);
    expect(fileMatchesTranscodeScope(unlinked, "episode", 0, 1)).toBe(true);
  });

  it("labels item, season, specials and episode scopes", () => {
    expect(transcodeScopeLabel("item", undefined, undefined)).toBe("all files");
    expect(transcodeScopeLabel("season", 2, undefined)).toBe("Season 2");
    expect(transcodeScopeLabel("season", 0, undefined)).toBe("Specials");
    expect(transcodeScopeLabel("episode", 2, 3)).toBe("S02E03");
  });
});
