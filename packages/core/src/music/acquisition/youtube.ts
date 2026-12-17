import { execFile } from "node:child_process";
import { lstat, readdir } from "node:fs/promises";
import { extname, join, resolve } from "node:path";
import { promisify } from "node:util";
import type { AudioCandidate, AudioFile, AudioSource } from "./types.js";

const execFileAsync = promisify(execFile);
const VIDEO_ID = /^[A-Za-z0-9_-]{11}$/;
const AUDIO_EXTS = new Set([".mp3", ".flac", ".m4a", ".opus", ".ogg", ".oga", ".webm", ".wav", ".aac"]);
const SEARCH_TIMEOUT_MS = 45_000;
const DOWNLOAD_TIMEOUT_MS = 15 * 60_000;

function baseArgs(): string[] {
  return [
    "--ignore-config",
    "--no-cache-dir",
    "--no-cookies",
    "--no-cookies-from-browser",
    "--no-warnings",
    "--no-progress",
  ];
}

export function buildYtDlpSearchArgs(query: string, limit: number): string[] {
  return [
    ...baseArgs(),
    "--skip-download",
    "--flat-playlist",
    "--dump-single-json",
    "--playlist-end",
    String(limit),
    "--",
    `ytsearch${limit}:${query}`,
  ];
}

export function buildYtDlpDownloadArgs(videoId: string, directory: string, format?: string): string[] {
  const args = [
    ...baseArgs(),
    "--no-playlist",
    "--no-overwrites",
    "--restrict-filenames",
  ];
  if (!format || format === "source") {
    args.push("-f", "bestaudio/best");
  } else {
    args.push("-x", "--audio-format", format, "--audio-quality", "0");
  }
  args.push("-o", join(directory, "%(id)s.%(ext)s"), "--", `https://www.youtube.com/watch?v=${videoId}`);
  return args;
}

export class YouTubeAudioSource implements AudioSource {
  readonly name = "YouTube";
  private readonly executable: string;

  constructor(opts: { executable?: string } = {}) {
    this.executable = opts.executable ?? process.env.WHYDAH_YTDLP_PATH ?? "yt-dlp";
  }

  owns(id: string): boolean {
    return VIDEO_ID.test(id);
  }

  async available(): Promise<boolean> {
    try {
      await execFileAsync(this.executable, ["--version"], { timeout: 5000, windowsHide: true });
      return true;
    } catch {
      return false;
    }
  }

  async search(query: string, limit: number): Promise<AudioCandidate[]> {
    const trimmed = query.trim();
    if (!trimmed || trimmed.length > 300 || /[\x00-\x1f\x7f]/.test(trimmed)) {
      throw new Error("YouTube search needs a query between 1 and 300 characters.");
    }
    const capped = Math.min(Math.max(limit, 1), 25);
    let stdout: string;
    try {
      const result = await execFileAsync(this.executable, buildYtDlpSearchArgs(trimmed, capped), {
        timeout: SEARCH_TIMEOUT_MS,
        maxBuffer: 4 * 1024 * 1024,
        windowsHide: true,
        env: { ...process.env, YTDLP_NO_PLUGINS: "1" },
      });
      stdout = result.stdout;
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      const stderr = (err as { stderr?: string }).stderr;
      throw new Error(`YouTube search failed: ${(stderr || message).trim().slice(0, 400)}`);
    }
    let parsed: { entries?: Array<Record<string, unknown>> };
    try {
      parsed = JSON.parse(stdout) as typeof parsed;
    } catch {
      throw new Error("YouTube search returned an unreadable result.");
    }
    const candidates: AudioCandidate[] = [];
    for (const entry of parsed.entries ?? []) {
      const id = String(entry.id ?? "");
      const title = String(entry.title ?? "").trim();
      if (!VIDEO_ID.test(id) || !title) continue;
      const channel = String(entry.channel ?? entry.uploader ?? "");
      candidates.push({
        id,
        title,
        channel,
        durationSeconds: Math.trunc(Number(entry.duration ?? 0) || 0),
      });
    }
    return candidates;
  }

  async download(id: string, directory: string, format?: string): Promise<AudioFile> {
    if (!VIDEO_ID.test(id)) throw new Error("Not a valid YouTube video id.");
    const dir = resolve(directory);
    const stat = await lstat(dir).catch(() => null);
    if (!stat || !stat.isDirectory() || stat.isSymbolicLink()) {
      throw new Error("The download staging directory is not available.");
    }
    try {
      await execFileAsync(this.executable, buildYtDlpDownloadArgs(id, dir, format), {
        timeout: DOWNLOAD_TIMEOUT_MS,
        maxBuffer: 1024 * 1024,
        windowsHide: true,
        env: { ...process.env, YTDLP_NO_PLUGINS: "1" },
      });
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      const stderr = (err as { stderr?: string }).stderr;
      throw new Error(`YouTube download failed: ${(stderr || message).trim().slice(0, 400)}`);
    }
    const files = await readdir(dir, { withFileTypes: true });
    const audio = files
      .filter((entry) => entry.isFile() && !entry.name.endsWith(".part") && AUDIO_EXTS.has(extname(entry.name).toLowerCase()))
      .map((entry) => entry.name);
    if (audio.length !== 1) {
      throw new Error(`YouTube download did not leave exactly one audio file (found ${audio.length}).`);
    }
    const full = join(dir, audio[0]!);
    return { path: full, format: extname(audio[0]!).slice(1).toLowerCase() };
  }
}
