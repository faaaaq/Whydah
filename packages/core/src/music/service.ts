import { execFile } from "node:child_process";
import { lstat } from "node:fs/promises";
import { extname } from "node:path";
import { promisify } from "node:util";
import type { Db } from "../db/index.js";
import { WhydahError } from "../lib/errors.js";
import type { EventBus } from "../lib/events.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import type { SecretBox } from "../lib/crypto.js";
import type { SettingsStore } from "../lib/settings.js";
import { computeFingerprint, lookupAcoustId } from "./acoustid.js";
import { MusicAcquisitionService } from "./acquisition/service.js";
import { MusicConversionService } from "./conversion.js";
import { MusicPlaylistService } from "./playlists.js";
import { MusicProfileStore } from "./profiles.js";
import { MusicStreamCache } from "./stream-cache.js";
import { MusicStreamingService } from "./streaming.js";
import { MusicArtistDiscovery } from "./top-tracks.js";
import { MusicArtworkService } from "./artwork.js";
import { MusicCatalog, mapAlbum, mapArtist, mapTrack } from "./catalog.js";
import { MusicDiscographyService } from "./discography.js";
import { rowToScanFile, MusicMatcher, type MatchOutcome } from "./matcher.js";
import { MusicBrainzClient, MusicBrainzError, normalizeMusicBrainzBaseUrl } from "./musicbrainz.js";
import { MusicOrganizer, type EditPlan } from "./organize.js";
import { MusicLibrary } from "./library.js";
import type { MusicFile } from "./types.js";
import { MusicScanner, resolveInsideRoot } from "./scanner.js";
import type { ScanFileRow, ScanRow, TagDocument, TagWriteFields } from "./types.js";

const execFileAsync = promisify(execFile);

type Row = Record<string, unknown>;

export interface MusicServiceDeps {
  db: Db;
  logger: Logger;
  secrets: SecretBox;
  settings: SettingsStore;
  configDir: string;
  storageDir?: string;
  ffmpegPath?: string;
  ffprobePath?: string;
  fpcalcPath?: string;
  ytdlpPath?: string;
  events?: EventBus;
}

const AUDIO_MIME: Record<string, string> = {
  ".flac": "audio/flac",
  ".mp3": "audio/mpeg",
  ".m4a": "audio/mp4",
  ".mp4": "audio/mp4",
  ".aac": "audio/aac",
  ".ogg": "audio/ogg",
  ".oga": "audio/ogg",
  ".opus": "audio/ogg",
  ".wav": "audio/wav",
  ".aif": "audio/aiff",
  ".aiff": "audio/aiff",
  ".wma": "audio/x-ms-wma",
  ".alac": "audio/mp4",
};

export function audioContentType(path: string): string {
  return AUDIO_MIME[extname(path).toLowerCase()] ?? "application/octet-stream";
}

function parseJson<T>(value: unknown, fallback: T): T {
  if (value === null || value === undefined || value === "") return fallback;
  if (typeof value === "object") return value as T;
  try {
    return JSON.parse(String(value)) as T;
  } catch {
    return fallback;
  }
}

export function mapScanRow(row: Row): ScanRow {
  return {
    id: String(row.id),
    roots: parseJson<string[]>(row.roots, []),
    state: String(row.state ?? "scanning") as ScanRow["state"],
    fullScan: row.full_scan === 1 || row.full_scan === true || row.full_scan === "1",
    phase: String(row.phase ?? "queued"),
    progressTotal: Number(row.progress_total ?? 0),
    progressDone: Number(row.progress_done ?? 0),
    currentPath: String(row.current_path ?? ""),
    message: String(row.message ?? ""),
    fileCount: Number(row.file_count ?? 0),
    matchedCount: Number(row.matched_count ?? 0),
    unresolvedCount: Number(row.unresolved_count ?? 0),
    registeredCount: Number(row.registered_count ?? 0),
    skippedCount: Number(row.skipped_count ?? 0),
    request: String(row.request ?? ""),
    requestedAt: row.requested_at === null || row.requested_at === undefined ? null : Number(row.requested_at),
    workOwner: String(row.work_owner ?? ""),
    workUntil: row.work_until === null || row.work_until === undefined ? null : Number(row.work_until),
    error: String(row.error ?? ""),
    createdAt: Number(row.created_at ?? 0),
    updatedAt: Number(row.updated_at ?? 0),
  };
}

export class MusicService {
  readonly scanner: MusicScanner;
  readonly catalog: MusicCatalog;
  readonly brainz: MusicBrainzClient;
  readonly library: MusicLibrary;
  readonly matcher: MusicMatcher;
  readonly organizer: MusicOrganizer;
  readonly artwork: MusicArtworkService;
  readonly acquisition: MusicAcquisitionService;
  readonly profiles: MusicProfileStore;
  readonly streamCache: MusicStreamCache;
  readonly streaming: MusicStreamingService;
  readonly conversions: MusicConversionService;
  readonly playlists: MusicPlaylistService;
  readonly artistDiscovery: MusicArtistDiscovery;
  readonly discography: MusicDiscographyService;

  constructor(private readonly deps: MusicServiceDeps) {
    this.scanner = new MusicScanner({ logger: deps.logger, ffprobePath: deps.ffprobePath });
    this.catalog = new MusicCatalog({ db: deps.db, logger: deps.logger });
    this.brainz = new MusicBrainzClient({ db: deps.db, logger: deps.logger });
    this.library = new MusicLibrary({ db: deps.db, logger: deps.logger });
    this.matcher = new MusicMatcher({ db: deps.db, catalog: this.catalog, brainz: this.brainz, logger: deps.logger });
    this.organizer = new MusicOrganizer({
      db: deps.db,
      library: this.library,
      logger: deps.logger,
      ffmpegPath: deps.ffmpegPath,
      ffprobePath: deps.ffprobePath,
    });
    this.artwork = new MusicArtworkService({
      db: deps.db,
      configDir: deps.configDir,
      logger: deps.logger,
      ffmpegPath: deps.ffmpegPath,
    });
    this.profiles = new MusicProfileStore({ db: deps.db });
    this.streamCache = new MusicStreamCache({
      db: deps.db,
      logger: deps.logger,
      storageDir: deps.storageDir ?? process.env.WHYDAH_STORAGE_DIR ?? "/storage",
      ffmpegPath: deps.ffmpegPath,
    });
    this.streaming = new MusicStreamingService({
      logger: deps.logger,
      cache: this.streamCache,
      ffmpegPath: deps.ffmpegPath,
    });
    this.acquisition = new MusicAcquisitionService({
      db: deps.db,
      logger: deps.logger,
      secrets: deps.secrets,
      settings: deps.settings,
      catalog: this.catalog,
      library: this.library,
      brainz: this.brainz,
      storageDir: deps.storageDir ?? process.env.WHYDAH_STORAGE_DIR ?? "/storage",
      ffmpegPath: deps.ffmpegPath,
      ffprobePath: deps.ffprobePath,
      ytdlpPath: deps.ytdlpPath,
      getIntegration: (kind) => this.getIntegration(kind),
      saveIntegration: (kind, value) => this.saveIntegration(kind, value),
      deleteIntegration: (kind) => this.deleteIntegration(kind),
      ensureMusicRoots: () => this.ensureMusicRoots(),
      wantedAlbums: (page, limit) => this.wantedAlbums(page, limit),
      profileForImport: async (format, albumId) => {
        const prefs = await deps.settings.load();
        let albumOverride: string | null = null;
        if (albumId) {
          const row = await deps.db.raw.get<{ download_profile: string | null }>(`SELECT download_profile FROM music_albums WHERE id = ?`, [albumId]);
          albumOverride = row?.download_profile ?? null;
        }
        const legacy: Record<string, string> = { mp3: "mp3-maximum", flac: "lossless-archive", m4a: "aac-high", opus: "opus-maximum", source: "original" };
        const explicit = format ? legacy[format] ?? format : "";
        return this.profiles.resolve(explicit || albumOverride || undefined, prefs.music.downloadProfile);
      },
      convertForImport: async (sourcePath, destPath, profile) => {
        await this.streaming.convertToFile(sourcePath, destPath, profile as never);
      },
    });
    this.conversions = new MusicConversionService({
      db: deps.db,
      logger: deps.logger,
      library: this.library,
      profiles: this.profiles,
      streaming: this.streaming,
      settings: deps.settings,
      ffprobePath: deps.ffprobePath,
      ffmpegPath: deps.ffmpegPath,
    });
    this.playlists = new MusicPlaylistService({ db: deps.db });
    this.artistDiscovery = new MusicArtistDiscovery({
      db: deps.db,
      logger: deps.logger,
      searchTidalTracks: process.env.WHYDAH_TIDAL_PROVIDER ? undefined : (query, limit) => this.acquisition.tidalSearchTrackDetails(query, limit),
    });
    this.discography = new MusicDiscographyService({
      db: deps.db,
      catalog: this.catalog,
      brainz: this.brainz,
      logger: deps.logger,
      tidal: process.env.WHYDAH_TIDAL_PROVIDER
        ? null
        : {
            status: async () => {
              const status = await this.acquisition.tidalStatus();
              const connected = !!status.tokenPresent && status.verificationState !== "failed";
              return { connected, message: status.detail || (connected ? "TIDAL connected." : "TIDAL is not connected.") };
            },
            searchArtists: (name) => this.acquisition.tidalSearchArtists(name),
            artistAlbums: (artistId) => this.acquisition.tidalArtistAlbums(artistId),
            album: (albumId) => this.acquisition.tidalAlbum(albumId),
          },
    });
  }

