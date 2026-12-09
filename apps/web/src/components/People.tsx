import { useMemo, useState } from "react";
import { useQueryClient } from "@tanstack/react-query";
import { useApi } from "../api.js";
import { navigate } from "../App.js";
import { Badge, Empty, Loading, Modal, Panel } from "./ui.js";
import { RequestModal } from "./RequestModal.js";
import { AddItemModal } from "../pages/AddItem.js";

export interface CastMember {
  tmdbPersonId?: number;
  name: string;
  character?: string;
  order: number;
  profileUrl?: string;
}

export interface CrewMember {
  tmdbPersonId?: number;
  name: string;
  job: string;
  department?: string;
  profileUrl?: string;
}

export interface TitleCredits {
  cast: CastMember[];
  crew: CrewMember[];
}

export interface PersonSearchResult {
  provider: string;
  tmdbId: number;
  name: string;
  profileUrl?: string;
  knownForDepartment?: string;
  knownFor: string[];
  popularity?: number;
}

export interface PersonCredit {
  tmdbId: number;
  mediaType: "movie" | "series";
  title: string;
  year?: number;
  character?: string;
  voteCount?: number;
  releaseDate?: string;
  poster?: string;
  inLibrary?: boolean;
  libraryItemId?: string;
  libraryKind?: string;
}

export interface PersonDetails {
  provider: string;
  tmdbId: number;
  name: string;
  biography?: string;
  birthday?: string;
  deathday?: string;
  placeOfBirth?: string;
  knownForDepartment?: string;
  profileUrl?: string;
  popularity?: number;
  movies: PersonCredit[];
  shows: PersonCredit[];
}

function initials(name: string): string {
  return name
    .split(/\s+/)
    .filter(Boolean)
    .slice(0, 2)
    .map((part) => part[0]!.toUpperCase())
    .join("");
}

export function Avatar({ name, url, size = 56 }: { name: string; url?: string; size?: number }) {
  return url ? (
    <img className="person-avatar" src={url} alt="" loading="lazy" style={{ width: size, height: size }} />
  ) : (
    <span className="person-avatar placeholder" style={{ width: size, height: size, fontSize: Math.max(11, size / 4) }}>{initials(name)}</span>
  );
}

/** Opens a person, or a People search when the credit has no TMDB link. */
export function CastSection({ itemId, canManage = true, canRequest = false }: { itemId: string; canManage?: boolean; canRequest?: boolean }) {
  const credits = useApi<TitleCredits>(["credits", itemId], `/library/${itemId}/credits`);
  const [personId, setPersonId] = useState<number | null>(null);
  const cast = (credits.data?.cast ?? []).slice(0, 15);

  if (credits.isLoading) return null;
  if (cast.length === 0) return null;

  return (
    <div className="cast-section">
      <div className="cast-heading">
        <strong>Cast</strong>
        {credits.data?.crew?.length ? <span className="small dim">{credits.data.crew.length} crew</span> : null}
      </div>
      <div className="cast-row">
        {cast.map((member) => (
          <button
            key={`${member.tmdbPersonId ?? member.name}-${member.order}`}
            className={`cast-card ${member.tmdbPersonId ? "" : "unlinked"}`}
            onClick={() =>
              member.tmdbPersonId
                ? setPersonId(member.tmdbPersonId)
                : navigate(`/discover?tab=person&q=${encodeURIComponent(member.name)}`)
            }
            title={member.tmdbPersonId ? `Open ${member.name}` : `Search for ${member.name}`}
          >
            <Avatar name={member.name} url={member.profileUrl} size={64} />
            <span className="cast-name truncate">{member.name}</span>
            {member.character && <span className="cast-role truncate">{member.character}</span>}
            {!member.tmdbPersonId && <span className="cast-search">Search</span>}
          </button>
        ))}
      </div>
      {personId !== null && <PersonModal tmdbId={personId} onClose={() => setPersonId(null)} canManage={canManage} canRequest={canRequest} />}
    </div>
  );
}

interface Recommendation {
  provider: string;
  ids: { tmdb?: number; tvdb?: number; imdb?: string };
  title: string;
  year?: number;
  poster?: string;
  kind: string;
}

export interface TitleResult {
  provider?: string;
  ids: { tmdb?: number; tvdb?: number; imdb?: string };
  title: string;
  year?: number;
  poster?: string;
  overview?: string;
  kind: string;
  inLibrary?: boolean;
  libraryItemId?: string | null;
}

