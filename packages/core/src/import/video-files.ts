import { readdir, stat } from "node:fs/promises";
import { join } from "node:path";

/** Recursively finds video files under a file or directory, using the configured extensions. */
export async function collectVideoFiles(contentPath: string, videoExtensions: string[]): Promise<string[]> {
  const st = await stat(contentPath);
  if (!st.isDirectory()) return [contentPath];
  const files: string[] = [];
  const collect = async (dir: string): Promise<void> => {
    for (const entry of await readdir(dir, { withFileTypes: true })) {
      const full = join(dir, entry.name);
      if (entry.isDirectory()) await collect(full);
      else if (videoExtensions.some((extension) => entry.name.toLowerCase().endsWith(extension))) files.push(full);
    }
  };
  await collect(contentPath);
  return files;
}
