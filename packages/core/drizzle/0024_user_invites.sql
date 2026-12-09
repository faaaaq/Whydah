CREATE TABLE user_invites (
  id text PRIMARY KEY NOT NULL,
  user_id text NOT NULL,
  token_hash text NOT NULL,
  expires_at integer NOT NULL,
  used_at integer,
  created_by text,
  created_at integer NOT NULL
);
CREATE UNIQUE INDEX user_invites_token ON user_invites(token_hash);
CREATE INDEX user_invites_user ON user_invites(user_id);

CREATE TABLE user_media_identities (
  id text PRIMARY KEY NOT NULL,
  user_id text NOT NULL,
  connection_id text NOT NULL,
  provider text NOT NULL,
  provider_user_id text NOT NULL,
  username text NOT NULL,
  created_at integer NOT NULL
);
CREATE UNIQUE INDEX user_media_identities_account ON user_media_identities(connection_id, provider_user_id);
CREATE INDEX user_media_identities_user ON user_media_identities(user_id);
