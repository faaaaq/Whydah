import { useMemo, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { IconSearch } from "../components/icons.js";
import { Badge, Modal, Spinner, useDebounced, useToast } from "../components/ui.js";
import { useLibraryKind, useModuleEnabled } from "../modules.js";

interface SearchResult {
  provider: string;
  ids: { tmdb?: number; tvdb?: number; imdb?: string };
  title: string;
  originalTitle?: string;
  year?: number;
  overview?: string;
  poster?: string;
  kind: string;
}

interface Profile {
  id: string;
  name: string;
  items: number[];
}

interface RootFolder {
  id: string;
  path: string;
  category: string;
}

export function AddItemModal({
  kind,
  initial,
  onClose,
  onAdded,
}: {
  kind: "movie" | "series" | "anime";
  initial?: SearchResult | null;
  onClose: () => void;
  onAdded?: () => void;
}) {
  const descriptor = useLibraryKind(kind);
  const singular = descriptor?.singular ?? (kind === "movie" ? "Movie" : kind === "series" ? "TV Show" : "Anime");
  const [query, setQuery] = useState("");
  const [selected, setSelected] = useState<SearchResult | null>(initial ?? null);
  const [monitored, setMonitored] = useState(true);
  const [profileId, setProfileId] = useState("");
  const [releaseProfileId, setReleaseProfileId] = useState("");
  const [rootFolderId, setRootFolderId] = useState("");
  const [createFolder, setCreateFolder] = useState(false);
  const [searchOnAdd, setSearchOnAdd] = useState(true);
  const [seasonMonitoring, setSeasonMonitoring] = useState<"all" | "first" | "none" | "future">("all");
  const [versions, setVersions] = useState("");
  const [expiresAt, setExpiresAt] = useState("");
  const [cleanupDays, setCleanupDays] = useState("");
  const playbackEnabled = useModuleEnabled("playback");
  const debounced = useDebounced(query, 300);
  const toast = useToast();

  const profiles = useApi<Profile[]>(["quality-profiles"], "/config/quality-profiles");
  const releaseProfiles = useApi<{ id: string; name: string }[]>(["release-profiles"], "/config/release-profiles");
  const roots = useApi<RootFolder[]>(["root-folders"], "/config/root-folders");
  const search = useApi<SearchResult[]>(
    ["discover-search", kind, debounced],
    debounced.length >= 2 ? `/discover/search?kind=${kind}&query=${encodeURIComponent(debounced)}` : null,
  );

  const create = useMutate(
    async () => {
      const result = await api<{ item: { id: string; title: string } }>("/library", {
        method: "POST",
        body: {
          kind,
          tmdbId: selected?.ids.tmdb,
          tvdbId: selected?.ids.tvdb,
          imdbId: selected?.ids.imdb,
          rootFolderId: rootFolderId || compatibleRoots[0]?.id || roots.data?.[0]?.id,
          qualityProfileId: profileId || defaultProfileId,
          releaseProfileId: releaseProfileId || null,
          monitored,
          searchOnAdd: monitored && searchOnAdd,
          seasonMonitoring,
          versions: versions
            .split(",")
            .map((v) => v.trim())
            .filter(Boolean)
            .map((name) => ({ name })),
        },
      });
      if (expiresAt || cleanupDays) {
        await api(`/library/${result.item.id}`, {
          method: "PATCH",
          body: {
            expiresAt: expiresAt ? new Date(`${expiresAt}T23:59:59`).getTime() : null,
            cleanupDays: cleanupDays ? Number(cleanupDays) : null,
          },
        });
      }
      if (createFolder) {
        try {
          const folder = await api<{ path: string; created: boolean }>(`/library/${result.item.id}/folder`, { method: "POST", body: {} });
          toast("ok", folder.created ? `Destination folder created: ${folder.path}` : `Destination folder already exists: ${folder.path}`);
        } catch (error) {
          toast("error", `Item added, but the destination folder could not be created: ${(error as Error).message}`);
        }
      }
      return result;
    },
    {
      invalidate: [["library"], ["dashboard"]],
      onSuccess: (res) => {
        toast("ok", `Added ${res.item.title}`);
        onAdded?.();
        onClose();
      },
      onError: (err) => toast("error", err.message),
    },
  );

  const defaultProfileId = useMemo(() => {
    const list = profiles.data ?? [];
    const usable = list.filter((profile) => profile.items.length > 0);
    if (descriptor?.capabilities.animeAudioPolicy) {
      return usable.find((profile) => /anime/i.test(profile.name))?.id ?? usable.find((profile) => !/anime/i.test(profile.name))?.id ?? list[0]?.id ?? "";
    }
    return usable.find((profile) => /1080p/i.test(profile.name) && !/anime/i.test(profile.name))?.id ?? usable.find((profile) => !/anime/i.test(profile.name))?.id ?? list[0]?.id ?? "";
  }, [profiles.data, descriptor]);
  const compatibleRoots = (roots.data ?? []).filter((r) => {
    const category = descriptor?.route === "movies" ? "movies" : descriptor?.id ?? kind;
    return r.category === "mixed" || r.category === category;
  });

  return (
    <Modal title={`Add ${singular}`} onClose={onClose} wide footer={undefined}>
      <div className="field">
        <label>Search metadata</label>
        <div className="searchbox" style={{ cursor: "text", flex: "none" }}>
          <IconSearch size={14} />
          <input
            autoFocus
            className="input"
            style={{ border: "none", background: "transparent", padding: 0 }}
            placeholder="Type a title…"
            value={query}
            onChange={(e) => {
              setQuery(e.target.value);
              setSelected(null);
            }}
          />
          {search.isFetching && <Spinner />}
        </div>
      </div>

      {selected ? (
        <div className="col" style={{ gap: 16 }}>
          <div className="row" style={{ alignItems: "flex-start", gap: 16 }}>
            {selected.poster && <img src={selected.poster} alt="" style={{ width: 96, borderRadius: 6 }} />}
            <div className="col" style={{ gap: 4 }}>
              <strong>{selected.title} {selected.year ? `(${selected.year})` : ""}</strong>
              {selected.originalTitle && selected.originalTitle !== selected.title && <span className="small muted">{selected.originalTitle}</span>}
              <span className="small muted" style={{ maxWidth: 560 }}>{selected.overview}</span>
              <button className="btn sm ghost" style={{ alignSelf: "flex-start" }} onClick={() => setSelected(null)}>Choose another</button>
            </div>
          </div>
          <div className="form-row">
            <div className="field">
              <label>Root folder</label>
              <select className="select" value={rootFolderId || compatibleRoots[0]?.id || ""} onChange={(e) => setRootFolderId(e.target.value)}>
                {compatibleRoots.map((r) => <option key={r.id} value={r.id}>{r.path}</option>)}
              </select>
              {compatibleRoots.length === 0 && <span className="hint" style={{ color: "var(--warn)" }}>No root folders configured — add one in Settings → Media Management.</span>}
            </div>
            <div className="field">
              <label>Quality profile</label>
              <select className="select" value={profileId || defaultProfileId} onChange={(e) => setProfileId(e.target.value)} disabled={profiles.isLoading}>
                {profiles.isLoading && <option value="">Loading profiles…</option>}
                {(profiles.data ?? []).map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
            </div>
          </div>
          <div className="field">
            <label>Release preferences (optional)</label>
            <select className="select" value={releaseProfileId} onChange={(e) => setReleaseProfileId(e.target.value)} disabled={releaseProfiles.isLoading}>
              <option value="">None (quality profile only)</option>
              {(releaseProfiles.data ?? []).map((profile) => <option key={profile.id} value={profile.id}>{profile.name}</option>)}
            </select>
            <span className="hint">Adds scoring for preferred groups, codecs and sources; the quality profile still decides allowed qualities.</span>
          </div>
          {kind === "movie" ? (
            <div className="field">
              <label>Versions / editions (comma separated)</label>
              <input className="input" placeholder="e.g. Theatrical, Director's Cut, 4K HDR" value={versions} onChange={(e) => setVersions(e.target.value)} />
              <span className="hint">Each version is monitored and upgraded independently. Leave empty for a single default version.</span>
            </div>
          ) : (
            <div className="field">
              <label>Season monitoring</label>
              <select className="select" value={seasonMonitoring} onChange={(e) => setSeasonMonitoring(e.target.value as typeof seasonMonitoring)}>
                <option value="all">All seasons</option>
                <option value="first">First season only</option>
                <option value="future">Future episodes only</option>
                <option value="none">None (monitor nothing yet)</option>
              </select>
            </div>
          )}
          <label className="checkbox">
            <input type="checkbox" checked={monitored} onChange={(e) => setMonitored(e.target.checked)} />
            Monitor this {kind === "movie" ? "movie" : "show"}
          </label>
          <span className="hint" style={{ marginTop: -8 }}>
            Unmonitored items are added to the library but are not searched, upgraded, or tracked for new episodes.
          </span>
          <label className="checkbox">
            <input type="checkbox" checked={searchOnAdd} onChange={(e) => setSearchOnAdd(e.target.checked)} disabled={!monitored} />
            Search for releases immediately
          </label>
          <label className="checkbox">
            <input type="checkbox" checked={createFolder} onChange={(e) => setCreateFolder(e.target.checked)} />
            Create destination folder now
          </label>
          <span className="hint" style={{ marginTop: -8 }}>
            Creates the movie or series folder using the root folder’s naming preset, so files can be placed there before anything is downloaded.
          </span>
          <div className="form-row">
            <div className="field">
              <label>Self-destruct date (optional)</label>
              <input className="input" type="date" value={expiresAt} onChange={(e) => setExpiresAt(e.target.value)} />
              <span className="hint">Deletes this item and its files on that date.</span>
            </div>
            {playbackEnabled && (
              <div className="field">
                <label>Delete after watch (days, optional)</label>
                <input className="input" type="number" min={1} placeholder="e.g. 30" value={cleanupDays} onChange={(e) => setCleanupDays(e.target.value)} />
                <span className="hint">Timer starts only after a completed watch.</span>
              </div>
            )}
          </div>
          <div className="row" style={{ justifyContent: "flex-end" }}>
            <button className="btn" onClick={onClose}>Cancel</button>
            <button className="btn primary" disabled={create.isPending || compatibleRoots.length === 0 || profiles.isLoading || !defaultProfileId} onClick={() => create.mutate(undefined)}>
              {create.isPending ? "Adding…" : `Add ${singular}`}
            </button>
          </div>
        </div>
      ) : (
        <div className="list" style={{ maxHeight: 420, overflow: "auto", border: "1px solid var(--border)", borderRadius: 8 }}>
          {(search.data ?? []).length === 0 && debounced.length >= 2 && !search.isFetching && (
            <div className="empty small">No metadata results. Check the metadata provider key in Settings → Metadata.</div>
          )}
          {(search.data ?? []).map((r) => (
            <button
              key={`${r.provider}-${r.ids.tmdb ?? r.ids.tvdb}`}
              className="list-row"
              style={{ background: "none", border: "none", borderBottom: "1px solid var(--border)", textAlign: "left", cursor: "pointer", color: "inherit", width: "100%" }}
              onClick={() => setSelected(r)}
            >
              {r.poster ? <img src={r.poster} alt="" style={{ width: 34, height: 51, objectFit: "cover", borderRadius: 4 }} /> : <div style={{ width: 34, height: 51, background: "var(--surface-2)", borderRadius: 4 }} />}
              <div className="col" style={{ minWidth: 0 }}>
                <span>{r.title} {r.year ? <span className="dim">({r.year})</span> : null}</span>
                {r.originalTitle && r.originalTitle !== r.title && <span className="small dim truncate">{r.originalTitle}</span>}
              </div>
              <div className="spacer" />
              <Badge>{r.provider}</Badge>
            </button>
          ))}
        </div>
      )}
    </Modal>
  );
}
