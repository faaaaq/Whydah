import { createHash, randomBytes } from "node:crypto";
import { constants as fsConstants } from "node:fs";
import { copyFile, link, lstat, mkdir, open, readFile, rm, unlink } from "node:fs/promises";
import { basename, dirname, extname, join, resolve, sep } from "node:path";
import type { Db } from "../../db/index.js";
import { WhydahError } from "../../lib/errors.js";
import { ulid } from "../../lib/ids.js";
import type { Logger } from "../../lib/logger.js";
import type { SettingsStore } from "../../lib/settings.js";
import { mapAlbum, mapArtist, mapTrack, type MusicCatalog } from "../catalog.js";
import type { MusicLibrary } from "../library.js";
import { normalizeArtistName, normalizeMatchName, primaryArtistName, isGenuineMusicBrainzId } from "../normalize.js";
import { safeName } from "../organize.js";
import { probeTags, verifyTagDocument, writeTags } from "../tags.js";
import type { ScanFileRow, TagDocument, TagWriteFields } from "../types.js";
import { evaluateAudioCandidates, audioVersionQualifiers } from "./candidates.js";
import { PriorityAudioSource } from "./chain.js";
import { previewLink, fetchDeezerChart, detectLink, type LinkPreview, type PreviewTrack } from "./links.js";
import { ExternalTidalProvider } from "./tidal-provider.js";
import { TidalAudioSource, TidalClient, type TidalIntegrationData, type TidalStatus, type TidalStore } from "./tidal.js";
import { YouTubeAudioSource } from "./youtube.js";
import type { AcquireTrackInput, AudioSource, AudioSourcePreference } from "./types.js";

type Row = Record<string, unknown>;

function parseJson<T>(value: unknown, fallback: T): T {
  if (value === null || value === undefined || value === "") return fallback;
  if (typeof value === "object") return value as T;
  try {
    return JSON.parse(String(value)) as T;
  } catch {
    return fallback;
  }
}

function sha256(data: Buffer): string {
  return createHash("sha256").update(data).digest("hex");
}

function stagingName(ext: string): string {
  return `.whydah-music-${randomBytes(8).toString("hex")}${ext}`;
}

function insideDir(directory: string, filePath: string): boolean {
  const dir = resolve(directory);
  const full = resolve(filePath);
  return full === dir || full.startsWith(dir + sep);
}

function errorText(err: unknown, sourceName?: string, action?: string): string {
  let detail = (err instanceof Error ? err.message : String(err)).trim();
  detail = detail.replace(/(access_token|refresh_token|authorization|device_code)=([^&\s]+)/gi, "$1=[redacted]").slice(0, 600);
  if (!detail) detail = "The provider returned no diagnostic detail.";
  const message = sourceName && action ? `${sourceName} ${action} failed: ${detail}` : detail;
  const lower = message.toLowerCase();
  if (/session|log in|login|authoriz/.test(lower)) {
    return `${message} Open Settings > Music to verify or reconnect the source, or choose another download source.`;
  }
  return `${message} Review the source settings and provider response, then try again.`;
}

export interface AcquisitionDeps {
  db: Db;
  logger?: Logger;
  secrets: { encryptJson(value: unknown): string | null; decryptJson<T>(value: string | null | undefined): T | null };
  settings: SettingsStore;
  catalog: MusicCatalog;
  library: MusicLibrary;
  brainz: { baseUrl: string };
  storageDir: string;
  ffmpegPath?: string;
  ffprobePath?: string;
  getIntegration<T>(kind: string): Promise<T | null>;
  saveIntegration(kind: string, value: unknown): Promise<void>;
  deleteIntegration(kind: string): Promise<void>;
  ensureMusicRoots(): Promise<Array<{ id: string; path: string }>>;
  wantedAlbums(page: number, limit: number): Promise<{ items: Array<Record<string, unknown>>; total: number }>;
  /** Resolves the download quality profile for an acquisition job (job format / album override / global). */
  profileForImport?(format: string | null | undefined, albumId?: string): Promise<{ key: string; name: string; codec: string; bitrateKbps: number; keepOriginal?: boolean; requireLossless?: boolean; compressionLevel?: number; container: string; builtin?: boolean }>;
  /** Converts one downloaded source file according to the profile. */
  convertForImport?(sourcePath: string, destPath: string, profile: { key: string; name: string; codec: string; bitrateKbps: number; keepOriginal?: boolean; requireLossless?: boolean; compressionLevel?: number; container: string; builtin?: boolean }): Promise<void>;
}

export interface AcquisitionJobView {
  id: string;
  dedupKey: string;
  sourceUrl: string;
  sourceKind: string;
  title: string;
  root: string;
  format: string;
  audioSource: AudioSourcePreference;
  state: string;
  trackCount: number;
  completedCount: number;
  error: string;
  acknowledgedAt: number | null;
  createdAt: number;
  updatedAt: number;
}

export class MusicAcquisitionService {
  youtube: AudioSource;
  private youtubeDefault: YouTubeAudioSource;
  private youtubeOverride: AudioSource | null = null;
  private tidalOverride: AudioSource | null = null;
  private nativeTidal: TidalClient | null = null;
  private externalTidal: ExternalTidalProvider | null = null;

  constructor(private readonly deps: AcquisitionDeps) {
    this.youtubeDefault = new YouTubeAudioSource({ executable: process.env.WHYDAH_YTDLP_PATH });
    this.youtube = this.youtubeDefault;
  }

  /** Replaces the Tidal/YouTube source implementations (tests, custom providers). */
  configureSources(sources: { youtube?: AudioSource | null; tidal?: AudioSource | null }): void {
    if (sources.youtube !== undefined) {
      this.youtubeOverride = sources.youtube;
      this.youtube = sources.youtube ?? this.youtubeDefault;
    }
    if (sources.tidal !== undefined) this.tidalOverride = sources.tidal;
  }

  private get db(): Db {
    return this.deps.db;
  }

  private get downloadsRoot(): string {
    return join(this.deps.storageDir, "downloads", "music-acquisitions");
  }

  // ── Tidal backend selection ──────────────────────────────────────────────

  private tidalStore(): TidalStore {
    return {
      load: () => this.deps.getIntegration<TidalIntegrationData>("tidal"),
      save: async (data) => {
        if (!data) await this.deps.deleteIntegration("tidal");
        else await this.deps.saveIntegration("tidal", data);
      },
    };
  }

  private isExternalTidal(): boolean {
    return !!process.env.WHYDAH_TIDAL_PROVIDER;
  }

  private externalProvider(): ExternalTidalProvider | null {
    const script = process.env.WHYDAH_TIDAL_PROVIDER;
    if (!script) return null;
    if (!this.externalTidal) {
      this.externalTidal = new ExternalTidalProvider({
        script,
        python: process.env.WHYDAH_TIDAL_PYTHON,
        configDir: process.env.WHYDAH_TIDAL_CONFIG_DIR ?? join(this.deps.storageDir, "..", "config", "music", "tidal"),
      });
    }
    return this.externalTidal;
  }

  private tidalClient(): TidalClient {
    if (!this.nativeTidal) this.nativeTidal = new TidalClient(this.tidalStore());
    return this.nativeTidal;
  }

