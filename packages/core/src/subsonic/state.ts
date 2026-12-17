import type { Db } from "../db/index.js";
import { WhydahError } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";

type Row = Record<string, unknown>;

export type MarkKind = "song" | "album" | "artist";

export interface MarkRecord {
  kind: MarkKind;
  objectId: string;
  starredAt: number;
  rating: number;
}

export interface PlaybackSnapshot {
  marks: Map<string, MarkRecord>;
  songPlayCount: Map<string, number>;
  songPlayed: Map<string, number>;
  albumPlayCount: Map<string, number>;
  albumPlayed: Map<string, number>;
  artistPlayCount: Map<string, number>;
  artistPlayed: Map<string, number>;
}

export function markKey(kind: string, objectId: string): string {
  return `${kind}:${objectId}`;
}

export interface SubsonicPlaylist {
  id: string;
  ownerId: string;
  owner: string;
  name: string;
  comment: string;
  public: boolean;
  songCount: number;
  durationSec: number;
  created: number;
  changed: number;
}

function bool(value: unknown): boolean {
  return value === true || value === 1 || value === "1" || value === "true";
}

/** Per-account Subsonic playback state: stars, ratings, scrobbles, queues, playlists, now playing. */
export class MusicServerState {
  constructor(private readonly deps: { db: Db }) {}

  private get db(): Db {
    return this.deps.db;
  }

  async snapshot(serverUserId: string): Promise<PlaybackSnapshot> {
    const snapshot: PlaybackSnapshot = {
      marks: new Map(),
      songPlayCount: new Map(),
      songPlayed: new Map(),
      albumPlayCount: new Map(),
      albumPlayed: new Map(),
      artistPlayCount: new Map(),
      artistPlayed: new Map(),
    };
    if (!serverUserId || serverUserId === "-1") return snapshot;
    const marks = await this.db.raw.all<Row>(`SELECT * FROM music_playback_marks WHERE server_user_id = ?`, [serverUserId]);
    for (const row of marks) {
      const record: MarkRecord = {
        kind: String(row.kind) as MarkKind,
        objectId: String(row.object_id),
        starredAt: Number(row.starred_at ?? 0),
        rating: Number(row.rating ?? 0),
      };
      snapshot.marks.set(markKey(record.kind, record.objectId), record);
    }
    const events = await this.db.raw.all<Row>(
      `SELECT e.file_id, e.played_at, f.track_id, f.album_id, f.artist_id
       FROM music_play_events e JOIN music_files f ON f.id = e.file_id
       WHERE e.server_user_id = ? AND e.submission = 1`,
      [serverUserId],
    );
    for (const event of events) {
      const at = Number(event.played_at ?? 0);
      const fileId = String(event.file_id);
      snapshot.songPlayCount.set(fileId, (snapshot.songPlayCount.get(fileId) ?? 0) + 1);
      if (at > (snapshot.songPlayed.get(fileId) ?? 0)) snapshot.songPlayed.set(fileId, at);
      if (event.album_id) {
        const albumId = String(event.album_id);
        snapshot.albumPlayCount.set(albumId, (snapshot.albumPlayCount.get(albumId) ?? 0) + 1);
        if (at > (snapshot.albumPlayed.get(albumId) ?? 0)) snapshot.albumPlayed.set(albumId, at);
      }
      if (event.artist_id) {
        const artistId = String(event.artist_id);
        snapshot.artistPlayCount.set(artistId, (snapshot.artistPlayCount.get(artistId) ?? 0) + 1);
        if (at > (snapshot.artistPlayed.get(artistId) ?? 0)) snapshot.artistPlayed.set(artistId, at);
      }
    }
    return snapshot;
  }

  private requireNamed(serverUserId: string): void {
    if (!serverUserId || serverUserId === "-1") {
      throw new WhydahError("subsonic_anonymous", "This action requires a named music server account; the shared token has no per-user state.", { status: 403 });
    }
  }

