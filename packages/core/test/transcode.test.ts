import { describe, expect, it } from "vitest";
import type { AnalysisResult, AudioStream, SubtitleStream } from "../src/scan/analyzer.js";
import {
  buildFfmpegArgs,
  chooseEncoder,
  normalizeVideoCodec,
  parseEncoderList,
  shouldSkip,
  validateTranscodeProfile,
  type HardwareProbe,
  type TranscodeProfile,
} from "../src/transcode/service.js";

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
});
