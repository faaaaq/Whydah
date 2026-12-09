CREATE TABLE IF NOT EXISTS oidc_identities (
  id text PRIMARY KEY,
  user_id text NOT NULL,
  issuer text NOT NULL,
  subject text NOT NULL,
  email text,
  created_at integer NOT NULL,
  last_login_at integer,
  UNIQUE(issuer, subject)
);
