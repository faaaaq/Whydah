import { useMemo, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { IconPlay, IconPlus, IconRefresh } from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, Modal, PageHead, Panel, Progress, useDebounced, useToast } from "../components/ui.js";

interface ScanRow {
  id: string;
  roots: string[];
  state: string;
  fullScan: boolean;
  phase: string;
  progressTotal: number;
  progressDone: number;
  currentPath: string;
  message: string;
  fileCount: number;
  matchedCount: number;
  unresolvedCount: number;
  registeredCount: number;
  skippedCount: number;
  request: string;
  error: string;
  createdAt: number;
  updatedAt: number;
}
interface ScanFile {
  id: string;
  relativePath: string;
  root: string;
  sizeBytes: number;
  format: string;
  bitrate: number;
  durationMs: number;
  tagArtist: string;
  tagAlbumArtist: string;
  tagAlbum: string;
  tagTitle: string;
  tagTrack: number | null;
  tagDisc: number | null;
  artistId: string | null;
  albumId: string | null;
  trackId: string | null;
  state: string;
  error: string;
  ambiguous: boolean;
}

export function MusicImportPage({ canManage }: { canManage: boolean }) {
  const toast = useToast();
  const [selectedScan, setSelectedScan] = useState<string | null>(null);
  const [filter, setFilter] = useState<string>("all");
  const [page, setPage] = useState(1);
  const [selectedFiles, setSelectedFiles] = useState<Set<string>>(new Set());
  const [correctOpen, setCorrectOpen] = useState<{ fileIds: string[] } | null>(null);
  const [confirmFinalize, setConfirmFinalize] = useState(false);

  const scans = useApi<{ items: ScanRow[]; total: number }>(["music", "scans"], "/music/scans?limit=20", { refetchInterval: 5000 });
  const roots = useApi<{ roots: Array<{ id: string; path: string }> }>(["music", "roots"], "/music/roots");
  const acoustid = useApi<{ configured: boolean; fingerprintAvailable: boolean; message: string }>(["music", "acoustid"], canManage ? "/music/acoustid" : null);
  const mb = useApi<{ baseUrl: string; usingDefault: boolean; cooldownUntil: number; message: string; cacheEntries: number }>(["music", "musicbrainz"], canManage ? "/music/musicbrainz" : null);

  const activeId = selectedScan ?? scans.data?.items[0]?.id ?? null;
  const activeScan = scans.data?.items.find((scan) => scan.id === activeId) ?? null;
  const detail = useApi<{ scan: ScanRow; files: ScanFile[]; total: number }>(
    ["music", "scan", activeId, filter, page],
    activeId ? `/music/scans/${activeId}?page=${page}&limit=100${filter !== "all" ? `&state=${filter}` : ""}` : null,
    { refetchInterval: activeScan && ["queued", "scanning", "matching", "fingerprinting", "organizing"].includes(activeScan.phase) ? 2500 : 5000 },
  );

  const startScan = useMutate(
    (body: { roots?: string[]; full?: boolean }) => api("/music/scans", { method: "POST", body }),
    { invalidate: [["music", "scans"]], onSuccess: (result) => { const scan = (result as { scan?: ScanRow }).scan; if (scan) setSelectedScan(scan.id); toast("ok", "Scan started"); }, onError: (e) => toast("error", e.message) },
  );
  const matchAll = useMutate(
    () => api(`/music/scans/${activeId}/match-all`, { method: "POST", body: { reviewed: true } }),
    { invalidate: [["music", "scans"], ["music", "scan", activeId]], onSuccess: () => toast("ok", "Match All queued"), onError: (e) => toast("error", e.message) },
  );
  const finalize = useMutate(
    () => api(`/music/scans/${activeId}/finalize`, { method: "POST", body: { reviewed: true } }),
    { invalidate: [["music", "scans"], ["music", "scan", activeId], ["music"]], onSuccess: () => toast("ok", "Finalize queued"), onError: (e) => toast("error", e.message) },
  );
  const discover = useMutate(
    (fileIds: string[]) => api(`/music/scans/${activeId}/discover`, { method: "POST", body: { fileIds, reviewed: true } }),
    { invalidate: [["music", "scans"], ["music", "scan", activeId], ["music"]], onSuccess: (r) => toast("ok", `Discovery matched ${(r as { matched?: number }).matched ?? 0} files`), onError: (e) => toast("error", e.message) },
  );
  const fingerprint = useMutate(
    (fileIds: string[]) => api(`/music/scans/${activeId}/fingerprint`, { method: "POST", body: { fileIds, reviewed: true } }),
    { invalidate: [["music", "scans"], ["music", "scan", activeId], ["music"]], onSuccess: (r) => toast("ok", `Fingerprinting matched ${(r as { matched?: number }).matched ?? 0} files`), onError: (e) => toast("error", e.message) },
  );
  const register = useMutate(
    (fileIds: string[]) => api(`/music/scans/${activeId}/register`, { method: "POST", body: { fileIds, reviewed: true } }),
    { invalidate: [["music", "scans"], ["music", "scan", activeId], ["music"]], onSuccess: () => toast("ok", "Files registered"), onError: (e) => toast("error", e.message) },
  );
  const skip = useMutate(
    (fileId: string) => api(`/music/scans/${activeId}/skip`, { method: "POST", body: { fileId } }),
    { invalidate: [["music", "scan", activeId]], onError: (e) => toast("error", e.message) },
  );
  const cancel = useMutate(
    () => api(`/music/scans/${activeId}/cancel`, { method: "POST", body: {} }),
    { invalidate: [["music", "scans"], ["music", "scan", activeId]], onError: (e) => toast("error", e.message) },
  );

  const files = detail.data?.files ?? [];
  const selectedUnresolved = useMemo(() => [...selectedFiles].filter((id) => files.find((file) => file.id === id)?.state === "unresolved"), [selectedFiles, files]);
  const selectedMatched = useMemo(() => [...selectedFiles].filter((id) => files.find((file) => file.id === id)?.state === "matched"), [selectedFiles, files]);
  const busy = activeScan ? ["queued", "scanning", "matching", "fingerprinting", "organizing"].includes(activeScan.phase) : false;
  const progressPercent = activeScan && activeScan.progressTotal > 0 ? Math.min(100, Math.round((activeScan.progressDone / activeScan.progressTotal) * 100)) : 0;

  const toggle = (id: string) => {
    setSelectedFiles((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
  };
  const toggleAllShown = () => {
    setSelectedFiles((prev) => {
      if (files.every((file) => prev.has(file.id))) {
        const next = new Set(prev);
        for (const file of files) next.delete(file.id);
        return next;
      }
      const next = new Set(prev);
      for (const file of files) next.add(file.id);
      return next;
    });
  };

  return (
    <>
      <PageHead
        title="Music import"
        sub="Scan music folders, review matches, then register and organize"
        actions={
          <div className="row" style={{ gap: 8 }}>
            <button className="btn primary" disabled={!canManage || startScan.isPending} onClick={() => startScan.mutate({})}><IconPlay size={14} /> Scan folders</button>
            <button className="btn" disabled={!canManage || startScan.isPending} onClick={() => startScan.mutate({ full: true })}>Full rescan</button>
            <button className="btn" onClick={() => { void scans.refetch(); void detail.refetch(); }}><IconRefresh size={14} /> Refresh</button>
          </div>
        }
      />
      <div className="music-detail-layout">
        <div className="col" style={{ gap: 16 }}>
          <Panel title="Scans">
            {scans.isLoading ? <Loading rows={2} /> : (scans.data?.items ?? []).length === 0 ? (
              <Empty title="No scans yet" action={canManage ? <button className="btn primary" onClick={() => startScan.mutate({})}>Scan folders</button> : undefined}>
                Configure music roots in Settings → Media Management, then scan to review existing audio files.
              </Empty>
            ) : (
              <div className="list">
                {scans.data!.items.map((scan) => (
                  <button key={scan.id} className={`list-row ${scan.id === activeId ? "active" : ""}`} style={{ textAlign: "left", background: scan.id === activeId ? "var(--surface-hover)" : undefined, border: "none", cursor: "pointer" }} onClick={() => { setSelectedScan(scan.id); setPage(1); setFilter("all"); setSelectedFiles(new Set()); }}>
                    <div style={{ minWidth: 0, flex: 1 }}>
                      <div>{scan.roots.join(", ") || "(no roots)"}</div>
                      <div className="small muted">{new Date(scan.createdAt).toLocaleString()} · {scan.fileCount} files · {scan.matchedCount} matched · {scan.unresolvedCount} unresolved · {scan.registeredCount} registered</div>
                    </div>
                    <Badge tone={scan.state === "completed" ? "ok" : scan.state === "failed" ? "danger" : scan.state === "cancelled" ? undefined : "info"}>{scan.state}</Badge>
                  </button>
                ))}
              </div>
            )}
          </Panel>

          {activeScan && (
            <Panel title={`Scan ${activeScan.state}`} actions={
              <div className="row" style={{ gap: 8 }}>
                {busy && canManage && <button className="btn sm danger" onClick={() => cancel.mutate(undefined)}>Cancel</button>}
                {canManage && !busy && activeScan.unresolvedCount > 0 && (
                  <button className="btn sm primary" disabled={matchAll.isPending} onClick={() => matchAll.mutate(undefined)}>Match All</button>
                )}
                {canManage && !busy && activeScan.matchedCount > 0 && (
                  <button className="btn sm" onClick={() => setConfirmFinalize(true)}>Finalize</button>
                )}
              </div>
            }>
              <div className="row" style={{ gap: 12, flexWrap: "wrap", marginBottom: 10 }}>
                <Badge tone="info">Phase: {activeScan.phase}</Badge>
                <span className="small">Total {activeScan.fileCount}</span>
                <span className="small">Matched {activeScan.matchedCount}</span>
                <span className="small">Unresolved {activeScan.unresolvedCount}</span>
                <span className="small">Registered {activeScan.registeredCount}</span>
                <span className="small">Skipped {activeScan.skippedCount}</span>
              </div>
              {activeScan.progressTotal > 0 && busy && (
                <div style={{ marginBottom: 8 }}>
                  <Progress value={progressPercent / 100} />
                  <div className="small muted" style={{ marginTop: 4 }}>{activeScan.message || activeScan.currentPath}</div>
                </div>
              )}
              {!busy && activeScan.message && <div className="small muted" style={{ marginBottom: 8 }}>{activeScan.message}</div>}
              {activeScan.error && <div className="small" style={{ color: "var(--danger)", marginBottom: 8 }}>{activeScan.error}</div>}
            </Panel>
          )}
        </div>

        <div className="col" style={{ gap: 16 }}>
          <Panel title="Provider status" actions={<button className="btn sm" onClick={() => { void acoustid.refetch(); void mb.refetch(); }}><IconRefresh size={14} /></button>}>
            {canManage && (
              <div className="col" style={{ gap: 12 }}>
                <div className="small">
                  <strong>AcoustID:</strong> {acoustid.data?.configured ? (acoustid.data.fingerprintAvailable ? "configured, fpcalc ready" : "key saved, fpcalc missing") : "not configured"}
                </div>
                <AcoustIdForm status={acoustid.data} onSaved={() => void acoustid.refetch()} />
                <div className="small">
                  <strong>MusicBrainz:</strong> {mb.data?.baseUrl ?? "https://musicbrainz.org/ws/2"}
                  {mb.data && !mb.data.usingDefault ? " (custom mirror)" : " (public)"}
                  {mb.data?.cooldownUntil ? ` · cooling down until ${new Date(mb.data.cooldownUntil).toLocaleTimeString()}` : ""}
                  {mb.data ? ` · ${mb.data.cacheEntries} cached responses` : ""}
                </div>
                <MusicBrainzForm status={mb.data} onSaved={() => void mb.refetch()} />
              </div>
            )}
          </Panel>

          <Panel title="Music roots">
            {roots.isLoading ? <Loading rows={1} /> : (
              <div className="col" style={{ gap: 6 }}>
                {(roots.data?.roots ?? []).map((root) => (
                  <div key={root.id} className="list-row"><span className="mono small">{root.path}</span></div>
                ))}
              </div>
            )}
          </Panel>

          <Panel title="Scan files" actions={
            files.length > 0 ? (
              <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                <select className="select" value={filter} onChange={(e) => { setFilter(e.target.value); setPage(1); setSelectedFiles(new Set()); }} style={{ width: "auto" }}>
                  <option value="all">All</option>
                  <option value="unresolved">Unresolved</option>
                  <option value="matched">Matched</option>
                  <option value="registered">Registered</option>
                  <option value="skipped">Skipped</option>
                </select>
                {canManage && (
                  <>
                    <button className="btn sm" onClick={toggleAllShown}>Select all</button>
                    {selectedUnresolved.length > 0 && (
                      <>
                        <button className="btn sm" disabled={discover.isPending} onClick={() => discover.mutate(selectedUnresolved)}>Discover</button>
                        <button className="btn sm" disabled={fingerprint.isPending || !acoustid.data?.configured || !acoustid.data?.fingerprintAvailable} onClick={() => fingerprint.mutate(selectedUnresolved)}>Fingerprint</button>
                        <button className="btn sm" onClick={() => setCorrectOpen({ fileIds: selectedUnresolved })}>Correct match</button>
                      </>
                    )}
                    {selectedMatched.length > 0 && (
                      <button className="btn sm" disabled={register.isPending} onClick={() => { register.mutate(selectedMatched); setSelectedFiles(new Set()); }}>Register selected</button>
                    )}
                  </>
                )}
              </div>
            ) : undefined
          }>
            {detail.isLoading ? <Loading /> : files.length === 0 ? (
              <div className="empty small">{activeScan ? "No files in this view." : "Select or start a scan."}</div>
            ) : (
              <>
                <table className="table">
                  <thead>
                    <tr><th></th><th>File</th><th>Tags</th><th>State</th><th></th></tr>
                  </thead>
                  <tbody>
                    {files.map((file) => (
                      <tr key={file.id}>
                        <td><input type="checkbox" checked={selectedFiles.has(file.id)} onChange={() => toggle(file.id)} /></td>
                        <td>
                          <div className="small">{file.relativePath}</div>
                          <div className="small muted">{file.format.toUpperCase()} {file.bitrate ? `· ${file.bitrate} kbps` : ""}</div>
                        </td>
                        <td>
                          <div className="small">{[file.tagAlbumArtist || file.tagArtist, file.tagAlbum].filter(Boolean).join(" — ") || "No album tags"}</div>
                          <div className="small muted">{file.tagTitle || "No title"}{file.tagTrack ? ` · #${file.tagDisc && file.tagDisc > 1 ? `${file.tagDisc}-` : ""}${file.tagTrack}` : ""}</div>
                        </td>
                        <td>
                          <Badge tone={file.state === "matched" || file.state === "registered" ? "ok" : file.state === "skipped" ? undefined : "warn"}>{file.state}</Badge>
                          {file.error && <div className="small muted" style={{ maxWidth: 240 }}>{file.error}</div>}
                        </td>
                        <td>
                          {canManage && file.state === "unresolved" && <button className="btn ghost sm" onClick={() => skip.mutate(file.id)}>Skip</button>}
                        </td>
                      </tr>
                    ))}
                  </tbody>
                </table>
                {(detail.data?.total ?? 0) > files.length && (
                  <div className="row" style={{ justifyContent: "center", gap: 8, marginTop: 8 }}>
                    <button className="btn sm" disabled={page <= 1} onClick={() => setPage((p) => p - 1)}>Previous</button>
                    <span className="small muted">Page {page} of {Math.ceil((detail.data?.total ?? 0) / 100)}</span>
                    <button className="btn sm" disabled={page * 100 >= (detail.data?.total ?? 0)} onClick={() => setPage((p) => p + 1)}>Next</button>
                  </div>
                )}
              </>
            )}
          </Panel>
        </div>
      </div>

      {correctOpen && activeId && (
        <CorrectionModal scanId={activeId} fileIds={correctOpen.fileIds} onClose={() => setCorrectOpen(null)} onDone={() => { setCorrectOpen(null); setSelectedFiles(new Set()); }} />
      )}
      {confirmFinalize && (
        <ConfirmDialog
          title="Finalize matched files?"
          message="Whydah will register the matched files in place, then move/retag them to Artist/Album/NN Title using catalog metadata. Files that are already in place are left alone, and a retained backup is kept before any tag rewrite."
          confirmLabel="Finalize"
          onCancel={() => setConfirmFinalize(false)}
          onConfirm={() => { setConfirmFinalize(false); finalize.mutate(undefined); }}
        />
      )}
    </>
  );
}

function AcoustIdForm({ status, onSaved }: { status?: { configured: boolean }; onSaved: () => void }) {
  const toast = useToast();
  const [key, setKey] = useState("");
  const save = useMutate((apiKey: string) => api("/music/acoustid", { method: "PUT", body: { apiKey } }), {
    onSuccess: () => { setKey(""); onSaved(); toast("ok", "AcoustID key saved"); },
    onError: (e) => toast("error", e.message),
  });
  const clear = useMutate(() => api("/music/acoustid", { method: "DELETE" }), {
    onSuccess: () => { onSaved(); toast("ok", "AcoustID key removed"); },
    onError: (e) => toast("error", e.message),
  });
  return (
    <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
      <input className="input" type="password" placeholder="AcoustID application key" value={key} onChange={(e) => setKey(e.target.value)} style={{ minWidth: 220 }} />
      <button className="btn sm primary" disabled={!key.trim() || save.isPending} onClick={() => save.mutate(key.trim())}>Save key</button>
      {status?.configured && <button className="btn sm" disabled={clear.isPending} onClick={() => clear.mutate(undefined)}>Remove key</button>}
    </div>
  );
}

function MusicBrainzForm({ status, onSaved }: { status?: { usingDefault: boolean; baseUrl: string }; onSaved: () => void }) {
  const toast = useToast();
  const [url, setUrl] = useState("");
  const save = useMutate((baseUrl: string) => api("/music/musicbrainz", { method: "PUT", body: { baseUrl } }), {
    onSuccess: () => { setUrl(""); onSaved(); toast("ok", "MusicBrainz mirror saved"); },
    onError: (e) => toast("error", e.message),
  });
  const reset = useMutate(() => api("/music/musicbrainz", { method: "DELETE" }), {
    onSuccess: () => { onSaved(); toast("ok", "Reset to public MusicBrainz"); },
    onError: (e) => toast("error", e.message),
  });
  return (
    <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
      <input className="input" placeholder="Optional mirror URL (https://…)" value={url} onChange={(e) => setUrl(e.target.value)} style={{ minWidth: 220 }} />
      <button className="btn sm" disabled={!url.trim() || save.isPending} onClick={() => save.mutate(url.trim())}>Save URL</button>
      {status && !status.usingDefault && <button className="btn sm" disabled={reset.isPending} onClick={() => reset.mutate(undefined)}>Use public server</button>}
    </div>
  );
}

function CorrectionModal({ scanId, fileIds, onClose, onDone }: { scanId: string; fileIds: string[]; onClose: () => void; onDone: () => void }) {
  const toast = useToast();
  const [query, setQuery] = useState("");
  const debounced = useDebounced(query, 350);
  const [localMode, setLocalMode] = useState(false);
  const [artist, setArtist] = useState("");
  const [album, setAlbum] = useState("");
  const [titles, setTitles] = useState("");
  const search = useApi<{ albums: Array<{ musicbrainzId: string; title: string; artistName: string; year: number | null }> }>(
    ["music", "corrections", scanId, debounced],
    !localMode && debounced.trim().length >= 2 ? `/music/scans/${scanId}/corrections?query=${encodeURIComponent(debounced)}` : null,
  );
  const applyMb = useMutate(
    (releaseGroupId: string) => api(`/music/scans/${scanId}/corrections`, { method: "POST", body: { fileIds, releaseGroupId, reviewed: true } }),
    { invalidate: [["music"]], onSuccess: (r) => { toast("ok", `Matched ${(r as { matched?: number }).matched ?? 0} files`); onDone(); }, onError: (e) => toast("error", e.message) },
  );
  const applyLocal = useMutate(
    () => api(`/music/scans/${scanId}/corrections`, {
      method: "POST",
      body: {
        fileIds,
        reviewed: true,
        local: {
          artistName: artist.trim(),
          albumTitle: album.trim(),
          tracks: titles.split("\n").map((line) => ({ title: line.trim() })).filter((track) => track.title).map((track, index) => ({ ...track, number: index + 1 })),
        },
      },
    }),
    { invalidate: [["music"]], onSuccess: (r) => { toast("ok", `Matched ${(r as { matched?: number }).matched ?? 0} files`); onDone(); }, onError: (e) => toast("error", e.message) },
  );
  return (
    <Modal title={`Correct match (${fileIds.length} file${fileIds.length === 1 ? "" : "s"})`} onClose={onClose} wide>
      <div className="row" style={{ gap: 8, marginBottom: 12 }}>
        <button className={`btn sm ${!localMode ? "primary" : ""}`} onClick={() => setLocalMode(false)}>MusicBrainz album</button>
        <button className={`btn sm ${localMode ? "primary" : ""}`} onClick={() => setLocalMode(true)}>Enter local metadata</button>
      </div>
      {!localMode ? (
        <>
          <input className="input" autoFocus placeholder="Search MusicBrainz release groups…" value={query} onChange={(e) => setQuery(e.target.value)} />
          <div style={{ marginTop: 10, maxHeight: 320, overflow: "auto" }}>
            {search.isFetching && <Loading rows={2} />}
            {(search.data?.albums ?? []).map((album) => (
              <div key={album.musicbrainzId} className="list-row">
                <div style={{ flex: 1, minWidth: 0 }}>
                  <div>{album.title}</div>
                  <div className="small muted">{album.artistName} · {album.year ?? "—"}</div>
                </div>
                <button className="btn sm primary" disabled={applyMb.isPending} onClick={() => applyMb.mutate(album.musicbrainzId)}>Use album</button>
              </div>
            ))}
          </div>
        </>
      ) : (
        <div className="col" style={{ gap: 10 }}>
          <div className="field"><label>Album artist</label><input className="input" value={artist} onChange={(e) => setArtist(e.target.value)} /></div>
          <div className="field"><label>Album</label><input className="input" value={album} onChange={(e) => setAlbum(e.target.value)} /></div>
          <div className="field">
            <label>Track titles (one per line, in order)</label>
            <textarea className="input" rows={6} value={titles} onChange={(e) => setTitles(e.target.value)} />
          </div>
          <div className="row" style={{ justifyContent: "flex-end", gap: 8 }}>
            <button className="btn" onClick={onClose}>Cancel</button>
            <button className="btn primary" disabled={!artist.trim() || !album.trim() || !titles.trim() || applyLocal.isPending} onClick={() => applyLocal.mutate(undefined)}>Save correction</button>
          </div>
        </div>
      )}
    </Modal>
  );
}
