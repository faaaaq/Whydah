import { copyFile, mkdir, link, readdir, rename, rm, stat, unlink } from "node:fs/promises";
import { basename, dirname, extname, join, relative, resolve, sep } from "node:path";
import type { Db } from "../db/index.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import { badRequest, WhydahError } from "../lib/errors.js";
import type { EventBus } from "../lib/events.js";
import type { CatalogService } from "../catalog/items.js";
import type { ConfigService } from "../catalog/config.js";
import { planEpisodePath, planMoviePath, type NamingConfig, type NamingContext } from "./naming.js";
import { parseReleaseName } from "../release/parser.js";
import { resolutionFromDimensions, type AnalysisResult } from "../scan/analyzer.js";
import { animeEpisodePairs } from "./anime.js";
import { isEpisodicKind, usesAbsoluteNumbering, usesAnimeAudioPolicy } from "../modules/kinds.js";
import { animeAudioVerdict } from "./audio.js";
import { SUBTITLE_EXTENSIONS } from "./extensions.js";
import { extractEpisodeTitle, matchEpisodeByTitle } from "./episode-title.js";
import { normalizeTitle } from "../evaluation/matcher.js";

export type ImportMode = "hardlink" | "copy" | "move";

/**
 * Import: move/copy/hardlink a completed download into the library with the
 * configured naming, atomically where possible, recording file history.
 *
 * Safety rules (spec §16): never overwrite an existing library file unless the
 * import is an explicit upgrade; every path is validated to stay inside the
 * root folder; deletion only happens for sources the user opted into
 * (`removeSource`), never as a side effect.
 */
