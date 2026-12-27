import { useState } from "react";
import { useQueries, type UseQueryResult } from "@tanstack/react-query";
import { api as apiRequest, useMutate } from "../api.js";
import { navigate } from "../App.js";
import { type Connection, type MediaAccountRow, type MediaIdentity, type Member, connectionPath, usePeopleData } from "../people.js";
import { MediaUserImportModal } from "./MediaUserImportModal.js";
import { Badge, Empty, Loading, Panel, useToast } from "./ui.js";

type AccountsResponse = { connection: { id: string; name: string; provider: string }; accounts: MediaAccountRow[] };
type State<T> = Record<string, UseQueryResult<T> | undefined>;

function keyedById<T>(connections: Connection[], results: UseQueryResult<T>[]): State<T> {
  return Object.fromEntries(connections.map((connection, index) => [connection.id, results[index]]));
}

/**
 * Accounts and recorded names of every connected server, keyed by connection
 * id. The servers asked are exactly the ones in Whydah's own connection list;
 * a `?server=` link only picks which entry is shown.
 */
function useServerDirectories(connections: Connection[]) {
  const accounts = useQueries({
    queries: connections.map((connection) => ({
      queryKey: ["media-accounts", connection.id],
      queryFn: () => apiRequest<AccountsResponse>(connectionPath(connection.id, "accounts")),
    })),
    combine: (results) => keyedById(connections, results),
  });
  const names = useQueries({
    queries: connections.map((connection) => ({
      queryKey: ["media-server-users", connection.id],
      queryFn: () => apiRequest<{ users: string[] }>(connectionPath(connection.id, "users")),
    })),
    combine: (results) => keyedById(connections, results),
  });
  return { accounts, names };
}

/**
 * Media accounts: links each person's Plex, Emby and Jellyfin accounts to a
 * member, so watch history is attributed to them and watched state can follow
 * them between servers.
 */
export function MediaAccountsPanel({ currentUser }: { currentUser: { id: string; username: string } }) {
  const { members, connections, identities, refresh } = usePeopleData();
  // Links from other pages narrow the view: ?server= shows one connection,
  // ?user= only the accounts of one member. Both only choose what is shown.
  const params = new URLSearchParams(window.location.search);
  const requestedUser = params.get("user") ?? "";
  const [picked, setPicked] = useState<string | null>(null);
  const [importOpen, setImportOpen] = useState(false);

  const connectionList = connections.data ?? [];
  // Shown connection: the one picked in the toolbar, else the one a link named, else the first.
  const connection =
    connectionList.find((candidate) => candidate.id === picked) ??
    connectionList.find((candidate) => candidate.id === params.get("server")) ??
    connectionList[0];
  const directories = useServerDirectories(connectionList);
  const focusMember = requestedUser ? members.data?.find((member) => member.id === requestedUser) : undefined;

  if (connections.isLoading) return <Loading rows={3} />;
  if (!connection) {
    return (
      <Panel title="Linked accounts">
        <Empty title="No media servers connected" action={<button className="btn primary" onClick={() => navigate("/settings/media-servers")}>Connect a media server</button>}>
          Connect Plex, Emby or Jellyfin first. Then link each person's accounts here so their watch history is attributed to them.
        </Empty>
      </Panel>
    );
  }

  const accountState = directories.accounts[connection.id];
  const memberList = members.data ?? [];
  const identityList = identities.data?.identities ?? [];

  return (
    <>
      <div className="col" style={{ gap: 16 }}>
        <Panel
          title={focusMember ? `Accounts of ${focusMember.username}` : "Linked accounts"}
        flush
        actions={
          <div className="row" style={{ gap: 6 }}>
            {focusMember && <button className="btn sm ghost" onClick={() => navigate("/people/accounts")}>Show everyone</button>}
            <select
              className="select"
              style={{ width: 200 }}
              aria-label="Media server"
              value={connection.id}
              onChange={(event) => {
                setPicked(event.target.value);
                if (focusMember) navigate("/people/accounts");
              }}
            >
              {connectionList.map((candidate) => <option key={candidate.id} value={candidate.id}>{candidate.name}</option>)}
            </select>
            <button className="btn sm" onClick={() => setImportOpen(true)} title="Create Whydah members from this server's accounts">Import</button>
          </div>
        }
      >
        <LinkedAccounts connection={connection} accounts={accountState} members={memberList} focusMember={focusMember} currentUserId={currentUser.id} />
      </Panel>
      <RecordedNames connection={connection} names={directories.names[connection.id]} accounts={accountState} members={memberList} hidden={!!focusMember} />
      <ByMember identities={identityList} members={memberList} connections={connectionList} currentUserId={currentUser.id} hidden={!!focusMember} />
      </div>
      {importOpen && (
        <MediaUserImportModal
          connections={connectionList}
          members={memberList}
          currentUserId={currentUser.id}
          currentUsername={currentUser.username}
          initialConnectionId={connection.id}
          onClose={() => setImportOpen(false)}
          onDone={async () => {
            setImportOpen(false);
            await refresh();
          }}
        />
      )}
    </>
  );
}

