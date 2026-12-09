import type { Db } from "../db/index.js";
import type { CatalogService, LibraryItem } from "../catalog/items.js";
import { resolveQuality } from "../quality/definitions.js";
import { isUpgrade, type QualityProfile } from "../quality/profiles.js";

/**
 * Movie-specific workflows: version/edition bookkeeping, "missing version"
 * detection, and upgrade decisions that treat editions as distinct content
 * (spec §7/§19) — an upgrade never replaces a different edition's file.
 */
export class MovieService {
  constructor(
    private readonly deps: { db: Db; catalog: CatalogService },
  ) {}

  async overview(itemId: string): Promise<{
    item: LibraryItem;
    versions: { id: string; name: string; hasFile: boolean; filePath: string | null; quality: string | null; isPreferred: boolean; monitored: boolean }[];
    present: number;
    missing: string[];
  }> {
    const item = await this.deps.catalog.get(itemId);
    const versions = await this.deps.catalog.versions(itemId);
    const files = await this.deps.db.raw.all<{ version_id: string | null; path: string; parsed_release: string | null }>(
      `SELECT version_id, path, parsed_release FROM media_files WHERE item_id = ? AND status != 'missing'`,
      [itemId],
    );
    const byVersion = new Map(files.filter((f) => f.version_id).map((f) => [f.version_id!, f]));
    const unversioned = files.filter((f) => !f.version_id);
    const enriched = versions.map((v) => {
      const file = byVersion.get(v.id);
      const release = file?.parsed_release ? JSON.parse(file.parsed_release) : null;
      return {
        id: v.id,
        name: v.name,
        hasFile: !!file,
        filePath: file?.path ?? null,
        quality: release ? resolveQuality(release).name : null,
        isPreferred: v.isPreferred,
        monitored: v.monitored,
      };
    });
    return {
      item,
      versions: enriched,
      present: enriched.filter((v) => v.hasFile).length + (versions.length === 0 && unversioned.length > 0 ? 1 : 0),
      missing: enriched.filter((v) => v.monitored && !v.hasFile).map((v) => v.name),
    };
  }

  /**
   * Upgrade decision for a specific version: compares against that version's
   * file only, so a 4K copy never "upgrades" a 1080p edition's file.
   */
  async upgradeDecision(
    itemId: string,
    versionId: string | null,
    profile: QualityProfile,
    candidateQualityId: number,
    candidateFormatScore: number,
  ): Promise<{ upgrade: boolean; reason: string }> {
    const files = await this.deps.db.raw.all<{ parsed_release: string | null }>(
      versionId
        ? `SELECT parsed_release FROM media_files WHERE item_id = ? AND version_id = ? AND status != 'missing'`
        : `SELECT parsed_release FROM media_files WHERE item_id = ? AND version_id IS NULL AND status != 'missing'`,
      versionId ? [itemId, versionId] : [itemId],
    );
    if (files.length === 0) return { upgrade: true, reason: "No existing file for this version" };
    const existing = files.map((f) => (f.parsed_release ? resolveQuality(JSON.parse(f.parsed_release)) : null)).filter(Boolean);
    const best = existing.sort((a, b) => b!.rank - a!.rank)[0];
    const upgrade = isUpgrade(profile, DEFAULT_RANKS[candidateQualityId] ?? 0, best?.rank ?? 0, candidateFormatScore, 0, DEFAULT_QUALITIES);
    return {
      upgrade,
      reason: upgrade
        ? `Candidate improves on existing ${best?.name ?? "unknown"}`
        : `Existing file (${best?.name ?? "unknown"}) is already at or above the candidate`,
    };
  }

}

import { DEFAULT_QUALITIES } from "../quality/definitions.js";
const DEFAULT_RANKS: Record<number, number> = Object.fromEntries(DEFAULT_QUALITIES.map((q) => [q.id, q.rank]));
