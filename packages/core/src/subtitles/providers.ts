/**
 * Subtitle provider adapters.
 */

import type { SubtitleSearchResult, SubtitleDownload } from "./types.js";

export interface SubtitleProviderAdapter {
  id: string;
  name: string;
  /** Search for subtitles for a given item. */
  search(opts: {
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
    /** Language preference (ISO 639-1). */
    language: string;
    seasonNumber?: number;
    episodeNumber?: number;
    /** Video file hash (OpenSubtitles). */
    videoHash?: string;
    /** Video file size in bytes. */
    videoSize?: number;
  }): Promise<SubtitleSearchResult[]>;

  /** Download a subtitle by its provider ID. */
  download(id: string, providerId: string): Promise<SubtitleDownload>;

  /** Test provider connection. */
  test(): Promise<void>;
}