/** The account table of one connection: pick a member to link, "Not linked" to unlink. */
function LinkedAccounts({
  connection,
  accounts,
  members,
  focusMember,
  currentUserId,
}: {
  connection: Connection;
  accounts: UseQueryResult<AccountsResponse> | undefined;
  members: Member[];
  focusMember: Member | undefined;
  currentUserId: string;
}) {
  const toast = useToast();
  const connectionId = connection.id;
  const memberById = new Map(members.map((member) => [member.id, member]));
  const nameOf = (id: string) => memberById.get(id)?.username ?? "unknown member";
  // Linking re-attributes history and rewrites the name mapping, so every list refreshes.
  const invalidate = [["media-identities"], ["users"], ["media-accounts"], ["media-servers"]];
  const report = (err: Error) => toast("error", err.message);
  const link = useMutate(
    ({ userId, account }: { userId: string; account: MediaAccountRow }) =>
      apiRequest(`/users/${userId}/media-identities`, { method: "POST", body: { connectionId, providerUserId: account.providerUserId, username: account.username } }),
    { invalidate, onSuccess: (_, vars) => toast("ok", `${vars.account.username} linked to ${nameOf(vars.userId)}`), onError: report },
  );
  const unlink = useMutate(
    ({ userId, identityId, username }: { userId: string; identityId: string; username: string }) =>
      apiRequest(`/users/${userId}/media-identities/${identityId}`, { method: "DELETE" }),
    { invalidate, onSuccess: (_, vars) => toast("ok", `${vars.username} unlinked`), onError: report },
  );
  const unmap = useMutate(
    (account: MediaAccountRow) => {
      const userMap = { ...connection.userMap };
      delete userMap[account.username];
      delete userMap[account.providerUserId];
      return apiRequest(connectionPath(connectionId, "user-map"), { method: "PATCH", body: { userMap } });
    },
    { invalidate, onSuccess: (_, account) => toast("ok", `${account.username} unlinked`), onError: report },
  );
  const pending = link.isPending || unlink.isPending || unmap.isPending;

  /** Choosing a member links the account (or moves it); "Not linked" removes the link. */
  const assign = (account: MediaAccountRow, userId: string) => {
    if (pending) return;
    if (userId) link.mutate({ userId, account });
    else if (account.identityId && account.linkedUserId) unlink.mutate({ userId: account.linkedUserId, identityId: account.identityId, username: account.username });
    else unmap.mutate(account);
  };

  const all = accounts?.data?.accounts ?? [];
  const rows = focusMember ? all.filter((account) => !account.linkedUserId || account.linkedUserId === focusMember.id) : all;
  const linked = all.filter((account) => account.linkedUserId).length;

  return (
    <>
      <p className="hint" style={{ margin: "12px 16px 0" }}>
        <strong>{connection.name}</strong>: {linked} of {all.length} account{all.length === 1 ? "" : "s"} linked.
        {focusMember ? ` Showing ${focusMember.username}'s accounts and the unlinked ones.` : ""}{" "}
        Linking an account that belongs to a different member moves it here and re-attributes its watch history. A person needs an account linked on
        every server for watched state to sync between them.
      </p>
      {accounts?.isLoading ? <Loading rows={3} /> : accounts?.isError ? (
        <Empty title={`Could not read ${connection.name}`}>{accounts.error?.message}</Empty>
      ) : rows.length === 0 ? (
        <Empty title="No accounts to show">This media server returned no accounts.</Empty>
      ) : (
        <div className="table-wrap">
          <table className="table">
            <thead><tr><th>Server account</th><th>Whydah member</th></tr></thead>
            <tbody>{rows.map((account) => (
              <tr key={account.providerUserId}>
                <td>
                  <strong>{account.username}</strong>
                  {!account.identityId && account.linkedUserId && <div className="small dim">matched by name — pick the member to link it properly</div>}
                </td>
                <td>
                  <select
                    className="select"
                    style={{ width: 220 }}
                    aria-label={`Member for ${account.username}`}
                    value={account.linkedUserId ?? ""}
                    disabled={pending}
                    onChange={(event) => assign(account, event.target.value)}
                  >
                    <option value="">Not linked</option>
                    {members.map((member) => (
                      <option key={member.id} value={member.id}>
                        {member.username}{member.id === currentUserId ? " (me)" : ""}{member.disabled ? " · inactive" : ""}
                      </option>
                    ))}
                  </select>
                </td>
              </tr>
            ))}</tbody>
          </table>
        </div>
      )}
    </>
  );
}

