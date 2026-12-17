import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import { normalizeArtistName, normalizeMatchName, trimArticle } from "./normalize.js";

type Row = Record<string, unknown>;

export interface ArtistTopTrack {
  position: number;
  title: string;
  artist: string;
  album: string;
  albumArtist: string;
  durationMs: number;
  coverUrl: string;
  searchQuery: string;
  inLibrary: boolean;
  fileId: string | null;
  trackId: string | null;
  albumId: string | null;
  provider: "deezer" | "itunes";
}

export interface ArtistTopTracksResult {
  artistId: string;
  artistName: string;
  provider: "deezer" | "itunes" | "none";
  tracks: ArtistTopTrack[];
  message: string;
}

function stripFeaturedCredit(title: string): string {
  return title.replace(/\s*[\(\[](?:feat\.?|ft\.?|featuring)\s+[^\)\]]+[\)\]]\s*$/i, "").trim();
}

function titleKey(title: string): string {
  return normalizeMatchName(stripFeaturedCredit(title));
}

function articleFold(name: string): string {
  return trimArticle(normalizeArtistName(name));
}

function sameArtist(candidate: string, target: string): boolean {
  const targetKey = normalizeArtistName(target);
  const candidateKey = normalizeArtistName(candidate);
  if (!targetKey || !candidateKey) return false;
  if (targetKey === candidateKey) return true;
  if (targetKey === "various artists" || candidateKey === "various artists") return false;
  return trimArticle(targetKey) === trimArticle(candidateKey);
}

interface DeezerArtist {
  id?: number;
  name?: string;
}

interface DeezerTrack {
  id?: number;
  title?: string;
  duration?: number;
  artist?: { name?: string };
  album?: { title?: string; cover_xl?: string; cover_big?: string; cover_medium?: string };
}

/**
 * Resolves an artist's popular tracks from Deezer (top list), falling back to
 * the US iTunes search catalog. Every returned track is annotated with the
 * local track/file that already satisfies it, so the UI can offer downloads
 * only for the missing ones.
 */
export class MusicArtistDiscovery {
  constructor(
    private readonly deps: { db: Db; logger?: Logger; fetchImpl?: typeof fetch },
  ) {}

  private get db(): Db {
    return this.deps.db;
  }

  private async fetchJson<T>(url: string, timeoutMs = 15_000): Promise<T | null> {
    const fetchImpl = this.deps.fetchImpl ?? fetch;
    try {
      const response = await fetchImpl(url, {
        headers: { "user-agent": "Whydah/1.2", accept: "application/json" },
        signal: AbortSignal.timeout(timeoutMs),
      });
      if (!response.ok) return null;
      return (await response.json()) as T;
    } catch (err) {
      this.deps.logger?.warn({ err, url }, "music artist discovery request failed");
      return null;
    }
  }

  private async localTracks(artistId: string): Promise<Map<string, { fileId: string | null; trackId: string; albumId: string }>> {
    const rows = await this.db.raw.all<Row>(
      `SELECT t.id AS track_id, t.title, t.album_id,
         (SELECT f.id FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary' ORDER BY f.id LIMIT 1) AS file_id
       FROM music_tracks t JOIN music_albums al ON al.id = t.album_id
       WHERE al.artist_id = ?`,
      [artistId],
    );
    const map = new Map<string, { fileId: string | null; trackId: string; albumId: string }>();
    for (const row of rows) {
      const key = titleKey(String(row.title ?? ""));
      if (!key) continue;
      const existing = map.get(key);
      const fileId = row.file_id ? String(row.file_id) : null;
      if (!existing || (!existing.fileId && fileId)) {
        map.set(key, { fileId, trackId: String(row.track_id), albumId: String(row.album_id) });
      }
    }
    return map;
  }

  private async deezerArtist(artistName: string, catalogAlbumTitles: Set<string>): Promise<DeezerArtist | null> {
    const search = await this.fetchJson<{ data?: DeezerArtist[] }>(
      `https://api.deezer.com/search/artist?q=${encodeURIComponent(artistName)}&limit=10`,
    );
    const exact = (search?.data ?? []).filter((candidate) => candidate.name && sameArtist(candidate.name, artistName));
    if (exact.length === 0) return null;
    if (exact.length === 1 || catalogAlbumTitles.size === 0) return exact[0]!;
    // Several same-named artists: prefer the one whose albums carry our catalog titles.
    let best: DeezerArtist | null = null;
    let bestScore = 0;
    for (const candidate of exact.slice(0, 3)) {
      if (!candidate.id) continue;
      const albums = await this.fetchJson<{ data?: Array<{ title?: string }> }>(
        `https://api.deezer.com/artist/${candidate.id}/albums?limit=100`,
      );
      const score = (albums?.data ?? []).filter((album) => album.title && catalogAlbumTitles.has(normalizeMatchName(album.title))).length;
      if (score > bestScore) {
        best = candidate;
        bestScore = score;
      }
    }
    return best ?? exact[0]!;
  }

