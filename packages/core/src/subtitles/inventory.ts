import { basename, extname } from "node:path";
import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import { ulid } from "../lib/ids.js";
import { discoverSidecarFiles } from "../import/extensions.js";
import { MediaAnalyzer, normalizeLanguage } from "../scan/analyzer.js";

export type SubtitleRequirementMode = "any" | "only" | "never";

export interface SubtitleLanguageRequirement {
  language: string;
  forced: SubtitleRequirementMode;
  hearingImpaired: SubtitleRequirementMode;
}

export interface SubtitleProfile {
  id: string;
  name: string;
  languages: SubtitleLanguageRequirement[];
  isDefault: boolean;
}

export interface SubtitleTrack {
  id: string;
  mediaFileId: string;
  kind: "embedded" | "external";
  path: string | null;
  streamIndex: number | null;
  language: string | null;
  format: string;
  title: string | null;
  forced: boolean;
  default: boolean;
  hearingImpaired: boolean;
  origin: string;
  providerId: string | null;
  providerSubtitleId: string | null;
  providerFileId: string | null;
  releaseName: string | null;
  score: number | null;
  present: boolean;
}

export interface SubtitleTarget {
  mediaFileId: string;
  itemId: string;
  itemKind: "movie" | "series" | "anime";
  title: string;
  year: number | null;
  imdbId?: string;
  tmdbId?: number;
  tvdbId?: number;
  mediaPath: string;
  episodeId?: string;
  seasonNumber?: number;
  episodeNumber?: number;
  episodeTitle?: string;
}

export interface SubtitleFileInventory {
  target: SubtitleTarget;
  tracks: SubtitleTrack[];
  missing: SubtitleLanguageRequirement[];
  profile: SubtitleProfile;
  autoDownload: boolean;
  autoUpgrade: boolean;
  analysisPending: boolean;
}

interface FileRow {
  id: string;
  path: string;
  item_id: string;
  episode_id: string | null;
  kind: "movie" | "series" | "anime";
  title: string;
  year: number | null;
  imdb_id: string | null;
  tmdb_id: number | null;
  tvdb_id: number | null;
  season_number: number | null;
  episode_number: number | null;
  episode_title: string | null;
  analysis_id: string | null;
  subtitle_auto: number;
  subtitle_upgrade: number;
  profile_id: string;
  profile_name: string;
  profile_languages: string;
  profile_is_default: number;
}

const FILE_SELECT = `
  SELECT mf.id, mf.path, mf.item_id, mf.episode_id, mf.analysis_id,
    li.kind, li.title, li.year, li.imdb_id, li.tmdb_id, li.tvdb_id,
    li.subtitle_auto, li.subtitle_upgrade,
    e.season_number, e.episode_number, e.title AS episode_title,
    COALESCE(sp.id, dp.id) AS profile_id,
    COALESCE(sp.name, dp.name) AS profile_name,
    COALESCE(sp.languages, dp.languages) AS profile_languages,
    COALESCE(sp.is_default, dp.is_default) AS profile_is_default
  FROM media_files mf
  JOIN library_items li ON li.id = mf.item_id
  LEFT JOIN episodes e ON e.id = mf.episode_id
  LEFT JOIN subtitle_profiles sp ON sp.id = li.subtitle_profile_id
  LEFT JOIN subtitle_profiles dp ON dp.id = COALESCE(
    (SELECT id FROM subtitle_profiles WHERE is_default = 1 ORDER BY updated_at DESC LIMIT 1),
    'default-english'
  )
  WHERE mf.status = 'ok' AND mf.item_id IS NOT NULL`;

export class SubtitleInventoryService {
  constructor(private readonly deps: { db: Db; logger: Logger; analyzer: MediaAnalyzer }) {}

  async getTarget(mediaFileId: string): Promise<SubtitleTarget | null> {
    const row = await this.deps.db.raw.get<FileRow>(`${FILE_SELECT} AND mf.id = ?`, [mediaFileId]);
    return row ? targetFromRow(row) : null;
  }

