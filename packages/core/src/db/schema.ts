import { sql } from "drizzle-orm";
import { index, integer, primaryKey, real, sqliteTable, text, uniqueIndex } from "drizzle-orm/sqlite-core";

// Whydah schema: portable subset (text ULIDs, integer epoch-ms, JSON stored as text).
const ts = (name: string) => integer(name, { mode: "number" });
const json = (name: string) => text(name, { mode: "json" });
const s = (name: string) => text(name);
const i = (name: string) => integer(name);
const b = (name: string) => integer(name, { mode: "boolean" });
const pk = (name = "id") => text(name).primaryKey();

// ── Catalog ────────────────────────────────────────────────────────────────

export const libraryItems = sqliteTable("library_items", {
  id: pk(), kind: text("kind", { enum: ["movie", "series", "anime"] }).notNull(), title: s("title").notNull(),
  sortTitle: s("sort_title").notNull(), titleLower: s("title_lower").notNull().default(""), year: i("year"),
  theatricalReleaseDate: ts("theatrical_release_date"), digitalReleaseDate: ts("digital_release_date"),
  physicalReleaseDate: ts("physical_release_date"), airsTime: s("airs_time"), airsTimezone: s("airs_timezone"),
  airsCheckedAt: ts("airs_checked_at"), status: s("status").notNull().default("released"),
  monitored: b("monitored").notNull().default(true), rootFolderId: s("root_folder_id"),
  qualityProfileId: s("quality_profile_id"), releaseProfileId: s("release_profile_id"),
  transcodeProfileId: s("transcode_profile_id"), subtitleProfileId: s("subtitle_profile_id"),
  subtitleAuto: b("subtitle_auto").notNull().default(false), subtitleUpgrade: b("subtitle_upgrade").notNull().default(false),
  contentCategory: s("content_category").notNull().default("general"), overview: s("overview"),
  images: json("images"), tags: json("tags"), genres: json("genres"), studios: json("studios"),
  rating: real("rating"), imdbRating: real("imdb_rating"), rtRating: i("rt_rating"), votes: i("votes"),
  tmdbId: i("tmdb_id"), tvdbId: i("tvdb_id"), anidbId: i("anidb_id"), imdbId: s("imdb_id"),
  runtimeMs: i("runtime_ms"), expiresAt: ts("expires_at"), cleanupWatchedAt: ts("cleanup_watched_at"),
  cleanupDays: i("cleanup_days"), addedAt: ts("added_at").notNull(), updatedAt: ts("updated_at").notNull(),
}, (t) => [
  index("library_items_kind").on(t.kind), index("library_items_title").on(t.title), index("library_items_tmdb").on(t.tmdbId),
  index("library_items_tvdb").on(t.tvdbId), index("library_items_imdb").on(t.imdbId),
]);

export const itemVersions = sqliteTable("item_versions", {
  id: pk(), itemId: s("item_id").notNull(), name: s("name").notNull(),
  kind: text("kind", { enum: ["edition", "variant"] }).notNull().default("edition"),
  qualityProfileId: s("quality_profile_id"), releaseProfileId: s("release_profile_id"),
  monitored: b("monitored").notNull().default(true), isPreferred: b("is_preferred").notNull().default(false),
  cutoffOverride: i("cutoff_override"), namingOverride: s("naming_override"), preferredLanguages: json("preferred_languages"),
  createdAt: ts("created_at").notNull(),
}, (t) => [index("item_versions_item").on(t.itemId)]);

export const seasons = sqliteTable("seasons", {
  id: pk(), itemId: s("item_id").notNull(), seasonNumber: i("season_number").notNull(),
  monitored: b("monitored").notNull().default(true), overview: s("overview"), images: json("images"),
}, (t) => [uniqueIndex("seasons_item_number").on(t.itemId, t.seasonNumber)]);

export const episodes = sqliteTable("episodes", {
  id: pk(), itemId: s("item_id").notNull(), seasonId: s("season_id"), seasonNumber: i("season_number").notNull(),
  episodeNumber: i("episode_number").notNull(), absoluteNumber: i("absolute_number"), airDate: ts("air_date"), title: s("title"),
  monitored: b("monitored").notNull().default(true), hasFile: b("has_file").notNull().default(false),
  sceneSeason: i("scene_season"), sceneEpisode: i("scene_episode"), tvdbId: i("tvdb_id"), anidbId: i("anidb_id"),
  mappingSource: s("mapping_source").notNull().default("provider"), mappingConfidence: s("mapping_confidence").notNull().default("high"),
}, (t) => [
  uniqueIndex("episodes_item_season_ep").on(t.itemId, t.seasonNumber, t.episodeNumber),
  index("episodes_item_abs").on(t.itemId, t.absoluteNumber),
]);

export const animeMappings = sqliteTable("anime_mappings", {
  id: pk(), itemId: s("item_id").notNull(), anidbId: i("anidb_id"), mapping: json("mapping").notNull(), updatedAt: ts("updated_at").notNull(),
});

export const mediaFiles = sqliteTable("media_files", {
  id: pk(), path: s("path").notNull(), size: i("size").notNull(), mtime: ts("mtime").notNull(), dev: s("dev"), inode: s("inode"),
  kind: s("kind"), itemId: s("item_id"), episodeId: s("episode_id"), versionId: s("version_id"), parsedTitle: s("parsed_title"),
  parsedYear: i("parsed_year"), parsedSeason: i("parsed_season"), parsedEpisode: i("parsed_episode"), parsedAbsolute: i("parsed_absolute"),
  parsedGroup: s("parsed_group"), parsedRelease: json("parsed_release"), qualityJson: json("quality_json"),
  analysisId: s("analysis_id"), status: s("status").notNull().default("ok"), addedAt: ts("added_at").notNull(),
  lastSeenAt: ts("last_seen_at").notNull(),
}, (t) => [
  uniqueIndex("media_files_path").on(t.path), index("media_files_item").on(t.itemId),
  index("media_files_episode").on(t.episodeId), index("media_files_status").on(t.status),
]);

export const mediaAnalysis = sqliteTable("media_analysis", {
  id: pk(), path: s("path").notNull(), size: i("size").notNull(), mtime: ts("mtime").notNull(), dev: s("dev"), inode: s("inode"),
  analyzerVersion: s("analyzer_version").notNull(), video: json("video"), audio: json("audio"), subtitles: json("subtitles"),
  container: s("container"), durationMs: i("duration_ms"), bitrate: i("bitrate"), hdr: json("hdr"), audioLanguages: json("audio_languages"),
  audioLanguageConfidence: s("audio_language_confidence"), completeness: s("completeness").notNull().default("full"),
  analyzedAt: ts("analyzed_at").notNull(),
}, (t) => [uniqueIndex("media_analysis_identity").on(t.path, t.size, t.mtime, t.analyzerVersion)]);

