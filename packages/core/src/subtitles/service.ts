/**
 * Subtitles service for searching and downloading subtitles.
 */

import type { SubtitleSearchResult, SubtitleDownload } from "./types.js";
import type { SubtitleProviderAdapter } from "./providers.js";
import type { Logger } from "../lib/logger.js";
import { SubtitleProviderRegistry } from "./registry.js";
import { OpenSubtitlesAdapter } from "./opensubtitles.js";
import { WhydahError } from "../lib/errors.js";
import { access, mkdir, writeFile } from "node:fs/promises";
import { join, extname } from "node:path";

export class SubtitleService {
  private registry = new SubtitleProviderRegistry();
  private adapters = new Map<string, SubtitleProviderAdapter>();

  constructor(
    args: {
      logger?: Logger;
      apiKey?: string;
      downloadDir?: string;
    },
  ) {
    if (args.apiKey) {
      this.registerAdapter(new OpenSubtitlesAdapter({ apiKey: args.apiKey, logger: args.logger }));
    }
  }

  registerAdapter(adapter: SubtitleProviderAdapter): void {
    this.adapters.set(adapter.id, adapter);
    this.registry.register(adapter);
  }

  /** Search for subtitles for a media item. */
  async search(opts: {
    /** IMDB ID (e.g., "tt1234567"). */
    imdbId?: string;
    /** TMDB ID. */
    tmdbId?: number;
    /** TVDB ID for TV episodes. */
    tvdbId?: number;
    /** Movie/series title for fallback search. */
    title?: string;
    /** Year of the title (for movies). */
    year?: number;
    /** Preferred language (ISO 639-1). */
    language: string;
    /** Provider to use (default: first enabled). */
    providerId?: string;
  }): Promise<SubtitleSearchResult[]> {
    if (opts.providerId) {
      const adapter = this.adapters.get(opts.providerId);
      if (!adapter) throw new WhydahError("subtitle_provider_not_found", `Subtitle provider ${opts.providerId} not found`);
      return adapter.search({ ...opts, language: opts.language });
    }

    const adapter = this.adapters.values().next().value;
    if (!adapter) {
      throw new WhydahError("no_subtitle_providers", "No subtitle providers configured");
    }

    return adapter.search({ ...opts, language: opts.language });
  }

  /** Download a subtitle and save it next to the video file. */
  async download(
    result: SubtitleSearchResult,
    mediaPath: string,
    opts?: {
      /** Language override. */
      language?: string;
      /** Flags: forced, sdh, etc. */
      flags?: import("./types.js").SubtitleFlags[];
    },
  ): Promise<{ path: string; subtitle: SubtitleDownload }> {
    const adapter = this.adapters.get(result.providerId);
    if (!adapter) throw new WhydahError("subtitle_provider_not_found", `Subtitle provider ${result.providerId} not found`);

    const download = await adapter.download(result.id, result.providerId);

    // Determine the subtitle filename based on the video file
    const videoBase = mediaPath.substring(0, mediaPath.lastIndexOf(extname(mediaPath)));
    const flags = opts?.flags ?? result.flags;

    let subtitleName: string;
    if (flags.length > 0) {
      subtitleName = `${videoBase}.${download.language}.${flags.join(".")}${extname(download.format)}`;
    } else {
      subtitleName = `${videoBase}.${download.language}${extname(download.format)}`;
    }

    // Download the subtitle content
    const response = await fetch(download.downloadUrl);
    if (!response.ok) throw new WhydahError("subtitle_download", `Failed to download subtitle from ${download.downloadUrl}`);

    const content = await response.text();
    await mkdir(join(subtitleName, ".."), { recursive: true }).catch(() => undefined);
    await writeFile(subtitleName, content);

    return { path: subtitleName, subtitle: download };
  }

  /** Auto-download subtitles for a media file if none exist. */
  async autoDownload(
    item: {
      id: string;
      imdbId?: string;
      tmdbId?: number;
      tvdbId?: number;
    },
    mediaPath: string,
    opts: {
      language: string;
      providerId?: string;
    },
  ): Promise<{ path: string; subtitle: SubtitleDownload } | null> {
    // First check if subtitles already exist
    const hasExisting = await this.checkExistingSubtitles(mediaPath, opts.language);
    if (hasExisting) return null;

    const results = await this.search({
      imdbId: item.imdbId,
      tmdbId: item.tmdbId,
      tvdbId: item.tvdbId,
      language: opts.language,
      providerId: opts.providerId,
    });

    if (results.length === 0) return null;

    return this.download(results[0]!, mediaPath, { language: opts.language });
  }

  /** Check if subtitles already exist for a language. */
  async checkExistingSubtitles(mediaPath: string, language: string): Promise<boolean> {
    const videoExt = extname(mediaPath);
    const videoBase = mediaPath.substring(0, mediaPath.lastIndexOf(videoExt));

    const subtitleExtensions = [".srt", ".ass", ".vtt", ".sub", ".idx"];
    for (const ext of subtitleExtensions) {
      const path = `${videoBase}.${language}${ext}`;
      try {
        await access(path);
        return true;
      } catch {
        // No existing subtitle
      }
    }

    return false;
  }

  /** Get list of registered providers. */
  listProviders(): { id: string; name: string; enabled: boolean }[] {
    return Array.from(this.adapters.values()).map((a) => ({
      id: a.id,
      name: a.name,
      enabled: true,
    }));
  }
}