interface TitleDetailsResponse {
  item: {
    title: string;
    year?: number;
    overview?: string;
    runtimeMinutes?: number;
    genres: string[];
    rating?: number;
    votes?: number;
    certification?: string;
    seasons?: number;
    episodeCount?: number;
    status?: string;
    images: { url: string; type: string }[];
  };
  credits: { cast: CastMember[] } | null;
  inLibrary?: boolean;
  libraryItemId?: string | null;
}

function runtimeLabel(minutes?: number): string {
  if (!minutes) return "";
  if (minutes < 60) return `${minutes} min`;
  return `${Math.floor(minutes / 60)}h ${minutes % 60}m`;
}

/**
 * Details-first title sheet used by every browsing surface. Admins can add the
 * title; anyone with request access can request it from the same sheet.
 */
export function TitleDetailsModal({
  result,
  canManage = false,
  canRequest = false,
  onClose,
  onAdded,
}: {
  result: TitleResult;
  canManage?: boolean;
  canRequest?: boolean;
  onClose: () => void;
  onAdded?: () => void;
}) {
  const kind: "movie" | "series" | "anime" =
    result.kind === "movie" ? "movie" : result.kind === "anime" ? "anime" : "series";
  const params = new URLSearchParams({ kind });
  if (result.ids.tmdb) params.set("tmdbId", String(result.ids.tmdb));
  if (result.ids.tvdb) params.set("tvdbId", String(result.ids.tvdb));
  if (result.ids.imdb) params.set("imdbId", result.ids.imdb);
  const details = useApi<TitleDetailsResponse>(
    ["title-details", kind, result.ids.tmdb, result.ids.tvdb, result.ids.imdb],
    `/discover/details?${params.toString()}`,
  );
  const [adding, setAdding] = useState(false);
  const [requesting, setRequesting] = useState(false);
  const item = details.data?.item;
  const poster = item?.images.find((image) => image.type === "poster")?.url ?? result.poster;
  const title = item?.title ?? result.title;
  const year = item?.year ?? result.year;
  const overview = item?.overview ?? result.overview;
  // The details endpoint checks the whole library, so surfaces like "More like
  // this" (which have no ownership flag) still show the right action.
  const inLibrary = details.data?.inLibrary ?? result.inLibrary;
  const libraryItemId = details.data?.libraryItemId ?? result.libraryItemId;
  // Non-admins have no library search of their own, so reuse their request list
  // to show "Requested" instead of offering a duplicate request.
  const ownRequests = useApi<{ requests: { tmdbId: number | null; imdbId: string | null; status: string }[] }>(
    ["requests"],
    canRequest && !canManage ? "/requests" : null,
  );
  const activeRequest = ownRequests.data?.requests.find(
    (request) =>
      (request.status === "pending" || request.status === "approved" || request.status === "available") &&
      ((!!result.ids.tmdb && request.tmdbId === result.ids.tmdb) || (!!result.ids.imdb && request.imdbId === result.ids.imdb)),
  );
  const openLibrary = () => {
    if (libraryItemId) navigate(`/${kind === "movie" ? "movies" : kind === "anime" ? "anime" : "series"}/${libraryItemId}`);
    onClose();
  };

  return (
    <>
      <Modal
        title={title}
        onClose={onClose}
        wide
        footer={
          <>
            <button className="btn" onClick={onClose}>Close</button>
            {canManage && (inLibrary ? (
              <button className="btn" onClick={openLibrary}>
                Open in library
              </button>
            ) : (
              <button className="btn primary" onClick={() => setAdding(true)}>
                Add to library
              </button>
            ))}
            {!canManage && canRequest && (inLibrary ? (
              <button className="btn" onClick={openLibrary}>
                Open in library
              </button>
            ) : activeRequest ? (
              <button className="btn" disabled>
                {activeRequest.status === "available" ? "Available" : "Requested"}
              </button>
            ) : (
              <button className="btn primary" onClick={() => setRequesting(true)}>
                Request
              </button>
            ))}
          </>
        }
      >
        {details.isLoading ? (
          <Loading rows={4} />
        ) : details.isError ? (
          <Empty title="Could not load details">{(details.error as Error).message}</Empty>
        ) : (
          <div className="col" style={{ gap: 16 }}>
            <div className="row" style={{ alignItems: "flex-start", gap: 18 }}>
              {poster ? (
                <img src={poster} alt="" style={{ width: 130, borderRadius: 8, boxShadow: "var(--shadow-2)" }} />
              ) : (
                <div style={{ width: 130, height: 195, borderRadius: 8, background: "var(--surface-2)" }} />
              )}
              <div className="col" style={{ gap: 6, minWidth: 0 }}>
                <div className="row" style={{ gap: 6, flexWrap: "wrap", alignItems: "baseline" }}>
                  <strong style={{ fontSize: 18 }}>{title}</strong>
                  {year ? <span className="dim">({year})</span> : null}
                </div>
                <div className="row" style={{ gap: 6, flexWrap: "wrap" }}>
                  {item?.certification && <Badge>{item.certification}</Badge>}
                  {item?.runtimeMinutes ? <Badge>{runtimeLabel(item.runtimeMinutes)}</Badge> : null}
                  {kind !== "movie" && item?.seasons ? <Badge>{item.seasons} season{item.seasons === 1 ? "" : "s"}</Badge> : null}
                  {kind !== "movie" && item?.episodeCount ? <Badge>{item.episodeCount} episodes</Badge> : null}
                  {item?.rating ? <Badge tone="ok">{item.rating.toFixed(1)} TMDB</Badge> : null}
                  {item?.status && <Badge>{item.status}</Badge>}
                </div>
                {item?.genres?.length ? (
                  <div className="row" style={{ gap: 5, flexWrap: "wrap", marginTop: 2 }}>
                    {item.genres.slice(0, 5).map((genre) => <Badge key={genre}>{genre}</Badge>)}
                  </div>
                ) : null}
                {overview && <p className="small muted" style={{ marginTop: 8, maxWidth: 680 }}>{overview}</p>}
              </div>
            </div>
            {details.data?.credits?.cast?.length ? (
              <div className="cast-section">
                <div className="cast-heading"><strong>Cast</strong></div>
                <div className="cast-row">
                  {details.data.credits.cast.slice(0, 12).map((member) => (
                    <div key={`${member.tmdbPersonId ?? member.name}-${member.order}`} className="cast-card" style={{ flexBasis: 100, width: 100, cursor: "default" }}>
                      <Avatar name={member.name} url={member.profileUrl} size={64} />
                      <span className="cast-name truncate">{member.name}</span>
                      {member.character && <span className="cast-role truncate">{member.character}</span>}
                    </div>
                  ))}
                </div>
              </div>
            ) : null}
          </div>
        )}
      </Modal>
      {canManage && adding && (
        <AddItemModal
          kind={kind}
          initial={{
            provider: result.provider ?? "tmdb",
            ids: result.ids,
            title,
            year,
            poster,
            overview,
            kind,
          }}
          onClose={() => setAdding(false)}
          onAdded={() => {
            onAdded?.();
            onClose();
          }}
        />
      )}
      {!canManage && canRequest && requesting && (
        <RequestModal
          result={{ provider: result.provider, ids: result.ids, title, year, poster, overview, kind }}
          kind={kind}
          onClose={() => setRequesting(false)}
          onRequested={() => {
            setRequesting(false);
            onAdded?.();
            onClose();
          }}
        />
      )}
    </>
  );
}

