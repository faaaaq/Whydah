import { useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { IconNext, IconPlay, IconPlus, IconTrash, IconX } from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, PageHead, Panel, useToast } from "../components/ui.js";
import { useMusicPlayer, type PlayableTrack } from "../components/MusicPlayer.js";

interface TrackRow {
  id: string;
  title: string;
  albumTitle: string;
  artistName: string;
  durationMs: number;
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
  fileId: string | null;
}
interface PlaylistDetail extends PlaylistSummary {
  tracks: PlaylistTrack[];
}

function toPlayable(track: { id: string; title: string; albumTitle?: string; artistName: string; durationMs?: number; fileId: string | null; albumId?: string }): PlayableTrack | null {
  if (!track.fileId) return null;
  return {
    fileId: track.fileId,
    trackId: track.id,
    title: track.title,
    artistName: track.artistName,
    albumTitle: track.albumTitle ?? "",
    albumId: track.albumId,
    durationMs: track.durationMs,
  };
}

export function MusicPlayerPage({ canManage }: { canManage: boolean }) {
  const toast = useToast();
  const player = useMusicPlayer();
  const [selectedPlaylist, setSelectedPlaylist] = useState<string | null>(null);
  const [startingAll, setStartingAll] = useState<"play" | "shuffle" | null>(null);
  const [newPlaylistName, setNewPlaylistName] = useState("");
  const [deletePlaylist, setDeletePlaylist] = useState<string | null>(null);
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

  const playable: PlayableTrack[] = (tracks.data?.items ?? [])
    .map((track) => toPlayable({ ...track, albumId: undefined }))
    .filter((track): track is PlayableTrack => !!track);
  const playlistTracks: PlayableTrack[] = (playlist.data?.playlist.tracks ?? [])
    .map((track) => toPlayable(track))
    .filter((track): track is PlayableTrack => !!track);
  const detail = playlist.data?.playlist;

  /** Loads the complete playable library and starts it (all or shuffled). */
  const startAll = async (shuffle: boolean) => {
    if (startingAll) return;
    setStartingAll(shuffle ? "shuffle" : "play");
    try {
      const data = await api<{ items: PlayerTrackDto[]; total: number }>("/music/player/tracks");
      const list: PlayableTrack[] = data.items.map((track) => ({
        fileId: track.fileId,
        trackId: track.id,
        title: track.title,
        artistName: track.artistName,
        albumTitle: track.albumTitle,
        albumId: track.albumId,
        durationMs: track.durationMs,
        format: track.format,
        bitrate: track.bitrate,
      }));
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

  return (
    <>
      <PageHead
        title="Player"
        sub="Play registered tracks, build playlists and manage the queue"
        actions={
          <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
            <button className="btn primary" disabled={(tracks.data?.total ?? 0) === 0 || startingAll !== null} onClick={() => void startAll(false)}>
              <IconPlay size={14} /> {startingAll === "play" ? "Loading…" : "Play all"}
            </button>
            <button className="btn" disabled={(tracks.data?.total ?? 0) === 0 || startingAll !== null} onClick={() => void startAll(true)}>
              {startingAll === "shuffle" ? "Loading…" : "Shuffle all"}
            </button>
            {canManage && player.queue.length > 0 && (
              <button
                className="btn"
                disabled={createPlaylist.isPending}
                onClick={() => createPlaylist.mutate(`Queue ${new Date().toLocaleString()}`)}
                title="Create a playlist, then add queue tracks from the playlist panel"
              >
                New playlist
              </button>
            )}
          </div>
        }
      />
      <div className="music-player-layout">
        <div className="col" style={{ gap: 16 }}>
          <Panel
            title={`Library tracks (${tracks.data?.total ?? 0})`}
            actions={(tracks.data?.total ?? 0) > 200 ? <span className="small muted">Previewing 200 — Play all / Shuffle all use the full library</span> : undefined}
          >
            {tracks.isLoading ? <Loading /> : playable.length === 0 ? (
              <Empty title="No playable tracks">Import music from Music → Import.</Empty>
            ) : (
              <div style={{ maxHeight: 460, overflow: "auto" }}>
                <table className="table">
                  <thead><tr><th></th><th>Title</th><th>Artist</th><th>Album</th><th>Format</th>{canManage && <th>Playlist</th>}</tr></thead>
                  <tbody>
                    {tracks.data!.items.map((track) => {
                      const item = toPlayable({ ...track, albumId: undefined });
                      return (
                        <tr key={track.id} className={player.current?.fileId === item?.fileId ? "active-row" : undefined}>
                          <td style={{ width: 76 }}>
                            {item && (
                              <>
                                <button className="btn ghost sm" onClick={() => player.play(item, playable)} title="Play"><IconPlay size={13} /></button>
                                <button className="btn ghost sm" onClick={() => player.enqueue(item, true)} title="Play next" aria-label="Play next"><IconNext size={14} /></button>
                              </>
                            )}
                          </td>
                          <td>{track.title}</td>
                          <td>{track.artistName}</td>
                          <td>{track.albumTitle}</td>
                          <td className="small muted">{track.files[0]?.format?.toUpperCase()}{track.files[0]?.bitrate ? ` · ${track.files[0].bitrate} kbps` : ""}</td>
                          {canManage && (
                            <td>
                              {addTargetTrack === track.id ? (
                                <select
                                  className="select"
                                  autoFocus
                                  defaultValue=""
                                  onChange={(e) => {
                                    const target = (playlists.data?.items ?? []).find((entry) => entry.id === e.target.value);
                                    if (target) addToPlaylist.mutate({ playlistId: target.id, trackId: track.id, revision: target.revision });
                                    setAddTargetTrack(null);
                                  }}
                                  onBlur={() => setAddTargetTrack(null)}
                                  style={{ width: 140 }}
                                >
                                  <option value="" disabled>Choose playlist…</option>
                                  {(playlists.data?.items ?? []).map((entry) => <option key={entry.id} value={entry.id}>{entry.name}</option>)}
                                </select>
                              ) : (
                                <button className="btn ghost sm" disabled={(playlists.data?.items ?? []).length === 0} onClick={() => setAddTargetTrack(track.id)} title="Add to playlist"><IconPlus size={13} /></button>
                              )}
                            </td>
                          )}
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </Panel>

          {canManage && (
            <Panel title="Playlists" actions={
              <div className="row" style={{ gap: 6 }}>
                <input className="input" placeholder="New playlist name" value={newPlaylistName} onChange={(e) => setNewPlaylistName(e.target.value)} style={{ width: 170 }} />
                <button className="btn sm" disabled={!newPlaylistName.trim() || createPlaylist.isPending} onClick={() => createPlaylist.mutate(newPlaylistName.trim())}>Create</button>
              </div>
            }>
              <div style={{ display: "grid", gridTemplateColumns: "minmax(180px, 0.5fr) minmax(0, 1.5fr)", gap: 12, alignItems: "start" }}>
                <div className="list">
                  {(playlists.data?.items ?? []).map((entry) => (
                    <button
                      key={entry.id}
                      className={`list-row ${selectedPlaylist === entry.id ? "active" : ""}`}
                      style={{ textAlign: "left", border: "none", background: selectedPlaylist === entry.id ? "var(--surface-hover)" : undefined, cursor: "pointer" }}
                      onClick={() => setSelectedPlaylist(entry.id)}
                    >
                      <div style={{ flex: 1, minWidth: 0 }}>
                        <div>{entry.name}</div>
                        <div className="small muted">{entry.trackCount} track{entry.trackCount === 1 ? "" : "s"}</div>
                      </div>
                    </button>
                  ))}
                  {!playlists.isLoading && (playlists.data?.items ?? []).length === 0 && <div className="empty small">No playlists yet.</div>}
                </div>
                <div>
                  {detail ? (
                    <>
                      <div className="row" style={{ justifyContent: "space-between", marginBottom: 8, gap: 8, flexWrap: "wrap" }}>
                        <strong>{detail.name}</strong>
                        <div className="row" style={{ gap: 6 }}>
                          <button className="btn sm primary" disabled={playlistTracks.length === 0} onClick={() => player.playQueue(playlistTracks, 0)}><IconPlay size={13} /> Play</button>
                          <button className="btn sm" disabled={playlistTracks.length === 0} onClick={() => player.playQueue(playlistTracks, 0, { shuffle: true })}>Shuffle</button>
                          {player.queue.length > 0 && (
                            <button
                              className="btn sm"
                              disabled={addToPlaylist.isPending}
                              onClick={async () => {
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
                              }}
                            >
                              Add queue
                            </button>
                          )}
                          <button className="btn sm danger" onClick={() => setDeletePlaylist(detail.id)}><IconTrash size={13} /></button>
                        </div>
                      </div>
                      <table className="table">
                        <thead><tr><th>#</th><th>Title</th><th>Artist</th><th></th></tr></thead>
                        <tbody>
                          {detail.tracks.map((track, index) => (
                            <tr key={track.id} className={player.current?.fileId === track.fileId ? "active-row" : undefined}>
                              <td>{index + 1}</td>
                              <td>{track.title}</td>
                              <td>{track.artistName}</td>
                              <td>
                                <div className="row" style={{ gap: 2 }}>
                                  <button className="btn ghost sm" title="Move up" onClick={() => moveTrack(index, -1)}>↑</button>
                                  <button className="btn ghost sm" title="Move down" onClick={() => moveTrack(index, 1)}>↓</button>
                                  <button className="btn ghost sm" title="Remove" onClick={() => removeFromPlaylist.mutate({ playlistId: detail.id, trackId: track.id, revision: detail.revision })}><IconX size={13} /></button>
                                </div>
                              </td>
                            </tr>
                          ))}
                        </tbody>
                      </table>
                      {detail.tracks.length === 0 && <div className="empty small">This playlist is empty.</div>}
                    </>
                  ) : <div className="empty small">Select a playlist to view its tracks.</div>}
                </div>
              </div>
            </Panel>
          )}
        </div>

        <Panel title={`Queue (${player.queue.length})`} actions={player.queue.length > 0 ? <button className="btn sm" onClick={() => player.clearQueue()}>Clear</button> : undefined}>
          {player.queue.length === 0 ? <div className="empty small">Queue is empty.</div> : (() => {
            const QUEUE_WINDOW = 100;
            const total = player.queue.length;
            const start = total <= QUEUE_WINDOW
              ? 0
              : Math.max(0, Math.min(player.index - 25, total - QUEUE_WINDOW));
            const rows = player.queue.slice(start, start + QUEUE_WINDOW);
            return (
              <>
                {total > QUEUE_WINDOW && (
                  <div className="small muted" style={{ marginBottom: 6 }}>
                    Showing {start + 1}–{start + rows.length} of {total} · full queue plays in order
                  </div>
                )}
                <div className="list" style={{ maxHeight: 640, overflow: "auto" }}>
                  {rows.map((track, offset) => {
                    const index = start + offset;
                    return (
                      <div key={`${track.fileId}-${index}`} className={`list-row ${index === player.index ? "active" : ""}`} style={{ background: index === player.index ? "var(--surface-hover)" : undefined }}>
                        <div style={{ flex: 1, minWidth: 0 }}>
                          <div>{track.title}</div>
                          <div className="small muted">{track.artistName}{track.albumTitle ? ` · ${track.albumTitle}` : ""}</div>
                        </div>
                        {index === player.index && <Badge tone="accent">Playing</Badge>}
                        <button className="btn ghost sm" onClick={() => player.removeAt(index)} title="Remove"><IconX size={13} /></button>
                      </div>
                    );
                  })}
                </div>
              </>
            );
          })()}
        </Panel>
      </div>
      {deletePlaylist && (
        <ConfirmDialog
          title="Delete playlist?"
          message="Delete this playlist? Tracks and audio files are not deleted."
          confirmLabel="Delete"
          onCancel={() => setDeletePlaylist(null)}
          onConfirm={() => { const id = deletePlaylist; const rev = detail?.id === id ? detail.revision : playlists.data?.items.find((entry) => entry.id === id)?.revision ?? 1; setDeletePlaylist(null); removePlaylist.mutate({ id, revision: rev }); }}
        />
      )}
    </>
  );
}
