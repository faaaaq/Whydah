import { useMemo, useState } from "react";
import { useApi } from "../api.js";
import { navigate } from "../App.js";
import { Badge, Empty, Loading, PageHead, Panel, Progress, TimeAgo } from "../components/ui.js";

interface SessionTrack {
  codec: string | null;
  language: string | null;
  title: string | null;
  channels?: number | null;
  layout?: string | null;
  bitrate?: number | null;
  external?: boolean;
  default?: boolean;
}

interface SessionInfo {
  device: string | null;
  client: string | null;
  appVersion: string | null;
  remote: string | null;
  playMethod: string | null;
  bitrate: number | null;
  container: string | null;
  audioStreamIndex: number | null;
  subtitleStreamIndex: number | null;
  transcode: {
    videoCodec: string | null;
    audioCodec: string | null;
    container: string | null;
    videoDirect: boolean;
    audioDirect: boolean;
    bitrate: number | null;
    videoBitrate: number | null;
    audioBitrate: number | null;
    audioChannels: number | null;
    width: number | null;
    height: number | null;
    framerate: number | null;
    completion: number | null;
    reasons: string[] | string | null;
    hardware: string | null;
    speed?: number | null;
    throttled?: boolean;
  } | null;
  video: { codec: string | null; width: number | null; height: number | null; bitrate: number | null; range: string | null; profile: string | null; framerate: number | null } | null;
  audio: SessionTrack[];
  subtitles: SessionTrack[];
}

interface PlaybackEntry {
  id: string;
  user: string;
  state: string;
  positionMs: number | null;
  durationMs: number | null;
  lastSeenAt: number;
  watchedAt: number;
  connection: string | null;
  itemId: string;
  title: string;
  kind: string;
  poster: string | null;
  seasonNumber: number | null;
  episodeNumber: number | null;
  episodeTitle: string | null;
  session: SessionInfo | null;
}

interface PlaybackResponse {
  nowPlaying: PlaybackEntry[];
  recent: PlaybackEntry[];
  users: { name: string; plays: number; lastAt: number }[];
}

interface WatchStats {
  rangeDays: number | null;
  totals: { plays: number; minutes: number; users: number; titles: number; durationCoverage: number };
  daily: { date: string; plays: number; minutes: number }[];
  users: { name: string; plays: number; minutes: number; titles: number; lastAt: number }[];
  libraries: { kind: string; plays: number; minutes: number }[];
  top: { itemId: string; title: string; kind: string; poster: string | null; plays: number; minutes: number; lastAt: number }[];
}

function formatMinutes(minutes: number): string {
  if (minutes < 60) return `${minutes}m`;
  const hours = Math.floor(minutes / 60);
  const rest = minutes % 60;
  return rest ? `${hours}h ${rest}m` : `${hours}h`;
}

function formatBitrate(bps: number | null | undefined): string | null {
  if (!bps || bps <= 0) return null;
  return bps >= 1_000_000 ? `${(bps / 1_000_000).toFixed(1)} Mbps` : `${Math.round(bps / 1000)} kbps`;
}

function playMethodLabel(method: string | null): string | null {
  if (!method) return null;
  if (/directplay/i.test(method)) return "Direct play";
  if (/directstream/i.test(method)) return "Direct stream";
  if (/transcode/i.test(method)) return "Transcode";
  return method;
}

function trackSummary(track: SessionTrack): string {
  return [
    track.title ?? (track.language ? track.language.toUpperCase() : null),
    track.codec?.toUpperCase(),
    track.channels ? `${track.channels}ch` : null,
    track.layout,
    formatBitrate(track.bitrate),
    track.external ? "external" : null,
    track.default ? "default" : null,
  ]
    .filter(Boolean)
    .join(" · ");
}

function episodeLabel(entry: PlaybackEntry): string {
  if (entry.seasonNumber !== null && entry.episodeNumber !== null) {
    const code = `S${String(entry.seasonNumber).padStart(2, "0")}E${String(entry.episodeNumber).padStart(2, "0")}`;
    return entry.episodeTitle ? `${code} · ${entry.episodeTitle}` : code;
  }
  return entry.kind === "movie" ? "Movie" : "Episode";
}

