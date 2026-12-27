import { spawn, type ChildProcess, type SpawnOptions } from "node:child_process";
import type { Readable } from "node:stream";
import { extname } from "node:path";
import type { Logger } from "../lib/logger.js";
import { WhydahError } from "../lib/errors.js";
import type { MusicQualityProfile } from "./profiles.js";
import { MUSIC_PROFILE_KEYS, isLosslessFormat } from "./profiles.js";
import { MusicStreamCache } from "./stream-cache.js";
import {
  CLIENT_PLAYABLE_SUFFIXES,
  buildStreamFfmpegArgs,
  outputCodec,
  streamContentType,
} from "./transcode.js";

/** Runs the configured ffmpeg binary; `options` are standard spawn options. */
const spawnProcess: (command: string, args: string[], options: SpawnOptions) => ChildProcess = spawn;

class Semaphore {
  private active = 0;
  private queue: Array<() => void> = [];

  constructor(private readonly limit: number) {}

  async acquire(timeoutMs: number): Promise<() => void> {
    if (this.active < this.limit) {
      this.active++;
      return () => this.release();
    }
    return new Promise((resolve, reject) => {
      let settled = false;
      const grant = () => {
        if (settled) return;
        settled = true;
        clearTimeout(timer);
        this.active++;
        resolve(() => this.release());
      };
      const timer = setTimeout(() => {
        if (settled) return;
        settled = true;
        const index = this.queue.indexOf(grant);
        if (index >= 0) this.queue.splice(index, 1);
        reject(new WhydahError("music_transcode_busy", "All streaming transcoders are busy. Retry shortly.", { status: 503, details: { retryAfter: 2 } }));
      }, timeoutMs);
      this.queue.push(grant);
    });
  }

  private release(): void {
    this.active = Math.max(0, this.active - 1);
    const next = this.queue.shift();
    if (next) next();
  }
}

export interface StreamSourceInfo {
  fileId: string;
  fileSha256: string;
  absolutePath: string;
  format: string;
  bitrateKbps: number;
  durationMs: number;
}

export interface PlaybackPlan {
  mode: "direct" | "cache-hit" | "live" | "offset-live";
  codec: string;
  bitrateKbps: number;
  contentType: string;
  /** Range-capable file (direct/cache hit). */
  filePath?: string;
  /** Live FFmpeg stdout pipe (no ranges). */
  stream?: Readable;
  rangeSeekable: boolean;
  /** Releases a transcode slot; call when the response stream closes. */
  release?: () => void;
}

export interface StreamRequestOptions {
  format?: string;
  maxBitRate?: number;
  timeOffset?: number;
  compat?: string;
}

export interface StreamPrefs {
  streamingQuality: string;
  cacheLimitMb: number;
}

function qualityTarget(quality: string): { codec: string; bitrate: number } | "direct" {
  switch (quality) {
    case "original":
      return "direct";
    case "data-saver":
      return { codec: "opus", bitrate: 64 };
    case "high":
      return { codec: "opus", bitrate: 128 };
    case "premium":
      return { codec: "opus", bitrate: 160 };
    case "balanced":
    case "auto":
    default:
      return { codec: "opus", bitrate: 96 };
  }
}

function formatFamily(format: string): string {
  const ext = (format ?? "").toLowerCase().replace(/^\./, "");
  if (ext === "m4a" || ext === "mp4" || ext === "aac" || ext === "alac") return "aac";
  if (ext === "ogg" || ext === "oga" || ext === "opus") return "opus";
  if (ext === "aif" || ext === "aiff" || ext === "wav") return "wav";
  return ext;
}

export class MusicStreamingService {
  private readonly semaphore = new Semaphore(4);

  constructor(
    private readonly deps: {
      logger?: Logger;
      cache: MusicStreamCache;
      ffmpegPath?: string;
    },
  ) {}

  private async spawnPipe(info: StreamSourceInfo, codec: string, bitrateKbps: number, timeOffsetSeconds: number): Promise<{ stream: Readable; release: () => void }> {
    const release = await this.semaphore.acquire(2000);
    const bin = this.deps.ffmpegPath ?? "ffmpeg";
    const baseArgs = buildStreamFfmpegArgs(codec, bitrateKbps, timeOffsetSeconds);
    const args = baseArgs.map((arg) => (arg === "pipe:0" ? info.absolutePath : arg));
    let child;
    try {
      child = spawnProcess(bin, args, { stdio: ["ignore", "pipe", "ignore"], windowsHide: true });
    } catch (err) {
      release();
      throw new WhydahError("music_transcode_failed", `Could not start FFmpeg: ${err instanceof Error ? err.message : String(err)}`, { status: 500 });
    }
    if (!child.stdout) {
      release();
      throw new WhydahError("music_transcode_failed", "FFmpeg produced no output stream.", { status: 500 });
    }
    let released = false;
    const releaseOnce = () => {
      if (released) return;
      released = true;
      release();
    };
    child.once("error", () => releaseOnce());
    child.once("close", () => releaseOnce());
    child.stdout.once("close", () => releaseOnce());
    return { stream: child.stdout, release: releaseOnce };
  }

