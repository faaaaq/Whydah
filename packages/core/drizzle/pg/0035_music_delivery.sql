CREATE TABLE IF NOT EXISTS "music_quality_profiles" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"codec" text NOT NULL,
	"bitrate_kbps" bigint,
	"compression_level" bigint,
	"vbr" bigint DEFAULT 0 NOT NULL,
	"require_lossless" bigint DEFAULT 0 NOT NULL,
	"keep_original" bigint DEFAULT 0 NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_quality_profiles_name" ON "music_quality_profiles" ("name");

CREATE TABLE IF NOT EXISTS "music_conversion_jobs" (
	"id" text PRIMARY KEY NOT NULL,
	"file_id" text NOT NULL,
	"kind" text DEFAULT 'library' NOT NULL,
	"profile_key" text NOT NULL,
	"state" text DEFAULT 'queued' NOT NULL,
	"progress" bigint DEFAULT 0 NOT NULL,
	"attempts" bigint DEFAULT 0 NOT NULL,
	"next_run" bigint DEFAULT 0 NOT NULL,
	"lease_until" bigint DEFAULT 0 NOT NULL,
	"error" text DEFAULT '' NOT NULL,
	"message" text DEFAULT '' NOT NULL,
	"output_file_id" text,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "music_conversion_jobs_state" ON "music_conversion_jobs" ("state", "next_run");
CREATE INDEX IF NOT EXISTS "music_conversion_jobs_file" ON "music_conversion_jobs" ("file_id");

CREATE TABLE IF NOT EXISTS "music_stream_cache" (
	"id" text PRIMARY KEY NOT NULL,
	"file_id" text NOT NULL,
	"profile_key" text NOT NULL,
	"relative_path" text NOT NULL,
	"size_bytes" bigint NOT NULL,
	"source_sha256" text DEFAULT '' NOT NULL,
	"codec" text DEFAULT '' NOT NULL,
	"bitrate_kbps" bigint DEFAULT 0 NOT NULL,
	"created_at" bigint NOT NULL,
	"last_used_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_stream_cache_key" ON "music_stream_cache" ("file_id", "profile_key");

CREATE TABLE IF NOT EXISTS "music_library_playlists" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"revision" bigint DEFAULT 1 NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS "music_library_playlist_entries" (
	"playlist_id" text NOT NULL,
	"track_id" text NOT NULL,
	"position" bigint NOT NULL,
	PRIMARY KEY("playlist_id", "track_id")
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_library_playlist_entries_position" ON "music_library_playlist_entries" ("playlist_id", "position");
