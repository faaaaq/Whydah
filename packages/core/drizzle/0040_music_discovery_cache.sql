CREATE TABLE `music_discovery_cache` (
	`key` text PRIMARY KEY NOT NULL,
	`payload` text NOT NULL,
	`expires_at` integer NOT NULL,
	`created_at` integer NOT NULL
);

CREATE INDEX `music_discovery_cache_expires` ON `music_discovery_cache` (`expires_at`);
