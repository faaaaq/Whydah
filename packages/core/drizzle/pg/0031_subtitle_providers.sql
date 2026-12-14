CREATE TABLE IF NOT EXISTS "subtitle_providers" (
	"id" text PRIMARY KEY NOT NULL,
	"kind" text NOT NULL,
	"name" text NOT NULL,
	"api_key_enc" text,
	"enabled" bigint DEFAULT 1 NOT NULL
);

CREATE UNIQUE INDEX IF NOT EXISTS "subtitle_providers_kind" ON "subtitle_providers" ("kind");

INSERT INTO "subtitle_providers" ("id", "kind", "name", "enabled")
VALUES ('opensubtitles', 'opensubtitles', 'OpenSubtitles', 1);
