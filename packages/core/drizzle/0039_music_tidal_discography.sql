ALTER TABLE music_albums ADD COLUMN tidal_id text NOT NULL DEFAULT '';
ALTER TABLE music_tracks ADD COLUMN tidal_id text NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS music_albums_tidal ON music_albums (tidal_id);
