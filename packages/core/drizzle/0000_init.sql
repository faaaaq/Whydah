CREATE TABLE `activity` (
	`id` text PRIMARY KEY NOT NULL,
	`at` integer NOT NULL,
	`level` text DEFAULT 'info' NOT NULL,
	`category` text NOT NULL,
	`title` text NOT NULL,
	`message` text,
	`item_id` text,
	`grab_id` text,
	`job_id` text
);

CREATE INDEX `activity_at` ON `activity` (`at`);
CREATE TABLE `anime_mappings` (
	`id` text PRIMARY KEY NOT NULL,
	`item_id` text NOT NULL,
	`anidb_id` integer,
	`mapping` text NOT NULL,
	`updated_at` integer NOT NULL
);

CREATE TABLE `announcement_filters` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`enabled` integer DEFAULT true NOT NULL,
	`sources` text,
	`filter` text,
	`template` text,
	`action` text,
	`client_id` text,
	`cooldown_sec` integer DEFAULT 600 NOT NULL,
	`priority` integer DEFAULT 10 NOT NULL,
	`dry_run` integer DEFAULT false NOT NULL
);

CREATE TABLE `announcements` (
	`id` text PRIMARY KEY NOT NULL,
	`at` integer NOT NULL,
	`source` text NOT NULL,
	`release` text NOT NULL,
	`matched_filter_id` text,
	`match_score` integer,
	`grabbed` integer DEFAULT false NOT NULL,
	`rejected_reason` text,
	`status` text DEFAULT 'seen' NOT NULL
);

CREATE INDEX `announcements_at` ON `announcements` (`at`);
CREATE TABLE `artwork_cache` (
	`id` text PRIMARY KEY NOT NULL,
	`url_hash` text NOT NULL,
	`url` text NOT NULL,
	`path` text NOT NULL,
	`content_type` text,
	`size` integer,
	`fetched_at` integer NOT NULL
);

CREATE UNIQUE INDEX `artwork_url_hash` ON `artwork_cache` (`url_hash`);
CREATE TABLE `audit_log` (
	`id` text PRIMARY KEY NOT NULL,
	`at` integer NOT NULL,
	`user_id` text,
	`action` text NOT NULL,
	`target` text,
	`detail` text,
	`ip` text
);

CREATE INDEX `audit_at` ON `audit_log` (`at`);
CREATE TABLE `automation_rules` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`trigger_type` text NOT NULL,
	`conditions` text,
	`actions` text,
	`enabled` integer DEFAULT true NOT NULL,
	`dry_run` integer DEFAULT false NOT NULL,
	`last_run_at` integer
);

CREATE TABLE `backups` (
	`id` text PRIMARY KEY NOT NULL,
	`at` integer NOT NULL,
	`path` text NOT NULL,
	`size` integer,
	`kind` text DEFAULT 'db' NOT NULL,
	`status` text DEFAULT 'ok' NOT NULL
);

CREATE TABLE `blocklist` (
	`id` text PRIMARY KEY NOT NULL,
	`item_id` text,
	`release_title` text NOT NULL,
	`indexer_id` text,
	`reason` text,
	`at` integer NOT NULL
);

CREATE TABLE `custom_formats` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`include_when` text,
	`exclude_when` text,
	`score_default` integer DEFAULT 0 NOT NULL,
	`builtin_key` text
);

CREATE TABLE `download_clients` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`kind` text NOT NULL,
	`engine` text NOT NULL,
	`url` text NOT NULL,
	`username` text,
	`password_enc` text,
	`api_key_enc` text,
	`category` text,
	`priority` integer DEFAULT 1 NOT NULL,
	`enabled` integer DEFAULT true NOT NULL,
	`download_dir` text,
	`vpn_policy` text DEFAULT 'require' NOT NULL,
	`health` text
);

