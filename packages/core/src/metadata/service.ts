import type { Db } from "../db/index.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import type { ProviderRegistry } from "../providers/registry.js";
import { HttpError } from "../lib/http.js";
import type {
  EpisodeMetadata,
  ExternalIds,
  MetadataCollection,
  MetadataItem,
  MetadataKind,
  MetadataProvider,
  MovieReleaseDates,
  PersonDetails,
  PersonSearchResult,
  SearchResult,
  TitleCredits,
} from "./types.js";

/**
 * Centralized metadata service (spec §10).
 *
 * All metadata traffic goes through here:
 *  - persistent cache with per-endpoint TTLs
 *  - in-flight request deduplication (one HTTP call per cache key)
 *  - per-provider priority queues + token-bucket rate limits
 *  - Retry-After / HTTP 429 handling with exponential backoff
 *  - circuit breaker with cooldown and half-open probe
 *  - provider failover and metric collection
 */

export type Priority =
  | "user" // 0 — interactive search
  | "import" // 1 — active import needs data now
  | "matching" // 2 — release matching
  | "newItem" // 3 — newly added media
  | "refresh" // 4 — scheduled refresh
  | "artwork" // 5
  | "maintenance"; // 6

const PRIORITY_WEIGHT: Record<Priority, number> = {
  user: 0,
  import: 1,
  matching: 2,
  newItem: 3,
  refresh: 4,
  artwork: 5,
  maintenance: 6,
};

export interface RateLimitConfig {
  /** Requests allowed per window. */
  requests: number;
  windowMs: number;
  concurrency: number;
  /** Backoff base for 429s (ms). */
  backoffBaseMs?: number;
}

export interface MetadataServiceOptions {
  db: Db;
  registry: ProviderRegistry<MetadataProvider>;
  logger: Logger;
  /** Per-provider config keyed by adapter id. */
  providers: () => Promise<
    {
      id: string;
      priority: number;
      enabled: boolean;
      rateLimit?: Partial<RateLimitConfig> | null;
    }[]
  >;
  ttlMinutes?: { search: number; item: number; trending: number; artwork: number };
  breaker?: { threshold: number; cooldownMs: number };
  now?: () => number;
}

interface QueueEntry {
  run: () => Promise<unknown>;
  priority: number;
  seq: number;
  resolve: (v: unknown) => void;
  reject: (e: unknown) => void;
}

interface ProviderState {
  tokens: number;
  lastRefill: number;
  inflight: number;
  failures: number;
  openUntil: number;
  queue: QueueEntry[];
  stats: { requests: number; cacheHits: number; failures: number; rateLimited: number; latencySum: number };
}

const DEFAULT_RATE: RateLimitConfig = { requests: 40, windowMs: 10_000, concurrency: 4 };

export class MetadataService {
  private readonly states = new Map<string, ProviderState>();
  private readonly inflight = new Map<string, Promise<unknown>>();
  private seq = 0;
  private readonly now: () => number;

  constructor(private readonly opts: MetadataServiceOptions) {
    this.now = opts.now ?? Date.now;
  }

  // ── Public API ─────────────────────────────────────────────────────────

  async search(
    query: string,
    kind: MetadataKind,
    priority: Priority = "user",
    signal?: AbortSignal,
  ): Promise<SearchResult[]> {
    const providers = await this.orderedProviders("search", kind);
    const errors: string[] = [];
    for (const provider of providers) {
      try {
        const results = await this.call<SearchResult[]>(
          provider,
          "search",
          { query, kind },
          priority,
          () => provider.search(query, kind, signal),
          (this.opts.ttlMinutes?.search ?? 60) * 60_000,
          signal,
        );
        if (results.length > 0) return results;
      } catch (err) {
        errors.push(`${provider.id}: ${(err as Error).message}`);
      }
    }
    if (errors.length) this.opts.logger.warn({ errors, query }, "metadata search failed on all providers");
    return [];
  }

  async getMovie(ids: ExternalIds, priority: Priority = "user", signal?: AbortSignal): Promise<MetadataItem | null> {
    return this.getByKind(ids, "movie", priority, signal);
  }

