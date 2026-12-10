import type { Db } from "../db/index.js";
import { ulid } from "../lib/ids.js";
import { notFound, badRequest } from "../lib/errors.js";
import { DEFAULT_PROFILES, type QualityProfile } from "../quality/profiles.js";
import { BUILTIN_CUSTOM_FORMATS, type CustomFormat } from "../quality/customFormats.js";
import { DEFAULT_QUALITIES } from "../quality/definitions.js";
import { DEFAULT_SEEDING_POLICIES, type SeedingPolicyDef } from "../seeding/policy.js";

export interface ReleaseProfileView {
  id: string;
  name: string;
  category: string;
  requiredTerms: string[];
  ignoredTerms: string[];
  preferredGroups: string[];
  blockedGroups: string[];
  audioPolicy: string;
  subtitleLanguage: string | null;
  allowUnverifiedAudio: boolean;
  preferredSources: string[];
  preferredCodecs: string[];
  batchPreference: string | null;
}

/**
 * Configuration repositories: root folders, quality definitions/profiles,
 * custom formats, release profiles, naming configs. These are plain data with
 * validation; the evaluation engine consumes them.
 */
export class ConfigService {
  constructor(private readonly db: Db) {}

  async rootFolders(): Promise<{ id: string; path: string; category: string; freeSpaceMinGb: number | null; quotaGb: number | null; namingPreset: string | null; capabilities: Record<string, unknown> | null }[]> {
    const rows = await this.db.raw.all<Record<string, unknown>>(`SELECT * FROM root_folders ORDER BY path`);
    return rows.map((r) => {
      let capabilities: Record<string, unknown> | null = null;
      if (r.capabilities) {
        try {
          capabilities = JSON.parse(String(r.capabilities));
        } catch {
          capabilities = null;
        }
      }
      return {
        id: String(r.id),
        path: String(r.path),
        category: String(r.category),
        freeSpaceMinGb: r.free_space_min_gb ? Number(r.free_space_min_gb) : null,
        quotaGb: r.quota_gb ? Number(r.quota_gb) : null,
        namingPreset: (r.naming_preset as string) ?? null,
        capabilities,
      };
    });
  }

  async saveRootFolder(input: { id?: string; path: string; category: string; freeSpaceMinGb?: number | null; quotaGb?: number | null; namingPreset?: string | null }): Promise<{ id: string }> {
    if (!input.path?.trim()) throw badRequest("Root folder path is required");
    if (!/^(\/|[A-Za-z]:[\\/])/.test(input.path)) throw badRequest("Root folder must be an absolute path");
    const id = input.id ?? ulid();
    await this.db.raw.run(
      `INSERT INTO root_folders (id, path, category, free_space_min_gb, quota_gb, naming_preset, capabilities) VALUES (?, ?, ?, ?, ?, ?, NULL)
       ON CONFLICT(id) DO UPDATE SET path = excluded.path, category = excluded.category, free_space_min_gb = excluded.free_space_min_gb, quota_gb = excluded.quota_gb, naming_preset = excluded.naming_preset, capabilities = NULL`,
      [id, input.path.trim(), input.category, input.freeSpaceMinGb ?? null, input.quotaGb ?? null, input.namingPreset ?? null],
    );
    return { id };
  }

  async saveRootCapabilities(id: string, capabilities: unknown): Promise<void> {
    await this.db.raw.run(`UPDATE root_folders SET capabilities = ? WHERE id = ?`, [JSON.stringify(capabilities), id]);
  }

