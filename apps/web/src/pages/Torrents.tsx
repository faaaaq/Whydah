import { useMemo, useState, type ChangeEvent } from "react";
import { api, formatBytes, formatDuration, formatRelative, formatSpeed, useApi, useMutate, type DownloadItem } from "../api.js";
import {
  IconDownload,
  IconPause,
  IconPlay,
  IconPlus,
  IconRefresh,
  IconSearch,
  IconSettings,
  IconTrash,
} from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, Modal, PageHead, Panel, Progress, Stat, useToast } from "../components/ui.js";
import { PublicPauseToggle, SeedingRulesModal } from "../components/SeedingRules.js";

interface SeedingEvaluation {
  policy: { name: string; action: string } | null;
  satisfied: boolean;
  reason: string;
}

type Torrent = DownloadItem & { seeds?: number; leechers?: number; trackerUrl?: string; addedAt?: number };
type StatusFilter = "all" | "downloading" | "seeding" | "completed" | "paused" | "error";
type SortKey = "name" | "size" | "progress" | "state" | "seeds" | "down" | "up" | "eta" | "ratio" | "added";

const keyOf = (d: Torrent) => `${d.clientId}:${d.id}`;

function statusMatches(d: Torrent, filter: StatusFilter): boolean {
  switch (filter) {
    case "downloading":
      return ["downloading", "stalled", "queued", "moving"].includes(d.state);
    case "seeding":
      return d.state === "seeding";
    case "completed":
      return d.progress >= 1;
    case "paused":
      return d.state === "paused";
    case "error":
      return d.state === "failed" || d.state === "missing";
    default:
      return true;
  }
}

function stateTone(state: string): "ok" | "warn" | "danger" | "accent" | undefined {
  if (state === "failed" || state === "missing") return "danger";
  if (state === "seeding" || state === "completed") return "ok";
  if (state === "paused") return undefined;
  if (state === "stalled") return "warn";
  return "accent";
}

