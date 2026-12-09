import { httpRequest } from "../lib/http.js";
import { WhydahError } from "../lib/errors.js";
import { normalizeSortTitle } from "../lib/sort-title.js";
import type {
  CastMember,
  CrewMember,
  EpisodeMetadata,
  ExternalIds,
  ImageRef,
  MetadataCollection,
  MetadataItem,
  MetadataKind,
  MetadataCapability,
  MetadataProvider,
  MovieReleaseDates,
  PersonCredit,
  PersonDetails,
  PersonSearchResult,
  SearchResult,
  TitleCredits,
} from "./types.js";

const BASE = "https://api.themoviedb.org/3";
const IMG = "https://image.tmdb.org/t/p";

interface TmdbMovie {
  id: number;
  imdb_id?: string | null;
  title: string;
  original_title?: string;
  release_date?: string;
  overview?: string;
  runtime?: number | null;
  status?: string;
  genres?: { name: string }[];
  production_companies?: { name: string }[];
  vote_average?: number;
  vote_count?: number;
  poster_path?: string | null;
  backdrop_path?: string | null;
  images?: {
    posters?: { file_path: string; iso_639_1?: string | null; width?: number; height?: number }[];
    backdrops?: { file_path: string; width?: number; height?: number }[];
  };
  alternative_titles?: { titles: { title: string; iso_3166_1?: string }[] };
  external_ids?: { imdb_id?: string | null; tvdb_id?: number | null };
  release_dates?: { results: { iso_3166_1: string; release_dates: { release_date?: string; type: number }[] }[] };
  popularity?: number;
  belongs_to_collection?: { id: number; name: string; poster_path?: string | null; backdrop_path?: string | null } | null;
}

interface TmdbCollection {
  id: number;
  name: string;
  overview?: string;
  poster_path?: string | null;
  backdrop_path?: string | null;
  parts?: TmdbMovie[];
}

interface TmdbSeries {
  id: number;
  name: string;
  original_name?: string;
  first_air_date?: string;
  overview?: string;
  status?: string;
  number_of_seasons?: number;
  number_of_episodes?: number;
  genres?: { name: string }[];
  networks?: { name: string }[];
  production_companies?: { name: string }[];
  vote_average?: number;
  vote_count?: number;
  poster_path?: string | null;
  backdrop_path?: string | null;
  seasons?: { season_number: number; episode_count: number }[];
  images?: {
    posters?: { file_path: string; iso_639_1?: string | null; width?: number; height?: number }[];
    backdrops?: { file_path: string; width?: number; height?: number }[];
  };
  alternative_titles?: { results: { title: string; iso_3166_1?: string }[] };
  external_ids?: { tvdb_id?: number | null; imdb_id?: string | null };
  popularity?: number;
}

interface TmdbCreditsCast {
  id: number;
  name: string;
  character?: string;
  order?: number;
  profile_path?: string | null;
}

interface TmdbCreditsCrew {
  id: number;
  name: string;
  job?: string;
  department?: string;
  profile_path?: string | null;
}

interface TmdbAggregateCast {
  id: number;
  name: string;
  roles?: { character?: string }[];
  order?: number;
  profile_path?: string | null;
}

interface TmdbAggregateCrew {
  id: number;
  name: string;
  jobs?: { job?: string }[];
  department?: string;
  profile_path?: string | null;
}

interface TmdbPersonSearch {
  id: number;
  name: string;
  profile_path?: string | null;
  known_for_department?: string;
  known_for?: { title?: string; name?: string }[];
  popularity?: number;
}

interface TmdbCombinedCredit {
  id: number;
  media_type: "movie" | "tv";
  title?: string;
  name?: string;
  release_date?: string;
  first_air_date?: string;
  character?: string;
  vote_count?: number;
  poster_path?: string | null;
  genre_ids?: number[];
}

interface TmdbPerson {
  id: number;
  name: string;
  biography?: string;
  birthday?: string | null;
  deathday?: string | null;
  place_of_birth?: string | null;
  known_for_department?: string;
  profile_path?: string | null;
  popularity?: number;
  combined_credits?: { cast?: TmdbCombinedCredit[] };
}

/**
 * TMDB adapter. Rate limiting, caching and retries are handled by the
 * MetadataService — this adapter only maps provider payloads to the canonical
 * model. Requests carry `append_to_response` so one call returns ids, images
 * and alternate titles.
 */
