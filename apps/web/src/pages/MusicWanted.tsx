import { useEffect, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { navigate } from "../App.js";
import { IconCloudDownload, IconPlay, IconRefresh } from "../components/icons.js";
import { Badge, Loading, PageHead, Panel, useToast } from "../components/ui.js";

interface WantedAlbum {
  id: string;
  title: string;
  artistId: string;
  artistName: string;
  year: number | null;
  trackCount: number;
  fileCount: number;
  status: string;
}
interface Preferences {
  allowLossless: boolean;
  minBitrate: number;
  preferredFormats: string[];
  downloadSource: string;
  scheduleEnabled: boolean;
  scheduleIntervalHours: number;
  scheduleMode: string;
}

export function MusicWantedPage({ canManage }: { canManage: boolean }) {
  const toast = useToast();
  const wanted = useApi<{ items: WantedAlbum[]; total: number }>(["music", "wanted"], "/music/wanted?limit=200");
  const prefsQuery = useApi<{ preferences: Preferences }>(["music", "preferences"], "/music/preferences");
  const [form, setForm] = useState<Preferences | null>(null);
  useEffect(() => {
    if (prefsQuery.data?.preferences) setForm(prefsQuery.data.preferences);
  }, [prefsQuery.data]);
  const save = useMutate(
    (patch: Partial<Preferences>) => api("/music/preferences", { method: "PUT", body: patch }),
    { invalidate: [["music", "preferences"]], onSuccess: () => toast("ok", "Music preferences saved"), onError: (e) => toast("error", e.message) },
  );
  const acquire = useMutate(
    (albumId: string) => api(`/music/albums/${albumId}/acquire`, { method: "POST", body: { reviewed: true } }),
    { invalidate: [["music", "wanted"], ["music", "acquisitions"]], onSuccess: () => toast("ok", "Album download queued"), onError: (e) => toast("error", e.message) },
  );
  const runWanted = useMutate(
    () => api("/music/schedule/run", { method: "POST", body: {} }),
    { invalidate: [["music", "wanted"], ["music", "acquisitions"]], onSuccess: (result) => toast("ok", `Wanted run: ${(result as { wanted?: number }).wanted ?? 0} missing albums, ${(result as { queued?: number }).queued ?? 0} queued`), onError: (e) => toast("error", e.message) },
  );

  return (
    <>
      <PageHead
        title="Music wanted"
        sub="Monitored albums with no imported files, plus acquisition preferences"
        actions={
          <div className="row" style={{ gap: 8 }}>
            {canManage && <button className="btn" disabled={runWanted.isPending} onClick={() => runWanted.mutate(undefined)}><IconPlay size={14} /> Run wanted now</button>}
            <button className="btn" onClick={() => void wanted.refetch()}><IconRefresh size={14} /> Refresh</button>
          </div>
        }
      />
      <div className="col" style={{ gap: 16 }}>
        <Panel title={`Wanted albums (${wanted.data?.total ?? 0})`}>
          {wanted.isLoading ? <Loading /> : (wanted.data?.items ?? []).length === 0 ? (
            <div className="empty small">Every monitored album has at least one imported file.</div>
          ) : (
            <table className="table">
              <thead><tr><th>Artist</th><th>Album</th><th>Year</th><th>Tracks</th><th>Files</th><th>Status</th><th></th></tr></thead>
              <tbody>
                {wanted.data!.items.map((album) => (
                  <tr key={album.id}>
                    <td><button className="linklike" onClick={() => navigate(`/music/artists/${album.artistId}`)}>{album.artistName}</button></td>
                    <td><button className="linklike" onClick={() => navigate(`/music/albums/${album.id}`)}>{album.title}</button></td>
                    <td>{album.year ?? "—"}</td>
                    <td>{album.trackCount}</td>
                    <td>{album.fileCount}</td>
                    <td><Badge tone="warn">Missing</Badge></td>
                    <td>
                      {canManage && (
                        <button className="btn sm" disabled={acquire.isPending} onClick={() => acquire.mutate(album.id)}>
                          <IconCloudDownload size={13} /> Download
                        </button>
                      )}
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          )}
        </Panel>

        <Panel title="Audio preferences">
          {!form ? <Loading rows={2} /> : (
            <div className="col" style={{ gap: 12 }}>
              <label className="row" style={{ gap: 8 }}>
                <input type="checkbox" checked={form.allowLossless} disabled={!canManage} onChange={(e) => setForm({ ...form, allowLossless: e.target.checked })} />
                Allow lossless sources
              </label>
              <div className="row" style={{ gap: 12, flexWrap: "wrap" }}>
                <div className="field">
                  <label>Minimum bitrate (kbps, 0 = any)</label>
                  <input className="input" type="number" min={0} max={320} value={form.minBitrate} disabled={!canManage} onChange={(e) => setForm({ ...form, minBitrate: Number(e.target.value) })} style={{ width: 140 }} />
                </div>
                <div className="field">
                  <label>Preferred formats (comma separated)</label>
                  <input className="input" value={form.preferredFormats.join(", ")} disabled={!canManage} onChange={(e) => setForm({ ...form, preferredFormats: e.target.value.split(",").map((v) => v.trim()).filter(Boolean) })} style={{width: 240}} />
                </div>
                <div className="field">
                  <label>Download source</label>
                  <select className="select" value={form.downloadSource} disabled={!canManage} onChange={(e) => setForm({ ...form, downloadSource: e.target.value })} style={{ width: 180 }}>
                    <option value="automatic">Automatic (Tidal → YouTube)</option>
                    <option value="tidal">Tidal only</option>
                    <option value="youtube">YouTube only</option>
                  </select>
                </div>
              </div>
              <div className="row" style={{ gap: 12, flexWrap: "wrap", alignItems: "flex-end" }}>
                <label className="row" style={{ gap: 8 }}>
                  <input type="checkbox" checked={form.scheduleEnabled} disabled={!canManage} onChange={(e) => setForm({ ...form, scheduleEnabled: e.target.checked })} />
                  Wanted schedule enabled
                </label>
                <div className="field">
                  <label>Interval (hours)</label>
                  <input className="input" type="number" min={1} max={168} value={form.scheduleIntervalHours} disabled={!canManage} onChange={(e) => setForm({ ...form, scheduleIntervalHours: Number(e.target.value) })} style={{ width: 120 }} />
                </div>
                <div className="field">
                  <label>Mode</label>
                  <select className="select" value={form.scheduleMode} disabled={!canManage} onChange={(e) => setForm({ ...form, scheduleMode: e.target.value })} style={{ width: 150 }}>
                    <option value="search">Search only</option>
                    <option value="download">Search and download</option>
                  </select>
                </div>
              </div>
              {canManage && (
                <div>
                  <button
                    className="btn primary"
                    disabled={save.isPending}
                    onClick={() => save.mutate({
                      allowLossless: form.allowLossless,
                      minBitrate: form.minBitrate,
                      preferredFormats: form.preferredFormats,
                      downloadSource: form.downloadSource,
                      scheduleEnabled: form.scheduleEnabled,
                      scheduleIntervalHours: form.scheduleIntervalHours,
                      scheduleMode: form.scheduleMode,
                    })}
                  >
                    Save preferences
                  </button>
                </div>
              )}
            </div>
          )}
        </Panel>
      </div>
    </>
  );
}
