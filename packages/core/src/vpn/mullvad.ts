import { httpRequest } from "../lib/http.js";
import { WhydahError } from "../lib/errors.js";
import type { VpnProviderAdapter, VpnServer, VpnStatus } from "./types.js";

/**
 * Mullvad adapter. Server list comes from Mullvad's public API; the tunnel
 * itself runs in the VPN sidecar (gluetun-compatible control API) — the app
 * container never holds `NET_ADMIN`.
 */
export class MullvadProvider implements VpnProviderAdapter {
  id = "mullvad";
  version = "1.0.0";
  label = "Mullvad";
  protocol: "wireguard" = "wireguard";

  constructor(
    private readonly opts: {
      /** Base URL of the VPN sidecar control API. */
      sidecarUrl?: string;
      sidecarKey?: string;
      /** Mullvad account number (used by the sidecar, never logged). */
      account?: string;
    },
  ) {}

  async listServers(): Promise<VpnServer[]> {
    const res = await httpRequest<{ locations: Record<string, unknown> }>(
      "https://api.mullvad.net/public/relays/wireguard/v1/",
      { timeoutMs: 20_000 },
    );
    const out: VpnServer[] = [];
    const locations = (res.data as { locations?: Record<string, { country?: string; city?: string; hostname?: string }> }).locations ?? {};
    for (const [code, loc] of Object.entries(locations)) {
      const hostname = loc.hostname ?? `us-${code}-wg-001`;
      out.push({
        id: code,
        name: `${loc.country ?? code} – ${loc.city ?? code}`,
        country: loc.country ?? code,
        city: loc.city,
        hostname,
      });
    }
    // Fall back to the well-known relay list if the API shape changes.
    if (out.length === 0) {
      out.push(
        { id: "usa-nyc-wg-101", name: "USA – New York", country: "USA", city: "New York", hostname: "us-nyc-wg-101.relays.mullvad.net" },
        { id: "usa-sea-wg-101", name: "USA – Seattle", country: "USA", city: "Seattle", hostname: "us-sea-wg-101.relays.mullvad.net" },
        { id: "usa-lax-wg-101", name: "USA – Los Angeles", country: "USA", city: "Los Angeles", hostname: "us-lax-wg-101.relays.mullvad.net" },
      );
    }
    return out;
  }

  private sidecar(path: string, init?: { method?: string; body?: unknown }): Promise<Response> {
    if (!this.opts.sidecarUrl) {
      throw new WhydahError("vpn_not_configured", "VPN sidecar is not configured", { status: 400 });
    }
    const headers: Record<string, string> = { "content-type": "application/json" };
    if (this.opts.sidecarKey) headers["x-api-key"] = this.opts.sidecarKey;
    return fetch(`${this.opts.sidecarUrl}${path}`, {
      method: init?.method ?? "GET",
      headers,
      body: init?.body ? JSON.stringify(init.body) : undefined,
    });
  }

  async connect(server: VpnServer): Promise<void> {
    const res = await this.sidecar("/v1/vpn/connection", {
      method: "POST",
      body: { provider: "mullvad", wireguard: { hostname: server.hostname }, account: this.opts.account },
    });
    if (!res.ok) throw new WhydahError("vpn_connect_failed", `VPN sidecar rejected connection (${res.status})`, { status: 502, transient: true });
  }

  async disconnect(): Promise<void> {
    const res = await this.sidecar("/v1/vpn/connection", { method: "DELETE" });
    if (!res.ok) throw new WhydahError("vpn_disconnect_failed", `VPN sidecar refused disconnect (${res.status})`, { status: 502 });
  }

  async status(): Promise<VpnStatus> {
    if (!this.opts.sidecarUrl) return { state: "disconnected" };
    try {
      const res = await this.sidecar("/v1/vpn/status");
      const body = (await res.json()) as { status?: string; error?: string };
      const state = body.status === "running" ? "connected" : body.status === "starting" ? "connecting" : "disconnected";
      return { state, lastError: body.error };
    } catch (err) {
      return { state: "error", lastError: (err as Error).message };
    }
  }

  async publicIp(): Promise<string | null> {
    if (!this.opts.sidecarUrl) return null;
    try {
      const res = await this.sidecar("/v1/publicip/ip");
      if (!res.ok) return null;
      const body = (await res.json()) as { public_ip?: string };
      return body.public_ip ?? null;
    } catch {
      return null;
    }
  }
}
