import type { Db } from "../db/index.js";
import type { CatalogService, LibraryItem } from "../catalog/items.js";

/**
 * Series workflows: season/episode overview, monitoring bulk actions, and
 * missing-episode detection.
 */
export class SeriesService {
  constructor(private readonly deps: { db: Db; catalog: CatalogService }) {}

  async overview(itemId: string): Promise<{
    item: LibraryItem;
    seasons: { seasonNumber: number; monitored: boolean; episodeCount: number; fileCount: number; missing: number[] }[];
    totals: { episodes: number; files: number; missing: number };
  }> {
    const item = await this.deps.catalog.get(itemId);
    const seasons = await this.deps.catalog.seasons(itemId);
    const episodes = await this.deps.catalog.episodes(itemId);
    const bySeason = new Map<number, typeof episodes>();
    for (const e of episodes) bySeason.set(e.seasonNumber, [...(bySeason.get(e.seasonNumber) ?? []), e]);
    const enriched = seasons.map((s) => {
      const eps = bySeason.get(s.seasonNumber) ?? [];
      return {
        seasonNumber: s.seasonNumber,
        monitored: s.monitored,
        episodeCount: eps.length,
        fileCount: eps.filter((e) => e.hasFile).length,
        missing: eps.filter((e) => e.monitored && !e.hasFile).map((e) => e.episodeNumber),
      };
    });
    return {
      item,
      seasons: enriched,
      totals: {
        episodes: episodes.length,
        files: episodes.filter((e) => e.hasFile).length,
        missing: episodes.filter((e) => e.monitored && !e.hasFile).length,
      },
    };
  }

  /** Bulk monitoring: season numbers, or "all"/"none"/"future". */
  async setMonitoring(itemId: string, mode: "all" | "none" | "future" | number[], monitored: boolean): Promise<void> {
    if (Array.isArray(mode)) {
      for (const season of mode) await this.deps.catalog.setSeasonMonitoring(itemId, season, monitored);
      return;
    }
    const episodes = await this.deps.catalog.episodes(itemId);
    if (mode === "all" || mode === "none") {
      const seasons = new Set(episodes.map((e) => e.seasonNumber));
      for (const s of seasons) await this.deps.catalog.setSeasonMonitoring(itemId, s, monitored);
      return;
    }
    // future: only episodes that have not aired yet.
    const upcoming = episodes.filter((e) => e.airDate && e.airDate > Date.now());
    await this.deps.catalog.setEpisodeMonitoring(
      itemId,
      upcoming.map((e) => ({ season: e.seasonNumber, episode: e.episodeNumber })),
      monitored,
    );
  }

  /** Next episode to search for: the earliest aired missing episode. */
  async nextMissing(itemId: string): Promise<{ season: number; episodes: number[] } | null> {
    const missing = (await this.deps.catalog.episodes(itemId))
      .filter((e) => e.monitored && !e.hasFile && (e.airDate === null || e.airDate <= Date.now()))
      .sort((a, b) => a.seasonNumber - b.seasonNumber || a.episodeNumber - b.episodeNumber);
    if (missing.length === 0) return null;
    const season = missing[0]!.seasonNumber;
    return { season, episodes: missing.filter((e) => e.seasonNumber === season).map((e) => e.episodeNumber) };
  }
}
