import { readdir, stat } from "node:fs/promises";
import { join, extname, basename } from "node:path";
import type { Db } from "../db/index.js";
import { isEpisodicKind, usesAbsoluteNumbering } from "../modules/kinds.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import { fsErrorCode, isTransientFsError } from "../lib/fs-errors.js";
import { transient } from "../lib/errors.js";
import { parseReleaseName } from "../release/parser.js";
import type { ParsedRelease } from "../release/types.js";

/**
 * Staged discovery (spec §6.1). Stage 0 only walks the filesystem and records
 * identity; it NEVER invokes ffprobe. Parsing (stage 1) is pure string work.
 * The analyzer (stage 3) is a separate queue that this module never calls.
 */

export interface ScanOptions {
  rootFolderId: string;
  path: string;
  kind: "movie" | "series" | "anime";
  videoExtensions: string[];
  batchSize: number;
  followSymlinks: boolean;
  /** Skip ffprobe/analysis entirely — always true for scans. */
  signal?: AbortSignal;
  onProgress?: (progress: { scanned: number; added: number; changed: number; removed: number; path: string }) => void;
}

export interface ScanResult {
  scanned: number;
  added: number;
  changed: number;
  unchanged: number;
  removed: number;
  unmapped: number;
  durationMs: number;
}

interface WalkedFile {
  path: string;
  size: number;
  mtime: number;
  dev: string | null;
  inode: string | null;
}

export class LibraryScanner {
  constructor(
    private readonly deps: { db: Db; logger: Logger },
  ) {}

  /** Walks a root folder, writing only deltas. */
  async scan(opts: ScanOptions): Promise<ScanResult> {
    const started = Date.now();
    const extSet = new Set(opts.videoExtensions.map((e) => e.toLowerCase()));
    const result: ScanResult = { scanned: 0, added: 0, changed: 0, unchanged: 0, removed: 0, unmapped: 0, durationMs: 0 };
    const seen = new Set<string>();

    const existing = await this.deps.db.raw.all<{ id: string; path: string; size: number; mtime: number; status: string }>(
      `SELECT id, path, size, mtime, status FROM media_files WHERE path LIKE ?`,
      [`${opts.path.replace(/[%_]/g, (m) => `\\${m}`)}%`],
    );
    const byPath = new Map(existing.map((e) => [e.path, e]));

    let pending: WalkedFile[] = [];
    const flush = async () => {
      if (pending.length === 0) return;
      await this.deps.db.raw.transaction(async () => {
        for (const file of pending) {
          const prior = byPath.get(file.path);
          const parsed = this.parse(file.path, opts.kind);
          if (!prior) {
            await this.deps.db.raw.run(
              `INSERT INTO media_files (id, path, size, mtime, dev, inode, kind, parsed_title, parsed_year, parsed_season, parsed_episode, parsed_absolute, parsed_group, parsed_release, status, added_at, last_seen_at)
               VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'unmapped', ?, ?)`,
              [
                ulid(), file.path, file.size, file.mtime, file.dev, file.inode, opts.kind,
                parsed.cleanTitle, parsed.year ?? null, parsed.season ?? null,
                parsed.episodes[0] ?? null, parsed.absoluteEpisodes[0] ?? null, parsed.releaseGroup ?? null,
                JSON.stringify(parsed), Date.now(), Date.now(),
              ],
            );
            result.added++;
            result.unmapped++;
          } else if (prior.size !== file.size || prior.mtime !== file.mtime) {
            await this.deps.db.raw.run(
              `UPDATE media_files SET size = ?, mtime = ?, dev = ?, inode = ?, last_seen_at = ?, status = CASE WHEN status = 'missing' THEN 'unmapped' ELSE status END WHERE id = ?`,
              [file.size, file.mtime, file.dev, file.inode, Date.now(), prior.id],
            );
            // Invalidate only this file's analysis; the analyzer will requeue if needed.
            await this.deps.db.raw.run(`UPDATE media_files SET analysis_id = NULL WHERE id = ?`, [prior.id]);
            result.changed++;
          } else {
            result.unchanged++;
            await this.deps.db.raw.run(`UPDATE media_files SET last_seen_at = ? WHERE id = ?`, [Date.now(), prior.id]);
          }
        }
      });
      pending = [];
    };

    const walk = async (dir: string): Promise<void> => {
      if (opts.signal?.aborted) throw opts.signal.reason ?? new Error("cancelled");
      let entries;
      try {
        entries = await readdir(dir, { withFileTypes: true });
      } catch (err) {
        // A failed root read must not be treated as "all files vanished" and
        // mark the library missing. Network mounts commonly return ESTALE/EIO
        // while reconnecting, so surface those as retryable.
        if (dir === opts.path) {
          if (isTransientFsError(err) || fsErrorCode(err) === "ENOENT") {
            throw transient("storage_unavailable", `Cannot read root folder ${dir}: ${(err as Error).message}`, { code: fsErrorCode(err) });
          }
          throw err;
        }
        if (isTransientFsError(err)) {
          throw transient("storage_unavailable", `Cannot read ${dir}: ${(err as Error).message}`, { code: fsErrorCode(err) });
        }
        this.deps.logger.warn({ dir, err }, "scan: unreadable directory");
        return;
      }
      for (const entry of entries) {
        const full = join(dir, entry.name);
        if (entry.isSymbolicLink() && !opts.followSymlinks) continue;
        if (entry.isDirectory()) {
          await walk(full);
          continue;
        }
        if (!entry.isFile() && !(entry.isSymbolicLink() && opts.followSymlinks)) continue;
        if (!extSet.has(extname(entry.name).toLowerCase())) continue;
        try {
          const st = await stat(full);
          seen.add(full);
          pending.push({ path: full, size: st.size, mtime: Math.floor(st.mtimeMs), dev: String(st.dev ?? ""), inode: String(st.ino ?? "") });
          result.scanned++;
          if (pending.length >= opts.batchSize) await flush();
          opts.onProgress?.({ ...result, path: full });
        } catch (err) {
          this.deps.logger.debug({ file: full, err }, "scan: stat failed");
        }
      }
    };

    await walk(opts.path);
    await flush();

    // Mark vanished files as missing (never delete rows; history is kept).
    for (const row of existing) {
      if (!seen.has(row.path) && row.status !== "missing") {
        await this.deps.db.raw.run(`UPDATE media_files SET status = 'missing' WHERE id = ?`, [row.id]);
        result.removed++;
      }
    }
    result.durationMs = Date.now() - started;
    return result;
  }

  /** Stage 1: filename parse only. */
  private parse(path: string, kind: "movie" | "series" | "anime"): ParsedRelease {
    const name = basename(path);
    return parseReleaseName(name, { anime: usesAbsoluteNumbering(kind), mediaType: kind === "movie" ? "movie" : kind });
  }
}
