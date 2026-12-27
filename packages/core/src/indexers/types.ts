import type { MediaType, ParsedRelease } from "../release/types.js";

export interface IndexerCaps { search: boolean; tvSearch: boolean; movieSearch: boolean; musicSearch: boolean; bookSearch: boolean; animeSearch?: boolean; tvRss: boolean; movieRss: boolean; categories: number[]; limits?: { default: number; max: number }; searchParams?: string[]; }
export type IndexerKind = "torznab" | "newznab" | "nyaa" | "iptorrents" | "custom";
export interface IndexerSecrets { password?: string; cookies?: string; passkey?: string; rssUrl?: string; }
export interface IndexerConfig { id: string; name: string; kind: IndexerKind; baseUrl: string; apiKey?: string; categories?: Record<string, number[]> | null; priority: number; enabled: boolean; enableMovies: boolean; enableTv: boolean; enableAnime: boolean; settings?: Record<string, unknown> | null; secretSettings?: IndexerSecrets; }
export interface IndexerSearchRequest { query?: string; mediaType?: MediaType; imdbId?: string; tvdbId?: number | string; tmdbId?: number | string; anidbId?: string; season?: number; episode?: number; categories?: number[]; limit?: number; offset?: number; absoluteEpisode?: number; packType?: "series" | "season"; signal?: AbortSignal; }
export interface IndexerResult { title: string; guid: string; downloadUrl?: string; infoUrl?: string; magnetUrl?: string; infoHash?: string; size: number; publishDate: number; categories: number[]; indexerId: string; indexerName: string; indexerPriority: number; seeders?: number; leechers?: number; grabs?: number; freeleech: boolean; flags: string[]; attributes: Record<string, string>; }
export interface IndexerAdapter {
  test(): Promise<{ ok: boolean; caps?: IndexerCaps; error?: string }>; caps(): Promise<IndexerCaps>; search(request: IndexerSearchRequest): Promise<IndexerResult[]>; rss(categories?: number[], signal?: AbortSignal): Promise<IndexerResult[]>; toRelease?(result: IndexerResult, knownTitles?: string[]): ParsedRelease; fetchTorrent?(url: string): Promise<Uint8Array>; resolveByTitle?(title: string): Promise<IndexerResult | null>;
}
