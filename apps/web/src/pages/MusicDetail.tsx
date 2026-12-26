import { useState } from "react";
import { useDocumentTitle } from "../page-title.js";
import { api, useApi, useMutate } from "../api.js";
import { navigate } from "../App.js";
import { IconCloudDownload, IconPlay, IconPlus, IconRefresh, IconTrash } from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, PageHead, Panel, useToast } from "../components/ui.js";
import { useMusicPlayer, type PlayableTrack } from "../components/MusicPlayer.js";
import { MusicArtwork } from "../components/MusicArtwork.js";

interface AlbumSummary {
  id: string;
  title: string;
  year: number | null;
  status: string;
  primaryType: string;
  trackCount: number;
  fileCount: number;
  coverUrl: string;
  musicbrainzId: string;
}
interface ArtistDetail {
  id: string;
  name: string;
  overview: string;
  country: string;
  artistType: string;
  status: string;
  musicbrainzId: string;
  albums: AlbumSummary[];
}
interface AlbumTrack {
  id: string;
  title: string;
  disc: number;
  number: number;
  durationMs: number;
  fileId: string | null;
  musicbrainzId: string;
  recordingId: string;
  files: Array<{ fileId: string; path: string; format: string; bitrate: number; sizeBytes: number; variantRole: string }>;
}
interface ArtistTopTrack {
  position: number;
  title: string;
  artist: string;
  album: string;
  albumArtist: string;
  durationMs: number;
  coverUrl: string;
  searchQuery: string;
  inLibrary: boolean;
  fileId: string | null;
  trackId: string | null;
  albumId: string | null;
  provider: string;
}
interface AlbumDetail {
  album: {
    id: string;
    title: string;
    year: number | null;
    status: string;
    primaryType: string;
    secondaryTypes: string;
    musicbrainzId: string;
    artistId: string;
    artistName: string;
    coverUrl: string;
    monitored: boolean;
  };
  tracks: AlbumTrack[];
  files: Array<Record<string, unknown>>;
}

function formatDuration(ms: number): string {
  if (!ms) return "—";
  return `${Math.floor(ms / 60000)}:${String(Math.floor((ms % 60000) / 1000)).padStart(2, "0")}`;
}

