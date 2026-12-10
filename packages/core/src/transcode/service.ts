import { spawn, spawnSync } from "node:child_process";
import { copyFile, link, mkdir, readdir, rename, rm, stat, unlink } from "node:fs/promises";
import { existsSync, readFileSync } from "node:fs";
import { basename, dirname, extname, join, relative, resolve } from "node:path";
import type { Db } from "../db/index.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import { badRequest, notFound } from "../lib/errors.js";
import type { AnalysisResult } from "../scan/analyzer.js";
import { collectVideoFiles } from "../import/video-files.js";
import { discoverSidecarFiles } from "../import/extensions.js";
import { resolveQuality } from "../quality/definitions.js";
import type { ParsedRelease, Resolution } from "../release/types.js";

export type TranscodeVideoCodec = "h264" | "hevc" | "av1";
export type TranscodeResolution = "source" | "2160p" | "1440p" | "1080p" | "720p" | "480p";
export type TranscodeRateControl = "bitrate" | "quality";
export type TranscodePreset = "fast" | "medium" | "slow";
export type TranscodeAudioMode = "copy" | "aac" | "opus";
export type TranscodeHardware = "auto" | "cpu" | "nvenc" | "qsv" | "vaapi";

export interface TranscodeProfile {
  id: string;
  name: string;
  videoCodec: TranscodeVideoCodec;
  resolution: TranscodeResolution;
  rateControl: TranscodeRateControl;
  videoBitrateKbps: number | null;
  quality: number | null;
  preset: TranscodePreset;
  audioMode: TranscodeAudioMode;
  audioBitrateKbps: number | null;
  hardware: TranscodeHardware;
  assignedCount?: number;
}

export interface TranscodeProfileInput {
  id?: string;
  name: string;
  videoCodec: TranscodeVideoCodec;
  resolution: TranscodeResolution;
  rateControl: TranscodeRateControl;
  videoBitrateKbps?: number | null;
  quality?: number | null;
  preset: TranscodePreset;
  audioMode: TranscodeAudioMode;
  audioBitrateKbps?: number | null;
  hardware: TranscodeHardware;
}

export interface EncoderChoice {
  encoder: string;
  hardware: "cpu" | "nvenc" | "qsv" | "vaapi";
  warning?: string;
}

export interface HardwareProbe {
  encoders: Set<string>;
  nvidia: boolean;
  dri: boolean;
  intel: boolean;
  amd: boolean;
}

export interface TranscodeSummary {
  transcoded: number;
  skipped: number;
  failed: number;
  warnings: string[];
}

export interface PrepareResult {
  /** Temp directory to import from, or null when the original path should be used. */
  outputPath: string | null;
  summary: TranscodeSummary;
  cleanup: () => Promise<void>;
}

export interface PrepareOptions {
  rootPath: string;
  profile: TranscodeProfile;
  videoExtensions: string[];
  signal: AbortSignal;
  jobId: string;
  logger: Logger;
  onProgress?: (percent: number) => void;
}

export interface ExistingTranscodeFile {
  id: string;
  path: string;
  parsedRelease: string | null;
}

export interface ExistingTranscodeOutcome {
  id: string;
  path: string;
  newPath: string | null;
  status: "transcoded" | "skipped" | "failed";
  warning?: string;
  sizeBefore: number;
  sizeAfter: number | null;
}

export interface ExistingTranscodeResult extends TranscodeSummary {
  files: ExistingTranscodeOutcome[];
}

/** Library files are re-encoded to MKV; an existing .mkv keeps its path. */
export function transcodeTargetPath(sourcePath: string): string {
  const ext = extname(sourcePath);
  if (!ext) return `${sourcePath}.mkv`;
  return ext.toLowerCase() === ".mkv" ? sourcePath : `${sourcePath.slice(0, -ext.length)}.mkv`;
}

const CODECS: TranscodeVideoCodec[] = ["h264", "hevc", "av1"];
const RESOLUTIONS: TranscodeResolution[] = ["source", "2160p", "1440p", "1080p", "720p", "480p"];
const PRESETS: TranscodePreset[] = ["fast", "medium", "slow"];
const AUDIO_MODES: TranscodeAudioMode[] = ["copy", "aac", "opus"];
const HARDWARE: TranscodeHardware[] = ["auto", "cpu", "nvenc", "qsv", "vaapi"];

