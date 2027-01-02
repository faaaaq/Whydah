import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import type { TidalTrackSearchItem } from "./acquisition/tidal.js";
import { normalizeArtistName, normalizeMatchName, stripFeaturedCredit, trimArticle } from "./normalize.js";
import { cachedMusicDiscovery, MUSIC_DISCOVERY_TTL_MS } from "./cache.js";
type Row = Record<string, unknown>;
export interface ArtistTopTrack {
  position: number; title: string; artist: string; album: string; albumArtist: string; durationMs: number;
  coverUrl: string; searchQuery: string; inLibrary: boolean; fileId: string | null; trackId: string | null; albumId: string | null;
  provider: "deezer" | "itunes";
}
export interface ArtistTopTracksResult { artistId: string; artistName: string; provider: "deezer" | "itunes" | "none"; tracks: ArtistTopTrack[]; message: string; }
export interface ArtistSongTrack {
  position: number; title: string; artist: string; album: string; albumArtist: string; durationMs: number;
  coverUrl: string; sourceUrl: string; searchQuery: string; provider: "tidal" | "deezer";
  inLibrary: boolean; fileId: string | null; trackId: string | null; albumId: string | null;
}
export interface ArtistSongSearchResult { artistId: string; artistName: string; provider: "tidal" | "deezer" | "none"; tracks: ArtistSongTrack[]; message: string; }
type CachedTopTracks = Omit<ArtistTopTracksResult, "artistId" | "artistName">;
type CachedSongSearch = Omit<ArtistSongSearchResult, "artistId" | "artistName">;
function titleKey(title: string): string { return normalizeMatchName(stripFeaturedCredit(title)); }
function articleFold(name: string): string { return trimArticle(normalizeArtistName(name)); }
function sameArtist(candidate: string, target: string): boolean {
  const targetKey = normalizeArtistName(target);
  const candidateKey = normalizeArtistName(candidate);
  if (!targetKey || !candidateKey) return false;
  if (targetKey === candidateKey) return true;
  if (targetKey === "various artists" || candidateKey === "various artists") return false;
  return trimArticle(targetKey) === trimArticle(candidateKey);
}
function artistCreditsMatch(credit: string, target: string): boolean {
  if (sameArtist(credit, target)) return true;
  return credit.split(/\s*(?:,|&|\/|\bfeat\.?\b|\bft\.?\b|\bfeaturing\b)\s*/i).map((part) => part.trim()).filter(Boolean).some((part) => sameArtist(part, target));
}
function songQueryTokens(query: string): string[] {
  return normalizeMatchName(query).split(" ").filter((token) => token.length >= 2);
}
function songMatchesQuery(title: string, album: string, tokens: string[]): boolean {
  if (tokens.length === 0) return true;
  const haystack = normalizeMatchName(`${title} ${album}`);
  return tokens.every((token) => haystack.includes(token));
}
interface DeezerArtist { id?: number; name?: string; }
interface DeezerTrack {
  id?: number; title?: string; duration?: number; artist?: { name?: string };
  album?: { title?: string; cover_xl?: string; cover_big?: string; cover_medium?: string };
}
export class MusicArtistDiscovery {
  constructor(private readonly deps: { db: Db; logger?: Logger; fetchImpl?: typeof fetch; searchTidalTracks?: (query: string, limit: number) => Promise<TidalTrackSearchItem[]> },) {}
  private get db(): Db { return this.deps.db; }
  private async fetchJson<T>(url: string, timeoutMs = 15_000): Promise<T | null> {
    const fetchImpl = this.deps.fetchImpl ?? fetch;
    try {
      const response = await fetchImpl(url, { headers: { "user-agent": "Whydah/1.2", accept: "application/json" }, signal: AbortSignal.timeout(timeoutMs), });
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
    const search = await this.fetchJson<{ data?: DeezerArtist[] }>(`https://api.deezer.com/search/artist?q=${encodeURIComponent(artistName)}&limit=10`,);
    const exact = (search?.data ?? []).filter((candidate) => candidate.name && sameArtist(candidate.name, artistName));
    if (exact.length === 0) return null;
    if (exact.length === 1 || catalogAlbumTitles.size === 0) return exact[0]!;
    let best: DeezerArtist | null = null;
    let bestScore = 0;
    for (const candidate of exact.slice(0, 3)) {
      if (!candidate.id) continue;
      const albums = await this.fetchJson<{ data?: Array<{ title?: string }> }>(`https://api.deezer.com/artist/${candidate.id}/albums?limit=100`,);
      const score = (albums?.data ?? []).filter((album) => album.title && catalogAlbumTitles.has(normalizeMatchName(album.title))).length;
      if (score > bestScore) { best = candidate; bestScore = score; }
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
        position: tracks.length + 1, title, artist: albumArtist, album: String(item.album?.title ?? ""), albumArtist,
        durationMs: Math.round((Number(item.duration ?? 0) || 0) * 1000),
        coverUrl: String(item.album?.cover_xl ?? item.album?.cover_big ?? item.album?.cover_medium ?? ""),
        searchQuery: `${artistName} ${title}`.trim(), inLibrary: false, fileId: null, trackId: null, albumId: null, provider: "deezer",
      });
      if (tracks.length >= limit) break;
    }
    return tracks;
  }
  private async itunesTopTracks(artistName: string, limit: number): Promise<ArtistTopTrack[]> {
    const search = await this.fetchJson<{
      results?: Array<{ trackName?: string; artistName?: string; collectionName?: string; trackTimeMillis?: number; artworkUrl100?: string; }>;
    }>(`https://itunes.apple.com/search?term=${encodeURIComponent(artistName)}&entity=musicTrack&attribute=artistTerm&limit=${Math.min(Math.max(limit, 1), 100)}&country=US`,);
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
        position: tracks.length + 1, title, artist: itemArtist, album: String(item.collectionName ?? ""), albumArtist: itemArtist,
        durationMs: Math.round(Number(item.trackTimeMillis ?? 0) || 0), coverUrl: artwork, searchQuery: `${artistName} ${title}`.trim(),
        inLibrary: false, fileId: null, trackId: null, albumId: null, provider: "itunes",
      });
      if (tracks.length >= limit) break;
    }
    return tracks;
  }
  private async tidalSongSearch(artistName: string, query: string, limit: number): Promise<ArtistSongTrack[]> {
    if (!this.deps.searchTidalTracks) return [];
    const raw = await this.deps.searchTidalTracks(`${artistName} ${query}`.trim(), Math.min(Math.max(limit, 1), 25));
    const tokens = songQueryTokens(query);
    const seen = new Set<string>();
    const tracks: ArtistSongTrack[] = [];
    for (const item of raw) {
      if (!artistCreditsMatch(item.primaryArtist || item.artist, artistName)) continue;
      const title = item.title.trim();
      const key = titleKey(title);
      const dedupeKey = `${key}|${normalizeMatchName(item.album)}`;
      if (!title || !key || seen.has(dedupeKey) || !songMatchesQuery(title, item.album, tokens)) continue;
      seen.add(dedupeKey);
      const primary = item.primaryArtist || item.artist || artistName;
      tracks.push({
        position: tracks.length + 1, title, artist: item.artist || primary, album: item.album,
        albumArtist: item.albumArtist || primary, durationMs: item.durationMs, coverUrl: item.coverUrl,
        sourceUrl: `https://tidal.com/browse/track/${item.tidalId}`, searchQuery: `${artistName} ${title}`.trim(),
        provider: "tidal", inLibrary: false, fileId: null, trackId: null, albumId: null,
      });
      if (tracks.length >= limit) break;
    }
    return tracks;
  }
  private async deezerSongSearch(artistName: string, query: string, limit: number): Promise<ArtistSongTrack[]> {
    const raw = await this.fetchJson<{ data?: DeezerTrack[] }>(`https://api.deezer.com/search?q=${encodeURIComponent(`${artistName} ${query}`.trim())}&limit=${Math.min(Math.max(limit, 1), 25)}`);
    const tokens = songQueryTokens(query);
    const seen = new Set<string>();
    const tracks: ArtistSongTrack[] = [];
    for (const item of raw?.data ?? []) {
      const title = String(item.title ?? "").trim();
      const itemArtist = String(item.artist?.name ?? "").trim();
      const key = titleKey(title);
      if (!title || !key || !artistCreditsMatch(itemArtist, artistName)) continue;
      const album = String(item.album?.title ?? "");
      const dedupeKey = `${key}|${normalizeMatchName(album)}`;
      if (seen.has(dedupeKey) || !songMatchesQuery(title, album, tokens)) continue;
      seen.add(dedupeKey);
      tracks.push({
        position: tracks.length + 1, title, artist: itemArtist || artistName, album, albumArtist: itemArtist || artistName,
        durationMs: Math.round((Number(item.duration ?? 0) || 0) * 1000),
        coverUrl: String(item.album?.cover_xl ?? item.album?.cover_big ?? item.album?.cover_medium ?? ""),
        sourceUrl: "", searchQuery: `${artistName} ${title}`.trim(), provider: "deezer",
        inLibrary: false, fileId: null, trackId: null, albumId: null,
      });
      if (tracks.length >= limit) break;
    }
    return tracks;
  }
  async searchSongs(artistId: string, query: string, limit = 25, force = false): Promise<ArtistSongSearchResult> {
    const artist = await this.db.raw.get<{ id: string; name: string }>(`SELECT id, name FROM music_artists WHERE id = ?`, [artistId]);
    if (!artist) return { artistId, artistName: "", provider: "none", tracks: [], message: "Artist not found." };
    const trimmed = query.trim();
    if (trimmed.length < 2) return { artistId, artistName: artist.name, provider: "none", tracks: [], message: "Enter at least two characters." };
    const capped = Math.min(Math.max(limit, 1), 50);
    const providerResult = await cachedMusicDiscovery<CachedSongSearch>(
      this.db,
      `songs:${artistId}:${trimmed.toLowerCase()}:${capped}`,
      (value) => (value.tracks.length > 0 ? MUSIC_DISCOVERY_TTL_MS.search : MUSIC_DISCOVERY_TTL_MS.empty),
      force,
      async () => {
        let provider: "tidal" | "deezer" | "none" = "none";
        let tracks: ArtistSongTrack[] = [];
        if (this.deps.searchTidalTracks) {
          try { tracks = await this.tidalSongSearch(artist.name, trimmed, capped); } catch (err) { this.deps.logger?.warn({ err }, "TIDAL song search failed; falling back to Deezer"); }
          if (tracks.length > 0) provider = "tidal";
        }
        if (tracks.length === 0) {
          tracks = await this.deezerSongSearch(artist.name, trimmed, capped);
          if (tracks.length > 0) provider = "deezer";
        }
        if (tracks.length === 0) return { provider, tracks, message: `No songs found for "${trimmed}".` };
        return { provider, tracks, message: `Found ${tracks.length} song${tracks.length === 1 ? "" : "s"} from ${provider === "tidal" ? "TIDAL" : "Deezer"}.` };
      },
    );
    if (providerResult.tracks.length === 0) return { artistId, artistName: artist.name, ...providerResult };
    const local = await this.localTracks(artistId);
    const tracks = providerResult.tracks.map((track) => ({ ...track }));
    for (const track of tracks) {
      const match = local.get(titleKey(track.title));
      if (match) {
        track.inLibrary = !!match.fileId;
        track.fileId = match.fileId;
        track.trackId = match.trackId;
        track.albumId = match.albumId;
      }
    }
    return { artistId, artistName: artist.name, provider: providerResult.provider, tracks, message: providerResult.message };
  }
  async topTracks(artistId: string, limit = 50, force = false): Promise<ArtistTopTracksResult> {
    const artist = await this.db.raw.get<{ id: string; name: string }>(`SELECT id, name FROM music_artists WHERE id = ?`, [artistId]);
    if (!artist) return { artistId, artistName: "", provider: "none", tracks: [], message: "Artist not found." };
    const capped = Math.min(Math.max(limit, 1), 100);
    const providerResult = await cachedMusicDiscovery<CachedTopTracks>(
      this.db,
      `top-tracks:${artistId}:${artist.name}:${capped}`,
      (value) => (value.tracks.length > 0 ? MUSIC_DISCOVERY_TTL_MS.topTracks : MUSIC_DISCOVERY_TTL_MS.empty),
      force,
      async () => {
        const albumRows = await this.db.raw.all<{ title: string }>(`SELECT title FROM music_albums WHERE artist_id = ?`, [artistId]);
        const catalogAlbumTitles = new Set(albumRows.map((row) => normalizeMatchName(row.title)).filter(Boolean));
        let provider: "deezer" | "itunes" | "none" = "deezer";
        let tracks = await this.deezerTopTracks(artist.name, catalogAlbumTitles, capped);
        if (tracks.length === 0) {
          provider = "itunes";
          tracks = await this.itunesTopTracks(artist.name, capped);
        }
        if (tracks.length === 0) {
          return { provider: "none" as const, tracks: [], message: "No popular-track list could be resolved from Deezer or iTunes for this artist." };
        }
        return { provider, tracks, message: `Resolved ${tracks.length} popular tracks from ${provider === "deezer" ? "Deezer" : "iTunes"}.` };
      },
    );
    void articleFold;
    if (providerResult.tracks.length === 0) return { artistId, artistName: artist.name, ...providerResult };
    const local = await this.localTracks(artistId);
    const tracks = providerResult.tracks.map((track) => ({ ...track }));
    for (const track of tracks) {
      const match = local.get(titleKey(track.title));
      if (match) {
        track.inLibrary = !!match.fileId;
        track.fileId = match.fileId;
        track.trackId = match.trackId;
        track.albumId = match.albumId;
      }
    }
    return { artistId, artistName: artist.name, provider: providerResult.provider, tracks, message: providerResult.message };
  }
}
