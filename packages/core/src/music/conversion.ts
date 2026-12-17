import { constants as fsConstants } from "node:fs";
import { link, lstat, mkdir, open, readFile, unlink } from "node:fs/promises";
import { basename, dirname, extname, join } from "node:path";
import { createHash, randomBytes } from "node:crypto";
import type { Db } from "../db/index.js";
import { WhydahError } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import type { SettingsStore } from "../lib/settings.js";
import { absoluteMusicPath, mapFile, type MusicLibrary } from "./library.js";
import { MusicProfileStore, isLosslessFormat, profileFileExtension, type MusicQualityProfile } from "./profiles.js";
import type { MusicStreamingService } from "./streaming.js";
import { probeTags } from "./tags.js";
import { decideConversion } from "./transcode.js";

type Row = Record<string, unknown>;

function hashBytes(data: Buffer): string {
  return createHash("sha256").update(data).digest("hex");
}

export interface ConversionJobView {
  id: string;
  fileId: string;
  kind: string;
  profileKey: string;
  state: string;
  progress: number;
  attempts: number;
  error: string;
  message: string;
  outputFileId: string | null;
  createdAt: number;
  updatedAt: number;
}

function mapJob(row: Row): ConversionJobView {
  return {
    id: String(row.id),
    fileId: String(row.file_id),
    kind: String(row.kind ?? "library"),
    profileKey: String(row.profile_key),
    state: String(row.state ?? "queued"),
    progress: Number(row.progress ?? 0),
    attempts: Number(row.attempts ?? 0),
    error: String(row.error ?? ""),
    message: String(row.message ?? ""),
    outputFileId: row.output_file_id ? String(row.output_file_id) : null,
    createdAt: Number(row.created_at ?? 0),
    updatedAt: Number(row.updated_at ?? 0),
  };
}

export class MusicConversionService {
  constructor(
    private readonly deps: {
      db: Db;
      logger?: Logger;
      library: MusicLibrary;
      profiles: MusicProfileStore;
      streaming: MusicStreamingService;
      settings: SettingsStore;
      ffprobePath?: string;
      ffmpegPath?: string;
    },
  ) {}

  private get db(): Db {
    return this.deps.db;
  }

  async enqueue(fileId: string, profileKey: string, kind = "library"): Promise<{ job: ConversionJobView; deduplicated: boolean }> {
    const file = await this.deps.library.getFile(fileId);
    if (!file) throw new WhydahError("music_file_not_found", "Music file not found", { status: 404 });
    const profile = await this.deps.profiles.find(profileKey);
    if (!profile) throw new WhydahError("music_profile_not_found", "Quality profile not found", { status: 404 });
    if (profile.codec === "original") {
      throw new WhydahError("music_nothing_to_do", "The original profile does not convert files.", { status: 400 });
    }
    const active = await this.db.raw.get<Row>(
      `SELECT * FROM music_conversion_jobs WHERE kind = ? AND file_id = ? AND profile_key = ? AND state IN ('queued','processing') LIMIT 1`,
      [kind, fileId, profile.key],
    );
    if (active) return { job: mapJob(active), deduplicated: true };
    const id = ulid();
    const now = Date.now();
    await this.db.raw.run(
      `INSERT INTO music_conversion_jobs (id, file_id, kind, profile_key, state, progress, attempts, next_run, lease_until, error, message, created_at, updated_at)
       VALUES (?, ?, ?, ?, 'queued', 0, 0, 0, 0, '', '', ?, ?)`,
      [id, fileId, kind, profile.key, now, now],
    );
    return { job: mapJob((await this.db.raw.get<Row>(`SELECT * FROM music_conversion_jobs WHERE id = ?`, [id]))!), deduplicated: false };
  }