export function PlaybackPage() {
  const [user, setUser] = useState("");
  const [view, setView] = useState<"live" | "stats">("live");
  const [days, setDays] = useState(30);
  const data = useApi<PlaybackResponse>(["playback"], "/playback?limit=150", { refetchInterval: 15_000 });
  const stats = useApi<WatchStats>(["playback-stats", days], view === "stats" ? `/playback/stats?days=${days}` : null);
  const nowPlaying = useMemo(
    () => (data.data?.nowPlaying ?? []).filter((entry) => !user || entry.user === user),
    [data.data, user],
  );
  const recent = useMemo(
    () => (data.data?.recent ?? []).filter((entry) => !user || entry.user === user),
    [data.data, user],
  );
  const open = (entry: PlaybackEntry) => navigate(`/${entry.kind === "movie" ? "movies" : entry.kind === "anime" ? "anime" : "series"}/${entry.itemId}`);

  return (
    <>
      <PageHead
        title="Playback"
        sub="Live Emby, Jellyfin and Plex sessions plus recent watch history"
        actions={
          view === "live" ? (
            <div className="row" style={{ gap: 8 }}>
              <select className="select" style={{ width: 180 }} value={user} onChange={(e) => setUser(e.target.value)}>
                <option value="">All users</option>
                {(data.data?.users ?? []).map((entry) => <option key={entry.name} value={entry.name}>{entry.name} ({entry.plays})</option>)}
              </select>
              <button className="btn" onClick={() => void data.refetch()} disabled={data.isFetching}>Refresh</button>
            </div>
          ) : (
            <select className="select" style={{ width: 150 }} value={days} onChange={(e) => setDays(Number(e.target.value))}>
              <option value={7}>Last 7 days</option>
              <option value={30}>Last 30 days</option>
              <option value={90}>Last 90 days</option>
              <option value={3650}>All time</option>
            </select>
          )
        }
      />

      <div className="row" style={{ gap: 6, marginBottom: 16 }}>
        <button className={`btn sm ${view === "live" ? "primary" : "ghost"}`} onClick={() => setView("live")}>Live</button>
        <button className={`btn sm ${view === "stats" ? "primary" : "ghost"}`} onClick={() => setView("stats")}>Statistics</button>
      </div>

      {view === "stats" ? (
        <WatchStatsView stats={stats.data} loading={stats.isLoading} error={stats.error as Error | null} />
      ) : data.isLoading ? <Loading rows={4} /> : data.isError ? <Empty title="Could not load playback">{(data.error as Error).message}</Empty> : (
        <div className="col" style={{ gap: 16 }}>
          <div className="grid cols-3">
            <div className="panel" style={{ padding: 16 }}>
              <div className="small dim">Now playing</div>
              <div style={{ fontSize: 28, fontWeight: 600 }}>{nowPlaying.length}</div>
            </div>
            <div className="panel" style={{ padding: 16 }}>
              <div className="small dim">Recent plays</div>
              <div style={{ fontSize: 28, fontWeight: 600 }}>{recent.length}</div>
            </div>
            <div className="panel" style={{ padding: 16 }}>
              <div className="small dim">Viewers</div>
              <div style={{ fontSize: 28, fontWeight: 600 }}>{data.data?.users.length ?? 0}</div>
            </div>
          </div>

          <Panel title={`Now playing (${nowPlaying.length})`}>
            {nowPlaying.length === 0 ? (
              <Empty title="Nothing playing right now">Play something in Emby, Jellyfin or Plex and it will appear here within a couple of minutes.</Empty>
            ) : (
              <div className="col" style={{ gap: 12 }}>
                {nowPlaying.map((entry) => {
                  const percent = entry.durationMs && entry.positionMs !== null ? Math.min(100, Math.round((entry.positionMs / entry.durationMs) * 100)) : 0;
                  const stream = entry.session;
                  const method = playMethodLabel(stream?.playMethod ?? null);
                  const video = stream?.video;
                  const videoLabel = video
                    ? [video.codec?.toUpperCase(), video.width && video.height ? `${video.width}×${video.height}` : null, video.range, formatBitrate(video.bitrate)]
                        .filter(Boolean)
                        .join(" · ")
                    : null;
                  return (
                    <div
                      key={entry.id}
                      className="list-row"
                      style={{ width: "100%", textAlign: "left", color: "inherit", borderBottom: "1px solid var(--border)", cursor: "pointer", alignItems: "flex-start" }}
                      onClick={() => open(entry)}
                    >
                      {entry.poster ? <img src={entry.poster} alt="" style={{ width: 46, height: 69, objectFit: "cover", borderRadius: 5 }} /> : <div style={{ width: 46, height: 69, background: "var(--surface-2)", borderRadius: 5 }} />}
                      <div className="col" style={{ flex: 1, gap: 4, minWidth: 0 }}>
                        <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                          <strong>{entry.title}</strong>
                          <Badge tone={entry.state === "paused" ? "warn" : "ok"}>{entry.state}</Badge>
                          <Badge>{entry.user}</Badge>
                          {method && <Badge tone={/transcode/i.test(method) ? "warn" : "ok"}>{method}</Badge>}
                          {formatBitrate(stream?.bitrate) && <Badge>{formatBitrate(stream?.bitrate)}</Badge>}
                          {entry.connection && <span className="small dim">{entry.connection}</span>}
                        </div>
                        <span className="small muted truncate">{episodeLabel(entry)}</span>
                        {(stream?.device || stream?.client) && (
                          <span className="small dim truncate">
                            {[stream.device, stream.client].filter(Boolean).join(" · ")}
                            {stream.remote ? ` · ${stream.remote}` : ""}
                          </span>
                        )}
                        <div className="row" style={{ gap: 8, alignItems: "center" }}>
                          <div style={{ flex: 1 }}><Progress value={percent / 100} /></div>
                          <span className="small dim num">{percent}%</span>
                        </div>
                        {stream && (
                          <details
                            onClick={(event) => event.stopPropagation()}
                            style={{ marginTop: 2 }}
                          >
                            <summary className="small dim" style={{ cursor: "pointer" }}>Stream details</summary>
                            <div className="small muted" style={{ display: "grid", gridTemplateColumns: "repeat(auto-fit, minmax(200px, 1fr))", gap: 4, marginTop: 6, maxWidth: 820 }}>
                              {videoLabel && <span><strong>Video:</strong> {videoLabel}</span>}
                              {stream.container && <span><strong>Container:</strong> {stream.container}</span>}
                              {stream.transcode && (
                                <>
                                  <span>
                                    <strong>Transcode:</strong> {[stream.transcode.videoCodec, stream.transcode.audioCodec].filter(Boolean).join(" / ") || "active"}
                                    {stream.transcode.hardware ? ` · ${stream.transcode.hardware}` : ""}
                                    {stream.transcode.speed ? ` · ${stream.transcode.speed.toFixed(1)}×` : ""}
                                  </span>
                                  {stream.transcode.reasons && (
                                    <span><strong>Reasons:</strong> {Array.isArray(stream.transcode.reasons) ? stream.transcode.reasons.join(", ") : stream.transcode.reasons}</span>
                                  )}
                                </>
                              )}
                              {(stream.audio ?? []).length > 0 && (
                                <span><strong>Audio:</strong> {stream.audio!.map(trackSummary).join(" | ")}</span>
                              )}
                              <span>
                                <strong>Subtitles:</strong>{" "}
                                {(stream.subtitles ?? []).length > 0 ? stream.subtitles!.map(trackSummary).join(" | ") : "none"}
                              </span>
                            </div>
                          </details>
                        )}
                      </div>
                    </div>
                  );
                })}
              </div>
            )}
          </Panel>

          <Panel title={`Recent plays (${recent.length})`} flush>
            {recent.length === 0 ? <Empty title="No watch history yet">Completed plays from the connected media servers will appear here.</Empty> : (
              <div className="table-wrap" style={{ maxHeight: 560, overflow: "auto" }}>
                <table className="table compact">
                  <thead><tr><th>Title</th><th>Episode</th><th>User</th><th>Server</th><th className="right">Watched</th></tr></thead>
                  <tbody>{recent.map((entry) => (
                    <tr key={entry.id} style={{ cursor: "pointer" }} onClick={() => open(entry)}>
                      <td><div className="truncate" style={{ maxWidth: 360, fontWeight: 500 }}>{entry.title}</div></td>
                      <td className="small muted truncate" style={{ maxWidth: 340 }}>{episodeLabel(entry)}</td>
                      <td><Badge>{entry.user}</Badge></td>
                      <td className="small dim">{entry.connection ?? "—"}</td>
                      <td className="right small dim"><TimeAgo ts={entry.watchedAt} /></td>
                    </tr>
                  ))}</tbody>
                </table>
              </div>
            )}
          </Panel>
        </div>
      )}
    </>
  );
}