  async deleteRootFolder(id: string): Promise<void> {
    const used = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM library_items WHERE root_folder_id = ?`, [id]);
    if ((used?.n ?? 0) > 0) throw badRequest(`Root folder is in use by ${used!.n} item(s)`);
    await this.db.raw.run(`DELETE FROM root_folders WHERE id = ?`, [id]);
  }

  async qualityDefinitions(): Promise<{ id: number; name: string; rank: number; minSizeMb: number; maxSizeMb: number }[]> {
    const rows = await this.db.raw.all<{ id: number; min_size_mb: number | null; max_size_mb: number | null }>(`SELECT id, min_size_mb, max_size_mb FROM quality_definitions`);
    const overrides = new Map(rows.map((r) => [r.id, r]));
    return DEFAULT_QUALITIES.map((q) => {
      const o = overrides.get(q.id);
      return { id: q.id, name: q.name, rank: q.rank, minSizeMb: o?.min_size_mb ?? q.minSizeMb, maxSizeMb: o?.max_size_mb ?? q.maxSizeMb };
    });
  }

  async saveQualityDefinition(id: number, patch: { minSizeMb?: number; maxSizeMb?: number }): Promise<void> {
    const base = DEFAULT_QUALITIES.find((q) => q.id === id);
    if (!base) throw notFound("Quality definition");
    await this.db.raw.run(
      `INSERT INTO quality_definitions (id, name, source, resolution, modifier, sort_order, min_size_mb, max_size_mb) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET min_size_mb = excluded.min_size_mb, max_size_mb = excluded.max_size_mb`,
      [id, base.name, null, null, null, base.rank, patch.minSizeMb ?? base.minSizeMb, patch.maxSizeMb ?? base.maxSizeMb],
    );
  }

  async qualityProfiles(): Promise<QualityProfile[]> {
    const rows = await this.db.raw.all<Record<string, unknown>>(`SELECT * FROM quality_profiles ORDER BY name`);
    return rows.map((r) => this.mapProfile(r));
  }

  async saveQualityProfile(input: Partial<QualityProfile> & { name: string; id?: string }): Promise<QualityProfile> {
    const id = input.id ?? ulid();
    if (!input.name?.trim()) throw badRequest("Profile name is required");
    if (input.items && input.items.some((i) => !DEFAULT_QUALITIES.some((q) => q.id === i))) {
      throw badRequest("Profile contains unknown quality ids");
    }
    await this.db.raw.run(
      `INSERT INTO quality_profiles (id, name, cutoff_quality_id, upgrade_allowed, items, min_size_mb, max_size_mb, custom_format_scores, description)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, cutoff_quality_id = excluded.cutoff_quality_id, upgrade_allowed = excluded.upgrade_allowed,
         items = excluded.items, min_size_mb = excluded.min_size_mb, max_size_mb = excluded.max_size_mb, custom_format_scores = excluded.custom_format_scores, description = excluded.description`,
      [
        id, input.name.trim(), input.cutoffQualityId ?? null, input.upgradeAllowed === false ? 0 : 1,
        JSON.stringify(input.items ?? []), input.minSizeMb ?? null, input.maxSizeMb ?? null,
        JSON.stringify(input.customFormatScores ?? {}), input.name,
      ],
    );
    const row = await this.db.raw.get<Record<string, unknown>>(`SELECT * FROM quality_profiles WHERE id = ?`, [id]);
    return this.mapProfile(row!);
  }

  async deleteQualityProfile(id: string): Promise<void> {
    const used = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM library_items WHERE quality_profile_id = ?`, [id]);
    if ((used?.n ?? 0) > 0) throw badRequest(`Profile is assigned to ${used!.n} item(s)`);
    await this.db.raw.run(`DELETE FROM quality_profiles WHERE id = ?`, [id]);
  }

  async customFormats(): Promise<CustomFormat[]> {
    const rows = await this.db.raw.all<Record<string, unknown>>(`SELECT * FROM custom_formats ORDER BY name`);
    return rows.map((r) => ({
      id: String(r.id),
      name: String(r.name),
      includeWhen: r.include_when ? JSON.parse(String(r.include_when)) : { kind: "all", specs: [] },
      excludeWhen: r.exclude_when ? JSON.parse(String(r.exclude_when)) : null,
      scoreDefault: Number(r.score_default ?? 0),
    }));
  }

  async saveCustomFormat(input: CustomFormat & { id?: string }): Promise<CustomFormat> {
    const id = input.id ?? ulid();
    if (!input.name?.trim()) throw badRequest("Custom format name is required");
    await this.db.raw.run(
      `INSERT INTO custom_formats (id, name, include_when, exclude_when, score_default, builtin_key) VALUES (?, ?, ?, ?, ?, NULL)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, include_when = excluded.include_when, exclude_when = excluded.exclude_when, score_default = excluded.score_default`,
      [id, input.name.trim(), JSON.stringify(input.includeWhen), input.excludeWhen ? JSON.stringify(input.excludeWhen) : null, input.scoreDefault ?? 0],
    );
    return { ...input, id };
  }

  async deleteCustomFormat(id: string): Promise<void> {
    await this.db.raw.run(`DELETE FROM custom_formats WHERE id = ?`, [id]);
  }

  async releaseProfiles(): Promise<ReleaseProfileView[]> {
    const rows = await this.db.raw.all<Record<string, unknown>>(`SELECT * FROM release_profiles ORDER BY name`);
    const list = (value: unknown): string[] => {
      if (!value) return [];
      try {
        const parsed = JSON.parse(String(value));
        return Array.isArray(parsed) ? parsed.map(String) : [];
      } catch {
        return [];
      }
    };
    const audio = (value: unknown): string => {
      const raw = String(value ?? "any");
      if (!raw.startsWith("{")) return raw;
      try {
        const parsed = JSON.parse(raw) as { policy?: string };
        return parsed.policy ?? "any";
      } catch {
        return "any";
      }
    };
    return rows.map((r) => ({
      id: String(r.id),
      name: String(r.name),
      category: String(r.category ?? "general"),
      requiredTerms: list(r.required_terms),
      ignoredTerms: list(r.ignored_terms),
      preferredGroups: list(r.preferred_groups),
      blockedGroups: list(r.blocked_groups),
      audioPolicy: audio(r.audio_policy),
      subtitleLanguage: r.subtitle_language ? String(r.subtitle_language) : null,
      allowUnverifiedAudio: !!r.allow_unverified_audio,
      preferredSources: list(r.preferred_sources),
      preferredCodecs: list(r.preferred_codecs),
      batchPreference: r.batch_preference ? String(r.batch_preference) : null,
    }));
  }

  async saveReleaseProfile(input: Record<string, unknown> & { id?: string; name: string }): Promise<{ id: string }> {
    const id = input.id ?? ulid();
    if (!input.name?.trim()) throw badRequest("Release profile name is required");
    const audioPolicy = input.audioPolicy;
    if (typeof audioPolicy === "string" && !["any", "english-dub", "dual-audio", "english-dub-or-dual", "japanese-subs"].includes(audioPolicy)) {
      throw badRequest(`Unknown audio policy "${audioPolicy}"`);
    }
    await this.db.raw.run(
      `INSERT INTO release_profiles (id, name, category, required_terms, ignored_terms, preferred_groups, blocked_groups, audio_policy, subtitle_language, allow_unverified_audio, preferred_sources, preferred_codecs, batch_preference)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, category = excluded.category, required_terms = excluded.required_terms, ignored_terms = excluded.ignored_terms,
         preferred_groups = excluded.preferred_groups, blocked_groups = excluded.blocked_groups, audio_policy = excluded.audio_policy,
         subtitle_language = excluded.subtitle_language, allow_unverified_audio = excluded.allow_unverified_audio,
         preferred_sources = excluded.preferred_sources, preferred_codecs = excluded.preferred_codecs, batch_preference = excluded.batch_preference`,
      [
        id, input.name, String(input.category ?? "general"),
        JSON.stringify(input.requiredTerms ?? []), JSON.stringify(input.ignoredTerms ?? []),
        JSON.stringify(input.preferredGroups ?? []), JSON.stringify(input.blockedGroups ?? []),
        typeof audioPolicy === "object" ? JSON.stringify(audioPolicy) : String(audioPolicy ?? "any"),
        input.subtitleLanguage ?? null, input.allowUnverifiedAudio ? 1 : 0,
        JSON.stringify(input.preferredSources ?? []), JSON.stringify(input.preferredCodecs ?? []),
        input.batchPreference ?? null,
      ],
    );
    return { id };
  }

  async deleteReleaseProfile(id: string): Promise<void> {
    await this.db.raw.run(`DELETE FROM release_profiles WHERE id = ?`, [id]);
  }

  async seedingPolicies(): Promise<SeedingPolicyDef[]> {
    const rows = await this.db.raw.all<Record<string, unknown>>(`SELECT * FROM seeding_policies ORDER BY priority DESC`);
    return rows.map((r) => ({
      id: String(r.id),
      name: String(r.name),
      enabled: !!r.enabled,
      appliesTo: String(r.applies_to) as SeedingPolicyDef["appliesTo"],
      match: r.match ? JSON.parse(String(r.match)) : null,
      conditions: r.conditions ? JSON.parse(String(r.conditions)) : null,
      action: String(r.action) as SeedingPolicyDef["action"],
      priority: Number(r.priority),
    }));
  }

  async saveSeedingPolicy(input: Omit<SeedingPolicyDef, "id"> & { id?: string }): Promise<{ id: string }> {
    const id = input.id?.trim() || ulid();
    if (!input.name?.trim()) throw badRequest("Policy name is required");
    await this.db.raw.run(
      `INSERT INTO seeding_policies (id, name, applies_to, match, conditions, action, priority, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, applies_to = excluded.applies_to, match = excluded.match, conditions = excluded.conditions,
         action = excluded.action, priority = excluded.priority, enabled = excluded.enabled`,
      [id, input.name, input.appliesTo, input.match ? JSON.stringify(input.match) : null, input.conditions ? JSON.stringify(input.conditions) : null, input.action, input.priority, input.enabled ? 1 : 0],
    );
    return { id };
  }

  async deleteSeedingPolicy(id: string): Promise<void> {
    await this.db.raw.run(`DELETE FROM seeding_policies WHERE id = ?`, [id]);
  }

  async namingConfigs(): Promise<Record<string, unknown>[]> {
    return this.db.raw.all(`SELECT * FROM naming_configs ORDER BY name`);
  }

  async saveNamingConfig(input: Record<string, unknown> & { id?: string; name: string }): Promise<{ id: string }> {
    const id = input.id ?? ulid();
    await this.db.raw.run(
      `INSERT INTO naming_configs (id, name, preset, movie_folder, movie_file, edition_suffix, series_folder, season_folder, episode_file, multi_episode_file, specials_folder)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, preset = excluded.preset, movie_folder = excluded.movie_folder, movie_file = excluded.movie_file,
         edition_suffix = excluded.edition_suffix, series_folder = excluded.series_folder, season_folder = excluded.season_folder,
         episode_file = excluded.episode_file, multi_episode_file = excluded.multi_episode_file, specials_folder = excluded.specials_folder`,
      [id, input.name, input.preset ?? "custom", input.movieFolder ?? null, input.movieFile ?? null, input.editionSuffix ?? null,
       input.seriesFolder ?? null, input.seasonFolder ?? null, input.episodeFile ?? null, input.multiEpisodeFile ?? null, input.specialsFolder ?? null],
    );
    return { id };
  }

  private mapProfile(r: Record<string, unknown>): QualityProfile {
    return {
      id: String(r.id),
      name: String(r.name),
      items: r.items ? JSON.parse(String(r.items)) : [],
      cutoffQualityId: r.cutoff_quality_id ? Number(r.cutoff_quality_id) : null,
      upgradeAllowed: !!r.upgrade_allowed,
      minSizeMb: r.min_size_mb ? Number(r.min_size_mb) : null,
      maxSizeMb: r.max_size_mb ? Number(r.max_size_mb) : null,
      customFormatScores: r.custom_format_scores ? JSON.parse(String(r.custom_format_scores)) : {},
    };
  }
}

