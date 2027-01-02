CREATE TABLE IF NOT EXISTS "music_discovery_cache" (
	"key" text PRIMARY KEY NOT NULL,
	"payload" text NOT NULL,
	"expires_at" bigint NOT NULL,
	"created_at" bigint NOT NULL
);

CREATE INDEX IF NOT EXISTS "music_discovery_cache_expires" ON "music_discovery_cache" ("expires_at");
