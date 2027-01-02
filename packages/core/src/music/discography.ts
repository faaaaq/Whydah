import type { Db } from "../db/index.js";
import { WhydahError } from "../lib/errors.js";
import type { Logger } from "../lib/logger.js";
import type { TidalAlbumDetail, TidalAlbumSummary, TidalArtistSummary } from "./acquisition/tidal.js";
import { mapArtist, type MusicCatalog } from "./catalog.js";
import type { MusicBrainzClient, MbAlbum } from "./musicbrainz.js";
import { artistNamesEqual, editionlessTitleKey, isGenuineMusicBrainzId, normalizeMatchName } from "./normalize.js";
import type { MusicArtist } from "./types.js";
import { cachedMusicDiscovery, MUSIC_DISCOVERY_TTL_MS } from "./cache.js";
type Row = Record<string, unknown>;
export interface TidalDiscographyAccess {
  status(): Promise<{ connected: boolean; message: string }>;
  searchArtists(name: string): Promise<TidalArtistSummary[]>;
  artistAlbums(artistId: string): Promise<TidalAlbumSummary[]>;
  album(albumId: string): Promise<TidalAlbumDetail>;
}
export interface DiscographyAlbum {
  key: string; source: "musicbrainz" | "tidal";
  musicbrainzId: string; tidalId: string;
  title: string; year: number | null; releaseDate: string;
  primaryType: string; secondaryTypes: string;
  trackCount: number | null; coverUrl: string; artistName: string;
  inCatalog: boolean; catalogAlbumId: string | null;
  catalogTrackCount: number | null; catalogFileCount: number | null; catalogMissingCount: number | null;
}
export interface DiscographyResult {
  albums: DiscographyAlbum[];
  total: number;
  sources: {
    musicbrainz: { attempted: boolean; ok: boolean; message: string };
    tidal: { connected: boolean; attempted: boolean; ok: boolean; artistId: string; artistName: string; message: string };
  };
}
type CachedDiscographyExternal = {
  mbAlbums: MbAlbum[];
  tidalAlbums: TidalAlbumSummary[];
  sources: DiscographyResult["sources"];
};
function titlesMatch(left: string, right: string): boolean {
  const leftKey = normalizeMatchName(left);
  const rightKey = normalizeMatchName(right);
  if (!leftKey || !rightKey) return false;
  if (leftKey === rightKey) return true;
  const leftEdition = editionlessTitleKey(left);
  const rightEdition = editionlessTitleKey(right);
  return !!leftEdition && (leftEdition === rightKey || leftEdition === rightEdition) || !!rightEdition && rightEdition === leftKey;
}
function yearsCompatible(left: number | null, right: number | null): boolean {
  return left === null || right === null || Math.abs(left - right) <= 1;
}
export class MusicDiscographyService {
  constructor(private readonly deps: { db: Db; catalog: MusicCatalog; brainz: MusicBrainzClient; tidal?: TidalDiscographyAccess | null; logger?: Logger }) {}
  private get db(): Db { return this.deps.db; }
  private catalogAlbumFor(item: { musicbrainzId: string; tidalId: string; title: string; year: number | null }, catalogRows: Row[]): Row | null {
    if (item.musicbrainzId) {
      const byMbid = catalogRows.find((row) => String(row.musicbrainz_id ?? "") === item.musicbrainzId);
      if (byMbid) return byMbid;
    }
    if (item.tidalId) {
      const byTidal = catalogRows.find((row) => String(row.tidal_id ?? "") === item.tidalId);
      if (byTidal) return byTidal;
    }
    const matches = catalogRows.filter((row) => titlesMatch(String(row.title ?? ""), item.title));
    if (matches.length === 0) return null;
    if (matches.length === 1) return matches[0]!;
    if (item.year !== null) {
      const byYear = matches.find((row) => row.year !== null && row.year !== undefined && Number(row.year) === item.year);
      if (byYear) return byYear;
    }
    return matches[0]!;
  }
  private applyCatalogState(item: DiscographyAlbum, catalogRows: Row[]): void {
    const found = this.catalogAlbumFor(item, catalogRows);
    item.inCatalog = !!found;
    item.catalogAlbumId = found ? String(found.id) : null;
    item.catalogTrackCount = found ? Number(found.track_count ?? 0) : null;
    item.catalogFileCount = found ? Number(found.file_count ?? 0) : null;
    const expectedTracks = Math.max(item.trackCount ?? 0, item.catalogTrackCount ?? 0);
    item.catalogMissingCount = found ? Math.max(0, expectedTracks - (item.catalogFileCount ?? 0)) : null;
  }
  private dedupeTidalAlbums(albums: TidalAlbumSummary[]): TidalAlbumSummary[] {
    const kept = new Map<string, TidalAlbumSummary>();
    for (const album of albums) {
      const titleKey = normalizeMatchName(album.title);
      if (!titleKey) continue;
      const key = `${titleKey}|${album.year ?? ""}`;
      const existing = kept.get(key);
      if (!existing) { kept.set(key, album); continue; }
      const score = (album.trackCount ?? 0) * 2 + (album.coverUrl ? 1 : 0);
      const existingScore = (existing.trackCount ?? 0) * 2 + (existing.coverUrl ? 1 : 0);
      if (score > existingScore) kept.set(key, album);
    }
    return [...kept.values()];
  }
  private matchTidalAlbum(mb: MbAlbum, tidalAlbums: TidalAlbumSummary[], usedTidal: Set<string>): TidalAlbumSummary | null {
    const candidates = tidalAlbums.filter((album) => !usedTidal.has(album.tidalId) && titlesMatch(mb.title, album.title) && yearsCompatible(mb.year, album.year));
    if (candidates.length === 0) return null;
    if (mb.year !== null) {
      const exactYear = candidates.find((album) => album.year === mb.year);
      if (exactYear) return exactYear;
    }
    return candidates[0]!;
  }
  private async chooseTidalArtist(access: TidalDiscographyAccess, artist: MusicArtist, catalogAlbums: Row[]): Promise<{ artist: TidalArtistSummary | null; message: string }> {
    let artists: TidalArtistSummary[];
    try {
      artists = await access.searchArtists(artist.name);
    } catch (err) {
      return { artist: null, message: `TIDAL artist search failed: ${err instanceof Error ? err.message : String(err)}` };
    }
    const exact = artists.filter((candidate) => artistNamesEqual(candidate.name, artist.name));
    if (exact.length === 0) return { artist: null, message: `TIDAL did not return an exact artist match for "${artist.name}".` };
    if (exact.length === 1) return { artist: exact[0]!, message: "" };
    const catalogTitles = catalogAlbums.map((row) => String(row.title ?? "")).filter(Boolean);
    if (catalogTitles.length === 0) return { artist: null, message: `TIDAL returned multiple artists named "${artist.name}".` };
    let best: TidalArtistSummary | null = null;
    let bestScore = 0;
    let tied = false;
    for (const candidate of exact.slice(0, 4)) {
      let albums: TidalAlbumSummary[];
      try { albums = await access.artistAlbums(candidate.id); } catch { continue; }
      const score = albums.filter((album) => catalogTitles.some((title) => titlesMatch(album.title, title))).length;
      if (score > bestScore) { best = candidate; bestScore = score; tied = false; }
      else if (score === bestScore && score > 0) tied = true;
    }
    if (!best || bestScore === 0 || tied) return { artist: null, message: `TIDAL returned multiple artists named "${artist.name}".` };
    return { artist: best, message: "" };
  }
  async list(artistId: string, force = false): Promise<DiscographyResult> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_artists WHERE id = ?`, [artistId]);
    if (!row) throw new WhydahError("music_artist_not_found", "Artist not found", { status: 404 });
    const artist = mapArtist(row);
    const catalogRows = await this.db.raw.all<Row>(
      `SELECT al.*,
         (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id) AS track_count,
         (SELECT COUNT(*) FROM music_files f WHERE f.album_id = al.id AND f.variant_role = 'primary') AS file_count
       FROM music_albums al WHERE al.artist_id = ?`,
      [artistId],
    );
    const access = this.deps.tidal;
    const tidalStatus: { connected: boolean; message: string } | null = access
      ? await access.status().catch((err: unknown) => ({ connected: false, message: `TIDAL status failed: ${err instanceof Error ? err.message : String(err)}` }))
      : null;
    const external = await cachedMusicDiscovery<CachedDiscographyExternal>(
      this.db,
      `discography:${artistId}:${artist.musicbrainzId}:${artist.name}:${tidalStatus?.connected ? "tidal" : "no-tidal"}`,
      (value) => {
        const mbFailed = value.sources.musicbrainz.attempted && !value.sources.musicbrainz.ok;
        const tidalFailed = value.sources.tidal.attempted && !value.sources.tidal.ok;
        return mbFailed && tidalFailed ? MUSIC_DISCOVERY_TTL_MS.empty : MUSIC_DISCOVERY_TTL_MS.discography;
      },
      force,
      async () => {
        const sources: DiscographyResult["sources"] = {
          musicbrainz: { attempted: false, ok: false, message: "" },
          tidal: { connected: false, attempted: false, ok: false, artistId: "", artistName: "", message: "" },
        };
        const mbAlbums: MbAlbum[] = [];
        if (isGenuineMusicBrainzId(artist.musicbrainzId)) {
          sources.musicbrainz.attempted = true;
          try {
            mbAlbums.push(...(await this.deps.brainz.getArtistReleaseGroups(artist.musicbrainzId)));
            sources.musicbrainz.ok = true;
            sources.musicbrainz.message = `MusicBrainz returned ${mbAlbums.length} release group${mbAlbums.length === 1 ? "" : "s"}.`;
          } catch (err) {
            sources.musicbrainz.message = `MusicBrainz unavailable: ${err instanceof Error ? err.message : String(err)}`;
          }
        } else {
          sources.musicbrainz.message = "Local tag-derived identity — not matched to MusicBrainz.";
        }
        let tidalAlbums: TidalAlbumSummary[] = [];
        if (!access || !tidalStatus) {
          sources.tidal.message = "TIDAL discography requires the native TIDAL connection.";
        } else {
          sources.tidal.connected = tidalStatus.connected;
          if (!tidalStatus.connected) {
            sources.tidal.message = tidalStatus.message || "TIDAL is not connected.";
          } else {
            sources.tidal.attempted = true;
            const chosen = await this.chooseTidalArtist(access, artist, catalogRows);
            if (!chosen.artist) {
              sources.tidal.message = chosen.message;
            } else {
              sources.tidal.artistId = chosen.artist.id;
              sources.tidal.artistName = chosen.artist.name;
              try {
                tidalAlbums = this.dedupeTidalAlbums(await access.artistAlbums(chosen.artist.id));
                sources.tidal.ok = true;
                sources.tidal.message = `TIDAL returned ${tidalAlbums.length} album${tidalAlbums.length === 1 ? "" : "s"} for ${chosen.artist.name}.`;
              } catch (err) {
                sources.tidal.message = `TIDAL discography unavailable: ${err instanceof Error ? err.message : String(err)}`;
              }
            }
          }
        }
        return { mbAlbums, tidalAlbums, sources };
      },
    );
    const { mbAlbums, tidalAlbums, sources } = external;
    const usedTidal = new Set<string>();
    const albums: DiscographyAlbum[] = [];
    for (const mb of mbAlbums) {
      const tidal = this.matchTidalAlbum(mb, tidalAlbums, usedTidal);
      if (tidal) usedTidal.add(tidal.tidalId);
      const item: DiscographyAlbum = {
        key: `mb:${mb.musicbrainzId}`, source: "musicbrainz", musicbrainzId: mb.musicbrainzId, tidalId: tidal?.tidalId ?? "",
        title: mb.title, year: mb.year ?? tidal?.year ?? null, releaseDate: mb.releaseDate || tidal?.releaseDate || "",
        primaryType: mb.primaryType || tidal?.primaryType || "", secondaryTypes: mb.secondaryTypes,
        trackCount: tidal?.trackCount ?? null, coverUrl: mb.coverUrl || tidal?.coverUrl || "",
        artistName: mb.artistName || artist.name, inCatalog: false, catalogAlbumId: null,
        catalogTrackCount: null, catalogFileCount: null, catalogMissingCount: null,
      };
      this.applyCatalogState(item, catalogRows);
      albums.push(item);
    }
    for (const tidal of tidalAlbums) {
      if (usedTidal.has(tidal.tidalId)) continue;
      const item: DiscographyAlbum = {
        key: `tidal:${tidal.tidalId}`, source: "tidal", musicbrainzId: "", tidalId: tidal.tidalId,
        title: tidal.title, year: tidal.year, releaseDate: tidal.releaseDate,
        primaryType: tidal.primaryType, secondaryTypes: "", trackCount: tidal.trackCount, coverUrl: tidal.coverUrl,
        artistName: tidal.artistName || artist.name, inCatalog: false, catalogAlbumId: null,
        catalogTrackCount: null, catalogFileCount: null, catalogMissingCount: null,
      };
      this.applyCatalogState(item, catalogRows);
      albums.push(item);
    }
    albums.sort((a, b) => {
      const aYear = a.year ?? 0;
      const bYear = b.year ?? 0;
      if (aYear !== bYear) return bYear - aYear;
      return a.title.localeCompare(b.title, undefined, { sensitivity: "base" });
    });
    return { albums, total: albums.length, sources };
  }
}
