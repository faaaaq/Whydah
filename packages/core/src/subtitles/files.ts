import { extname } from "node:path";
import { rename, stat, unlink, writeFile } from "node:fs/promises";
import { conflict } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";
import { normalizeLanguage } from "../scan/analyzer.js";
import type { SubtitleFlags } from "./types.js";

export function subtitleSidecarPath(mediaPath: string, language: string, format: string, flags: SubtitleFlags[] = []): string {
  const normalizedLanguage = normalizeLanguage(language) ?? "und";
  const normalizedFormat = format.startsWith(".") ? format : `.${format}`;
  const safeFormat = /^\.[a-z0-9]+$/i.test(normalizedFormat) ? normalizedFormat.toLowerCase() : ".srt";
  const selected = new Set(flags);
  const ordered = (["forced", "sdh", "cc", "default"] as SubtitleFlags[]).filter((flag) => selected.has(flag));
  const videoBase = mediaPath.slice(0, mediaPath.length - extname(mediaPath).length);
  return `${videoBase}.${normalizedLanguage}${ordered.length ? `.${ordered.join(".")}` : ""}${safeFormat}`;
}

/** Writes a temporary sibling first and restores the old sidecar on failure. */
export async function writeSubtitleAtomic(path: string, bytes: Uint8Array, replace = false): Promise<void> {
  const temporary = `${path}.whydah-${ulid()}.part`;
  let backup: string | null = null;
  await writeFile(temporary, bytes, { flag: "wx" });
  try {
    if (await stat(path).then(() => true, () => false)) {
      if (!replace) throw conflict("A subtitle already exists at the destination");
      backup = `${path}.whydah-old-${ulid()}`;
      await rename(path, backup);
    }
    await rename(temporary, path);
    if (backup) await unlink(backup).catch(() => undefined);
  } catch (err) {
    await unlink(temporary).catch(() => undefined);
    if (backup) await rename(backup, path).catch(() => undefined);
    throw err;
  }
}
