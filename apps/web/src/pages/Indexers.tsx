import { useMemo, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { IconPlus, IconRefresh, IconSearch } from "../components/icons.js";
import { Badge, Empty, Loading, Modal, PageHead, Panel, StatusDot, Tabs, TimeAgo, useToast } from "../components/ui.js";
import { useModuleEnabled } from "../modules.js";

type Kind = "torznab" | "nyaa" | "iptorrents";

interface Holder {
  id: string;
  name: string;
  kind: string;
  baseUrl: string;
  priority: number;
  enabled: boolean;
  enableMovies: boolean;
  enableTv: boolean;
  enableAnime: boolean;
  settings: Record<string, unknown> | null;
  hasCredentials?: boolean;
  health: { ok?: boolean; failures?: number; latencyMs?: number; error?: string | null; at?: number } | null;
  lastTestAt: number | null;
}

export function IndexersPage() {
  const [tab, setTab] = useState<"configured" | "catalog">("configured");
  const [editing, setEditing] = useState<Kind | null>(null);
  const [editId, setEditId] = useState<string | null>(null);
  const toast = useToast();
  const indexers = useApi<Holder[]>(["indexers"], "/indexers");
  const test = useMutate(async (id: string) => api<{ ok: boolean; error?: string; latencyMs: number }>(`/indexers/${id}/test`, { method: "POST" }), {
    invalidate: [["indexers"]],
    onSuccess: (r) => toast(r.ok ? "ok" : "error", r.ok ? `Connected (${r.latencyMs} ms)` : r.error ?? "Test failed"),
  });
  const remove = useMutate(async (id: string) => api(`/indexers/${id}`, { method: "DELETE" }), { invalidate: [["indexers"]], onSuccess: () => toast("ok", "Indexer removed") });

  return (
    <>
      <PageHead
        title="Indexers"
        sub="Native Nyaa and IPTorrents adapters plus Torznab/Newznab — Whydah is the indexer manager, no Jackett or Prowlarr required"
        actions={<button className="btn primary" onClick={() => { setEditing("torznab"); setEditId(null); }}><IconPlus size={14} /> Add indexer</button>}
      />
      <Tabs tabs={[{ id: "configured", label: `Configured (${indexers.data?.length ?? 0})` }, { id: "catalog", label: "Tracker catalog" }]} value={tab} onChange={setTab} />
      {tab === "configured" ? (
        indexers.isLoading ? <Loading /> : !indexers.data || indexers.data.length === 0 ? (
          <Empty title="No indexers" action={<button className="btn primary" onClick={() => { setEditing("torznab"); setEditId(null); }}>Add indexer</button>}>
            Add Nyaa, IPTorrents, or any Torznab/Newznab endpoint. Native trackers are built in — no proxy app needed.
          </Empty>
        ) : (
          <Panel flush>
            <table className="table">
              <thead><tr><th></th><th>Name</th><th>Type</th><th>Priority</th><th>Scope</th><th>Health</th><th>Last test</th><th></th></tr></thead>
              <tbody>
                {indexers.data.map((i) => (
                  <tr key={i.id}>
                    <td><StatusDot tone={!i.enabled ? "idle" : i.health?.ok === false ? "danger" : i.health?.ok ? "ok" : "idle"} /></td>
                    <td style={{ fontWeight: 500 }}>
                      {i.name}
                      <div className="small dim mono">{i.baseUrl}</div>
                    </td>
                    <td><Badge tone={i.kind === "torznab" || i.kind === "newznab" ? undefined : "accent"}>{i.kind}</Badge></td>
                    <td className="num">{i.priority}</td>
                    <td className="small dim">{[i.enableMovies && "movies", i.enableTv && "TV", i.enableAnime && "anime"].filter(Boolean).join(", ")}</td>
                    <td className="small">{i.health?.ok === false ? <span style={{ color: "var(--danger)" }}>{i.health.error}</span> : i.health?.latencyMs ? `${i.health.latencyMs} ms` : <span className="dim">untested</span>}</td>
                    <td className="small dim"><TimeAgo ts={i.lastTestAt} /></td>
                    <td className="right">
                      <div className="row" style={{ justifyContent: "flex-end" }}>
                        <button className="btn sm" onClick={() => test.mutate(i.id)} disabled={test.isPending}><IconRefresh size={12} /> Test</button>
                        {(i.kind === "nyaa" || i.kind === "iptorrents") && (
                          <button className="btn sm ghost" onClick={() => { setEditing(i.kind as Kind); setEditId(i.id); }}>Edit</button>
                        )}
                        <button className="btn sm ghost" onClick={() => remove.mutate(i.id)}>Delete</button>
                      </div>
                    </td>
                  </tr>
                ))}
              </tbody>
            </table>
          </Panel>
        )
      ) : (
        <TrackerCatalog onAdded={() => setTab("configured")} />
      )}
      {editing && <IndexerModal kind={editing} id={editId} existing={indexers.data?.find((i) => i.id === editId)} onClose={() => { setEditing(null); setEditId(null); }} />}
    </>
  );
}

function TrackerCatalog({ onAdded }: { onAdded: () => void }) {
  const [search, setSearch] = useState("");
  const toast = useToast();
  const catalog = useApi<{ id: string; slug: string; name: string; type: string; description: string | null; authKind: string | null; invitation: string | null }[]>(
    ["tracker-catalog", search],
    `/trackers${search ? `?search=${encodeURIComponent(search)}` : ""}`,
  );
  const [addingTo, setAddingTo] = useState<string | null>(null);
  const [form, setForm] = useState({ apiKey: "", username: "", password: "", cookies: "", rssUrl: "" });
  const add = useMutate(
    async () =>
      api(`/trackers/${addingTo}/add`, {
        method: "POST",
        body: {
          apiKey: form.apiKey || undefined,
          username: form.username || undefined,
          password: form.password || undefined,
          cookies: form.cookies || undefined,
          rssUrl: form.rssUrl || undefined,
        },
      }),
    {
      invalidate: [["indexers"]],
      onSuccess: (res: unknown) => {
        const irc = (res as { ircSource?: { created: boolean } } | undefined)?.ircSource;
        toast("ok", irc?.created ? "Tracker added · IRC announce channel connected" : "Tracker added");
        setAddingTo(null);
        setForm({ apiKey: "", username: "", password: "", cookies: "", rssUrl: "" });
        onAdded();
      },
      onError: (e) => toast("error", e.message),
    },
  );
  const selected = useMemo(() => catalog.data?.find((t) => t.slug === addingTo), [catalog.data, addingTo]);
  return (
    <Panel
      title="Tracker catalog"
      actions={<div className="searchbox" style={{ flex: "0 0 240px", height: 28 }}><IconSearch size={13} /><input className="input" style={{ border: "none", background: "transparent", padding: 0, height: 24 }} placeholder="Filter trackers…" value={search} onChange={(e) => setSearch(e.target.value)} /></div>}
      flush
    >
      {catalog.isLoading ? <Loading /> : !catalog.data || catalog.data.length === 0 ? (
        <Empty title="Catalog empty">Tracker definitions ship with the app; add your own with “Add indexer”.</Empty>
      ) : (
        <table className="table">
          <thead><tr><th>Tracker</th><th>Type</th><th>Auth</th><th>Notes</th><th></th></tr></thead>
          <tbody>
            {catalog.data.map((t) => (
              <tr key={t.id}>
                <td style={{ fontWeight: 500 }}>{t.name}</td>
                <td><Badge tone={t.type === "private" ? "accent" : undefined}>{t.type}</Badge></td>
                <td className="small">{t.authKind ?? "—"}</td>
                <td className="small dim" style={{ maxWidth: 460 }}>{t.description}{t.invitation ? ` · ${t.invitation}` : ""}</td>
                <td className="right"><button className="btn sm" onClick={() => setAddingTo(t.slug)}>Add</button></td>
              </tr>
            ))}
          </tbody>
        </table>
      )}
      {selected && (
        <Modal
          title={`Add ${selected.name}`}
          onClose={() => setAddingTo(null)}
          footer={<><button className="btn" onClick={() => setAddingTo(null)}>Cancel</button><button className="btn primary" onClick={() => add.mutate(undefined)}>Add</button></>}
        >
          <p className="small muted" style={{ marginBottom: 12 }}>
            Credentials are encrypted at rest and only used to talk to this tracker.
          </p>
          {selected.slug === "nyaa" ? (
            <p className="small">Nyaa needs no account — adding it enables anime search and the RSS announcement feed.</p>
          ) : selected.slug === "iptorrents" ? (
            <>
              <div className="field">
                <label>Session cookie (recommended)</label>
                <textarea
                  className="input"
                  rows={3}
                  placeholder="pass=…; uid=…"
                  value={form.cookies}
                  onChange={(e) => setForm({ ...form, cookies: e.target.value })}
                  style={{ fontFamily: "var(--font-mono)", fontSize: 13 }}
                />
                <span className="hint">
                  IPTorrents uses Cloudflare Turnstile on password login, which a background app cannot solve.
                  Log in at iptorrents.com, open DevTools → Network → any iptorrents.com request → copy the
                  <code> Cookie</code> request header, and paste it here. Credentials are encrypted at rest.
                </span>
              </div>
              <div className="form-row">
                <div className="field"><label>Username (optional)</label><input className="input" value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} /></div>
                <div className="field"><label>Password (optional; Turnstile may block)</label><input className="input" type="password" value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} /></div>
              </div>
              <div className="field">
                <label>Personal RSS feed (optional)</label>
                <input className="input" placeholder="https://iptorrents.com/rss.php?…&amp;pid=…" value={form.rssUrl} onChange={(e) => setForm({ ...form, rssUrl: e.target.value })} />
                <span className="hint">From IPT → Profile → RSS. Adding IPTorrents also enables its IRC announce channel.</span>
              </div>
            </>
          ) : (
            <div className="field"><label>API key</label><input className="input" value={form.apiKey} onChange={(e) => setForm({ ...form, apiKey: e.target.value })} /></div>
          )}
        </Modal>
      )}
    </Panel>
  );
}

