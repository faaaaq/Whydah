import { useState } from "react";
import { api, useApi, useMutate, type JobRow } from "../api.js";
import { navigate } from "../App.js";
import { useModuleEnabled } from "../modules.js";
import { Badge, ConfirmDialog, Empty, Loading, Modal, Panel, TimeAgo, useToast } from "./ui.js";
import { IconPlus } from "./icons.js";

export interface MediaServerRow {
  id: string;
  provider: string;
  name: string;
  url: string;
  resolveIp: string | null;
  enabled: boolean;
  shareWatched: boolean;
  lastSyncAt: number | null;
  hasToken: boolean;
  userMap: Record<string, string>;
}

const PROVIDER_LABEL: Record<string, string> = { plex: "Plex", emby: "Emby", jellyfin: "Jellyfin" };

/** Jobs store payload and result as JSON text; PostgreSQL may hand back objects. */
function parseField<T>(value: unknown): T | null {
  if (value == null) return null;
  if (typeof value !== "string") return value as T;
  try {
    return JSON.parse(value) as T;
  } catch {
    return null;
  }
}

const jobTime = (job: JobRow) => job.finished_at ?? job.started_at ?? job.run_at;

/** The most recent job of `type`, optionally restricted to one connection. */
export function latestJob(jobs: JobRow[], type: string, connectionId?: string): JobRow | undefined {
  return jobs
    .filter((job) => job.type === type && (!connectionId || parseField<{ id?: string }>(job.payload)?.id === connectionId))
    .sort((a, b) => jobTime(b) - jobTime(a))[0];
}

const EMPTY_FORM = { provider: "jellyfin", name: "", url: "", resolveIp: "", token: "" };

function ConnectServerModal({ onClose }: { onClose: () => void }) {
  const toast = useToast();
  const [form, setForm] = useState(EMPTY_FORM);
  const save = useMutate(() => api("/config/media-servers", { method: "POST", body: form }), {
    invalidate: [["media-servers"]],
    onSuccess: () => {
      onClose();
      toast("ok", "Media server connected");
    },
    onError: (e) => toast("error", e.message),
  });
  return (
    <Modal
      title="Connect media server"
      onClose={onClose}
      footer={
        <>
          <button className="btn" onClick={onClose}>Cancel</button>
          <button className="btn primary" disabled={!form.name || !form.url || !form.token || save.isPending} onClick={() => save.mutate(undefined)}>
            {save.isPending ? "Connecting…" : "Save"}
          </button>
        </>
      }
    >
      <div className="form-row">
        <div className="field">
          <label>Type</label>
          <select className="select" value={form.provider} onChange={(e) => setForm({ ...form, provider: e.target.value })}>
            <option value="jellyfin">Jellyfin</option>
            <option value="emby">Emby</option>
            <option value="plex">Plex</option>
          </select>
        </div>
        <div className="field"><label>Name</label><input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></div>
      </div>
      <div className="form-row">
        <div className="field"><label>URL</label><input className="input" placeholder="https://emby.example.com" value={form.url} onChange={(e) => setForm({ ...form, url: e.target.value })} /></div>
        <div className="field">
          <label>Resolve to IP (optional)</label>
          <input className="input" placeholder="192.168.1.10" value={form.resolveIp} onChange={(e) => setForm({ ...form, resolveIp: e.target.value })} />
          <span className="hint">Use when the domain resolves differently inside the container. Host/SNI are preserved.</span>
        </div>
      </div>
      <div className="field">
        <label>API token</label>
        <input className="input" type="password" autoComplete="off" value={form.token} onChange={(e) => setForm({ ...form, token: e.target.value })} />
        <span className="hint">Jellyfin/Emby API key, or a Plex token with library access.</span>
      </div>
    </Modal>
  );
}

/**
 * Connected Plex, Emby and Jellyfin servers.
 * - `manage` (Watching → Servers): watched-state sync, imports, account links.
 * - `connect` (Settings → Media servers): the connection form only.
 */
