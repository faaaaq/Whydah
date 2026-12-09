import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import type { SecretBox } from "../lib/crypto.js";
import type { ProviderRegistry } from "../providers/registry.js";
import type { DownloadClientAdapter } from "../downloads/types.js";
import type { VpnProviderAdapter } from "./types.js";
import { EmbeddedWireGuardProvider } from "./embedded.js";
import { WhydahError } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";

export interface VpnPortForwardStatus {
  provider: string | null;
  internalIpv4: string | null;
  hasToken: boolean;
  port: number | null;
  expiresAt: number | null;
  updatedAt: number | null;
}

/**
 * Provider-managed inbound port: asks AzireVPN for a forwarded port *through
 * the tunnel*, stores it on the VPN config, and points qBittorrent's listen
 * port at it. The request runs in the supervisor as the torrent uid because
 * the app uid is not policy-routed through wg0.
 */
export class VpnPortForwardService {
  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      secrets: SecretBox;
      vpn: ProviderRegistry<VpnProviderAdapter>;
      clients: ProviderRegistry<DownloadClientAdapter>;
    },
  ) {}

  async status(): Promise<VpnPortForwardStatus> {
    const row = await this.deps.db.raw.get<{
      port_provider: string | null;
      port_internal_ipv4: string | null;
      port_token_enc: string | null;
      forwarded_port: number | null;
      port_expires_at: number | null;
      port_updated_at: number | null;
    }>(
      `SELECT port_provider, port_internal_ipv4, port_token_enc, forwarded_port, port_expires_at, port_updated_at
         FROM vpn_configs ORDER BY rowid LIMIT 1`,
    );
    return {
      provider: row?.port_provider ?? null,
      internalIpv4: row?.port_internal_ipv4 ?? null,
      hasToken: !!row?.port_token_enc,
      port: row?.forwarded_port ?? null,
      expiresAt: row?.port_expires_at ?? null,
      updatedAt: row?.port_updated_at ?? null,
    };
  }

  /** Requests a fresh port and applies it to qBittorrent. */
  async request(): Promise<{ port: number; expiresAt: number; internalIpv4: string }> {
    const row = await this.deps.db.raw.get<{
      id: string;
      port_provider: string | null;
      port_internal_ipv4: string | null;
      port_token_enc: string | null;
    }>(
      `SELECT id, port_provider, port_internal_ipv4, port_token_enc FROM vpn_configs ORDER BY rowid LIMIT 1`,
    );
    if (!row) throw new WhydahError("vpn_not_configured", "Configure a VPN before requesting a forwarded port", { status: 400 });
    if (row.port_provider !== "azire") {
      throw new WhydahError("vpn_port_forward_unsupported", "The active VPN does not support managed port forwarding", { status: 400 });
    }
    if (!row.port_token_enc) throw new WhydahError("azire_token_missing", "Save an Azire API token first", { status: 400 });
    if (!row.port_internal_ipv4) {
      throw new WhydahError("azire_address_missing", "Save the tunnel's internal IPv4 address first", { status: 400 });
    }
    const provider = this.deps.vpn.tryGet("embedded");
    if (!(provider instanceof EmbeddedWireGuardProvider)) {
      throw new WhydahError("vpn_port_forward_unsupported", "Managed port forwarding needs the embedded WireGuard provider", { status: 400 });
    }
    const token = this.deps.secrets.decrypt(row.port_token_enc);
    if (!token) throw new WhydahError("azire_token_missing", "Save an Azire API token first", { status: 400 });

    const result = await provider.azirePortForward(token, row.port_internal_ipv4);
    const now = Date.now();
    await this.deps.db.raw.run(
      `UPDATE vpn_configs SET forwarded_port = ?, port_expires_at = ?, port_internal_ipv4 = ?, port_updated_at = ? WHERE id = ?`,
      [result.port, result.expiresAt, result.internalIpv4, now, row.id],
    );
    await this.applyListenPort(result.port);
    await this.deps.db.raw.run(
      `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'vpn', ?, ?)`,
      [
        ulid(),
        now,
        `AzireVPN forwarded port ${result.port}`,
        `Inbound peer port ${result.port} applied to qBittorrent (expires ${new Date(result.expiresAt).toISOString()})`,
      ],
    );
    return result;
  }

  /** Renews when the stored port is missing, expired, or within 7 days of expiry. */
  async ensureFresh(): Promise<{ port: number; expiresAt: number; internalIpv4: string } | null> {
    const status = await this.status();
    if (!status.hasToken || status.provider !== "azire") return null;
    const week = 7 * 86_400_000;
    if (status.port && status.expiresAt && status.expiresAt - Date.now() > week) return null;
    this.deps.logger.info({ port: status.port, expiresAt: status.expiresAt }, "renewing VPN forwarded port");
    return this.request();
  }

  private async applyListenPort(port: number): Promise<void> {
    for (const adapter of this.deps.clients.list()) {
      if (adapter.kind !== "torrent") continue;
      try {
        await adapter.setLimits({ listenPort: port });
      } catch (err) {
        this.deps.logger.warn({ adapter: adapter.id, err }, "could not apply the forwarded port to the torrent client");
      }
    }
  }
}
