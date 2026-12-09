import { lstat, realpath, rm } from "node:fs/promises";
import { dirname, isAbsolute, relative, resolve, sep } from "node:path";

export interface DeleteItemFilesResult {
  deletedFolders: string[];
  deletedFiles: string[];
}

function normalize(path: string): string {
  return resolve(path).replace(/[\\/]+$/, "");
}

function isInside(parent: string, child: string): boolean {
  const rel = relative(parent, child);
  return rel !== "" && !rel.startsWith("..") && !isAbsolute(rel);
}

async function canonical(path: string): Promise<string> {
  try {
    return normalize(await realpath(path));
  } catch {
    return normalize(path);
  }
}

/**
 * Deletes the file/folder footprint of a library item. This is deliberately
 * conservative:
 *  - every target must live under a configured root folder;
 *  - the root itself is never a target;
 *  - a top-level folder shared with another library item is not deleted;
 *  - symlinked folders are refused;
 *  - if any file cannot be planned safely, nothing is deleted.
 *
 * When a folder is safe, the whole folder is removed recursively, so untracked
 * extras (subtitles, artwork, samples) go with it.
 */
export async function deleteItemFiles(opts: {
  files: string[];
  roots: string[];
  otherItemFiles: string[];
}): Promise<DeleteItemFilesResult> {
  if (opts.files.length === 0) return { deletedFolders: [], deletedFiles: [] };
  const roots = [...new Set(await Promise.all(opts.roots.map(canonical)))].filter(Boolean);
  if (roots.length === 0) throw new Error("Cannot delete files: no configured root folders");

  const otherItemFiles = opts.otherItemFiles.map(normalize);
  const folders = new Set<string>();
  const directFiles = new Set<string>();
  const skipped: string[] = [];

  for (const raw of opts.files) {
    const file = await canonical(raw);
    const root = roots.find((candidate) => isInside(candidate, file));
    if (!root) {
      skipped.push(`${raw} (outside configured root folders)`);
      continue;
    }

    const segments = relative(root, file).split(sep).filter(Boolean);
    if (segments.length <= 1) {
      // A file sitting directly inside the root: delete the file, never the root.
      directFiles.add(file);
      continue;
    }

    let target = resolve(root, segments[0]!);
    if (target === root || !isInside(root, target)) {
      directFiles.add(file);
      continue;
    }

    if (otherItemFiles.some((other) => isInside(target, other))) {
      const parent = dirname(file);
      if (parent !== root && isInside(root, parent) && !otherItemFiles.some((other) => isInside(parent, other))) {
        target = parent;
      } else {
        skipped.push(`${raw} (folder is shared with another library item)`);
        continue;
      }
    }

    try {
      const stat = await lstat(target);
      if (stat.isSymbolicLink()) {
        skipped.push(`${raw} (refusing to follow a symlinked folder: ${target})`);
        continue;
      }
      if (!stat.isDirectory()) {
        directFiles.add(file);
        continue;
      }
    } catch {
      // The folder is already gone; deleting the individual file is enough.
      directFiles.add(file);
      continue;
    }
    folders.add(target);
  }

  if (skipped.length > 0) {
    throw new Error(`Cannot safely delete every file:\n${skipped.slice(0, 20).map((line) => `• ${line}`).join("\n")}`);
  }

  // Collapse nested targets: deleting the parent covers the child.
  const sorted = [...folders].sort((a, b) => a.length - b.length);
  const targets: string[] = [];
  for (const folder of sorted) {
    if (!targets.some((parent) => isInside(parent, folder))) targets.push(folder);
  }

  const deletedFolders: string[] = [];
  for (const folder of targets) {
    await rm(folder, { recursive: true, force: true });
    deletedFolders.push(folder);
  }
  for (const file of directFiles) {
    if (targets.some((folder) => isInside(folder, file))) continue;
    await rm(file, { force: true });
  }

  return { deletedFolders, deletedFiles: opts.files };
}