export class TmdbProvider implements MetadataProvider {
  id = "tmdb";
  version = "1.0.0";
  label = "TMDB";
  defaultPriority = 10;
  capabilities: MetadataCapability[] = ["search", "movie", "series", "episodes", "trending", "discover", "credits", "people"];
  constructor(private readonly apiKey: string) {}

  private async get<T>(path: string, query: Record<string, string | number | undefined> = {}, signal?: AbortSignal): Promise<T> {
    if (!this.apiKey) throw new WhydahError("tmdb_no_key", "TMDB API key is not configured", { status: 400 });
    // TMDB accepts either a v3 API key (?api_key=) or a v4 read access token
    // (Authorization: Bearer …). Tokens are JWTs, so detect them by shape.
    const isBearer = this.apiKey.startsWith("eyJ");
    const res = await httpRequest<T>(`${BASE}${path}`, {
      query: { ...(isBearer ? {} : { api_key: this.apiKey }), language: "en-US", ...query },
      headers: isBearer ? { authorization: `Bearer ${this.apiKey}` } : undefined,
      signal,
      timeoutMs: 20_000,
    });
    return res.data;
  }

  async search(query: string, kind: MetadataKind, signal?: AbortSignal): Promise<SearchResult[]> {
    const endpoint = kind === "movie" ? "/search/movie" : "/search/tv";
    const data = await this.get<{ results: (TmdbMovie | TmdbSeries)[] }>(endpoint, { query, include_adult: "false" }, signal);
    return (data.results ?? []).map((r) => this.toSearch(r, kind));
  }

  async getMovie(ids: ExternalIds, signal?: AbortSignal): Promise<MetadataItem | null> {
    if (!ids.tmdb) {
      if (!ids.imdb) return null;
      const found = await this.get<{ movie_results: { id: number }[] }>("/find/" + encodeURIComponent(ids.imdb), { external_source: "imdb_id" }, signal);
      const tmdbId = found.movie_results?.[0]?.id;
      if (!tmdbId) return null;
      ids = { ...ids, tmdb: tmdbId };
    }
    const m = await this.get<TmdbMovie>(
      `/movie/${ids.tmdb}`,
      { append_to_response: "images,alternative_titles,external_ids,release_dates", include_image_language: "en,null" },
      signal,
    );
    return {
      provider: this.id,
      kind: "movie",
      ids: { tmdb: m.id, imdb: m.imdb_id ?? m.external_ids?.imdb_id ?? ids.imdb ?? undefined },
      title: m.title,
      originalTitle: m.original_title,
      sortTitle: normalizeSortTitle(m.title),
      alternateTitles: (m.alternative_titles?.titles ?? []).map((t) => ({ title: t.title, language: t.iso_3166_1 })),
      year: yearOf(m.release_date),
      status: m.status,
      overview: m.overview,
      runtimeMinutes: m.runtime ?? undefined,
      genres: (m.genres ?? []).map((g) => g.name),
      studios: (m.production_companies ?? []).map((c) => c.name),
      rating: m.vote_average,
      votes: m.vote_count,
      releaseDate: m.release_date,
      releaseDates: pickMovieReleaseDates(m.release_dates) ?? undefined,
      images: this.images(m.poster_path, m.backdrop_path, m.images),
      collection: m.belongs_to_collection
        ? {
            id: m.belongs_to_collection.id,
            name: m.belongs_to_collection.name,
            poster: m.belongs_to_collection.poster_path ? `${IMG}/w500${m.belongs_to_collection.poster_path}` : undefined,
            backdrop: m.belongs_to_collection.backdrop_path ? `${IMG}/w1280${m.belongs_to_collection.backdrop_path}` : undefined,
          }
        : undefined,
    };
  }

  async getCollection(collectionId: number, signal?: AbortSignal): Promise<MetadataCollection | null> {
    const data = await this.get<TmdbCollection>(`/collection/${collectionId}`, {}, signal);
    if (!data?.id) return null;
    const parts = (data.parts ?? [])
      .map((part) => ({
        tmdbId: part.id,
        title: part.title,
        year: yearOf(part.release_date),
        poster: part.poster_path ? `${IMG}/w500${part.poster_path}` : undefined,
        overview: part.overview,
        rating: part.vote_average,
        votes: part.vote_count,
      }))
      .sort((a, b) => (a.year ?? 0) - (b.year ?? 0) || a.title.localeCompare(b.title));
    return {
      id: data.id,
      name: data.name,
      overview: data.overview,
      poster: data.poster_path ? `${IMG}/w500${data.poster_path}` : undefined,
      backdrop: data.backdrop_path ? `${IMG}/w1280${data.backdrop_path}` : undefined,
      parts,
    };
  }

