import { execFile } from "node:child_process";
import { existsSync } from "node:fs";
import { mkdir, readdir, rename, rm, stat, unlink } from "node:fs/promises";
import { join } from "node:path";
import { promisify } from "node:util";
import type { Db } from "../db/index.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import { buildStreamFfmpegArgs } from "./transcode.js";

const execFileAsync = promisify(execFile);

export interface StreamCacheStats {
  entries: number;
  sizeBytes: number;
  limitBytes: number;
  hits: number;
  misses: number;
  direct: number;
  live: number;
  offset: number;
  activeFills: number;
  fillFailures: number;
}

type Row = Record<string, unknown>;

function validProfileKey(key: string): boolean {
  return /^[a-z0-9]+-\d{1,4}$/i.test(key) && key.length <= 64;
}

export class MusicStreamCache {
  readonly root: string;
  private counters = { hits: 0, misses: 0, direct: 0, live: 0, offset: 0, fillFailures: 0 };
  private inflight = new Map<string, Promise<void>>();
  private activeFills = 0;
  private readonly maxFills = 4;

  constructor(
    private readonly deps: { db: Db; logger?: Logger; storageDir: string; ffmpegPath?: string },
  ) {
    this.root = join(deps.storageDir, ".whydah-stream-cache");
  }

  static profileKey(codec: string, bitrateKbps: number): string {
    return `${codec}-${Math.max(0, Math.round(bitrateKbps))}`;
  }

  countDirect(): void {
    this.counters.direct++;
  }

  countLive(): void {
    this.counters.live++;
  }

  countOffset(): void {
    this.counters.offset++;
  }

  private entryPath(fileId: string, profileKey: string): string {
    return join(fileId, `${profileKey}.cache`);
  }

  async get(fileId: string, profileKey: string, sourceSha: string): Promise<string | null> {
    if (!validProfileKey(profileKey)) return null;
    const row = await this.deps.db.raw.get<Row>(
      `SELECT * FROM music_stream_cache WHERE file_id = ? AND profile_key = ?`,
      [fileId, profileKey],
    );
    if (!row) {
      this.counters.misses++;
      return null;
    }
    const full = join(this.root, String(row.relative_path));
    const valid = String(row.source_sha256 ?? "") === sourceSha && existsSync(full);
    if (!valid) {
      await this.deps.db.raw.run(`DELETE FROM music_stream_cache WHERE id = ?`, [row.id]);
      await unlink(full).catch(() => undefined);
      this.counters.misses++;
      return null;
    }
    await this.deps.db.raw.run(`UPDATE music_stream_cache SET last_used_at = ? WHERE id = ?`, [Date.now(), row.id]);
    this.counters.hits++;
    return full;
  }

  private async evict(limitBytes: number, keepId: string): Promise<void> {
    const totalRow = await this.deps.db.raw.get<{ total: number | null }>(`SELECT SUM(size_bytes) AS total FROM music_stream_cache`);
    let total = Number(totalRow?.total ?? 0);
    if (total <= limitBytes) return;
    const rows = await this.deps.db.raw.all<Row>(
      `SELECT * FROM music_stream_cache WHERE id != ? ORDER BY last_used_at ASC, id ASC`,
      [keepId],
    );
    for (const row of rows) {
      if (total <= limitBytes) break;
      await this.deps.db.raw.run(`DELETE FROM music_stream_cache WHERE id = ?`, [row.id]);
      await unlink(join(this.root, String(row.relative_path))).catch(() => undefined);
      total -= Number(row.size_bytes ?? 0);
    }
  }

