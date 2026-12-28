import type { Db } from "../db/index.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import { WhydahError } from "../lib/errors.js";
import type { MbAlbum, MbArtist, MbTrack } from "./musicbrainz.js";
import { artistGroupKey, editionlessTitleKey, isGenuineMusicBrainzId, localAlbumId, localArtistId, localTrackId, normalizeArtistName, normalizeMatchName, } from "./normalize.js";
import type { MusicAlbum, MusicArtist, MusicTrack } from "./types.js";
type Row = Record<string, unknown>;
function bool(value: unknown): boolean { return value === true || value === 1 || value === "1" || value === "true"; }
function nullableNumber(value: unknown): number | null {
  if (value === null || value === undefined || value === "") return null;
  const num = Number(value);
  return Number.isFinite(num) ? num : null;
}
function parseStringArray(value: unknown): string[] | null {
  if (value === null || value === undefined || value === "") return null;
  if (Array.isArray(value)) return value.map(String);
  try { const parsed = JSON.parse(String(value)); return Array.isArray(parsed) ? parsed.map(String) : null; } catch { return String(value).split(",").map((part) => part.trim()).filter(Boolean); }
}
export function mapArtist(row: Row): MusicArtist {
  return { id: String(row.id), musicbrainzId: String(row.musicbrainz_id ?? ""), name: String(row.name ?? ""), sortName: String(row.sort_name ?? ""), disambiguation: String(row.disambiguation ?? ""), country: String(row.country ?? ""), artistType: String(row.artist_type ?? ""), overview: String(row.overview ?? ""), imageUrl: String(row.image_url ?? ""), monitored: bool(row.monitored), status: row.status === "available" ? "available" : "missing", createdAt: Number(row.created_at ?? 0), updatedAt: Number(row.updated_at ?? 0), };
}
export function mapAlbum(row: Row): MusicAlbum {
  return { id: String(row.id), artistId: String(row.artist_id), musicbrainzId: String(row.musicbrainz_id ?? ""), tidalId: String(row.tidal_id ?? ""), title: String(row.title ?? ""), primaryType: String(row.primary_type ?? ""), secondaryTypes: String(row.secondary_types ?? ""), year: nullableNumber(row.year), releaseDate: String(row.release_date ?? ""), coverUrl: String(row.cover_url ?? ""), monitored: bool(row.monitored), status: row.status === "available" ? "available" : "missing", downloadProfile: row.download_profile === null || row.download_profile === undefined ? null : String(row.download_profile), allowLossless: row.allow_lossless === null || row.allow_lossless === undefined ? null : bool(row.allow_lossless), minBitrate: nullableNumber(row.min_bitrate), preferredFormats: parseStringArray(row.preferred_formats), revision: Number(row.revision ?? 1), createdAt: Number(row.created_at ?? 0), updatedAt: Number(row.updated_at ?? 0), };
}
export function mapTrack(row: Row): MusicTrack {
  return { id: String(row.id), albumId: String(row.album_id), musicbrainzId: String(row.musicbrainz_id ?? ""), tidalId: String(row.tidal_id ?? ""), recordingId: String(row.recording_id ?? ""), disc: Number(row.disc ?? 1) || 1, number: Number(row.number ?? 1) || 1, title: String(row.title ?? ""), durationMs: Number(row.duration_ms ?? 0) || 0, rating: Math.min(100, Math.max(0, Number(row.rating ?? 0) || 0)), createdAt: Number(row.created_at ?? 0), updatedAt: Number(row.updated_at ?? 0), };
}
export interface LetterCount { letter: string; count: number; }
function buildLetterIndex(rows: Array<{ letter: string | null; n: number | string }>): LetterCount[] {
  const counts = new Map<string, number>();
  for (const row of rows) {
    const raw = String(row.letter ?? "").toUpperCase();
    const letter = /^[A-Z]$/.test(raw) ? raw : "#";
    counts.set(letter, (counts.get(letter) ?? 0) + Number(row.n ?? 0));
  }
  return [...counts.entries()].sort(([a], [b]) => (a === "#" ? 1 : b === "#" ? -1 : a.localeCompare(b))).map(([letter, count]) => ({ letter, count }));
}
export interface LocalTrackInput { title: string; disc?: number; number?: number; durationMs?: number; musicbrainzId?: string; recordingId?: string; }
export interface LocalAlbumInput { artistName: string; albumTitle: string; albumArtist?: string; year?: number | null; coverUrl?: string; artistMbId?: string; tagArtistMbId?: string; albumMbId?: string; releaseGroupMbId?: string; tracks?: LocalTrackInput[]; }
export interface LocalTrackIdentityInput {
  artistName: string; albumArtist?: string; albumTitle: string; title: string; disc?: number; number?: number; durationMs?: number; year?: number | null;
  coverUrl?: string; musicbrainzArtistId?: string; musicbrainzAlbumArtistId?: string; tagArtistMbId?: string; releaseGroupMbId?: string;
  musicbrainzAlbumId?: string; musicbrainzTrackId?: string; recordingId?: string;
}
export interface TrackFileSummary { fileId: string; path: string; format: string; bitrate: number; sizeBytes: number; durationMs: number; variantRole: string; }
export class MusicCatalog {
  constructor(private readonly deps: { db: Db; logger?: Logger }) {}
  private get db(): Db { return this.deps.db; }
  private async aliasGroups() {
    try {
      const rows = await this.db.raw.all<{ group_key: string; name: string }>(`SELECT group_key, name FROM music_artist_aliases`);
      if (!rows.length) return undefined;
      const map = new Map<string, string[]>();
      for (const row of rows) { const list = map.get(row.group_key) ?? []; list.push(row.name); map.set(row.group_key, list); }
      return [...map.entries()].map(([key, names]) => ({ key, displayName: names[0] ?? key, names }));
    } catch { return undefined; }
  }
  async listArtists(opts: { query?: string; page?: number; limit?: number } = {}): Promise<{ items: Array<MusicArtist & { albumCount: number; trackCount: number }>; total: number; letters: LetterCount[]; }> {
    const limit = Math.min(Math.max(opts.limit ?? 48, 1), 500);
    const page = Math.max(opts.page ?? 1, 1);
    const like = opts.query ? `%${opts.query.trim().toLowerCase()}%` : null;
    const where = like ? `WHERE lower(a.name) LIKE ? OR lower(a.sort_name) LIKE ?` : "";
    const params = like ? [like, like] : [];
    const totalRow = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_artists a ${where}`, params);
    const letterExpr = `UPPER(SUBSTR(COALESCE(NULLIF(a.sort_name, ''), a.name), 1, 1))`;
    const letterRows = await this.db.raw.all<{ letter: string | null; n: number | string }>(`SELECT ${letterExpr} AS letter, COUNT(*) AS n FROM music_artists a ${where} GROUP BY ${letterExpr}`, params,);
    const rows = await this.db.raw.all<Row>(
      `SELECT a.*,
         (SELECT COUNT(*) FROM music_albums al WHERE al.artist_id = a.id) AS album_count,
         (SELECT COUNT(*) FROM music_files f WHERE f.artist_id = a.id AND f.variant_role = 'primary') AS track_count
       FROM music_artists a ${where}
       ORDER BY lower(a.sort_name) ASC, lower(a.name) ASC, a.id ASC
       LIMIT ? OFFSET ?`,
      [...params, limit, (page - 1) * limit],
    );
    return { items: rows.map((row) => ({ ...mapArtist(row), albumCount: Number(row.album_count ?? 0), trackCount: Number(row.track_count ?? 0), })), total: totalRow?.n ?? 0, letters: buildLetterIndex(letterRows), };
  }
  async getArtist(id: string): Promise<(MusicArtist & { albums: Array<MusicAlbum & { trackCount: number; fileCount: number }> }) | null> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_artists WHERE id = ?`, [id]);
    if (!row) return null;
    const albums = await this.db.raw.all<Row>(
      `SELECT al.*,
         (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id) AS track_count,
         (SELECT COUNT(*) FROM music_files f WHERE f.album_id = al.id AND f.variant_role = 'primary') AS file_count
       FROM music_albums al WHERE al.artist_id = ?
       ORDER BY COALESCE(al.year, 9999) ASC, lower(al.title) ASC, al.id ASC`,
      [id],
    );
    return { ...mapArtist(row), albums: albums.map((album) => ({ ...mapAlbum(album), trackCount: Number(album.track_count ?? 0), fileCount: Number(album.file_count ?? 0), })), };
  }
  async findArtistByMusicBrainzId(mbid: string): Promise<MusicArtist | null> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_artists WHERE musicbrainz_id = ?`, [mbid]);
    return row ? mapArtist(row) : null;
  }
  private async insertArtist(input: { id: string; musicbrainzId: string; name: string; sortName?: string; disambiguation?: string; country?: string; artistType?: string; overview?: string; imageUrl?: string; monitored?: boolean; }): Promise<MusicArtist> {
    const now = Date.now();
    await this.db.raw.run(
      `INSERT INTO music_artists (id, musicbrainz_id, name, sort_name, disambiguation, country, artist_type, overview, image_url, monitored, status, created_at, updated_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'missing', ?, ?)`,
      [ input.id, input.musicbrainzId, input.name, input.sortName ?? input.name, input.disambiguation ?? "", input.country ?? "", input.artistType ?? "", input.overview ?? "", input.imageUrl ?? "", input.monitored === false ? 0 : 1, now, now, ],
    );
    return (await this.getArtistRow(input.id))!;
  }
  private async getArtistRow(id: string): Promise<MusicArtist | null> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_artists WHERE id = ?`, [id]);
    return row ? mapArtist(row) : null;
  }
  async addArtistFromMusicBrainz(mb: MbArtist, opts: { monitored?: boolean } = {}): Promise<{ artist: MusicArtist; created: boolean }> {
    const existing = await this.findArtistByMusicBrainzId(mb.id);
    if (existing) return { artist: existing, created: false };
    const artist = await this.insertArtist({ id: ulid(), musicbrainzId: mb.id, name: mb.name, sortName: mb.sortName || mb.name, disambiguation: mb.disambiguation, country: mb.country, artistType: mb.type, overview: mb.overview, imageUrl: mb.imageUrl, monitored: opts.monitored, });
    return { artist, created: true };
  }
  async resolveArtist(mb: MbArtist, opts: { monitored?: boolean } = {}): Promise<{ artist: MusicArtist; created: boolean }> { return this.addArtistFromMusicBrainz(mb, opts); }
  async listAlbums(opts: { query?: string; artistId?: string; page?: number; limit?: number; sort?: string } = {}): Promise<{ items: Array<MusicAlbum & { artistName: string; trackCount: number; fileCount: number }>; total: number; letters: LetterCount[]; }> {
    const limit = Math.min(Math.max(opts.limit ?? 48, 1), 500);
    const page = Math.max(opts.page ?? 1, 1);
    const clauses: string[] = [];
    const params: unknown[] = [];
    if (opts.artistId) { clauses.push(`al.artist_id = ?`); params.push(opts.artistId); }
    if (opts.query) { const like = `%${opts.query.trim().toLowerCase()}%`; clauses.push(`(lower(al.title) LIKE ? OR lower(a.name) LIKE ?)`); params.push(like, like); }
    const where = clauses.length ? `WHERE ${clauses.join(" AND ")}` : "";
    const totalRow = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_albums al JOIN music_artists a ON a.id = al.artist_id ${where}`, params,);
    const letterExpr = `UPPER(SUBSTR(al.title, 1, 1))`;
    const letterRows = await this.db.raw.all<{ letter: string | null; n: number | string }>(`SELECT ${letterExpr} AS letter, COUNT(*) AS n FROM music_albums al JOIN music_artists a ON a.id = al.artist_id ${where} GROUP BY ${letterExpr}`, params,);
    const order = opts.sort === "newest" ? `COALESCE(al.year, 0) DESC, lower(al.title) ASC` : opts.sort === "artist" ? `lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC` : `lower(al.title) ASC, lower(a.name) ASC`;
    const rows = await this.db.raw.all<Row>(
      `SELECT al.*, a.name AS artist_name,
         (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id) AS track_count,
         (SELECT COUNT(*) FROM music_files f WHERE f.album_id = al.id AND f.variant_role = 'primary') AS file_count
       FROM music_albums al JOIN music_artists a ON a.id = al.artist_id
       ${where}
       ORDER BY ${order}
       LIMIT ? OFFSET ?`,
      [...params, limit, (page - 1) * limit],
    );
    return { items: rows.map((row) => ({ ...mapAlbum(row), artistName: String(row.artist_name ?? ""), trackCount: Number(row.track_count ?? 0), fileCount: Number(row.file_count ?? 0), })), total: totalRow?.n ?? 0, letters: buildLetterIndex(letterRows), };
  }
  async getAlbum(id: string): Promise<{ album: MusicAlbum & { artistName: string; artistImageUrl: string }; tracks: Array<MusicTrack & { files: TrackFileSummary[]; fileId: string | null; albumArtistName: string }>; files: Array<Record<string, unknown>>; } | null> {
    const row = await this.db.raw.get<Row>(
      `SELECT al.*, a.name AS artist_name, a.image_url AS artist_image_url
       FROM music_albums al JOIN music_artists a ON a.id = al.artist_id WHERE al.id = ?`,
      [id],
    );
    if (!row) return null;
    const trackRows = await this.db.raw.all<Row>(`SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc ASC, number ASC, id ASC`, [id],);
    const fileRows = await this.db.raw.all<Row>(`SELECT * FROM music_files WHERE album_id = ? ORDER BY relative_path ASC`, [id],);
    const filesByTrack = new Map<string, TrackFileSummary[]>();
    for (const file of fileRows) {
      const trackId = file.track_id ? String(file.track_id) : "";
      if (!trackId) continue;
      const list = filesByTrack.get(trackId) ?? [];
      list.push({ fileId: String(file.id), path: String(file.relative_path), format: String(file.format ?? ""), bitrate: Number(file.bitrate ?? 0), sizeBytes: Number(file.size_bytes ?? 0), durationMs: Number(file.duration_ms ?? 0), variantRole: String(file.variant_role ?? "primary"), });
      filesByTrack.set(trackId, list);
    }
    const artistName = String(row.artist_name ?? "");
    const tracks = trackRows.map((trackRow) => {
      const track = mapTrack(trackRow);
      const files = (filesByTrack.get(track.id) ?? []).sort((a, b) => a.variantRole === "primary" && b.variantRole !== "primary" ? -1 : a.variantRole !== "primary" && b.variantRole === "primary" ? 1 : a.fileId.localeCompare(b.fileId),);
      return { ...track, files, fileId: files.find((file) => file.variantRole === "primary")?.fileId ?? files[0]?.fileId ?? null, albumArtistName: artistName };
    });
    return {
      album: { ...mapAlbum(row), artistName, artistImageUrl: String(row.artist_image_url ?? ""), },
      tracks,
      files: fileRows.map((file) => ({ id: String(file.id), trackId: file.track_id, path: String(file.relative_path), format: file.format, bitrate: file.bitrate, sizeBytes: file.size_bytes, variantRole: file.variant_role, variantProfile: file.variant_profile, })),
    };
  }
  private async insertAlbum(input: { id: string; artistId: string; musicbrainzId: string; tidalId?: string; title: string; primaryType?: string; secondaryTypes?: string; year?: number | null; releaseDate?: string; coverUrl?: string; monitored?: boolean; }): Promise<MusicAlbum> {
    const now = Date.now();
    await this.db.raw.run(
      `INSERT INTO music_albums (id, artist_id, musicbrainz_id, tidal_id, title, primary_type, secondary_types, year, release_date, cover_url, monitored, status, revision, created_at, updated_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'missing', 1, ?, ?)`,
      [ input.id, input.artistId, input.musicbrainzId, input.tidalId ?? "", input.title, input.primaryType ?? "", input.secondaryTypes ?? "", input.year ?? null, input.releaseDate ?? "", input.coverUrl ?? "", input.monitored === false ? 0 : 1, now, now, ],
    );
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_albums WHERE id = ?`, [input.id]);
    return mapAlbum(row!);
  }
  async addAlbumFromMusicBrainz(artist: MusicArtist, album: MbAlbum, tracks: MbTrack[], opts: { monitored?: boolean } = {},): Promise<{ album: MusicAlbum; created: boolean }> {
    const existing = await this.db.raw.get<Row>(`SELECT * FROM music_albums WHERE artist_id = ? AND musicbrainz_id = ?`, [artist.id, album.musicbrainzId],);
    let mapped: MusicAlbum;
    let created = false;
    if (existing) { mapped = mapAlbum(existing); } else {
      mapped = await this.insertAlbum({ id: ulid(), artistId: artist.id, musicbrainzId: album.musicbrainzId, title: album.title, primaryType: album.primaryType, secondaryTypes: album.secondaryTypes, year: album.year, releaseDate: album.releaseDate, coverUrl: album.coverUrl, monitored: opts.monitored, });
      created = true;
    }
    if (tracks.length > 0) {
      const countRow = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_tracks WHERE album_id = ?`, [mapped.id]);
      if ((countRow?.n ?? 0) === 0) { await this.replaceTracks(mapped.id, tracks); }
    }
    if (!mapped.coverUrl && album.coverUrl) {
      await this.db.raw.run(`UPDATE music_albums SET cover_url = ?, updated_at = ? WHERE id = ?`, [album.coverUrl, Date.now(), mapped.id]);
      mapped = { ...mapped, coverUrl: album.coverUrl };
    }
    return { album: mapped, created };
  }
  /** Adds or reconciles a TIDAL album and its track list against an existing catalog artist. */
  async addAlbumFromTidal(
    artist: MusicArtist,
    album: { tidalId: string; title: string; primaryType?: string; year?: number | null; releaseDate?: string; coverUrl?: string },
    tracks: Array<{ tidalId: string; title: string; disc: number; number: number; durationMs: number }>,
    opts: { monitored?: boolean } = {},
  ): Promise<{ album: MusicAlbum; created: boolean; tracksLoaded: number; tracksLinked: number }> {
    const now = Date.now();
    const rows = await this.db.raw.all<Row>(`SELECT * FROM music_albums WHERE artist_id = ?`, [artist.id]);
    const titleKey = normalizeMatchName(album.title);
    const localId = localAlbumId(artist.name, album.title);
    const byTidal = rows.find((row) => String(row.tidal_id ?? "") === album.tidalId);
    const byLocalId = rows.find((row) => String(row.musicbrainz_id ?? "") === localId);
    const titleMatches = rows.filter((row) => {
      const rowTitle = String(row.title ?? "");
      const key = normalizeMatchName(rowTitle);
      if (!key || !titleKey) return false;
      return key === titleKey || editionlessTitleKey(rowTitle) === titleKey || editionlessTitleKey(album.title) === key;
    });
    let existing = byTidal ?? byLocalId ?? null;
    if (!existing && titleMatches.length === 1) existing = titleMatches[0]!;
    if (!existing && titleMatches.length > 1) {
      const year = album.year ?? null;
      existing = titleMatches.find((row) => year !== null && row.year !== null && Number(row.year) === year) ?? null;
    }
    let mapped: MusicAlbum;
    let created = false;
    if (existing) {
      const nextTitle = String(existing.title ?? "").trim() || album.title;
      await this.db.raw.run(
        `UPDATE music_albums SET tidal_id = ?, title = ?, primary_type = COALESCE(NULLIF(primary_type, ''), ?), year = COALESCE(year, ?), release_date = COALESCE(NULLIF(release_date, ''), ?), cover_url = COALESCE(NULLIF(cover_url, ''), ?), updated_at = ? WHERE id = ?`,
        [album.tidalId, nextTitle, album.primaryType ?? "", album.year ?? null, album.releaseDate ?? "", album.coverUrl ?? "", now, String(existing.id)],
      );
      mapped = mapAlbum((await this.db.raw.get<Row>(`SELECT * FROM music_albums WHERE id = ?`, [existing.id]))!);
    } else {
      mapped = await this.insertAlbum({
        id: ulid(), artistId: artist.id, musicbrainzId: localId, tidalId: album.tidalId,
        title: album.title, primaryType: album.primaryType, secondaryTypes: "",
        year: album.year ?? null, releaseDate: album.releaseDate ?? "", coverUrl: album.coverUrl ?? "", monitored: opts.monitored,
      });
      created = true;
    }
    let tracksLoaded = 0;
    let tracksLinked = 0;
    if (tracks.length > 0) {
      const existingTracks = await this.db.raw.all<Row>(`SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc ASC, number ASC, id ASC`, [mapped.id]);
      const tidalByTitle = new Map<string, Array<{ track: { tidalId: string; title: string; disc: number; number: number; durationMs: number }; index: number }>>();
      tracks.forEach((track, index) => {
        const key = normalizeMatchName(String(track.title ?? ""));
        if (!key) return;
        const list = tidalByTitle.get(key) ?? [];
        list.push({ track, index });
        tidalByTitle.set(key, list);
      });
      const consumed = new Set<number>();
      const existingByPosition = new Map(existingTracks.map((row) => [`${Math.max(1, Number(row.disc ?? 1) || 1)}:${Math.max(1, Number(row.number ?? 1) || 1)}`, row]));
      for (const row of existingTracks) {
        const key = normalizeMatchName(String(row.title ?? ""));
        if (!key) continue;
        const matches = tidalByTitle.get(key) ?? [];
        if (matches.length !== 1 || consumed.has(matches[0]!.index)) continue;
        const { track, index } = matches[0]!;
        consumed.add(index);
        const rowDisc = Math.max(1, Number(row.disc ?? 1) || 1);
        const rowNumber = Math.max(1, Number(row.number ?? 1) || 1);
        const targetDisc = Math.max(1, Math.trunc(track.disc || 1));
        const targetNumber = Math.max(1, Math.trunc(track.number || 1));
        let nextDisc = rowDisc;
        let nextNumber = rowNumber;
        if (rowDisc !== targetDisc || rowNumber !== targetNumber) {
          const occupied = existingByPosition.get(`${targetDisc}:${targetNumber}`);
          if (!occupied || String(occupied.id) === String(row.id)) {
            existingByPosition.delete(`${rowDisc}:${rowNumber}`);
            existingByPosition.set(`${targetDisc}:${targetNumber}`, row);
            nextDisc = targetDisc;
            nextNumber = targetNumber;
          }
        }
        if (String(row.tidal_id ?? "") !== track.tidalId || nextDisc !== rowDisc || nextNumber !== rowNumber) {
          await this.db.raw.run(`UPDATE music_tracks SET tidal_id = ?, disc = ?, number = ?, updated_at = ? WHERE id = ?`, [track.tidalId, nextDisc, nextNumber, now, String(row.id)]);
          if (!String(row.tidal_id ?? "")) tracksLinked++;
          row.tidal_id = track.tidalId;
          row.disc = nextDisc;
          row.number = nextNumber;
        }
      }
      const currentRows = await this.db.raw.all<Row>(`SELECT disc, number FROM music_tracks WHERE album_id = ?`, [mapped.id]);
      const used = new Set(currentRows.map((row) => `${Number(row.disc ?? 1)}:${Number(row.number ?? 1)}`));
      for (let index = 0; index < tracks.length; index++) {
        if (consumed.has(index)) continue;
        const track = tracks[index]!;
        const title = String(track.title ?? "").trim();
        if (!title) continue;
        const disc = Math.max(1, Math.trunc(track.disc || 1));
        let number = Math.max(1, Math.trunc(track.number || 1));
        while (used.has(`${disc}:${number}`)) number++;
        used.add(`${disc}:${number}`);
        const trackId = ulid();
        await this.db.raw.run(
          `INSERT INTO music_tracks (id, album_id, musicbrainz_id, recording_id, tidal_id, disc, number, title, duration_ms, created_at, updated_at)
           VALUES (?, ?, ?, '', ?, ?, ?, ?, ?, ?, ?)`,
          [trackId, mapped.id, localTrackId(artist.name, mapped.title, disc, number, title), track.tidalId, disc, number, title, track.durationMs ?? 0, now, now],
        );
        tracksLoaded++;
      }
    }
    return { album: mapped, created, tracksLoaded, tracksLinked };
  }
  async replaceTracks(albumId: string, tracks: MbTrack[]): Promise<void> {
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(`DELETE FROM music_tracks WHERE album_id = ? AND id NOT IN (SELECT track_id FROM music_files WHERE track_id IS NOT NULL)`, [albumId]);
      const now = Date.now();
      for (const track of tracks) {
        const existing = await this.db.raw.get<Row>(`SELECT * FROM music_tracks WHERE album_id = ? AND disc = ? AND number = ?`, [albumId, track.disc, track.number],);
        if (existing) {
          await this.db.raw.run(`UPDATE music_tracks SET title = ?, duration_ms = ?, musicbrainz_id = ?, recording_id = ?, updated_at = ? WHERE id = ?`, [track.title, track.durationMs, track.musicbrainzId, track.recordingId, now, existing.id],);
        } else {
          await this.db.raw.run(
            `INSERT INTO music_tracks (id, album_id, musicbrainz_id, recording_id, disc, number, title, duration_ms, created_at, updated_at)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
            [ulid(), albumId, track.musicbrainzId, track.recordingId, track.disc, track.number, track.title, track.durationMs, now, now],
          );
        }
      }
    });
  }
  async listTracks(opts: { query?: string; artistId?: string; albumId?: string; registeredOnly?: boolean; page?: number; limit?: number; sort?: string; } = {}): Promise<{ items: Array<MusicTrack & { albumTitle: string; artistName: string; artistId: string; files: TrackFileSummary[]; fileId: string | null; }>; total: number; letters: LetterCount[]; }> {
    const limit = Math.min(Math.max(opts.limit ?? 100, 1), 500);
    const page = Math.max(opts.page ?? 1, 1);
    const clauses: string[] = [];
    const params: unknown[] = [];
    if (opts.artistId) { clauses.push(`al.artist_id = ?`); params.push(opts.artistId); }
    if (opts.albumId) { clauses.push(`t.album_id = ?`); params.push(opts.albumId); }
    if (opts.query) { const like = `%${opts.query.trim().toLowerCase()}%`; clauses.push(`(lower(t.title) LIKE ? OR lower(al.title) LIKE ? OR lower(a.name) LIKE ?)`); params.push(like, like, like); }
    if (opts.registeredOnly) { clauses.push(`EXISTS (SELECT 1 FROM music_files f WHERE f.track_id = t.id)`); }
    const where = clauses.length ? `WHERE ${clauses.join(" AND ")}` : "";
    const from = `FROM music_tracks t JOIN music_albums al ON al.id = t.album_id JOIN music_artists a ON a.id = al.artist_id ${where}`;
    const totalRow = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n ${from}`, params);
    const letterExpr = `UPPER(SUBSTR(t.title, 1, 1))`;
    const letterRows = await this.db.raw.all<{ letter: string | null; n: number | string }>(`SELECT ${letterExpr} AS letter, COUNT(*) AS n ${from} GROUP BY ${letterExpr}`, params,);
    const order = opts.sort === "artist" || !opts.sort ? `lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC, t.disc ASC, t.number ASC, t.id ASC` : opts.sort === "album" ? `lower(al.title) ASC, t.disc ASC, t.number ASC, t.id ASC` : `lower(t.title) ASC, lower(a.sort_name) ASC, lower(al.title) ASC, t.disc ASC, t.number ASC, t.id ASC`;
    const rows = await this.db.raw.all<Row>(
      `SELECT t.*, al.title AS album_title, al.artist_id AS artist_id, a.name AS artist_name
       ${from}
       ORDER BY ${order}
       LIMIT ? OFFSET ?`,
      [...params, limit, (page - 1) * limit],
    );
    const trackIds = rows.map((row) => String(row.id));
    const filesByTrack = new Map<string, TrackFileSummary[]>();
    if (trackIds.length > 0) {
      const placeholders = trackIds.map(() => "?").join(",");
      const files = await this.db.raw.all<Row>(`SELECT * FROM music_files WHERE track_id IN (${placeholders}) ORDER BY relative_path ASC`, trackIds,);
      for (const file of files) {
        const trackId = String(file.track_id);
        const list = filesByTrack.get(trackId) ?? [];
        list.push({ fileId: String(file.id), path: String(file.relative_path), format: String(file.format ?? ""), bitrate: Number(file.bitrate ?? 0), sizeBytes: Number(file.size_bytes ?? 0), durationMs: Number(file.duration_ms ?? 0), variantRole: String(file.variant_role ?? "primary"), });
        filesByTrack.set(trackId, list);
      }
    }
    return {
      items: rows.map((row) => {
        const track = mapTrack(row);
        const files = filesByTrack.get(track.id) ?? [];
        const primary = files.find((file) => file.variantRole === "primary") ?? files[0];
        return { ...track, albumTitle: String(row.album_title ?? ""), artistName: String(row.artist_name ?? ""), artistId: String(row.artist_id ?? ""), files, fileId: primary?.fileId ?? null, };
      }),
      total: totalRow?.n ?? 0,
      letters: buildLetterIndex(letterRows),
    };
  }
  async playableTracks(): Promise<{ items: Array<{ id: string; fileId: string; title: string; artistName: string; artistId: string; albumTitle: string; albumId: string; durationMs: number; rating: number; format: string; bitrate: number; }>; total: number; }> {
    const rows = await this.db.raw.all<Row>(
      `SELECT f.id AS file_id, t.id AS track_id, t.title, t.rating,
         al.id AS album_id, al.title AS album_title, a.id AS artist_id, a.name AS artist_name,
         COALESCE(NULLIF(f.duration_ms, 0), t.duration_ms) AS duration_ms, f.format, f.bitrate
       FROM music_files f
       JOIN music_tracks t ON t.id = f.track_id
       JOIN music_albums al ON al.id = f.album_id
       JOIN music_artists a ON a.id = f.artist_id
       WHERE f.variant_role = 'primary'
       ORDER BY lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC, t.disc ASC, t.number ASC, f.id ASC`,
    );
    const items = rows.map((row) => ({ id: String(row.track_id), fileId: String(row.file_id), title: String(row.title ?? ""), artistName: String(row.artist_name ?? ""), artistId: String(row.artist_id ?? ""), albumTitle: String(row.album_title ?? ""), albumId: String(row.album_id ?? ""), durationMs: Number(row.duration_ms ?? 0) || 0, rating: Math.min(100, Math.max(0, Number(row.rating ?? 0) || 0)), format: String(row.format ?? ""), bitrate: Number(row.bitrate ?? 0) || 0, }));
    return { items, total: items.length };
  }
  async setTrackRating(trackId: string, rating: number): Promise<{ trackId: string; rating: number }> {
    const normalized = Math.min(100, Math.max(0, Math.round(rating / 10) * 10));
    const row = await this.db.raw.get<{ id: string }>(`SELECT id FROM music_tracks WHERE id = ?`, [trackId]);
    if (!row) throw new WhydahError("music_track_not_found", "Track not found", { status: 404 });
    await this.db.raw.run(`UPDATE music_tracks SET rating = ?, updated_at = ? WHERE id = ?`, [normalized, Date.now(), trackId]);
    return { trackId, rating: normalized };
  }
  async findAlbum(artistId: string, musicbrainzId: string): Promise<MusicAlbum | null> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_albums WHERE artist_id = ? AND musicbrainz_id = ?`, [artistId, musicbrainzId]);
    return row ? mapAlbum(row) : null;
  }
  async findOrCreateLocalArtist(input: { name: string; musicbrainzId?: string; tagMusicbrainzId?: string; monitored?: boolean; }): Promise<MusicArtist> {
    const aliasGroups = await this.aliasGroups();
    const genuine = isGenuineMusicBrainzId(input.musicbrainzId) ? input.musicbrainzId! : isGenuineMusicBrainzId(input.tagMusicbrainzId) ? input.tagMusicbrainzId! : null;
    if (genuine) { const byMbid = await this.findArtistByMusicBrainzId(genuine); if (byMbid) return byMbid; }
    const localId = localArtistId(input.name, aliasGroups);
    const byLocal = await this.findArtistByMusicBrainzId(localId);
    if (byLocal) return byLocal;
    const key = normalizeMatchName(input.name);
    if (key) {
      const rows = await this.db.raw.all<Row>(`SELECT * FROM music_artists`);
      for (const row of rows) {
        const artist = mapArtist(row);
        if (normalizeMatchName(artist.name) === key || normalizeArtistName(artist.name, aliasGroups) === normalizeArtistName(input.name, aliasGroups)) {
          if (!artist.musicbrainzId.startsWith("local-artist:") || !genuine) return artist;
        }
      }
    }
    return this.insertArtist({ id: ulid(), musicbrainzId: genuine ?? localId, name: input.name, sortName: input.name, monitored: input.monitored, });
  }
  async findOrCreateLocalAlbum(input: LocalAlbumInput): Promise<MusicAlbum> {
    const aliasGroups = await this.aliasGroups();
    const artist = await this.findOrCreateLocalArtist({ name: input.albumArtist || input.artistName, tagMusicbrainzId: input.tagArtistMbId ?? input.artistMbId, });
    const genuine = isGenuineMusicBrainzId(input.releaseGroupMbId) ? input.releaseGroupMbId! : null;
    if (genuine) { const existing = await this.findAlbum(artist.id, genuine); if (existing) return existing; }
    const localId = localAlbumId(input.albumArtist || input.artistName, input.albumTitle, aliasGroups);
    const byLocal = await this.findAlbum(artist.id, localId);
    if (byLocal) return byLocal;
    const key = normalizeMatchName(input.albumTitle);
    if (key) {
      const rows = await this.db.raw.all<Row>(`SELECT * FROM music_albums WHERE artist_id = ?`, [artist.id]);
      for (const row of rows) {
        const album = mapAlbum(row);
        if (normalizeMatchName(album.title) === key) { if (album.musicbrainzId.startsWith("local-album:") || !genuine) return album; }
      }
    }
    const album = await this.insertAlbum({ id: ulid(), artistId: artist.id, musicbrainzId: genuine ?? localId, title: input.albumTitle, year: input.year ?? null, coverUrl: input.coverUrl ?? "", });
    return album;
  }
  async ensureLocalTrackFromTags(input: LocalTrackIdentityInput, opts: { allowLateNumber?: boolean } = {}): Promise<{ artist: MusicArtist; album: MusicAlbum; track: MusicTrack; created: { artist: boolean; album: boolean; track: boolean } }> {
    const albumArtist = (input.albumArtist || input.artistName || "").trim();
    const artistName = (input.artistName || albumArtist).trim();
    if (!albumArtist || !input.albumTitle.trim() || !input.title.trim()) { throw new WhydahError("music_local_identity", "Artist, album and title tags are required to create a local catalog entry.", { status: 400 }); }
    const artistBefore = await this.findOrCreateLocalArtist({ name: albumArtist, tagMusicbrainzId: input.musicbrainzAlbumArtistId || input.musicbrainzArtistId || input.tagArtistMbId, });
    const album = await this.findOrCreateLocalAlbum({ artistName: artistName || albumArtist, albumTitle: input.albumTitle, albumArtist, year: input.year ?? null, coverUrl: input.coverUrl, albumMbId: input.musicbrainzAlbumId, releaseGroupMbId: input.releaseGroupMbId, });
    const disc = input.disc && input.disc > 0 ? input.disc : 1;
    const number = input.number && input.number > 0 ? input.number : (opts.allowLateNumber ? 0 : 1);
    const now = Date.now();
    const existingByPosition = number > 0 ? await this.db.raw.get<Row>(`SELECT * FROM music_tracks WHERE album_id = ? AND disc = ? AND number = ?`, [album.id, disc, number]) : undefined;
    if (existingByPosition) {
      const existing = mapTrack(existingByPosition);
      if (normalizeMatchName(existing.title) !== normalizeMatchName(input.title)) { throw new WhydahError("music_local_track", `The catalog album already has a different track at disc ${disc}, number ${number}. Nothing was renumbered or overwritten.`, { status: 409 },); }
      return { artist: artistBefore, album, track: existing, created: { artist: false, album: false, track: false } };
    }
    const genuineTrack = isGenuineMusicBrainzId(input.musicbrainzTrackId) ? input.musicbrainzTrackId! : null;
    if (genuineTrack) { const row = await this.db.raw.get<Row>(`SELECT * FROM music_tracks WHERE album_id = ? AND musicbrainz_id = ?`, [album.id, genuineTrack]); if (row) return { artist: artistBefore, album, track: mapTrack(row), created: { artist: false, album: false, track: false } }; }
    const localId = localTrackId(albumArtist, input.albumTitle, disc, number || 1, input.title);
    const existingLocal = await this.db.raw.get<Row>(`SELECT * FROM music_tracks WHERE album_id = ? AND musicbrainz_id = ?`, [album.id, localId]);
    if (existingLocal) { return { artist: artistBefore, album, track: mapTrack(existingLocal), created: { artist: false, album: false, track: false } }; }
    let position = number;
    if (position <= 0) {
      const maxRow = await this.db.raw.get<{ max_number: number | null }>(`SELECT MAX(number) AS max_number FROM music_tracks WHERE album_id = ? AND disc = ?`, [album.id, disc],);
      position = (maxRow?.max_number ?? 0) + 1;
    }
    const trackId = ulid();
    await this.db.raw.run(
      `INSERT INTO music_tracks (id, album_id, musicbrainz_id, recording_id, disc, number, title, duration_ms, created_at, updated_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      [ trackId, album.id, genuineTrack ?? localId, isGenuineMusicBrainzId(input.recordingId) ? input.recordingId! : "", disc, position, input.title, input.durationMs ?? 0, now, now, ],
    );
    const track = mapTrack((await this.db.raw.get<Row>(`SELECT * FROM music_tracks WHERE id = ?`, [trackId]))!);
    return { artist: artistBefore, album, track, created: { artist: false, album: false, track: true } };
  }
  async recomputeStatuses(albumId: string, artistId: string): Promise<void> {
    const albumFiles = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_files WHERE album_id = ? AND variant_role = 'primary'`, [albumId],);
    await this.db.raw.run(`UPDATE music_albums SET status = ?, updated_at = ? WHERE id = ?`, [ (albumFiles?.n ?? 0) > 0 ? "available" : "missing", Date.now(), albumId, ]);
    const artistFiles = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_files WHERE artist_id = ? AND variant_role = 'primary'`, [artistId],);
    await this.db.raw.run(`UPDATE music_artists SET status = ?, updated_at = ? WHERE id = ?`, [ (artistFiles?.n ?? 0) > 0 ? "available" : "missing", Date.now(), artistId, ]);
  }
  async deleteArtist(id: string): Promise<{ deleted: boolean }> {
    const existing = await this.db.raw.get<{ id: string }>(`SELECT id FROM music_artists WHERE id = ?`, [id]);
    if (!existing) return { deleted: false };
    await this.db.raw.transaction(async () => {
      const albums = await this.db.raw.all<{ id: string }>(`SELECT id FROM music_albums WHERE artist_id = ?`, [id]);
      for (const album of albums) {
        await this.db.raw.run(`DELETE FROM music_files WHERE album_id = ?`, [album.id]);
        await this.db.raw.run(`DELETE FROM music_tracks WHERE album_id = ?`, [album.id]);
        await this.db.raw.run(`DELETE FROM music_albums WHERE id = ?`, [album.id]);
      }
      await this.db.raw.run(`DELETE FROM music_files WHERE artist_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM music_artists WHERE id = ?`, [id]);
    });
    return { deleted: true };
  }
  async deleteAlbum(id: string): Promise<{ deleted: boolean; artistId: string | null }> {
    const existing = await this.db.raw.get<{ id: string; artist_id: string }>(`SELECT id, artist_id FROM music_albums WHERE id = ?`, [id]);
    if (!existing) return { deleted: false, artistId: null };
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(`DELETE FROM music_files WHERE album_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM music_tracks WHERE album_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM music_albums WHERE id = ?`, [id]);
    });
    await this.recomputeStatuses(id, existing.artist_id).catch(() => undefined);
    const files = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_files WHERE artist_id = ?`, [existing.artist_id]);
    await this.db.raw.run(`UPDATE music_artists SET status = ?, updated_at = ? WHERE id = ?`, [ (files?.n ?? 0) > 0 ? "available" : "missing", Date.now(), existing.artist_id, ]);
    return { deleted: true, artistId: existing.artist_id };
  }
}
export { artistGroupKey };