  private get db(): Db {
    return this.deps.db;
  }

  get configDir(): string {
    return this.deps.configDir;
  }

  /** Applies saved provider configuration at startup. */
  async init(): Promise<void> {
    await this.streamCache.prune().catch(() => undefined);
    try {
      const saved = await this.getIntegration<string>("musicbrainz");
      if (saved) {
        try {
          this.brainz.setBase(typeof saved === "string" ? saved : (saved as { baseUrl?: string }).baseUrl);
        } catch {
          this.brainz.setBase(null);
        }
      } else {
        this.brainz.setBase(null);
      }
    } catch (err) {
      this.deps.logger.warn({ err }, "could not load musicbrainz base URL");
    }
  }

  // ── Integrations ─────────────────────────────────────────────────────────

  async getIntegration<T>(kind: string): Promise<T | null> {
    const row = await this.db.raw.get<{ settings_enc: string | null }>(
      `SELECT settings_enc FROM music_integrations WHERE kind = ?`,
      [kind],
    );
    if (!row?.settings_enc) return null;
    try {
      return this.deps.secrets.decryptJson<T>(row.settings_enc);
    } catch {
      return null;
    }
  }

  async saveIntegration(kind: string, value: unknown): Promise<void> {
    const enc = this.deps.secrets.encryptJson(value);
    await this.db.raw.run(
      `INSERT INTO music_integrations (kind, settings_enc, updated_at) VALUES (?, ?, ?)
       ON CONFLICT(kind) DO UPDATE SET settings_enc = excluded.settings_enc, updated_at = excluded.updated_at`,
      [kind, enc, Date.now()],
    );
  }

  async deleteIntegration(kind: string): Promise<void> {
    await this.db.raw.run(`DELETE FROM music_integrations WHERE kind = ?`, [kind]);
  }

  async ensureMusicRoots(): Promise<Array<{ id: string; path: string }>> {
    const rows = await this.db.raw.all<{ id: string; path: string }>(
      `SELECT id, path FROM root_folders WHERE category = 'music' ORDER BY path ASC`,
    );
    if (rows.length > 0) return rows;
    const base = this.deps.storageDir ?? process.env.WHYDAH_STORAGE_DIR ?? "/storage";
    const { join } = await import("node:path");
    const path = join(base, "Music");
    const id = ulid();
    await this.db.raw.run(
      `INSERT INTO root_folders (id, path, category, naming_preset) VALUES (?, ?, 'music', 'music')`,
      [id, path],
    );
    return [{ id, path }];
  }

  // ── Preferences ──────────────────────────────────────────────────────────

  async preferences() {
    const current = await this.deps.settings.load();
    return current.music;
  }

  async updatePreferences(patch: Record<string, unknown>) {
    const updated = await this.deps.settings.update({ music: patch });
    return updated.music;
  }

  // ── AcoustID / MusicBrainz status ────────────────────────────────────────

  async fpcalcAvailable(): Promise<boolean> {
    try {
      await execFileAsync(this.deps.fpcalcPath ?? process.env.WHYDAH_FPCALC_PATH ?? "fpcalc", ["-version"], {
        timeout: 5_000,
        windowsHide: true,
      });
      return true;
    } catch {
      return false;
    }
  }

  async acoustidStatus(): Promise<{ configured: boolean; updatedAt: number; fingerprintAvailable: boolean; message: string }> {
    const saved = await this.getIntegration<{ apiKey?: string }>("acoustid");
    const configured = !!saved?.apiKey;
    const available = await this.fpcalcAvailable();
    return {
      configured,
      updatedAt: configured ? Number((saved as { updatedAt?: number }).updatedAt ?? 0) : 0,
      fingerprintAvailable: available,
      message: configured
        ? available
          ? "AcoustID and fpcalc are ready."
          : "The AcoustID key is saved, but fpcalc (Chromaprint) is not installed on the server."
        : "Save an AcoustID application key to enable audio fingerprint matching.",
    };
  }

  async saveAcoustidKey(apiKey: string): Promise<void> {
    const trimmed = apiKey.trim();
    if (!trimmed || trimmed.length > 200 || /[\r\n]/.test(trimmed)) {
      throw new WhydahError("music_acoustid_invalid", "Enter a valid AcoustID application key.", { status: 400 });
    }
    await this.saveIntegration("acoustid", { apiKey: trimmed, updatedAt: Date.now() });
  }

  async clearAcoustidKey(): Promise<void> {
    await this.deleteIntegration("acoustid");
  }

  async musicbrainzStatus() {
    const status = await this.brainz.status();
    return status;
  }

  async saveMusicbrainzBase(raw: string): Promise<void> {
    let normalized: string;
    try {
      normalized = normalizeMusicBrainzBaseUrl(raw);
    } catch (err) {
      throw new WhydahError("musicbrainz_invalid_url", err instanceof Error ? err.message : String(err), { status: 400 });
    }
    await this.saveIntegration("musicbrainz", normalized);
    this.brainz.setBase(normalized);
  }

  async resetMusicbrainzBase(): Promise<void> {
    await this.deleteIntegration("musicbrainz");
    this.brainz.setBase(null);
  }

  // ── Artist aliases & metadata refresh ────────────────────────────────────

  async listAliases(): Promise<{ items: Array<{ id: string; groupKey: string; name: string; normalized: string }>; total: number }> {
    const rows = await this.db.raw.all<Row>(`SELECT * FROM music_artist_aliases ORDER BY group_key ASC, name ASC`);
    return {
      items: rows.map((row) => ({
        id: String(row.id),
        groupKey: String(row.group_key),
        name: String(row.name),
        normalized: String(row.normalized),
      })),
      total: rows.length,
    };
  }

  async addAlias(groupKey: string, name: string): Promise<{ id: string; groupKey: string; name: string; normalized: string }> {
    const { normalizeMatchName } = await import("./normalize.js");
    const group = groupKey.trim().toLowerCase();
    const display = name.trim();
    if (!group || group.length > 100 || !display || display.length > 200) {
      throw new WhydahError("music_alias_invalid", "Enter an alias group and artist name.", { status: 400 });
    }
    const normalized = normalizeMatchName(display);
    if (!normalized) throw new WhydahError("music_alias_invalid", "That alias has no comparable name.", { status: 400 });
    const existing = await this.db.raw.get<Row>(`SELECT * FROM music_artist_aliases WHERE normalized = ?`, [normalized]);
    if (existing) {
      throw new WhydahError("music_alias_exists", `"${display}" is already in the alias group "${String(existing.group_key)}".`, { status: 409 });
    }
    const id = ulid();
    await this.db.raw.run(`INSERT INTO music_artist_aliases (id, group_key, name, normalized, created_at) VALUES (?, ?, ?, ?, ?)`, [
      id,
      group,
      display,
      normalized,
      Date.now(),
    ]);
    return { id, groupKey: group, name: display, normalized };
  }

  async deleteAlias(id: string): Promise<{ deleted: boolean }> {
    const existing = await this.db.raw.get<{ id: string }>(`SELECT id FROM music_artist_aliases WHERE id = ?`, [id]);
    if (!existing) return { deleted: false };
    await this.db.raw.run(`DELETE FROM music_artist_aliases WHERE id = ?`, [id]);
    return { deleted: true };
  }