export const fileHistory = sqliteTable("file_history", {
  id: pk(), mediaFileId: s("media_file_id"), action: s("action").notNull(), fromPath: s("from_path"), toPath: s("to_path"),
  reason: s("reason"), at: ts("at").notNull(),
});

// ── Configuration ──────────────────────────────────────────────────────────

export const rootFolders = sqliteTable("root_folders", {
  id: pk(), path: s("path").notNull(), category: s("category").notNull(), freeSpaceMinGb: i("free_space_min_gb"), quotaGb: i("quota_gb"),
  namingPreset: s("naming_preset"), capabilities: json("capabilities"),
});

export const qualityProfiles = sqliteTable("quality_profiles", {
  id: pk(), name: s("name").notNull(), cutoffQualityId: i("cutoff_quality_id"),
  upgradeAllowed: b("upgrade_allowed").notNull().default(true), items: json("items"), minSizeMb: i("min_size_mb"),
  maxSizeMb: i("max_size_mb"), customFormatScores: json("custom_format_scores"), description: s("description"),
});

export const qualityDefinitions = sqliteTable("quality_definitions", {
  id: pk(), name: s("name").notNull(), source: s("source"), resolution: i("resolution"), modifier: s("modifier"),
  sortOrder: i("sort_order").notNull(), minSizeMb: i("min_size_mb"), maxSizeMb: i("max_size_mb"),
});

export const customFormats = sqliteTable("custom_formats", {
  id: pk(), name: s("name").notNull(), includeWhen: json("include_when"), excludeWhen: json("exclude_when"),
  scoreDefault: i("score_default").notNull().default(0), builtinKey: s("builtin_key"),
});

export const releaseProfiles = sqliteTable("release_profiles", {
  id: pk(), name: s("name").notNull(), category: s("category").notNull().default("general"),
  requiredTerms: json("required_terms"), ignoredTerms: json("ignored_terms"), preferredGroups: json("preferred_groups"),
  blockedGroups: json("blocked_groups"), audioPolicy: s("audio_policy").notNull().default("any"),
  subtitleLanguage: s("subtitle_language"), allowUnverifiedAudio: b("allow_unverified_audio").notNull().default(false),
  preferredSources: json("preferred_sources"), preferredCodecs: json("preferred_codecs"), batchPreference: s("batch_preference"),
});

export const transcodeProfiles = sqliteTable("transcode_profiles", {
  id: pk(), name: s("name").notNull(), videoCodec: text("video_codec", { enum: ["h264", "hevc", "av1"] }).notNull(),
  resolution: text("resolution", { enum: ["source", "2160p", "1440p", "1080p", "720p", "480p"] }).notNull().default("source"),
  rateControl: text("rate_control", { enum: ["bitrate", "quality"] }).notNull().default("quality"),
  videoBitrateKbps: i("video_bitrate_kbps"), quality: i("quality"),
  preset: text("preset", { enum: ["fast", "medium", "slow"] }).notNull().default("medium"),
  audioMode: text("audio_mode", { enum: ["copy", "aac", "opus"] }).notNull().default("copy"), audioBitrateKbps: i("audio_bitrate_kbps"),
  hardware: text("hardware", { enum: ["auto", "cpu", "nvenc", "qsv", "vaapi"] }).notNull().default("auto"),
  createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
});

export const namingConfigs = sqliteTable("naming_configs", {
  id: pk(), name: s("name").notNull(), preset: s("preset").notNull().default("plex"), movieFolder: s("movie_folder"),
  movieFile: s("movie_file"), editionSuffix: s("edition_suffix"), seriesFolder: s("series_folder"),
  seasonFolder: s("season_folder"), episodeFile: s("episode_file"), multiEpisodeFile: s("multi_episode_file"),
  specialsFolder: s("specials_folder"),
});

export const indexers = sqliteTable("indexers", {
  id: pk(), name: s("name").notNull(), kind: s("kind").notNull(), baseUrl: s("base_url").notNull(), apiKeyEnc: s("api_key_enc"),
  settings: json("settings"), settingsEnc: s("settings_enc"), categories: json("categories"), caps: json("caps"),
  priority: i("priority").notNull().default(25), enabled: b("enabled").notNull().default(true),
  enableMovies: b("enable_movies").notNull().default(true), enableTv: b("enable_tv").notNull().default(true),
  enableAnime: b("enable_anime").notNull().default(true), health: json("health"), lastTestAt: ts("last_test_at"),
});

export const trackerCatalog = sqliteTable("tracker_catalog", {
  id: pk(), slug: s("slug").notNull(), name: s("name").notNull(), type: s("type").notNull(), website: s("website"),
  description: s("description"), categories: json("categories"), authKind: s("auth_kind"), invitation: s("invitation"),
  definition: json("definition"), updatedAt: ts("updated_at").notNull(),
});

export const downloadClients = sqliteTable("download_clients", {
  id: pk(), name: s("name").notNull(), kind: s("kind").notNull(), engine: s("engine").notNull(), url: s("url").notNull(),
  username: s("username"), passwordEnc: s("password_enc"), apiKeyEnc: s("api_key_enc"), category: s("category"),
  priority: i("priority").notNull().default(1), enabled: b("enabled").notNull().default(true), downloadDir: s("download_dir"),
  remotePath: s("remote_path"), localPath: s("local_path"), health: json("health"),
});

export const seedingPolicies = sqliteTable("seeding_policies", {
  id: pk(), name: s("name").notNull(), appliesTo: s("applies_to").notNull().default("any"), match: json("match"),
  conditions: json("conditions"), action: s("action").notNull().default("pause"), priority: i("priority").notNull().default(10),
  enabled: b("enabled").notNull().default(true),
});

export const downloadRoutingRules = sqliteTable("download_routing_rules", {
  id: pk(), name: s("name").notNull(), when: json("when"), prefer: s("prefer").notNull(), clientId: s("client_id"),
  sortOrder: i("sort_order").notNull().default(0), enabled: b("enabled").notNull().default(true),
});

export const vpnConfigs = sqliteTable("vpn_configs", {
  id: pk(), provider: s("provider").notNull(), protocol: s("protocol").notNull(), server: s("server"), country: s("country"),
  configEnc: s("config_enc"), scope: s("scope").notNull().default("torrent"), enabled: b("enabled").notNull().default(false),
  autoReconnect: b("auto_reconnect").notNull().default(true), portProvider: s("port_provider"), portTokenEnc: s("port_token_enc"),
  portInternalIpv4: s("port_internal_ipv4"), forwardedPort: i("forwarded_port"), portExpiresAt: i("port_expires_at"),
  portUpdatedAt: i("port_updated_at"),
});