/** Seeds the default configuration on first run. Idempotent. */
export async function seedDefaults(db: Db, opts: { enabledKinds?: readonly string[] } = {}): Promise<void> {
  const count = async (table: string) => (await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM ${table}`))?.n ?? 0;

  if ((await count("quality_profiles")) === 0) {
    const profiles =
      opts.enabledKinds && !opts.enabledKinds.includes("anime")
        ? DEFAULT_PROFILES.filter((profile) => !/anime/i.test(profile.name))
        : DEFAULT_PROFILES;
    for (const p of profiles) {
      await db.raw.run(
        `INSERT INTO quality_profiles (id, name, cutoff_quality_id, upgrade_allowed, items, min_size_mb, max_size_mb, custom_format_scores) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
        [ulid(), p.name, p.cutoffQualityId, p.upgradeAllowed ? 1 : 0, JSON.stringify(p.items), p.minSizeMb, p.maxSizeMb, JSON.stringify(p.customFormatScores)],
      );
    }
  } else if (opts.enabledKinds?.includes("anime")) {
    // The anime module may have been enabled after the first boot (for example
    // on a base install). Add its default profile once, without touching
    // existing profiles.
    const existing = await db.raw.get<{ id: string }>(`SELECT id FROM quality_profiles WHERE LOWER(name) LIKE '%anime%' LIMIT 1`);
    const animeProfile = DEFAULT_PROFILES.find((profile) => /anime/i.test(profile.name));
    if (!existing && animeProfile) {
      await db.raw.run(
        `INSERT INTO quality_profiles (id, name, cutoff_quality_id, upgrade_allowed, items, min_size_mb, max_size_mb, custom_format_scores) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
        [ulid(), animeProfile.name, animeProfile.cutoffQualityId, animeProfile.upgradeAllowed ? 1 : 0, JSON.stringify(animeProfile.items), animeProfile.minSizeMb, animeProfile.maxSizeMb, JSON.stringify(animeProfile.customFormatScores)],
      );
    }
  }
  if ((await count("custom_formats")) === 0) {
    for (const f of BUILTIN_CUSTOM_FORMATS) {
      await db.raw.run(
        `INSERT INTO custom_formats (id, name, include_when, exclude_when, score_default, builtin_key) VALUES (?, ?, ?, ?, ?, ?)`,
        [ulid(), f.name, JSON.stringify(f.includeWhen), f.excludeWhen ? JSON.stringify(f.excludeWhen) : null, f.scoreDefault, f.builtinKey],
      );
    }
  }
  if ((await count("quality_definitions")) === 0) {
    for (const q of DEFAULT_QUALITIES) {
      await db.raw.run(
        `INSERT INTO quality_definitions (id, name, sort_order, min_size_mb, max_size_mb) VALUES (?, ?, ?, ?, ?)`,
        [q.id, q.name, q.rank, q.minSizeMb, q.maxSizeMb],
      );
    }
  }
  if ((await count("seeding_policies")) === 0) {
    for (const p of DEFAULT_SEEDING_POLICIES) {
      await db.raw.run(
        `INSERT INTO seeding_policies (id, name, applies_to, match, conditions, action, priority, enabled) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
        [ulid(), p.name, p.appliesTo, p.match ? JSON.stringify(p.match) : null, p.conditions ? JSON.stringify(p.conditions) : null, p.action, p.priority, p.enabled ? 1 : 0],
      );
    }
  }
  if ((await count("metadata_providers")) === 0) {
    for (const [kind, name, priority] of [["tmdb", "TMDB", 10], ["tvdb", "TheTVDB", 20]] as const) {
      await db.raw.run(`INSERT INTO metadata_providers (id, kind, name, enabled, priority) VALUES (?, ?, ?, 1, ?)`, [ulid(), kind, name, priority]);
    }
  }
  if ((await count("tracker_catalog")) === 0) {
    // Definitions ship as code so the catalog survives bundling.
    const { TRACKER_CATALOG } = await import("../../seed/trackers.js");
    for (const d of TRACKER_CATALOG) {
      await db.raw.run(
        `INSERT INTO tracker_catalog (id, slug, name, type, website, description, categories, auth_kind, invitation, definition, updated_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        [ulid(), d.slug, d.name, d.type, d.website, d.description, JSON.stringify(["movies", "tv", "anime"]), d.authKind, d.invitation, JSON.stringify(d.definition), Date.now()],
      );
    }
  }
  if ((await count("naming_configs")) === 0) {
    for (const preset of NAMING_PRESETS) {
      await db.raw.run(
        `INSERT INTO naming_configs (id, name, preset, movie_folder, movie_file, edition_suffix, series_folder, season_folder, episode_file, multi_episode_file, specials_folder)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        [ulid(), preset.name, preset.preset, preset.movieFolder, preset.movieFile, preset.editionSuffix, preset.seriesFolder, preset.seasonFolder, preset.episodeFile, preset.multiEpisodeFile, preset.specialsFolder],
      );
    }
  }
}

