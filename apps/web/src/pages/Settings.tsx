import { useEffect, useMemo, useRef, useState, type ChangeEvent } from "react";
import { api, formatBytes, useApi, useMutate, type HealthResponse, type LibraryItem, type VpnStatus } from "../api.js";
import { navigate } from "../App.js";
import { IconCheck, IconPlus, IconRefresh, IconShield, IconX } from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, Modal, PageHead, Panel, StatusDot, Tabs, TimeAgo, useDebounced, useToast } from "../components/ui.js";
import { PathInput } from "../components/FileBrowser.js";
import { TidalSettings } from "../components/TidalSettings.js";
import { useModules, useModuleEnabled, type ModuleId, type ModulesResponse } from "../modules.js";

const SECTIONS = [
  { id: "general", label: "General" },
  { id: "media", label: "Media Management" },
  { id: "quality", label: "Quality" },
  { id: "clients", label: "Download Clients" },
  { id: "vpn", label: "VPN", module: "vpn" },
  { id: "metadata", label: "Metadata" },
  { id: "subtitles", label: "Subtitles", module: "subtitles" },
  { id: "music", label: "Music", module: "music" },
  { id: "automation", label: "Automation" },
  { id: "notifications", label: "Notifications" },
  { id: "media-analysis", label: "Media Analysis" },
  { id: "transcoding", label: "Transcoding" },
  { id: "storage", label: "Storage" },
  { id: "import", label: "Import & Migration" },
  { id: "import-lists", label: "Import Lists" },
  { id: "media-servers", label: "Media Servers" },
  { id: "users", label: "Users & Security" },
  { id: "modules", label: "Modules" },
  { id: "system", label: "System" },
] as const;

type SectionId = (typeof SECTIONS)[number]["id"];

export function SettingsPage({ section, user }: { section: string; user: { id: string; username: string; role: string } }) {
  const { modules } = useModules();
  const visible = SECTIONS.filter((entry) => !("module" in entry) || modules.find((module) => module.id === entry.module)?.enabled);
  const current = (visible.find((s) => s.id === section)?.id ?? "general") as SectionId;
  const currentLabel = visible.find((entry) => entry.id === current)?.label ?? "General";
  return (
    <>
      <PageHead eyebrow="Configuration" title="Settings" sub={`${currentLabel} · Everything is in one place — no hunting across five apps`} />
      <div className="settings-switcher">
        <label>
          <span className="settings-switcher-label">Settings section</span>
          <select className="select" value={current} onChange={(event) => navigate(`/settings/${event.target.value}`)}>
            {visible.map((entry) => <option key={entry.id} value={entry.id}>{entry.label}</option>)}
          </select>
        </label>
        <details className="settings-browser">
          <summary>Browse all sections</summary>
          <div className="settings-browser-grid">
            {visible.map((entry) => (
              <button key={entry.id} className={`settings-section-link ${current === entry.id ? "active" : ""}`} onClick={() => navigate(`/settings/${entry.id}`)}>
                {entry.label}
              </button>
            ))}
          </div>
        </details>
      </div>
      <div className="settings-layout">
        <div className="settings-content">
          {current === "general" && <GeneralSection />}
          {current === "media" && <MediaSection />}
          {current === "quality" && <QualitySection />}
          {current === "clients" && <ClientsSection />}
          {current === "vpn" && <VpnSection />}
          {current === "metadata" && <MetadataSection />}
          {current === "subtitles" && <SubtitlesSection />}
          {current === "music" && <MusicSection />}
          {current === "automation" && <AutomationSection />}
          {current === "notifications" && <NotificationsSection />}
          {current === "media-analysis" && <MediaAnalysisSection />}
          {current === "transcoding" && <TranscodingSection />}
          {current === "storage" && <StorageSection />}
          {current === "import" && <ImportSection />}
          {current === "import-lists" && <ImportListsSection />}
          {current === "media-servers" && <MediaServersSection />}
          {current === "users" && <UsersSection user={user} />}
          {current === "modules" && <ModulesSection />}
          {current === "system" && <SystemSection />}
        </div>
      </div>
    </>
  );
}

type Settings = Record<string, any>;

function useSettings() {
  const query = useApi<Settings>(["settings"], "/settings");
  const toast = useToast();
  const save = useMutate(async (patch: Record<string, unknown>) => api<Settings>("/settings", { method: "PATCH", body: patch }), {
    invalidate: [["settings"]],
    onSuccess: () => toast("ok", "Settings saved"),
    onError: (e) => toast("error", e.message),
  });
  return { settings: query.data, save, loading: query.isLoading };
}

function GeneralSection() {
  const { settings, save, loading } = useSettings();
  const [name, setName] = useState<string | null>(null);
  if (loading || !settings) return <Loading />;
  return (
    <Panel title="General">
      <div className="form-row">
        <div className="field">
          <label>Instance name</label>
          <input className="input" value={name ?? settings.instanceName} onChange={(e) => setName(e.target.value)} />
        </div>
        <div className="field">
          <label>Theme</label>
          <select className="select" value={settings.theme} onChange={(e) => save.mutate({ theme: e.target.value })}>
            <option value="dark">Dark</option>
            <option value="light">Light</option>
            <option value="system">System</option>
          </select>
        </div>
      </div>
      <div className="form-row">
        <div className="field">
          <label>Date format</label>
          <select className="select" value={settings.dateFormat} onChange={(e) => save.mutate({ dateFormat: e.target.value })}>
            <option value="iso">ISO (2024-12-31)</option>
            <option value="us">US (12/31/2024)</option>
            <option value="eu">EU (31/12/2024)</option>
          </select>
        </div>
        <div className="field">
          <label>Worker concurrency</label>
          <input className="input" type="number" min={1} max={32} defaultValue={settings.jobs.workerCount} onBlur={(e) => save.mutate({ jobs: { workerCount: Number(e.target.value) } })} />
          <span className="hint">Takes effect after restart.</span>
        </div>
      </div>
      <label className="checkbox">
        <input
          type="checkbox"
          checked={settings.backups?.enabled ?? false}
          onChange={(e) => save.mutate({ backups: { ...settings.backups, enabled: e.target.checked } })}
        />
        Enable scheduled database backups
      </label>
      <div className="form-row" style={{ marginTop: 8 }}>
        <div className="field">
          <label>Backup interval (hours)</label>
          <input
            className="input"
            type="number"
            min={1}
            defaultValue={settings.backups?.intervalHours ?? 24}
            disabled={!settings.backups?.enabled}
            onBlur={(e) => save.mutate({ backups: { ...settings.backups, intervalHours: Number(e.target.value) } })}
          />
        </div>
        <div className="field">
          <label>Backups to keep</label>
          <input
            className="input"
            type="number"
            min={1}
            defaultValue={settings.backups?.retention ?? 7}
            disabled={!settings.backups?.enabled}
            onBlur={(e) => save.mutate({ backups: { ...settings.backups, retention: Number(e.target.value) } })}
          />
        </div>
      </div>
      <div className="form-actions">
        <button className="btn primary" disabled={name === null} onClick={() => { save.mutate({ instanceName: name }); setName(null); }}>Save</button>
      </div>
    </Panel>
  );
}

type RootCapabilities = {
  exists: boolean;
  readable: boolean;
  writable: boolean;
  executable: boolean;
  hardlink: boolean;
  rename: boolean;
  symlink: boolean;
  error?: string;
};

type RootFolderRow = {
  id: string;
  path: string;
  category: string;
  freeSpaceMinGb: number | null;
  quotaGb: number | null;
  namingPreset: string | null;
  capabilities: RootCapabilities | null;
};

function capabilityWarning(capabilities: RootCapabilities | null): string | null {
  if (!capabilities) return null;
  if (!capabilities.exists) return "Root folder is not reachable";
  if (!capabilities.writable || !capabilities.executable) return "Root folder is not writable/traversable by Whydah";
  if (!capabilities.hardlink) return "Hardlinks are unavailable; imports will copy and use extra space";
  if (!capabilities.symlink) return "Symlinks are unavailable; symlinked media may be skipped";
  if (!capabilities.rename) return "Atomic rename is unavailable; imports may be slower";
  return null;
}

function MediaSection() {
  const toast = useToast();
  const animeEnabled = useModuleEnabled("anime");
  const roots = useApi<RootFolderRow[]>(["root-folders"], "/config/root-folders");
  const naming = useApi<Record<string, unknown>[]>(["naming-configs"], "/config/naming");
  const [editingNaming, setEditingNaming] = useState<Record<string, unknown> | null>(null);
  const [overlayOptions, setOverlayOptions] = useState({ resolution: true, hdr: true, audio: true, codec: true, position: "top-right", size: "normal", rating: "none" });
  const [overlayConfirm, setOverlayConfirm] = useState(false);
  const preview = useApi<{ movie: { relativePath: string }; episode: { relativePath: string } }>(["naming-preview"], "/import/naming/preview");
  const [form, setForm] = useState({ path: "", category: "mixed", freeSpaceMinGb: "", quotaGb: "", namingPreset: "plex" });
  const addRoot = useMutate(async () => api<{ id: string; capabilities: RootCapabilities }>("/config/root-folders", { method: "POST", body: { path: form.path, category: form.category, freeSpaceMinGb: form.freeSpaceMinGb ? Number(form.freeSpaceMinGb) : null, quotaGb: form.quotaGb ? Number(form.quotaGb) : null, namingPreset: form.namingPreset } }), {
    invalidate: [["root-folders"], ["naming-preview"]],
    onSuccess: (result) => {
      const warning = capabilityWarning(result.capabilities);
      toast(warning ? "info" : "ok", warning ? `Root folder added — ${warning}` : "Root folder added");
      setForm({ ...form, path: "" });
    },
    onError: (e) => toast("error", e.message),
  });
  const removeRoot = useMutate(async (id: string) => api(`/config/root-folders/${id}`, { method: "DELETE" }), { invalidate: [["root-folders"]] });
  const applyOverlays = useMutate(async () => api("/library/overlays", { method: "POST", body: overlayOptions }), {
    onSuccess: () => { setOverlayConfirm(false); toast("ok", "Poster overlay job queued — progress appears in Jobs"); },
    onError: (e) => toast("error", e.message),
  });
  const fetchRatings = useMutate(async () => api("/library/backfill-ratings", { method: "POST" }), {
    onSuccess: () => toast("ok", "Rating fetch queued — requires WHYDAH_OMDB_KEY"),
    onError: (e) => toast("error", e.message),
  });
  const saveRoot = useMutate(
    async (vars: { row: RootFolderRow; namingPreset: string }) =>
      api<{ id: string; capabilities: RootCapabilities }>("/config/root-folders", {
        method: "POST",
        body: {
          id: vars.row.id,
          path: vars.row.path,
          category: vars.row.category,
          freeSpaceMinGb: vars.row.freeSpaceMinGb,
          quotaGb: vars.row.quotaGb,
          namingPreset: vars.namingPreset,
        },
      }),
    {
      invalidate: [["root-folders"], ["naming-preview"]],
      onSuccess: (result) => {
        const warning = capabilityWarning(result.capabilities);
        toast(warning ? "info" : "ok", warning ? `Naming preset updated — ${warning}` : "Naming preset updated — applies to future imports");
      },
      onError: (e) => toast("error", e.message),
    },
  );
  const presets = useMemo(() => {
    const byPreset = new Map<string, string>();
    for (const config of naming.data ?? []) {
      const preset = String(config.preset ?? "");
      if (preset && !byPreset.has(preset)) byPreset.set(preset, String(config.name ?? preset));
    }
    return [...byPreset.entries()].map(([value, label]) => ({ value, label }));
  }, [naming.data]);
  const syncRoot = useMutate(
    async (id: string) => api<{ jobId: string | null }>(`/library-sync/${id}`, { method: "POST", body: {} }),
    { invalidate: [["jobs"]], onSuccess: () => toast("ok", "Library scan queued — progress is in Jobs"), onError: (e) => toast("error", e.message) },
  );

  return (
    <>
      <Panel title="Root folders" flush>
        {(roots.data ?? []).length === 0 ? <Empty title="No root folders">Add the paths where your library lives (inside the container).</Empty> : (
          <table className="table">
            <thead><tr><th>Path</th><th>Category</th><th>Filesystem</th><th>Min free</th><th>Quota</th><th>Naming preset</th><th></th></tr></thead>
            <tbody>{roots.data!.map((r) => (
              <tr key={r.id}>
                <td className="mono small">{r.path}</td>
                <td><Badge>{r.category}</Badge></td>
                <td className="small">
                  {!r.capabilities ? <span className="dim">Not checked</span> : (
                    <div className="row" style={{ gap: 4, flexWrap: "wrap" }}>
                      <Badge tone={r.capabilities.exists && r.capabilities.writable ? "ok" : "danger"}>{r.capabilities.exists ? "online" : "offline"}</Badge>
                      <Badge tone={r.capabilities.hardlink ? "ok" : "warn"}>{r.capabilities.hardlink ? "hardlink" : "copy-only"}</Badge>
                      {!r.capabilities.symlink && <Badge tone="warn">no symlinks</Badge>}
                    </div>
                  )}
                </td>
                <td className="num">{r.freeSpaceMinGb ? `${r.freeSpaceMinGb} GB` : "—"}</td>
                <td className="num">{r.quotaGb ? `${r.quotaGb} GB` : "—"}</td>
                <td>
                  <select
                    className="select"
                    style={{ height: 26, width: 140 }}
                    value={r.namingPreset ?? "plex"}
                    onChange={(e) => saveRoot.mutate({ row: r, namingPreset: e.target.value })}
                  >
                    {presets.map((preset) => (
                      <option key={preset.value} value={preset.value}>{preset.label}</option>
                    ))}
                    {!presets.some((preset) => preset.value === (r.namingPreset ?? "plex")) && (
                      <option value={r.namingPreset ?? "plex"}>{r.namingPreset ?? "Plex"}</option>
                    )}
                  </select>
                </td>
                <td className="right">
                  <div className="row" style={{ justifyContent: "flex-end" }}>
                    <button className="btn sm" onClick={() => syncRoot.mutate(r.id)}>Scan &amp; import</button>
                    <button className="btn sm ghost" onClick={() => removeRoot.mutate(r.id)}>Remove</button>
                  </div>
                </td>
              </tr>
            ))}</tbody>
          </table>
        )}
        <div className="row" style={{ padding: 12, borderTop: "1px solid var(--border)", gap: 8 }}>
          <div style={{ flex: 1, minWidth: 260 }}>
            <PathInput mode="folder" placeholder="/media/movies (absolute path inside container)" value={form.path} onChange={(path) => setForm({ ...form, path })} />
          </div>
          <select className="select" style={{ width: 120 }} value={form.category} onChange={(e) => setForm({ ...form, category: e.target.value })}>
            <option value="mixed">Mixed</option>
            <option value="movies">Movies</option>
            <option value="series">TV Shows</option>
            {animeEnabled && <option value="anime">Anime</option>}
          </select>
          <select className="select" style={{ width: 140 }} value={form.namingPreset} onChange={(e) => setForm({ ...form, namingPreset: e.target.value })}>
            {(presets.length ? presets : [{ value: "plex", label: "Plex" }]).map((preset) => (
              <option key={preset.value} value={preset.value}>{preset.label}</option>
            ))}
          </select>
          <button className="btn" disabled={!form.path} onClick={() => addRoot.mutate(undefined)}><IconPlus size={13} /> Add</button>
        </div>
      </Panel>
      <div style={{ height: 16 }} />
      <div style={{ height: 16 }} />
      <ImportMonitoringPanel />
      <Panel
        title="Naming preview"
        actions={<Badge>{preview.data ? "live" : "—"}</Badge>}
      >
        <p className="hint" style={{ marginTop: 0 }}>
          Each root folder picks a preset above. Presets are fully editable below; changes affect future
          imports and manual imports, not files already in the library.
        </p>
        <div className="col" style={{ gap: 10 }}>
          <div>
            <div className="small dim">Movie</div>
            <div className="mono small">{preview.data?.movie.relativePath ?? "…"}</div>
          </div>
          <div>
            <div className="small dim">Episode</div>
            <div className="mono small">{preview.data?.episode.relativePath ?? "…"}</div>
          </div>
        </div>
        <div className="section-title">Templates</div>
        <table className="table compact">
          <thead><tr><th>Preset</th><th>Movie file</th><th>Episode file</th><th></th></tr></thead>
          <tbody>{(naming.data ?? []).map((n) => (
            <tr key={String(n.id)}>
              <td>{String(n.name)}</td>
              <td className="mono small truncate" style={{ maxWidth: 300 }}>{String(n.movie_file)}</td>
              <td className="mono small truncate" style={{ maxWidth: 300 }}>{String(n.episode_file)}</td>
              <td className="right"><button className="btn sm" onClick={() => setEditingNaming(n)}>Edit</button></td>
            </tr>
          ))}</tbody>
        </table>
      </Panel>
      {editingNaming && (
        <NamingEditModal
          config={editingNaming}
          onClose={() => setEditingNaming(null)}
          onSaved={() => { setEditingNaming(null); void naming.refetch(); void preview.refetch(); }}
        />
      )}
    </>
  );
}

function NamingEditModal({
  config,
  onClose,
  onSaved,
}: {
  config: Record<string, unknown>;
  onClose: () => void;
  onSaved: () => void;
}) {
  const toast = useToast();
  const [form, setForm] = useState({
    name: String(config.name ?? ""),
    movieFolder: String(config.movie_folder ?? ""),
    movieFile: String(config.movie_file ?? ""),
    editionSuffix: String(config.edition_suffix ?? ""),
    seriesFolder: String(config.series_folder ?? ""),
    seasonFolder: String(config.season_folder ?? ""),
    episodeFile: String(config.episode_file ?? ""),
    multiEpisodeFile: String(config.multi_episode_file ?? ""),
    specialsFolder: String(config.specials_folder ?? ""),
  });
  const set = (key: keyof typeof form) => (e: ChangeEvent<HTMLInputElement>) => setForm({ ...form, [key]: e.target.value });
  const save = useMutate(
    async () =>
      api("/config/naming", {
        method: "POST",
        body: { id: String(config.id), preset: String(config.preset ?? "custom"), ...form },
      }),
    {
      onSuccess: () => { toast("ok", "Naming preset saved"); onSaved(); },
      onError: (e) => toast("error", e.message),
    },
  );
  return (
    <Modal
      title={`Edit naming preset — ${String(config.name ?? "")}`}
      onClose={onClose}
      wide
      footer={
        <>
          <button className="btn" onClick={onClose}>Cancel</button>
          <button className="btn primary" disabled={!form.name.trim() || save.isPending} onClick={() => save.mutate(undefined)}>
            Save preset
          </button>
        </>
      }
    >
      <p className="hint" style={{ marginBottom: 12 }}>
        Templates accept <code>{"{Token}"}</code> placeholders and optional <code>[...]</code> groups that
        disappear when empty. Useful tokens: <code>{"{Movie Title}"}</code>, <code>{"{Series Title}"}</code>,{" "}
        <code>{"{Release Year}"}</code>, <code>{"{Edition}"}</code>, <code>{"{Quality Full}"}</code>,{" "}
        <code>{"{season:00}"}</code>, <code>{"{episode:00}"}</code>, <code>{"{Episode Title}"}</code>,{" "}
        <code>{"{TmdbTag}"}</code>, <code>{"{TvdbTag}"}</code>, <code>{"{Video Format}"}</code>{" "}
        (e.g. <code>1080p SDR</code>), <code>{"{Resolution}"}</code>, <code>{"{Dynamic Range}"}</code>,{" "}
        <code>{"{Video Codec}"}</code>, <code>{"{Audio Codec}"}</code>.
      </p>
      <div className="form-row">
        <div className="field"><label>Preset name</label><input className="input" value={form.name} onChange={set("name")} /></div>
        <div className="field"><label>Type</label><input className="input" value={String(config.preset ?? "custom")} disabled /></div>
      </div>
      <div className="form-row">
        <div className="field"><label>Movie folder</label><input className="input" value={form.movieFolder} onChange={set("movieFolder")} /></div>
        <div className="field"><label>Movie file</label><input className="input" value={form.movieFile} onChange={set("movieFile")} /></div>
      </div>
      <div className="field"><label>Edition suffix</label><input className="input" value={form.editionSuffix} onChange={set("editionSuffix")} /></div>
      <div className="form-row">
        <div className="field"><label>Series folder</label><input className="input" value={form.seriesFolder} onChange={set("seriesFolder")} /></div>
        <div className="field"><label>Season folder</label><input className="input" value={form.seasonFolder} onChange={set("seasonFolder")} /></div>
      </div>
      <div className="field"><label>Episode file</label><input className="input" value={form.episodeFile} onChange={set("episodeFile")} /></div>
      <div className="field"><label>Multi-episode file</label><input className="input" value={form.multiEpisodeFile} onChange={set("multiEpisodeFile")} /></div>
      <div className="field"><label>Specials folder</label><input className="input" value={form.specialsFolder} onChange={set("specialsFolder")} /></div>
    </Modal>
  );
}

