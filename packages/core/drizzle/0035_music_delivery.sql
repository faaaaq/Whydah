CREATE TABLE `music_quality_profiles` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`codec` text NOT NULL,
	`bitrate_kbps` integer,
	`compression_level` integer,
	`vbr` integer DEFAULT false NOT NULL,
	`require_lossless` integer DEFAULT false NOT NULL,
	`keep_original` integer DEFAULT false NOT NULL,
	`created_at` integer NOT NULL,
	`updated_at` integer NOT NULL
);

CREATE UNIQUE INDEX `music_quality_profiles_name` ON `music_quality_profiles` (`name`);

CREATE TABLE `music_conversion_jobs` (
	`id` text PRIMARY KEY NOT NULL,
	`file_id` text NOT NULL,
	`kind` text DEFAULT 'library' NOT NULL,
	`profile_key` text NOT NULL,
	`state` text DEFAULT 'queued' NOT NULL,
	`progress` integer DEFAULT 0 NOT NULL,
	`attempts` integer DEFAULT 0 NOT NULL,
	`next_run` integer DEFAULT 0 NOT NULL,
	`lease_until` integer DEFAULT 0 NOT NULL,
	`error` text DEFAULT '' NOT NULL,
	`message` text DEFAULT '' NOT NULL,
	`output_file_id` text,
	`created_at` integer NOT NULL,
	`updated_at` integer NOT NULL
);

CREATE INDEX `music_conversion_jobs_state` ON `music_conversion_jobs` (`state`, `next_run`);
CREATE INDEX `music_conversion_jobs_file` ON `music_conversion_jobs` (`file_id`);

CREATE TABLE `music_stream_cache` (
	`id` text PRIMARY KEY NOT NULL,
	`file_id` text NOT NULL,
	`profile_key` text NOT NULL,
	`relative_path` text NOT NULL,
	`size_bytes` integer NOT NULL,
	`source_sha256` text DEFAULT '' NOT NULL,
	`codec` text DEFAULT '' NOT NULL,
	`bitrate_kbps` integer DEFAULT 0 NOT NULL,
	`created_at` integer NOT NULL,
	`last_used_at` integer NOT NULL
);

CREATE UNIQUE INDEX `music_stream_cache_key` ON `music_stream_cache` (`file_id`, `profile_key`);

CREATE TABLE `music_library_playlists` (
	`id` text PRIMARY KEY NOT NULL,
	`name` text NOT NULL,
	`revision` integer DEFAULT 1 NOT NULL,
	`created_at` integer NOT NULL,
	`updated_at` integer NOT NULL
);

CREATE TABLE `music_library_playlist_entries` (
	`playlist_id` text NOT NULL,
	`track_id` text NOT NULL,
	`position` integer NOT NULL,
	PRIMARY KEY(`playlist_id`, `track_id`)
);

CREATE UNIQUE INDEX `music_library_playlist_entries_position` ON `music_library_playlist_entries` (`playlist_id`, `position`);
