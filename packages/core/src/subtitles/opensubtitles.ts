/**
 * OpenSubtitles subtitle provider adapter.
 *
 * Uses the OpenSubtitles API v2 for subtitle searching and downloading.
 * Requires an API key from https://opensubtitles.com (signup required).
 */

import type { SubtitleProviderAdapter } from "./providers.js";
import type { SubtitleSearchResult, SubtitleDownload } from "./types.js";
import type { Logger } from "../lib/logger.js";
import { WhydahError } from "../lib/errors.js";

export class OpenSubtitlesAdapter implements SubtitleProviderAdapter {
  readonly id = "opensubtitles";
  readonly name = "OpenSubtitles";

  private userAgent = "Whydah/1.2.13 (https://github.com/faaaaq/Whydah)";
  private readonly apiKey: string;
  private apiToken = "";

  constructor(
    args: { apiKey: string; logger?: Logger },
  ) {
    this.apiKey = args.apiKey;
  }

  async search(opts: {
    imdbId?: string;
    tmdbId?: number;
    tvdbId?: number;
    title?: string;
    year?: number;
    language: string;
    videoHash?: string;
    videoSize?: number;
  }): Promise<SubtitleSearchResult[]> {
    if (!this.apiToken) await this.login();

    const query = this.buildQuery(opts);
    const url = `https://api.opensubtitles.org/api/v1/subtitles?${query}`;

    const response = await fetch(url, {
      headers: {
        "Authorization": `Bearer ${this.apiToken}`,
        "User-Agent": this.userAgent,
      },
    });

    if (!response.ok) {
      throw new WhydahError(
        "subtitle_search_failed",
        `OpenSubtitles search failed: ${response.status}`,
        { status: response.status },
      );
    }

    const data = await response.json();
    return this.parseResults(data.data?.results ?? [], opts.language);
  }

  async download(id: string, providerId: string): Promise<SubtitleDownload> {
    if (!this.apiToken) await this.login();

    const url = `https://api.opensubtitles.org/api/v1/download`;
    const body = JSON.stringify({
      id: providerId,
      file_id: id,
    });

    const response = await fetch(url, {
      method: "POST",
      headers: {
        "Authorization": `Bearer ${this.apiToken}`,
        "User-Agent": this.userAgent,
        "Content-Type": "application/json",
      },
      body,
    });

    if (!response.ok) {
      throw new WhydahError(
        "subtitle_download_failed",
        `OpenSubtitles download failed: ${response.status}`,
        { status: response.status },
      );
    }

    const data = await response.json();
    return {
      language: data.data?.attributes?.language ?? "unknown",
      format: data.data?.attributes?.format ?? "srt",
      flags: this.parseFlags(data.data?.attributes?.release_groups || [], data.data?.attributes?.forced || false),
      downloadUrl: data.data?.attributes?.link_url ?? "",
      providerId: data.data?.id ?? "",
    };
  }

  async test(): Promise<void> {
    if (!this.apiToken) await this.login();
    const url = `https://api.opensubtitles.org/api/v1/subtitles?languages=en&order_by=score&order_direction=desc&limit=1`;

    const response = await fetch(url, {
      headers: {
        "Authorization": `Bearer ${this.apiToken}`,
        "User-Agent": this.userAgent,
      },
    });

    if (!response.ok) {
      throw new WhydahError(
        "subtitle_test_failed",
        `OpenSubtitles test failed: ${response.status}`,
        { status: response.status },
      );
    }
  }

  private async login(): Promise<void> {
    const response = await fetch("https://api.opensubtitles.org/auth/v1/login", {
      method: "POST",
      headers: {
        "Api-Key": this.apiKey,
        "User-Agent": this.userAgent,
      },
      body: JSON.stringify({}),
    });

    if (!response.ok) {
      const err = await response.text();
      throw new WhydahError(
        "subtitle_auth_failed",
        `OpenSubtitles login failed: ${response.status} ${err}`,
        { status: response.status },
      );
    }

    const data = await response.json();
    this.apiToken = data.data?.token;

    if (!this.apiToken) {
      throw new WhydahError("subtitle_auth_failed", "OpenSubtitles login returned no token");
    }
  }

  private buildQuery(opts: {
    imdbId?: string;
    tmdbId?: number;
    tvdbId?: number;
    title?: string;
    year?: number;
    language: string;
    videoHash?: string;
    videoSize?: number;
  }): string {
    const params = new URLSearchParams();
    params.set("languages", opts.language);
    params.set("order_by", "score");
    params.set("order_direction", "desc");
    params.set("limit", "10");

    if (opts.imdbId) {
      params.set("imdb_id", opts.imdbId);
    }
    if (opts.tmdbId) {
      params.set("tmdb_id", String(opts.tmdbId));
    }
    if (opts.tvdbId) {
      params.set("tvdb_id", String(opts.tvdbId));
    }
    if (opts.title) {
      params.set("query", opts.title);
      if (opts.year) params.set("year", String(opts.year));
    }
    if (opts.videoHash) {
      params.set("hash", opts.videoHash);
    }
    if (opts.videoSize) {
      params.set("file_size", String(opts.videoSize));
    }

    return params.toString();
  }

  private parseResults(results: unknown[], language: string): SubtitleSearchResult[] {
    const items = results as any[];
    return items.map((r) => ({
      id: r.id,
      providerId: r.provider,
      language: r.attributes?.language || language,
      format: r.attributes?.format || "srt",
      flags: this.parseFlags(r.attributes?.release_groups || [], r.attributes?.forced || false),
      movieName: r.attributes?.movie_name || r.attributes?.release_group || "",
      movieYear: r.attributes?.movie_year ? Number(r.attributes.movie_year) : undefined,
      videoHash: r.attributes?.bytes,
      bytes: r.attributes?.bytes || 0,
      downloadUrl: r.attributes?.link_url || "",
    }));
  }

  private parseFlags(releaseGroups: string[], isForced: boolean): import("./types.js").SubtitleFlags[] {
    const flags: import("./types.js").SubtitleFlags[] = [];
    if (isForced) flags.push("forced");
    if (releaseGroups.some((g) => g.toLowerCase().includes("sdh"))) flags.push("sdh");
    if (releaseGroups.some((g) => g.toLowerCase().includes("cc"))) flags.push("cc");
    return flags;
  }
}