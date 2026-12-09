import type { AdapterBase } from "../providers/registry.js";

export type MetadataKind = "movie" | "series" | "anime";

export interface ImageRef {
  url: string;
  type: "poster" | "fanart" | "banner" | "logo" | "thumb" | "clearart";
  language?: string;
  width?: number;
  height?: number;
}

export interface ExternalIds {
  tmdb?: number;
  tvdb?: number;
  anidb?: number;
  imdb?: string;
  mal?: number;
  aniList?: number;
}

export interface MovieReleaseDates {
  theatrical?: string;
  digital?: string;
  physical?: string;
}

export interface MetadataItem {
  provider: string;
  kind: MetadataKind;
  ids: ExternalIds;
  title: string;
  originalTitle?: string;
  sortTitle?: string;
  alternateTitles: { title: string; language?: string }[];
  year?: number;
  status?: string;
  overview?: string;
  runtimeMinutes?: number;
  genres: string[];
  networks?: string[];
  studios?: string[];
  rating?: number;
  votes?: number;
  certification?: string;
  releaseDate?: string;
  /** Movie release windows (ISO dates), region-normalised by the provider. */
  releaseDates?: MovieReleaseDates;
  firstAirDate?: string;
  images: ImageRef[];
  /** Series only. */
  seasons?: number;
  episodeCount?: number;
  /** Anime-only hints (e.g. AniDB episode counts). */
  animeType?: string;
  /** TMDB movie franchise/collection this title belongs to. */
  collection?: { id: number; name: string; poster?: string; backdrop?: string };
}

export interface MetadataCollectionPart {
  tmdbId: number;
  title: string;
  year?: number;
  poster?: string;
  overview?: string;
  rating?: number;
  votes?: number;
}

/** A TMDB movie collection (franchise) and its ordered parts. */
export interface MetadataCollection {
  id: number;
  name: string;
  overview?: string;
  poster?: string;
  backdrop?: string;
  parts: MetadataCollectionPart[];
}

export interface EpisodeMetadata {
  provider: string;
  ids: ExternalIds;
  season: number;
  episode: number;
  absolute?: number;
  title: string;
  overview?: string;
  airDate?: string;
  runtimeMinutes?: number;
  images?: ImageRef[];
}

export interface SearchResult {
  provider: string;
  ids: ExternalIds;
  title: string;
  originalTitle?: string;
  year?: number;
  overview?: string;
  poster?: string;
  kind: MetadataKind;
  popularity?: number;
}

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
  /** Best-known first: released titles by vote count, then newest; unreleased last. */
  movies: PersonCredit[];
  shows: PersonCredit[];
}

export type MetadataCapability =
  | "search"
  | "movie"
  | "series"
  | "episodes"
  | "season"
  | "trending"
  | "discover"
  | "anime"
  | "credits"
  | "people";

export interface MetadataProvider extends AdapterBase {
  capabilities: MetadataCapability[];
  /** Metadata priority for failover (lower = preferred). */
  defaultPriority: number;
  search(query: string, kind: MetadataKind, signal?: AbortSignal): Promise<SearchResult[]>;
  getMovie(ids: ExternalIds, signal?: AbortSignal): Promise<MetadataItem | null>;
  getSeries(ids: ExternalIds, signal?: AbortSignal): Promise<MetadataItem | null>;
  /** Movie-only release windows; optional for providers without them. */
  getMovieReleaseDates?(ids: ExternalIds, signal?: AbortSignal): Promise<MovieReleaseDates | null>;
  getEpisodes(ids: ExternalIds, season: number, signal?: AbortSignal): Promise<EpisodeMetadata[]>;
  getSeason?(ids: ExternalIds, season: number, signal?: AbortSignal): Promise<{ episodes: EpisodeMetadata[] } | null>;
  trending?(kind: MetadataKind, window: "day" | "week", signal?: AbortSignal): Promise<SearchResult[]>;
  popular?(kind: MetadataKind, signal?: AbortSignal): Promise<SearchResult[]>;
  discover?(params: Record<string, string>, signal?: AbortSignal): Promise<SearchResult[]>;
  recommendations?(ids: ExternalIds, kind: MetadataKind, signal?: AbortSignal): Promise<SearchResult[]>;
  getArtwork?(ids: ExternalIds, kind: MetadataKind, signal?: AbortSignal): Promise<ImageRef[]>;
  getCredits?(ids: ExternalIds, kind: MetadataKind, signal?: AbortSignal): Promise<TitleCredits | null>;
  searchPeople?(query: string, page: number, signal?: AbortSignal): Promise<PersonSearchResult[]>;
  popularPeople?(page: number, signal?: AbortSignal): Promise<PersonSearchResult[]>;
  getPerson?(tmdbId: number, signal?: AbortSignal): Promise<PersonDetails | null>;
  getCollection?(collectionId: number, signal?: AbortSignal): Promise<MetadataCollection | null>;
}
