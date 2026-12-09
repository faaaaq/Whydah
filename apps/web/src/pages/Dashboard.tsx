import { formatBytes, formatSpeed, useApi, type ActivityRow } from "../api.js";
import { navigate } from "../App.js";
import { IconActivity, IconBroadcast, IconCalendar, IconDownload, IconFolder, IconInfo, IconShield } from "../components/icons.js";
import { Badge, Empty, Loading, PageHead, Panel, Progress, Stat, StatusDot, TimeAgo } from "../components/ui.js";
import { useLibraryKinds, useModuleEnabled } from "../modules.js";

interface DashboardData {
  counts: { movie: number; series: number; anime: number };
  recentMovies: { id: string; title: string; year: number | null; images: { url: string; type: string }[]; added_at: number }[];
  recentEpisodes: { id: string; item_id: string; series: string; season_number: number; episode_number: number; episode_title: string | null; has_file: number; air_date: number }[];
  downloads: { id: string; title: string; kind: string; size: number; downloaded: number; speed: number; status: string; info: { progress?: number } | null }[];
  wanted: { item_id: string; series: string; kind: string; missing: number }[];
  storage: { roots: { path: string; freeBytes: number | null; totalBytes: number | null; libraryBytes: number }[]; byKind: { kind: string; bytes: number; files: number }[]; totalLibraryBytes: number } | null;
  activity: ActivityRow[];
  grabs: { id: string; status: string; added_at: number }[];
  jobs: { queued: number; running: number; failed: number; byType: { type: string; queued: number; running: number; failed: number }[] };
  vpn: { state: string; provider: string | null; publicIp?: string; isolationVerified: boolean };
  indexers: { id: string; name: string; health: { ok?: boolean; latencyMs?: number; error?: string | null } | null; enabled: number }[];
}

const KIND_PATH = { movie: "movies", series: "series", anime: "anime" } as const;