  private tidalSource(): AudioSource {
    if (this.tidalOverride) return this.tidalOverride;
    if (this.isExternalTidal()) return this.externalProvider()!;
    return new TidalAudioSource(this.tidalClient());
  }

  async tidalStatus(): Promise<TidalStatus> {
    if (this.isExternalTidal()) {
      const provider = this.externalProvider()!;
      try {
        const payload = await provider.status();
        const tokenPresent = !!payload.token_present;
        const verificationState = payload.verification_state === "verified" ? "verified" : payload.verification_state === "failed" ? "failed" : "not_checked";
        return {
          available: payload.available !== false,
          loggedIn: false,
          tokenPresent,
          quality: String(payload.quality ?? provider.getQuality()),
          verificationState,
          detail: String(payload.detail ?? "External TIDAL provider"),
        };
      } catch (err) {
        return { available: true, loggedIn: false, tokenPresent: false, quality: provider.getQuality(), verificationState: "unavailable", detail: errorText(err) };
      }
    }
    return this.tidalClient().status();
  }

  async tidalVerify(): Promise<TidalStatus> {
    if (this.isExternalTidal()) {
      const provider = this.externalProvider()!;
      try {
        const payload = await provider.verify();
        const state = payload.verification_state === "verified" ? "verified" : payload.verification_state === "failed" ? "failed" : "not_checked";
        return {
          available: true,
          loggedIn: state === "verified",
          tokenPresent: !!payload.token_present,
          quality: String(payload.quality ?? provider.getQuality()),
          verificationState: state,
          verifiedAt: Number(payload.verified_at ?? 0) || undefined,
          detail: String(payload.detail ?? ""),
        };
      } catch (err) {
        return { available: true, loggedIn: false, tokenPresent: true, quality: provider.getQuality(), verificationState: "failed", detail: errorText(err) };
      }
    }
    return this.tidalClient().verify();
  }

  async tidalBeginLogin(): Promise<{ started: boolean; reason?: string; error?: string; state: unknown }> {
    if (this.isExternalTidal()) {
      const payload = await this.externalProvider()!.beginLogin();
      return { started: !!payload.started, reason: payload.reason as string | undefined, error: payload.error as string | undefined, state: payload };
    }
    return this.tidalClient().beginLogin();
  }

  async tidalLoginStatus(): Promise<unknown> {
    if (this.isExternalTidal()) {
      try {
        return await this.externalProvider()!.loginStatus();
      } catch (err) {
        return { phase: "done", result: "failed", error: errorText(err), lines: [] };
      }
    }
    return this.tidalClient().loginStatus();
  }

  async tidalDisconnect(): Promise<void> {
    if (this.isExternalTidal()) {
      await this.externalProvider()!.disconnect();
      return;
    }
    await this.tidalClient().disconnect();
  }

  async setTidalQuality(quality: string | null | undefined): Promise<void> {
    if (this.isExternalTidal()) {
      this.externalProvider()!.setQuality(quality);
      return;
    }
    this.tidalClient().setQuality(quality);
    const data = (await this.deps.getIntegration<TidalIntegrationData>("tidal")) ?? {};
    await this.deps.saveIntegration("tidal", { ...data, quality: this.tidalClient().getQuality() });
  }

  private async effectiveAudioSource(): Promise<string> {
    const prefs = await this.deps.settings.load();
    const data = await this.deps.getIntegration<TidalIntegrationData>("tidal");
    const quality = data?.quality ?? prefs.music.tidalQuality;
    if (!this.isExternalTidal()) this.tidalClient().setQuality(quality);
    else this.externalProvider()!.setQuality(quality);
    return prefs.music.downloadSource;
  }

  /** Builds the source for a job: automatic chain, or a forced source. */
  async sourceFor(preference: string | null | undefined): Promise<AudioSource> {
    await this.effectiveAudioSource();
    const normalized = (preference ?? "").trim().toLowerCase();
    const value = normalized === "automatic" ? "" : normalized;
    if (value === "youtube") return this.youtube;
    if (value === "tidal") return this.tidalSource();
    if (value !== "") throw new WhydahError("music_acquisition_source", `Unknown audio source: ${preference}`, { status: 400 });
    const prefs = await this.deps.settings.load();
    const effective = prefs.music.downloadSource;
    if (effective === "youtube") return this.youtube;
    if (effective === "tidal") return this.tidalSource();
    return new PriorityAudioSource(this.tidalSource(), this.youtube);
  }

  // ── Job creation ─────────────────────────────────────────────────────────

  private mapJob(row: Row): AcquisitionJobView {
    return {
      id: String(row.id),
      dedupKey: String(row.dedup_key ?? ""),
      sourceUrl: String(row.source_url ?? ""),
      sourceKind: String(row.source_kind ?? "link"),
      title: String(row.title ?? ""),
      root: String(row.root ?? ""),
      format: String(row.format ?? ""),
      audioSource: (String(row.audio_source ?? "") as AudioSourcePreference),
      state: String(row.state ?? "queued"),
      trackCount: Number(row.track_count ?? 0),
      completedCount: Number(row.completed_count ?? 0),
      error: String(row.error ?? ""),
      acknowledgedAt: row.acknowledged_at === null || row.acknowledged_at === undefined ? null : Number(row.acknowledged_at),
      createdAt: Number(row.created_at ?? 0),
      updatedAt: Number(row.updated_at ?? 0),
    };
  }

  async resolveRoot(rootInput: string | null | undefined): Promise<string> {
    const roots = await this.deps.ensureMusicRoots();
    const requested = (rootInput ?? "").trim();
    if (!requested) return roots[0]!.path;
    const hit = roots.find((root) => root.path === requested || root.id === requested);
    if (hit) return hit.path;
    // A subfolder or absolute path inside a music root is accepted when it
    // exists under a configured root; never arbitrary directories.
    const normalized = resolve(requested);
    for (const root of roots) {
      const rootAbs = resolve(root.path);
      if (normalized === rootAbs || normalized.startsWith(rootAbs + sep)) return normalized;
    }
    throw new WhydahError("music_root_invalid", `Not a configured music root: ${requested}`, { status: 400 });
  }

  private normalizeAudioSourcePreference(value: string | null | undefined): AudioSourcePreference {
    const normalized = (value ?? "").trim().toLowerCase();
    if (!normalized || normalized === "automatic") return "";
    if (normalized === "tidal" || normalized === "youtube") return normalized;
    throw new WhydahError("music_acquisition_source", `Unknown audio source: ${value}`, { status: 400 });
  }

