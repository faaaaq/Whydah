import { extname } from "node:path";
import type { Db } from "../db/index.js";
import { audioContentType } from "../music/service.js";

type Row = Record<string, unknown>;

export interface SubsonicSong {
  fileId: string;
  trackId: string;
  title: string;
  album: string;
  albumId: string;
  artist: string;
  artistId: string;
  track: number;
  disc: number;
  year: number | null;
  durationSec: number;
  bitrate: number;
  sizeBytes: number;
  suffix: string;
  contentType: string;
  path: string;
  relativePath: string;
  root: string;
}

export interface SubsonicAlbum {
  albumId: string;
  name: string;
  artistId: string;
  artistName: string;
  coverArt: string;
  songCount: number;
  durationSec: number;
  created: number;
  year: number | null;
}

export interface SubsonicArtist {
  artistId: string;
  name: string;
  albumCount: number;
  coverArt?: string;
}

const SONG_SELECT = `
  SELECT t.id AS track_id, t.title, t.disc, t.number, t.duration_ms AS track_duration_ms,
    t.album_id, al.title AS album_title, al.artist_id, al.year,
    a.name AS artist_name,
    f.id AS file_id, f.relative_path, f.format, f.bitrate, f.size_bytes, f.duration_ms AS file_duration_ms, f.root
  FROM music_tracks t
  JOIN music_albums al ON al.id = t.album_id
  JOIN music_artists a ON a.id = al.artist_id
  JOIN music_files f ON f.id = (
    SELECT f2.id FROM music_files f2 WHERE f2.track_id = t.id AND f2.variant_role = 'primary' ORDER BY f2.id LIMIT 1
  )`;

function mapSong(row: Row): SubsonicSong {
  const suffix = String(row.format ?? "").toLowerCase() || extname(String(row.relative_path ?? "")).slice(1).toLowerCase() || "mp3";
  const durationMs = Number(row.file_duration_ms ?? 0) || Number(row.track_duration_ms ?? 0) || 0;
  return {
    fileId: String(row.file_id),
    trackId: String(row.track_id),
    title: String(row.title ?? ""),
    album: String(row.album_title ?? ""),
    albumId: String(row.album_id),
    artist: String(row.artist_name ?? ""),
    artistId: String(row.artist_id),
    track: Number(row.number ?? 1),
    disc: Number(row.disc ?? 1),
    year: row.year === null || row.year === undefined ? null : Number(row.year),
    durationSec: Math.round(durationMs / 1000),
    bitrate: Number(row.bitrate ?? 0),
    sizeBytes: Number(row.size_bytes ?? 0),
    suffix,
    contentType: audioContentType(String(row.relative_path ?? "")),
    path: String(row.relative_path ?? "").split("/").pop() ?? "",
    relativePath: String(row.relative_path ?? ""),
    root: String(row.root ?? ""),
  };
}

function mapAlbum(row: Row): SubsonicAlbum {
  return {
    albumId: String(row.id ?? row.album_id),
    name: String(row.title ?? ""),
    artistId: String(row.artist_id ?? ""),
    artistName: String(row.artist_name ?? ""),
    coverArt: `al${String(row.id ?? row.album_id)}`,
    songCount: Number(row.song_count ?? 0),
    durationSec: Math.round(Number(row.duration_ms ?? 0) / 1000),
    created: Number(row.created_at ?? 0),
    year: row.year === null || row.year === undefined ? null : Number(row.year),
  };
}

export class MusicServerData {
  constructor(private readonly deps: { db: Db }) {}

  private get db(): Db {
    return this.deps.db;
  }

  async playableSongCount(): Promise<number> {
    const row = await this.db.raw.get<{ n: number }>(
      `SELECT COUNT(*) AS n FROM music_tracks t WHERE EXISTS (SELECT 1 FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary')`,
    );
    return row?.n ?? 0;
  }

  async listArtists(query?: string, limit = 500, offset = 0): Promise<SubsonicArtist[]> {
    const like = query ? `%${query.trim().toLowerCase()}%` : null;
    const where = like ? `WHERE lower(a.name) LIKE ?` : "";
    const rows = await this.db.raw.all<Row>(
      `SELECT a.id AS artist_id, a.name,
         (SELECT COUNT(*) FROM music_albums al WHERE al.artist_id = a.id) AS album_count
       FROM music_artists a ${where}
       ORDER BY lower(a.sort_name) ASC, lower(a.name) ASC, a.id ASC
       LIMIT ? OFFSET ?`,
      like ? [like, limit, offset] : [limit, offset],
    );
    return rows.map((row) => ({
      artistId: String(row.artist_id),
      name: String(row.name ?? ""),
      albumCount: Number(row.album_count ?? 0),
    }));
  }

