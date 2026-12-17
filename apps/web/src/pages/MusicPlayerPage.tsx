import { useEffect, useMemo, useRef, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import {
  IconArrowDown,
  IconArrowUp,
  IconCloudDownload,
  IconDisc,
  IconList,
  IconMusic,
  IconNext,
  IconPlay,
  IconPlus,
  IconSearch,
  IconTrash,
  IconX,
} from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, PageHead, useToast } from "../components/ui.js";
import { formatClock, useMusicPlayer, type PlayableTrack } from "../components/MusicPlayer.js";
import { StarRating } from "../components/StarRating.js";
import { MediaMonkeyImport } from "../components/MediaMonkeyImport.js";

interface TrackRow {
  id: string;
  title: string;
  albumId: string;
  albumTitle: string;
  artistName: string;
  artistId: string;
  durationMs: number;
  rating: number;
  number?: number;
  disc?: number;
  fileId: string | null;
  files: Array<{ fileId: string; format: string; bitrate: number }>;
}
interface PlayerTrackDto {
  id: string;
  fileId: string;
  title: string;
  artistName: string;
  albumTitle: string;
  albumId: string;
  durationMs: number;
  rating: number;
  format: string;
  bitrate: number;
}
interface PlaylistSummary {
  id: string;
  name: string;
  revision: number;
  trackCount: number;
  durationMs: number;
}
interface PlaylistTrack {
  id: string;
  position: number;
  title: string;
  albumId: string;
  albumTitle: string;
  artistName: string;
  durationMs: number;
  rating: number;
  fileId: string | null;
}
interface PlaylistDetail extends PlaylistSummary {
  tracks: PlaylistTrack[];
}

const QUEUE_ROW_HEIGHT = 52;

function toPlayable(track: { id: string; title: string; albumTitle?: string; artistName: string; durationMs?: number; rating?: number; fileId: string | null; albumId?: string }): PlayableTrack | null {
  if (!track.fileId) return null;
  return {
    fileId: track.fileId,
    trackId: track.id,
    title: track.title,
    artistName: track.artistName,
    albumTitle: track.albumTitle ?? "",
    albumId: track.albumId,
    durationMs: track.durationMs,
    rating: track.rating ?? 0,
  };
}

function AlbumArt({ albumId, title, token, compact = false }: { albumId?: string; title: string; token: string | null; compact?: boolean }) {
  const [failed, setFailed] = useState(false);
  useEffect(() => setFailed(false), [albumId, token]);
  const src = albumId
    ? `/api/v1/music/albums/${encodeURIComponent(albumId)}/cover${token ? `?stream_token=${encodeURIComponent(token)}` : ""}`
    : null;
  if (!src || failed) {
    return (
      <div className={`mm-artwork mm-artwork-empty ${compact ? "compact" : ""}`} aria-label={`${title} artwork placeholder`}>
        <IconDisc size={compact ? 26 : 66} />
      </div>
    );
  }
  return (
    <div className={`mm-artwork ${compact ? "compact" : ""}`}>
      <img src={src} alt={`${title} album artwork`} onError={() => setFailed(true)} />
    </div>
  );
}

