import { access, link, mkdtemp, rename, rm, stat, statfs, symlink, writeFile } from "node:fs/promises";
import { constants as fsConstants } from "node:fs";
import { join } from "node:path";
import { ulid } from "../lib/ids.js";
import type { Db } from "../db/index.js";
import type { EventBus } from "../lib/events.js";
import type { ConfigService } from "../catalog/config.js";

/**
 * Storage management (spec §21): usage by library/kind, per-root free space and
 * quota checks, forecasts, duplicate detection, and cleanup *previews*.
 * Nothing is ever deleted here — cleanup returns a plan for the user to apply.
 */
export interface RootCapabilities {
  checkedAt: number;
  exists: boolean;
  readable: boolean;
  writable: boolean;
  executable: boolean;
  hardlink: boolean;
  rename: boolean;
  symlink: boolean;
  error?: string;
}

export class StorageService {
  private readonly lastAvailability = new Map<string, boolean>();

  constructor(
    private readonly deps: { db: Db; config: ConfigService; events?: EventBus },
  ) {}

  /**
   * Probes a root folder's filesystem semantics with a tiny hidden directory.
   * Network filesystems often support read/write but not hardlinks, symlinks or
   * atomic renames; imports silently copy when hardlinks fail, so surfacing
   * this at configuration time avoids surprises.
   */
  async probeRootCapabilities(path: string): Promise<RootCapabilities> {
    const result: RootCapabilities = {
      checkedAt: Date.now(), exists: false, readable: false, writable: false, executable: false,
      hardlink: false, rename: false, symlink: false,
    };
    const can = (mode: number) => access(path, mode).then(() => true).catch(() => false);
    try {
      const info = await stat(path);
      result.exists = true;
      if (!info.isDirectory()) {
        result.error = "Path is not a directory";
        return result;
      }
      [result.readable, result.writable, result.executable] = await Promise.all([
        can(fsConstants.R_OK), can(fsConstants.W_OK), can(fsConstants.X_OK),
      ]);
      if (!result.writable || !result.executable) {
        result.error = "Folder is not writable and traversable by the Whydah user";
        return result;
      }
      const dir = await mkdtemp(join(path, ".whydah-probe-"));
      try {
        const first = join(dir, "a");
        const second = join(dir, "b");
        const third = join(dir, "c");
        const linkPath = join(dir, "d");
        await writeFile(first, "whydah");
        try {
          await link(first, second);
          result.hardlink = true;
        } catch {
          result.hardlink = false;
        }
        try {
          await rename(first, third);
          result.rename = true;
        } catch {
          result.rename = false;
        }
        try {
          await symlink(third, linkPath);
          result.symlink = true;
        } catch {
          result.symlink = false;
        }
      } finally {
        await rm(dir, { recursive: true, force: true }).catch(() => undefined);
      }
    } catch (err) {
      result.error = (err as Error).message;
    }
    return result;
  }

  /** Checks root availability and records activity on offline/online transitions. */
  async checkAvailability(): Promise<{ path: string; ok: boolean; error?: string }[]> {
    const roots = await this.deps.config.rootFolders();
    const results: { path: string; ok: boolean; error?: string }[] = [];
    for (const root of roots) {
      let ok = false;
      let error: string | undefined;
      try {
        const info = await stat(root.path);
        ok = info.isDirectory();
        if (!ok) error = "Path is not a directory";
      } catch (err) {
        error = (err as Error).message;
      }
      const previous = this.lastAvailability.get(root.path);
      if (ok && (!root.capabilities || previous === false)) {
        const capabilities = await this.probeRootCapabilities(root.path);
        await this.deps.config.saveRootCapabilities(root.id, capabilities);
      }
      if (!ok && previous !== false) {
        await this.deps.db.raw.run(
          `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'error', 'storage', ?, ?)`,
          [ulid(), Date.now(), `Storage unavailable: ${root.path}`, error ?? "The root folder cannot be reached"],
        );
        await this.deps.events?.emit("storage.unavailable", { path: root.path, error: error ?? "unreachable" });
      } else if (ok && previous === false) {
        await this.deps.db.raw.run(
          `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'storage', ?, ?)`,
          [ulid(), Date.now(), `Storage available again: ${root.path}`, "The root folder is reachable."],
        );
        await this.deps.events?.emit("storage.available", { path: root.path });
      }
      this.lastAvailability.set(root.path, ok);
      results.push({ path: root.path, ok, ...(error ? { error } : {}) });
    }
    return results;
  }

