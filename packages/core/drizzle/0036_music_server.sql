CREATE TABLE `music_server_settings` (
	`id` integer PRIMARY KEY NOT NULL,
	`enabled` integer DEFAULT false NOT NULL,
	`revision` integer DEFAULT 1 NOT NULL,
	`updated_at` integer NOT NULL
);

INSERT INTO `music_server_settings` (`id`, `enabled`, `revision`, `updated_at`) VALUES (1, false, 1, 0);

CREATE TABLE `music_server_users` (
	`id` text PRIMARY KEY NOT NULL,
	`user_id` text NOT NULL,
	`username` text NOT NULL,
	`password_enc` text NOT NULL,
	`password_generated` integer DEFAULT false NOT NULL,
	`enabled` integer DEFAULT true NOT NULL,
	`scrobbling_enabled` integer DEFAULT true NOT NULL,
	`admin_role` integer DEFAULT false NOT NULL,
	`settings_role` integer DEFAULT false NOT NULL,
	`download_role` integer DEFAULT true NOT NULL,
	`upload_role` integer DEFAULT false NOT NULL,
	`playlist_role` integer DEFAULT true NOT NULL,
	`cover_art_role` integer DEFAULT true NOT NULL,
	`share_role` integer DEFAULT false NOT NULL,
	`stream_quality` text DEFAULT '' NOT NULL,
	`download_profile` text DEFAULT '' NOT NULL,
	`created_at` integer NOT NULL,
	`updated_at` integer NOT NULL,
	`last_used_at` integer DEFAULT 0 NOT NULL
);

CREATE UNIQUE INDEX `music_server_users_username` ON `music_server_users` (`username`);
CREATE UNIQUE INDEX `music_server_users_user` ON `music_server_users` (`user_id`);

CREATE TABLE `music_playback_marks` (
	`id` text PRIMARY KEY NOT NULL,
	`server_user_id` text NOT NULL,
	`kind` text NOT NULL,
	`object_id` text NOT NULL,
	`starred_at` integer DEFAULT 0 NOT NULL,
	`rating` integer DEFAULT 0 NOT NULL,
	`updated_at` integer NOT NULL
);

CREATE UNIQUE INDEX `music_playback_marks_key` ON `music_playback_marks` (`server_user_id`, `kind`, `object_id`);

CREATE TABLE `music_playlists` (
	`id` text PRIMARY KEY NOT NULL,
	`server_user_id` text NOT NULL,
	`name` text NOT NULL,
	`comment` text DEFAULT '' NOT NULL,
	`public` integer DEFAULT false NOT NULL,
	`created_at` integer NOT NULL,
	`updated_at` integer NOT NULL
);

CREATE TABLE `music_playlist_entries` (
	`id` text PRIMARY KEY NOT NULL,
	`playlist_id` text NOT NULL,
	`file_id` text NOT NULL,
	`position` integer NOT NULL
);

CREATE INDEX `music_playlist_entries_playlist` ON `music_playlist_entries` (`playlist_id`, `position`);

CREATE TABLE `music_play_queue` (
	`server_user_id` text PRIMARY KEY NOT NULL,
	`current_file_id` text,
	`current_index` integer DEFAULT -1 NOT NULL,
	`position_ms` integer DEFAULT 0 NOT NULL,
	`changed_at` integer NOT NULL,
	`changed_by` text DEFAULT '' NOT NULL
);

CREATE TABLE `music_play_queue_entries` (
	`server_user_id` text NOT NULL,
	`position` integer NOT NULL,
	`file_id` text NOT NULL,
	PRIMARY KEY(`server_user_id`, `position`)
);

CREATE TABLE `music_play_events` (
	`id` text PRIMARY KEY NOT NULL,
	`server_user_id` text NOT NULL,
	`file_id` text NOT NULL,
	`played_at` integer NOT NULL,
	`client` text DEFAULT '' NOT NULL,
	`submission` integer DEFAULT true NOT NULL
);

CREATE INDEX `music_play_events_user` ON `music_play_events` (`server_user_id`, `played_at`);

CREATE TABLE `music_now_playing` (
	`server_user_id` text PRIMARY KEY NOT NULL,
	`file_id` text NOT NULL,
	`started_at` integer NOT NULL,
	`client` text DEFAULT '' NOT NULL
);