function ImportMonitoringPanel() {
  const { settings, save, loading } = useSettings();
  const toast = useToast();
  const [confirming, setConfirming] = useState(false);
  const [busy, setBusy] = useState(false);
  const [overlayOptions, setOverlayOptions] = useState({ resolution: true, hdr: true, audio: true, codec: true, position: "top-right", size: "normal", rating: "none" });
  const [overlayConfirm, setOverlayConfirm] = useState(false);
  const applyOverlays = useMutate(async () => api("/library/overlays", { method: "POST", body: overlayOptions }), {
    onSuccess: () => { setOverlayConfirm(false); toast("ok", "Poster overlay job queued — progress appears in Jobs"); },
    onError: (e) => toast("error", e.message),
  });
  const fetchRatings = useMutate(async () => api("/library/backfill-ratings", { method: "POST" }), {
    onSuccess: () => toast("ok", "Rating fetch queued — requires WHYDAH_OMDB_KEY"),
    onError: (e) => toast("error", e.message),
  });
  if (loading || !settings) return <Loading rows={2} />;
  const policy = (settings.library?.importMonitoring ?? "airing") as "unmonitored" | "airing" | "monitored";
  const apply = async () => {
    setBusy(true);
    try {
      const result = await api<{ total: number; monitored: number; unmonitored: number }>("/library/apply-monitoring-policy", {
        method: "POST",
        body: { policy },
      });
      toast("ok", `Applied to ${result.total} items · ${result.monitored} monitored, ${result.unmonitored} unmonitored`);
      setConfirming(false);
    } catch (err) {
      toast("error", (err as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <>
      <Panel title="Import monitoring">
        <div className="form-row">
          <div className="field">
            <label>When a scan discovers a new title</label>
            <select className="select" value={policy} onChange={(e) => save.mutate({ library: { importMonitoring: e.target.value } })}>
              <option value="airing">Monitor returning series only (recommended)</option>
              <option value="unmonitored">Leave everything unmonitored</option>
              <option value="monitored">Monitor everything</option>
            </select>
            <span className="hint">
              Titles already in Whydah keep their current state. This applies to Movies, TV Shows and Anime added by library scans/imports.
            </span>
          </div>
          <div className="field">
            <label>Existing library</label>
            <button className="btn" disabled={busy} onClick={() => setConfirming(true)}>Apply this policy to all items…</button>
            <span className="hint">Re-evaluates monitoring for every item. Files are never touched.</span>
          </div>
        </div>
      </Panel>
      <Panel title="Library scanning">
        <div className="form-row">
          <div className="field">
            <label className="checkbox">
              <input
                type="checkbox"
                checked={settings.scanning?.followSymlinks ?? false}
                onChange={(e) => save.mutate({ scanning: { followSymlinks: e.target.checked } })}
              />
              Follow symlinked files and folders
            </label>
            <span className="hint">
              Enable for symlink-heavy NAS/mergerfs layouts. Disabled by default to avoid loops and duplicate paths.
            </span>
          </div>
          <div className="field">
            <label>Reconciliation interval (minutes)</label>
            <input
              className="input"
              type="number"
              min={15}
              defaultValue={settings.scanning?.reconciliationIntervalMin ?? 360}
              onBlur={(e) => save.mutate({ scanning: { reconciliationIntervalMin: Number(e.target.value) } })}
            />
            <span className="hint">
              Scheduled re-scan for network mounts where filesystem notifications are unreliable. Default 360 minutes.
            </span>
          </div>
        </div>
        <div className="form-row">
          <div className="field">
            <label>Discovery batch size</label>
            <input
              className="input"
              type="number"
              min={50}
              defaultValue={settings.scanning?.discoveryBatchSize ?? 500}
              onBlur={(e) => save.mutate({ scanning: { discoveryBatchSize: Number(e.target.value) } })}
            />
            <span className="hint">Files written per database batch during scans.</span>
          </div>
        </div>
      </Panel>
      <Panel title="Poster overlays" actions={<div className="row" style={{ gap: 6 }}><button className="btn sm" onClick={() => fetchRatings.mutate(undefined)} disabled={fetchRatings.isPending}>Fetch IMDb/RT ratings</button><button className="btn sm primary" onClick={() => setOverlayConfirm(true)}>Apply to library…</button></div>}>
        <div className="row" style={{ gap: 16, flexWrap: "wrap" }}>
          <label className="checkbox small"><input type="checkbox" checked={overlayOptions.resolution} onChange={(e) => setOverlayOptions({ ...overlayOptions, resolution: e.target.checked })} />Resolution</label>
          <label className="checkbox small"><input type="checkbox" checked={overlayOptions.hdr} onChange={(e) => setOverlayOptions({ ...overlayOptions, hdr: e.target.checked })} />HDR / DV</label>
          <label className="checkbox small"><input type="checkbox" checked={overlayOptions.audio} onChange={(e) => setOverlayOptions({ ...overlayOptions, audio: e.target.checked })} />Audio</label>
          <label className="checkbox small"><input type="checkbox" checked={overlayOptions.codec} onChange={(e) => setOverlayOptions({ ...overlayOptions, codec: e.target.checked })} />Video codec</label>
          <select className="select" style={{ width: 130, height: 26 }} value={overlayOptions.position} onChange={(e) => setOverlayOptions({ ...overlayOptions, position: e.target.value })}>
            <option value="top-right">Top right</option><option value="top-left">Top left</option><option value="bottom-right">Bottom right</option><option value="bottom-left">Bottom left</option>
          </select>
          <select className="select" style={{ width: 105, height: 26 }} value={overlayOptions.size} onChange={(e) => setOverlayOptions({ ...overlayOptions, size: e.target.value })}>
            <option value="small">Small</option><option value="normal">Normal</option><option value="large">Large</option>
          </select>
          <select className="select" style={{ width: 160, height: 26 }} value={overlayOptions.rating} onChange={(e) => setOverlayOptions({ ...overlayOptions, rating: e.target.value })}>
            <option value="none">No rating</option><option value="tmdb">TMDB</option><option value="imdb">IMDb</option><option value="rt">Rotten Tomatoes</option>
          </select>
        </div>
        <span className="hint">Badges are rendered on every poster using real media analysis and written as poster.jpg beside the media. Existing custom posters are kept. IMDb and Rotten Tomatoes scores require a free OMDb API key in WHYDAH_OMDB_KEY; TMDB ratings work without it.</span>
      </Panel>
      {overlayConfirm && <ConfirmDialog title="Apply poster overlays to the library?" message="This renders overlay badges onto every movie, series and anime poster. It can take several minutes and runs as a background job." confirmLabel="Queue overlay job" onConfirm={() => applyOverlays.mutate(undefined)} onCancel={() => setOverlayConfirm(false)} />}
      <Panel title="Movie availability">
        <div className="field" style={{ maxWidth: 420 }}>
          <label>When automatic search may look for a movie</label>
          <select
            className="select"
            value={settings?.library?.minimumAvailability ?? "released"}
            onChange={(e) => save.mutate({ library: { minimumAvailability: e.target.value } })}
          >
            <option value="announced">Announced — as soon as it is added</option>
            <option value="inCinemas">In cinemas — theatrical release date</option>
            <option value="released">Released — digital or physical release</option>
          </select>
          <span className="hint">Manual searches and grabs are always allowed. Movies with no known release dates are not blocked.</span>
        </div>
      </Panel>
      {confirming && (
        <ConfirmDialog
          title="Apply monitoring policy?"
          danger
          confirmLabel={busy ? "Applying…" : "Apply to library"}
          message={
            policy === "unmonitored"
              ? "All movies, TV shows and anime become unmonitored. Files and episodes are untouched."
              : policy === "monitored"
                ? "All movies, TV shows and anime become monitored, including ended shows already on disk. Files are untouched."
                : "Movies become unmonitored. TV shows and anime remain monitored only if they are still airing or have future episodes. Files are untouched."
          }
          onConfirm={() => { if (!busy) void apply(); }}
          onCancel={() => setConfirming(false)}
        />
      )}
    </>
  );
}

interface TranscodeProfileRow {
  id: string;
  name: string;
  videoCodec: "h264" | "hevc" | "av1";
  resolution: "source" | "2160p" | "1440p" | "1080p" | "720p" | "480p";
  rateControl: "bitrate" | "quality";
  videoBitrateKbps: number | null;
  quality: number | null;
  preset: "fast" | "medium" | "slow";
  audioMode: "copy" | "aac" | "opus";
  audioBitrateKbps: number | null;
  hardware: "auto" | "cpu" | "nvenc" | "qsv" | "vaapi";
  assignedCount?: number;
}

interface TranscodeDraft {
  id?: string;
  name: string;
  videoCodec: TranscodeProfileRow["videoCodec"];
  resolution: TranscodeProfileRow["resolution"];
  rateControl: TranscodeProfileRow["rateControl"];
  bitrateMbps: string;
  quality: string;
  preset: TranscodeProfileRow["preset"];
  audioMode: TranscodeProfileRow["audioMode"];
  audioBitrateKbps: string;
  hardware: TranscodeProfileRow["hardware"];
}

const EMPTY_TRANSCODE_DRAFT: TranscodeDraft = {
  name: "",
  videoCodec: "h264",
  resolution: "1080p",
  rateControl: "quality",
  bitrateMbps: "8",
  quality: "20",
  preset: "medium",
  audioMode: "copy",
  audioBitrateKbps: "192",
  hardware: "auto",
};

function transcodeRate(profile: TranscodeProfileRow): string {
  if (profile.rateControl === "bitrate") return `${((profile.videoBitrateKbps ?? 0) / 1000).toFixed(1)} Mbps`;
  return `CRF/CQ ${profile.quality ?? "—"}`;
}

function TranscodingSection() {
  const toast = useToast();
  const { settings, save, loading } = useSettings();
  const profiles = useApi<TranscodeProfileRow[]>(["transcode-profiles"], "/config/transcode-profiles");
  const [draft, setDraft] = useState<TranscodeDraft | null>(null);
  const [removing, setRemoving] = useState<TranscodeProfileRow | null>(null);
  const persist = useMutate(
    async (value: TranscodeDraft) =>
      api<TranscodeProfileRow>("/config/transcode-profiles", {
        method: "POST",
        body: {
          id: value.id,
          name: value.name.trim(),
          videoCodec: value.videoCodec,
          resolution: value.resolution,
          rateControl: value.rateControl,
          videoBitrateKbps: value.rateControl === "bitrate" ? Math.round(Number(value.bitrateMbps) * 1000) : null,
          quality: value.rateControl === "quality" ? Number(value.quality) : null,
          preset: value.preset,
          audioMode: value.audioMode,
          audioBitrateKbps: value.audioMode === "copy" ? null : Number(value.audioBitrateKbps),
          hardware: value.hardware,
        },
      }),
    {
      invalidate: [["transcode-profiles"], ["item"]],
      onSuccess: () => { setDraft(null); toast("ok", "Transcode profile saved"); },
      onError: (e) => toast("error", e.message),
    },
  );
  const remove = useMutate(async (id: string) => api(`/config/transcode-profiles/${id}`, { method: "DELETE" }), {
    invalidate: [["transcode-profiles"], ["item"]],
    onSuccess: () => { setRemoving(null); toast("ok", "Transcode profile deleted"); },
    onError: (e) => toast("error", e.message),
  });

  if (loading || !settings) return <Loading />;
  const edit = (profile: TranscodeProfileRow) => setDraft({
    id: profile.id,
    name: profile.name,
    videoCodec: profile.videoCodec,
    resolution: profile.resolution,
    rateControl: profile.rateControl,
    bitrateMbps: String((profile.videoBitrateKbps ?? 8000) / 1000),
    quality: String(profile.quality ?? (profile.videoCodec === "av1" ? 30 : 20)),
    preset: profile.preset,
    audioMode: profile.audioMode,
    audioBitrateKbps: String(profile.audioBitrateKbps ?? 192),
    hardware: profile.hardware,
  });

  return (
    <>
      <Panel
        title="Transcode profiles"
        flush
        actions={<button className="btn sm primary" onClick={() => setDraft({ ...EMPTY_TRANSCODE_DRAFT })}><IconPlus size={12} /> New profile</button>}
      >
        <p className="hint" style={{ margin: 0, padding: "10px 12px 0" }}>
          Assign a profile to a show, anime or movie on its detail page. Completed downloads are transcoded to MKV before import; the original stays in the download client for seeding. Existing items can be re-encoded in place from the detail page’s <strong>Transcode existing</strong> button.
        </p>
        {profiles.isLoading ? <Loading rows={2} /> : (profiles.data ?? []).length === 0 ? (
          <Empty title="No transcode profiles yet">
            Create a profile to define output codec, resolution, bitrate/quality, audio and hardware acceleration.
          </Empty>
        ) : (
          <div className="table-wrap" style={{ marginTop: 8 }}>
            <table className="table compact">
              <thead><tr><th>Name</th><th>Output</th><th>Rate</th><th>Audio</th><th>Hardware</th><th>Assigned</th><th></th></tr></thead>
              <tbody>{profiles.data!.map((profile) => (
                <tr key={profile.id}>
                  <td style={{ fontWeight: 500 }}>{profile.name}</td>
                  <td><Badge>{profile.videoCodec.toUpperCase()}</Badge> <span className="small muted">{profile.resolution === "source" ? "Source" : profile.resolution}</span></td>
                  <td className="small">{transcodeRate(profile)}</td>
                  <td className="small">{profile.audioMode === "copy" ? <span className="dim">Copy</span> : `${profile.audioMode.toUpperCase()} ${profile.audioBitrateKbps ?? ""}`}</td>
                  <td className="small">{profile.hardware === "auto" ? "Auto" : profile.hardware.toUpperCase()}</td>
                  <td className="small">{profile.assignedCount ? <Badge tone="accent">{profile.assignedCount}</Badge> : <span className="dim">0</span>}</td>
                  <td className="right"><div className="row" style={{ justifyContent: "flex-end", gap: 6 }}><button className="btn sm" onClick={() => edit(profile)}>Edit</button><button className="btn sm ghost" onClick={() => setRemoving(profile)}>Delete</button></div></td>
                </tr>
              ))}</tbody>
            </table>
          </div>
        )}
      </Panel>
      <Panel title="Transcode concurrency">
        <div className="form-row">
          <div className="field">
            <label>Maximum concurrent transcodes</label>
            <input
              className="input"
              type="number"
              min={1}
              max={8}
              defaultValue={settings.transcode?.concurrency ?? 1}
              onBlur={(e) => save.mutate({ transcode: { concurrency: Number(e.target.value) } })}
            />
            <span className="hint">Takes effect after restart. Keep at 1 on CPU-only systems to avoid saturating the host.</span>
          </div>
          <div className="field">
            <label>Output container</label>
            <input className="input" value="MKV (all audio, subtitles and attachments preserved)" readOnly />
          </div>
        </div>
      </Panel>
      {draft && (
        <Modal
          title={draft.id ? "Edit transcode profile" : "New transcode profile"}
          wide
          onClose={() => setDraft(null)}
          footer={<><button className="btn" onClick={() => setDraft(null)}>Cancel</button><button className="btn primary" disabled={!draft.name.trim() || persist.isPending} onClick={() => persist.mutate(draft)}>{persist.isPending ? "Saving…" : "Save"}</button></>}
        >
          <div className="field">
            <label>Name</label>
            <input className="input" autoFocus placeholder="e.g. 1080p HEVC 4 Mbps" value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value })} />
          </div>
          <div className="form-row">
            <div className="field">
              <label>Video codec</label>
              <select className="select" value={draft.videoCodec} onChange={(e) => setDraft({ ...draft, videoCodec: e.target.value as TranscodeDraft["videoCodec"] })}>
                <option value="h264">H.264</option>
                <option value="hevc">HEVC / H.265</option>
                <option value="av1">AV1</option>
              </select>
            </div>
            <div className="field">
              <label>Maximum resolution</label>
              <select className="select" value={draft.resolution} onChange={(e) => setDraft({ ...draft, resolution: e.target.value as TranscodeDraft["resolution"] })}>
                <option value="source">Same as source</option>
                <option value="2160p">2160p / 4K</option>
                <option value="1440p">1440p</option>
                <option value="1080p">1080p</option>
                <option value="720p">720p</option>
                <option value="480p">480p</option>
              </select>
              <span className="hint">Never upscales; smaller sources keep their resolution.</span>
            </div>
          </div>
          <div className="form-row">
            <div className="field">
              <label>Rate control</label>
              <select className="select" value={draft.rateControl} onChange={(e) => setDraft({ ...draft, rateControl: e.target.value as TranscodeDraft["rateControl"] })}>
                <option value="quality">Constant quality (CRF/CQ)</option>
                <option value="bitrate">Target bitrate</option>
              </select>
            </div>
            {draft.rateControl === "quality" ? (
              <div className="field">
                <label>Quality value</label>
                <input className="input" type="number" min={0} max={draft.videoCodec === "av1" ? 63 : 51} value={draft.quality} onChange={(e) => setDraft({ ...draft, quality: e.target.value })} />
                <span className="hint">Lower is better quality. 18–24 is a typical H.264/HEVC range.</span>
              </div>
            ) : (
              <div className="field">
                <label>Target bitrate (Mbps)</label>
                <input className="input" type="number" min={0.1} max={200} step={0.5} value={draft.bitrateMbps} onChange={(e) => setDraft({ ...draft, bitrateMbps: e.target.value })} />
                <span className="hint">Applied as average bitrate with a 1.5× max rate.</span>
              </div>
            )}
          </div>
          <div className="form-row">
            <div className="field">
              <label>Speed preset</label>
              <select className="select" value={draft.preset} onChange={(e) => setDraft({ ...draft, preset: e.target.value as TranscodeDraft["preset"] })}>
                <option value="fast">Fast</option>
                <option value="medium">Balanced</option>
                <option value="slow">Slow / smaller</option>
              </select>
            </div>
            <div className="field">
              <label>Hardware</label>
              <select className="select" value={draft.hardware} onChange={(e) => setDraft({ ...draft, hardware: e.target.value as TranscodeDraft["hardware"] })}>
                <option value="auto">Auto (GPU if available, else CPU)</option>
                <option value="cpu">CPU only</option>
                <option value="nvenc">NVIDIA NVENC</option>
                <option value="qsv">Intel Quick Sync</option>
                <option value="vaapi">VAAPI (Intel/AMD)</option>
              </select>
              <span className="hint">Falls back to CPU if the selected encoder is unavailable or fails.</span>
            </div>
          </div>
          <div className="form-row">
            <div className="field">
              <label>Audio</label>
              <select className="select" value={draft.audioMode} onChange={(e) => setDraft({ ...draft, audioMode: e.target.value as TranscodeDraft["audioMode"] })}>
                <option value="copy">Copy all tracks</option>
                <option value="aac">Convert to AAC</option>
                <option value="opus">Convert to Opus</option>
              </select>
            </div>
            {draft.audioMode !== "copy" && (
              <div className="field">
                <label>Audio bitrate (kbps)</label>
                <input className="input" type="number" min={32} max={512} value={draft.audioBitrateKbps} onChange={(e) => setDraft({ ...draft, audioBitrateKbps: e.target.value })} />
              </div>
            )}
          </div>
          <p className="hint">Output is always MKV. All audio tracks, subtitles, attachments and chapters are preserved; audio is copied unless you choose a conversion.</p>
        </Modal>
      )}
      {removing && (
        <ConfirmDialog
          title={`Delete “${removing.name}”?`}
          message="Items using this profile must be switched to Off or another profile first."
          confirmLabel="Delete profile"
          danger
          onConfirm={() => remove.mutate(removing.id)}
          onCancel={() => setRemoving(null)}
        />
      )}
    </>
  );
}

function QualitySection() {
  const { settings, save } = useSettings();
  const profiles = useApi<{ id: string; name: string; items: number[]; cutoffQualityId: number | null; upgradeAllowed: boolean }[]>(["quality-profiles"], "/config/quality-profiles");
  const formats = useApi<{ id: string; name: string; scoreDefault: number; builtinKey: string | null }[]>(["custom-formats"], "/config/custom-formats");
  const qualities = useApi<{ id: number; name: string; rank: number; minSizeMb: number; maxSizeMb: number }[]>(["qualities"], "/config/qualities");
  const animeEnabled = useModuleEnabled("anime");
  const toast = useToast();
  const saveFormat = useMutate(async (vars: { id: string; score: number }) => {
    const f = formats.data!.find((x) => x.id === vars.id)!;
    return api(`/config/custom-formats`, { method: "POST", body: { id: f.id, name: f.name, includeWhen: { kind: "all", specs: [] }, scoreDefault: vars.score } });
  }, { invalidate: [["custom-formats"]], onSuccess: () => toast("ok", "Score saved"), onError: (e) => toast("error", e.message) });

  return (
    <div className="grid cols-2" style={{ alignItems: "start" }}>
      <Panel title="Quality profiles" flush>
        <table className="table compact">
          <thead><tr><th>Profile</th><th>Qualities</th><th>Upgrades</th></tr></thead>
          <tbody>{(profiles.data ?? []).filter((p) => animeEnabled || !/anime/i.test(p.name)).map((p) => (
            <tr key={p.id}>
              <td style={{ fontWeight: 500 }}>{p.name}</td>
              <td className="small">{p.items.length === 0 ? "Any" : p.items.map((id) => qualities.data?.find((q) => q.id === id)?.name ?? id).join(", ")}</td>
              <td>{p.upgradeAllowed ? <Badge tone="ok">on</Badge> : <Badge>off</Badge>}</td>
            </tr>
          ))}</tbody>
        </table>
      </Panel>
      <Panel title="Custom formats" flush>
        <table className="table compact">
          <thead><tr><th>Format</th><th className="right">Default score</th></tr></thead>
          <tbody>{(formats.data ?? []).map((f) => (
            <tr key={f.id}>
              <td>{f.name} {f.builtinKey && <Badge>built-in</Badge>}</td>
              <td className="right">
                <input className="input" style={{ width: 80, height: 24, textAlign: "right" }} type="number" defaultValue={f.scoreDefault} onBlur={(e) => saveFormat.mutate({ id: f.id, score: Number(e.target.value) })} />
              </td>
            </tr>
          ))}</tbody>
        </table>
      </Panel>
      <Panel title="Quality definitions" flush className="grid-span-2">
        <table className="table compact">
          <thead><tr><th>Quality</th><th className="right">Rank</th><th className="right">Min MB</th><th className="right">Max MB</th></tr></thead>
          <tbody>{(qualities.data ?? []).map((q) => (
            <tr key={q.id}><td>{q.name}</td><td className="right num">{q.rank}</td><td className="right num">{q.minSizeMb}</td><td className="right num">{q.maxSizeMb}</td></tr>
          ))}</tbody>
        </table>
      </Panel>
      <ReleaseProfilesPanel />
      {animeEnabled && (
        <Panel title="Anime audio policy" className="grid-span-2">
          {!settings ? <Loading rows={1} /> : (
            <div className="form-row">
              <div className="field">
                <label>Required audio for anime releases</label>
                <select
                  className="select"
                  value={settings.anime?.audioPolicy ?? "any"}
                  onChange={(e) => save.mutate({ anime: { audioPolicy: e.target.value } })}
                >
                  <option value="any">Any audio</option>
                  <option value="english-dub-or-dual">English dub or dual audio</option>
                  <option value="english-dub">English dub only</option>
                  <option value="dual-audio">Dual audio only</option>
                  <option value="japanese-subs">Japanese audio with subtitles</option>
                </select>
                <span className="hint">
                  Applies to anime searches, RSS, announcements and automation. English subtitles never count as a dub.
                </span>
              </div>
              <div className="field">
                <label>Unverified audio</label>
                <label className="row small" style={{ gap: 6, cursor: "pointer" }}>
                  <input
                    type="checkbox"
                    checked={!!settings.anime?.allowUnverifiedAudio}
                    onChange={(e) => save.mutate({ anime: { allowUnverifiedAudio: e.target.checked } })}
                  />
                  Allow releases where the audio language cannot be confirmed
                </label>
                <span className="hint">Leave off to require the release name to indicate dub or dual audio.</span>
              </div>
            </div>
          )}
          <p className="hint" style={{ marginTop: 4 }}>
            Manual grabs from a release search are an explicit override and are not blocked by this policy.
          </p>
        </Panel>
      )}
    </div>
  );
}