CREATE TABLE `download_routing_rules` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`when` text,
	`prefer` text NOT NULL,
	`client_id` text,
	`sort_order` integer DEFAULT 0 NOT NULL,
	`enabled` integer DEFAULT true NOT NULL
);

CREATE TABLE `downloads` (
	`id` text PRIMARY KEY NOT NULL,
	`grab_id` text,
	`client_id` text NOT NULL,
	`external_id` text NOT NULL,
	`title` text NOT NULL,
	`kind` text NOT NULL,
	`size` integer DEFAULT 0 NOT NULL,
	`downloaded` integer DEFAULT 0 NOT NULL,
	`uploaded` integer DEFAULT 0 NOT NULL,
	`ratio` integer DEFAULT 0 NOT NULL,
	`speed` integer DEFAULT 0 NOT NULL,
	`eta` integer,
	`status` text DEFAULT 'downloading' NOT NULL,
	`category` text,
	`info` text,
	`files` text,
	`trackers` text,
	`seeding_policy_id` text,
	`policy_state` text,
	`last_update_at` integer NOT NULL
);

CREATE UNIQUE INDEX `downloads_client_external` ON `downloads` (`client_id`,`external_id`);
CREATE TABLE `episodes` (
	`id` text PRIMARY KEY NOT NULL,
	`item_id` text NOT NULL,
	`season_id` text,
	`season_number` integer NOT NULL,
	`episode_number` integer NOT NULL,
	`absolute_number` integer,
	`air_date` integer,
	`title` text,
	`monitored` integer DEFAULT true NOT NULL,
	`has_file` integer DEFAULT false NOT NULL,
	`scene_season` integer,
	`scene_episode` integer,
	`tvdb_id` integer,
	`anidb_id` integer,
	`mapping_source` text DEFAULT 'provider' NOT NULL,
	`mapping_confidence` text DEFAULT 'high' NOT NULL
);

CREATE UNIQUE INDEX `episodes_item_season_ep` ON `episodes` (`item_id`,`season_number`,`episode_number`);
CREATE INDEX `episodes_item_abs` ON `episodes` (`item_id`,`absolute_number`);
CREATE TABLE `events_outbox` (
	`id` text PRIMARY KEY NOT NULL,
	`at` integer NOT NULL,
	`type` text NOT NULL,
	`payload` text,
	`processed_at` integer
);

CREATE TABLE `file_history` (
	`id` text PRIMARY KEY NOT NULL,
	`media_file_id` text,
	`action` text NOT NULL,
	`from_path` text,
	`to_path` text,
	`reason` text,
	`at` integer NOT NULL
);

CREATE TABLE `grabs` (
	`id` text PRIMARY KEY NOT NULL,
	`decision_id` text,
	`download_client_id` text,
	`download_id` text,
	`added_at` integer NOT NULL,
	`status` text DEFAULT 'queued' NOT NULL,
	`failure_reason` text
);

CREATE TABLE `import_lists` (
	`id` text PRIMARY KEY NOT NULL,
	`kind` text NOT NULL,
	`name` text NOT NULL,
	`settings_enc` text,
	`auto_monitor` integer DEFAULT false NOT NULL,
	`sync_interval_min` integer DEFAULT 1440 NOT NULL,
	`enabled` integer DEFAULT true NOT NULL,
	`last_sync_at` integer
);

CREATE TABLE `indexers` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`kind` text NOT NULL,
	`base_url` text NOT NULL,
	`api_key_enc` text,
	`settings` text,
	`categories` text,
	`caps` text,
	`priority` integer DEFAULT 25 NOT NULL,
	`enabled` integer DEFAULT true NOT NULL,
	`enable_movies` integer DEFAULT true NOT NULL,
	`enable_tv` integer DEFAULT true NOT NULL,
	`enable_anime` integer DEFAULT true NOT NULL,
	`health` text,
	`last_test_at` integer
);

