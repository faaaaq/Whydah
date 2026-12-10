CREATE TABLE IF NOT EXISTS transcode_profiles (
  id text PRIMARY KEY NOT NULL,
  name text NOT NULL,
  video_codec text NOT NULL,
  resolution text NOT NULL DEFAULT 'source',
  rate_control text NOT NULL DEFAULT 'quality',
  video_bitrate_kbps integer,
  quality integer,
  preset text NOT NULL DEFAULT 'medium',
  audio_mode text NOT NULL DEFAULT 'copy',
  audio_bitrate_kbps integer,
  hardware text NOT NULL DEFAULT 'auto',
  created_at integer NOT NULL,
  updated_at integer NOT NULL
);

ALTER TABLE library_items ADD COLUMN transcode_profile_id text;