const KIND_LABEL: Record<string, string> = { movie: "Movie", series: "TV Show", anime: "Anime" };

/** Jellystat/Tautulli-style aggregate view built from the watch history Whydah already records. */
function WatchStatsView({ stats, loading, error }: { stats?: WatchStats; loading: boolean; error: Error | null }) {
  if (loading) return <Loading rows={4} />;
  if (error) return <Empty title="Could not load statistics">{error.message}</Empty>;
  if (!stats) return null;
  const maxPlays = Math.max(1, ...stats.daily.map((day) => day.plays));
  return (
    <div className="col" style={{ gap: 16 }}>
      <div className="grid cols-4">
        {[
          { label: "Plays", value: stats.totals.plays.toLocaleString() },
          { label: "Watch time", value: formatMinutes(stats.totals.minutes) },
          { label: "Viewers", value: stats.totals.users.toLocaleString() },
          { label: "Titles", value: stats.totals.titles.toLocaleString() },
        ].map((card) => (
          <div key={card.label} className="panel" style={{ padding: 16 }}>
            <div className="small dim">{card.label}</div>
            <div style={{ fontSize: 26, fontWeight: 600 }}>{card.value}</div>
          </div>
        ))}
      </div>

      {stats.totals.durationCoverage < 90 && (
        <p className="hint" style={{ marginTop: -8 }}>
          Watch time uses real play durations where the media server reported them, with analyzed file durations as a fallback
          ({stats.totals.durationCoverage}% of plays have a duration). Plays without a duration still count toward plays and titles.
        </p>
      )}

      <Panel title="Plays per day">
        {stats.daily.length === 0 ? (
          <Empty title="No plays in this range">Try a wider range.</Empty>
        ) : (
          <div className="col" style={{ gap: 8 }}>
            <div style={{ display: "flex", alignItems: "flex-end", gap: 3, height: 150, borderBottom: "1px solid var(--border)", overflowX: "auto" }}>
              {stats.daily.map((day) => (
                <div
                  key={day.date}
                  title={`${day.date}: ${day.plays} play${day.plays === 1 ? "" : "s"} · ${formatMinutes(day.minutes)}`}
                  style={{
                    flex: "1 1 0",
                    minWidth: 6,
                    height: `${Math.max(3, Math.round((day.plays / maxPlays) * 100))}%`,
                    background: "var(--accent)",
                    opacity: 0.85,
                    borderRadius: "2px 2px 0 0",
                  }}
                />
              ))}
            </div>
            <div className="row" style={{ justifyContent: "space-between" }}>
              <span className="small dim">{stats.daily[0]?.date}</span>
              <span className="small dim">{stats.daily[stats.daily.length - 1]?.date}</span>
            </div>
          </div>
        )}
      </Panel>

      <div className="grid cols-2">
        <Panel title={`Viewers (${stats.users.length})`} flush>
          <div className="table-wrap">
            <table className="table compact">
              <thead><tr><th>User</th><th className="right">Plays</th><th className="right">Watch time</th><th className="right">Titles</th><th className="right">Last seen</th></tr></thead>
              <tbody>
                {stats.users.map((entry) => (
                  <tr key={entry.name}>
                    <td style={{ fontWeight: 500 }}>{entry.name}</td>
                    <td className="right num">{entry.plays}</td>
                    <td className="right num">{formatMinutes(entry.minutes)}</td>
                    <td className="right num">{entry.titles}</td>
                    <td className="right small dim"><TimeAgo ts={entry.lastAt} /></td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Panel>
        <Panel title="Libraries" flush>
          <div className="table-wrap">
            <table className="table compact">
              <thead><tr><th>Library</th><th className="right">Plays</th><th className="right">Watch time</th></tr></thead>
              <tbody>
                {stats.libraries.map((library) => (
                  <tr key={library.kind}>
                    <td><Badge>{KIND_LABEL[library.kind] ?? library.kind}</Badge></td>
                    <td className="right num">{library.plays}</td>
                    <td className="right num">{formatMinutes(library.minutes)}</td>
                  </tr>
                ))}
              </tbody>
            </table>
          </div>
        </Panel>
      </div>

      <Panel title="Most watched" flush>
        <div className="table-wrap">
          <table className="table compact">
            <thead><tr><th>Title</th><th>Type</th><th className="right">Plays</th><th className="right">Watch time</th><th className="right">Last watched</th></tr></thead>
            <tbody>
              {stats.top.map((item) => (
                <tr
                  key={item.itemId}
                  style={{ cursor: "pointer" }}
                  onClick={() => navigate(`/${item.kind === "movie" ? "movies" : item.kind === "anime" ? "anime" : "series"}/${item.itemId}`)}
                >
                  <td>
                    <div className="row" style={{ gap: 8 }}>
                      {item.poster ? <img src={item.poster} alt="" style={{ width: 30, height: 45, objectFit: "cover", borderRadius: 3 }} /> : null}
                      <span style={{ fontWeight: 500 }}>{item.title}</span>
                    </div>
                  </td>
                  <td><Badge>{KIND_LABEL[item.kind] ?? item.kind}</Badge></td>
                  <td className="right num">{item.plays}</td>
                  <td className="right num">{formatMinutes(item.minutes)}</td>
                  <td className="right small dim"><TimeAgo ts={item.lastAt} /></td>
                </tr>
              ))}
            </tbody>
          </table>
        </div>
      </Panel>
    </div>
  );
}
