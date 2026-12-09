ALTER TABLE media_server_connections ADD COLUMN share_watched boolean NOT NULL DEFAULT false;

CREATE TABLE watch_sync_log (
  id text PRIMARY KEY NOT NULL,
  watch_id text NOT NULL,
  source_connection_id text NOT NULL,
  target_connection_id text NOT NULL,
  target_user_id text,
  target_item_id text,
  status text NOT NULL DEFAULT 'ok',
  error text,
  attempts integer NOT NULL DEFAULT 0,
  synced_at bigint,
  last_attempt_at bigint NOT NULL
);
CREATE UNIQUE INDEX watch_sync_log_edge ON watch_sync_log(watch_id, target_connection_id, target_user_id);
CREATE INDEX watch_sync_log_target ON watch_sync_log(target_connection_id);