  async refreshMediaFile(mediaFileId: string): Promise<void> {
    const target = await this.getTarget(mediaFileId);
    if (!target) {
      await this.deps.db.raw.run(`UPDATE subtitle_tracks SET present = 0, updated_at = ? WHERE media_file_id = ?`, [Date.now(), mediaFileId]);
      return;
    }
    const sidecars = await discoverSidecarFiles(target.mediaPath);
    const analysis = await this.deps.db.raw.get<{ subtitles: string | null }>(
      `SELECT subtitles FROM media_analysis WHERE path = ? ORDER BY analyzed_at DESC LIMIT 1`,
      [target.mediaPath],
    );
    const embedded = parseEmbedded(analysis?.subtitles);
    const now = Date.now();

    await this.deps.db.raw.transaction(async () => {
      await this.deps.db.raw.run(`UPDATE subtitle_tracks SET present = 0, updated_at = ? WHERE media_file_id = ?`, [now, mediaFileId]);
      for (const path of sidecars) {
        const parsed = parseSidecar(path, target.mediaPath);
        const existing = await this.deps.db.raw.get<{ id: string }>(`SELECT id FROM subtitle_tracks WHERE path = ?`, [path]);
        if (existing) {
          await this.deps.db.raw.run(
            `UPDATE subtitle_tracks SET media_file_id = ?, kind = 'external', language = ?, format = ?, forced = ?,
             is_default = ?, hearing_impaired = ?, present = 1, updated_at = ? WHERE id = ?`,
            [mediaFileId, parsed.language, parsed.format, parsed.forced ? 1 : 0, parsed.default ? 1 : 0, parsed.hearingImpaired ? 1 : 0, now, existing.id],
          );
        } else {
          await this.deps.db.raw.run(
            `INSERT INTO subtitle_tracks (id, media_file_id, kind, path, language, format, forced, is_default, hearing_impaired, origin, present, updated_at)
             VALUES (?, ?, 'external', ?, ?, ?, ?, ?, ?, 'import', 1, ?)`,
            [ulid(), mediaFileId, path, parsed.language, parsed.format, parsed.forced ? 1 : 0, parsed.default ? 1 : 0, parsed.hearingImpaired ? 1 : 0, now],
          );
        }
      }
      for (const stream of embedded) {
        const existing = await this.deps.db.raw.get<{ id: string }>(
          `SELECT id FROM subtitle_tracks WHERE media_file_id = ? AND kind = 'embedded' AND stream_index = ?`,
          [mediaFileId, stream.streamIndex],
        );
        if (existing) {
          await this.deps.db.raw.run(
            `UPDATE subtitle_tracks SET language = ?, format = ?, title = ?, forced = ?, is_default = ?, hearing_impaired = ?, present = 1, updated_at = ? WHERE id = ?`,
            [stream.language, stream.format, stream.title, stream.forced ? 1 : 0, stream.default ? 1 : 0, stream.hearingImpaired ? 1 : 0, now, existing.id],
          );
        } else {
          await this.deps.db.raw.run(
            `INSERT INTO subtitle_tracks (id, media_file_id, kind, stream_index, language, format, title, forced, is_default, hearing_impaired, origin, present, updated_at)
             VALUES (?, ?, 'embedded', ?, ?, ?, ?, ?, ?, ?, 'embedded', 1, ?)`,
            [ulid(), mediaFileId, stream.streamIndex, stream.language, stream.format, stream.title, stream.forced ? 1 : 0, stream.default ? 1 : 0, stream.hearingImpaired ? 1 : 0, now],
          );
        }
      }
    });
  }

  async listTracks(mediaFileId: string): Promise<SubtitleTrack[]> {
    const rows = await this.deps.db.raw.all<TrackRow>(
      `SELECT * FROM subtitle_tracks WHERE media_file_id = ? AND present = 1 ORDER BY kind, language, stream_index, path`,
      [mediaFileId],
    );
    return rows.map(mapTrack);
  }

  async listItem(itemId: string): Promise<SubtitleFileInventory[]> {
    const rows = await this.deps.db.raw.all<FileRow>(`${FILE_SELECT} AND li.id = ? ORDER BY e.season_number, e.episode_number, mf.path`, [itemId]);
    return this.inventorize(rows);
  }