  /** Refreshes an artist and its catalog albums from MusicBrainz, matching local identities when possible. */
  async refreshArtistMetadata(artistId: string): Promise<{ updated: boolean; albumsUpdated: number; message: string }> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_artists WHERE id = ?`, [artistId]);
    if (!row) throw new WhydahError("music_artist_not_found", "Artist not found", { status: 404 });
    const mbid = String(row.musicbrainz_id ?? "");
    if (!/^[0-9a-f-]{36}$/i.test(mbid)) {
      try {
        const matched = await this.matcher.matchLocalArtist(artistId);
        return { updated: matched.matched, albumsUpdated: matched.albumsLinked, message: matched.message };
      } catch (err) {
        if (err instanceof MusicBrainzError) return { updated: false, albumsUpdated: 0, message: err.message };
        throw err;
      }
    }
    try {
      const mb = await this.brainz.getArtist(mbid);
      if (!mb) throw new WhydahError("music_artist_not_found", "MusicBrainz does not know this artist.", { status: 404 });
      await this.db.raw.run(
        `UPDATE music_artists SET name = ?, sort_name = ?, disambiguation = ?, country = ?, artist_type = ?, overview = ?, updated_at = ? WHERE id = ?`,
        [mb.name, mb.sortName || mb.name, mb.disambiguation, mb.country, mb.type, mb.overview, Date.now(), artistId],
      );
      const releases = await this.brainz.getArtistReleaseGroups(mbid);
      const byId = new Map(releases.map((release) => [release.musicbrainzId, release]));
      const albums = await this.db.raw.all<Row>(`SELECT * FROM music_albums WHERE artist_id = ?`, [artistId]);
      let albumsUpdated = 0;
      for (const album of albums) {
        const release = byId.get(String(album.musicbrainz_id ?? ""));
        if (!release) continue;
        await this.db.raw.run(
          `UPDATE music_albums SET title = ?, primary_type = ?, secondary_types = ?, year = ?, release_date = ?, cover_url = COALESCE(NULLIF(cover_url, ''), ?), updated_at = ? WHERE id = ?`,
          [release.title, release.primaryType, release.secondaryTypes, release.year, release.releaseDate, release.coverUrl, Date.now(), album.id],
        );
        albumsUpdated++;
      }
      return { updated: true, albumsUpdated, message: `Refreshed ${mb.name} and ${albumsUpdated} catalog album(s).` };
    } catch (err) {
      if (err instanceof MusicBrainzError) return { updated: false, albumsUpdated: 0, message: err.message };
      throw err;
    }
  }

  /** Resolves every tag-derived local artist to MusicBrainz where an unambiguous match exists. */
  async matchLocalArtists(onProgress?: (done: number) => Promise<void> | void): Promise<{ checked: number; matched: number; albumsLinked: number; remaining: number; warnings: string[]; message: string }> {
    const rows = await this.db.raw.all<{ id: string }>(`SELECT id FROM music_artists WHERE musicbrainz_id LIKE 'local-artist:%' ORDER BY lower(name) ASC, id ASC`);
    let checked = 0;
    let matched = 0;
    let albumsLinked = 0;
    const warnings: string[] = [];
    for (const row of rows) {
      try {
        const result = await this.matcher.matchLocalArtist(String(row.id));
        if (result.matched) {
          matched++;
          albumsLinked += result.albumsLinked;
        }
      } catch (err) {
        const code = (err as { code?: string } | null)?.code ?? "";
        if (code === "music_rate_limited" || code === "musicbrainz_unavailable") {
          warnings.push(err instanceof Error ? err.message : String(err));
          break;
        }
        this.deps.logger.warn({ err, artistId: row.id }, "local artist MusicBrainz matching failed");
      }
      checked++;
      if (checked % 5 === 0) await onProgress?.(checked);
    }
    const remaining = Math.max(0, rows.length - checked);
    const message = warnings.length
      ? `Matched ${matched} of ${checked} checked local artists; ${remaining} remaining. ${warnings[0]}`
      : `Matched ${matched} of ${rows.length} local artist${rows.length === 1 ? "" : "s"} to MusicBrainz; linked ${albumsLinked} catalog album${albumsLinked === 1 ? "" : "s"}.`;
    return { checked, matched, albumsLinked, remaining, warnings, message };
  }

  /** Refreshes one album's metadata and canonical track list from MusicBrainz. */
  async refreshAlbumMetadata(albumId: string): Promise<{ updated: boolean; tracksLoaded: number; message: string }> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_albums WHERE id = ?`, [albumId]);
    if (!row) throw new WhydahError("music_album_not_found", "Album not found", { status: 404 });
    const mbid = String(row.musicbrainz_id ?? "");
    if (!/^[0-9a-f-]{36}$/i.test(mbid)) {
      return { updated: false, tracksLoaded: 0, message: "This album has a local tag-derived identity, not a MusicBrainz ID." };
    }
    const detail = await this.brainz.getReleaseGroup(mbid);
    if (!detail) throw new WhydahError("music_album_not_found", "MusicBrainz does not know this release group.", { status: 404 });
    await this.db.raw.run(
      `UPDATE music_albums SET title = ?, primary_type = ?, secondary_types = ?, year = ?, release_date = ?, cover_url = COALESCE(NULLIF(cover_url, ''), ?), updated_at = ? WHERE id = ?`,
      [detail.album.title, detail.album.primaryType, detail.album.secondaryTypes, detail.album.year, detail.album.releaseDate, detail.album.coverUrl, Date.now(), albumId],
    );
    const tracks = await this.brainz.getReleaseGroupTracks(mbid);
    let tracksLoaded = 0;
    if (tracks.length > 0) {
      await this.catalog.replaceTracks(albumId, tracks);
      tracksLoaded = tracks.length;
    }
    return { updated: true, tracksLoaded, message: `Refreshed ${detail.album.title}${tracksLoaded ? ` and loaded ${tracksLoaded} tracks` : ""}.` };
  }

  // ── Catalog wrappers ─────────────────────────────────────────────────────

  async searchArtists(query: string, page = 1) {
    return this.brainz.searchArtists(query, page, 25);
  }

  async addArtistFromMusicBrainz(mbid: string, opts: { monitored?: boolean } = {}) {
    const mb = await this.brainz.getArtist(mbid);
    if (!mb) throw new WhydahError("music_artist_not_found", "MusicBrainz does not know that artist.", { status: 404 });
    return this.catalog.addArtistFromMusicBrainz(mb, opts);
  }

  /** Loads an album and its tracks from MusicBrainz into the catalog. */
  async loadAlbumFromMusicBrainz(artistId: string, releaseGroupId: string, opts: { monitored?: boolean } = {}) {
    const artist = await this.db.raw.get<Row>(`SELECT * FROM music_artists WHERE id = ?`, [artistId]);
    if (!artist) throw new WhydahError("music_artist_not_found", "Artist not found", { status: 404 });
    const result = await this.brainz.getReleaseGroup(releaseGroupId);
    if (!result) throw new WhydahError("music_album_not_found", "MusicBrainz does not know that release group.", { status: 404 });
    const tracks = await this.brainz.getReleaseGroupTracks(releaseGroupId);
    const mappedArtist = {
      id: String(artist.id),
      musicbrainzId: String(artist.musicbrainz_id ?? ""),
      name: String(artist.name ?? ""),
      sortName: String(artist.sort_name ?? ""),
      disambiguation: String(artist.disambiguation ?? ""),
      country: String(artist.country ?? ""),
      artistType: String(artist.artist_type ?? ""),
      overview: String(artist.overview ?? ""),
      imageUrl: String(artist.image_url ?? ""),
      monitored: true,
      status: "missing" as const,
      createdAt: 0,
      updatedAt: 0,
    };
    return this.catalog.addAlbumFromMusicBrainz(mappedArtist, result.album, tracks, opts);
  }

  /** Returns the artist discography, merging MusicBrainz release groups with TIDAL albums when connected. */
  async artistDiscography(artistId: string, force = false) {
    return this.discography.list(artistId, force);
  }

  /** Adds a TIDAL album and its tracks to the catalog for an existing artist. */
  async addAlbumFromTidal(artistId: string, tidalId: string, opts: { monitored?: boolean } = {}) {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_artists WHERE id = ?`, [artistId]);
    if (!row) throw new WhydahError("music_artist_not_found", "Artist not found", { status: 404 });
    let detail;
    try {
      detail = await this.acquisition.tidalAlbum(tidalId);
    } catch (err) {
      throw new WhydahError("music_tidal_error", err instanceof Error ? err.message : String(err), { status: 502 });
    }
    return this.catalog.addAlbumFromTidal(mapArtist(row), detail.album, detail.tracks, opts);
  }

  // ── Scan workflow ────────────────────────────────────────────────────────

  async startScan(input: { roots?: string[]; full?: boolean }): Promise<ScanRow> {
    const configured = await this.ensureMusicRoots();
    let roots: string[];
    if (input.roots?.length) {
      const byPath = new Map(configured.map((root) => [root.path, root]));
      const byId = new Map(configured.map((root) => [root.id, root]));
      roots = [];
      for (const requested of input.roots) {
        const hit = byPath.get(requested) ?? byId.get(requested);
        if (!hit) {
          throw new WhydahError("music_root_invalid", `Not a configured music root: ${requested}`, { status: 400 });
        }
        if (!roots.includes(hit.path)) roots.push(hit.path);
      }
    } else {
      roots = configured.map((root) => root.path);
    }
    if (roots.length === 0) throw new WhydahError("music_root_invalid", "No music roots are configured.", { status: 400 });
    const id = ulid();
    const now = Date.now();
    await this.db.raw.run(
      `INSERT INTO music_scans (id, roots, state, full_scan, phase, message, request, requested_at, created_at, updated_at)
       VALUES (?, ?, 'scanning', ?, 'scanning', '', '', ?, ?, ?)`,
      [id, JSON.stringify(roots), input.full ? 1 : 0, now, now, now],
    );
    return mapScanRow((await this.db.raw.get<Row>(`SELECT * FROM music_scans WHERE id = ?`, [id]))!);
  }

  async listScans(page = 1, limit = 20): Promise<{ items: ScanRow[]; total: number }> {
    const capped = Math.min(Math.max(limit, 1), 100);
    const offset = Math.max(page - 1, 0) * capped;
    const total = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_scans`);
    const rows = await this.db.raw.all<Row>(`SELECT * FROM music_scans ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, [capped, offset]);
    return { items: rows.map(mapScanRow), total: total?.n ?? 0 };
  }

  async getScan(id: string, opts: { page?: number; state?: string; limit?: number } = {}): Promise<{ scan: ScanRow; files: ScanFileRow[]; total: number } | null> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_scans WHERE id = ?`, [id]);
    if (!row) return null;
    const limit = Math.min(Math.max(opts.limit ?? 100, 1), 500);
    const page = Math.max(opts.page ?? 1, 1);
    const clauses = [`scan_id = ?`];
    const params: unknown[] = [id];
    if (opts.state && ["matched", "unresolved", "registered", "skipped"].includes(opts.state)) {
      clauses.push(`state = ?`);
      params.push(opts.state);
    }
    const where = clauses.join(" AND ");
    const total = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_scan_files WHERE ${where}`, params);
    const files = await this.db.raw.all<Row>(
      `SELECT * FROM music_scan_files WHERE ${where} ORDER BY relative_path ASC LIMIT ? OFFSET ?`,
      [...params, limit, (page - 1) * limit],
    );
    return { scan: mapScanRow(row), files: files.map(rowToScanFile), total: total?.n ?? 0 };
  }

  async cancelScan(id: string): Promise<ScanRow | null> {
    await this.db.raw.run(
      `UPDATE music_scans SET state = 'cancelled', phase = 'cancelled', message = 'Scan cancelled.', work_owner = '', work_until = NULL, updated_at = ? WHERE id = ? AND state NOT IN ('completed','failed','cancelled')`,
      [Date.now(), id],
    );
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_scans WHERE id = ?`, [id]);
    return row ? mapScanRow(row) : null;
  }

  async skipScanFile(scanId: string, fileId: string): Promise<void> {
    await this.db.raw.run(
      `UPDATE music_scan_files SET state = 'skipped', updated_at = ? WHERE scan_id = ? AND id = ?`,
      [Date.now(), scanId, fileId],
    );
  }

  /**
   * Walks roots, observes files (ffprobe + SHA-256), applies the skip policy
   * and attempts tag-first local matching. Never moves, edits or registers.
   */
  async runScanWalk(scanId: string): Promise<void> {
    const scanQ = await this.db.raw.get<Row>(`SELECT * FROM music_scans WHERE id = ?`, [scanId]);
    if (!scanQ) return;
    const scan = mapScanRow(scanQ);
    const started = Date.now();
    const workOwner = `scan-${scanId}-${started}`;
    await this.db.raw.run(
      `UPDATE music_scans SET phase = 'scanning', work_owner = ?, work_until = ?, updated_at = ? WHERE id = ?`,
      [workOwner, started + 300_000, started, scanId],
    );
    try {
      let entries = await this.scanner.walk(scan.roots);
      await this.db.raw.run(`UPDATE music_scans SET progress_total = ?, message = ?, updated_at = ? WHERE id = ?`, [
        entries.length,
        `Scanning ${entries.length} audio files.`,
        Date.now(),
        scanId,
      ]);
      const previousScan = await this.db.raw.get<{ id: string }>(
        `SELECT id FROM music_scans WHERE id != ? AND created_at <= ? ORDER BY created_at DESC LIMIT 1`,
        [scanId, started],
      );
      let done = 0;
      let matched = 0;
      let unresolved = 0;
      let skipped = 0;
      for (const entry of entries) {
        if (Date.now() > started + 25 * 60_000) break;
        const current = await this.db.raw.get<{ state: string }>(`SELECT state FROM music_scans WHERE id = ?`, [scanId]);
        if (current?.state === "cancelled") return;

        const existingFile = await this.db.raw.get<Row>(
          `SELECT * FROM music_files WHERE root = ? AND relative_path = ?`,
          [entry.root, entry.relativePath],
        );
        if (!scan.fullScan && existingFile && Number(existingFile.size_bytes) === entry.sizeBytes && Number(existingFile.duration_ms) >= 0) {
          // Compare stored modified time via tag observation cache when available.
          const observedTags = parseJson<Partial<TagDocument>>(existingFile.tag_json, {});
          const savedModified = Number((observedTags as { _mtime?: number } | null) ? (observedTags as { _mtime?: number })._mtime ?? NaN : NaN);
          if (Number.isFinite(savedModified) && savedModified === entry.modifiedAt) {
            await this.insertScanFile(scanId, entry, null, null, "skipped", "", "skipped");
            skipped++;
            done++;
            continue;
          }
        }
        let observed;
        try {
          observed = await this.scanner.observe(entry);
        } catch (err) {
          const message = err instanceof Error ? err.message : String(err);
          await this.insertScanFile(scanId, entry, null, null, "unresolved", message.slice(0, 500), "");
          unresolved++;
          done++;
          continue;
        }
        const tags = observed.tags;
        const scanFileRow = await this.insertScanFile(scanId, entry, observed.sha256, tags, "unresolved", "", "");
        const scanFile = rowToScanFile(scanFileRow);
        let matchedResult: { artistId: string; albumId: string; trackId: string } | null = null;
        try {
          matchedResult = await this.matcher.matchLocally(scanFile);
        } catch (err) {
          this.deps.logger.warn({ err, path: entry.relativePath }, "music local matching failed");
        }
        if (matchedResult) {
          await this.db.raw.run(
            `UPDATE music_scan_files SET artist_id = ?, album_id = ?, track_id = ?, state = 'matched', error = '', updated_at = ? WHERE id = ?`,
            [matchedResult.artistId, matchedResult.albumId, matchedResult.trackId, Date.now(), scanFile.id],
          );
          matched++;
        } else {
          unresolved++;
          await this.db.raw.run(
            `UPDATE music_scan_files SET error = ?, updated_at = ? WHERE id = ?`,
            ["No saved catalog album or complete tags match this file.", Date.now(), scanFile.id],
          );
        }
        done++;
        if (done % 10 === 0 || done === entries.length) {
          await this.db.raw.run(
            `UPDATE music_scans SET progress_done = ?, current_path = ?, file_count = ?, matched_count = ?, unresolved_count = ?, skipped_count = ?, updated_at = ?, work_until = ? WHERE id = ?`,
            [done, entry.relativePath, done, matched, unresolved, skipped, Date.now(), Date.now() + 300_000, scanId],
          );
        }
      }
      void previousScan;
      await this.db.raw.run(
        `UPDATE music_scans SET state = 'review', phase = 'ready', progress_done = ?, file_count = ?, matched_count = ?, unresolved_count = ?, skipped_count = ?,
           message = ?, work_owner = '', work_until = NULL, updated_at = ? WHERE id = ?`,
        [
          done,
          done,
          matched,
          unresolved,
          skipped,
          `${done} files scanned: ${matched} matched, ${unresolved} unresolved, ${skipped} skipped.`,
          Date.now(),
          scanId,
        ],
      );
    } catch (err) {
      const message = err instanceof Error ? err.message : String(err);
      await this.db.raw.run(
        `UPDATE music_scans SET state = 'failed', phase = 'failed', error = ?, message = ?, work_owner = '', work_until = NULL, updated_at = ? WHERE id = ?`,
        [message.slice(0, 500), "The scan did not finish.", Date.now(), scanId],
      );
      throw err;
    }
  }

  private async insertScanFile(
    scanId: string,
    entry: { root: string; relativePath: string; sizeBytes: number; modifiedAt: number },
    sha256: string | null,
    tags: TagDocument | null,
    state: "unresolved" | "skipped",
    error: string,
    _tagNote: string,
  ): Promise<Row> {
    const existing = await this.db.raw.get<Row>(`SELECT * FROM music_scan_files WHERE scan_id = ? AND root = ? AND relative_path = ?`, [scanId, entry.root, entry.relativePath]);
    if (existing) return existing;
    const id = ulid();
    const now = Date.now();
    const doc = tags ? { ...tags, _mtime: entry.modifiedAt } : null;
    await this.db.raw.run(
      `INSERT INTO music_scan_files (id, scan_id, root, relative_path, size_bytes, modified_at, sha256, format, duration_ms, bitrate, sample_rate, channels,
         tag_artist, tag_album_artist, tag_album, tag_title, tag_track, tag_disc, tag_year,
         tag_musicbrainz_artist, tag_musicbrainz_album, tag_musicbrainz_release_group, tag_musicbrainz_track, tag_musicbrainz_recording,
         tag_json, state, error, created_at, updated_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      [
        id, scanId, entry.root, entry.relativePath, entry.sizeBytes, entry.modifiedAt,
        sha256 ?? "", tags?.format ?? "", tags?.durationMs ?? 0, tags?.bitrate ?? 0, tags?.sampleRate ?? 0, tags?.channels ?? 0,
        tags?.artist ?? "", tags?.albumArtist ?? "", tags?.album ?? "", tags?.title ?? "", tags?.track ?? null, tags?.disc ?? null, tags?.year ?? null,
        tags?.musicbrainzArtistId ?? "", tags?.musicbrainzAlbumId ?? "", tags?.musicbrainzReleaseGroupId ?? "", tags?.musicbrainzTrackId ?? "", tags?.musicbrainzRecordingId ?? "",
        JSON.stringify(doc ?? {}), state, error, now, now,
      ],
    );
    return (await this.db.raw.get<Row>(`SELECT * FROM music_scan_files WHERE id = ?`, [id]))!;
  }

  /** Requests match-all for a scan; the job worker calls runMatchAll. */
  async requestScanMatch(scanId: string, reviewed: boolean, opts: { fileIds?: string[]; providerDiscovery?: boolean; limit?: number } = {}): Promise<ScanRow> {
    if (!reviewed) throw new WhydahError("music_review_required", "Matching requires reviewed: true.", { status: 400 });
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_scans WHERE id = ?`, [scanId]);
    if (!row) throw new WhydahError("music_scan_not_found", "Scan not found", { status: 404 });
    if (["scanning", "completed", "failed", "cancelled"].includes(String(row.state))) {
      throw new WhydahError("music_scan_state", "This scan is not waiting for review.", { status: 409 });
    }
    await this.db.raw.run(
      `UPDATE music_scans SET request = 'match', requested_at = ?, phase = 'queued', state = 'review', message = 'Match queued.', updated_at = ? WHERE id = ?`,
      [Date.now(), Date.now(), scanId],
    );
    void opts;
    const updated = await this.db.raw.get<Row>(`SELECT * FROM music_scans WHERE id = ?`, [scanId]);
    return mapScanRow(updated!);
  }

  async requestScanFinalize(scanId: string, reviewed: boolean): Promise<ScanRow> {
    if (!reviewed) throw new WhydahError("music_review_required", "Finalizing requires reviewed: true.", { status: 400 });
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_scans WHERE id = ?`, [scanId]);
    if (!row) throw new WhydahError("music_scan_not_found", "Scan not found", { status: 404 });
    const matched = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_scan_files WHERE scan_id = ? AND state = 'matched'`, [scanId]);
    if ((matched?.n ?? 0) === 0) {
      throw new WhydahError("music_nothing_to_do", "There are no matched files to finalize.", { status: 400 });
    }
    await this.db.raw.run(
      `UPDATE music_scans SET request = 'finalize', requested_at = ?, phase = 'queued', state = 'review', message = 'Finalize queued.', updated_at = ? WHERE id = ?`,
      [Date.now(), Date.now(), scanId],
    );
    const updated = await this.db.raw.get<Row>(`SELECT * FROM music_scans WHERE id = ?`, [scanId]);
    return mapScanRow(updated!);
  }

  /** Background Match All: local catalog, AcoustID fingerprinting, then provider discovery. */
  async runMatchAll(scanId: string): Promise<MatchOutcome> {
    const scanRow = await this.db.raw.get<Row>(`SELECT * FROM music_scans WHERE id = ?`, [scanId]);
    if (!scanRow) throw new WhydahError("music_scan_not_found", "Scan not found", { status: 404 });
    const scan = mapScanRow(scanRow);
    const warnings: string[] = [];
    await this.db.raw.run(
      `UPDATE music_scans SET phase = 'matching', message = 'Matching saved catalog and tags.', current_path = '', updated_at = ? WHERE id = ?`,
      [Date.now(), scanId],
    );
    let matchedTotal = 0;
    let unresolvedTotal = 0;
    let deferredTotal = 0;

    const local = await this.matcher.matchScanFiles(scanId, { providerDiscovery: false, limit: 2000 });
    matchedTotal += local.matched;
    unresolvedTotal = local.remaining;
    deferredTotal += local.deferred;

    // Fingerprinting (when configured) + provider discovery for what remains.
    const acoustidKey = (await this.getIntegration<{ apiKey?: string }>("acoustid"))?.apiKey ?? "";
    if (acoustidKey && (await this.fpcalcAvailable())) {
      await this.db.raw.run(`UPDATE music_scans SET phase = 'fingerprinting', message = 'Matching unresolved files by audio fingerprint.', updated_at = ? WHERE id = ?`, [Date.now(), scanId]);
      const fp = await this.runFingerprintBatch(scanId, { limit: 20 });
      matchedTotal += fp.matched;
      warnings.push(...fp.warnings);
    }
    await this.db.raw.run(`UPDATE music_scans SET phase = 'matching', message = 'Discovering music catalog entries.', updated_at = ? WHERE id = ?`, [Date.now(), scanId]);
    const discovery = await this.matcher.matchScanFiles(scanId, { providerDiscovery: true, limit: 200 });
    matchedTotal += discovery.matched;
    warnings.push(...discovery.warnings);
    unresolvedTotal = discovery.remaining;
    await this.refreshScanCounts(scanId);
    await this.db.raw.run(
      `UPDATE music_scans SET state = 'review', phase = 'ready', request = '', message = ?, work_owner = '', work_until = NULL, updated_at = ? WHERE id = ?`,
      [
        warnings.length
          ? `Matching paused: ${warnings[0]}`
          : `Matched ${matchedTotal} files; ${unresolvedTotal} unresolved remain.`,
        Date.now(),
        scanId,
      ],
    );
    void scan;
    return {
      matched: matchedTotal,
      unresolved: unresolvedTotal,
      remaining: unresolvedTotal,
      deferred: deferredTotal,
      artistsAdded: 0,
      albumsAdded: 0,
      warnings,
    };
  }

  private async refreshScanCounts(scanId: string): Promise<void> {
    const counts = await this.db.raw.all<{ state: string; n: number }>(
      `SELECT state, COUNT(*) AS n FROM music_scan_files WHERE scan_id = ? GROUP BY state`,
      [scanId],
    );
    const byState = new Map(counts.map((row) => [row.state, row.n]));
    const total = [...byState.values()].reduce((sum, n) => sum + n, 0);
    await this.db.raw.run(
      `UPDATE music_scans SET file_count = ?, matched_count = ?, unresolved_count = ?, registered_count = ?, skipped_count = ?, updated_at = ? WHERE id = ?`,
      [
        total,
        byState.get("matched") ?? 0,
        byState.get("unresolved") ?? 0,
        byState.get("registered") ?? 0,
        byState.get("skipped") ?? 0,
        Date.now(),
        scanId,
      ],
    );
  }

  /** Fingerprints selected/all unresolved files through AcoustID and matches them. */
  async runFingerprintBatch(scanId: string, opts: { fileIds?: string[]; all?: boolean; limit?: number } = {}): Promise<{ matched: number; fingerprinted: number; providerCalls: number; warnings: string[]; remaining: number }> {
    const { db } = this;
    const saved = await this.getIntegration<{ apiKey?: string }>("acoustid");
    const apiKey = saved?.apiKey ?? "";
    const warnings: string[] = [];
    if (!apiKey) throw new WhydahError("music_acoustid_unconfigured", "No AcoustID application key is saved.", { status: 400 });
    if (!(await this.fpcalcAvailable())) throw new WhydahError("music_fpcalc_unavailable", "fpcalc (Chromaprint) is not installed on this server.", { status: 503 });
    const limit = Math.min(Math.max(opts.limit ?? 20, 1), 50);
    let rows = await db.raw.all<Row>(`SELECT * FROM music_scan_files WHERE scan_id = ? AND state = 'unresolved' ORDER BY relative_path ASC LIMIT ?`, [scanId, limit]);
    if (opts.fileIds?.length) {
      const allowed = new Set(opts.fileIds);
      rows = rows.filter((row) => allowed.has(String(row.id)));
    }
    let fingerprinted = 0;
    let matched = 0;
    let providerCalls = 0;
    for (const row of rows) {
      const file = rowToScanFile(row);
      await db.raw.run(`UPDATE music_scans SET current_path = ?, updated_at = ? WHERE id = ?`, [file.relativePath, Date.now(), scanId]);
      try {
        const absolute = resolveInsideRoot(file.root, file.relativePath);
        let cached = await db.raw.get<Row>(
          `SELECT * FROM music_fingerprints WHERE root = ? AND relative_path = ? AND size_bytes = ? AND modified_at = ?`,
          [file.root, file.relativePath, file.sizeBytes, file.modifiedAt],
        );
        let fingerprint: string;
        let duration: number;
        if (cached) {
          fingerprint = String(cached.fingerprint);
          duration = Math.round(Number(cached.duration_ms) / 1000);
        } else {
          const computed = await computeFingerprint(absolute, this.deps.fpcalcPath);
          fingerprint = computed.fingerprint;
          duration = computed.duration;
          await db.raw.run(
            `INSERT INTO music_fingerprints (id, root, relative_path, size_bytes, modified_at, duration_ms, fingerprint, created_at)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?)
             ON CONFLICT(root, relative_path) DO UPDATE SET size_bytes = excluded.size_bytes, modified_at = excluded.modified_at, duration_ms = excluded.duration_ms, fingerprint = excluded.fingerprint, created_at = excluded.created_at`,
            [ulid(), file.root, file.relativePath, file.sizeBytes, file.modifiedAt, duration * 1000, fingerprint, Date.now()],
          ).catch(async () => {
            await db.raw.run(`DELETE FROM music_fingerprints WHERE root = ? AND relative_path = ?`, [file.root, file.relativePath]);
            await db.raw.run(
              `INSERT INTO music_fingerprints (id, root, relative_path, size_bytes, modified_at, duration_ms, fingerprint, created_at)
               VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
              [ulid(), file.root, file.relativePath, file.sizeBytes, file.modifiedAt, duration * 1000, fingerprint, Date.now()],
            );
          });
        }
        fingerprinted++;
        providerCalls++;
        const lookup = await lookupAcoustId(apiKey, fingerprint, duration);
        let confidentGroups = lookup.confidentReleaseGroups;
        if (confidentGroups.length > 1) {
          const tagged = file.tagMusicbrainzReleaseGroup;
          if (tagged && confidentGroups.includes(tagged)) confidentGroups = [tagged];
          else if (file.tagAlbum) {
            // exact normalized album title disambiguation happens after fetching groups; keep bounded
            const narrowed: string[] = [];
            for (const group of confidentGroups.slice(0, 5)) {
              try {
                const detail = await this.brainz.getReleaseGroup(group);
                if (detail && (await import("./normalize.js")).normalizeMatchName(detail.album.title) === (await import("./normalize.js")).normalizeMatchName(file.tagAlbum)) {
                  narrowed.push(group);
                }
              } catch {
                // ignore
              }
            }
            if (narrowed.length === 1) confidentGroups = narrowed;
            else confidentGroups = [];
          } else {
            confidentGroups = [];
          }
        }
        if (confidentGroups.length !== 1) {
          await db.raw.run(
            `UPDATE music_scan_files SET error = ?, updated_at = ? WHERE id = ?`,
            [confidentGroups.length === 0 ? "AcoustID did not name one confident release group." : "AcoustID matched several release groups; disambiguate with tags or review.", Date.now(), file.id],
          );
          continue;
        }
        const resolved = await this.resolveReleaseGroupForFile(confidentGroups[0]!, file);
        if (resolved) {
          await db.raw.run(
            `UPDATE music_scan_files SET artist_id = ?, album_id = ?, track_id = ?, state = 'matched', error = '', updated_at = ? WHERE id = ?`,
            [resolved.artistId, resolved.albumId, resolved.trackId, Date.now(), file.id],
          );
          matched++;
        }
        await new Promise((r) => setTimeout(r, 350));
      } catch (err) {
        if (err instanceof WhydahError && (err.code === "music_acoustid_rate_limited" || err.code === "music_rate_limited")) {
          warnings.push(err.message);
          break;
        }
        await db.raw.run(`UPDATE music_scan_files SET error = ?, updated_at = ? WHERE id = ?`, [err instanceof Error ? err.message.slice(0, 500) : String(err), Date.now(), file.id]);
      }
    }
    const remaining = (await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_scan_files WHERE scan_id = ? AND state = 'unresolved'`, [scanId]))?.n ?? 0;
    await this.refreshScanCounts(scanId);
    return { matched, fingerprinted, providerCalls, warnings, remaining };
  }

  private async resolveReleaseGroupForFile(releaseGroupId: string, file: ScanFileRow): Promise<{ artistId: string; albumId: string; trackId: string } | null> {
    const detail = await this.brainz.getReleaseGroup(releaseGroupId);
    if (!detail) return null;
    const tracks = await this.brainz.getReleaseGroupTracks(releaseGroupId);
    if (!tracks.length) return null;
    const artist = detail.artist
      ? (await this.catalog.addArtistFromMusicBrainz(detail.artist)).artist
      : await this.catalog.findOrCreateLocalArtist({ name: detail.album.artistName ?? file.tagAlbumArtist ?? file.tagArtist ?? "Unknown Artist" });
    const { album } = await this.catalog.addAlbumFromMusicBrainz(artist, detail.album, tracks);
    const savedTracks = await this.db.raw.all<Row>(`SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc, number, id`, [album.id]);
    const mapped = savedTracks.map(mapTrack);
    // Track match by recording id first, then existing tag/track evidence.
    const { matchTrackInAlbum } = await import("./matcher.js");
    const match = matchTrackInAlbum(mapped, file);
    let trackId = match.trackId;
    const lookup = await (async () => {
      try {
        const saved = await this.getIntegration<{ apiKey?: string }>("acoustid");
        return saved?.apiKey ?? "";
      } catch {
        return "";
      }
    })();
    void lookup;
    if (!trackId && file.tagMusicbrainzRecording) {
      const byRec = mapped.find((track) => track.recordingId === file.tagMusicbrainzRecording);
      if (byRec) trackId = byRec.id;
    }
    if (!trackId) trackId = mapped[0]?.id ?? null;
    if (!trackId) return null;
    return { artistId: artist.id, albumId: album.id, trackId };
  }

  async fingerprintSelected(scanId: string, opts: { fileIds?: string[]; all?: boolean } = {}) {
    return this.runFingerprintBatch(scanId, { ...opts, limit: 20 });
  }

  /** Explicit discovery for selected unresolved files. */
  async discoverFiles(scanId: string, opts: { fileIds?: string[]; all?: boolean } = {}): Promise<MatchOutcome> {
    return this.matcher.matchScanFiles(scanId, {
      fileIds: opts.all ? undefined : opts.fileIds,
      providerDiscovery: true,
      limit: 200,
    });
  }

  /** Search MusicBrainz release groups for manual corrections. */
  async searchMusicBrainzAlbums(query: string, limit = 10): Promise<Array<{ musicbrainzId: string; title: string; artistName: string; year: number | null; primaryType: string }>> {
    const trimmed = query.trim();
    if (!trimmed) return [];
    const data = await this.brainz["requestJson"]<{ "release-groups"?: Array<Record<string, unknown>> }>(
      "/release-group",
      { query: trimmed, inc: "artist-credits", limit },
    );
    const rows = data?.["release-groups"] ?? [];
    return rows.map((raw) => {
      const credits = (raw["artist-credit"] as Array<Record<string, unknown>> | undefined) ?? [];
      const artist = credits[0]?.artist as Record<string, unknown> | undefined;
      const date = String(raw["first-release-date"] ?? "");
      const yearMatch = date.match(/^(\d{4})/);
      return {
        musicbrainzId: String(raw.id ?? ""),
        title: String(raw.title ?? ""),
        artistName: String(artist?.name ?? ""),
        year: yearMatch ? Number(yearMatch[1]) : null,
        primaryType: String(raw["primary-type"] ?? ""),
      };
    });
  }

  /** Applies a reviewed correction: MusicBrainz album or local metadata. */
  async applyCorrection(
    scanId: string,
    input: {
      fileIds: string[];
      releaseGroupId?: string;
      local?: { artistName: string; albumTitle: string; year?: number | null; tracks: Array<{ title: string; disc?: number; number?: number }> };
    },
  ): Promise<{ matched: number; remaining: number }> {
    if (!input.fileIds.length) throw new WhydahError("music_nothing_to_do", "Select files to correct.", { status: 400 });
    let rows = await this.db.raw.all<Row>(
      `SELECT * FROM music_scan_files WHERE scan_id = ? AND id IN (${input.fileIds.map(() => "?").join(",")}) AND state = 'unresolved'`,
      [scanId, ...input.fileIds],
    );
    if (!rows.length) return { matched: 0, remaining: 0 };
    let matched = 0;
    if (input.releaseGroupId) {
      const detail = await this.brainz.getReleaseGroup(input.releaseGroupId);
      if (!detail) throw new WhydahError("music_album_not_found", "MusicBrainz does not know that release group.", { status: 404 });
      const tracks = await this.brainz.getReleaseGroupTracks(input.releaseGroupId);
      if (!tracks.length) throw new WhydahError("music_album_not_found", "That release group has no tracks.", { status: 404 });
      const artist = detail.artist
        ? (await this.catalog.addArtistFromMusicBrainz(detail.artist)).artist
        : await this.catalog.findOrCreateLocalArtist({ name: detail.album.artistName || String(rows[0]!.tag_album_artist ?? "") || "Unknown Artist" });
      const { album } = await this.catalog.addAlbumFromMusicBrainz(artist, detail.album, tracks);
      const savedTracks = (await this.db.raw.all<Row>(`SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc, number, id`, [album.id])).map(mapTrack);
      const { matchTrackInAlbum } = await import("./matcher.js");
      for (const row of rows) {
        const file = rowToScanFile(row);
        const match = matchTrackInAlbum(savedTracks, file);
        if (match.trackId) {
          await this.db.raw.run(
            `UPDATE music_scan_files SET artist_id = ?, album_id = ?, track_id = ?, state = 'matched', error = '', updated_at = ? WHERE id = ?`,
            [artist.id, album.id, match.trackId, Date.now(), file.id],
          );
          matched++;
        }
      }
    } else if (input.local) {
      const local = input.local;
      if (!local.artistName || !local.albumTitle || !local.tracks.length) {
        throw new WhydahError("music_correction_invalid", "Local metadata needs an artist, album and track list.", { status: 400 });
      }
      const { normalizeMatchName } = await import("./normalize.js");
      for (const row of rows) {
        const file = rowToScanFile(row);
        const trackIndex = local.tracks.findIndex((track, index) => {
          if (track.number && file.tagTrack && track.number === file.tagTrack) return true;
          if (track.title && normalizeMatchName(track.title) === normalizeMatchName(file.tagTitle)) return true;
          return index === rows.indexOf(row);
        });
        if (trackIndex < 0) continue;
        const track = local.tracks[trackIndex]!;
        const result = await this.catalog.ensureLocalTrackFromTags({
          artistName: file.tagArtist || local.artistName,
          albumArtist: local.artistName,
          albumTitle: local.albumTitle,
          title: track.title,
          disc: track.disc ?? file.tagDisc ?? 1,
          number: track.number ?? file.tagTrack ?? trackIndex + 1,
          durationMs: file.durationMs,
          year: local.year ?? file.tagYear,
        });
        await this.db.raw.run(
          `UPDATE music_scan_files SET artist_id = ?, album_id = ?, track_id = ?, state = 'matched', error = '', updated_at = ? WHERE id = ?`,
          [result.artist.id, result.album.id, result.track.id, Date.now(), file.id],
        );
        matched++;
      }
    } else {
      throw new WhydahError("music_correction_invalid", "Provide a MusicBrainz release group or local metadata.", { status: 400 });
    }
    await this.refreshScanCounts(scanId);
    const remaining = (await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_scan_files WHERE scan_id = ? AND state = 'unresolved'`, [scanId]))?.n ?? 0;
    void rows;
    return { matched, remaining };
  }

  /** Registers matched scan files in place (verifies size/mtime/SHA; never moves). */
  async registerScanFiles(scanId: string, fileIds: string[]): Promise<{ registered: number; failed: number; errors: string[] }> {
    const rows = fileIds.length
      ? await this.db.raw.all<Row>(
          `SELECT * FROM music_scan_files WHERE scan_id = ? AND id IN (${fileIds.map(() => "?").join(",")}) AND state = 'matched'`,
          [scanId, ...fileIds],
        )
      : await this.db.raw.all<Row>(`SELECT * FROM music_scan_files WHERE scan_id = ? AND state = 'matched'`, [scanId]);
    let registered = 0;
    let failed = 0;
    const errors: string[] = [];
    for (const row of rows) {
      const file = rowToScanFile(row);
      if (!file.artistId || !file.albumId || !file.trackId) continue;
      try {
        const tags = parseJson<TagDocument>(file.tagJson, {
          format: file.format,
          durationMs: file.durationMs,
          bitrate: file.bitrate,
          sampleRate: file.sampleRate,
          channels: file.channels,
          artist: file.tagArtist,
          albumArtist: file.tagAlbumArtist,
          album: file.tagAlbum,
          title: file.tagTitle,
          track: file.tagTrack,
          trackTotal: null,
          disc: file.tagDisc,
          discTotal: null,
          year: file.tagYear,
          musicbrainzArtistId: file.tagMusicbrainzArtist,
          musicbrainzAlbumArtistId: "",
          musicbrainzAlbumId: file.tagMusicbrainzAlbum,
          musicbrainzReleaseGroupId: file.tagMusicbrainzReleaseGroup,
          musicbrainzTrackId: file.tagMusicbrainzTrack,
          musicbrainzRecordingId: file.tagMusicbrainzRecording,
          raw: {},
          parserVersion: 2,
        });
        const absolute = resolveInsideRoot(file.root, file.relativePath);
        const stat = await lstat(absolute);
        if (!stat.isFile() || stat.isSymbolicLink()) throw new Error("The file is not a regular file.");
        if (stat.size !== file.sizeBytes) throw new Error("The file changed size since it was scanned.");
        const sha256 = await this.scanner.hashFile(absolute);
        if (file.sha256 && sha256 !== file.sha256) throw new Error("The file changed since it was scanned.");
        await this.library.registerFile({
          artistId: file.artistId,
          albumId: file.albumId,
          trackId: file.trackId,
          root: file.root,
          relativePath: file.relativePath,
          sizeBytes: file.sizeBytes,
          sha256,
          tags: { ...tags, _mtime: file.modifiedAt } as TagDocument,
          origin: "existing",
        });
        await this.db.raw.run(`UPDATE music_scan_files SET state = 'registered', error = '', updated_at = ? WHERE id = ?`, [Date.now(), file.id]);
        registered++;
      } catch (err) {
        failed++;
        const message = err instanceof Error ? err.message : String(err);
        errors.push(`${file.relativePath}: ${message}`);
        await this.db.raw.run(`UPDATE music_scan_files SET error = ?, updated_at = ? WHERE id = ?`, [message.slice(0, 500), Date.now(), file.id]);
      }
    }
    await this.refreshScanCounts(scanId);
    return { registered, failed, errors };
  }

  /** Finalize: register matched files in place, then organize/tag the reviewed cohort. */
  async runFinalize(scanId: string): Promise<{ registered: number; failed: number; editJobId: string | null; message: string }> {
    await this.db.raw.run(`UPDATE music_scans SET phase = 'organizing', message = 'Registering matched files.', updated_at = ? WHERE id = ?`, [Date.now(), scanId]);
    const reg = await this.registerScanFiles(scanId, []);
    // Cohort = files registered by this finalize run.
    const cohortRows = await this.db.raw.all<Row>(
      `SELECT sf.id AS scan_file_id, f.id AS file_id FROM music_scan_files sf
       JOIN music_files f ON f.root = sf.root AND f.relative_path = sf.relative_path
       WHERE sf.scan_id = ? AND sf.state = 'registered'`,
      [scanId],
    );
    const fileIds = cohortRows.map((row) => String(row.file_id));
    let editJobId: string | null = null;
    let message = `${reg.registered} files registered.`;
    if (fileIds.length > 0) {
      const plan = await this.organizer.preview(fileIds);
      const actionable = plan.entries.filter((entry) => entry.action !== "none").map((entry) => entry.fileId);
      if (actionable.length > 0) {
        const planToApply: EditPlan = { ...plan, entries: plan.entries.filter((entry) => entry.action !== "none") };
        const job = await this.organizer.createJob(planToApply);
        editJobId = job.id;
        const result = await this.organizer.runJob(job.id);
        if (result.failed > 0) {
          message = `${reg.registered} registered, ${result.failed} files could not be organized: ${result.error}`;
        } else {
          message = `${reg.registered} registered and organized.`;
        }
      } else {
        message = `${reg.registered} files were already in place.`;
      }
    }
    const failed = reg.failed + (editJobId ? 0 : 0);
    if (failed > 0) {
      await this.db.raw.run(
        `UPDATE music_scans SET state = 'review', phase = 'ready', request = '', message = ?, work_owner = '', work_until = NULL, updated_at = ? WHERE id = ?`,
        [message, Date.now(), scanId],
      );
    } else {
      await this.db.raw.run(
        `UPDATE music_scans SET state = 'completed', phase = 'completed', request = '', message = ?, work_owner = '', work_until = NULL, updated_at = ? WHERE id = ?`,
        [message, Date.now(), scanId],
      );
    }
    await this.refreshScanCounts(scanId);
    return { registered: reg.registered, failed, editJobId, message };
  }

  // ── Wanted / files ───────────────────────────────────────────────────────

  async wantedAlbums(page = 1, limit = 50): Promise<{ items: Array<Record<string, unknown>>; total: number }> {
    const capped = Math.min(Math.max(limit, 1), 200);
    const offset = Math.max(page - 1, 0) * capped;
    const where = `al.monitored = 1 AND NOT EXISTS (SELECT 1 FROM music_files f WHERE f.album_id = al.id AND f.variant_role = 'primary')`;
    const total = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_albums al WHERE ${where}`);
    const rows = await this.db.raw.all<Row>(
      `SELECT al.*, a.name AS artist_name,
         (SELECT COUNT(*) FROM music_tracks t WHERE t.album_id = al.id) AS track_count,
         (SELECT COUNT(*) FROM music_files f WHERE f.album_id = al.id) AS file_count
       FROM music_albums al JOIN music_artists a ON a.id = al.artist_id
       WHERE ${where}
       ORDER BY lower(a.sort_name) ASC, COALESCE(al.year, 9999) ASC, lower(al.title) ASC
       LIMIT ? OFFSET ?`,
      [capped, offset],
    );
    return {
      items: rows.map((row) => ({
        ...mapAlbum(row),
        artistName: String(row.artist_name ?? ""),
        trackCount: Number(row.track_count ?? 0),
        fileCount: Number(row.file_count ?? 0),
      })),
      total: total?.n ?? 0,
    };
  }

  async deleteFile(fileId: string): Promise<{ deleted: boolean; file: MusicFile | null }> {
    const file = await this.library.getFile(fileId);
    if (!file) return { deleted: false, file: null };
    await this.library.deleteFileRow(fileId);
    return { deleted: true, file };
  }

  async streamInfo(fileId: string): Promise<{ file: MusicFile; absolutePath: string; contentType: string; sizeBytes: number }> {
    const file = await this.library.getFile(fileId);
    if (!file) throw new WhydahError("music_file_not_found", "Music file not found", { status: 404 });
    const absolutePath = resolveInsideRoot(file.root, file.relativePath);
    const stat = await lstat(absolutePath).catch(() => null);
    if (!stat || !stat.isFile() || stat.isSymbolicLink()) {
      throw new WhydahError("music_file_missing", "The registered audio file is missing or unreadable.", { status: 404 });
    }
    return { file, absolutePath, contentType: audioContentType(absolutePath), sizeBytes: stat.size };
  }

  // ── Edits / organize ─────────────────────────────────────────────────────

  async previewEdits(fileIds: string[], overrides?: Partial<TagWriteFields>): Promise<EditPlan> {
    if (!fileIds.length) throw new WhydahError("music_nothing_to_do", "Select files to edit.", { status: 400 });
    return this.organizer.preview(fileIds, { overrides });
  }

  async createEditJob(fileIds: string[], planHash: string, overrides?: Partial<TagWriteFields>): Promise<{ id: string }> {
    const plan = await this.organizer.preview(fileIds, { overrides });
    if (planHash && plan.planHash !== planHash) {
      throw new WhydahError("music_plan_changed", "The edit plan changed; preview it again before applying.", { status: 409 });
    }
    const filtered: EditPlan = { ...plan, entries: plan.entries.filter((entry) => entry.action !== "none") };
    if (filtered.entries.length === 0) throw new WhydahError("music_nothing_to_do", "All selected files are already in place.", { status: 400 });
    return this.organizer.createJob(filtered);
  }

  async runEditJob(jobId: string, onProgress?: (done: number) => Promise<void> | void) {
    return this.organizer.runJob(jobId, onProgress);
  }

  async rollbackEditJob(jobId: string) {
    return this.organizer.rollback(jobId);
  }

  async listEditJobs(page = 1, limit = 25): Promise<{ items: Array<Record<string, unknown>>; total: number }> {
    const capped = Math.min(Math.max(limit, 1), 100);
    const offset = Math.max(page - 1, 0) * capped;
    const total = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_edit_jobs`);
    const rows = await this.db.raw.all<Row>(`SELECT * FROM music_edit_jobs ORDER BY created_at DESC, id DESC LIMIT ? OFFSET ?`, [capped, offset]);
    return {
      items: rows.map((row) => ({
        id: row.id,
        kind: row.kind,
        state: row.state,
        fileCount: Number(row.file_count ?? 0),
        completedCount: Number(row.completed_count ?? 0),
        message: row.message,
        error: row.error,
        planHash: row.plan_hash,
        createdAt: Number(row.created_at ?? 0),
        startedAt: row.started_at,
        finishedAt: row.finished_at,
        updatedAt: Number(row.updated_at ?? 0),
      })),
      total: total?.n ?? 0,
    };
  }

  async getEditJob(id: string): Promise<{ job: Record<string, unknown>; files: Array<Record<string, unknown>> } | null> {
    const job = await this.db.raw.get<Row>(`SELECT * FROM music_edit_jobs WHERE id = ?`, [id]);
    if (!job) return null;
    const files = await this.db.raw.all<Row>(`SELECT * FROM music_edit_files WHERE job_id = ? ORDER BY created_at ASC, id ASC`, [id]);
    return {
      job: {
        id: job.id,
        kind: job.kind,
        state: job.state,
        fileCount: Number(job.file_count ?? 0),
        completedCount: Number(job.completed_count ?? 0),
        message: job.message,
        error: job.error,
        planHash: job.plan_hash,
        createdAt: Number(job.created_at ?? 0),
        startedAt: job.started_at,
        finishedAt: job.finished_at,
        updatedAt: Number(job.updated_at ?? 0),
      },
      files: files.map((row) => ({
        id: row.id,
        fileId: row.file_id,
        relativePath: row.relative_path,
        sourcePath: row.source_path,
        destinationPath: row.destination_path,
        action: row.action,
        state: row.state,
        phase: row.phase,
        error: row.error,
        backupPath: row.backup_path,
        previousPath: row.previous_path,
        sha256Before: row.sha256_before,
        sha256After: row.sha256_after,
        createdAt: Number(row.created_at ?? 0),
        updatedAt: Number(row.updated_at ?? 0),
      })),
    };
  }
}