CREATE TABLE `item_versions` (
	`id` text PRIMARY KEY NOT NULL,
	`item_id` text NOT NULL,
	`name` text NOT NULL,
	`kind` text DEFAULT 'edition' NOT NULL,
	`quality_profile_id` text,
	`release_profile_id` text,
	`monitored` integer DEFAULT true NOT NULL,
	`is_preferred` integer DEFAULT false NOT NULL,
	`cutoff_override` integer,
	`naming_override` text,
	`preferred_languages` text,
	`created_at` integer NOT NULL
);

CREATE INDEX `item_versions_item` ON `item_versions` (`item_id`);
CREATE TABLE `jobs` (
	`id` text PRIMARY KEY NOT NULL,
	`type` text NOT NULL,
	`category` text DEFAULT 'normal' NOT NULL,
	`priority` integer DEFAULT 5 NOT NULL,
	`status` text DEFAULT 'queued' NOT NULL,
	`dedupe_key` text,
	`payload` text,
	`attempts` integer DEFAULT 0 NOT NULL,
	`max_attempts` integer DEFAULT 3 NOT NULL,
	`timeout_ms` integer DEFAULT 300000 NOT NULL,
	`resources` text,
	`run_at` integer NOT NULL,
	`started_at` integer,
	`finished_at` integer,
	`heartbeat_at` integer,
	`progress` integer,
	`result` text,
	`error` text
);

CREATE INDEX `jobs_claim` ON `jobs` (`status`,`priority`,`run_at`);
CREATE UNIQUE INDEX `jobs_dedupe_active` ON `jobs` (`dedupe_key`) WHERE status IN ('queued','running');
CREATE TABLE `library_items` (
	`id` text PRIMARY KEY NOT NULL,
	`kind` text NOT NULL,
	`title` text NOT NULL,
	`sort_title` text NOT NULL,
	`title_lower` text DEFAULT '' NOT NULL,
	`year` integer,
	`status` text DEFAULT 'released' NOT NULL,
	`monitored` integer DEFAULT true NOT NULL,
	`root_folder_id` text,
	`quality_profile_id` text,
	`release_profile_id` text,
	`content_category` text DEFAULT 'general' NOT NULL,
	`overview` text,
	`images` text,
	`tags` text,
	`tmdb_id` integer,
	`tvdb_id` integer,
	`anidb_id` integer,
	`imdb_id` text,
	`runtime_ms` integer,
	`added_at` integer NOT NULL,
	`updated_at` integer NOT NULL
);

CREATE INDEX `library_items_kind` ON `library_items` (`kind`);
CREATE INDEX `library_items_title` ON `library_items` (`title`);
CREATE INDEX `library_items_tmdb` ON `library_items` (`tmdb_id`);
CREATE INDEX `library_items_tvdb` ON `library_items` (`tvdb_id`);
CREATE TABLE `media_analysis` (
	`id` text PRIMARY KEY NOT NULL,
	`path` text NOT NULL,
	`size` integer NOT NULL,
	`mtime` integer NOT NULL,
	`dev` text,
	`inode` text,
	`analyzer_version` text NOT NULL,
	`video` text,
	`audio` text,
	`subtitles` text,
	`container` text,
	`duration_ms` integer,
	`bitrate` integer,
	`hdr` text,
	`audio_languages` text,
	`audio_language_confidence` text,
	`completeness` text DEFAULT 'full' NOT NULL,
	`analyzed_at` integer NOT NULL
);

CREATE UNIQUE INDEX `media_analysis_identity` ON `media_analysis` (`path`,`size`,`mtime`,`analyzer_version`);
CREATE TABLE `media_files` (
	`id` text PRIMARY KEY NOT NULL,
	`path` text NOT NULL,
	`size` integer NOT NULL,
	`mtime` integer NOT NULL,
	`dev` text,
	`inode` text,
	`kind` text,
	`item_id` text,
	`episode_id` text,
	`version_id` text,
	`parsed_title` text,
	`parsed_year` integer,
	`parsed_season` integer,
	`parsed_episode` integer,
	`parsed_absolute` integer,
	`parsed_group` text,
	`parsed_release` text,
	`quality_json` text,
	`analysis_id` text,
	`status` text DEFAULT 'ok' NOT NULL,
	`added_at` integer NOT NULL,
	`last_seen_at` integer NOT NULL
);

