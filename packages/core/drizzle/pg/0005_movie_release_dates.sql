ALTER TABLE library_items ADD COLUMN theatrical_release_date BIGINT;
ALTER TABLE library_items ADD COLUMN digital_release_date BIGINT;
ALTER TABLE library_items ADD COLUMN physical_release_date BIGINT;
ALTER TABLE library_items ADD COLUMN airs_time TEXT;
ALTER TABLE library_items ADD COLUMN airs_timezone TEXT;
ALTER TABLE library_items ADD COLUMN airs_checked_at BIGINT;