export function RecommendationsSection({ itemId, canManage = true, canRequest = false }: { itemId: string; canManage?: boolean; canRequest?: boolean }) {
  const recs = useApi<Recommendation[]>(["recommendations", itemId], `/library/${itemId}/recommendations`);
  const [details, setDetails] = useState<Recommendation | null>(null);
  if (!recs.data || recs.data.length === 0) return null;
  return (
    <div className="cast-section">
      <div className="cast-heading"><strong>More like this</strong></div>
      <div className="cast-row">
        {recs.data.slice(0, 15).map((rec) => (
          <button
            key={`${rec.ids.tmdb ?? rec.ids.tvdb}-${rec.title}`}
            className="cast-card"
            style={{ flexBasis: 100, width: 100 }}
            onClick={() => setDetails(rec)}
            title={`View ${rec.title}`}
          >
            {rec.poster ? <img src={rec.poster} alt="" loading="lazy" style={{ width: 84, aspectRatio: "2 / 3", objectFit: "cover", borderRadius: 6 }} /> : <span className="person-credit-placeholder">{rec.title}</span>}
            <span className="cast-name truncate">{rec.title}</span>
            <span className="cast-role">{rec.year ?? ""}</span>
          </button>
        ))}
      </div>
      {details && <TitleDetailsModal result={details} canManage={canManage} canRequest={canRequest} onClose={() => setDetails(null)} />}
    </div>
  );
}

