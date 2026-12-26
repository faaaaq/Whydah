import { useApi } from "./api.js";

/** A Whydah sign-in, as the member list returns it. */
export interface Member {
  id: string;
  username: string;
  role: string;
  accessScope: string;
  requestAutoApprove: boolean;
  requestAutoMonitor: boolean;
  requestAutoSearch: boolean;
  lastLoginAt: number | null;
  disabled: boolean;
  invitePending?: boolean;
  inviteExpiresAt?: number | null;
  apiKeyPrefix: string | null;
}

/** One connected Plex, Emby or Jellyfin server. */
export interface Connection {
  id: string;
  name: string;
  provider: string;
  /** Server account name or id → member id, for history that has no linked account. */
  userMap: Record<string, string>;
}

export interface MediaIdentity {
  id: string;
  user_id: string;
  username: string;
  provider: string;
  connection_id: string;
  connection_name: string | null;
  user_username: string | null;
}

/** An account on a connected server, with the member it is linked to (if any). */
export interface MediaAccountRow {
  providerUserId: string;
  username: string;
  identityId: string | null;
  linkedUserId: string | null;
  linkedUsername: string | null;
}

export interface ImportResult {
  providerUserId: string;
  username: string;
  userId: string | null;
  status: "created" | "linked" | "exists";
  invitePath?: string;
}

export type RequestPolicy = "approval" | "auto-unmonitored" | "auto-monitor" | "auto-search";

/** The three member flags each request rule is stored as. */
export const POLICY_FLAGS: Record<RequestPolicy, { requestAutoApprove: boolean; requestAutoMonitor: boolean; requestAutoSearch: boolean }> = {
  approval: { requestAutoApprove: false, requestAutoMonitor: true, requestAutoSearch: true },
  "auto-unmonitored": { requestAutoApprove: true, requestAutoMonitor: false, requestAutoSearch: false },
  "auto-monitor": { requestAutoApprove: true, requestAutoMonitor: true, requestAutoSearch: false },
  "auto-search": { requestAutoApprove: true, requestAutoMonitor: true, requestAutoSearch: true },
};

export const POLICY_ORDER: RequestPolicy[] = ["approval", "auto-unmonitored", "auto-monitor", "auto-search"];

export const POLICY_LABEL: Record<RequestPolicy, string> = {
  approval: "Require approval",
  "auto-unmonitored": "Auto · unmonitored",
  "auto-monitor": "Auto · monitor only",
  "auto-search": "Auto · monitor + search",
};

export const POLICY_HELP: Record<RequestPolicy, string> = {
  approval: "Waits in the request queue until an administrator approves or rejects it. Approved titles are monitored and searched.",
  "auto-unmonitored": "Added to the library immediately, without monitoring or a search.",
  "auto-monitor": "Added and monitored immediately; no search is started.",
  "auto-search": "Added, monitored and searched immediately.",
};

export function policyOf(member: Pick<Member, "requestAutoApprove" | "requestAutoMonitor" | "requestAutoSearch">): RequestPolicy {
  if (!member.requestAutoApprove) return "approval";
  if (!member.requestAutoMonitor) return "auto-unmonitored";
  if (!member.requestAutoSearch) return "auto-monitor";
  return "auto-search";
}

/** Whydah's own API path for one connected media server. */
export function connectionPath(id: string, tail: string): string {
  return `/config/media-servers/${encodeURIComponent(id)}/${tail}`;
}

/** Members, connected servers and linked accounts, shared by the People views. */
export function usePeopleData() {
  const members = useApi<Member[]>(["users"], "/users");
  const connections = useApi<Connection[]>(["media-servers"], "/config/media-servers");
  const identities = useApi<{ identities: MediaIdentity[] }>(["media-identities"], "/config/media-identities");
  const refresh = async () => {
    await Promise.all([members.refetch(), connections.refetch(), identities.refetch()]);
  };
  return { members, connections, identities, refresh };
}