export function MediaServersPanel({ mode }: { mode: "manage" | "connect" }) {
  const toast = useToast();
  const playbackEnabled = useModuleEnabled("playback");
  const servers = useApi<MediaServerRow[]>(["media-servers"], "/config/media-servers");
  const [adding, setAdding] = useState(false);
  const [removing, setRemoving] = useState<MediaServerRow | null>(null);
  const pull = useMutate((id: string) => api(`/config/media-servers/${id}/sync`, { method: "POST" }), {
    onSuccess: () => toast("ok", "Watch-history import queued — see Jobs"),
    onError: (e) => toast("error", e.message),
  });
  const remove = useMutate((id: string) => api(`/config/media-servers/${id}`, { method: "DELETE" }), {
    invalidate: [["media-servers"], ["media-identities"]],
    onSuccess: () => {
      setRemoving(null);
      toast("ok", "Media server removed");
    },
    onError: (e) => toast("error", e.message),
  });
  const toggleShare = useMutate(
    ({ id, shareWatched }: { id: string; shareWatched: boolean }) => api(`/config/media-servers/${id}`, { method: "PATCH", body: { shareWatched } }),
    { invalidate: [["media-servers"]], onError: (e) => toast("error", e.message) },
  );
  const syncWatched = useMutate(() => api("/config/media-servers/watched-sync", { method: "POST" }), {
    onSuccess: () => toast("ok", "Watched-state sync queued — see Jobs"),
    onError: (e) => toast("error", e.message),
  });
  // Scheduled imports and syncs run without a per-server payload, so job
  // history can report the latest run overall, while each row keeps its own
  // last-import time from the connection.
  const completed = useApi<{ jobs: JobRow[] }>(["jobs", "completed", "watching"], mode === "manage" ? "/system/jobs?status=completed&limit=300" : null, { refetchInterval: 60_000 });
  const failed = useApi<{ jobs: JobRow[] }>(["jobs", "failed", "watching"], mode === "manage" ? "/system/jobs?status=failed&limit=100" : null, { refetchInterval: 60_000 });
  const runs = [...(completed.data?.jobs ?? []), ...(failed.data?.jobs ?? [])];
  const lastImport = latestJob(runs, "watch.sync");
  const lastStateSync = latestJob(runs, "watch.state_sync");

  const list = servers.data ?? [];
  const connectButton = <button className="btn sm primary" onClick={() => setAdding(true)}><IconPlus size={12} /> Connect server</button>;

  if (mode === "connect") {
    return (
      <>
        <Panel title="Media servers" flush actions={connectButton}>
          <p className="hint" style={{ margin: "12px 16px 0" }}>
            Connect Plex, Emby or Jellyfin with a URL and an API key or token.
            {playbackEnabled
              ? <> Watch history, watched-state sync and linking your server accounts live under{" "}
                  <button className="btn sm ghost inline-link" onClick={() => navigate("/watching/servers")}>Watching → Servers</button>.</>
              : null}
          </p>
          {servers.isLoading ? <Loading rows={2} /> : list.length === 0 ? (
            <Empty title="No media servers" action={<button className="btn" onClick={() => setAdding(true)}>Connect a server</button>}>
              Connect Plex, Emby or Jellyfin to pull watch history into Whydah.
            </Empty>
          ) : (
            <div className="table-wrap">
              <table className="table">
                <thead><tr><th>Name</th><th>Type</th><th>URL</th><th></th></tr></thead>
                <tbody>{list.map((server) => (
                  <tr key={server.id}>
                    <td style={{ fontWeight: 500 }}>{server.name}</td>
                    <td><Badge>{PROVIDER_LABEL[server.provider] ?? server.provider}</Badge></td>
                    <td className="mono small">{server.url}</td>
                    <td className="right"><button className="btn sm ghost" onClick={() => setRemoving(server)}>Delete</button></td>
                  </tr>
                ))}</tbody>
              </table>
            </div>
          )}
        </Panel>
        {adding && <ConnectServerModal onClose={() => setAdding(false)} />}
        {removing && (
          <ConfirmDialog
            title={`Remove ${removing.name}?`}
            message="Whydah forgets the saved token for this server and stops pulling its watch history. The server itself keeps its library and playback state."
            confirmLabel="Remove server"
            danger
            onCancel={() => setRemoving(null)}
            onConfirm={() => remove.mutate(removing.id)}
          />
        )}
      </>
    );
  }

  return (
    <>
      <div className="col" style={{ gap: 16 }}>
      <Panel
        title="Servers"
        flush
        actions={
          <div className="row" style={{ gap: 6 }}>
            {playbackEnabled && (
              <button className="btn sm" onClick={() => syncWatched.mutate(undefined)} disabled={syncWatched.isPending} title="Copy completed plays from sharing servers to the others">
                Sync watched state now
              </button>
            )}
            {connectButton}
          </div>
        }
      >
        {servers.isLoading ? <Loading rows={2} /> : list.length === 0 ? (
          <Empty title="No servers connected" action={<button className="btn primary" onClick={() => setAdding(true)}>Connect a server</button>}>
            Connect Plex, Emby or Jellyfin to pull watch history, see who watched what, and keep watched state in step across servers.
          </Empty>
        ) : (
          <div className="table-wrap">
            <table className="table">
              <thead>
                <tr>
                  <th>Server</th>
                  <th>Sync watched state</th>
                  <th>Last import</th>
                  <th className="right">Actions</th>
                </tr>
              </thead>
              <tbody>{list.map((server) => (
                <tr key={server.id}>
                  <td>
                    <div style={{ fontWeight: 500 }}>
                      <span className="row" style={{ gap: 8, flexWrap: "wrap" }}>
                        {server.name}
                        <Badge>{PROVIDER_LABEL[server.provider] ?? server.provider}</Badge>
                        {!server.enabled && <Badge tone="warn">Paused</Badge>}
                      </span>
                    </div>
                    <div className="small dim mono truncate" style={{ maxWidth: 360 }} title={server.url}>{server.url}</div>
                  </td>
                  <td>
                    <select
                      className="select"
                      style={{ width: 190 }}
                      aria-label={`Sync watched state for ${server.name}`}
                      value={server.shareWatched ? "share" : "off"}
                      onChange={(e) => toggleShare.mutate({ id: server.id, shareWatched: e.target.value === "share" })}
                    >
                      <option value="off">Off</option>
                      <option value="share">Share to other servers</option>
                    </select>
                  </td>
                  <td className="small dim"><TimeAgo ts={server.lastSyncAt} /></td>
                  <td className="right">
                    <div className="row" style={{ justifyContent: "flex-end", gap: 6, flexWrap: "wrap" }}>
                      <button className="btn sm" onClick={() => pull.mutate(server.id)} disabled={pull.isPending} title="Pull the latest watch history from this server">Pull history</button>
                      <button className="btn sm" onClick={() => navigate(`/people/accounts?server=${encodeURIComponent(server.id)}`)} title="Link this server's accounts to Whydah members">Accounts</button>
                      <button className="btn sm ghost" onClick={() => setRemoving(server)}>Delete</button>
                    </div>
                  </td>
                </tr>
              ))}</tbody>
            </table>
          </div>
        )}
      </Panel>
      <p className="hint" style={{ marginTop: 8 }}>
        <strong>Sync watched state</strong> copies completed plays from a server set to <em>Share to other servers</em> to every other connected server:
        watched on Plex, marked watched on Emby or Jellyfin. It matches people through their linked accounts, so each person needs an account linked on
        both servers (<button className="btn sm ghost inline-link" onClick={() => navigate("/people/accounts")}>People → Media accounts</button>).
        Unwatched state is never copied, and nothing is shared until you turn it on for a server.
      </p>
      <Panel title="Latest runs" flush>
        {completed.isLoading || failed.isLoading ? <Loading rows={2} /> : (
          <div className="table-wrap">
            <table className="table compact">
              <thead><tr><th>Run</th><th>Status</th><th>Finished</th><th>Result</th></tr></thead>
              <tbody>
                <RunRow label="Watch-history import" job={lastImport} />
                <RunRow label="Watched-state sync" job={lastStateSync} />
              </tbody>
            </table>
          </div>
        )}
      </Panel>
      </div>
      {adding && <ConnectServerModal onClose={() => setAdding(false)} />}
      {removing && (
        <ConfirmDialog
          title={`Remove ${removing.name}?`}
          message="Whydah forgets the saved token for this server and stops pulling its watch history. Linked accounts and recorded history stay, and the server itself keeps its library and playback state."
          confirmLabel="Remove server"
          danger
          onCancel={() => setRemoving(null)}
          onConfirm={() => remove.mutate(removing.id)}
        />
      )}
    </>
  );
}

