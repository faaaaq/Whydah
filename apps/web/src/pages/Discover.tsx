import { useEffect, useMemo, useState } from "react";
import { api, useApi, useMutate } from "../api.js";
import { IconPlus, IconSearch, IconSparkles, IconX } from "../components/icons.js";
import { Badge, Empty, Loading, PageHead, Panel, Spinner, Tabs, useDebounced } from "../components/ui.js";
import { Avatar, PersonModal, TitleDetailsModal, type PersonSearchResult } from "../components/People.js";

interface Result {
  provider: string;
  ids: { tmdb?: number; tvdb?: number; imdb?: string };
  title: string;
  originalTitle?: string;
  year?: number;
  overview?: string;
  poster?: string;
  kind: string;
  popularity?: number;
  rating?: number;
  inLibrary?: boolean;
  libraryItemId?: string | null;
}

type Tab = "movie" | "series" | "person";

function initialParams(): { tab: Tab; query: string; personId: number | null } {
  const params = new URLSearchParams(window.location.search);
  const requested = params.get("tab");
  const tab: Tab = requested === "person" || requested === "people" ? "person" : requested === "series" ? "series" : "movie";
  const person = Number(params.get("person"));
  return {
    tab,
    query: params.get("q") ?? "",
    personId: Number.isFinite(person) && person > 0 ? person : null,
  };
}

