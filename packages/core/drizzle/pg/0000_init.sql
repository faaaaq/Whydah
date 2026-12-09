CREATE TABLE IF NOT EXISTS "activity" (
	"id" text PRIMARY KEY NOT NULL,
	"at" bigint NOT NULL,
	"level" text DEFAULT 'info' NOT NULL,
	"category" text NOT NULL,
	"title" text NOT NULL,
	"message" text,
	"item_id" text,
	"grab_id" text,
	"job_id" text
);

CREATE INDEX IF NOT EXISTS "activity_at" ON "activity" ("at");

CREATE TABLE IF NOT EXISTS "anime_mappings" (
	"id" text PRIMARY KEY NOT NULL,
	"item_id" text NOT NULL,
	"anidb_id" bigint,
	"mapping" text NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS "announcement_filters" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"enabled" bigint DEFAULT 1 NOT NULL,
	"sources" text,
	"filter" text,
	"template" text,
	"action" text,
	"client_id" text,
	"cooldown_sec" bigint DEFAULT 600 NOT NULL,
	"priority" bigint DEFAULT 10 NOT NULL,
	"dry_run" bigint DEFAULT 0 NOT NULL
);

CREATE TABLE IF NOT EXISTS "announcements" (
	"id" text PRIMARY KEY NOT NULL,
	"at" bigint NOT NULL,
	"source" text NOT NULL,
	"release" text NOT NULL,
	"matched_filter_id" text,
	"match_score" bigint,
	"grabbed" bigint DEFAULT 0 NOT NULL,
	"rejected_reason" text,
	"status" text DEFAULT 'seen' NOT NULL
);

CREATE INDEX IF NOT EXISTS "announcements_at" ON "announcements" ("at");

CREATE TABLE IF NOT EXISTS "artwork_cache" (
	"id" text PRIMARY KEY NOT NULL,
	"url_hash" text NOT NULL,
	"url" text NOT NULL,
	"path" text NOT NULL,
	"content_type" text,
	"size" bigint,
	"fetched_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "artwork_url_hash" ON "artwork_cache" ("url_hash");

CREATE TABLE IF NOT EXISTS "audit_log" (
	"id" text PRIMARY KEY NOT NULL,
	"at" bigint NOT NULL,
	"user_id" text,
	"action" text NOT NULL,
	"target" text,
	"detail" text,
	"ip" text
);

CREATE INDEX IF NOT EXISTS "audit_at" ON "audit_log" ("at");

CREATE TABLE IF NOT EXISTS "automation_rules" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"trigger_type" text NOT NULL,
	"conditions" text,
	"actions" text,
	"enabled" bigint DEFAULT 1 NOT NULL,
	"dry_run" bigint DEFAULT 0 NOT NULL,
	"last_run_at" bigint
);

CREATE TABLE IF NOT EXISTS "backups" (
	"id" text PRIMARY KEY NOT NULL,
	"at" bigint NOT NULL,
	"path" text NOT NULL,
	"size" bigint,
	"kind" text DEFAULT 'db' NOT NULL,
	"status" text DEFAULT 'ok' NOT NULL
);

CREATE TABLE IF NOT EXISTS "blocklist" (
	"id" text PRIMARY KEY NOT NULL,
	"item_id" text,
	"release_title" text NOT NULL,
	"indexer_id" text,
	"reason" text,
	"at" bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS "custom_formats" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"include_when" text,
	"exclude_when" text,
	"score_default" bigint DEFAULT 0 NOT NULL,
	"builtin_key" text
);

CREATE TABLE IF NOT EXISTS "download_clients" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"kind" text NOT NULL,
	"engine" text NOT NULL,
	"url" text NOT NULL,
	"username" text,
	"password_enc" text,
	"api_key_enc" text,
	"category" text,
	"priority" bigint DEFAULT 1 NOT NULL,
	"enabled" bigint DEFAULT 1 NOT NULL,
	"download_dir" text,
	"vpn_policy" text DEFAULT 'require' NOT NULL,
	"health" text
);

