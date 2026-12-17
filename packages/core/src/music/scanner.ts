import { createHash } from "node:crypto";
import { createReadStream } from "node:fs";
import { lstat, readdir } from "node:fs/promises";
import { extname, join, relative, resolve, sep } from "node:path";
import type { Logger } from "../lib/logger.js";
import { probeTags } from "./tags.js";
import { AUDIO_EXTENSIONS, type TagDocument } from "./types.js";

export const MAX_SCAN_FILES = 100_000;
export const MAX_SCAN_DEPTH = 24;

export interface WalkEntry {
  root: string;
  relativePath: string;
  absolutePath: string;
  sizeBytes: number;
  modifiedAt: number;
}

export interface ObservedFile extends WalkEntry {
  sha256: string;
  tags: TagDocument;
}

export function isAudioPath(path: string): boolean {
  return AUDIO_EXTENSIONS.has(extname(path).toLowerCase());
}

/** Bounded, symlink-free walk of configured music roots. */
export class MusicScanner {
  constructor(
    private readonly deps: { logger?: Logger; ffprobePath?: string },
  ) {}

  async walk(roots: string[]): Promise<WalkEntry[]> {
    const entries: WalkEntry[] = [];
    for (const root of roots) {
      const rootAbs = resolve(root);
      let rootStat;
      try {
        rootStat = await lstat(rootAbs);
      } catch {
        continue;
      }
      if (!rootStat.isDirectory() || rootStat.isSymbolicLink()) continue;
      await this.walkDir(rootAbs, rootAbs, entries, 0);
      if (entries.length >= MAX_SCAN_FILES) break;
    }
    return entries.slice(0, MAX_SCAN_FILES);
  }

  private async walkDir(root: string, dir: string, out: WalkEntry[], depth: number): Promise<void> {
    if (depth > MAX_SCAN_DEPTH || out.length >= MAX_SCAN_FILES) return;
    let items;
    try {
      items = await readdir(dir, { withFileTypes: true });
    } catch (err) {
      this.deps.logger?.warn({ err, dir }, "music scan could not read directory");
      return;
    }
    items.sort((a, b) => a.name.localeCompare(b.name));
    for (const item of items) {
      if (out.length >= MAX_SCAN_FILES) return;
      if (item.name.startsWith(".")) continue;
      const full = join(dir, item.name);
      if (item.isSymbolicLink()) continue;
      if (item.isDirectory()) {
        await this.walkDir(root, full, out, depth + 1);
        continue;
      }
      if (!item.isFile() || !isAudioPath(full)) continue;
      try {
        const stat = await lstat(full);
        if (!stat.isFile() || stat.isSymbolicLink()) continue;
        const rel = relative(root, full).split(sep).join("/");
        if (!rel || rel.startsWith("..")) continue;
        out.push({
          root,
          relativePath: rel,
          absolutePath: full,
          sizeBytes: stat.size,
          modifiedAt: Math.round(stat.mtimeMs),
        });
      } catch (err) {
        this.deps.logger?.warn({ err, path: full }, "music scan could not stat file");
      }
    }
  }

  async hashFile(absolutePath: string): Promise<string> {
    return new Promise((resolvePromise, reject) => {
      const hash = createHash("sha256");
      const stream = createReadStream(absolutePath);
      stream.on("data", (chunk) => hash.update(chunk));
      stream.on("error", reject);
      stream.on("end", () => resolvePromise(hash.digest("hex")));
    });
  }

  async observe(entry: WalkEntry): Promise<ObservedFile> {
    const tags = await probeTags(entry.absolutePath, { ffprobePath: this.deps.ffprobePath });
    const sha256 = await this.hashFile(entry.absolutePath);
    return { ...entry, sha256, tags };
  }
}

/** Resolves a root + relative path, refusing escapes outside the root. */
export function resolveInsideRoot(root: string, relativePath: string): string {
  const rootAbs = resolve(root);
  const full = resolve(rootAbs, relativePath);
  if (full !== rootAbs && !full.startsWith(rootAbs + sep)) {
    throw new Error("Path escapes the music root");
  }
  return full;
}
