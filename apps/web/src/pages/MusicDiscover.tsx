import { useEffect, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { IconPlay, IconRefresh } from "../components/icons.js";
import { TidalSettings } from "../components/TidalSettings.js";
import { Badge, ConfirmDialog, Empty, Loading, PageHead, Panel, useToast } from "../components/ui.js";

interface PreviewTrack {
  position: number;
  title: string;
  artist: string;
  album: string;
  albumArtist: string;
  durationMs: number;
  coverUrl: string;
  sourceUrl: string;
  searchQuery: string;
}
interface LinkPreview {
  kind: string;
  provider: string;
  title: string;
  sourceUrl: string;
  tracks: PreviewTrack[];
}
interface ChartTrack {
  position: number;
  title: string;
  artist: string;
  album: string;
  albumArtist: string;
  durationMs: number;
  coverUrl: string;
  searchQuery: string;
  inLibrary: boolean;
}
interface AcquisitionJob {
  id: string;
  title: string;
  sourceKind: string;
  state: string;
  trackCount: number;
  completedCount: number;
  error: string;
  audioSource: string;
  needsAttention: boolean;
  createdAt: number;
}
export function MusicDiscoverPage({ canManage }: { canManage: boolean }) {
  const toast = useToast();
  const [linkInput, setLinkInput] = useState("");
  const [preview, setPreview] = useState<LinkPreview | null>(null);
  const [selected, setSelected] = useState<Set<number>>(new Set());
  const [audioSource, setAudioSource] = useState("");
  const [root, setRoot] = useState("");
  const roots = useApi<{ roots: Array<{ id: string; path: string }> }>(["music", "roots"], "/music/roots");
  const charts = useApi<{ tracks: ChartTrack[] }>(["music", "charts"], canManage ? "/music/charts?limit=20" : null);
  const jobs = useApi<{ items: AcquisitionJob[]; total: number }>(["music", "acquisitions"], canManage ? "/music/acquisitions?limit=20" : null, { refetchInterval: 5000 });
  const monitor = useApi<{ settings: { enabled: boolean; intervalHours: number; nextRun: number; lastRun: number; lastError: string } }>(
    ["music", "monitor"],
    canManage ? "/music/monitor" : null,
  );
  const sources = useApi<{ items: Array<{ id: string; url: string; title: string; kind: string; provider: string; enabled: boolean; lastChecked: number; lastError: string }> }>(
    ["music", "monitor-sources"],
    canManage ? "/music/monitor/sources" : null,
  );

  useEffect(() => {
    if (roots.data?.roots?.length && !root) setRoot(roots.data.roots[0]!.path);
  }, [roots.data, root]);

  const previewLink = useMutate(
    (url: string) => api<LinkPreview>("/music/links/preview", { method: "POST", body: { url } }),
    {
      onSuccess: (data) => {
        setPreview(data);
        setSelected(new Set(data.tracks.map((_, index) => index)));
      },
      onError: (e) => toast("error", e.message),
    },
  );
  const queueLink = useMutate(
    () => api("/music/links", { method: "POST", body: { url: preview!.sourceUrl || linkInput.trim(), trackIndices: [...selected], root, audioSource, reviewed: true } }),
    { invalidate: [["music", "acquisitions"]], onSuccess: () => { setPreview(null); setLinkInput(""); toast("ok", "Download queued"); }, onError: (e) => toast("error", e.message) },
  );
  const queueTrack = useMutate(
    (track: ChartTrack) => api("/music/acquisitions", {
      method: "POST",
      body: {
        sourceUrl: "",
        sourceKind: "chart",
        title: `${track.artist} — ${track.title}`,
        root,
        audioSource,
        reviewed: true,
        tracks: [{
          title: track.title,
          artist: track.artist,
          album: track.album,
          albumArtist: track.albumArtist,
          durationMs: track.durationMs,
          coverUrl: track.coverUrl,
          searchQuery: track.searchQuery,
        }],
      },
    }),
    { invalidate: [["music", "acquisitions"]], onSuccess: () => toast("ok", "Track queued"), onError: (e) => toast("error", e.message) },
  );
  const retryJob = useMutate((id: string) => api(`/music/acquisitions/${id}/retry`, { method: "POST", body: {} }), { invalidate: [["music", "acquisitions"]], onError: (e) => toast("error", e.message) });
  const ackJob = useMutate((id: string) => api(`/music/acquisitions/${id}/acknowledge`, { method: "POST", body: {} }), { invalidate: [["music", "acquisitions"]], onError: (e) => toast("error", e.message) });

  const saveMonitor = useMutate((patch: Record<string, unknown>) => api("/music/monitor", { method: "PUT", body: patch }), {
    invalidate: [["music", "monitor"]],
    onError: (e) => toast("error", e.message),
  });
  const runMonitor = useMutate(() => api("/music/monitor/run", { method: "POST", body: {} }), {
    invalidate: [["music", "monitor"], ["music", "acquisitions"], ["music", "monitor-sources"]],
    onSuccess: (result) => toast("ok", `Monitor checked ${(result as { checked?: number }).checked ?? 0} sources; queued ${(result as { queued?: number }).queued ?? 0} tracks`),
    onError: (e) => toast("error", e.message),
  });
  const addSource = useMutate((url: string) => api("/music/monitor/sources", { method: "POST", body: { url } }), {
    invalidate: [["music", "monitor-sources"]],
    onSuccess: () => toast("ok", "Monitor source added"),
    onError: (e) => toast("error", e.message),
  });
  const toggleSource = useMutate(({ id, enabled }: { id: string; enabled: boolean }) => api(`/music/monitor/sources/${id}`, { method: "PUT", body: { enabled } }), {
    invalidate: [["music", "monitor-sources"]],
    onError: (e) => toast("error", e.message),
  });
  const removeSource = useMutate((id: string) => api(`/music/monitor/sources/${id}`, { method: "DELETE" }), {
    invalidate: [["music", "monitor-sources"]],
    onError: (e) => toast("error", e.message),
  });
  const [sourceUrl, setSourceUrl] = useState("");
  const [deleteSource, setDeleteSource] = useState<string | null>(null);

  return (
    <>
      <PageHead
        title="Music discover"
        sub="Download from public links or search, browse charts and monitor playlists"
        actions={
          <div className="row" style={{ gap: 8 }}>
            <button className="btn" onClick={() => { void charts.refetch(); void jobs.refetch(); }}><IconRefresh size={14} /> Refresh</button>
          </div>
        }
      />
      <div className="col" style={{ gap: 16 }}>
        {canManage && (
          <Panel title="Download from a link or search">
            <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
              <input
                className="input"
                placeholder="Paste a Spotify, Deezer, YouTube or YouTube Music link, or search for a track…"
                value={linkInput}
                onChange={(e) => setLinkInput(e.target.value)}
                style={{ flex: 1, minWidth: 260 }}
              />
              <button className="btn" disabled={!linkInput.trim() || previewLink.isPending} onClick={() => previewLink.mutate(linkInput.trim())}>Preview</button>
              <select className="select" value={root} onChange={(e) => setRoot(e.target.value)} style={{ width: 190 }} title="Destination music root">
                {(roots.data?.roots ?? []).map((entry) => <option key={entry.id} value={entry.path}>{entry.path}</option>)}
              </select>
              <select className="select" value={audioSource} onChange={(e) => setAudioSource(e.target.value)} style={{ width: 170 }} title="Download source">
                <option value="">Automatic (Tidal → YouTube)</option>
                <option value="tidal">Tidal only</option>
                <option value="youtube">YouTube only</option>
              </select>
            </div>
            {preview && (
              <div style={{ marginTop: 12 }}>
                <div className="row" style={{ justifyContent: "space-between", alignItems: "center", marginBottom: 8 }}>
                  <div>
                    <strong>{preview.title}</strong>{" "}
                    <Badge tone="info">{preview.provider} · {preview.kind}</Badge>
                  </div>
                  <div className="row" style={{ gap: 8 }}>
                    <button className="btn sm" onClick={() => setSelected(new Set(preview.tracks.map((_, index) => index)))}>Select all</button>
                    <button className="btn sm" onClick={() => setSelected(new Set())}>Clear</button>
                    <button className="btn sm primary" disabled={selected.size === 0 || queueLink.isPending} onClick={() => queueLink.mutate(undefined)}>
                      <IconPlay size={13} /> Queue {selected.size} track{selected.size === 1 ? "" : "s"}
                    </button>
                  </div>
                </div>
                <div style={{ maxHeight: 320, overflow: "auto" }}>
                  <table className="table">
                    <thead><tr><th></th><th>#</th><th>Title</th><th>Artist</th><th>Album</th></tr></thead>
                    <tbody>
                      {preview.tracks.map((track, index) => (
                        <tr key={`${track.position}-${index}`}>
                          <td><input type="checkbox" checked={selected.has(index)} onChange={() => setSelected((prev) => { const next = new Set(prev); if (next.has(index)) next.delete(index); else next.add(index); return next; })} /></td>
                          <td>{index + 1}</td>
                          <td>{track.title}</td>
                          <td>{track.artist}</td>
                          <td>{track.album}</td>
                        </tr>
                      ))}
                    </tbody>
                  </table>
                </div>
              </div>
            )}
          </Panel>
        )}

        {canManage && <TidalSettings />}

        <div className="music-detail-layout">
          <Panel title="Deezer global chart">
            {charts.isLoading ? <Loading /> : (charts.data?.tracks ?? []).length === 0 ? <div className="empty small">Chart unavailable.</div> : (
              <table className="table">
                <thead><tr><th>#</th><th>Title</th><th>Artist</th><th></th></tr></thead>
                <tbody>
                  {charts.data!.tracks.map((track) => (
                    <tr key={`${track.position}-${track.title}`}>
                      <td>{track.position}</td>
                      <td>{track.title}</td>
                      <td>{track.artist}</td>
                      <td>
                        {track.inLibrary ? <Badge tone="ok">In library</Badge> : canManage ? (
                          <button className="btn sm" disabled={queueTrack.isPending} onClick={() => queueTrack.mutate(track)}>Download</button>
                        ) : null}
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </Panel>

          {canManage && (
            <Panel title="Playlist & artist monitor" actions={
              <button className="btn sm" onClick={() => runMonitor.mutate(undefined)} disabled={runMonitor.isPending}>Run now</button>
            }>
              {monitor.data ? (
                <div className="col" style={{ gap: 10 }}>
                  <div className="row" style={{ gap: 12, flexWrap: "wrap", alignItems: "center" }}>
                    <label className="row" style={{ gap: 8 }}>
                      <input type="checkbox" checked={monitor.data.settings.enabled} onChange={(e) => saveMonitor.mutate({ enabled: e.target.checked })} />
                      Enabled
                    </label>
                    <label className="small">Interval (hours)</label>
                    <input
                      className="input"
                      type="number"
                      min={1}
                      max={168}
                      value={monitor.data.settings.intervalHours}
                      onChange={(e) => saveMonitor.mutate({ intervalHours: Number(e.target.value) })}
                      style={{ width: 90 }}
                    />
                    {monitor.data.settings.lastRun > 0 && <span className="small muted">Last run {new Date(monitor.data.settings.lastRun).toLocaleString()}</span>}
                  </div>
                  {monitor.data.settings.lastError && <div className="small" style={{ color: "var(--danger)" }}>{monitor.data.settings.lastError}</div>}
                  <div className="row" style={{ gap: 8 }}>
                    <input className="input" placeholder="Playlist or artist link…" value={sourceUrl} onChange={(e) => setSourceUrl(e.target.value)} style={{ flex: 1 }} />
                    <button className="btn sm" disabled={!sourceUrl.trim() || addSource.isPending} onClick={() => { addSource.mutate(sourceUrl.trim()); setSourceUrl(""); }}>Add</button>
                  </div>
                  <div style={{ maxHeight: 220, overflow: "auto" }}>
                    {(sources.data?.items ?? []).map((source) => (
                      <div key={source.id} className="list-row">
                        <div style={{ flex: 1, minWidth: 0 }}>
                          <div className="small">{source.title || source.url}</div>
                          <div className="small muted">{source.provider} · {source.kind}{source.lastError ? ` · ${source.lastError}` : ""}</div>
                        </div>
                        <button className="btn sm" onClick={() => toggleSource.mutate({ id: source.id, enabled: !source.enabled })}>{source.enabled ? "Pause" : "Resume"}</button>
                        <button className="btn ghost sm" onClick={() => setDeleteSource(source.id)}>Remove</button>
                      </div>
                    ))}
                    {(sources.data?.items ?? []).length === 0 && <div className="empty small">No monitored playlists yet.</div>}
                  </div>
                </div>
              ) : <Loading rows={1} />}
            </Panel>
          )}
        </div>

        {canManage && (
          <Panel title={`Recent downloads (${jobs.data?.total ?? 0})`}>
            {jobs.isLoading ? <Loading rows={2} /> : (jobs.data?.items ?? []).length === 0 ? <Empty title="No download jobs yet">Preview a link or download an album to start.</Empty> : (
              <table className="table">
                <thead><tr><th>Title</th><th>Source</th><th>State</th><th>Progress</th><th>Error</th><th></th></tr></thead>
                <tbody>
                  {jobs.data!.items.map((job) => (
                    <tr key={job.id}>
                      <td>{job.title || job.sourceKind}</td>
                      <td className="small muted">{job.audioSource || "automatic"} · {job.sourceKind}</td>
                      <td><Badge tone={job.state === "completed" ? "ok" : job.state === "failed" ? (job.needsAttention ? "danger" : "warn") : "info"}>{job.state}</Badge></td>
                      <td>{job.completedCount}/{job.trackCount}</td>
                      <td className="small muted" style={{ maxWidth: 260 }}>{job.error || "—"}</td>
                      <td>
                        <div className="row" style={{ gap: 4 }}>
                          {job.state === "failed" && <button className="btn sm" onClick={() => retryJob.mutate(job.id)}>Retry</button>}
                          {job.state === "failed" && job.needsAttention && <button className="btn ghost sm" onClick={() => ackJob.mutate(job.id)}>Acknowledge</button>}
                        </div>
                      </td>
                    </tr>
                  ))}
                </tbody>
              </table>
            )}
          </Panel>
        )}
      </div>
      {deleteSource && (
        <ConfirmDialog
          title="Remove monitor source?"
          message="Stop monitoring this playlist or artist. Already downloaded files are not affected."
          confirmLabel="Remove"
          onCancel={() => setDeleteSource(null)}
          onConfirm={() => { const id = deleteSource; setDeleteSource(null); removeSource.mutate(id); }}
        />
      )}
    </>
  );
}