  async getArtistsByIds(ids: string[]): Promise<SubsonicArtist[]> {
    if (ids.length === 0) return [];
    const placeholders = ids.map(() => "?").join(",");
    const rows = await this.db.raw.all<Row>(
      `SELECT a.id AS artist_id, a.name, (SELECT COUNT(*) FROM music_albums al WHERE al.artist_id = a.id) AS album_count
       FROM music_artists a WHERE a.id IN (${placeholders})`,
      ids,
    );
    const map = new Map(rows.map((row) => [String(row.artist_id), {
      artistId: String(row.artist_id),
      name: String(row.name ?? ""),
      albumCount: Number(row.album_count ?? 0),
    }]));
    return ids.map((id) => map.get(id)).filter((artist): artist is SubsonicArtist => !!artist);
  }

  async getArtist(artistId: string): Promise<(SubsonicArtist & { albums: SubsonicAlbum[] }) | null> {
    const row = await this.db.raw.get<Row>(`SELECT id AS artist_id, name FROM music_artists WHERE id = ?`, [artistId]);
    if (!row) return null;
    const albums = await this.listAlbumsForArtist(artistId);
    return {
      artistId: String(row.artist_id),
      name: String(row.name ?? ""),
      albumCount: albums.length,
      albums,
    };
  }

  async listAlbumsForArtist(artistId: string): Promise<SubsonicAlbum[]> {
    const rows = await this.db.raw.all<Row>(
      `SELECT al.id, al.title, al.artist_id, al.year, al.created_at, a.name AS artist_name,
         (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id AND EXISTS (SELECT 1 FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary')) AS song_count,
         (SELECT COALESCE(SUM(COALESCE(NULLIF(f.duration_ms, 0), t.duration_ms)), 0) FROM music_tracks t
            LEFT JOIN music_files f ON f.id = (SELECT f2.id FROM music_files f2 WHERE f2.track_id = t.id AND f2.variant_role = 'primary' ORDER BY f2.id LIMIT 1)
            WHERE t.album_id = al.id) AS duration_ms
       FROM music_albums al JOIN music_artists a ON a.id = al.artist_id
       WHERE al.artist_id = ? ORDER BY COALESCE(al.year, 9999) ASC, lower(al.title) ASC, al.id ASC`,
      [artistId],
    );
    return rows.map(mapAlbum);
  }

  async listAlbums(opts: { query?: string; artistId?: string; sort?: string; limit: number; offset: number }): Promise<{ items: SubsonicAlbum[]; total: number }> {
    const clauses: string[] = [];
    const params: unknown[] = [];
    if (opts.artistId) {
      clauses.push(`al.artist_id = ?`);
      params.push(opts.artistId);
    }
    if (opts.query) {
      const like = `%${opts.query.trim().toLowerCase()}%`;
      clauses.push(`(lower(al.title) LIKE ? OR lower(a.name) LIKE ?)`);
      params.push(like, like);
    }
    const where = clauses.length ? `WHERE ${clauses.join(" AND ")}` : "";
    const total = await this.db.raw.get<{ n: number }>(
      `SELECT COUNT(*) AS n FROM music_albums al JOIN music_artists a ON a.id = al.artist_id ${where}`,
      params,
    );
    const order =
      opts.sort === "newest" ? `al.created_at DESC, al.id DESC` :
      opts.sort === "byYear" ? `COALESCE(al.year, 0) DESC, lower(al.title) ASC` :
      opts.sort === "alphabeticalByArtist" ? `lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC` :
      opts.sort === "random" ? `RANDOM()` :
      `lower(al.title) ASC, lower(a.name) ASC, al.id ASC`;
    const rows = await this.db.raw.all<Row>(
      `SELECT al.id, al.title, al.artist_id, al.year, al.created_at, a.name AS artist_name,
         (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id AND EXISTS (SELECT 1 FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary')) AS song_count,
         (SELECT COALESCE(SUM(COALESCE(NULLIF(f.duration_ms, 0), t.duration_ms)), 0) FROM music_tracks t
            LEFT JOIN music_files f ON f.id = (SELECT f2.id FROM music_files f2 WHERE f2.track_id = t.id AND f2.variant_role = 'primary' ORDER BY f2.id LIMIT 1)
            WHERE t.album_id = al.id) AS duration_ms
       FROM music_albums al JOIN music_artists a ON a.id = al.artist_id
       ${where} ORDER BY ${order} LIMIT ? OFFSET ?`,
      [...params, opts.limit, opts.offset],
    );
    return { items: rows.map(mapAlbum), total: total?.n ?? 0 };
  }

