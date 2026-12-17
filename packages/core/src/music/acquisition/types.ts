/** External audio source contract (Tidal, YouTube) and candidate types. */

export interface AudioCandidate {
  id: string;
  title: string;
  channel: string;
  durationSeconds: number;
}

export interface AudioFile {
  path: string;
  format: string;
}

export interface AudioInspection {
  kind: "track" | "album";
  title: string;
  channel: string;
  entries: AudioCandidate[];
}

export interface AudioSource {
  readonly name: string;
  available(): Promise<boolean>;
  search(query: string, limit: number): Promise<AudioCandidate[]>;
  download(id: string, directory: string, format?: string): Promise<AudioFile>;
  inspect?(rawUrl: string): Promise<AudioInspection>;
  owns(id: string): boolean;
}

export interface AudioMatchRequest {
  title: string;
  artist: string;
  version?: string;
  durationMs?: number;
}

export interface CandidateDecision {
  candidate: AudioCandidate;
  score: number;
  reasons: string[];
  eligible: boolean;
  durationDifferenceSeconds?: number;
}

export interface CandidateSelection {
  chosen: AudioCandidate | null;
  reason: string;
  decisions: CandidateDecision[];
}

export interface AcquireTrackInput {
  targetAlbumId?: string;
  targetTrackId?: string;
  recordingId?: string;
  trackMusicBrainzId?: string;
  releaseGroupId?: string;
  title: string;
  artist: string;
  album?: string;
  albumArtist?: string;
  year?: number | null;
  trackNumber?: number;
  discNumber?: number;
  durationMs?: number;
  coverUrl?: string;
  sourceUrl?: string;
  searchQuery?: string;
}

export type AudioSourcePreference = "" | "tidal" | "youtube";