function IndexerModal({ kind: initialKind, id, existing, onClose }: { kind: Kind; id: string | null; existing?: Holder; onClose: () => void }) {
  const animeEnabled = useModuleEnabled("anime");
  const toast = useToast();
  const [kind, setKind] = useState<Kind>(initialKind);
  const settings = (existing?.settings ?? {}) as Record<string, unknown>;
  const [form, setForm] = useState({
    name: existing?.name ?? "",
    baseUrl: existing?.baseUrl ?? "",
    category: String(settings.category ?? "1_2"),
    username: String(settings.username ?? ""),
    password: "",
    cookies: "",
    apiKey: "",
    rssUrl: "",
    priority: existing?.priority ?? 25,
    enableMovies: existing?.enableMovies ?? true,
    enableTv: existing?.enableTv ?? true,
    enableAnime: existing?.enableAnime ?? true,
  });
  const create = useMutate(
    async () =>
      api("/indexers", {
        method: "POST",
        body: {
          id: id ?? undefined,
          name: form.name,
          kind,
          baseUrl: form.baseUrl,
          apiKey: form.apiKey || undefined,
          settings:
            kind === "nyaa"
              ? { baseUrl: form.baseUrl, category: form.category }
              : kind === "iptorrents"
                ? { baseUrl: form.baseUrl, username: form.username || undefined }
                : undefined,
          secrets:
            kind === "iptorrents"
              ? { password: form.password || undefined, cookies: form.cookies || undefined, rssUrl: form.rssUrl || undefined }
              : undefined,
          priority: form.priority,
          enableMovies: form.enableMovies,
          enableTv: form.enableTv,
          enableAnime: form.enableAnime,
        },
      }),
    {
      invalidate: [["indexers"]],
      onSuccess: (res: unknown) => {
        const err = (res as { error?: string } | undefined)?.error;
        if (err) {
          toast("error", err);
          return; // keep the dialog open so the cookie can be corrected
        }
        toast("ok", "Indexer saved");
        onClose();
      },
      onError: (e) => toast("error", e.message),
    },
  );
  const pickKind = (next: Kind) => {
    setKind(next);
    setForm((f) => ({
      ...f,
      name: next === "nyaa" ? "Nyaa" : next === "iptorrents" ? "IPTorrents" : f.name,
      baseUrl: next === "nyaa" ? "https://nyaa.si" : next === "iptorrents" ? "https://iptorrents.com" : "",
    }));
  };
  const needsUrl = kind === "torznab";
  return (
    <Modal
      title={id ? `Edit ${kind === "nyaa" ? "Nyaa" : "IPTorrents"}` : "Add indexer"}
      onClose={onClose}
      footer={<><button className="btn" onClick={onClose}>Cancel</button><button className="btn primary" disabled={!form.name || (needsUrl && !form.baseUrl)} onClick={() => create.mutate(undefined)}>Save</button></>}
    >
      {!id && (
        <div className="field">
          <label>Type</label>
          <div className="row" style={{ gap: 8 }}>
            <button className={`btn sm ${kind === "torznab" ? "primary" : ""}`} onClick={() => pickKind("torznab")}>Torznab / Newznab</button>
            <button className={`btn sm ${kind === "nyaa" ? "primary" : ""}`} onClick={() => pickKind("nyaa")}>Nyaa (native)</button>
            <button className={`btn sm ${kind === "iptorrents" ? "primary" : ""}`} onClick={() => pickKind("iptorrents")}>IPTorrents (native)</button>
          </div>
        </div>
      )}
      <div className="form-row">
        <div className="field"><label>Name</label><input className="input" value={form.name} onChange={(e) => setForm({ ...form, name: e.target.value })} /></div>
        <div className="field"><label>Priority (1 = highest)</label><input className="input" type="number" value={form.priority} onChange={(e) => setForm({ ...form, priority: Number(e.target.value) })} /></div>
      </div>
      {kind === "torznab" ? (
        <>
          <div className="field"><label>Base URL</label><input className="input" placeholder="https://tracker.example/api" value={form.baseUrl} onChange={(e) => setForm({ ...form, baseUrl: e.target.value })} /><span className="hint">Torznab/Newznab endpoint; “/api” is appended when missing.</span></div>
          <div className="field"><label>API key</label><input className="input" value={form.apiKey} onChange={(e) => setForm({ ...form, apiKey: e.target.value })} /></div>
        </>
      ) : kind === "nyaa" ? (
        <>
          <div className="field"><label>Mirror</label><input className="input" value={form.baseUrl} onChange={(e) => setForm({ ...form, baseUrl: e.target.value })} /></div>
          <div className="field">
            <label>Category</label>
            <select className="select" value={form.category} onChange={(e) => setForm({ ...form, category: e.target.value })}>
              <option value="1_2">Anime – English-translated</option>
              <option value="1_1">Anime – Raw</option>
              <option value="1_3">Anime – Non-English</option>
              <option value="1_0">Anime – All</option>
              <option value="4_0">Live Action – All</option>
            </select>
          </div>
        </>
      ) : (
        <>
          <div className="field"><label>Base URL</label><input className="input" value={form.baseUrl} onChange={(e) => setForm({ ...form, baseUrl: e.target.value })} /></div>
          <div className="field">
            <label>Session cookie (recommended)</label>
            <textarea
              className="input"
              rows={3}
              placeholder="pass=…; uid=…"
              value={form.cookies}
              onChange={(e) => setForm({ ...form, cookies: e.target.value })}
            />
            <span className="hint">
              Log in to IPTorrents in your browser → DevTools → Network → any iptorrents.com request → copy the full{" "}
              <code>Cookie</code> request header. Leave blank to keep a previously saved cookie. IPTorrents uses
              Cloudflare Turnstile on its login form, so a background app cannot sign in with a password.
            </span>
          </div>
          <div className="form-row">
            <div className="field"><label>Username (optional)</label><input className="input" value={form.username} onChange={(e) => setForm({ ...form, username: e.target.value })} /></div>
            <div className="field"><label>Password (optional; Turnstile may block)</label><input className="input" type="password" placeholder={existing?.hasCredentials ? "unchanged" : ""} value={form.password} onChange={(e) => setForm({ ...form, password: e.target.value })} /></div>
          </div>
          <div className="field"><label>Personal RSS feed (optional)</label><input className="input" value={form.rssUrl} onChange={(e) => setForm({ ...form, rssUrl: e.target.value })} /><span className="hint">Enables announcements from IPT without IRC.</span></div>
        </>
      )}
      <div className="row" style={{ gap: 16, marginTop: 8 }}>
        <label className="checkbox"><input type="checkbox" checked={form.enableMovies} onChange={(e) => setForm({ ...form, enableMovies: e.target.checked })} />Movies</label>
        <label className="checkbox"><input type="checkbox" checked={form.enableTv} onChange={(e) => setForm({ ...form, enableTv: e.target.checked })} />TV</label>
        {animeEnabled && <label className="checkbox"><input type="checkbox" checked={form.enableAnime} onChange={(e) => setForm({ ...form, enableAnime: e.target.checked })} />Anime</label>}
      </div>
    </Modal>
  );
}
