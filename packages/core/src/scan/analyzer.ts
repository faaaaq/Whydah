import { execFile } from "node:child_process";
import { stat } from "node:fs/promises";
import type { Db } from "../db/index.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import { transient } from "../lib/errors.js";

/**
 * Media analysis cache + on-demand ffprobe (spec §6).
 *
 * The cache key is the file identity (path,size,mtime,dev,inode) plus the
 * analyzer version. A lookup that misses returns `needsAnalysis` — callers
 * decide whether the information is worth a probe. Nothing here scans.
 */

export const ANALYZER_VERSION = "ffprobe-2";

/** Display resolution from real dimensions (width-aware for scope 1920x800 etc.). */
export function resolutionFromDimensions(width: number | null | undefined, height: number | null | undefined): number {
  const w = width ?? 0;
  const h = height ?? 0;
  if (w >= 3000 || h >= 2000) return 2160;
  if (w >= 1800 || h >= 1000) return 1080;
  if (w >= 1200 || h >= 700) return 720;
  return w || h ? 480 : 0;
}

export interface AnalysisIdentity {
  path: string;
  size: number;
  mtime: number;
  dev: string | null;
  inode: string | null;
}

export interface AudioStream {
  index: number;
  codec: string;
  channels: number;
  channelLayout?: string;
  language: string | null;
  title: string | null;
  default: boolean;
}

export interface SubtitleStream {
  index: number;
  codec: string;
  language: string | null;
  title: string | null;
  forced: boolean;
  default: boolean;
  hearingImpaired: boolean;
}

export interface AnalysisResult {
  videoCodec: string | null;
  width: number | null;
  height: number | null;
  resolution: number;
  frameRate: number | null;
  bitDepth: number | null;
  hdr: string[];
  audio: AudioStream[];
  subtitles: SubtitleStream[];
  container: string | null;
  durationMs: number | null;
  bitrate: number | null;
  audioLanguages: string[];
  audioLanguageConfidence: "verified" | "unknown";
  /** Container/stream title tags, useful for episode-name matching. */
  titles: string[];
  analyzedAt: number;
  analyzerVersion: string;
}

export interface CacheLookup {
  cached: AnalysisResult | null;
  identity: AnalysisIdentity;
  reason: "hit" | "miss" | "changed" | "version_changed";
}

