CREATE TABLE IF NOT EXISTS artwork_overrides (
  id text PRIMARY KEY,
  item_id text NOT NULL,
  kind text NOT NULL,
  source_url text,
  file_path text NOT NULL,
  original_images text,
  updated_at integer NOT NULL,
  UNIQUE(item_id, kind)
);
