CREATE TABLE IF NOT EXISTS "music_server_settings" (
	"id" bigint PRIMARY KEY NOT NULL,
	"enabled" bigint DEFAULT 0 NOT NULL,
	"revision" bigint DEFAULT 1 NOT NULL,
	"updated_at" bigint NOT NULL
);

INSERT INTO "music_server_settings" ("id", "enabled", "revision", "updated_at") VALUES (1, 0, 1, 0);

CREATE TABLE IF NOT EXISTS "music_server_users" (
	"id" text PRIMARY KEY NOT NULL,
	"user_id" text NOT NULL,
	"username" text NOT NULL,
	"password_enc" text NOT NULL,
	"password_generated" bigint DEFAULT 0 NOT NULL,
	"enabled" bigint DEFAULT 1 NOT NULL,
	"scrobbling_enabled" bigint DEFAULT 1 NOT NULL,
	"admin_role" bigint DEFAULT 0 NOT NULL,
	"settings_role" bigint DEFAULT 0 NOT NULL,
	"download_role" bigint DEFAULT 1 NOT NULL,
	"upload_role" bigint DEFAULT 0 NOT NULL,
	"playlist_role" bigint DEFAULT 1 NOT NULL,
	"cover_art_role" bigint DEFAULT 1 NOT NULL,
	"share_role" bigint DEFAULT 0 NOT NULL,
	"stream_quality" text DEFAULT '' NOT NULL,
	"download_profile" text DEFAULT '' NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL,
	"last_used_at" bigint DEFAULT 0 NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_server_users_username" ON "music_server_users" ("username");
CREATE UNIQUE INDEX IF NOT EXISTS "music_server_users_user" ON "music_server_users" ("user_id");

CREATE TABLE IF NOT EXISTS "music_playback_marks" (
	"id" text PRIMARY KEY NOT NULL,
	"server_user_id" text NOT NULL,
	"kind" text NOT NULL,
	"object_id" text NOT NULL,
	"starred_at" bigint DEFAULT 0 NOT NULL,
	"rating" bigint DEFAULT 0 NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_playback_marks_key" ON "music_playback_marks" ("server_user_id", "kind", "object_id");

CREATE TABLE IF NOT EXISTS "music_playlists" (
	"id" text PRIMARY KEY NOT NULL,
	"server_user_id" text NOT NULL,
	"name" text NOT NULL,
	"comment" text DEFAULT '' NOT NULL,
	"public" bigint DEFAULT 0 NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS "music_playlist_entries" (
	"id" text PRIMARY KEY NOT NULL,
	"playlist_id" text NOT NULL,
	"file_id" text NOT NULL,
	"position" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "music_playlist_entries_playlist" ON "music_playlist_entries" ("playlist_id", "position");

CREATE TABLE IF NOT EXISTS "music_play_queue" (
	"server_user_id" text PRIMARY KEY NOT NULL,
	"current_file_id" text,
	"current_index" bigint DEFAULT -1 NOT NULL,
	"position_ms" bigint DEFAULT 0 NOT NULL,
	"changed_at" bigint NOT NULL,
	"changed_by" text DEFAULT '' NOT NULL
);

CREATE TABLE IF NOT EXISTS "music_play_queue_entries" (
	"server_user_id" text NOT NULL,
	"position" bigint NOT NULL,
	"file_id" text NOT NULL,
	PRIMARY KEY("server_user_id", "position")
);

CREATE TABLE IF NOT EXISTS "music_play_events" (
	"id" text PRIMARY KEY NOT NULL,
	"server_user_id" text NOT NULL,
	"file_id" text NOT NULL,
	"played_at" bigint NOT NULL,
	"client" text DEFAULT '' NOT NULL,
	"submission" bigint DEFAULT 1 NOT NULL
);

CREATE INDEX IF NOT EXISTS "music_play_events_user" ON "music_play_events" ("server_user_id", "played_at");

CREATE TABLE IF NOT EXISTS "music_now_playing" (
	"server_user_id" text PRIMARY KEY NOT NULL,
	"file_id" text NOT NULL,
	"started_at" bigint NOT NULL,
	"client" text DEFAULT '' NOT NULL
);