  async listWanted(opts: {
    itemId?: string;
    autoOnly?: boolean;
    kind?: string;
    language?: string;
    limit?: number;
    offset?: number;
  } = {}): Promise<SubtitleFileInventory[]> {
    const conditions: string[] = [];
    const params: unknown[] = [];
    if (opts.itemId) {
      conditions.push(`li.id = ?`);
      params.push(opts.itemId);
    }
    if (opts.autoOnly) conditions.push(`li.subtitle_auto = 1`);
    if (opts.kind) {
      conditions.push(`li.kind = ?`);
      params.push(opts.kind);
    }
    const rows = await this.deps.db.raw.all<FileRow>(
      `${FILE_SELECT}${conditions.length ? ` AND ${conditions.join(" AND ")}` : ""} ORDER BY li.sort_title, e.season_number, e.episode_number, mf.path`,
      params,
    );
    const missingLanguage = opts.language ? normalizeLanguage(opts.language) : null;
    const wanted = (await this.inventorize(rows)).filter((file) => {
      if (file.missing.length === 0) return false;
      return !missingLanguage || file.missing.some((requirement) => requirement.language === missingLanguage);
    });
    const offset = Math.max(0, opts.offset ?? 0);
    const limit = Math.min(500, Math.max(1, opts.limit ?? 50));
    return wanted.slice(offset, offset + limit);
  }

