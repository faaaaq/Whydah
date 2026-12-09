import { httpRequest } from "../lib/http.js";
import { normalizeSortTitle } from "../lib/sort-title.js";
import type {
  EpisodeMetadata,
  ExternalIds,
  MetadataItem,
  MetadataKind,
  MetadataCapability,
  MetadataProvider,
  SearchResult,
} from "./types.js";

const BASE = "https://api4.thetvdb.com/v4";
const ART = "https://artworks.thetvdb.com/banners";

interface TvdbSeries {
  id: number;
  name: string;
  slug?: string;
  overview?: string;
  year?: string;
  image?: string;
  status?: { name: string };
  genres?: { name: string }[];
  firstAired?: string;
  averageRuntime?: number;
  score?: number;
  remoteIds?: { id: string; type: number; sourceName: string }[];
  seasons?: { number: number; id: number; type: { id: number; name: string } }[];
  artworks?: { image: string; type: number; language?: string }[];
  aliases?: { name: string; language?: string }[];
}

/**
 * TVDB v4 adapter. Bearer token is cached until expiry. Capabilities: series,
 * episodes, search. Used as a failover/verification provider for TV and anime
 * where TVDB season numbering differs from TMDB.
 */
export class TvdbProvider implements MetadataProvider {
  id = "tvdb";
  version = "1.0.0";
  label = "TheTVDB";
  defaultPriority = 20;
  capabilities: MetadataCapability[] = ["search", "series", "episodes"];

  private token: { value: string; expiresAt: number } | null = null;

  constructor(private readonly apiKey: string) {}

  private async auth(): Promise<string> {
    if (this.token && this.token.expiresAt > Date.now()) return this.token.value;
    const res = await httpRequest<{ data: { token: string } }>(`${BASE}/login`, {
      method: "POST",
      body: { apikey: this.apiKey },
      timeoutMs: 20_000,
    });
    this.token = { value: res.data.data.token, expiresAt: Date.now() + 20 * 24 * 3600 * 1000 };
    return this.token.value;
  }

  private async get<T>(path: string, query?: Record<string, string | number>, signal?: AbortSignal): Promise<T> {
    const token = await this.auth();
    const res = await httpRequest<T>(`${BASE}${path}`, {
      headers: { authorization: `Bearer ${token}` },
      query,
      signal,
      timeoutMs: 20_000,
    });
    return res.data;
  }

  async search(query: string, kind: MetadataKind, signal?: AbortSignal): Promise<SearchResult[]> {
    const data = await this.get<{ data: { tvSeries?: { id: number; name: string; year?: string; image?: string; overview?: string; translations?: unknown[] }[] }[] }>(
      `/search?type=${kind === "movie" ? "movie" : "series"}&query=${encodeURIComponent(query)}`,
      undefined,
      signal,
    );
    const results = Array.isArray(data.data) ? data.data.flatMap((d) => d.tvSeries ?? []) : [];
    return results.map((s) => ({
      provider: this.id,
      ids: { tvdb: s.id },
      title: s.name,
      year: s.year ? Number(s.year) : undefined,
      overview: s.overview,
      poster: s.image ? (s.image.startsWith("http") ? s.image : `${ART}${s.image}`) : undefined,
      kind,
    }));
  }

  async getMovie(): Promise<MetadataItem | null> {
    // TVDB is not used for movies; TMDB is authoritative there.
    return null;
  }

  async getSeries(ids: ExternalIds, signal?: AbortSignal): Promise<MetadataItem | null> {
    if (!ids.tvdb) return null;
    const data = await this.get<{ data: TvdbSeries }>(`/series/${ids.tvdb}/extended`, { meta: "translations" }, signal);
    const s = data.data;
    const remote = s.remoteIds ?? [];
    const imdb = remote.find((r) => r.sourceName?.toLowerCase() === "imdb");
    return {
      provider: this.id,
      kind: "series",
      ids: { tvdb: s.id, imdb: imdb?.id, anidb: findAnidb(remote) },
      title: s.name,
      sortTitle: normalizeSortTitle(s.name),
      alternateTitles: (s.aliases ?? []).map((a) => ({ title: a.name, language: a.language })),
      year: s.year ? Number(s.year) : undefined,
      status: s.status?.name,
      overview: s.overview,
      runtimeMinutes: s.averageRuntime,
      genres: (s.genres ?? []).map((g) => g.name),
      rating: s.score,
      firstAirDate: s.firstAired,
      seasons: s.seasons?.filter((x) => x.type?.id === 1).length,
      images: [
        ...(s.image ? [{ url: s.image.startsWith("http") ? s.image : `${ART}${s.image}`, type: "poster" as const }] : []),
        ...(s.artworks ?? [])
          .filter((a) => a.type === 3 || a.type === 2)
          .slice(0, 4)
          .map((a) => ({ url: a.image.startsWith("http") ? a.image : `${ART}${a.image}`, type: a.type === 3 ? ("fanart" as const) : ("poster" as const), language: a.language })),
      ],
    };
  }

  async getEpisodes(ids: ExternalIds, season: number, signal?: AbortSignal): Promise<EpisodeMetadata[]> {
    if (!ids.tvdb) return [];
    const data = await this.get<{ data: { episodes: { id: number; number: number; seasonNumber: number; name: string; overview?: string; aired?: string; runtime?: number; absoluteNumber?: number; image?: string }[] } }>(
      `/series/${ids.tvdb}/episodes/default`,
      { season: String(season) },
      signal,
    );
    return (data.data?.episodes ?? [])
      .filter((e) => e.seasonNumber === season)
      .map((e) => ({
        provider: this.id,
        ids: { tvdb: e.id },
        season: e.seasonNumber,
        episode: e.number,
        absolute: e.absoluteNumber ?? undefined,
        title: e.name,
        overview: e.overview,
        airDate: e.aired || undefined,
        runtimeMinutes: e.runtime,
        images: e.image ? [{ url: `${ART}${e.image}`, type: "thumb" }] : [],
      }));
  }
}

function findAnidb(remote: { id: string; type: number; sourceName: string }[]): number | undefined {
  const hit = remote.find((r) => r.sourceName?.toLowerCase() === "anidb");
  return hit ? Number(hit.id) : undefined;
}
