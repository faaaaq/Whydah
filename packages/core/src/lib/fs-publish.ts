import { constants as fsConstants } from "node:fs";
import { link, open, readFile } from "node:fs/promises";

export async function publishExclusive(sourcePath: string, destination: string): Promise<void> {
  try { await link(sourcePath, destination); return; }
  catch (err) {
    const code = (err as NodeJS.ErrnoException).code;
    if (code === "EEXIST") throw new Error("The destination already exists. Nothing was overwritten.");
    if (code !== "EXDEV" && code !== "EPERM" && code !== "EACCES") throw err;
  }
  const data = await readFile(sourcePath);
  const handle = await open(destination, fsConstants.O_WRONLY | fsConstants.O_CREAT | fsConstants.O_EXCL, 0o644);
  try { await handle.writeFile(data); await handle.sync(); } finally { await handle.close(); }
}