/** Media-server organization presets (Plex/Jellyfin/Emby recommendations). */
export const NAMING_PRESETS = [
  {
    preset: "plex",
    name: "Plex",
    movieFolder: "{Movie Title} ({Release Year}) {TmdbTag}",
    movieFile: "{Movie Title} ({Release Year})[ - {Edition}] - {Video Format}[ {Video Codec}][ {Audio Codec}]",
    editionSuffix: " - {Edition}",
    seriesFolder: "{Series Title} ({Release Year}) {TvdbTag}",
    seasonFolder: "Season {season}",
    episodeFile: "{Series Title} - S{season:00}E{episode:00}[ - {Episode Title}] - {Video Format}",
    multiEpisodeFile: "{Series Title} - S{season:00}E{episode:00}-E{episodeEnd:00}[ - {Episode Title}] - {Video Format}",
    specialsFolder: "Specials",
  },
  {
    preset: "jellyfin",
    name: "Jellyfin",
    movieFolder: "{Movie Title} ({Release Year}) {TmdbTag}",
    movieFile: "{Movie Title} ({Release Year})[ - {Edition}] - {Video Format}[ {Video Codec}][ {Audio Codec}]",
    editionSuffix: " - {Edition}",
    seriesFolder: "{Series Title} ({Release Year}) {TvdbTag}",
    seasonFolder: "Season {season}",
    episodeFile: "{Series Title} S{season:00}E{episode:00}[ - {Episode Title}] - {Video Format}",
    multiEpisodeFile: "{Series Title} S{season:00}E{episode:00}-E{episodeEnd:00}[ - {Episode Title}] - {Video Format}",
    specialsFolder: "Specials",
  },
  {
    preset: "emby",
    name: "Emby",
    movieFolder: "{Movie Title} ({Release Year}) {TmdbTag}",
    movieFile: "{Movie Title} ({Release Year})[ - {Edition}] - {Video Format}[ {Video Codec}][ {Audio Codec}]",
    editionSuffix: " - {Edition}",
    seriesFolder: "{Series Title} ({Release Year}) {TvdbTag}",
    seasonFolder: "Season {season}",
    episodeFile: "{Series Title} S{season:00}E{episode:00}[ - {Episode Title}] - {Video Format}",
    multiEpisodeFile: "{Series Title} S{season:00}E{episode:00}-E{episodeEnd:00}[ - {Episode Title}] - {Video Format}",
    specialsFolder: "Specials",
  },
] as const;
