import { Fragment, useEffect, useMemo, useRef, useState } from "react";
import { api, useApi, useMutate, type LibraryItem } from "../api.js";
import { navigate } from "../App.js";
import { IconGrid, IconList, IconPlus, IconRefresh, IconSearch, IconSettings, IconZap } from "../components/icons.js";
import { Badge, ConfirmDialog, Empty, Loading, Modal, PageHead, SegmentedControl, StatusDot, Toolbar, useDebounced, useToast } from "../components/ui.js";
import { isOneOf, usePersistedState } from "../usePersistedState.js";
import { AddItemModal } from "./AddItem.js";
import { useLibraryKind } from "../modules.js";

type Kind = "movie" | "series" | "anime";
type View = "poster" | "list" | "compact";
type LibraryFilter = "all" | "monitored" | "missing" | "unmonitored";
type StatusFilter = "all" | "released" | "upcoming" | "airing" | "completed";
type Sort = "title" | "addedAt" | "year";
type EpisodeMonitoringMode = "all" | "future" | "current-season-and-future";
const LABEL: Record<Kind, string> = { movie: "Movies", series: "TV Shows", anime: "Anime" };
const NOUN: Record<Kind, string> = { movie: "movies", series: "TV shows", anime: "anime" };
const SINGULAR: Record<Kind, string> = { movie: "Movie", series: "TV Show", anime: "Anime" };
const SEARCH_NOUN: Record<Kind, string> = { movie: "movie", series: "TV show", anime: "anime" };
const VIEWS = ["poster", "list", "compact"] as const;
const LIBRARY_FILTERS = ["all", "monitored", "missing", "unmonitored"] as const;
const STATUSES: Record<Kind, readonly StatusFilter[]> = {
  movie: ["all", "released", "upcoming"],
  series: ["all", "airing", "completed"],
  anime: ["all", "airing", "completed"],
};
const SORTS = ["title", "addedAt", "year"] as const;
const ALPHABET = "ABCDEFGHIJKLMNOPQRSTUVWXYZ#".split("");

function initialView(): View {
  return "list";
}

function letterFor(item: LibraryItem): string {
  const base = (item.sortTitle || item.title).replace(/^(the|a|an)\s+/i, "").trim();
  const first = base.charAt(0).toUpperCase();
  return /^[A-Z]$/.test(first) ? first : "#";
}