  async listJobs(page = 1, limit = 25): Promise<{ items: ConversionJobView[]; total: number }> {
    const capped = Math.min(Math.max(limit, 1), 100);
    const offset = Math.max(page - 1, 0) * capped;
    const total = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_conversion_jobs`);
    const rows = await this.db.raw.all<Row>(`SELECT * FROM music_conversion_jobs ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, [capped, offset]);
    return { items: rows.map(mapJob), total: total?.n ?? 0 };
  }

  async cancel(id: string): Promise<ConversionJobView> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_conversion_jobs WHERE id = ?`, [id]);
    if (!row) throw new WhydahError("music_conversion_not_found", "Conversion job not found", { status: 404 });
    if (!["queued", "processing", "failed"].includes(String(row.state))) {
      throw new WhydahError("music_conversion_state", "This conversion job cannot be cancelled.", { status: 409 });
    }
    await this.db.raw.run(`UPDATE music_conversion_jobs SET state = 'cancelled', updated_at = ? WHERE id = ?`, [Date.now(), id]);
    return mapJob((await this.db.raw.get<Row>(`SELECT * FROM music_conversion_jobs WHERE id = ?`, [id]))!);
  }

  async retry(id: string): Promise<ConversionJobView> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_conversion_jobs WHERE id = ?`, [id]);
    if (!row) throw new WhydahError("music_conversion_not_found", "Conversion job not found", { status: 404 });
    if (!["failed", "cancelled"].includes(String(row.state))) {
      throw new WhydahError("music_conversion_state", "Only failed or cancelled jobs can be retried.", { status: 409 });
    }
    await this.db.raw.run(
      `UPDATE music_conversion_jobs SET state = 'queued', error = '', next_run = 0, lease_until = 0, updated_at = ? WHERE id = ?`,
      [Date.now(), id],
    );
    return mapJob((await this.db.raw.get<Row>(`SELECT * FROM music_conversion_jobs WHERE id = ?`, [id]))!);
  }

  async processQueue(opts: { maxJobs?: number } = {}): Promise<{ processed: number; completed: number; failed: number }> {
    const maxJobs = opts.maxJobs ?? 25;
    let processed = 0;
    let completed = 0;
    let failed = 0;
    while (processed < maxJobs) {
      const now = Date.now();
      const next = await this.db.raw.get<Row>(
        `SELECT * FROM music_conversion_jobs
         WHERE (state = 'queued' AND next_run <= ?)
            OR (state = 'failed' AND attempts < 3 AND next_run <= ?)
            OR (state = 'processing' AND lease_until < ? AND attempts < 3)
         ORDER BY created_at ASC, id ASC LIMIT 1`,
        [now, now, now],
      );
      if (!next) break;
      const id = String(next.id);
      const attempts = Number(next.attempts ?? 0) + 1;
      await this.db.raw.run(
        `UPDATE music_conversion_jobs SET state = 'processing', attempts = ?, lease_until = ?, error = '', updated_at = ? WHERE id = ?`,
        [attempts, now + 5 * 60_000, now, id],
      );
      processed++;
      try {
        await this.runJob(id);
        completed++;
      } catch (err) {
        failed++;
        const message = err instanceof Error ? err.message : String(err);
        const backoffMs = Math.min(5 * 2 ** (attempts - 1), 300) * 1000;
        await this.db.raw.run(
          `UPDATE music_conversion_jobs SET state = 'failed', error = ?, next_run = ?, updated_at = ? WHERE id = ?`,
          [message.slice(0, 800), Date.now() + backoffMs, Date.now(), id],
        );
        this.deps.logger?.warn({ err, jobId: id }, "music conversion failed");
      }
    }
    return { processed, completed, failed };
  }

  private async publishExclusive(sourcePath: string, destination: string): Promise<void> {
    try {
      await link(sourcePath, destination);
      return;
    } catch (err) {
      const code = (err as NodeJS.ErrnoException).code;
      if (code === "EEXIST") throw new Error("The destination already exists. Nothing was overwritten.");
      if (code !== "EXDEV" && code !== "EPERM" && code !== "EACCES") throw err;
    }
    const data = await readFile(sourcePath);
    const handle = await open(destination, fsConstants.O_WRONLY | fsConstants.O_CREAT | fsConstants.O_EXCL, 0o644);
    try {
      await handle.writeFile(data);
      await handle.sync();
    } finally {
      await handle.close();
    }
  }

  private async runJob(jobId: string): Promise<void> {
    const job = await this.db.raw.get<Row>(`SELECT * FROM music_conversion_jobs WHERE id = ?`, [jobId]);
    if (!job) return;
    const file = await this.deps.library.getFile(String(job.file_id));
    if (!file) throw new Error("The registered file no longer exists.");
    const profile = await this.deps.profiles.find(String(job.profile_key));
    if (!profile || profile.codec === "original") {
      await this.db.raw.run(`UPDATE music_conversion_jobs SET state = 'completed', progress = 100, message = ?, updated_at = ? WHERE id = ?`, [
        "No conversion needed.",
        Date.now(),
        jobId,
      ]);
      return;
    }
    const sourcePath = absoluteMusicPath(file);
    const sourceStat = await lstat(sourcePath).catch(() => null);
    if (!sourceStat || !sourceStat.isFile()) throw new Error("The source file is missing or unreadable.");
    const current = await this.db.raw.get<Row>(`SELECT * FROM music_conversion_jobs WHERE id = ?`, [jobId]);
    if (current?.state === "cancelled") return;

    const probe = await probeTags(sourcePath, { ffprobePath: this.deps.ffprobePath });
    const decision = decideConversion(probe.format, probe.bitrate, profile);
    if (!decision.needed) {
      const message = decision.skipped === "lossless_required"
        ? "Skipped: the source is lossy and this profile requires lossless."
        : decision.reason;
      await this.db.raw.run(
        `UPDATE music_conversion_jobs SET state = ?, progress = 100, message = ?, error = ?, updated_at = ? WHERE id = ?`,
        [decision.skipped ? "failed" : "completed", message, decision.skipped ?? "", Date.now(), jobId],
      );
      return;
    }

    const ext = profileFileExtension(profile);
    const dir = dirname(sourcePath);
    const base = basename(sourcePath, extname(sourcePath));
    const relativeDir = dirname(file.relativePath).split("\\").join("/");
    let destinationBase = base.endsWith(` [${profile.key}]`) ? base : `${base} [${profile.key}]`;
    let destinationRelative = (relativeDir === "." ? "" : `${relativeDir}/`) + `${destinationBase}${ext}`;
    let destinationAbsolute = join(dir, `${destinationBase}${ext}`);
    let counter = 2;
    while (await lstat(destinationAbsolute).catch(() => null)) {
      destinationBase = `${base} [${profile.key}] (${counter})`;
      destinationRelative = (relativeDir === "." ? "" : `${relativeDir}/`) + `${destinationBase}${ext}`;
      destinationAbsolute = join(dir, `${destinationBase}${ext}`);
      if (counter++ > 99) throw new Error("Could not find a free destination filename for the converted file.");
    }
    await mkdir(dir, { recursive: true });
    const stagePath = join(dir, `.whydah-music-conv-${randomBytes(8).toString("hex")}${ext}`);
    await this.db.raw.run(`UPDATE music_conversion_jobs SET progress = 25, message = ?, updated_at = ? WHERE id = ?`, [`Converting to ${profile.name}.`, Date.now(), jobId]);
    try {
      await this.deps.streaming.convertToFile(sourcePath, stagePath, profile);
      const stageProbe = await probeTags(stagePath, { ffprobePath: this.deps.ffprobePath });
      const stageStat = await lstat(stagePath);
      if (stageStat.size <= 0) throw new Error("The converted file is empty.");
      await this.publishExclusive(stagePath, destinationAbsolute);
      const destBytes = await readFile(destinationAbsolute);
      const variant = await this.deps.library.registerFile({
        artistId: file.artistId,
        albumId: file.albumId,
        trackId: file.trackId,
        root: file.root,
        relativePath: destinationRelative,
        sizeBytes: destBytes.length,
        sha256: hashBytes(destBytes),
        tags: stageProbe,
        origin: "conversion",
        sourceName: basename(sourcePath),
        variantRole: "variant",
        variantProfile: profile.key,
      });
      const prefs = await this.deps.settings.load();
      let message = `Converted to ${profile.name}.`;
      if (prefs.music.originalRetention === "delete" && !profile.keepOriginal) {
        // Verify the variant before deleting the original, then promote the variant.
        const variantStat = await lstat(destinationAbsolute).catch(() => null);
        if (variantStat && variantStat.size > 0) {
          await this.db.raw.run(`UPDATE music_files SET variant_role = 'primary' WHERE id = ?`, [variant.id]);
          await this.db.raw.run(`DELETE FROM music_files WHERE id = ?`, [file.id]);
          await unlink(sourcePath).catch(() => undefined);
          message = `Converted to ${profile.name}; the original was removed.`;
        }
      }
      await this.db.raw.run(
        `UPDATE music_conversion_jobs SET state = 'completed', progress = 100, message = ?, output_file_id = ?, updated_at = ? WHERE id = ?`,
        [message, variant.id, Date.now(), jobId],
      );
    } finally {
      await unlink(stagePath).catch(() => undefined);
    }
  }

  async optimizePreview(input: { fileIds?: string[]; profileKey: string; all?: boolean }): Promise<{
    profile: MusicQualityProfile;
    entries: Array<{ fileId: string; path: string; format: string; bitrate: number; eligible: boolean; reason: string; estimatedBytes: number }>;
    eligible: number;
  }> {
    const profile = await this.deps.profiles.find(input.profileKey);
    if (!profile || profile.codec === "original") {
      throw new WhydahError("music_profile_invalid", "Choose a converting quality profile.", { status: 400 });
    }
    let files: Array<{ id: string; relativePath: string; format: string; bitrate: number; sizeBytes: number; durationMs: number; variantRole: string }> = [];
    if (input.fileIds?.length) {
      const capped = input.fileIds.slice(0, 500);
      const placeholders = capped.map(() => "?").join(",");
      const rows = await this.db.raw.all<Row>(`SELECT * FROM music_files WHERE id IN (${placeholders})`, capped);
      files = rows.map((row) => {
        const file = mapFile(row);
        return { id: file.id, relativePath: file.relativePath, format: file.format, bitrate: file.bitrate, sizeBytes: file.sizeBytes, durationMs: file.durationMs, variantRole: file.variantRole };
      });
    } else {
      const rows = await this.db.raw.all<Row>(`SELECT * FROM music_files WHERE variant_role = 'primary' ORDER BY relative_path ASC LIMIT 1000`);
      files = rows.map((row) => {
        const file = mapFile(row);
        return { id: file.id, relativePath: file.relativePath, format: file.format, bitrate: file.bitrate, sizeBytes: file.sizeBytes, durationMs: file.durationMs, variantRole: file.variantRole };
      });
    }
    const entries = files.map((file) => {
      const decision = decideConversion(file.format, file.bitrate, profile);
      const lossless = isLosslessFormat(file.format);
      const estimatedBytes = profile.codec === "flac"
        ? file.sizeBytes
        : Math.max(1024, Math.round((file.durationMs / 1000) * Math.max(1, profile.bitrateKbps) * 125));
      void lossless;
      return {
        fileId: file.id,
        path: file.relativePath,
        format: file.format,
        bitrate: file.bitrate,
        eligible: decision.needed && file.variantRole !== "variant",
        reason: decision.reason,
        estimatedBytes,
      };
    });
    return { profile, entries, eligible: entries.filter((entry) => entry.eligible).length };
  }

  async optimizeApply(input: { fileIds?: string[]; profileKey: string; all?: boolean }): Promise<{ queued: number }> {
    const preview = await this.optimizePreview(input);
    let queued = 0;
    for (const entry of preview.entries.filter((item) => item.eligible).slice(0, 500)) {
      try {
        const result = await this.enqueue(entry.fileId, preview.profile.key, "library");
        if (!result.deduplicated) queued++;
      } catch (err) {
        this.deps.logger?.warn({ err, fileId: entry.fileId }, "could not enqueue library conversion");
      }
    }
    return { queued };
  }
}