  async getMovieReleaseDates(ids: ExternalIds, signal?: AbortSignal): Promise<MovieReleaseDates | null> {
    let tmdb = ids.tmdb;
    if (!tmdb && ids.imdb) {
      const found = await this.get<{ movie_results: { id: number }[] }>("/find/" + encodeURIComponent(ids.imdb), { external_source: "imdb_id" }, signal);
      tmdb = found.movie_results?.[0]?.id;
    }
    if (!tmdb) return null;
    const data = await this.get<{ results: { iso_3166_1: string; release_dates: { release_date?: string; type: number }[] }[] }>(
      `/movie/${tmdb}/release_dates`,
      {},
      signal,
    );
    return pickMovieReleaseDates(data);
  }

  async getSeries(ids: ExternalIds, signal?: AbortSignal): Promise<MetadataItem | null> {
    if (!ids.tmdb) {
      let tmdbId: number | undefined;
      if (ids.imdb) {
        const found = await this.get<{ tv_results: { id: number }[] }>(`/find/${encodeURIComponent(ids.imdb)}`, { external_source: "imdb_id" }, signal);
        tmdbId = found.tv_results?.[0]?.id;
      }
      if (!tmdbId && ids.tvdb) {
        const found = await this.get<{ tv_results: { id: number }[] }>(`/find/tvdb-${ids.tvdb}`, { external_source: "tvdb_id" }, signal);
        tmdbId = found.tv_results?.[0]?.id;
      }
      if (!tmdbId) return null;
      ids = { ...ids, tmdb: tmdbId };
    }
    const s = await this.get<TmdbSeries>(
      `/tv/${ids.tmdb}`,
      { append_to_response: "images,alternative_titles,external_ids", include_image_language: "en,null" },
      signal,
    );
    return {
      provider: this.id,
      kind: "series",
      ids: { tmdb: s.id, tvdb: s.external_ids?.tvdb_id ?? ids.tvdb, imdb: s.external_ids?.imdb_id ?? undefined },
      title: s.name,
      originalTitle: s.original_name,
      sortTitle: normalizeSortTitle(s.name),
      alternateTitles: (s.alternative_titles?.results ?? []).map((t) => ({ title: t.title, language: t.iso_3166_1 })),
      year: yearOf(s.first_air_date),
      status: s.status,
      overview: s.overview,
      genres: (s.genres ?? []).map((g) => g.name),
      networks: (s.networks ?? []).map((n) => n.name),
      studios: (s.production_companies ?? []).map((c) => c.name),
      rating: s.vote_average,
      votes: s.vote_count,
      firstAirDate: s.first_air_date,
      seasons: s.number_of_seasons,
      episodeCount: s.number_of_episodes,
      images: this.images(s.poster_path, s.backdrop_path, s.images),
    };
  }

  async getEpisodes(ids: ExternalIds, season: number, signal?: AbortSignal): Promise<EpisodeMetadata[]> {
    if (!ids.tmdb) return [];
    const data = await this.get<{
      episodes: { episode_number: number; season_number: number; name: string; overview?: string; air_date?: string; runtime?: number; still_path?: string | null }[];
    }>(`/tv/${ids.tmdb}/season/${season}`, {}, signal);
    return (data.episodes ?? []).map((e) => ({
      provider: this.id,
      ids: { tmdb: ids.tmdb },
      season: e.season_number,
      episode: e.episode_number,
      title: e.name,
      overview: e.overview,
      airDate: e.air_date || undefined,
      runtimeMinutes: e.runtime ?? undefined,
      images: e.still_path ? [{ url: `${IMG}/w300${e.still_path}`, type: "thumb" }] : [],
    }));
  }

  async trending(kind: MetadataKind, window: "day" | "week", signal?: AbortSignal): Promise<SearchResult[]> {
    const data = await this.get<{ results: (TmdbMovie | TmdbSeries)[] }>(`/trending/${kind === "movie" ? "movie" : "tv"}/${window}`, {}, signal);
    return (data.results ?? []).map((r) => this.toSearch(r, kind));
  }

