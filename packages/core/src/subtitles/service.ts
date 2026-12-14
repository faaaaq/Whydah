/**
 * Subtitle provider selection, search caching, and atomic sidecar downloads.
 */

import type { SubtitleSearchResult, SubtitleDownload, SubtitleFlags } from "./types.js";
import type { SubtitleProviderAdapter } from "./providers.js";
import type { Logger } from "../lib/logger.js";
import { OpenSubtitlesAdapter, subtitleFileExtension } from "./opensubtitles.js";
import { WhydahError } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";
import { discoverSidecarFiles } from "../import/extensions.js";
import { normalizeLanguage } from "../scan/analyzer.js";
import { subtitleSidecarPath, writeSubtitleAtomic } from "./files.js";
import { basename, extname } from "node:path";

interface SearchSelection {
  mediaFileId: string;
  result: SubtitleSearchResult;
  expiresAt: number;
}

export class SubtitleService {
  private adapters = new Map<string, SubtitleProviderAdapter>();
  private selections = new Map<string, SearchSelection>();
  private queryCache = new Map<string, { results: SubtitleSearchResult[]; expiresAt: number }>();
  private inflight = new Map<string, Promise<SubtitleSearchResult[]>>();
  private providerChains = new Map<string, Promise<unknown>>();

  constructor(
    args: {
      logger?: Logger;
      apiKey?: string;
      downloadDir?: string;
      username?: string;
      password?: string;
    },
  ) {
    if (args.apiKey) {
      this.registerAdapter(new OpenSubtitlesAdapter({
        apiKey: args.apiKey,
        logger: args.logger,
        username: args.username,
        password: args.password,
      }));
    }
  }

  registerAdapter(adapter: SubtitleProviderAdapter): void {
    this.adapters.set(adapter.id, adapter);
  }

  /** Atomically replaces provider adapters after configuration changes. */
  replaceAdapters(adapters: SubtitleProviderAdapter[]): void {
    this.adapters = new Map(adapters.map((adapter) => [adapter.id, adapter]));
    this.selections.clear();
    this.queryCache.clear();
  }

  clearAdapters(): void {
    this.replaceAdapters([]);
  }

  getProvider(id: string): SubtitleProviderAdapter | undefined {
    return this.adapters.get(id);
  }

  async testProvider(id: string): Promise<void> {
    const adapter = this.requireProvider(id);
    await this.serialize(id, () => adapter.test());
  }

  /** Search for subtitles, coalescing identical requests and caching briefly. */
  async search(opts: {
    imdbId?: string;
    tmdbId?: number;
    tvdbId?: number;
    title?: string;
    year?: number;
    seasonNumber?: number;
    episodeNumber?: number;
    language: string;
    videoHash?: string;
    videoSize?: number;
    providerId?: string;
  }): Promise<SubtitleSearchResult[]> {
    const adapter = opts.providerId ? this.requireProvider(opts.providerId) : this.adapters.values().next().value;
    if (!adapter) throw new WhydahError("no_subtitle_providers", "No subtitle providers configured", { status: 400 });
    const key = JSON.stringify([adapter.id, opts]);
    const cached = this.queryCache.get(key);
    if (cached && cached.expiresAt > Date.now()) return cached.results;
    const pending = this.inflight.get(key);
    if (pending) return pending;

    const request = this.serialize(adapter.id, () => adapter.search({ ...opts, language: opts.language }))
      .then((results) => {
        this.queryCache.set(key, { results, expiresAt: Date.now() + 15 * 60_000 });
        return results;
      })
      .finally(() => this.inflight.delete(key));
    this.inflight.set(key, request);
    return request;
  }

  /** Stores normalized search results under opaque IDs for exact selection. */
  cacheSearchResults(mediaFileId: string, results: SubtitleSearchResult[]): SubtitleSearchResult[] {
    const now = Date.now();
    for (const [id, selection] of this.selections) if (selection.expiresAt <= now) this.selections.delete(id);
    return results.map((result) => {
      const searchId = ulid();
      this.selections.set(searchId, { mediaFileId, result, expiresAt: now + 15 * 60_000 });
      return { ...result, searchId };
    });
  }

  resolveSearchResult(mediaFileId: string, searchId: string): SubtitleSearchResult {
    const selection = this.selections.get(searchId);
    if (!selection || selection.expiresAt <= Date.now()) {
      throw new WhydahError("subtitle_search_expired", "This subtitle search has expired; search again", { status: 400 });
    }
    if (selection.mediaFileId !== mediaFileId) {
      throw new WhydahError("subtitle_target_mismatch", "The selected subtitle belongs to a different media file", { status: 400 });
    }
    return selection.result;
  }