CREATE UNIQUE INDEX `media_files_path` ON `media_files` (`path`);
CREATE INDEX `media_files_item` ON `media_files` (`item_id`);
CREATE INDEX `media_files_status` ON `media_files` (`status`);
CREATE TABLE `metadata_cache` (
	`id` text PRIMARY KEY NOT NULL,
	`provider` text NOT NULL,
	`cache_key` text NOT NULL,
	`payload` text,
	`fetched_at` integer NOT NULL,
	`expires_at` integer NOT NULL
);

CREATE UNIQUE INDEX `metadata_cache_key` ON `metadata_cache` (`cache_key`);
CREATE INDEX `metadata_cache_expiry` ON `metadata_cache` (`expires_at`);
CREATE TABLE `metadata_providers` (
	`id` text PRIMARY KEY NOT NULL,
	`kind` text NOT NULL,
	`name` text NOT NULL,
	`api_key_enc` text,
	`enabled` integer DEFAULT true NOT NULL,
	`priority` integer DEFAULT 10 NOT NULL,
	`rate_limit` text,
	`capabilities` text
);

CREATE TABLE `metadata_request_stats` (
	`id` text PRIMARY KEY NOT NULL,
	`provider` text NOT NULL,
	`window_start` integer NOT NULL,
	`count` integer DEFAULT 0 NOT NULL,
	`failures` integer DEFAULT 0 NOT NULL,
	`rate_limited` integer DEFAULT 0 NOT NULL,
	`total_latency_ms` integer DEFAULT 0 NOT NULL
);

CREATE TABLE `naming_configs` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`preset` text DEFAULT 'plex' NOT NULL,
	`movie_folder` text,
	`movie_file` text,
	`edition_suffix` text,
	`series_folder` text,
	`season_folder` text,
	`episode_file` text,
	`multi_episode_file` text,
	`specials_folder` text
);

CREATE TABLE `notification_providers` (
	`id` text PRIMARY KEY NOT NULL,
	`kind` text NOT NULL,
	`name` text NOT NULL,
	`settings_enc` text,
	`enabled` integer DEFAULT true NOT NULL
);

CREATE TABLE `notification_rules` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`trigger_type` text NOT NULL,
	`when` text,
	`provider_ids` text,
	`enabled` integer DEFAULT true NOT NULL
);

CREATE TABLE `plugins` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`version` text NOT NULL,
	`api_version` text NOT NULL,
	`permissions` text,
	`enabled` integer DEFAULT false NOT NULL,
	`status` text DEFAULT 'loaded' NOT NULL,
	`error` text
);

CREATE TABLE `quality_definitions` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`source` text,
	`resolution` integer,
	`modifier` text,
	`sort_order` integer NOT NULL,
	`min_size_mb` integer,
	`max_size_mb` integer
);

CREATE TABLE `quality_profiles` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`cutoff_quality_id` integer,
	`upgrade_allowed` integer DEFAULT true NOT NULL,
	`items` text,
	`min_size_mb` integer,
	`max_size_mb` integer,
	`custom_format_scores` text,
	`description` text
);

CREATE TABLE `release_decisions` (
	`id` text PRIMARY KEY NOT NULL,
	`item_id` text,
	`episode_id` text,
	`version_id` text,
	`source` text NOT NULL,
	`indexer_id` text,
	`release` text NOT NULL,
	`score` integer DEFAULT 0 NOT NULL,
	`accepted` integer DEFAULT false NOT NULL,
	`reasons` text,
	`created_at` integer NOT NULL
);

