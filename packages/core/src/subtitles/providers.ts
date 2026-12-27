import type { SubtitleSearchResult, SubtitleDownload } from "./types.js";

export interface SubtitleProviderAdapter {
  id: string; name: string;
  search(opts: { imdbId?: string; tmdbId?: number; tvdbId?: number; title?: string; year?: number; language: string; seasonNumber?: number; episodeNumber?: number; videoHash?: string; videoSize?: number; }): Promise<SubtitleSearchResult[]>;
  download(id: string, providerId: string): Promise<SubtitleDownload>;
  test(): Promise<void>;
}