  async popular(kind: MetadataKind, signal?: AbortSignal): Promise<SearchResult[]> {
    const data = await this.get<{ results: (TmdbMovie | TmdbSeries)[] }>(`/${kind === "movie" ? "movie" : "tv"}/popular`, {}, signal);
    return (data.results ?? []).map((r) => this.toSearch(r, kind));
  }

  async discover(params: Record<string, string>, signal?: AbortSignal): Promise<SearchResult[]> {
    const kind = params.mediaType === "movie" ? "movie" : "series";
    const { mediaType: _mt, ...rest } = params;
    const data = await this.get<{ results: (TmdbMovie | TmdbSeries)[] }>(`/discover/${kind === "movie" ? "movie" : "tv"}`, rest, signal);
    return (data.results ?? []).map((r) => this.toSearch(r, kind));
  }

  async recommendations(ids: ExternalIds, kind: MetadataKind, signal?: AbortSignal): Promise<SearchResult[]> {
    const tmdbId = await this.resolveTmdbId(ids, kind, signal);
    if (!tmdbId) return [];
    const media = kind === "movie" ? "movie" : "tv";
    const data = await this.get<{ results: (TmdbMovie | TmdbSeries)[] }>(`/${media}/${tmdbId}/recommendations`, {}, signal);
    const results = (data.results ?? []).map((r) => this.toSearch(r, kind));
    if (results.length > 0) return results;
    const similar = await this.get<{ results: (TmdbMovie | TmdbSeries)[] }>(`/${media}/${tmdbId}/similar`, {}, signal);
    return (similar.results ?? []).map((r) => this.toSearch(r, kind));
  }

  async getArtwork(ids: ExternalIds, kind: MetadataKind, signal?: AbortSignal): Promise<ImageRef[]> {
    const tmdbId = await this.resolveTmdbId(ids, kind, signal);
    if (!tmdbId) return [];
    const media = kind === "movie" ? "movie" : "tv";
    const data = await this.get<{
      posters?: { file_path: string; iso_639_1?: string | null; width?: number; height?: number }[];
      backdrops?: { file_path: string; iso_639_1?: string | null; width?: number; height?: number }[];
    }>(`/${media}/${tmdbId}/images`, { include_image_language: "en,null" }, signal);
    return [
      ...(data.posters ?? []).map((image) => ({
        url: `${IMG}/w500${image.file_path}`,
        type: "poster" as const,
        language: image.iso_639_1 ?? undefined,
        width: image.width,
        height: image.height,
      })),
      ...(data.backdrops ?? []).map((image) => ({
        url: `${IMG}/w1280${image.file_path}`,
        type: "fanart" as const,
        language: image.iso_639_1 ?? undefined,
        width: image.width,
        height: image.height,
      })),
    ];
  }

  private async resolveTmdbId(ids: ExternalIds, kind: MetadataKind, signal?: AbortSignal): Promise<number | null> {
    if (ids.tmdb) return ids.tmdb;
    if (ids.imdb) {
      const found = await this.get<{ movie_results: { id: number }[]; tv_results: { id: number }[] }>(
        `/find/${encodeURIComponent(ids.imdb)}`,
        { external_source: "imdb_id" },
        signal,
      );
      return (kind === "movie" ? found.movie_results?.[0]?.id : found.tv_results?.[0]?.id) ?? null;
    }
    if (kind !== "movie" && ids.tvdb) {
      const found = await this.get<{ tv_results: { id: number }[] }>(`/find/tvdb-${ids.tvdb}`, { external_source: "tvdb_id" }, signal);
      return found.tv_results?.[0]?.id ?? null;
    }
    return null;
  }

