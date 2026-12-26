import { useEffect, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { useModuleEnabled } from "../modules.js";
import { type Connection, type ImportResult, POLICY_FLAGS, POLICY_LABEL, POLICY_ORDER, type MediaAccountRow, type Member, type RequestPolicy, connectionPath } from "../people.js";
import { IconCheck } from "./icons.js";
import { Badge, Empty, Loading, Modal, useToast } from "./ui.js";

/**
 * Creates inactive Whydah members from a media server's accounts, so each
 * person can be linked before they first sign in.
 */
export function MediaUserImportModal({
  connections,
  members,
  currentUserId,
  currentUsername,
  initialConnectionId,
  onClose,
  onDone,
}: {
  connections: Connection[];
  members: Member[];
  currentUserId: string;
  currentUsername: string;
  initialConnectionId?: string;
  onClose: () => void;
  onDone: () => Promise<void> | void;
}) {
  const toast = useToast();
  const requestsEnabled = useModuleEnabled("requests");
  const [connectionId, setConnectionId] = useState(initialConnectionId ?? connections[0]?.id ?? "");
  const accounts = useApi<{ accounts: MediaAccountRow[] }>(["media-accounts", connectionId], connectionId ? connectionPath(connectionId, "accounts") : null);
  const [selected, setSelected] = useState<Record<string, boolean>>({});
  const [links, setLinks] = useState<Record<string, string>>({});
  const [role, setRole] = useState("user");
  const [scope, setScope] = useState("limited");
  const [policy, setPolicy] = useState<RequestPolicy>("approval");
  const [createInvites, setCreateInvites] = useState(true);
  const [results, setResults] = useState<ImportResult[] | null>(null);

  useEffect(() => {
    if (!accounts.data) return;
    setSelected(Object.fromEntries(accounts.data.accounts.filter((account) => !account.identityId).map((account) => [account.providerUserId, true])));
    setLinks(Object.fromEntries(accounts.data.accounts.filter((account) => !account.identityId && account.linkedUserId).map((account) => [account.providerUserId, account.linkedUserId!])));
  }, [accounts.data]);

  const rows = (accounts.data?.accounts ?? []).filter((account) => !account.identityId && selected[account.providerUserId]);
  const run = useMutate(
    () =>
      api<{ results: ImportResult[] }>(connectionPath(connectionId, "import-users"), {
        method: "POST",
        body: {
          accounts: rows.map((account) => ({
            providerUserId: account.providerUserId,
            username: account.username,
            linkUserId: links[account.providerUserId] || undefined,
          })),
          role,
          accessScope: scope,
          ...POLICY_FLAGS[policy],
          createInvites,
        },
      }),
    {
      invalidate: [["media-identities"], ["users"], ["media-accounts"], ["media-servers"]],
      onSuccess: (result) => setResults(result.results),
      onError: (e) => toast("error", e.message),
    },
  );

  const copy = (path: string | undefined) => {
    if (!path) return;
    void navigator.clipboard.writeText(`${window.location.origin}${path}`).then(
      () => toast("ok", "Setup link copied"),
      () => toast("error", "Could not copy the link"),
    );
  };

  return (
    <Modal
      title={results ? "Import result" : "Import members from a media server"}
      onClose={() => (results ? void onDone() : onClose())}
      wide
      footer={
        results ? (
          <button className="btn primary" onClick={() => void onDone()}>Done</button>
        ) : (
          <>
            <button className="btn" onClick={onClose}>Cancel</button>
            <button className="btn primary" disabled={!rows.length || run.isPending} onClick={() => run.mutate(undefined)}>
              {run.isPending ? "Importing…" : `Import ${rows.length || ""} member${rows.length === 1 ? "" : "s"}`}
            </button>
          </>
        )
      }
    >
      {results ? (
        <div className="col" style={{ gap: 10 }}>
          {results.map((result) => (
            <div key={result.providerUserId} className="row" style={{ justifyContent: "space-between", gap: 8 }}>
              <span>
                <strong>{result.username}</strong>{" "}
                <Badge tone={result.status === "created" ? "ok" : undefined}>
                  {result.status === "created" ? "Inactive member created" : result.status === "linked" ? "Linked to existing member" : "Already imported"}
                </Badge>
              </span>
              {result.invitePath && <button className="btn sm" onClick={() => copy(result.invitePath)}>Copy setup link</button>}
            </div>
          ))}
        </div>
      ) : (
        <div className="col" style={{ gap: 14 }}>
          <div className="form-row">
            <div className="field">
              <label>Media server</label>
              <select className="select" value={connectionId} onChange={(event) => setConnectionId(event.target.value)}>
                {connections.map((connection) => <option key={connection.id} value={connection.id}>{connection.name} ({connection.provider})</option>)}
              </select>
            </div>
            <div className="field">
              <label>Role for new members</label>
              <select className="select" value={role} onChange={(event) => setRole(event.target.value)}>
                <option value="user">user</option>
                <option value="readonly">read-only</option>
              </select>
            </div>
            <div className="field">
              <label>Access</label>
              <select className="select" value={scope} onChange={(event) => setScope(event.target.value)}>
                <option value="full">Full access</option>
                <option value="limited">View libraries</option>
                {requestsEnabled && <option value="requests">Requests + Discover</option>}
              </select>
            </div>
            {requestsEnabled && (
              <div className="field">
                <label>Requests</label>
                <select className="select" value={policy} onChange={(event) => setPolicy(event.target.value as RequestPolicy)}>
                  {POLICY_ORDER.map((option) => <option key={option} value={option}>{POLICY_LABEL[option]}</option>)}
                </select>
              </div>
            )}
          </div>
          <label className="row small" style={{ gap: 6 }}>
            <input type="checkbox" checked={createInvites} onChange={(event) => setCreateInvites(event.target.checked)} />
            Create a setup link for each new member
          </label>
          {accounts.isLoading ? (
            <Loading rows={3} />
          ) : accounts.isError ? (
            <Empty title="Could not read that server">{accounts.error?.message}</Empty>
          ) : (accounts.data?.accounts ?? []).length === 0 ? (
            <Empty title="No accounts found">This media server returned no accounts.</Empty>
          ) : (
            <div className="table-wrap" style={{ maxHeight: 360 }}>
              <table className="table">
                <thead><tr><th></th><th>Server account</th><th>Link to Whydah member</th></tr></thead>
                <tbody>
                  {(accounts.data?.accounts ?? []).map((account) => (
                    <tr key={account.providerUserId}>
                      <td>
                        <input
                          type="checkbox"
                          aria-label={`Import ${account.username}`}
                          disabled={!!account.identityId}
                          checked={!account.identityId && !!selected[account.providerUserId]}
                          onChange={(event) => setSelected((current) => ({ ...current, [account.providerUserId]: event.target.checked }))}
                        />
                      </td>
                      <td>
                        <strong>{account.username}</strong>
                        {account.linkedUsername && <div className="small dim">{account.identityId ? "Already linked to" : "Mapped to"} {account.linkedUsername}</div>}
                      </td>
                      <td>
                        <select
                          className="select"
                          style={{ height: 26 }}
                          aria-label={`Link ${account.username} to`}
                          disabled={!!account.identityId || !selected[account.providerUserId]}
                          value={links[account.providerUserId] ?? ""}
                          onChange={(event) => setLinks((current) => ({ ...current, [account.providerUserId]: event.target.value }))}
                        >
                          <option value="">Create a new Whydah member</option>
                          <option value={currentUserId}>Link as my account ({currentUsername})</option>
                          {members.filter((member) => member.id !== currentUserId).map((member) => <option key={member.id} value={member.id}>{member.username}</option>)}
                        </select>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </div>
          )}
        </div>
      )}
    </Modal>
  );
}
