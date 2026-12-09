import type { MediaType, ParsedRelease } from "../release/types.js";

/** Indexer capability model — not every indexer supports every search. */
export interface IndexerCaps {
  search: boolean;
  tvSearch: boolean;
  movieSearch: boolean;
  musicSearch: boolean;
  bookSearch: boolean;
  animeSearch?: boolean;
  tvRss: boolean;
  movieRss: boolean;
  /** Supported categories (newznab-style numeric ids). */
  categories: number[];
  limits?: { default: number; max: number };
  searchParams?: string[];
}

/**
 * Indexer kinds:
 *  - `torznab` / `newznab`: any API-compatible indexer (a proxy is optional)
 *  - `nyaa`: native Nyaa.si HTML/RSS adapter
 *  - `iptorrents`: native IPTorrents session adapter
 *  - `custom`: reserved for user-supplied definitions
 */
export type IndexerKind = "torznab" | "newznab" | "nyaa" | "iptorrents" | "custom";

/** Secrets never leave the server; stored encrypted, decrypted only for adapters. */
export interface IndexerSecrets {
  password?: string;
  cookies?: string;
  passkey?: string;
  rssUrl?: string;
}

export interface IndexerConfig {
  id: string;
  name: string;
  kind: IndexerKind;
  baseUrl: string;
  apiKey?: string;
  categories?: Record<string, number[]> | null;
  priority: number;
  enabled: boolean;
  enableMovies: boolean;
  enableTv: boolean;
  enableAnime: boolean;
  /** Non-secret adapter settings (base URL overrides, category, username…). */
  settings?: Record<string, unknown> | null;
  /** Internal only: populated by the service for adapters, never serialized. */
  secretSettings?: IndexerSecrets;
}

export interface IndexerSearchRequest {
  query?: string;
  /** Series searches use SxxEyy; anime searches use absolute numbering. */
  mediaType?: MediaType;
  imdbId?: string;
  tvdbId?: number | string;
  tmdbId?: number | string;
  anidbId?: string;
  season?: number;
  episode?: number;
  categories?: number[];
  limit?: number;
  offset?: number;
  /** Absolute episode number for anime searches. */
  absoluteEpisode?: number;
  /** Manual pack search: bias the query toward complete-series or season packs. */
  packType?: "series" | "season";
  signal?: AbortSignal;
}

/** Normalized indexer result. Convert with `toParsedRelease` before evaluation. */
export interface IndexerResult {
  title: string;
  guid: string;
  downloadUrl?: string;
  infoUrl?: string;
  magnetUrl?: string;
  infoHash?: string;
  size: number;
  publishDate: number;
  categories: number[];
  indexerId: string;
  indexerName: string;
  indexerPriority: number;
  seeders?: number;
  leechers?: number;
  grabs?: number;
  freeleech: boolean;
  flags: string[];
  attributes: Record<string, string>;
}

export interface IndexerAdapter {
  test(): Promise<{ ok: boolean; caps?: IndexerCaps; error?: string }>;
  caps(): Promise<IndexerCaps>;
  search(request: IndexerSearchRequest): Promise<IndexerResult[]>;
  /** Latest releases from the RSS endpoint (announcement poller). */
  rss(categories?: number[], signal?: AbortSignal): Promise<IndexerResult[]>;
  /** Optional: resolves a result into a parsed release with known titles. */
  toRelease?(result: IndexerResult, knownTitles?: string[]): ParsedRelease;
  /**
   * Optional: downloads the torrent with the indexer's own session. Private
   * trackers reject anonymous .torrent requests, so the app fetches the file
   * and hands the bytes to the download client.
   */
  fetchTorrent?(url: string): Promise<Uint8Array>;
  /**
   * Optional: finds the tracker's own result for a release discovered without
   * a download link (IRC announce lines). Used to obtain a magnet/torrent URL.
   */
  resolveByTitle?(title: string): Promise<IndexerResult | null>;
}