export class ImportService {
  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      events?: EventBus;
      catalog: CatalogService;
      config: ConfigService;
      /** ffprobe-backed analysis, so naming uses real video properties. */
      analyzer?: { analyze(path: string, opts?: { timeoutMs?: number }): Promise<AnalysisResult> };
      /** Global anime audio policy, enforced against real audio tracks. */
      animeAudio?: () => Promise<{ policy: string; allowUnverified: boolean }>;
    },
  ) {}

  async namingConfigFor(rootFolderId: string | null): Promise<NamingConfig> {
    const roots = await this.deps.config.rootFolders();
    const root = roots.find((r) => r.id === rootFolderId);
    const configs = await this.deps.config.namingConfigs();
    const preset = configs.find((c) => c.preset === (root?.namingPreset ?? "plex")) ?? configs[0];
    if (!preset) throw new WhydahError("no_naming", "No naming configuration is defined", { status: 400 });
    return {
      movieFolder: String(preset.movie_folder ?? "{Movie Title} ({Release Year})"),
      movieFile: String(preset.movie_file ?? "{Movie Title} ({Release Year}) [{Quality Full}]"),
      editionSuffix: String(preset.edition_suffix ?? ""),
      seriesFolder: String(preset.series_folder ?? "{Series Title} ({Release Year})"),
      seasonFolder: String(preset.season_folder ?? "Season {season}"),
      episodeFile: String(preset.episode_file ?? "{Series Title} - S{season:00}E{episode:00}"),
      multiEpisodeFile: String(preset.multi_episode_file ?? "{Series Title} - S{season:00}E{episode:00}-E{episodeEnd:00}"),
      specialsFolder: String(preset.specials_folder ?? "Specials"),
    };
  }

  /** Imports one downloaded file into the library. */
  async importFile(input: {
    sourcePath: string;
    itemId: string;
    episodeIds?: string[];
    versionId?: string | null;
    mode: ImportMode;
    removeSource?: boolean;
    isUpgrade?: boolean;
    /** Manual import: trust the chosen episode even when the filename has SxxEyy. */
    forceEpisodeIds?: boolean;
    /** Manual import: filenames without a season marker (e.g. "Show - 01"). */
    seasonOverride?: number;
    /** Automatic anime downloads: reject files whose real audio tracks fail the policy. */
    enforceAnimeAudio?: boolean;
  }): Promise<{ path: string; action: "hardlink" | "copy" | "move" }> {
    const item = await this.deps.catalog.get(input.itemId);
    const roots = await this.deps.config.rootFolders();
    const root = roots.find((r) => r.id === item.rootFolderId);
    if (!root) throw badRequest(`Item "${item.title}" has no root folder configured`);
    const naming = await this.namingConfigFor(item.rootFolderId);

    const srcStat = await stat(input.sourcePath);
    if (!srcStat.isFile()) throw badRequest("Source is not a file");

    // Probe the real file before naming: resolution, HDR and codecs from
    // ffprobe take precedence over release-name guesses. Failure falls back
    // to the parsed name so an import is never blocked by a bad probe.
    let analysis: AnalysisResult | null = null;
    if (this.deps.analyzer) {
      analysis = await this.deps.analyzer.analyze(input.sourcePath, { timeoutMs: 60_000 }).catch((err: Error) => {
        this.deps.logger.warn({ err, path: input.sourcePath }, "media analysis failed; falling back to release-name naming");
        return null;
      });
    }
    const probed = analysis
      ? {
          resolution: resolutionFromDimensions(analysis.width, analysis.height),
          videoDynamicRange: probedDynamicRange(analysis.hdr),
          videoCodec: analysis.videoCodec ?? undefined,
          audioCodec: analysis.audio[0]?.codec ?? undefined,
          audioChannels: analysis.audio[0]?.channelLayout ?? (analysis.audio[0]?.channels ? String(analysis.audio[0].channels) : undefined),
        }
      : {};

    const parsed = parseReleaseName(input.sourcePath);
    if (input.seasonOverride !== undefined && parsed.season === undefined) parsed.season = input.seasonOverride;

    // Automatic anime downloads: verify the actual audio tracks. Name-based
    // evidence is only a fallback when the file has no language tags.
    if (input.enforceAnimeAudio && usesAnimeAudioPolicy(item.kind) && analysis && this.deps.animeAudio) {
      const config = await this.deps.animeAudio().catch(() => null);
      if (config && config.policy !== "any") {
        const verdict = animeAudioVerdict(analysis.audioLanguages, parsed.audioLanguages, config, input.sourcePath);
        if (!verdict.satisfied) {
          throw new WhydahError("anime_audio_rejected", `${verdict.reason} (verified from the downloaded file)`, {
            status: 409,
            details: verdict,
          });
        }
      }
    }
    let episodes = input.episodeIds?.length ? await this.episodesById(input.episodeIds) : [];
    // A season-pack/folder contains one file per episode; the filename is more
    // specific than the pack-level decision, so resolve each file to its own
    // episode(s) before naming and linking.
    if (!input.forceEpisodeIds && isEpisodicKind(item.kind) && parsed.season !== undefined && parsed.episodes.length > 0) {
      const own = await this.episodesByNumbers(item.id, parsed.season, parsed.episodes);
      if (own.length > 0) episodes = own;
    }
    // Anime releases frequently use absolute numbering ("Show - 27") or a fan
    // season label that differs from the provider's seasons. Map through the
    // provider's absolute numbers before falling back to S00 naming.
    if (!input.forceEpisodeIds && usesAbsoluteNumbering(item.kind) && episodes.length === 0 && parsed.episodes.length > 0) {
      const [absoluteMap, seasonOffsets] = await Promise.all([
        this.deps.catalog.absoluteMap(item.id),
        this.deps.catalog.seasonOffsets(item.id),
      ]);
      const mapped = [];
      for (const pair of animeEpisodePairs(parsed, absoluteMap, seasonOffsets)) {
        mapped.push(...(await this.episodesByNumbers(item.id, pair.season, [pair.episode])));
      }
      if (mapped.length > 0) episodes = mapped;
    }
    // If the file carries a recognizable episode name, it is stronger evidence
    // than a possibly-wrong SxxEyy number (common in repacks). Only a unique,
    // confident match overrides the parsed numbering.
    if (!input.forceEpisodeIds && isEpisodicKind(item.kind) && parsed.episodes.length <= 1) {
      const candidates: string[] = [];
      const fromFile = extractEpisodeTitle(basename(input.sourcePath));
      if (fromFile) candidates.push(fromFile);
      for (const title of analysis?.titles ?? []) {
        candidates.push(extractEpisodeTitle(title) ?? title);
      }
      const filtered = candidates.filter((candidate) => normalizeTitle(candidate) !== normalizeTitle(item.title));
      if (filtered.length > 0) {
        const rows = await this.deps.db.raw.all<{ id: string; season_number: number; episode_number: number; title: string | null }>(
          `SELECT id, season_number, episode_number, title FROM episodes WHERE item_id = ? AND title IS NOT NULL`,
          [item.id],
        );
        const matched = matchEpisodeByTitle(
          filtered,
          rows.map((row) => ({ id: row.id, season: row.season_number, episode: row.episode_number, title: row.title ?? "" })),
        );
        if (matched && !episodes.some((episode) => episode.id === matched.episode.id)) {
          this.deps.logger.info(
            {
              item: item.title,
              file: basename(input.sourcePath),
              candidate: matched.candidate,
              matchedTitle: matched.title,
              from: episodes.map((episode) => `${episode.seasonNumber}x${episode.episodeNumber}`),
              to: `${matched.episode.season}x${matched.episode.episode}`,
            },
            "episode title matched a different episode; correcting numbering",
          );
          episodes = await this.episodesById([matched.episode.id]);
        }
      }
    }

    let ctx: NamingContext;
    if (item.kind === "movie") {
      const versions = await this.deps.catalog.versions(item.id);
      const version = input.versionId ? versions.find((v) => v.id === input.versionId) : undefined;
      ctx = {
        title: item.title,
        year: item.year,
        edition: version?.name ?? null,
        imdbId: item.imdbId,
        tmdbId: item.tmdbId,
        release: parsed,
        ...probed,
      };
    } else {
      const first = episodes[0];
      ctx = {
        title: item.title,
        year: item.year,
        tvdbId: item.tvdbId,
        season: first?.seasonNumber ?? parsed.season ?? 0,
        episode: first?.episodeNumber ?? parsed.episodes[0] ?? 0,
        episodeEnd: episodes.length > 1 ? episodes[episodes.length - 1]!.episodeNumber : undefined,
        episodeTitle: first?.title ?? null,
        absolute: first?.absoluteNumber ?? parsed.absoluteEpisodes[0] ?? null,
        release: parsed,
        ...probed,
      };
    }
    const plan = item.kind === "movie" ? planMoviePath(ctx, naming) : planEpisodePath(ctx, naming);
    const ext = /\.[A-Za-z0-9]{2,5}$/.exec(input.sourcePath)?.[0] ?? ".mkv";
    const plannedDir = resolve(root.path, plan.folder);
    const existingDir = await this.existingTargetDir(item.id, item.kind, {
      rootPath: resolve(root.path),
      plannedDir,
      season: item.kind === "movie" ? undefined : ctx.season,
      episode: item.kind === "movie" ? undefined : ctx.episode,
      versionId: input.versionId ?? null,
    });
    const targetDir = existingDir ?? plannedDir;
    const targetPath = resolve(targetDir, `${plan.fileName}${ext}`);
    // Path traversal guard: the destination must stay inside the root folder.
    const rootResolved = resolve(root.path);
    if (!targetPath.startsWith(rootResolved + sep) && targetPath !== rootResolved) {
      throw new WhydahError("path_escape", `Refusing to write outside root folder: ${targetPath}`, { status: 400 });
    }
    await mkdir(dirname(targetPath), { recursive: true });

    const existing = await stat(targetPath).catch(() => null);
    if (existing && !input.isUpgrade) {
      throw new WhydahError("conflict", `Target file already exists: ${relative(rootResolved, targetPath)}`, { status: 409 });
    }
    let action: "hardlink" | "copy" | "move";
    try {
      action = await this.transfer(input.sourcePath, targetPath, input.mode, existing !== null);
    } catch (err) {
      const code = (err as NodeJS.ErrnoException).code;
      // Downloads run as a different uid than the app. Linux protected_hardlinks
      // rejects cross-owner links with EPERM even on the same filesystem, so a
      // hardlink failure must degrade to a copy just like EXDEV.
      if (input.mode === "hardlink" && (code === "EXDEV" || code === "EPERM" || code === "EACCES" || code === "EMLINK" || code === "ENOTSUP")) {
        this.deps.logger.info({ source: input.sourcePath, code }, "hardlink unavailable; copying instead");
        action = await this.transfer(input.sourcePath, targetPath, "copy", existing !== null);
      } else {
        throw err;
      }
    }

    // Bring matching external subtitles along, renamed so Plex/Jellyfin attach
    // them to this exact episode/movie (anime releases often ship .ass/.srt).
    await this.importSidecars(input.sourcePath, targetPath, input.mode);

    const now = Date.now();
    const mediaFileId = ulid();
    await this.deps.db.raw.transaction(async () => {
      const prior = await this.deps.db.raw.get<{ id: string }>(`SELECT id FROM media_files WHERE path = ?`, [targetPath]);
      if (prior) {
        await this.deps.db.raw.run(
          `UPDATE media_files SET size = ?, mtime = ?, item_id = ?, episode_id = ?, version_id = ?, status = 'ok', last_seen_at = ? WHERE id = ?`,
          [srcStat.size, Math.floor(srcStat.mtimeMs), item.id, episodes[0]?.id ?? null, input.versionId ?? null, now, prior.id],
        );
      } else {
        await this.deps.db.raw.run(
          `INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, version_id, kind, parsed_release, status, added_at, last_seen_at)
           VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, 'ok', ?, ?)`,
          [mediaFileId, targetPath, srcStat.size, Math.floor(srcStat.mtimeMs), item.id, episodes[0]?.id ?? null, input.versionId ?? null, item.kind, JSON.stringify(parsed), now, now],
        );
      }
      for (const ep of episodes) await this.deps.catalog.setHasFile(ep.id, true);
      await this.deps.db.raw.run(
        `INSERT INTO file_history (id, media_file_id, action, from_path, to_path, reason, at) VALUES (?, ?, 'imported', ?, ?, ?, ?)`,
        [mediaFileId, mediaFileId, input.sourcePath, targetPath, `${action} import (${item.title})`, now],
      );
      await this.deps.db.raw.run(
        `INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, 'info', 'import', ?, ?, ?)`,
        [ulid(), now, input.isUpgrade ? "Upgraded media" : "Imported media", `${item.title} → ${relative(rootResolved, targetPath)}`, item.id],
      );
    });
    await this.deps.events?.emit("media.imported", { mediaFileId, itemId: item.id, path: targetPath, upgrade: !!input.isUpgrade });

    if (input.removeSource) {
      await unlink(input.sourcePath).catch((err) => this.deps.logger.warn({ err, path: input.sourcePath }, "could not remove source after import"));
    }
    return { path: targetPath, action };
  }

  /** Imports every video file found under a completed download's content path. */
  async importDirectory(input: {
    contentPath: string;
    itemId: string;
    episodeIds?: string[];
    versionId?: string | null;
    mode: ImportMode;
    removeSource?: boolean;
    videoExtensions: string[];
    forceEpisodeIds?: boolean;
    seasonOverride?: number;
    enforceAnimeAudio?: boolean;
  }): Promise<{ imported: { path: string; action: string }[]; skipped: string[] }> {
    const { readdir } = await import("node:fs/promises");
    const st = await stat(input.contentPath);
    const files: string[] = [];
    const collect = async (dir: string) => {
      for (const entry of await readdir(dir, { withFileTypes: true })) {
        const full = join(dir, entry.name);
        if (entry.isDirectory()) await collect(full);
        else if (input.videoExtensions.some((e) => entry.name.toLowerCase().endsWith(e))) files.push(full);
      }
    };
    if (st.isDirectory()) await collect(input.contentPath);
    else files.push(input.contentPath);
    const imported: { path: string; action: string }[] = [];
    const skipped: string[] = [];
    for (const file of files) {
      try {
        const result = await this.importFile({ ...input, sourcePath: file });
        imported.push({ path: result.path, action: result.action });
      } catch (err) {
        skipped.push(`${file}: ${(err as Error).message}`);
      }
    }
    if (input.removeSource && skipped.length === 0 && st.isDirectory()) {
      await rm(input.contentPath, { recursive: true, force: true }).catch(() => undefined);
    }
    return { imported, skipped };
  }

  private async existingTargetDir(
    itemId: string,
    kind: "movie" | "series" | "anime",
    opts: { rootPath: string; plannedDir: string; season?: number; episode?: number; versionId: string | null },
  ): Promise<string | null> {
    const rows = await this.deps.db.raw.all<{
      path: string; version_id: string | null; parsed_season: number | null; parsed_episode: number | null; added_at: number;
    }>(
      `SELECT path, version_id, parsed_season, parsed_episode, added_at FROM media_files
       WHERE item_id = ? AND status != 'missing' ORDER BY added_at DESC`,
      [itemId],
    );
    if (rows.length === 0) return null;

    if (kind === "movie") {
      const row = (opts.versionId ? rows.find((r) => r.version_id === opts.versionId) : undefined) ?? rows[0]!;
      const dir = dirname(row.path);
      return dir !== opts.rootPath && dir.startsWith(opts.rootPath + sep) ? dir : null;
    }

    const targetSeason = opts.season ?? 0;
    const targetEpisode = opts.episode ?? 0;
    const parsed = rows.map((row) => {
      const release = parseReleaseName(row.path);
      return {
        path: row.path,
        season: row.parsed_season ?? release.season,
        episode: row.parsed_episode ?? release.episodes[0],
        addedAt: row.added_at,
      };
    });
    const sameSeason = parsed.filter((row) => row.season === targetSeason && row.episode !== undefined);
    if (sameSeason.length > 0) {
      sameSeason.sort((a, b) => Math.abs((a.episode ?? 0) - targetEpisode) - Math.abs((b.episode ?? 0) - targetEpisode) || b.addedAt - a.addedAt);
      const dir = dirname(sameSeason[0]!.path);
      return dir !== opts.rootPath && dir.startsWith(opts.rootPath + sep) ? dir : null;
    }

    // No file for this season yet: keep the existing show folder and add the
    // planned season folder beneath it instead of creating a duplicate show.
    const recent = parsed[0]!;
    const rel = relative(opts.rootPath, recent.path);
    const parts = rel.split(sep).filter(Boolean);
    if (parts.length >= 2) {
      const showDir = resolve(opts.rootPath, parts[0]!);
      const dir = parts.length === 2 ? showDir : join(showDir, basename(opts.plannedDir));
      return dir !== opts.rootPath && dir.startsWith(opts.rootPath + sep) ? dir : null;
    }
    return null;
  }

  private async episodesById(ids: string[]): Promise<{ id: string; seasonNumber: number; episodeNumber: number; absoluteNumber: number | null; title: string | null }[]> {
    const out = [];
    for (const id of ids) {
      const row = await this.deps.db.raw.get<{ id: string; season_number: number; episode_number: number; absolute_number: number | null; title: string | null }>(
        `SELECT id, season_number, episode_number, absolute_number, title FROM episodes WHERE id = ?`,
        [id],
      );
      if (row) out.push({ id: row.id, seasonNumber: row.season_number, episodeNumber: row.episode_number, absoluteNumber: row.absolute_number, title: row.title });
    }
    return out.sort((a, b) => a.seasonNumber - b.seasonNumber || a.episodeNumber - b.episodeNumber);
  }

  private async episodesByNumbers(
    itemId: string,
    season: number,
    episodes: number[],
  ): Promise<{ id: string; seasonNumber: number; episodeNumber: number; absoluteNumber: number | null; title: string | null }[]> {
    if (episodes.length === 0) return [];
    const rows = await this.deps.db.raw.all<{ id: string; season_number: number; episode_number: number; absolute_number: number | null; title: string | null }>(
      `SELECT id, season_number, episode_number, absolute_number, title FROM episodes
       WHERE item_id = ? AND season_number = ? AND episode_number IN (${episodes.map(() => "?").join(",")})
       ORDER BY episode_number`,
      [itemId, season, ...episodes],
    );
    return rows.map((row) => ({
      id: row.id,
      seasonNumber: row.season_number,
      episodeNumber: row.episode_number,
      absoluteNumber: row.absolute_number,
      title: row.title,
    }));
  }

  /** Performs the file operation. Upgrade targets are moved aside first. */
  /** Finds subtitle sidecars for a video in its folder and common Subs folders. */
  private async discoverSidecars(sourcePath: string): Promise<string[]> {
    const base = basename(sourcePath, extname(sourcePath));
    const found: string[] = [];
    const collect = async (dir: string): Promise<void> => {
      const entries = await readdir(dir, { withFileTypes: true }).catch(() => []);
      for (const entry of entries) {
        if (!entry.isFile() || entry.name.startsWith(".")) continue;
        const ext = extname(entry.name).toLowerCase();
        if (!SUBTITLE_EXTENSIONS.has(ext)) continue;
        if (entry.name === `${base}${ext}` || entry.name.startsWith(`${base}.`)) found.push(join(dir, entry.name));
      }
    };
    const root = dirname(sourcePath);
    await collect(root);
    // Anime packs often keep subtitles in a sibling Subs/ directory.
    const entries = await readdir(root, { withFileTypes: true }).catch(() => []);
    for (const entry of entries) {
      if (entry.isDirectory() && /^(subs?|subtitles?)$/i.test(entry.name)) await collect(join(root, entry.name));
    }
    return [...new Set(found)];
  }

  /** Copies/moves sidecars next to the imported video with a Plex-style suffix. */
  private async importSidecars(sourcePath: string, targetPath: string, mode: ImportMode): Promise<void> {
    const targetBase = targetPath.slice(0, targetPath.length - extname(targetPath).length);
    const sourceBase = basename(sourcePath, extname(sourcePath));
    for (const sidecar of await this.discoverSidecars(sourcePath)) {
      const suffix = subtitleSuffix(basename(sidecar), sourceBase);
      if (!suffix) continue;
      const target = `${targetBase}${suffix}`;
      if (await stat(target).then(() => true, () => false)) continue;
      try {
        await this.transfer(sidecar, target, mode, false);
      } catch (err) {
        const code = (err as NodeJS.ErrnoException).code;
        if (mode === "hardlink" && (code === "EXDEV" || code === "EPERM" || code === "EACCES" || code === "EMLINK" || code === "ENOTSUP")) {
          await this.transfer(sidecar, target, "copy", false).catch((copyErr) =>
            this.deps.logger.warn({ err: copyErr, sidecar }, "could not import subtitle sidecar"),
          );
        } else {
          this.deps.logger.warn({ err, sidecar }, "could not import subtitle sidecar");
        }
      }
    }
  }

  private async transfer(source: string, target: string, mode: ImportMode, replace: boolean): Promise<"hardlink" | "copy" | "move"> {
    const backup = `${target}.whydah-old-${Date.now()}`;
    if (replace) await rename(target, backup);
    try {
      if (mode === "hardlink") {
        await link(source, target);
        return "hardlink";
      }
      if (mode === "copy") {
        const tmp = `${target}.part`;
        await copyFile(source, tmp);
        await rename(tmp, target);
        return "copy";
      }
      try {
        await rename(source, target);
      } catch (err) {
        if ((err as NodeJS.ErrnoException).code !== "EXDEV") throw err;
        const tmp = `${target}.part`;
        await copyFile(source, tmp);
        await rename(tmp, target);
        await unlink(source);
      }
      return "move";
    } catch (err) {
      if (replace) await rename(backup, target).catch(() => undefined);
      throw err;
    } finally {
      if (replace) await rm(backup, { force: true }).catch(() => undefined);
    }
  }
}