export const notificationProviders = sqliteTable("notification_providers", {
  id: pk(), userId: s("user_id"), kind: s("kind").notNull(), name: s("name").notNull(), settingsEnc: s("settings_enc"),
  enabled: b("enabled").notNull().default(true),
});

export const notificationRules = sqliteTable("notification_rules", {
  id: pk(), name: s("name").notNull(), triggerType: s("trigger_type").notNull(), when: json("when"), providerIds: json("provider_ids"),
  enabled: b("enabled").notNull().default(true),
});

export const metadataProviders = sqliteTable("metadata_providers", {
  id: pk(), kind: s("kind").notNull(), name: s("name").notNull(), apiKeyEnc: s("api_key_enc"),
  enabled: b("enabled").notNull().default(true), priority: i("priority").notNull().default(10), rateLimit: json("rate_limit"),
  capabilities: json("capabilities"),
});

export const subtitleProviders = sqliteTable("subtitle_providers", {
  id: pk(), kind: s("kind").notNull(), name: s("name").notNull(), apiKeyEnc: s("api_key_enc"), settingsEnc: s("settings_enc"),
  quotaJson: json("quota_json"), enabled: b("enabled").notNull().default(true),
});

export const subtitleProfiles = sqliteTable("subtitle_profiles", {
  id: pk(), name: s("name").notNull(), languages: json("languages").notNull(), isDefault: b("is_default").notNull().default(false),
  createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
});

export const subtitleTracks = sqliteTable("subtitle_tracks", {
  id: pk(), mediaFileId: s("media_file_id").notNull(), kind: text("kind", { enum: ["embedded", "external"] }).notNull(),
  path: s("path"), streamIndex: i("stream_index"), language: s("language"), format: s("format").notNull(), title: s("title"),
  forced: b("forced").notNull().default(false), isDefault: b("is_default").notNull().default(false),
  hearingImpaired: b("hearing_impaired").notNull().default(false), origin: s("origin").notNull().default("import"),
  providerId: s("provider_id"), providerSubtitleId: s("provider_subtitle_id"), providerFileId: s("provider_file_id"),
  releaseName: s("release_name"), score: real("score"), present: b("present").notNull().default(true),
  updatedAt: ts("updated_at").notNull(),
}, (t) => [index("subtitle_tracks_media_file").on(t.mediaFileId)]);

export const subtitleHistory = sqliteTable("subtitle_history", {
  id: pk(), mediaFileId: s("media_file_id"), itemId: s("item_id"), episodeId: s("episode_id"), action: s("action").notNull(),
  status: s("status").notNull(), providerId: s("provider_id"), language: s("language"), flags: json("flags"), releaseName: s("release_name"),
  path: s("path"), jobId: s("job_id"), detail: s("detail"), createdAt: ts("created_at").notNull(),
}, (t) => [
  index("subtitle_history_item").on(t.itemId, t.createdAt),
  index("subtitle_history_media_file").on(t.mediaFileId, t.createdAt),
  index("subtitle_history_created").on(t.createdAt),
]);

export const importLists = sqliteTable("import_lists", {
  id: pk(), kind: s("kind").notNull(), name: s("name").notNull(), settingsEnc: s("settings_enc"),
  autoMonitor: b("auto_monitor").notNull().default(false), syncIntervalMin: i("sync_interval_min").notNull().default(1440),
  enabled: b("enabled").notNull().default(true), lastSyncAt: ts("last_sync_at"),
});

export const automationRules = sqliteTable("automation_rules", {
  id: pk(), name: s("name").notNull(), triggerType: s("trigger_type").notNull(), conditions: json("conditions"),
  actions: json("actions"), enabled: b("enabled").notNull().default(true), dryRun: b("dry_run").notNull().default(false),
  lastRunAt: ts("last_run_at"),
});

// ── Users & security ───────────────────────────────────────────────────────

export const users = sqliteTable("users", {
  id: pk(), username: s("username").notNull(), passwordHash: s("password_hash").notNull(),
  role: text("role", { enum: ["admin", "user", "readonly"] }).notNull().default("admin"),
  apiKeyHash: s("api_key_hash"), apiKeyPrefix: s("api_key_prefix"), createdAt: ts("created_at").notNull(),
  lastLoginAt: ts("last_login_at"), disabled: b("disabled").notNull().default(false),
  accessScope: s("access_scope").notNull().default("full"), requestAutoApprove: b("request_auto_approve").notNull().default(false),
  requestAutoMonitor: b("request_auto_monitor").notNull().default(true), requestAutoSearch: b("request_auto_search").notNull().default(true),
}, (t) => [uniqueIndex("users_username").on(t.username)]);

export const userInvites = sqliteTable("user_invites", {
  id: pk(), userId: s("user_id").notNull(), tokenHash: s("token_hash").notNull(), expiresAt: ts("expires_at").notNull(),
  usedAt: ts("used_at"), createdBy: s("created_by"), createdAt: ts("created_at").notNull(),
}, (t) => [uniqueIndex("user_invites_token").on(t.tokenHash), index("user_invites_user").on(t.userId)]);

export const userMediaIdentities = sqliteTable("user_media_identities", {
  id: pk(), userId: s("user_id").notNull(), connectionId: s("connection_id").notNull(), provider: s("provider").notNull(),
  providerUserId: s("provider_user_id").notNull(), username: s("username").notNull(), createdAt: ts("created_at").notNull(),
}, (t) => [
  uniqueIndex("user_media_identities_account").on(t.connectionId, t.providerUserId),
  index("user_media_identities_user").on(t.userId),
]);

export const sessions = sqliteTable("sessions", {
  id: pk(), userId: s("user_id").notNull(), tokenHash: s("token_hash").notNull(), csrfToken: s("csrf_token").notNull(),
  createdAt: ts("created_at").notNull(), expiresAt: ts("expires_at").notNull(), lastSeenAt: ts("last_seen_at").notNull(),
  ip: s("ip"), userAgent: s("user_agent"),
}, (t) => [uniqueIndex("sessions_token").on(t.tokenHash), index("sessions_user").on(t.userId)]);

export const settings = sqliteTable("settings", {
  key: pk("key"), value: json("value").notNull(), updatedAt: ts("updated_at").notNull(),
});

export const auditLog = sqliteTable("audit_log", {
  id: pk(), at: ts("at").notNull(), userId: s("user_id"), action: s("action").notNull(), target: s("target"),
  detail: json("detail"), ip: s("ip"),
}, (t) => [index("audit_at").on(t.at)]);

// ── Acquisition ────────────────────────────────────────────────────────────

