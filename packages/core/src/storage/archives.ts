import { execFile } from "node:child_process";
import { promisify } from "node:util";
import { readdir, stat } from "node:fs/promises";
import { dirname, isAbsolute, join, relative, resolve } from "node:path";

const execFileAsync = promisify(execFile);
const SEVEN_ZIP = process.env.WHYDAH_7Z ?? "7z";
const ARCHIVE_EXT = /\.(rar|7z|zip|tar|tgz|tar\.gz)$/i;

export interface UnpackResult {
  extracted: string[];
  failed: { archive: string; error: string }[];
  skipped: { archive: string; reason: string }[];
}

function isFirstVolume(name: string): boolean {
  const lower = name.toLowerCase();
  if (!ARCHIVE_EXT.test(lower)) return false;
  if (/\.r\d{2}$/.test(lower)) return false; // old-style multi-part RAR: only .rar is the entry point
  if (/\.7z\.\d{3}$/.test(lower)) return lower.endsWith(".001");
  const part = lower.match(/\.part(\d+)\.rar$/);
  if (part && Number(part[1]) !== 1) return false;
  return true;
}

function isInside(root: string, path: string): boolean {
  const rel = relative(root, path);
  return rel !== "" && !rel.startsWith("..") && !isAbsolute(rel);
}

async function collectArchives(root: string, depth = 0): Promise<string[]> {
  if (depth > 3) return [];
  const out: string[] = [];
  let entries;
  try {
    entries = await readdir(root, { withFileTypes: true });
  } catch {
    return out;
  }
  for (const entry of entries) {
    const full = join(root, entry.name);
    if (entry.isDirectory()) out.push(...(await collectArchives(full, depth + 1)));
    else if (entry.isFile() && isFirstVolume(entry.name)) out.push(full);
  }
  return out;
}

function archiveErrors(output: string, archive: string, root: string): string | null {
  for (const line of output.split(/\r?\n/)) {
    if (!line.startsWith("Path = ")) continue;
    const entry = line.slice("Path = ".length).trim();
    if (!entry || resolve(entry) === resolve(archive)) continue;
    const normalized = entry.replace(/\\/g, "/");
    if (normalized.startsWith("/") || /^[A-Za-z]:/.test(normalized)) {
      return `refusing absolute path in archive: ${entry}`;
    }
    if (normalized.split("/").includes("..")) {
      return `refusing path traversal in archive: ${entry}`;
    }
    const target = resolve(root, normalized);
    if (target !== root && !isInside(root, target)) {
      return `refusing path outside the download folder: ${entry}`;
    }
  }
  return null;
}

/**
 * Extracts RAR/7z/ZIP/TAR archives inside a completed download so the importer
 * can find the video files. Extraction is recursive (nested archives) and
 * path-validated before anything is written. The archive itself is kept for
 * seeding; the caller decides what happens to the download afterward.
 */
export async function unpackArchives(
  path: string,
  logger?: { warn: (obj: unknown, msg?: string) => void },
  opts: { command?: string[] } = {},
): Promise<UnpackResult> {
  const command = opts.command ?? [SEVEN_ZIP];
  const run = (args: string[], options: { timeout: number; maxBuffer: number }) =>
    execFileAsync(command[0]!, [...command.slice(1), ...args], options);
  const result: UnpackResult = { extracted: [], failed: [], skipped: [] };
  let root = path;
  let initial: string[] = [];
  try {
    const st = await stat(path);
    if (st.isFile()) {
      if (!isFirstVolume(path)) return result;
      root = dirname(path);
      initial = [path];
    } else if (!st.isDirectory()) {
      return result;
    }
  } catch {
    return result;
  }

  const processed = new Set<string>();
  let queue = initial.length ? initial : await collectArchives(root);
  for (let pass = 0; pass < 4 && queue.length > 0; pass++) {
    for (const archive of queue) {
      if (processed.has(archive)) continue;
      processed.add(archive);
      if (result.extracted.length + result.failed.length + result.skipped.length >= 80) break;
      try {
        const listed = await run(["l", "-slt", "-p", archive], {
          timeout: 120_000,
          maxBuffer: 16 * 1024 * 1024,
        });
        const unsafe = archiveErrors(listed.stdout, archive, root);
        if (unsafe) {
          result.skipped.push({ archive, reason: unsafe });
          continue;
        }
        await run(["x", "-y", "-p", `-o${dirname(archive)}`, archive], {
          timeout: 1_800_000,
          maxBuffer: 16 * 1024 * 1024,
        });
        result.extracted.push(archive);
      } catch (err) {
        const message = err instanceof Error ? err.message : String(err);
        result.failed.push({ archive, error: message.slice(0, 500) });
        logger?.warn({ archive, err: message }, "archive extraction failed");
      }
    }
    if (result.extracted.length === 0) break;
    queue = (await collectArchives(root)).filter((file) => !processed.has(file));
  }
  return result;
}