  async getSeries(ids: ExternalIds, priority: Priority = "user", signal?: AbortSignal): Promise<MetadataItem | null> {
    return this.getByKind(ids, "series", priority, signal);
  }

  /** Movie franchise/collection with its ordered parts (TMDB only today). */
  async getCollection(collectionId: number, priority: Priority = "newItem", signal?: AbortSignal): Promise<MetadataCollection | null> {
    const providers = await this.orderedProviders("movie", "movie");
    for (const provider of providers) {
      if (!provider.getCollection) continue;
      try {
        const collection = await this.call<MetadataCollection | null>(
          provider,
          "collection",
          { id: collectionId },
          priority,
          () => provider.getCollection!(collectionId, signal),
          (this.opts.ttlMinutes?.item ?? 10_080) * 60_000,
          signal,
        );
        if (collection) return collection;
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err }, "collection fetch failed, trying next provider");
      }
    }
    return null;
  }

  /** Movie release windows; separate cache entry from the base movie item. */
  async getMovieReleaseDates(ids: ExternalIds, priority: Priority = "newItem", signal?: AbortSignal): Promise<MovieReleaseDates | null> {
    const providers = await this.orderedProviders("movie", "movie", ids);
    for (const provider of providers) {
      if (!provider.getMovieReleaseDates) continue;
      try {
        const dates = await this.call<MovieReleaseDates | null>(
          provider,
          "release_dates",
          { ids, region: process.env.WHYDAH_RELEASE_REGION || "US" },
          priority,
          () => provider.getMovieReleaseDates!(ids, signal),
          (this.opts.ttlMinutes?.item ?? 10_080) * 60_000,
          signal,
        );
        if (dates) return dates;
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err }, "movie release date fetch failed");
      }
    }
    return null;
  }

  private async getByKind(
    ids: ExternalIds,
    kind: MetadataKind,
    priority: Priority,
    signal?: AbortSignal,
  ): Promise<MetadataItem | null> {
    const providers = await this.orderedProviders(kind === "movie" ? "movie" : "series", kind, ids);
    for (const provider of providers) {
      try {
        const item = await this.call<MetadataItem | null>(
          provider,
          // v2: movie payloads now carry belongs_to_collection/franchise data.
          kind === "movie" ? "movie_v2" : "series",
          { ids },
          priority,
          () =>
            kind === "movie"
              ? provider.getMovie(ids, signal)
              : provider.getSeries(ids, signal),
          (this.opts.ttlMinutes?.item ?? 10_080) * 60_000,
          signal,
        );
        if (item) return { ...item, alternateTitles: item.alternateTitles ?? [], images: item.images ?? [], genres: item.genres ?? [] };
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err }, "metadata fetch failed, trying next provider");
      }
    }
    return null;
  }

  async getEpisodes(
    ids: ExternalIds,
    season: number,
    priority: Priority = "newItem",
    signal?: AbortSignal,
  ): Promise<EpisodeMetadata[]> {
    const providers = await this.orderedProviders("episodes", "series", ids);
    for (const provider of providers) {
      try {
        const eps = await this.call<EpisodeMetadata[]>(
          provider,
          "episodes",
          { ids, season },
          priority,
          () => provider.getEpisodes(ids, season, signal),
          (this.opts.ttlMinutes?.item ?? 10_080) * 60_000,
          signal,
        );
        if (eps.length > 0) return eps;
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err, season }, "episode metadata fetch failed");
      }
    }
    return [];
  }

  async trending(kind: MetadataKind, window: "day" | "week" = "week", signal?: AbortSignal): Promise<SearchResult[]> {
    const providers = await this.orderedProviders("trending", kind);    for (const provider of providers) {
      if (!provider.trending) continue;
      try {
        return await this.call<SearchResult[]>(
          provider,
          "trending",
          { kind, window },
          "refresh",
          () => provider.trending!(kind, window, signal),
          (this.opts.ttlMinutes?.trending ?? 360) * 60_000,
          signal,
        );
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err }, "trending fetch failed");
      }
    }
    return [];
  }

  async recommendations(ids: ExternalIds, kind: MetadataKind, signal?: AbortSignal): Promise<SearchResult[]> {
    const providers = await this.orderedProviders("movie", kind, ids);
    for (const provider of providers) {
      if (!provider.recommendations) continue;
      try {
        const results = await this.call<SearchResult[]>(
          provider,
          "recommendations",
          { ids, kind },
          "refresh",
          () => provider.recommendations!(ids, kind, signal),
          (this.opts.ttlMinutes?.trending ?? 360) * 60_000,
          signal,
        );
        if (results.length > 0) return results;
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err }, "recommendations fetch failed");
      }
    }
    return [];
  }

  async popular(kind: MetadataKind, signal?: AbortSignal): Promise<SearchResult[]> {
    const providers = await this.orderedProviders("trending", kind);
    for (const provider of providers) {
      if (!provider.popular) continue;
      try {
        return await this.call<SearchResult[]>(
          provider,
          "popular",
          { kind },
          "refresh",
          () => provider.popular!(kind, signal),
          6 * 60 * 60_000,
          signal,
        );
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err }, "popular titles fetch failed");
      }
    }
    return [];
  }

  async getArtwork(ids: ExternalIds, kind: MetadataKind, signal?: AbortSignal): Promise<import("./types.js").ImageRef[]> {
    const providers = await this.orderedProviders("movie", kind, ids);
    for (const provider of providers) {
      if (!provider.getArtwork) continue;
      try {
        const images = await this.call<import("./types.js").ImageRef[]>(
          provider,
          "artwork",
          { ids, kind },
          "refresh",
          () => provider.getArtwork!(ids, kind, signal),
          24 * 60 * 60_000,
          signal,
        );
        if (images.length > 0) return images;
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err }, "artwork fetch failed");
      }
    }
    return [];
  }

  async getCredits(ids: ExternalIds, kind: MetadataKind, priority: Priority = "newItem", signal?: AbortSignal): Promise<TitleCredits | null> {
    const providers = await this.orderedProviders("credits", kind, ids);
    for (const provider of providers) {
      if (!provider.getCredits) continue;
      try {
        const credits = await this.call<TitleCredits | null>(
          provider,
          "credits",
          { ids, kind },
          priority,
          () => provider.getCredits!(ids, kind, signal),
          (this.opts.ttlMinutes?.item ?? 10_080) * 60_000,
          signal,
        );
        if (credits) return credits;
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err }, "credits fetch failed");
      }
    }
    return null;
  }

  async searchPeople(query: string, page = 1, signal?: AbortSignal): Promise<PersonSearchResult[]> {
    const providers = await this.orderedProviders("people", "movie");
    for (const provider of providers) {
      if (!provider.searchPeople) continue;
      try {
        const results = await this.call<PersonSearchResult[]>(
          provider,
          "people_search",
          { query, page },
          "user",
          () => provider.searchPeople!(query, page, signal),
          (this.opts.ttlMinutes?.search ?? 60) * 60_000,
          signal,
        );
        if (results.length > 0) return results;
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err }, "people search failed");
      }
    }
    return [];
  }

  async popularPeople(page = 1, signal?: AbortSignal): Promise<PersonSearchResult[]> {
    const providers = await this.orderedProviders("people", "movie");
    for (const provider of providers) {
      if (!provider.popularPeople) continue;
      try {
        const results = await this.call<PersonSearchResult[]>(
          provider,
          "people_popular",
          { page },
          "refresh",
          () => provider.popularPeople!(page, signal),
          24 * 60 * 60_000,
          signal,
        );
        if (results.length > 0) return results;
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err }, "popular people fetch failed");
      }
    }
    return [];
  }

  async getPerson(tmdbId: number, signal?: AbortSignal): Promise<PersonDetails | null> {
    const providers = await this.orderedProviders("people", "movie");
    for (const provider of providers) {
      if (!provider.getPerson) continue;
      try {
        const person = await this.call<PersonDetails | null>(
          provider,
          "person",
          { tmdbId },
          "user",
          () => provider.getPerson!(tmdbId, signal),
          (this.opts.ttlMinutes?.item ?? 10_080) * 60_000,
          signal,
        );
        if (person) return person;
      } catch (err) {
        this.opts.logger.warn({ provider: provider.id, err }, "person fetch failed");
      }
    }
    return null;
  }

  /** Health snapshot for the dashboard. */
  health(): {
    provider: string;
    breaker: "closed" | "open";
    openUntil: number | null;
    inflight: number;
    queued: number;
    stats: ProviderState["stats"];
  }[] {
    return [...this.states.entries()].map(([id, s]) => ({
      provider: id,
      breaker: s.openUntil > this.now() ? "open" : "closed",
      openUntil: s.openUntil > this.now() ? s.openUntil : null,
      inflight: s.inflight,
      queued: s.queue.length,
      stats: { ...s.stats },
    }));
  }

  /** Clears cached entries for a provider (or all) — used by "refresh metadata". */
  async invalidate(provider?: string): Promise<void> {
    if (provider) await this.opts.db.raw.run(`DELETE FROM metadata_cache WHERE provider = ?`, [provider]);
    else await this.opts.db.raw.run(`DELETE FROM metadata_cache`);
  }

  // ── Internals ──────────────────────────────────────────────────────────

  private async orderedProviders(
    capability: "search" | "movie" | "series" | "episodes" | "trending" | "credits" | "people",
    kind: MetadataKind,
    ids?: ExternalIds,
  ): Promise<MetadataProvider[]> {
    const configs = await this.opts.providers();
    const cfg = new Map(configs.map((c) => [c.id, c]));
    return this.opts.registry
      .list()
      .filter((p) => p.capabilities.includes(capability))
      .filter((p) => cfg.get(p.id)?.enabled ?? true)
      .filter((p) => {
        // Prefer a provider that can answer with the IDs we actually have.
        if (!ids) return true;
        if (p.id === "tmdb") return !!ids.tmdb || !!ids.imdb || !!ids.tvdb || capability === "search" || capability === "people";
        if (p.id === "tvdb") return !!ids.tvdb || capability === "search";
        if (p.id === "anidb") return !!ids.anidb || kind === "anime";
        return true;
      })
      .sort((a, b) => (cfg.get(a.id)?.priority ?? a.defaultPriority) - (cfg.get(b.id)?.priority ?? b.defaultPriority));
  }

  private state(id: string): ProviderState {
    let s = this.states.get(id);
    if (!s) {
      s = {
        tokens: 0,
        lastRefill: 0,
        inflight: 0,
        failures: 0,
        openUntil: 0,
        queue: [],
        stats: { requests: 0, cacheHits: 0, failures: 0, rateLimited: 0, latencySum: 0 },
      };
      this.states.set(id, s);
    }
    return s;
  }

  private cacheKey(provider: string, op: string, params: unknown): string {
    return `${provider}:${op}:${JSON.stringify(params)}`;
  }

  /**
   * Cache → dedupe → rate-limited queue → breaker → provider call.
   */
  private async call<T>(
    provider: MetadataProvider,
    op: string,
    params: unknown,
    priority: Priority,
    fn: () => Promise<T>,
    ttlMs: number,
    signal?: AbortSignal,
  ): Promise<T> {
    const key = this.cacheKey(provider.id, op, params);
    const state = this.state(provider.id);
    const now = this.now();

    const cached = await this.opts.db.raw.get<{ payload: string; expires_at: number }>(
      `SELECT payload, expires_at FROM metadata_cache WHERE cache_key = ?`,
      [key],
    );
    if (cached && cached.expires_at > now) {
      state.stats.cacheHits++;
      return JSON.parse(cached.payload) as T;
    }

    const existing = this.inflight.get(key);
    if (existing) return existing as Promise<T>;

    const promise = this.enqueue(provider, priority, () => fn(), signal).then(async (result) => {
      state.stats.requests++;
      const fetchedAt = this.now();
      const payload = JSON.stringify(result ?? null);
      await this.opts.db.raw.run(
        `INSERT INTO metadata_cache (id, provider, cache_key, payload, fetched_at, expires_at)
         VALUES (?, ?, ?, ?, ?, ?)
         ON CONFLICT(cache_key) DO UPDATE SET payload = excluded.payload, fetched_at = excluded.fetched_at, expires_at = excluded.expires_at`,
        [ulid(), provider.id, key, payload, fetchedAt, fetchedAt + ttlMs],
      );
      return result;
    });
    this.inflight.set(key, promise);
    try {
      return (await promise) as T;
    } finally {
      this.inflight.delete(key);
    }
  }

  private enqueue<T>(provider: MetadataProvider, priority: Priority, fn: () => Promise<T>, signal?: AbortSignal): Promise<T> {
    const state = this.state(provider.id);
    const breaker = this.opts.breaker ?? { threshold: 5, cooldownMs: 120_000 };
    const now = this.now();
    if (state.openUntil > now) {
      return Promise.reject(new Error(`${provider.id} is cooling down until ${new Date(state.openUntil).toISOString()}`));
    }
    return new Promise<T>((resolve, reject) => {
      if (signal?.aborted) return reject(signal.reason ?? new Error("aborted"));
      const entry: QueueEntry = {
        priority: PRIORITY_WEIGHT[priority],
        seq: this.seq++,
        run: fn,
        resolve: resolve as (v: unknown) => void,
        reject,
      };
      state.queue.push(entry);
      state.queue.sort((a, b) => a.priority - b.priority || a.seq - b.seq);
      void this.pump(provider, state, breaker);
    });
  }

  private async pump(provider: MetadataProvider, state: ProviderState, breaker: { threshold: number; cooldownMs: number }): Promise<void> {
    const rate = await this.rateFor(provider.id);
    while (state.queue.length > 0 && state.inflight < rate.concurrency) {
      if (!this.takeToken(state, rate)) {
        // Refill timer: retry when a token becomes available.
        setTimeout(() => void this.pump(provider, state, breaker), Math.max(50, rate.windowMs / Math.max(1, rate.requests)));
        return;
      }
      const entry = state.queue.shift()!;
      state.inflight++;
      const started = this.now();
      entry
        .run()
        .then((result) => {
          state.failures = 0;
          state.stats.latencySum += this.now() - started;
          entry.resolve(result);
        })
        .catch((err) => {
          state.stats.failures++;
          state.failures++;
          if (err instanceof HttpError && err.statusCode === 429) {
            state.stats.rateLimited++;
            const backoff = err.retryAfterMs ?? (rate.backoffBaseMs ?? 5_000);
            state.tokens = 0;
            state.lastRefill = this.now() + backoff;
            this.opts.logger.warn({ provider: provider.id, backoff }, "metadata provider rate-limited; backing off");
          } else if (state.failures >= breaker.threshold) {
            state.openUntil = this.now() + breaker.cooldownMs;
            this.opts.logger.warn({ provider: provider.id }, "metadata provider circuit opened");
          }
          entry.reject(err);
        })
        .finally(() => {
          state.inflight--;
          void this.pump(provider, state, breaker);
        });
    }
  }

  private takeToken(state: ProviderState, rate: RateLimitConfig): boolean {
    const now = this.now();
    if (state.lastRefill < now) {
      const elapsed = now - state.lastRefill;
      const refill = Math.floor((elapsed / rate.windowMs) * rate.requests);
      if (refill > 0) {
        state.tokens = Math.min(rate.requests, state.tokens + refill);
        state.lastRefill = now;
      }
      if (state.tokens === 0 && state.lastRefill < now - rate.windowMs) {
        state.tokens = rate.requests;
        state.lastRefill = now;
      }
    }
    if (state.tokens > 0) {
      state.tokens--;
      return true;
    }
    return false;
  }

  private async rateFor(providerId: string): Promise<RateLimitConfig> {
    const configs = await this.opts.providers();
    const cfg = configs.find((c) => c.id === providerId)?.rateLimit;
    return { ...DEFAULT_RATE, ...(cfg ?? {}) };
  }
}
