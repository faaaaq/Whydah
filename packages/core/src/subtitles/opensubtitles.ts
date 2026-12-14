/**
 * OpenSubtitles.com subtitle provider adapter.
 *
 * Uses the OpenSubtitles API v1 for subtitle searching and downloading.
 * Requires an API key from https://opensubtitles.com (signup required).
 */

import type { SubtitleProviderAdapter } from "./providers.js";
import type { SubtitleDownload, SubtitleFlags, SubtitleSearchResult } from "./types.js";
import type { Logger } from "../lib/logger.js";
import { WhydahError } from "../lib/errors.js";

const API_BASE = "https://api.opensubtitles.com/api/v1";
const USER_AGENT = "Whydah/1.2.15";
const REQUEST_TIMEOUT_MS = 20_000;

type SearchOptions = Parameters<SubtitleProviderAdapter["search"]>[0] & {
  limit?: number;
  page?: number;
};

type Operation = "search" | "download" | "test" | "login";

/** Return a lowercase subtitle extension, including its leading dot. */
export function subtitleFileExtension(fileName?: string, fallback = ".srt"): string {
  const cleanName = (fileName ?? "").split(/[?#]/, 1)[0] ?? "";
  const baseName = cleanName.split(/[\\/]/).pop() ?? "";
  const dot = baseName.lastIndexOf(".");
  if (dot >= 0 && dot < baseName.length - 1) {
    const extension = baseName.slice(dot);
    if (/^\.[a-z0-9]+$/i.test(extension)) return extension.toLowerCase();
  }

  const normalizedFallback = fallback.startsWith(".") ? fallback : `.${fallback}`;
  return /^\.[a-z0-9]+$/i.test(normalizedFallback) ? normalizedFallback.toLowerCase() : ".srt";
}

export class OpenSubtitlesAdapter implements SubtitleProviderAdapter {
  readonly id = "opensubtitles";
  readonly name = "OpenSubtitles";

  private readonly apiKey: string;
  private readonly logger?: Logger;
  private readonly username?: string;
  private readonly password?: string;
  private readonly fetchFn: typeof fetch;
  private apiToken = "";

  constructor(args: {
    apiKey: string;
    logger?: Logger;
    username?: string;
    password?: string;
    fetchFn?: typeof fetch;
  }) {
    this.apiKey = args.apiKey;
    this.logger = args.logger;
    this.username = args.username;
    this.password = args.password;
    this.fetchFn = args.fetchFn ?? fetch;
  }

  async search(opts: SearchOptions): Promise<SubtitleSearchResult[]> {
    return this.searchSubtitles(opts, "search");
  }

  async download(id: string, _providerId?: string): Promise<SubtitleDownload> {
    const fileId = toFileId(id);
    if (fileId === undefined) {
      throw new WhydahError("subtitle_download_failed", "OpenSubtitles download requires a numeric file ID", {
        status: 400,
        details: { fileId: id },
      });
    }

    const payload = await this.request("/download", "download", {
      method: "POST",
      body: { file_id: fileId },
    });
    const data = isRecord(payload) ? payload : {};
    const downloadUrl = stringValue(data.link)?.trim();
    if (!downloadUrl) {
      throw new WhydahError("subtitle_download_failed", "OpenSubtitles download returned no download link", {
        status: 502,
        details: { fileId, response: payload },
      });
    }

    const fileName = stringValue(data.file_name);
    return {
      language: "unknown",
      format: subtitleFileExtension(fileName).slice(1),
      flags: [],
      downloadUrl,
      providerId: this.id,
      fileName,
      requests: numberValue(data.requests),
      remaining: numberValue(data.remaining),
      message: stringValue(data.message),
      resetTime: stringValue(data.reset_time),
      resetTimeUtc: stringValue(data.reset_time_utc),
    };
  }

  async test(): Promise<void> {
    await this.searchSubtitles({ language: "en", limit: 1 }, "test");
  }

  private async searchSubtitles(opts: SearchOptions, operation: "search" | "test"): Promise<SubtitleSearchResult[]> {
    const query = this.buildQuery(opts);
    const payload = await this.request(`/subtitles?${query}`, operation, { method: "GET" });
    const results = isRecord(payload) && Array.isArray(payload.data) ? payload.data : [];
    return this.parseResults(results, opts.language);
  }

  private async request(
    path: string,
    operation: Operation,
    init: { method: "GET" | "POST"; body?: unknown },
  ): Promise<unknown> {
    if (this.hasCredentials() && !this.apiToken) await this.login();

    let response = await this.perform(path, init, true);
    if (response.status === 401 && this.hasCredentials()) {
      this.apiToken = "";
      this.logger?.warn({ provider: this.id }, "OpenSubtitles token expired; logging in again");
      await this.login();
      response = await this.perform(path, init, true);
      if (response.status === 401) this.apiToken = "";
    }

    const payload = await this.readBody(response);
    if (!response.ok) throw this.httpError(operation, response, payload);
    return payload;
  }

  private async perform(
    path: string,
    init: { method: "GET" | "POST"; body?: unknown },
    authenticated: boolean,
  ): Promise<Response> {
    const headers: Record<string, string> = {
      "Api-Key": this.apiKey,
      "User-Agent": USER_AGENT,
      "Accept": "application/json",
    };
    if (authenticated && this.apiToken) headers.Authorization = `Bearer ${this.apiToken}`;
    if (init.body !== undefined) headers["Content-Type"] = "application/json";

    return this.fetchFn(`${API_BASE}${path}`, {
      method: init.method,
      headers,
      body: init.body === undefined ? undefined : JSON.stringify(init.body),
      signal: AbortSignal.timeout(REQUEST_TIMEOUT_MS),
    });
  }

  private async login(): Promise<void> {
    if (!this.hasCredentials()) return;

    const response = await this.perform("/login", {
      method: "POST",
      body: { username: this.username, password: this.password },
    }, false);
    const payload = await this.readBody(response);
    if (!response.ok) throw this.httpError("login", response, payload);

    const token = isRecord(payload) ? stringValue(payload.token) : undefined;
    if (!token) {
      throw new WhydahError("subtitle_auth_failed", "OpenSubtitles login returned no token", {
        status: 502,
        details: { response: payload },
      });
    }
    this.apiToken = token;
  }

  private hasCredentials(): boolean {
    return Boolean(this.username && this.password);
  }

  private buildQuery(opts: SearchOptions): string {
    const params = new URLSearchParams();
    const episodeSearch = opts.seasonNumber !== undefined || opts.episodeNumber !== undefined;
    params.set("languages", opts.language);
    params.set("order_by", "download_count");
    params.set("order_direction", "desc");
    params.set("limit", String(clampInteger(opts.limit ?? 10, 1, 100)));
    params.set("page", String(clampInteger(opts.page ?? 1, 1, Number.MAX_SAFE_INTEGER)));

    if (opts.title) params.set("query", opts.title);
    if (opts.imdbId) params.set(episodeSearch ? "parent_imdb_id" : "imdb_id", opts.imdbId);
    if (opts.tmdbId !== undefined) params.set(episodeSearch ? "parent_tmdb_id" : "tmdb_id", String(opts.tmdbId));
    if (opts.year !== undefined) params.set("year", String(opts.year));
    if (opts.seasonNumber !== undefined) params.set("season_number", String(opts.seasonNumber));
    if (opts.episodeNumber !== undefined) params.set("episode_number", String(opts.episodeNumber));
    if (opts.videoHash) params.set("moviehash", opts.videoHash);
    if (opts.videoSize !== undefined) params.set("file_size", String(opts.videoSize));

    // OpenSubtitles.com does not support TVDB IDs. A title query plus season and
    // episode remains useful when TVDB is the only external ID available.
    return params.toString();
  }

  private parseResults(results: unknown[], language: string): SubtitleSearchResult[] {
    return results.flatMap((item) => {
      if (!isRecord(item)) return [];
      const attributes = isRecord(item.attributes) ? item.attributes : {};
      const feature = isRecord(attributes.feature_details) ? attributes.feature_details : {};
      const files = Array.isArray(attributes.files) ? attributes.files : [];

      let fileId: number | undefined;
      let selectedFile: Record<string, unknown> = {};
      for (const file of files) {
        if (!isRecord(file)) continue;
        const candidate = toFileId(file.file_id);
        if (candidate === undefined) continue;
        fileId = candidate;
        selectedFile = file;
        break;
      }
      if (fileId === undefined) return [];

      const fileName = stringValue(selectedFile.file_name) ?? stringValue(attributes.file_name);
      const release = stringValue(attributes.release);
      const hearingImpaired = booleanValue(attributes.hearing_impaired);
      const foreignPartsOnly = booleanValue(attributes.foreign_parts_only);
      const releaseGroups = Array.isArray(attributes.release_groups)
        ? attributes.release_groups.filter((group): group is string => typeof group === "string")
        : [];
      const fallbackFormat = stringValue(attributes.format) ?? "srt";

      return [{
        id: stringValue(attributes.subtitle_id) ?? stringValue(item.id) ?? String(fileId),
        providerId: this.id,
        fileId,
        fileName,
        release,
        language: stringValue(attributes.language) ?? language,
        format: subtitleFileExtension(fileName, fallbackFormat).slice(1),
        flags: this.parseFlags(releaseGroups, foreignPartsOnly || booleanValue(attributes.forced), hearingImpaired),
        movieName: stringValue(feature.movie_name)
          ?? stringValue(feature.title)
          ?? stringValue(attributes.movie_name)
          ?? release
          ?? "",
        movieYear: numberValue(feature.year ?? attributes.movie_year),
        seasonNumber: numberValue(feature.season_number ?? feature.season ?? attributes.season_number),
        episodeNumber: numberValue(feature.episode_number ?? feature.episode ?? attributes.episode_number),
        downloadCount: numberValue(attributes.download_count),
        score: numberValue(attributes.score ?? attributes.ratings ?? attributes.rating),
        hearingImpaired,
        foreignPartsOnly,
        aiTranslated: booleanValue(attributes.ai_translated),
        machineTranslated: booleanValue(attributes.machine_translated),
        bytes: 0,
        downloadUrl: "",
      }];
    });
  }

  private parseFlags(releaseGroups: string[], isForced: boolean, hearingImpaired: boolean): SubtitleFlags[] {
    const flags: SubtitleFlags[] = [];
    if (isForced) flags.push("forced");
    if (hearingImpaired || releaseGroups.some((group) => group.toLowerCase().includes("sdh"))) flags.push("sdh");
    if (releaseGroups.some((group) => group.toLowerCase().includes("cc"))) flags.push("cc");
    return flags;
  }

  private async readBody(response: Response): Promise<unknown> {
    try {
      if (typeof response.text === "function") {
        const text = await response.text();
        if (!text) return undefined;
        try {
          return JSON.parse(text) as unknown;
        } catch {
          return text;
        }
      }
      return await response.json();
    } catch {
      return undefined;
    }
  }

  private httpError(operation: Operation, response: Response, payload: unknown): WhydahError {
    const data = isRecord(payload) ? payload : {};
    const code = operation === "login" ? "subtitle_auth_failed" : `subtitle_${operation}_failed`;
    const label = operation === "login" ? "login" : operation;
    const apiMessage = stringValue(data.message);
    const retryAfterSeconds = response.status === 429
      ? parseRetryAfter(response.headers.get("retry-after"))
      : undefined;
    const remaining = numberValue(data.remaining);
    const resetTime = stringValue(data.reset_time);
    const resetTimeUtc = stringValue(data.reset_time_utc);
    const details: Record<string, unknown> = {
      status: response.status,
      body: typeof payload === "string" ? payload.slice(0, 500) : payload,
    };
    if (retryAfterSeconds !== undefined) {
      details.retryAfter = retryAfterSeconds;
      details.retryAfterSeconds = retryAfterSeconds;
      details.retryAfterMs = retryAfterSeconds * 1000;
    }
    if (remaining !== undefined) details.remaining = remaining;
    if (resetTime !== undefined) details.resetTime = resetTime;
    if (resetTimeUtc !== undefined) details.resetTimeUtc = resetTimeUtc;
    if (apiMessage !== undefined) details.message = apiMessage;

    return new WhydahError(code, `OpenSubtitles ${label} failed: ${response.status}${apiMessage ? ` ${apiMessage}` : ""}`, {
      status: response.status,
      transient: response.status >= 500 || (response.status === 429 && operation !== "download" && remaining !== 0),
      details,
    });
  }
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return typeof value === "object" && value !== null && !Array.isArray(value);
}

function stringValue(value: unknown): string | undefined {
  if (typeof value === "string") return value;
  if (typeof value === "number" && Number.isFinite(value)) return String(value);
  return undefined;
}

function numberValue(value: unknown): number | undefined {
  if (typeof value === "number") return Number.isFinite(value) ? value : undefined;
  if (typeof value === "string" && value.trim()) {
    const parsed = Number(value);
    return Number.isFinite(parsed) ? parsed : undefined;
  }
  return undefined;
}

function toFileId(value: unknown): number | undefined {
  const parsed = numberValue(value);
  return parsed !== undefined && Number.isSafeInteger(parsed) && parsed > 0 ? parsed : undefined;
}

function booleanValue(value: unknown): boolean {
  return value === true || value === 1 || value === "1" || value === "true";
}

function clampInteger(value: number, min: number, max: number): number {
  if (!Number.isFinite(value)) return min;
  return Math.min(max, Math.max(min, Math.trunc(value)));
}

function parseRetryAfter(value: string | null): number | undefined {
  if (!value) return undefined;
  const seconds = Number(value);
  if (Number.isFinite(seconds)) return Math.max(0, Math.ceil(seconds));
  const date = Date.parse(value);
  if (!Number.isFinite(date)) return undefined;
  return Math.max(0, Math.ceil((date - Date.now()) / 1000));
}
