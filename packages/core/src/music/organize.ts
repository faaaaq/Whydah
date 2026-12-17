import { createHash } from "node:crypto";
import { constants as fsConstants } from "node:fs";
import { copyFile, link, lstat, mkdir, open, readFile, rename, unlink } from "node:fs/promises";
import { basename, dirname, extname, join, relative, resolve, sep } from "node:path";
import type { Db } from "../db/index.js";
import { WhydahError } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import { mapAlbum, mapArtist, mapTrack } from "./catalog.js";
import { mapFile, type MusicLibrary } from "./library.js";
import { resolveInsideRoot } from "./scanner.js";
import { probeTags, writeTags, verifyTagDocument } from "./tags.js";
import type { TagDocument, TagWriteFields } from "./types.js";

type Row = Record<string, unknown>;

export function safeName(value: string): string {
  let name = (value ?? "").replace(/[\/\\:|]/g, "-").replace(/[*?"<>]/g, "").replace(/[\x00-\x1f\x7f]/g, "");
  name = name.replace(/\s+/g, " ").trim();
  name = name.replace(/^[.\s]+|[.\s]+$/g, "");
  if (name.length > 120) name = name.slice(0, 120);
  return name || "Unknown";
}

export interface EditPlanEntry {
  fileId: string;
  root: string;
  sourceRelativePath: string;
  destinationRelativePath: string;
  action: "none" | "move" | "retag" | "move_retag";
  artistName: string;
  albumTitle: string;
  trackTitle: string;
  fields: TagWriteFields;
  changes: string[];
}

export interface EditPlan {
  entries: EditPlanEntry[];
  planHash: string;
  summary: { total: number; move: number; retag: number; noop: number };
}

export class MusicOrganizer {
  constructor(
    private readonly deps: {
      db: Db;
      library: MusicLibrary;
      logger?: Logger;
      ffmpegPath?: string;
      ffprobePath?: string;
    },
  ) {}

  private get db(): Db {
    return this.deps.db;
  }

  private async loadFileContext(fileId: string): Promise<{
    file: ReturnType<typeof mapFile>;
    track: ReturnType<typeof mapTrack> | null;
    album: ReturnType<typeof mapAlbum> | null;
    artist: ReturnType<typeof mapArtist> | null;
    maxDisc: number;
    trackTotal: number;
  }> {
    const fileRow = await this.db.raw.get<Row>(`SELECT * FROM music_files WHERE id = ?`, [fileId]);
    if (!fileRow) throw new WhydahError("music_file_not_found", "Music file not found", { status: 404 });
    const file = mapFile(fileRow);
    const trackRow = file.trackId
      ? await this.db.raw.get<Row>(`SELECT * FROM music_tracks WHERE id = ?`, [file.trackId])
      : undefined;
    const albumRow = await this.db.raw.get<Row>(`SELECT * FROM music_albums WHERE id = ?`, [file.albumId]);
    const artistRow = await this.db.raw.get<Row>(`SELECT * FROM music_artists WHERE id = ?`, [file.artistId]);
    const track = trackRow ? mapTrack(trackRow) : null;
    const album = albumRow ? mapAlbum(albumRow) : null;
    const artist = artistRow ? mapArtist(artistRow) : null;
    const stats = await this.db.raw.get<{ max_disc: number | null; count: number | null }>(
      `SELECT MAX(disc) AS max_disc, COUNT(*) AS count FROM music_tracks WHERE album_id = ?`,
      [file.albumId],
    );
    return {
      file,
      track,
      album,
      artist,
      maxDisc: Number(stats?.max_disc ?? 1) || 1,
      trackTotal: Number(stats?.count ?? 0) || 0,
    };
  }

  /** Previews the move/retag plan for files without touching disk. */
  async preview(fileIds: string[], opts: { overrides?: Partial<TagWriteFields>; root?: string } = {}): Promise<EditPlan> {
    const entries: EditPlanEntry[] = [];
    const uniqueIds = [...new Set(fileIds)];
    for (const fileId of uniqueIds) {
      const { file, track, album, artist, maxDisc, trackTotal } = await this.loadFileContext(fileId);
      const artistName = opts.overrides?.artist ?? artist?.name ?? "Unknown";
      const albumTitle = opts.overrides?.album ?? album?.title ?? "Unknown";
      const trackTitle = opts.overrides?.title ?? track?.title ?? (() => {
        try {
          const doc = JSON.parse(file.tagJson) as Partial<TagDocument>;
          return doc.title || basename(file.relativePath, extname(file.relativePath));
        } catch {
          return basename(file.relativePath, extname(file.relativePath));
        }
      })();
      const disc = opts.overrides?.disc ?? track?.disc ?? 1;
      const number = opts.overrides?.track ?? track?.number ?? 1;
      const prefix = maxDisc > 1 ? `${disc}-${String(number).padStart(2, "0")}` : String(number).padStart(2, "0");
      const ext = extname(file.relativePath);
      const rootDir = opts.root
        ? resolveInsideRoot(opts.root, ".")
        : file.root;
      const destinationRelativePath = [safeName(artistName), safeName(albumTitle), `${prefix} ${safeName(trackTitle)}${ext}`].join("/");
      const destinationAbsolute = resolveInsideRoot(rootDir, destinationRelativePath);
      const sourceAbsolute = resolveInsideRoot(file.root, file.relativePath);

      const fields: TagWriteFields = {
        artist: opts.overrides?.artist ?? artist?.name ?? artistName,
        albumArtist: opts.overrides?.albumArtist ?? artist?.name ?? artistName,
        album: albumTitle,
        title: trackTitle,
        track: number,
        trackTotal: opts.overrides?.trackTotal ?? (trackTotal > 0 ? trackTotal : undefined),
        disc,
        discTotal: opts.overrides?.discTotal ?? (maxDisc > 1 ? maxDisc : undefined),
        year: opts.overrides?.year ?? album?.year ?? undefined,
        musicbrainzArtistId: opts.overrides?.musicbrainzArtistId ?? (artist?.musicbrainzId.startsWith("local-") ? undefined : artist?.musicbrainzId),
        musicbrainzReleaseGroupId: opts.overrides?.musicbrainzReleaseGroupId ?? (album?.musicbrainzId.startsWith("local-") ? undefined : album?.musicbrainzId),
        musicbrainzAlbumId: opts.overrides?.musicbrainzAlbumId,
        musicbrainzTrackId: opts.overrides?.musicbrainzTrackId ?? (track?.musicbrainzId.startsWith("local-") ? undefined : track?.musicbrainzId),
        musicbrainzRecordingId: opts.overrides?.musicbrainzRecordingId ?? (track?.recordingId || undefined),
      };

      // Compare against current tags to decide whether a retag is needed.
      let current: Partial<TagDocument> = {};
      try {
        current = JSON.parse(file.tagJson) as Partial<TagDocument>;
      } catch {
        current = {};
      }
      const changes: string[] = [];
      const differs = (label: string, a: string | number | null | undefined, b: string | number | null | undefined) => {
        const left = a === null || a === undefined ? "" : String(a);
        const right = b === null || b === undefined ? "" : String(b);
        if (left !== right && !(left === "" && right === "")) changes.push(label);
      };
      differs("artist", fields.artist, current.artist);
      differs("albumArtist", fields.albumArtist, current.albumArtist);
      differs("album", fields.album, current.album);
      differs("title", fields.title, current.title);
      differs("track", fields.track, current.track ?? null);
      differs("disc", fields.disc, current.disc ?? null);
      if (fields.year) differs("year", fields.year, current.year ?? null);
      const needsRetag = changes.length > 0;
      const needsMove = resolve(sourceAbsolute) !== resolve(destinationAbsolute);

      entries.push({
        fileId,
        root: rootDir,
        sourceRelativePath: file.relativePath,
        destinationRelativePath,
        action: needsMove && needsRetag ? "move_retag" : needsMove ? "move" : needsRetag ? "retag" : "none",
        artistName,
        albumTitle,
        trackTitle,
        fields,
        changes,
      });
    }
    const planHash = createHash("sha256").update(JSON.stringify(entries)).digest("hex");
    return {
      entries,
      planHash,
      summary: {
        total: entries.length,
        move: entries.filter((entry) => entry.action === "move" || entry.action === "move_retag").length,
        retag: entries.filter((entry) => entry.action === "retag" || entry.action === "move_retag").length,
        noop: entries.filter((entry) => entry.action === "none").length,
      },
    };
  }

  async createJob(plan: EditPlan): Promise<{ id: string }> {
    const id = ulid();
    const now = Date.now();
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(
        `INSERT INTO music_edit_jobs (id, kind, state, file_count, completed_count, message, error, plan_hash, created_at, updated_at)
         VALUES (?, 'move_retag', 'queued', ?, 0, '', '', ?, ?, ?)`,
        [id, plan.entries.length, plan.planHash, now, now],
      );
      for (const entry of plan.entries) {
        await this.db.raw.run(
          `INSERT INTO music_edit_files (id, job_id, file_id, relative_path, source_path, destination_path, action, state, plan_json, created_at, updated_at)
           VALUES (?, ?, ?, ?, ?, ?, ?, 'pending', ?, ?, ?)`,
          [ulid(), id, entry.fileId, entry.sourceRelativePath, join(entry.root, entry.sourceRelativePath), join(entry.root, entry.destinationRelativePath), entry.action, JSON.stringify(entry), now, now],
        );
      }
    });
    return { id };
  }

  private async sha256File(path: string): Promise<string> {
    const data = await readFile(path);
    return createHash("sha256").update(data).digest("hex");
  }

  private static stagingName(ext: string): string {
    const hex = Array.from({ length: 16 }, () => Math.floor(Math.random() * 256).toString(16).padStart(2, "0")).join("");
    return `.whydah-music-${hex}${ext}`;
  }

  private async exclusiveLinkOrCopy(source: string, destination: string): Promise<void> {
    await mkdir(dirname(destination), { recursive: true });
    try {
      await link(source, destination);
      return;
    } catch (err) {
      const code = (err as NodeJS.ErrnoException).code;
      if (code !== "EEXIST") {
        if (code !== "EXDEV" && code !== "EPERM" && code !== "EACCES") throw err;
      } else {
        throw new WhydahError("music_destination_exists", "The destination already exists. Nothing was overwritten.", { status: 409 });
      }
    }
    // Exclusive copy fallback.
    const sourceData = await readFile(source);
    const handle = await open(destination, fsConstants.O_WRONLY | fsConstants.O_CREAT | fsConstants.O_EXCL, 0o644);
    try {
      await handle.writeFile(sourceData);
      await handle.sync();
    } finally {
      await handle.close();
    }
  }

  /** Executes one queued/running edit job (registration, tagging, no-overwrite publish). */
  async runJob(jobId: string, onProgress?: (done: number) => Promise<void> | void): Promise<{ completed: number; failed: number; error: string }> {
    const job = await this.db.raw.get<Row>(`SELECT * FROM music_edit_jobs WHERE id = ?`, [jobId]);
    if (!job) throw new WhydahError("music_edit_not_found", "Edit job not found", { status: 404 });
    await this.db.raw.run(`UPDATE music_edit_jobs SET state = 'running', started_at = COALESCE(started_at, ?), updated_at = ? WHERE id = ?`, [Date.now(), Date.now(), jobId]);
    const files = await this.db.raw.all<Row>(`SELECT * FROM music_edit_files WHERE job_id = ? ORDER BY created_at ASC, id ASC`, [jobId]);
    let completed = 0;
    let failed = 0;
    let lastError = "";
    for (const editFile of files) {
      if (editFile.state === "completed") {
        completed++;
        continue;
      }
      try {
        await this.applyEditFile(jobId, editFile);
        completed++;
      } catch (err) {
        failed++;
        lastError = err instanceof Error ? err.message : String(err);
        await this.db.raw.run(
          `UPDATE music_edit_files SET state = 'failed', error = ?, updated_at = ? WHERE id = ?`,
          [lastError.slice(0, 500), Date.now(), editFile.id],
        );
        await this.deps.logger?.warn({ err, fileId: editFile.file_id, jobId }, "music edit failed");
      }
      await this.db.raw.run(`UPDATE music_edit_jobs SET completed_count = ?, updated_at = ? WHERE id = ?`, [completed, Date.now(), jobId]);
      await onProgress?.(completed);
    }
    const state = failed > 0 ? "failed" : "completed";
    await this.db.raw.run(
      `UPDATE music_edit_jobs SET state = ?, error = ?, message = ?, finished_at = ?, updated_at = ? WHERE id = ?`,
      [state, lastError.slice(0, 500), failed > 0 ? `${completed} of ${files.length} files edited. ${failed} failed; originals were retained.` : `${completed} files edited.`, Date.now(), Date.now(), jobId],
    );
    return { completed, failed, error: lastError };
  }

  private async applyEditFile(jobId: string, editFile: Row): Promise<void> {
    const fileId = String(editFile.file_id);
    const { file, track, album, artist, maxDisc, trackTotal } = await this.loadFileContext(fileId);
    const sourceAbsolute = resolveInsideRoot(file.root, file.relativePath);
    // Use the reviewed plan entry saved at job creation so overrides chosen in
    // the preview are applied exactly; fall back to a fresh plan for older rows.
    let matching: EditPlanEntry | undefined;
    try {
      const parsed = JSON.parse(String(editFile.plan_json || "{}")) as EditPlanEntry;
      if (parsed && parsed.fileId) matching = parsed;
    } catch {
      matching = undefined;
    }
    if (!matching) {
      const fresh = await this.preview([fileId]);
      matching = fresh.entries.find((item) => item.fileId === fileId);
    }
    if (!matching) throw new Error("Could not plan the edit");
    const rootDir = matching.root || file.root;
    const destinationAbsolute = resolveInsideRoot(rootDir, matching.destinationRelativePath);
    const destinationRelative = matching.destinationRelativePath;
    if (relative(resolve(rootDir), resolve(destinationAbsolute)).split(sep).join("/").startsWith("..")) {
      throw new WhydahError("music_destination_invalid", "The destination is outside the music root.", { status: 400 });
    }

    const stat = await lstat(sourceAbsolute).catch(() => null);
    if (!stat || !stat.isFile() || stat.isSymbolicLink()) {
      throw new WhydahError("music_file_missing", "The source file is no longer readable.", { status: 409 });
    }
    const shaBefore = await this.sha256File(sourceAbsolute);
    if (file.sha256 && file.sha256 !== shaBefore) {
      throw new WhydahError("music_file_changed", "The source file changed since it was registered. Nothing was edited.", { status: 409 });
    }
    const ext = extname(sourceAbsolute);
    const destinationDir = dirname(destinationAbsolute);
    await mkdir(destinationDir, { recursive: true });
    const stagePath = join(destinationDir, MusicOrganizer.stagingName(ext));

    const needsRetag = matching.action === "retag" || matching.action === "move_retag";
    const needsMove = matching.action === "move" || matching.action === "move_retag";
    const fields: TagWriteFields = {
      artist: matching.fields.artist ?? (artist?.name ?? "Unknown"),
      albumArtist: matching.fields.albumArtist ?? (artist?.name ?? "Unknown"),
      album: matching.fields.album ?? (album?.title ?? "Unknown"),
      title: matching.fields.title ?? (track?.title ?? "Unknown"),
      track: matching.fields.track ?? (track?.number ?? 1),
      trackTotal: matching.fields.trackTotal ?? (trackTotal > 0 ? trackTotal : undefined),
      disc: matching.fields.disc ?? (track?.disc ?? 1),
      discTotal: matching.fields.discTotal ?? (maxDisc > 1 ? maxDisc : undefined),
      year: matching.fields.year ?? (album?.year ?? undefined),
      musicbrainzArtistId: matching.fields.musicbrainzArtistId,
      musicbrainzReleaseGroupId: matching.fields.musicbrainzReleaseGroupId,
      musicbrainzAlbumId: matching.fields.musicbrainzAlbumId,
      musicbrainzTrackId: matching.fields.musicbrainzTrackId,
      musicbrainzRecordingId: matching.fields.musicbrainzRecordingId,
    };

    let backupPath = "";
    let newTags: TagDocument;
    let shaAfter = shaBefore;
    let sizeAfter = stat.size;

    try {
      if (needsRetag) {
        const backupCandidate = `${sourceAbsolute}.whydah-backup`;
        const backupExists = await lstat(backupCandidate).catch(() => null);
        if (backupExists) {
          throw new WhydahError("music_backup_exists", "A previous backup already exists next to this file; review it before retagging again.", { status: 409 });
        }
        await copyFile(sourceAbsolute, backupCandidate, fsConstants.COPYFILE_EXCL);
        backupPath = backupCandidate;
        await writeTags(sourceAbsolute, stagePath, fields, { ffmpegPath: this.deps.ffmpegPath });
        newTags = await probeTags(stagePath, { ffprobePath: this.deps.ffprobePath });
        const mismatch = verifyTagDocument(newTags, fields);
        if (mismatch) {
          throw new WhydahError("music_tag_verify", `The written tags did not verify: ${mismatch}`, { status: 409 });
        }
      } else {
        const stageData = await readFile(sourceAbsolute);
        const handle = await open(stagePath, fsConstants.O_WRONLY | fsConstants.O_CREAT | fsConstants.O_EXCL, 0o644);
        try {
          await handle.writeFile(stageData);
          await handle.sync();
        } finally {
          await handle.close();
        }
        newTags = await probeTags(stagePath, { ffprobePath: this.deps.ffprobePath });
      }
      const stageStat = await lstat(stagePath);
      shaAfter = await this.sha256File(stagePath);
      sizeAfter = stageStat.size;

      const sourceChanged = await this.sha256File(sourceAbsolute);
      if (sourceChanged !== shaBefore) {
        throw new WhydahError("music_file_changed", "The source file changed while editing. Nothing was overwritten.", { status: 409 });
      }

      if (needsMove) {
        await this.exclusiveLinkOrCopy(stagePath, destinationAbsolute);
        await unlink(stagePath).catch(() => undefined);
        if (resolve(sourceAbsolute) !== resolve(destinationAbsolute)) {
          await unlink(sourceAbsolute).catch(() => undefined);
        }
      } else {
        // Retag in place: move the original aside to its backup-free path is
        // already done via backup copy; replace the source atomically.
        await rename(stagePath, sourceAbsolute).catch(async (err) => {
          if ((err as NodeJS.ErrnoException).code === "EXDEV") {
            await copyFile(stagePath, sourceAbsolute);
            await unlink(stagePath);
          } else {
            throw err;
          }
        });
      }

      const newRelative = needsMove ? destinationRelative : file.relativePath;
      await this.deps.library.updateFileLocation(file.id, rootDir, newRelative, newTags, shaAfter, sizeAfter);
      await this.db.raw.run(
        `UPDATE music_edit_files SET state = 'completed', phase = 'published', backup_path = ?, previous_path = ?, previous_tags_json = ?, sha256_before = ?, sha256_after = ?, relative_path = ?, source_path = ?, destination_path = ?, error = '', updated_at = ? WHERE id = ?`,
        [
          backupPath,
          sourceAbsolute,
          file.tagJson,
          shaBefore,
          shaAfter,
          newRelative,
          sourceAbsolute,
          join(rootDir, newRelative),
          Date.now(),
          editFile.id,
        ],
      );
      void jobId;
    } catch (err) {
      await unlink(stagePath).catch(() => undefined);
      throw err;
    }
  }

  /** Restores a completed/failed edit job from its retained backups. */
  async rollback(jobId: string): Promise<{ restored: number; failed: number; error: string }> {
    const job = await this.db.raw.get<Row>(`SELECT * FROM music_edit_jobs WHERE id = ?`, [jobId]);
    if (!job) throw new WhydahError("music_edit_not_found", "Edit job not found", { status: 404 });
    const files = await this.db.raw.all<Row>(
      `SELECT * FROM music_edit_files WHERE job_id = ? ORDER BY created_at DESC, id DESC`,
      [jobId],
    );
    let restored = 0;
    let failed = 0;
    let lastError = "";
    for (const editFile of files) {
      if (editFile.state !== "completed") continue;
      try {
        const file = await this.deps.library.getFile(String(editFile.file_id));
        if (!file) throw new Error("The catalog file row no longer exists.");
        const currentPath = resolveInsideRoot(file.root, file.relativePath);
        const previousPath = String(editFile.previous_path || editFile.source_path || "");
        const backupPath = String(editFile.backup_path || "");
        if (backupPath) {
          const backupStat = await lstat(backupPath).catch(() => null);
          if (!backupStat) throw new Error("The retained backup is missing.");
          const originalTarget = previousPath && resolve(previousPath) !== resolve(currentPath) ? previousPath : currentPath;
          const occupied = await lstat(originalTarget).catch(() => null);
          if (occupied && resolve(originalTarget) !== resolve(currentPath)) {
            throw new WhydahError("music_destination_exists", "The original path is occupied; nothing was overwritten.", { status: 409 });
          }
          if (resolve(originalTarget) !== resolve(currentPath)) {
            await mkdir(dirname(originalTarget), { recursive: true });
          }
          await copyFile(backupPath, originalTarget);
          if (resolve(currentPath) !== resolve(originalTarget)) {
            await unlink(currentPath).catch(() => undefined);
          }
          await unlink(backupPath).catch(() => undefined);
        } else if (previousPath && resolve(previousPath) !== resolve(currentPath)) {
          const occupied = await lstat(previousPath).catch(() => null);
          if (occupied) throw new WhydahError("music_destination_exists", "The original path is occupied; nothing was overwritten.", { status: 409 });
          await mkdir(dirname(previousPath), { recursive: true });
          await rename(currentPath, previousPath);
        }
        let previousTags: TagDocument | null = null;
        try {
          previousTags = JSON.parse(String(editFile.previous_tags_json || "{}")) as TagDocument;
        } catch {
          previousTags = null;
        }
        const restoredAbsolute = previousPath && resolve(previousPath) !== resolve(currentPath) ? previousPath : currentPath;
        const finalTags = previousTags ?? (await probeTags(restoredAbsolute, { ffprobePath: this.deps.ffprobePath }));
        const restoredRelative = relative(resolve(file.root), restoredAbsolute).split(sep).join("/");
        const restoredSha = await this.sha256File(restoredAbsolute);
        const restoredStat = await lstat(restoredAbsolute);
        await this.deps.library.updateFileLocation(file.id, file.root, restoredRelative, finalTags, restoredSha, restoredStat.size);
        await this.db.raw.run(`UPDATE music_edit_files SET state = 'rolled_back', updated_at = ? WHERE id = ?`, [Date.now(), editFile.id]);
        restored++;
      } catch (err) {
        failed++;
        lastError = err instanceof Error ? err.message : String(err);
        await this.db.raw.run(`UPDATE music_edit_files SET error = ?, updated_at = ? WHERE id = ?`, [lastError.slice(0, 500), Date.now(), editFile.id]);
      }
    }
    await this.db.raw.run(
      `UPDATE music_edit_jobs SET state = ?, error = ?, message = ?, updated_at = ? WHERE id = ?`,
      [failed > 0 ? "failed" : "rolled_back", lastError.slice(0, 500), `${restored} files restored.`, Date.now(), jobId],
    );
    return { restored, failed, error: lastError };
  }
}