  private async livePlan(info: StreamSourceInfo, codec: string, bitrateKbps: number, timeOffsetSeconds: number, mode: PlaybackPlan["mode"]): Promise<PlaybackPlan> {
    const { stream, release } = await this.spawnPipe(info, codec, bitrateKbps, timeOffsetSeconds);
    if (timeOffsetSeconds > 0) this.deps.cache.countOffset();
    else this.deps.cache.countLive();
    return {
      mode,
      codec,
      bitrateKbps,
      contentType: streamContentType(codec),
      stream,
      rangeSeekable: false,
      release,
    };
  }

  /** Opens a playback plan: direct file, cache hit, or live FFmpeg pipe. */
  async open(info: StreamSourceInfo, opts: StreamRequestOptions, prefs: StreamPrefs): Promise<PlaybackPlan> {
    const sourceExt = extname(info.absolutePath).toLowerCase();
    const sourceFamily = formatFamily(info.format || sourceExt.slice(1));
    const sourceLossless = isLosslessFormat(info.format || sourceExt.slice(1));
    const playable = CLIENT_PLAYABLE_SUFFIXES.has(sourceExt);
    const timeOffset = Math.max(0, Math.floor(Number(opts.timeOffset) || 0));

    let requestedCodec: string | null = null;
    let requestedBitrate = 0;
    const explicitFormat = (opts.format ?? "").trim().toLowerCase();
    const explicitRate = Number(opts.maxBitRate) || 0;
    if (explicitFormat === "raw") {
      requestedCodec = null;
    } else if (explicitFormat) {
      requestedCodec = outputCodec(explicitFormat);
      requestedBitrate = explicitRate > 0 ? Math.min(320, explicitRate) : requestedCodec === "flac" || requestedCodec === "wav" ? 0 : 192;
    } else if (explicitRate > 0) {
      requestedCodec = sourceFamily;
      requestedBitrate = Math.min(320, explicitRate);
    } else if (opts.compat === "mp3") {
      requestedCodec = "mp3";
      requestedBitrate = 192;
    } else {
      const target = qualityTarget(prefs.streamingQuality);
      if (target === "direct") requestedCodec = null;
      else {
        requestedCodec = target.codec;
        requestedBitrate = target.bitrate;
      }
    }

    // Undecodable containers always convert to AAC unless raw was explicit.
    if (!playable && requestedCodec === null && explicitFormat !== "raw") {
      requestedCodec = "aac";
      requestedBitrate = 192;
    }

    const directSatisfies =
      requestedCodec === null ||
      (requestedCodec === sourceFamily &&
        (sourceLossless || requestedBitrate <= 0 || info.bitrateKbps <= requestedBitrate) &&
        (requestedCodec !== "opus" || sourceFamily === "opus"));
    if (directSatisfies && timeOffset === 0) {
      this.deps.cache.countDirect();
      const contentType =
        sourceExt === ".flac" ? "audio/flac" :
        sourceExt === ".mp3" ? "audio/mpeg" :
        sourceExt === ".m4a" || sourceExt === ".mp4" ? "audio/mp4" :
        sourceExt === ".wav" ? "audio/wav" :
        sourceExt === ".aif" || sourceExt === ".aiff" ? "audio/aiff" :
        "audio/ogg";
      return { mode: "direct", codec: sourceFamily === "aac" ? "aac" : sourceFamily, bitrateKbps: info.bitrateKbps, contentType, filePath: info.absolutePath, rangeSeekable: true };
    }

    const codec = requestedCodec ?? (sourceFamily === "mp3" ? "mp3" : sourceFamily === "aac" ? "aac" : "opus");
    const bitrate = requestedBitrate || (codec === "flac" ? 0 : 192);

    if (timeOffset > 0) {
      return this.livePlan(info, codec, bitrate, timeOffset, "offset-live");
    }

    const profileKey = MusicStreamCache.profileKey(codec, bitrate);
    const cached = await this.deps.cache.get(info.fileId, profileKey, info.fileSha256);
    if (cached) {
      return { mode: "cache-hit", codec, bitrateKbps: bitrate, contentType: streamContentType(codec), filePath: cached, rangeSeekable: true };
    }
    this.deps.cache.ensure(info.fileId, profileKey, codec, bitrate, info.absolutePath, info.fileSha256, prefs.cacheLimitMb);
    return this.livePlan(info, codec, bitrate, 0, "live");
  }

  /** Synchronous conversion into a destination path (exports and conversions). */
  async convertToFile(sourcePath: string, destinationPath: string, profile: MusicQualityProfile): Promise<void> {
    const { execFile } = await import("node:child_process");
    const { promisify } = await import("node:util");
    const { buildMusicFfmpegArgs } = await import("./transcode.js");
    const execFileAsync = promisify(execFile);
    const release = await this.semaphore.acquire(10_000);
    try {
      const bin = this.deps.ffmpegPath ?? "ffmpeg";
      await execFileAsync(bin, buildMusicFfmpegArgs(sourcePath, destinationPath, profile, { preserveMetadata: true }), {
        timeout: 60 * 60_000,
        maxBuffer: 1024 * 1024,
        windowsHide: true,
      });
    } finally {
      release();
    }
  }
}

export { MUSIC_PROFILE_KEYS };