  async overview(): Promise<{
    roots: { id: string; path: string; category: string; totalBytes: number | null; freeBytes: number | null; usedBytes: number | null; libraryBytes: number; quotaBytes: number | null; belowMinimum: boolean; error?: string }[];
    byKind: { kind: string; bytes: number; files: number }[];
    byQuality: { quality: string; bytes: number; files: number }[];
    totalLibraryBytes: number;
  }> {
    const roots = await this.deps.config.rootFolders();
    const rootRows = await this.deps.db.raw.all<{ root_folder_id: string; bytes: number }>(
      `SELECT i.root_folder_id, SUM(f.size) AS bytes FROM media_files f JOIN library_items i ON i.id = f.item_id WHERE f.status != 'missing' GROUP BY i.root_folder_id`,
    );
    const libraryByRoot = new Map(rootRows.map((r) => [r.root_folder_id, Number(r.bytes)]));
    const byKind = await this.deps.db.raw.all<{ kind: string; bytes: number; files: number }>(
      `SELECT i.kind, SUM(f.size) AS bytes, COUNT(*) AS files FROM media_files f JOIN library_items i ON i.id = f.item_id WHERE f.status != 'missing' GROUP BY i.kind`,
    );
    const byQuality = await this.deps.db.raw.all<{ quality: string; bytes: number; files: number }>(
      `SELECT COALESCE(f.quality_json, 'unknown') AS quality, SUM(f.size) AS bytes, COUNT(*) AS files
       FROM media_files f WHERE f.status != 'missing' GROUP BY f.quality_json ORDER BY bytes DESC`,
    ).catch(() => [] as { quality: string; bytes: number; files: number }[]);
    const rootStats = await Promise.all(
      roots.map(async (root) => {
        try {
          const st = await statfs(root.path);
          const total = st.blocks * st.bsize;
          const free = st.bavail * st.bsize;
          const libraryBytes = libraryByRoot.get(root.id) ?? 0;
          const belowMinimum = root.freeSpaceMinGb != null && free < root.freeSpaceMinGb * 1024 ** 3;
          if (belowMinimum) {
            await this.deps.events?.emit("disk.low", { path: root.path, freeBytes: free, thresholdBytes: root.freeSpaceMinGb! * 1024 ** 3 });
          }
          return {
            id: root.id, path: root.path, category: root.category, totalBytes: total, freeBytes: free, usedBytes: total - free,
            libraryBytes, quotaBytes: root.quotaGb ? root.quotaGb * 1024 ** 3 : null, belowMinimum,
          };
        } catch (err) {
          return { id: root.id, path: root.path, category: root.category, totalBytes: null, freeBytes: null, usedBytes: null, libraryBytes: libraryByRoot.get(root.id) ?? 0, quotaBytes: null, belowMinimum: false, error: (err as Error).message };
        }
      }),
    );
    return {
      roots: rootStats,
      byKind: byKind.map((k) => ({ kind: k.kind, bytes: Number(k.bytes), files: Number(k.files) })),
      byQuality: byQuality.map((q) => ({ quality: String(q.quality), bytes: Number(q.bytes), files: Number(q.files) })),
      totalLibraryBytes: byKind.reduce((a, k) => a + Number(k.bytes), 0),
    };
  }

  /**
   * Permission self-check for installers: reports the uid/gid the app is
   * actually running as and whether each root folder can be read, written and
   * traversed. All three bits matter — an import needs directory write+execute,
   * and in-place metadata edits need file write.
   */
  async permissions(): Promise<{
    process: { uid: number | null; gid: number | null; platform: string };
    roots: {
      id: string;
      path: string;
      category: string;
      exists: boolean;
      readable: boolean;
      writable: boolean;
      executable: boolean;
      ownerUid: number | null;
      ownerGid: number | null;
      mode: string | null;
      error?: string;
    }[];
  }> {
    const roots = await this.deps.config.rootFolders();
    const uid = typeof process.getuid === "function" ? process.getuid() : null;
    const gid = typeof process.getgid === "function" ? process.getgid() : null;
    const can = async (path: string, mode: number) => access(path, mode).then(() => true).catch(() => false);
    const rootsInfo = await Promise.all(
      roots.map(async (root) => {
        const info = {
          id: root.id,
          path: root.path,
          category: root.category,
          exists: false,
          readable: false,
          writable: false,
          executable: false,
          ownerUid: null as number | null,
          ownerGid: null as number | null,
          mode: null as string | null,
        };
        try {
          const st = await stat(root.path);
          info.exists = true;
          info.ownerUid = Number.isFinite(st.uid) ? st.uid : null;
          info.ownerGid = Number.isFinite(st.gid) ? st.gid : null;
          info.mode = (st.mode & 0o777).toString(8).padStart(3, "0");
          [info.readable, info.writable, info.executable] = await Promise.all([
            can(root.path, fsConstants.R_OK),
            can(root.path, fsConstants.W_OK),
            can(root.path, fsConstants.X_OK),
          ]);
        } catch (err) {
          return { ...info, error: (err as Error).message };
        }
        return info;
      }),
    );
    return { process: { uid, gid, platform: process.platform }, roots: rootsInfo };
  }

