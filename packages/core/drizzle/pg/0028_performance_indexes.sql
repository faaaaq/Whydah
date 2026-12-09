CREATE INDEX IF NOT EXISTS watch_history_item ON watch_history(item_id);
CREATE INDEX IF NOT EXISTS watch_history_watched ON watch_history(watched_at);
CREATE INDEX IF NOT EXISTS watch_history_connection_state ON watch_history(connection_id, completed, last_seen_at);
CREATE INDEX IF NOT EXISTS media_files_episode ON media_files(episode_id);
CREATE INDEX IF NOT EXISTS library_items_imdb ON library_items(imdb_id);
CREATE INDEX IF NOT EXISTS media_requests_user_status ON media_requests(user_id, status);
