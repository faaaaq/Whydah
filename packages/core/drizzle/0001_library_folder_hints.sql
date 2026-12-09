CREATE TABLE IF NOT EXISTS `library_folder_hints` (
	`folder` text PRIMARY KEY NOT NULL,
	`item_id` text NOT NULL,
	`created_at` integer NOT NULL
);
