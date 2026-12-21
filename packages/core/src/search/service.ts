import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import type { ConfigService } from "../catalog/config.js";
import type { CatalogService, EpisodeRow, LibraryItem } from "../catalog/items.js";
import type { IndexerService } from "../indexers/service.js";
import type { MetadataService } from "../metadata/service.js";
import type { SettingsStore } from "../lib/settings.js";
import type { IndexerResult } from "../indexers/types.js";
import { evaluateRelease, type EvaluationResult } from "../evaluation/engine.js";
import type { EpisodeTarget } from "../evaluation/matcher.js";
import { toParsedRelease } from "../indexers/release.js";
import { resolveQuality } from "../quality/definitions.js";
import type { CustomFormat } from "../quality/customFormats.js";
import type { QualityProfile } from "../quality/profiles.js";
import type { ParsedRelease } from "../release/types.js";
import { isEpisodicKind, usesAbsoluteNumbering, usesAnimeAudioPolicy } from "../modules/kinds.js";

export interface SearchHit {
  release: ParsedRelease;
  raw: IndexerResult;
  evaluation: EvaluationResult;
}

export interface SearchResponse {
  itemId: string;
  title: string;
  hits: SearchHit[];
  errors: { indexer: string; error: string }[];
  searchedAt: number;
}

type ReleaseProfileRules = {
  requiredTerms?: string[];
  ignoredTerms?: string[];
  preferredGroups?: string[];
  blockedGroups?: string[];
  audioPolicy?: import("../evaluation/audioPolicy.js").AudioPolicy;
  allowUnverifiedAudio?: boolean;
  preferredSources?: string[];
  preferredCodecs?: string[];
} | null;

/** A release from an announcement evaluated against one library item. */
export interface AnnouncedReleaseEvaluation {
  item: LibraryItem;
  evaluation: EvaluationResult;
  /** Episode target the release was evaluated against (series/anime only). */
  target: EpisodeTarget | null;
  episodeIds: string[];
  season?: number;
  /** Human label such as "S06E08" or "complete series". */
  label: string;
}

/** Newest aired missing episode → its whole season's missing episode list. */
export function selectLatestMissing(
  episodes: { seasonNumber: number; episodeNumber: number; airDate: number | null }[],
): { season: number; episodes: number[] } | null {
  if (episodes.length === 0) return null;
  const latest = [...episodes].sort(
    (a, b) => (b.airDate ?? 0) - (a.airDate ?? 0) || b.seasonNumber - a.seasonNumber || b.episodeNumber - a.episodeNumber,
  )[0]!;
  return {
    season: latest.seasonNumber,
    episodes: episodes
      .filter((episode) => episode.seasonNumber === latest.seasonNumber)
      .map((episode) => episode.episodeNumber)
      .sort((a, b) => a - b),
  };
}

/**
 * Release search: runs indexer queries for an item, parses + evaluates every
 * result through the centralized engine, persists decisions for the debugger,
 * and returns ranked, fully explained hits.
 */