  async setStarredBatch(serverUserId: string, targets: Array<{ kind: MarkKind; objectId: string }>, starred: boolean): Promise<void> {
    this.requireNamed(serverUserId);
    if (targets.length === 0 || targets.length > 500) {
      throw new WhydahError("subsonic_parameter", "Provide between 1 and 500 items.", { status: 400 });
    }
    await this.db.raw.transaction(async () => {
      for (const target of targets) {
        // Validate the target exists.
        const table = target.kind === "song" ? "music_files" : target.kind === "album" ? "music_albums" : "music_artists";
        const found = await this.db.raw.get<{ id: string }>(`SELECT id FROM ${table} WHERE id = ?`, [target.objectId]);
        if (!found) throw new WhydahError("subsonic_not_found", `${target.kind} not found: ${target.objectId}`, { status: 404 });
        const now = Date.now();
        if (starred) {
          const existing = await this.db.raw.get<Row>(
            `SELECT * FROM music_playback_marks WHERE server_user_id = ? AND kind = ? AND object_id = ?`,
            [serverUserId, target.kind, target.objectId],
          );
          if (existing) {
            if (!Number(existing.starred_at ?? 0)) {
              await this.db.raw.run(`UPDATE music_playback_marks SET starred_at = ?, updated_at = ? WHERE id = ?`, [now, now, existing.id]);
            }
          } else {
            await this.db.raw.run(
              `INSERT INTO music_playback_marks (id, server_user_id, kind, object_id, starred_at, rating, updated_at) VALUES (?, ?, ?, ?, ?, 0, ?)`,
              [ulid(), serverUserId, target.kind, target.objectId, now, now],
            );
          }
        } else {
          const existing = await this.db.raw.get<Row>(
            `SELECT * FROM music_playback_marks WHERE server_user_id = ? AND kind = ? AND object_id = ?`,
            [serverUserId, target.kind, target.objectId],
          );
          if (existing) {
            if (Number(existing.rating ?? 0) === 0) {
              await this.db.raw.run(`DELETE FROM music_playback_marks WHERE id = ?`, [existing.id]);
            } else {
              await this.db.raw.run(`UPDATE music_playback_marks SET starred_at = 0, updated_at = ? WHERE id = ?`, [now, existing.id]);
            }
          }
        }
      }
    });
  }

  async setRating(serverUserId: string, kind: MarkKind, objectId: string, rating: number): Promise<void> {
    this.requireNamed(serverUserId);
    if (!Number.isInteger(rating) || rating < 0 || rating > 5) {
      throw new WhydahError("subsonic_parameter", "Rating must be between 0 and 5.", { status: 400 });
    }
    const table = kind === "song" ? "music_files" : kind === "album" ? "music_albums" : "music_artists";
    const found = await this.db.raw.get<{ id: string }>(`SELECT id FROM ${table} WHERE id = ?`, [objectId]);
    if (!found) throw new WhydahError("subsonic_not_found", `${kind} not found`, { status: 404 });
    const existing = await this.db.raw.get<Row>(
      `SELECT * FROM music_playback_marks WHERE server_user_id = ? AND kind = ? AND object_id = ?`,
      [serverUserId, kind, objectId],
    );
    const now = Date.now();
    if (existing) {
      if (rating === 0 && Number(existing.starred_at ?? 0) === 0) {
        await this.db.raw.run(`DELETE FROM music_playback_marks WHERE id = ?`, [existing.id]);
      } else {
        await this.db.raw.run(`UPDATE music_playback_marks SET rating = ?, updated_at = ? WHERE id = ?`, [rating, now, existing.id]);
      }
    } else if (rating > 0) {
      await this.db.raw.run(
        `INSERT INTO music_playback_marks (id, server_user_id, kind, object_id, starred_at, rating, updated_at) VALUES (?, ?, ?, ?, 0, ?, ?)`,
        [ulid(), serverUserId, kind, objectId, rating, now],
      );
    }
  }

