import { lstat } from "node:fs/promises";
import type { Db } from "../db/index.js";
import { WhydahError } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import { mapArtist, mapAlbum, mapTrack } from "./catalog.js";
import { resolveInsideRoot } from "./scanner.js";
import type { MusicFile, TagDocument } from "./types.js";

type Row = Record<string, unknown>;

function bool(value: unknown): boolean {
  return value === true || value === 1 || value === "1" || value === "true";
}

export function mapFile(row: Row): MusicFile {
  return {
    id: String(row.id),
    artistId: String(row.artist_id),
    albumId: String(row.album_id),
    trackId: row.track_id ? String(row.track_id) : null,
    root: String(row.root ?? ""),
    relativePath: String(row.relative_path),
    sizeBytes: Number(row.size_bytes ?? 0),
    sha256: String(row.sha256 ?? ""),
    format: String(row.format ?? ""),
    bitrate: Number(row.bitrate ?? 0),
    sampleRate: Number(row.sample_rate ?? 0),
    channels: Number(row.channels ?? 0),
    durationMs: Number(row.duration_ms ?? 0),
    tagJson: String(row.tag_json ?? "{}"),
    importedAt: Number(row.imported_at ?? 0),
    origin: String(row.origin ?? "existing"),
    sourceName: String(row.source_name ?? ""),
    variantRole: row.variant_role === "archive" ? "archive" : row.variant_role === "variant" ? "variant" : "primary",
    variantProfile: String(row.variant_profile ?? ""),
  };
}

export function absoluteMusicPath(file: { root: string; relativePath: string }): string {
  return resolveInsideRoot(file.root, file.relativePath);
}

export interface RegisterFileInput {
  artistId: string;
  albumId: string;
  trackId: string | null;
  root: string;
  relativePath: string;
  sizeBytes: number;
  sha256: string;
  tags: TagDocument;
  origin?: string;
  sourceName?: string;
  variantRole?: "primary" | "archive" | "variant";
  variantProfile?: string;
}

/** Registration of verified audio files; never moves or edits media. */
export class MusicLibrary {
  constructor(private readonly deps: { db: Db; logger?: Logger }) {}

  private get db(): Db {
    return this.deps.db;
  }

  async findFileByPath(root: string, relativePath: string): Promise<MusicFile | null> {
    const row = await this.db.raw.get<Row>(
      `SELECT * FROM music_files WHERE root = ? AND relative_path = ?`,
      [root, relativePath],
    );
    return row ? mapFile(row) : null;
  }