CREATE INDEX `release_decisions_item` ON `release_decisions` (`item_id`,`created_at`);
CREATE TABLE `release_profiles` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`category` text DEFAULT 'general' NOT NULL,
	`required_terms` text,
	`ignored_terms` text,
	`preferred_groups` text,
	`blocked_groups` text,
	`audio_policy` text DEFAULT 'any' NOT NULL,
	`subtitle_language` text,
	`allow_unverified_audio` integer DEFAULT false NOT NULL,
	`preferred_sources` text,
	`preferred_codecs` text,
	`batch_preference` text
);

CREATE TABLE `root_folders` (
	`id` text PRIMARY KEY NOT NULL,
	`path` text NOT NULL,
	`category` text NOT NULL,
	`free_space_min_gb` integer,
	`quota_gb` integer,
	`naming_preset` text
);

CREATE TABLE `schedules` (
	`id` text PRIMARY KEY NOT NULL,
	`job_type` text NOT NULL,
	`cron` text NOT NULL,
	`payload` text,
	`enabled` integer DEFAULT true NOT NULL,
	`last_run_at` integer,
	`next_run_at` integer
);

CREATE TABLE `seasons` (
	`id` text PRIMARY KEY NOT NULL,
	`item_id` text NOT NULL,
	`season_number` integer NOT NULL,
	`monitored` integer DEFAULT true NOT NULL,
	`overview` text,
	`images` text
);

CREATE UNIQUE INDEX `seasons_item_number` ON `seasons` (`item_id`,`season_number`);
CREATE TABLE `seeding_policies` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`applies_to` text DEFAULT 'any' NOT NULL,
	`match` text,
	`conditions` text,
	`action` text DEFAULT 'pause' NOT NULL,
	`priority` integer DEFAULT 10 NOT NULL,
	`enabled` integer DEFAULT true NOT NULL
);

CREATE TABLE `sessions` (
	`id` text PRIMARY KEY NOT NULL,
	`user_id` text NOT NULL,
	`token_hash` text NOT NULL,
	`csrf_token` text NOT NULL,
	`created_at` integer NOT NULL,
	`expires_at` integer NOT NULL,
	`last_seen_at` integer NOT NULL,
	`ip` text,
	`user_agent` text
);

CREATE UNIQUE INDEX `sessions_token` ON `sessions` (`token_hash`);
CREATE INDEX `sessions_user` ON `sessions` (`user_id`);
CREATE TABLE `settings` (
	`key` text PRIMARY KEY NOT NULL,
	`value` text NOT NULL,
	`updated_at` integer NOT NULL
);

CREATE TABLE `tracker_catalog` (
	`id` text PRIMARY KEY NOT NULL,
	`slug` text NOT NULL,
	`name` text NOT NULL,
	`type` text NOT NULL,
	`website` text,
	`description` text,
	`categories` text,
	`auth_kind` text,
	`invitation` text,
	`definition` text,
	`updated_at` integer NOT NULL
);

CREATE TABLE `users` (
	`id` text PRIMARY KEY NOT NULL,
	`username` text NOT NULL,
	`password_hash` text NOT NULL,
	`role` text DEFAULT 'admin' NOT NULL,
	`api_key_hash` text,
	`api_key_prefix` text,
	`created_at` integer NOT NULL,
	`last_login_at` integer,
	`disabled` integer DEFAULT false NOT NULL
);

CREATE UNIQUE INDEX `users_username` ON `users` (`username`);
CREATE TABLE `vpn_configs` (
	`id` text PRIMARY KEY NOT NULL,
	`provider` text NOT NULL,
	`protocol` text NOT NULL,
	`server` text,
	`country` text,
	`config_enc` text,
	`scope` text DEFAULT 'torrent' NOT NULL,
	`enabled` integer DEFAULT false NOT NULL,
	`auto_reconnect` integer DEFAULT true NOT NULL
);