export function PersonModal({ tmdbId, onClose, canManage = true, canRequest = false }: { tmdbId: number; onClose: () => void; canManage?: boolean; canRequest?: boolean }) {
  const query = useApi<PersonDetails>(["person", tmdbId], `/people/${tmdbId}`);
  const queryClient = useQueryClient();
  const [expanded, setExpanded] = useState(false);
  const [showAll, setShowAll] = useState<Record<string, boolean>>({});
  const [details, setDetails] = useState<PersonCredit | null>(null);
  const person = query.data;

  const sections = useMemo(
    () => [
      { id: "movies", label: "Movies", credits: person?.movies ?? [] },
      { id: "shows", label: "Shows", credits: person?.shows ?? [] },
    ],
    [person],
  );

  const openCredit = (credit: PersonCredit) => {
    if (credit.inLibrary && credit.libraryItemId) {
      navigate(`/${credit.libraryKind === "movie" ? "movies" : credit.libraryKind === "anime" ? "anime" : "series"}/${credit.libraryItemId}`);
      onClose();
      return;
    }
    setDetails(credit);
  };

  return (
    <>
      <Modal
        title={person?.name ?? "Person"}
        onClose={onClose}
        wide
        footer={<button className="btn" onClick={onClose}>Close</button>}
      >
        {query.isLoading && <Loading rows={4} />}
        {query.isError && <Empty title="Could not load this person">{(query.error as Error).message}</Empty>}
        {person && (
          <div className="person-detail">
            <div className="person-head">
              <Avatar name={person.name} url={person.profileUrl} size={96} />
              <div className="col" style={{ gap: 4, minWidth: 0 }}>
                <div className="person-name">{person.name}</div>
                <div className="small muted">
                  {[person.knownForDepartment, person.birthday?.slice(0, 4) ? `Born ${person.birthday}` : null, person.placeOfBirth]
                    .filter(Boolean)
                    .join(" · ")}
                </div>
                <div className="row small" style={{ gap: 8, marginTop: 2 }}>
                  <Badge>{person.movies.length + person.shows.length} credits</Badge>
                  <Badge tone="ok">{person.movies.filter((c) => c.inLibrary).length + person.shows.filter((c) => c.inLibrary).length} in library</Badge>
                </div>
              </div>
            </div>
            {person.biography && (
              <div className="person-bio">
                <p className={expanded ? "" : "clamp"}>{person.biography}</p>
                {person.biography.length > 240 && (
                  <button className="btn sm ghost" onClick={() => setExpanded((value) => !value)}>{expanded ? "Show less" : "Read more"}</button>
                )}
              </div>
            )}
            {sections.filter((section) => section.credits.length > 0).map((section) => (
              <Panel key={section.id} title={`${section.label} (${section.credits.length})`} flush>
                <div className="person-credits">
                  {(showAll[section.id] ? section.credits : section.credits.slice(0, 12)).map((credit) => (
                    <button key={`${credit.mediaType}-${credit.tmdbId}`} className="person-credit" onClick={() => openCredit(credit)} title={credit.title}>
                      {credit.poster ? <img src={credit.poster} alt="" loading="lazy" /> : <span className="person-credit-placeholder">{credit.title}</span>}
                      <span className="person-credit-title truncate">{credit.title}</span>
                      <span className="person-credit-sub truncate">{[credit.year, credit.character].filter(Boolean).join(" · ")}</span>
                      {credit.inLibrary && <span className="person-credit-owned">In library</span>}
                    </button>
                  ))}
                </div>
                {section.credits.length > 12 && !showAll[section.id] && (
                  <div className="row" style={{ justifyContent: "center", padding: "0 12px 12px" }}>
                    <button className="btn sm" onClick={() => setShowAll((current) => ({ ...current, [section.id]: true }))}>
                      Show all {section.credits.length}
                    </button>
                  </div>
                )}
              </Panel>
            ))}
          </div>
        )}
      </Modal>
      {details && (
        <TitleDetailsModal
          result={{
            provider: "tmdb",
            ids: { tmdb: details.tmdbId },
            title: details.title,
            year: details.year,
            poster: details.poster,
            kind: details.mediaType,
          }}
          canManage={canManage}
          canRequest={canRequest}
          onClose={() => setDetails(null)}
          onAdded={() => void queryClient.invalidateQueries({ queryKey: ["person", tmdbId] })}
        />
      )}
    </>
  );
}