/** Names in watch history that match no account on the server, attributed by name. */
function RecordedNames({
  connection,
  names,
  accounts,
  members,
  hidden,
}: {
  connection: Connection;
  names: UseQueryResult<{ users: string[] }> | undefined;
  accounts: UseQueryResult<AccountsResponse> | undefined;
  members: Member[];
  hidden: boolean;
}) {
  const toast = useToast();
  const memberById = new Map(members.map((member) => [member.id, member]));
  const attribute = useMutate(
    ({ name, userId }: { name: string; userId: string }) => {
      const userMap = { ...connection.userMap };
      if (userId) userMap[name] = userId;
      else delete userMap[name];
      return apiRequest(connectionPath(connection.id, "user-map"), { method: "PATCH", body: { userMap } });
    },
    {
      invalidate: [["media-servers"], ["media-accounts"]],
      onSuccess: (_, vars) => toast("ok", vars.userId ? `${vars.name} attributed to ${memberById.get(vars.userId)?.username ?? "unknown member"}` : `${vars.name} no longer attributed`),
      onError: (err) => toast("error", err.message),
    },
  );

  // Accounts listed above are linked there; only names without an account remain.
  const accountNames = new Set((accounts?.data?.accounts ?? []).map((account) => account.username.toLowerCase()));
  const unmapped = (names?.data?.users ?? []).filter((name) => !accountNames.has(name.toLowerCase()));
  if (hidden || unmapped.length === 0) return null;

  return (
    <Panel title="Names seen in watch history" flush>
      <p className="hint" style={{ margin: "12px 16px 0" }}>
        These names have watch history on {connection.name} but no account on the server now — a removed user, or a token that played without one.
        Attribute them to a member to count that history as theirs.
      </p>
      <div className="table-wrap">
        <table className="table compact">
          <thead><tr><th>Name</th><th>Whydah member</th></tr></thead>
          <tbody>{unmapped.map((name) => (
            <tr key={name}>
              <td className="mono small">{name}</td>
              <td>
                <select
                  className="select"
                  style={{ width: 220 }}
                  aria-label={`Member for ${name}`}
                  value={connection.userMap[name] ?? ""}
                  disabled={attribute.isPending}
                  onChange={(event) => attribute.mutate({ name, userId: event.target.value })}
                >
                  <option value="">Not attributed</option>
                  {members.map((member) => <option key={member.id} value={member.id}>{member.username}{member.disabled ? " · inactive" : ""}</option>)}
                </select>
              </td>
            </tr>
          ))}</tbody>
        </table>
      </div>
    </Panel>
  );
}

/** Each member's linked accounts per server, so gaps between servers stand out. */
function ByMember({
  identities,
  members,
  connections,
  currentUserId,
  hidden,
}: {
  identities: MediaIdentity[];
  members: Member[];
  connections: Connection[];
  currentUserId: string;
  hidden: boolean;
}) {
  if (hidden || identities.length === 0) return null;
  return (
    <Panel title="By member" flush>
      <div className="table-wrap">
        <table className="table compact">
          <thead><tr><th>Member</th><th>Linked accounts</th></tr></thead>
          <tbody>{members.map((member) => {
            const own = identities.filter((identity) => identity.user_id === member.id);
            const missing = connections.filter((connection) => !own.some((identity) => identity.connection_id === connection.id));
            return (
              <tr key={member.id}>
                <td style={{ fontWeight: 500 }}>
                  {member.username}
                  {member.id === currentUserId ? <span className="small dim"> · you</span> : null}
                  {member.disabled ? <span className="small dim"> · inactive</span> : null}
                </td>
                <td>
                  <span className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                    {own.map((identity) => <Badge key={identity.id}>{identity.username} on {identity.connection_name ?? identity.provider}</Badge>)}
                    {missing.map((connection) => <Badge key={connection.id} tone={own.length ? "warn" : undefined}>none on {connection.name}</Badge>)}
                  </span>
                </td>
              </tr>
            );
          })}</tbody>
        </table>
      </div>
    </Panel>
  );
}
