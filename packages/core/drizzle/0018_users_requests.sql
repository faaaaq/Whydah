ALTER TABLE users ADD COLUMN access_scope text DEFAULT 'full' NOT NULL;
ALTER TABLE users ADD COLUMN request_auto_approve integer DEFAULT 0 NOT NULL;
ALTER TABLE users ADD COLUMN request_auto_monitor integer DEFAULT 1 NOT NULL;
ALTER TABLE users ADD COLUMN request_auto_search integer DEFAULT 1 NOT NULL;

CREATE TABLE IF NOT EXISTS media_requests (
  id text PRIMARY KEY,
  user_id text NOT NULL,
  kind text NOT NULL,
  tmdb_id integer,
  tvdb_id integer,
  imdb_id text,
  title text NOT NULL,
  year integer,
  seasons_json text,
  note text,
  status text NOT NULL DEFAULT 'pending',
  item_id text,
  decided_by text,
  decided_at integer,
  cleanup_days integer,
  created_at integer NOT NULL
);

CREATE TABLE IF NOT EXISTS media_server_connections (
  id text PRIMARY KEY,
  provider text NOT NULL,
  name text NOT NULL,
  url text NOT NULL,
  token_enc text,
  user_map_json text,
  enabled integer NOT NULL DEFAULT 1,
  last_sync_at integer,
  created_at integer NOT NULL
);

CREATE TABLE IF NOT EXISTS watch_history (
  id text PRIMARY KEY,
  connection_id text NOT NULL,
  provider_user text,
  item_id text,
  episode_id text,
  provider_item_id text NOT NULL,
  watched_at integer NOT NULL,
  UNIQUE(connection_id, provider_item_id)
);

ALTER TABLE library_items ADD COLUMN expires_at integer;
ALTER TABLE library_items ADD COLUMN cleanup_watched_at integer;
