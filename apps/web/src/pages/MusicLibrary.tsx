import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import { useInfiniteQuery } from "@tanstack/react-query";
import { api, useApi, useMutate } from "../api.js";
import { navigate } from "../App.js";
import { IconPlay, IconPlus, IconRefresh, IconSearch, IconTrash } from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, Modal, PageHead, Panel, Tabs, Toolbar, useDebounced, useToast } from "../components/ui.js";
import { useMusicPlayer, type PlayableTrack } from "../components/MusicPlayer.js";

interface ArtistRow {
  id: string;
  name: string;
  sortName: string;
  status: string;
  albumCount: number;
  trackCount: number;
  musicbrainzId: string;
}
interface AlbumRow {
  id: string;
  title: string;
  artistName: string;
  artistId: string;
  year: number | null;
  status: string;
  trackCount: number;
  fileCount: number;
  primaryType: string;
}
interface TrackRow {
  id: string;
  title: string;
  albumId: string;
  albumTitle: string;
  artistId: string;
  artistName: string;
  disc: number;
  number: number;
  durationMs: number;
  fileId: string | null;
  files: Array<{ fileId: string; format: string; bitrate: number; variantRole: string }>;
}
interface MbArtist {
  id: string;
  name: string;
  disambiguation: string;
  country: string;
  type: string;
}
interface LetterCount {
  letter: string;
  count: number;
}
interface ListPage<T> {
  items: T[];
  total: number;
  letters: LetterCount[];
}

type View = "artists" | "albums" | "tracks";
const ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZ#".split("");
const PAGE_SIZE: Record<View, number> = { artists: 60, albums: 48, tracks: 100 };

function letterFor(value: string | null | undefined): string {
  const first = String(value ?? "").trim().charAt(0).toUpperCase();
  return /^[A-Z]$/.test(first) ? first : "#";
}

function sectionId(letter: string): string {
  return `music-letter-${letter === "#" ? "hash" : letter}`;
}

function durationLabel(ms: number): string {
  if (!ms) return "—";
  return `${Math.floor(ms / 60000)}:${String(Math.floor((ms % 60000) / 1000)).padStart(2, "0")}`;
}

function useMusicInfinite<T>(view: View, query: string, enabled: boolean) {
  return useInfiniteQuery({
    queryKey: ["music", view, query],
    queryFn: ({ pageParam }) =>
      api<ListPage<T>>(`/music/${view}?query=${encodeURIComponent(query)}&page=${pageParam}&limit=${PAGE_SIZE[view]}${view === "tracks" ? "&sort=title" : ""}`),
    initialPageParam: 1,
    getNextPageParam: (lastPage, pages) => {
      const loaded = pages.reduce((sum, page) => sum + page.items.length, 0);
      return loaded < lastPage.total ? pages.length + 1 : undefined;
    },
    enabled,
  });
}

type InfiniteResult = ReturnType<typeof useMusicInfinite<unknown>>;

