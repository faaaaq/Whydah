import type { AdapterBase } from "../providers/registry.js";

export interface VpnServer {
  id: string;
  name: string;
  country: string;
  city?: string;
  hostname: string;
  owned?: boolean;
}

export type VpnConnectionState =
  | "disconnected"
  | "connecting"
  | "connected"
  | "error"
  | "reconnecting";

export interface VpnStatus {
  state: VpnConnectionState;
  server?: VpnServer;
  publicIp?: string;
  connectedSince?: number;
  lastError?: string;
  /** Network isolation is verified: no route outside the tunnel. */
  isolated?: boolean;
}

export type VpnScope = "torrent" | "usenet" | "both" | "everything";

export interface VpnProviderAdapter extends AdapterBase {
  protocol: "wireguard" | "openvpn";
  /** Fetches available servers for the account (Mullvad API, config files…). */
  listServers(): Promise<VpnServer[]>;
  /** Writes the provider config into the sidecar and starts the tunnel. */
  connect(server: VpnServer): Promise<void>;
  disconnect(): Promise<void>;
  status(): Promise<VpnStatus>;
  /** Public IP observed from inside the protected network namespace. */
  publicIp(): Promise<string | null>;
  /**
   * Optional: applies a full configuration (built-in WireGuard provider).
   * Sidecar-based providers ignore this.
   */
  connectWithConfig?(config: string, options?: { scope?: VpnScope }): Promise<void>;
}
