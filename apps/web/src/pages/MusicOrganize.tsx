import { useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { Badge, ConfirmDialog, Loading, PageHead, Panel, useToast } from "../components/ui.js";

interface FileRow {
  id: string;
  relativePath: string;
  root: string;
  artistName: string;
  albumTitle: string;
  trackTitle: string;
  format: string;
  bitrate: number;
  sizeBytes: number;
  variantRole: string;
}
interface PlanEntry {
  fileId: string;
  sourceRelativePath: string;
  destinationRelativePath: string;
  action: string;
  changes: string[];
  artistName: string;
  albumTitle: string;
  trackTitle: string;
}
interface EditJob {
  id: string;
  state: string;
  fileCount: number;
  completedCount: number;
  message: string;
  error: string;
  createdAt: number;
}

export function MusicOrganizePage({ canManage }: { canManage: boolean }) {
  const toast = useToast();
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [plan, setPlan] = useState<{ entries: PlanEntry[]; planHash: string; summary: Record<string, number> } | null>(null);
  const [rollbackTarget, setRollbackTarget] = useState<string | null>(null);
  const files = useApi<{ items: FileRow[]; total: number }>(["music", "files", query], `/music/files?limit=200&query=${encodeURIComponent(query)}`);
  const jobs = useApi<{ items: EditJob[]; total: number }>(["music", "edits"], "/music/edits?limit=25", { refetchInterval: 5000 });

  const preview = useMutate(
    (fileIds: string[]) => api<{ entries: PlanEntry[]; planHash: string; summary: Record<string, number> }>("/music/edits/preview", { method: "POST", body: { fileIds } }),
    { onSuccess: (result) => { setPlan(result); toast("ok", `Plan ready: ${result.summary.move} moves, ${result.summary.retag} retags`); }, onError: (e) => toast("error", e.message) },
  );
  const apply = useMutate(
    () => api("/music/edits/apply", { method: "POST", body: { fileIds: [...selected], planHash: plan!.planHash, reviewed: true } }),
    { invalidate: [["music", "edits"], ["music", "files"]], onSuccess: () => { setPlan(null); setSelected(new Set()); toast("ok", "Edit job queued"); }, onError: (e) => toast("error", e.message) },
  );
  const rollback = useMutate(
    (jobId: string) => api(`/music/edits/${jobId}/rollback`, { method: "POST", body: { reviewed: true } }),
    { invalidate: [["music", "edits"], ["music", "files"]], onSuccess: () => toast("ok", "Rollback finished"), onError: (e) => toast("error", e.message) },
  );

  const toggle = (id: string) => {
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      setPlan(null);
      return next;
    });
  };
  const toggleAll = () => {
    const items = files.data?.items ?? [];
    setSelected((prev) => (items.every((file) => prev.has(file.id)) ? new Set() : new Set(items.map((file) => file.id))));
    setPlan(null);
  };

  return (
    <>
      <PageHead title="Music organize" sub="Preview moves and tag rewrites, apply them safely, and roll back from retained backups" />
      <div className="col" style={{ gap: 16 }}>
        <Panel title={`Registered files (${files.data?.total ?? 0})`} actions={
          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
            <input className="input" placeholder="Filter files…" value={query} onChange={(e) => setQuery(e.target.value)} style={{ width: 200 }} />
            <button className="btn sm" onClick={toggleAll}>Select all shown</button>
            {canManage && <button className="btn sm primary" disabled={selected.size === 0 || preview.isPending} onClick={() => preview.mutate([...selected])}>Preview edits</button>}
          </div>
        }>
          {files.isLoading ? <Loading /> : (
            <table className="table">
              <thead><tr><th></th><th>Artist</th><th>Album</th><th>Title</th><th>Path</th><th>Format</th><th>Role</th></tr></thead>
              <tbody>
                {(files.data?.items ?? []).map((file) => (
                  <tr key={file.id}>
                    <td><input type="checkbox" checked={selected.has(file.id)} onChange={() => toggle(file.id)} /></td>
                    <td>{file.artistName}</td>
                    <td>{file.albumTitle}</td>
                    <td>{file.trackTitle}</td>
                    <td className="small mono" style={{ maxWidth: 360, overflow: "hidden", textOverflow: "ellipsis", whiteSpace: "nowrap" }} title={`${file.root}/${file.relativePath}`}>{file.relativePath}</td>
                    <td>{file.format.toUpperCase()}{file.bitrate ? ` · ${file.bitrate}k` : ""}</td>
                    <td><Badge tone={file.variantRole === "primary" ? "ok" : undefined}>{file.variantRole}</Badge></td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </Panel>

        {plan && (
          <Panel title={`Plan preview (${plan.entries.length} files)`} actions={
            <div className="row" style={{ gap: 8 }}>
              <button className="btn sm" onClick={() => setPlan(null)}>Discard</button>
              {canManage && (
                <button className="btn sm primary" disabled={apply.isPending || plan.summary.move + plan.summary.retag === 0} onClick={() => apply.mutate(undefined)}>
                  Apply {plan.summary.move + plan.summary.retag} edits
                </button>
              )}
            </div>
          }>
            <table className="table">
              <thead><tr><th>Action</th><th>Current</th><th>Destination</th><th>Changes</th></tr></thead>
              <tbody>
                {plan.entries.map((entry) => (
                  <tr key={entry.fileId}>
                    <td><Badge tone={entry.action === "none" ? undefined : entry.action === "retag" ? "info" : "accent"}>{entry.action}</Badge></td>
                    <td className="small mono">{entry.sourceRelativePath}</td>
                    <td className="small mono">{entry.destinationRelativePath}</td>
                    <td className="small muted">{entry.changes.join(", ") || "—"}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </Panel>
        )}

        <Panel title="Edit jobs">
          {jobs.isLoading ? <Loading rows={2} /> : (jobs.data?.items ?? []).length === 0 ? <div className="empty small">No edit jobs yet.</div> : (
            <table className="table">
              <thead><tr><th>State</th><th>Progress</th><th>Message</th><th>Created</th><th></th></tr></thead>
              <tbody>
                {jobs.data!.items.map((job) => (
                  <tr key={job.id}>
                    <td><Badge tone={job.state === "completed" ? "ok" : job.state === "failed" ? "danger" : job.state === "rolled_back" ? "warn" : "info"}>{job.state}</Badge></td>
                    <td>{job.completedCount}/{job.fileCount}</td>
                    <td className="small">{job.message || job.error || "—"}</td>
                    <td className="small muted">{new Date(job.createdAt).toLocaleString()}</td>
                    <td>
                      {canManage && ["completed", "failed"].includes(job.state) && (
                        <button className="btn sm" onClick={() => setRollbackTarget(job.id)}>Roll back</button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </Panel>

        <ConversionPanel selectedFileIds={[...selected]} canManage={canManage} />
        <OptimizePanel selectedFileIds={[...selected]} canManage={canManage} />
      </div>
      {rollbackTarget && (
        <ConfirmDialog
          title="Roll back edit job?"
          message="Restore the original file paths and tag backups recorded by this job. Files that are occupied at the original path are never overwritten."
          confirmLabel="Roll back"
          onCancel={() => setRollbackTarget(null)}
          onConfirm={() => { const id = rollbackTarget; setRollbackTarget(null); rollback.mutate(id); }}
        />
      )}
    </>
  );
}

interface MusicProfile {
  key: string;
  name: string;
  codec: string;
  bitrateKbps: number;
  builtin: boolean;
}
interface ConversionJob {
  id: string;
  fileId: string;
  kind: string;
  profileKey: string;
  state: string;
  progress: number;
  error: string;
  message: string;
  createdAt: number;
}

function ConversionPanel({ selectedFileIds, canManage }: { selectedFileIds: string[]; canManage: boolean }) {
  const toast = useToast();
  const [profile, setProfile] = useState("opus-balanced");
  const profiles = useApi<{ profiles: MusicProfile[] }>(["music", "profiles"], "/music/profiles");
  const conversions = useApi<{ items: ConversionJob[]; total: number }>(["music", "conversions"], "/music/conversions?limit=25", { refetchInterval: 5000 });
  const convert = useMutate(
    async (fileIds: string[]) => {
      for (const fileId of fileIds) {
        await api("/music/conversions", { method: "POST", body: { fileId, profile, kind: "library" } });
      }
      return { queued: fileIds.length };
    },
    { invalidate: [["music", "conversions"]], onSuccess: (r) => toast("ok", `Queued ${r.queued} conversion${r.queued === 1 ? "" : "s"}`), onError: (e) => toast("error", e.message) },
  );
  const cancel = useMutate((id: string) => api(`/music/conversions/${id}/cancel`, { method: "POST", body: {} }), { invalidate: [["music", "conversions"]], onError: (e) => toast("error", e.message) });
  const retry = useMutate((id: string) => api(`/music/conversions/${id}/retry`, { method: "POST", body: {} }), { invalidate: [["music", "conversions"]], onError: (e) => toast("error", e.message) });
  const converters = (profiles.data?.profiles ?? []).filter((entry) => entry.codec !== "original");

  return (
    <Panel
      title={`Conversion queue (${conversions.data?.total ?? 0})`}
      actions={canManage ? (
        <div className="row" style={{ gap: 8 }}>
          <select className="select" value={profile} onChange={(e) => setProfile(e.target.value)} style={{ width: 190 }}>
            {converters.map((entry) => <option key={entry.key} value={entry.key}>{entry.name}{entry.bitrateKbps ? ` (${entry.bitrateKbps} kbps)` : ""}</option>)}
          </select>
          <button className="btn sm primary" disabled={selectedFileIds.length === 0 || convert.isPending} onClick={() => convert.mutate(selectedFileIds)}>
            Convert selected ({selectedFileIds.length})
          </button>
        </div>
      ) : undefined}
    >
      {conversions.isLoading ? <Loading rows={2} /> : (conversions.data?.items ?? []).length === 0 ? <div className="empty small">No conversion jobs yet.</div> : (
        <table className="table">
          <thead><tr><th>State</th><th>Profile</th><th>Progress</th><th>Message</th><th></th></tr></thead>
          <tbody>
            {conversions.data!.items.map((job) => (
              <tr key={job.id}>
                <td><Badge tone={job.state === "completed" ? "ok" : job.state === "failed" ? "danger" : job.state === "cancelled" ? "warn" : "info"}>{job.state}</Badge></td>
                <td className="small">{job.profileKey}</td>
                <td>{job.progress}%</td>
                <td className="small muted">{job.message || job.error || "—"}</td>
                <td>
                  {canManage && ["queued", "processing", "failed"].includes(job.state) && (
                    <button className="btn ghost sm" onClick={() => cancel.mutate(job.id)}>Cancel</button>
                  )}
                  {canManage && ["failed", "cancelled"].includes(job.state) && (
                    <button className="btn sm" onClick={() => retry.mutate(job.id)}>Retry</button>
                  )}
                </td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
    </Panel>
  );
}

function OptimizePanel({ selectedFileIds, canManage }: { selectedFileIds: string[]; canManage: boolean }) {
  const toast = useToast();
  const [profile, setProfile] = useState("opus-balanced");
  const [preview, setPreview] = useState<{ profile: MusicProfile; entries: Array<{ fileId: string; path: string; format: string; bitrate: number; eligible: boolean; reason: string; estimatedBytes: number }>; eligible: number } | null>(null);
  const [useSelection, setUseSelection] = useState(false);
  const profiles = useApi<{ profiles: MusicProfile[] }>(["music", "profiles"], "/music/profiles");
  const previewMut = useMutate(
    () => api<{ profile: MusicProfile; entries: Array<{ fileId: string; path: string; format: string; bitrate: number; eligible: boolean; reason: string; estimatedBytes: number }>; eligible: number }>("/music/optimize/preview", {
      method: "POST",
      body: { profile, ...(useSelection && selectedFileIds.length > 0 ? { fileIds: selectedFileIds } : { all: true }) },
    }),
    { onSuccess: (result) => { setPreview(result); toast("ok", `${result.eligible} of ${result.entries.length} files can be converted`); }, onError: (e) => toast("error", e.message) },
  );
  const applyMut = useMutate(
    () => api<{ queued: number }>("/music/optimize/apply", {
      method: "POST",
      body: { profile, ...(useSelection && selectedFileIds.length > 0 ? { fileIds: selectedFileIds } : { all: true }) },
    }),
    { invalidate: [["music", "conversions"]], onSuccess: (result) => { toast("ok", `${result.queued} conversion jobs queued`); setPreview(null); }, onError: (e) => toast("error", e.message) },
  );
  const converters = (profiles.data?.profiles ?? []).filter((entry) => entry.codec !== "original");

  return (
    <Panel
      title="Library optimization"
      actions={canManage ? (
        <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
          <select className="select" value={profile} onChange={(e) => { setProfile(e.target.value); setPreview(null); }} style={{ width: 190 }}>
            {converters.map((entry) => <option key={entry.key} value={entry.key}>{entry.name}{entry.bitrateKbps ? ` (${entry.bitrateKbps} kbps)` : ""}</option>)}
          </select>
          <label className="row small" style={{ gap: 6 }}>
            <input type="checkbox" checked={useSelection && selectedFileIds.length > 0} disabled={selectedFileIds.length === 0} onChange={(e) => setUseSelection(e.target.checked)} />
            Selected only
          </label>
          <button className="btn sm" disabled={previewMut.isPending} onClick={() => previewMut.mutate(undefined)}>Preview</button>
        </div>
      ) : undefined}
    >
      {!preview ? <div className="empty small">Preview a profile to see which files would be converted and the estimated output size.</div> : (
        <>
          <div className="row" style={{ justifyContent: "space-between", marginBottom: 8 }}>
            <span className="small">{preview.eligible} of {preview.entries.length} files eligible</span>
            {canManage && (
              <button className="btn sm primary" disabled={preview.eligible === 0 || applyMut.isPending} onClick={() => applyMut.mutate(undefined)}>
                Apply ({preview.eligible})
              </button>
            )}
          </div>
          <div style={{ maxHeight: 260, overflow: "auto" }}>
            <table className="table">
              <thead><tr><th>Path</th><th>Source</th><th>Eligible</th><th>Estimate</th><th>Reason</th></tr></thead>
              <tbody>
                {preview.entries.filter((entry) => entry.eligible).slice(0, 100).map((entry) => (
                  <tr key={entry.fileId}>
                    <td className="small mono">{entry.path}</td>
                    <td>{entry.format.toUpperCase()}{entry.bitrate ? ` · ${entry.bitrate}k` : ""}</td>
                    <td><Badge tone="ok">Yes</Badge></td>
                    <td className="small">{Math.round(entry.estimatedBytes / 1024)} KB</td>
                    <td className="small muted">{entry.reason}</td>
                  </tr>
                ))}
                {preview.entries.filter((entry) => !entry.eligible).slice(0, 30).map((entry) => (
                  <tr key={entry.fileId} style={{ opacity: 0.7 }}>
                    <td className="small mono">{entry.path}</td>
                    <td>{entry.format.toUpperCase()}{entry.bitrate ? ` · ${entry.bitrate}k` : ""}</td>
                    <td><Badge>No</Badge></td>
                    <td>—</td>
                    <td className="small muted">{entry.reason}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </>
      )}
    </Panel>
  );
}