export function DiscoverPage({ canManage = true, canRequest = false }: { canManage?: boolean; canRequest?: boolean }) {
  const initial = useMemo(initialParams, []);
  const [tab, setTab] = useState<Tab>(initial.tab);
  const [query, setQuery] = useState(initial.query);
  const debounced = useDebounced(query, 300);
  const [details, setDetails] = useState<Result | null>(null);
  const [personId, setPersonId] = useState<number | null>(initial.personId);
  const [sort, setSort] = useState<"popularity" | "rating" | "newest" | "title">("popularity");
  const [peoplePage, setPeoplePage] = useState(1);
  const [people, setPeople] = useState<PersonSearchResult[]>([]);
  const [showIgnored, setShowIgnored] = useState(false);
  const ignored = useApi<{ tmdbId: number; kind: string }[]>(["discover-ignored"], "/discover/ignored");
  const ignore = useMutate(
    async ({ tmdbId, kind, ignored: isIgnored }: { tmdbId: number; kind: string; ignored: boolean }) =>
      isIgnored
        ? api(`/discover/ignored/${tmdbId}?kind=${encodeURIComponent(kind)}`, { method: "DELETE" })
        : api("/discover/ignored", { method: "POST", body: { tmdbId, kind } }),
    { invalidate: [["discover-ignored"]] },
  );
  const ignoredKeys = new Set((ignored.data ?? []).map((entry) => `${entry.tmdbId}:${entry.kind}`));

  const trending = useApi<Result[]>(["trending", tab], tab === "person" ? null : `/discover/trending?kind=${tab}&window=week`);
  const search = useApi<Result[]>(
    ["discover-search-page", tab, debounced],
    tab !== "person" && debounced.length >= 2 ? `/discover/search?kind=${tab}&query=${encodeURIComponent(debounced)}` : null,
  );
  const peopleData = useApi<{ results: PersonSearchResult[]; page: number; hasMore: boolean }>(
    ["discover-people", debounced, peoplePage],
    tab === "person" ? `/discover/people?page=${peoplePage}${debounced ? `&query=${encodeURIComponent(debounced)}` : ""}` : null,
  );

  const rawResults = debounced.length >= 2 ? search.data : trending.data;
  const results = useMemo(() => {
    const list = [...(rawResults ?? [])];
    return list.sort((a, b) => {
      switch (sort) {
        case "rating": return (b.rating ?? 0) - (a.rating ?? 0);
        case "newest": return (b.year ?? 0) - (a.year ?? 0);
        case "title": return a.title.localeCompare(b.title);
        default: return (b.popularity ?? 0) - (a.popularity ?? 0);
      }
    });
  }, [rawResults, sort]);
  const visibleResults = showIgnored
    ? results
    : results.filter((result) => !result.ids.tmdb || !ignoredKeys.has(`${result.ids.tmdb}:${result.kind}`));

  useEffect(() => {
    setPeoplePage(1);
    setPeople([]);
  }, [debounced, tab]);

  useEffect(() => {
    if (tab !== "person" || !peopleData.data) return;
    setPeople((current) => {
      const incoming = peoplePage === 1 ? [] : current;
      const seen = new Set(incoming.map((person) => person.tmdbId));
      return [...incoming, ...peopleData.data!.results.filter((person) => !seen.has(person.tmdbId))];
    });
  }, [peopleData.data, peoplePage, tab]);

  const openDetails = (r: Result) => setDetails(r);

  return (
    <>
      <PageHead
        title="Discover"
        sub="Trending releases, metadata search and the people behind them"
        actions={
          <div className="row" style={{ gap: 8 }}>
            {tab !== "person" && (
              <select className="select" style={{ width: 150 }} value={sort} onChange={(e) => setSort(e.target.value as typeof sort)} title="Sort results">
                <option value="popularity">Popularity</option>
                <option value="rating">Rating</option>
                <option value="newest">Newest first</option>
                <option value="title">Title A–Z</option>
              </select>
            )}
            {tab !== "person" && canManage && (
              <label className="row small" style={{ gap: 5, cursor: "pointer" }}>
                <input type="checkbox" checked={showIgnored} onChange={(e) => setShowIgnored(e.target.checked)} />
                Show hidden
              </label>
            )}
            <div className="searchbox" style={{ flex: "0 0 320px" }}>
              <IconSearch size={14} />
              <input
                className="input"
                style={{ border: "none", background: "transparent", padding: 0 }}
                placeholder={tab === "person" ? "Search people…" : "Search movies & TV shows…"}
                value={query}
                onChange={(e) => setQuery(e.target.value)}
              />
              {(search.isFetching || peopleData.isFetching) && <Spinner />}
            </div>
          </div>
        }
      />
      <Tabs
        tabs={[{ id: "movie", label: "Movies" }, { id: "series", label: "TV Shows" }, { id: "person", label: "People" }]}
        value={tab}
        onChange={(value) => setTab(value as Tab)}
      />
      {tab !== "person" && search.isError && <Panel><Empty title="Metadata search failed">{(search.error as Error).message}. Configure a metadata provider key in Settings → Metadata.</Empty></Panel>}
      {tab !== "person" && (search.isLoading || trending.isLoading) && <Loading rows={3} />}
      {tab === "person" && peopleData.isError && <Panel><Empty title="People search failed">{(peopleData.error as Error).message}</Empty></Panel>}
      {tab === "person" ? (
        <>
          {peopleData.isLoading && people.length === 0 && <Loading rows={3} />}
          {!peopleData.isLoading && people.length === 0 ? (
            <Empty title={debounced ? "No people found" : "No popular people"}>People metadata requires a TMDB API key (Settings → Metadata).</Empty>
          ) : (
            <div className="people-grid">
              {people.map((person) => (
                <button key={person.tmdbId} className="person-card" onClick={() => setPersonId(person.tmdbId)}>
                  <Avatar name={person.name} url={person.profileUrl} size={84} />
                  <span className="person-card-name truncate">{person.name}</span>
                  <span className="person-card-known">
                    {person.knownFor.length > 0 ? person.knownFor.slice(0, 2).join(" · ") : person.knownForDepartment ?? ""}
                  </span>
                </button>
              ))}
            </div>
          )}
          {peopleData.data?.hasMore && (
            <div className="row" style={{ justifyContent: "center", marginTop: 16 }}>
              <button className="btn" onClick={() => setPeoplePage((page) => page + 1)} disabled={peopleData.isFetching}>
                {peopleData.isFetching ? "Loading…" : "Load more"}
              </button>
            </div>
          )}
        </>
      ) : visibleResults.length === 0 ? (
        !search.isLoading && !trending.isLoading && (
          <Empty title={results.length > 0 ? "All results are hidden" : debounced ? "No results" : "No trending data"}>
            {results.length > 0 ? "Use “Show hidden” to see titles you ignored." : "Trending requires a TMDB API key (Settings → Metadata)."}
          </Empty>
        )
      ) : (
        <div className="poster-grid">
          {visibleResults.map((r) => {
            const key = `${r.ids.tmdb ?? r.ids.tvdb}`;
            const ignoredTitle = !!r.ids.tmdb && ignoredKeys.has(`${r.ids.tmdb}:${r.kind}`);
            return (
              <div key={`${r.provider}-${key}-${r.title}`} className="col" style={{ gap: 6, opacity: ignoredTitle ? 0.45 : 1 }}>
                <div className="poster" onClick={() => openDetails(r)} title={`View ${r.title}`}>
                  {r.poster ? <img src={r.poster} alt="" loading="lazy" /> : <div className="placeholder">{r.title}</div>}
                  {r.inLibrary ? (
                    <div className="poster-badges"><Badge tone="ok">In library</Badge></div>
                  ) : canManage ? (
                    <div className="poster-badges"><Badge><IconPlus size={10} /></Badge></div>
                  ) : null}
                  {canManage && r.ids.tmdb && (
                    <button
                      className="poster-ignore"
                      title={ignoredTitle ? "Unhide on Discover" : "Hide on Discover"}
                      onClick={(event) => {
                        event.stopPropagation();
                        ignore.mutate({ tmdbId: r.ids.tmdb!, kind: r.kind, ignored: ignoredTitle });
                      }}
                    >
                      <IconX size={10} />
                    </button>
                  )}
                  <div className="poster-meta">
                    <div className="poster-title truncate">{r.title}</div>
                    <div className="poster-sub">{r.year ?? ""}</div>
                  </div>
                </div>
              </div>
            );
          })}
        </div>
      )}
      <div className="small dim" style={{ marginTop: 12 }}>
        <IconSparkles size={12} /> Tip: press Ctrl+K to jump anywhere.
      </div>
      {details && <TitleDetailsModal result={details} canManage={canManage} canRequest={canRequest} onClose={() => setDetails(null)} />}
      {personId !== null && <PersonModal tmdbId={personId} onClose={() => setPersonId(null)} canManage={canManage} canRequest={canRequest} />}
    </>
  );
}
