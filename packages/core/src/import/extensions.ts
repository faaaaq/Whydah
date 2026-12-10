import { readdir } from "node:fs/promises";
import { basename, dirname, extname, join } from "node:path";

/** Subtitle sidecar extensions imported alongside their video. */
export const SUBTITLE_EXTENSIONS = new Set([".srt", ".ass", ".ssa", ".vtt", ".sub", ".idx", ".sup"]);

/**
 * Finds subtitle sidecars that belong to a video, including the common
 * anime `Subs/` and `Subtitles/` sibling directories.
 */
export async function discoverSidecarFiles(sourcePath: string): Promise<string[]> {
  const base = basename(sourcePath, extname(sourcePath));
  const found: string[] = [];
  const collect = async (dir: string): Promise<void> => {
    const entries = await readdir(dir, { withFileTypes: true }).catch(() => []);
    for (const entry of entries) {
      if (!entry.isFile() || entry.name.startsWith(".")) continue;
      const extension = extname(entry.name).toLowerCase();
      if (!SUBTITLE_EXTENSIONS.has(extension)) continue;
      if (entry.name === `${base}${extension}` || entry.name.startsWith(`${base}.`)) found.push(join(dir, entry.name));
    }
  };
  const root = dirname(sourcePath);
  await collect(root);
  const entries = await readdir(root, { withFileTypes: true }).catch(() => []);
  for (const entry of entries) {
    if (entry.isDirectory() && /^(subs?|subtitles?)$/i.test(entry.name)) await collect(join(root, entry.name));
  }
  return [...new Set(found)];
}