  private async deezerTopTracks(artistName: string, catalogAlbumTitles: Set<string>, limit: number): Promise<ArtistTopTrack[]> {
    const artist = await this.deezerArtist(artistName, catalogAlbumTitles);
    if (!artist?.id) return [];
    const top = await this.fetchJson<{ data?: DeezerTrack[] }>(`https://api.deezer.com/artist/${artist.id}/top?limit=${Math.min(limit, 100)}`);
    const seen = new Set<string>();
    const tracks: ArtistTopTrack[] = [];
    for (const item of top?.data ?? []) {
      const title = String(item.title ?? "").trim();
      const key = titleKey(title);
      if (!title || !key || seen.has(key)) continue;
      seen.add(key);
      const albumArtist = String(item.artist?.name ?? artist.name ?? artistName).trim() || artistName;
      if (!sameArtist(albumArtist, artistName) && !sameArtist(String(item.artist?.name ?? ""), artistName)) continue;
      tracks.push({
        position: tracks.length + 1,
        title,
        artist: albumArtist,
        album: String(item.album?.title ?? ""),
        albumArtist,
        durationMs: Math.round((Number(item.duration ?? 0) || 0) * 1000),
        coverUrl: String(item.album?.cover_xl ?? item.album?.cover_big ?? item.album?.cover_medium ?? ""),
        searchQuery: `${artistName} ${title}`.trim(),
        inLibrary: false,
        fileId: null,
        trackId: null,
        albumId: null,
        provider: "deezer",
      });
      if (tracks.length >= limit) break;
    }
    return tracks;
  }

  private async itunesTopTracks(artistName: string, limit: number): Promise<ArtistTopTrack[]> {
    const search = await this.fetchJson<{
      results?: Array<{
        trackName?: string;
        artistName?: string;
        collectionName?: string;
        trackTimeMillis?: number;
        artworkUrl100?: string;
      }>;
    }>(
      `https://itunes.apple.com/search?term=${encodeURIComponent(artistName)}&entity=musicTrack&attribute=artistTerm&limit=${Math.min(Math.max(limit, 1), 100)}&country=US`,
    );
    const seen = new Set<string>();
    const tracks: ArtistTopTrack[] = [];
    for (const item of search?.results ?? []) {
      const title = String(item.trackName ?? "").trim();
      const itemArtist = String(item.artistName ?? "").trim();
      const key = titleKey(title);
      if (!title || !key || seen.has(key) || !sameArtist(itemArtist, artistName)) continue;
      seen.add(key);
      const artwork = String(item.artworkUrl100 ?? "").replace(/\/\d+x\d+bb\./, "/600x600bb.");
      tracks.push({
        position: tracks.length + 1,
        title,
        artist: itemArtist,
        album: String(item.collectionName ?? ""),
        albumArtist: itemArtist,
        durationMs: Math.round(Number(item.trackTimeMillis ?? 0) || 0),
        coverUrl: artwork,
        searchQuery: `${artistName} ${title}`.trim(),
        inLibrary: false,
        fileId: null,
        trackId: null,
        albumId: null,
        provider: "itunes",
      });
      if (tracks.length >= limit) break;
    }
    return tracks;
  }

  /** Popular tracks for an artist, annotated with local availability. */
  async topTracks(artistId: string, limit = 50): Promise<ArtistTopTracksResult> {
    const artist = await this.db.raw.get<{ id: string; name: string }>(`SELECT id, name FROM music_artists WHERE id = ?`, [artistId]);
    if (!artist) return { artistId, artistName: "", provider: "none", tracks: [], message: "Artist not found." };
    const albumRows = await this.db.raw.all<{ title: string }>(`SELECT title FROM music_albums WHERE artist_id = ?`, [artistId]);
    const catalogAlbumTitles = new Set(albumRows.map((row) => normalizeMatchName(row.title)).filter(Boolean));
    const local = await this.localTracks(artistId);
    const capped = Math.min(Math.max(limit, 1), 100);

    let provider: "deezer" | "itunes" | "none" = "deezer";
    let tracks = await this.deezerTopTracks(artist.name, catalogAlbumTitles, capped);
    if (tracks.length === 0) {
      provider = "itunes";
      tracks = await this.itunesTopTracks(artist.name, capped);
    }
    if (tracks.length === 0) {
      return {
        artistId,
        artistName: artist.name,
        provider: "none",
        tracks: [],
        message: "No popular-track list could be resolved from Deezer or iTunes for this artist.",
      };
    }
    for (const track of tracks) {
      const match = local.get(titleKey(track.title));
      if (match) {
        track.inLibrary = !!match.fileId;
        track.fileId = match.fileId;
        track.trackId = match.trackId;
        track.albumId = match.albumId;
      }
    }
    void articleFold;
    return {
      artistId,
      artistName: artist.name,
      provider,
      tracks,
      message: `Resolved ${tracks.length} popular tracks from ${provider === "deezer" ? "Deezer" : "iTunes"}.`,
    };
  }
}
