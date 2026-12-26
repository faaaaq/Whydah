import { useState } from "react";
import { api, useMutate } from "../api.js";
import { navigate } from "../App.js";
import { MediaAccountsPanel } from "../components/MediaAccountsPanel.js";
import { MediaUserImportModal } from "../components/MediaUserImportModal.js";
import { IconPlus } from "../components/icons.js";
import { Badge, Empty, Loading, Modal, PageHead, Panel, Tabs, TimeAgo, useToast } from "../components/ui.js";
import { useModuleEnabled } from "../modules.js";
import { PEOPLE_VIEWS, peoplePath, type PeopleView } from "../navigation.js";
import { type Member, POLICY_FLAGS, POLICY_HELP, POLICY_LABEL, POLICY_ORDER, type RequestPolicy, policyOf, usePeopleData } from "../people.js";

const VIEW_HEADING: Record<PeopleView, { title: string; sub: string }> = {
  members: { title: "Members", sub: "Who can sign in to Whydah, what each of them can do, and how they get started." },
  accounts: { title: "Media accounts", sub: "Link each person's Plex, Emby and Jellyfin accounts to a member, so watch history follows them across servers." },
  rules: { title: "Request rules", sub: "What happens when each member asks for something." },
};

export function PeoplePage({ view, user }: { view: PeopleView; user: { id: string; username: string; role: string } }) {
  const heading = VIEW_HEADING[view];
  return (
    <>
      <PageHead title={heading.title} sub={heading.sub} />
      {/* The masthead's People row carries these tabs wherever it is shown. */}
      <div className="page-tabs">
        <Tabs tabs={PEOPLE_VIEWS} value={view} onChange={(next) => navigate(peoplePath(next))} />
      </div>
      {view === "members" && <MembersView user={user} />}
      {view === "accounts" && <MediaAccountsPanel currentUser={user} />}
      {view === "rules" && <RequestRulesView />}
    </>
  );
}

// ── Members ────────────────────────────────────────────────────────────────