export const releaseDecisions = sqliteTable("release_decisions", {
  id: pk(), itemId: s("item_id"), episodeId: s("episode_id"), versionId: s("version_id"), source: s("source").notNull(),
  indexerId: s("indexer_id"), release: json("release").notNull(), score: i("score").notNull().default(0),
  accepted: b("accepted").notNull().default(false), reasons: json("reasons"), createdAt: ts("created_at").notNull(),
}, (t) => [index("release_decisions_item").on(t.itemId, t.createdAt)]);

export const grabs = sqliteTable("grabs", {
  id: pk(), decisionId: s("decision_id"), downloadClientId: s("download_client_id"), downloadId: s("download_id"),
  addedAt: ts("added_at").notNull(), status: s("status").notNull().default("queued"), failureReason: s("failure_reason"),
});

export const downloads = sqliteTable("downloads", {
  id: pk(), grabId: s("grab_id"), clientId: s("client_id").notNull(), externalId: s("external_id").notNull(),
  title: s("title").notNull(), kind: s("kind").notNull(), size: i("size").notNull().default(0),
  downloaded: i("downloaded").notNull().default(0), uploaded: i("uploaded").notNull().default(0),
  ratio: i("ratio").notNull().default(0), speed: i("speed").notNull().default(0), eta: i("eta"),
  status: s("status").notNull().default("downloading"), category: s("category"), info: json("info"), files: json("files"),
  trackers: json("trackers"), seedingPolicyId: s("seeding_policy_id"), policyState: json("policy_state"),
  lastUpdateAt: ts("last_update_at").notNull(),
}, (t) => [uniqueIndex("downloads_client_external").on(t.clientId, t.externalId)]);

export const blocklist = sqliteTable("blocklist", {
  id: pk(), itemId: s("item_id"), releaseTitle: s("release_title").notNull(), indexerId: s("indexer_id"),
  reason: s("reason"), at: ts("at").notNull(),
});

export const activity = sqliteTable("activity", {
  id: pk(), at: ts("at").notNull(), level: s("level").notNull().default("info"), category: s("category").notNull(),
  title: s("title").notNull(), message: s("message"), itemId: s("item_id"), grabId: s("grab_id"), jobId: s("job_id"),
}, (t) => [index("activity_at").on(t.at)]);

export const announceSources = sqliteTable("announce_sources", {
  id: pk(), kind: text("kind", { enum: ["irc", "rss"] }).notNull(), name: s("name").notNull(), indexerId: s("indexer_id"),
  settings: json("settings"), settingsEnc: s("settings_enc"), enabled: b("enabled").notNull().default(true),
  status: s("status").notNull().default("idle"), lastEventAt: ts("last_event_at"), lastError: s("last_error"),
  createdAt: ts("created_at").notNull(),
}, (t) => [uniqueIndex("announce_sources_name").on(t.name)]);

export const announcementFilters = sqliteTable("announcement_filters", {
  id: pk(), name: s("name").notNull(), enabled: b("enabled").notNull().default(true), sources: json("sources"),
  filter: json("filter"), template: s("template"), action: json("action"), clientId: s("client_id"),
  cooldownSec: i("cooldown_sec").notNull().default(600), priority: i("priority").notNull().default(10),
  dryRun: b("dry_run").notNull().default(false),
});

export const announceSeen = sqliteTable("announce_seen", {
  source: s("source").notNull(), guid: s("guid").notNull(), at: ts("at").notNull(),
}, (t) => [primaryKey({ columns: [t.source, t.guid] })]);

export const announcements = sqliteTable("announcements", {
  id: pk(), at: ts("at").notNull(), source: s("source").notNull(), guid: s("guid"), release: json("release").notNull(),
  matchedFilterId: s("matched_filter_id"), matchScore: i("match_score"), grabbed: b("grabbed").notNull().default(false),
  rejectedReason: s("rejected_reason"), status: s("status").notNull().default("seen"),
}, (t) => [index("announcements_at").on(t.at)]);

export const libraryFolderHints = sqliteTable("library_folder_hints", {
  folder: pk("folder"), itemId: s("item_id").notNull(), createdAt: ts("created_at").notNull(),
});

// ── Infrastructure ─────────────────────────────────────────────────────────

export const jobs = sqliteTable("jobs", {
  id: pk(), type: s("type").notNull(), category: s("category").notNull().default("normal"),
  priority: i("priority").notNull().default(5), status: s("status").notNull().default("queued"),
  dedupeKey: s("dedupe_key"), payload: json("payload"), attempts: i("attempts").notNull().default(0),
  maxAttempts: i("max_attempts").notNull().default(3), timeoutMs: i("timeout_ms").notNull().default(300_000),
  resources: json("resources"), runAt: ts("run_at").notNull(), startedAt: ts("started_at"), finishedAt: ts("finished_at"),
  heartbeatAt: ts("heartbeat_at"), progress: i("progress"), result: json("result"), error: s("error"),
  acknowledgedAt: ts("acknowledged_at"),
}, (t) => [
  index("jobs_claim").on(t.status, t.priority, t.runAt),
  uniqueIndex("jobs_dedupe_active").on(t.dedupeKey).where(sql`status IN ('queued','running')`),
]);

export const schedules = sqliteTable("schedules", {
  id: pk(), jobType: s("job_type").notNull(), cron: s("cron").notNull(), payload: json("payload"),
  enabled: b("enabled").notNull().default(true), lastRunAt: ts("last_run_at"), nextRunAt: ts("next_run_at"),
});

export const metadataCache = sqliteTable("metadata_cache", {
  id: pk(), provider: s("provider").notNull(), cacheKey: s("cache_key").notNull(), payload: json("payload"),
  fetchedAt: ts("fetched_at").notNull(), expiresAt: ts("expires_at").notNull(),
}, (t) => [uniqueIndex("metadata_cache_key").on(t.cacheKey), index("metadata_cache_expiry").on(t.expiresAt)]);

export const metadataRequestStats = sqliteTable("metadata_request_stats", {
  id: pk(), provider: s("provider").notNull(), windowStart: ts("window_start").notNull(), count: i("count").notNull().default(0),
  failures: i("failures").notNull().default(0), rateLimited: i("rate_limited").notNull().default(0),
  totalLatencyMs: i("total_latency_ms").notNull().default(0),
});

export const artworkCache = sqliteTable("artwork_cache", {
  id: pk(), urlHash: s("url_hash").notNull(), url: s("url").notNull(), path: s("path").notNull(), contentType: s("content_type"),
  size: i("size"), fetchedAt: ts("fetched_at").notNull(),
}, (t) => [uniqueIndex("artwork_url_hash").on(t.urlHash)]);

export const eventsOutbox = sqliteTable("events_outbox", {
  id: pk(), at: ts("at").notNull(), type: s("type").notNull(), payload: json("payload"), processedAt: ts("processed_at"),
});