export class MediaAnalyzer {
  private readonly inflight = new Map<string, Promise<AnalysisResult>>();

  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      ffprobePath?: string;
      analyzerVersion?: string;
    },
  ) {}

  get version(): string {
    return this.deps.analyzerVersion ?? ANALYZER_VERSION;
  }

  /** Cheap identity read (one stat). */
  async identity(path: string): Promise<AnalysisIdentity> {
    const st = await stat(path);
    return {
      path,
      size: st.size,
      mtime: Math.floor(st.mtimeMs),
      dev: String(st.dev ?? ""),
      inode: String(st.ino ?? ""),
    };
  }

  /** Looks up the cache. Never probes. */
  async lookup(path: string, policy: "never" | "on_change" | "on_version" | "always" = "on_change"): Promise<CacheLookup> {
    const identity = await this.identity(path);
    if (policy === "always") return { cached: null, identity, reason: "miss" };
    const row = await this.deps.db.raw.get<{
      id: string;
      analyzer_version: string;
      size: number;
      mtime: number;
      dev: string | null;
      inode: string | null;
      video: string | null;
      audio: string | null;
      subtitles: string | null;
      container: string | null;
      duration_ms: number | null;
      bitrate: number | null;
      hdr: string | null;
      audio_languages: string | null;
      audio_language_confidence: string | null;
      analyzed_at: number;
    }>(`SELECT * FROM media_analysis WHERE path = ? ORDER BY analyzed_at DESC LIMIT 1`, [path]);

    if (!row) return { cached: null, identity, reason: "miss" };
    const unchanged = row.size === identity.size && row.mtime === identity.mtime;
    if (policy === "on_change" && !unchanged) return { cached: null, identity, reason: "changed" };
    if (policy === "on_version" && row.analyzer_version !== this.version) return { cached: null, identity, reason: "version_changed" };
    const video = row.video ? (JSON.parse(row.video) as { codec: string | null; width: number | null; height: number | null; frameRate: number | null; bitDepth: number | null }) : null;
    return {
      cached: {
        videoCodec: video?.codec ?? null,
        width: video?.width ?? null,
        height: video?.height ?? null,
        resolution: resolutionFromDimensions(video?.width, video?.height),
        frameRate: video?.frameRate ?? null,
        bitDepth: video?.bitDepth ?? null,
        hdr: row.hdr ? JSON.parse(row.hdr) : [],
        audio: row.audio ? JSON.parse(row.audio) : [],
        subtitles: row.subtitles ? JSON.parse(row.subtitles) : [],
        container: row.container,
        durationMs: row.duration_ms,
        bitrate: row.bitrate,
        audioLanguages: row.audio_languages ? JSON.parse(row.audio_languages) : [],
        audioLanguageConfidence: (row.audio_language_confidence as "verified" | "unknown") ?? "unknown",
        titles: [],
        analyzedAt: row.analyzed_at,
        analyzerVersion: row.analyzer_version,
      },
      identity,
      reason: "hit",
    };
  }

  /**
   * Runs ffprobe for one file and persists the result. Deduplicated per path so
   * concurrent callers share a single process.
   */
  async analyze(path: string, opts: { signal?: AbortSignal; timeoutMs?: number } = {}): Promise<AnalysisResult> {
    const existing = this.inflight.get(path);
    if (existing) return existing;
    const promise = this.runProbe(path, opts).then(async (result) => {
      const identity = await this.identity(path);
      await this.deps.db.raw.transaction(async () => {
        await this.deps.db.raw.run(`DELETE FROM media_analysis WHERE path = ?`, [path]);
        await this.deps.db.raw.run(
          `INSERT INTO media_analysis (id, path, size, mtime, dev, inode, analyzer_version, video, audio, subtitles, container, duration_ms, bitrate, hdr, audio_languages, audio_language_confidence, completeness, analyzed_at)
           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'full', ?)`,
          [
            ulid(), path, identity.size, identity.mtime, identity.dev, identity.inode, this.version,
            JSON.stringify({ codec: result.videoCodec, width: result.width, height: result.height, frameRate: result.frameRate, bitDepth: result.bitDepth }),
            JSON.stringify(result.audio), JSON.stringify(result.subtitles), result.container,
            result.durationMs, result.bitrate, JSON.stringify(result.hdr),
            JSON.stringify(result.audioLanguages), result.audioLanguageConfidence, result.analyzedAt,
          ],
        );
        await this.deps.db.raw.run(
          `UPDATE media_files SET analysis_id = (SELECT id FROM media_analysis WHERE path = ?) WHERE path = ?`,
          [path, path],
        );
      });
      return result;
    });
    this.inflight.set(path, promise);
    try {
      return await promise;
    } finally {
      this.inflight.delete(path);
    }
  }

  private runProbe(path: string, opts: { signal?: AbortSignal; timeoutMs?: number }): Promise<AnalysisResult> {
    const bin = this.deps.ffprobePath ?? process.env.FFPROBE_PATH ?? "ffprobe";
    const args = [
      "-v", "error",
      "-print_format", "json",
      "-show_format",
      "-show_streams",
      path,
    ];
    return new Promise((resolve, reject) => {
      execFile(
        bin,
        args,
        { timeout: opts.timeoutMs ?? 60_000, signal: opts.signal, maxBuffer: 8 * 1024 * 1024, windowsHide: true },
        (err, stdout, stderr) => {
          if (err) {
            this.deps.logger.warn({ path, err: err.message, stderr: stderr?.slice(0, 400) }, "ffprobe failed");
            reject(transient("ffprobe_failed", `ffprobe failed for ${path}: ${err.message}`));
            return;
          }
          try {
            resolve(parseFfprobe(JSON.parse(stdout), this.version));
          } catch (parseErr) {
            reject(transient("ffprobe_parse", `Could not parse ffprobe output for ${path}: ${(parseErr as Error).message}`));
          }
        },
      );
    });
  }
}

const LANG_MAP: Record<string, string> = {
  eng: "en", en: "en", english: "en",
  jpn: "ja", jp: "ja", ja: "ja", japanese: "ja",
  spa: "es", es: "es", spanish: "es",
  fre: "fr", fra: "fr", fr: "fr", french: "fr",
  ger: "de", deu: "de", de: "de", german: "de",
  ita: "it", it: "it", italian: "it",
  por: "pt", pt: "pt", portuguese: "pt",
  rus: "ru", ru: "ru", russian: "ru",
  chi: "zh", zho: "zh", zh: "zh", chinese: "zh",
  kor: "ko", ko: "ko", korean: "ko",
  tur: "tr", tr: "tr", turkish: "tr", tu: "tr",
  dut: "nl", nld: "nl", nl: "nl", dutch: "nl",
  cze: "cs", ces: "cs", cs: "cs", czech: "cs",
  slo: "sk", slk: "sk", sk: "sk", slovak: "sk",
  slv: "sl", sl: "sl", slovenian: "sl",
  swe: "sv", sv: "sv", swedish: "sv",
  nor: "no", no: "no", norwegian: "no",
  dan: "da", da: "da", danish: "da",
  fin: "fi", fi: "fi", finnish: "fi",
  ice: "is", isl: "is", is: "is", icelandic: "is",
  pol: "pl", pl: "pl", polish: "pl",
  hun: "hu", hu: "hu", hungarian: "hu",
  rum: "ro", ron: "ro", ro: "ro", romanian: "ro",
  bul: "bg", bg: "bg", bulgarian: "bg",
  ukr: "uk", uk: "uk", ukrainian: "uk",
  ell: "el", gre: "el", el: "el", greek: "el",
  heb: "he", he: "he", hebrew: "he",
  ara: "ar", ar: "ar", arabic: "ar",
  hin: "hi", hi: "hi", hindi: "hi",
  tha: "th", th: "th", thai: "th",
  vie: "vi", vi: "vi", vietnamese: "vi",
  ind: "id", id: "id", indonesian: "id",
  may: "ms", msa: "ms", ms: "ms", malay: "ms",
  fil: "tl", tl: "tl", filipino: "tl",
  est: "et", et: "et", estonian: "et",
  lav: "lv", lv: "lv", latvian: "lv",
  lit: "lt", lt: "lt", lithuanian: "lt",
  hrv: "hr", hr: "hr", croatian: "hr",
  srp: "sr", sr: "sr", serbian: "sr",
  bos: "bs", bs: "bs", bosnian: "bs",
  mkd: "mk", mk: "mk", macedonian: "mk",
  sqi: "sq", alb: "sq", sq: "sq", albanian: "sq",
  cat: "ca", ca: "ca", catalan: "ca",
  baq: "eu", eus: "eu", eu: "eu", basque: "eu",
  glg: "gl", gl: "gl", galician: "gl",
};