interface ReleaseProfileRow {
  id: string;
  name: string;
  category: string;
  requiredTerms: string[];
  ignoredTerms: string[];
  preferredGroups: string[];
  blockedGroups: string[];
  audioPolicy: string;
  subtitleLanguage: string | null;
  allowUnverifiedAudio: boolean;
  preferredSources: string[];
  preferredCodecs: string[];
  batchPreference: string | null;
}

interface ReleaseDraft {
  id?: string;
  name: string;
  category: string;
  preferredGroups: string;
  blockedGroups: string;
  preferredCodecs: string;
  preferredSources: string;
  requiredTerms: string;
  ignoredTerms: string;
  audioPolicy: string;
  allowUnverifiedAudio: boolean;
  subtitleLanguage: string;
  batchPreference: string | null;
}

const EMPTY_RELEASE_DRAFT: ReleaseDraft = {
  name: "",
  category: "general",
  preferredGroups: "",
  blockedGroups: "",
  preferredCodecs: "",
  preferredSources: "",
  requiredTerms: "",
  ignoredTerms: "",
  audioPolicy: "any",
  allowUnverifiedAudio: false,
  subtitleLanguage: "",
  batchPreference: null,
};

function splitTerms(value: string): string[] {
  return value.split(",").map((entry) => entry.trim()).filter(Boolean);
}

function releaseSummary(profile: ReleaseProfileRow): string[] {
  const bits: string[] = [];
  if (profile.preferredGroups.length) bits.push(`Groups: ${profile.preferredGroups.join(", ")}`);
  if (profile.blockedGroups.length) bits.push(`Blocked: ${profile.blockedGroups.join(", ")}`);
  if (profile.preferredCodecs.length) bits.push(`Codecs: ${profile.preferredCodecs.join(", ")}`);
  if (profile.preferredSources.length) bits.push(`Sources: ${profile.preferredSources.join(", ")}`);
  if (profile.requiredTerms.length) bits.push(`Requires: ${profile.requiredTerms.join(", ")}`);
  if (profile.ignoredTerms.length) bits.push(`Ignores: ${profile.ignoredTerms.join(", ")}`);
  return bits;
}

function ReleaseProfilesPanel() {
  const toast = useToast();
  const profiles = useApi<ReleaseProfileRow[]>(["release-profiles"], "/config/release-profiles");
  const [draft, setDraft] = useState<ReleaseDraft | null>(null);
  const [removing, setRemoving] = useState<ReleaseProfileRow | null>(null);
  const save = useMutate(
    async (value: ReleaseDraft) =>
      api<{ id: string }>("/config/release-profiles", {
        method: "POST",
        body: {
          id: value.id,
          name: value.name.trim(),
          category: value.category,
          preferredGroups: splitTerms(value.preferredGroups),
          blockedGroups: splitTerms(value.blockedGroups),
          preferredCodecs: splitTerms(value.preferredCodecs),
          preferredSources: splitTerms(value.preferredSources),
          requiredTerms: splitTerms(value.requiredTerms),
          ignoredTerms: splitTerms(value.ignoredTerms),
          audioPolicy: value.audioPolicy,
          allowUnverifiedAudio: value.allowUnverifiedAudio,
          subtitleLanguage: value.subtitleLanguage.trim() || null,
          batchPreference: value.batchPreference,
        },
      }),
    {
      invalidate: [["release-profiles"], ["item"]],
      onSuccess: () => { setDraft(null); toast("ok", "Release preferences saved"); },
      onError: (e) => toast("error", e.message),
    },
  );
  const remove = useMutate(async (id: string) => api(`/config/release-profiles/${id}`, { method: "DELETE" }), {
    invalidate: [["release-profiles"], ["item"]],
    onSuccess: () => { setRemoving(null); toast("ok", "Release preferences deleted"); },
    onError: (e) => toast("error", e.message),
  });

  const edit = (profile: ReleaseProfileRow) => setDraft({
    id: profile.id,
    name: profile.name,
    category: profile.category,
    preferredGroups: profile.preferredGroups.join(", "),
    blockedGroups: profile.blockedGroups.join(", "),
    preferredCodecs: profile.preferredCodecs.join(", "),
    preferredSources: profile.preferredSources.join(", "),
    requiredTerms: profile.requiredTerms.join(", "),
    ignoredTerms: profile.ignoredTerms.join(", "),
    audioPolicy: profile.audioPolicy,
    allowUnverifiedAudio: profile.allowUnverifiedAudio,
    subtitleLanguage: profile.subtitleLanguage ?? "",
    batchPreference: profile.batchPreference,
  });

  return (
    <>
      <Panel
        title="Release preferences"
        className="grid-span-2"
        flush
        actions={<button className="btn sm primary" onClick={() => setDraft({ ...EMPTY_RELEASE_DRAFT })}><IconPlus size={12} /> New preference</button>}
      >
        {profiles.isLoading ? <Loading rows={2} /> : (profiles.data ?? []).length === 0 ? (
          <Empty title="No release preferences yet">
            Prefer specific release groups, codecs or sources for a series or movie, without changing its quality profile.
          </Empty>
        ) : (
          <div className="table-wrap">
            <table className="table compact">
              <thead><tr><th>Name</th><th>Preferences</th><th>Audio</th><th></th></tr></thead>
              <tbody>{profiles.data!.map((profile) => (
                <tr key={profile.id}>
                  <td style={{ fontWeight: 500 }}>{profile.name}</td>
                  <td className="small">
                    {releaseSummary(profile).length === 0 ? <span className="dim">No specific preferences</span> : (
                      <div className="row" style={{ gap: 5, flexWrap: "wrap" }}>
                        {releaseSummary(profile).map((line) => <Badge key={line}>{line}</Badge>)}
                      </div>
                    )}
                  </td>
                  <td className="small">{profile.audioPolicy === "any" ? <span className="dim">Any</span> : <Badge>{profile.audioPolicy}</Badge>}</td>
                  <td className="right">
                    <div className="row" style={{ justifyContent: "flex-end", gap: 6 }}>
                      <button className="btn sm" onClick={() => edit(profile)}>Edit</button>
                      <button className="btn sm ghost" onClick={() => setRemoving(profile)}>Delete</button>
                    </div>
                  </td>
                </tr>
              ))}</tbody>
            </table>
          </div>
        )}
        <p className="hint" style={{ padding: "8px 12px" }}>
          These preferences only affect scoring: preferred groups, codecs and sources add points; blocked groups, ignored terms and required terms reject. Quality profiles still decide what is allowed.
        </p>
      </Panel>
      {draft && (
        <Modal
          title={draft.id ? "Edit release preferences" : "New release preferences"}
          onClose={() => setDraft(null)}
          footer={<><button className="btn" onClick={() => setDraft(null)}>Cancel</button><button className="btn primary" disabled={!draft.name.trim() || save.isPending} onClick={() => save.mutate(draft)}>{save.isPending ? "Saving…" : "Save"}</button></>}
        >
          <div className="field">
            <label>Name</label>
            <input className="input" autoFocus placeholder="e.g. Prefer MeGusta x265" value={draft.name} onChange={(e) => setDraft({ ...draft, name: e.target.value })} />
          </div>
          <div className="form-row">
            <div className="field">
              <label>Preferred release groups</label>
              <input className="input" placeholder="MEGUSTA, ELiTE, NTb" value={draft.preferredGroups} onChange={(e) => setDraft({ ...draft, preferredGroups: e.target.value })} />
              <span className="hint">Comma-separated. Earlier entries score higher.</span>
            </div>
            <div className="field">
              <label>Blocked release groups</label>
              <input className="input" placeholder="GROUP1, GROUP2" value={draft.blockedGroups} onChange={(e) => setDraft({ ...draft, blockedGroups: e.target.value })} />
              <span className="hint">Releases from these groups are rejected.</span>
            </div>
          </div>
          <div className="form-row">
            <div className="field">
              <label>Preferred video codecs</label>
              <input className="input" placeholder="x265, x264, av1" value={draft.preferredCodecs} onChange={(e) => setDraft({ ...draft, preferredCodecs: e.target.value })} />
              <span className="hint">Use parser values: x264, x265, av1, xvid, mpeg2, vc1.</span>
            </div>
            <div className="field">
              <label>Preferred sources</label>
              <input className="input" placeholder="webdl, bluray, remux" value={draft.preferredSources} onChange={(e) => setDraft({ ...draft, preferredSources: e.target.value })} />
              <span className="hint">webdl, webrip, bluray, remux, hdtv, dvd.</span>
            </div>
          </div>
          <div className="form-row">
            <div className="field">
              <label>Required terms</label>
              <input className="input" placeholder="e.g. PROPER" value={draft.requiredTerms} onChange={(e) => setDraft({ ...draft, requiredTerms: e.target.value })} />
              <span className="hint">Regex fragments; a match is required.</span>
            </div>
            <div className="field">
              <label>Ignored terms</label>
              <input className="input" placeholder="e.g. CAM, TS" value={draft.ignoredTerms} onChange={(e) => setDraft({ ...draft, ignoredTerms: e.target.value })} />
              <span className="hint">Regex fragments; a match rejects the release.</span>
            </div>
          </div>
          <div className="form-row">
            <div className="field">
              <label>Audio policy</label>
              <select className="select" value={draft.audioPolicy} onChange={(e) => setDraft({ ...draft, audioPolicy: e.target.value })}>
                <option value="any">Any audio</option>
                <option value="english-dub-or-dual">English dub or dual audio</option>
                <option value="english-dub">English dub only</option>
                <option value="dual-audio">Dual audio only</option>
                <option value="japanese-subs">Japanese audio with subtitles</option>
              </select>
              <span className="hint">Applied to anime-style releases when this preference is selected.</span>
            </div>
          </div>
          <label className="checkbox">
            <input type="checkbox" checked={draft.allowUnverifiedAudio} onChange={(e) => setDraft({ ...draft, allowUnverifiedAudio: e.target.checked })} />
            Allow releases whose audio language cannot be verified
          </label>
        </Modal>
      )}
      {removing && (
        <ConfirmDialog
          title={`Delete “${removing.name}”?`}
          message="Items using these release preferences will fall back to their quality profile only."
          confirmLabel="Delete preference"
          danger
          onConfirm={() => remove.mutate(removing.id)}
          onCancel={() => setRemoving(null)}
        />
      )}
    </>
  );
}


interface ClientRow {
  id: string;
  name: string;
  kind: string;
  engine: string;
  url: string;
  username: string | null;
  category: string | null;
  priority: number;
  enabled: boolean;
  downloadDir: string | null;
  remotePath: string | null;
  localPath: string | null;
  hasCredentials: boolean;
  health: { ok?: boolean; error?: string; version?: string } | null;
}

function ClientsSection() {
  const toast = useToast();
  const clients = useApi<ClientRow[]>(["download-clients"], "/config/download-clients");
  const [adding, setAdding] = useState(false);
  const [editing, setEditing] = useState<ClientRow | null>(null);
  const test = useMutate(async (id: string) => api<{ ok: boolean; version?: string; error?: string; categoryCreated?: boolean; categoryError?: string }>(`/config/download-clients/${id}/test`, { method: "POST" }), {
    invalidate: [["download-clients"]],
    onSuccess: (r) => {
      if (!r.ok) return toast("error", r.error ?? "Failed");
      toast("ok", `Connected (${r.version ?? "ok"})${r.categoryCreated ? " · category created" : ""}`);
      if (r.categoryError) toast("info", `Category could not be created: ${r.categoryError}`);
    },
  });
  const remove = useMutate(async (id: string) => api(`/config/download-clients/${id}`, { method: "DELETE" }), { invalidate: [["download-clients"]] });

  return (
    <>
      <Panel title="Download clients" flush actions={<button className="btn sm primary" onClick={() => setAdding(true)}><IconPlus size={12} /> Add client</button>}>
        {(clients.data ?? []).length === 0 ? <Empty title="No download clients">Add qBittorrent for torrents and/or SABnzbd for Usenet. They can run inside Whydah or on another machine.</Empty> : (
          <table className="table">
            <thead><tr><th></th><th>Name</th><th>Engine</th><th>URL</th><th>Paths</th><th>Health</th><th></th></tr></thead>
            <tbody>{clients.data!.map((c) => (
              <tr key={c.id}>
                <td><StatusDot tone={c.health?.ok === false ? "danger" : c.health?.ok ? "ok" : "idle"} /></td>
                <td style={{ fontWeight: 500 }}>{c.name}</td>
                <td><Badge>{c.engine}</Badge></td>
                <td className="mono small">{c.url}</td>
                <td className="small">
                  {c.remotePath && c.localPath ? (
                    <span className="mono" title="Client path → path inside Whydah">{c.remotePath} → {c.localPath}</span>
                  ) : (
                    <span className="dim">client default</span>
                  )}
                  {c.downloadDir && <div className="mono dim" style={{ marginTop: 2 }}>save: {c.downloadDir}</div>}
                </td>
                <td className="small">{c.health?.ok === false ? <span style={{ color: "var(--danger)" }}>{c.health.error}</span> : c.health?.version ?? "untested"}</td>
                <td className="right"><div className="row" style={{ justifyContent: "flex-end" }}><button className="btn sm" onClick={() => test.mutate(c.id)}><IconRefresh size={12} /> Test</button><button className="btn sm ghost" onClick={() => setEditing(c)}>Edit</button><button className="btn sm ghost" onClick={() => remove.mutate(c.id)}>Delete</button></div></td>
              </tr>
            ))}</tbody>
          </table>
        )}
      </Panel>
      {adding && <AddClientModal onClose={() => setAdding(false)} />}
      {editing && <AddClientModal existing={editing} onClose={() => setEditing(null)} />}
    </>
  );
}

function AddClientModal({ existing, onClose }: { existing?: ClientRow; onClose: () => void }) {
  const toast = useToast();
  const [form, setForm] = useState({
    name: existing?.name ?? "",
    engine: (["sabnzbd","transmission","nzbget"].includes(existing?.engine ?? "") ? existing!.engine : "qbittorrent") as "qbittorrent" | "sabnzbd" | "transmission" | "nzbget",
    url: existing?.url ?? "",
    username: existing?.username ?? "",
    password: "",
    apiKey: "",
    category: existing?.category ?? "whydah",
    downloadDir: existing?.downloadDir ?? "",
    remotePath: existing?.remotePath ?? "",
    localPath: existing?.localPath ?? "",
  });
  const [detecting, setDetecting] = useState(false);
  const detect = async () => {
    if (!form.url) return;
    setDetecting(true);
    try {
      const result = existing
        ? await api<{ ok: boolean; error?: string; detectedSavePath?: string | null; categoryCreated?: boolean; categoryError?: string }>(
            `/config/download-clients/${existing.id}/test`,
            { method: "POST" },
          )
        : await api<{ ok: boolean; error?: string; detectedSavePath?: string | null; categoryCreated?: boolean; categoryError?: string }>(
            "/config/download-clients/detect",
            {
              method: "POST",
              body: {
                engine: form.engine,
                url: form.url,
                username: form.username || undefined,
                password: form.password || undefined,
                apiKey: form.apiKey || undefined,
                category: form.category || undefined,
              },
            },
          );
      if (!result.ok) {
        toast("error", result.error ?? "Could not reach the client");
        return;
      }
      if (result.detectedSavePath) {
        setForm((current) => ({
          ...current,
          downloadDir: current.downloadDir || result.detectedSavePath!,
          remotePath: current.remotePath || result.detectedSavePath!,
          localPath: current.localPath || "/storage/downloads",
        }));
        toast("ok", `Detected client path ${result.detectedSavePath}${result.categoryCreated ? " · category created" : ""}`);
      } else {
        toast("info", "Connected, but the client did not report a save path");
      }
      if (result.categoryError) toast("info", `Category could not be created: ${result.categoryError}`);
    } catch (err) {
      toast("error", (err as Error).message);
    } finally {
      setDetecting(false);
    }
  };
  const mappingIncomplete = !!form.remotePath.trim() !== !!form.localPath.trim();
  const invalidLocal = !!form.localPath.trim() && !form.localPath.trim().startsWith("/");
  const invalidRemote = !!form.remotePath.trim() && !/^(\/|[A-Za-z]:[\\/]|\\\\)/.test(form.remotePath.trim());
  const create = useMutate(async () => api<{ id: string; categoryCreated?: boolean; warning?: string }>("/config/download-clients", {
    method: "POST",
    body: {
      id: existing?.id,
      name: form.name,
      kind: ["qbittorrent", "transmission"].includes(form.engine) ? "torrent" : "usenet",
      engine: form.engine,
      url: form.url,
      username: form.username || undefined,
      password: form.password || undefined,
      apiKey: form.apiKey || undefined,
      category: form.category || undefined,
      enabled: existing?.enabled ?? true,
      priority: existing?.priority ?? 1,
      downloadDir: form.downloadDir.trim() || undefined,
      remotePath: form.remotePath.trim() || undefined,
      localPath: form.localPath.trim() || undefined,
    },
  }), {
    invalidate: [["download-clients"]],
    onSuccess: (r) => {
      if (r.warning) toast("info", r.warning);
      else toast("ok", existing ? "Client updated" : `Client added${r.categoryCreated ? " · category created" : ""}`);
      onClose();
    },
    onError: (e) => toast("error", e.message),
  });
  return (
    <Modal title={existing ? "Edit download client" : "Add download client"} onClose={onClose} footer={<><button className="btn" onClick={onClose}>Cancel</button><button className="btn primary" disabled={!form.name || !form.url || mappingIncomplete || invalidLocal || invalidRemote} onClick={() => create.mutate(undefined)}>{existing ? "Save" : "Add"}</button></>}>
      <div className="form-row">
        <div className="field"><label>Name</label><input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></div>
        <div className="field">
          <label>Engine</label>
          <select className="select" value={form.engine} onChange={(e) => setForm({ ...form, engine: e.target.value as typeof form.engine })}>
            <option value="qbittorrent">qBittorrent (torrent)</option>
            <option value="transmission">Transmission (torrent)</option>
            <option value="sabnzbd">SABnzbd (Usenet)</option>
            <option value="nzbget">NZBGet (Usenet)</option>
          </select>
        </div>
      </div>
      <div className="field"><label>URL</label><input className="input" placeholder={form.engine === "transmission" ? "http://192.168.1.10:9091" : form.engine === "qbittorrent" ? "http://192.168.1.10:8080" : "http://192.168.1.10:8081"} value={form.url} onChange={(e) => setForm({ ...form, url: e.target.value })} /></div>
      {form.engine !== "sabnzbd" ? (
        <div className="form-row">
          <div className="field"><label>Username</label><input className="input" value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} /></div>
          <div className="field"><label>Password</label><input className="input" type="password" placeholder={existing?.hasCredentials ? "unchanged" : ""} value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} /></div>
        </div>
      ) : (
        <div className="field"><label>API key</label><input className="input" placeholder={existing?.hasCredentials ? "unchanged" : ""} value={form.apiKey} onChange={(e) => setForm({ ...form, apiKey: e.target.value })} /></div>
      )}
      <div className="field">
        <label>Category</label>
        <input className="input" value={form.category} onChange={(e) => setForm({ ...form, category: e.target.value })} />
        <span className="hint">{form.engine === "qbittorrent" ? "Categories are created automatically if they do not exist." : "Create this category in the client if it does not exist."}</span>
      </div>

      <div style={{ borderTop: "1px solid var(--border)", margin: "14px 0 10px", paddingTop: 10 }}>
        <div className="row" style={{ justifyContent: "space-between", alignItems: "baseline" }}>
          <strong className="small">Paths</strong>
          <span className="hint" style={{ margin: 0 }}>Only needed when the client reports a different path than Whydah sees.</span>
        </div>
      </div>
      <div className="field">
        <div className="row" style={{ justifyContent: "space-between", alignItems: "baseline" }}>
          <label>Save path on the client (optional)</label>
          {form.url && (
            <button type="button" className="btn sm ghost" onClick={detect} disabled={detecting}>
              {detecting ? "Detecting…" : "Detect paths"}
            </button>
          )}
        </div>
        <input className="input" placeholder={form.engine === "qbittorrent" ? "/downloads or D:\\Downloads" : "/downloads"} value={form.downloadDir} onChange={(e) => setForm({ ...form, downloadDir: e.target.value })} />
        <span className="hint">Leave blank to use the client's own default. This is sent when Whydah adds a release.</span>
      </div>
      <div className="form-row">
        <div className="field">
          <label>Client path</label>
          <input className="input" placeholder="/downloads" value={form.remotePath} onChange={(e) => setForm({ ...form, remotePath: e.target.value })} />
          <span className="hint">The path the download client reports, as seen on its machine.</span>
        </div>
        <div className="field">
          <label>Local path</label>
          <PathInput mode="folder" placeholder="/storage/downloads" value={form.localPath} onChange={(path) => setForm({ ...form, localPath: path })} />
          <span className="hint">Where that folder is mounted inside Whydah. Set both paths or neither.</span>
        </div>
      </div>
      {mappingIncomplete && <div className="small" style={{ color: "var(--danger)" }}>Set both the client path and the local path, or leave both blank.</div>}
      {invalidLocal && <div className="small" style={{ color: "var(--danger)" }}>The local path must be absolute, for example /storage/downloads.</div>}
      {invalidRemote && <div className="small" style={{ color: "var(--danger)" }}>The client path must be absolute, for example /downloads or D:\Downloads.</div>}
    </Modal>
  );
}

