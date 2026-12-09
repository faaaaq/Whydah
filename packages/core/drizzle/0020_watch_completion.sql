ALTER TABLE watch_history ADD COLUMN completed integer NOT NULL DEFAULT 1;
ALTER TABLE library_items ADD COLUMN cleanup_days integer;
