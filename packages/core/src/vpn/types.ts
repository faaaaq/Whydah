import type { AdapterBase } from "../providers/registry.js";

export interface VpnServer { id: string; name: string; country: string; city?: string; hostname: string; owned?: boolean; }
export type VpnConnectionState = | "disconnected" | "connecting" | "connected" | "error" | "reconnecting";
export interface VpnStatus { state: VpnConnectionState; server?: VpnServer; publicIp?: string; connectedSince?: number; lastError?: string; isolated?: boolean; }
export type VpnScope = "torrent" | "usenet" | "both" | "everything";
export interface VpnProviderAdapter extends AdapterBase {
  protocol: "wireguard" | "openvpn"; listServers(): Promise<VpnServer[]>; connect(server: VpnServer): Promise<void>; disconnect(): Promise<void>; status(): Promise<VpnStatus>; publicIp(): Promise<string | null>; connectWithConfig?(config: string, options?: { scope?: VpnScope }): Promise<void>;
}