export const plugins = sqliteTable("plugins", {
  id: pk(), name: s("name").notNull(), version: s("version").notNull(), apiVersion: s("api_version").notNull(),
  permissions: json("permissions"), enabled: b("enabled").notNull().default(false), status: s("status").notNull().default("loaded"),
  error: s("error"),
});

export const discoverIgnoredTitles = sqliteTable("discover_ignored_titles", {
  id: pk(), userId: s("user_id").notNull(), tmdbId: i("tmdb_id").notNull(), kind: s("kind").notNull(),
  createdAt: ts("created_at").notNull(),
});

export const artworkOverrides = sqliteTable("artwork_overrides", {
  id: pk(), itemId: s("item_id").notNull(), kind: s("kind").notNull(), sourceUrl: s("source_url"),
  filePath: s("file_path").notNull(), originalImages: s("original_images"), updatedAt: ts("updated_at").notNull(),
});

export const oidcIdentities = sqliteTable("oidc_identities", {
  id: pk(), userId: s("user_id").notNull(), issuer: s("issuer").notNull(), subject: s("subject").notNull(),
  email: s("email"), createdAt: ts("created_at").notNull(), lastLoginAt: ts("last_login_at"),
});

export const collections = sqliteTable("collections", {
  id: pk(), name: s("name").notNull(), description: s("description"), rulesJson: s("rules_json"),
  createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
});

export const collectionItems = sqliteTable("collection_items", {
  collectionId: s("collection_id").notNull(), itemId: s("item_id").notNull(), addedAt: ts("added_at").notNull(),
});

export const backups = sqliteTable("backups", {
  id: pk(), at: ts("at").notNull(), path: s("path").notNull(), size: i("size"), kind: s("kind").notNull().default("db"),
  status: s("status").notNull().default("ok"),
});

export const mediaRequests = sqliteTable("media_requests", {
  id: pk(), userId: s("user_id").notNull(), kind: s("kind").notNull(), tmdbId: i("tmdb_id"), tvdbId: i("tvdb_id"),
  imdbId: s("imdb_id"), title: s("title").notNull(), year: i("year"), seasonsJson: s("seasons_json"), note: s("note"),
  status: s("status").notNull().default("pending"), itemId: s("item_id"), decidedBy: s("decided_by"), decidedAt: ts("decided_at"),
  cleanupDays: i("cleanup_days"), createdAt: ts("created_at").notNull(),
}, (t) => [index("media_requests_user_status").on(t.userId, t.status)]);

export const requestLists = sqliteTable("request_lists", {
  id: pk(), userId: s("user_id").notNull(), provider: s("provider").notNull(), reference: s("reference").notNull(),
  name: s("name").notNull(), kind: s("kind").notNull().default("mixed"), enabled: b("enabled").notNull().default(true),
  autoRequest: b("auto_request").notNull().default(true), itemsJson: s("items_json"), itemsAt: ts("items_at"),
  lastSyncAt: ts("last_sync_at"), lastError: s("last_error"), lastResultJson: s("last_result_json"),
  createdAt: ts("created_at").notNull(),
}, (t) => [uniqueIndex("request_lists_owner_ref").on(t.userId, t.provider, t.reference)]);

export const mediaServerConnections = sqliteTable("media_server_connections", {
  id: pk(), provider: s("provider").notNull(), name: s("name").notNull(), url: s("url").notNull(), resolveIp: s("resolve_ip"),
  tokenEnc: s("token_enc"), userMapJson: s("user_map_json"), enabled: b("enabled").notNull().default(true),
  shareWatched: b("share_watched").notNull().default(false), lastSyncAt: ts("last_sync_at"), createdAt: ts("created_at").notNull(),
});

export const watchSyncLog = sqliteTable("watch_sync_log", {
  id: pk(), watchId: s("watch_id").notNull(), sourceConnectionId: s("source_connection_id").notNull(),
  targetConnectionId: s("target_connection_id").notNull(), targetUserId: s("target_user_id"), targetItemId: s("target_item_id"),
  status: s("status").notNull().default("ok"), error: s("error"), attempts: i("attempts").notNull().default(0),
  syncedAt: ts("synced_at"), lastAttemptAt: ts("last_attempt_at").notNull(),
}, (t) => [
  uniqueIndex("watch_sync_log_edge").on(t.watchId, t.targetConnectionId, t.targetUserId),
  index("watch_sync_log_target").on(t.targetConnectionId),
]);

export const watchHistory = sqliteTable("watch_history", {
  id: pk(), connectionId: s("connection_id").notNull(), providerUser: s("provider_user"), userId: s("user_id"),
  itemId: s("item_id"), episodeId: s("episode_id"), providerItemId: s("provider_item_id").notNull(),
  watchedAt: ts("watched_at").notNull(), completed: b("completed").notNull().default(true), positionMs: i("position_ms"),
  durationMs: i("duration_ms"), seasonNumber: i("season_number"), episodeNumber: i("episode_number"),
  sessionJson: s("session_json"), state: s("state").notNull().default("completed"), lastSeenAt: ts("last_seen_at"),
}, (t) => [
  index("watch_history_item").on(t.itemId), index("watch_history_watched").on(t.watchedAt),
  index("watch_history_connection_state").on(t.connectionId, t.completed, t.lastSeenAt),
]);

// ── Music ──────────────────────────────────────────────────────────────────

export const musicArtists = sqliteTable("music_artists", {
  id: pk(), musicbrainzId: s("musicbrainz_id").notNull(), name: s("name").notNull(), sortName: s("sort_name").notNull().default(""),
  disambiguation: s("disambiguation").notNull().default(""), country: s("country").notNull().default(""),
  artistType: s("artist_type").notNull().default(""), overview: s("overview").notNull().default(""),
  imageUrl: s("image_url").notNull().default(""), monitored: b("monitored").notNull().default(true),
  status: text("status", { enum: ["missing", "available"] }).notNull().default("missing"),
  createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
}, (t) => [uniqueIndex("music_artists_mbid").on(t.musicbrainzId)]);

export const musicAlbums = sqliteTable("music_albums", {
  id: pk(), artistId: s("artist_id").notNull(), musicbrainzId: s("musicbrainz_id").notNull(), title: s("title").notNull(),
  primaryType: s("primary_type").notNull().default(""), secondaryTypes: s("secondary_types").notNull().default(""),
  year: i("year"), releaseDate: s("release_date").notNull().default(""), coverUrl: s("cover_url").notNull().default(""),
  monitored: b("monitored").notNull().default(true), status: text("status", { enum: ["missing", "available"] }).notNull().default("missing"),
  downloadProfile: s("download_profile"), allowLossless: b("allow_lossless"), minBitrate: i("min_bitrate"),
  preferredFormats: s("preferred_formats"), revision: i("revision").notNull().default(1),
  createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
}, (t) => [uniqueIndex("music_albums_artist_mbid").on(t.artistId, t.musicbrainzId), index("music_albums_artist").on(t.artistId)]);