  /** Encodes a full converted stream into the cache. Deduplicated per (file, profile). */
  ensure(fileId: string, profileKey: string, codec: string, bitrateKbps: number, sourcePath: string, sourceSha: string, limitMb: number): void {
    const key = `${fileId}:${profileKey}`;
    if (this.inflight.has(key)) return;
    if (this.activeFills >= 32) return;
    const task = (async () => {
      this.activeFills++;
      const dir = join(this.root, fileId);
      const rel = this.entryPath(fileId, profileKey);
      const dest = join(this.root, rel);
      const part = `${dest}.part`;
      try {
        await mkdir(dir, { recursive: true });
        const baseArgs = buildStreamFfmpegArgs(codec, bitrateKbps, 0);
        const args = baseArgs.map((arg) => (arg === "pipe:0" ? sourcePath : arg === "pipe:1" ? part : arg));
        const bin = this.deps.ffmpegPath ?? process.env.WHYDAH_FFMPEG_PATH ?? "ffmpeg";
        await execFileAsync(bin, args, { timeout: 30 * 60_000, maxBuffer: 1024 * 1024, windowsHide: true });
        const statResult = await stat(part);
        if (statResult.size <= 0) throw new Error("empty cache fill");
        await rename(part, dest);
        const now = Date.now();
        await this.deps.db.raw.run(
          `INSERT INTO music_stream_cache (id, file_id, profile_key, relative_path, size_bytes, source_sha256, codec, bitrate_kbps, created_at, last_used_at)
           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
           ON CONFLICT(file_id, profile_key) DO UPDATE SET relative_path = excluded.relative_path, size_bytes = excluded.size_bytes,
             source_sha256 = excluded.source_sha256, codec = excluded.codec, bitrate_kbps = excluded.bitrate_kbps, last_used_at = excluded.last_used_at`,
          [ulid(), fileId, profileKey, rel.split("\\").join("/"), statResult.size, sourceSha, codec, bitrateKbps, now, now],
        );
        const row = await this.deps.db.raw.get<{ id: string }>(`SELECT id FROM music_stream_cache WHERE file_id = ? AND profile_key = ?`, [fileId, profileKey]);
        if (row) await this.evict(Math.max(64, limitMb) * 1024 * 1024, row.id);
      } catch (err) {
        this.counters.fillFailures++;
        await unlink(part).catch(() => undefined);
        this.deps.logger?.warn({ err, fileId, profileKey }, "music stream cache fill failed");
      } finally {
        this.activeFills--;
        this.inflight.delete(key);
      }
    })();
    this.inflight.set(key, task);
  }

  async stats(limitMb: number): Promise<StreamCacheStats> {
    const row = await this.deps.db.raw.get<{ n: number | null; total: number | null }>(
      `SELECT COUNT(*) AS n, SUM(size_bytes) AS total FROM music_stream_cache`,
    );
    return {
      entries: Number(row?.n ?? 0),
      sizeBytes: Number(row?.total ?? 0),
      limitBytes: Math.max(64, limitMb) * 1024 * 1024,
      hits: this.counters.hits,
      misses: this.counters.misses,
      direct: this.counters.direct,
      live: this.counters.live,
      offset: this.counters.offset,
      activeFills: this.activeFills,
      fillFailures: this.counters.fillFailures,
    };
  }

  /** Removes all cached files and rows; never touches registered music. */
  async clear(): Promise<void> {
    await this.deps.db.raw.run(`DELETE FROM music_stream_cache`);
    await rm(this.root, { recursive: true, force: true }).catch(() => undefined);
  }

  /** Startup pruning: remove crash residue and rows whose file is gone. */
  async prune(): Promise<void> {
    try {
      if (!existsSync(this.root)) return;
      const dirs = await readdir(this.root, { withFileTypes: true });
      for (const dir of dirs) {
        if (!dir.isDirectory()) continue;
        const files = await readdir(join(this.root, dir.name)).catch(() => []);
        for (const name of files) {
          if (name.endsWith(".part")) await unlink(join(this.root, dir.name, name)).catch(() => undefined);
        }
      }
      const rows = await this.deps.db.raw.all<Row>(`SELECT * FROM music_stream_cache`);
      for (const row of rows) {
        const fileStill = await this.deps.db.raw.get<{ id: string }>(`SELECT id FROM music_files WHERE id = ?`, [row.file_id]);
        const cachedPath = join(this.root, String(row.relative_path));
        if (!fileStill || !existsSync(cachedPath)) {
          await this.deps.db.raw.run(`DELETE FROM music_stream_cache WHERE id = ?`, [row.id]);
          await unlink(cachedPath).catch(() => undefined);
        }
      }
    } catch (err) {
      this.deps.logger?.warn({ err }, "music stream cache prune failed");
    }
  }
}
