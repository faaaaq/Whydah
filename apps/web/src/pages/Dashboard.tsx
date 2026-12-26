import { formatBytes, formatSpeed, useApi, type ActivityRow } from "../api.js";
import { navigate } from "../App.js";
import { IconActivity, IconBroadcast, IconCalendar, IconDownload, IconFolder, IconInbox, IconInfo, IconShield } from "../components/icons.js";
import { Badge, Empty, Loading, PageHead, Panel, Progress, StatusDot, TimeAgo } from "../components/ui.js";
import { useLibraryKinds, useModuleEnabled } from "../modules.js";

interface DashboardData {
  counts: { movie: number; series: number; anime: number };
  recentMovies: { id: string; title: string; year: number | null; images: { url: string; type: string }[]; added_at: number }[];
  recentEpisodes: { id: string; item_id: string; series: string; season_number: number; episode_number: number; episode_title: string | null; has_file: number; air_date: number }[];
  downloads: { id: string; title: string; kind: string; size: number; downloaded: number; speed: number; status: string; info: { progress?: number } | null }[];
  wanted: { item_id: string; series: string; kind: "movie" | "series" | "anime"; missing: number }[];
  storage: { roots: { path: string; freeBytes: number | null; totalBytes: number | null; libraryBytes: number }[]; byKind: { kind: "movie" | "series" | "anime"; bytes: number; files: number }[]; totalLibraryBytes: number } | null;
  activity: ActivityRow[];
  grabs: { id: string; status: string; added_at: number }[];
  jobs: { queued: number; running: number; failed: number; byType: { type: string; queued: number; running: number; failed: number }[] };
  vpn: { state: string; provider: string | null; publicIp?: string; isolationVerified: boolean };
  indexers: { id: string; name: string; health: { ok?: boolean; latencyMs?: number; error?: string | null } | null; enabled: number }[];
}