export function DashboardPage() {
  const dash = useApi<DashboardData>(["dashboard"], "/dashboard", { refetchInterval: 15_000 });
  const kinds = useLibraryKinds();
  const vpnEnabled = useModuleEnabled("vpn");
  const kindById = new Map(kinds.map((kind) => [kind.id, kind]));
  if (dash.isLoading) return <Loading rows={6} />;
  if (dash.isError || !dash.data) return <Empty title="Dashboard unavailable">{(dash.error as Error)?.message ?? "Could not load dashboard data."}</Empty>;
  const d = dash.data;
  const totalMissing = d.wanted.reduce((a, w) => a + Number(w.missing), 0);
  const activeDownloads = d.downloads.length;
  const totalSpeed = d.downloads.reduce((a, x) => a + (x.speed ?? 0), 0);
  const vpnTone = d.vpn.state === "connected" ? (d.vpn.isolationVerified ? "ok" : "warn") : "danger";

  return (
    <>
      <PageHead
        title="Dashboard"
        sub={kinds.map((kind) => `${d.counts[kind.id] ?? 0} ${kind.noun}`).join(" · ")}
        actions={
          <>
            <button className="btn" onClick={() => navigate("/activity")}>Activity</button>
            <button className="btn primary" onClick={() => navigate("/discover")}>Discover</button>
          </>
        }
      />

      <div className="grid cols-4" style={{ marginBottom: 16 }}>
        <Stat label="Active downloads" value={activeDownloads} detail={`${formatSpeed(totalSpeed)} total`} />
        <Stat label="Missing" value={totalMissing} detail={`${d.wanted.length} shows affected`} tone={totalMissing > 0 ? "warn" : undefined} />
        {vpnEnabled && (
          <Stat
            label="VPN"
            value={<span className="row" style={{ fontSize: 20, gap: 8 }}><span className={`dot ${vpnTone}`} />{d.vpn.state === "connected" ? "Connected" : d.vpn.provider ? d.vpn.state : "None"}</span>}
            detail={d.vpn.isolationVerified ? `Isolated · ${d.vpn.publicIp ?? "IP unknown"}` : d.vpn.provider ? "Network isolation not verified" : "Configure in Settings → VPN"}
          />
        )}
        <Stat
          label="Background jobs"
          value={d.jobs.running + d.jobs.queued}
          detail={d.jobs.failed > 0 ? `${d.jobs.failed} failed` : "All healthy"}
          tone={d.jobs.failed > 0 ? "danger" : undefined}
        />
      </div>

      <div className="dashboard-grid">
        <div className="col" style={{ gap: 16 }}>
        <Panel
          title={<span className="row"><IconDownload size={14} /> Active downloads</span>}
          flush
          actions={<button className="btn sm ghost" onClick={() => navigate("/torrents")}>Open clients</button>}
        >
          {d.downloads.length === 0 ? (
            <Empty title="Nothing downloading">Grabs from search, RSS or announcements will appear here.</Empty>
          ) : (
            <div className="list">
              {d.downloads.map((dl) => {
                const progress = dl.info?.progress ?? (dl.size ? dl.downloaded / dl.size : 0);
                return (
                  <div key={dl.id} className="list-row">
                    <div className="col" style={{ minWidth: 0, flex: 1 }}>
                      <div className="truncate" style={{ fontSize: 14 }}>{dl.title}</div>
                      <div className="row" style={{ gap: 8 }}>
                        <div style={{ flex: 1, maxWidth: 220 }}><Progress value={progress} /></div>
                        <span className="small dim num">{Math.round(progress * 100)}%</span>
                        <span className="small dim num">{formatSpeed(dl.speed)}</span>
                      </div>
                    </div>
                    <Badge>{dl.kind}</Badge>
                  </div>
                );
              })}
            </div>
          )}
        </Panel>

        <Panel className="dashboard-activity" title={<span className="row"><IconActivity size={14} /> Recent activity</span>} flush actions={<button className="btn sm ghost" onClick={() => navigate("/activity")}>All</button>}>
          {d.activity.length === 0 ? (
            <Empty title="No activity yet">Add media or run a search to populate the feed.</Empty>
          ) : (
            <div className="list">
              {d.activity.slice(0, 8).map((a) => (
                <div key={a.id} className="list-row" style={{ alignItems: "flex-start" }}>
                  <StatusDot tone={a.level === "error" ? "danger" : a.level === "warn" ? "warn" : "accent"} />
                  <div className="col" style={{ minWidth: 0, flex: 1 }}>
                    <div style={{ fontSize: 14 }}>{a.title}</div>
                    {a.message && <div className="small dim truncate">{a.message}</div>}
                  </div>
                  <span className="small dim"><TimeAgo ts={a.at} /></span>
                </div>
              ))}
            </div>
          )}
        </Panel>

        <Panel
          className="dashboard-episodes"
          title={<span className="row"><IconCalendar size={14} /> Recent & upcoming episodes</span>}
          flush
          actions={<button className="btn sm ghost" onClick={() => navigate("/series")}>TV Shows</button>}
        >
          {d.recentEpisodes.length === 0 ? (
            <Empty title="No episodes yet">Add a TV show to see its schedule.</Empty>
          ) : (
            <div className="list">
              {d.recentEpisodes.map((e) => (
                <button key={e.id} className="list-row" style={{ background: "none", border: "none", width: "100%", textAlign: "left", cursor: "pointer", color: "inherit" }} onClick={() => navigate(`/series/${e.item_id}`)}>
                  <span className="mono small dim" style={{ width: 64 }}>S{String(e.season_number).padStart(2, "0")}E{String(e.episode_number).padStart(2, "0")}</span>
                  <div className="col" style={{ minWidth: 0, flex: 1 }}>
                    <div className="truncate" style={{ fontSize: 14 }}>{e.series}</div>
                    {e.episode_title && <div className="small dim truncate">{e.episode_title}</div>}
                  </div>
                  <span className="small dim">{new Date(e.air_date).toLocaleDateString()}</span>
                  {e.has_file ? <Badge tone="ok">on disk</Badge> : <Badge>missing</Badge>}
                </button>
              ))}
            </div>
          )}
        </Panel>
        </div>

        <div className="col" style={{ gap: 16 }}>
        <Panel title={<span className="row"><IconInfo size={14} /> Wanted</span>} flush actions={<button className="btn sm ghost" onClick={() => navigate(kindById.has("series") ? "/series" : `/${kinds[0]?.route ?? "movies"}`)}>Browse</button>}>
          {d.wanted.length === 0 ? (
            <Empty title="Nothing missing">Monitored episodes and movies are all present.</Empty>
          ) : (
            <div className="list">
              {d.wanted.map((w) => (
                <button key={w.item_id} className="list-row" style={{ background: "none", border: "none", width: "100%", textAlign: "left", cursor: "pointer", color: "inherit" }} onClick={() => navigate(`/${kindById.get(w.kind as keyof typeof KIND_PATH)?.route ?? "series"}/${w.item_id}`)}>
                  <div style={{ flex: 1 }} className="truncate">{w.series}</div>
                  <Badge tone="warn">{w.missing} missing</Badge>
                </button>
              ))}
            </div>
          )}
        </Panel>

        <Panel title={<span className="row"><IconFolder size={14} /> Storage</span>} actions={<button className="btn sm ghost" onClick={() => navigate("/settings/storage")}>Details</button>}>
          {!d.storage || d.storage.roots.length === 0 ? (
            <Empty title="No root folders">Add library root folders in Settings → Media Management.</Empty>
          ) : (
            <div className="col" style={{ gap: 12 }}>
              <div className="row" style={{ justifyContent: "space-between" }}>
                <span className="small muted">Library size</span>
                <span className="num" style={{ fontWeight: 600 }}>{formatBytes(d.storage.totalLibraryBytes)}</span>
              </div>
              {d.storage.byKind.map((k) => (
                <div key={k.kind} className="row" style={{ justifyContent: "space-between" }}>
                  <span className="small muted">{k.kind} · {k.files} files</span>
                  <span className="num small">{formatBytes(k.bytes)}</span>
                </div>
              ))}
              <div style={{ height: 1, background: "var(--border)" }} />
              {d.storage.roots.map((r) => (
                <div key={r.path} className="col" style={{ gap: 4 }}>
                  <div className="row small" style={{ justifyContent: "space-between" }}>
                    <span className="mono truncate" style={{ maxWidth: 260 }}>{r.path}</span>
                    <span className="dim num">{formatBytes(r.freeBytes)} free</span>
                  </div>
                  {r.totalBytes ? <Progress value={1 - (r.freeBytes ?? 0) / r.totalBytes} tone={(r.freeBytes ?? 0) / r.totalBytes < 0.1 ? "danger" : undefined} /> : null}
                </div>
              ))}
            </div>
          )}
        </Panel>

        <Panel title={<span className="row"><IconShield size={14} /> Health</span>} flush actions={<button className="btn sm ghost" onClick={() => navigate("/settings/system")}>System</button>}>
          <div className="list">
            {vpnEnabled && (
              <div className="list-row">
                <StatusDot tone={vpnTone} />
                <span style={{ flex: 1 }}>VPN</span>
                <span className="small dim">{d.vpn.provider ? (d.vpn.isolationVerified ? "verified" : "unverified") : "not configured"}</span>
              </div>
            )}
            {d.indexers.map((i) => (
              <div key={i.id} className="list-row">
                <StatusDot tone={!i.enabled ? "idle" : i.health?.ok === false ? "danger" : i.health ? "ok" : "idle"} />
                <span style={{ flex: 1 }}>{i.name}</span>
                <span className="small dim">{i.health?.latencyMs ? `${i.health.latencyMs} ms` : i.health?.error ?? "untested"}</span>
              </div>
            ))}
            {d.jobs.byType.filter((j) => j.failed > 0).map((j) => (
              <div key={j.type} className="list-row">
                <StatusDot tone="danger" />
                <span style={{ flex: 1 }} className="mono small">{j.type}</span>
                <Badge tone="danger">{j.failed} failed</Badge>
              </div>
            ))}
            {d.indexers.length === 0 && <div className="list-row"><IconBroadcast size={14} /><span className="small dim">No indexers configured</span></div>}
          </div>
        </Panel>
        </div>
      </div>
    </>
  );
}
