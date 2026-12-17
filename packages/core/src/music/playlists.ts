import type { Db } from "../db/index.js";
import { WhydahError } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";

type Row = Record<string, unknown>;

export interface LibraryPlaylistSummary {
  id: string;
  name: string;
  revision: number;
  trackCount: number;
  durationMs: number;
  createdAt: number;
  updatedAt: number;
}

export interface LibraryPlaylistDetail extends LibraryPlaylistSummary {
  tracks: Array<Record<string, unknown>>;
}

function mapSummary(row: Row): LibraryPlaylistSummary {
  return {
    id: String(row.id),
    name: String(row.name),
    revision: Number(row.revision ?? 1),
    trackCount: Number(row.track_count ?? 0),
    durationMs: Number(row.duration_ms ?? 0),
    createdAt: Number(row.created_at ?? 0),
    updatedAt: Number(row.updated_at ?? 0),
  };
}

function validateName(name: string): string {
  const trimmed = (name ?? "").trim();
  if (!trimmed || trimmed.length > 100 || /[\x00-\x1f\x7f]/.test(trimmed)) {
    throw new WhydahError("music_playlist_invalid", "Playlist names must be 1–100 characters.", { status: 400 });
  }
  return trimmed;
}

export class MusicPlaylistService {
  constructor(private readonly deps: { db: Db }) {}

  private get db(): Db {
    return this.deps.db;
  }

  async list(): Promise<{ items: LibraryPlaylistSummary[]; total: number }> {
    const rows = await this.db.raw.all<Row>(
      `SELECT p.*,
         (SELECT COUNT(*) FROM music_library_playlist_entries e WHERE e.playlist_id = p.id) AS track_count,
         (SELECT COALESCE(SUM(t.duration_ms), 0) FROM music_library_playlist_entries e JOIN music_tracks t ON t.id = e.track_id WHERE e.playlist_id = p.id) AS duration_ms
       FROM music_library_playlists p ORDER BY lower(p.name) ASC, p.id ASC`,
    );
    const items = rows.map(mapSummary);
    return { items, total: items.length };
  }

  async get(id: string): Promise<LibraryPlaylistDetail | null> {
    const row = await this.db.raw.get<Row>(
      `SELECT p.*,
         (SELECT COUNT(*) FROM music_library_playlist_entries e WHERE e.playlist_id = p.id) AS track_count,
         (SELECT COALESCE(SUM(t.duration_ms), 0) FROM music_library_playlist_entries e JOIN music_tracks t ON t.id = e.track_id WHERE e.playlist_id = p.id) AS duration_ms
       FROM music_library_playlists p WHERE p.id = ?`,
      [id],
    );
    if (!row) return null;
    const entries = await this.db.raw.all<Row>(
      `SELECT e.position, t.*, al.title AS album_title, al.artist_id AS artist_id, a.name AS artist_name,
         (SELECT f.id FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary' ORDER BY f.id LIMIT 1) AS file_id
       FROM music_library_playlist_entries e
       JOIN music_tracks t ON t.id = e.track_id
       JOIN music_albums al ON al.id = t.album_id
       JOIN music_artists a ON a.id = al.artist_id
       WHERE e.playlist_id = ? ORDER BY e.position ASC`,
      [id],
    );
    return {
      ...mapSummary(row),
      tracks: entries.map((entry) => ({
        id: String(entry.id),
        position: Number(entry.position),
        title: String(entry.title ?? ""),
        albumId: String(entry.album_id ?? ""),
        albumTitle: String(entry.album_title ?? ""),
        artistId: String(entry.artist_id ?? ""),
        artistName: String(entry.artist_name ?? ""),
        trackNumber: Number(entry.number ?? 1),
        disc: Number(entry.disc ?? 1),
        durationMs: Number(entry.duration_ms ?? 0),
        rating: Math.min(100, Math.max(0, Number(entry.rating ?? 0) || 0)),
        fileId: entry.file_id ? String(entry.file_id) : null,
      })),
    };
  }