export function DashboardPage() {
  const dash = useApi<DashboardData>(["dashboard"], "/dashboard", { refetchInterval: 15_000 });
  const kinds = useLibraryKinds();
  const vpnEnabled = useModuleEnabled("vpn");
  const requestsEnabled = useModuleEnabled("requests");
  // Shared with the masthead's Requests badge, so the two never disagree.
  const pending = useApi<{ pending: number }>(["requests-pending"], requestsEnabled ? "/requests" : null, { refetchInterval: 60_000 });
  const awaiting = pending.data?.pending;
  const kindById = new Map(kinds.map((kind) => [kind.id, kind]));
  if (dash.isLoading) return <Loading rows={6} />;
  if (dash.isError || !dash.data) return <Empty title="Dashboard unavailable">{(dash.error as Error)?.message ?? "Could not load dashboard data."}</Empty>;
  const d = dash.data;
  const totalMissing = d.wanted.reduce((sum, item) => sum + Number(item.missing), 0);
  const activeDownloads = d.downloads.length;
  const totalSpeed = d.downloads.reduce((sum, item) => sum + (item.speed ?? 0), 0);
  const totalTitles = kinds.reduce((sum, kind) => sum + (d.counts[kind.id] ?? 0), 0);
  const vpnTone = d.vpn.state === "connected" ? (d.vpn.isolationVerified ? "ok" : "warn") : "danger";
  const today = new Intl.DateTimeFormat(undefined, { weekday: "long", month: "long", day: "numeric" }).format(new Date());

  return (
    <div className="today-page">
      <PageHead
        eyebrow={today}
        title="Today"
        sub={`${totalTitles.toLocaleString()} titles across ${kinds.map((kind) => `${d.counts[kind.id] ?? 0} ${kind.noun}`).join(", ")}`}
        actions={
          <>
            <button className="btn" onClick={() => navigate("/activity")}>Activity</button>
            <button className="btn primary" onClick={() => navigate("/discover")}>Discover something new</button>
          </>
        }
      />

      <div className="today-overview">
        <section className="today-schedule">
          <header className="today-section-head">
            <div>
              <div className="eyebrow">Your schedule</div>
              <h2>Recent & upcoming</h2>
            </div>
            <button className="btn ghost sm" onClick={() => navigate("/calendar")}>Open calendar</button>
          </header>
          {d.recentEpisodes.length === 0 ? (
            <div className="today-schedule-empty">
              <IconCalendar size={24} />
              <div>
                <h3>No episodes on the horizon</h3>
                <p>Add a TV show to see its recent and upcoming schedule here.</p>
              </div>
              <button className="btn sm" onClick={() => navigate("/series")}>Browse TV Shows</button>
            </div>
          ) : (
            <div className="today-schedule-list">
              {d.recentEpisodes.slice(0, 6).map((episode) => {
                const date = new Date(episode.air_date);
                return (
                  <button key={episode.id} className="today-episode" onClick={() => navigate(`/series/${episode.item_id}`)}>
                    <span className="today-date">
                      <strong>{date.toLocaleDateString(undefined, { day: "numeric" })}</strong>
                      <span>{date.toLocaleDateString(undefined, { month: "short" })}</span>
                    </span>
                    <span className="today-episode-copy">
                      <strong>{episode.series}</strong>
                      <span>S{String(episode.season_number).padStart(2, "0")}E{String(episode.episode_number).padStart(2, "0")}{episode.episode_title ? ` · ${episode.episode_title}` : ""}</span>
                    </span>
                    {episode.has_file ? <Badge tone="ok">On disk</Badge> : <Badge>Missing</Badge>}
                  </button>
                );
              })}
            </div>
          )}
        </section>

        <aside className="today-pulse">
          <div className="eyebrow">Library pulse</div>
          <div className="today-pulse-total">
            <strong>{totalTitles.toLocaleString()}</strong>
            <span>titles in your collection</span>
          </div>
          <div className="today-pulse-row">
            <span><IconDownload size={16} /> Downloading</span>
            <strong>{activeDownloads}<small>{formatSpeed(totalSpeed)}</small></strong>
          </div>
          <div className="today-pulse-row">
            <span><IconInfo size={16} /> Missing</span>
            <strong className={totalMissing ? "warning-text" : undefined}>{totalMissing}<small>{d.wanted.length} affected</small></strong>
          </div>
          {requestsEnabled && (
            <button className="today-pulse-row today-pulse-link" onClick={() => navigate("/requests")}>
              <span><IconInbox size={16} /> Requests awaiting review</span>
              <strong className={awaiting ? "warning-text" : undefined}>
                {awaiting ?? 0}
                <small>{!pending.data ? "checking" : awaiting ? "people are waiting" : "queue clear"}</small>
              </strong>
            </button>
          )}
          <button className="today-pulse-row today-pulse-link" onClick={() => navigate("/jobs")}>
            <span><IconActivity size={16} /> Background jobs</span>
            <strong className={d.jobs.failed ? "danger-text" : undefined}>{d.jobs.running + d.jobs.queued}<small>{d.jobs.failed ? `${d.jobs.failed} failed` : "All healthy"}</small></strong>
          </button>
        </aside>
      </div>

      {d.recentMovies.length > 0 && (
        <section className="today-additions">
          <header className="today-section-head">
            <div>
              <div className="eyebrow">New on the shelf</div>
              <h2>Recently added movies</h2>
            </div>
            <button className="btn ghost sm" onClick={() => navigate("/movies")}>All movies</button>
          </header>
          <div className="today-artwork-rail">
            {d.recentMovies.slice(0, 10).map((movie) => {
              const poster = movie.images.find((image) => image.type === "poster")?.url;
              return (
                <button key={movie.id} className="today-artwork" onClick={() => navigate(`/movies/${movie.id}`)}>
                  {poster ? <img src={poster} alt="" loading="lazy" /> : <span className="today-artwork-placeholder">{movie.title}</span>}
                  <span className="today-artwork-copy">
                    <strong>{movie.title}</strong>
                    <span>{movie.year ?? "Year unknown"}</span>
                  </span>
                </button>
              );
            })}
          </div>
        </section>
      )}

      <div className="today-workspace">
        <div className="today-main-column">
          <Panel
            title={<span className="row"><IconDownload size={15} /> Active downloads</span>}
            flush
            actions={<button className="btn sm ghost" onClick={() => navigate("/activity")}>Open activity</button>}
          >
            {d.downloads.length === 0 ? (
              <Empty title="Nothing downloading">Grabs from search, RSS or announcements will appear here.</Empty>
            ) : (
              <div className="list">
                {d.downloads.map((download) => {
                  const progress = download.info?.progress ?? (download.size ? download.downloaded / download.size : 0);
                  return (
                    <div key={download.id} className="list-row">
                      <div className="col" style={{ minWidth: 0, flex: 1 }}>
                        <div className="truncate">{download.title}</div>
                        <div className="row" style={{ gap: 8 }}>
                          <div style={{ flex: 1, maxWidth: 260 }}><Progress value={progress} /></div>
                          <span className="small dim num">{Math.round(progress * 100)}%</span>
                          <span className="small dim num">{formatSpeed(download.speed)}</span>
                        </div>
                      </div>
                      <Badge>{download.kind}</Badge>
                    </div>
                  );
                })}
              </div>
            )}
          </Panel>

          <Panel title={<span className="row"><IconActivity size={15} /> Latest activity</span>} flush actions={<button className="btn sm ghost" onClick={() => navigate("/activity")}>View all</button>}>
            {d.activity.length === 0 ? (
              <Empty title="No activity yet">Add media or run a search to populate the feed.</Empty>
            ) : (
              <div className="list">
                {d.activity.slice(0, 8).map((event) => (
                  <div key={event.id} className="list-row" style={{ alignItems: "flex-start" }}>
                    <StatusDot tone={event.level === "error" ? "danger" : event.level === "warn" ? "warn" : "accent"} />
                    <div className="col" style={{ minWidth: 0, flex: 1 }}>
                      <div>{event.title}</div>
                      {event.message && <div className="small dim truncate">{event.message}</div>}
                    </div>
                    <span className="small dim"><TimeAgo ts={event.at} /></span>
                  </div>
                ))}
              </div>
            )}
          </Panel>
        </div>

        <div className="today-side-column">
          <Panel title={<span className="row"><IconInfo size={15} /> Wanted</span>} flush actions={<button className="btn sm ghost" onClick={() => navigate(kindById.has("series") ? "/series" : `/${kinds[0]?.route ?? "movies"}`)}>Browse</button>}>
            {d.wanted.length === 0 ? (
              <Empty title="Nothing missing">Monitored episodes and movies are all present.</Empty>
            ) : (
              <div className="list">
                {d.wanted.map((item) => (
                  <button key={item.item_id} className="list-row wanted-link" onClick={() => navigate(`/${kindById.get(item.kind)?.route ?? "series"}/${item.item_id}`)}>
                    <div className="truncate" style={{ flex: 1 }}>{item.series}</div>
                    <Badge tone="warn">{item.missing} missing</Badge>
                  </button>
                ))}
              </div>
            )}
          </Panel>

          <Panel title={<span className="row"><IconFolder size={15} /> Storage</span>} actions={<button className="btn sm ghost" onClick={() => navigate("/settings/storage")}>Details</button>}>
            {!d.storage || d.storage.roots.length === 0 ? (
              <Empty title="No root folders">Add library root folders in Settings → Media Management.</Empty>
            ) : (
              <div className="storage-summary">
                <div className="storage-total">
                  <span>Library size</span>
                  <strong>{formatBytes(d.storage.totalLibraryBytes)}</strong>
                </div>
                {d.storage.byKind.map((kind) => (
                  <div key={kind.kind} className="storage-kind">
                    <span>{kindById.get(kind.kind)?.label ?? kind.kind} · {kind.files} files</span>
                    <span className="num">{formatBytes(kind.bytes)}</span>
                  </div>
                ))}
                {d.storage.roots.map((root) => (
                  <div key={root.path} className="storage-root">
                    <div className="row small" style={{ justifyContent: "space-between" }}>
                      <span className="mono truncate" style={{ maxWidth: 260 }}>{root.path}</span>
                      <span className="dim num">{formatBytes(root.freeBytes)} free</span>
                    </div>
                    {root.totalBytes ? <Progress value={1 - (root.freeBytes ?? 0) / root.totalBytes} tone={(root.freeBytes ?? 0) / root.totalBytes < 0.1 ? "danger" : undefined} /> : null}
                  </div>
                ))}
              </div>
            )}
          </Panel>

          <Panel title={<span className="row"><IconShield size={15} /> Health</span>} flush actions={<button className="btn sm ghost" onClick={() => navigate("/settings/system")}>System</button>}>
            <div className="list">
              {vpnEnabled && (
                <div className="list-row">
                  <StatusDot tone={vpnTone} />
                  <span style={{ flex: 1 }}>VPN</span>
                  <span className="small dim">{d.vpn.provider ? (d.vpn.isolationVerified ? "Verified" : "Unverified") : "Not configured"}</span>
                </div>
              )}
              {d.indexers.map((indexer) => (
                <div key={indexer.id} className="list-row">
                  <StatusDot tone={!indexer.enabled ? "idle" : indexer.health?.ok === false ? "danger" : indexer.health ? "ok" : "idle"} />
                  <span style={{ flex: 1 }}>{indexer.name}</span>
                  <span className="small dim">{indexer.health?.latencyMs ? `${indexer.health.latencyMs} ms` : indexer.health?.error ?? "Untested"}</span>
                </div>
              ))}
              {d.jobs.byType.filter((job) => job.failed > 0).map((job) => (
                <div key={job.type} className="list-row">
                  <StatusDot tone="danger" />
                  <span style={{ flex: 1 }} className="mono small">{job.type}</span>
                  <Badge tone="danger">{job.failed} failed</Badge>
                </div>
              ))}
              {d.indexers.length === 0 && <div className="list-row"><IconBroadcast size={15} /><span className="small dim">No indexers configured</span></div>}
            </div>
          </Panel>
        </div>
      </div>
    </div>
  );
}