/** Authoritative SDR/HDR label from ffprobe colour metadata. */
function probedDynamicRange(hdr: string[]): string {
  if (hdr.includes("dolby_vision")) return "DV";
  if (hdr.includes("hdr10_plus")) return "HDR10+";
  if (hdr.includes("hdr10")) return "HDR10";
  if (hdr.includes("hlg")) return "HLG";
  return "SDR";
}

const SUBTITLE_LANGUAGES: Record<string, string> = {
  en: "en", eng: "en", english: "en",
  ja: "ja", jpn: "ja", japanese: "ja",
  es: "es", spa: "es", spanish: "es",
  fr: "fr", fre: "fr", fra: "fr", french: "fr",
  de: "de", ger: "de", deu: "de", german: "de",
  it: "it", ita: "it", italian: "it",
  pt: "pt", por: "pt", portuguese: "pt",
  ru: "ru", rus: "ru", russian: "ru",
  ko: "ko", kor: "ko", korean: "ko",
  zh: "zh", chi: "zh", zho: "zh", chinese: "zh",
};

const SUBTITLE_FLAGS = new Set(["forced", "sdh", "cc", "default", "foreign"]);

/** `.en.forced.srt` style suffix for a sidecar, or the bare extension. */
export function subtitleSuffix(name: string, videoBase: string): string | null {
  const ext = extname(name).toLowerCase();
  if (!SUBTITLE_EXTENSIONS.has(ext)) return null;
  if (name === `${videoBase}${ext}`) return ext;
  if (!name.startsWith(`${videoBase}.`)) return null;
  const tags = name.slice(videoBase.length + 1, name.length - ext.length).split(".").filter(Boolean);
  let language: string | undefined;
  const flags: string[] = [];
  for (const tag of tags) {
    const lower = tag.toLowerCase();
    if (!language && SUBTITLE_LANGUAGES[lower]) language = SUBTITLE_LANGUAGES[lower];
    else if (SUBTITLE_FLAGS.has(lower)) flags.push(lower);
  }
  const parts = [language, ...flags].filter((part): part is string => !!part);
  return parts.length ? `.${parts.join(".")}${ext}` : ext;
}