export function LibraryPage({ kind, canManage = true }: { kind: Kind; canManage?: boolean }) {
  const descriptor = useLibraryKind(kind);
  const label = descriptor?.label ?? LABEL[kind];
  const noun = descriptor?.noun ?? NOUN[kind];
  const singular = descriptor?.singular ?? SINGULAR[kind];
  const searchNoun = descriptor?.searchNoun ?? SEARCH_NOUN[kind];
  const statusOptions = (descriptor?.statusFilters.map((entry) => entry.id) ?? STATUSES[kind]) as readonly StatusFilter[];
  const [view, setView] = usePersistedState<View>(`whydah-library-view-v2:${kind}`, initialView, isOneOf(VIEWS));
  const [search, setSearch] = useState("");
  const [filter, setFilter] = usePersistedState<LibraryFilter>(`whydah-library-filter:${kind}`, "all", isOneOf(LIBRARY_FILTERS));
  const [statusFilter, setStatusFilter] = usePersistedState<StatusFilter>(`whydah-library-status:${kind}`, "all", isOneOf(statusOptions));
  const [sort, setSort] = usePersistedState<Sort>(`whydah-library-sort:${kind}`, "title", isOneOf(SORTS));
  const [adding, setAdding] = useState(false);
  const [selectMode, setSelectMode] = useState(false);
  const [selected, setSelected] = useState<Set<string>>(new Set());
  const [pendingAll, setPendingAll] = useState<"monitor" | "unmonitor" | null>(null);
  const [searchOpen, setSearchOpen] = useState(false);
  const [filtersOpen, setFiltersOpen] = useState(false);
  const [confirmBulkTranscode, setConfirmBulkTranscode] = useState(false);
  const lastIndex = useRef<number | null>(null);
  const debounced = useDebounced(search);
  const toast = useToast();
  const profiles = useApi<{ id: string; name: string }[]>(["quality-profiles"], canManage ? "/config/quality-profiles" : null);
  const releaseProfiles = useApi<{ id: string; name: string }[]>(["release-profiles"], canManage ? "/config/release-profiles" : null);
  const roots = useApi<{ id: string; path: string; category: string }[]>(["root-folders"], canManage ? "/config/root-folders" : null);

  // The library pages are intentionally single-page: the alphabet rail needs
  // the full, globally sorted list to jump between letters.
  const query = useApi<{ items: LibraryItem[]; total: number }>(
    ["library", kind, debounced, filter, statusFilter, sort],
    `/library?kind=${kind}&limit=10000&sort=${sort}${debounced ? `&search=${encodeURIComponent(debounced)}` : ""}${filter === "monitored" ? "&monitored=true" : filter === "unmonitored" ? "&monitored=false" : ""}${statusFilter !== "all" ? `&statusGroup=${statusFilter}` : ""}`,
  );

  const setViewPersist = (v: View) => setView(v);

  const monitorOne = useMutate(
    async (vars: { id: string; monitored: boolean }) => api(`/library/${vars.id}`, { method: "PATCH", body: { monitored: vars.monitored } }),
    { invalidate: [["library"]], onSuccess: () => toast("ok", "Monitoring updated"), onError: (e) => toast("error", e.message) },
  );

  const bulkEdit = useMutate(
    async (patch: {
      monitored?: boolean;
      episodeMonitoring?: EpisodeMonitoringMode;
      qualityProfileId?: string;
      releaseProfileId?: string | null;
      rootFolderId?: string;
    }) =>
      api<{ updated: number; episodes?: number }>("/library/bulk", { method: "PATCH", body: { ids: [...selected], ...patch } }),
    {
      invalidate: [["library"], ["item"], ["dashboard"], ["calendar"], ["wanted"]],
      onSuccess: (r) => {
        toast(
          "ok",
          `${r.updated} item${r.updated === 1 ? "" : "s"} updated${r.episodes !== undefined ? ` · ${r.episodes} episode${r.episodes === 1 ? "" : "s"} monitored` : ""}`,
        );
        setSelected(new Set());
        lastIndex.current = null;
      },
      onError: (e) => toast("error", e.message),
    },
  );

  const setAllMonitoring = useMutate(
    async (monitored: boolean) =>
      api<{ updated: number }>("/library/monitoring", { method: "POST", body: { kind, monitored } }),
    {
      invalidate: [["library"]],
      onSuccess: (r) => {
        toast("ok", `${r.updated} item${r.updated === 1 ? "" : "s"} ${pendingAll === "monitor" ? "monitored" : "unmonitored"}`);
        setPendingAll(null);
        setSelected(new Set());
        lastIndex.current = null;
      },
      onError: (e) => toast("error", e.message),
    },
  );

  const searchMonitored = useMutate(
    async () => api<{ jobId: string | null; count: number }>("/library/search-monitored", { method: "POST", body: { kinds: [kind] } }),
    {
      invalidate: [["activity-feed"], ["jobs"], ["activity"]],
      onSuccess: (r) => {
        if (r.count === 0) toast("info", `No monitored ${noun} are eligible for search`);
        else toast("ok", `Search queued for ${r.count} monitored ${r.count === 1 ? searchNoun : noun} — progress appears in Activity`);
        setSearchOpen(false);
      },
      onError: (e) => toast("error", e.message),
    },
  );

  const bulkTranscode = useMutate(
    async () =>
      api<{ items: number; queued: number; alreadyQueued: number; skippedNoProfile: number; skippedNoFiles: number; files: number }>(
        "/library/transcode",
        { method: "POST", body: { ids: [...selected] } },
      ),
    {
      invalidate: [["library"], ["activity"]],
      onSuccess: (r) => {
        const parts = [
          r.queued ? `${r.queued} item${r.queued === 1 ? "" : "s"} queued` : "",
          r.alreadyQueued ? `${r.alreadyQueued} already queued` : "",
          r.skippedNoProfile ? `${r.skippedNoProfile} without a profile skipped` : "",
          r.skippedNoFiles ? `${r.skippedNoFiles} without files skipped` : "",
        ].filter(Boolean);
        toast(r.queued > 0 ? "ok" : "info", parts.join(" · ") || "Nothing to transcode");
        setConfirmBulkTranscode(false);
        if (r.queued > 0) {
          setSelected(new Set());
          lastIndex.current = null;
        }
      },
      onError: (e) => toast("error", e.message),
    },
  );

  const items = useMemo(() => {
    const list = query.data?.items ?? [];
    if (filter === "missing") return list.filter((i) => (i.missingCount ?? 0) > 0 || (kind === "movie" && !i.fileCount));
    return list;
  }, [query.data, filter, kind]);
  const selectedItems = useMemo(() => items.filter((item) => selected.has(item.id)), [items, selected]);
  const selectedWithProfile = selectedItems.filter((item) => item.transcodeProfileId).length;

  const alphabetical = sort === "title";
  const groups = useMemo(() => {
    if (!alphabetical) return [{ letter: "", items }];
    const map = new Map<string, LibraryItem[]>();
    for (const item of items) {
      const letter = letterFor(item);
      const bucket = map.get(letter);
      if (bucket) bucket.push(item);
      else map.set(letter, [item]);
    }
    return [...map.entries()].map(([letter, bucket]) => ({ letter, items: bucket }));
  }, [items, alphabetical]);
  const presentLetters = useMemo(() => new Set(groups.map((g) => g.letter)), [groups]);
  const allVisibleSelected = items.length > 0 && items.every((i) => selected.has(i.id));
  const rootChoices = (roots.data ?? []).filter((r) =>
    kind === "movie" ? r.category === "movies" || r.category === "mixed" : r.category === "series" || r.category === "anime" || r.category === "mixed",
  );

  useEffect(() => {
    if (!canManage && (filter === "monitored" || filter === "unmonitored")) setFilter("all");
  }, [canManage, filter, setFilter]);

  useEffect(() => {
    lastIndex.current = null;
  }, [debounced, filter, sort]);

  const toggleSelectMode = () => {
    setSelectMode((v) => !v);
    setSelected(new Set());
    lastIndex.current = null;
  };

  const selectItem = (id: string, shiftKey: boolean) => {
    const index = items.findIndex((i) => i.id === id);
    if (index < 0) return;
    if (shiftKey && lastIndex.current !== null) {
      const from = Math.min(lastIndex.current, index);
      const to = Math.max(lastIndex.current, index);
      setSelected((prev) => {
        const next = new Set(prev);
        for (let i = from; i <= to; i++) next.add(items[i]!.id);
        return next;
      });
      return;
    }
    setSelected((prev) => {
      const next = new Set(prev);
      if (next.has(id)) next.delete(id);
      else next.add(id);
      return next;
    });
    lastIndex.current = index;
  };

  const toggleVisible = () => setSelected(allVisibleSelected ? new Set() : new Set(items.map((i) => i.id)));
  const jumpToLetter = (letter: string) => {
    const id = `library-letter-${letter === "#" ? "hash" : letter}`;
    document.getElementById(id)?.scrollIntoView({ behavior: "smooth", block: "start" });
  };
  const activeFilterCount = Number(filter !== "all") + Number(statusFilter !== "all") + Number(sort !== "title");
  const renderFilterFields = () => (
    <>
      <select className="select catalog-filter" aria-label="Library filter" value={filter} onChange={(event) => setFilter(event.target.value as typeof filter)}>
        <option value="all">All titles</option>
        {canManage && <option value="monitored">Monitored</option>}
        {canManage && <option value="unmonitored">Unmonitored</option>}
        <option value="missing">Missing</option>
      </select>
      <select className="select catalog-status-filter" aria-label="Release or airing state" value={statusFilter} onChange={(event) => setStatusFilter(event.target.value as typeof statusFilter)}>
        <option value="all">{kind === "movie" ? "All release states" : "All airing states"}</option>
        {descriptor?.statusFilters
          .filter((entry) => entry.id !== "all")
          .map((entry) => (
            <option key={entry.id} value={entry.id}>{entry.label}</option>
          ))}
      </select>
      <select className="select catalog-sort" aria-label="Sort library" value={sort} onChange={(event) => setSort(event.target.value as typeof sort)}>
        <option value="title">Title A–Z</option>
        <option value="addedAt">Recently added</option>
        <option value="year">Year</option>
      </select>
    </>
  );

  return (
    <>
      <PageHead
        eyebrow="Collection index"
        title={label}
        sub={query.data ? `${query.data.total} in library${items.length < query.data.total ? ` · ${items.length} shown` : ""}${kind === "anime" ? " · first-class anime management" : ""}` : "Loading…"}
        actions={canManage ? <button className="btn primary" onClick={() => setAdding(true)}><IconPlus size={15} /> Add {singular}</button> : undefined}
      />

      <Toolbar className="catalog-toolbar">
        <label className="catalog-search">
          <IconSearch size={16} />
          <input
            className="input"
            placeholder={`Find in ${noun}…`}
            value={search}
            onChange={(event) => setSearch(event.target.value)}
          />
        </label>
        <div className="catalog-desktop-filters">{renderFilterFields()}</div>
        <SegmentedControl
          label="Library view"
          options={[
            { id: "list", label: "Index", icon: <IconList size={15} />, title: "Metadata index" },
            { id: "poster", label: "Posters", icon: <IconGrid size={15} />, title: "Poster wall" },
            { id: "compact", label: "Compact", icon: <IconList size={15} />, title: "Compact table" },
          ]}
          value={view}
          onChange={setViewPersist}
        />
        <button className="btn catalog-filter-toggle" onClick={() => setFiltersOpen(true)}>
          <IconSettings size={15} /> Filters{activeFilterCount ? ` (${activeFilterCount})` : ""}
        </button>
        {canManage && (
          <div className="catalog-management">
            <select
              className="select"
              aria-label="Whole library actions"
              value=""
              onChange={(event) => {
                if (event.target.value === "monitor" || event.target.value === "unmonitor") setPendingAll(event.target.value);
              }}
            >
              <option value="">Library actions…</option>
              <option value="monitor">Monitor all</option>
              <option value="unmonitor">Unmonitor all</option>
            </select>
            <button className="btn" onClick={() => setSearchOpen(true)}><IconRefresh size={14} /> Search monitored</button>
            <button className={`btn ${selectMode ? "primary" : ""}`} disabled={items.length === 0} onClick={toggleSelectMode}>
              {selectMode ? "Done" : "Select"}
            </button>
          </div>
        )}
      </Toolbar>

      {alphabetical && items.length > 0 && !query.isLoading && !query.isError && (
        <nav className="alpha-ribbon" aria-label="Jump to letter">
          <span className="alpha-ribbon-label">Index</span>
          <div className="alpha-ribbon-letters">
            {ALPHABET.map((letter) => {
              const present = presentLetters.has(letter);
              return (
                <button
                  key={letter}
                  className={`alpha-ribbon-letter ${present ? "" : "absent"}`}
                  disabled={!present}
                  aria-label={`Jump to ${letter}`}
                  onClick={() => jumpToLetter(letter)}
                >
                  {letter}
                </button>
              );
            })}
          </div>
        </nav>
      )}

      <div className="catalog-main">
          {canManage && selectMode && selected.size > 0 && (
            <div className="bulk-bar">
              <strong>{selected.size} selected</strong>
              <button className="btn sm" onClick={() => bulkEdit.mutate({ monitored: true })}>Monitor</button>
              <button className="btn sm" onClick={() => bulkEdit.mutate({ monitored: false })}>Unmonitor</button>
              <button
                className="btn sm"
                disabled={selectedWithProfile === 0 || bulkTranscode.isPending}
                title={
                  selectedWithProfile === 0
                    ? "None of the selected items have a transcode profile"
                    : `Transcode all existing files for ${selectedWithProfile} selected item${selectedWithProfile === 1 ? "" : "s"}`
                }
                onClick={() => setConfirmBulkTranscode(true)}
              >
                <IconZap size={12} /> Transcode
              </button>
              {kind !== "movie" && (
                <select
                  className="select"
                  style={{ width: 215 }}
                  value=""
                  title="Future includes today and later. Current season is the season airing now, or the newest season when the show is between seasons."
                  onChange={(e) => {
                    if (e.target.value) bulkEdit.mutate({ episodeMonitoring: e.target.value as EpisodeMonitoringMode });
                  }}
                >
                  <option value="">Episode monitoring…</option>
                  <option value="all">All episodes</option>
                  <option value="future">Future episodes only</option>
                  <option value="current-season-and-future">Current season + future</option>
                </select>
              )}
              <select
                className="select"
                style={{ width: 170 }}
                value=""
                onChange={(e) => { if (e.target.value) bulkEdit.mutate({ qualityProfileId: e.target.value }); }}
              >
                <option value="">Quality profile…</option>
                {(profiles.data ?? []).map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
              <select
                className="select"
                style={{ width: 190 }}
                value=""
                disabled={releaseProfiles.isLoading}
                title="Preferred groups, codecs and sources; blocked and required terms still apply."
                onChange={(e) => {
                  if (!e.target.value) return;
                  bulkEdit.mutate({ releaseProfileId: e.target.value === "__none" ? null : e.target.value });
                }}
              >
                <option value="">Release preferences…</option>
                <option value="__none">None (quality profile only)</option>
                {(releaseProfiles.data ?? []).map((p) => <option key={p.id} value={p.id}>{p.name}</option>)}
              </select>
              <select
                className="select"
                style={{ width: 190 }}
                value=""
                onChange={(e) => { if (e.target.value) bulkEdit.mutate({ rootFolderId: e.target.value }); }}
              >
                <option value="">Root folder…</option>
                {rootChoices.map((r) => <option key={r.id} value={r.id}>{r.path}</option>)}
              </select>
              <div className="spacer" />
              <button className="btn sm ghost" onClick={() => { setSelected(new Set()); lastIndex.current = null; }}>Clear</button>
            </div>
          )}

          {query.isLoading ? (
            <Loading rows={4} />
          ) : query.isError ? (
            <Empty title="Could not load library">{(query.error as Error).message}</Empty>
          ) : items.length === 0 ? (
            <Empty
              title={debounced || filter !== "all" || statusFilter !== "all" ? "No matches" : `No ${noun} yet`}
              action={canManage ? <button className="btn primary" onClick={() => setAdding(true)}><IconPlus size={14} /> Add {singular}</button> : undefined}
            >
              {debounced || filter !== "all" || statusFilter !== "all" ? "Adjust your filters." : canManage ? "Search for a title to add it, then configure monitoring and quality." : "Nothing has been added to this library yet."}
            </Empty>
          ) : view === "poster" ? (
            <>
              {canManage && selectMode && (
                <div className="row" style={{ marginBottom: 10 }}>
                  <label className="row small" style={{ gap: 6, cursor: "pointer" }}>
                    <input type="checkbox" checked={allVisibleSelected} onChange={toggleVisible} />
                    Select all {items.length}
                  </label>
                  {selected.size > 0 && <span className="small dim">{selected.size} selected</span>}
                </div>
              )}
              {groups.map((group) => (
                <section
                  key={group.letter || "all"}
                  id={alphabetical ? `library-letter-${group.letter === "#" ? "hash" : group.letter}` : undefined}
                  className="letter-section"
                >
                  {alphabetical && <div className="letter-heading">{group.letter}</div>}
                  <div className="poster-grid">
                    {group.items.map((item) => (
                      <PosterCard
                        key={item.id}
                        item={item}
                        kind={kind}
                        selectMode={canManage && selectMode}
                        showMonitoring={canManage}
                        selected={selected.has(item.id)}
                        onSelect={(shift) => selectItem(item.id, shift)}
                      />
                    ))}
                  </div>
                </section>
              ))}
            </>
          ) : (
            <div className="panel table-wrap">
              <table className={`table catalog-table ${view === "compact" ? "compact" : ""}`}>
                <thead>
                  <tr>
                    {canManage && (
                      <th style={{ width: 36 }}>
                        {selectMode && <input type="checkbox" checked={allVisibleSelected} onChange={toggleVisible} aria-label="Select all" />}
                      </th>
                    )}
                    <th>Title</th>
                    <th>Year</th>
                    <th>Status</th>
                    <th className="right">{kind === "movie" ? "Files" : "Episodes"}</th>
                    <th className="right">Missing</th>
                    {canManage && <th style={{ width: 120 }}>Monitored</th>}
                    {canManage && <th style={{ width: 60 }}></th>}
                  </tr>
                </thead>
                <tbody>
                  {groups.map((group) => (
                    <Fragment key={group.letter || "all"}>
                      {alphabetical && (
                        <tr
                          id={`library-letter-${group.letter === "#" ? "hash" : group.letter}`}
                          className="letter-row"
                          style={{ scrollMarginTop: 90 }}
                        >
                          <td colSpan={canManage ? 8 : 5}>{group.letter}</td>
                        </tr>
                      )}
                      {group.items.map((item) => (
                        <tr
                          key={item.id}
                          className={selected.has(item.id) ? "selected" : undefined}
                          style={{ cursor: "pointer" }}
                          onClick={(e) => {
                            if (canManage && selectMode) selectItem(item.id, e.shiftKey);
                            else navigate(`/${kind === "movie" ? "movies" : kind}/${item.id}`);
                          }}
                        >
                          {canManage && (
                            <td onClick={(e) => e.stopPropagation()}>
                              {selectMode ? (
                                <input
                                  type="checkbox"
                                  checked={selected.has(item.id)}
                                  onChange={(e) => selectItem(item.id, (e.nativeEvent as MouseEvent).shiftKey)}
                                  aria-label={`Select ${item.title}`}
                                />
                              ) : (
                                <StatusDot tone={item.monitored ? "accent" : "idle"} />
                              )}
                            </td>
                          )}
                          <td className="catalog-title">
                            <button
                              className="catalog-title-button"
                              onClick={(event) => {
                                event.stopPropagation();
                                if (canManage && selectMode) selectItem(item.id, event.shiftKey);
                                else navigate(`/${kind === "movie" ? "movies" : kind}/${item.id}`);
                              }}
                            >
                              {view === "list" && (
                                item.images.find((image) => image.type === "poster")?.url
                                  ? <img className="catalog-poster" src={item.images.find((image) => image.type === "poster")!.url} alt="" loading="lazy" />
                                  : <span className="catalog-poster-placeholder" aria-hidden="true">{item.title.slice(0, 1)}</span>
                              )}
                              <span className="catalog-title-copy">
                                <span className="catalog-item-title">{item.title}</span>
                                {view === "list" && (
                                  <span className="catalog-item-detail">
                                    {profiles.data?.find((profile) => profile.id === item.qualityProfileId)?.name ?? `${item.fileCount ?? item.episodeCount ?? 0} ${kind === "movie" ? "files" : "episodes"}`}
                                    {item.tags.length > 0 ? ` · ${item.tags.slice(0, 2).join(" · ")}` : ""}
                                  </span>
                                )}
                              </span>
                            </button>
                          </td>
                          <td className="num muted">{item.year ?? "—"}</td>
                          <td><Badge>{item.status}</Badge></td>
                          <td className="right num">
                            {kind === "movie" ? (item.fileCount ? `${item.fileCount}` : <Badge tone="warn">missing</Badge>) : `${(item.episodeCount ?? 0) - (item.missingCount ?? 0)}/${item.episodeCount ?? 0}`}
                          </td>
                          <td className="right num">{(item.missingCount ?? 0) > 0 ? <Badge tone="warn">{item.missingCount}</Badge> : "—"}</td>
                          {canManage && (
                            <td onClick={(e) => e.stopPropagation()}>
                              <button className={`btn sm ${item.monitored ? "primary" : ""}`} onClick={() => monitorOne.mutate({ id: item.id, monitored: !item.monitored })}>
                                {item.monitored ? "Monitored" : "Monitor"}
                              </button>
                            </td>
                          )}
                          {canManage && (
                            <td onClick={(e) => e.stopPropagation()}>
                              <button className="btn ghost icon sm" title="Search now" onClick={async () => {
                                await api(`/library/${item.id}/search`, { method: "POST", body: {} });
                                toast("ok", `Search queued for ${item.title}`);
                              }}><IconRefresh size={13} /></button>
                            </td>
                          )}
                        </tr>
                      ))}
                    </Fragment>
                  ))}
                </tbody>
              </table>
            </div>
          )}
      </div>

      {filtersOpen && (
        <Modal
          title="Library controls"
          onClose={() => setFiltersOpen(false)}
          footer={<button className="btn primary" onClick={() => setFiltersOpen(false)}>Done</button>}
        >
          <div className="mobile-filter-form">
            {renderFilterFields()}
            {canManage && (
              <>
                <select
                  className="select"
                  aria-label="Whole library actions"
                  value=""
                  onChange={(event) => {
                    if (event.target.value === "monitor" || event.target.value === "unmonitor") {
                      setPendingAll(event.target.value);
                      setFiltersOpen(false);
                    }
                  }}
                >
                  <option value="">Library actions…</option>
                  <option value="monitor">Monitor all</option>
                  <option value="unmonitor">Unmonitor all</option>
                </select>
                <button className="btn" onClick={() => { setFiltersOpen(false); setSearchOpen(true); }}><IconRefresh size={14} /> Search monitored</button>
                <button className={`btn ${selectMode ? "primary" : ""}`} disabled={items.length === 0} onClick={() => { toggleSelectMode(); setFiltersOpen(false); }}>
                  {selectMode ? "Finish selection" : "Select titles"}
                </button>
              </>
            )}
          </div>
        </Modal>
      )}
      {adding && <AddItemModal kind={kind} onClose={() => setAdding(false)} />}
      {pendingAll && (
        <ConfirmDialog
          title={pendingAll === "monitor" ? `Monitor all ${noun}?` : `Unmonitor all ${noun}?`}
          danger={pendingAll === "unmonitor"}
          confirmLabel={pendingAll === "monitor" ? "Monitor all" : "Unmonitor all"}
          message={
            <>
              <p>
                This changes monitoring for all <strong>{query.data?.total ?? 0}</strong> {noun} in the library, regardless of the current filter.
              </p>
              <p style={{ marginTop: 8 }}>
                {pendingAll === "monitor"
                  ? "Missing titles and episodes become wanted, so automatic searches can start."
                  : "Automatic searches stop for this library. Existing files are untouched."}
              </p>
            </>
          }
          onConfirm={() => setAllMonitoring.mutate(pendingAll === "monitor")}
          onCancel={() => setPendingAll(null)}
        />
      )}
      {confirmBulkTranscode && (
        <ConfirmDialog
          title="Transcode selected items"
          confirmLabel={`Transcode ${selectedWithProfile} item${selectedWithProfile === 1 ? "" : "s"}`}
          message={
            <>
              <p>
                Queue existing-file transcoding for <strong>{selectedWithProfile}</strong> selected item
                {selectedWithProfile === 1 ? "" : "s"} that have a transcode profile. Each item uses its own profile
                and transcodes all of its existing files (whole movies/shows).
              </p>
              <p style={{ marginTop: 8 }}>
                {selected.size - selectedWithProfile > 0
                  ? `${selected.size - selectedWithProfile} selected item${selected.size - selectedWithProfile === 1 ? "" : "s"} without a profile will be skipped. `
                  : ""}
                Files are replaced only after a successful transcode; failures keep the original. Hardlinked seeding
                copies are not modified. This can take a long time.
              </p>
            </>
          }
          onConfirm={() => bulkTranscode.mutate(undefined)}
          onCancel={() => setConfirmBulkTranscode(false)}
        />
      )}
      {searchOpen && (
        <ConfirmDialog
          title={`Search all monitored ${noun}?`}
          confirmLabel="Search monitored"
          message={
            <>
              <p>
                Queues a background search for every monitored {searchNoun} with missing
                {kind === "movie" ? " content" : " aired episodes"}.
              </p>
              <p style={{ marginTop: 8 }}>
                {kind === "movie"
                  ? "Monitored movies already on disk may also search for upgrades."
                  : "Future unaired episodes are skipped until they air."}{" "}
                Progress appears in the Activity widget at the top of the page.
              </p>
            </>
          }
          onConfirm={() => searchMonitored.mutate(undefined)}
          onCancel={() => setSearchOpen(false)}
        />
      )}
    </>
  );
}

function PosterCard({
  item,
  kind,
  selectMode,
  selected,
  showMonitoring,
  onSelect,
}: {
  item: LibraryItem;
  kind: Kind;
  selectMode: boolean;
  selected: boolean;
  showMonitoring: boolean;
  onSelect: (shiftKey: boolean) => void;
}) {
  const poster = item.images.find((i) => i.type === "poster")?.url;
  const missing = (item.missingCount ?? 0) > 0 || (kind === "movie" && !item.fileCount);
  const href = `/${kind === "movie" ? "movies" : kind}/${item.id}`;
  return (
    <a
      className="poster-link"
      href={href}
      onClick={(e) => {
        e.preventDefault();
        if (selectMode) onSelect(e.shiftKey);
        else navigate(href);
      }}
    >
      <div className={`poster ${selected ? "selected" : ""}`}>
        {poster ? <img src={poster} alt="" loading="lazy" /> : <div className="placeholder">{item.title}</div>}
        {selectMode && (
          <div className="poster-check" onClick={(e) => { e.preventDefault(); e.stopPropagation(); }}>
            <input
              type="checkbox"
              checked={selected}
              onChange={(e) => onSelect((e.nativeEvent as MouseEvent).shiftKey)}
              aria-label={`Select ${item.title}`}
            />
          </div>
        )}
        <div className="poster-badges">
          {missing && <Badge tone="warn">missing</Badge>}
          {showMonitoring && !item.monitored && <Badge>off</Badge>}
        </div>
        <div className="poster-meta">
          <div className="poster-title truncate">{item.title}</div>
          <div className="poster-sub">
            {item.year ?? ""}
            {kind !== "movie" && item.episodeCount ? ` · ${(item.episodeCount ?? 0) - (item.missingCount ?? 0)}/${item.episodeCount} eps` : ""}
          </div>
        </div>
      </div>
    </a>
  );
}