CREATE TABLE IF NOT EXISTS "download_routing_rules" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"when" text,
	"prefer" text NOT NULL,
	"client_id" text,
	"sort_order" bigint DEFAULT 0 NOT NULL,
	"enabled" bigint DEFAULT 1 NOT NULL
);

CREATE TABLE IF NOT EXISTS "downloads" (
	"id" text PRIMARY KEY NOT NULL,
	"grab_id" text,
	"client_id" text NOT NULL,
	"external_id" text NOT NULL,
	"title" text NOT NULL,
	"kind" text NOT NULL,
	"size" bigint DEFAULT 0 NOT NULL,
	"downloaded" bigint DEFAULT 0 NOT NULL,
	"uploaded" bigint DEFAULT 0 NOT NULL,
	"ratio" bigint DEFAULT 0 NOT NULL,
	"speed" bigint DEFAULT 0 NOT NULL,
	"eta" bigint,
	"status" text DEFAULT 'downloading' NOT NULL,
	"category" text,
	"info" text,
	"files" text,
	"trackers" text,
	"seeding_policy_id" text,
	"policy_state" text,
	"last_update_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "downloads_client_external" ON "downloads" ("client_id","external_id");

CREATE TABLE IF NOT EXISTS "episodes" (
	"id" text PRIMARY KEY NOT NULL,
	"item_id" text NOT NULL,
	"season_id" text,
	"season_number" bigint NOT NULL,
	"episode_number" bigint NOT NULL,
	"absolute_number" bigint,
	"air_date" bigint,
	"title" text,
	"monitored" bigint DEFAULT 1 NOT NULL,
	"has_file" bigint DEFAULT 0 NOT NULL,
	"scene_season" bigint,
	"scene_episode" bigint,
	"tvdb_id" bigint,
	"anidb_id" bigint,
	"mapping_source" text DEFAULT 'provider' NOT NULL,
	"mapping_confidence" text DEFAULT 'high' NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "episodes_item_season_ep" ON "episodes" ("item_id","season_number","episode_number");

CREATE INDEX IF NOT EXISTS "episodes_item_abs" ON "episodes" ("item_id","absolute_number");

CREATE TABLE IF NOT EXISTS "events_outbox" (
	"id" text PRIMARY KEY NOT NULL,
	"at" bigint NOT NULL,
	"type" text NOT NULL,
	"payload" text,
	"processed_at" bigint
);

CREATE TABLE IF NOT EXISTS "file_history" (
	"id" text PRIMARY KEY NOT NULL,
	"media_file_id" text,
	"action" text NOT NULL,
	"from_path" text,
	"to_path" text,
	"reason" text,
	"at" bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS "grabs" (
	"id" text PRIMARY KEY NOT NULL,
	"decision_id" text,
	"download_client_id" text,
	"download_id" text,
	"added_at" bigint NOT NULL,
	"status" text DEFAULT 'queued' NOT NULL,
	"failure_reason" text
);

CREATE TABLE IF NOT EXISTS "import_lists" (
	"id" text PRIMARY KEY NOT NULL,
	"kind" text NOT NULL,
	"name" text NOT NULL,
	"settings_enc" text,
	"auto_monitor" bigint DEFAULT 0 NOT NULL,
	"sync_interval_min" bigint DEFAULT 1440 NOT NULL,
	"enabled" bigint DEFAULT 1 NOT NULL,
	"last_sync_at" bigint
);

CREATE TABLE IF NOT EXISTS "indexers" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"kind" text NOT NULL,
	"base_url" text NOT NULL,
	"api_key_enc" text,
	"settings" text,
	"categories" text,
	"caps" text,
	"priority" bigint DEFAULT 25 NOT NULL,
	"enabled" bigint DEFAULT 1 NOT NULL,
	"enable_movies" bigint DEFAULT 1 NOT NULL,
	"enable_tv" bigint DEFAULT 1 NOT NULL,
	"enable_anime" bigint DEFAULT 1 NOT NULL,
	"health" text,
	"last_test_at" bigint
);

CREATE TABLE IF NOT EXISTS "item_versions" (
	"id" text PRIMARY KEY NOT NULL,
	"item_id" text NOT NULL,
	"name" text NOT NULL,
	"kind" text DEFAULT 'edition' NOT NULL,
	"quality_profile_id" text,
	"release_profile_id" text,
	"monitored" bigint DEFAULT 1 NOT NULL,
	"is_preferred" bigint DEFAULT 0 NOT NULL,
	"cutoff_override" bigint,
	"naming_override" text,
	"preferred_languages" text,
	"created_at" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "item_versions_item" ON "item_versions" ("item_id");

CREATE TABLE IF NOT EXISTS "jobs" (
	"id" text PRIMARY KEY NOT NULL,
	"type" text NOT NULL,
	"category" text DEFAULT 'normal' NOT NULL,
	"priority" bigint DEFAULT 5 NOT NULL,
	"status" text DEFAULT 'queued' NOT NULL,
	"dedupe_key" text,
	"payload" text,
	"attempts" bigint DEFAULT 0 NOT NULL,
	"max_attempts" bigint DEFAULT 3 NOT NULL,
	"timeout_ms" bigint DEFAULT 300000 NOT NULL,
	"resources" text,
	"run_at" bigint NOT NULL,
	"started_at" bigint,
	"finished_at" bigint,
	"heartbeat_at" bigint,
	"progress" bigint,
	"result" text,
	"error" text
);

CREATE INDEX IF NOT EXISTS "jobs_claim" ON "jobs" ("status","priority","run_at");

CREATE UNIQUE INDEX IF NOT EXISTS "jobs_dedupe_active" ON "jobs" ("dedupe_key") WHERE status IN ('queued','running');

CREATE TABLE IF NOT EXISTS "library_items" (
	"id" text PRIMARY KEY NOT NULL,
	"kind" text NOT NULL,
	"title" text NOT NULL,
	"sort_title" text NOT NULL,
	"title_lower" text DEFAULT '' NOT NULL,
	"year" bigint,
	"status" text DEFAULT 'released' NOT NULL,
	"monitored" bigint DEFAULT 1 NOT NULL,
	"root_folder_id" text,
	"quality_profile_id" text,
	"release_profile_id" text,
	"content_category" text DEFAULT 'general' NOT NULL,
	"overview" text,
	"images" text,
	"tags" text,
	"tmdb_id" bigint,
	"tvdb_id" bigint,
	"anidb_id" bigint,
	"imdb_id" text,
	"runtime_ms" bigint,
	"added_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "library_items_kind" ON "library_items" ("kind");

CREATE INDEX IF NOT EXISTS "library_items_title" ON "library_items" ("title");

CREATE INDEX IF NOT EXISTS "library_items_tmdb" ON "library_items" ("tmdb_id");

CREATE INDEX IF NOT EXISTS "library_items_tvdb" ON "library_items" ("tvdb_id");

CREATE TABLE IF NOT EXISTS "media_analysis" (
	"id" text PRIMARY KEY NOT NULL,
	"path" text NOT NULL,
	"size" bigint NOT NULL,
	"mtime" bigint NOT NULL,
	"dev" text,
	"inode" text,
	"analyzer_version" text NOT NULL,
	"video" text,
	"audio" text,
	"subtitles" text,
	"container" text,
	"duration_ms" bigint,
	"bitrate" bigint,
	"hdr" text,
	"audio_languages" text,
	"audio_language_confidence" text,
	"completeness" text DEFAULT 'full' NOT NULL,
	"analyzed_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "media_analysis_identity" ON "media_analysis" ("path","size","mtime","analyzer_version");

CREATE TABLE IF NOT EXISTS "media_files" (
	"id" text PRIMARY KEY NOT NULL,
	"path" text NOT NULL,
	"size" bigint NOT NULL,
	"mtime" bigint NOT NULL,
	"dev" text,
	"inode" text,
	"kind" text,
	"item_id" text,
	"episode_id" text,
	"version_id" text,
	"parsed_title" text,
	"parsed_year" bigint,
	"parsed_season" bigint,
	"parsed_episode" bigint,
	"parsed_absolute" bigint,
	"parsed_group" text,
	"parsed_release" text,
	"quality_json" text,
	"analysis_id" text,
	"status" text DEFAULT 'ok' NOT NULL,
	"added_at" bigint NOT NULL,
	"last_seen_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "media_files_path" ON "media_files" ("path");

CREATE INDEX IF NOT EXISTS "media_files_item" ON "media_files" ("item_id");

CREATE INDEX IF NOT EXISTS "media_files_status" ON "media_files" ("status");

CREATE TABLE IF NOT EXISTS "metadata_cache" (
	"id" text PRIMARY KEY NOT NULL,
	"provider" text NOT NULL,
	"cache_key" text NOT NULL,
	"payload" text,
	"fetched_at" bigint NOT NULL,
	"expires_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "metadata_cache_key" ON "metadata_cache" ("cache_key");

CREATE INDEX IF NOT EXISTS "metadata_cache_expiry" ON "metadata_cache" ("expires_at");

CREATE TABLE IF NOT EXISTS "metadata_providers" (
	"id" text PRIMARY KEY NOT NULL,
	"kind" text NOT NULL,
	"name" text NOT NULL,
	"api_key_enc" text,
	"enabled" bigint DEFAULT 1 NOT NULL,
	"priority" bigint DEFAULT 10 NOT NULL,
	"rate_limit" text,
	"capabilities" text
);

CREATE TABLE IF NOT EXISTS "metadata_request_stats" (
	"id" text PRIMARY KEY NOT NULL,
	"provider" text NOT NULL,
	"window_start" bigint NOT NULL,
	"count" bigint DEFAULT 0 NOT NULL,
	"failures" bigint DEFAULT 0 NOT NULL,
	"rate_limited" bigint DEFAULT 0 NOT NULL,
	"total_latency_ms" bigint DEFAULT 0 NOT NULL
);

CREATE TABLE IF NOT EXISTS "naming_configs" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"preset" text DEFAULT 'plex' NOT NULL,
	"movie_folder" text,
	"movie_file" text,
	"edition_suffix" text,
	"series_folder" text,
	"season_folder" text,
	"episode_file" text,
	"multi_episode_file" text,
	"specials_folder" text
);

CREATE TABLE IF NOT EXISTS "notification_providers" (
	"id" text PRIMARY KEY NOT NULL,
	"kind" text NOT NULL,
	"name" text NOT NULL,
	"settings_enc" text,
	"enabled" bigint DEFAULT 1 NOT NULL
);

CREATE TABLE IF NOT EXISTS "notification_rules" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"trigger_type" text NOT NULL,
	"when" text,
	"provider_ids" text,
	"enabled" bigint DEFAULT 1 NOT NULL
);

CREATE TABLE IF NOT EXISTS "plugins" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"version" text NOT NULL,
	"api_version" text NOT NULL,
	"permissions" text,
	"enabled" bigint DEFAULT 0 NOT NULL,
	"status" text DEFAULT 'loaded' NOT NULL,
	"error" text
);

CREATE TABLE IF NOT EXISTS "quality_definitions" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"source" text,
	"resolution" bigint,
	"modifier" text,
	"sort_order" bigint NOT NULL,
	"min_size_mb" bigint,
	"max_size_mb" bigint
);

CREATE TABLE IF NOT EXISTS "quality_profiles" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"cutoff_quality_id" bigint,
	"upgrade_allowed" bigint DEFAULT 1 NOT NULL,
	"items" text,
	"min_size_mb" bigint,
	"max_size_mb" bigint,
	"custom_format_scores" text,
	"description" text
);

CREATE TABLE IF NOT EXISTS "release_decisions" (
	"id" text PRIMARY KEY NOT NULL,
	"item_id" text,
	"episode_id" text,
	"version_id" text,
	"source" text NOT NULL,
	"indexer_id" text,
	"release" text NOT NULL,
	"score" bigint DEFAULT 0 NOT NULL,
	"accepted" bigint DEFAULT 0 NOT NULL,
	"reasons" text,
	"created_at" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "release_decisions_item" ON "release_decisions" ("item_id","created_at");

CREATE TABLE IF NOT EXISTS "release_profiles" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"category" text DEFAULT 'general' NOT NULL,
	"required_terms" text,
	"ignored_terms" text,
	"preferred_groups" text,
	"blocked_groups" text,
	"audio_policy" text DEFAULT 'any' NOT NULL,
	"subtitle_language" text,
	"allow_unverified_audio" bigint DEFAULT 0 NOT NULL,
	"preferred_sources" text,
	"preferred_codecs" text,
	"batch_preference" text
);

CREATE TABLE IF NOT EXISTS "root_folders" (
	"id" text PRIMARY KEY NOT NULL,
	"path" text NOT NULL,
	"category" text NOT NULL,
	"free_space_min_gb" bigint,
	"quota_gb" bigint,
	"naming_preset" text
);

CREATE TABLE IF NOT EXISTS "schedules" (
	"id" text PRIMARY KEY NOT NULL,
	"job_type" text NOT NULL,
	"cron" text NOT NULL,
	"payload" text,
	"enabled" bigint DEFAULT 1 NOT NULL,
	"last_run_at" bigint,
	"next_run_at" bigint
);

CREATE TABLE IF NOT EXISTS "seasons" (
	"id" text PRIMARY KEY NOT NULL,
	"item_id" text NOT NULL,
	"season_number" bigint NOT NULL,
	"monitored" bigint DEFAULT 1 NOT NULL,
	"overview" text,
	"images" text
);

CREATE UNIQUE INDEX IF NOT EXISTS "seasons_item_number" ON "seasons" ("item_id","season_number");

CREATE TABLE IF NOT EXISTS "seeding_policies" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"applies_to" text DEFAULT 'any' NOT NULL,
	"match" text,
	"conditions" text,
	"action" text DEFAULT 'pause' NOT NULL,
	"priority" bigint DEFAULT 10 NOT NULL,
	"enabled" bigint DEFAULT 1 NOT NULL
);

CREATE TABLE IF NOT EXISTS "sessions" (
	"id" text PRIMARY KEY NOT NULL,
	"user_id" text NOT NULL,
	"token_hash" text NOT NULL,
	"csrf_token" text NOT NULL,
	"created_at" bigint NOT NULL,
	"expires_at" bigint NOT NULL,
	"last_seen_at" bigint NOT NULL,
	"ip" text,
	"user_agent" text
);

CREATE UNIQUE INDEX IF NOT EXISTS "sessions_token" ON "sessions" ("token_hash");

CREATE INDEX IF NOT EXISTS "sessions_user" ON "sessions" ("user_id");

CREATE TABLE IF NOT EXISTS "settings" (
	"key" text PRIMARY KEY NOT NULL,
	"value" text NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS "tracker_catalog" (
	"id" text PRIMARY KEY NOT NULL,
	"slug" text NOT NULL,
	"name" text NOT NULL,
	"type" text NOT NULL,
	"website" text,
	"description" text,
	"categories" text,
	"auth_kind" text,
	"invitation" text,
	"definition" text,
	"updated_at" bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS "users" (
	"id" text PRIMARY KEY NOT NULL,
	"username" text NOT NULL,
	"password_hash" text NOT NULL,
	"role" text DEFAULT 'admin' NOT NULL,
	"api_key_hash" text,
	"api_key_prefix" text,
	"created_at" bigint NOT NULL,
	"last_login_at" bigint,
	"disabled" bigint DEFAULT 0 NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "users_username" ON "users" ("username");

CREATE TABLE IF NOT EXISTS "vpn_configs" (
	"id" text PRIMARY KEY NOT NULL,
	"provider" text NOT NULL,
	"protocol" text NOT NULL,
	"server" text,
	"country" text,
	"config_enc" text,
	"scope" text DEFAULT 'torrent' NOT NULL,
	"enabled" bigint DEFAULT 0 NOT NULL,
	"auto_reconnect" bigint DEFAULT 1 NOT NULL
);