export const musicTracks = sqliteTable("music_tracks", {
  id: pk(), albumId: s("album_id").notNull(), musicbrainzId: s("musicbrainz_id").notNull().default(""),
  recordingId: s("recording_id").notNull().default(""), disc: i("disc").notNull().default(1), number: i("number").notNull(),
  title: s("title").notNull(), durationMs: i("duration_ms").notNull().default(0), rating: i("rating").notNull().default(0),
  createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
}, (t) => [uniqueIndex("music_tracks_album_disc_number").on(t.albumId, t.disc, t.number), index("music_tracks_album").on(t.albumId)]);

export const musicScans = sqliteTable("music_scans", {
  id: pk(), roots: json("roots").notNull().default([]),
  state: text("state", { enum: ["scanning", "review", "completed", "failed", "cancelled"] }).notNull().default("scanning"),
  fullScan: b("full_scan").notNull().default(false), phase: s("phase").notNull().default("queued"),
  progressTotal: i("progress_total").notNull().default(0), progressDone: i("progress_done").notNull().default(0),
  currentPath: s("current_path").notNull().default(""), message: s("message").notNull().default(""),
  fileCount: i("file_count").notNull().default(0), matchedCount: i("matched_count").notNull().default(0),
  unresolvedCount: i("unresolved_count").notNull().default(0), registeredCount: i("registered_count").notNull().default(0),
  skippedCount: i("skipped_count").notNull().default(0), request: s("request").notNull().default(""),
  requestedAt: ts("requested_at"), workOwner: s("work_owner").notNull().default(""), workUntil: ts("work_until"),
  error: s("error").notNull().default(""), createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
});

export const musicScanFiles = sqliteTable("music_scan_files", {
  id: pk(), scanId: s("scan_id").notNull(), root: s("root").notNull().default(""), relativePath: s("relative_path").notNull(),
  sizeBytes: i("size_bytes").notNull(), modifiedAt: ts("modified_at").notNull(), sha256: s("sha256").notNull().default(""),
  format: s("format").notNull().default(""), durationMs: i("duration_ms").notNull().default(0), bitrate: i("bitrate").notNull().default(0),
  sampleRate: i("sample_rate").notNull().default(0), channels: i("channels").notNull().default(0),
  tagArtist: s("tag_artist").notNull().default(""), tagAlbumArtist: s("tag_album_artist").notNull().default(""),
  tagAlbum: s("tag_album").notNull().default(""), tagTitle: s("tag_title").notNull().default(""), tagTrack: i("tag_track"),
  tagDisc: i("tag_disc"), tagYear: i("tag_year"), tagMusicbrainzArtist: s("tag_musicbrainz_artist").notNull().default(""),
  tagMusicbrainzAlbum: s("tag_musicbrainz_album").notNull().default(""),
  tagMusicbrainzReleaseGroup: s("tag_musicbrainz_release_group").notNull().default(""),
  tagMusicbrainzTrack: s("tag_musicbrainz_track").notNull().default(""),
  tagMusicbrainzRecording: s("tag_musicbrainz_recording").notNull().default(""), tagJson: s("tag_json").notNull().default("{}"),
  artistId: s("artist_id"), albumId: s("album_id"), trackId: s("track_id"), ambiguous: b("ambiguous").notNull().default(false),
  state: text("state", { enum: ["matched", "unresolved", "registered", "skipped"] }).notNull().default("unresolved"),
  error: s("error").notNull().default(""), createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
}, (t) => [
  uniqueIndex("music_scan_files_scan_path").on(t.scanId, t.root, t.relativePath),
  index("music_scan_files_scan_state").on(t.scanId, t.state),
]);

export const musicFiles = sqliteTable("music_files", {
  id: pk(), artistId: s("artist_id").notNull(), albumId: s("album_id").notNull(), trackId: s("track_id"),
  root: s("root").notNull().default(""), relativePath: s("relative_path").notNull(), sizeBytes: i("size_bytes").notNull(),
  sha256: s("sha256").notNull().default(""), format: s("format").notNull().default(""), bitrate: i("bitrate").notNull().default(0),
  sampleRate: i("sample_rate").notNull().default(0), channels: i("channels").notNull().default(0),
  durationMs: i("duration_ms").notNull().default(0), tagJson: s("tag_json").notNull().default("{}"),
  importedAt: ts("imported_at").notNull(), origin: s("origin").notNull().default("existing"),
  sourceName: s("source_name").notNull().default(""),
  variantRole: text("variant_role", { enum: ["primary", "archive", "variant"] }).notNull().default("primary"),
  variantProfile: s("variant_profile").notNull().default(""),
}, (t) => [
  uniqueIndex("music_files_path").on(t.root, t.relativePath), index("music_files_album").on(t.albumId),
  index("music_files_artist").on(t.artistId), index("music_files_track").on(t.trackId),
]);

export const musicFingerprints = sqliteTable("music_fingerprints", {
  id: pk(), root: s("root").notNull().default(""), relativePath: s("relative_path").notNull(), sizeBytes: i("size_bytes").notNull(),
  modifiedAt: ts("modified_at").notNull(), durationMs: i("duration_ms").notNull().default(0), fingerprint: s("fingerprint").notNull(),
  createdAt: ts("created_at").notNull(),
}, (t) => [uniqueIndex("music_fingerprints_path").on(t.root, t.relativePath)]);

export const musicbrainzCache = sqliteTable("musicbrainz_cache", {
  key: pk("key"), baseUrl: s("base_url").notNull(), endpoint: s("endpoint").notNull(), query: s("query").notNull().default(""),
  body: s("body").notNull(), expiresAt: ts("expires_at").notNull(), createdAt: ts("created_at").notNull(),
}, (t) => [index("musicbrainz_cache_expires").on(t.expiresAt)]);

export const musicDiscoveryCache = sqliteTable("music_discovery_cache", {
  key: pk("key"), payload: s("payload").notNull(), expiresAt: ts("expires_at").notNull(), createdAt: ts("created_at").notNull(),
}, (t) => [index("music_discovery_cache_expires").on(t.expiresAt)]);

export const musicbrainzProviderState = sqliteTable("musicbrainz_provider_state", {
  id: i("id").primaryKey(), cooldownUntil: ts("cooldown_until").notNull().default(0), message: s("message").notNull().default(""),
  updatedAt: ts("updated_at").notNull(),
});