  /** Downloads the exact selected result and atomically commits its sidecar. */
  async download(
    result: SubtitleSearchResult,
    mediaPath: string,
    opts?: {
      language?: string;
      flags?: SubtitleFlags[];
      replace?: boolean;
    },
  ): Promise<{ path: string; subtitle: SubtitleDownload }> {
    const adapter = this.requireProvider(result.providerId);
    const selectedFileId = result.fileId ?? result.id;
    const download = await this.serialize(adapter.id, () => adapter.download(String(selectedFileId), result.providerId));

    const extension = subtitleFileExtension(download.fileName, download.format || result.format);
    const language = opts?.language ?? result.language;
    const flags = [...new Set(opts?.flags ?? result.flags)];
    const subtitleName = subtitleSidecarPath(mediaPath, language, extension, flags);

    const response = await fetch(download.downloadUrl, { signal: AbortSignal.timeout(30_000) });
    if (!response.ok) {
      throw new WhydahError("subtitle_download", `Failed to download subtitle: HTTP ${response.status}`, { status: 502 });
    }
    const bytes = Buffer.from(await response.arrayBuffer());
    if (bytes.length === 0) throw new WhydahError("subtitle_download", "The downloaded subtitle is empty", { status: 502 });
    if (bytes.length > 64 * 1024 * 1024) {
      throw new WhydahError("subtitle_download", "The downloaded subtitle exceeds the 64 MB limit", { status: 400 });
    }

    await writeSubtitleAtomic(subtitleName, bytes, opts?.replace);
    return { path: subtitleName, subtitle: download };
  }

  /** Searches and downloads the best eligible result for a media file. */
  async autoDownload(
    item: {
      id: string;
      imdbId?: string;
      tmdbId?: number;
      tvdbId?: number;
      title?: string;
      year?: number;
      seasonNumber?: number;
      episodeNumber?: number;
    },
    mediaPath: string,
    opts: {
      language: string;
      providerId?: string;
      hearingImpaired?: "any" | "only" | "never";
      forced?: "any" | "only" | "never";
    },
  ): Promise<{ path: string; subtitle: SubtitleDownload; result: SubtitleSearchResult } | null> {
    if (await this.checkExistingSubtitles(mediaPath, opts.language)) return null;
    const results = await this.search({
      ...item,
      language: opts.language,
      providerId: opts.providerId,
    });
    if (results.length === 0) return null;
    const ranked = scoreSubtitleResults(results, {
      mediaName: basename(mediaPath),
      hearingImpaired: opts.hearingImpaired,
      forced: opts.forced,
    });
    const selected = ranked[0]!;
    const downloaded = await this.download(selected, mediaPath, { language: opts.language });
    return { ...downloaded, result: selected };
  }

  /** Checks sidecars in the video folder and common Subs/Subtitles directories. */
  async checkExistingSubtitles(mediaPath: string, language: string): Promise<boolean> {
    const normalized = normalizeLanguage(language);
    const videoBase = basename(mediaPath, extname(mediaPath));
    for (const path of await discoverSidecarFiles(mediaPath)) {
      const name = basename(path);
      const extension = extname(name);
      const tags = name.slice(videoBase.length + 1, name.length - extension.length).split(".");
      if (tags.some((tag) => normalizeLanguage(tag) === normalized)) return true;
    }
    return false;
  }

  listProviders(): { id: string; name: string; enabled: boolean }[] {
    return Array.from(this.adapters.values()).map((adapter) => ({ id: adapter.id, name: adapter.name, enabled: true }));
  }

  private requireProvider(id: string): SubtitleProviderAdapter {
    const adapter = this.adapters.get(id);
    if (!adapter) throw new WhydahError("subtitle_provider_not_found", `Subtitle provider ${id} not found`, { status: 400 });
    return adapter;
  }

  private async serialize<T>(providerId: string, fn: () => Promise<T>): Promise<T> {
    const previous = this.providerChains.get(providerId) ?? Promise.resolve();
    const run = previous.catch(() => undefined).then(fn);
    this.providerChains.set(providerId, run.then(() => undefined, () => undefined));
    return run;
  }
}

/** Deterministic scoring shared by automatic wanted searches and upgrades. */
export function scoreSubtitleResults(
  results: SubtitleSearchResult[],
  opts: {
    mediaName?: string;
    hearingImpaired?: "any" | "only" | "never";
    forced?: "any" | "only" | "never";
  } = {},
): SubtitleSearchResult[] {
  const mediaTokens = tokenize(opts.mediaName ?? "");
  return results
    .map((result) => {
      const hearingImpaired = !!result.hearingImpaired || result.flags.includes("sdh") || result.flags.includes("cc");
      const forced = !!result.foreignPartsOnly || result.flags.includes("forced");
      let score = (result.score ?? 0) * 10 + Math.log10((result.downloadCount ?? 0) + 1) * 5;
      const releaseTokens = tokenize(result.release ?? result.fileName ?? result.movieName);
      const overlap = mediaTokens.filter((token) => releaseTokens.includes(token)).length;
      score += overlap * 8;
      if (opts.hearingImpaired === "only") score += hearingImpaired ? 40 : -100;
      if (opts.hearingImpaired === "never" && hearingImpaired) score -= 50;
      if (opts.forced === "only") score += forced ? 40 : -100;
      if (opts.forced === "never" && forced) score -= 50;
      if (result.aiTranslated || result.machineTranslated) score -= 20;
      return { ...result, score: Math.round(score * 100) / 100 };
    })
    .sort((a, b) => (b.score ?? 0) - (a.score ?? 0) || (b.downloadCount ?? 0) - (a.downloadCount ?? 0));
}

function tokenize(value: string): string[] {
  return [...new Set(value.toLowerCase().match(/[a-z0-9]+/g)?.filter((part) => part.length > 1) ?? [])];
}
