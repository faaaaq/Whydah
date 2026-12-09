import { describe, expect, it } from "vitest";
import { createSqliteDb } from "../src/db/sqlite.js";
import { migrate } from "../src/db/migrate.js";
import { MetadataService } from "../src/metadata/service.js";
import { ProviderRegistry } from "../src/providers/registry.js";
import { silentLogger } from "../src/lib/logger.js";
import type { MetadataProvider, SearchResult } from "../src/metadata/types.js";

const dir = new URL("../drizzle", import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, "$1");

async function makeService(calls: { n: number }, delayMs = 20) {
  const db = createSqliteDb(":memory:");
  await migrate(db, dir);
  const provider: MetadataProvider = {
    id: "fake",
    version: "1.0.0",
    label: "Fake",
    defaultPriority: 1,
    capabilities: ["search", "movie", "series"],
    async search(): Promise<SearchResult[]> {
      calls.n++;
      await new Promise((r) => setTimeout(r, delayMs));
      return [{ provider: "fake", ids: { tmdb: 1 }, title: "Movie", kind: "movie" }];
    },
    async getMovie() {
      calls.n++;
      return { provider: "fake", kind: "movie", ids: { tmdb: 1 }, title: "Movie", alternateTitles: [], images: [], genres: [] };
    },
    async getSeries() {
      calls.n++;
      return null;
    },
    async getEpisodes() {
      return [];
    },
  };
  const registry = new ProviderRegistry<MetadataProvider>("metadata", "1");
  registry.register(provider);
  const service = new MetadataService({
    db,
    registry,
    logger: silentLogger,
    providers: async () => [{ id: "fake", priority: 1, enabled: true, rateLimit: { requests: 100, windowMs: 1000, concurrency: 4 } }],
  });
  return { db, service };
}

describe("metadata service", () => {
  it("deduplicates concurrent identical requests", async () => {
    const calls = { n: 0 };
    const { service } = await makeService(calls);
    const results = await Promise.all(Array.from({ length: 10 }, () => service.search("Movie", "movie")));
    expect(results.every((r) => r.length === 1)).toBe(true);
    expect(calls.n).toBe(1);
  });

  it("serves repeated requests from the cache", async () => {
    const calls = { n: 0 };
    const { service } = await makeService(calls);
    await service.search("Movie", "movie");
    await service.search("Movie", "movie");
    await service.getMovie({ tmdb: 1 });
    await service.getMovie({ tmdb: 1 });
    expect(calls.n).toBe(2);
    expect(service.health()[0]!.stats.cacheHits).toBe(2);
  });

  it("respects the rate limit window", async () => {
    const calls = { n: 0 };
    const { service, db } = await makeService(calls);
    // Tighten the limit: 2 requests per 200ms.
    (service as unknown as { opts: { providers: () => Promise<unknown[]> } }).opts.providers = async () => [
      { id: "fake", priority: 1, enabled: true, rateLimit: { requests: 2, windowMs: 300, concurrency: 1 } },
    ];
    const start = Date.now();
    await Promise.all(["a", "b", "c", "d"].map((q) => service.search(q, "movie")));
    const elapsed = Date.now() - start;
    expect(calls.n).toBe(4);
    expect(elapsed).toBeGreaterThanOrEqual(200);
    expect(await db.raw.get(`SELECT COUNT(*) n FROM metadata_cache`)).toBeTruthy();
  });
});