const TARGET_HEIGHT: Record<Exclude<TranscodeResolution, "source">, number> = {
  "2160p": 2160,
  "1440p": 1440,
  "1080p": 1080,
  "720p": 720,
  "480p": 480,
};

function qualityLimit(codec: TranscodeVideoCodec): number {
  return codec === "av1" ? 63 : 51;
}

function mapProfile(row: Record<string, unknown>): TranscodeProfile {
  return {
    id: String(row.id),
    name: String(row.name),
    videoCodec: row.video_codec as TranscodeVideoCodec,
    resolution: row.resolution as TranscodeResolution,
    rateControl: row.rate_control as TranscodeRateControl,
    videoBitrateKbps: row.video_bitrate_kbps == null ? null : Number(row.video_bitrate_kbps),
    quality: row.quality == null ? null : Number(row.quality),
    preset: row.preset as TranscodePreset,
    audioMode: row.audio_mode as TranscodeAudioMode,
    audioBitrateKbps: row.audio_bitrate_kbps == null ? null : Number(row.audio_bitrate_kbps),
    hardware: row.hardware as TranscodeHardware,
    ...(row.assigned_count === undefined ? {} : { assignedCount: Number(row.assigned_count) }),
  };
}

export function validateTranscodeProfile(input: TranscodeProfileInput): TranscodeProfileInput {
  const name = input.name?.trim();
  if (!name) throw badRequest("Transcode profile name is required");
  if (name.length > 80) throw badRequest("Transcode profile name must be 80 characters or fewer");
  if (!CODECS.includes(input.videoCodec)) throw badRequest("Unknown transcode video codec");
  if (!RESOLUTIONS.includes(input.resolution)) throw badRequest("Unknown transcode resolution");
  if (!PRESETS.includes(input.preset)) throw badRequest("Unknown transcode preset");
  if (!AUDIO_MODES.includes(input.audioMode)) throw badRequest("Unknown transcode audio mode");
  if (!HARDWARE.includes(input.hardware)) throw badRequest("Unknown transcode hardware mode");

  let videoBitrateKbps: number | null = null;
  let quality: number | null = null;
  if (input.rateControl === "bitrate") {
    if (!Number.isInteger(input.videoBitrateKbps) || input.videoBitrateKbps == null || input.videoBitrateKbps < 100 || input.videoBitrateKbps > 200_000) {
      throw badRequest("Video bitrate must be between 100 and 200000 kbps");
    }
    videoBitrateKbps = input.videoBitrateKbps;
  } else if (input.rateControl === "quality") {
    const max = qualityLimit(input.videoCodec);
    if (!Number.isInteger(input.quality) || input.quality == null || input.quality < 0 || input.quality > max) {
      throw badRequest(`Quality must be between 0 and ${max} for ${input.videoCodec}`);
    }
    quality = input.quality;
  } else {
    throw badRequest("Unknown transcode rate control");
  }

  let audioBitrateKbps: number | null = null;
  if (input.audioMode !== "copy") {
    if (input.audioBitrateKbps != null && (!Number.isInteger(input.audioBitrateKbps) || input.audioBitrateKbps < 32 || input.audioBitrateKbps > 512)) {
      throw badRequest("Audio bitrate must be between 32 and 512 kbps");
    }
    audioBitrateKbps = input.audioBitrateKbps ?? (input.audioMode === "opus" ? 128 : 192);
  }

  return {
    ...input,
    name,
    rateControl: input.rateControl,
    videoBitrateKbps,
    quality,
    audioBitrateKbps,
  };
}

export function parseEncoderList(output: string): Set<string> {
  const found = new Set<string>();
  for (const line of output.split(/\r?\n/)) {
    const match = /^\s*[VASD.]{6}\s+(\S+)/.exec(line);
    if (match) found.add(match[1]!);
  }
  return found;
}

function readVendor(render: string): string | null {
  try {
    return readFileSync(`/sys/class/drm/${render}/device/vendor`, "utf8").trim().toLowerCase();
  } catch {
    return null;
  }
}

export function detectHardware(ffmpegPath: string): HardwareProbe {
  const result = spawnSync(ffmpegPath, ["-hide_banner", "-encoders"], { encoding: "utf8", timeout: 15_000, windowsHide: true });
  const encoders = parseEncoderList(`${result.stdout ?? ""}\n${result.stderr ?? ""}`);
  const render = ["renderD128", "card0"].find((entry) => existsSync(`/dev/dri/${entry}`));
  const vendor = render ? readVendor(render) : null;
  return {
    encoders,
    nvidia: existsSync("/dev/nvidia0"),
    dri: !!render,
    intel: vendor === "0x8086",
    amd: vendor === "0x1002",
  };
}

