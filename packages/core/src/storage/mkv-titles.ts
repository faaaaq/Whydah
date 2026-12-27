import { execFile } from "node:child_process";
import { constants as fsConstants } from "node:fs";
import { chmod, copyFile, readFile, rename, rm, stat } from "node:fs/promises";
import { tmpdir } from "node:os";
import { basename, extname, join } from "node:path";
import type { Logger } from "../lib/logger.js";

export interface MkvTrackName { position: number; type: string; name: string; }
export interface MkvTitleInfo { segmentTitle: string | null; tagTitles: string[]; trackNames: MkvTrackName[]; }
export interface MkvCleanOutcome { path: string; status: "purged" | "unchanged" | "skipped" | "failed"; removed: string[]; hardlinkBroken: boolean; error?: string; }
export interface MkvCleanOptions { trackNames?: boolean; }
export function isMkvPath(path: string): boolean { return extname(path).toLowerCase() === ".mkv"; }
export function parseMkvIdentification(stdout: string): MkvTitleInfo | null {
  let data: unknown;
  try { data = JSON.parse(stdout); } catch { return null; }
  if (!data || typeof data !== "object") return null;
  const root = data as Record<string, unknown>; const container = root.container;
  if (!container || typeof container !== "object") return null;
  const properties = (container as Record<string, unknown>).properties;
  const props = properties && typeof properties === "object" ? (properties as Record<string, unknown>) : {};
  const rawTitle = props.title ?? props.segment_title;
  const segmentTitle = typeof rawTitle === "string" && rawTitle.trim().length > 0 ? rawTitle.trim() : null;
  const trackNames: MkvTrackName[] = [];
  if (Array.isArray(root.tracks)) {
    root.tracks.forEach((track, index) => {
      if (!track || typeof track !== "object") return;
      const entry = track as Record<string, unknown>; const trackProps = entry.properties;
      if (!trackProps || typeof trackProps !== "object") return;
      const trackProperties = trackProps as Record<string, unknown>; const rawName = trackProperties.track_name;
      if (typeof rawName !== "string" || rawName.trim().length === 0) return;
      const number = typeof trackProperties.number === "number" && trackProperties.number > 0 ? trackProperties.number : index + 1;
      trackNames.push({ position: number, type: typeof entry.type === "string" ? entry.type : "unknown", name: rawName.trim() });
    });
  }
  return { segmentTitle, tagTitles: [], trackNames };
}
export function parseMkvTagsXml(xml: string): string[] {
  const titles: string[] = [];
  const simpleTag = /<Simple\b[^>]*>([\s\S]*?)<\/Simple>/gi; let match: RegExpExecArray | null;
  while ((match = simpleTag.exec(xml))) {
    const body = match[1] ?? "";
    if (!/<Name>\s*TITLE\s*<\/Name>/i.test(body)) continue;
    const value = /<String\b[^>]*>([\s\S]*?)<\/String>/i.exec(body)?.[1];
    titles.push(value ? decodeXml(value.trim()) : "TITLE");
  }
  return titles;
}
function decodeXml(value: string): string {
  return value.replace(/&lt;/g, "<").replace(/&gt;/g, ">").replace(/&quot;/g, '"').replace(/&apos;/g, "'").replace(/&#(\d+);/g, (_, code: string) => String.fromCodePoint(Number(code))).replace(/&amp;/g, "&");
}
export function parseFfprobeIdentification(stdout: string): MkvTitleInfo | null {
  let data: unknown;
  try { data = JSON.parse(stdout); } catch { return null; }
  if (!data || typeof data !== "object") return null;
  const root = data as Record<string, unknown>; const format = root.format;
  if (!format || typeof format !== "object") return null;
  const fmt = format as Record<string, unknown>; const formatName = typeof fmt.format_name === "string" ? fmt.format_name : "";
  if (formatName && !/(matroska|webm)/i.test(formatName)) return null;
  const formatTags = fmt.tags && typeof fmt.tags === "object" ? (fmt.tags as Record<string, unknown>) : {};
  const title = typeof formatTags.title === "string" && formatTags.title.trim().length > 0 ? formatTags.title.trim() : null;
  const trackNames: MkvTrackName[] = [];
  if (Array.isArray(root.streams)) {
    root.streams.forEach((stream, index) => {
      if (!stream || typeof stream !== "object") return;
      const entry = stream as Record<string, unknown>;
      const tags = entry.tags && typeof entry.tags === "object" ? (entry.tags as Record<string, unknown>) : {};
      const name = typeof tags.title === "string" ? tags.title.trim() : "";
      if (name.length === 0) return;
      const streamIndex = typeof entry.index === "number" ? entry.index : index;
      trackNames.push({ position: streamIndex + 1, type: typeof entry.codec_type === "string" ? entry.codec_type : "unknown", name });
    });
  }
  return { segmentTitle: title, tagTitles: [], trackNames };
}
export function buildMkvPurgeArgs(info: MkvTitleInfo, options: MkvCleanOptions = {}): string[] {
  const args: string[] = [];
  if (info.segmentTitle) args.push("--edit", "info", "--delete", "title");
  if (info.tagTitles.length > 0) args.push("--tags", "all:");
  if (options.trackNames) { for (const track of info.trackNames) { args.push("--edit", `track:@${track.position}`, "--delete", "name"); } }
  return args;
}
interface ExecResult { stdout: string; stderr: string; code: number; }
function run(bin: string, args: string[], timeoutMs: number): Promise<ExecResult> {
  return new Promise((resolve, reject) => {
    execFile(bin, args, { timeout: timeoutMs, maxBuffer: 32 * 1024 * 1024, windowsHide: true }, (err, stdout, stderr) => {
      if (!err) { resolve({ stdout, stderr, code: 0 }); return; }
      const execError = err as NodeJS.ErrnoException & { code?: number | string };
      if (typeof execError.code === "number") { resolve({ stdout, stderr, code: execError.code }); return; }
      reject(execError);
    });
  });
}
function firstLine(text: string): string { return text.trim().split(/\r?\n/)[0] ?? text.trim(); }

export class MkvTitleCleaner {
  private readonly locks = new Map<string, Promise<MkvCleanOutcome>>();
  private toolMissing = false; private tagsProbeFailed = false;
  constructor(private readonly deps: { logger: Logger; mkvpropeditPath?: string; mkvmergePath?: string; mkvextractPath?: string; ffprobePath?: string; timeoutMs?: number; }) {}
  purgeFile(path: string, options: MkvCleanOptions = {}): Promise<MkvCleanOutcome> {
    const prior = this.locks.get(path) ?? Promise.resolve({} as MkvCleanOutcome);
    const task = prior.then(() => this.purgeUnlocked(path, options), () => this.purgeUnlocked(path, options));
    this.locks.set(path, task);
    return task.finally(() => { if (this.locks.get(path) === task) this.locks.delete(path); });
  }
  private async purgeUnlocked(path: string, options: MkvCleanOptions): Promise<MkvCleanOutcome> {
    const result: MkvCleanOutcome = { path, status: "unchanged", removed: [], hardlinkBroken: false };
    if (!isMkvPath(path)) { return { ...result, status: "skipped", error: "Not an MKV file" }; }
    try {
      const info = await stat(path);
      if (!info.isFile()) return { ...result, status: "skipped", error: "Not a regular file" };
      if (this.toolMissing) { return { ...result, status: "failed", error: "mkvtoolnix is not installed (mkvmerge/mkvpropedit not found)" }; }
      const titles = await this.inspect(path); const args = buildMkvPurgeArgs(titles, options);
      if (args.length === 0) return result;
      if (info.nlink > 1) { await this.detachHardlink(path, info.mode); result.hardlinkBroken = true; }
      const mkvpropedit = this.deps.mkvpropeditPath ?? "mkvpropedit"; const timeout = this.deps.timeoutMs ?? 120_000;
      const edited = await run(mkvpropedit, [path, ...args], timeout).catch((err: NodeJS.ErrnoException) => {
        if (err.code === "ENOENT") { this.toolMissing = true; throw new Error("mkvtoolnix is not installed (mkvpropedit not found)"); }
        throw err;
      });
      if (edited.code >= 2) { throw new Error(`mkvpropedit failed: ${firstLine(edited.stderr) || `exit ${edited.code}`}`); }
      result.status = "purged";
      result.removed = [...(titles.segmentTitle ? ["segment title"] : []), ...(titles.tagTitles.length > 0 ? ["tags (contained a TITLE entry)"] : []), ...(options.trackNames ? titles.trackNames.map((t) => `${t.type} track name "${t.name}"`) : [])];
      this.deps.logger.info({ path, removed: result.removed, hardlinkBroken: result.hardlinkBroken, warnings: edited.stderr.trim() || undefined }, "purged MKV title metadata");
      return result;
    } catch (err) { const message = (err as Error).message || String(err); this.deps.logger.warn({ path, err }, "could not purge MKV title metadata"); return { ...result, status: "failed", error: message }; }
  }
  private async inspect(path: string): Promise<MkvTitleInfo> {
    const mkvmerge = this.deps.mkvmergePath ?? "mkvmerge"; const timeout = this.deps.timeoutMs ?? 120_000;
    const identified = await run(mkvmerge, ["-J", path], timeout).catch((err: NodeJS.ErrnoException) => {
      if (err.code === "ENOENT") { this.toolMissing = true; throw new Error("mkvtoolnix is not installed (mkvmerge not found)"); }
      throw err;
    });
    if (identified.code > 1) { throw new Error(`mkvmerge could not identify ${basename(path)}: ${firstLine(identified.stderr) || `exit ${identified.code}`}`); }
    let info = parseMkvIdentification(identified.stdout);
    if (!info) { this.deps.logger.debug({ path }, "mkvmerge returned unusable JSON; falling back to ffprobe"); info = await this.inspectWithFfprobe(path); }
    if (!info) { throw new Error(`Could not read the Matroska header of ${basename(path)} (mkvmerge JSON unusable and ffprobe fallback failed)`); }
    info.tagTitles = await this.extractTagTitles(path);
    return info;
  }
  private async inspectWithFfprobe(path: string): Promise<MkvTitleInfo | null> {
    const ffprobe = this.deps.ffprobePath ?? "ffprobe"; const timeout = this.deps.timeoutMs ?? 120_000;
    const probed = await run(ffprobe, ["-v", "error", "-print_format", "json", "-show_format", "-show_streams", path], timeout).catch((err: NodeJS.ErrnoException) => { this.deps.logger.debug({ path, err: err.message }, "ffprobe fallback could not run"); return null; });
    if (!probed) return null;
    if (probed.code > 0) { this.deps.logger.debug({ path, code: probed.code, stderr: firstLine(probed.stderr) }, "ffprobe fallback failed"); return null; }
    return parseFfprobeIdentification(probed.stdout);
  }
  private async extractTagTitles(path: string): Promise<string[]> {
    if (this.tagsProbeFailed) return [];
    const mkvextract = this.deps.mkvextractPath ?? "mkvextract"; const timeout = this.deps.timeoutMs ?? 120_000;
    const out = join(tmpdir(), `whydah-tags-${process.pid}-${Date.now().toString(36)}-${Math.random().toString(36).slice(2, 8)}.xml`);
    try {
      const extracted = await run(mkvextract, ["tags", path, out], timeout).catch((err: NodeJS.ErrnoException) => { this.deps.logger.debug({ path, err: err.message }, "could not run mkvextract for tag inspection"); this.tagsProbeFailed = true; return null; });
      if (!extracted) return [];
      if (extracted.code > 1) { this.deps.logger.debug({ path, code: extracted.code, stderr: firstLine(extracted.stderr) }, "could not extract MKV tags"); return []; }
      const xml = await readFile(out, "utf8").catch(() => "");
      return parseMkvTagsXml(xml);
    } finally { await rm(out, { force: true }).catch(() => undefined); }
  }
  private async detachHardlink(path: string, mode: number): Promise<void> {
    const temp = `${path}.whydah-clean-${Date.now().toString(36)}${Math.random().toString(36).slice(2, 8)}`;
    try {
      await copyFile(path, temp, fsConstants.COPYFILE_FICLONE);
      await chmod(temp, mode & 0o7777);
      await rename(temp, path);
      this.deps.logger.info({ path }, "detached MKV from hardlinked copy before editing metadata");
    } catch (err) { await rm(temp, { force: true }).catch(() => undefined); throw err; }
  }
}