  private async assertRevision(id: string, revision: number): Promise<Row> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_library_playlists WHERE id = ?`, [id]);
    if (!row) throw new WhydahError("music_playlist_not_found", "Playlist not found", { status: 404 });
    if (Number(row.revision) !== revision) {
      throw new WhydahError("music_revision_conflict", "The playlist changed since it was loaded. Refresh and try again.", { status: 409 });
    }
    return row;
  }

  private async rewriteEntries(playlistId: string, trackIds: string[]): Promise<void> {
    await this.db.raw.run(`DELETE FROM music_library_playlist_entries WHERE playlist_id = ?`, [playlistId]);
    for (let i = 0; i < trackIds.length; i++) {
      await this.db.raw.run(
        `INSERT INTO music_library_playlist_entries (playlist_id, track_id, position) VALUES (?, ?, ?)`,
        [playlistId, trackIds[i], i + 1],
      );
    }
  }

  private async currentTrackIds(playlistId: string): Promise<string[]> {
    const rows = await this.db.raw.all<{ track_id: string }>(
      `SELECT track_id FROM music_library_playlist_entries WHERE playlist_id = ? ORDER BY position ASC`,
      [playlistId],
    );
    return rows.map((row) => row.track_id);
  }

  async create(input: { name: string; trackId?: string }): Promise<LibraryPlaylistDetail> {
    const name = validateName(input.name);
    const id = ulid();
    const now = Date.now();
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(
        `INSERT INTO music_library_playlists (id, name, revision, created_at, updated_at) VALUES (?, ?, 1, ?, ?)`,
        [id, name, now, now],
      );
      if (input.trackId) {
        const track = await this.db.raw.get<{ id: string }>(`SELECT id FROM music_tracks WHERE id = ?`, [input.trackId]);
        if (!track) throw new WhydahError("music_track_not_found", "Track not found", { status: 404 });
        await this.db.raw.run(`INSERT INTO music_library_playlist_entries (playlist_id, track_id, position) VALUES (?, ?, 1)`, [id, input.trackId]);
      }
    });
    return (await this.get(id))!;
  }

  async rename(id: string, name: string, revision: number): Promise<LibraryPlaylistDetail> {
    const trimmed = validateName(name);
    await this.assertRevision(id, revision);
    await this.db.raw.run(`UPDATE music_library_playlists SET name = ?, revision = revision + 1, updated_at = ? WHERE id = ?`, [trimmed, Date.now(), id]);
    return (await this.get(id))!;
  }

  async delete(id: string, revision: number): Promise<void> {
    await this.assertRevision(id, revision);
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(`DELETE FROM music_library_playlist_entries WHERE playlist_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM music_library_playlists WHERE id = ?`, [id]);
    });
  }

  async addTrack(id: string, trackId: string, revision: number): Promise<LibraryPlaylistDetail> {
    await this.assertRevision(id, revision);
    const track = await this.db.raw.get<{ id: string }>(`SELECT id FROM music_tracks WHERE id = ?`, [trackId]);
    if (!track) throw new WhydahError("music_track_not_found", "Track not found", { status: 404 });
    const existing = await this.db.raw.get<{ track_id: string }>(
      `SELECT track_id FROM music_library_playlist_entries WHERE playlist_id = ? AND track_id = ?`,
      [id, trackId],
    );
    if (existing) throw new WhydahError("music_playlist_track_exists", "That track is already in the playlist.", { status: 409 });
    const ids = await this.currentTrackIds(id);
    if (ids.length >= 10_000) throw new WhydahError("music_playlist_limit", "Playlists are limited to 10,000 tracks.", { status: 400 });
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(`INSERT INTO music_library_playlist_entries (playlist_id, track_id, position) VALUES (?, ?, ?)`, [id, trackId, ids.length + 1]);
      await this.db.raw.run(`UPDATE music_library_playlists SET revision = revision + 1, updated_at = ? WHERE id = ?`, [Date.now(), id]);
    });
    return (await this.get(id))!;
  }

  async removeTrack(id: string, trackId: string, revision: number): Promise<LibraryPlaylistDetail> {
    await this.assertRevision(id, revision);
    const existing = await this.db.raw.get<{ track_id: string }>(
      `SELECT track_id FROM music_library_playlist_entries WHERE playlist_id = ? AND track_id = ?`,
      [id, trackId],
    );
    if (!existing) throw new WhydahError("music_playlist_track_missing", "That track is not in the playlist.", { status: 404 });
    const ids = (await this.currentTrackIds(id)).filter((value) => value !== trackId);
    await this.db.raw.transaction(async () => {
      await this.rewriteEntries(id, ids);
      await this.db.raw.run(`UPDATE music_library_playlists SET revision = revision + 1, updated_at = ? WHERE id = ?`, [Date.now(), id]);
    });
    return (await this.get(id))!;
  }

  async reorder(id: string, trackIds: string[], revision: number): Promise<LibraryPlaylistDetail> {
    await this.assertRevision(id, revision);
    const current = await this.currentTrackIds(id);
    const requested = [...new Set(trackIds)];
    if (requested.length !== trackIds.length || requested.length !== current.length || !requested.every((trackId) => current.includes(trackId))) {
      throw new WhydahError("music_playlist_order", "The new order must contain exactly the playlist's current tracks.", { status: 400 });
    }
    await this.db.raw.transaction(async () => {
      await this.rewriteEntries(id, trackIds);
      await this.db.raw.run(`UPDATE music_library_playlists SET revision = revision + 1, updated_at = ? WHERE id = ?`, [Date.now(), id]);
    });
    return (await this.get(id))!;
  }
}
