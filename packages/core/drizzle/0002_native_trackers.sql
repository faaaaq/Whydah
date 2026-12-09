ALTER TABLE `indexers` ADD COLUMN `settings_enc` text;
CREATE TABLE IF NOT EXISTS `announce_sources` (
	`id` text PRIMARY KEY NOT NULL,
	`kind` text NOT NULL,
	`name` text NOT NULL,
	`indexer_id` text,
	`settings` text,
	`settings_enc` text,
	`enabled` integer DEFAULT 1 NOT NULL,
	`status` text DEFAULT 'idle' NOT NULL,
	`last_event_at` integer,
	`last_error` text,
	`created_at` integer NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS `announce_sources_name` ON `announce_sources` (`name`);

ALTER TABLE `announcements` ADD COLUMN `guid` text;
CREATE TABLE IF NOT EXISTS `announce_seen` (
	`source` text NOT NULL,
	`guid` text NOT NULL,
	`at` integer NOT NULL,
	PRIMARY KEY (`source`, `guid`)
);