export const musicArtistAliases = sqliteTable("music_artist_aliases", {
  id: pk(), groupKey: s("group_key").notNull(), name: s("name").notNull(), normalized: s("normalized").notNull(),
  createdAt: ts("created_at").notNull(),
}, (t) => [uniqueIndex("music_artist_aliases_normalized").on(t.normalized)]);

export const musicIntegrations = sqliteTable("music_integrations", {
  kind: pk("kind"), settingsEnc: s("settings_enc"), updatedAt: ts("updated_at").notNull(),
});

export const musicEditJobs = sqliteTable("music_edit_jobs", {
  id: pk(), kind: s("kind").notNull().default("move_retag"),
  state: text("state", { enum: ["queued", "running", "completed", "failed", "rolled_back", "cancelled"] }).notNull().default("queued"),
  fileCount: i("file_count").notNull().default(0), completedCount: i("completed_count").notNull().default(0),
  message: s("message").notNull().default(""), error: s("error").notNull().default(""), planHash: s("plan_hash").notNull().default(""),
  createdAt: ts("created_at").notNull(), startedAt: ts("started_at"), finishedAt: ts("finished_at"), updatedAt: ts("updated_at").notNull(),
});

export const musicEditFiles = sqliteTable("music_edit_files", {
  id: pk(), jobId: s("job_id").notNull(), fileId: s("file_id").notNull(), relativePath: s("relative_path").notNull().default(""),
  sourcePath: s("source_path").notNull().default(""), destinationPath: s("destination_path").notNull().default(""),
  action: s("action").notNull().default("move_retag"),
  state: text("state", { enum: ["pending", "completed", "failed", "rolled_back"] }).notNull().default("pending"),
  phase: s("phase").notNull().default(""), error: s("error").notNull().default(""), backupPath: s("backup_path").notNull().default(""),
  previousPath: s("previous_path").notNull().default(""), previousTagsJson: s("previous_tags_json").notNull().default("{}"),
  sha256Before: s("sha256_before").notNull().default(""), sha256After: s("sha256_after").notNull().default(""),
  planJson: s("plan_json").notNull().default("{}"), createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
}, (t) => [index("music_edit_files_job").on(t.jobId)]);

export const musicAcquisitionJobs = sqliteTable("music_acquisition_jobs", {
  id: pk(), dedupKey: s("dedup_key").notNull().default(""), sourceUrl: s("source_url").notNull().default(""),
  sourceKind: s("source_kind").notNull().default("link"), title: s("title").notNull().default(""), root: s("root").notNull().default(""),
  format: s("format").notNull().default(""), audioSource: s("audio_source").notNull().default(""),
  state: s("state").notNull().default("queued"), trackCount: i("track_count").notNull().default(0),
  completedCount: i("completed_count").notNull().default(0), error: s("error").notNull().default(""),
  acknowledgedAt: ts("acknowledged_at"), createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
}, (t) => [index("music_acquisition_jobs_state").on(t.state, t.id), index("music_acquisition_jobs_dedup").on(t.dedupKey)]);

export const musicAcquisitionTracks = sqliteTable("music_acquisition_tracks", {
  id: pk(), jobId: s("job_id").notNull(), position: i("position").notNull(), title: s("title").notNull(), artist: s("artist").notNull(),
  album: s("album").notNull(), albumArtist: s("album_artist").notNull().default(""), year: i("year"),
  trackNumber: i("track_number").notNull().default(1), discNumber: i("disc_number").notNull().default(1),
  durationMs: i("duration_ms").notNull().default(0), coverUrl: s("cover_url").notNull().default(""),
  sourceUrl: s("source_url").notNull().default(""), searchQuery: s("search_query").notNull().default(""),
  versionQualifiers: s("version_qualifiers").notNull().default(""), targetAlbumId: s("target_album_id"),
  targetTrackId: s("target_track_id"), recordingId: s("recording_id").notNull().default(""),
  releaseGroupId: s("release_group_id").notNull().default(""), state: s("state").notNull().default("queued"),
  error: s("error").notNull().default(""), candidateEvidenceJson: s("candidate_evidence_json").notNull().default("{}"),
  selectedSourceId: s("selected_source_id").notNull().default(""), selectedSourceUrl: s("selected_source_url").notNull().default(""),
  musicFileId: s("music_file_id"), importJobId: s("import_job_id"), createdAt: ts("created_at").notNull(),
  updatedAt: ts("updated_at").notNull(),
}, (t) => [uniqueIndex("music_acquisition_tracks_job_position").on(t.jobId, t.position), index("music_acquisition_tracks_state").on(t.state, t.id)]);

export const musicAcquisitionAttempts = sqliteTable("music_acquisition_attempts", {
  id: pk(), trackId: s("track_id").notNull(), attemptedAt: ts("attempted_at").notNull(), sourceId: s("source_id").notNull().default(""),
  sourceUrl: s("source_url").notNull().default(""), outcome: s("outcome").notNull().default(""), evidenceJson: s("evidence_json").notNull().default("[]"),
}, (t) => [index("music_acquisition_attempts_track").on(t.trackId, t.attemptedAt)]);

export const musicImportJobs = sqliteTable("music_import_jobs", {
  id: pk(), albumId: s("album_id"), root: s("root").notNull().default(""), sourcePath: s("source_path").notNull().default(""),
  state: s("state").notNull().default("running"), fileCount: i("file_count").notNull().default(0),
  importedCount: i("imported_count").notNull().default(0), error: s("error").notNull().default(""), createdAt: ts("created_at").notNull(),
  updatedAt: ts("updated_at").notNull(),
});

export const musicImportFiles = sqliteTable("music_import_files", {
  id: pk(), jobId: s("job_id").notNull(), sourcePath: s("source_path").notNull().default(""), trackId: s("track_id"),
  state: s("state").notNull().default("pending"), destinationPath: s("destination_path").notNull().default(""),
  error: s("error").notNull().default(""), createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
}, (t) => [index("music_import_files_job").on(t.jobId)]);

export const musicMonitorSettings = sqliteTable("music_monitor_settings", {
  id: i("id").primaryKey(), enabled: b("enabled").notNull().default(false), intervalHours: i("interval_hours").notNull().default(24),
  nextRun: ts("next_run").notNull().default(0), lastRun: ts("last_run").notNull().default(0), lastError: s("last_error").notNull().default(""),
  updatedAt: ts("updated_at").notNull(),
});

export const musicMonitorSources = sqliteTable("music_monitor_sources", {
  id: pk(), url: s("url").notNull(), title: s("title").notNull().default(""), kind: s("kind").notNull().default("playlist"),
  provider: s("provider").notNull().default(""), enabled: b("enabled").notNull().default(true), lastChecked: ts("last_checked").notNull().default(0),
  lastError: s("last_error").notNull().default(""), createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
}, (t) => [uniqueIndex("music_monitor_sources_url").on(t.url)]);

