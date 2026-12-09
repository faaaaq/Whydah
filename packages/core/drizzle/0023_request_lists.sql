CREATE TABLE request_lists (
  id text PRIMARY KEY NOT NULL,
  user_id text NOT NULL,
  provider text NOT NULL,
  reference text NOT NULL,
  name text NOT NULL,
  kind text NOT NULL DEFAULT 'mixed',
  enabled integer NOT NULL DEFAULT 1,
  auto_request integer NOT NULL DEFAULT 1,
  items_json text,
  items_at integer,
  last_sync_at integer,
  last_error text,
  last_result_json text,
  created_at integer NOT NULL
);
CREATE UNIQUE INDEX request_lists_owner_ref ON request_lists(user_id, provider, reference);