export function MusicArtistPage({ id, canManage }: { id: string; canManage: boolean }) {
  const toast = useToast();
  const player = useMusicPlayer();
  const artist = useApi<{ artist: ArtistDetail }>(["music", "artist", id], `/music/artists/${id}`);
  useDocumentTitle(artist.data?.artist.name);
  const tracks = useApi<{ items: Array<{ id: string; title: string; albumId: string; albumTitle: string; fileId: string | null; durationMs: number; artistName: string }> }>(
    ["music", "artist-tracks", id],
    `/music/artists/${id}/tracks?limit=200`,
  );
  const topTracks = useApi<{ artistName: string; provider: string; tracks: ArtistTopTrack[]; message: string }>(
    ["music", "artist-top", id],
    `/music/artists/${id}/top-tracks?limit=50`,
  );
  const queueTop = useMutate(
    (items: ArtistTopTrack[]) => api("/music/acquisitions", {
      method: "POST",
      body: {
        sourceKind: "artist_top",
        title: `${artist.data?.artist.name ?? "Artist"} — popular tracks`,
        reviewed: true,
        tracks: items.map((track) => ({
          title: track.title,
          artist: track.artist || artist.data?.artist.name || "",
          album: track.album || "Singles",
          albumArtist: track.albumArtist || track.artist,
          durationMs: track.durationMs,
          coverUrl: track.coverUrl,
          searchQuery: track.searchQuery,
        })),
      },
    }),
    {
      invalidate: [["music", "acquisitions"]],
      onSuccess: (result) => {
        const count = (result as { job?: { trackCount?: number } }).job?.trackCount ?? 0;
        toast("ok", `Queued ${count} track${count === 1 ? "" : "s"} for download`);
      },
      onError: (e) => toast("error", e.message),
    },
  );
  const discography = useApi<{ albums: Array<{ musicbrainzId: string; title: string; year: number | null; primaryType: string }> }>(
    ["music", "discography", id],
    canManage ? `/music/artists/${id}/discography` : null,
  );
  const addAlbum = useMutate(
    (musicbrainzId: string) => api(`/music/artists/${id}/albums`, { method: "POST", body: { musicbrainzId } }),
    { invalidate: [["music"]], onSuccess: () => toast("ok", "Album and tracks loaded"), onError: (e) => toast("error", e.message) },
  );
  const remove = useMutate(() => api(`/music/artists/${id}`, { method: "DELETE" }), {
    invalidate: [["music"]],
    onSuccess: () => { toast("ok", "Artist removed"); navigate("/music"); },
    onError: (e) => toast("error", e.message),
  });
  const refreshMeta = useMutate(
    () => api<{ message?: string; updated?: boolean }>(`/music/artists/${id}/refresh`, { method: "POST", body: {} }),
    { invalidate: [["music"]], onSuccess: (result) => toast("ok", result.message ?? "Metadata refreshed"), onError: (e) => toast("error", e.message) },
  );
  const [confirmDelete, setConfirmDelete] = useState(false);

  const playable = (tracks.data?.items ?? [])
    .filter((track) => track.fileId)
    .map<PlayableTrack>((track) => ({
      fileId: track.fileId!,
      trackId: track.id,
      title: track.title,
      artistName: track.artistName,
      albumTitle: track.albumTitle,
      albumId: track.albumId,
      durationMs: track.durationMs,
    }));
  const topPlayable = (topTracks.data?.tracks ?? [])
    .filter((track) => track.fileId)
    .map<PlayableTrack>((track) => ({
      fileId: track.fileId!,
      trackId: track.trackId ?? undefined,
      title: track.title,
      artistName: track.artist,
      albumTitle: track.album,
      albumId: track.albumId ?? undefined,
      durationMs: track.durationMs,
    }));
  const missingTop = (topTracks.data?.tracks ?? []).filter((track) => !track.inLibrary);

  if (artist.isLoading) return <Loading />;
  if (artist.isError || !artist.data) return <Empty title="Artist not found"><button className="btn" onClick={() => navigate("/music")}>Back to music</button></Empty>;
  const info = artist.data.artist;
  const savedMbids = new Set(info.albums.map((album) => album.musicbrainzId));

  return (
    <>
      <PageHead
        title={info.name}
        sub={[info.artistType, info.country, `${info.albums.length} album${info.albums.length === 1 ? "" : "s"}`].filter(Boolean).join(" · ")}
        actions={
          <div className="row" style={{ gap: 8 }}>
            <button className="btn" onClick={() => navigate("/music")}>Back</button>
            {playable.length > 0 && <button className="btn primary" onClick={() => player.playQueue(playable, 0)}><IconPlay size={14} /> Play tracks</button>}
            {playable.length > 0 && <button className="btn" onClick={() => player.playQueue(playable, 0, { shuffle: true })}>Shuffle</button>}
            {canManage && (
              <>
                <button className="btn" onClick={() => { void artist.refetch(); void discography.refetch(); }}><IconRefresh size={14} /> Refresh</button>
                <button className="btn" disabled={refreshMeta.isPending} onClick={() => refreshMeta.mutate(undefined)} title="Refresh artist and catalog albums from MusicBrainz"><IconRefresh size={14} /> Update metadata</button>
                <button className="btn danger" onClick={() => setConfirmDelete(true)}><IconTrash size={14} /> Remove</button>
              </>
            )}
          </div>
        }
      />
      <div className="music-detail-layout">
        <Panel title="Albums in the catalog">
          {info.albums.length === 0 ? (
            <Empty title="No albums in the catalog">Load an album from the discography below.</Empty>
          ) : (
            <div className="music-grid">
              {info.albums.map((album) => (
                <div key={album.id} className="music-card" onClick={() => navigate(`/music/albums/${album.id}`)} role="button" tabIndex={0}>
                  <div className="music-cover">
                    <MusicArtwork path={`/api/v1/music/albums/${album.id}/cover`} />
                  </div>
                  <div className="music-card-title">{album.title}</div>
                  <div className="music-card-sub">{album.year ?? "Unknown year"}</div>
                  <Badge tone={album.fileCount > 0 ? "ok" : "warn"}>{album.fileCount > 0 ? `${album.fileCount}/${album.trackCount} files` : "Missing"}</Badge>
                </div>
              ))}
            </div>
          )}
        </Panel>
        <div className="col" style={{ gap: 16 }}>
          {canManage && (
            <Panel title="MusicBrainz discography">
              {discography.isLoading && <Loading rows={2} />}
              {discography.isError && <div className="small muted">Discography unavailable right now.</div>}
              <div style={{ maxHeight: 360, overflow: "auto" }}>
                {(discography.data?.albums ?? []).map((album) => (
                  <div key={album.musicbrainzId} className="list-row">
                    <div style={{ minWidth: 0, flex: 1 }}>
                      <div>{album.title}</div>
                      <div className="small muted">{[album.primaryType, album.year].filter(Boolean).join(" · ")}</div>
                    </div>
                    {savedMbids.has(album.musicbrainzId) ? (
                      <Badge tone="ok">In catalog</Badge>
                    ) : (
                      <button className="btn sm" disabled={addAlbum.isPending} onClick={() => addAlbum.mutate(album.musicbrainzId)}><IconPlus size={13} /> Add</button>
                    )}
                  </div>
                ))}
                {!discography.isLoading && (discography.data?.albums ?? []).length === 0 && <div className="empty small">No MusicBrainz albums listed.</div>}
              </div>
            </Panel>
          )}
          <Panel
            title="Popular tracks"
            actions={
              <div className="row" style={{ gap: 8, flexWrap: "wrap" }}>
                {topTracks.data?.provider && topTracks.data.provider !== "none" && <Badge tone="info">{topTracks.data.provider === "deezer" ? "Deezer" : "iTunes"} top 50</Badge>}
                {topPlayable.length > 0 && (
                  <button className="btn sm" onClick={() => player.playQueue(topPlayable, 0)}><IconPlay size={13} /> Play available</button>
                )}
                {canManage && missingTop.length > 0 && (
                  <button className="btn sm primary" disabled={queueTop.isPending} onClick={() => queueTop.mutate(missingTop)}>
                    <IconCloudDownload size={13} /> Download {missingTop.length} missing
                  </button>
                )}
              </div>
            }
          >
            {topTracks.isLoading ? <Loading rows={3} /> : (topTracks.data?.tracks ?? []).length === 0 ? (
              <div className="empty small">{topTracks.data?.message ?? "No popular tracks found for this artist."}</div>
            ) : (
              <div style={{ maxHeight: 420, overflow: "auto" }}>
                <table className="table">
                  <thead><tr><th>#</th><th>Title</th><th>Album</th><th>Length</th><th>Status</th><th></th></tr></thead>
                  <tbody>
                    {topTracks.data!.tracks.map((track) => {
                      const item = topPlayable.find((entry) => entry.fileId === track.fileId);
                      return (
                        <tr key={`${track.position}-${track.title}`}>
                          <td>{track.position}</td>
                          <td>{track.title}</td>
                          <td className="small muted">{track.album || "—"}</td>
                          <td>{formatDuration(track.durationMs)}</td>
                          <td>
                            {track.inLibrary ? <Badge tone="ok">In library</Badge> : <Badge tone="warn">Missing</Badge>}
                          </td>
                          <td>
                            {item ? (
                              <button className="btn ghost sm" title="Play" onClick={() => player.play(item, topPlayable)}><IconPlay size={13} /></button>
                            ) : canManage ? (
                              <button className="btn sm" disabled={queueTop.isPending} onClick={() => queueTop.mutate([track])}>Download</button>
                            ) : null}
                          </td>
                        </tr>
                      );
                    })}
                  </tbody>
                </table>
              </div>
            )}
          </Panel>

          <Panel title="Registered tracks">
            {playable.length === 0 ? (
              <div className="empty small">No imported files for this artist yet.</div>
            ) : (
              <table className="table">
                <thead><tr><th></th><th>Title</th><th>Album</th><th>Length</th></tr></thead>
                <tbody>
                  {tracks.data!.items.filter((track) => track.fileId).map((track) => {
                    const item = playable.find((entry) => entry.trackId === track.id)!;
                    return (
                      <tr key={track.id}>
                        <td style={{ width: 36 }}><button className="btn ghost sm" onClick={() => player.play(item, playable)}><IconPlay size={13} /></button></td>
                        <td>{track.title}</td>
                        <td><button className="linklike" onClick={() => navigate(`/music/albums/${track.albumId}`)}>{track.albumTitle}</button></td>
                        <td>{formatDuration(track.durationMs)}</td>
                      </tr>
                    );
                  })}
                </tbody>
              </table>
            )}
          </Panel>
        </div>
      </div>
      {confirmDelete && (
        <ConfirmDialog
          title="Remove artist?"
          message={`Remove ${info.name} and its catalog albums from Whydah? Audio files on disk are not deleted.`}
          confirmLabel="Remove"
          onCancel={() => setConfirmDelete(false)}
          onConfirm={() => { setConfirmDelete(false); remove.mutate(undefined); }}
        />
      )}
    </>
  );
}