  async recordHistory(input: {
    mediaFileId?: string;
    itemId?: string;
    episodeId?: string;
    action: string;
    status: "completed" | "failed";
    providerId?: string;
    language?: string;
    flags?: string[];
    releaseName?: string;
    path?: string;
    jobId?: string;
    detail?: string;
  }): Promise<void> {
    await this.deps.db.raw.run(
      `INSERT INTO subtitle_history (id, media_file_id, item_id, episode_id, action, status, provider_id, language, flags, release_name, path, job_id, detail, created_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      [
        ulid(), input.mediaFileId ?? null, input.itemId ?? null, input.episodeId ?? null,
        input.action, input.status, input.providerId ?? null, input.language ?? null,
        input.flags ? JSON.stringify(input.flags) : null, input.releaseName ?? null,
        input.path ?? null, input.jobId ?? null, input.detail ?? null, Date.now(),
      ],
    );
  }

  private async inventorize(rows: FileRow[]): Promise<SubtitleFileInventory[]> {
    const tracks = await this.loadTracks(rows.map((row) => row.id));
    return rows.map((row) => {
      const profile = profileFromRow(row);
      const fileTracks = tracks.get(row.id) ?? [];
      return {
        target: targetFromRow(row),
        tracks: fileTracks,
        missing: missingRequirements(profile, fileTracks),
        profile,
        autoDownload: !!row.subtitle_auto,
        autoUpgrade: !!row.subtitle_upgrade,
        analysisPending: !row.analysis_id,
      };
    });
  }

  private async loadTracks(mediaFileIds: string[]): Promise<Map<string, SubtitleTrack[]>> {
    const result = new Map<string, SubtitleTrack[]>();
    for (let index = 0; index < mediaFileIds.length; index += 400) {
      const chunk = mediaFileIds.slice(index, index + 400);
      if (chunk.length === 0) continue;
      const placeholders = chunk.map(() => "?").join(",");
      const rows = await this.deps.db.raw.all<TrackRow>(
        `SELECT * FROM subtitle_tracks WHERE media_file_id IN (${placeholders}) AND present = 1 ORDER BY kind, language, stream_index, path`,
        chunk,
      );
      for (const row of rows) {
        const list = result.get(row.media_file_id) ?? [];
        list.push(mapTrack(row));
        result.set(row.media_file_id, list);
      }
    }
    return result;
  }
}

export function missingRequirements(profile: SubtitleProfile, tracks: SubtitleTrack[]): SubtitleLanguageRequirement[] {
  const present = tracks.filter((track) => track.present);
  return profile.languages.filter((requirement) => !present.some((track) => {
    if (track.language !== requirement.language) return false;
    // A forced-only track is not a substitute for full subtitles.
    if (track.forced && requirement.forced !== "only") return false;
    if (requirement.forced === "only" && !track.forced) return false;
    if (requirement.forced === "never" && track.forced) return false;
    if (requirement.hearingImpaired === "only" && !track.hearingImpaired) return false;
    if (requirement.hearingImpaired === "never" && track.hearingImpaired) return false;
    return true;
  }));
}

function targetFromRow(row: FileRow): SubtitleTarget {
  return {
    mediaFileId: row.id,
    itemId: row.item_id,
    itemKind: row.kind,
    title: row.title,
    year: row.year,
    imdbId: row.imdb_id ?? undefined,
    tmdbId: row.tmdb_id ?? undefined,
    tvdbId: row.tvdb_id ?? undefined,
    mediaPath: row.path,
    episodeId: row.episode_id ?? undefined,
    seasonNumber: row.season_number ?? undefined,
    episodeNumber: row.episode_number ?? undefined,
    episodeTitle: row.episode_title ?? undefined,
  };
}

function profileFromRow(row: FileRow): SubtitleProfile {
  return {
    id: row.profile_id,
    name: row.profile_name,
    languages: parseRequirements(row.profile_languages),
    isDefault: !!row.profile_is_default,
  };
}

function parseRequirements(value: string): SubtitleLanguageRequirement[] {
  try {
    const parsed = JSON.parse(value) as unknown;
    if (!Array.isArray(parsed)) throw new Error("not an array");
    return parsed.flatMap((entry) => {
      if (typeof entry !== "object" || entry === null) return [];
      const candidate = entry as Record<string, unknown>;
      const language = normalizeLanguage(typeof candidate.language === "string" ? candidate.language : null);
      if (!language) return [];
      return [{
        language,
        forced: requirementMode(candidate.forced),
        hearingImpaired: requirementMode(candidate.hearingImpaired),
      }];
    });
  } catch {
    return [{ language: "en", forced: "any", hearingImpaired: "any" }];
  }
}

function requirementMode(value: unknown): SubtitleRequirementMode {
  return value === "only" || value === "never" ? value : "any";
}

function parseSidecar(path: string, mediaPath: string) {
  const name = basename(path);
  const videoBase = basename(mediaPath, extname(mediaPath));
  const extension = extname(name).toLowerCase();
  const tags = name.startsWith(`${videoBase}.`)
    ? name.slice(videoBase.length + 1, name.length - extension.length).split(".").filter(Boolean)
    : [];
  let language: string | null = null;
  let forced = false;
  let isDefault = false;
  let hearingImpaired = false;
  for (const tag of tags) {
    const lower = tag.toLowerCase();
    if (["forced", "foreign"].includes(lower)) forced = true;
    else if (["sdh", "cc", "hi"].includes(lower)) hearingImpaired = true;
    else if (lower === "default") isDefault = true;
    else if (!language && lower.length <= 3) language = normalizeLanguage(lower);
  }
  return { language, format: extension.slice(1), forced, default: isDefault, hearingImpaired };
}

function parseEmbedded(value: string | null | undefined) {
  if (!value) return [];
  try {
    const streams = JSON.parse(value) as unknown;
    if (!Array.isArray(streams)) return [];
    return streams.flatMap((stream) => {
      if (typeof stream !== "object" || stream === null) return [];
      const row = stream as Record<string, unknown>;
      const streamIndex = Number(row.index);
      if (!Number.isInteger(streamIndex)) return [];
      return [{
        streamIndex,
        language: normalizeLanguage(typeof row.language === "string" ? row.language : null),
        format: typeof row.codec === "string" ? row.codec : "unknown",
        title: typeof row.title === "string" ? row.title : null,
        forced: row.forced === true || row.forced === 1,
        default: row.default === true || row.default === 1,
        hearingImpaired: row.hearingImpaired === true || row.hearingImpaired === 1,
      }];
    });
  } catch {
    return [];
  }
}

interface TrackRow {
  id: string;
  media_file_id: string;
  kind: "embedded" | "external";
  path: string | null;
  stream_index: number | null;
  language: string | null;
  format: string;
  title: string | null;
  forced: number;
  is_default: number;
  hearing_impaired: number;
  origin: string;
  provider_id: string | null;
  provider_subtitle_id: string | null;
  provider_file_id: string | null;
  release_name: string | null;
  score: number | null;
  present: number;
}

function mapTrack(row: TrackRow): SubtitleTrack {
  return {
    id: row.id,
    mediaFileId: row.media_file_id,
    kind: row.kind,
    path: row.path,
    streamIndex: row.stream_index,
    language: row.language,
    format: row.format,
    title: row.title,
    forced: !!row.forced,
    default: !!row.is_default,
    hearingImpaired: !!row.hearing_impaired,
    origin: row.origin,
    providerId: row.provider_id,
    providerSubtitleId: row.provider_subtitle_id,
    providerFileId: row.provider_file_id,
    releaseName: row.release_name,
    score: row.score,
    present: !!row.present,
  };
}