  async startAcquisition(input: {
    dedupKey?: string;
    sourceUrl?: string;
    sourceKind?: string;
    title?: string;
    root?: string;
    format?: string;
    audioSource?: string;
    tracks: AcquireTrackInput[];
    reviewed?: boolean;
  }): Promise<AcquisitionJobView> {
    if (!input.tracks?.length) throw new WhydahError("music_nothing_to_do", "At least one track is required.", { status: 400 });
    if (input.tracks.length > 100) throw new WhydahError("music_acquisition_limit", "At most 100 tracks can be queued at once.", { status: 400 });
    const root = await this.resolveRoot(input.root);
    const audioSource = this.normalizeAudioSourcePreference(input.audioSource);
    const dedupKey = (input.dedupKey ?? (input.sourceUrl ? `url:${input.sourceUrl}` : "")).slice(0, 300);
    if (dedupKey) {
      const active = await this.db.raw.get<Row>(
        `SELECT * FROM music_acquisition_jobs WHERE dedup_key = ? AND state IN ('queued','running') ORDER BY created_at DESC LIMIT 1`,
        [dedupKey],
      );
      if (active) {
        if (String(active.audio_source ?? "") !== audioSource) {
          throw new WhydahError("music_acquisition_source_conflict", "An active job for this request uses a different download source.", { status: 409 });
        }
        return this.mapJob(active);
      }
    }
    const jobId = ulid();
    const now = Date.now();
    const format = (input.format ?? "").trim();
    await this.db.raw.run(
      `INSERT INTO music_acquisition_jobs (id, dedup_key, source_url, source_kind, title, root, format, audio_source, state, track_count, completed_count, error, created_at, updated_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, 'queued', ?, 0, '', ?, ?)`,
      [jobId, dedupKey, input.sourceUrl ?? "", input.sourceKind ?? "link", input.title ?? "", root, format, audioSource, input.tracks.length, now, now],
    );
    for (let i = 0; i < input.tracks.length; i++) {
      const track = input.tracks[i]!;
      const title = (track.title ?? "").trim();
      const artist = (track.artist ?? "").trim();
      const album = (track.album ?? "").trim() || "Singles";
      const albumArtist = (track.albumArtist ?? "").trim() || artist;
      if (!title || !artist) throw new WhydahError("music_track_invalid", `Track ${i + 1} needs a title and artist.`, { status: 400 });
      const searchQuery = (track.searchQuery ?? "").trim() || `${albumArtist} ${title}`.trim();
      const sourceUrl = (track.sourceUrl ?? "").trim();
      if (!searchQuery && !sourceUrl) throw new WhydahError("music_track_invalid", `Track ${i + 1} needs a search query or source URL.`, { status: 400 });
      await this.db.raw.run(
        `INSERT INTO music_acquisition_tracks (id, job_id, position, title, artist, album, album_artist, year, track_number, disc_number, duration_ms, cover_url, source_url, search_query, version_qualifiers,
           target_album_id, target_track_id, recording_id, release_group_id, state, error, created_at, updated_at)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 'queued', '', ?, ?)`,
        [
          ulid(),
          jobId,
          i + 1,
          title,
          artist,
          album,
          albumArtist,
          track.year ?? null,
          Math.max(1, Math.trunc(track.trackNumber ?? i + 1)),
          Math.max(1, Math.trunc(track.discNumber ?? 1)),
          Math.max(0, Math.trunc(track.durationMs ?? 0)),
          track.coverUrl ?? "",
          sourceUrl,
          searchQuery,
          audioVersionQualifiers(title).join(","),
          track.targetAlbumId ?? null,
          track.targetTrackId ?? null,
          track.recordingId ?? "",
          track.releaseGroupId ?? "",
          now,
          now,
        ],
      );
    }
    return this.mapJob((await this.db.raw.get<Row>(`SELECT * FROM music_acquisition_jobs WHERE id = ?`, [jobId]))!);
  }

  async startAlbumAcquisition(albumId: string, opts: { root?: string; format?: string; audioSource?: string; reviewed?: boolean } = {}): Promise<AcquisitionJobView> {
    if (opts.reviewed === false) throw new WhydahError("music_review_required", "Queuing an album download requires reviewed: true.", { status: 400 });
    const albumRow = await this.db.raw.get<Row>(`SELECT * FROM music_albums WHERE id = ?`, [albumId]);
    if (!albumRow) throw new WhydahError("music_album_not_found", "Album not found", { status: 404 });
    const artistRow = await this.db.raw.get<Row>(`SELECT * FROM music_artists WHERE id = ?`, [albumRow.artist_id]);
    if (!artistRow) throw new WhydahError("music_artist_not_found", "Artist not found", { status: 404 });
    const album = mapAlbum(albumRow);
    const artist = mapArtist(artistRow);
    const trackRows = await this.db.raw.all<Row>(`SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc ASC, number ASC`, [albumId]);
    const inputs: AcquireTrackInput[] = [];
    for (const trackRow of trackRows) {
      const track = mapTrack(trackRow);
      const existing = await this.db.raw.get<{ n: number }>(
        `SELECT COUNT(*) AS n FROM music_files WHERE track_id = ? AND variant_role = 'primary'`,
        [track.id],
      );
      if ((existing?.n ?? 0) > 0) continue;
      inputs.push({
        targetAlbumId: album.id,
        targetTrackId: track.id,
        recordingId: track.recordingId,
        trackMusicBrainzId: track.musicbrainzId,
        releaseGroupId: album.musicbrainzId.startsWith("local-") ? undefined : album.musicbrainzId,
        title: track.title,
        artist: artist.name,
        album: album.title,
        albumArtist: artist.name,
        year: album.year,
        trackNumber: track.number,
        discNumber: track.disc,
        durationMs: track.durationMs,
        coverUrl: album.coverUrl,
        searchQuery: `${artist.name} ${track.title}`,
      });
    }
    if (inputs.length === 0) throw new WhydahError("music_nothing_to_do", "Every track on this album already has a file.", { status: 400 });
    return this.startAcquisition({
      dedupKey: `album:${album.id}`,
      sourceUrl: album.musicbrainzId.startsWith("local-") ? "" : `https://musicbrainz.org/release-group/${album.musicbrainzId}`,
      sourceKind: "album",
      title: `${artist.name} — ${album.title}`,
      root: opts.root,
      format: opts.format,
      audioSource: opts.audioSource,
      tracks: inputs.slice(0, 100),
    });
  }

  // ── Listing & retry ──────────────────────────────────────────────────────

