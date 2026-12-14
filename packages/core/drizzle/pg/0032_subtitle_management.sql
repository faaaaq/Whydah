ALTER TABLE library_items ADD COLUMN subtitle_profile_id text;

ALTER TABLE library_items ADD COLUMN subtitle_auto bigint DEFAULT 0 NOT NULL;

ALTER TABLE library_items ADD COLUMN subtitle_upgrade bigint DEFAULT 0 NOT NULL;

ALTER TABLE subtitle_providers ADD COLUMN settings_enc text;

ALTER TABLE subtitle_providers ADD COLUMN quota_json text;

CREATE TABLE IF NOT EXISTS "subtitle_profiles" (
	"id" text PRIMARY KEY NOT NULL,
	"name" text NOT NULL,
	"languages" text NOT NULL,
	"is_default" bigint DEFAULT 0 NOT NULL,
	"created_at" bigint NOT NULL,
	"updated_at" bigint NOT NULL
);

INSERT INTO "subtitle_profiles" ("id", "name", "languages", "is_default", "created_at", "updated_at")
VALUES ('default-english', 'English', '[{"language":"en","forced":"any","hearingImpaired":"any"}]', 1, 0, 0);

CREATE TABLE IF NOT EXISTS "subtitle_tracks" (
	"id" text PRIMARY KEY NOT NULL,
	"media_file_id" text NOT NULL,
	"kind" text NOT NULL,
	"path" text,
	"stream_index" bigint,
	"language" text,
	"format" text NOT NULL,
	"title" text,
	"forced" bigint DEFAULT 0 NOT NULL,
	"is_default" bigint DEFAULT 0 NOT NULL,
	"hearing_impaired" bigint DEFAULT 0 NOT NULL,
	"origin" text DEFAULT 'import' NOT NULL,
	"provider_id" text,
	"provider_subtitle_id" text,
	"provider_file_id" text,
	"release_name" text,
	"score" double precision,
	"present" bigint DEFAULT 1 NOT NULL,
	"updated_at" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "subtitle_tracks_media_file" ON "subtitle_tracks" ("media_file_id");
CREATE UNIQUE INDEX IF NOT EXISTS "subtitle_tracks_path" ON "subtitle_tracks" ("path") WHERE "path" IS NOT NULL;
CREATE UNIQUE INDEX IF NOT EXISTS "subtitle_tracks_embedded" ON "subtitle_tracks" ("media_file_id", "stream_index", "kind") WHERE "stream_index" IS NOT NULL;

CREATE TABLE IF NOT EXISTS "subtitle_history" (
	"id" text PRIMARY KEY NOT NULL,
	"media_file_id" text,
	"item_id" text,
	"episode_id" text,
	"action" text NOT NULL,
	"status" text NOT NULL,
	"provider_id" text,
	"language" text,
	"flags" text,
	"release_name" text,
	"path" text,
	"job_id" text,
	"detail" text,
	"created_at" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "subtitle_history_item" ON "subtitle_history" ("item_id", "created_at");
CREATE INDEX IF NOT EXISTS "subtitle_history_media_file" ON "subtitle_history" ("media_file_id", "created_at");
CREATE INDEX IF NOT EXISTS "subtitle_history_created" ON "subtitle_history" ("created_at");
