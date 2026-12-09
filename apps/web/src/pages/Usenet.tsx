import { useState } from "react";
import { api, formatBytes, formatDuration, formatSpeed, useApi, useMutate, type DownloadItem } from "../api.js";
import { IconPause, IconPlay, IconRefresh, IconTrash } from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, PageHead, Panel, Progress, Stat, Tabs, useToast } from "../components/ui.js";

export function UsenetPage() {
  const [tab, setTab] = useState<"queue" | "history">("queue");
  const toast = useToast();
  const [confirm, setConfirm] = useState<DownloadItem | null>(null);
  const clients = useApi<{ id: string; name: string; kind: string; enabled: boolean }[]>(["download-clients"], "/config/download-clients");
  const usenetClients = (clients.data ?? []).filter((c) => c.kind === "usenet");
  const clientId = usenetClients[0]?.id;
  const downloads = useApi<DownloadItem[]>(["downloads", "usenet"], "/downloads?kind=usenet", { refetchInterval: 4000 });
  const stats = useApi<{ stats: { downSpeed: number; activeDownloads: number; queued: number; paused: number }; limits: { downloadLimit: number } }>(
    ["usenet-stats", clientId],
    clientId ? `/downloads/stats/${clientId}` : null,
    { refetchInterval: 5000 },
  );
  const servers = useApi<{ name: string; host: string; port: number; ssl: boolean; priority: number; connections: number; enabled: boolean }[]>(
    ["usenet-servers", clientId],
    clientId ? `/downloads/servers/${clientId}` : null,
  );
  const action = useMutate(async (vars: { id: string; action: string; body?: unknown }) => api(`/downloads/${clientId}/${vars.id}/${vars.action}`, { method: "POST", body: vars.body ?? {} }), {
    invalidate: [["downloads"]],
    onError: (e) => toast("error", e.message),
  });
  const bulk = useMutate(async (action: "pause-all" | "resume-all") => api(`/downloads/${action}/${clientId}`, { method: "POST" }), {
    invalidate: [["downloads"]],
    onSuccess: () => toast("ok", "Queue updated"),
  });

  const items = (downloads.data ?? []).filter((d) => (tab === "queue" ? d.state !== "completed" && d.state !== "failed" : d.state === "completed" || d.state === "failed"));

  return (
    <>
      <PageHead
        title="Usenet"
        sub="Integrated Usenet queue, history and server health"
        actions={
          <>
            <button className="btn" onClick={() => bulk.mutate("pause-all")} disabled={!clientId}><IconPause size={13} /> Pause all</button>
            <button className="btn" onClick={() => bulk.mutate("resume-all")} disabled={!clientId}><IconPlay size={13} /> Resume all</button>
            <button className="btn" onClick={() => downloads.refetch()}><IconRefresh size={14} /> Refresh</button>
          </>
        }
      />
      {usenetClients.length === 0 ? (
        <Empty title="No Usenet client configured">Add SABnzbd in Settings → Download Clients.</Empty>
      ) : (
        <>
          <div className="grid cols-4" style={{ marginBottom: 16 }}>
            <Stat label="Speed" value={formatSpeed(stats.data?.stats.downSpeed)} />
            <Stat label="Downloading" value={stats.data?.stats.activeDownloads ?? "—"} />
            <Stat label="Queued" value={stats.data?.stats.queued ?? "—"} />
            <Stat label="Speed limit" value={stats.data?.limits.downloadLimit ? formatSpeed(stats.data.limits.downloadLimit) : "unlimited"} />
          </div>
          <Tabs tabs={[{ id: "queue", label: "Queue" }, { id: "history", label: "History" }]} value={tab} onChange={setTab} />
          {downloads.isLoading ? <Loading /> : items.length === 0 ? (
            <Empty title={tab === "queue" ? "Queue is empty" : "No history"}>{tab === "queue" ? "NZBs from search or announcements appear here." : ""}</Empty>
          ) : (
            <Panel flush>
              <table className="table">
                <thead><tr><th>Name</th><th>State</th><th style={{ width: 160 }}>Progress</th><th className="right">Size</th><th>Category</th><th></th></tr></thead>
                <tbody>
                  {items.map((d) => (
                    <tr key={d.id}>
                      <td className="truncate" style={{ maxWidth: 420 }}>{d.title}{d.error && <div className="small" style={{ color: "var(--danger)" }}>{d.error}</div>}</td>
                      <td><Badge tone={d.state === "failed" ? "danger" : d.state === "completed" ? "ok" : "accent"}>{d.state}</Badge></td>
                      <td><Progress value={d.progress} tone={d.state === "failed" ? "danger" : undefined} /><div className="small dim num">{Math.round(d.progress * 100)}%</div></td>
                      <td className="right num">{formatBytes(d.size)}</td>
                      <td className="small dim">{d.category ?? "—"}</td>
                      <td className="right">
                        <div className="row" style={{ justifyContent: "flex-end" }}>
                          {tab === "queue" && (d.state === "paused" ? (
                            <button className="btn ghost icon sm" onClick={() => action.mutate({ id: d.id, action: "resume" })}><IconPlay size={13} /></button>
                          ) : (
                            <button className="btn ghost icon sm" onClick={() => action.mutate({ id: d.id, action: "pause" })}><IconPause size={13} /></button>
                          ))}
                          <button className="btn ghost icon sm" onClick={() => setConfirm(d)}><IconTrash size={13} /></button>
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            </Panel>
          )}
          <div className="section-title">Servers</div>
          <Panel flush>
            {(servers.data ?? []).length === 0 ? <Empty title="No servers reported">Configure servers in SABnzbd, or set them here.</Empty> : (
              <table className="table compact">
                <thead><tr><th>Name</th><th>Host</th><th className="right">Port</th><th>SSL</th><th className="right">Priority</th><th className="right">Connections</th><th>Enabled</th></tr></thead>
                <tbody>{servers.data!.map((s) => (
                  <tr key={s.name}><td>{s.name}</td><td className="mono small">{s.host}</td><td className="right num">{s.port}</td><td>{s.ssl ? <Badge tone="ok">yes</Badge> : <Badge>no</Badge>}</td><td className="right num">{s.priority}</td><td className="right num">{s.connections}</td><td>{s.enabled ? "yes" : "no"}</td></tr>
                ))}</tbody>
              </table>
            )}
          </Panel>
        </>
      )}
      {confirm && (
        <ConfirmDialog
          title="Remove download"
          message={
            <>
              <p>Remove <strong>{confirm.title}</strong>?</p>
              <p style={{ marginTop: 8 }}>
                <strong>Remove (keep files)</strong> leaves the downloaded files on disk.
              </p>
              <p style={{ marginTop: 8, color: "var(--danger)" }}>
                <strong>Remove + delete files</strong> also deletes the download data through SABnzbd. This cannot be undone.
              </p>
            </>
          }
          confirmLabel="Remove (keep files)"
          secondaryLabel="Remove + delete files"
          secondaryDanger
          onSecondary={() => { action.mutate({ id: confirm.id, action: "remove", body: { deleteFiles: true } }); setConfirm(null); }}
          onCancel={() => setConfirm(null)}
          onConfirm={() => { action.mutate({ id: confirm.id, action: "remove", body: { deleteFiles: false } }); setConfirm(null); }}
        />
      )}
    </>
  );
}
