import { execFile } from "node:child_process";
import { mkdirSync } from "node:fs";
import { promisify } from "node:util";
import type { AudioCandidate, AudioFile, AudioInspection, AudioSource } from "./types.js";

const execFileAsync = promisify(execFile);
const TRACK_URL = /^https:\/\/(?:www\.)?tidal\.com\/(?:browse\/)?track\/[0-9]{1,20}$/;
const ALBUM_URL = /^https:\/\/(?:www\.)?tidal\.com\/(?:browse\/)?album\/[0-9]{1,20}$/;

function short(value: unknown): string {
  return String(value ?? "").trim().slice(0, 300);
}

/**
 * External Tidal provider-script adapter (ReelScarey `tidal-provider.py`
 * contract): JSON on stdout, isolated env, subcommands status | verify |
 * login-begin | login-status | search | download | inspect.
 */
export class ExternalTidalProvider implements AudioSource {
  readonly name = "TIDAL";
  private quality = "HI_RES_LOSSLESS";

  constructor(
    private readonly opts: {
      script: string;
      python?: string;
      configDir: string;
    },
  ) {}

  owns(id: string): boolean {
    return TRACK_URL.test(id) || ALBUM_URL.test(id);
  }

  async available(): Promise<boolean> {
    return !!this.opts.script;
  }

  setQuality(quality: string | null | undefined): void {
    const value = (quality ?? "").toUpperCase().trim();
    this.quality = ["LOW", "HIGH", "LOSSLESS", "HI_RES_LOSSLESS"].includes(value) ? value : "HI_RES_LOSSLESS";
  }

  getQuality(): string {
    return this.quality;
  }

  private async run(args: string[], timeoutMs: number): Promise<Record<string, unknown>> {
    mkdirSync(this.opts.configDir, { recursive: true });
    const isPython = this.opts.script.toLowerCase().endsWith(".py");
    const bin = isPython ? this.opts.python ?? process.env.WHYDAH_TIDAL_PYTHON ?? "python3" : this.opts.script;
    const argv = isPython ? [this.opts.script, ...args] : args;
    const env: NodeJS.ProcessEnv = {
      PATH: process.env.PATH,
      XDG_CONFIG_HOME: this.opts.configDir,
      HOME: this.opts.configDir,
      REELSCAREY_TIDAL_QUALITY: this.quality,
      WHYDAH_TIDAL_QUALITY: this.quality,
      PYTHONNOUSERSITE: "1",
      PYTHONWARNINGS: "ignore",
    };
    try {
      const { stdout } = await execFileAsync(bin, argv, {
        timeout: timeoutMs,
        maxBuffer: 4 * 1024 * 1024,
        windowsHide: true,
        env,
      });
      if (stdout.length > 4 * 1024 * 1024) throw new Error("The TIDAL provider produced too much output.");
      try {
        return JSON.parse(stdout) as Record<string, unknown>;
      } catch {
        throw new Error("The TIDAL provider returned an unreadable result.");
      }
    } catch (err) {
      const stderr = (err as { stderr?: string }).stderr;
      const message = stderr?.trim() || (err instanceof Error ? err.message : String(err));
      throw new Error(short(message));
    }
  }

  async status(): Promise<Record<string, unknown>> {
    return this.run(["status"], 25_000);
  }

  async verify(): Promise<Record<string, unknown>> {
    return this.run(["verify"], 80_000);
  }

  async beginLogin(): Promise<Record<string, unknown>> {
    return this.run(["login-begin"], 40_000);
  }

  async loginStatus(): Promise<Record<string, unknown>> {
    return this.run(["login-status"], 25_000);
  }

  async disconnect(): Promise<void> {
    // The external provider owns its token file; there is no delete command.
  }

  async search(query: string, limit: number): Promise<AudioCandidate[]> {
    const trimmed = query.trim();
    if (!trimmed || trimmed.length > 300 || /[\x00-\x1f\x7f]/.test(trimmed)) {
      throw new Error("TIDAL search needs a query between 1 and 300 characters.");
    }
    const payload = await this.run(["search", trimmed, String(Math.min(Math.max(limit, 1), 25))], 50_000);
    if (payload.error) throw new Error(short(payload.error));
    const rows = Array.isArray(payload.candidates) ? (payload.candidates as Array<Record<string, unknown>>) : [];
    return rows
      .map((row) => ({
        id: String(row.id ?? ""),
        title: String(row.title ?? "").trim(),
        channel: String(row.artist ?? row.channel ?? ""),
        durationSeconds: Number(row.duration_seconds ?? 0) || 0,
      }))
      .filter((candidate) => TRACK_URL.test(candidate.id) && candidate.title)
      .slice(0, Math.min(Math.max(limit, 1), 25));
  }

  async download(id: string, directory: string): Promise<AudioFile> {
    if (!TRACK_URL.test(id)) throw new Error("Only single TIDAL track links can be downloaded here.");
    mkdirSync(directory, { recursive: true });
    const payload = await this.run(["download", id, directory], 25 * 60_000);
    if (!payload.ok) throw new Error(short(payload.error) || "The TIDAL download failed.");
    const filePath = String(payload.path ?? "");
    if (!filePath) throw new Error("The TIDAL download left no file path.");
    return { path: filePath, format: String(payload.format ?? "").toLowerCase() };
  }

  async inspect(rawUrl: string): Promise<AudioInspection> {
    if (!this.owns(rawUrl)) throw new Error("Only TIDAL track and album links are supported.");
    const payload = await this.run(["inspect", rawUrl], 50_000);
    if (payload.error) throw new Error(short(payload.error));
    const kind = payload.kind === "album" ? "album" : payload.kind === "track" ? "track" : null;
    if (!kind) throw new Error("The TIDAL provider returned an unrecognized link.");
    const entries = Array.isArray(payload.entries) ? (payload.entries as Array<Record<string, unknown>>) : [];
    return {
      kind,
      title: String(payload.title ?? ""),
      channel: String(payload.channel ?? ""),
      entries: entries
        .map((entry) => ({
          id: String(entry.id ?? ""),
          title: String(entry.title ?? ""),
          channel: String(entry.channel ?? ""),
          durationSeconds: Number(entry.duration_seconds ?? 0) || 0,
        }))
        .filter((entry) => TRACK_URL.test(entry.id))
        .slice(0, 100),
    };
  }
}
