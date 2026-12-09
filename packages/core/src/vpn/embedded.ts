import { httpRequest } from "../lib/http.js";
import { WhydahError } from "../lib/errors.js";
import type { VpnProviderAdapter, VpnScope, VpnServer, VpnStatus } from "./types.js";

/**
 * Built-in WireGuard provider for the single-container deployment.
 *
 * The container's supervisor owns the network namespace (root) and applies the
 * tunnel plus a uid-based killswitch; this adapter is the app-side client of a
 * loopback control API. No sidecar container is involved.
 */
export class EmbeddedWireGuardProvider implements VpnProviderAdapter {
  id = "embedded";
  version = "1.0.0";
  label = "Built-in WireGuard";
  protocol: "wireguard" = "wireguard";

  constructor(
    private readonly opts: {
      /** e.g. http://127.0.0.1:8099 */
      url: string;
      /** Shared secret written by the supervisor. */
      token: string;
    },
  ) {}

  private async call<T>(path: string, init: { method?: string; body?: unknown } = {}): Promise<T> {
    const res = await httpRequest<T>(`${this.opts.url}${path}`, {
      method: (init.method as "GET" | "POST") ?? "GET",
      headers: { "x-whydah-vpn-token": this.opts.token },
      body: init.body,
      timeoutMs: 45_000,
      retries: 0,
    });
    return res.data;
  }

  async listServers(): Promise<VpnServer[]> {
    // The tunnel is defined by the pasted WireGuard config.
    return [{ id: "configured", name: "Configured tunnel", country: "", hostname: "wg0" }];
  }

  async connect(): Promise<void> {
    // The config was already persisted by connectWithConfig; /up reapplies it.
    await this.call("/v1/up", { method: "POST", body: {} }).catch(async (err) => {
      throw err instanceof WhydahError ? err : new WhydahError("vpn_connect_failed", (err as Error).message, { status: 502 });
    });
  }

  /** Applies a WireGuard configuration and brings the tunnel up. */
  async connectWithConfig(config: string, options?: { scope?: VpnScope }): Promise<void> {
    await this.call("/v1/config", { method: "POST", body: { config, scope: options?.scope ?? "torrent" } }).catch((err) => {
      throw new WhydahError("vpn_connect_failed", `Could not start the tunnel: ${(err as Error).message}`, { status: 502 });
    });
  }

  async disconnect(): Promise<void> {
    await this.call("/v1/down", { method: "POST", body: {} });
  }

  async status(): Promise<VpnStatus> {
    try {
      const data = await this.call<{
        state: string;
        endpoint?: string | null;
        lastHandshake?: number | null;
        killswitch?: boolean;
        error?: string | null;
      }>("/v1/status");
      const state =
        data.state === "connected" ? "connected" : data.state === "error" ? "error" : data.state === "connecting" ? "connecting" : "disconnected";
      return {
        state,
        server: data.endpoint
          ? { id: "configured", name: data.endpoint, country: "", hostname: data.endpoint.split(":")[0] ?? data.endpoint }
          : undefined,
        isolated: !!data.killswitch,
        lastError: data.error ?? undefined,
      };
    } catch (err) {
      return { state: "error", lastError: (err as Error).message };
    }
  }

  async publicIp(): Promise<string | null> {
    try {
      const data = await this.call<{ ip: string | null }>("/v1/publicip");
      return data.ip;
    } catch {
      return null;
    }
  }

  /** Requests an AzireVPN forwarded port through the tunnel (server-side). */
  async azirePortForward(token: string, internalIpv4: string): Promise<{ port: number; expiresAt: number; internalIpv4: string }> {
    const data = await this.call<{ port?: number; expiresAt?: number; internalIpv4?: string }>("/v1/azire/portforward", {
      method: "POST",
      body: { token, internalIpv4 },
    });
    if (!data?.port) throw new WhydahError("vpn_port_forward_failed", "Azire did not return a forwarded port", { status: 502 });
    return { port: data.port, expiresAt: data.expiresAt ?? 0, internalIpv4: data.internalIpv4 ?? internalIpv4 };
  }
}
