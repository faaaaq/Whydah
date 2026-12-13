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
  id: string;
  providerId: string;
  language: string;
  format: string;
  flags: SubtitleFlags[];
  movieName: string;
  movieYear?: number;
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