/** One line of the Latest runs table: what ran, how it went, what it did. */
function RunRow({ label, job }: { label: string; job?: JobRow }) {
  const result = parseField<{ recorded?: number; synced?: number; failed?: number; skipped?: number | string }>(job?.result);
  let outcome = "—";
  if (result?.skipped) outcome = String(result.skipped);
  else if (result?.recorded !== undefined) outcome = `Recorded ${result.recorded} play${result.recorded === 1 ? "" : "s"}`;
  else if (result?.synced !== undefined) outcome = `${result.synced} synced · ${result.failed ?? 0} failed · ${typeof result.skipped === "number" ? result.skipped : 0} skipped`;
  return (
    <tr>
      <td style={{ fontWeight: 500 }}>{label}</td>
      <td>
        {!job ? <span className="small dim">Not run yet</span> : job.status === "failed" ? <Badge tone="danger">Failed</Badge> : <Badge tone="ok">Completed</Badge>}
      </td>
      <td className="small dim"><TimeAgo ts={job ? jobTime(job) : null} /></td>
      <td className="small">
        {job?.status === "failed" && job.error ? <span style={{ color: "var(--danger)" }} title={job.error}>{job.error.length > 140 ? `${job.error.slice(0, 140)}…` : job.error}</span> : <span className="dim">{outcome}</span>}
      </td>
    </tr>
  );
}
