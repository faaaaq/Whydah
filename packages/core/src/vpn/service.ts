import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import type { SecretBox } from "../lib/crypto.js";
import type { EventBus } from "../lib/events.js";
import type { ProviderRegistry } from "../providers/registry.js";
import { ulid } from "../lib/ids.js";
import type { VpnProviderAdapter, VpnScope, VpnStatus } from "./types.js";

/**
 * VPN state machine + killswitch gate.
 *
 * The app cannot create a network namespace; protection is provided by the
 * sidecar (torrent/usenet containers join its netns). This service is the
 * authority on *whether traffic may start*:
 *
 *  - policy `require`: grabs/downloads are refused unless the tunnel is up AND
 *    isolation is verified by the deployment (WHYDAH_VPN_ISOLATED).
 *  - policy `prefer`: allowed, but the UI shows "unprotected".
 *  - policy `off`: no VPN requirement.
 *
 * Verification is reported as three distinct facts so the UI never claims
 * protection it cannot prove: tunnel up, exit IP observed, isolation flag.
 */
export class VpnService {
  private lastStatus: VpnStatus = { state: "disconnected" };
  private lastProvider: string | null = null;
  private lastCheck = 0;
  private timer?: NodeJS.Timeout;

  constructor(
    private readonly opts: {
      db: Db;
      registry: ProviderRegistry<VpnProviderAdapter>;
      logger: Logger;
      secrets?: SecretBox;
      events?: EventBus;
      /** Set by the deployment when download containers have no non-tunnel route. */
      isolationVerified: () => boolean;
      pollMs?: number;
    },
  ) {}

  start(): void {
    if (this.timer) return;
    this.timer = setInterval(() => void this.poll(), this.opts.pollMs ?? 30_000);
    void this.poll();
  }

  stop(): void {
    if (this.timer) clearInterval(this.timer);
    this.timer = undefined;
  }

  async activeConfig(): Promise<{
    id: string;
    provider: string;
    scope: VpnScope;
    enabled: boolean;
    server?: string;
    country?: string;
  } | null> {
    const row = await this.opts.db.raw.get<{ id: string; provider: string; scope: VpnScope; enabled: number; server: string | null; country: string | null }>(
      `SELECT id, provider, scope, enabled, server, country FROM vpn_configs WHERE enabled = 1 ORDER BY CASE scope WHEN 'everything' THEN 0 WHEN 'both' THEN 1 ELSE 2 END LIMIT 1`,
    );
    return row ? { id: row.id, provider: row.provider, scope: row.scope, enabled: !!row.enabled, server: row.server ?? undefined, country: row.country ?? undefined } : null;
  }

  async status(force = false): Promise<VpnStatus & { provider: string | null; isolationVerified: boolean }> {
    if (!force && Date.now() - this.lastCheck < 10_000) {
      return { ...this.lastStatus, provider: this.lastProvider, isolationVerified: this.opts.isolationVerified() };
    }
    const config = await this.activeConfig();
    if (!config) {
      this.lastStatus = { state: "disconnected" };
      this.lastProvider = null;
      this.lastCheck = Date.now();
      // No configured provider means no tunnel and no armed killswitch.
      return { state: "disconnected", provider: null, isolationVerified: false };
    }
    const adapter = this.opts.registry.tryGet(config.provider);
    if (!adapter) {
      this.lastStatus = { state: "error", lastError: `Unknown VPN provider "${config.provider}"` };
      return { ...this.lastStatus, provider: config.provider, isolationVerified: this.opts.isolationVerified() };
    }
    const status = await adapter.status();
    const ip = status.state === "connected" ? await adapter.publicIp() : null;
    this.lastStatus = { ...status, publicIp: ip ?? undefined, isolated: this.opts.isolationVerified() };
    this.lastProvider = config.provider;
    this.lastCheck = Date.now();
    if (status.state === "connected" && ip) {
      await this.opts.db.raw.run(`UPDATE vpn_configs SET server = ? WHERE id = ?`, [ip, config.id]).catch(() => undefined);
    }
    return { ...this.lastStatus, provider: config.provider, isolationVerified: this.opts.isolationVerified() };
  }

  async connect(serverId?: string, country?: string): Promise<void> {
    const config = await this.activeConfig();
    if (!config) throw new Error("No VPN provider is configured");
    const adapter = this.opts.registry.get(config.provider);
    // Built-in WireGuard provider: apply the stored config directly.
    if (adapter.connectWithConfig && this.opts.secrets) {
      const row = await this.opts.db.raw.get<{ config_enc: string | null }>(`SELECT config_enc FROM vpn_configs WHERE id = ?`, [config.id]);
      const wireGuardConfig = this.opts.secrets.decrypt(row?.config_enc ?? null);
      if (!wireGuardConfig) {
        throw new Error("No WireGuard configuration saved. Paste one in Settings → VPN.");
      }
      await adapter.connectWithConfig(wireGuardConfig, { scope: config.scope });
      await this.poll(true);
      return;
    }
    const servers = await adapter.listServers();
    const server =
      servers.find((s) => s.id === serverId) ??
      servers.find((s) => country && s.country.toLowerCase() === country.toLowerCase()) ??
      servers[0];
    if (!server) throw new Error("No VPN servers available");
    await adapter.connect(server);
    await this.opts.db.raw.run(`UPDATE vpn_configs SET server = ?, country = ? WHERE id = ?`, [server.id, server.country, config.id]);
    await this.poll(true);
  }

  async disconnect(): Promise<void> {
    const config = await this.activeConfig();
    if (!config) return;
    await this.opts.registry.get(config.provider).disconnect();
    await this.poll(true);
  }

  async testLeak(): Promise<{ isolated: boolean; publicIp: string | null; detail: string }> {
    const config = await this.activeConfig();
    if (!config) return { isolated: false, publicIp: null, detail: "No VPN configured" };
    const adapter = this.opts.registry.get(config.provider);
    const status = await adapter.status();
    const ip = await adapter.publicIp();
    const isolated = this.opts.isolationVerified();
    const detail =
      status.state !== "connected"
        ? "Tunnel is down — protected traffic must be blocked by the container network policy."
        : !isolated
          ? "Tunnel is up but the deployment does not report a network-isolated download container. Traffic protection cannot be verified."
          : !ip
            ? "Tunnel is up but the exit IP could not be read."
            : `Exit IP ${ip}; download container has no route outside the tunnel.`;
    return { isolated: isolated && status.state === "connected" && !!ip, publicIp: ip, detail };
  }

  private async poll(force = false): Promise<void> {
    try {
      const before = this.lastStatus.state;
      const status = await this.status(force);
      if (before === "connected" && status.state !== "connected") {
        await this.opts.events?.emit("vpn.disconnected", { provider: status.provider ?? "unknown", since: Date.now() });
        await this.opts.db.raw.run(
          `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'error', 'vpn', ?, ?)`,
          [ulid(), Date.now(), "VPN disconnected", `${status.provider ?? "VPN"} is ${status.state}; protected downloads are paused`],
        );
      } else if (before !== "connected" && status.state === "connected") {
        await this.opts.events?.emit("vpn.connected", { provider: status.provider ?? "unknown", publicIp: status.publicIp });
      }
    } catch (err) {
      this.opts.logger.warn({ err }, "VPN status poll failed");
    }
  }
}