  async listAcquisitions(page = 1, limit = 25): Promise<{ items: Array<AcquisitionJobView & { needsAttention: boolean }>; total: number }> {
    const capped = Math.min(Math.max(limit, 1), 100);
    const offset = Math.max(page - 1, 0) * capped;
    const total = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_acquisition_jobs`);
    const rows = await this.db.raw.all<Row>(`SELECT * FROM music_acquisition_jobs ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, [capped, offset]);
    return {
      items: rows.map((row) => {
        const job = this.mapJob(row);
        return { ...job, needsAttention: job.state === "failed" && !job.acknowledgedAt };
      }),
      total: total?.n ?? 0,
    };
  }

  async getAcquisition(id: string): Promise<{ job: AcquisitionJobView; tracks: Array<Record<string, unknown>> } | null> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_acquisition_jobs WHERE id = ?`, [id]);
    if (!row) return null;
    const tracks = await this.db.raw.all<Row>(`SELECT * FROM music_acquisition_tracks WHERE job_id = ? ORDER BY position ASC`, [id]);
    return {
      job: this.mapJob(row),
      tracks: tracks.map((track) => ({
        id: track.id,
        position: Number(track.position),
        title: track.title,
        artist: track.artist,
        album: track.album,
        albumArtist: track.album_artist,
        durationMs: Number(track.duration_ms ?? 0),
        trackNumber: Number(track.track_number ?? 1),
        discNumber: Number(track.disc_number ?? 1),
        state: track.state,
        error: track.error,
        sourceUrl: track.source_url,
        selectedSourceId: track.selected_source_id,
        selectedSourceUrl: track.selected_source_url,
        musicFileId: track.music_file_id,
        importJobId: track.import_job_id,
        evidence: parseJson<unknown>(track.candidate_evidence_json, {}),
      })),
    };
  }

  async retryAcquisition(id: string): Promise<AcquisitionJobView> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_acquisition_jobs WHERE id = ?`, [id]);
    if (!row) throw new WhydahError("music_acquisition_not_found", "Acquisition job not found", { status: 404 });
    if (row.state === "queued" || row.state === "running") {
      throw new WhydahError("music_acquisition_active", "This job is still running.", { status: 409 });
    }
    const failed = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_acquisition_tracks WHERE job_id = ? AND state = 'failed'`, [id]);
    if ((failed?.n ?? 0) === 0) throw new WhydahError("music_nothing_to_do", "There are no failed tracks to retry.", { status: 400 });
    await this.db.raw.run(
      `UPDATE music_acquisition_tracks SET state = 'queued', error = '', updated_at = ? WHERE job_id = ? AND state = 'failed'`,
      [Date.now(), id],
    );
    await this.db.raw.run(`UPDATE music_acquisition_jobs SET state = 'queued', error = '', acknowledged_at = NULL, updated_at = ? WHERE id = ?`, [Date.now(), id]);
    return this.mapJob((await this.db.raw.get<Row>(`SELECT * FROM music_acquisition_jobs WHERE id = ?`, [id]))!);
  }

  async retryTrack(jobId: string, trackId: string, input: { sourceUrl?: string; reviewed?: boolean }): Promise<AcquisitionJobView> {
    if (input.reviewed === false) throw new WhydahError("music_review_required", "Retrying a track requires reviewed: true.", { status: 400 });
    const job = await this.db.raw.get<Row>(`SELECT * FROM music_acquisition_jobs WHERE id = ?`, [jobId]);
    if (!job) throw new WhydahError("music_acquisition_not_found", "Acquisition job not found", { status: 404 });
    if (job.state === "queued" || job.state === "running") {
      throw new WhydahError("music_acquisition_active", "This job is still running.", { status: 409 });
    }
    const track = await this.db.raw.get<Row>(`SELECT * FROM music_acquisition_tracks WHERE id = ? AND job_id = ?`, [trackId, jobId]);
    if (!track) throw new WhydahError("music_acquisition_track_not_found", "Track not found", { status: 404 });
    if (track.state !== "failed") throw new WhydahError("music_acquisition_state", "Only failed tracks can be retried.", { status: 409 });
    const sourceUrl = (input.sourceUrl ?? "").trim();
    if (sourceUrl && (sourceUrl.length > 2048 || /[\x00\r\n]/.test(sourceUrl))) {
      throw new WhydahError("music_track_invalid", "The replacement source URL is invalid.", { status: 400 });
    }
    const now = Date.now();
    if (sourceUrl) {
      await this.db.raw.run(
        `UPDATE music_acquisition_tracks SET state = 'queued', error = '', import_job_id = NULL, source_url = ?, updated_at = ? WHERE id = ?`,
        [sourceUrl, now, trackId],
      );
    } else {
      await this.db.raw.run(`UPDATE music_acquisition_tracks SET state = 'queued', error = '', import_job_id = NULL, updated_at = ? WHERE id = ?`, [now, trackId]);
    }
    await this.db.raw.run(`UPDATE music_acquisition_jobs SET state = 'queued', error = '', acknowledged_at = NULL, updated_at = ? WHERE id = ?`, [now, jobId]);
    return this.mapJob((await this.db.raw.get<Row>(`SELECT * FROM music_acquisition_jobs WHERE id = ?`, [jobId]))!);
  }

  async acknowledgeAcquisition(id: string): Promise<AcquisitionJobView> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_acquisition_jobs WHERE id = ?`, [id]);
    if (!row) throw new WhydahError("music_acquisition_not_found", "Acquisition job not found", { status: 404 });
    if (!["failed", "completed"].includes(String(row.state))) {
      throw new WhydahError("music_acquisition_state", "Only finished jobs can be acknowledged.", { status: 409 });
    }
    await this.db.raw.run(`UPDATE music_acquisition_jobs SET acknowledged_at = ?, updated_at = ? WHERE id = ?`, [Date.now(), Date.now(), id]);
    return this.mapJob((await this.db.raw.get<Row>(`SELECT * FROM music_acquisition_jobs WHERE id = ?`, [id]))!);
  }

  private async refreshJob(jobId: string): Promise<void> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_acquisition_jobs WHERE id = ?`, [jobId]);
    if (!row) return;
    const counts = await this.db.raw.all<{ state: string; n: number }>(
      `SELECT state, COUNT(*) AS n FROM music_acquisition_tracks WHERE job_id = ? GROUP BY state`,
      [jobId],
    );
    const byState = new Map(counts.map((entry) => [entry.state, entry.n]));
    const total = [...byState.values()].reduce((sum, n) => sum + n, 0);
    const completed = byState.get("completed") ?? 0;
    const pending = (byState.get("queued") ?? 0) + (byState.get("downloading") ?? 0) + (byState.get("importing") ?? 0);
    let state: string;
    let error = "";
    if (pending > 0) state = "running";
    else if (completed === total && total > 0) state = "completed";
    else if (completed > 0) {
      state = "failed";
      error = `${completed} of ${total} tracks completed. Retry the failed tracks.`;
    } else {
      state = "failed";
      error = "No tracks completed.";
    }
    await this.db.raw.run(`UPDATE music_acquisition_jobs SET state = ?, completed_count = ?, error = ?, updated_at = ? WHERE id = ?`, [
      state,
      completed,
      error,
      Date.now(),
      jobId,
    ]);
  }

  // ── Worker ───────────────────────────────────────────────────────────────

  /** Processes queued tracks one at a time until the queue is empty or the budget expires. */
  async runQueue(opts: { maxMs?: number; maxTracks?: number } = {}): Promise<{ processed: number; completed: number; failed: number; remaining: number }> {
    const started = Date.now();
    const maxMs = opts.maxMs ?? 30 * 60_000;
    const maxTracks = opts.maxTracks ?? 200;
    await this.reconcileStale();
    let processed = 0;
    let completed = 0;
    let failed = 0;
    while (processed < maxTracks && Date.now() - started < maxMs) {
      const claim = await this.db.raw.run(
        `UPDATE music_acquisition_tracks SET state = 'downloading', error = '', updated_at = ?
         WHERE id = (SELECT id FROM music_acquisition_tracks WHERE state = 'queued' ORDER BY id ASC LIMIT 1) AND state = 'queued'`,
        [Date.now()],
      );
      void claim;
      const row = await this.db.raw.get<Row>(
        `SELECT * FROM music_acquisition_tracks WHERE state = 'downloading' ORDER BY updated_at DESC, id DESC LIMIT 1`,
      );
      if (!row) break;
      const ok = await this.processTrack(row);
      processed++;
      if (ok) completed++;
      else failed++;
      await this.refreshJob(String(row.job_id));
    }
    const remaining = (await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_acquisition_tracks WHERE state IN ('queued','downloading','importing')`))?.n ?? 0;
    return { processed, completed, failed, remaining };
  }

  private async reconcileStale(): Promise<void> {
    const cutoff = Date.now() - 2 * 60 * 60 * 1000;
    await this.db.raw.run(
      `UPDATE music_acquisition_tracks SET state = 'failed', error = 'The download did not finish. Retry the failed tracks.', updated_at = ?
       WHERE state IN ('downloading','importing') AND updated_at < ?`,
      [Date.now(), cutoff],
    );
  }

  private async reuseRecording(track: Row): Promise<string | null> {
    const targetTrackId = track.target_track_id ? String(track.target_track_id) : "";
    if (targetTrackId) {
      const rows = await this.db.raw.all<{ id: string }>(
        `SELECT id FROM music_files WHERE track_id = ? AND variant_role = 'primary' LIMIT 2`,
        [targetTrackId],
      );
      if (rows.length === 1) return rows[0]!.id;
      if (rows.length > 1) {
        throw new WhydahError("music_acquisition_review", "More than one local file matches this track; resolve it before downloading.", { status: 409 });
      }
    }
    const recordingId = track.recording_id ? String(track.recording_id) : "";
    if (isGenuineMusicBrainzId(recordingId)) {
      const releaseGroupId = String(track.release_group_id ?? "");
      const rows = await this.db.raw.all<{ id: string }>(
        releaseGroupId
          ? `SELECT f.id FROM music_files f JOIN music_tracks t ON t.id = f.track_id JOIN music_albums al ON al.id = t.album_id
             WHERE t.recording_id = ? AND al.musicbrainz_id = ? AND f.variant_role = 'primary' LIMIT 2`
          : `SELECT f.id FROM music_files f JOIN music_tracks t ON t.id = f.track_id
             WHERE t.recording_id = ? AND f.variant_role = 'primary' LIMIT 2`,
        releaseGroupId ? [recordingId, releaseGroupId] : [recordingId],
      );
      if (rows.length === 1) return rows[0]!.id;
      if (rows.length > 1) {
        throw new WhydahError("music_acquisition_review", "More than one local recording matches this request; choose a source explicitly.", { status: 409 });
      }
    }
    return null;
  }

  private async failTrack(trackId: string, message: string, attemptId?: string): Promise<boolean> {
    const now = Date.now();
    await this.db.raw.run(`UPDATE music_acquisition_tracks SET state = 'failed', error = ?, updated_at = ? WHERE id = ?`, [message.slice(0, 1000), now, trackId]);
    if (attemptId) {
      await this.db.raw.run(`UPDATE music_acquisition_attempts SET outcome = ? WHERE id = ?`, [message.slice(0, 500), attemptId]);
    }
    return false;
  }

  private async processTrack(track: Row): Promise<boolean> {
    const trackId = String(track.id);
    const jobId = String(track.job_id);
    const job = await this.db.raw.get<Row>(`SELECT * FROM music_acquisition_jobs WHERE id = ?`, [jobId]);
    if (!job) return this.failTrack(trackId, "The acquisition job no longer exists.");
    try {
      const reused = await this.reuseRecording(track);
      if (reused) {
        await this.db.raw.run(`UPDATE music_acquisition_tracks SET state = 'completed', error = '', music_file_id = ?, updated_at = ? WHERE id = ?`, [reused, Date.now(), trackId]);
        return true;
      }
      const source = await this.sourceFor(job.audio_source ? String(job.audio_source) : "");
      const staging = join(this.downloadsRoot, jobId, trackId);
      await rm(staging, { recursive: true, force: true });
      await mkdir(staging, { recursive: true, mode: 0o700 });

      let sourceId = String(track.source_url ?? "").trim();
      const explicitSource = String(job.audio_source ?? "").trim();
      if (explicitSource && String(job.source_kind ?? "") === "deezer_album" && /deezer\.com\//i.test(sourceId)) sourceId = "";
      if (sourceId && !source.owns(sourceId)) {
        // Catalog links are not download ids; fall back to search.
        if (!/^[A-Za-z0-9_-]{11}$/.test(sourceId) && !/tidal\.com\//i.test(sourceId)) sourceId = "";
      }
      let evidenceJson = "{}";
      if (!sourceId) {
        const query = String(track.search_query || `${track.artist} ${track.title}`).trim();
        let candidates;
        try {
          candidates = await source.search(query, 10);
        } catch (err) {
          return this.failTrack(trackId, errorText(err, source.name, "search"));
        }
        const selection = evaluateAudioCandidates(candidates, {
          title: String(track.title ?? ""),
          artist: String(track.artist ?? ""),
          version: String(track.version_qualifiers || "") || undefined,
          durationMs: Number(track.duration_ms ?? 0) || undefined,
        });
        evidenceJson = JSON.stringify({ reason: selection.reason, decisions: selection.decisions });
        if (evidenceJson.length > 256 * 1024) {
          return this.failTrack(trackId, "The candidate evidence was too large to record.");
        }
        await this.db.raw.run(`UPDATE music_acquisition_tracks SET candidate_evidence_json = ?, updated_at = ? WHERE id = ?`, [evidenceJson, Date.now(), trackId]);
        if (!selection.chosen) {
          return this.failTrack(trackId, `Selection needs review: ${selection.reason}`);
        }
        sourceId = selection.chosen.id;
      } else {
        evidenceJson = JSON.stringify({ reason: "Explicit source id", decisions: [] });
      }

      const attemptId = ulid();
      const selectedUrl = sourceId.startsWith("http") ? sourceId : `https://www.youtube.com/watch?v=${sourceId}`;
      await this.db.raw.run(
        `UPDATE music_acquisition_tracks SET selected_source_id = ?, selected_source_url = ?, updated_at = ? WHERE id = ?`,
        [sourceId, selectedUrl, Date.now(), trackId],
      );
      await this.db.raw.run(
        `INSERT INTO music_acquisition_attempts (id, track_id, attempted_at, source_id, source_url, outcome, evidence_json) VALUES (?, ?, ?, ?, ?, 'selected', ?)`,
        [attemptId, trackId, Date.now(), sourceId, selectedUrl, evidenceJson],
      );

      let downloaded;
      try {
        downloaded = await source.download(sourceId, staging, "source");
      } catch (err) {
        return this.failTrack(trackId, errorText(err, source.name, "download"), attemptId);
      }
      if (!insideDir(staging, downloaded.path)) {
        return this.failTrack(trackId, "The provider download left its dedicated folder; nothing was imported.", attemptId);
      }
      const stat = await lstat(downloaded.path).catch(() => null);
      if (!stat || !stat.isFile()) {
        return this.failTrack(trackId, "The provider download produced no audio file.", attemptId);
      }

      const imported = await this.importDownloadedFile(job, track, downloaded.path);
      await this.db.raw.run(
        `UPDATE music_acquisition_tracks SET state = 'completed', error = '', music_file_id = ?, updated_at = ? WHERE id = ?`,
        [imported.fileId, Date.now(), trackId],
      );
      await rm(staging, { recursive: true, force: true }).catch(() => undefined);
      return true;
    } catch (err) {
      return this.failTrack(trackId, errorText(err));
    }
  }

  private async importDownloadedFile(job: Row, track: Row, downloadedPath: string): Promise<{ fileId: string; albumId: string }> {
    const root = await this.resolveRoot(String(job.root ?? ""));
    const probed = await probeTags(downloadedPath, { ffprobePath: this.deps.ffprobePath });
    let workingPath = downloadedPath;
    let conversionTemp: string | null = null;
    try {
      const prefs = await this.deps.settings.load();
      if (prefs.music.transcodingEnabled && this.deps.profileForImport && this.deps.convertForImport) {
        const profile = await this.deps.profileForImport(String(job.format ?? ""), track.target_album_id ? String(track.target_album_id) : undefined);
        if (profile && profile.codec !== "original") {
          const { decideConversion } = await import("../transcode.js");
          const decision = decideConversion(probed.format, probed.bitrate, profile as never);
          if (decision.needed) {
            const extForProfile = profile.codec === "flac" ? ".flac" : profile.codec === "mp3" ? ".mp3" : profile.codec === "aac" ? ".m4a" : ".opus";
            const tempPath = join(dirname(downloadedPath), `.whydah-music-import-${randomBytes(6).toString("hex")}${extForProfile}`);
            try {
              await this.deps.convertForImport(downloadedPath, tempPath, profile);
              conversionTemp = tempPath;
              workingPath = tempPath;
            } catch (err) {
              this.deps.logger?.warn({ err }, "music import conversion failed; keeping the original file");
            }
          }
        }
      }
    } catch (err) {
      this.deps.logger?.warn({ err }, "music import profile resolution failed; keeping the original file");
    }
    const ext = extname(workingPath).toLowerCase() || `.${probed.format}`;

    let artistId: string;
    let artistName: string;
    let albumId: string;
    let albumTitle: string;
    let trackId: string;
    let trackTitle: string;
    let disc = Number(track.disc_number ?? 1) || 1;
    let number = Number(track.track_number ?? 1) || 1;
    let year: number | null = track.year === null || track.year === undefined ? null : Number(track.year);
    let maxDisc = 1;
    let trackTotal = 0;
    let trackMbId = "";
    let recordingId = String(track.recording_id ?? "");

    const targetAlbumId = track.target_album_id ? String(track.target_album_id) : "";
    const targetTrackId = track.target_track_id ? String(track.target_track_id) : "";
    if (targetAlbumId && targetTrackId) {
      const albumRow = await this.db.raw.get<Row>(`SELECT * FROM music_albums WHERE id = ?`, [targetAlbumId]);
      const trackRow = await this.db.raw.get<Row>(`SELECT * FROM music_tracks WHERE id = ?`, [targetTrackId]);
      const artistRow = albumRow ? await this.db.raw.get<Row>(`SELECT * FROM music_artists WHERE id = ?`, [albumRow.artist_id]) : undefined;
      if (!albumRow || !trackRow || !artistRow) throw new Error("The target catalog album or track no longer exists.");
      const album = mapAlbum(albumRow);
      const artist = mapArtist(artistRow);
      const mapTrackRow = mapTrack(trackRow);
      artistId = artist.id;
      artistName = artist.name;
      albumId = album.id;
      albumTitle = album.title;
      trackId = mapTrackRow.id;
      trackTitle = mapTrackRow.title;
      disc = mapTrackRow.disc;
      number = mapTrackRow.number;
      year = album.year ?? year;
      trackMbId = mapTrackRow.musicbrainzId;
      recordingId = mapTrackRow.recordingId || recordingId;
      const stats = await this.db.raw.get<{ max_disc: number | null; count: number | null }>(
        `SELECT MAX(disc) AS max_disc, COUNT(*) AS count FROM music_tracks WHERE album_id = ?`,
        [albumId],
      );
      maxDisc = Number(stats?.max_disc ?? 1) || 1;
      trackTotal = Number(stats?.count ?? 0) || 0;
    } else {
      const result = await this.deps.catalog.ensureLocalTrackFromTags({
        artistName: String(track.artist ?? ""),
        albumArtist: String(track.album_artist ?? track.artist ?? ""),
        albumTitle: String(track.album ?? ""),
        title: String(track.title ?? ""),
        disc,
        number,
        durationMs: Number(track.duration_ms ?? 0) || probed.durationMs,
        year,
        coverUrl: String(track.cover_url ?? ""),
        recordingId: recordingId || undefined,
        releaseGroupMbId: String(track.release_group_id ?? "") || undefined,
      });
      artistId = result.artist.id;
      artistName = result.artist.name;
      albumId = result.album.id;
      albumTitle = result.album.title;
      trackId = result.track.id;
      trackTitle = result.track.title;
      disc = result.track.disc;
      number = result.track.number;
      year = result.album.year ?? year;
      trackMbId = result.track.musicbrainzId;
      recordingId = result.track.recordingId || recordingId;
      const stats = await this.db.raw.get<{ max_disc: number | null; count: number | null }>(
        `SELECT MAX(disc) AS max_disc, COUNT(*) AS count FROM music_tracks WHERE album_id = ?`,
        [albumId],
      );
      maxDisc = Number(stats?.max_disc ?? 1) || 1;
      trackTotal = Number(stats?.count ?? 0) || 0;
    }

    const prefix = maxDisc > 1 ? `${disc}-${String(number).padStart(2, "0")}` : String(number).padStart(2, "0");
    let destinationRelative = [safeName(artistName), safeName(albumTitle), `${prefix} ${safeName(trackTitle)}${ext}`].join("/");
    const destinationDir = join(root, safeName(artistName), safeName(albumTitle));
    await mkdir(destinationDir, { recursive: true });

    const destinationAbsoluteBase = join(root, destinationRelative);
    const existingFile = await this.deps.library.findFileByPath(root, destinationRelative);
    const downloadBytes = await readFile(downloadedPath);
    const downloadSha = sha256(downloadBytes);

    if (existingFile && existingFile.sha256 === downloadSha) {
      return { fileId: existingFile.id, albumId: existingFile.albumId };
    }
    // A different file already occupies the destination: never overwrite it.
    let counter = 2;
    let destinationAbsolute = destinationAbsoluteBase;
    while (await lstat(destinationAbsolute).catch(() => null)) {
      if (counter > 99) throw new Error("Could not find a free destination filename.");
      const base = basename(destinationRelative, ext);
      destinationRelative = [safeName(artistName), safeName(albumTitle), `${base} (${counter})${ext}`].join("/");
      destinationAbsolute = join(root, destinationRelative);
      counter++;
    }

    const stagePath = join(destinationDir, stagingName(ext));
    const fields: TagWriteFields = {
      artist: String(track.artist ?? artistName),
      albumArtist: String(track.album_artist ?? track.artist ?? artistName),
      album: albumTitle,
      title: trackTitle,
      track: number,
      trackTotal: trackTotal > 0 ? trackTotal : undefined,
      disc,
      discTotal: maxDisc > 1 ? maxDisc : undefined,
      year: year ?? undefined,
      musicbrainzArtistId: "",
      musicbrainzReleaseGroupId: isGenuineMusicBrainzId(String(track.release_group_id ?? "")) ? String(track.release_group_id) : undefined,
      musicbrainzTrackId: isGenuineMusicBrainzId(trackMbId) ? trackMbId : undefined,
      musicbrainzRecordingId: isGenuineMusicBrainzId(recordingId) ? recordingId : undefined,
    };
    // Use the catalog artist's genuine MBID when available.
    const artistRow = await this.db.raw.get<Row>(`SELECT musicbrainz_id FROM music_artists WHERE id = ?`, [artistId]);
    if (artistRow && isGenuineMusicBrainzId(String(artistRow.musicbrainz_id ?? ""))) fields.musicbrainzArtistId = String(artistRow.musicbrainz_id);

    try {
      await writeTags(workingPath, stagePath, fields, { ffmpegPath: this.deps.ffmpegPath });
      const stagedDoc = await probeTags(stagePath, { ffprobePath: this.deps.ffprobePath });
      const mismatch = verifyTagDocument(stagedDoc, fields);
      if (mismatch) throw new Error(`The written tags did not verify: ${mismatch}`);
      await this.publishExclusive(stagePath, destinationAbsolute);
      const stagedBytes = await readFile(destinationAbsolute);
      const doc: TagDocument = { ...stagedDoc, _mtime: await lstat(destinationAbsolute).then((stat) => Math.round(stat.mtimeMs)).catch(() => Date.now()) } as TagDocument;
      const file = await this.deps.library.registerFile({
        artistId,
        albumId,
        trackId,
        root,
        relativePath: destinationRelative,
        sizeBytes: stagedBytes.length,
        sha256: sha256(stagedBytes),
        tags: doc,
        origin: "download",
        sourceName: basename(downloadedPath),
      });
      return { fileId: file.id, albumId };
    } finally {
      await unlink(stagePath).catch(() => undefined);
      if (conversionTemp) await unlink(conversionTemp).catch(() => undefined);
    }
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

  // ── Links ────────────────────────────────────────────────────────────────

  async linkPreview(input: string): Promise<LinkPreview> {
    const detected = detectLink(input);
    if (detected.provider === "youtube") {
      // YouTube video previews may consult Tidal for canonical metadata.
      try {
        return await previewLink(input, { tidal: this.tidalSource(), youtubedlpPath: process.env.WHYDAH_YTDLP_PATH });
      } catch {
        // fall through to generic preview without tidal metadata
      }
    }
    return previewLink(input, { youtubedlpPath: process.env.WHYDAH_YTDLP_PATH });
  }

  async createLinkAcquisition(input: {
    url: string;
    trackIndices?: number[];
    root?: string;
    format?: string;
    audioSource?: string;
    reviewed?: boolean;
  }): Promise<AcquisitionJobView> {
    if (input.reviewed === false) throw new WhydahError("music_review_required", "Creating a link download requires reviewed: true.", { status: 400 });
    const preview = await this.linkPreview(input.url);
    const indices = input.trackIndices?.length
      ? [...new Set(input.trackIndices)].filter((index) => Number.isInteger(index) && index >= 0 && index < preview.tracks.length)
      : preview.tracks.map((_, index) => index);
    if (indices.length === 0) throw new WhydahError("music_nothing_to_do", "Select at least one track to download.", { status: 400 });
    const tracks = indices.map((index) => this.previewTrackToInput(preview.tracks[index]!));
    const dedupKey = preview.sourceUrl ? `url:${preview.sourceUrl}` : `search:${preview.title.toLowerCase().slice(0, 200)}`;
    return this.startAcquisition({
      dedupKey,
      sourceUrl: preview.sourceUrl,
      sourceKind: preview.provider === "search" ? "search" : `${preview.provider}_${preview.kind}`,
      title: preview.title,
      root: input.root,
      format: input.format,
      audioSource: input.audioSource,
      tracks,
      reviewed: input.reviewed,
    });
  }

  private previewTrackToInput(track: PreviewTrack | Record<string, unknown>): AcquireTrackInput {
    const data = track as PreviewTrack;
    const sourceUrl = data.sourceUrl && (/^[A-Za-z0-9_-]{11}$/.test(data.sourceUrl) || /^https:\/\/(?:www\.)?tidal\.com\//.test(data.sourceUrl))
      ? data.sourceUrl
      : "";
    const artistName = String(data.artist ?? "");
    const albumArtist = String(data.albumArtist ?? "") || primaryArtistName(artistName) || artistName;
    return {
      title: String(data.title ?? ""),
      artist: artistName,
      album: String(data.album ?? "") || "Singles",
      albumArtist,
      year: data.year ?? null,
      trackNumber: Number(data.trackNumber ?? data.position ?? 1) || 1,
      discNumber: Number(data.discNumber ?? 1) || 1,
      durationMs: Number(data.durationMs ?? 0) || 0,
      coverUrl: String(data.coverUrl ?? ""),
      sourceUrl,
      searchQuery: String(data.searchQuery ?? `${artistName} ${data.title ?? ""}`).trim(),
    };
  }

  async charts(limit = 20): Promise<{ tracks: Array<Record<string, unknown>> }> {
    const chart = await fetchDeezerChart(limit);
    const out: Array<Record<string, unknown>> = [];
    for (const track of chart) {
      const inLibrary = await this.isInLibrary(track.artist, track.title);
      out.push({ ...track, inLibrary });
    }
    return { tracks: out };
  }

  private async isInLibrary(artist: string, title: string): Promise<boolean> {
    const rows = await this.db.raw.all<{ title: string; artist_name: string }>(
      `SELECT t.title, a.name AS artist_name FROM music_tracks t
       JOIN music_albums al ON al.id = t.album_id JOIN music_artists a ON a.id = al.artist_id
       WHERE EXISTS (SELECT 1 FROM music_files f WHERE f.track_id = t.id AND f.variant_role = 'primary')`,
    );
    const titleKey = normalizeMatchName(title);
    const artistKey = normalizeArtistName(artist);
    return rows.some((row) => normalizeMatchName(row.title) === titleKey && normalizeArtistName(row.artist_name) === artistKey);
  }

  // ── Monitors ─────────────────────────────────────────────────────────────

  async monitorSettings(): Promise<{ enabled: boolean; intervalHours: number; nextRun: number; lastRun: number; lastError: string }> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_monitor_settings WHERE id = 1`);
    return {
      enabled: row?.enabled === 1 || row?.enabled === true || row?.enabled === "1",
      intervalHours: Number(row?.interval_hours ?? 24),
      nextRun: Number(row?.next_run ?? 0),
      lastRun: Number(row?.last_run ?? 0),
      lastError: String(row?.last_error ?? ""),
    };
  }

  async updateMonitorSettings(patch: { enabled?: boolean; intervalHours?: number }): Promise<Awaited<ReturnType<MusicAcquisitionService["monitorSettings"]>>> {
    const current = await this.monitorSettings();
    const enabled = patch.enabled ?? current.enabled;
    const intervalHours = Math.min(168, Math.max(1, Math.trunc(patch.intervalHours ?? current.intervalHours)));
    const nextRun = enabled ? (current.nextRun || Date.now() + intervalHours * 3600_000) : 0;
    await this.db.raw.run(
      `UPDATE music_monitor_settings SET enabled = ?, interval_hours = ?, next_run = ?, updated_at = ? WHERE id = 1`,
      [enabled ? 1 : 0, intervalHours, nextRun, Date.now()],
    );
    return this.monitorSettings();
  }

  async listMonitorSources(): Promise<{ items: Array<Record<string, unknown>>; total: number }> {
    const rows = await this.db.raw.all<Row>(`SELECT * FROM music_monitor_sources ORDER BY created_at ASC, id ASC`);
    return {
      items: rows.map((row) => ({
        id: row.id,
        url: row.url,
        title: row.title,
        kind: row.kind,
        provider: row.provider,
        enabled: row.enabled === 1 || row.enabled === true || row.enabled === "1",
        lastChecked: Number(row.last_checked ?? 0),
        lastError: row.last_error,
        createdAt: Number(row.created_at ?? 0),
        updatedAt: Number(row.updated_at ?? 0),
      })),
      total: rows.length,
    };
  }

  async addMonitorSource(url: string): Promise<Record<string, unknown>> {
    const trimmed = url.trim();
    if (!trimmed || trimmed.length > 2048) throw new WhydahError("music_monitor_url", "Enter a public playlist or artist link.", { status: 400 });
    const preview = await this.linkPreview(trimmed);
    const existing = await this.db.raw.get<Row>(`SELECT * FROM music_monitor_sources WHERE url = ?`, [trimmed]);
    if (existing) return existing;
    const id = ulid();
    const now = Date.now();
    await this.db.raw.run(
      `INSERT INTO music_monitor_sources (id, url, title, kind, provider, enabled, last_checked, last_error, created_at, updated_at)
       VALUES (?, ?, ?, ?, ?, 1, 0, '', ?, ?)`,
      [id, trimmed, preview.title.slice(0, 200), preview.kind, preview.provider, now, now],
    );
    return { id, url: trimmed, title: preview.title, kind: preview.kind, provider: preview.provider, enabled: true };
  }

  async updateMonitorSource(id: string, patch: { enabled?: boolean }): Promise<Record<string, unknown>> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_monitor_sources WHERE id = ?`, [id]);
    if (!row) throw new WhydahError("music_monitor_not_found", "Monitor source not found", { status: 404 });
    const enabled = patch.enabled ?? (row.enabled === 1 || row.enabled === true);
    await this.db.raw.run(`UPDATE music_monitor_sources SET enabled = ?, updated_at = ? WHERE id = ?`, [enabled ? 1 : 0, Date.now(), id]);
    return { ...row, enabled };
  }

  async deleteMonitorSource(id: string): Promise<void> {
    await this.db.raw.run(`DELETE FROM music_monitor_seen WHERE source_id = ?`, [id]);
    await this.db.raw.run(`DELETE FROM music_monitor_sources WHERE id = ?`, [id]);
  }

  async runMonitor(opts: { manual?: boolean } = {}): Promise<{ checked: number; queued: number; skipped: boolean }> {
    const settings = await this.monitorSettings();
    if (!opts.manual) {
      if (!settings.enabled) return { checked: 0, queued: 0, skipped: true };
      if (settings.nextRun && settings.nextRun > Date.now()) return { checked: 0, queued: 0, skipped: true };
    }
    const sources = await this.db.raw.all<Row>(`SELECT * FROM music_monitor_sources WHERE enabled = 1 ORDER BY created_at ASC`);
    let queued = 0;
    let checked = 0;
    let lastError = "";
    for (const source of sources) {
      checked++;
      try {
        const preview = await this.linkPreview(String(source.url));
        for (const track of preview.tracks.slice(0, 50)) {
          const trackKey = `${normalizeArtistName(track.artist)}|${normalizeMatchName(track.title)}`;
          const seen = await this.db.raw.get<{ track_key: string }>(
            `SELECT track_key FROM music_monitor_seen WHERE source_id = ? AND track_key = ?`,
            [source.id, trackKey],
          );
          if (seen) continue;
          await this.db.raw.run(`INSERT INTO music_monitor_seen (source_id, track_key, first_seen) VALUES (?, ?, ?)`, [source.id, trackKey, Date.now()]);
          if (queued >= 20) continue;
          if (await this.isInLibrary(track.artist, track.title)) continue;
          await this.startAcquisition({
            dedupKey: `monitor:${source.id}:${trackKey}`,
            sourceUrl: preview.sourceUrl,
            sourceKind: "monitor",
            title: `${preview.title} — ${track.title}`,
            tracks: [this.previewTrackToInput(track)],
            reviewed: true,
          });
          queued++;
        }
        await this.db.raw.run(`UPDATE music_monitor_sources SET last_checked = ?, last_error = '', updated_at = ? WHERE id = ?`, [Date.now(), Date.now(), source.id]);
      } catch (err) {
        lastError = err instanceof Error ? err.message : String(err);
        await this.db.raw.run(`UPDATE music_monitor_sources SET last_checked = ?, last_error = ?, updated_at = ? WHERE id = ?`, [Date.now(), lastError.slice(0, 400), Date.now(), source.id]);
      }
    }
    const intervalHours = settings.intervalHours || 24;
    await this.db.raw.run(`UPDATE music_monitor_settings SET last_run = ?, next_run = ?, last_error = ?, updated_at = ? WHERE id = 1`, [
      Date.now(),
      opts.manual && !settings.enabled ? 0 : Date.now() + intervalHours * 3600_000,
      lastError.slice(0, 400),
      Date.now(),
    ]);
    return { checked, queued, skipped: false };
  }

  // ── Wanted schedule ──────────────────────────────────────────────────────

  async runWanted(opts: { manual?: boolean } = {}): Promise<{ skipped: boolean; queued: number; wanted: number; mode: string }> {
    const prefs = await this.deps.settings.load();
    const music = prefs.music;
    if (!opts.manual && !music.scheduleEnabled) return { skipped: true, queued: 0, wanted: 0, mode: music.scheduleMode };
    const wanted = await this.deps.wantedAlbums(1, 200);
    if (music.scheduleMode !== "download") {
      return { skipped: false, queued: 0, wanted: wanted.total, mode: "search" };
    }
    let queued = 0;
    for (const album of wanted.items.slice(0, 25)) {
      try {
        await this.startAlbumAcquisition(String(album.id), { format: music.downloadProfile, audioSource: "", reviewed: true });
        queued++;
      } catch (err) {
        this.deps.logger?.warn({ err, albumId: album.id }, "music wanted download could not queue album");
      }
    }
    return { skipped: false, queued, wanted: wanted.total, mode: "download" };
  }
}
