/** Row shapes and shared domain types for the music module. */

export interface MusicArtist {
  id: string;
  musicbrainzId: string;
  name: string;
  sortName: string;
  disambiguation: string;
  country: string;
  artistType: string;
  overview: string;
  imageUrl: string;
  monitored: boolean;
  status: "missing" | "available";
  createdAt: number;
  updatedAt: number;
}

export interface MusicAlbum {
  id: string;
  artistId: string;
  musicbrainzId: string;
  title: string;
  primaryType: string;
  secondaryTypes: string;
  year: number | null;
  releaseDate: string;
  coverUrl: string;
  monitored: boolean;
  status: "missing" | "available";
  downloadProfile: string | null;
  allowLossless: boolean | null;
  minBitrate: number | null;
  preferredFormats: string[] | null;
  revision: number;
  createdAt: number;
  updatedAt: number;
}

export interface MusicTrack {
  id: string;
  albumId: string;
  musicbrainzId: string;
  recordingId: string;
  disc: number;
  number: number;
  title: string;
  durationMs: number;
  /** MediaMonkey-compatible rating from 0–100 (half-star = 10). */
  rating?: number;
  createdAt: number;
  updatedAt: number;
}

export interface MusicFile {
  id: string;
  artistId: string;
  albumId: string;
  trackId: string | null;
  root: string;
  relativePath: string;
  sizeBytes: number;
  sha256: string;
  format: string;
  bitrate: number;
  sampleRate: number;
  channels: number;
  durationMs: number;
  tagJson: string;
  importedAt: number;
  origin: string;
  sourceName: string;
  variantRole: "primary" | "archive" | "variant";
  variantProfile: string;
}

export interface ScanFileRow {
  id: string;
  scanId: string;
  root: string;
  relativePath: string;
  sizeBytes: number;
  modifiedAt: number;
  sha256: string;
  format: string;
  durationMs: number;
  bitrate: number;
  sampleRate: number;
  channels: number;
  tagArtist: string;
  tagAlbumArtist: string;
  tagAlbum: string;
  tagTitle: string;
  tagTrack: number | null;
  tagDisc: number | null;
  tagYear: number | null;
  tagMusicbrainzArtist: string;
  tagMusicbrainzAlbum: string;
  tagMusicbrainzReleaseGroup: string;
  tagMusicbrainzTrack: string;
  tagMusicbrainzRecording: string;
  tagJson: string;
  artistId: string | null;
  albumId: string | null;
  trackId: string | null;
  ambiguous: boolean;
  state: "matched" | "unresolved" | "registered" | "skipped";
  error: string;
}

export interface ScanRow {
  id: string;
  roots: string[];
  state: "scanning" | "review" | "completed" | "failed" | "cancelled";
  fullScan: boolean;
  phase: string;
  progressTotal: number;
  progressDone: number;
  currentPath: string;
  message: string;
  fileCount: number;
  matchedCount: number;
  unresolvedCount: number;
  registeredCount: number;
  skippedCount: number;
  request: string;
  requestedAt: number | null;
  workOwner: string;
  workUntil: number | null;
  error: string;
  createdAt: number;
  updatedAt: number;
}

/** Probe result for a single audio file. */
export interface TagDocument {
  format: string;
  durationMs: number;
  bitrate: number;
  sampleRate: number;
  channels: number;
  artist: string;
  albumArtist: string;
  album: string;
  title: string;
  track: number | null;
  trackTotal: number | null;
  disc: number | null;
  discTotal: number | null;
  year: number | null;
  musicbrainzArtistId: string;
  musicbrainzAlbumArtistId: string;
  musicbrainzAlbumId: string;
  musicbrainzReleaseGroupId: string;
  musicbrainzTrackId: string;
  musicbrainzRecordingId: string;
  raw: Record<string, string>;
  parserVersion: number;
}

export const TAG_PARSER_VERSION = 2;

/** Fields we can rewrite in a file; genuine MB ids only. */
export interface TagWriteFields {
  artist?: string;
  albumArtist?: string;
  album?: string;
  title?: string;
  track?: number;
  trackTotal?: number;
  disc?: number;
  discTotal?: number;
  year?: number | null;
  musicbrainzArtistId?: string;
  musicbrainzAlbumId?: string;
  musicbrainzReleaseGroupId?: string;
  musicbrainzTrackId?: string;
  musicbrainzRecordingId?: string;
}

export const AUDIO_EXTENSIONS = new Set([
  ".mp3", ".flac", ".m4a", ".mp4", ".ogg", ".opus", ".wav", ".aiff", ".aif", ".wma", ".alac",
]);

export const MUSIC_PREFERENCES_DEFAULTS = {
  allowLossless: true,
  minBitrate: 0,
  preferredFormats: ["FLAC", "ALAC", "MP3"],
  downloadProfile: "original",
  streamingQuality: "balanced" as const,
};
