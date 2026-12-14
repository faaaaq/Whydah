/**
 * Subtitles type definitions.
 */

export type SubtitleProviderKind = "opensubtitles" | "custom";

export interface SubtitleDownload {
  /** Language code (ISO 639-1). */
  language: string;
  /** File format: srt, ass, vtt, etc. */
  format: string;
  /** Forced, SDH, or other flags detected. */
  flags: SubtitleFlags[];
  /** Direct download URL for the subtitle file. */
  downloadUrl: string;
  /** Provider-specific identifier. */
  providerId: string;
  fileName?: string;
  requests?: number;
  remaining?: number;
  message?: string;
  resetTime?: string;
  resetTimeUtc?: string;
}

export interface SubtitleProvider {
  id: string;
  name: string;
  kind: SubtitleProviderKind;
  apiKeyEnc?: string;
  enabled: boolean;
  settings?: Record<string, unknown>;
}

export interface SubtitleSearchResult {
  /** Provider subtitle identifier. */
  id: string;
  providerId: string;
  /** Provider file identifier used by the download endpoint. */
  fileId?: number;
  /** Opaque server-side search selection identifier. */
  searchId?: string;
  fileName?: string;
  release?: string;
  language: string;
  format: string;
  flags: SubtitleFlags[];
  movieName: string;
  movieYear?: number;
  seasonNumber?: number;
  episodeNumber?: number;
  downloadCount?: number;
  score?: number;
  hearingImpaired?: boolean;
  foreignPartsOnly?: boolean;
  aiTranslated?: boolean;
  machineTranslated?: boolean;
  videoHash?: string;
  bytes: number;
  downloadUrl: string;
}

export type SubtitleFlags = "forced" | "sdh" | "cc" | "default";

export interface OpenSubtitlesConfig {
  apiKey: string;
  languages: string[];
  minScore: number;
}

export interface SubtitleServiceConfig {
  providers: SubtitleProvider[];
  defaultLanguage: string;
  autoDownload: boolean;
}