function VpnSection() {
  const toast = useToast();
  const status = useApi<VpnStatus>(["vpn-status"], "/vpn/status", { refetchInterval: 10_000 });
  const configs = useApi<Record<string, unknown>[]>(["vpn-configs"], "/config/vpn");
  const providers = useApi<{ id: string; label: string; protocol: string }[]>(["vpn-providers"], "/vpn/providers");
  const servers = useApi<{ id: string; name: string; country: string }[]>(["vpn-servers"], "/vpn/servers");
  const [provider, setProvider] = useState("embedded");
  const [scope, setScope] = useState<"torrent" | "usenet" | "both" | "everything">("torrent");
  const [configText, setConfigText] = useState("");
  const [serverId, setServerId] = useState("");
  const [busy, setBusy] = useState(false);
  const [confirmRemove, setConfirmRemove] = useState(false);
  const portForward = useApi<{
    provider: string | null;
    internalIpv4: string | null;
    hasToken: boolean;
    port: number | null;
    expiresAt: number | null;
  }>(["vpn-port-forward"], "/config/vpn/port-forwarding");
  const [pfToken, setPfToken] = useState("");
  const [pfIpv4, setPfIpv4] = useState("");
  useEffect(() => {
    if (portForward.data?.internalIpv4) setPfIpv4(portForward.data.internalIpv4);
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [portForward.data?.internalIpv4]);
  const embedded = provider === "embedded";
  const embeddedAvailable = !!providers.data?.some((p) => p.id === "embedded");
  // The single container registers the built-in provider; sidecar-only choices
  // would fail there, so show only what this deployment can actually run.
  const providerChoices = embeddedAvailable
    ? (providers.data ?? []).filter((p) => p.id === "embedded")
    : (providers.data ?? []);

  // Adopt the saved provider once configuration loads.
  useEffect(() => {
    const saved = configs.data?.[0]?.provider;
    if (typeof saved === "string" && providerChoices.some((p) => p.id === saved) && !busy) {
      setProvider(saved);
      const savedScope = configs.data?.[0]?.scope;
      if (savedScope === "torrent" || savedScope === "usenet" || savedScope === "both" || savedScope === "everything") setScope(savedScope);
    }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [configs.data, providers.data]);

  const save = async (): Promise<boolean> => {
    try {
      await api("/config/vpn", {
        method: "POST",
        body: {
          provider,
          protocol: "wireguard",
          scope,
          enabled: true,
          config: embedded ? configText || undefined : undefined,
          portForwarding:
            embedded && (pfToken.trim() || pfIpv4.trim())
              ? { provider: "azire", token: pfToken.trim() || undefined, internalIpv4: pfIpv4.trim() || undefined }
              : undefined,
        },
      });
      setPfToken("");
      await Promise.all([configs.refetch(), portForward.refetch()]);
      toast("ok", embedded ? "WireGuard configuration saved" : "VPN provider saved");
      return true;
    } catch (err) {
      toast("error", (err as Error).message);
      return false;
    }
  };

  const connect = async () => {
    setBusy(true);
    try {
      if (embedded) {
        if (!configText.trim() && !configs.data?.length) {
          toast("error", "Paste a WireGuard configuration first");
          return;
        }
        const ok = await save();
        if (!ok) return;
      }
      await api("/vpn/connect", { method: "POST", body: { serverId: serverId || undefined } });
      toast("ok", "VPN connect requested");
      await status.refetch();
    } catch (err) {
      toast("error", (err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  const disconnect = useMutate(async () => api("/vpn/disconnect", { method: "POST" }), {
    invalidate: [["vpn-status"]],
    onSuccess: () => toast("ok", "VPN disconnected"),
    onError: (e) => toast("error", e.message),
  });
  const leakTest = useMutate(async () => api<{ isolated: boolean; publicIp: string | null; detail: string }>("/vpn/test-leak", { method: "POST" }), {
    onSuccess: (r) => toast(r.isolated ? "ok" : "error", r.detail),
  });
  const removeConfig = useMutate(async (id: string) => api(`/config/vpn/${id}`, { method: "DELETE" }), {
    invalidate: [["vpn-configs"], ["vpn-status"]],
    onSuccess: () => { toast("ok", "VPN configuration removed"); setConfirmRemove(false); },
    onError: (e) => toast("error", e.message),
  });
  const requestPort = useMutate(
    async () => api<{ port: number; expiresAt: number }>("/config/vpn/port-forwarding", { method: "POST" }),
    {
      invalidate: [["vpn-port-forward"], ["vpn-configs"], ["downloads"], ["engine-settings"]],
      onSuccess: (r) => toast("ok", `Forwarded port ${r.port} applied to qBittorrent`),
      onError: (e) => toast("error", e.message),
    },
  );
  const forgetPort = useMutate(async () => api("/config/vpn/port-forwarding", { method: "DELETE" }), {
    invalidate: [["vpn-port-forward"], ["vpn-configs"]],
    onSuccess: () => toast("ok", "Azire token and forwarded port cleared"),
    onError: (e) => toast("error", e.message),
  });
  const requestManagedPort = async () => {
    if (!portForward.data?.hasToken) {
      const ok = await save();
      if (!ok) return;
    }
    requestPort.mutate(undefined);
  };
  const s = status.data;
  const verified = s?.state === "connected" && !!s?.isolationVerified && !!s?.publicIp;
  const tone = verified ? "ok" : s?.state === "connected" ? "warn" : "danger";

  return (
    <div className="grid cols-2" style={{ alignItems: "start" }}>
      <Panel title={<span className="row"><IconShield size={14} /> Status</span>}>
        {status.isLoading ? <Loading /> : (
          <>
            <div className="row" style={{ gap: 12, marginBottom: 12 }}>
              <span className={`dot ${tone}`} style={{ width: 10, height: 10 }} />
              <strong style={{ fontSize: 16 }}>
                {verified
                  ? "Protected (verified)"
                  : s?.state === "connected"
                    ? "Connected — exit IP not verified"
                    : s?.provider
                      ? `Not protected (${s.state})`
                      : "No VPN configured"}
              </strong>
            </div>
            <dl className="kv">
              <dt>Provider</dt><dd>{s?.provider ?? "—"}</dd>
              <dt>Exit IP</dt><dd className="mono">{s?.publicIp ?? "—"}</dd>
              <dt>Killswitch</dt>
              <dd>
                {s?.isolationVerified ? (
                  <Badge tone="ok"><IconCheck size={10} /> killswitch active — scoped traffic blocked if the tunnel drops</Badge>
                ) : (
                  <Badge tone="warn"><IconX size={10} /> not active</Badge>
                )}
              </dd>
              {s?.lastError && (<><dt>Error</dt><dd style={{ color: "var(--danger)" }}>{s.lastError}</dd></>)}
            </dl>
            <p className="small dim" style={{ marginTop: 12 }}>
              {embedded
                ? "The built-in killswitch pins only the processes you select. Torrents = qBittorrent; Usenet = SABnzbd; Torrents + Usenet = both download engines; Everything also routes Whydah's own metadata/indexer calls. The config's DNS is used for container lookups through the tunnel. Inbound web access is unaffected. Once configured, a dropped tunnel leaves scoped processes with no network access."
                : "Protection is only claimed when the download container has no route outside the tunnel and the exit IP is observed."}
            </p>
            <div className="row" style={{ marginTop: 12 }}>
              <button className="btn" onClick={connect} disabled={busy}>{busy ? "Connecting…" : "Connect"}</button>
              <button className="btn" onClick={() => disconnect.mutate(undefined)}>Disconnect</button>
              <button className="btn" onClick={() => leakTest.mutate(undefined)}>Verify exit IP</button>
            </div>
          </>
        )}
      </Panel>
      <Panel title="Configuration">
        <div className="form-row">
          <div className="field">
            <label>Provider</label>
            <select className="select" value={provider} onChange={(e) => setProvider(e.target.value)}>
              {providerChoices.map((p) => (
                <option key={p.id} value={p.id}>
                  {p.id === "embedded" ? "Built-in WireGuard (single container)" : p.label}
                </option>
              ))}
            </select>
          </div>
          <div className="field">
            <label>Protect</label>
            <select className="select" value={scope} onChange={(e) => setScope(e.target.value as typeof scope)}>
              <option value="torrent">Torrents (qBittorrent)</option>
              <option value="usenet">Usenet (SABnzbd)</option>
              <option value="both">Torrents + Usenet</option>
              <option value="everything">Everything (app + downloads)</option>
            </select>
            {embedded && <span className="hint">Torrents and Usenet select only that engine. Everything also routes Whydah's metadata and indexer calls.</span>}
          </div>
        </div>
        {embedded ? (
          <div className="field">
            <label>WireGuard configuration</label>
            <textarea
              className="textarea"
              rows={9}
              spellCheck={false}
              placeholder={"[Interface]\nPrivateKey = ...\nAddress = 10.64.0.2/32\nDNS = 10.64.0.1\n\n[Peer]\nPublicKey = ...\nEndpoint = ...:51820\nAllowedIPs = 0.0.0.0/0"}
              value={configText}
              onChange={(e) => setConfigText(e.target.value)}
            />
            <span className="hint">
              Paste a WireGuard config (Mullvad: Account → WireGuard configuration). It is stored encrypted and applied inside the container; no sidecar.
            </span>
          </div>
        ) : (
          <div className="field">
            <label>Server</label>
            <select className="select" value={serverId} onChange={(e) => setServerId(e.target.value)}>
              <option value="">Auto / sidecar default</option>
              {(servers.data ?? []).map((sv) => <option key={sv.id} value={sv.id}>{sv.name}</option>)}
            </select>
            <span className="hint">Sidecar-based providers use the VPN container configured in the modular deployment.</span>
          </div>
        )}
        {embedded && (
          <div style={{ marginTop: 16, paddingTop: 16, borderTop: "1px solid var(--border)" }}>
            <div className="section-title" style={{ marginTop: 0 }}>Port forwarding (AzireVPN)</div>
            <p className="hint" style={{ marginBottom: 8 }}>
              Whydah requests a port through the tunnel, stores it, and sets qBittorrent’s listen port. It renews
              automatically when the port is within 7 days of expiry or when you reconnect.
            </p>
            <div className="form-row">
              <div className="field">
                <label>Azire API token</label>
                <input
                  className="input"
                  type="password"
                  value={pfToken}
                  onChange={(e) => setPfToken(e.target.value)}
                  placeholder={portForward.data?.hasToken ? "stored — leave blank to keep" : "account API token (not the WireGuard key)"}
                />
              </div>
              <div className="field">
                <label>Internal IPv4</label>
                <input
                  className="input"
                  value={pfIpv4}
                  onChange={(e) => setPfIpv4(e.target.value)}
                  placeholder="e.g. 10.0.100.14"
                />
                <span className="hint">The `Address` from the WireGuard config; auto-filled when you paste a new config.</span>
              </div>
            </div>
            <div className="row" style={{ gap: 8, alignItems: "center", marginTop: 4 }}>
              <button className="btn" onClick={() => void requestManagedPort()} disabled={busy || requestPort.isPending}>
                {requestPort.isPending ? "Requesting…" : "Request forwarded port"}
              </button>
              {portForward.data?.hasToken && (
                <button className="btn ghost sm" onClick={() => forgetPort.mutate(undefined)} disabled={forgetPort.isPending}>
                  Forget token
                </button>
              )}
              {portForward.data?.port ? (
                <span className="small dim">
                  Port <strong>{portForward.data.port}</strong>
                  {portForward.data.expiresAt ? ` · expires ${new Date(portForward.data.expiresAt).toLocaleDateString()}` : ""}
                </span>
              ) : portForward.data?.hasToken ? (
                <span className="small dim">No forwarded port yet</span>
              ) : null}
            </div>
          </div>
        )}
        <div className="form-actions">
          <button className="btn" onClick={() => void save()} disabled={busy}>Save</button>
          <button className="btn primary" onClick={connect} disabled={busy}>{embedded ? "Save & connect" : "Connect"}</button>
        </div>
        {(configs.data ?? []).length > 0 && (
          <div className="small dim" style={{ marginTop: 12, display: "flex", alignItems: "center", gap: 12 }}>
            <span>Configured: {configs.data!.map((c) => `${String(c.provider)} (${String(c.scope)})`).join(", ")}</span>
            <button className="btn sm danger" onClick={() => setConfirmRemove(true)}>Remove configuration</button>
          </div>
        )}
      </Panel>
      {confirmRemove && configs.data?.[0] && (
        <ConfirmDialog
          title="Remove VPN configuration"
          message={
            <p>
              Remove the saved <strong>{String(configs.data[0].provider)}</strong> configuration? The tunnel will be
              disconnected if it is active. Only one VPN configuration can be stored, so saving a new one replaces it.
            </p>
          }
          confirmLabel="Remove configuration"
          danger
          onConfirm={() => removeConfig.mutate(String(configs.data![0]!.id))}
          onCancel={() => setConfirmRemove(false)}
        />
      )}
    </div>
  );
}

function MetadataSection() {
  const toast = useToast();
  const providers = useApi<{ id: string; kind: string; name: string; enabled: boolean; priority: number; hasApiKey: boolean }[]>(["metadata-providers"], "/config/metadata-providers");
  const health = useApi<{ providers: { provider: string; breaker: string; stats: { requests: number; cacheHits: number; failures: number; rateLimited: number } }[]; cache: { entries: number; expired: number } }>(["metadata-health"], "/system/metadata/health", { refetchInterval: 20_000 });
  const [keys, setKeys] = useState<Record<string, string>>({});
  const save = useMutate(async (kind: string) => api(`/config/metadata-providers/${kind}`, { method: "PATCH", body: { apiKey: keys[kind] } }), {
    invalidate: [["metadata-providers"]],
    onSuccess: () => toast("ok", "Metadata provider updated"),
    onError: (e) => toast("error", e.message),
  });
  const refresh = useMutate(async () => api("/system/metadata/refresh", { method: "POST" }), { invalidate: [["metadata-health"]], onSuccess: () => toast("ok", "Cache cleared") });
  return (
    <div className="col" style={{ gap: 16 }}>
      <Panel title="Providers">
        {(providers.data ?? []).map((p) => (
          <div key={p.kind} className="field" style={{ marginBottom: 16 }}>
            <label>{p.name} {p.hasApiKey ? <Badge tone="ok">key set</Badge> : <Badge tone="warn">no key</Badge>}</label>
            <div className="row">
              <input className="input" type="password" placeholder={p.kind === "tmdb" ? "TMDB API key" : "TVDB API key"} value={keys[p.kind] ?? ""} onChange={(e) => setKeys({ ...keys, [p.kind]: e.target.value })} />
              <button className="btn" disabled={!keys[p.kind]} onClick={() => save.mutate(p.kind)}>Save</button>
            </div>
            <span className="hint">Priority {p.priority} · {p.enabled ? "enabled" : "disabled"}. Requests are cached, deduplicated and rate-limited centrally.</span>
          </div>
        ))}
      </Panel>
      <Panel title="Health" actions={<button className="btn sm" onClick={() => refresh.mutate(undefined)}><IconRefresh size={12} /> Clear cache</button>}>
        <div className="table-wrap">
        <table className="table compact">
          <thead><tr><th>Provider</th><th>Breaker</th><th className="right">Requests</th><th className="right">Cache hits</th><th className="right">429s / fails</th></tr></thead>
          <tbody>
            {(health.data?.providers ?? []).length === 0 ? (
              <tr><td colSpan={5} className="small dim">No provider requests since restart.</td></tr>
            ) : (health.data?.providers ?? []).map((h) => (
              <tr key={h.provider}><td>{h.provider}</td><td><Badge tone={h.breaker === "open" ? "danger" : "ok"}>{h.breaker}</Badge></td><td className="right num">{h.stats.requests}</td><td className="right num">{h.stats.cacheHits}</td><td className="right num">{h.stats.rateLimited} / {h.stats.failures}</td></tr>
            ))}
          </tbody>
        </table>
        </div>
        <div className="small dim" style={{ marginTop: 8 }}>{health.data?.cache.entries ?? 0} cached responses</div>
      </Panel>
    </div>
  );
}

interface SubtitleProviderSettings {
  id: string;
  kind: string;
  name: string;
  enabled: boolean;
  hasApiKey: boolean;
  hasAccount: boolean;
  quota: { remaining?: number; requests?: number; resetTime?: string; resetTimeUtc?: string } | null;
}

function SubtitlesSection() {
  const toast = useToast();
  const providers = useApi<{ providers: SubtitleProviderSettings[] }>(["subtitle-providers"], "/subtitles/providers");
  const global = useSettings();
  const [apiKey, setApiKey] = useState("");
  const [username, setUsername] = useState("");
  const [password, setPassword] = useState("");
  const onError = (error: Error) => toast("error", error.message);
  const save = useMutate(
    async (enabled: boolean) => api(`/subtitles/providers/opensubtitles`, { method: "PATCH", body: { apiKey: apiKey.trim(), enabled } }),
    {
      invalidate: [["subtitle-providers"]],
      onSuccess: () => {
        setApiKey("");
        toast("ok", "OpenSubtitles API key saved");
      },
      onError,
    },
  );
  const update = useMutate(
    async (body: { enabled?: boolean; clearApiKey?: boolean; clearAccount?: boolean }) => api(`/subtitles/providers/opensubtitles`, { method: "PATCH", body }),
    {
      invalidate: [["subtitle-providers"]],
      onSuccess: () => toast("ok", "Subtitle provider updated"),
      onError,
    },
  );
  const saveAccount = useMutate(
    async () => api(`/subtitles/providers/opensubtitles`, { method: "PATCH", body: { username: username.trim(), password } }),
    {
      invalidate: [["subtitle-providers"]],
      onSuccess: () => {
        setPassword("");
        toast("ok", "OpenSubtitles account saved");
      },
      onError,
    },
  );
  const test = useMutate(async () => api(`/subtitles/providers/opensubtitles/test`, { method: "POST" }), {
    onSuccess: () => toast("ok", "OpenSubtitles connection succeeded"),
    onError,
  });

  if (providers.isLoading || global.loading || !global.settings) return <Loading />;
  const provider = providers.data?.providers.find((entry) => entry.id === "opensubtitles");
  if (!provider) return <Panel title="Subtitle Providers"><Empty title="OpenSubtitles is unavailable">The provider configuration could not be loaded.</Empty></Panel>;
  const automation = global.settings.subtitles;

  return (
    <div className="col" style={{ gap: 16 }}>
      <Panel title="Subtitle Providers" actions={<button className="btn sm" disabled={!provider.hasApiKey || test.isPending} onClick={() => test.mutate(undefined)}>{test.isPending ? "Testing…" : "Test connection"}</button>}>
        <div className="field">
          <label>
            {provider.name} {provider.hasApiKey ? <Badge tone="ok">key set</Badge> : <Badge tone="warn">no key</Badge>}
            {provider.hasAccount && <Badge tone="ok">account linked</Badge>}
          </label>
          <div className="row" style={{ flexWrap: "wrap" }}>
            <input
              className="input"
              type="password"
              autoComplete="off"
              placeholder={provider.hasApiKey ? "API key (unchanged)" : "OpenSubtitles API key"}
              value={apiKey}
              onChange={(event) => setApiKey(event.target.value)}
            />
            <button className="btn" disabled={!apiKey.trim() || save.isPending} onClick={() => save.mutate(provider.enabled)}>
              {save.isPending ? "Saving…" : "Save"}
            </button>
            {provider.hasApiKey && <button className="btn" disabled={update.isPending} onClick={() => update.mutate({ clearApiKey: true })}>Remove key</button>}
          </div>
          <span className="hint">Leave blank to keep the saved key. Credentials are encrypted in Whydah’s database and applied immediately.</span>
        </div>
        <div className="form-row">
          <div className="field"><label>Account username (optional)</label><input className="input" autoComplete="off" placeholder={provider.hasAccount ? "Username (unchanged)" : "OpenSubtitles username"} value={username} onChange={(event) => setUsername(event.target.value)} /></div>
          <div className="field"><label>Account password (optional)</label><input className="input" type="password" autoComplete="off" placeholder={provider.hasAccount ? "Password (unchanged)" : "OpenSubtitles password"} value={password} onChange={(event) => setPassword(event.target.value)} /></div>
        </div>
        <div className="row">
          <button className="btn" disabled={!username.trim() || !password || saveAccount.isPending} onClick={() => saveAccount.mutate(undefined)}>Save account</button>
          {provider.hasAccount && <button className="btn" disabled={update.isPending} onClick={() => update.mutate({ clearAccount: true })}>Remove account</button>}
        </div>
        <p className="hint">An account login may be required for higher download limits. Both fields are optional; API-key-only search works without them.</p>
        {provider.quota && <p className="small">Downloads remaining: <strong>{provider.quota.remaining ?? "unknown"}</strong>{provider.quota.resetTime ? ` · resets in ${provider.quota.resetTime}` : ""}</p>}
        <label className="checkbox">
          <input type="checkbox" checked={provider.enabled} disabled={update.isPending} onChange={(event) => update.mutate({ enabled: event.target.checked })} />
          Enable OpenSubtitles
        </label>
        <p className="hint">Create an API key at <a href="https://opensubtitles.com" target="_blank" rel="noreferrer">opensubtitles.com</a>.</p>
      </Panel>
      <Panel title="Automation & quotas" actions={<button className="btn sm" onClick={() => navigate("/subtitles")}>Open subtitle manager</button>}>
        <label className="checkbox"><input type="checkbox" checked={automation.autoDownload} onChange={(event) => global.save.mutate({ subtitles: { autoDownload: event.target.checked } })} /> Automatically download wanted subtitles</label>
        <label className="checkbox"><input type="checkbox" checked={automation.autoUpgrade} onChange={(event) => global.save.mutate({ subtitles: { autoUpgrade: event.target.checked } })} /> Automatically upgrade provider-managed subtitles</label>
        <p className="hint">Scheduled searches only include items with Auto subtitles enabled. Upgrades additionally require Auto upgrade on the item.</p>
        <div className="form-row">
          <div className="field"><label>Downloads per run</label><input className="input" type="number" min={1} max={100} defaultValue={automation.batchLimit} onBlur={(event) => global.save.mutate({ subtitles: { batchLimit: Number(event.target.value) } })} /></div>
          <div className="field"><label>Downloads per day</label><input className="input" type="number" min={1} max={500} defaultValue={automation.dailyDownloadLimit} onBlur={(event) => global.save.mutate({ subtitles: { dailyDownloadLimit: Number(event.target.value) } })} /></div>
          <div className="field"><label>Minimum upgrade score</label><input className="input" type="number" min={0} max={1000} defaultValue={automation.upgradeMinScore} onBlur={(event) => global.save.mutate({ subtitles: { upgradeMinScore: Number(event.target.value) } })} /></div>
        </div>
        <p className="hint">Manual exact-result downloads are always available. These caps bound automatic and bulk Wanted jobs and prevent unexpected provider quota usage.</p>
      </Panel>
    </div>
  );
}

function MediaAnalysisSection() {
  const { settings, save, loading } = useSettings();
  if (loading || !settings) return <Loading />;
  const ma = settings.mediaAnalysis;
  const mkv = settings.mkvCleaner ?? { purgeTitlesOnImport: true, purgeTrackTitles: false };
  return (
    <div className="col" style={{ gap: 16 }}>
      <Panel title="Media analysis">
        <p className="small muted" style={{ marginBottom: 16 }}>
          Discovery and filename parsing are cheap and always run. FFprobe runs only on demand: import verification, audio-language policy, user request, or changed files. This keeps large libraries responsive.
        </p>
        <div className="form-row">
          <div className="field">
            <label>Concurrent ffprobe processes</label>
            <input className="input" type="number" min={1} max={8} defaultValue={ma.concurrency} onBlur={(e) => save.mutate({ mediaAnalysis: { concurrency: Number(e.target.value) } })} />
          </div>
          <div className="field">
            <label>Probe timeout (seconds)</label>
            <input className="input" type="number" min={5} defaultValue={Math.round(ma.timeoutMs / 1000)} onBlur={(e) => save.mutate({ mediaAnalysis: { timeoutMs: Number(e.target.value) * 1000 } })} />
          </div>
        </div>
        <div className="form-row">
          <div className="field">
            <label>Reanalysis policy</label>
            <select className="select" value={ma.reanalysisPolicy} onChange={(e) => save.mutate({ mediaAnalysis: { reanalysisPolicy: e.target.value } })}>
              <option value="never">Never (use cache)</option>
              <option value="on_change">When the file changes</option>
              <option value="on_version">When the analyzer version changes</option>
              <option value="always">Always</option>
            </select>
          </div>
          <div className="field">
            <label>Cache retention (days)</label>
            <input className="input" type="number" defaultValue={ma.cacheRetentionDays} onBlur={(e) => save.mutate({ mediaAnalysis: { cacheRetentionDays: Number(e.target.value) } })} />
          </div>
        </div>
        <label className="checkbox">
          <input type="checkbox" checked={ma.analyzeOnImport} onChange={(e) => save.mutate({ mediaAnalysis: { analyzeOnImport: e.target.checked } })} />
          Analyze files on import
        </label>
        <div style={{ height: 8 }} />
        <label className="checkbox">
          <input type="checkbox" checked={ma.allowUnverifiedAudio} onChange={(e) => save.mutate({ mediaAnalysis: { allowUnverifiedAudio: e.target.checked } })} />
          Allow grabbing releases whose audio language cannot be verified
        </label>
        <p className="hint" style={{ marginTop: 4 }}>When off (recommended), releases that cannot be confirmed as English dub or dual audio are rejected rather than silently grabbed.</p>
      </Panel>
      <Panel title="MKV title cleanup">
        <p className="small muted" style={{ marginBottom: 16 }}>
          Removes the embedded title from MKV files (the segment title and any embedded TITLE tag) so media servers show the
          library title instead of the release name. Header-only edits via mkvpropedit — no remux.
        </p>
        <label className="checkbox">
          <input
            type="checkbox"
            checked={mkv.purgeTitlesOnImport !== false}
            onChange={(e) => save.mutate({ mkvCleaner: { purgeTitlesOnImport: e.target.checked } })}
          />
          Purge titles from newly imported MKV files
        </label>
        <div style={{ height: 8 }} />
        <label className="checkbox">
          <input
            type="checkbox"
            checked={!!mkv.purgeTrackTitles}
            onChange={(e) => save.mutate({ mkvCleaner: { purgeTrackTitles: e.target.checked } })}
          />
          Also clear track names (audio and subtitle track titles)
        </label>
        <p className="hint" style={{ marginTop: 4 }}>
          If a file stores its title as a tag, the stale tag block is cleared (mkvpropedit cannot delete a single tag).
          Files hardlinked to a still-seeding download are detached with a one-time copy first, so torrent data is never
          modified. Existing files can be cleaned from a movie’s page or its Files tab.
        </p>
      </Panel>
    </div>
  );
}

function StorageSection() {
  const storage = useApi<{ roots: { path: string; freeBytes: number | null; totalBytes: number | null; libraryBytes: number; belowMinimum: boolean }[]; byKind: { kind: string; bytes: number; files: number }[]; totalLibraryBytes: number }>(["storage"], "/storage");
  const forecast = useApi<{ root: string; growthBytesPerDay: number; daysUntilFull: number | null; insufficientHistory: boolean }[]>(["storage-forecast"], "/storage/forecast");
  const duplicates = useApi<{ key: string; files: { path: string; size: number }[] }[]>(["storage-dupes"], "/storage/duplicates");
  const permissions = useApi<{
    process: { uid: number | null; gid: number | null; platform: string };
    roots: { id: string; path: string; category: string; exists: boolean; readable: boolean; writable: boolean; executable: boolean; ownerUid: number | null; ownerGid: number | null; mode: string | null; error?: string }[];
  }>(["storage-permissions"], "/storage/permissions", { refetchInterval: 60_000 });
  return (
    <div className="grid cols-2" style={{ alignItems: "start" }}>
      <Panel title="Usage">
        {storage.isLoading ? <Loading /> : (
          <>
            <dl className="kv">
              <dt>Library total</dt><dd className="num">{formatBytes(storage.data?.totalLibraryBytes)}</dd>
              {(storage.data?.byKind ?? []).map((k) => (<><dt key={`${k.kind}-dt`}>{k.kind}</dt><dd key={`${k.kind}-dd`} className="num">{formatBytes(k.bytes)} · {k.files} files</dd></>))}
            </dl>
            <div className="section-title">Root folders</div>
            {(storage.data?.roots ?? []).map((r) => (
              <div key={r.path} className="row" style={{ justifyContent: "space-between", padding: "4px 0" }}>
                <span className="mono small truncate" style={{ maxWidth: 300 }}>{r.path}</span>
                <span className="small num">{formatBytes(r.freeBytes)} free {r.belowMinimum && <Badge tone="danger">below minimum</Badge>}</span>
              </div>
            ))}
          </>
        )}
      </Panel>
      <Panel title="Forecast">
        {(forecast.data ?? []).length === 0 ? <Empty title="No data" /> : (
          <table className="table compact">
            <thead><tr><th>Root</th><th className="right">Growth / day</th><th className="right">Days until full</th></tr></thead>
            <tbody>{forecast.data!.map((f) => (
              <tr key={f.root}>
                <td className="mono small">{f.root}</td>
                <td className="right num">{f.insufficientHistory ? "—" : formatBytes(f.growthBytesPerDay)}</td>
                <td className="right num">{f.insufficientHistory ? "Not enough history" : f.daysUntilFull ?? "—"}</td>
              </tr>
            ))}</tbody>
          </table>
        )}
        {forecast.data?.some((f) => f.insufficientHistory) && (
          <p className="hint" style={{ marginTop: 8 }}>Forecast needs at least 30 days of library history.</p>
        )}
      </Panel>
      <Panel title="Permissions (PUID/PGID)" className="grid-span-2">
        {permissions.isLoading ? <Loading /> : !permissions.data ? (
          <Empty title="Could not check permissions">{(permissions.error as Error)?.message}</Empty>
        ) : (
          <>
            <p className="small muted" style={{ marginBottom: 10 }}>
              Whydah is running as <strong>uid {permissions.data.process.uid ?? "—"}:gid {permissions.data.process.gid ?? "—"}</strong>.
              Imports need <strong>write + execute</strong> on the folder; in-place metadata edits need write on the file.
            </p>
            <table className="table compact">
              <thead><tr><th>Root</th><th>Mode</th><th>Owner</th><th>Read</th><th>Write</th><th>Traverse</th></tr></thead>
              <tbody>
                {permissions.data.roots.map((r) => (
                  <tr key={r.id}>
                    <td className="mono small">{r.path}{r.error ? <span style={{ color: "var(--danger)" }}> — {r.error}</span> : null}</td>
                    <td className="mono small">{r.mode ?? "—"}</td>
                    <td className="mono small">{r.ownerUid ?? "—"}:{r.ownerGid ?? "—"}</td>
                    <td><Badge tone={r.readable ? "ok" : "danger"}>{r.readable ? "yes" : "no"}</Badge></td>
                    <td><Badge tone={r.writable ? "ok" : "danger"}>{r.writable ? "yes" : "no"}</Badge></td>
                    <td><Badge tone={r.executable ? "ok" : "danger"}>{r.executable ? "yes" : "no"}</Badge></td>
                  </tr>
                ))}
              </tbody>
            </table>
            {permissions.data.roots.length === 0 && <Empty title="No root folders">Add one under Media Management.</Empty>}
            {permissions.data.roots.some((r) => !r.readable || !r.writable || !r.executable) && (
              <p className="hint" style={{ marginTop: 8 }}>
                Set <code>PUID</code>/<code>PGID</code> to the folder owner/group, or grant that uid/group read, write and traverse.
                The container never recursively chowns <code>/storage</code>. See README → Permissions for examples.
              </p>
            )}
          </>
        )}
      </Panel>
      <Panel title={`Duplicate candidates (${duplicates.data?.length ?? 0})`} className="grid-span-2">
        {(duplicates.data ?? []).length === 0 ? <Empty title="No duplicates detected" /> : (
          <div className="list">
            {duplicates.data!.map((g) => (
              <div key={g.key} className="list-row" style={{ alignItems: "flex-start" }}>
                <div className="col" style={{ flex: 1 }}>
                  {g.files.map((f) => <span key={f.path} className="mono small">{f.path} <span className="dim">({formatBytes(f.size)})</span></span>)}
                </div>
              </div>
            ))}
          </div>
        )}
      </Panel>
      <UnmatchedMediaPanel />
    </div>
  );
}


interface UnmatchedFile {
  id: string;
  path: string;
  size: number;
  kind: string | null;
  parsedTitle: string | null;
  cleanTitle: string | null;
  parsedYear: number | null;
  parsedSeason: number | null;
  parsedEpisode: number | null;
  parsedAbsolute: number | null;
  status: string;
  lastSeenAt: number;
}

function unmatchedLabel(file: UnmatchedFile): string {
  const title = file.cleanTitle ?? file.parsedTitle ?? "Unknown title";
  const year = file.parsedYear ? ` (${file.parsedYear})` : "";
  if (file.parsedSeason !== null && file.parsedEpisode !== null) {
    return `${title}${year} · S${String(file.parsedSeason).padStart(2, "0")}E${String(file.parsedEpisode).padStart(2, "0")}`;
  }
  if (file.parsedAbsolute !== null) return `${title}${year} · #${file.parsedAbsolute}`;
  return `${title}${year}`;
}

function UnmatchedMediaPanel() {
  const toast = useToast();
  const [search, setSearch] = useState("");
  const debounced = useDebounced(search, 300);
  const [showIgnored, setShowIgnored] = useState(false);
  const [matching, setMatching] = useState<UnmatchedFile | null>(null);
  const query = useApi<{ items: UnmatchedFile[]; total: number; unmatchedCount: number; ignoredCount: number }>(
    ["unmatched-media", debounced, showIgnored],
    `/media-files/unmatched?includeIgnored=${showIgnored}&limit=100${debounced ? `&search=${encodeURIComponent(debounced)}` : ""}`,
  );
  const invalidate = [["unmatched-media"], ["storage"], ["library"], ["dashboard"]];
  const ignore = useMutate(async (id: string) => api(`/media-files/${id}/ignore`, { method: "POST", body: {} }), {
    invalidate,
    onSuccess: () => toast("ok", "File hidden from unmatched review"),
    onError: (e) => toast("error", e.message),
  });
  const restore = useMutate(async (id: string) => api(`/media-files/${id}/restore`, { method: "POST", body: {} }), {
    invalidate,
    onSuccess: () => toast("ok", "File restored to unmatched review"),
    onError: (e) => toast("error", e.message),
  });
  const matchAll = useMutate(async () => api<{ jobId: string | null }>("/media-files/match-all", { method: "POST", body: {} }), {
    invalidate: [["jobs"], ["activity"], ["unmatched-media"]],
    onSuccess: (result) => toast(result.jobId ? "ok" : "info", result.jobId ? "Matching queued — progress appears in Jobs" : "Matching is already queued"),
    onError: (e) => toast("error", e.message),
  });

  const items = query.data?.items ?? [];
  return (
    <>
      <Panel
        title={`Unmatched files (${query.data?.unmatchedCount ?? 0})`}
        className="grid-span-2"
        flush
        actions={
          <div className="row" style={{ gap: 8 }}>
            <button className="btn sm" onClick={() => matchAll.mutate(undefined)} disabled={matchAll.isPending || (query.data?.unmatchedCount ?? 0) === 0}>
              {matchAll.isPending ? "Queueing…" : "Match all"}
            </button>
            <button className="btn sm ghost" onClick={() => void query.refetch()} disabled={query.isFetching}>Refresh</button>
          </div>
        }
      >
        <div className="row" style={{ gap: 8, padding: 12, flexWrap: "wrap", borderBottom: "1px solid var(--border)" }}>
          <div className="searchbox" style={{ flex: 1, minWidth: 220 }}>
            <input className="input" style={{ border: 0, background: "transparent" }} placeholder="Filter by path or parsed title…" value={search} onChange={(e) => setSearch(e.target.value)} />
          </div>
          <label className="checkbox small" style={{ margin: 0 }}>
            <input type="checkbox" checked={showIgnored} onChange={(e) => setShowIgnored(e.target.checked)} />
            Show hidden ({(query.data?.ignoredCount ?? 0)})
          </label>
        </div>
        {query.isLoading ? <Loading rows={3} /> : items.length === 0 ? (
          <Empty title={debounced ? "No matches" : "No unmatched files"}>
            {debounced ? "Try a different title or path." : "Files on disk that could not be linked to a library item will appear here."}
          </Empty>
        ) : (
          <div className="table-wrap" style={{ maxHeight: 520, overflow: "auto" }}>
            <table className="table compact" style={{ tableLayout: "fixed" }}>
              <thead><tr><th style={{ width: "62%" }}>File</th><th className="right" style={{ width: 90 }}>Size</th><th style={{ width: 110 }}>Status</th><th style={{ width: 160 }}></th></tr></thead>
              <tbody>{items.map((file) => (
                <tr key={file.id}>
                  <td>
                    <div className="small" style={{ fontWeight: 500 }}>{unmatchedLabel(file)}</div>
                    <div className="mono small truncate dim" style={{ maxWidth: 560 }} title={file.path}>{file.path}</div>
                  </td>
                  <td className="right num">{formatBytes(file.size)}</td>
                  <td><Badge tone={file.status === "ignored" ? undefined : "warn"}>{file.status === "ignored" ? "hidden" : "unmatched"}</Badge></td>
                  <td className="right">
                    <div className="row" style={{ justifyContent: "flex-end", gap: 6 }}>
                      <button className="btn sm" onClick={() => setMatching(file)}>Match…</button>
                      {file.status === "ignored" ? (
                        <button className="btn sm ghost" onClick={() => restore.mutate(file.id)} disabled={restore.isPending}>Restore</button>
                      ) : (
                        <button className="btn sm ghost" onClick={() => ignore.mutate(file.id)} disabled={ignore.isPending}>Hide</button>
                      )}
                    </div>
                  </td>
                </tr>
              ))}</tbody>
            </table>
          </div>
        )}
        <p className="hint" style={{ padding: "8px 12px" }}>
          Matching links the file to an existing library item without moving or renaming it. Match all runs the automatic title/season/episode matcher.
        </p>
      </Panel>
      {matching && (
        <MatchUnmatchedModal
          file={matching}
          onClose={() => setMatching(null)}
          onMatched={() => { setMatching(null); void query.refetch(); }}
        />
      )}
    </>
  );
}

function MatchUnmatchedModal({ file, onClose, onMatched }: { file: UnmatchedFile; onClose: () => void; onMatched: () => void }) {
  const toast = useToast();
  const [search, setSearch] = useState("");
  const debounced = useDebounced(search, 250);
  const results = useApi<{ items: LibraryItem[]; total: number }>(
    ["match-unmatched-search", debounced],
    debounced.length >= 2 ? `/library?search=${encodeURIComponent(debounced)}&limit=8` : null,
  );
  const [selected, setSelected] = useState<LibraryItem | null>(null);
  const [season, setSeason] = useState(file.parsedSeason !== null ? String(file.parsedSeason) : "");
  const [episode, setEpisode] = useState(file.parsedEpisode !== null ? String(file.parsedEpisode) : "");
  const [absolute, setAbsolute] = useState(file.parsedAbsolute !== null ? String(file.parsedAbsolute) : "");
  const match = useMutate(
    async () =>
      api("/media-files/" + file.id + "/match", {
        method: "POST",
        body: {
          itemId: selected!.id,
          season: season === "" ? undefined : Number(season),
          episode: episode === "" ? undefined : Number(episode),
          absolute: absolute === "" ? undefined : Number(absolute),
        },
      }),
    {
      invalidate: [["unmatched-media"], ["storage"], ["library"], ["item"], ["dashboard"]],
      onSuccess: () => { toast("ok", `Matched to ${selected!.title}`); onMatched(); },
      onError: (e) => toast("error", e.message),
    },
  );
  const choose = (item: LibraryItem) => {
    const hasAbsolute = file.parsedAbsolute !== null;
    setSelected(item);
    setSeason(file.parsedSeason !== null ? String(file.parsedSeason) : item.kind !== "movie" && !hasAbsolute ? "1" : "");
    setEpisode(file.parsedEpisode !== null ? String(file.parsedEpisode) : item.kind !== "movie" && !hasAbsolute ? "1" : "");
    setAbsolute(file.parsedAbsolute !== null ? String(file.parsedAbsolute) : "");
  };

  return (
    <Modal
      title="Match unmatched file"
      onClose={onClose}
      wide
      footer={<><button className="btn" onClick={onClose}>Cancel</button><button className="btn primary" disabled={!selected || match.isPending} onClick={() => match.mutate(undefined)}>{match.isPending ? "Matching…" : "Match file"}</button></>}
    >
      <div className="field">
        <label>File</label>
        <div className="mono small" style={{ wordBreak: "break-all" }}>{file.path}</div>
        <span className="hint">{unmatchedLabel(file)} · {formatBytes(file.size)}</span>
      </div>
      {selected ? (
        <div className="col" style={{ gap: 10 }}>
          <div className="row" style={{ justifyContent: "space-between", alignItems: "center" }}>
            <span className="small">Matching to <strong>{selected.title}</strong> <Badge>{selected.kind}</Badge></span>
            <button className="btn sm ghost" onClick={() => setSelected(null)}>Choose another</button>
          </div>
          {selected.kind !== "movie" && (
            <div className="form-row">
              <div className="field">
                <label>Season</label>
                <input className="input" type="number" min={0} placeholder="e.g. 1" value={season} onChange={(e) => setSeason(e.target.value)} />
              </div>
              <div className="field">
                <label>Episode</label>
                <input className="input" type="number" min={0} placeholder="e.g. 4" value={episode} onChange={(e) => setEpisode(e.target.value)} />
              </div>
              <div className="field">
                <label>Absolute episode (optional)</label>
                <input className="input" type="number" min={1} placeholder="anime only" value={absolute} onChange={(e) => setAbsolute(e.target.value)} />
              </div>
            </div>
          )}
          <span className="hint">Season and episode are taken from the filename when available; override them here if necessary.</span>
        </div>
      ) : (
        <>
          <div className="field">
            <label>Find the library item</label>
            <div className="searchbox">
              <input className="input" autoFocus style={{ border: 0, background: "transparent" }} placeholder="Search the library by title…" value={search} onChange={(e) => setSearch(e.target.value)} />
            </div>
          </div>
          {debounced.length < 2 ? (
            <p className="hint">Type at least two characters. The file stays where it is; only the library link changes.</p>
          ) : results.isLoading ? <Loading rows={2} /> : (results.data?.items ?? []).length === 0 ? (
            <Empty title="No library matches">Add the title first, then match this file to it.</Empty>
          ) : (
            <div className="list" style={{ maxHeight: 200, overflow: "auto", border: "1px solid var(--border)", borderRadius: 8 }}>
              {(results.data?.items ?? []).map((item) => (
                <button
                  key={item.id}
                  className="list-row"
                  style={{ width: "100%", textAlign: "left", color: "inherit", background: "none", border: 0, borderBottom: "1px solid var(--border)", cursor: "pointer" }}
                  onClick={() => choose(item)}
                >
                  <span style={{ flex: 1 }}>{item.title}{item.year ? ` (${item.year})` : ""}</span>
                  <Badge>{item.kind}</Badge>
                </button>
              ))}
            </div>
          )}
        </>
      )}
    </Modal>
  );
}

interface MediaServerRow {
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

function MediaServersSection() {
  const toast = useToast();
  const playbackEnabled = useModuleEnabled("playback");
  const servers = useApi<MediaServerRow[]>(["media-servers"], "/config/media-servers");
  const [adding, setAdding] = useState(false);
  const [mapping, setMapping] = useState<MediaServerRow | null>(null);
  const [form, setForm] = useState({ provider: "jellyfin", name: "", url: "", resolveIp: "", token: "" });
  const save = useMutate(async () => api("/config/media-servers", { method: "POST", body: form }), {
    invalidate: [["media-servers"]],
    onSuccess: () => { setAdding(false); setForm({ provider: "jellyfin", name: "", url: "", resolveIp: "", token: "" }); toast("ok", "Media server saved"); },
    onError: (e) => toast("error", e.message),
  });
  const sync = useMutate(async (id: string) => api(`/config/media-servers/${id}/sync`, { method: "POST" }), {
    onSuccess: () => toast("ok", "Watch-history sync queued — see Jobs"),
    onError: (e) => toast("error", e.message),
  });
  const remove = useMutate(async (id: string) => api(`/config/media-servers/${id}`, { method: "DELETE" }), { invalidate: [["media-servers"]] });
  const toggleShare = useMutate(
    async ({ id, shareWatched }: { id: string; shareWatched: boolean }) =>
      api(`/config/media-servers/${id}`, { method: "PATCH", body: { shareWatched } }),
    { invalidate: [["media-servers"]], onError: (e) => toast("error", e.message) },
  );
  const syncWatched = useMutate(async () => api("/config/media-servers/watched-sync", { method: "POST" }), {
    onSuccess: () => toast("ok", "Watched-state sync queued — see Jobs"),
    onError: (e) => toast("error", e.message),
  });
  return (
    <>
      <Panel
        title="Media servers"
        flush
        actions={
          <div className="row" style={{ gap: 6 }}>
            {playbackEnabled && (
              <button className="btn sm" onClick={() => syncWatched.mutate(undefined)} disabled={syncWatched.isPending}>Sync watched state</button>
            )}
            <button className="btn sm primary" onClick={() => setAdding(true)}><IconPlus size={12} /> Connect server</button>
          </div>
        }
      >
        {(servers.data ?? []).length === 0 ? <Empty title="No media servers">Connect Plex, Emby or Jellyfin to import watch history for request cleanup.</Empty> : (
          <table className="table">
            <thead><tr><th>Name</th><th>Type</th><th>URL</th>{playbackEnabled && <th>Watched sync</th>}<th>Last sync</th><th></th></tr></thead>
            <tbody>{servers.data!.map((server) => (
              <tr key={server.id}>
                <td style={{ fontWeight: 500 }}>{server.name}</td>
                <td><Badge>{server.provider}</Badge></td>
                <td className="mono small">{server.url}</td>
                {playbackEnabled && (
                  <td>
                    <select
                      className="select"
                      style={{ height: 24, width: 120 }}
                      value={server.shareWatched ? "on" : "off"}
                      onChange={(e) => toggleShare.mutate({ id: server.id, shareWatched: e.target.value === "on" })}
                    >
                      <option value="off">Off</option>
                      <option value="on">Share plays</option>
                    </select>
                  </td>
                )}
                <td className="small dim">{server.lastSyncAt ? new Date(server.lastSyncAt).toLocaleString() : "never"}</td>
                <td className="right"><div className="row" style={{ justifyContent: "flex-end" }}>{playbackEnabled && <><button className="btn sm" onClick={() => setMapping(server)}>Users</button><button className="btn sm" onClick={() => sync.mutate(server.id)}>Sync now</button></>}<button className="btn sm ghost" onClick={() => remove.mutate(server.id)}>Delete</button></div></td>
              </tr>
            ))}</tbody>
          </table>
        )}
      </Panel>
      {playbackEnabled && (
        <p className="hint" style={{ marginTop: 8 }}>
          Watched sync copies completed plays from a server marked “Share plays” to the other connected servers. It only works for users who have
          a media account linked on both servers (Users &amp; Security → Media accounts). Off by default; only plays are copied, not unwatched state.
        </p>
      )}
      {adding && (
        <Modal title="Connect media server" onClose={() => setAdding(false)} footer={<><button className="btn" onClick={() => setAdding(false)}>Cancel</button><button className="btn primary" disabled={!form.name || !form.url || !form.token} onClick={() => save.mutate(undefined)}>Save</button></>}>
          <div className="form-row">
            <div className="field"><label>Type</label><select className="select" value={form.provider} onChange={(e) => setForm({ ...form, provider: e.target.value })}><option value="jellyfin">Jellyfin</option><option value="emby">Emby</option><option value="plex">Plex</option></select></div>
            <div className="field"><label>Name</label><input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></div>
          </div>
          <div className="form-row"><div className="field"><label>URL</label><input className="input" placeholder="https://emby.example.com" value={form.url} onChange={(e) => setForm({ ...form, url: e.target.value })} /></div><div className="field"><label>Resolve to IP (optional)</label><input className="input" placeholder="192.168.1.10" value={form.resolveIp} onChange={(e) => setForm({ ...form, resolveIp: e.target.value })} /><span className="hint">Use when the domain resolves differently inside the container. Host/SNI are preserved.</span></div></div>
          <div className="field"><label>API token</label><input className="input" type="password" value={form.token} onChange={(e) => setForm({ ...form, token: e.target.value })} /><span className="hint">Jellyfin/Emby API key, or a Plex token with library access.</span></div>
        </Modal>
      )}
      {mapping && <MediaServerUserMapModal server={mapping} onClose={() => setMapping(null)} />}
    </>
  );
}

function MediaServerUserMapModal({ server, onClose }: { server: MediaServerRow; onClose: () => void }) {
  const toast = useToast();
  const providerUsers = useApi<{ users: string[] }>(["media-server-users", server.id], `/config/media-servers/${server.id}/users`);
  const users = useApi<{ id: string; username: string }[]>(["users"], "/users");
  const [map, setMap] = useState<Record<string, string>>(server.userMap);
  const save = useMutate(
    async () => api(`/config/media-servers/${server.id}/user-map`, { method: "PATCH", body: { userMap: map } }),
    {
      invalidate: [["media-servers"]],
      onSuccess: () => { toast("ok", "Media-server users mapped"); onClose(); },
      onError: (e) => toast("error", e.message),
    },
  );
  return (
    <Modal
      title={`Map users — ${server.name}`}
      onClose={onClose}
      wide
      footer={<><button className="btn" onClick={onClose}>Cancel</button><button className="btn primary" onClick={() => save.mutate(undefined)} disabled={save.isPending}>{save.isPending ? "Saving…" : "Save mapping"}</button></>}
    >
      <p className="small muted" style={{ marginTop: 0 }}>
        Map this media server's users to Whydah accounts so playback activity can show who watched what.
      </p>
      {providerUsers.isLoading || users.isLoading ? <Loading rows={2} /> : (providerUsers.data?.users ?? []).length === 0 ? (
        <Empty title="No provider users yet">Run a watch sync or start playback on the server, then map the users that appear.</Empty>
      ) : (
        <div className="col" style={{ gap: 8 }}>
          {(providerUsers.data?.users ?? []).map((providerUser) => (
            <div key={providerUser} className="form-row" style={{ alignItems: "center" }}>
              <div className="field" style={{ flex: 1 }}>
                <label>{providerUser}</label>
              </div>
              <div className="field" style={{ flex: 1 }}>
                <select className="select" value={map[providerUser] ?? ""} onChange={(e) => setMap({ ...map, [providerUser]: e.target.value })}>
                  <option value="">Unmapped</option>
                  {(users.data ?? []).map((user) => <option key={user.id} value={user.id}>{user.username}</option>)}
                </select>
              </div>
            </div>
          ))}
        </div>
      )}
    </Modal>
  );
}

function ImportListsSection() {
  const toast = useToast();
  const requestsEnabled = useModuleEnabled("requests");
  const lists = useApi<{ id: string; name: string; kind: string; enabled: boolean; autoMonitor: boolean; syncIntervalMin: number; lastSyncAt: number | null; settings: { rootFolderId?: string; qualityProfileId?: string } }[]>(["import-lists"], "/config/import-lists");
  const roots = useApi<{ id: string; path: string; category: string }[]>(["root-folders"], "/config/root-folders");
  const profiles = useApi<{ id: string; name: string }[]>(["quality-profiles"], "/config/quality-profiles");
  const [adding, setAdding] = useState(false);
  const [form, setForm] = useState({ name: "", kind: "tmdb-trending-movie", autoMonitor: false, syncIntervalMin: 1440, rootFolderId: "", qualityProfileId: "" });
  const save = useMutate(async () => api("/config/import-lists", { method: "POST", body: form }), {
    invalidate: [["import-lists"]],
    onSuccess: () => { setAdding(false); toast("ok", "Import list saved"); },
    onError: (e) => toast("error", e.message),
  });
  const run = useMutate(async (id: string) => api<{ jobId: string }>(`/config/import-lists/${id}/sync`, { method: "POST" }), {
    onSuccess: () => toast("ok", "Import list sync queued — see Jobs"),
    onError: (e) => toast("error", e.message),
  });
  const remove = useMutate(async (id: string) => api(`/config/import-lists/${id}`, { method: "DELETE" }), { invalidate: [["import-lists"]] });
  return (
    <>
      <Panel title="Import lists" flush actions={<button className="btn sm primary" onClick={() => setAdding(true)}><IconPlus size={12} /> Add list</button>}>
        {(lists.data ?? []).length === 0 ? (
          <Empty title="No import lists">Sync TMDB trending or popular movies and shows into your library.</Empty>
        ) : (
          <table className="table">
            <thead><tr><th>Name</th><th>Type</th><th>Monitoring</th><th>Last sync</th><th></th></tr></thead>
            <tbody>{lists.data!.map((list) => (
              <tr key={list.id}>
                <td style={{ fontWeight: 500 }}>{list.name}</td>
                <td><Badge>{list.kind.replace("tmdb-", "").replace("-", " · ")}</Badge></td>
                <td className="small">{list.autoMonitor ? "Monitored" : "Unmonitored"}</td>
                <td className="small dim">{list.lastSyncAt ? new Date(list.lastSyncAt).toLocaleString() : "never"}</td>
                <td className="right"><div className="row" style={{ justifyContent: "flex-end" }}><button className="btn sm" onClick={() => run.mutate(list.id)} disabled={run.isPending}>Sync</button><button className="btn sm ghost" onClick={() => remove.mutate(list.id)}>Delete</button></div></td>
              </tr>
            ))}</tbody>
          </table>
        )}
      </Panel>
      {adding && (
        <Modal title="Add import list" onClose={() => setAdding(false)} footer={<><button className="btn" onClick={() => setAdding(false)}>Cancel</button><button className="btn primary" disabled={!form.name} onClick={() => save.mutate(undefined)}>Add</button></>}>
          <div className="form-row">
            <div className="field"><label>Name</label><input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></div>
            <div className="field">
              <label>List</label>
              <select className="select" value={form.kind} onChange={(e) => setForm({ ...form, kind: e.target.value })}>
                <option value="tmdb-trending-movie">TMDB trending movies</option>
                <option value="tmdb-trending-series">TMDB trending TV</option>
                <option value="tmdb-popular-movie">TMDB popular movies</option>
                <option value="tmdb-popular-series">TMDB popular TV</option>
              </select>
            </div>
          </div>
          <div className="form-row">
            <div className="field">
              <label>Root folder</label>
              <select className="select" value={form.rootFolderId} onChange={(e) => setForm({ ...form, rootFolderId: e.target.value })}>
                <option value="">First matching root</option>
                {(roots.data ?? []).map((root) => <option key={root.id} value={root.id}>{root.path}</option>)}
              </select>
            </div>
            <div className="field">
              <label>Quality profile</label>
              <select className="select" value={form.qualityProfileId} onChange={(e) => setForm({ ...form, qualityProfileId: e.target.value })}>
                <option value="">First profile</option>
                {(profiles.data ?? []).map((profile) => <option key={profile.id} value={profile.id}>{profile.name}</option>)}
              </select>
            </div>
          </div>
          <div className="form-row">
            <div className="field">
              <label>Sync interval (minutes)</label>
              <input className="input" type="number" min={15} value={form.syncIntervalMin} onChange={(e) => setForm({ ...form, syncIntervalMin: Number(e.target.value) })} />
            </div>
            <div className="field">
              <label>New titles</label>
              <label className="row small" style={{ gap: 6, cursor: "pointer" }}>
                <input type="checkbox" checked={form.autoMonitor} onChange={(e) => setForm({ ...form, autoMonitor: e.target.checked })} />
                Monitor titles added by this list
              </label>
            </div>
          </div>
        </Modal>
      )}
      {requestsEnabled && <RequestListProvidersPanel />}
    </>
  );
}

/**
 * App-level credentials for user request lists. TMDB uses the metadata key;
 * Trakt needs its own API application client id for public lists.
 */
function RequestListProvidersPanel() {
  const toast = useToast();
  const settings = useApi<{ requestLists?: { traktClientId?: string } }>(["settings"], "/settings");
  const [traktClientId, setTraktClientId] = useState("");
  const initialized = useRef(false);
  useEffect(() => {
    if (!settings.data || initialized.current) return;
    initialized.current = true;
    setTraktClientId(settings.data.requestLists?.traktClientId ?? "");
  }, [settings.data]);
  const save = useMutate(async () => api("/settings", { method: "PATCH", body: { requestLists: { traktClientId: traktClientId.trim() } } }), {
    invalidate: [["settings"], ["request-list-providers"]],
    onSuccess: () => toast("ok", "Request list settings saved"),
    onError: (e) => toast("error", e.message),
  });
  return (
    <Panel title="Request list providers">
      <p className="hint" style={{ marginTop: -4 }}>
        Users can follow public TMDB and Trakt lists from the Requests page. IMDb lists are imported from IMDb's CSV export because IMDb blocks server-side access.
      </p>
      <div className="field" style={{ maxWidth: 480 }}>
        <label>Trakt API client id</label>
        <input className="input" value={traktClientId} onChange={(e) => setTraktClientId(e.target.value)} placeholder="Create an API app at trakt.tv/oauth/applications" />
        <span className="hint">Only the client id is needed for public lists. Leave empty to hide Trakt lists.</span>
      </div>
      <button className="btn primary" onClick={() => save.mutate(undefined)} disabled={save.isPending}>Save</button>
    </Panel>
  );
}

function ImportSection() {
  const toast = useToast();
  const [mode, setMode] = useState<"sonarr" | "radarr">("sonarr");
  const [url, setUrl] = useState("");
  const [apiKey, setApiKey] = useState("");
  const [preview, setPreview] = useState<{ total: number; alreadyPresent: number; items: { title: string; alreadyPresent?: boolean; monitored?: boolean; year?: number }[] } | null>(null);
  const roots = useApi<{ id: string; path: string }[]>(["root-folders"], "/config/root-folders");
  const profiles = useApi<{ id: string; name: string }[]>(["quality-profiles"], "/config/quality-profiles");
  const [rootId, setRootId] = useState("");
  const [profileId, setProfileId] = useState("");
  const [busy, setBusy] = useState(false);
  const [renameOpen, setRenameOpen] = useState(false);

  const runPreview = async () => {
    setBusy(true);
    try {
      setPreview(await api(`/import/${mode}/preview`, { method: "POST", body: { url, apiKey } }));
    } catch (err) {
      toast("error", (err as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const commit = async () => {
    setBusy(true);
    try {
      const res = await api<{ imported: string[]; skipped: string[] }>(`/import/${mode}/commit`, { method: "POST", body: { url, apiKey, rootFolderId: rootId || roots.data?.[0]?.id, qualityProfileId: profileId || profiles.data?.[0]?.id, includeMonitored: true, seasonMonitoring: "preserve" } });
      toast("ok", `Imported ${res.imported.length}, skipped ${res.skipped.length}`);
      setPreview(null);
    } catch (err) {
      toast("error", (err as Error).message);
    } finally {
      setBusy(false);
    }
  };

  return (
    <Panel title="Migrate from Sonarr / Radarr" actions={<button className="btn sm" onClick={() => setRenameOpen(true)}>Bulk rename…</button>}>
      <p className="small muted" style={{ marginBottom: 16 }}>
        Preview first. Monitoring states and per-season monitoring are preserved; nothing is monitored automatically beyond what the source app already had.
      </p>
      <Tabs tabs={[{ id: "sonarr", label: "Sonarr" }, { id: "radarr", label: "Radarr" }]} value={mode} onChange={(m) => { setMode(m); setPreview(null); }} />
      <div className="form-row">
        <div className="field"><label>URL</label><input className="input" placeholder="http://sonarr:8989" value={url} onChange={(e) => setUrl(e.target.value)} /></div>
        <div className="field"><label>API key</label><input className="input" value={apiKey} onChange={(e) => setApiKey(e.target.value)} /></div>
      </div>
      <div className="row">
        <button className="btn" disabled={!url || !apiKey || busy} onClick={runPreview}>{busy ? "Loading…" : "Preview import"}</button>
      </div>
      {preview && (
        <>
          <div className="section-title">{preview.total} items · {preview.alreadyPresent} already in Whydah</div>
          <div className="form-row">
            <div className="field"><label>Root folder</label><select className="select" value={rootId || roots.data?.[0]?.id || ""} onChange={(e) => setRootId(e.target.value)}>{(roots.data ?? []).map((r) => <option key={r.id} value={r.id}>{r.path}</option>)}</select></div>
            <div className="field"><label>Quality profile</label><select className="select" value={profileId || profiles.data?.[0]?.id || ""} onChange={(e) => setProfileId(e.target.value)}>{(profiles.data ?? []).map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}</select></div>
          </div>
          <div style={{ maxHeight: 320, overflow: "auto", border: "1px solid var(--border)", borderRadius: 6 }}>
            <table className="table compact">
              <thead><tr><th>Title</th><th>Year</th><th>Monitored</th><th>Status</th></tr></thead>
              <tbody>{preview.items.map((i, idx) => (
                <tr key={`${i.title}-${idx}`}><td>{i.title}</td><td className="num">{i.year ?? "—"}</td><td>{i.monitored ? "yes" : "no"}</td><td>{i.alreadyPresent ? <Badge>present</Badge> : <Badge tone="accent">will import</Badge>}</td></tr>
              ))}</tbody>
            </table>
          </div>
          <div className="form-actions"><button className="btn primary" onClick={commit} disabled={busy}>Import {preview.total - preview.alreadyPresent} items</button></div>
        </>
      )}
      {renameOpen && <BulkRenameModal onClose={() => setRenameOpen(false)} />}
    </Panel>
  );
}

function BulkRenameModal({ onClose }: { onClose: () => void }) {
  const toast = useToast();
  const [preview, setPreview] = useState<{ changes: { fileId: string; oldPath: string; newPath: string; title: string }[]; total: number } | null>(null);
  const [busy, setBusy] = useState(false);
  const [confirming, setConfirming] = useState(false);
  const [kind, setKind] = useState("all");
  const load = async () => {
    setBusy(true);
    try {
      setPreview(await api("/library/rename/preview", { method: "POST", body: kind === "all" ? {} : { kinds: [kind] } }));
    } catch (err) {
      toast("error", (err as Error).message);
    } finally {
      setBusy(false);
    }
  };
  const apply = async () => {
    setBusy(true);
    try {
      const res = await api<{ renamed: number; skipped: number; failed: number }>("/library/rename/apply", { method: "POST", body: kind === "all" ? {} : { kinds: [kind] } });
      toast(res.failed ? "error" : "ok", `${res.renamed} renamed · ${res.skipped} skipped · ${res.failed} failed`);
      setPreview(null);
    } catch (err) {
      toast("error", (err as Error).message);
    } finally {
      setBusy(false);
    }
  };
  return (
    <Modal title="Bulk rename" onClose={onClose} wide footer={<><button className="btn" onClick={onClose}>Close</button>{preview && <button className="btn primary" onClick={() => setConfirming(true)} disabled={busy || preview.total === 0}>Rename {preview.total} files</button>}</>}>
      <p className="small muted" style={{ marginBottom: 12 }}>Files are renamed inside their existing folders using each root folder’s naming preset. Folders are not moved.</p>
      <div className="field" style={{ maxWidth: 220, marginBottom: 12 }}>
        <label>Scope</label>
        <select className="select" value={kind} onChange={(e) => { setKind(e.target.value); setPreview(null); }}>
          <option value="all">Whole library</option>
          <option value="movie">Movies</option>
          <option value="series">TV Shows</option>
          <option value="anime">Anime</option>
        </select>
      </div>
      {!preview ? (
        <button className="btn primary" onClick={load} disabled={busy}>{busy ? "Scanning…" : "Preview renames"}</button>
      ) : preview.total === 0 ? (
        <Empty title="Everything matches">No file names need to change.</Empty>
      ) : (
        <div style={{ maxHeight: 400, overflow: "auto", border: "1px solid var(--border)", borderRadius: 6 }}>
          <table className="table compact">
            <thead><tr><th>Title</th><th>Current</th><th>New</th></tr></thead>
            <tbody>{preview.changes.slice(0, 200).map((change) => (
              <tr key={change.fileId}><td>{change.title}</td><td className="mono small">{change.oldPath.split(/[\/]/).pop()}</td><td className="mono small">{change.newPath.split(/[\/]/).pop()}</td></tr>
            ))}</tbody>
          </table>
        </div>
      )}
      {confirming && preview && <ConfirmDialog title={`Rename ${preview.total} files?`} message={<>This renames every listed file inside its existing folder using the root folder’s naming preset. Review the preview first; the download copies are unaffected and sidecar subtitles are not renamed.</>} confirmLabel="Rename files" onConfirm={() => { setConfirming(false); void apply(); }} onCancel={() => setConfirming(false)} />}
    </Modal>
  );
}

interface SettingsUser {
  id: string;
  username: string;
  role: string;
  accessScope: string;
  requestAutoApprove: boolean;
  requestAutoMonitor: boolean;
  requestAutoSearch: boolean;
  lastLoginAt: number | null;
  disabled: boolean;
  invitePending?: boolean;
  inviteExpiresAt?: number | null;
  apiKeyPrefix: string | null;
}

interface MediaIdentity {
  id: string;
  user_id: string;
  username: string;
  provider: string;
  connection_id: string;
  connection_name: string | null;
  user_username: string | null;
}

function UsersSection({ user }: { user: { id: string; username: string; role: string } }) {
  const toast = useToast();
  const requestsEnabled = useModuleEnabled("requests");
  const users = useApi<SettingsUser[]>(["users"], "/users");
  const connections = useApi<{ id: string; name: string; provider: string }[]>(["media-servers"], "/config/media-servers");
  const identities = useApi<{ identities: MediaIdentity[] }>(["media-identities"], "/config/media-identities");
  const [adding, setAdding] = useState(false);
  const [form, setForm] = useState({ username: "", password: "", role: "user" });
  const [apiKey, setApiKey] = useState<string | null>(null);
  const [inviteLink, setInviteLink] = useState<{ username: string; path: string; expiresAt: number } | null>(null);
  const [importOpen, setImportOpen] = useState(false);
  const [claimOpen, setClaimOpen] = useState(false);
  const [accountsUser, setAccountsUser] = useState<SettingsUser | null>(null);
  const create = useMutate(async () => api("/users", { method: "POST", body: form }), {
    invalidate: [["users"]], onSuccess: () => { toast("ok", "User created"); setAdding(false); setForm({ username: "", password: "", role: "user" }); }, onError: (e) => toast("error", e.message),
  });
  const patch = useMutate(async (vars: { id: string; body: Record<string, unknown> }) => api(`/users/${vars.id}`, { method: "PATCH", body: vars.body }), { invalidate: [["users"]] });
  const del = useMutate(async (id: string) => api(`/users/${id}`, { method: "DELETE" }), { invalidate: [["users"]], onError: (e) => toast("error", e.message) });
  const newKey = useMutate(async () => api<{ key: string }>("/auth/apikey", { method: "POST" }), { onSuccess: (r) => setApiKey(r.key), onError: (e) => toast("error", e.message) });
  const invite = useMutate(
    async (target: SettingsUser) => api<{ path: string; expiresAt: number }>(`/users/${target.id}/invite`, { method: "POST", body: {} }),
    { onError: (e) => toast("error", e.message) },
  );
  const sendInvite = async (target: SettingsUser) => {
    try {
      const result = await invite.mutateAsync(target);
      setInviteLink({ username: target.username, ...result });
    } catch {
      /* toast handled by the mutation */
    }
  };

  return (
    <>
      <Panel
        title="Users"
        flush
        actions={
          <div className="row" style={{ gap: 6 }}>
            <button className="btn sm" onClick={() => setClaimOpen(true)} disabled={(connections.data ?? []).length === 0}>Claim media account</button>
            <button className="btn sm" onClick={() => setImportOpen(true)} disabled={(connections.data ?? []).length === 0}>Import from media server</button>
            <button className="btn sm primary" onClick={() => setAdding(true)}><IconPlus size={12} /> Add user</button>
          </div>
        }
      >
        <div className="table-wrap">
        <table className="table">
          <thead><tr><th>Username</th><th>Role</th><th>Access</th>{requestsEnabled && <th>Requests</th>}<th>Last login</th><th>API key</th><th></th></tr></thead>
          <tbody>{(users.data ?? []).map((u) => (
            <tr key={u.id}>
              <td style={{ fontWeight: 500 }}>
                <span className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                  {u.username}
                  {u.id === user.id && <Badge tone="accent">you</Badge>}
                  {u.disabled && <Badge tone={u.invitePending ? "warn" : undefined}>{u.invitePending ? "Invited" : "Inactive"}</Badge>}
                </span>
                {(identities.data?.identities ?? []).filter((identity) => identity.user_id === u.id).map((identity) => (
                  <div key={identity.id} className="small dim truncate" style={{ maxWidth: 240 }}>{identity.connection_name ?? identity.provider} · {identity.username}</div>
                ))}
              </td>
              <td>
                <select className="select" style={{ height: 24, width: 110 }} value={u.role} onChange={(e) => patch.mutate({ id: u.id, body: { role: e.target.value } })} disabled={u.id === user.id}>
                  <option value="admin">admin</option>
                  <option value="user">user</option>
                  <option value="readonly">readonly</option>
                </select>
              </td>
              <td>
                <select className="select" style={{ height: 24, width: 150 }} value={u.accessScope ?? "limited"} onChange={(e) => patch.mutate({ id: u.id, body: { accessScope: e.target.value } })} disabled={u.role === "admin"}>
                  <option value="full">Full access</option>
                  <option value="limited">View libraries</option>
                  {requestsEnabled && <option value="requests">Requests + Discover</option>}
                </select>
              </td>
              {requestsEnabled && (
              <td>
                <select
                  className="select"
                  style={{ height: 24, width: 190 }}
                  value={!u.requestAutoApprove ? "approval" : !u.requestAutoMonitor ? "auto-unmonitored" : !u.requestAutoSearch ? "auto-monitor" : "auto-search"}
                  onChange={(e) => {
                    const value = e.target.value;
                    const body = value === "approval"
                      ? { requestAutoApprove: false, requestAutoMonitor: true, requestAutoSearch: true }
                      : value === "auto-unmonitored"
                        ? { requestAutoApprove: true, requestAutoMonitor: false, requestAutoSearch: false }
                        : value === "auto-monitor"
                          ? { requestAutoApprove: true, requestAutoMonitor: true, requestAutoSearch: false }
                          : { requestAutoApprove: true, requestAutoMonitor: true, requestAutoSearch: true };
                    patch.mutate({ id: u.id, body });
                  }}
                >
                  <option value="approval">Require approval</option>
                  <option value="auto-unmonitored">Auto · unmonitored</option>
                  <option value="auto-monitor">Auto · monitor only</option>
                  <option value="auto-search">Auto · monitor + search</option>
                </select>
              </td>
              )}
              <td className="small dim"><TimeAgo ts={u.lastLoginAt} /></td>
              <td className="small">{u.apiKeyPrefix ? <span className="mono">{u.apiKeyPrefix}…</span> : <span className="dim">none</span>}</td>
              <td className="right">
                <div className="row" style={{ justifyContent: "flex-end", gap: 4, flexWrap: "wrap" }}>
                  {u.id === user.id && <button className="btn sm" onClick={() => newKey.mutate(undefined)}>Generate API key</button>}
                  {u.disabled && (
                    <button className="btn sm ghost" onClick={() => void sendInvite(u)} disabled={invite.isPending}>
                      {u.invitePending ? "New link" : "Invite link"}
                    </button>
                  )}
                  <button className="btn sm ghost" onClick={() => setAccountsUser(u)}>Media accounts</button>
                  {u.id !== user.id && <button className="btn sm ghost" onClick={() => del.mutate(u.id)}>Delete</button>}
                </div>
              </td>
            </tr>
          ))}</tbody>
        </table>
        </div>
      </Panel>
      {apiKey && (
        <Modal title="API key" onClose={() => setApiKey(null)} footer={<button className="btn primary" onClick={() => setApiKey(null)}>Done</button>}>
          <p className="small muted" style={{ marginBottom: 8 }}>Copy this key now — it will not be shown again.</p>
          <pre className="mono" style={{ background: "var(--surface-1)", padding: 12, borderRadius: 6, overflow: "auto" }}>{apiKey}</pre>
        </Modal>
      )}
      {adding && (
        <Modal title="Add user" onClose={() => setAdding(false)} footer={<><button className="btn" onClick={() => setAdding(false)}>Cancel</button><button className="btn primary" disabled={!form.username || form.password.length < 8} onClick={() => create.mutate(undefined)}>Create</button></>}>
          <div className="field"><label>Username</label><input className="input" value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} /></div>
          <div className="field"><label>Password</label><input className="input" type="password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} /><span className="hint">At least 8 characters.</span></div>
          <div className="field"><label>Role</label><select className="select" value={form.role} onChange={(e) => setForm({ ...form, role: e.target.value })}><option value="user">user</option><option value="readonly">readonly</option><option value="admin">admin</option></select></div>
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
          <p className="hint" style={{ marginTop: 8 }}>
            Generating a new link retires any earlier unused link for this account.
          </p>
        </Modal>
      )}
      {importOpen && (
        <MediaUserImportModal
          connections={connections.data ?? []}
          users={users.data ?? []}
          currentUserId={user.id}
          currentUsername={user.username}
          onClose={() => setImportOpen(false)}
          onDone={async () => {
            setImportOpen(false);
            await Promise.all([users.refetch(), identities.refetch()]);
          }}
        />
      )}
      {claimOpen && (
        <ClaimMediaAccountModal
          currentUserId={user.id}
          currentUsername={user.username}
          connections={connections.data ?? []}
          onClose={() => setClaimOpen(false)}
          onChanged={async () => {
            await Promise.all([users.refetch(), identities.refetch()]);
          }}
        />
      )}
      {accountsUser && (
        <MediaAccountsModal
          user={accountsUser}
          connections={connections.data ?? []}
          identities={identities.data?.identities ?? []}
          onClose={() => setAccountsUser(null)}
          onChanged={async () => {
            await Promise.all([users.refetch(), identities.refetch()]);
          }}
        />
      )}
    </>
  );
}

interface MediaAccountRow {
  providerUserId: string;
  username: string;
  identityId: string | null;
  linkedUserId: string | null;
  linkedUsername: string | null;
}

interface ImportResult {
  providerUserId: string;
  username: string;
  userId: string | null;
  status: "created" | "linked" | "exists";
  invitePath?: string;
}

const POLICY_FLAGS: Record<string, { requestAutoApprove: boolean; requestAutoMonitor: boolean; requestAutoSearch: boolean }> = {
  approval: { requestAutoApprove: false, requestAutoMonitor: true, requestAutoSearch: true },
  "auto-unmonitored": { requestAutoApprove: true, requestAutoMonitor: false, requestAutoSearch: false },
  "auto-monitor": { requestAutoApprove: true, requestAutoMonitor: true, requestAutoSearch: false },
  "auto-search": { requestAutoApprove: true, requestAutoMonitor: true, requestAutoSearch: true },
};

function MediaUserImportModal({
  connections,
  users,
  currentUserId,
  currentUsername,
  onClose,
  onDone,
}: {
  connections: { id: string; name: string; provider: string }[];
  users: SettingsUser[];
  currentUserId: string;
  currentUsername: string;
  onClose: () => void;
  onDone: () => Promise<void> | void;
}) {
  const toast = useToast();
  const requestsEnabled = useModuleEnabled("requests");
  const [connectionId, setConnectionId] = useState(connections[0]?.id ?? "");
  const accounts = useApi<{ connection: { id: string; name: string; provider: string }; accounts: MediaAccountRow[] }>(
    ["media-accounts", connectionId],
    connectionId ? `/config/media-servers/${connectionId}/accounts` : null,
  );
  const [selected, setSelected] = useState<Record<string, boolean>>({});
  const [links, setLinks] = useState<Record<string, string>>({});
  const [role, setRole] = useState("user");
  const [scope, setScope] = useState("limited");
  const [policy, setPolicy] = useState("approval");
  const [createInvites, setCreateInvites] = useState(true);
  const [results, setResults] = useState<ImportResult[] | null>(null);

  useEffect(() => {
    if (!accounts.data) return;
    setSelected(Object.fromEntries(accounts.data.accounts.filter((account) => !account.identityId).map((account) => [account.providerUserId, true])));
    setLinks(
      Object.fromEntries(
        accounts.data.accounts
          .filter((account) => !account.identityId && account.linkedUserId)
          .map((account) => [account.providerUserId, account.linkedUserId!]),
      ),
    );
  }, [accounts.data]);

  const rows = (accounts.data?.accounts ?? []).filter((account) => !account.identityId && selected[account.providerUserId]);
  const run = useMutate(
    async () =>
      api<{ results: ImportResult[] }>(`/config/media-servers/${connectionId}/import-users`, {
        method: "POST",
        body: {
          accounts: rows.map((account) => ({
            providerUserId: account.providerUserId,
            username: account.username,
            linkUserId: links[account.providerUserId] || undefined,
          })),
          role,
          accessScope: scope,
          ...POLICY_FLAGS[policy]!,
          createInvites,
        },
      }),
    { onSuccess: (result) => setResults(result.results), onError: (e) => toast("error", e.message) },
  );

  const copy = (path: string) => {
    void navigator.clipboard.writeText(`${window.location.origin}${path}`).then(
      () => toast("ok", "Invite link copied"),
      () => toast("error", "Could not copy the link"),
    );
  };

  return (
    <Modal
      title={results ? "Import result" : "Import users from a media server"}
      onClose={() => (results ? void onDone() : onClose())}
      wide
      footer={
        results ? (
          <button className="btn primary" onClick={() => void onDone()}>Done</button>
        ) : (
          <>
            <button className="btn" onClick={onClose}>Cancel</button>
            <button className="btn primary" disabled={!rows.length || run.isPending} onClick={() => run.mutate(undefined)}>
              {run.isPending ? "Importing…" : `Import ${rows.length || ""} user${rows.length === 1 ? "" : "s"}`}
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
                  {result.status === "created" ? "Inactive account created" : result.status === "linked" ? "Linked to existing user" : "Already imported"}
                </Badge>
              </span>
              {result.invitePath && (
                <button className="btn sm" onClick={() => copy(result.invitePath!)}>Copy invite link</button>
              )}
            </div>
          ))}
        </div>
      ) : (
        <div className="col" style={{ gap: 14 }}>
          <div className="form-row">
            <div className="field">
              <label>Media server</label>
              <select className="select" value={connectionId} onChange={(event) => setConnectionId(event.target.value)}>
                {connections.map((connection) => (
                  <option key={connection.id} value={connection.id}>{connection.name} ({connection.provider})</option>
                ))}
              </select>
            </div>
            <div className="field">
              <label>Role for new accounts</label>
              <select className="select" value={role} onChange={(event) => { setRole(event.target.value); if (event.target.value === "admin") setScope("full"); }}>
                <option value="user">user</option>
                <option value="readonly">readonly</option>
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
              <select className="select" value={policy} onChange={(event) => setPolicy(event.target.value)}>
                <option value="approval">Require approval</option>
                <option value="auto-unmonitored">Auto · unmonitored</option>
                <option value="auto-monitor">Auto · monitor only</option>
                <option value="auto-search">Auto · monitor + search</option>
              </select>
            </div>
            )}
          </div>
          <label className="row small" style={{ gap: 6 }}>
            <input type="checkbox" checked={createInvites} onChange={(event) => setCreateInvites(event.target.checked)} />
            Create a setup link for each new account
          </label>
          {accounts.isLoading ? (
            <Loading rows={3} />
          ) : accounts.isError ? (
            <Empty title="Could not read that server">{(accounts.error as Error).message}</Empty>
          ) : (accounts.data?.accounts ?? []).length === 0 ? (
            <Empty title="No users found">This media server returned no accounts.</Empty>
          ) : (
            <div className="table-wrap" style={{ maxHeight: 360 }}>
              <table className="table">
                <thead><tr><th></th><th>Server user</th><th>Link to Whydah user</th></tr></thead>
                <tbody>
                  {(accounts.data?.accounts ?? []).map((account) => (
                    <tr key={account.providerUserId}>
                      <td>
                        <input
                          type="checkbox"
                          disabled={!!account.identityId}
                          checked={!account.identityId && !!selected[account.providerUserId]}
                          onChange={(event) => setSelected((current) => ({ ...current, [account.providerUserId]: event.target.checked }))}
                        />
                      </td>
                      <td>
                        <strong>{account.username}</strong>
                        {account.linkedUsername && (
                          <div className="small dim">{account.identityId ? "Already linked to" : "Mapped to"} {account.linkedUsername}</div>
                        )}
                      </td>
                      <td>
                        <select
                          className="select"
                          style={{ height: 26 }}
                          disabled={!!account.identityId || !selected[account.providerUserId]}
                          value={links[account.providerUserId] ?? ""}
                          onChange={(event) => setLinks((current) => ({ ...current, [account.providerUserId]: event.target.value }))}
                        >
                          <option value="">Create a new Whydah account</option>
                          <option value={currentUserId}>Claim as my account ({currentUsername})</option>
                          {users.filter((user) => user.id !== currentUserId).map((user) => <option key={user.id} value={user.id}>{user.username}</option>)}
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

function MediaAccountsModal({
  user,
  connections,
  identities,
  onClose,
  onChanged,
}: {
  user: SettingsUser;
  connections: { id: string; name: string; provider: string }[];
  identities: MediaIdentity[];
  onClose: () => void;
  onChanged: () => Promise<void> | void;
}) {
  const toast = useToast();
  const [connectionId, setConnectionId] = useState(connections[0]?.id ?? "");
  const accounts = useApi<{ accounts: MediaAccountRow[] }>(
    ["media-accounts", connectionId],
    connectionId ? `/config/media-servers/${connectionId}/accounts` : null,
  );
  const linked = identities.filter((identity) => identity.user_id === user.id);
  const link = useMutate(
    async (account: MediaAccountRow) =>
      api(`/users/${user.id}/media-identities`, {
        method: "POST",
        body: { connectionId, providerUserId: account.providerUserId, username: account.username },
      }),
    {
      invalidate: [["media-identities"], ["users"]],
      onSuccess: async () => { toast("ok", "Media account linked"); await onChanged(); },
      onError: (e) => toast("error", e.message),
    },
  );
  const unlink = useMutate(async (identity: MediaIdentity) => api(`/users/${user.id}/media-identities/${identity.id}`, { method: "DELETE" }), {
    invalidate: [["media-identities"], ["users"]],
    onSuccess: async () => { toast("ok", "Media account unlinked"); await onChanged(); },
    onError: (e) => toast("error", e.message),
  });

  return (
    <Modal title={`Media accounts — ${user.username}`} onClose={onClose} wide footer={<button className="btn primary" onClick={onClose}>Done</button>}>
      <div className="col" style={{ gap: 16 }}>
        <div>
          <div className="panel-title" style={{ marginBottom: 8 }}>Linked accounts</div>
          {linked.length === 0 ? (
            <p className="small dim">No media-server accounts linked to this user yet.</p>
          ) : (
            <div className="col" style={{ gap: 6 }}>
              {linked.map((identity) => (
                <div key={identity.id} className="row" style={{ justifyContent: "space-between", gap: 8 }}>
                  <span><strong>{identity.username}</strong> <span className="small dim">on {identity.connection_name ?? identity.provider}</span></span>
                  <button className="btn sm ghost" onClick={() => unlink.mutate(identity)} disabled={unlink.isPending}>Unlink</button>
                </div>
              ))}
            </div>
          )}
        </div>
        <div>
          <div className="panel-title" style={{ marginBottom: 8 }}>Link another account</div>
          <p className="hint" style={{ marginTop: -4, marginBottom: 8 }}>
            Use this to merge a person's Plex and Emby/Jellyfin accounts. Linking an account moves it here and maps their watch history to this user.
          </p>
          <div className="field" style={{ maxWidth: 320 }}>
            <label>Media server</label>
            <select className="select" value={connectionId} onChange={(event) => setConnectionId(event.target.value)}>
              {connections.map((connection) => (
                <option key={connection.id} value={connection.id}>{connection.name} ({connection.provider})</option>
              ))}
            </select>
          </div>
          {accounts.isLoading ? <Loading rows={2} /> : accounts.isError ? (
            <Empty title="Could not read that server">{(accounts.error as Error).message}</Empty>
          ) : (
            <div className="col" style={{ gap: 6 }}>
              {(accounts.data?.accounts ?? []).filter((account) => account.linkedUserId !== user.id).map((account) => (
                <div key={account.providerUserId} className="row" style={{ justifyContent: "space-between", gap: 8 }}>
                  <span>
                    <strong>{account.username}</strong>
                    {account.linkedUsername && <span className="small dim"> · currently linked to {account.linkedUsername}</span>}
                  </span>
                  <button className="btn sm" onClick={() => link.mutate(account)} disabled={link.isPending}>Link</button>
                </div>
              ))}
            </div>
          )}
        </div>
      </div>
    </Modal>
  );
}

function ClaimMediaAccountModal({
  currentUserId,
  currentUsername,
  connections,
  onClose,
  onChanged,
}: {
  currentUserId: string;
  currentUsername: string;
  connections: { id: string; name: string; provider: string }[];
  onClose: () => void;
  onChanged: () => Promise<void> | void;
}) {
  const toast = useToast();
  const [connectionId, setConnectionId] = useState(connections[0]?.id ?? "");
  const accounts = useApi<{ accounts: MediaAccountRow[] }>(
    ["media-accounts", connectionId],
    connectionId ? `/config/media-servers/${connectionId}/accounts` : null,
  );
  const claim = useMutate(
    async (account: MediaAccountRow) =>
      api(`/users/${currentUserId}/media-identities`, {
        method: "POST",
        body: { connectionId, providerUserId: account.providerUserId, username: account.username },
      }),
    {
      invalidate: [["media-identities"], ["users"], ["media-accounts", connectionId]],
      onSuccess: async () => {
        toast("ok", "Media account claimed");
        await Promise.all([accounts.refetch(), onChanged()]);
      },
      onError: (e) => toast("error", e.message),
    },
  );

  return (
    <Modal title="Claim a media account" onClose={onClose} wide footer={<button className="btn primary" onClick={onClose}>Done</button>}>
      <div className="col" style={{ gap: 12 }}>
        <p className="small muted" style={{ marginTop: -4 }}>
          Link a Plex, Emby or Jellyfin account to your Whydah account ({currentUsername}). Its watch history is attributed to you, and future playback follows this mapping.
        </p>
        <div className="field" style={{ maxWidth: 320 }}>
          <label>Media server</label>
          <select className="select" value={connectionId} onChange={(event) => setConnectionId(event.target.value)}>
            {connections.map((connection) => (
              <option key={connection.id} value={connection.id}>{connection.name} ({connection.provider})</option>
            ))}
          </select>
        </div>
        {accounts.isLoading ? <Loading rows={2} /> : accounts.isError ? (
          <Empty title="Could not read that server">{(accounts.error as Error).message}</Empty>
        ) : (
          <div className="col" style={{ gap: 6 }}>
            {(accounts.data?.accounts ?? []).map((account) => {
              const mine = account.linkedUserId === currentUserId;
              return (
                <div key={account.providerUserId} className="row" style={{ justifyContent: "space-between", gap: 8 }}>
                  <span>
                    <strong>{account.username}</strong>
                    {mine && <span className="small dim"> · yours</span>}
                    {!mine && account.linkedUsername && <span className="small dim"> · currently linked to {account.linkedUsername}</span>}
                  </span>
                  {mine ? (
                    <Badge tone="ok">Claimed</Badge>
                  ) : (
                    <button className="btn sm" onClick={() => claim.mutate(account)} disabled={claim.isPending}>
                      {account.linkedUsername ? "Move to me" : "Claim"}
                    </button>
                  )}
                </div>
              );
            })}
          </div>
        )}
      </div>
    </Modal>
  );
}

function ModulesSection() {
  const toast = useToast();
  const modules = useApi<ModulesResponse>(["modules"], "/modules");
  const { settings, save, loading } = useSettings();
  const setEnabled = useMutate(
    async ({ id, enabled }: { id: ModuleId; enabled: boolean }) => {
      const current = (settings?.modules ?? {}) as Record<string, boolean>;
      return api<Settings>("/settings", { method: "PATCH", body: { modules: { ...current, [id]: enabled } } });
    },
    {
      invalidate: [["settings"], ["modules"]],
      onSuccess: () => toast("ok", "Module preference saved — restart Whydah to apply it"),
      onError: (e) => toast("error", e.message),
    },
  );
  if (modules.isLoading || loading || !settings) return <Loading />;
  const data = modules.data;
  if (!data) return <Empty title="Modules unavailable">Could not load the module catalog.</Empty>;
  const overrides = (settings.modules ?? {}) as Record<string, boolean>;

  return (
    <>
      <Panel title="Modules">
        <p className="hint" style={{ marginTop: 0 }}>
          First-party feature packs. Modules are compiled into Whydah; enabling or disabling one changes the UI and jobs after a restart.
        </p>
        <div className="stack">
          {data.modules.map((module) => {
            const pending = overrides[module.id] ?? module.enabled;
            return (
              <div key={module.id} className="row" style={{ alignItems: "flex-start", gap: 12, padding: "10px 0", borderBottom: "1px solid var(--border)" }}>
                <div style={{ flex: 1 }}>
                  <div className="row" style={{ gap: 8, alignItems: "center" }}>
                    <strong>{module.name}</strong>
                    <Badge>{module.kind}</Badge>
                    {!module.available && <Badge tone="warn">not in this deployment</Badge>}
                    {module.available && !module.enabled && module.reason && <Badge tone="warn">{module.reason}</Badge>}
                  </div>
                  <div className="small muted" style={{ marginTop: 4 }}>{module.description}</div>
                  {module.dependsOn.length > 1 && (
                    <div className="small dim" style={{ marginTop: 4 }}>Requires: {module.dependsOn.filter((id) => id !== "core").join(", ")}</div>
                  )}
                </div>
                {module.kind === "core" ? (
                  <Badge tone="accent">always on</Badge>
                ) : (
                  <label className="row" style={{ gap: 8, alignItems: "center", cursor: module.available ? "pointer" : "not-allowed" }}>
                    <input
                      type="checkbox"
                      checked={!!pending}
                      disabled={!module.available || setEnabled.isPending}
                      onChange={(e) => setEnabled.mutate({ id: module.id, enabled: e.target.checked })}
                    />
                    <span className="small">{pending ? "Enabled" : "Disabled"}</span>
                  </label>
                )}
              </div>
            );
          })}
        </div>
        <div className="small muted" style={{ marginTop: 12 }}>
          Module changes apply after restarting the Whydah container. Deployment modules also require the base/full image and container permissions that provide them.
        </div>
      </Panel>
    </>
  );
}

function SystemSection() {
  const toast = useToast();
  const health = useApi<HealthResponse>(["health"], "/system/health", { refetchInterval: 15_000 });
  const backups = useApi<{ id: string; at: number; path: string; kind: string; status: string }[]>(["backups"], "/system/backups");
  const [confirmBackup, setConfirmBackup] = useState(false);
  const backup = useMutate(async () => api<{ jobId: string }>("/system/backup", { method: "POST" }), {
    invalidate: [["jobs"]],
    onSuccess: () => toast("ok", "Backup queued — see Jobs"),
  });
  return (
    <div className="grid cols-2" style={{ alignItems: "start" }}>
      <Panel title="Health">
        {health.isLoading ? <Loading /> : (
          <dl className="kv">
            <dt>Database</dt><dd>{health.data?.database.ok ? <Badge tone="ok">{health.data.database.driver}</Badge> : <Badge tone="danger">down</Badge>}</dd>
            <dt>Uptime</dt><dd className="num">{Math.floor((health.data?.uptimeMs ?? 0) / 3600_000)}h</dd>
            <dt>Jobs</dt><dd>{health.data?.jobs.running} running · {health.data?.jobs.queued} queued · {health.data?.jobs.failed} failed</dd>
            <dt>Memory</dt><dd className="num">{formatBytes((health.data as unknown as { memory?: { rss: number } })?.memory?.rss)}</dd>
            {(health.data?.indexers ?? []).map((i) => (<><dt key={`${i.id}-dt`}>{i.name}</dt><dd key={`${i.id}-dd`}>{i.health?.ok === false ? <Badge tone="danger">{i.health.error}</Badge> : <Badge tone="ok">ok</Badge>}</dd></>))}
            {(health.data?.downloadClients ?? []).map((c) => (<><dt key={`${c.id}-dt`}>{c.name}</dt><dd key={`${c.id}-dd`}>{c.health?.ok === false ? <Badge tone="danger">{c.health.error}</Badge> : <Badge tone="ok">ok</Badge>}</dd></>))}
          </dl>
        )}
      </Panel>
      <Panel title="Backups" flush actions={<button className="btn sm" onClick={() => setConfirmBackup(true)}>Back up now</button>}>
        {(backups.data ?? []).length === 0 ? <Empty title="No backups">Backups run nightly when enabled in General settings.</Empty> : (
          <table className="table compact">
            <thead><tr><th>When</th><th>Path</th><th>Status</th></tr></thead>
            <tbody>{backups.data!.map((b) => (<tr key={b.id}><td className="small"><TimeAgo ts={b.at} /></td><td className="mono small truncate" style={{ maxWidth: 300 }}>{b.path}</td><td><Badge tone={b.status === "ok" ? "ok" : "danger"}>{b.status}</Badge></td></tr>))}</tbody>
          </table>
        )}
      </Panel>
      {confirmBackup && (
        <ConfirmDialog title="Run backup" message="Create a database backup now? It runs as a background job." confirmLabel="Back up" onCancel={() => setConfirmBackup(false)} onConfirm={() => { setConfirmBackup(false); backup.mutate(undefined); }} />
      )}
    </div>
  );
}

function AutomationSection() {
  const rules = useApi<{ id: string; name: string; triggerType: string; actions: { type: string }[]; enabled: boolean; dryRun: boolean; lastRunAt: number | null }[]>(["automation-rules"], "/automation/rules");
  const catalog = useApi<{ triggers: { type: string; label: string }[]; actions: { type: string; label: string }[] }>(["automation-catalog"], "/automation/catalog");
  const toast = useToast();
  const [adding, setAdding] = useState(false);
  const [form, setForm] = useState({ name: "", triggerType: "media.imported", action: "notify", dryRun: true });
  const create = useMutate(async () => api("/automation/rules", { method: "POST", body: { name: form.name, triggerType: form.triggerType, conditions: null, actions: [{ type: form.action, params: {} }], enabled: true, dryRun: form.dryRun } }), {
    invalidate: [["automation-rules"]], onSuccess: () => { toast("ok", "Rule created"); setAdding(false); }, onError: (e) => toast("error", e.message),
  });
  const del = useMutate(async (id: string) => api(`/automation/rules/${id}`, { method: "DELETE" }), { invalidate: [["automation-rules"]] });
  const test = useMutate(async (id: string) => api<{ matched: boolean; executed: string[]; skipped: string[] }>(`/automation/rules/${id}/test`, { method: "POST", body: { context: {} } }), {
    onSuccess: (r) => toast(r.matched ? "info" : "info", r.matched ? `Dry run: ${r.skipped.length} action(s) would run` : "Conditions did not match"),
  });

  return (
    <>
      <Panel title="Automation rules" flush actions={<button className="btn sm primary" onClick={() => setAdding(true)}><IconPlus size={12} /> New rule</button>}>
        {(rules.data ?? []).length === 0 ? <Empty title="No automation rules">Bind a trigger (download completed, VPN down, disk low…) to actions (notify, search, tag…).</Empty> : (
          <table className="table">
            <thead><tr><th>Rule</th><th>Trigger</th><th>Actions</th><th>Mode</th><th>Last run</th><th></th></tr></thead>
            <tbody>{rules.data!.map((r) => (
              <tr key={r.id}>
                <td style={{ fontWeight: 500 }}>{r.name}</td>
                <td><Badge>{r.triggerType}</Badge></td>
                <td className="small">{r.actions.map((a) => a.type).join(", ")}</td>
                <td>{r.dryRun ? <Badge tone="info">dry run</Badge> : r.enabled ? <Badge tone="ok">live</Badge> : <Badge>disabled</Badge>}</td>
                <td className="small dim"><TimeAgo ts={r.lastRunAt} /></td>
                <td className="right"><div className="row" style={{ justifyContent: "flex-end" }}><button className="btn sm" onClick={() => test.mutate(r.id)}>Simulate</button><button className="btn sm ghost" onClick={() => del.mutate(r.id)}>Delete</button></div></td>
              </tr>
            ))}</tbody>
          </table>
        )}
      </Panel>
      {adding && (
        <Modal title="New automation rule" onClose={() => setAdding(false)} footer={<><button className="btn" onClick={() => setAdding(false)}>Cancel</button><button className="btn primary" disabled={!form.name} onClick={() => create.mutate(undefined)}>Create</button></>}>
          <div className="field"><label>Name</label><input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></div>
          <div className="field"><label>Trigger</label><select className="select" value={form.triggerType} onChange={(e) => setForm({ ...form, triggerType: e.target.value })}>{(catalog.data?.triggers ?? []).map((t) => <option key={t.type} value={t.type}>{t.label}</option>)}</select></div>
          <div className="field"><label>Action</label><select className="select" value={form.action} onChange={(e) => setForm({ ...form, action: e.target.value })}>{(catalog.data?.actions ?? []).map((a) => <option key={a.type} value={a.type}>{a.label}</option>)}</select></div>
          <label className="checkbox"><input type="checkbox" checked={form.dryRun} onChange={(e) => setForm({ ...form, dryRun: e.target.checked })} />Start in dry-run mode</label>
        </Modal>
      )}
    </>
  );
}

function NotificationsSection() {
  const toast = useToast();
  const providers = useApi<{ id: string; kind: string; name: string; enabled: boolean; hasSettings: boolean }[]>(["notification-providers"], "/notifications");
  const [adding, setAdding] = useState(false);
  const [kind, setKind] = useState("discord");
  const [name, setName] = useState("");
  const [webhook, setWebhook] = useState("");
  const create = useMutate(async () => api("/notifications", { method: "POST", body: { kind, name: name || kind, settings: kind === "discord" ? { webhookUrl: webhook } : kind === "webhook" ? { url: webhook } : {} } }), {
    invalidate: [["notification-providers"]], onSuccess: () => { toast("ok", "Provider added"); setAdding(false); }, onError: (e) => toast("error", e.message),
  });
  const test = useMutate(async (id: string) => api<{ ok: boolean; error?: string }>(`/notifications/${id}/test`, { method: "POST" }), {
    onSuccess: (r) => toast(r.ok ? "ok" : "error", r.ok ? "Test notification sent" : r.error ?? "Failed"),
  });
  const del = useMutate(async (id: string) => api(`/notifications/${id}`, { method: "DELETE" }), { invalidate: [["notification-providers"]] });
  return (
    <>
      <Panel title="Notification providers" flush actions={<button className="btn sm primary" onClick={() => setAdding(true)}><IconPlus size={12} /> Add provider</button>}>
        {(providers.data ?? []).length === 0 ? <Empty title="No notification providers">Discord, Telegram, Pushover, Email and generic webhooks are supported.</Empty> : (
          <table className="table">
            <thead><tr><th>Name</th><th>Kind</th><th>Configured</th><th></th></tr></thead>
            <tbody>{providers.data!.map((p) => (
              <tr key={p.id}><td>{p.name}</td><td><Badge>{p.kind}</Badge></td><td>{p.hasSettings ? <Badge tone="ok">yes</Badge> : <Badge tone="warn">no</Badge>}</td><td className="right"><div className="row" style={{ justifyContent: "flex-end" }}><button className="btn sm" onClick={() => test.mutate(p.id)}>Test</button><button className="btn sm ghost" onClick={() => del.mutate(p.id)}>Delete</button></div></td></tr>
            ))}</tbody>
          </table>
        )}
      </Panel>
      {adding && (
        <Modal title="Add notification provider" onClose={() => setAdding(false)} footer={<><button className="btn" onClick={() => setAdding(false)}>Cancel</button><button className="btn primary" onClick={() => create.mutate(undefined)}>Add</button></>}>
          <div className="field"><label>Kind</label><select className="select" value={kind} onChange={(e) => setKind(e.target.value)}><option value="discord">Discord</option><option value="telegram">Telegram</option><option value="pushover">Pushover</option><option value="webhook">Webhook</option><option value="email">Email</option></select></div>
          <div className="field"><label>Name</label><input className="input" value={name} onChange={(e) => setName(e.target.value)} placeholder={kind} /></div>
          {(kind === "discord" || kind === "webhook") && (
            <div className="field"><label>{kind === "discord" ? "Webhook URL" : "URL"}</label><input className="input" value={webhook} onChange={(e) => setWebhook(e.target.value)} /></div>
          )}
        </Modal>
      )}
    </>
  );
}


function MusicSection() {
  const toast = useToast();
  const prefs = useApi<{ preferences: Record<string, any> }>(["music", "preferences"], "/music/preferences");
  const [form, setForm] = useState<Record<string, any> | null>(null);
  useEffect(() => {
    if (prefs.data?.preferences) setForm(prefs.data.preferences);
  }, [prefs.data]);
  const save = useMutate(
    (patch: Record<string, unknown>) => api("/music/preferences", { method: "PUT", body: patch }),
    { invalidate: [["music", "preferences"]], onSuccess: () => toast("ok", "Music settings saved"), onError: (e) => toast("error", e.message) },
  );
  if (!form) return <Loading />;
  const set = (key: string, value: unknown) => setForm({ ...form, [key]: value });
  return (
    <div className="col" style={{ gap: 16 }}>
      <Panel title="Music playback & delivery">
        <div className="form-row">
          <div className="field">
            <label>Streaming quality</label>
            <select className="select" value={form.streamingQuality} onChange={(e) => set("streamingQuality", e.target.value)}>
              <option value="auto">Auto</option>
              <option value="data-saver">Data saver</option>
              <option value="balanced">Balanced</option>
              <option value="high">High</option>
              <option value="premium">Premium</option>
              <option value="original">Original (no conversion)</option>
            </select>
          </div>
          <div className="field">
            <label>Download quality profile</label>
            <input className="input" value={form.downloadProfile} onChange={(e) => set("downloadProfile", e.target.value)} />
          </div>
          <div className="field">
            <label>Original retention</label>
            <select className="select" value={form.originalRetention} onChange={(e) => set("originalRetention", e.target.value)}>
              <option value="keep">Keep originals</option>
              <option value="delete">Delete originals after conversion</option>
              <option value="ask">Keep and mark for review</option>
            </select>
          </div>
          <div className="field">
            <label>Lossless fallback</label>
            <select className="select" value={form.fallbackPolicy} onChange={(e) => set("fallbackPolicy", e.target.value)}>
              <option value="best">Keep best available source</option>
              <option value="skip">Skip the track</option>
              <option value="approve">Keep for review</option>
            </select>
          </div>
        </div>
        <div className="form-row">
          <div className="field">
            <label>Download source</label>
            <select className="select" value={form.downloadSource} onChange={(e) => set("downloadSource", e.target.value)}>
              <option value="automatic">Automatic (Tidal → YouTube)</option>
              <option value="tidal">Tidal only</option>
              <option value="youtube">YouTube only</option>
            </select>
          </div>
          <div className="field">
            <label>Tidal quality</label>
            <select className="select" value={form.tidalQuality} onChange={(e) => set("tidalQuality", e.target.value)}>
              <option value="HI_RES_LOSSLESS">Hi-Res Lossless</option>
              <option value="LOSSLESS">Lossless</option>
              <option value="HIGH">High</option>
              <option value="LOW">Low</option>
            </select>
          </div>
          <div className="field">
            <label>Default music folder (relative to storage)</label>
            <input className="input" value={form.defaultRoot} onChange={(e) => set("defaultRoot", e.target.value)} />
          </div>
          <div className="field">
            <label>Stream cache (MB)</label>
            <input className="input" type="number" min={64} max={4096} value={form.cacheLimitMb} onChange={(e) => set("cacheLimitMb", Number(e.target.value))} />
          </div>
        </div>
        <div className="row" style={{ gap: 12, alignItems: "center", marginTop: 8 }}>
          <label className="row" style={{ gap: 8 }}>
            <input type="checkbox" checked={!!form.transcodingEnabled} onChange={(e) => set("transcodingEnabled", e.target.checked)} />
            Enable transcoding on downloads/imports
          </label>
          <button
            className="btn primary"
            disabled={save.isPending}
            onClick={() => save.mutate({
              streamingQuality: form.streamingQuality,
              downloadProfile: form.downloadProfile,
              originalRetention: form.originalRetention,
              fallbackPolicy: form.fallbackPolicy,
              downloadSource: form.downloadSource,
              tidalQuality: form.tidalQuality,
              defaultRoot: form.defaultRoot,
              cacheLimitMb: form.cacheLimitMb,
              transcodingEnabled: !!form.transcodingEnabled,
            })}
          >
            Save music settings
          </button>
        </div>
      </Panel>
      <TidalSettings />
      <Panel title="Shortcuts">
        <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
          <button className="btn" onClick={() => navigate("/music/discover")}>Download links & TIDAL</button>
          <button className="btn" onClick={() => navigate("/music/import")}>Music import & providers</button>
          <button className="btn" onClick={() => navigate("/music/wanted")}>Wanted & audio preferences</button>
          <button className="btn" onClick={() => navigate("/music/organize")}>Organize files</button>
          <button className="btn" onClick={() => navigate("/music")}>Open music library</button>
        </div>
      </Panel>
    </div>
  );
}