function cpuEncoder(codec: TranscodeVideoCodec, available: Set<string>): string | null {
  if (codec === "h264") return "libx264";
  if (codec === "hevc") return "libx265";
  if (available.has("libsvtav1")) return "libsvtav1";
  if (available.has("libaom-av1")) return "libaom-av1";
  return null;
}

function hardwareEncoder(codec: TranscodeVideoCodec, hardware: "nvenc" | "qsv" | "vaapi"): string {
  return `${codec}_${hardware}`;
}

/** Picks the best available encoder for a profile and hardware probe. */
export function chooseEncoder(profile: TranscodeProfile, probe: HardwareProbe): EncoderChoice | null {
  const hardwareAvailable = (hardware: "nvenc" | "qsv" | "vaapi"): boolean => {
    if (!probe.encoders.has(hardwareEncoder(profile.videoCodec, hardware))) return false;
    if (hardware === "nvenc") return probe.nvidia;
    if (hardware === "qsv") return probe.dri && probe.intel;
    return probe.dri && (probe.intel || probe.amd);
  };
  const cpu = (warning?: string): EncoderChoice | null => {
    const encoder = cpuEncoder(profile.videoCodec, probe.encoders);
    return encoder ? { encoder, hardware: "cpu", ...(warning ? { warning } : {}) } : null;
  };

  if (profile.hardware === "cpu") return cpu();
  if (profile.hardware === "auto") {
    if (hardwareAvailable("nvenc")) return { encoder: hardwareEncoder(profile.videoCodec, "nvenc"), hardware: "nvenc" };
    if (hardwareAvailable("qsv")) return { encoder: hardwareEncoder(profile.videoCodec, "qsv"), hardware: "qsv" };
    if (hardwareAvailable("vaapi")) return { encoder: hardwareEncoder(profile.videoCodec, "vaapi"), hardware: "vaapi" };
    return cpu("No supported hardware encoder was found; using CPU.");
  }
  if (hardwareAvailable(profile.hardware)) {
    return { encoder: hardwareEncoder(profile.videoCodec, profile.hardware), hardware: profile.hardware };
  }
  return cpu(`${profile.hardware.toUpperCase()} is unavailable; using CPU.`);
}

export function normalizeVideoCodec(value: string | null | undefined): TranscodeVideoCodec | null {
  if (!value) return null;
  if (value === "h264" || value === "avc") return "h264";
  if (value === "hevc" || value === "h265") return "hevc";
  if (value === "av1") return "av1";
  return null;
}

/** True when the source already meets the profile's codec/resolution/bitrate target. */
export function shouldSkip(profile: TranscodeProfile, analysis: AnalysisResult): boolean {
  if (normalizeVideoCodec(analysis.videoCodec) !== profile.videoCodec) return false;
  const targetHeight = profile.resolution === "source" ? null : TARGET_HEIGHT[profile.resolution];
  if (targetHeight && (analysis.height ?? 0) > targetHeight) return false;
  if (profile.rateControl === "bitrate") {
    if (!analysis.bitrate || !profile.videoBitrateKbps) return false;
    return analysis.bitrate <= profile.videoBitrateKbps * 1000 * 1.05;
  }
  // Quality profiles are an explicit request to re-encode, even when the
  // source already has the target codec/resolution.
  return false;
}

function bitrateArgs(kbps: number): string[] {
  return ["-b:v", `${kbps}k`, "-maxrate", `${Math.round(kbps * 1.5)}k`, "-bufsize", `${kbps * 2}k`];
}

function nvencPreset(preset: TranscodePreset): string {
  return preset === "fast" ? "p2" : preset === "slow" ? "p6" : "p4";
}

function svtPreset(preset: TranscodePreset): string {
  return preset === "fast" ? "10" : preset === "slow" ? "5" : "7";
}

function aomCpuUsed(preset: TranscodePreset): string {
  return preset === "fast" ? "8" : preset === "slow" ? "4" : "6";
}

export interface BuildArgsInput {
  profile: TranscodeProfile;
  inputPath: string;
  outputPath: string;
  analysis: AnalysisResult;
  choice: EncoderChoice;
}