export function MusicAlbumPage({ id, canManage }: { id: string; canManage: boolean }) {
  const toast = useToast();
  const player = useMusicPlayer();
  const album = useApi<AlbumDetail>(["music", "album", id], `/music/albums/${id}`);
  useDocumentTitle(album.data?.album.artistName ? `${album.data.album.title} — ${album.data.album.artistName}` : album.data?.album.title);
  const acquire = useMutate(
    () => api(`/music/albums/${id}/acquire`, { method: "POST", body: { reviewed: true } }),
    { invalidate: [["music", "acquisitions"]], onSuccess: () => toast("ok", "Album download queued"), onError: (e) => toast("error", e.message) },
  );
  const refreshMeta = useMutate(
    () => api<{ message?: string }>(`/music/albums/${id}/refresh`, { method: "POST", body: {} }),
    { invalidate: [["music"]], onSuccess: (result) => toast("ok", result.message ?? "Metadata refreshed"), onError: (e) => toast("error", e.message) },
  );
  const remove = useMutate(() => api(`/music/albums/${id}`, { method: "DELETE" }), {
    invalidate: [["music"]],
    onSuccess: (result) => {
      toast("ok", "Album removed");
      const artistId = (result as { artistId?: string } | null)?.artistId;
      navigate(artistId ? `/music/artists/${artistId}` : "/music");
    },
    onError: (e) => toast("error", e.message),
  });
  const [confirmDelete, setConfirmDelete] = useState(false);
  if (album.isLoading) return <Loading />;
  if (album.isError || !album.data) return <Empty title="Album not found"><button className="btn" onClick={() => navigate("/music")}>Back to music</button></Empty>;
  const { album: info, tracks } = album.data;
  const playable = tracks
    .filter((track) => track.fileId)
    .map<PlayableTrack>((track) => ({
      fileId: track.fileId!,
      trackId: track.id,
      title: track.title,
      artistName: info.artistName,
      albumTitle: info.title,
      albumId: info.id,
      durationMs: track.durationMs,
      format: track.files.find((file) => file.fileId === track.fileId)?.format,
      bitrate: track.files.find((file) => file.fileId === track.fileId)?.bitrate,
    }));

  return (
    <>
      <PageHead
        title={info.title}
        sub={[info.artistName, info.year, info.primaryType].filter(Boolean).join(" · ")}
        actions={
          <div className="row" style={{ gap: 8 }}>
            <button className="btn" onClick={() => navigate(`/music/artists/${info.artistId}`)}>Artist</button>
            {playable.length > 0 && <button className="btn primary" onClick={() => player.playQueue(playable, 0)}><IconPlay size={14} /> Play album</button>}
            {playable.length > 0 && <button className="btn" onClick={() => player.playQueue(playable, 0, { shuffle: true })}>Shuffle</button>}
            {canManage && tracks.length > playable.length && (
              <button className="btn primary" disabled={acquire.isPending} onClick={() => acquire.mutate(undefined)}>
                <IconCloudDownload size={14} /> Download missing
              </button>
            )}
            {canManage && <button className="btn" disabled={refreshMeta.isPending} onClick={() => refreshMeta.mutate(undefined)} title="Refresh album metadata and tracks from MusicBrainz"><IconRefresh size={14} /> Update metadata</button>}
            {canManage && <button className="btn danger" onClick={() => setConfirmDelete(true)}><IconTrash size={14} /> Remove</button>}
          </div>
        }
      />
      <Panel>
        <div className="row" style={{ gap: 16, alignItems: "flex-start", marginBottom: 12 }}>
          <div className="music-cover large">
            <span className="music-cover-letter" aria-hidden="true">{info.title.charAt(0).toUpperCase()}</span>
            <MusicArtwork path={`/api/v1/music/albums/${info.id}/cover`} loading="eager" />
          </div>
          <div className="col" style={{ gap: 6 }}>
            <div className="row" style={{ gap: 8 }}>
              <Badge tone={info.status === "available" ? "ok" : "warn"}>{info.status === "available" ? "Available" : "Missing"}</Badge>
              <Badge tone={info.monitored ? "info" : undefined}>{info.monitored ? "Monitored" : "Unmonitored"}</Badge>
              {info.secondaryTypes && <Badge>{info.secondaryTypes}</Badge>}
            </div>
            <div className="small muted">MusicBrainz: {info.musicbrainzId.startsWith("local-") ? "Local tag-derived identity" : info.musicbrainzId}</div>
          </div>
        </div>
        <table className="table">
          <thead><tr><th></th><th>#</th><th>Title</th><th>Length</th><th>Format</th><th>Bitrate</th><th>Files</th></tr></thead>
          <tbody>
            {tracks.map((track) => {
              const primary = track.files.find((file) => file.variantRole === "primary") ?? track.files[0];
              const item = playable.find((entry) => entry.trackId === track.id);
              return (
                <tr key={track.id}>
                  <td style={{ width: 36 }}>{item ? <button className="btn ghost sm" onClick={() => player.play(item, playable)}><IconPlay size={13} /></button> : <span className="small dim">—</span>}</td>
                  <td>{track.disc > 1 ? `${track.disc}-` : ""}{String(track.number).padStart(2, "0")}</td>
                  <td>{track.title}</td>
                  <td>{formatDuration(track.durationMs)}</td>
                  <td>{primary ? primary.format.toUpperCase() : <Badge tone="warn">Missing</Badge>}</td>
                  <td>{primary?.bitrate ? `${primary.bitrate} kbps` : "—"}</td>
                  <td>{track.files.length}</td>
                </tr>
              );
            })}
          </tbody>
        </table>
      </Panel>
      {confirmDelete && (
        <ConfirmDialog
          title="Remove album?"
          message={`Remove ${info.title} and its tracks from the catalog? Audio files on disk are not deleted.`}
          confirmLabel="Remove"
          onCancel={() => setConfirmDelete(false)}
          onConfirm={() => { setConfirmDelete(false); remove.mutate(undefined); }}
        />
      )}
    </>
  );
}