  async getCredits(ids: ExternalIds, kind: MetadataKind, signal?: AbortSignal): Promise<TitleCredits | null> {
    const tmdbId = await this.resolveTmdbId(ids, kind, signal);
    if (!tmdbId) return null;
    const profile = (path?: string | null) => (path ? `${IMG}/w185${path}` : undefined);
    if (kind === "movie") {
      const data = await this.get<{ cast?: TmdbCreditsCast[]; crew?: TmdbCreditsCrew[] }>(`/movie/${tmdbId}/credits`, {}, signal);
      const cast: CastMember[] = (data.cast ?? []).map((member, index) => ({
        tmdbPersonId: member.id,
        name: member.name,
        character: member.character || undefined,
        order: member.order ?? index,
        profileUrl: profile(member.profile_path),
      }));
      const crew: CrewMember[] = (data.crew ?? []).map((member) => ({
        tmdbPersonId: member.id,
        name: member.name,
        job: member.job ?? "",
        department: member.department,
        profileUrl: profile(member.profile_path),
      }));
      return { cast, crew };
    }
    const aggregate = await this.get<{ cast?: TmdbAggregateCast[]; crew?: TmdbAggregateCrew[] }>(`/tv/${tmdbId}/aggregate_credits`, {}, signal);
    if ((aggregate.cast ?? []).length === 0 && (aggregate.crew ?? []).length === 0) {
      const fallback = await this.get<{ cast?: TmdbCreditsCast[]; crew?: TmdbCreditsCrew[] }>(`/tv/${tmdbId}/credits`, {}, signal);
      return {
        cast: (fallback.cast ?? []).map((member, index) => ({
          tmdbPersonId: member.id,
          name: member.name,
          character: member.character || undefined,
          order: member.order ?? index,
          profileUrl: profile(member.profile_path),
        })),
        crew: (fallback.crew ?? []).map((member) => ({
          tmdbPersonId: member.id,
          name: member.name,
          job: member.job ?? "",
          department: member.department,
          profileUrl: profile(member.profile_path),
        })),
      };
    }
    const cast: CastMember[] = (aggregate.cast ?? []).map((member, index) => ({
      tmdbPersonId: member.id,
      name: member.name,
      character: (member.roles ?? []).map((role) => role.character).filter(Boolean).join(" / ") || undefined,
      order: member.order ?? index,
      profileUrl: profile(member.profile_path),
    }));
    const crew: CrewMember[] = (aggregate.crew ?? []).map((member) => ({
      tmdbPersonId: member.id,
      name: member.name,
      job: (member.jobs ?? []).map((job) => job.job).filter(Boolean).join(" / "),
      department: member.department,
      profileUrl: profile(member.profile_path),
    }));
    return { cast, crew };
  }

  async searchPeople(query: string, page: number, signal?: AbortSignal): Promise<PersonSearchResult[]> {
    const data = await this.get<{ results?: TmdbPersonSearch[] }>("/search/person", { query, page, include_adult: "false" }, signal);
    return (data.results ?? []).map((person) => this.toPersonSearch(person));
  }

  async popularPeople(page: number, signal?: AbortSignal): Promise<PersonSearchResult[]> {
    const data = await this.get<{ results?: TmdbPersonSearch[] }>("/person/popular", { page }, signal);
    return (data.results ?? [])
      .filter((person) => !(person as TmdbPersonSearch & { adult?: boolean }).adult)
      .map((person) => this.toPersonSearch(person));
  }

  async getPerson(tmdbId: number, signal?: AbortSignal): Promise<PersonDetails | null> {
    const person = await this.get<TmdbPerson>(`/person/${tmdbId}`, { append_to_response: "combined_credits" }, signal);
    if (!person) return null;
    const today = new Date().toISOString().slice(0, 10);
    const byKey = new Map<string, PersonCredit>();
    for (const credit of person.combined_credits?.cast ?? []) {
      if (credit.media_type !== "movie" && credit.media_type !== "tv") continue;
      if (credit.media_type === "tv" && (credit.genre_ids ?? []).some((genre) => genre === 10767 || genre === 10763)) continue;
      const mediaType = credit.media_type === "movie" ? "movie" : "series";
      const title = credit.title ?? credit.name;
      if (!title) continue;
      const key = `${mediaType}:${credit.id}`;
      const existing = byKey.get(key);
      if (existing) {
        if (credit.character && !existing.character?.split(" / ").includes(credit.character)) {
          existing.character = [existing.character, credit.character].filter(Boolean).join(" / ");
        }
        existing.voteCount = Math.max(existing.voteCount ?? 0, credit.vote_count ?? 0);
        continue;
      }
      const date = credit.release_date ?? credit.first_air_date ?? undefined;
      byKey.set(key, {
        tmdbId: credit.id,
        mediaType,
        title,
        year: date ? Number(date.slice(0, 4)) || undefined : undefined,
        character: credit.character || undefined,
        voteCount: credit.vote_count,
        releaseDate: date,
        poster: credit.poster_path ? `${IMG}/w342${credit.poster_path}` : undefined,
      });
    }
    const sortCredits = (items: PersonCredit[]) =>
      items.sort((a, b) => {
        const aReleased = !!a.releaseDate && a.releaseDate <= today;
        const bReleased = !!b.releaseDate && b.releaseDate <= today;
        if (aReleased !== bReleased) return aReleased ? -1 : 1;
        if ((b.voteCount ?? 0) !== (a.voteCount ?? 0)) return (b.voteCount ?? 0) - (a.voteCount ?? 0);
        return (b.releaseDate ?? "").localeCompare(a.releaseDate ?? "");
      });
    const all = [...byKey.values()];
    return {
      provider: this.id,
      tmdbId: person.id,
      name: person.name,
      biography: person.biography || undefined,
      birthday: person.birthday ?? undefined,
      deathday: person.deathday ?? undefined,
      placeOfBirth: person.place_of_birth ?? undefined,
      knownForDepartment: person.known_for_department,
      profileUrl: person.profile_path ? `${IMG}/w185${person.profile_path}` : undefined,
      popularity: person.popularity,
      movies: sortCredits(all.filter((credit) => credit.mediaType === "movie")),
      shows: sortCredits(all.filter((credit) => credit.mediaType === "series")),
    };
  }