export function buildFfmpegArgs(input: BuildArgsInput): string[] {
  const { profile, inputPath, outputPath, analysis, choice } = input;
  const args = [
    "-hide_banner", "-loglevel", "error", "-progress", "pipe:1", "-nostats", "-y",
    "-i", inputPath,
    "-map", "0:v:0", "-map", "0:a?", "-map", "0:s?", "-map", "0:t?",
    "-map_metadata", "0", "-map_chapters", "0",
  ];

  const targetHeight = profile.resolution === "source" ? null : TARGET_HEIGHT[profile.resolution];
  const scale = targetHeight && (analysis.height ?? 0) > targetHeight ? `scale=-2:${targetHeight}` : null;
  if (choice.hardware === "vaapi") {
    const filters = [scale, "format=nv12", "hwupload"].filter(Boolean).join(",");
    args.push("-vaapi_device", "/dev/dri/renderD128", "-vf", filters);
  } else if (scale) {
    args.push("-vf", scale);
  }
  args.push("-c:v", choice.encoder);

  if (choice.hardware === "nvenc") args.push("-preset", nvencPreset(profile.preset));
  if (choice.hardware === "qsv") args.push("-preset", profile.preset);
  if (choice.hardware === "cpu") {
    if (choice.encoder === "libx264" || choice.encoder === "libx265") args.push("-preset", profile.preset);
    else if (choice.encoder === "libsvtav1") args.push("-preset", svtPreset(profile.preset));
    else if (choice.encoder === "libaom-av1") args.push("-cpu-used", aomCpuUsed(profile.preset), "-row-mt", "1");
  }

  if (profile.rateControl === "bitrate") {
    if (choice.hardware === "nvenc") args.push("-rc", "vbr");
    if (choice.hardware === "vaapi") args.push("-rc_mode", "VBR");
    args.push(...bitrateArgs(profile.videoBitrateKbps ?? 6000));
  } else if (choice.hardware === "nvenc") {
    args.push("-rc", "vbr", "-cq", String(profile.quality ?? 23), "-b:v", "0");
  } else if (choice.hardware === "qsv") {
    args.push("-global_quality", String(profile.quality ?? 23));
  } else if (choice.hardware === "vaapi") {
    args.push("-qp", String(profile.quality ?? 23));
  } else {
    args.push("-crf", String(profile.quality ?? 23));
  }

  if (profile.audioMode === "copy") args.push("-c:a", "copy");
  else args.push("-c:a", profile.audioMode === "opus" ? "libopus" : "aac", "-b:a", `${profile.audioBitrateKbps ?? 192}k`);

  args.push("-c:s", "copy", "-c:t", "copy", "-max_muxing_queue_size", "4096", "-f", "matroska", outputPath);
  return args;
}

function progressPercent(line: string, durationMs: number | null): number | null {
  const match = /^out_time_us=(\d+)/.exec(line.trim());
  if (!match || !durationMs || durationMs <= 0) return null;
  return Math.max(0, Math.min(99, (Number(match[1]) / 1000 / durationMs) * 100));
}

function runFfmpeg(
  bin: string,
  args: string[],
  opts: { durationMs: number | null; signal: AbortSignal; onProgress: (percent: number) => void },
): Promise<void> {
  return new Promise((resolvePromise, reject) => {
    if (opts.signal.aborted) return reject(opts.signal.reason ?? new Error("cancelled"));
    const child = spawn(bin, args, { stdio: ["ignore", "pipe", "pipe"], windowsHide: true });
    let stderr = "";
    let stdout = "";
    const onAbort = () => child.kill("SIGKILL");
    opts.signal.addEventListener("abort", onAbort, { once: true });
    child.stdout?.on("data", (chunk: Buffer) => {
      stdout += chunk.toString();
      const lines = stdout.split(/\r?\n/);
      stdout = lines.pop() ?? "";
      for (const line of lines) {
        const percent = progressPercent(line, opts.durationMs);
        if (percent !== null) opts.onProgress(percent);
      }
    });
    child.stderr?.on("data", (chunk: Buffer) => {
      stderr = `${stderr}${chunk.toString()}`.slice(-8_000);
    });
    child.on("error", (err) => {
      opts.signal.removeEventListener("abort", onAbort);
      reject(err);
    });
    child.on("close", (code) => {
      opts.signal.removeEventListener("abort", onAbort);
      if (opts.signal.aborted) return reject(opts.signal.reason ?? new Error("cancelled"));
      if (code === 0) return resolvePromise();
      reject(new Error(stderr.trim().split(/\r?\n/).slice(-3).join(" ") || `ffmpeg exited with code ${code}`));
    });
  });
}

