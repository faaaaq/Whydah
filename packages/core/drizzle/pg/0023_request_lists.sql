CREATE TABLE request_lists (
  id text PRIMARY KEY NOT NULL,
  user_id text NOT NULL,
  provider text NOT NULL,
  reference text NOT NULL,
  name text NOT NULL,
  kind text NOT NULL DEFAULT 'mixed',
  enabled boolean NOT NULL DEFAULT true,
  auto_request boolean NOT NULL DEFAULT true,
  items_json text,
  items_at bigint,
  last_sync_at bigint,
  last_error text,
  last_result_json text,
  created_at bigint NOT NULL
);
CREATE UNIQUE INDEX request_lists_owner_ref ON request_lists(user_id, provider, reference);
