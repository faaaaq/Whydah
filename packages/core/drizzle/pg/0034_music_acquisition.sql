CREATE TABLE IF NOT EXISTS "music_acquisition_jobs" (
	"id" text PRIMARY KEY NOT NULL,
	"dedup_key" text DEFAULT '' NOT NULL,
	"source_url" text DEFAULT '' NOT NULL,
	"source_kind" text DEFAULT 'link' NOT NULL,
	"title" text DEFAULT '' NOT NULL,
	"root" text DEFAULT '' NOT NULL,
	"format" text DEFAULT '' NOT NULL,
	"audio_source" text DEFAULT '' NOT NULL,
	"state" text DEFAULT 'queued' NOT NULL,
	"track_count" bigint DEFAULT 0 NOT NULL,
	"completed_count" bigint DEFAULT 0 NOT NULL,
	"error" text DEFAULT '' NOT NULL,
	"acknowledged_at" bigint,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "music_acquisition_jobs_state" ON "music_acquisition_jobs" ("state", "id");
CREATE INDEX IF NOT EXISTS "music_acquisition_jobs_dedup" ON "music_acquisition_jobs" ("dedup_key");

CREATE TABLE IF NOT EXISTS "music_acquisition_tracks" (
	"id" text PRIMARY KEY NOT NULL,
	"job_id" text NOT NULL,
	"position" bigint NOT NULL,
	"title" text NOT NULL,
	"artist" text NOT NULL,
	"album" text NOT NULL,
	"album_artist" text DEFAULT '' NOT NULL,
	"year" bigint,
	"track_number" bigint DEFAULT 1 NOT NULL,
	"disc_number" bigint DEFAULT 1 NOT NULL,
	"duration_ms" bigint DEFAULT 0 NOT NULL,
	"cover_url" text DEFAULT '' NOT NULL,
	"source_url" text DEFAULT '' NOT NULL,
	"search_query" text DEFAULT '' NOT NULL,
	"version_qualifiers" text DEFAULT '' NOT NULL,
	"target_album_id" text,
	"target_track_id" text,
	"recording_id" text DEFAULT '' NOT NULL,
	"release_group_id" text DEFAULT '' NOT NULL,
	"state" text DEFAULT 'queued' NOT NULL,
	"error" text DEFAULT '' NOT NULL,
	"candidate_evidence_json" text DEFAULT '{}' NOT NULL,
	"selected_source_id" text DEFAULT '' NOT NULL,
	"selected_source_url" text DEFAULT '' NOT NULL,
	"music_file_id" text,
	"import_job_id" text,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_acquisition_tracks_job_position" ON "music_acquisition_tracks" ("job_id", "position");
CREATE INDEX IF NOT EXISTS "music_acquisition_tracks_state" ON "music_acquisition_tracks" ("state", "id");

CREATE TABLE IF NOT EXISTS "music_acquisition_attempts" (
	"id" text PRIMARY KEY NOT NULL,
	"track_id" text NOT NULL,
	"attempted_at" bigint NOT NULL,
	"source_id" text DEFAULT '' NOT NULL,
	"source_url" text DEFAULT '' NOT NULL,
	"outcome" text DEFAULT '' NOT NULL,
	"evidence_json" text DEFAULT '[]' NOT NULL
);

CREATE INDEX IF NOT EXISTS "music_acquisition_attempts_track" ON "music_acquisition_attempts" ("track_id", "attempted_at");

CREATE TABLE IF NOT EXISTS "music_import_jobs" (
	"id" text PRIMARY KEY NOT NULL,
	"album_id" text,
	"root" text DEFAULT '' NOT NULL,
	"source_path" text DEFAULT '' NOT NULL,
	"state" text DEFAULT 'running' NOT NULL,
	"file_count" bigint DEFAULT 0 NOT NULL,
	"imported_count" bigint DEFAULT 0 NOT NULL,
	"error" text DEFAULT '' NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE TABLE IF NOT EXISTS "music_import_files" (
	"id" text PRIMARY KEY NOT NULL,
	"job_id" text NOT NULL,
	"source_path" text DEFAULT '' NOT NULL,
	"track_id" text,
	"state" text DEFAULT 'pending' NOT NULL,
	"destination_path" text DEFAULT '' NOT NULL,
	"error" text DEFAULT '' NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "music_import_files_job" ON "music_import_files" ("job_id");

CREATE TABLE IF NOT EXISTS "music_monitor_settings" (
	"id" bigint PRIMARY KEY NOT NULL,
	"enabled" bigint DEFAULT 0 NOT NULL,
	"interval_hours" bigint DEFAULT 24 NOT NULL,
	"next_run" bigint DEFAULT 0 NOT NULL,
	"last_run" bigint DEFAULT 0 NOT NULL,
	"last_error" text DEFAULT '' NOT NULL,
	"updated_at" bigint NOT NULL
);

INSERT INTO "music_monitor_settings" ("id", "enabled", "interval_hours", "next_run", "last_run", "last_error", "updated_at") VALUES (1, 0, 24, 0, 0, '', 0);

CREATE TABLE IF NOT EXISTS "music_monitor_sources" (
	"id" text PRIMARY KEY NOT NULL,
	"url" text NOT NULL,
	"title" text DEFAULT '' NOT NULL,
	"kind" text DEFAULT 'playlist' NOT NULL,
	"provider" text DEFAULT '' NOT NULL,
	"enabled" bigint DEFAULT 1 NOT NULL,
	"last_checked" bigint DEFAULT 0 NOT NULL,
	"last_error" text DEFAULT '' NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "music_monitor_sources_url" ON "music_monitor_sources" ("url");

CREATE TABLE IF NOT EXISTS "music_monitor_seen" (
	"source_id" text NOT NULL,
	"track_key" text NOT NULL,
	"first_seen" bigint NOT NULL,
	PRIMARY KEY("source_id", "track_key")
);