  async getFile(id: string): Promise<MusicFile | null> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_files WHERE id = ?`, [id]);
    return row ? mapFile(row) : null;
  }

  async listFiles(opts: { page?: number; limit?: number; query?: string; albumId?: string; trackId?: string; artistId?: string } = {}): Promise<{ items: Array<MusicFile & { artistName: string; albumTitle: string; trackTitle: string; trackNumber: number | null; disc: number | null }>; total: number }> {
    const limit = Math.min(Math.max(opts.limit ?? 100, 1), 500);
    const page = Math.max(opts.page ?? 1, 1);
    const clauses: string[] = [];
    const params: unknown[] = [];
    if (opts.albumId) {
      clauses.push(`f.album_id = ?`);
      params.push(opts.albumId);
    }
    if (opts.artistId) {
      clauses.push(`f.artist_id = ?`);
      params.push(opts.artistId);
    }
    if (opts.trackId) {
      clauses.push(`f.track_id = ?`);
      params.push(opts.trackId);
    }
    if (opts.query) {
      const like = `%${opts.query.trim().toLowerCase()}%`;
      clauses.push(`(lower(f.relative_path) LIKE ? OR lower(a.name) LIKE ? OR lower(al.title) LIKE ?)`);
      params.push(like, like, like);
    }
    const where = clauses.length ? `WHERE ${clauses.join(" AND ")}` : "";
    const from = `FROM music_files f
      JOIN music_artists a ON a.id = f.artist_id
      JOIN music_albums al ON al.id = f.album_id
      LEFT JOIN music_tracks t ON t.id = f.track_id ${where}`;
    const total = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n ${from}`, params);
    const rows = await this.db.raw.all<Row>(
      `SELECT f.*, a.name AS artist_name, al.title AS album_title, t.title AS track_title, t.number AS track_number, t.disc AS track_disc
       ${from}
       ORDER BY lower(a.sort_name) ASC, lower(al.title) ASC, t.disc ASC, t.number ASC, f.relative_path ASC
       LIMIT ? OFFSET ?`,
      [...params, limit, (page - 1) * limit],
    );
    return {
      items: rows.map((row) => ({
        ...mapFile(row),
        artistName: String(row.artist_name ?? ""),
        albumTitle: String(row.album_title ?? ""),
        trackTitle: String(row.track_title ?? ""),
        trackNumber: row.track_number === null || row.track_number === undefined ? null : Number(row.track_number),
        disc: row.track_disc === null || row.track_disc === undefined ? null : Number(row.track_disc),
      })),
      total: total?.n ?? 0,
    };
  }

  /**
   * Verifies the file on disk still matches the observed size/mtime/sha and
   * inserts or updates the `music_files` row for (root, relativePath).
   */
  async registerFile(input: RegisterFileInput, opts: { verifyPath?: boolean } = {}): Promise<MusicFile> {
    const absolutePath = resolveInsideRoot(input.root, input.relativePath);
    if (opts.verifyPath !== false) {
      const stat = await lstat(absolutePath).catch(() => null);
      if (!stat || !stat.isFile() || stat.isSymbolicLink()) {
        throw new WhydahError("music_file_missing", `The file is no longer readable: ${input.relativePath}`, { status: 409 });
      }
      if (stat.size !== input.sizeBytes) {
        throw new WhydahError("music_file_changed", `The file changed size while importing: ${input.relativePath}`, { status: 409 });
      }
    }
    const now = Date.now();
    const existing = await this.findFileByPath(input.root, input.relativePath);
    if (existing) {
      await this.db.raw.run(
        `UPDATE music_files SET artist_id = ?, album_id = ?, track_id = ?, size_bytes = ?, sha256 = ?, format = ?, bitrate = ?,
           sample_rate = ?, channels = ?, duration_ms = ?, tag_json = ?, variant_role = ?, variant_profile = ?, origin = ?
         WHERE id = ?`,
        [
          input.artistId,
          input.albumId,
          input.trackId,
          input.sizeBytes,
          input.sha256,
          input.tags.format,
          input.tags.bitrate,
          input.tags.sampleRate,
          input.tags.channels,
          input.tags.durationMs,
          JSON.stringify(input.tags),
          input.variantRole ?? existing.variantRole,
          input.variantProfile ?? existing.variantProfile,
          input.origin ?? existing.origin,
          existing.id,
        ],
      );
      await this.refreshStatuses(input.albumId, input.artistId);
      return (await this.getFile(existing.id))!;
    }
    const id = ulid();
    await this.db.raw.run(
      `INSERT INTO music_files (id, artist_id, album_id, track_id, root, relative_path, size_bytes, sha256, format, bitrate, sample_rate, channels, duration_ms, tag_json, imported_at, origin, source_name, variant_role, variant_profile)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      [
        id,
        input.artistId,
        input.albumId,
        input.trackId,
        input.root,
        input.relativePath,
        input.sizeBytes,
        input.sha256,
        input.tags.format,
        input.tags.bitrate,
        input.tags.sampleRate,
        input.tags.channels,
        input.tags.durationMs,
        JSON.stringify(input.tags),
        now,
        input.origin ?? "existing",
        input.sourceName ?? "",
        input.variantRole ?? "primary",
        input.variantProfile ?? "",
      ],
    );
    await this.refreshStatuses(input.albumId, input.artistId);
    return (await this.getFile(id))!;
  }

  async refreshStatuses(albumId: string, artistId: string): Promise<void> {
    const album = await this.db.raw.get<{ n: number }>(
      `SELECT COUNT(*) AS n FROM music_files WHERE album_id = ? AND variant_role = 'primary'`,
      [albumId],
    );
    await this.db.raw.run(`UPDATE music_albums SET status = ?, updated_at = ? WHERE id = ?`, [
      (album?.n ?? 0) > 0 ? "available" : "missing",
      Date.now(),
      albumId,
    ]);
    const artist = await this.db.raw.get<{ n: number }>(
      `SELECT COUNT(*) AS n FROM music_files WHERE artist_id = ? AND variant_role = 'primary'`,
      [artistId],
    );
    await this.db.raw.run(`UPDATE music_artists SET status = ?, updated_at = ? WHERE id = ?`, [
      (artist?.n ?? 0) > 0 ? "available" : "missing",
      Date.now(),
      artistId,
    ]);
  }

  async updateFileLocation(id: string, root: string, relativePath: string, tags: TagDocument, sha256: string, sizeBytes: number): Promise<void> {
    await this.db.raw.run(
      `UPDATE music_files SET root = ?, relative_path = ?, tag_json = ?, sha256 = ?, size_bytes = ?, size_bytes = ?, format = ?, bitrate = ?, duration_ms = ? WHERE id = ?`,
      [root, relativePath, JSON.stringify(tags), sha256, sizeBytes, sizeBytes, tags.format, tags.bitrate, tags.durationMs, id],
    );
  }

  async updateFileTags(id: string, tags: TagDocument, sha256: string, sizeBytes: number): Promise<void> {
    await this.db.raw.run(
      `UPDATE music_files SET tag_json = ?, sha256 = ?, size_bytes = ?, format = ?, bitrate = ?, duration_ms = ? WHERE id = ?`,
      [JSON.stringify(tags), sha256, sizeBytes, tags.format, tags.bitrate, tags.durationMs, id],
    );
  }

  async deleteFileRow(id: string): Promise<MusicFile | null> {
    const file = await this.getFile(id);
    if (!file) return null;
    await this.db.raw.run(`DELETE FROM music_files WHERE id = ?`, [id]);
    await this.refreshStatuses(file.albumId, file.artistId);
    return file;
  }
}

