import type { Db } from "../db/index.js";
import { ulid } from "../lib/ids.js";
import type { CatalogService } from "../catalog/items.js";

/**
 * Anime numbering (spec §9). Providers disagree on seasons/absolute numbers:
 *   - AniDB counts absolute episodes across the whole series.
 *   - TVDB often splits cours into seasons, sometimes with "absolute" specials.
 *   - TMDB follows broadcast seasons.
 *
 * We keep an explicit mapping set per item (`anime_mappings`) built from the
 * provider episodes, plus user overrides on individual episodes. Releases are
 * matched with `matchEpisodes` (absolute → season/episode). Nothing here guesses
 * silently: unmapped numbers are reported, not dropped.
 */

export interface AnimeMappingEntry {
  absolute: number;
  season: number;
  episode: number;
  title?: string;
  confidence: "high" | "medium" | "low";
}

export interface AnimeMappingSet {
  itemId: string;
  anidbId: number | null;
  entries: AnimeMappingEntry[];
  updatedAt: number;
}

export class AnimeMappingService {
  constructor(private readonly deps: { db: Db; catalog: CatalogService }) {}

  /** Builds the absolute→(season,episode) map from provider episodes. */
  buildFromEpisodes(
    episodes: { season: number; episode: number; absolute?: number; title?: string }[],
  ): AnimeMappingEntry[] {
    const sorted = [...episodes].sort((a, b) => a.season - b.season || a.episode - b.episode);
    let running = 0;
    return sorted.map((e) => {
      running++;
      const absolute = e.absolute ?? running;
      return {
        absolute,
        season: e.season,
        episode: e.episode,
        title: e.title,
        // Provider-supplied absolute numbers are authoritative; computed ones
        // depend on complete provider coverage.
        confidence: e.absolute ? "high" : "medium",
      };
    });
  }

  async save(itemId: string, anidbId: number | null, entries: AnimeMappingEntry[]): Promise<void> {
    await this.deps.db.raw.transaction(async () => {
      await this.deps.db.raw.run(`DELETE FROM anime_mappings WHERE item_id = ?`, [itemId]);
      await this.deps.db.raw.run(
        `INSERT INTO anime_mappings (id, item_id, anidb_id, mapping, updated_at) VALUES (?, ?, ?, ?, ?)`,
        [ulid(), itemId, anidbId, JSON.stringify(entries), Date.now()],
      );
      for (const entry of entries) {
        await this.deps.db.raw.run(
          `UPDATE episodes SET absolute_number = ? WHERE item_id = ? AND season_number = ? AND episode_number = ? AND (absolute_number IS NULL OR mapping_source = 'provider')`,
          [entry.absolute, itemId, entry.season, entry.episode],
        );
      }
    });
  }

  async get(itemId: string): Promise<AnimeMappingSet | null> {
    const row = await this.deps.db.raw.get<{ anidb_id: number | null; mapping: string; updated_at: number }>(
      `SELECT anidb_id, mapping, updated_at FROM anime_mappings WHERE item_id = ?`,
      [itemId],
    );
    if (!row) return null;
    return { itemId, anidbId: row.anidb_id, entries: JSON.parse(row.mapping), updatedAt: row.updated_at };
  }

  /** Episodes whose numbering could not be reconciled. */
  async unresolved(itemId: string): Promise<{ season: number; episode: number; title: string | null }[]> {
    const rows = await this.deps.db.raw.all<{ season_number: number; episode_number: number; title: string | null }>(
      `SELECT season_number, episode_number, title FROM episodes WHERE item_id = ? AND absolute_number IS NULL AND season_number > 0 ORDER BY season_number, episode_number`,
      [itemId],
    );
    return rows.map((r) => ({ season: r.season_number, episode: r.episode_number, title: r.title }));
  }
}
