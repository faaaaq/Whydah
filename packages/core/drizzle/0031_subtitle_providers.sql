CREATE TABLE `subtitle_providers` (
	`id` text PRIMARY KEY NOT NULL,
	`kind` text NOT NULL,
	`name` text NOT NULL,
	`api_key_enc` text,
	`enabled` integer DEFAULT true NOT NULL
);

CREATE UNIQUE INDEX `subtitle_providers_kind` ON `subtitle_providers` (`kind`);

INSERT INTO `subtitle_providers` (`id`, `kind`, `name`, `enabled`)
VALUES ('opensubtitles', 'opensubtitles', 'OpenSubtitles', true);
