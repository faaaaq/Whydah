import type { Db, Logger, SecretBox } from "@whydah/core";
import { badRequest, notFound } from "@whydah/core";
import { mediaGet } from "./media-http.js";

export interface MediaServerAccount {
  providerUserId: string;
  username: string;
}

interface ConnectionRow {
  id: string;
  provider: string;
  name: string;
  url: string;
  resolve_ip: string | null;
  token_enc: string | null;
}

/**
 * Lists the people known to a connected Emby, Jellyfin or Plex server. Used to
 * pre-provision Whydah accounts and to link existing accounts to their media
 * server identities.
 */
export async function listMediaServerAccounts(
  deps: { db: Db; secrets: SecretBox; logger: Logger },
  connectionId: string,
): Promise<{ connection: { id: string; name: string; provider: string }; accounts: MediaServerAccount[] }> {
  const connection = await deps.db.raw.get<ConnectionRow>(
    `SELECT id, provider, name, url, resolve_ip, token_enc FROM media_server_connections WHERE id = ?`,
    [connectionId],
  );
  if (!connection) throw notFound("Media server");
  const token = deps.secrets.decrypt(connection.token_enc) ?? "";
  const base = connection.url.replace(/\/$/, "");
  const headers = { "x-emby-token": token };
  try {
    if (connection.provider === "jellyfin" || connection.provider === "emby") {
      const res = await mediaGet(`${base}/Users?api_key=${encodeURIComponent(token)}`, connection.resolve_ip, headers);
      if (!res.ok) throw badRequest(`The media server rejected the request (${res.status})`);
      const users = (await res.json()) as { Id: string; Name: string; Policy?: { IsDisabled?: boolean } }[];
      return {
        connection: { id: connection.id, name: connection.name, provider: connection.provider },
        accounts: users
          .filter((user) => user.Id && user.Name)
          .map((user) => ({ providerUserId: user.Id, username: user.Name }))
          .sort((a, b) => a.username.localeCompare(b.username)),
      };
    }
    if (connection.provider === "plex") {
      const res = await mediaGet(`${base}/accounts?X-Plex-Token=${encodeURIComponent(token)}`, connection.resolve_ip, { accept: "application/json" });
      if (!res.ok) throw badRequest(`The media server rejected the request (${res.status})`);
      const body = (await res.json()) as {
        MediaContainer?: { Account?: { id?: number | string; name?: string }[]; User?: { id?: number | string; name?: string; title?: string }[] };
      };
      const raw: { id?: number | string; name?: string; title?: string }[] = [
        ...(body.MediaContainer?.Account ?? []),
        ...(body.MediaContainer?.User ?? []),
      ];
      const accounts = raw
        .map((account) => ({
          providerUserId: String(account.id ?? ""),
          username: account.name ?? account.title ?? "",
        }))
        .filter((account) => account.providerUserId && account.username)
        .sort((a, b) => a.username.localeCompare(b.username));
      return { connection: { id: connection.id, name: connection.name, provider: connection.provider }, accounts };
    }
    throw badRequest("Unsupported media server type");
  } catch (err) {
    deps.logger.warn({ err, connection: connection.id }, "media server user listing failed");
    throw err;
  }
}