  async getAlbumsByIds(ids: string[]): Promise<SubsonicAlbum[]> {
    if (ids.length === 0) return [];
    const placeholders = ids.map(() => "?").join(",");
    const rows = await this.db.raw.all<Row>(
      `SELECT al.id, al.title, al.artist_id, al.year, al.created_at, a.name AS artist_name,
         (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id AND EXISTS (SELECT 1 FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary')) AS song_count,
         (SELECT COALESCE(SUM(COALESCE(NULLIF(f.duration_ms, 0), t.duration_ms)), 0) FROM music_tracks t
            LEFT JOIN music_files f ON f.id = (SELECT f2.id FROM music_files f2 WHERE f2.track_id = t.id AND f2.variant_role = 'primary' ORDER BY f2.id LIMIT 1)
            WHERE t.album_id = al.id) AS duration_ms
       FROM music_albums al JOIN music_artists a ON a.id = al.artist_id WHERE al.id IN (${placeholders})`,
      ids,
    );
    const map = new Map(rows.map((row) => [String(row.id), mapAlbum(row)]));
    return ids.map((id) => map.get(id)).filter((album): album is SubsonicAlbum => !!album);
  }

  async listAlbumSongs(albumId: string): Promise<SubsonicSong[]> {
    const rows = await this.db.raw.all<Row>(`${SONG_SELECT} WHERE t.album_id = ? ORDER BY t.disc ASC, t.number ASC, t.id ASC`, [albumId]);
    return rows.map(mapSong);
  }

  async getSongByFileId(fileId: string): Promise<SubsonicSong | null> {
    const row = await this.db.raw.get<Row>(`${SONG_SELECT} WHERE f.id = ?`, [fileId]);
    if (row) return mapSong(row);
    // A file without a track row (rare) still streams with minimal metadata.
    const fallback = await this.db.raw.get<Row>(
      `SELECT f.*, a.name AS artist_name, al.title AS album_title, al.artist_id AS artist_id, NULL AS track_id, 1 AS number, 1 AS disc, NULL AS year, 0 AS track_duration_ms
       FROM music_files f JOIN music_artists a ON a.id = f.artist_id JOIN music_albums al ON al.id = f.album_id WHERE f.id = ?`,
      [fileId],
    );
    if (!fallback) return null;
    return mapSong({ ...fallback, title: String(fallback.relative_path ?? "").split("/").pop() ?? "" });
  }

  async listSongs(opts: { query?: string; albumId?: string; artistId?: string; limit: number; offset: number; order?: string }): Promise<{ items: SubsonicSong[]; total: number }> {
    const clauses: string[] = [];
    const params: unknown[] = [];
    if (opts.albumId) {
      clauses.push(`t.album_id = ?`);
      params.push(opts.albumId);
    }
    if (opts.artistId) {
      clauses.push(`al.artist_id = ?`);
      params.push(opts.artistId);
    }
    if (opts.query) {
      const like = `%${opts.query.trim().toLowerCase()}%`;
      clauses.push(`(lower(t.title) LIKE ? OR lower(a.name) LIKE ? OR lower(al.title) LIKE ?)`);
      params.push(like, like, like);
    }
    const where = clauses.length ? `WHERE ${clauses.join(" AND ")}` : "";
    const total = await this.db.raw.get<{ n: number }>(
      `SELECT COUNT(*) AS n FROM music_tracks t JOIN music_albums al ON al.id = t.album_id JOIN music_artists a ON a.id = al.artist_id
       JOIN music_files f ON f.id = (SELECT f2.id FROM music_files f2 WHERE f2.track_id = t.id AND f2.variant_role = 'primary' ORDER BY f2.id LIMIT 1)
       ${where}`,
      params,
    );
    const order = opts.order === "random" ? "RANDOM()" : "lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC, t.disc ASC, t.number ASC, t.id ASC";
    const rows = await this.db.raw.all<Row>(`${SONG_SELECT} ${where} ORDER BY ${order} LIMIT ? OFFSET ?`, [...params, opts.limit, opts.offset]);
    return { items: rows.map(mapSong), total: total?.n ?? 0 };
  }

  async search(query: string, counts: { songCount: number; albumCount: number; artistCount: number }): Promise<{ artists: SubsonicArtist[]; albums: SubsonicAlbum[]; songs: SubsonicSong[] }> {
    const artists = await this.listArtists(query, counts.artistCount, 0);
    const albums = (await this.listAlbums({ query, limit: counts.albumCount, offset: 0 })).items;
    const songs = (await this.listSongs({ query, limit: counts.songCount, offset: 0 })).items;
    return { artists, albums, songs };
  }

  async topSongs(opts: { artistId?: string; artistName?: string; count: number }): Promise<SubsonicSong[]> {
    if (opts.artistId) {
      const songs = await this.listSongs({ artistId: opts.artistId, limit: opts.count, offset: 0 });
      return songs.items;
    }
    if (opts.artistName) {
      const songs = await this.listSongs({ query: opts.artistName, limit: opts.count * 3, offset: 0 });
      const needle = opts.artistName.trim().toLowerCase();
      return songs.items.filter((song) => song.artist.toLowerCase().includes(needle)).slice(0, opts.count);
    }
    return [];
  }

  async albumPlaylistsSourceStats(): Promise<void> {
    // Reserved for future aggregate queries.
  }
}

