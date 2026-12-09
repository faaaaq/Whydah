CREATE TABLE IF NOT EXISTS collections (
  id text PRIMARY KEY,
  name text NOT NULL,
  description text,
  rules_json text,
  created_at integer NOT NULL,
  updated_at integer NOT NULL
);
CREATE TABLE IF NOT EXISTS collection_items (
  collection_id text NOT NULL,
  item_id text NOT NULL,
  added_at integer NOT NULL,
  PRIMARY KEY (collection_id, item_id)
);
