ALTER TABLE notification_providers ADD COLUMN user_id text;
CREATE INDEX notification_providers_user ON notification_providers(user_id);