export function MusicLibraryPage({ canManage }: { canManage: boolean }) {
  const [view, setView] = useState<View>("artists");
  const [query, setQuery] = useState("");
  const debounced = useDebounced(query, 350);
  const [addOpen, setAddOpen] = useState(false);
  const [deleteTarget, setDeleteTarget] = useState<{ kind: "album" | "artist"; id: string; label: string } | null>(null);
  const [jumping, setJumping] = useState<string | null>(null);
  const sentinelRef = useRef<HTMLDivElement | null>(null);
  const toast = useToast();
  const player = useMusicPlayer();

  const artists = useMusicInfinite<ArtistRow>("artists", debounced, view === "artists");
  const albums = useMusicInfinite<AlbumRow>("albums", debounced, view === "albums");
  const tracks = useMusicInfinite<TrackRow>("tracks", debounced, view === "tracks");
  const active: InfiniteResult = view === "artists" ? artists : view === "albums" ? albums : tracks;
  const activeRef = useRef<InfiniteResult>(active);
  activeRef.current = active;

  const artistItems = useMemo(() => (artists.data?.pages ?? []).flatMap((page) => page.items), [artists.data]);
  const albumItems = useMemo(() => (albums.data?.pages ?? []).flatMap((page) => page.items), [albums.data]);
  const trackItems = useMemo(() => (tracks.data?.pages ?? []).flatMap((page) => page.items), [tracks.data]);
  const total = active.data?.pages[0]?.total ?? 0;
  const letters = active.data?.pages[0]?.letters ?? [];
  const loadedCount = view === "artists" ? artistItems.length : view === "albums" ? albumItems.length : trackItems.length;

  const groups = useMemo(() => {
    const map = new Map<string, Array<ArtistRow | AlbumRow | TrackRow>>();
    const source: Array<{ letter: string; item: ArtistRow | AlbumRow | TrackRow }> =
      view === "artists"
        ? artistItems.map((item) => ({ letter: letterFor(item.sortName || item.name), item }))
        : view === "albums"
          ? albumItems.map((item) => ({ letter: letterFor(item.title), item }))
          : trackItems.map((item) => ({ letter: letterFor(item.title), item }));
    for (const { letter, item } of source) {
      const bucket = map.get(letter);
      if (bucket) bucket.push(item);
      else map.set(letter, [item]);
    }
    return [...map.entries()].map(([letter, items]) => ({ letter, items }));
  }, [view, artistItems, albumItems, trackItems]);
  const present = useMemo(() => new Set(groups.map((group) => group.letter)), [groups]);
  const letterCounts = useMemo(() => new Map(letters.map((entry) => [entry.letter, entry.count])), [letters]);

  const playableTracks = useMemo<PlayableTrack[]>(() => {
    return trackItems
      .filter((track) => track.fileId)
      .map((track) => ({
        fileId: track.fileId!,
        trackId: track.id,
        title: track.title,
        artistName: track.artistName,
        albumTitle: track.albumTitle,
        albumId: track.albumId,
        durationMs: track.durationMs,
        format: track.files.find((file) => file.fileId === track.fileId)?.format,
        bitrate: track.files.find((file) => file.fileId === track.fileId)?.bitrate,
      }));
  }, [trackItems]);

  const removeAlbum = useMutate(
    (id: string) => api(`/music/albums/${id}`, { method: "DELETE" }),
    { invalidate: [["music"]], onSuccess: () => toast("ok", "Album removed from the catalog"), onError: (e) => toast("error", e.message) },
  );
  const removeArtist = useMutate(
    (id: string) => api(`/music/artists/${id}`, { method: "DELETE" }),
    { invalidate: [["music"]], onSuccess: () => toast("ok", "Artist removed from the catalog"), onError: (e) => toast("error", e.message) },
  );

  // Infinite scroll: load the next page as the sentinel approaches the viewport.
  useEffect(() => {
    const node = sentinelRef.current;
    if (!node) return;
    const observer = new IntersectionObserver(
      (entries) => {
        if (!entries.some((entry) => entry.isIntersecting)) return;
        const current = activeRef.current;
        if (current.hasNextPage && !current.isFetchingNextPage) void current.fetchNextPage();
      },
      { rootMargin: "500px 0px" },
    );
    observer.observe(node);
    return () => observer.disconnect();
  }, [view, debounced, active.hasNextPage, active.isFetchingNextPage]);

  useEffect(() => {
    const container = document.querySelector(".main");
    container?.scrollTo({ top: 0 });
  }, [view, debounced]);

  const scrollToLetter = (letter: string) => {
    document.getElementById(sectionId(letter))?.scrollIntoView({ behavior: "smooth", block: "start" });
  };

  /** Jumps to a letter, loading pages until its section exists. */
  const jumpToLetter = async (letter: string) => {
    if (!present.has(letter)) {
      setJumping(letter);
      try {
        for (let attempt = 0; attempt < 120; attempt++) {
          const current = activeRef.current;
          if (!current.hasNextPage) break;
          await current.fetchNextPage();
          await new Promise((resolve) => setTimeout(resolve, 50));
          if (document.getElementById(sectionId(letter))) break;
        }
      } finally {
        setJumping(null);
      }
    }
    requestAnimationFrame(() => scrollToLetter(letter));
  };

  const pageSub = active.isLoading
    ? "Loading…"
    : `${total} in library${loadedCount < total ? ` · ${loadedCount} loaded` : ""}`;

  return (
    <>
      <PageHead
        eyebrow="Music catalog"
        title="Music"
        sub={pageSub}
        actions={canManage ? <button className="btn primary" onClick={() => setAddOpen(true)}><IconPlus size={14} /> Add artist</button> : undefined}
      />
      <Toolbar>
        <label className="catalog-search">
          <IconSearch size={16} />
          <input
            className="input"
            placeholder="Find artists, albums or tracks…"
            value={query}
            onChange={(event) => setQuery(event.target.value)}
          />
        </label>
        <button className="btn" onClick={() => { void artists.refetch(); void albums.refetch(); void tracks.refetch(); }}>
          <IconRefresh size={14} /> Refresh catalog
        </button>
      </Toolbar>
      <div className="library-with-index">
        <div className="library-main">
          <Panel>
            <div className="row" style={{ justifyContent: "space-between", alignItems: "center", marginBottom: 12 }}>
              <Tabs
                tabs={[
                  { id: "artists", label: `Artists${artists.data ? ` (${artists.data.pages[0]?.total ?? 0})` : ""}` },
                  { id: "albums", label: `Albums${albums.data ? ` (${albums.data.pages[0]?.total ?? 0})` : ""}` },
                  { id: "tracks", label: `Tracks${tracks.data ? ` (${tracks.data.pages[0]?.total ?? 0})` : ""}` },
                ]}
                value={view}
                onChange={setView}
              />
            </div>

            {active.isLoading ? (
              <Loading />
            ) : active.isError ? (
              <Empty title="Could not load music">{(active.error as Error)?.message ?? "Try again."}</Empty>
            ) : loadedCount === 0 ? (
              view === "artists" ? (
                <Empty
                  title={debounced ? "No matching artists" : "No artists yet"}
                  action={canManage && !debounced ? <button className="btn primary" onClick={() => setAddOpen(true)}><IconPlus size={14} /> Add artist</button> : undefined}
                >
                  {debounced ? "Adjust the filter." : "Add an artist from MusicBrainz or scan your music folders."}
                </Empty>
              ) : view === "albums" ? (
                <Empty title={debounced ? "No matching albums" : "No albums yet"}>
                  {debounced ? "Adjust the filter." : "Add an artist or import your library to build the catalog."}
                </Empty>
              ) : (
                <Empty title={debounced ? "No matching tracks" : "No tracks yet"}>
                  {debounced ? "Adjust the filter." : "Import your library or load an album from MusicBrainz."}
                </Empty>
              )
            ) : view === "artists" ? (
              <>
                {groups.map((group) => (
                  <section key={group.letter} id={sectionId(group.letter)} className="letter-section">
                    <div className="letter-heading">{group.letter}</div>
                    <div className="music-grid">
                      {(group.items as ArtistRow[]).map((artist) => (
                        <div
                          key={artist.id}
                          className="music-card"
                          onClick={() => navigate(`/music/artists/${artist.id}`)}
                          role="button"
                          tabIndex={0}
                          onKeyDown={(e) => e.key === "Enter" && navigate(`/music/artists/${artist.id}`)}
                        >
                          <div className="music-cover round">
                            <span className="music-cover-letter" aria-hidden="true">{artist.name.charAt(0).toUpperCase()}</span>
                            <img src={`/api/v1/music/artists/${artist.id}/image`} alt="" loading="lazy" onError={(e) => { (e.currentTarget as HTMLImageElement).style.display = "none"; }} />
                          </div>
                          <div className="music-card-title">{artist.name}</div>
                          <div className="music-card-sub">{artist.albumCount} album{artist.albumCount === 1 ? "" : "s"} · {artist.trackCount} track{artist.trackCount === 1 ? "" : "s"}</div>
                          {canManage && (
                            <button className="btn ghost sm" title="Remove artist" onClick={(e) => { e.stopPropagation(); setDeleteTarget({ kind: "artist", id: artist.id, label: artist.name }); }}>
                              <IconTrash size={14} />
                            </button>
                          )}
                        </div>
                      ))}
                    </div>
                  </section>
                ))}
              </>
            ) : view === "albums" ? (
              <>
                {groups.map((group) => (
                  <section key={group.letter} id={sectionId(group.letter)} className="letter-section">
                    <div className="letter-heading">{group.letter}</div>
                    <div className="music-grid">
                      {(group.items as AlbumRow[]).map((album) => (
                        <div
                          key={album.id}
                          className="music-card"
                          onClick={() => navigate(`/music/albums/${album.id}`)}
                          role="button"
                          tabIndex={0}
                          onKeyDown={(e) => e.key === "Enter" && navigate(`/music/albums/${album.id}`)}
                        >
                          <div className="music-cover">
                            <span className="music-cover-letter" aria-hidden="true">{album.title.charAt(0).toUpperCase()}</span>
                            <img src={`/api/v1/music/albums/${album.id}/cover`} alt="" loading="lazy" onError={(e) => { (e.currentTarget as HTMLImageElement).style.display = "none"; }} />
                          </div>
                          <div className="music-card-title">{album.title}</div>
                          <div className="music-card-sub">{album.artistName}{album.year ? ` · ${album.year}` : ""}</div>
                          <div className="row" style={{ gap: 6, marginTop: 4 }}>
                            <Badge tone={album.fileCount > 0 ? "ok" : "warn"}>{album.fileCount > 0 ? `${album.fileCount}/${album.trackCount}` : "Missing"}</Badge>
                            {canManage && (
                              <button className="btn ghost sm" title="Remove from catalog" onClick={(e) => { e.stopPropagation(); setDeleteTarget({ kind: "album", id: album.id, label: `${album.artistName} — ${album.title}` }); }}>
                                <IconTrash size={14} />
                              </button>
                            )}
                          </div>
                        </div>
                      ))}
                    </div>
                  </section>
                ))}
              </>
            ) : (
              <>
                {playableTracks.length > 0 && (
                  <div className="row" style={{ gap: 8, marginBottom: 10 }}>
                    <button className="btn primary sm" onClick={() => player.playQueue(playableTracks, 0)}><IconPlay size={14} /> Play loaded</button>
                    <button className="btn sm" onClick={() => player.playQueue(playableTracks, 0, { shuffle: true })}>Shuffle loaded</button>
                  </div>
                )}
                <table className="table">
                  <thead>
                    <tr><th></th><th>Title</th><th>Artist</th><th>Album</th><th>Track</th><th>Length</th><th>File</th></tr>
                  </thead>
                  <tbody>
                    {groups.map((group) => (
                      <Fragment key={group.letter}>
                        <tr id={sectionId(group.letter)} className="letter-row" style={{ scrollMarginTop: 90 }}>
                          <td colSpan={7}>{group.letter}</td>
                        </tr>
                        {(group.items as TrackRow[]).map((track) => {
                          const playable = playableTracks.find((item) => item.trackId === track.id);
                          const primary = track.files.find((file) => file.variantRole === "primary") ?? track.files[0];
                          return (
                            <tr key={track.id}>
                              <td style={{ width: 36 }}>
                                {playable ? (
                                  <button className="btn ghost sm" title="Play" onClick={() => player.play(playable, playableTracks)}><IconPlay size={13} /></button>
                                ) : <span className="small dim">—</span>}
                              </td>
                              <td>{track.title}</td>
                              <td><button className="linklike" onClick={() => navigate(`/music/artists/${track.artistId}`)}>{track.artistName}</button></td>
                              <td><button className="linklike" onClick={() => navigate(`/music/albums/${track.albumId}`)}>{track.albumTitle}</button></td>
                              <td>{track.disc > 1 ? `${track.disc}-` : ""}{String(track.number).padStart(2, "0")}</td>
                              <td>{durationLabel(track.durationMs)}</td>
                              <td>{primary ? <span className="small muted">{primary.format.toUpperCase()}{primary.bitrate ? ` · ${primary.bitrate} kbps` : ""}</span> : <Badge tone="warn">Missing</Badge>}</td>
                            </tr>
                          );
                        })}
                      </Fragment>
                    ))}
                  </tbody>
                </table>
              </>
            )}

            <div ref={sentinelRef} style={{ height: 1 }} aria-hidden="true" />
            {active.isFetchingNextPage && <div className="row" style={{ justifyContent: "center", padding: 12 }}><span className="spinner" /></div>}
          </Panel>
        </div>

        {loadedCount > 0 && (
          <nav className="alpha-index" aria-label="Jump to letter">
            {ALPHABET.map((letter) => {
              const count = letterCounts.get(letter) ?? 0;
              const available = count > 0 || present.has(letter);
              return (
                <button
                  key={letter}
                  className={`alpha-letter ${available ? "" : "absent"}`}
                  disabled={!available || jumping === letter}
                  aria-label={`Jump to ${letter}`}
                  title={count ? `${letter} · ${count}` : `Jump to ${letter}`}
                  onClick={() => void jumpToLetter(letter)}
                >
                  {jumping === letter ? "…" : letter}
                </button>
              );
            })}
          </nav>
        )}
      </div>

      {addOpen && <AddArtistModal onClose={() => setAddOpen(false)} />}
      {deleteTarget && (
        <ConfirmDialog
          title={`Remove ${deleteTarget.kind}?`}
          message={`Remove ${deleteTarget.label} from the catalog? Imported audio files on disk are not deleted.`}
          confirmLabel="Remove"
          onCancel={() => setDeleteTarget(null)}
          onConfirm={() => {
            if (deleteTarget.kind === "album") removeAlbum.mutate(deleteTarget.id);
            else removeArtist.mutate(deleteTarget.id);
            setDeleteTarget(null);
          }}
        />
      )}
    </>
  );
}

