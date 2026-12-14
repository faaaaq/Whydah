import { useMemo, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { navigate } from "../App.js";
import { Badge, ConfirmDialog, Empty, Loading, PageHead, Panel, Stat, Tabs, TimeAgo, useToast } from "../components/ui.js";
import { SubtitleFileTable, type SubtitleFileInventory, type SubtitleLanguageRequirement, type SubtitleProfile } from "../components/SubtitleManager.js";
import { useModuleEnabled } from "../modules.js";

type SubtitleTab = "wanted" | "history" | "profiles";

export function SubtitlesPage() {
  const subtitlesEnabled = useModuleEnabled("subtitles");
  const [tab, setTab] = useState<SubtitleTab>("wanted");

  if (!subtitlesEnabled) {
    return (
      <Panel title="Subtitles">
        <Empty title="Subtitles module is off" action={<button className="btn sm" onClick={() => navigate("/settings/modules")}>Open Modules settings</button>}>
          Turn on the optional Subtitles module in Settings → Modules, then restart Whydah to load it.
        </Empty>
      </Panel>
    );
  }

  return (
    <>
      <PageHead title="Subtitles" sub="Bazarr-style wanted tracking, language profiles, downloads and history" actions={<button className="btn" onClick={() => navigate("/settings/subtitles")}>Provider & automation settings</button>} />
      <Tabs value={tab} onChange={setTab} tabs={[{ id: "wanted", label: "Wanted" }, { id: "history", label: "History" }, { id: "profiles", label: "Language profiles" }]} />
      <div style={{ height: 16 }} />
      {tab === "wanted" && <WantedView />}
      {tab === "history" && <HistoryView />}
      {tab === "profiles" && <ProfilesView />}
    </>
  );
}

interface WantedResponse {
  items: SubtitleFileInventory[];
  total: number;
  hasMore: boolean;
  summary: { movies: number; series: number; anime: number; languages: Record<string, number> };
}

function WantedView() {
  const [kind, setKind] = useState("");
  const [language, setLanguage] = useState("");
  const [autoOnly, setAutoOnly] = useState(false);
  const [offset, setOffset] = useState(0);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const toast = useToast();
  const params = new URLSearchParams({ limit: "50", offset: String(offset) });
  if (kind) params.set("kind", kind);
  if (language.trim()) params.set("language", language.trim());
  if (autoOnly) params.set("autoOnly", "true");
  const wanted = useApi<WantedResponse>(["subtitle-wanted", kind, language, autoOnly, offset], `/subtitles/wanted?${params}`);
  const profiles = useApi<{ profiles: SubtitleProfile[] }>(["subtitle-profiles"], "/subtitles/profiles");
  const refresh = [["subtitle-wanted"], ["item-subtitles"], ["subtitle-history"]];
  const bulk = useMutate(
    async (body: Record<string, unknown>) => api("/subtitles/bulk", { method: "PATCH", body: { ids: [...selected], ...body } }),
    { invalidate: refresh, onSuccess: () => { toast("ok", "Selected items updated"); setSelected(new Set()); }, onError: (error) => toast("error", error.message) },
  );
  const search = useMutate(
    async (itemIds?: string[]) => api("/subtitles/wanted", { method: "POST", body: itemIds?.length ? { itemIds } : {} }),
    { invalidate: refresh, onSuccess: () => toast("ok", "Wanted search queued with the configured caps"), onError: (error) => toast("error", error.message) },
  );
  const rescan = useMutate(async () => api("/subtitles/inventory", { method: "POST", body: {} }), {
    invalidate: refresh,
    onSuccess: () => toast("ok", "Subtitle inventory scan queued"),
    onError: (error) => toast("error", error.message),
  });
  const visible = useMemo(() => wanted.data?.items ?? [], [wanted.data]);

  return (
    <div className="col" style={{ gap: 16 }}>
      <div className="grid" style={{ gridTemplateColumns: "repeat(auto-fit, minmax(170px, 1fr))", gap: 12 }}>
        <Stat label="Wanted files" value={wanted.data?.total ?? "—"} detail={wanted.data?.hasMore ? "First 500 shown" : "Missing requirements"} />
        <Stat label="Movies" value={wanted.data?.summary.movies ?? "—"} />
        <Stat label="TV Shows" value={wanted.data?.summary.series ?? "—"} />
        <Stat label="Anime" value={wanted.data?.summary.anime ?? "—"} />
      </div>
      <Panel
        title="Wanted subtitles"
        actions={
          <div className="row" style={{ flexWrap: "wrap" }}>
            <button className="btn sm" disabled={rescan.isPending} onClick={() => rescan.mutate(undefined)}>Refresh inventory</button>
            <button className="btn sm primary" disabled={search.isPending} onClick={() => search.mutate(undefined)}>Search wanted</button>
          </div>
        }
      >
        <div className="row" style={{ marginBottom: 12, flexWrap: "wrap" }}>
          <select className="select" value={kind} onChange={(event) => { setKind(event.target.value); setOffset(0); }} aria-label="Library filter">
            <option value="">All libraries</option><option value="movie">Movies</option><option value="series">TV Shows</option><option value="anime">Anime</option>
          </select>
          <input className="input" style={{ width: 150 }} value={language} onChange={(event) => { setLanguage(event.target.value); setOffset(0); }} placeholder="Language (en)" aria-label="Missing language" />
          <label className="checkbox"><input type="checkbox" checked={autoOnly} onChange={(event) => { setAutoOnly(event.target.checked); setOffset(0); }} /> Auto subtitles only</label>
          <span className="small dim">Automatic searches also require the global automation switch.</span>
        </div>
        {selected.size > 0 && (
          <div className="bulk-bar">
            <strong>{selected.size} item{selected.size === 1 ? "" : "s"} selected</strong>
            <button className="btn sm" disabled={bulk.isPending} onClick={() => bulk.mutate({ autoDownload: true })}>Auto on</button>
            <button className="btn sm" disabled={bulk.isPending} onClick={() => bulk.mutate({ autoDownload: false })}>Auto off</button>
            <select className="select sm" value="" onChange={(event) => {
              if (!event.target.value) return;
              void bulk.mutate({ profileId: event.target.value === "__default" ? null : event.target.value });
            }}>
              <option value="">Assign profile…</option><option value="__default">Default English</option>
              {(profiles.data?.profiles ?? []).map((profile) => <option key={profile.id} value={profile.id}>{profile.name}</option>)}
            </select>
            <button className="btn sm primary" disabled={search.isPending} onClick={() => search.mutate([...selected])}>Search selected</button>
            <button className="btn ghost sm" onClick={() => setSelected(new Set())}>Clear</button>
          </div>
        )}
        {wanted.isLoading ? <Loading rows={5} /> : wanted.error ? <Empty title="Could not load wanted subtitles">{(wanted.error as Error).message}</Empty> : visible.length === 0 ? (
          <Empty title="No missing subtitles">Every mapped file satisfies its language profile, or no inventory has been scanned yet. Try Refresh inventory.</Empty>
        ) : (
          <SubtitleFileTable
            files={visible}
            canManage
            selectedItems={selected}
            onSelectItem={(itemId) => setSelected((current) => {
              const next = new Set(current);
              if (next.has(itemId)) next.delete(itemId); else next.add(itemId);
              return next;
            })}
          />
        )}
        <div className="row" style={{ marginTop: 12 }}>
          <button className="btn sm" disabled={offset === 0} onClick={() => setOffset(Math.max(0, offset - 50))}>Previous</button>
          <span className="small dim">{offset + 1}–{Math.min(offset + 50, wanted.data?.total ?? 0)} of {wanted.data?.total ?? 0}{wanted.data?.hasMore ? "+" : ""}</span>
          <button className="btn sm" disabled={offset + 50 >= (wanted.data?.total ?? 0)} onClick={() => setOffset(offset + 50)}>Next</button>
        </div>
      </Panel>
    </div>
  );
}

interface HistoryRow {
  id: string;
  action: string;
  status: "completed" | "failed";
  item_title: string | null;
  season_number: number | null;
  episode_number: number | null;
  episode_title: string | null;
  language: string | null;
  provider_id: string | null;
  release_name: string | null;
  path: string | null;
  detail: string | null;
  created_at: number;
}

function HistoryView() {
  const [action, setAction] = useState("");
  const [status, setStatus] = useState("");
  const params = new URLSearchParams({ limit: "100" });
  if (action) params.set("action", action);
  if (status) params.set("status", status);
  const history = useApi<{ items: HistoryRow[] }>(["subtitle-history", action, status], `/subtitles/history?${params}`);

  return (
    <Panel title="Subtitle history" actions={<span className="small dim">Latest 100 events</span>}>
      <div className="row" style={{ marginBottom: 12 }}>
        <select className="select" value={action} onChange={(event) => setAction(event.target.value)} aria-label="History action">
          <option value="">All actions</option>{["search", "download", "upgrade", "upload", "delete"].map((entry) => <option key={entry}>{entry}</option>)}
        </select>
        <select className="select" value={status} onChange={(event) => setStatus(event.target.value)} aria-label="History status">
          <option value="">All statuses</option><option value="completed">Completed</option><option value="failed">Failed</option>
        </select>
      </div>
      {history.isLoading ? <Loading rows={4} /> : (history.data?.items ?? []).length === 0 ? <Empty title="No subtitle history">Searches, downloads, uploads and deletions will appear here.</Empty> : (
        <div className="table-wrap"><table className="table compact"><thead><tr><th>When</th><th>Title</th><th>Action</th><th>Language</th><th>Provider / release</th><th>Status</th></tr></thead><tbody>
          {(history.data?.items ?? []).map((row) => (
            <tr key={row.id}>
              <td><TimeAgo ts={row.created_at} /></td>
              <td><strong>{row.item_title ?? "Deleted item"}</strong>{row.season_number !== null && <div className="small dim">S{String(row.season_number).padStart(2, "0")}E{String(row.episode_number ?? 0).padStart(2, "0")} · {row.episode_title}</div>}</td>
              <td><Badge>{row.action}</Badge></td>
              <td>{row.language?.toUpperCase() ?? "—"}</td>
              <td><div className="truncate" style={{ maxWidth: 360 }} title={row.release_name ?? undefined}>{row.provider_id ?? "local"}{row.release_name ? ` · ${row.release_name}` : ""}</div>{row.detail && <div className="small dim">{row.detail}</div>}</td>
              <td><Badge tone={row.status === "completed" ? "ok" : "danger"}>{row.status}</Badge></td>
            </tr>
          ))}
        </tbody></table></div>
      )}
    </Panel>
  );
}

interface ProfileForm {
  id?: string;
  name: string;
  languages: SubtitleLanguageRequirement[];
  isDefault: boolean;
}

const emptyProfile: ProfileForm = { name: "", languages: [{ language: "en", forced: "any", hearingImpaired: "any" }], isDefault: false };

function ProfilesView() {
  const profiles = useApi<{ profiles: SubtitleProfile[] }>(["subtitle-profiles"], "/subtitles/profiles");
  const [form, setForm] = useState<ProfileForm>(emptyProfile);
  const [confirmDelete, setConfirmDelete] = useState(false);
  const toast = useToast();
  const save = useMutate(
    async () => api(`/subtitles/profiles${form.id ? `/${form.id}` : ""}`, { method: form.id ? "PATCH" : "POST", body: form }),
    { invalidate: [["subtitle-profiles"], ["subtitle-wanted"], ["item-subtitles"]], onSuccess: () => toast("ok", "Language profile saved"), onError: (error) => toast("error", error.message) },
  );
  const remove = useMutate(async (id: string) => api(`/subtitles/profiles/${id}`, { method: "DELETE" }), {
    invalidate: [["subtitle-profiles"], ["subtitle-wanted"]],
    onSuccess: () => { setForm(emptyProfile); setConfirmDelete(false); toast("ok", "Profile deleted"); },
    onError: (error) => toast("error", error.message),
  });
  const updateLanguage = (index: number, patch: Partial<SubtitleLanguageRequirement>) => {
    setForm((current) => ({ ...current, languages: current.languages.map((entry, position) => position === index ? { ...entry, ...patch } : entry) }));
  };

  return (
    <div className="grid" style={{ gridTemplateColumns: "minmax(220px, 0.6fr) minmax(0, 1.4fr)", gap: 16, alignItems: "start" }}>
      <Panel title="Language profiles" actions={<button className="btn sm" onClick={() => setForm(emptyProfile)}>New profile</button>}>
        {profiles.isLoading ? <Loading rows={3} /> : <div className="col" style={{ gap: 6 }}>
          {(profiles.data?.profiles ?? []).map((profile) => (
            <button key={profile.id} className={`nav-item ${form.id === profile.id ? "active" : ""}`} onClick={() => setForm({ id: profile.id, name: profile.name, languages: profile.languages.map((entry) => ({ ...entry })), isDefault: profile.isDefault })}>
              {profile.name}{profile.isDefault ? " · default" : ""}
            </button>
          ))}
        </div>}
      </Panel>
      <Panel title={form.id ? `Edit ${form.name}` : "New language profile"}>
        <div className="field"><label>Profile name</label><input className="input" value={form.name} onChange={(event) => setForm({ ...form, name: event.target.value })} placeholder="English, English SDH, Japanese…" /></div>
        <div className="col" style={{ gap: 10 }}>
          {form.languages.map((requirement, index) => (
            <div className="row" key={index} style={{ flexWrap: "wrap" }}>
              <input className="input" style={{ width: 110 }} value={requirement.language} onChange={(event) => updateLanguage(index, { language: event.target.value })} aria-label="Language code" />
              <select className="select" value={requirement.forced} onChange={(event) => updateLanguage(index, { forced: event.target.value as SubtitleLanguageRequirement["forced"] })} aria-label="Forced requirement">
                <option value="any">Full subtitles</option><option value="only">Forced only</option><option value="never">Exclude forced</option>
              </select>
              <select className="select" value={requirement.hearingImpaired} onChange={(event) => updateLanguage(index, { hearingImpaired: event.target.value as SubtitleLanguageRequirement["hearingImpaired"] })} aria-label="Hearing impaired requirement">
                <option value="any">Any SDH</option><option value="only">SDH only</option><option value="never">Exclude SDH</option>
              </select>
              <button className="btn ghost sm" disabled={form.languages.length === 1} onClick={() => setForm({ ...form, languages: form.languages.filter((_, position) => position !== index) })}>Remove</button>
            </div>
          ))}
        </div>
        <button className="btn sm" style={{ marginTop: 10 }} onClick={() => setForm({ ...form, languages: [...form.languages, { language: "", forced: "any", hearingImpaired: "any" }] })}>Add language</button>
        <div style={{ height: 12 }} />
        <label className="checkbox"><input type="checkbox" checked={form.isDefault} onChange={(event) => setForm({ ...form, isDefault: event.target.checked })} /> Mark as default profile</label>
        <p className="hint">Items use the fallback English profile unless assigned another profile. Forced-only tracks never satisfy a full-language requirement.</p>
        <div className="row"><button className="btn primary" disabled={!form.name.trim() || form.languages.some((entry) => !entry.language.trim()) || save.isPending} onClick={() => save.mutate(undefined)}>{save.isPending ? "Saving…" : "Save profile"}</button>{form.id && form.id !== "default-english" && <button className="btn danger" onClick={() => setConfirmDelete(true)}>Delete</button>}</div>
      </Panel>
      {confirmDelete && form.id && <ConfirmDialog title="Delete language profile?" message="Items using this profile will return to the fallback English profile. Subtitle files are not changed." confirmLabel="Delete profile" danger onConfirm={() => remove.mutate(form.id!)} onCancel={() => setConfirmDelete(false)} />}
    </div>
  );
}