  /** Records a scrobble batch or now-playing update. Legacy/anonymous callers are refused. */
  async scrobbleBatch(
    serverUserId: string,
    items: Array<{ fileId: string; playedAtMs: number }>,
    submission: boolean,
    client: string,
    opts: { allowLegacyNowPlaying?: boolean } = {},
  ): Promise<void> {
    if (!serverUserId) throw new WhydahError("subsonic_anonymous", "Authentication required.", { status: 401 });
    if (serverUserId === "-1") {
      if (submission) throw new WhydahError("subsonic_anonymous", "Scrobbling requires a named music server account.", { status: 403 });
      if (!opts.allowLegacyNowPlaying) throw new WhydahError("subsonic_anonymous", "Now playing requires a named music server account.", { status: 403 });
      // Legacy tokens have no private namespace; now-playing writes fail explicitly.
      throw new WhydahError("subsonic_anonymous", "Now playing requires a named music server account.", { status: 403 });
    }
    if (!Array.isArray(items) || items.length === 0 || items.length > 500) {
      throw new WhydahError("subsonic_parameter", "Provide between 1 and 500 scrobble items.", { status: 400 });
    }
    const safeClient = client.slice(0, 200);
    const now = Date.now();
    await this.db.raw.transaction(async () => {
      for (const item of items) {
        if (!item.playedAtMs || item.playedAtMs <= 0) throw new WhydahError("subsonic_parameter", "Scrobble time must be positive.", { status: 400 });
        const file = await this.db.raw.get<{ id: string }>(`SELECT id FROM music_files WHERE id = ?`, [item.fileId]);
        if (!file) throw new WhydahError("subsonic_not_found", `Song not found: ${item.fileId}`, { status: 404 });
      }
      if (!submission) {
        const latest = items.reduce((best, item) => (item.playedAtMs > best.playedAtMs ? item : best), items[0]!);
        const current = await this.db.raw.get<Row>(`SELECT * FROM music_now_playing WHERE server_user_id = ?`, [serverUserId]);
        if (!current || latest.playedAtMs > Number(current.started_at ?? 0)) {
          await this.db.raw.run(
            `INSERT INTO music_now_playing (server_user_id, file_id, started_at, client) VALUES (?, ?, ?, ?)
             ON CONFLICT(server_user_id) DO UPDATE SET file_id = excluded.file_id, started_at = excluded.started_at, client = excluded.client`,
            [serverUserId, latest.fileId, latest.playedAtMs, safeClient],
          );
        }
        return;
      }
      for (const item of items) {
        await this.db.raw.run(
          `INSERT INTO music_play_events (id, server_user_id, file_id, played_at, client, submission) VALUES (?, ?, ?, ?, ?, 1)`,
          [ulid(), serverUserId, item.fileId, Math.round(item.playedAtMs / 1000), safeClient],
        );
      }
      const current = await this.db.raw.get<Row>(`SELECT * FROM music_now_playing WHERE server_user_id = ?`, [serverUserId]);
      if (current) {
        const matching = items.find((item) => item.fileId === String(current.file_id) && item.playedAtMs >= Number(current.started_at ?? 0));
        if (matching) await this.db.raw.run(`DELETE FROM music_now_playing WHERE server_user_id = ?`, [serverUserId]);
      }
    });
    void now;
  }

  async listNowPlaying(): Promise<Array<{ serverUserId: string; username: string; fileId: string; startedAt: number; client: string }>> {
    const cutoff = Date.now() - 10 * 60_000;
    const rows = await this.db.raw.all<Row>(
      `SELECT n.*, u.username FROM music_now_playing n LEFT JOIN music_server_users u ON u.id = n.server_user_id
       WHERE n.started_at >= ? AND n.server_user_id != '-1' ORDER BY n.started_at DESC LIMIT 100`,
      [cutoff],
    );
    return rows.map((row) => ({
      serverUserId: String(row.server_user_id),
      username: String(row.username ?? ""),
      fileId: String(row.file_id),
      startedAt: Number(row.started_at ?? 0),
      client: String(row.client ?? ""),
    }));
  }