  /** Files that look like the same episode/movie stored more than once. */
  async duplicates(): Promise<{ key: string; files: { id: string; path: string; size: number }[] }[]> {    const rows = await this.deps.db.raw.all<{ id: string; path: string; size: number; episode_id: string | null; item_id: string | null }>(
      `SELECT id, path, size, episode_id, item_id FROM media_files WHERE status != 'missing' AND item_id IS NOT NULL`,
    );
    const groups = new Map<string, { id: string; path: string; size: number }[]>();
    for (const r of rows) {
      const key = r.episode_id ?? `movie:${r.item_id}:${r.size}`;
      groups.set(key, [...(groups.get(key) ?? []), { id: r.id, path: r.path, size: r.size }]);
    }
    return [...groups.entries()].filter(([, files]) => files.length > 1).map(([key, files]) => ({ key, files }));
  }

  /** Cleanup preview: unmapped, missing, or duplicate files. Never deletes. */
  async cleanupPreview(): Promise<{
    unmapped: { id: string; path: string; size: number }[];
    missing: { id: string; path: string }[];
    duplicates: { keep: string; remove: string; size: number }[];
  }> {
    const unmapped = await this.deps.db.raw.all<{ id: string; path: string; size: number }>(`SELECT id, path, size FROM media_files WHERE status = 'unmapped'`);
    const missing = await this.deps.db.raw.all<{ id: string; path: string }>(`SELECT id, path FROM media_files WHERE status = 'missing'`);
    const dupGroups = await this.duplicates();
    const duplicates = dupGroups.map((g) => {
      const sorted = [...g.files].sort((a, b) => b.size - a.size);
      return { keep: sorted[0]!.path, remove: sorted.slice(1).map((f) => f.path).join(", "), size: sorted.slice(1).reduce((a, f) => a + f.size, 0) };
    });
    return { unmapped, missing, duplicates };
  }

  /** Linear forecast of days until each root is full, from recent additions. */
  async forecast(days = 30): Promise<{ root: string; growthBytesPerDay: number; daysUntilFull: number | null; insufficientHistory: boolean }[]> {
    const overview = await this.overview();
    const oldest = await this.deps.db.raw.get<{ oldest: number | null }>(`SELECT MIN(added_at) AS oldest FROM media_files`);
    const historyDays = oldest?.oldest ? (Date.now() - Number(oldest.oldest)) / 86_400_000 : 0;
    // A library imported in one go has no meaningful growth trend yet; using
    // total-size/window would claim every root fills in weeks.
    if (historyDays < days) {
      return overview.roots.map((r) => ({ root: r.path, growthBytesPerDay: 0, daysUntilFull: null, insufficientHistory: true }));
    }
    const since = Date.now() - days * 86_400_000;
    const growth = await this.deps.db.raw.all<{ root_folder_id: string; bytes: number }>(
      `SELECT i.root_folder_id, SUM(f.size) AS bytes
       FROM media_files f JOIN library_items i ON i.id = f.item_id
       WHERE f.added_at >= ? AND f.status != 'missing'
       GROUP BY i.root_folder_id`,
      [since],
    );
    const byRoot = new Map(growth.map((row) => [row.root_folder_id, Number(row.bytes)]));
    return overview.roots.map((r) => {
      const perDay = (byRoot.get(r.id) ?? 0) / days;
      return {
        root: r.path,
        growthBytesPerDay: perDay,
        daysUntilFull: perDay > 0 && r.freeBytes != null ? Math.round(r.freeBytes / perDay) : null,
        insufficientHistory: false,
      };
    });
  }
}