function safeRelative(root: string, file: string): string {
  const rel = relative(root, file);
  if (!rel || rel.startsWith("..") || resolve(root, rel) !== resolve(file)) return basename(file);
  return rel;
}

async function cleanupStaleTranscodeDirs(parent: string): Promise<void> {
  const root = join(parent, ".whydah-transcode");
  const entries = await readdir(root, { withFileTypes: true }).catch(() => []);
  const cutoff = Date.now() - 24 * 60 * 60 * 1000;
  for (const entry of entries) {
    if (!entry.isDirectory()) continue;
    const full = join(root, entry.name);
    const info = await stat(full).catch(() => null);
    if (info && info.mtimeMs < cutoff) await rm(full, { recursive: true, force: true }).catch(() => undefined);
  }
}

async function linkOrCopy(source: string, destination: string): Promise<void> {
  await mkdir(dirname(destination), { recursive: true });
  try {
    await link(source, destination);
  } catch {
    await copyFile(source, destination);
  }
}

export class TranscodeService {
  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      analyzer: { analyze(path: string, opts?: { timeoutMs?: number }): Promise<AnalysisResult> };
      ffmpegPath?: string;
    },
  ) {}

  private get ffmpeg(): string {
    return this.deps.ffmpegPath ?? process.env.WHYDAH_FFMPEG_PATH ?? "ffmpeg";
  }

  async list(): Promise<TranscodeProfile[]> {
    const rows = await this.deps.db.raw.all<Record<string, unknown>>(
      `SELECT tp.*, (SELECT COUNT(*) FROM library_items li WHERE li.transcode_profile_id = tp.id) AS assigned_count
       FROM transcode_profiles tp ORDER BY tp.name`,
    );
    return rows.map(mapProfile);
  }

  async get(id: string): Promise<TranscodeProfile | null> {
    const row = await this.deps.db.raw.get<Record<string, unknown>>(
      `SELECT tp.*, (SELECT COUNT(*) FROM library_items li WHERE li.transcode_profile_id = tp.id) AS assigned_count
       FROM transcode_profiles tp WHERE tp.id = ?`,
      [id],
    );
    return row ? mapProfile(row) : null;
  }

  async save(input: TranscodeProfileInput): Promise<TranscodeProfile> {
    const value = validateTranscodeProfile(input);
    const id = value.id ?? ulid();
    const now = Date.now();
    await this.deps.db.raw.run(
      `INSERT INTO transcode_profiles
        (id, name, video_codec, resolution, rate_control, video_bitrate_kbps, quality, preset, audio_mode, audio_bitrate_kbps, hardware, created_at, updated_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, video_codec = excluded.video_codec, resolution = excluded.resolution,
         rate_control = excluded.rate_control, video_bitrate_kbps = excluded.video_bitrate_kbps, quality = excluded.quality,
         preset = excluded.preset, audio_mode = excluded.audio_mode, audio_bitrate_kbps = excluded.audio_bitrate_kbps,
         hardware = excluded.hardware, updated_at = excluded.updated_at`,
      [
        id, value.name, value.videoCodec, value.resolution, value.rateControl, value.videoBitrateKbps, value.quality,
        value.preset, value.audioMode, value.audioBitrateKbps, value.hardware, now, now,
      ],
    );
    return (await this.get(id))!;
  }

  async delete(id: string): Promise<void> {
    const profile = await this.get(id);
    if (!profile) throw notFound("Transcode profile");
    const used = await this.deps.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM library_items WHERE transcode_profile_id = ?`, [id]);
    if ((used?.n ?? 0) > 0) throw badRequest(`Profile is assigned to ${used!.n} item(s)`);
    await this.deps.db.raw.run(`DELETE FROM transcode_profiles WHERE id = ?`, [id]);
  }

  async profileForItem(itemId: string): Promise<TranscodeProfile | null> {
    const row = await this.deps.db.raw.get<Record<string, unknown>>(
      `SELECT tp.* FROM library_items li JOIN transcode_profiles tp ON tp.id = li.transcode_profile_id WHERE li.id = ?`,
      [itemId],
    );
    return row ? mapProfile(row) : null;
  }

  async prepareForImport(options: PrepareOptions): Promise<PrepareResult> {
    const rootInfo = await stat(options.rootPath);
    const tempParent = dirname(options.rootPath);
    const relBase = rootInfo.isDirectory() ? options.rootPath : tempParent;
    await cleanupStaleTranscodeDirs(tempParent);
    const tempDir = join(tempParent, ".whydah-transcode", options.jobId);
    await rm(tempDir, { recursive: true, force: true });
    await mkdir(tempDir, { recursive: true });

    const summary: TranscodeSummary = { transcoded: 0, skipped: 0, failed: 0, warnings: [] };
    const cleanup = async () => {
      await rm(tempDir, { recursive: true, force: true }).catch(() => undefined);
    };
    const files = await collectVideoFiles(options.rootPath, options.videoExtensions);
    if (files.length === 0) {
      await cleanup();
      return { outputPath: null, summary, cleanup };
    }

    const probe = detectHardware(this.ffmpeg);
    let completed = 0;
    try {
      for (const file of files) {
        if (options.signal.aborted) throw options.signal.reason ?? new Error("cancelled");
        const rel = safeRelative(relBase, file);
        const ext = extname(file);
        const originalOutput = join(tempDir, rel);
        const transcodedOutput = join(tempDir, rel.slice(0, rel.length - ext.length) + ".mkv");
        let analysis: AnalysisResult | null = null;
        try {
          analysis = await this.deps.analyzer.analyze(file, { timeoutMs: 120_000 });
        } catch (err) {
          summary.failed += 1;
          summary.warnings.push(`${basename(file)}: could not probe (${(err as Error).message})`);
        }

        if (analysis && shouldSkip(options.profile, analysis)) {
          summary.skipped += 1;
          await linkOrCopy(file, originalOutput);
        } else if (analysis) {
          const choice = chooseEncoder(options.profile, probe);
          if (!choice) {
            summary.failed += 1;
            summary.warnings.push(`${basename(file)}: no ${options.profile.videoCodec} encoder is available`);
            await linkOrCopy(file, originalOutput);
          } else {
            if (choice.warning) summary.warnings.push(choice.warning);
            const args = buildFfmpegArgs({ profile: options.profile, inputPath: file, outputPath: `${transcodedOutput}.part`, analysis, choice });
            try {
              await runFfmpeg(this.ffmpeg, args, {
                durationMs: analysis.durationMs,
                signal: options.signal,
                onProgress: (percent) => options.onProgress?.(((completed + percent / 100) / files.length) * 100),
              });
              await rename(`${transcodedOutput}.part`, transcodedOutput);
              summary.transcoded += 1;
            } catch (err) {
              await rm(`${transcodedOutput}.part`, { force: true }).catch(() => undefined);
              if (options.signal.aborted) throw err;
              if (choice.hardware !== "cpu") {
                const cpuChoice = chooseEncoder({ ...options.profile, hardware: "cpu" }, probe);
                if (cpuChoice) {
                  summary.warnings.push(`${basename(file)}: ${choice.hardware} failed; retrying on CPU`);
                  try {
                    const cpuArgs = buildFfmpegArgs({ profile: options.profile, inputPath: file, outputPath: `${transcodedOutput}.part`, analysis, choice: cpuChoice });
                    await runFfmpeg(this.ffmpeg, cpuArgs, {
                      durationMs: analysis.durationMs,
                      signal: options.signal,
                      onProgress: (percent) => options.onProgress?.(((completed + percent / 100) / files.length) * 100),
                    });
                    await rename(`${transcodedOutput}.part`, transcodedOutput);
                    summary.transcoded += 1;
                  } catch (retryError) {
                    await rm(`${transcodedOutput}.part`, { force: true }).catch(() => undefined);
                    if (options.signal.aborted) throw retryError;
                    summary.failed += 1;
                    summary.warnings.push(`${basename(file)}: ${(retryError as Error).message}`);
                    await linkOrCopy(file, originalOutput);
                  }
                } else {
                  summary.failed += 1;
                  summary.warnings.push(`${basename(file)}: ${(err as Error).message}`);
                  await linkOrCopy(file, originalOutput);
                }
              } else {
                summary.failed += 1;
                summary.warnings.push(`${basename(file)}: ${(err as Error).message}`);
                await linkOrCopy(file, originalOutput);
              }
            }
          }
        } else {
          await linkOrCopy(file, originalOutput);
        }

        for (const sidecar of await discoverSidecarFiles(file)) {
          const sidecarRel = safeRelative(relBase, sidecar);
          const target = join(tempDir, sidecarRel);
          await mkdir(dirname(target), { recursive: true });
          await copyFile(sidecar, target).catch(() => undefined);
        }

        completed += 1;
        options.onProgress?.((completed / files.length) * 100);
      }
    } catch (err) {
      await cleanup();
      throw err;
    }

    if (summary.transcoded === 0) {
      await cleanup();
      return { outputPath: null, summary, cleanup };
    }
    if (summary.failed > 0) {
      this.deps.logger.warn({ summary, profile: options.profile.name }, "some files were imported without transcoding");
    }
    return { outputPath: tempDir, summary, cleanup };
  }

  /**
   * Re-encodes existing library files in place. The original is replaced only
   * after its transcode succeeds; failures leave it untouched. A hardlinked
   * library file is replaced at the library path, so the download/seeding
   * original keeps its own inode.
   */
  async transcodeExistingFiles(options: {
    files: ExistingTranscodeFile[];
    profile: TranscodeProfile;
    signal: AbortSignal;
    jobId: string;
    onProgress?: (percent: number) => void;
  }): Promise<ExistingTranscodeResult> {
    const summary: ExistingTranscodeResult = { transcoded: 0, skipped: 0, failed: 0, warnings: [], files: [] };
    if (options.files.length === 0) return summary;
    const probe = detectHardware(this.ffmpeg);
    const total = options.files.length;
    let completed = 0;
    const reportProgress = (fraction = 0) => options.onProgress?.(((completed + fraction) / total) * 100);
    const fail = (record: ExistingTranscodeFile, sizeBefore: number, warning: string) => {
      summary.failed += 1;
      summary.warnings.push(warning);
      summary.files.push({ id: record.id, path: record.path, newPath: null, status: "failed", warning, sizeBefore, sizeAfter: null });
    };

    for (const record of options.files) {
      if (options.signal.aborted) throw options.signal.reason ?? new Error("cancelled");
      const before = await stat(record.path).catch(() => null);
      if (!before || !before.isFile()) {
        fail(record, 0, `${basename(record.path)}: file not found`);
        completed += 1;
        reportProgress();
        continue;
      }
      const analysis = await this.deps.analyzer
        .analyze(record.path, { timeoutMs: 120_000 })
        .catch((err: Error) => {
          fail(record, before.size, `${basename(record.path)}: could not probe (${err.message})`);
          return null;
        });
      if (!analysis) {
        completed += 1;
        reportProgress();
        continue;
      }
      if (shouldSkip(options.profile, analysis)) {
        summary.skipped += 1;
        summary.files.push({ id: record.id, path: record.path, newPath: record.path, status: "skipped", sizeBefore: before.size, sizeAfter: before.size });
        completed += 1;
        reportProgress();
        continue;
      }
      const target = transcodeTargetPath(record.path);
      if (target !== record.path && existsSync(target)) {
        fail(record, before.size, `${basename(record.path)}: target already exists (${basename(target)})`);
        completed += 1;
        reportProgress();
        continue;
      }
      const choice = chooseEncoder(options.profile, probe);
      if (!choice) {
        fail(record, before.size, `${basename(record.path)}: no ${options.profile.videoCodec} encoder is available`);
        completed += 1;
        reportProgress();
        continue;
      }
      if (choice.warning) summary.warnings.push(choice.warning);

      const temp = `${target}.whydah-transcode-${options.jobId}.part`;
      await rm(temp, { force: true }).catch(() => undefined);
      let failure: string | null = null;
      try {
        await runFfmpeg(
          this.ffmpeg,
          buildFfmpegArgs({ profile: options.profile, inputPath: record.path, outputPath: temp, analysis, choice }),
          { durationMs: analysis.durationMs, signal: options.signal, onProgress: (percent) => reportProgress(percent / 100) },
        );
      } catch (err) {
        if (options.signal.aborted) {
          await rm(temp, { force: true }).catch(() => undefined);
          throw err;
        }
        if (choice.hardware !== "cpu") {
          await rm(temp, { force: true }).catch(() => undefined);
          const cpuChoice = chooseEncoder({ ...options.profile, hardware: "cpu" }, probe);
          if (cpuChoice) {
            summary.warnings.push(`${basename(record.path)}: ${choice.hardware} failed; retrying on CPU`);
            try {
              await runFfmpeg(
                this.ffmpeg,
                buildFfmpegArgs({ profile: options.profile, inputPath: record.path, outputPath: temp, analysis, choice: cpuChoice }),
                { durationMs: analysis.durationMs, signal: options.signal, onProgress: (percent) => reportProgress(percent / 100) },
              );
            } catch (retryError) {
              if (options.signal.aborted) {
                await rm(temp, { force: true }).catch(() => undefined);
                throw retryError;
              }
              failure = (retryError as Error).message;
            }
          } else {
            failure = (err as Error).message;
          }
        } else {
          failure = (err as Error).message;
        }
      }
      if (failure) {
        await rm(temp, { force: true }).catch(() => undefined);
        fail(record, before.size, `${basename(record.path)}: ${failure}`);
        completed += 1;
        reportProgress();
        continue;
      }
      if (options.signal.aborted) {
        await rm(temp, { force: true }).catch(() => undefined);
        throw options.signal.reason ?? new Error("cancelled");
      }
      if (target !== record.path && existsSync(target)) {
        await rm(temp, { force: true }).catch(() => undefined);
        fail(record, before.size, `${basename(record.path)}: target appeared during transcode (${basename(target)})`);
        completed += 1;
        reportProgress();
        continue;
      }

      try {
        await rename(temp, target);
      } catch (err) {
        await rm(temp, { force: true }).catch(() => undefined);
        fail(record, before.size, `${basename(record.path)}: could not replace file (${(err as Error).message})`);
        completed += 1;
        reportProgress();
        continue;
      }
      const after = await stat(target).catch(() => null);
      try {
        if (!after) throw new Error("transcoded file is missing");
        await this.recordExistingTranscode(
          record,
          target,
          { size: after.size, mtimeMs: after.mtimeMs, dev: after.dev, ino: after.ino },
          options.profile,
          analysis,
        );
      } catch (err) {
        if (target !== record.path) await rm(target, { force: true }).catch(() => undefined);
        fail(record, before.size, `${basename(record.path)}: ${(err as Error).message}`);
        completed += 1;
        reportProgress();
        continue;
      }
      if (target !== record.path) {
        await unlink(record.path).catch((err) => summary.warnings.push(`${basename(record.path)}: could not remove original (${(err as Error).message})`));
      }
      summary.transcoded += 1;
      summary.files.push({ id: record.id, path: record.path, newPath: target, status: "transcoded", sizeBefore: before.size, sizeAfter: after ? after.size : null });
      completed += 1;
      reportProgress();
    }
    return summary;
  }

  private async recordExistingTranscode(
    record: ExistingTranscodeFile,
    target: string,
    after: { size: number; mtimeMs: number; dev: number; ino: number },
    profile: TranscodeProfile,
    analysis: AnalysisResult,
  ): Promise<void> {
    let parsed: ParsedRelease | null = null;
    if (record.parsedRelease) {
      try {
        parsed = JSON.parse(String(record.parsedRelease)) as ParsedRelease;
      } catch {
        parsed = null;
      }
    }
    if (parsed) {
      parsed.container = "mkv";
      parsed.videoCodec = profile.videoCodec === "h264" ? "x264" : profile.videoCodec === "hevc" ? "x265" : "av1";
      parsed.resolution = (profile.resolution === "source" ? analysis.resolution : Number(profile.resolution.slice(0, -1))) as Resolution;
      if (profile.audioMode !== "copy") parsed.audioCodec = profile.audioMode;
    }
    const quality = parsed ? resolveQuality(parsed) : null;
    const now = Date.now();
    await this.deps.db.raw.transaction(async () => {
      await this.deps.db.raw.run(
        `UPDATE media_files SET path = ?, size = ?, mtime = ?, dev = ?, inode = ?, parsed_release = ?, quality_json = ?, analysis_id = NULL, last_seen_at = ? WHERE id = ?`,
        [
          target,
          after.size,
          Math.floor(after.mtimeMs),
          String(after.dev ?? ""),
          String(after.ino ?? ""),
          parsed ? JSON.stringify(parsed) : null,
          quality ? JSON.stringify({ id: quality.id, name: quality.name, rank: quality.rank }) : null,
          now,
          record.id,
        ],
      );
      await this.deps.db.raw.run(
        `INSERT INTO file_history (id, media_file_id, action, from_path, to_path, reason, at) VALUES (?, ?, 'transcoded', ?, ?, ?, ?)`,
        [ulid(), record.id, record.path, target, `Transcode profile: ${profile.name}`, now],
      );
    });
  }
}