  async getQueue(serverUserId: string): Promise<{ entries: Array<{ fileId: string }>; currentIndex: number; positionMs: number; changedAt: number; changedBy: string }> {
    if (!serverUserId || serverUserId === "-1") return { entries: [], currentIndex: -1, positionMs: 0, changedAt: 0, changedBy: "" };
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_play_queue WHERE server_user_id = ?`, [serverUserId]);
    const entries = await this.db.raw.all<{ file_id: string }>(
      `SELECT file_id FROM music_play_queue_entries WHERE server_user_id = ? ORDER BY position ASC`,
      [serverUserId],
    );
    return {
      entries: entries.map((entry) => ({ fileId: entry.file_id })),
      currentIndex: Number(row?.current_index ?? -1),
      positionMs: Number(row?.position_ms ?? 0),
      changedAt: Number(row?.changed_at ?? 0),
      changedBy: String(row?.changed_by ?? ""),
    };
  }

  async saveQueue(serverUserId: string, input: { fileIds: string[]; currentIndex: number; positionMs: number; changedBy: string }): Promise<void> {
    this.requireNamed(serverUserId);
    if (!Array.isArray(input.fileIds) || input.fileIds.length === 0 || input.fileIds.length > 500) {
      throw new WhydahError("subsonic_parameter", "A play queue needs between 1 and 500 songs.", { status: 400 });
    }
    if (input.positionMs < 0 || input.positionMs > 31 * 24 * 3600_000) {
      throw new WhydahError("subsonic_parameter", "Invalid queue position.", { status: 400 });
    }
    if (!Number.isInteger(input.currentIndex) || input.currentIndex < -1 || input.currentIndex >= input.fileIds.length) {
      throw new WhydahError("subsonic_parameter", "Invalid current index.", { status: 400 });
    }
    for (const fileId of input.fileIds) {
      const found = await this.db.raw.get<{ id: string }>(`SELECT id FROM music_files WHERE id = ?`, [fileId]);
      if (!found) throw new WhydahError("subsonic_not_found", `Song not found: ${fileId}`, { status: 404 });
    }
    const changedBy = input.changedBy.slice(0, 200);
    const currentFileId = input.currentIndex >= 0 ? input.fileIds[input.currentIndex]! : null;
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(`DELETE FROM music_play_queue_entries WHERE server_user_id = ?`, [serverUserId]);
      await this.db.raw.run(
        `INSERT INTO music_play_queue (server_user_id, current_file_id, current_index, position_ms, changed_at, changed_by) VALUES (?, ?, ?, ?, ?, ?)
         ON CONFLICT(server_user_id) DO UPDATE SET current_file_id = excluded.current_file_id, current_index = excluded.current_index,
           position_ms = excluded.position_ms, changed_at = excluded.changed_at, changed_by = excluded.changed_by`,
        [serverUserId, currentFileId, input.currentIndex, Math.round(input.positionMs), Date.now(), changedBy],
      );
      for (let i = 0; i < input.fileIds.length; i++) {
        await this.db.raw.run(
          `INSERT INTO music_play_queue_entries (server_user_id, position, file_id) VALUES (?, ?, ?)`,
          [serverUserId, i + 1, input.fileIds[i]],
        );
      }
    });
  }

  // ── Stateful album lists ─────────────────────────────────────────────────

  async statefulAlbumIds(serverUserId: string, type: string, size: number, offset: number): Promise<string[]> {
    if (!serverUserId || serverUserId === "-1") return [];
    if (type === "starred") {
      const rows = await this.db.raw.all<{ object_id: string }>(
        `SELECT object_id FROM music_playback_marks WHERE server_user_id = ? AND kind = 'album' AND starred_at > 0 ORDER BY starred_at DESC LIMIT ? OFFSET ?`,
        [serverUserId, size, offset],
      );
      return rows.map((row) => row.object_id);
    }
    if (type === "highest") {
      const rows = await this.db.raw.all<{ object_id: string }>(
        `SELECT object_id FROM music_playback_marks WHERE server_user_id = ? AND kind = 'album' AND rating > 0 ORDER BY rating DESC, updated_at DESC LIMIT ? OFFSET ?`,
        [serverUserId, size, offset],
      );
      return rows.map((row) => row.object_id);
    }
    if (type === "frequent" || type === "recent") {
      const order = type === "frequent" ? `COUNT(*) DESC, MAX(e.played_at) DESC` : `MAX(e.played_at) DESC`;
      const rows = await this.db.raw.all<{ album_id: string }>(
        `SELECT f.album_id FROM music_play_events e JOIN music_files f ON f.id = e.file_id
         WHERE e.server_user_id = ? AND e.submission = 1
         GROUP BY f.album_id ORDER BY ${order} LIMIT ? OFFSET ?`,
        [serverUserId, size, offset],
      );
      return rows.map((row) => row.album_id);
    }
    return [];
  }

  // ── Subsonic playlists (per user, keyed by file id) ─────────────────────

  private mapPlaylist(row: Row, ownerName: string): SubsonicPlaylist {
    return {
      id: String(row.id),
      ownerId: String(row.server_user_id),
      owner: ownerName,
      name: String(row.name ?? ""),
      comment: String(row.comment ?? ""),
      public: bool(row.public),
      songCount: Number(row.song_count ?? 0),
      durationSec: Math.round(Number(row.duration_ms ?? 0) / 1000),
      created: Number(row.created_at ?? 0),
      changed: Number(row.updated_at ?? 0),
    };
  }

  async listPlaylists(serverUserId: string): Promise<SubsonicPlaylist[]> {
    if (!serverUserId || serverUserId === "-1") return [];
    const owner = await this.db.raw.get<{ username: string }>(`SELECT username FROM music_server_users WHERE id = ?`, [serverUserId]);
    const rows = await this.db.raw.all<Row>(
      `SELECT p.*,
         (SELECT COUNT(*) FROM music_playlist_entries e WHERE e.playlist_id = p.id) AS song_count,
         (SELECT COALESCE(SUM(COALESCE(NULLIF(f.duration_ms, 0), t.duration_ms)), 0)
          FROM music_playlist_entries e JOIN music_files f ON f.id = e.file_id LEFT JOIN music_tracks t ON t.id = f.track_id
          WHERE e.playlist_id = p.id) AS duration_ms
       FROM music_playlists p
       WHERE p.server_user_id = ? OR p.public = 1
       ORDER BY p.updated_at DESC, p.id DESC LIMIT 100`,
      [serverUserId],
    );
    return rows.map((row) => this.mapPlaylist(row, owner?.username ?? ""));
  }

  async getPlaylist(serverUserId: string, playlistId: string): Promise<{ playlist: SubsonicPlaylist; fileIds: string[] } | null> {
    if (!serverUserId || serverUserId === "-1") return null;
    const row = await this.db.raw.get<Row>(
      `SELECT p.*,
         (SELECT COUNT(*) FROM music_playlist_entries e WHERE e.playlist_id = p.id) AS song_count,
         (SELECT COALESCE(SUM(COALESCE(NULLIF(f.duration_ms, 0), t.duration_ms)), 0)
          FROM music_playlist_entries e JOIN music_files f ON f.id = e.file_id LEFT JOIN music_tracks t ON t.id = f.track_id
          WHERE e.playlist_id = p.id) AS duration_ms
       FROM music_playlists p WHERE p.id = ?`,
      [playlistId],
    );
    if (!row) return null;
    if (String(row.server_user_id) !== serverUserId && !bool(row.public)) {
      throw new WhydahError("subsonic_forbidden", "This playlist is private.", { status: 403 });
    }
    const owner = await this.db.raw.get<{ username: string }>(`SELECT username FROM music_server_users WHERE id = ?`, [row.server_user_id]);
    const entries = await this.db.raw.all<{ file_id: string }>(
      `SELECT file_id FROM music_playlist_entries WHERE playlist_id = ? ORDER BY position ASC`,
      [playlistId],
    );
    return { playlist: this.mapPlaylist(row, owner?.username ?? ""), fileIds: entries.map((entry) => entry.file_id) };
  }

  private async requirePlaylistOwner(serverUserId: string, playlistId: string): Promise<Row> {
    this.requireNamed(serverUserId);
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_playlists WHERE id = ?`, [playlistId]);
    if (!row) throw new WhydahError("subsonic_not_found", "Playlist not found", { status: 404 });
    if (String(row.server_user_id) !== serverUserId) throw new WhydahError("subsonic_forbidden", "Only the owner can change this playlist.", { status: 403 });
    return row;
  }

  private async validateFileIds(fileIds: string[]): Promise<void> {
    if (fileIds.length > 500) throw new WhydahError("subsonic_parameter", "Playlists are limited to 500 entries.", { status: 400 });
    for (const fileId of fileIds) {
      const found = await this.db.raw.get<{ id: string }>(`SELECT id FROM music_files WHERE id = ?`, [fileId]);
      if (!found) throw new WhydahError("subsonic_not_found", `Song not found: ${fileId}`, { status: 404 });
    }
  }

  private async writeEntries(playlistId: string, fileIds: string[]): Promise<void> {
    await this.db.raw.run(`DELETE FROM music_playlist_entries WHERE playlist_id = ?`, [playlistId]);
    for (let i = 0; i < fileIds.length; i++) {
      await this.db.raw.run(`INSERT INTO music_playlist_entries (id, playlist_id, file_id, position) VALUES (?, ?, ?, ?)`, [ulid(), playlistId, fileIds[i], i + 1]);
    }
  }

  async createPlaylist(serverUserId: string, input: { name: string; comment?: string; public?: boolean; fileIds: string[] }): Promise<{ playlist: SubsonicPlaylist; fileIds: string[] }> {
    this.requireNamed(serverUserId);
    const name = (input.name ?? "").trim();
    if (!name || name.length > 200) throw new WhydahError("subsonic_parameter", "Playlist names must be 1–200 characters.", { status: 400 });
    const comment = (input.comment ?? "").slice(0, 2000);
    await this.validateFileIds(input.fileIds);
    const id = ulid();
    const now = Date.now();
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(
        `INSERT INTO music_playlists (id, server_user_id, name, comment, public, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
        [id, serverUserId, name, comment, input.public ? 1 : 0, now, now],
      );
      await this.writeEntries(id, input.fileIds);
    });
    return (await this.getPlaylist(serverUserId, id))!;
  }

  async updatePlaylist(
    serverUserId: string,
    playlistId: string,
    patch: { name?: string; comment?: string; public?: boolean; addFileIds?: string[]; removeFileIds?: string[]; removeIndices?: number[]; replaceFileIds?: string[] },
  ): Promise<{ playlist: SubsonicPlaylist; fileIds: string[] }> {
    await this.requirePlaylistOwner(serverUserId, playlistId);
    const current = await this.getPlaylist(serverUserId, playlistId);
    let fileIds = current?.fileIds ?? [];
    if (patch.replaceFileIds) {
      await this.validateFileIds(patch.replaceFileIds);
      fileIds = [...patch.replaceFileIds];
    }
    if (patch.removeIndices?.length) {
      const indices = new Set(patch.removeIndices);
      for (const index of indices) {
        if (!Number.isInteger(index) || index < 0 || index >= fileIds.length) {
          throw new WhydahError("subsonic_parameter", "Playlist index out of range.", { status: 400 });
        }
      }
      fileIds = fileIds.filter((_, index) => !indices.has(index));
    }
    if (patch.removeFileIds?.length) {
      const remove = new Set(patch.removeFileIds);
      fileIds = fileIds.filter((fileId) => !remove.has(fileId));
    }
    if (patch.addFileIds?.length) {
      await this.validateFileIds(patch.addFileIds);
      fileIds = [...fileIds, ...patch.addFileIds];
    }
    if (fileIds.length > 500) throw new WhydahError("subsonic_parameter", "Playlists are limited to 500 entries.", { status: 400 });
    const updates: string[] = [];
    const params: unknown[] = [];
    if (patch.name !== undefined) {
      const name = patch.name.trim();
      if (!name || name.length > 200) throw new WhydahError("subsonic_parameter", "Playlist names must be 1–200 characters.", { status: 400 });
      updates.push("name = ?");
      params.push(name);
    }
    if (patch.comment !== undefined) {
      updates.push("comment = ?");
      params.push(patch.comment.slice(0, 2000));
    }
    if (patch.public !== undefined) {
      updates.push("public = ?");
      params.push(patch.public ? 1 : 0);
    }
    updates.push("updated_at = ?");
    params.push(Date.now(), playlistId);
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(`UPDATE music_playlists SET ${updates.join(", ")} WHERE id = ?`, params);
      await this.writeEntries(playlistId, fileIds);
    });
    return (await this.getPlaylist(serverUserId, playlistId))!;
  }

  async deletePlaylist(serverUserId: string, playlistId: string): Promise<void> {
    await this.requirePlaylistOwner(serverUserId, playlistId);
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(`DELETE FROM music_playlist_entries WHERE playlist_id = ?`, [playlistId]);
      await this.db.raw.run(`DELETE FROM music_playlists WHERE id = ?`, [playlistId]);
    });
  }
}
