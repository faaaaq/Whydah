import { useMemo, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { IconPlus, IconRefresh, IconZap } from "../components/icons.js";
import { Badge, Empty, Loading, Modal, PageHead, Panel, StatusDot, TimeAgo, useToast } from "../components/ui.js";

interface Source {
  id: string;
  kind: "irc" | "rss";
  name: string;
  indexerId: string | null;
  settings: Record<string, unknown>;
  enabled: boolean;
  status: string;
  lastEventAt: number | null;
  lastError: string | null;
  hasSecrets: boolean;
}

interface FilterRow {
  id: string;
  name: string;
  enabled: boolean;
  sourceIds: string[];
  filter: unknown;
  action: { type: string; itemId?: string; clientId?: string } | null;
  clientId: string | null;
  cooldownSec: number;
  dryRun: boolean;
}

interface FeedRow {
  id: string;
  at: number;
  source: string;
  release: { title?: string } | null;
  match_score: number | null;
  grabbed: number;
  rejected_reason: string | null;
  status: string;
}

interface IndexerRow {
  id: string;
  name: string;
  kind: string;
  enabled: boolean;
}

export function AnnouncementsPage() {
  const toast = useToast();
  const [sourceModal, setSourceModal] = useState<null | "irc" | "rss">(null);
  const [filterModal, setFilterModal] = useState(false);
  const [editFilter, setEditFilter] = useState<FilterRow | null>(null);
  const sources = useApi<Source[]>(["announce-sources"], "/announcements/sources", { refetchInterval: 15_000 });
  const filters = useApi<FilterRow[]>(["announce-filters"], "/announcements/filters");
  const feed = useApi<FeedRow[]>(["announce-feed"], "/announcements/feed?limit=100", { refetchInterval: 20_000 });
  const poll = useMutate(async () => api<{ processed: number; matched: number; grabbed: number }>("/announcements/poll", { method: "POST" }), {
    invalidate: [["announce-feed"], ["announce-sources"]],
    onSuccess: (r) => toast("ok", `Polled ${r.processed} releases · ${r.matched} matched · ${r.grabbed} grabbed`),
    onError: (e) => toast("error", e.message),
  });
  const testSource = useMutate(async (id: string) => api<{ ok: boolean; detail: string; latencyMs: number }>(`/announcements/sources/${id}/test`, { method: "POST" }), {
    invalidate: [["announce-sources"]],
    onSuccess: (r) => toast(r.ok ? "ok" : "error", `${r.detail} (${r.latencyMs} ms)`),
  });
  const removeSource = useMutate(async (id: string) => api(`/announcements/sources/${id}`, { method: "DELETE" }), { invalidate: [["announce-sources"]] });
  const toggleFilter = useMutate(
    async (f: FilterRow) => api("/announcements/filters", { method: "POST", body: { ...f, enabled: !f.enabled } }),
    { invalidate: [["announce-filters"]] },
  );
  const removeFilter = useMutate(async (id: string) => api(`/announcements/filters/${id}`, { method: "DELETE" }), { invalidate: [["announce-filters"]] });

  return (
    <>
      <PageHead
        title="Announcements"
        sub="Live release watchers (IRC + RSS) with filters that grab or notify — Whydah's Autobrr"
        actions={
          <>
            <button className="btn" onClick={() => poll.mutate(undefined)} disabled={poll.isPending}><IconRefresh size={14} /> Poll RSS now</button>
            <button className="btn" onClick={() => setSourceModal("rss")}><IconPlus size={14} /> RSS source</button>
            <button className="btn" onClick={() => setSourceModal("irc")}><IconPlus size={14} /> IRC source</button>
            <button className="btn primary" onClick={() => { setEditFilter(null); setFilterModal(true); }}><IconZap size={14} /> New filter</button>
          </>
        }
      />
      <div className="grid" style={{ gridTemplateColumns: "minmax(0, 1fr) minmax(320px, 0.85fr)", alignItems: "start" }}>
        <div className="col" style={{ gap: 16 }}>
          <Panel title={`Sources (${sources.data?.length ?? 0})`} flush>
            {sources.isLoading ? <Loading /> : !sources.data || sources.data.length === 0 ? (
              <Empty title="No sources yet" action={<><button className="btn" onClick={() => setSourceModal("irc")}>Add IRC</button> <button className="btn" onClick={() => setSourceModal("rss")}>Add RSS</button></>}>
                Watch a tracker's IRC announce channel, or poll an indexer feed. Nyaa and IPTorrents both work as sources.
              </Empty>
            ) : (
              <div className="list">
                {sources.data.map((s) => (
                  <div key={s.id} className="list-row">
                    <StatusDot tone={!s.enabled ? "idle" : s.status === "connected" ? "ok" : s.status === "error" ? "danger" : "idle"} />
                    <div className="col" style={{ flex: 1, minWidth: 0 }}>
                      <div className="row" style={{ gap: 8 }}>
                        <span>{s.name}</span>
                        <Badge tone={s.kind === "irc" ? "accent" : undefined}>{s.kind}</Badge>
                        {!s.enabled && <Badge>off</Badge>}
                      </div>
                      <span className="small dim truncate">
                        {s.kind === "irc"
                          ? `${String(s.settings.host ?? "")}${s.settings.tls ? " · TLS" : ""} · ${(Array.isArray(s.settings.channels) ? s.settings.channels : []).join(", ")}`
                          : `Indexer feed${s.settings.query ? ` · q=${String(s.settings.query)}` : ""}`}
                        {s.lastError ? ` · ${s.lastError}` : ""}
                      </span>
                    </div>
                    <span className="small dim"><TimeAgo ts={s.lastEventAt} /></span>
                    <button className="btn sm" onClick={() => testSource.mutate(s.id)}>Test</button>
                    <button className="btn sm ghost" onClick={() => removeSource.mutate(s.id)}>Delete</button>
                  </div>
                ))}
              </div>
            )}
          </Panel>

          <Panel title={`Filters (${filters.data?.length ?? 0})`} flush>
            {filters.isLoading ? <Loading /> : !filters.data || filters.data.length === 0 ? (
              <Empty title="No filters">Start from a preset (anime dual audio, 4K HDR, weekly TV, freeleech) and bind it to a source.</Empty>
            ) : (
              <div className="list">
                {filters.data.map((f) => (
                  <div key={f.id} className="list-row" style={{ alignItems: "flex-start" }}>
                    <span className={`dot ${f.enabled ? "accent" : ""}`} style={{ marginTop: 6 }} />
                    <div className="col" style={{ flex: 1, minWidth: 0 }}>
                      <div className="row" style={{ gap: 8 }}>
                        <span>{f.name}</span>
                        {f.dryRun && <Badge tone="info">simulation</Badge>}
                        <Badge>{f.action?.type ?? "notify"}</Badge>
                        <Badge>{f.sourceIds.length === 0 ? "all sources" : `${f.sourceIds.length} source${f.sourceIds.length === 1 ? "" : "s"}`}</Badge>
                      </div>
                      <span className="small dim">cooldown {Math.round(f.cooldownSec / 60)} min{f.action?.itemId ? " · grabs into an item" : f.action?.type === "grab" ? " · grabs standalone" : f.action?.type === "acquire" ? " · matches monitored library items through quality profiles" : ""}</span>
                    </div>
                    <button className="btn sm" onClick={() => toggleFilter.mutate(f)}>{f.enabled ? "Disable" : "Enable"}</button>
                    <button className="btn sm ghost" onClick={() => { setEditFilter(f); setFilterModal(true); }}>Edit</button>
                    <button className="btn sm ghost" onClick={() => removeFilter.mutate(f.id)}>Delete</button>
                  </div>
                ))}
              </div>
            )}
          </Panel>
        </div>

        <Panel title="Live feed" flush actions={<button className="btn sm ghost" onClick={() => feed.refetch()}><IconRefresh size={12} /> Refresh</button>}>
          {feed.isLoading ? <Loading /> : !feed.data || feed.data.length === 0 ? (
            <Empty title="No announcements yet">Matched and rejected releases appear here as sources deliver them.</Empty>
          ) : (
            <div className="list" style={{ maxHeight: 720, overflow: "auto" }}>
              {feed.data.map((a) => (
                <div key={a.id} className="list-row" style={{ alignItems: "flex-start" }}>
                  <Badge tone={a.status === "grabbed" ? "ok" : a.status === "rejected" ? undefined : a.status === "failed" ? "danger" : "info"}>{a.status}</Badge>
                  <div className="col" style={{ flex: 1, minWidth: 0 }}>
                    <span className="mono small truncate" title={a.release?.title}>{a.release?.title ?? "—"}</span>
                    <span className="small dim truncate">{a.source} · {a.rejected_reason}</span>
                  </div>
                  <span className="small num dim">{a.match_score ?? "—"}%</span>
                  <span className="small dim"><TimeAgo ts={a.at} /></span>
                </div>
              ))}
            </div>
          )}
        </Panel>
      </div>
      {sourceModal && <SourceModal kind={sourceModal} onClose={() => setSourceModal(null)} />}
      {filterModal && <FilterModal filter={editFilter} onClose={() => { setFilterModal(false); setEditFilter(null); }} />}
    </>
  );
}

function SourceModal({ kind, onClose }: { kind: "irc" | "rss"; onClose: () => void }) {
  const toast = useToast();
  const presets = useApi<{ id: string; name: string; host: string; channels: string[]; requiresAccount: boolean; notes: string[] }[]>(["announce-tracker-presets"], "/announcements/tracker-presets");
  const indexers = useApi<IndexerRow[]>(["indexers"], "/indexers");
  const [tracker, setTracker] = useState(kind === "irc" ? "iptorrents" : "");
  const preset = (presets.data ?? []).find((p) => p.id === tracker);
  const [name, setName] = useState(kind === "irc" ? "IPTorrents IRC" : "Nyaa feed");
  const [host, setHost] = useState("");
  const [port, setPort] = useState(6697);
  const [tls, setTls] = useState(true);
  const [nick, setNick] = useState("whydah");
  const [channels, setChannels] = useState("#announce");
  const [indexerId, setIndexerId] = useState("");
  const [regex, setRegex] = useState("");
  const [serverPassword, setServerPassword] = useState("");
  const [nickservPassword, setNickservPassword] = useState("");
  const [line, setLine] = useState("");
  const [parsed, setParsed] = useState<{ title: string; category?: string; sizeBytes?: number; freeleech: boolean } | null>(null);
  const [detected, setDetected] = useState<{ ok: boolean; detail: string } | null>(null);
  const [detecting, setDetecting] = useState(false);

  const create = useMutate(
    async () =>
      api("/announcements/sources", {
        method: "POST",
        body:
          kind === "irc"
            ? {
                name,
                kind,
                tracker: tracker === "custom" ? undefined : tracker,
                settings:
                  tracker === "custom"
                    ? { host, port, tls, nick, channels: channels.split(",").map((c) => c.trim()).filter(Boolean), indexerId: indexerId || undefined, regex: regex || undefined }
                    : { indexerId: indexerId || undefined },
                secrets: tracker === "custom" ? { serverPassword: serverPassword || undefined, nickservPassword: nickservPassword || undefined } : undefined,
                enabled: true,
              }
            : { name, kind, settings: { indexerId }, enabled: true },
      }),
    {
      invalidate: [["announce-sources"]],
      onSuccess: () => { toast("ok", "Source added"); onClose(); },
      onError: (e) => toast("error", e.message),
    },
  );

  const detect = async () => {
    setDetecting(true);
    setDetected(null);
    try {
      const result = await api<{ ok: boolean; host?: string; port?: number; tls?: boolean; channels?: string[]; latencyMs: number; attempts: { port: number; tls: boolean; ok: boolean; error?: string }[] }>("/announcements/irc/detect", { method: "POST", body: { tracker } });
      if (result.ok) {
        setDetected({ ok: true, detail: `Connected to ${result.host}:${result.port}${result.tls ? " (TLS)" : ""} in ${result.latencyMs} ms · ${result.channels?.join(", ")}` });
      } else {
        setDetected({ ok: false, detail: result.attempts.map((a) => `${a.port}${a.tls ? "/TLS" : ""}: ${a.error ?? "failed"}`).join(" · ") });
      }
    } catch (err) {
      setDetected({ ok: false, detail: (err as Error).message });
    } finally {
      setDetecting(false);
    }
  };

  const parseLine = async () => {
    try {
      setParsed(await api("/announcements/parse-line", { method: "POST", body: { text: line, regex: regex || undefined } }));
    } catch (err) {
      toast("error", (err as Error).message);
    }
  };

  const isPreset = kind === "irc" && tracker !== "custom" && !!preset;
  return (
    <Modal
      title={kind === "irc" ? "Add IRC source" : "Add RSS source"}
      onClose={onClose}
      wide={kind === "irc" && tracker === "custom"}
      footer={<><button className="btn" onClick={onClose}>Cancel</button><button className="btn primary" disabled={!name || (kind === "irc" ? !isPreset && !host : !indexerId)} onClick={() => create.mutate(undefined)}>Add source</button></>}
    >
      <div className="field"><label>Name</label><input className="input" value={name} onChange={(e) => setName(e.target.value)} /></div>
      {kind === "irc" ? (
        <>
          <div className="field">
            <label>Tracker</label>
            <select className="select" value={tracker} onChange={(e) => { setTracker(e.target.value); const p = (presets.data ?? []).find((x) => x.id === e.target.value); if (p) { setName(`${p.name} IRC`); setDetected(null); } }}>
              <option value="">Choose a tracker…</option>
              {(presets.data ?? []).map((p) => <option key={p.id} value={p.id}>{p.name} — auto-configured</option>)}
              <option value="custom">Custom IRC network</option>
            </select>
            {preset && <span className="hint">{preset.host} · {preset.channels.join(", ")}{preset.requiresAccount ? " · account required" : " · no account needed"}</span>}
          </div>

          {isPreset && preset ? (
            <>
              <div className="panel" style={{ padding: 12, marginBottom: 12, background: "var(--surface-1)" }}>
                <div className="small" style={{ marginBottom: 6 }}>{preset.notes.join(" ")}</div>
                <div className="row">
                  <button className="btn sm" onClick={detect} disabled={detecting}>{detecting ? "Checking…" : "Detect connection"}</button>
                  {detected && <Badge tone={detected.ok ? "ok" : "danger"}>{detected.detail}</Badge>}
                </div>
              </div>
              <div className="field">
                <label>Tracker (for resolving downloads)</label>
                <select className="select" value={indexerId} onChange={(e) => setIndexerId(e.target.value)}>
                  <option value="">Auto-detect from configured indexers</option>
                  {(indexers.data ?? []).filter((i) => i.kind === tracker).map((i) => <option key={i.id} value={i.id}>{i.name}</option>)}
                </select>
                <span className="hint">Announce lines carry no download link; the indexer adapter looks each release up. Add the {preset.name} indexer to enable grabbing.</span>
              </div>
            </>
          ) : tracker === "custom" ? (
            <>
              <div className="form-row">
                <div className="field"><label>Server</label><input className="input" placeholder="irc.example.com" value={host} onChange={(e) => setHost(e.target.value)} /></div>
                <div className="field"><label>Port</label><input className="input" type="number" value={port} onChange={(e) => setPort(Number(e.target.value))} /></div>
              </div>
              <div className="form-row">
                <div className="field"><label>Nickname</label><input className="input" value={nick} onChange={(e) => setNick(e.target.value)} /></div>
                <div className="field"><label>Channels (comma separated)</label><input className="input" value={channels} onChange={(e) => setChannels(e.target.value)} /></div>
              </div>
              <label className="checkbox" style={{ marginBottom: 12 }}><input type="checkbox" checked={tls} onChange={(e) => { setTls(e.target.checked); setPort(e.target.checked ? 6697 : 6667); }} />Use TLS</label>
              <div className="form-row">
                <div className="field"><label>Server password (optional)</label><input className="input" type="password" value={serverPassword} onChange={(e) => setServerPassword(e.target.value)} /></div>
                <div className="field"><label>NickServ password (optional)</label><input className="input" type="password" value={nickservPassword} onChange={(e) => setNickservPassword(e.target.value)} /></div>
              </div>
              <div className="field">
                <label>Tracker (for resolving downloads)</label>
                <select className="select" value={indexerId} onChange={(e) => setIndexerId(e.target.value)}>
                  <option value="">None (notify only)</option>
                  {(indexers.data ?? []).map((i) => <option key={i.id} value={i.id}>{i.name} ({i.kind})</option>)}
                </select>
              </div>
              <div className="field">
                <label>Announce line regex (optional)</label>
                <input className="input mono" placeholder="Named groups: title, category, size" value={regex} onChange={(e) => setRegex(e.target.value)} />
                <span className="hint">Leave empty for the default parser; test a real line below.</span>
              </div>
              <div className="field">
                <label>Test a sample line</label>
                <div className="row">
                  <input className="input mono" placeholder="Paste an announce line from the channel" value={line} onChange={(e) => setLine(e.target.value)} />
                  <button className="btn" disabled={!line} onClick={parseLine}>Parse</button>
                </div>
                {parsed && (
                  <div className="small" style={{ marginTop: 6 }}>
                    <Badge tone={parsed.title ? "ok" : "warn"}>{parsed.title ? "parsed" : "empty"}</Badge>
                    {" "}title: <span className="mono">{parsed.title}</span>
                    {parsed.category ? <> · category: {parsed.category}</> : null}
                    {parsed.sizeBytes ? <> · size: {(parsed.sizeBytes / 1024 ** 3).toFixed(2)} GiB</> : null}
                    {parsed.freeleech ? <> · freeleech</> : null}
                  </div>
                )}
              </div>
            </>
          ) : (
            <div className="field"><span className="hint">Choose a tracker to continue.</span></div>
          )}
        </>
      ) : (
        <div className="field">
          <label>Indexer</label>
          <select className="select" value={indexerId} onChange={(e) => setIndexerId(e.target.value)}>
            <option value="">Choose an indexer…</option>
            {(indexers.data ?? []).map((i) => <option key={i.id} value={i.id}>{i.name} ({i.kind})</option>)}
          </select>
          <span className="hint">The feed is polled every two minutes; matches are deduplicated and recorded.</span>
        </div>
      )}
    </Modal>
  );
}

interface Preset {
  key: string;
  name: string;
  description: string;
  filter: unknown;
}

function FilterModal({ filter, onClose }: { filter: FilterRow | null; onClose: () => void }) {
  const toast = useToast();
  const presets = useApi<Preset[]>(["announce-presets"], "/announcements/presets");
  const sources = useApi<Source[]>(["announce-sources"], "/announcements/sources");
  const indexers = useApi<IndexerRow[]>(["indexers"], "/indexers");
  const library = useApi<{ items: { id: string; title: string; kind: string }[] }>(["library-all"], "/library?limit=500");
  const clients = useApi<{ id: string; name: string; kind: string }[]>(["download-clients"], "/config/download-clients");

  const [name, setName] = useState(filter?.name ?? "");
  const [presetKey, setPresetKey] = useState("anime-dual-1080");
  const [sourceIds, setSourceIds] = useState<string[]>(filter?.sourceIds ?? []);
  const [action, setAction] = useState<"notify" | "acquire" | "grab" | "item">(
    filter?.action?.type === "acquire"
      ? "acquire"
      : filter?.action?.type === "grab" && filter.action.itemId
        ? "item"
        : filter?.action?.type === "grab"
          ? "grab"
          : "notify",
  );
  const [itemId, setItemId] = useState(filter?.action?.itemId ?? "");
  const [clientId, setClientId] = useState(filter?.clientId ?? filter?.action?.clientId ?? "");
  const [dryRun, setDryRun] = useState(filter?.dryRun ?? true);
  const [customJson, setCustomJson] = useState<string | null>(null);

  const chosenPreset = useMemo(() => presets.data?.find((p) => p.key === presetKey), [presets.data, presetKey]);
  const filterTree = useMemo(() => {
    if (filter) return filter.filter;
    if (customJson) {
      try { return JSON.parse(customJson); } catch { return null; }
    }
    return chosenPreset?.filter ?? null;
  }, [filter, customJson, chosenPreset]);

  const save = useMutate(
    async () =>
      api("/announcements/filters", {
        method: "POST",
        body: {
          id: filter?.id,
          name: name || chosenPreset?.name || "Filter",
          enabled: filter ? filter.enabled : true,
          sourceIds,
          filter: filterTree,
          action: { type: action === "notify" ? "notify" : action === "acquire" ? "acquire" : "grab", itemId: action === "item" ? itemId : undefined, clientId: clientId || undefined },
          clientId: clientId || null,
          cooldownSec: filter?.cooldownSec ?? 600,
          dryRun,
        },
      }),
    {
      invalidate: [["announce-filters"]],
      onSuccess: () => { toast("ok", "Filter saved"); onClose(); },
      onError: (e) => toast("error", e.message),
    },
  );

  const validFilter = !!filterTree;
  return (
    <Modal
      title={filter ? "Edit filter" : "New announcement filter"}
      onClose={onClose}
      footer={<><button className="btn" onClick={onClose}>Cancel</button><button className="btn primary" disabled={!validFilter || (action === "item" && !itemId)} onClick={() => save.mutate(undefined)}>Save</button></>}
    >
      {!filter && (
        <div className="field">
          <label>Template</label>
          <select className="select" value={presetKey} onChange={(e) => { setPresetKey(e.target.value); setCustomJson(null); setName(""); }}>
            {(presets.data ?? []).map((p) => <option key={p.key} value={p.key}>{p.name}</option>)}
          </select>
          {chosenPreset && <span className="hint">{chosenPreset.description}</span>}
        </div>
      )}
      <div className="field"><label>Name</label><input className="input" value={name} onChange={(e) => setName(e.target.value)} placeholder={chosenPreset?.name ?? "Filter name"} /></div>
      <div className="field">
        <label>Sources</label>
        <div className="col" style={{ gap: 4 }}>
          {(sources.data ?? []).map((s) => (
            <label key={s.id} className="checkbox">
              <input type="checkbox" checked={sourceIds.includes(s.id)} onChange={(e) => setSourceIds((ids) => (e.target.checked ? [...ids, s.id] : ids.filter((x) => x !== s.id)))} />
              {s.name} <Badge>{s.kind}</Badge>
            </label>
          ))}
          {(sources.data ?? []).length === 0 && <span className="hint">Add a source first — filters need something to watch.</span>}
        </div>
        <span className="hint">No selection = applies to every source.</span>
      </div>
      <div className="form-row">
        <div className="field">
          <label>Action</label>
          <select className="select" value={action} onChange={(e) => setAction(e.target.value as typeof action)}>
            <option value="notify">Notify only</option>
            <option value="acquire">Match monitored library (honors quality profiles)</option>
            <option value="grab">Grab standalone (Autobrr-style)</option>
            <option value="item">Grab into a library item</option>
          </select>
        </div>
        <div className="field">
          <label>Download client (optional)</label>
          <select className="select" value={clientId} onChange={(e) => setClientId(e.target.value)}>
            <option value="">Auto-route</option>
            {(clients.data ?? []).map((c) => <option key={c.id} value={c.id}>{c.name}</option>)}
          </select>
        </div>
      </div>
      {action === "item" && (
        <div className="field">
          <label>Library item</label>
          <select className="select" value={itemId} onChange={(e) => setItemId(e.target.value)}>
            <option value="">Choose an item…</option>
            {(library.data?.items ?? []).map((i) => <option key={i.id} value={i.id}>{i.title}</option>)}
          </select>
        </div>
      )}
      <label className="checkbox" style={{ marginTop: 8 }}>
        <input type="checkbox" checked={dryRun} onChange={(e) => setDryRun(e.target.checked)} />
        Simulation mode (evaluate matches, never grab)
      </label>
      <div className="section-title">Filter rule</div>
      <textarea
        className="textarea"
        rows={6}
        value={customJson ?? JSON.stringify(filterTree, null, 2)}
        onChange={(e) => setCustomJson(e.target.value)}
        spellCheck={false}
      />
      <span className="hint">JSON condition tree: groups with logic and/or, conditions with field/operator/value. Edit for advanced matching.</span>
      {!validFilter && <div className="small" style={{ color: "var(--danger)" }}>Invalid JSON.</div>}
      {indexers.data?.length === 0 && <div className="small dim">No indexers configured — Nyaa and IPTorrents can be added from the Indexers page.</div>}
    </Modal>
  );
}