export function normalizeLanguage(code: string | undefined | null): string | null {
  if (!code) return null;
  const key = code.toLowerCase().trim();
  if (key === "und" || key === "") return null;
  return LANG_MAP[key] ?? key.slice(0, 2);
}

export function parseFfprobe(data: unknown, analyzerVersion: string): AnalysisResult {
  const root = data as {
    streams?: {
      index: number;
      codec_type?: string;
      codec_name?: string;
      width?: number;
      height?: number;
      avg_frame_rate?: string;
      r_frame_rate?: string;
      bits_per_raw_sample?: string;
      pix_fmt?: string;
      channels?: number;
      channel_layout?: string;
      tags?: Record<string, string>;
      disposition?: Record<string, number>;
      color_transfer?: string;
      color_primaries?: string;
      side_data_list?: { side_data_type?: string }[];
    }[];
    format?: { format_name?: string; duration?: string; bit_rate?: string; tags?: { title?: string } };
  };
  const streams = root.streams ?? [];
  const video = streams.find((s) => s.codec_type === "video");
  const titles = [...new Set([root.format?.tags?.title, video?.tags?.title].filter((t): t is string => !!t?.trim()).map((t) => t.trim()))];
  const audios = streams.filter((s) => s.codec_type === "audio");
  const subs = streams.filter((s) => s.codec_type === "subtitle");
  const hdr: string[] = [];
  if (video) {
    const transfer = video.color_transfer ?? "";
    const primaries = video.color_primaries ?? "";
    const sideData = video.side_data_list ?? [];
    if (sideData.some((s) => /dovi|dolby vision/i.test(s.side_data_type ?? "")) || /dolbyvision/i.test(String(video.codec_name))) hdr.push("dolby_vision");
    if (/smpte2084|pq/i.test(transfer) || /bt2020/i.test(primaries)) hdr.push("hdr10");
    if (sideData.some((s) => /hdr10\+/i.test(s.side_data_type ?? ""))) hdr.push("hdr10_plus");
    if (/arib-std-b67|hlg/i.test(transfer)) hdr.push("hlg");
  }
  const parseRate = (r?: string): number | null => {
    if (!r) return null;
    const [a, b] = r.split("/").map(Number);
    if (!a || !b) return null;
    const v = a / b;
    return Number.isFinite(v) && v > 0 && v < 1000 ? Math.round(v * 1000) / 1000 : null;
  };
  const audio: AudioStream[] = audios.map((a) => ({
    index: a.index,
    codec: a.codec_name ?? "unknown",
    channels: a.channels ?? 0,
    channelLayout: a.channel_layout,
    language: normalizeLanguage(a.tags?.language),
    title: a.tags?.title ?? null,
    default: (a.disposition?.default ?? 0) === 1,
  }));
  const subtitles: SubtitleStream[] = subs.map((s) => ({
    index: s.index,
    codec: s.codec_name ?? "unknown",
    language: normalizeLanguage(s.tags?.language),
    title: s.tags?.title ?? null,
    forced: (s.disposition?.forced ?? 0) === 1,
    default: (s.disposition?.default ?? 0) === 1,
    hearingImpaired: (s.disposition?.hearing_impaired ?? 0) === 1,
  }));
  const languages = [...new Set(audio.map((a) => a.language).filter((l): l is string => !!l))];
  const duration = Number(root.format?.duration);
  return {
    videoCodec: video?.codec_name ?? null,
    width: video?.width ?? null,
    height: video?.height ?? null,
    resolution: resolutionFromDimensions(video?.width, video?.height),
    frameRate: parseRate(video?.avg_frame_rate) ?? parseRate(video?.r_frame_rate),
    bitDepth: video?.bits_per_raw_sample ? Number(video.bits_per_raw_sample) : null,
    hdr,
    audio,
    subtitles,
    container: root.format?.format_name ?? null,
    durationMs: Number.isFinite(duration) ? Math.round(duration * 1000) : null,
    bitrate: root.format?.bit_rate ? Number(root.format.bit_rate) : null,
    audioLanguages: languages,
    audioLanguageConfidence: languages.length > 0 ? "verified" : "unknown",
    titles,
    analyzedAt: Date.now(),
    analyzerVersion,
  };
}