function AddArtistModal({ onClose }: { onClose: () => void }) {
  const [query, setQuery] = useState("");
  const debounced = useDebounced(query, 350);
  const toast = useToast();
  const search = useApi<{ artists: MbArtist[]; total: number }>(
    ["music", "metadata", "artists", debounced],
    debounced.trim().length >= 2 ? `/music/metadata/artists?query=${encodeURIComponent(debounced)}` : null,
  );
  const add = useMutate(
    (musicbrainzId: string) => api("/music/artists", { method: "POST", body: { musicbrainzId } }),
    { invalidate: [["music"]], onSuccess: () => { toast("ok", "Artist added"); onClose(); }, onError: (e) => toast("error", e.message) },
  );
  return (
    <Modal title="Add artist from MusicBrainz" onClose={onClose} wide>
      <div className="field">
        <input autoFocus className="input" placeholder="Search MusicBrainz artists…" value={query} onChange={(e) => setQuery(e.target.value)} />
      </div>
      <div style={{ marginTop: 12, maxHeight: 420, overflow: "auto" }}>
        {search.isFetching && <Loading rows={2} />}
        {search.data?.artists.map((artist) => (
          <div key={artist.id} className="list-row">
            <div style={{ minWidth: 0, flex: 1 }}>
              <div>{artist.name}</div>
              <div className="small muted">{[artist.type, artist.country, artist.disambiguation].filter(Boolean).join(" · ")}</div>
            </div>
            <button className="btn primary sm" disabled={add.isPending} onClick={() => add.mutate(artist.id)}>Add</button>
          </div>
        ))}
        {!search.isFetching && search.data && search.data.artists.length === 0 && <div className="empty small">No artists found.</div>}
      </div>
    </Modal>
  );
}
