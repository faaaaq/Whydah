CREATE TABLE IF NOT EXISTS "music_artists" (
	"id" text PRIMARY KEY NOT NULL,
	"musicbrainz_id" text NOT NULL,
	"name" text NOT NULL,
	"sort_name" text DEFAULT '' NOT NULL,
	"disambiguation" text DEFAULT '' NOT NULL,
	"country" text DEFAULT '' NOT NULL,
	"artist_type" text DEFAULT '' NOT NULL,
	"overview" text DEFAULT '' NOT NULL,
	"image_url" text DEFAULT '' NOT NULL,
	"monitored" bigint DEFAULT 1 NOT NULL,
	"status" text DEFAULT 'missing' NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_artists_mbid" ON "music_artists" ("musicbrainz_id");

CREATE TABLE IF NOT EXISTS "music_albums" (
	"id" text PRIMARY KEY NOT NULL,
	"artist_id" text NOT NULL,
	"musicbrainz_id" text NOT NULL,
	"title" text NOT NULL,
	"primary_type" text DEFAULT '' NOT NULL,
	"secondary_types" text DEFAULT '' NOT NULL,
	"year" bigint,
	"release_date" text DEFAULT '' NOT NULL,
	"cover_url" text DEFAULT '' NOT NULL,
	"monitored" bigint DEFAULT 1 NOT NULL,
	"status" text DEFAULT 'missing' NOT NULL,
	"download_profile" text,
	"allow_lossless" bigint,
	"min_bitrate" bigint,
	"preferred_formats" text,
	"revision" bigint DEFAULT 1 NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_albums_artist_mbid" ON "music_albums" ("artist_id", "musicbrainz_id");
CREATE INDEX IF NOT EXISTS "music_albums_artist" ON "music_albums" ("artist_id");

CREATE TABLE IF NOT EXISTS "music_tracks" (
	"id" text PRIMARY KEY NOT NULL,
	"album_id" text NOT NULL,
	"musicbrainz_id" text DEFAULT '' NOT NULL,
	"recording_id" text DEFAULT '' NOT NULL,
	"disc" bigint DEFAULT 1 NOT NULL,
	"number" bigint NOT NULL,
	"title" text NOT NULL,
	"duration_ms" bigint DEFAULT 0 NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_tracks_album_disc_number" ON "music_tracks" ("album_id", "disc", "number");
CREATE INDEX IF NOT EXISTS "music_tracks_album" ON "music_tracks" ("album_id");

CREATE TABLE IF NOT EXISTS "music_scans" (
	"id" text PRIMARY KEY NOT NULL,
	"roots" text DEFAULT '[]' NOT NULL,
	"state" text DEFAULT 'scanning' NOT NULL,
	"full_scan" bigint DEFAULT 0 NOT NULL,
	"phase" text DEFAULT 'queued' NOT NULL,
	"progress_total" bigint DEFAULT 0 NOT NULL,
	"progress_done" bigint DEFAULT 0 NOT NULL,
	"current_path" text DEFAULT '' NOT NULL,
	"message" text DEFAULT '' NOT NULL,
	"file_count" bigint DEFAULT 0 NOT NULL,
	"matched_count" bigint DEFAULT 0 NOT NULL,
	"unresolved_count" bigint DEFAULT 0 NOT NULL,
	"registered_count" bigint DEFAULT 0 NOT NULL,
	"skipped_count" bigint DEFAULT 0 NOT NULL,
	"request" text DEFAULT '' NOT NULL,
	"requested_at" bigint,
	"work_owner" text DEFAULT '' NOT NULL,
	"work_until" bigint,
	"error" text DEFAULT '' NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS "music_scan_files" (
	"id" text PRIMARY KEY NOT NULL,
	"scan_id" text NOT NULL,
	"root" text DEFAULT '' NOT NULL,
	"relative_path" text NOT NULL,
	"size_bytes" bigint NOT NULL,
	"modified_at" bigint NOT NULL,
	"sha256" text DEFAULT '' NOT NULL,
	"format" text DEFAULT '' NOT NULL,
	"duration_ms" bigint DEFAULT 0 NOT NULL,
	"bitrate" bigint DEFAULT 0 NOT NULL,
	"sample_rate" bigint DEFAULT 0 NOT NULL,
	"channels" bigint DEFAULT 0 NOT NULL,
	"tag_artist" text DEFAULT '' NOT NULL,
	"tag_album_artist" text DEFAULT '' NOT NULL,
	"tag_album" text DEFAULT '' NOT NULL,
	"tag_title" text DEFAULT '' NOT NULL,
	"tag_track" bigint,
	"tag_disc" bigint,
	"tag_year" bigint,
	"tag_musicbrainz_artist" text DEFAULT '' NOT NULL,
	"tag_musicbrainz_album" text DEFAULT '' NOT NULL,
	"tag_musicbrainz_release_group" text DEFAULT '' NOT NULL,
	"tag_musicbrainz_track" text DEFAULT '' NOT NULL,
	"tag_musicbrainz_recording" text DEFAULT '' NOT NULL,
	"tag_json" text DEFAULT '{}' NOT NULL,
	"artist_id" text,
	"album_id" text,
	"track_id" text,
	"ambiguous" bigint DEFAULT 0 NOT NULL,
	"state" text DEFAULT 'unresolved' NOT NULL,
	"error" text DEFAULT '' NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_scan_files_scan_path" ON "music_scan_files" ("scan_id", "root", "relative_path");
CREATE INDEX IF NOT EXISTS "music_scan_files_scan_state" ON "music_scan_files" ("scan_id", "state");

CREATE TABLE IF NOT EXISTS "music_files" (
	"id" text PRIMARY KEY NOT NULL,
	"artist_id" text NOT NULL,
	"album_id" text NOT NULL,
	"track_id" text,
	"root" text DEFAULT '' NOT NULL,
	"relative_path" text NOT NULL,
	"size_bytes" bigint NOT NULL,
	"sha256" text DEFAULT '' NOT NULL,
	"format" text DEFAULT '' NOT NULL,
	"bitrate" bigint DEFAULT 0 NOT NULL,
	"sample_rate" bigint DEFAULT 0 NOT NULL,
	"channels" bigint DEFAULT 0 NOT NULL,
	"duration_ms" bigint DEFAULT 0 NOT NULL,
	"tag_json" text DEFAULT '{}' NOT NULL,
	"imported_at" bigint NOT NULL,
	"origin" text DEFAULT 'existing' NOT NULL,
	"source_name" text DEFAULT '' NOT NULL,
	"variant_role" text DEFAULT 'primary' NOT NULL,
	"variant_profile" text DEFAULT '' NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_files_path" ON "music_files" ("root", "relative_path");
CREATE INDEX IF NOT EXISTS "music_files_album" ON "music_files" ("album_id");
CREATE INDEX IF NOT EXISTS "music_files_artist" ON "music_files" ("artist_id");
CREATE INDEX IF NOT EXISTS "music_files_track" ON "music_files" ("track_id");

CREATE TABLE IF NOT EXISTS "music_fingerprints" (
	"id" text PRIMARY KEY NOT NULL,
	"root" text DEFAULT '' NOT NULL,
	"relative_path" text NOT NULL,
	"size_bytes" bigint NOT NULL,
	"modified_at" bigint NOT NULL,
	"duration_ms" bigint DEFAULT 0 NOT NULL,
	"fingerprint" text NOT NULL,
	"created_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_fingerprints_path" ON "music_fingerprints" ("root", "relative_path");

CREATE TABLE IF NOT EXISTS "musicbrainz_cache" (
	"key" text PRIMARY KEY NOT NULL,
	"base_url" text NOT NULL,
	"endpoint" text NOT NULL,
	"query" text DEFAULT '' NOT NULL,
	"body" text NOT NULL,
	"expires_at" bigint NOT NULL,
	"created_at" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "musicbrainz_cache_expires" ON "musicbrainz_cache" ("expires_at");

CREATE TABLE IF NOT EXISTS "musicbrainz_provider_state" (
	"id" bigint PRIMARY KEY NOT NULL,
	"cooldown_until" bigint DEFAULT 0 NOT NULL,
	"message" text DEFAULT '' NOT NULL,
	"updated_at" bigint NOT NULL
);

INSERT INTO "musicbrainz_provider_state" ("id", "cooldown_until", "message", "updated_at") VALUES (1, 0, '', 0);

CREATE TABLE IF NOT EXISTS "music_artist_aliases" (
	"id" text PRIMARY KEY NOT NULL,
	"group_key" text NOT NULL,
	"name" text NOT NULL,
	"normalized" text NOT NULL,
	"created_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_artist_aliases_normalized" ON "music_artist_aliases" ("normalized");

CREATE TABLE IF NOT EXISTS "music_integrations" (
	"kind" text PRIMARY KEY NOT NULL,
	"settings_enc" text,
	"updated_at" bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS "music_edit_jobs" (
	"id" text PRIMARY KEY NOT NULL,
	"kind" text DEFAULT 'move_retag' NOT NULL,
	"state" text DEFAULT 'queued' NOT NULL,
	"file_count" bigint DEFAULT 0 NOT NULL,
	"completed_count" bigint DEFAULT 0 NOT NULL,
	"message" text DEFAULT '' NOT NULL,
	"error" text DEFAULT '' NOT NULL,
	"plan_hash" text DEFAULT '' NOT NULL,
	"created_at" bigint NOT NULL,
	"started_at" bigint,
	"finished_at" bigint,
	"updated_at" bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS "music_edit_files" (
	"id" text PRIMARY KEY NOT NULL,
	"job_id" text NOT NULL,
	"file_id" text NOT NULL,
	"relative_path" text DEFAULT '' NOT NULL,
	"source_path" text DEFAULT '' NOT NULL,
	"destination_path" text DEFAULT '' NOT NULL,
	"action" text DEFAULT 'move_retag' NOT NULL,
	"state" text DEFAULT 'pending' NOT NULL,
	"phase" text DEFAULT '' NOT NULL,
	"error" text DEFAULT '' NOT NULL,
	"backup_path" text DEFAULT '' NOT NULL,
	"previous_path" text DEFAULT '' NOT NULL,
	"previous_tags_json" text DEFAULT '{}' NOT NULL,
	"sha256_before" text DEFAULT '' NOT NULL,
	"sha256_after" text DEFAULT '' NOT NULL,
	"plan_json" text DEFAULT '{}' NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "music_edit_files_job" ON "music_edit_files" ("job_id");
