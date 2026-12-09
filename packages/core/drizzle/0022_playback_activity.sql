ALTER TABLE watch_history ADD COLUMN user_id text;
ALTER TABLE watch_history ADD COLUMN position_ms integer;
ALTER TABLE watch_history ADD COLUMN duration_ms integer;
ALTER TABLE watch_history ADD COLUMN state text NOT NULL DEFAULT 'completed';
ALTER TABLE watch_history ADD COLUMN last_seen_at integer;
UPDATE watch_history SET last_seen_at = watched_at WHERE last_seen_at IS NULL;
CREATE INDEX watch_history_state ON watch_history(state);
CREATE INDEX watch_history_user ON watch_history(user_id);
