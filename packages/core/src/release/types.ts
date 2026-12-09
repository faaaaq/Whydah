/**
 * Canonical release model. Everything downstream (matching, scoring, custom
 * formats, decisions, UI) works on this shape — never on indexer-specific
 * objects.
 */

export type MediaType = "movie" | "series" | "anime";

export type Source =
  | "bluray"
  | "webdl"
  | "webrip"
  | "hdtv"
  | "dvd"
  | "remux"
  | "hdcam"
  | "telesync"
  | "sdtv"
  | "unknown";

export type Resolution = 2160 | 1080 | 720 | 480 | 0;

export type VideoCodec = "x265" | "x264" | "av1" | "xvid" | "mpeg2" | "vc1" | "unknown";

export type AudioCodec =
  | "truehd"
  | "dts-hd"
  | "dts"
  | "eac3"
  | "ac3"
  | "flac"
  | "aac"
  | "opus"
  | "mp3"
  | "pcm"
  | "unknown";

export type HdrFormat = "dolby_vision" | "hdr10_plus" | "hdr10" | "hlg" | "sdr";

export type AudioLanguageEvidence = {
  language: string; // ISO 639-1 where known, or 'ja', 'en', 'multi'
  source: "title" | "indexer" | "analysis" | "stream";
  confidence: "verified" | "likely" | "unknown";
  detail?: string;
};

export interface ParsedRelease {
  /** Original release name. */
  title: string;
  /** Cleaned content title (no group/quality). */
  cleanTitle: string;
  year?: number;
  mediaType: MediaType;
  season?: number;
  episodes: number[];
  /** Absolute episode number (anime) when the release uses it. */
  absoluteEpisodes: number[];
  isSeasonPack: boolean;
  isBatch: boolean;
  isCompleteSeries: boolean;
  edition?: string;
  resolution: Resolution;
  source: Source;
  videoCodec: VideoCodec;
  audioCodec: AudioCodec;
  audioChannels?: string;
  hdr: HdrFormat;
  isRemux: boolean;
  isProper: boolean;
  isRepack: boolean;
  isReal: boolean;
  isUncensored?: boolean;
  isCensored?: boolean;
  isDualAudio: boolean;
  isMultiAudio: boolean;
  /** Languages detected from the release name, with evidence. */
  audioLanguages: AudioLanguageEvidence[];
  subtitleLanguages: string[];
  releaseGroup?: string;
  container?: string;
  /** Release page / download link metadata carried from the indexer. */
  sizeBytes: number;
  publishDate?: number;
  downloadUrl?: string;
  infoHash?: string;
  magnetUrl?: string;
  nzbUrl?: string;
  indexerId?: string;
  indexerName?: string;
  indexerFlags?: string[];
  categories?: number[];
  freeleech: boolean;
  /** Raw attributes from the indexer (size, grabs, seeders…). */
  attributes?: Record<string, string>;
}
