import { useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { IconPlus, IconRefresh, IconTrash } from "../components/icons.js";
import { Badge, ConfirmDialog, Loading, Modal, PageHead, Panel, useToast } from "../components/ui.js";

interface ServerSettings {
  enabled: boolean;
  revision: number;
}
interface ServerUser {
  id: string;
  userId: string;
  username: string;
  enabled: boolean;
  passwordGenerated: boolean;
  scrobblingEnabled: boolean;
  adminRole: boolean;
  settingsRole: boolean;
  downloadRole: boolean;
  uploadRole: boolean;
  playlistRole: boolean;
  coverArtRole: boolean;
  shareRole: boolean;
  streamQuality: string;
  downloadProfile: string;
  accountUsername: string | null;
  accountRole: string | null;
  lastUsedAt: number;
}
interface WhydahUser {
  id: string;
  username: string;
  role: string;
  disabled?: boolean;
}

const ROLE_FIELDS: Array<{ key: keyof ServerUser; label: string }> = [
  { key: "adminRole", label: "Admin" },
  { key: "settingsRole", label: "Settings" },
  { key: "downloadRole", label: "Download" },
  { key: "playlistRole", label: "Playlist" },
  { key: "coverArtRole", label: "Cover art" },
  { key: "uploadRole", label: "Upload" },
  { key: "shareRole", label: "Share" },
];

export function MusicServerPage() {
  const toast = useToast();
  const [createdPassword, setCreatedPassword] = useState<{ username: string; password: string } | null>(null);
  const [editUser, setEditUser] = useState<ServerUser | null>(null);
  const [addOpen, setAddOpen] = useState(false);
  const [deleteUser, setDeleteUser] = useState<ServerUser | null>(null);
  const [deleteToken, setDeleteToken] = useState(false);
  const server = useApi<{ settings: ServerSettings; tokenConfigured: boolean; tokenHint: string | null }>(["music", "server"], "/music/server");
  const users = useApi<{ users: ServerUser[]; tokenConfigured: boolean; tokenHint: string | null }>(["music", "server-users"], "/music/server/users");

  const toggleEnabled = useMutate(
    ({ enabled, revision }: { enabled: boolean; revision: number }) => api("/music/server", { method: "PUT", body: { enabled, revision } }),
    { invalidate: [["music", "server"]], onSuccess: () => toast("ok", "Music server settings saved"), onError: (e) => { toast("error", e.message); void server.refetch(); } },
  );
  const updateUser = useMutate(
    ({ id, patch }: { id: string; patch: Record<string, unknown> }) => api(`/music/server/users/${id}`, { method: "PUT", body: patch }),
    { invalidate: [["music", "server-users"]], onSuccess: () => { toast("ok", "Account updated"); setEditUser(null); }, onError: (e) => toast("error", e.message) },
  );
  const removeUser = useMutate(
    (id: string) => api(`/music/server/users/${id}`, { method: "DELETE" }),
    { invalidate: [["music", "server-users"]], onSuccess: () => toast("ok", "Account removed"), onError: (e) => toast("error", e.message) },
  );
  const resetPassword = useMutate(
    (id: string) => api<{ password: string; user: ServerUser }>(`/music/server/users/${id}/password`, { method: "POST", body: {} }),
    {
      invalidate: [["music", "server-users"]],
      onSuccess: (result) => setCreatedPassword({ username: result.user.username, password: result.password }),
      onError: (e) => toast("error", e.message),
    },
  );
  const createToken = useMutate(
    () => api<{ token: string; hint: string }>("/music/server/token", { method: "POST", body: {} }),
    {
      invalidate: [["music", "server"], ["music", "server-users"]],
      onSuccess: (result) => { setCreatedPassword({ username: "shared token", password: result.token }); toast("ok", "Shared token generated"); },
      onError: (e) => toast("error", e.message),
    },
  );
  const deleteTokenMut = useMutate(
    () => api("/music/server/token", { method: "DELETE" }),
    { invalidate: [["music", "server"], ["music", "server-users"]], onSuccess: () => toast("ok", "Shared token removed"), onError: (e) => toast("error", e.message) },
  );

  const settings = server.data?.settings;
  const tokenConfigured = users.data?.tokenConfigured ?? server.data?.tokenConfigured;
  const tokenHint = users.data?.tokenHint ?? server.data?.tokenHint;

  return (
    <>
      <PageHead
        title="Music server"
        sub="Subsonic-compatible API on the same host — clients connect to /rest"
        actions={<button className="btn" onClick={() => { void server.refetch(); void users.refetch(); }}><IconRefresh size={14} /> Refresh</button>}
      />
      <div className="col" style={{ gap: 16 }}>
        <Panel title="Endpoint">
          {server.isLoading || !settings ? <Loading rows={1} /> : (
            <div className="col" style={{ gap: 10 }}>
              <div className="row" style={{ gap: 10, alignItems: "center", flexWrap: "wrap" }}>
                <label className="row" style={{ gap: 8 }}>
                  <input type="checkbox" checked={settings.enabled} onChange={(e) => toggleEnabled.mutate({ enabled: e.target.checked, revision: settings.revision })} />
                  Enable the Subsonic endpoint
                </label>
                <Badge tone={settings.enabled ? "ok" : undefined}>{settings.enabled ? "Enabled" : "Disabled"}</Badge>
              </div>
              <div className="small muted">
                Clients use the existing Whydah host and port with <span className="mono">/rest/*</span> (for example <span className="mono">{typeof window !== "undefined" ? `${window.location.origin}/rest/ping.view` : "/rest/ping.view"}</span>). No additional port is opened.
              </div>
              <div className="small muted">Supported: ping, license, folders, indexes, artists, artist, album, album lists, music directory, song, search 1/2/3, random/top songs, scan status, user, cover art, stream/download, stars, ratings, scrobbles, now playing, playlists and play queues. Shared token is the legacy credential; named accounts are preferred.</div>
            </div>
          )}
        </Panel>

        <Panel title={`Accounts (${users.data?.users.length ?? 0})`} actions={
          <button className="btn sm primary" onClick={() => setAddOpen(true)}><IconPlus size={13} /> Add account</button>
        }>
          {users.isLoading ? <Loading rows={2} /> : (users.data?.users ?? []).length === 0 ? (
            <div className="empty small">No music server accounts yet. Add a Whydah user to let a Subsonic client sign in.</div>
          ) : (
            <table className="table">
              <thead><tr><th>Username</th><th>Whydah account</th><th>Roles</th><th>Quality</th><th>Last used</th><th></th></tr></thead>
              <tbody>
                {users.data!.users.map((entry) => (
                  <tr key={entry.id}>
                    <td>{entry.username} {!entry.enabled && <Badge tone="warn">Disabled</Badge>}</td>
                    <td className="small muted">{entry.accountUsername ?? "—"}{entry.accountRole ? ` (${entry.accountRole})` : ""}</td>
                    <td className="small">{ROLE_FIELDS.filter((field) => entry[field.key]).map((field) => field.label).join(", ") || "—"}</td>
                    <td className="small">{entry.streamQuality || "global"}</td>
                    <td className="small muted">{entry.lastUsedAt ? new Date(entry.lastUsedAt).toLocaleString() : "Never"}</td>
                    <td>
                      <div className="row" style={{ gap: 4 }}>
                        <button className="btn sm" onClick={() => setEditUser(entry)}>Edit</button>
                        <button className="btn sm" onClick={() => resetPassword.mutate(entry.id)}>Reset password</button>
                        <button className="btn ghost sm" onClick={() => setDeleteUser(entry)} title="Remove"><IconTrash size={13} /></button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </Panel>

        <Panel title="Shared legacy token" actions={
          tokenConfigured ? (
            <div className="row" style={{ gap: 8 }}>
              <Badge tone="warn">Configured {tokenHint}</Badge>
              <button className="btn sm" onClick={() => createToken.mutate(undefined)}>Regenerate</button>
              <button className="btn sm danger" onClick={() => setDeleteToken(true)}>Remove</button>
            </div>
          ) : (
            <button className="btn sm" onClick={() => createToken.mutate(undefined)}>Generate token</button>
          )
        }>
          <div className="small muted">
            The shared token is a single server-wide credential for older clients: any username, with the 20-character token as the password. It has no private per-user namespace, so stars, ratings, playlists, scrobbles and queues cannot be saved with it. Prefer named accounts.
          </div>
        </Panel>
      </div>

      {addOpen && <AddAccountModal onClose={() => setAddOpen(false)} onCreated={(result) => { setAddOpen(false); if (result.password) setCreatedPassword({ username: result.user.username, password: result.password }); }} />}
      {editUser && <EditAccountModal user={editUser} onClose={() => setEditUser(null)} onSave={(patch) => updateUser.mutate({ id: editUser.id, patch })} saving={updateUser.isPending} />}
      {createdPassword && (
        <Modal title="Save this credential now" onClose={() => setCreatedPassword(null)}>
          <div className="col" style={{ gap: 10 }}>
            <div className="small">This password is shown once and is stored encrypted; it will not be displayed again.</div>
            <div className="panel" style={{ padding: 12, background: "var(--surface-2)" }}>
              <div className="small muted">Username</div>
              <div className="mono">{createdPassword.username}</div>
              <div className="small muted" style={{ marginTop: 6 }}>Password</div>
              <div className="mono" style={{ wordBreak: "break-all" }}>{createdPassword.password}</div>
            </div>
            <div className="row" style={{ justifyContent: "flex-end" }}>
              <button className="btn primary" onClick={() => setCreatedPassword(null)}>Done</button>
            </div>
          </div>
        </Modal>
      )}
      {deleteUser && (
        <ConfirmDialog
          title="Remove music server account?"
          message={`Remove Subsonic access for "${deleteUser.username}"? Its stars, playlists, queue and play history are deleted. The Whydah account is kept.`}
          confirmLabel="Remove"
          onCancel={() => setDeleteUser(null)}
          onConfirm={() => { const id = deleteUser.id; setDeleteUser(null); removeUser.mutate(id); }}
        />
      )}
      {deleteToken && (
        <ConfirmDialog
          title="Remove shared token?"
          message="Legacy clients using the shared token will stop working immediately."
          confirmLabel="Remove"
          onCancel={() => setDeleteToken(false)}
          onConfirm={() => { setDeleteToken(false); deleteTokenMut.mutate(undefined); }}
        />
      )}
    </>
  );
}

function AddAccountModal({ onClose, onCreated }: { onClose: () => void; onCreated: (result: { user: ServerUser; password?: string }) => void }) {
  const toast = useToast();
  const accounts = useApi<{ users: WhydahUser[] }>(["users"], "/users");
  const [userId, setUserId] = useState("");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const create = useMutate(
    (body: Record<string, unknown>) => api<{ user: ServerUser; password?: string }>("/music/server/users", { method: "POST", body }),
    {
      invalidate: [["music", "server-users"]],
      onSuccess: (result) => { toast("ok", "Music server account created"); onCreated(result); },
      onError: (e) => toast("error", e.message),
    },
  );
  const available = (accounts.data?.users ?? []).filter((entry) => !entry.disabled);
  return (
    <Modal title="Add music server account" onClose={onClose}>
      <div className="col" style={{ gap: 10 }}>
        <div className="field">
          <label>Whydah account</label>
          <select
            className="select"
            value={userId}
            onChange={(e) => {
              setUserId(e.target.value);
              const chosen = available.find((entry) => entry.id === e.target.value);
              if (chosen && !username) setUsername(chosen.username);
            }}
          >
            <option value="">Choose an account…</option>
            {available.map((entry) => <option key={entry.id} value={entry.id}>{entry.username} ({entry.role})</option>)}
          </select>
        </div>
        <div className="field"><label>Subsonic username</label><input className="input" value={username} onChange={(e) => setUsername(e.target.value)} /></div>
        <div className="field">
          <label>Password (leave empty to generate)</label>
          <input className="input" type="password" value={password} onChange={(e) => setPassword(e.target.value)} placeholder="Generated when empty" />
        </div>
        <div className="row" style={{ justifyContent: "flex-end", gap: 8 }}>
          <button className="btn" onClick={onClose}>Cancel</button>
          <button className="btn primary" disabled={!userId || !username.trim() || create.isPending} onClick={() => create.mutate({ userId, username: username.trim(), ...(password.trim() ? { password: password.trim() } : {}) })}>Create</button>
        </div>
      </div>
    </Modal>
  );
}

function EditAccountModal({ user, onClose, onSave, saving }: { user: ServerUser; onClose: () => void; onSave: (patch: Record<string, unknown>) => void; saving: boolean }) {
  const [form, setForm] = useState<Record<string, unknown>>({
    username: user.username,
    enabled: user.enabled,
    scrobblingEnabled: user.scrobblingEnabled,
    adminRole: user.adminRole,
    settingsRole: user.settingsRole,
    downloadRole: user.downloadRole,
    uploadRole: user.uploadRole,
    playlistRole: user.playlistRole,
    coverArtRole: user.coverArtRole,
    shareRole: user.shareRole,
    streamQuality: user.streamQuality,
    downloadProfile: user.downloadProfile,
  });
  return (
    <Modal title={`Edit ${user.username}`} onClose={onClose}>
      <div className="col" style={{ gap: 10 }}>
        <div className="field"><label>Subsonic username</label><input className="input" value={String(form.username ?? "")} onChange={(e) => setForm({ ...form, username: e.target.value })} /></div>
        <div className="row" style={{ gap: 12, flexWrap: "wrap" }}>
          <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={!!form.enabled} onChange={(e) => setForm({ ...form, enabled: e.target.checked })} /> Enabled</label>
          <label className="row" style={{ gap: 6 }}><input type="checkbox" checked={!!form.scrobblingEnabled} onChange={(e) => setForm({ ...form, scrobblingEnabled: e.target.checked })} /> Scrobbling</label>
        </div>
        <div className="row" style={{ gap: 12, flexWrap: "wrap" }}>
          {ROLE_FIELDS.map((field) => (
            <label key={field.key} className="row" style={{ gap: 6 }}>
              <input type="checkbox" checked={!!form[field.key]} onChange={(e) => setForm({ ...form, [field.key]: e.target.checked })} /> {field.label}
            </label>
          ))}
        </div>
        <div className="form-row">
          <div className="field">
            <label>Stream quality override</label>
            <select className="select" value={String(form.streamQuality ?? "")} onChange={(e) => setForm({ ...form, streamQuality: e.target.value })}>
              <option value="">Follow global setting</option>
              <option value="auto">Auto</option>
              <option value="data-saver">Data saver</option>
              <option value="balanced">Balanced</option>
              <option value="high">High</option>
              <option value="premium">Premium</option>
              <option value="original">Original</option>
            </select>
          </div>
          <div className="field">
            <label>Download profile override</label>
            <input className="input" value={String(form.downloadProfile ?? "")} onChange={(e) => setForm({ ...form, downloadProfile: e.target.value })} placeholder="Global default" />
          </div>
        </div>
        <div className="row" style={{ justifyContent: "flex-end", gap: 8 }}>
          <button className="btn" onClick={onClose}>Cancel</button>
          <button className="btn primary" disabled={saving} onClick={() => onSave(form)}>Save</button>
        </div>
      </div>
    </Modal>
  );
}
