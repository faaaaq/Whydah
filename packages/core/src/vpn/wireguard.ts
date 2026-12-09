import { WhydahError } from "../lib/errors.js";
import type { VpnProviderAdapter, VpnServer, VpnStatus } from "./types.js";

/**
 * Generic WireGuard / OpenVPN adapter driven by user-supplied config files.
 * The sidecar mounts the config directory read-only and applies it; the app
 * only writes config through the sidecar API (never to the host).
 */
export class ConfigFileVpnProvider implements VpnProviderAdapter {
  version = "1.0.0";

  constructor(
    readonly id: "wireguard" | "openvpn",
    private readonly opts: { sidecarUrl?: string; sidecarKey?: string; label?: string },
  ) {}

  get label(): string {
    return this.opts.label ?? (this.id === "wireguard" ? "WireGuard (custom)" : "OpenVPN (custom)");
  }

  get protocol(): "wireguard" | "openvpn" {
    return this.id;
  }

  async listServers(): Promise<VpnServer[]> {
    if (!this.opts.sidecarUrl) return [];
    const res = await this.call("/v1/conf");
    if (!res.ok) return [];
    const body = (await res.json()) as { configs?: { name: string; type: string }[] };
    return (body.configs ?? [])
      .filter((c) => c.type === this.id)
      .map((c) => ({ id: c.name, name: c.name, country: "", hostname: c.name }));
  }

  async connect(server: VpnServer): Promise<void> {
    const res = await this.call("/v1/vpn/connection", { method: "POST", body: { vpn: this.id, config: server.id } });
    if (!res.ok) throw new WhydahError("vpn_connect_failed", `Could not activate ${server.id} (${res.status})`, { status: 502, transient: true });
  }

  async disconnect(): Promise<void> {
    await this.call("/v1/vpn/connection", { method: "DELETE" });
  }

  async status(): Promise<VpnStatus> {
    if (!this.opts.sidecarUrl) return { state: "disconnected" };
    try {
      const res = await this.call("/v1/vpn/status");
      const body = (await res.json()) as { status?: string };
      return { state: body.status === "running" ? "connected" : body.status === "starting" ? "connecting" : "disconnected" };
    } catch (err) {
      return { state: "error", lastError: (err as Error).message };
    }
  }

  async publicIp(): Promise<string | null> {
    if (!this.opts.sidecarUrl) return null;
    try {
      const res = await this.call("/v1/publicip/ip");
      if (!res.ok) return null;
      return ((await res.json()) as { public_ip?: string }).public_ip ?? null;
    } catch {
      return null;
    }
  }

  private call(path: string, init?: { method?: string; body?: unknown }): Promise<Response> {
    if (!this.opts.sidecarUrl) throw new WhydahError("vpn_not_configured", "VPN sidecar is not configured", { status: 400 });
    const headers: Record<string, string> = { "content-type": "application/json" };
    if (this.opts.sidecarKey) headers["x-api-key"] = this.opts.sidecarKey;
    return fetch(`${this.opts.sidecarUrl}${path}`, {
      method: init?.method ?? "GET",
      headers,
      body: init?.body ? JSON.stringify(init.body) : undefined,
    });
  }
}