export function MusicPlayerPage({ canManage }: { canManage: boolean }) {
  const toast = useToast();
  const player = useMusicPlayer();
  const [selectedPlaylist, setSelectedPlaylist] = useState<string | null>(null);
  const [startingAll, setStartingAll] = useState<"play" | "shuffle" | null>(null);
  const [newPlaylistName, setNewPlaylistName] = useState("");
  const [deletePlaylist, setDeletePlaylist] = useState<string | null>(null);
  const [query, setQuery] = useState("");
  const [importOpen, setImportOpen] = useState(false);
  const fullQueueRef = useRef<Promise<PlayableTrack[]> | null>(null);
  const queueScrollRef = useRef<HTMLDivElement | null>(null);
  const [queueView, setQueueView] = useState({ scrollTop: 0, height: 520 });
  const tracks = useApi<{ items: TrackRow[]; total: number }>(["music", "tracks", "player"], "/music/tracks?registered=1&limit=200");
  const playlists = useApi<{ items: PlaylistSummary[]; total: number }>(["music", "playlists"], "/music/playlists");
  const playlist = useApi<{ playlist: PlaylistDetail }>(
    ["music", "playlist", selectedPlaylist],
    selectedPlaylist ? `/music/playlists/${selectedPlaylist}` : null,
  );

  const createPlaylist = useMutate(
    (name: string) => api<{ playlist: PlaylistDetail }>("/music/playlists", { method: "POST", body: { name } }),
    { invalidate: [["music", "playlists"]], onSuccess: (result) => { setNewPlaylistName(""); setSelectedPlaylist(result.playlist.id); toast("ok", "Playlist created"); }, onError: (e) => toast("error", e.message) },
  );
  const removePlaylist = useMutate(
    ({ id, revision }: { id: string; revision: number }) => api(`/music/playlists/${id}`, { method: "DELETE", body: { revision } }),
    { invalidate: [["music", "playlists"]], onSuccess: () => { setSelectedPlaylist(null); toast("ok", "Playlist deleted"); }, onError: (e) => toast("error", e.message) },
  );
  const removeFromPlaylist = useMutate(
    ({ playlistId, trackId, revision }: { playlistId: string; trackId: string; revision: number }) =>
      api(`/music/playlists/${playlistId}/tracks`, { method: "DELETE", body: { trackId, revision } }),
    { invalidate: [["music", "playlists"], ["music", "playlist"]], onError: (e) => toast("error", e.message) },
  );
  const reorderPlaylist = useMutate(
    ({ playlistId, trackIds, revision }: { playlistId: string; trackIds: string[]; revision: number }) =>
      api(`/music/playlists/${playlistId}/tracks`, { method: "PUT", body: { trackIds, revision } }),
    { invalidate: [["music", "playlists"], ["music", "playlist"]], onError: (e) => toast("error", e.message) },
  );
  const addToPlaylist = useMutate(
    ({ playlistId, trackId, revision }: { playlistId: string; trackId: string; revision: number }) =>
      api(`/music/playlists/${playlistId}/tracks`, { method: "POST", body: { trackId, revision } }),
    { invalidate: [["music", "playlists"], ["music", "playlist"]], onSuccess: () => toast("ok", "Added to playlist"), onError: (e) => toast("error", e.message) },
  );
  const [addTargetTrack, setAddTargetTrack] = useState<string | null>(null);

  const rateTrack = useMutate(
    ({ trackId, rating }: { trackId: string; rating: number }) =>
      api<{ trackId: string; rating: number }>(`/music/tracks/${trackId}/rating`, { method: "PATCH", body: { rating } }),
    {
      invalidate: [["music", "tracks", "player"], ["music", "playlist"]],
      onSuccess: (result, variables) => {
        player.updateTrackRating(variables.trackId, result.rating);
      },
      onError: (error) => toast("error", error.message),
    },
  );

  const libraryRows = useMemo(() => {
    const needle = query.trim().toLowerCase();
    return (tracks.data?.items ?? [])
      .filter((track) => !needle || `${track.title} ${track.artistName} ${track.albumTitle}`.toLowerCase().includes(needle))
      .map((track) => ({ track, item: toPlayable(track) }));
  }, [tracks.data, query]);
  const playlistTracks: PlayableTrack[] = (playlist.data?.playlist.tracks ?? [])
    .map((track) => toPlayable(track))
    .filter((track): track is PlayableTrack => !!track);
  const detail = playlist.data?.playlist;
  const selectedSummary = playlists.data?.items.find((entry) => entry.id === selectedPlaylist);

  const loadFullQueue = (): Promise<PlayableTrack[]> => {
    if (!fullQueueRef.current) {
      fullQueueRef.current = api<{ items: PlayerTrackDto[]; total: number }>("/music/player/tracks").then((data) =>
        data.items.map((track) => ({
          fileId: track.fileId,
          trackId: track.id,
          title: track.title,
          artistName: track.artistName,
          albumTitle: track.albumTitle,
          albumId: track.albumId,
          durationMs: track.durationMs,
          rating: track.rating ?? 0,
          format: track.format,
          bitrate: track.bitrate,
        })),
      ).catch((error) => {
        fullQueueRef.current = null;
        throw error;
      });
    }
    return fullQueueRef.current;
  };

  const playFromLibrary = async (trackId: string) => {
    try {
      const list = await loadFullQueue();
      const index = list.findIndex((track) => track.trackId === trackId);
      if (index < 0) {
        toast("info", "That track is no longer in the playable library");
        return;
      }
      player.playQueue(list, index);
    } catch (error) {
      toast("error", error instanceof Error ? error.message : String(error));
    }
  };

  /** Loads the complete playable library and starts it (all or shuffled). */
  const startAll = async (shuffle: boolean) => {
    if (startingAll) return;
    setStartingAll(shuffle ? "shuffle" : "play");
    try {
      const list = await loadFullQueue();
      if (list.length === 0) {
        toast("info", "No playable tracks in the library");
        return;
      }
      player.playQueue(list, 0, { shuffle });
      toast("ok", shuffle ? `Shuffling all ${list.length} tracks` : `Playing all ${list.length} tracks`);
    } catch (e) {
      toast("error", e instanceof Error ? e.message : String(e));
    } finally {
      setStartingAll(null);
    }
  };

  const moveTrack = (index: number, delta: number) => {
    if (!detail) return;
    const ids = detail.tracks.map((track) => track.id);
    const target = index + delta;
    if (target < 0 || target >= ids.length) return;
    [ids[index], ids[target]] = [ids[target]!, ids[index]!];
    reorderPlaylist.mutate({ playlistId: detail.id, trackIds: ids, revision: detail.revision });
  };

  const addQueueToPlaylist = async () => {
    if (!detail) return;
    let revision = detail.revision;
    let added = 0;
    for (const queueTrack of player.queue) {
      const match = detail.tracks.find((entry) => entry.id === queueTrack.trackId);
      if (match || !queueTrack.trackId) continue;
      try {
        const result = await api<{ playlist: PlaylistDetail }>(`/music/playlists/${detail.id}/tracks`, { method: "POST", body: { trackId: queueTrack.trackId, revision } });
        revision = result.playlist.revision;
        added++;
      } catch { /* already present or conflict */ }
    }
    void playlist.refetch();
    void playlists.refetch();
    toast(added > 0 ? "ok" : "info", `${added} track${added === 1 ? "" : "s"} added from the queue`);
  };

  const hasQueue = player.queue.length > 0;
  useEffect(() => {
    const node = queueScrollRef.current;
    if (!node) return;
    const update = () => setQueueView({ scrollTop: node.scrollTop, height: node.clientHeight || 520 });
    update();
    const observer = typeof ResizeObserver !== "undefined" ? new ResizeObserver(update) : null;
    observer?.observe(node);
    return () => observer?.disconnect();
  }, [hasQueue]);

  useEffect(() => {
    const node = queueScrollRef.current;
    if (!node || !hasQueue) return;
    const rowTop = player.index * QUEUE_ROW_HEIGHT;
    const rowBottom = rowTop + QUEUE_ROW_HEIGHT;
    const viewTop = node.scrollTop;
    const viewBottom = viewTop + (node.clientHeight || 520);
    if (rowTop < viewTop || rowBottom > viewBottom) {
      node.scrollTop = Math.max(0, rowTop - Math.floor((node.clientHeight || 520) / 2) + QUEUE_ROW_HEIGHT / 2);
      setQueueView({ scrollTop: node.scrollTop, height: node.clientHeight || 520 });
    }
  }, [player.index, hasQueue, player.queue.length]);

  const queueStart = Math.max(0, Math.floor(queueView.scrollTop / QUEUE_ROW_HEIGHT) - 5);
  const queueEnd = hasQueue
    ? Math.min(player.queue.length, Math.ceil((queueView.scrollTop + queueView.height) / QUEUE_ROW_HEIGHT) + 5)
    : 0;
  const queueRows = player.queue.slice(queueStart, queueEnd);

  return (
    <div className="mm-player-page">
      <PageHead
        title="Player"
        sub="Browse tracks, organize playlists, and manage the playing list"
        actions={
          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
            <button className="btn primary" disabled={(tracks.data?.total ?? 0) === 0 || startingAll !== null} onClick={() => void startAll(false)}>
              <IconPlay size={14} /> {startingAll === "play" ? "Loading…" : "Play all"}
            </button>
            <button className="btn" disabled={(tracks.data?.total ?? 0) === 0 || startingAll !== null} onClick={() => void startAll(true)}>
              {startingAll === "shuffle" ? "Loading…" : "Shuffle all"}
            </button>
          </div>
        }
      />

      <div className="mm-player-layout">
        <aside className="mm-panel mm-tree" aria-label="Music explorer">
          <header className="mm-panel-head">
            <span>Explorer</span>
            <IconMusic size={15} />
          </header>
          <div className="mm-tree-scroll">
            <div className="mm-tree-label">Music</div>
            <button className={`mm-tree-item ${selectedPlaylist === null ? "active" : ""}`} onClick={() => setSelectedPlaylist(null)}>
              <IconList size={15} />
              <span>All tracks</span>
              <span className="mm-tree-count">{tracks.data?.total ?? 0}</span>
            </button>

            <div className="mm-tree-label mm-tree-label-row">
              <span>Playlists</span>
              <span>{playlists.data?.items.length ?? 0}</span>
            </div>
            {(playlists.data?.items ?? []).map((entry) => (
              <button
                key={entry.id}
                className={`mm-tree-item mm-playlist-node ${selectedPlaylist === entry.id ? "active" : ""}`}
                onClick={() => setSelectedPlaylist(entry.id)}
                title={`${entry.name} — ${entry.trackCount} tracks`}
              >
                <IconDisc size={15} />
                <span className="truncate">{entry.name}</span>
                <span className="mm-tree-count">{entry.trackCount}</span>
              </button>
            ))}
            {!playlists.isLoading && (playlists.data?.items ?? []).length === 0 && (
              <div className="mm-tree-empty">No playlists yet</div>
            )}
          </div>
          {canManage && (
            <div className="mm-tree-create">
              <input
                className="input"
                placeholder="New playlist name"
                value={newPlaylistName}
                onChange={(event) => setNewPlaylistName(event.target.value)}
                onKeyDown={(event) => {
                  if (event.key === "Enter" && newPlaylistName.trim()) createPlaylist.mutate(newPlaylistName.trim());
                }}
              />
              <button className="btn sm" disabled={!newPlaylistName.trim() || createPlaylist.isPending} onClick={() => createPlaylist.mutate(newPlaylistName.trim())}>
                <IconPlus size={14} /> Create
              </button>
              <button className="btn sm ghost mm-import-button" onClick={() => setImportOpen(true)} title="Import playlists and ratings from a MediaMonkey MM.db file">
                <IconCloudDownload size={14} /> Import MediaMonkey
              </button>
            </div>
          )}
        </aside>

        <section className="mm-panel mm-center" aria-label="Track library">
          <header className="mm-panel-head mm-center-head">
            <div className="mm-breadcrumb">
              <span>{selectedPlaylist === null ? "Library" : "Playlists"}</span>
              <span aria-hidden="true">/</span>
              <strong>{selectedPlaylist === null ? "All tracks" : detail?.name ?? selectedSummary?.name ?? "Playlist"}</strong>
            </div>
            {selectedPlaylist === null ? (
              <label className="mm-search">
                <IconSearch size={14} />
                <input placeholder="Filter loaded tracks…" value={query} onChange={(event) => setQuery(event.target.value)} />
              </label>
            ) : detail ? (
              <div className="mm-playlist-tools">
                <button className="btn sm primary" disabled={playlistTracks.length === 0} onClick={() => player.playQueue(playlistTracks, 0)}><IconPlay size={13} /> Play</button>
                <button className="btn sm" disabled={playlistTracks.length === 0} onClick={() => player.playQueue(playlistTracks, 0, { shuffle: true })}>Shuffle</button>
                {player.queue.length > 0 && <button className="btn sm" disabled={addToPlaylist.isPending} onClick={() => void addQueueToPlaylist()}>Add queue</button>}
                <button className="btn sm danger" onClick={() => setDeletePlaylist(detail.id)} aria-label="Delete playlist" title="Delete playlist"><IconTrash size={13} /></button>
              </div>
            ) : null}
          </header>

          <div className="mm-center-meta">
            {selectedPlaylist === null ? (
              <>
                <span><strong>{tracks.data?.total ?? 0}</strong> registered tracks</span>
                <span className="mm-meta-dot" aria-hidden="true">·</span>
                <span>{libraryRows.length} shown{query ? " by filter" : ""}</span>
                {(tracks.data?.total ?? 0) > 200 && <span className="mm-meta-note">200-track preview · selecting a track or Play all queues the full library</span>}
              </>
            ) : (
              <>
                <span><strong>{detail?.trackCount ?? selectedSummary?.trackCount ?? 0}</strong> tracks</span>
                <span className="mm-meta-dot" aria-hidden="true">·</span>
                <span>{formatClock((detail?.durationMs ?? selectedSummary?.durationMs ?? 0) / 1000)} total</span>
              </>
            )}
          </div>

          <div className="mm-table-scroll">
            {selectedPlaylist === null ? (
              tracks.isLoading ? <Loading /> : libraryRows.length === 0 ? (
                <Empty title={query ? "No matching tracks" : "No playable tracks"}>{query ? "Try a different filter." : "Import music from Music → Import."}</Empty>
              ) : (
                <table className="table mm-track-table">
                  <thead>
                    <tr>
                      <th className="right">#</th>
                      <th>Title</th>
                      <th>Artist</th>
                      <th>Album</th>
                      <th className="right">Time</th>
                      <th>Rating</th>
                      <th>Format</th>
                      <th aria-label="Actions" />
                    </tr>
                  </thead>
                  <tbody>
                    {libraryRows.map(({ track, item }, index) => {
                      const active = !!item && player.current?.fileId === item.fileId;
                      return (
                        <tr key={track.id} className={active ? "active-row mm-playing-row" : undefined} onDoubleClick={() => item && void playFromLibrary(track.id)}>
                          <td className="right num muted mm-index">{index + 1}</td>
                          <td>
                            <button
                              className="mm-track-title"
                              disabled={!item}
                              onClick={() => item && void playFromLibrary(track.id)}
                              title={item ? `Play ${track.title}` : "Track has no registered audio file"}
                            >
                              {track.title}
                            </button>
                          </td>
                          <td className="truncate">{track.artistName}</td>
                          <td className="truncate">{track.albumTitle}</td>
                          <td className="right num muted">{formatClock((track.durationMs ?? 0) / 1000)}</td>
                          <td className="mm-rating-cell">
                            <StarRating
                              value={track.rating ?? 0}
                              readOnly={!canManage}
                              size={14}
                              label={`Rating for ${track.title}`}
                              onChange={(rating) => rateTrack.mutate({ trackId: track.id, rating })}
                            />
                          </td>
                          <td className="small muted">{track.files[0]?.format?.toUpperCase()}{track.files[0]?.bitrate ? ` · ${track.files[0].bitrate}` : ""}</td>
                          <td>
                            <div className="mm-row-actions">
                              <button className="btn ghost icon sm" disabled={!item} onClick={() => item && void playFromLibrary(track.id)} title="Play" aria-label={`Play ${track.title}`}><IconPlay size={13} /></button>
                              <button className="btn ghost icon sm" disabled={!item} onClick={() => item && player.enqueue(item, true)} title="Play next" aria-label={`Play ${track.title} next`}><IconNext size={13} /></button>
                              {canManage && (
                                addTargetTrack === track.id ? (
                                  <select
                                    className="select"
                                    autoFocus
                                    defaultValue=""
                                    aria-label={`Add ${track.title} to playlist`}
                                    onChange={(event) => {
                                      const target = (playlists.data?.items ?? []).find((entry) => entry.id === event.target.value);
                                      if (target) addToPlaylist.mutate({ playlistId: target.id, trackId: track.id, revision: target.revision });
                                      setAddTargetTrack(null);
                                    }}
                                    onBlur={() => setAddTargetTrack(null)}
                                  >
                                    <option value="" disabled>Choose playlist…</option>
                                    {(playlists.data?.items ?? []).map((entry) => <option key={entry.id} value={entry.id}>{entry.name}</option>)}
                                  </select>
                                ) : (
                                  <button className="btn ghost icon sm" disabled={(playlists.data?.items ?? []).length === 0} onClick={() => setAddTargetTrack(track.id)} title="Add to playlist" aria-label={`Add ${track.title} to playlist`}><IconPlus size={13} /></button>
                                )
                              )}
                            </div>
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              )
            ) : playlist.isLoading ? (
              <Loading />
            ) : !detail ? (
              <Empty title="Playlist unavailable">Select another playlist.</Empty>
            ) : detail.tracks.length === 0 ? (
              <Empty title="This playlist is empty">Add tracks from the library or the playing list.</Empty>
            ) : (
              <table className="table mm-track-table mm-playlist-table">
                <thead>
                  <tr>
                    <th className="right">#</th>
                    <th>Title</th>
                    <th>Artist</th>
                    <th>Album</th>
                    <th className="right">Time</th>
                    <th>Rating</th>
                    <th aria-label="Actions" />
                  </tr>
                </thead>
                <tbody>
                  {detail.tracks.map((track, index) => {
                    const item = toPlayable(track);
                    const active = !!item && player.current?.fileId === item.fileId;
                    return (
                      <tr key={track.id} className={active ? "active-row mm-playing-row" : undefined} onDoubleClick={() => item && player.playQueue(playlistTracks, index)}>
                        <td className="right num muted mm-index">{index + 1}</td>
                        <td>
                          <button className="mm-track-title" disabled={!item} onClick={() => item && player.playQueue(playlistTracks, index)} title={item ? `Play ${track.title}` : "Track has no registered audio file"}>
                            {track.title}
                          </button>
                        </td>
                        <td className="truncate">{track.artistName}</td>
                        <td className="truncate">{track.albumTitle}</td>
                        <td className="right num muted">{formatClock((track.durationMs ?? 0) / 1000)}</td>
                        <td className="mm-rating-cell">
                          <StarRating
                            value={track.rating ?? 0}
                            readOnly={!canManage}
                            size={14}
                            label={`Rating for ${track.title}`}
                            onChange={(rating) => rateTrack.mutate({ trackId: track.id, rating })}
                          />
                        </td>
                        <td>
                          <div className="mm-row-actions">
                            <button className="btn ghost icon sm" disabled={index === 0} onClick={() => moveTrack(index, -1)} title="Move up" aria-label={`Move ${track.title} up`}><IconArrowUp size={13} /></button>
                            <button className="btn ghost icon sm" disabled={index === detail.tracks.length - 1} onClick={() => moveTrack(index, 1)} title="Move down" aria-label={`Move ${track.title} down`}><IconArrowDown size={13} /></button>
                            <button className="btn ghost icon sm" onClick={() => removeFromPlaylist.mutate({ playlistId: detail.id, trackId: track.id, revision: detail.revision })} title="Remove" aria-label={`Remove ${track.title}`}><IconX size={13} /></button>
                          </div>
                        </td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            )}
          </div>
        </section>

        <aside className="mm-panel mm-side" aria-label="Playing list">
          <header className="mm-panel-head">
            <span>Playing list</span>
            <span className="mm-head-count">{player.queue.length}</span>
          </header>
          <div className="mm-now-playing">
            <AlbumArt albumId={player.current?.albumId} title={player.current?.title ?? "No track selected"} token={player.streamToken} />
            {player.current ? (
              <div className="mm-now-copy">
                <strong title={player.current.title}>{player.current.title}</strong>
                <span title={player.current.artistName}>{player.current.artistName}</span>
                {player.current.albumTitle && <span title={player.current.albumTitle}>{player.current.albumTitle}</span>}
                <div className="mm-now-rating">
                  <StarRating
                    value={player.current.rating ?? 0}
                    readOnly={!canManage || !player.current.trackId}
                    size={20}
                    label={`Rating for ${player.current.title}`}
                    onChange={(rating) => {
                      if (player.current?.trackId) rateTrack.mutate({ trackId: player.current.trackId, rating });
                    }}
                  />
                </div>
                <Badge tone={player.playing ? "accent" : undefined}>{player.loading ? "Loading" : player.playing ? "Playing" : "Paused"}</Badge>
              </div>
            ) : (
              <div className="mm-now-copy mm-now-empty">
                <strong>Nothing playing</strong>
                <span>Choose a track from the library or a playlist.</span>
              </div>
            )}
          </div>
          {player.queue.length > 0 && (
            <div className="mm-side-subhead">
              <span>{player.queue.length.toLocaleString()} queued</span>
              <button className="linklike" onClick={() => player.clearQueue()}>Clear</button>
            </div>
          )}
          <div
            className="mm-queue-scroll"
            ref={queueScrollRef}
            onScroll={(event) => {
              const node = event.currentTarget;
              setQueueView({ scrollTop: node.scrollTop, height: node.clientHeight || 520 });
            }}
          >
            {player.queue.length === 0 ? (
              <div className="mm-queue-empty">The playing list is empty.</div>
            ) : (
              <div className="mm-queue-virtual" style={{ height: player.queue.length * QUEUE_ROW_HEIGHT }}>
                <div className="mm-queue-items" style={{ transform: `translateY(${queueStart * QUEUE_ROW_HEIGHT}px)` }}>
                  {queueRows.map((track, offset) => {
                    const index = queueStart + offset;
                    const active = index === player.index;
                    return (
                      <div key={`${track.fileId}-${index}`} className={`mm-queue-row ${active ? "active" : ""}`}>
                        <button className="mm-queue-pick" onClick={() => player.playQueue(player.queue, index)} title={`Play ${track.title}`}>
                          {active ? <IconDisc size={15} /> : <span className="num small">{index + 1}</span>}
                          <span className="mm-queue-copy">
                            <strong>{track.title}</strong>
                            <span>{track.artistName}{track.albumTitle ? ` · ${track.albumTitle}` : ""}</span>
                          </span>
                        </button>
                        <button className="btn ghost icon sm" onClick={() => player.removeAt(index)} title="Remove from playing list" aria-label={`Remove ${track.title}`}><IconX size={13} /></button>
                      </div>
                    );
                  })}
                </div>
              </div>
            )}
          </div>
        </aside>
      </div>

      {importOpen && <MediaMonkeyImport onClose={() => setImportOpen(false)} />}
      {deletePlaylist && (
        <ConfirmDialog
          title="Delete playlist?"
          message="Delete this playlist? Tracks and audio files are not deleted."
          confirmLabel="Delete"
          onCancel={() => setDeletePlaylist(null)}
          onConfirm={() => { const id = deletePlaylist; const rev = detail?.id === id ? detail.revision : playlists.data?.items.find((entry) => entry.id === id)?.revision ?? 1; setDeletePlaylist(null); removePlaylist.mutate({ id, revision: rev }); }}
        />
      )}
    </div>
  );
}