  private toPersonSearch(person: TmdbPersonSearch): PersonSearchResult {
    return {
      provider: this.id,
      tmdbId: person.id,
      name: person.name,
      profileUrl: person.profile_path ? `${IMG}/w185${person.profile_path}` : undefined,
      knownForDepartment: person.known_for_department,
      knownFor: [...new Set((person.known_for ?? []).map((credit) => credit.title ?? credit.name).filter((title): title is string => !!title))],
      popularity: person.popularity,
    };
  }

  private toSearch(r: TmdbMovie | TmdbSeries, kind: MetadataKind): SearchResult {
    const isMovie = "title" in r;
    const title = isMovie ? (r as TmdbMovie).title : (r as TmdbSeries).name;
    const date = isMovie ? (r as TmdbMovie).release_date : (r as TmdbSeries).first_air_date;
    return {
      provider: this.id,
      ids: { tmdb: r.id },
      title,
      originalTitle: isMovie ? (r as TmdbMovie).original_title : (r as TmdbSeries).original_name,
      year: yearOf(date),
      overview: r.overview,
      poster: r.poster_path ? `${IMG}/w342${r.poster_path}` : undefined,
      kind,
      popularity: r.popularity,
    };
  }

  private images(
    poster: string | null | undefined,
    backdrop: string | null | undefined,
    images?: { posters?: { file_path: string; iso_639_1?: string | null; width?: number; height?: number }[]; backdrops?: { file_path: string; width?: number; height?: number }[] },
  ): ImageRef[] {
    const out: ImageRef[] = [];
    if (poster) out.push({ url: `${IMG}/w500${poster}`, type: "poster" });
    if (backdrop) out.push({ url: `${IMG}/w1280${backdrop}`, type: "fanart" });
    for (const p of images?.posters?.slice(0, 4) ?? []) {
      out.push({ url: `${IMG}/w500${p.file_path}`, type: "poster", language: p.iso_639_1 ?? undefined, width: p.width, height: p.height });
    }
    for (const b of images?.backdrops?.slice(0, 2) ?? []) {
      out.push({ url: `${IMG}/w1280${b.file_path}`, type: "fanart", width: b.width, height: b.height });
    }
    return out;
  }
}

function pickMovieReleaseDates(
  payload: { results: { iso_3166_1: string; release_dates: { release_date?: string; type: number }[] }[] } | undefined,
): MovieReleaseDates | null {
  const region = process.env.WHYDAH_RELEASE_REGION || "US";
  const results = payload?.results ?? [];
  const regional = results.find((r) => r.iso_3166_1 === region);
  const pick = (types: number[]): string | undefined => {
    const dates = (regional?.release_dates ?? [])
      .filter((d) => types.includes(d.type) && !!d.release_date)
      .map((d) => d.release_date!)
      .sort();
    if (dates[0]) return dates[0];
    const worldwide = results
      .flatMap((r) => r.release_dates ?? [])
      .filter((d) => types.includes(d.type) && !!d.release_date)
      .map((d) => d.release_date!)
      .sort();
    return worldwide[0];
  };
  const theatrical = pick([2, 3]);
  const digital = pick([4]);
  const physical = pick([5]);
  if (!theatrical && !digital && !physical) return null;
  return { theatrical, digital, physical };
}

function yearOf(date?: string): number | undefined {
  if (!date) return undefined;
  const y = Number(date.slice(0, 4));
  return Number.isFinite(y) && y > 1800 ? y : undefined;
}