export class SearchService {
  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      catalog: CatalogService;
      config: ConfigService;
      indexers: IndexerService;
      metadata?: MetadataService;
      settings?: SettingsStore;
    },
  ) {}

  async searchForItem(
    itemId: string,
    opts: {
      manual?: boolean;
      season?: number;
      episode?: number;
      /**
       * auto    – newest aired missing episode (scheduled/automatic behaviour)
       * series  – complete-series/batch packs only
       * season  – every release in one season, including season packs
       * episode – one specific episode, no packs
       */
      scope?: "auto" | "series" | "season" | "episode";
      limit?: number;
    } = {},
  ): Promise<SearchResponse> {
    const item = await this.deps.catalog.get(itemId);
    const { profile, formats, releaseProfile } = await this.evaluationSetup(item);
    const kind = item.kind;

    let episodes:
      | {
          season: number;
          episodes: number[];
          absoluteNumbers?: Map<number, { season: number; episode: number }>;
          seasonOffsets?: Map<number, number>;
          seasonPackAllowed?: boolean;
          completeSeriesAllowed?: boolean;
        }
      | undefined;
    let absoluteEpisode: number | undefined;
    if (isEpisodicKind(kind)) {
      const scope = opts.scope ?? "auto";
      if (scope === "series") {
        // Manual whole-series search: complete-series/batch packs only.
        const allEpisodes = await this.deps.catalog.episodes(itemId);
        const firstSeason = allEpisodes.length ? Math.min(...allEpisodes.map((e) => e.seasonNumber)) : 1;
        episodes = { season: firstSeason, episodes: [], seasonPackAllowed: false, completeSeriesAllowed: true };
      } else if (scope === "season") {
        // Manual season search: every release for the season, packs included.
        const season = opts.season;
        if (season !== undefined) {
          const allEpisodes = await this.deps.catalog.episodes(itemId);
          const seasonEpisodes = allEpisodes.filter((e) => e.seasonNumber === season);
          episodes = {
            season,
            episodes: seasonEpisodes.map((e) => e.episodeNumber),
            absoluteNumbers: usesAbsoluteNumbering(kind) ? await this.deps.catalog.absoluteMap(itemId) : undefined,
            seasonOffsets: usesAbsoluteNumbering(kind) ? await this.deps.catalog.seasonOffsets(itemId) : undefined,
            seasonPackAllowed: true,
            completeSeriesAllowed: false,
          };
        }
      } else if (scope === "episode" || (opts.season !== undefined && opts.episode !== undefined)) {
        const offsets = usesAbsoluteNumbering(kind) ? await this.deps.catalog.seasonOffsets(itemId) : undefined;
        episodes = { season: opts.season!, episodes: [opts.episode!], seasonOffsets: offsets, seasonPackAllowed: false, completeSeriesAllowed: false };
        if (usesAbsoluteNumbering(kind)) {
          const row = await this.deps.db.raw.get<{ absolute_number: number | null }>(
            `SELECT absolute_number FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
            [itemId, opts.season, opts.episode],
          );
          absoluteEpisode = row?.absolute_number ?? (offsets ? (offsets.get(opts.season!) ?? 0) + opts.episode! : undefined);
        }
      } else {
        // Whole-series search: search for the next aired monitored missing
        // episode, which is what an automatic search does per cycle.
        const now = Date.now();
        const allEpisodes = await this.deps.catalog.episodes(itemId);
        const missing = allEpisodes.filter(
          (e) => e.monitored && !e.hasFile && (e.airDate === null || e.airDate <= now),
        );
        if (missing.length > 0) {
          // Prefer the most recently aired missing episode. A long-running show
          // with a backlog must not keep chasing season 1 while a new episode
          // has just aired.
          const target = selectLatestMissing(missing)!;
          const season = target.season;
          const eps = target.episodes;
          const absoluteNumbers = usesAbsoluteNumbering(kind) ? await this.deps.catalog.absoluteMap(itemId) : undefined;
          const seasonOffsets = usesAbsoluteNumbering(kind) ? await this.deps.catalog.seasonOffsets(itemId) : undefined;
          const seasonEpisodes = allEpisodes.filter((e) => e.seasonNumber === season);
          const seasonMissing = missing.filter((e) => e.seasonNumber === season);
          episodes = {
            season,
            episodes: eps,
            absoluteNumbers,
            seasonOffsets,
            // A full-season release is only wanted when the entire season is missing.
            seasonPackAllowed: seasonEpisodes.length > 0 && seasonMissing.length === seasonEpisodes.length,
            // A complete-series/batch release is only wanted when nothing is on disk.
            completeSeriesAllowed: allEpisodes.length > 0 && missing.length === allEpisodes.length,
          };
          if (usesAbsoluteNumbering(kind)) {
            // The search term should use whichever numbering the provider wants
            // (absolute), while matching still accepts fan season numbering.
            absoluteEpisode = (seasonOffsets?.get(season) ?? 0) + eps[0]!;
          }
        } else {
          // Nothing aired and missing. Without an episode target a title-only
          // match would accept every episode release (unaired or duplicate);
          // use an empty target so nothing matches until something airs.
          episodes = { season: 0, episodes: [], seasonPackAllowed: false, completeSeriesAllowed: false };
        }
      }
    }

    const { results, errors } = await this.deps.indexers.search(kind, {
      query: item.title,
      mediaType: kind,
      imdbId: item.imdbId ?? undefined,
      tvdbId: item.tvdbId ?? undefined,
      tmdbId: item.tmdbId ?? undefined,
      season: opts.scope === "series" ? undefined : episodes?.season,
      episode: opts.scope === "season" || opts.scope === "series" ? undefined : episodes?.episodes[0],
      absoluteEpisode: usesAbsoluteNumbering(kind) ? absoluteEpisode : undefined,
      packType: opts.scope === "series" ? "series" : opts.scope === "season" ? "season" : undefined,
      limit: opts.limit ?? 100,
    });

    const knownTitles = await this.knownTitles(item);
    const hits: SearchHit[] = [];
    const decisions: { hit: SearchHit; parsed: ParsedRelease }[] = [];
    for (const raw of results) {
      const release = toParsedRelease(raw, knownTitles);
      if (!release.cleanTitle) continue;
      const evaluation = evaluateRelease({
        candidate: { release, indexerId: raw.indexerId, indexerPriority: raw.indexerPriority, ageDays: (Date.now() - raw.publishDate) / 86_400_000 },
        mediaType: kind,
        title: { titles: knownTitles, year: item.year },
        episodes,
        profile: profile ?? { id: "none", name: "Any", items: [], cutoffQualityId: null, upgradeAllowed: false, minSizeMb: null, maxSizeMb: null, customFormatScores: {} },
        customFormats: formats,
        releaseProfile,
        options: { allowUnverifiedAudio: releaseProfile?.allowUnverifiedAudio },
      });
      const hit = { release, raw, evaluation };
      hits.push(hit);
      decisions.push({ hit, parsed: release });
    }

    // Persist decisions for the debugger and history (bounded by caller rate).
    await this.persistDecisions(itemId, episodes?.season, decisions);
    // A whole-series search is about packs; hide single episodes instead of
    // returning dozens of rows that can never match that scope.
    const visible = opts.scope === "series"
      ? hits.filter((h) => h.release.isCompleteSeries || h.release.isBatch || h.release.isSeasonPack)
      : hits;
    visible.sort((a, b) => {
      if (a.evaluation.accepted !== b.evaluation.accepted) return a.evaluation.accepted ? -1 : 1;
      return b.evaluation.score - a.evaluation.score;
    });
    return { itemId, title: item.title, hits: visible, errors, searchedAt: Date.now() };
  }

  /**
   * Evaluates an announced release against the monitored-missing target the
   * release describes (episode, season pack or complete series). The same
   * quality profile, custom formats and release profile as a normal search are
   * applied, so announcements can never bypass library rules.
   */
  async evaluateAnnouncedRelease(itemId: string, release: ParsedRelease): Promise<AnnouncedReleaseEvaluation | null> {
    const item = await this.deps.catalog.get(itemId);
    if (!item.monitored) return null;
    const target = await this.announcedTarget(item, release);
    if (!target) return null;
    const { profile, formats, releaseProfile } = await this.evaluationSetup(item);
    const knownTitles = await this.knownTitles(item);
    const evaluation = evaluateRelease({
      candidate: {
        release,
        indexerId: release.indexerId,
        ageDays: release.publishDate ? (Date.now() - release.publishDate) / 86_400_000 : 0,
      },
      mediaType: item.kind,
      title: { titles: knownTitles, year: item.year },
      episodes: target.episodes ?? undefined,
      profile: profile ?? {
        id: "none",
        name: "Any",
        items: [],
        cutoffQualityId: null,
        upgradeAllowed: false,
        minSizeMb: null,
        maxSizeMb: null,
        customFormatScores: {},
      },
      customFormats: formats,
      releaseProfile,
      options: { allowUnverifiedAudio: releaseProfile?.allowUnverifiedAudio },
    });
    return {
      item,
      evaluation,
      target: target.episodes,
      episodeIds: target.episodeIds,
      season: target.season,
      label: target.label,
    };
  }

  /**
   * The target implied by an announcement itself. Only monitored and missing
   * episodes qualify, so an announcement for an episode already on disk (or not
   * monitored) is ignored instead of being grabbed as a duplicate. Air dates do
   * not apply: catching a release announced before its scheduled air date is
   * exactly what announcements exist for.
   */
  private async announcedTarget(
    item: LibraryItem,
    release: ParsedRelease,
  ): Promise<{ episodes: EpisodeTarget | null; episodeIds: string[]; season?: number; label: string } | null> {
    if (item.kind === "movie") {
      if (release.mediaType !== "movie") return null;
      const existing = await this.deps.db.raw.get<{ path: string }>(
        `SELECT path FROM media_files WHERE item_id = ? AND status != 'missing' LIMIT 1`,
        [item.id],
      );
      if (existing) return null;
      return { episodes: null, episodeIds: [], label: item.title };
    }

    const all = await this.deps.catalog.episodes(item.id);
    if (all.length === 0) return null;
    const missing = all.filter((e) => e.monitored && !e.hasFile);
    if (missing.length === 0) return null;

    if (release.isCompleteSeries || release.isBatch || release.isSeasonPack) {
      const season = release.isCompleteSeries ? undefined : release.season;
      if (season === undefined && !release.isCompleteSeries) return null;
      const scopeAll = season === undefined ? all : all.filter((e) => e.seasonNumber === season);
      const scopeMissing = season === undefined ? missing : missing.filter((e) => e.seasonNumber === season);
      if (scopeMissing.length === 0) return null;
      const target: EpisodeTarget = {
        season: season ?? scopeMissing[0]!.seasonNumber,
        episodes: scopeMissing.map((e) => e.episodeNumber),
        seasonPackAllowed: !release.isCompleteSeries && scopeMissing.length === scopeAll.length,
        completeSeriesAllowed: release.isCompleteSeries && missing.length === all.length,
      };
      if (usesAbsoluteNumbering(item.kind)) {
        target.absoluteNumbers = await this.deps.catalog.absoluteMap(item.id);
        target.seasonOffsets = await this.deps.catalog.seasonOffsets(item.id);
      }
      return {
        episodes: target,
        episodeIds: scopeMissing.map((e) => e.id),
        season: target.season,
        label: release.isCompleteSeries ? "complete series" : `S${String(season).padStart(2, "0")} pack`,
      };
    }

    const matched: EpisodeRow[] = [];
    for (const episode of release.episodes) {
      let row: EpisodeRow | undefined;
      if (release.season !== undefined) {
        row = missing.find((e) => e.seasonNumber === release.season && e.episodeNumber === episode);
      }
      if (!row) row = missing.find((e) => e.absoluteNumber === episode);
      // Unmarked single-episode releases ("Show 03") usually belong to season 1.
      if (!row) row = missing.find((e) => e.seasonNumber === 1 && e.episodeNumber === episode);
      if (row && !matched.some((e) => e.id === row!.id)) matched.push(row);
    }
    if (matched.length === 0) return null;
    const season = matched[0]!.seasonNumber;
    const target: EpisodeTarget = {
      season,
      episodes: matched.filter((e) => e.seasonNumber === season).map((e) => e.episodeNumber),
      seasonPackAllowed: false,
      completeSeriesAllowed: false,
    };
    if (usesAbsoluteNumbering(item.kind)) {
      target.absoluteNumbers = await this.deps.catalog.absoluteMap(item.id);
      target.seasonOffsets = await this.deps.catalog.seasonOffsets(item.id);
    }
    return {
      episodes: target,
      episodeIds: matched.map((e) => e.id),
      season,
      label: `S${String(season).padStart(2, "0")}E${target.episodes.map((e) => String(e).padStart(2, "0")).join(", E")}`,
    };
  }

  /** Profiles, formats and release rules shared by searches and announcements. */
  private async evaluationSetup(item: LibraryItem): Promise<{
    profile: QualityProfile | undefined;
    formats: CustomFormat[];
    releaseProfile: ReleaseProfileRules;
  }> {
    const profiles = await this.deps.config.qualityProfiles();
    const profile = profiles.find((p) => p.id === item.qualityProfileId) ?? profiles.find((p) => p.items.length === 0);
    const formats = await this.deps.config.customFormats();
    let releaseProfile = await this.releaseProfileFor(item);
    if (usesAnimeAudioPolicy(item.kind) && this.deps.settings && (!releaseProfile?.audioPolicy || releaseProfile.audioPolicy === "any")) {
      const settings = await this.deps.settings.load();
      releaseProfile = {
        ...(releaseProfile ?? {}),
        audioPolicy: settings.anime.audioPolicy,
        allowUnverifiedAudio: settings.anime.allowUnverifiedAudio,
      };
    }
    return { profile, formats, releaseProfile };
  }

  /**
   * Library title plus provider aliases (romanizations, original titles).
   * Fetched through the metadata service, so it is cached and deduplicated;
   * this is what lets "Sousou no Frieren" releases match a library entry
   * titled "Frieren: Beyond Journey's End".
   */
  private async knownTitles(item: LibraryItem): Promise<string[]> {
    const titles = new Set<string>([item.title]);
    if (!this.deps.metadata) return [...titles];
    try {
      const meta = item.kind === "movie"
        ? await this.deps.metadata.getMovie({ tmdb: item.tmdbId ?? undefined, tvdb: item.tvdbId ?? undefined, imdb: item.imdbId ?? undefined }, "matching")
        : await this.deps.metadata.getSeries({ tmdb: item.tmdbId ?? undefined, tvdb: item.tvdbId ?? undefined, imdb: item.imdbId ?? undefined }, "matching");
      if (meta) {
        if (meta.originalTitle) titles.add(meta.originalTitle);
        for (const t of meta.alternateTitles ?? []) if (t.title) titles.add(t.title);
      }
    } catch {
      /* metadata unavailable: title-only matching still works */
    }
    return [...titles];
  }

  private async releaseProfileFor(item: LibraryItem): Promise<ReleaseProfileRules> {
    if (!item.releaseProfileId) return null;
    const row = await this.deps.db.raw.get<Record<string, unknown>>(`SELECT * FROM release_profiles WHERE id = ?`, [item.releaseProfileId]);
    if (!row) return null;
    const policyRaw = String(row.audio_policy ?? "any");
    const audioPolicy = policyRaw.startsWith("{") ? JSON.parse(policyRaw) : (policyRaw as "any");
    return {
      requiredTerms: row.required_terms ? JSON.parse(String(row.required_terms)) : [],
      ignoredTerms: row.ignored_terms ? JSON.parse(String(row.ignored_terms)) : [],
      preferredGroups: row.preferred_groups ? JSON.parse(String(row.preferred_groups)) : [],
      blockedGroups: row.blocked_groups ? JSON.parse(String(row.blocked_groups)) : [],
      audioPolicy,
      allowUnverifiedAudio: !!row.allow_unverified_audio,
      preferredSources: row.preferred_sources ? JSON.parse(String(row.preferred_sources)) : [],
      preferredCodecs: row.preferred_codecs ? JSON.parse(String(row.preferred_codecs)) : [],
    };
  }

  private async persistDecisions(
    itemId: string,
    season: number | undefined,
    decisions: { hit: SearchHit; parsed: ParsedRelease }[],
  ): Promise<void> {
    if (decisions.length === 0) return;
    const now = Date.now();
    await this.deps.db.raw.transaction(async () => {
      for (const { hit, parsed } of decisions.slice(0, 300)) {
        const q = resolveQuality(parsed);
        await this.deps.db.raw.run(
          `INSERT INTO release_decisions (id, item_id, episode_id, version_id, source, indexer_id, release, score, accepted, reasons, created_at)
           VALUES (?, ?, NULL, NULL, ?, ?, ?, ?, ?, ?, ?)`,
          [
            `${now.toString(36)}${Math.random().toString(36).slice(2, 10)}`,
            itemId,
            "search",
            hit.raw.indexerId,
            JSON.stringify({ title: parsed.title, size: parsed.sizeBytes, quality: q.name, season, episodes: parsed.episodes, releaseGroup: parsed.releaseGroup, audio: parsed.audioLanguages }),
            hit.evaluation.score,
            hit.evaluation.accepted ? 1 : 0,
            JSON.stringify(hit.evaluation.reasons),
            now,
          ],
        );
      }
    });
  }
}