export const musicMonitorSeen = sqliteTable("music_monitor_seen", {
  sourceId: s("source_id").notNull(), trackKey: s("track_key").notNull(), firstSeen: ts("first_seen").notNull(),
}, (t) => [primaryKey({ columns: [t.sourceId, t.trackKey] })]);

export const musicQualityProfiles = sqliteTable("music_quality_profiles", {
  id: pk(), name: s("name").notNull(), codec: text("codec", { enum: ["original", "flac", "mp3", "aac", "opus"] }).notNull(),
  bitrateKbps: i("bitrate_kbps"), compressionLevel: i("compression_level"), vbr: b("vbr").notNull().default(false),
  requireLossless: b("require_lossless").notNull().default(false), keepOriginal: b("keep_original").notNull().default(false),
  createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
}, (t) => [uniqueIndex("music_quality_profiles_name").on(t.name)]);

export const musicConversionJobs = sqliteTable("music_conversion_jobs", {
  id: pk(), fileId: s("file_id").notNull(), kind: s("kind").notNull().default("library"), profileKey: s("profile_key").notNull(),
  state: s("state").notNull().default("queued"), progress: i("progress").notNull().default(0), attempts: i("attempts").notNull().default(0),
  nextRun: ts("next_run").notNull().default(0), leaseUntil: ts("lease_until").notNull().default(0), error: s("error").notNull().default(""),
  message: s("message").notNull().default(""), outputFileId: s("output_file_id"), createdAt: ts("created_at").notNull(),
  updatedAt: ts("updated_at").notNull(),
}, (t) => [index("music_conversion_jobs_state").on(t.state, t.nextRun), index("music_conversion_jobs_file").on(t.fileId)]);

export const musicStreamCache = sqliteTable("music_stream_cache", {
  id: pk(), fileId: s("file_id").notNull(), profileKey: s("profile_key").notNull(), relativePath: s("relative_path").notNull(),
  sizeBytes: i("size_bytes").notNull(), sourceSha256: s("source_sha256").notNull().default(""), codec: s("codec").notNull().default(""),
  bitrateKbps: i("bitrate_kbps").notNull().default(0), createdAt: ts("created_at").notNull(), lastUsedAt: ts("last_used_at").notNull(),
}, (t) => [uniqueIndex("music_stream_cache_key").on(t.fileId, t.profileKey)]);

export const musicLibraryPlaylists = sqliteTable("music_library_playlists", {
  id: pk(), name: s("name").notNull(), revision: i("revision").notNull().default(1), createdAt: ts("created_at").notNull(),
  updatedAt: ts("updated_at").notNull(),
});

export const musicLibraryPlaylistEntries = sqliteTable("music_library_playlist_entries", {
  playlistId: s("playlist_id").notNull(), trackId: s("track_id").notNull(), position: i("position").notNull(),
}, (t) => [primaryKey({ columns: [t.playlistId, t.trackId] }), uniqueIndex("music_library_playlist_entries_position").on(t.playlistId, t.position)]);

export const musicServerSettings = sqliteTable("music_server_settings", {
  id: i("id").primaryKey(), enabled: b("enabled").notNull().default(false), revision: i("revision").notNull().default(1),
  updatedAt: ts("updated_at").notNull(),
});

export const musicServerUsers = sqliteTable("music_server_users", {
  id: pk(), userId: s("user_id").notNull(), username: s("username").notNull(), passwordEnc: s("password_enc").notNull(),
  passwordGenerated: b("password_generated").notNull().default(false), enabled: b("enabled").notNull().default(true),
  scrobblingEnabled: b("scrobbling_enabled").notNull().default(true), adminRole: b("admin_role").notNull().default(false),
  settingsRole: b("settings_role").notNull().default(false), downloadRole: b("download_role").notNull().default(true),
  uploadRole: b("upload_role").notNull().default(false), playlistRole: b("playlist_role").notNull().default(true),
  coverArtRole: b("cover_art_role").notNull().default(true), shareRole: b("share_role").notNull().default(false),
  streamQuality: s("stream_quality").notNull().default(""), downloadProfile: s("download_profile").notNull().default(""),
  createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(), lastUsedAt: ts("last_used_at").notNull().default(0),
}, (t) => [uniqueIndex("music_server_users_username").on(t.username), uniqueIndex("music_server_users_user").on(t.userId)]);

export const musicPlaybackMarks = sqliteTable("music_playback_marks", {
  id: pk(), serverUserId: s("server_user_id").notNull(), kind: s("kind").notNull(), objectId: s("object_id").notNull(),
  starredAt: ts("starred_at").notNull().default(0), rating: i("rating").notNull().default(0), updatedAt: ts("updated_at").notNull(),
}, (t) => [uniqueIndex("music_playback_marks_key").on(t.serverUserId, t.kind, t.objectId)]);

export const musicPlaylists = sqliteTable("music_playlists", {
  id: pk(), serverUserId: s("server_user_id").notNull(), name: s("name").notNull(), comment: s("comment").notNull().default(""),
  public: b("public").notNull().default(false), createdAt: ts("created_at").notNull(), updatedAt: ts("updated_at").notNull(),
});

export const musicPlaylistEntries = sqliteTable("music_playlist_entries", {
  id: pk(), playlistId: s("playlist_id").notNull(), fileId: s("file_id").notNull(), position: i("position").notNull(),
}, (t) => [index("music_playlist_entries_playlist").on(t.playlistId, t.position)]);

export const musicPlayQueue = sqliteTable("music_play_queue", {
  serverUserId: pk("server_user_id"), currentFileId: s("current_file_id"), currentIndex: i("current_index").notNull().default(-1),
  positionMs: i("position_ms").notNull().default(0), changedAt: ts("changed_at").notNull(), changedBy: s("changed_by").notNull().default(""),
});

export const musicPlayQueueEntries = sqliteTable("music_play_queue_entries", {
  serverUserId: s("server_user_id").notNull(), position: i("position").notNull(), fileId: s("file_id").notNull(),
}, (t) => [primaryKey({ columns: [t.serverUserId, t.position] })]);

export const musicPlayEvents = sqliteTable("music_play_events", {
  id: pk(), serverUserId: s("server_user_id").notNull(), fileId: s("file_id").notNull(), playedAt: ts("played_at").notNull(),
  client: s("client").notNull().default(""), submission: b("submission").notNull().default(true),
}, (t) => [index("music_play_events_user").on(t.serverUserId, t.playedAt)]);

export const musicNowPlaying = sqliteTable("music_now_playing", {
  serverUserId: pk("server_user_id"), fileId: s("file_id").notNull(), startedAt: ts("started_at").notNull(),
  client: s("client").notNull().default(""),
});
