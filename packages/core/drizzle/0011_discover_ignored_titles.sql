CREATE TABLE IF NOT EXISTS discover_ignored_titles (
  id text PRIMARY KEY,
  user_id text NOT NULL,
  tmdb_id integer NOT NULL,
  kind text NOT NULL,
  created_at integer NOT NULL
);
CREATE UNIQUE INDEX IF NOT EXISTS discover_ignored_user_title
  ON discover_ignored_titles (user_id, tmdb_id, kind);
