ALTER TABLE vpn_configs ADD COLUMN port_provider TEXT;
ALTER TABLE vpn_configs ADD COLUMN port_token_enc TEXT;
ALTER TABLE vpn_configs ADD COLUMN port_internal_ipv4 TEXT;
ALTER TABLE vpn_configs ADD COLUMN forwarded_port INTEGER;
ALTER TABLE vpn_configs ADD COLUMN port_expires_at INTEGER;
ALTER TABLE vpn_configs ADD COLUMN port_updated_at INTEGER;
