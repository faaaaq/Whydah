import { createHash } from "node:crypto";
import type { Db, Logger, SecretBox } from "@whydah/core";
import { badRequest, notFound } from "@whydah/core";
import { mediaGet } from "./media-http.js";
export interface MediaServerAccount { providerUserId: string; username: string; }
interface ConnectionRow { id: string; provider: string; name: string; url: string; resolve_ip: string | null; token_enc: string | null; }
const ACCOUNTS_CACHE_TTL_MS = 5 * 60_000;
const accountsCache = new Map<string, { expiresAt: number; accounts: MediaServerAccount[] }>();
function accountCacheKey(connection: ConnectionRow, token: string): string {
  const tokenHash = createHash("sha256").update(token).digest("hex");
  return `${connection.id}|${connection.provider}|${connection.url}|${tokenHash}`;
}
export async function listMediaServerAccounts(deps: { db: Db; secrets: SecretBox; logger: Logger }, connectionId: string,): Promise<{ connection: { id: string; name: string; provider: string }; accounts: MediaServerAccount[] }> {
  const connection = await deps.db.raw.get<ConnectionRow>(`SELECT id, provider, name, url, resolve_ip, token_enc FROM media_server_connections WHERE id = ?`, [connectionId],);
  if (!connection) throw notFound("Media server");
  const token = deps.secrets.decrypt(connection.token_enc) ?? ""; const base = connection.url.replace(/\/$/, ""); const headers = { "x-emby-token": token };
  const responseConnection = { id: connection.id, name: connection.name, provider: connection.provider };
  const cacheKey = accountCacheKey(connection, token);
  const cached = accountsCache.get(cacheKey);
  if (cached && cached.expiresAt > Date.now()) return { connection: responseConnection, accounts: cached.accounts };
  try {
    let accounts: MediaServerAccount[];
    if (connection.provider === "jellyfin" || connection.provider === "emby") {
      const res = await mediaGet(`${base}/Users?api_key=${encodeURIComponent(token)}`, connection.resolve_ip, headers);
      if (!res.ok) throw badRequest(`The media server rejected the request (${res.status})`);
      const users = (await res.json()) as { Id: string; Name: string; Policy?: { IsDisabled?: boolean } }[];
      accounts = users.filter((user) => user.Id && user.Name).map((user) => ({ providerUserId: user.Id, username: user.Name })).sort((a, b) => a.username.localeCompare(b.username));
    } else if (connection.provider === "plex") {
      const res = await mediaGet(`${base}/accounts?X-Plex-Token=${encodeURIComponent(token)}`, connection.resolve_ip, { accept: "application/json" });
      if (!res.ok) throw badRequest(`The media server rejected the request (${res.status})`);
      const body = (await res.json()) as { MediaContainer?: { Account?: { id?: number | string; name?: string }[]; User?: { id?: number | string; name?: string; title?: string }[] }; };
      const raw: { id?: number | string; name?: string; title?: string }[] = [...(body.MediaContainer?.Account ?? []), ...(body.MediaContainer?.User ?? []),];
      accounts = raw.map((account) => ({ providerUserId: String(account.id ?? ""), username: account.name ?? account.title ?? "", })).filter((account) => account.providerUserId && account.username).sort((a, b) => a.username.localeCompare(b.username));
    } else {
      throw badRequest("Unsupported media server type");
    }
    accountsCache.set(cacheKey, { expiresAt: Date.now() + ACCOUNTS_CACHE_TTL_MS, accounts });
    return { connection: responseConnection, accounts };
  } catch (err) { deps.logger.warn({ err, connection: connection.id }, "media server user listing failed"); throw err; }
}