export function TorrentsPage() {
  const toast = useToast();
  const [adding, setAdding] = useState(false);
  const [rulesOpen, setRulesOpen] = useState(false);
  const [engineOpen, setEngineOpen] = useState(false);
  const [selectedDetail, setSelectedDetail] = useState<Torrent | null>(null);
  const [confirmRemove, setConfirmRemove] = useState<Torrent | null>(null);
  const [confirmBulkRemove, setConfirmBulkRemove] = useState(false);
  const [status, setStatus] = useState<StatusFilter>("all");
  const [category, setCategory] = useState("all");
  const [search, setSearch] = useState("");
  const [sort, setSort] = useState<{ key: SortKey; dir: "asc" | "desc" }>({ key: "added", dir: "desc" });
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const clients = useApi<{ id: string; name: string; kind: string; enabled: boolean }[]>(["download-clients"], "/config/download-clients");
  const torrentClients = (clients.data ?? []).filter((c) => c.kind === "torrent");
  const downloads = useApi<Torrent[]>(["downloads", "torrent"], "/downloads?kind=torrent", { refetchInterval: 4000 });

  const action = useMutate(
    async (vars: { clientId: string; id: string; action: string; body?: unknown }) =>
      api(`/downloads/${vars.clientId}/${vars.id}/${vars.action}`, { method: "POST", body: vars.body ?? {} }),
    {
      invalidate: [["downloads"]],
      onSuccess: () => toast("ok", "Torrent updated"),
      onError: (e) => toast("error", e.message),
    },
  );

  const bulk = useMutate(
    async (vars: { action: "pause" | "resume" | "remove"; deleteFiles?: boolean }) => {
      const groups = new Map<string, string[]>();
      for (const d of selectedItems) groups.set(d.clientId, [...(groups.get(d.clientId) ?? []), d.id]);
      for (const [clientId, ids] of groups) {
        await api(`/downloads/bulk/${clientId}/${vars.action}`, { method: "POST", body: { ids, deleteFiles: vars.deleteFiles ?? false } });
      }
    },
    {
      invalidate: [["downloads"]],
      onSuccess: () => { toast("ok", "Selected torrents updated"); setSelected(new Set()); setConfirmBulkRemove(false); },
      onError: (e) => toast("error", e.message),
    },
  );

  const allAction = useMutate(
    async (verb: "pause-all" | "resume-all") => {
      await Promise.all(torrentClients.map((c) => api(`/downloads/${verb}/${c.id}`, { method: "POST" })));
    },
    {
      invalidate: [["downloads"]],
      onSuccess: () => toast("ok", "All torrents updated"),
      onError: (e) => toast("error", e.message),
    },
  );

  const items = downloads.data ?? [];
  const selectedItems = useMemo(() => items.filter((d) => selected.has(keyOf(d))), [items, selected]);
  const categories = useMemo(() => {
    const counts = new Map<string, number>();
    for (const d of items) counts.set(d.category || "Uncategorized", (counts.get(d.category || "Uncategorized") ?? 0) + 1);
    return [...counts.entries()].sort((a, b) => a[0].localeCompare(b[0]));
  }, [items]);
  const counts = useMemo(() => {
    const result: Record<StatusFilter, number> = { all: items.length, downloading: 0, seeding: 0, completed: 0, paused: 0, error: 0 };
    for (const d of items) for (const key of Object.keys(result) as StatusFilter[]) if (key !== "all" && statusMatches(d, key)) result[key]++;
    return result;
  }, [items]);

  const visible = useMemo(() => {
    const q = search.trim().toLowerCase();
    const list = items.filter((d) =>
      statusMatches(d, status) &&
      (category === "all" || (category === "Uncategorized" ? !d.category : d.category === category)) &&
      (!q || d.title.toLowerCase().includes(q) || (d.category ?? "").toLowerCase().includes(q) || d.clientName.toLowerCase().includes(q))
    );
    const value = (d: Torrent): string | number => {
      switch (sort.key) {
        case "name": return d.title.toLowerCase();
        case "size": return d.size;
        case "progress": return d.progress;
        case "state": return d.state;
        case "seeds": return d.seeds ?? -1;
        case "down": return d.downSpeed;
        case "up": return d.upSpeed;
        case "eta": return d.eta ?? Number.MAX_SAFE_INTEGER;
        case "ratio": return d.ratio ?? -1;
        case "added": return d.addedAt ?? 0;
      }
    };
    return [...list].sort((a, b) => {
      const av = value(a);
      const bv = value(b);
      const cmp = typeof av === "string" ? av.localeCompare(String(bv)) : Number(av) - Number(bv);
      return sort.dir === "asc" ? cmp : -cmp;
    });
  }, [items, status, category, search, sort]);

  const allVisibleSelected = visible.length > 0 && visible.every((d) => selected.has(keyOf(d)));
  const toggle = (d: Torrent) => setSelected((prev) => {
    const next = new Set(prev);
    const key = keyOf(d);
    if (next.has(key)) next.delete(key); else next.add(key);
    return next;
  });
  const toggleVisible = () => setSelected(allVisibleSelected ? new Set() : new Set(visible.map(keyOf)));
  const changeSort = (key: SortKey) =>
    setSort((prev) => ({ key, dir: prev.key === key ? (prev.dir === "asc" ? "desc" : "asc") : key === "added" ? "desc" : "asc" }));

  const totalDown = items.reduce((a, d) => a + (d.downSpeed ?? 0), 0);
  const totalUp = items.reduce((a, d) => a + (d.upSpeed ?? 0), 0);

  return (
    <>
      <PageHead
        title="Torrents"
        sub="qBittorrent engine — filters, queue control and seeding rules in one place"
        actions={
          <>
            <button className="btn" onClick={() => downloads.refetch()}><IconRefresh size={14} /> Refresh</button>
            <button className="btn" onClick={() => setEngineOpen(true)} disabled={torrentClients.length === 0}><IconSettings size={14} /> Engine settings</button>
            <button className="btn" onClick={() => setRulesOpen(true)}><IconSettings size={14} /> Seeding rules</button>
            <button className="btn primary" onClick={() => setAdding(true)} disabled={torrentClients.length === 0}><IconPlus size={14} /> Add torrent</button>
          </>
        }
      />
      <div className="grid cols-4" style={{ marginBottom: 16 }}>
        <Stat label="Downloading" value={counts.downloading} detail={`${counts.all} total`} />
        <Stat label="Seeding" value={counts.seeding} detail={`${counts.completed} completed`} />
        <Stat label="Download speed" value={formatSpeed(totalDown)} />
        <Stat label="Upload speed" value={formatSpeed(totalUp)} />
      </div>

      {torrentClients.length === 0 ? (
        <Empty title="No torrent client configured">Add qBittorrent in Settings → Download Clients.</Empty>
      ) : downloads.isLoading ? (
        <Loading />
      ) : (
        <div className="torrent-layout">
          <aside className="panel torrent-sidebar">
            <div className="side-title">Status</div>
            {([
              ["all", "All", counts.all],
              ["downloading", "Downloading", counts.downloading],
              ["seeding", "Seeding", counts.seeding],
              ["completed", "Completed", counts.completed],
              ["paused", "Paused", counts.paused],
              ["error", "Errors", counts.error],
            ] as [StatusFilter, string, number][]).map(([id, label, count]) => (
              <button key={id} className={`torrent-filter ${status === id ? "active" : ""}`} onClick={() => setStatus(id)}>
                <span>{label}</span><span className="dim num">{count}</span>
              </button>
            ))}
            <div className="side-title" style={{ marginTop: 14 }}>Categories</div>
            <button className={`torrent-filter ${category === "all" ? "active" : ""}`} onClick={() => setCategory("all")}>
              <span>All categories</span><span className="dim num">{items.length}</span>
            </button>
            {categories.map(([name, count]) => (
              <button key={name} className={`torrent-filter ${category === name ? "active" : ""}`} onClick={() => setCategory(name)}>
                <span className="truncate">{name}</span><span className="dim num">{count}</span>
              </button>
            ))}
            <div className="side-title" style={{ marginTop: 14 }}>Seeding</div>
            <PublicPauseToggle compact />
          </aside>

          <div className="torrent-main">
            <Panel flush>
              <div className="torrent-toolbar">
                <div className="searchbox" style={{ flex: "1 1 220px", maxWidth: 330 }}>
                  <IconSearch size={14} />
                  <input className="input" style={{ height: 26, background: "transparent", border: "none", padding: 0 }} placeholder="Filter torrents…" value={search} onChange={(e) => setSearch(e.target.value)} />
                </div>
                {selected.size > 0 ? (
                  <>
                    <span className="small muted">{selected.size} selected</span>
                    <button className="btn sm" onClick={() => bulk.mutate({ action: "resume" })}><IconPlay size={12} /> Resume</button>
                    <button className="btn sm" onClick={() => bulk.mutate({ action: "pause" })}><IconPause size={12} /> Pause</button>
                    <button className="btn sm danger" onClick={() => setConfirmBulkRemove(true)}><IconTrash size={12} /> Remove</button>
                    <button className="btn sm ghost" onClick={() => setSelected(new Set())}>Clear</button>
                  </>
                ) : (
                  <>
                    <button className="btn sm" onClick={() => allAction.mutate("resume-all")}><IconPlay size={12} /> Resume all</button>
                    <button className="btn sm" onClick={() => allAction.mutate("pause-all")}><IconPause size={12} /> Pause all</button>
                  </>
                )}
                <div className="spacer" />
                <span className="small dim">{visible.length} shown</span>
              </div>

              {items.length === 0 ? (
                <Empty title="No torrents" action={<button className="btn primary" onClick={() => setAdding(true)}><IconPlus size={13} /> Add torrent</button>}>
                  Torrents you add here, or grabs from search/announcements, appear in this list.
                </Empty>
              ) : visible.length === 0 ? (
                <Empty title="No matching torrents">Clear the filters or search for another title.</Empty>
              ) : (
                <div className="table-wrap">
                  <table className="table compact torrent-table">
                    <thead>
                      <tr>
                        <th style={{ width: 32 }}><input type="checkbox" checked={allVisibleSelected} onChange={toggleVisible} aria-label="Select all torrents" /></th>
                        <SortTh label="Name" k="name" sort={sort} onSort={changeSort} />
                        <SortTh label="Size" k="size" sort={sort} onSort={changeSort} className="right" />
                        <SortTh label="Progress" k="progress" sort={sort} onSort={changeSort} />
                        <SortTh label="Status" k="state" sort={sort} onSort={changeSort} />
                        <SortTh label="Seeds / Leech" k="seeds" sort={sort} onSort={changeSort} className="right" />
                        <SortTh label="↓" k="down" sort={sort} onSort={changeSort} className="right" />
                        <SortTh label="↑" k="up" sort={sort} onSort={changeSort} className="right" />
                        <SortTh label="ETA" k="eta" sort={sort} onSort={changeSort} className="right" />
                        <SortTh label="Ratio" k="ratio" sort={sort} onSort={changeSort} className="right" />
                        <SortTh label="Added" k="added" sort={sort} onSort={changeSort} />
                        <th style={{ width: 100 }}></th>
                      </tr>
                    </thead>
                    <tbody>
                      {visible.map((d) => (
                        <tr
                          key={keyOf(d)}
                          className={selected.has(keyOf(d)) ? "selected-row" : undefined}
                          onClick={() => toggle(d)}
                          onDoubleClick={() => setSelectedDetail(d)}
                        >
                          <td onClick={(e) => e.stopPropagation()}><input type="checkbox" checked={selected.has(keyOf(d))} onChange={() => toggle(d)} aria-label={`Select ${d.title}`} /></td>
                          <td style={{ maxWidth: 330 }}>
                            <button className="torrent-name" onClick={(e) => { e.stopPropagation(); setSelectedDetail(d); }} title={d.title}>{d.title}</button>
                            <div className="small dim truncate">
                              {d.category || "Uncategorized"} · {d.clientName} · {d.isPrivate ? "private" : "public"}
                            </div>
                          </td>
                          <td className="right num">{formatBytes(d.size)}</td>
                          <td style={{ minWidth: 150 }}>
                            <Progress value={d.progress} tone={d.state === "failed" ? "danger" : undefined} />
                            <div className="small dim num">{Math.round(d.progress * 100)}%</div>
                          </td>
                          <td><Badge tone={stateTone(d.state)}>{d.state}</Badge></td>
                          <td className="right num">{d.seeds ?? "—"} / {d.leechers ?? "—"}</td>
                          <td className="right num">{formatSpeed(d.downSpeed)}</td>
                          <td className="right num">{formatSpeed(d.upSpeed)}</td>
                          <td className="right num">{d.downSpeed > 0 && d.state !== "paused" ? formatDuration(d.eta) : "—"}</td>
                          <td className="right num">{d.ratio != null ? d.ratio.toFixed(2) : "—"}</td>
                          <td className="small dim">{formatRelative(d.addedAt)}</td>
                          <td onClick={(e) => e.stopPropagation()}>
                            <div className="row" style={{ justifyContent: "flex-end" }}>
                              {d.state === "paused" ? (
                                <button className="btn ghost icon sm" title="Resume" onClick={() => action.mutate({ clientId: d.clientId, id: d.id, action: "resume" })}><IconPlay size={13} /></button>
                              ) : (
                                <button className="btn ghost icon sm" title="Pause" onClick={() => action.mutate({ clientId: d.clientId, id: d.id, action: "pause" })}><IconPause size={13} /></button>
                              )}
                              <button className="btn ghost icon sm" title="Recheck" onClick={() => action.mutate({ clientId: d.clientId, id: d.id, action: "recheck" })}><IconRefresh size={13} /></button>
                              <button className="btn ghost icon sm" title="Remove" onClick={() => setConfirmRemove(d)}><IconTrash size={13} /></button>
                            </div>
                          </td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              )}
              <div className="torrent-statusbar">
                <span>{items.length} torrents · {visible.length} shown</span>
                <span>↓ {formatSpeed(totalDown)} · ↑ {formatSpeed(totalUp)}</span>
              </div>
            </Panel>
          </div>
        </div>
      )}

      {adding && <AddTorrentModal clients={torrentClients} onClose={() => setAdding(false)} />}
      {rulesOpen && <SeedingRulesModal onClose={() => setRulesOpen(false)} />}
      {engineOpen && <EngineSettingsModal clients={torrentClients} onClose={() => setEngineOpen(false)} />}
      {selectedDetail && <TorrentDetail item={selectedDetail} onClose={() => setSelectedDetail(null)} />}
      {confirmRemove && (
        <ConfirmDialog
          title="Remove torrent"
          message={
            <>
              <p>Remove <strong>{confirmRemove.title}</strong>?</p>
              <p style={{ marginTop: 8 }}>
                <strong>Remove (keep files)</strong> leaves the downloaded data on disk.
              </p>
              <p style={{ marginTop: 8, color: "var(--danger)" }}>
                <strong>Remove + delete files</strong> also deletes the torrent payload. This cannot be undone.
              </p>
            </>
          }
          confirmLabel="Remove (keep files)"
          secondaryLabel="Remove + delete files"
          secondaryDanger
          onSecondary={() => { action.mutate({ clientId: confirmRemove.clientId, id: confirmRemove.id, action: "remove", body: { deleteFiles: true } }); setConfirmRemove(null); }}
          onCancel={() => setConfirmRemove(null)}
          onConfirm={() => { action.mutate({ clientId: confirmRemove.clientId, id: confirmRemove.id, action: "remove", body: { deleteFiles: false } }); setConfirmRemove(null); }}
        />
      )}
      {confirmBulkRemove && (
        <ConfirmDialog
          title={`Remove ${selected.size} torrents?`}
          message={
            <>
              <p>
                <strong>Remove (keep files)</strong> removes the torrents but leaves their data on disk.
              </p>
              <p style={{ marginTop: 8, color: "var(--danger)" }}>
                <strong>Remove + delete files</strong> also deletes every selected torrent’s payload. This cannot be undone.
              </p>
            </>
          }
          confirmLabel="Remove (keep files)"
          secondaryLabel="Remove + delete files"
          secondaryDanger
          onSecondary={() => bulk.mutate({ action: "remove", deleteFiles: true })}
          onCancel={() => setConfirmBulkRemove(false)}
          onConfirm={() => bulk.mutate({ action: "remove", deleteFiles: false })}
        />
      )}
    </>
  );
}

function SortTh({
  label,
  k,
  sort,
  onSort,
  className,
}: {
  label: string;
  k: SortKey;
  sort: { key: SortKey; dir: "asc" | "desc" };
  onSort: (key: SortKey) => void;
  className?: string;
}) {
  return (
    <th className={className}>
      <button className="sort-th" onClick={() => onSort(k)}>
        {label}{sort.key === k ? (sort.dir === "asc" ? " ↑" : " ↓") : ""}
      </button>
    </th>
  );
}

interface EngineLimitData {
  downloadLimit: number;
  uploadLimit: number;
  queueingEnabled?: boolean;
  maxActiveDownloads?: number;
  maxActiveUploads?: number;
  maxActiveTorrents?: number;
  dontCountSlowTorrents?: boolean;
  slowTorrentDlRateThreshold?: number;
  slowTorrentUpRateThreshold?: number;
  maxConnections?: number;
  maxConnectionsPerTorrent?: number;
  maxUploads?: number;
  maxUploadsPerTorrent?: number;
  listenPort?: number;
}

function EngineSettingsModal({ clients, onClose }: { clients: { id: string; name: string }[]; onClose: () => void }) {
  const [clientId, setClientId] = useState(clients[0]?.id ?? "");
  const stats = useApi<{ limits: EngineLimitData }>(["engine-settings", clientId], `/downloads/stats/${clientId}`);
  return (
    <Modal
      title="Torrent engine settings"
      onClose={onClose}
      footer={<><button className="btn" onClick={onClose}>Close</button></>}
    >
      {clients.length > 1 && (
        <div className="field">
          <label>Client</label>
          <select className="select" value={clientId} onChange={(e) => setClientId(e.target.value)}>
            {clients.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
          </select>
        </div>
      )}
      {!stats.data ? (
        <Loading />
      ) : (
        <EngineSettingsForm key={clientId} clientId={clientId} limits={stats.data.limits} onClose={onClose} />
      )}
    </Modal>
  );
}

function EngineSettingsForm({ clientId, limits, onClose }: { clientId: string; limits: EngineLimitData; onClose: () => void }) {
  const toast = useToast();
  const kib = (value: number) => Math.round((value ?? 0) / 1024);
  const [form, setForm] = useState({
    queueingEnabled: limits.queueingEnabled !== false,
    maxActiveDownloads: limits.maxActiveDownloads ?? 3,
    maxActiveUploads: limits.maxActiveUploads ?? 3,
    maxActiveTorrents: limits.maxActiveTorrents ?? 5,
    dontCountSlowTorrents: limits.dontCountSlowTorrents === true,
    slowTorrentDlRateThreshold: limits.slowTorrentDlRateThreshold ?? 2,
    slowTorrentUpRateThreshold: limits.slowTorrentUpRateThreshold ?? 2,
    maxConnections: limits.maxConnections ?? 500,
    maxConnectionsPerTorrent: limits.maxConnectionsPerTorrent ?? 100,
    maxUploads: limits.maxUploads ?? 20,
    maxUploadsPerTorrent: limits.maxUploadsPerTorrent ?? 4,
    listenPort: limits.listenPort ?? 6881,
    downloadLimitKib: kib(limits.downloadLimit),
    uploadLimitKib: kib(limits.uploadLimit),
  });
  const save = useMutate(
    async () =>
      api(`/downloads/limits/${clientId}`, {
        method: "PATCH",
        body: {
          queueingEnabled: form.queueingEnabled,
          maxActiveDownloads: form.maxActiveDownloads,
          maxActiveUploads: form.maxActiveUploads,
          maxActiveTorrents: form.maxActiveTorrents,
          dontCountSlowTorrents: form.dontCountSlowTorrents,
          slowTorrentDlRateThreshold: form.slowTorrentDlRateThreshold,
          slowTorrentUpRateThreshold: form.slowTorrentUpRateThreshold,
          maxConnections: form.maxConnections,
          maxConnectionsPerTorrent: form.maxConnectionsPerTorrent,
          maxUploads: form.maxUploads,
          maxUploadsPerTorrent: form.maxUploadsPerTorrent,
          listenPort: form.listenPort,
          downloadLimit: form.downloadLimitKib * 1024,
          uploadLimit: form.uploadLimitKib * 1024,
        },
      }),
    {
      invalidate: [["engine-settings"], ["downloads"]],
      onSuccess: () => { toast("ok", "Engine settings saved"); onClose(); },
      onError: (e) => toast("error", e.message),
    },
  );
  const count = (key: "maxActiveDownloads" | "maxActiveUploads" | "maxActiveTorrents") => ({
    type: "number",
    min: 1,
    value: form[key],
    onChange: (e: ChangeEvent<HTMLInputElement>) => setForm({ ...form, [key]: Math.max(1, Number(e.target.value) || 1) }),
  });
  return (
    <>
      <label className="checkbox" style={{ marginBottom: 12 }}>
        <input type="checkbox" checked={form.queueingEnabled} onChange={(e) => setForm({ ...form, queueingEnabled: e.target.checked })} />
        Enable queueing (the limits below only apply when this is on)
      </label>
      <div className="form-row-3" style={{ display: "grid", gridTemplateColumns: "1fr 1fr 1fr", gap: 12 }}>
        <div className="field">
          <label>Active downloads</label>
          <input className="input" {...count("maxActiveDownloads")} />
        </div>
        <div className="field">
          <label>Active uploads</label>
          <input className="input" {...count("maxActiveUploads")} />
        </div>
        <div className="field">
          <label>Active torrents (total)</label>
          <input className="input" {...count("maxActiveTorrents")} />
        </div>
      </div>
      <span className="hint" style={{ display: "block", marginTop: -4, marginBottom: 12 }}>
        qBittorrent runs at most this many torrents at once. Total active should be at least downloads + uploads;
        the rest wait in the queue.
      </span>
      <div className="form-row">
        <div className="field">
          <label>Global connections</label>
          <input
            className="input"
            type="number"
            min={1}
            value={form.maxConnections}
            onChange={(e) => setForm({ ...form, maxConnections: Math.max(1, Number(e.target.value) || 1) })}
          />
        </div>
        <div className="field">
          <label>Connections per torrent</label>
          <input
            className="input"
            type="number"
            min={1}
            value={form.maxConnectionsPerTorrent}
            onChange={(e) => setForm({ ...form, maxConnectionsPerTorrent: Math.max(1, Number(e.target.value) || 1) })}
          />
        </div>
      </div>
      <div className="form-row">
        <div className="field">
          <label>Upload slots</label>
          <input
            className="input"
            type="number"
            min={1}
            value={form.maxUploads}
            onChange={(e) => setForm({ ...form, maxUploads: Math.max(1, Number(e.target.value) || 1) })}
          />
        </div>
        <div className="field">
          <label>Upload slots per torrent</label>
          <input
            className="input"
            type="number"
            min={1}
            value={form.maxUploadsPerTorrent}
            onChange={(e) => setForm({ ...form, maxUploadsPerTorrent: Math.max(1, Number(e.target.value) || 1) })}
          />
        </div>
      </div>
      <span className="hint" style={{ display: "block", marginTop: -4, marginBottom: 12 }}>
        Upload slots cap how many peers can download from you at once. If peers connect but upload stays flat,
        raise these (whydah’s previous client used 200 global / 40 per torrent).
      </span>
      <div className="form-row">
        <div className="field" style={{ maxWidth: 220 }}>
          <label>Incoming listen port</label>
          <input
            className="input"
            type="number"
            min={1}
            max={65535}
            value={form.listenPort}
            onChange={(e) => setForm({ ...form, listenPort: Math.min(65535, Math.max(1, Number(e.target.value) || 1)) })}
          />
        </div>
        <span className="hint" style={{ alignSelf: "flex-end", paddingBottom: 6 }}>
          When your VPN forwards a port, set this to that exact port. It also disables random port selection.
        </span>
      </div>
      <label className="checkbox" style={{ marginBottom: 8 }}>
        <input type="checkbox" checked={form.dontCountSlowTorrents} onChange={(e) => setForm({ ...form, dontCountSlowTorrents: e.target.checked })} />
        Don’t count slow torrents against the limits
      </label>
      {form.dontCountSlowTorrents && (
        <div className="form-row" style={{ marginBottom: 8 }}>
          <div className="field">
            <label>Slow download rate (KiB/s)</label>
            <input
              className="input"
              type="number"
              min={0}
              value={form.slowTorrentDlRateThreshold}
              onChange={(e) => setForm({ ...form, slowTorrentDlRateThreshold: Math.max(0, Number(e.target.value) || 0) })}
            />
          </div>
          <div className="field">
            <label>Slow upload rate (KiB/s)</label>
            <input
              className="input"
              type="number"
              min={0}
              value={form.slowTorrentUpRateThreshold}
              onChange={(e) => setForm({ ...form, slowTorrentUpRateThreshold: Math.max(0, Number(e.target.value) || 0) })}
            />
          </div>
        </div>
      )}
      <div className="form-row">
        <div className="field">
          <label>Download speed limit (KiB/s, 0 = unlimited)</label>
          <input
            className="input"
            type="number"
            min={0}
            value={form.downloadLimitKib}
            onChange={(e) => setForm({ ...form, downloadLimitKib: Math.max(0, Number(e.target.value) || 0) })}
          />
        </div>
        <div className="field">
          <label>Upload speed limit (KiB/s, 0 = unlimited)</label>
          <input
            className="input"
            type="number"
            min={0}
            value={form.uploadLimitKib}
            onChange={(e) => setForm({ ...form, uploadLimitKib: Math.max(0, Number(e.target.value) || 0) })}
          />
        </div>
      </div>
      <div className="row" style={{ justifyContent: "flex-end", gap: 8, marginTop: 12 }}>
        <button className="btn" onClick={onClose}>Cancel</button>
        <button className="btn primary" disabled={save.isPending} onClick={() => save.mutate(undefined)}>Save settings</button>
      </div>
    </>
  );
}

function AddTorrentModal({ clients, onClose }: { clients: { id: string; name: string }[]; onClose: () => void }) {
  const toast = useToast();
  const [clientId, setClientId] = useState(clients[0]?.id ?? "");
  const [magnet, setMagnet] = useState("");
  const [category, setCategory] = useState("");
  const [paused, setPaused] = useState(false);
  const [sequential, setSequential] = useState(false);
  const [file, setFile] = useState<{ name: string; base64: string } | null>(null);
  const add = useMutate(
    async () => {
      const value = magnet.trim();
      const source = file
        ? { torrentBase64: file.base64 }
        : value.startsWith("magnet:")
          ? { magnet: value }
          : { url: value };
      return api("/downloads", {
        method: "POST",
        body: { clientId, category: category.trim() || undefined, paused, sequential, ...source },
      });
    },
    {
      invalidate: [["downloads"]],
      onSuccess: () => { toast("ok", "Torrent added"); onClose(); },
      onError: (e) => toast("error", e.message),
    },
  );
  const pickFile = async (selected: File | null) => {
    if (!selected) return setFile(null);
    const bytes = new Uint8Array(await selected.arrayBuffer());
    let binary = "";
    for (let i = 0; i < bytes.length; i += 8192) binary += String.fromCharCode(...bytes.subarray(i, i + 8192));
    setFile({ name: selected.name, base64: btoa(binary) });
    setMagnet("");
  };
  const canAdd = !!file || !!magnet.trim();
  return (
    <Modal
      title="Add torrent"
      onClose={onClose}
      footer={<><button className="btn" onClick={onClose}>Cancel</button><button className="btn primary" disabled={!canAdd || add.isPending} onClick={() => add.mutate(undefined)}><IconDownload size={13} /> Add</button></>}
    >
      <div className="form-row">
        <div className="field">
          <label>Client</label>
          <select className="select" value={clientId} onChange={(e) => setClientId(e.target.value)}>
            {clients.map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
          </select>
        </div>
        <div className="field">
          <label>Category</label>
          <input className="input" value={category} onChange={(e) => setCategory(e.target.value)} placeholder="whydah" />
        </div>
      </div>
      <div className="field">
        <label>Magnet link or .torrent URL</label>
        <textarea
          className="textarea"
          rows={3}
          value={magnet}
          onChange={(e) => { setMagnet(e.target.value); if (e.target.value) setFile(null); }}
          placeholder="magnet:?xt=urn:btih:… or https://…/file.torrent"
        />
      </div>
      <div className="field">
        <label>Or choose a .torrent file</label>
        <input className="input" type="file" accept=".torrent,application/x-bittorrent" onChange={(e) => void pickFile(e.target.files?.[0] ?? null)} />
        {file && <span className="hint">Selected: {file.name}</span>}
      </div>
      <div className="row" style={{ gap: 16 }}>
        <label className="checkbox"><input type="checkbox" checked={paused} onChange={(e) => setPaused(e.target.checked)} />Add paused</label>
        <label className="checkbox"><input type="checkbox" checked={sequential} onChange={(e) => setSequential(e.target.checked)} />Sequential download</label>
      </div>
    </Modal>
  );
}

interface DetailData {
  download: DownloadItem | null;
  details: { files?: { name: string; size: number; progress: number; priority: string }[]; trackers?: { url: string; status: string; seeds?: number; peers?: number; message?: string }[]; peers?: { ip: string; client: string; progress: number; downSpeed: number; upSpeed: number; flags?: string }[] } | null;
}

function TorrentDetail({ item, onClose }: { item: Torrent; onClose: () => void }) {
  const [tab, setTab] = useState<"files" | "trackers" | "peers">("files");
  const detail = useApi<DetailData>(["torrent-detail", item.clientId, item.id], `/downloads/${item.clientId}/${item.id}`, { refetchInterval: 5000 });
  const toast = useToast();
  const action = useMutate(
    async (vars: { action: string; body?: unknown }) => api(`/downloads/${item.clientId}/${item.id}/${vars.action}`, { method: "POST", body: vars.body ?? {} }),
    { invalidate: [["downloads"], ["torrent-detail"]], onSuccess: () => toast("ok", "Torrent updated"), onError: (e) => toast("error", e.message) },
  );
  const evaluatePolicy = useMutate(async () => api<SeedingEvaluation>("/seeding/evaluate", {
    method: "POST",
    body: { infoHash: item.id, ratio: item.ratio ?? 0, seedingTimeHours: (item.seedingTimeSeconds ?? 0) / 3600, uploadedBytes: item.uploaded ?? 0, isPrivate: !!item.isPrivate },
  }), { onSuccess: (r) => toast(r.satisfied ? "ok" : "info", r.reason), onError: (e) => toast("error", e.message) });
  const d = detail.data?.details;
  return (
    <Modal title={item.title} onClose={onClose} wide>
      <dl className="kv" style={{ marginBottom: 12 }}>
        <dt>State</dt><dd><Badge tone={stateTone(item.state)}>{item.state}</Badge></dd>
        <dt>Size</dt><dd className="num">{formatBytes(item.size)} · {formatBytes(item.downloaded)} done</dd>
        <dt>Ratio / seeded</dt><dd className="num">{(item.ratio ?? 0).toFixed(2)} · {formatDuration(item.seedingTimeSeconds)}</dd>
        <dt>Swarm</dt><dd className="num">{item.seeds ?? "—"} seeds · {item.leechers ?? "—"} leechers</dd>
        <dt>Tracker</dt><dd className="small mono truncate">{item.trackerUrl ?? "—"} ({item.isPrivate ? "private" : "public"})</dd>
        <dt>Client</dt><dd>{item.clientName}</dd>
      </dl>
      <div className="row" style={{ marginBottom: 12, flexWrap: "wrap" }}>
        {item.state === "paused" ? (
          <button className="btn sm" onClick={() => action.mutate({ action: "resume" })}><IconPlay size={12} /> Resume</button>
        ) : (
          <button className="btn sm" onClick={() => action.mutate({ action: "pause" })}><IconPause size={12} /> Pause</button>
        )}
        <button className="btn sm" onClick={() => action.mutate({ action: "reannounce" })}>Reannounce</button>
        <button className="btn sm" onClick={() => action.mutate({ action: "recheck" })}>Recheck</button>
        <button className="btn sm" onClick={() => action.mutate({ action: "priority", body: { priority: "high" } })}>High priority</button>
        <button className="btn sm" onClick={() => action.mutate({ action: "sequential", body: { sequential: true } })}>Sequential</button>
        <button className="btn sm" onClick={() => evaluatePolicy.mutate(undefined)}>Show seeding policy</button>
      </div>
      <div className="tabs">
        {(["files", "trackers", "peers"] as const).map((t) => (
          <button key={t} className={`tab ${tab === t ? "active" : ""}`} onClick={() => setTab(t)}>{t[0]!.toUpperCase() + t.slice(1)} ({d?.[t]?.length ?? 0})</button>
        ))}
      </div>
      {detail.isLoading ? <Loading /> : tab === "files" ? (
        <table className="table compact">
          <thead><tr><th>File</th><th className="right">Size</th><th className="right">Progress</th><th>Priority</th></tr></thead>
          <tbody>{(d?.files ?? []).map((f) => (
            <tr key={f.name}><td className="mono small truncate" style={{ maxWidth: 480 }}>{f.name}</td><td className="right num">{formatBytes(f.size)}</td><td className="right num">{Math.round(f.progress * 100)}%</td><td><Badge>{f.priority}</Badge></td></tr>
          ))}</tbody>
        </table>
      ) : tab === "trackers" ? (
        <table className="table compact">
          <thead><tr><th>Tracker</th><th>Status</th><th className="right">Seeds</th><th className="right">Peers</th><th>Message</th></tr></thead>
          <tbody>{(d?.trackers ?? []).map((t) => (
            <tr key={t.url}><td className="mono small truncate" style={{ maxWidth: 420 }}>{t.url}</td><td><Badge tone={t.status === "working" ? "ok" : t.status === "error" ? "danger" : undefined}>{t.status}</Badge></td><td className="right num">{t.seeds ?? "—"}</td><td className="right num">{t.peers ?? "—"}</td><td className="small dim">{t.message}</td></tr>
          ))}</tbody>
        </table>
      ) : (
        <table className="table compact">
          <thead><tr><th>Peer</th><th>Client</th><th className="right">Progress</th><th className="right">↓</th><th className="right">↑</th><th>Flags</th></tr></thead>
          <tbody>{(d?.peers ?? []).map((p, i) => (
            <tr key={`${p.ip}-${i}`}><td className="mono small">{p.ip}</td><td className="small">{p.client}</td><td className="right num">{Math.round(p.progress * 100)}%</td><td className="right num">{formatSpeed(p.downSpeed)}</td><td className="right num">{formatSpeed(p.upSpeed)}</td><td className="mono small dim">{p.flags}</td></tr>
          ))}</tbody>
        </table>
      )}
    </Modal>
  );
}