function MembersView({ user }: { user: { id: string; username: string } }) {
  const toast = useToast();
  const requestsEnabled = useModuleEnabled("requests");
  const { members, connections, identities, refresh } = usePeopleData();
  const [adding, setAdding] = useState(false);
  const [form, setForm] = useState({ username: "", password: "", role: "user" });
  const [apiKey, setApiKey] = useState<string | null>(null);
  const [inviteLink, setInviteLink] = useState<{ username: string; path: string; expiresAt: number } | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const report = (err: Error) => toast("error", err.message);
  const create = useMutate(() => api("/users", { method: "POST", body: form }), {
    invalidate: [["users"]],
    onSuccess: () => { toast("ok", "Member added"); setAdding(false); setForm({ username: "", password: "", role: "user" }); },
    onError: report,
  });
  const patch = useMutate(
    (vars: { id: string; body: Record<string, unknown> }) => api(`/users/${vars.id}`, { method: "PATCH", body: vars.body }),
    { invalidate: [["users"]], onError: report },
  );
  const del = useMutate((id: string) => api(`/users/${id}`, { method: "DELETE" }), {
    invalidate: [["users"], ["media-identities"]],
    onSuccess: () => toast("ok", "Member removed"),
    onError: report,
  });
  const newKey = useMutate(() => api<{ key: string }>("/auth/apikey", { method: "POST" }), {
    onSuccess: (result) => setApiKey(result.key),
    onError: report,
  });
  const invite = useMutate(
    (target: Member) => api<{ path: string; expiresAt: number }>(`/users/${target.id}/invite`, { method: "POST", body: {} }),
    { onError: report },
  );
  const sendInvite = async (target: Member) => {
    try {
      setInviteLink({ username: target.username, ...(await invite.mutateAsync(target)) });
    } catch {
      /* the mutation already showed the error */
    }
  };

  const rows = members.data ?? [];
  const serverCount = connections.data?.length ?? 0;

  return (
    <>
      <Panel
        title="Members"
        flush
        actions={
          <div className="row" style={{ gap: 6 }}>
            <button className="btn sm" onClick={() => setImportOpen(true)} disabled={serverCount === 0} title={serverCount === 0 ? "Connect a media server first" : undefined}>
              Import from media server
            </button>
            <button className="btn sm primary" onClick={() => setAdding(true)}><IconPlus size={12} /> Add member</button>
          </div>
        }
      >
        {members.isLoading ? <Loading rows={3} /> : rows.length === 0 ? (
          <Empty title="No members" action={<button className="btn primary" onClick={() => setAdding(true)}>Add a member</button>}>Add the people who use this Whydah.</Empty>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead><tr><th>Member</th><th>Role</th><th>Access</th><th>Media accounts</th><th>Last sign-in</th><th>API key</th><th></th></tr></thead>
              <tbody>{rows.map((member) => {
                const linked = (identities.data?.identities ?? []).filter((identity) => identity.user_id === member.id);
                return (
                  <tr key={member.id}>
                    <td style={{ fontWeight: 500 }}>
                      <span className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                        {member.username}
                        {member.id === user.id && <Badge tone="accent">you</Badge>}
                        {member.disabled && <Badge tone={member.invitePending ? "warn" : undefined}>{member.invitePending ? "Invited" : "Inactive"}</Badge>}
                      </span>
                    </td>
                    <td>
                      <select
                        className="select"
                        style={{ height: 28, width: 120 }}
                        aria-label={`Role for ${member.username}`}
                        value={member.role}
                        onChange={(event) => patch.mutate({ id: member.id, body: { role: event.target.value } })}
                        disabled={member.id === user.id}
                      >
                        <option value="admin">admin</option>
                        <option value="user">user</option>
                        <option value="readonly">read-only</option>
                      </select>
                    </td>
                    <td>
                      <select
                        className="select"
                        style={{ height: 28, width: 170 }}
                        aria-label={`Access for ${member.username}`}
                        value={member.accessScope ?? "limited"}
                        onChange={(event) => patch.mutate({ id: member.id, body: { accessScope: event.target.value } })}
                        disabled={member.role === "admin"}
                      >
                        <option value="full">Full access</option>
                        <option value="limited">View libraries</option>
                        {requestsEnabled && <option value="requests">Requests + Discover</option>}
                      </select>
                    </td>
                    <td>
                      <button
                        className={`btn sm ${linked.length ? "" : "ghost"}`}
                        title="Link this member's Plex, Emby or Jellyfin accounts"
                        onClick={() => navigate(`/people/accounts?user=${encodeURIComponent(member.id)}`)}
                      >
                        {linked.length ? `${linked.length} linked` : "Link accounts"}
                      </button>
                      {linked.map((identity) => (
                        <div key={identity.id} className="small dim truncate" style={{ maxWidth: 240 }}>{identity.connection_name ?? identity.provider} · {identity.username}</div>
                      ))}
                    </td>
                    <td className="small dim"><TimeAgo ts={member.lastLoginAt} /></td>
                    <td className="small">{member.apiKeyPrefix ? <span className="mono">{member.apiKeyPrefix}…</span> : <span className="dim">none</span>}</td>
                    <td className="right">
                      <div className="row" style={{ justifyContent: "flex-end", gap: 4, flexWrap: "wrap" }}>
                        {member.id === user.id && <button className="btn sm" onClick={() => newKey.mutate(undefined)}>Generate API key</button>}
                        {member.disabled && (
                          <button className="btn sm ghost" onClick={() => void sendInvite(member)} disabled={invite.isPending}>
                            {member.invitePending ? "New setup link" : "Setup link"}
                          </button>
                        )}
                        {member.id !== user.id && <button className="btn sm ghost" onClick={() => del.mutate(member.id)}>Delete</button>}
                      </div>
                    </td>
                  </tr>
                );
              })}</tbody>
            </table>
          </div>
        )}
      </Panel>
      {apiKey && (
        <Modal title="API key" onClose={() => setApiKey(null)} footer={<button className="btn primary" onClick={() => setApiKey(null)}>Done</button>}>
          <p className="small muted" style={{ marginBottom: 8 }}>Copy this key now — it will not be shown again.</p>
          <pre className="mono" style={{ background: "var(--surface-1)", padding: 12, borderRadius: 6, overflow: "auto" }}>{apiKey}</pre>
        </Modal>
      )}
      {adding && (
        <Modal
          title="Add member"
          onClose={() => setAdding(false)}
          footer={<><button className="btn" onClick={() => setAdding(false)}>Cancel</button><button className="btn primary" disabled={!form.username || form.password.length < 8 || create.isPending} onClick={() => create.mutate(undefined)}>Create</button></>}
        >
          <div className="field"><label>Username</label><input className="input" autoComplete="off" value={form.username} onChange={(event) => setForm({ ...form, username: event.target.value })} /></div>
          <div className="field"><label>Password</label><input className="input" type="password" autoComplete="new-password" value={form.password} onChange={(event) => setForm({ ...form, password: event.target.value })} /><span className="hint">At least 8 characters. Share it privately.</span></div>
          <div className="field"><label>Role</label><select className="select" value={form.role} onChange={(event) => setForm({ ...form, role: event.target.value })}><option value="user">user</option><option value="readonly">read-only</option><option value="admin">admin</option></select></div>
        </Modal>
      )}
      {inviteLink && (
        <Modal
          title={`Setup link — ${inviteLink.username}`}
          onClose={() => setInviteLink(null)}
          footer={
            <>
              <button className="btn" onClick={() => setInviteLink(null)}>Done</button>
              <button
                className="btn primary"
                onClick={() => {
                  void navigator.clipboard.writeText(`${window.location.origin}${inviteLink.path}`).then(
                    () => toast("ok", "Link copied"),
                    () => toast("error", "Could not copy the link"),
                  );
                }}
              >
                Copy link
              </button>
            </>
          }
        >
          <p className="small muted" style={{ marginBottom: 10 }}>
            Send this single-use link to {inviteLink.username}. They choose their own username and password; the link expires{" "}
            {new Date(inviteLink.expiresAt).toLocaleString()}.
          </p>
          <input className="input mono" readOnly value={`${window.location.origin}${inviteLink.path}`} onFocus={(event) => event.target.select()} />
          <p className="hint" style={{ marginTop: 8 }}>Generating a new link retires any earlier unused link for this member.</p>
        </Modal>
      )}
      {importOpen && (
        <MediaUserImportModal
          connections={connections.data ?? []}
          members={rows}
          currentUserId={user.id}
          currentUsername={user.username}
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

// ── Request rules ──────────────────────────────────────────────────────────

function RequestRulesView() {
  const { members } = usePeopleData();
  const toast = useToast();
  const patch = useMutate(
    (vars: { id: string; body: Record<string, unknown> }) => api(`/users/${vars.id}`, { method: "PATCH", body: vars.body }),
    { invalidate: [["users"]], onError: (err) => toast("error", err.message) },
  );
  const rows = members.data ?? [];
  return (
    <div className="col" style={{ gap: 16 }}>
      <Panel title="Rule per member" flush actions={<button className="btn sm" onClick={() => navigate("/requests")}>Open request queue</button>}>
        {members.isLoading ? <Loading rows={3} /> : rows.length === 0 ? (
          <Empty title="No members yet" action={<button className="btn" onClick={() => navigate("/people")}>Add a member</button>}>Request rules are chosen per member.</Empty>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead><tr><th>Member</th><th>Can request</th><th>When they request</th></tr></thead>
              <tbody>{rows.map((member) => {
                const canRequest = member.role !== "readonly";
                return (
                  <tr key={member.id}>
                    <td>
                      <span className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                        <span style={{ fontWeight: 500 }}>{member.username}</span>
                        {member.role === "admin" && <Badge tone="accent">admin</Badge>}
                        {member.disabled && <Badge tone={member.invitePending ? "warn" : undefined}>{member.invitePending ? "Invited" : "Inactive"}</Badge>}
                      </span>
                    </td>
                    <td className="small">{canRequest ? "Yes" : <span className="dim">View only</span>}</td>
                    <td>
                      <select
                        className="select"
                        style={{ height: 28, width: 210 }}
                        aria-label={`Request rule for ${member.username}`}
                        value={policyOf(member)}
                        disabled={!canRequest}
                        onChange={(event) => patch.mutate({ id: member.id, body: POLICY_FLAGS[event.target.value as RequestPolicy] })}
                      >
                        {POLICY_ORDER.map((policy) => <option key={policy} value={policy}>{POLICY_LABEL[policy]}</option>)}
                      </select>
                    </td>
                  </tr>
                );
              })}</tbody>
            </table>
          </div>
        )}
      </Panel>
      <Panel title="What each rule does">
        <dl className="rule-list">
          {POLICY_ORDER.map((policy) => (
            <div key={policy} className="rule-list-row">
              <dt>{POLICY_LABEL[policy]}</dt>
              <dd>{POLICY_HELP[policy]}</dd>
            </div>
          ))}
        </dl>
        <p className="hint" style={{ marginTop: 12 }}>
          Read-only members can see requests but not submit them. Whether a title deletes itself after it is watched is decided per request, not by
          these rules.
        </p>
      </Panel>
    </div>
  );
}
