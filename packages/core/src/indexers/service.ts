import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import { ulid } from "../lib/ids.js";
import type { SecretBox } from "../lib/crypto.js";
import { badRequest, notFound } from "../lib/errors.js";
import type { EventBus } from "../lib/events.js";
import { createIndexerAdapter } from "./factory.js";
import { validateIndexerConfig } from "./torznab.js";
import type { IndexerAdapter, IndexerConfig, IndexerResult, IndexerSearchRequest, IndexerSecrets } from "./types.js";
import { usesAbsoluteNumbering } from "../modules/kinds.js";

/**
 * Indexer management (the Prowlarr role): CRUD, encrypted credentials, health,
 * native and Torznab adapters, and aggregated search with per-indexer isolation
 * (one failing tracker never fails the whole search).
 */
export class IndexerService {
  constructor(
    private readonly deps: { db: Db; logger: Logger; secrets: SecretBox; events?: EventBus },
  ) {}

  async list(): Promise<(IndexerConfig & { health: unknown; lastTestAt: number | null; hasCredentials: boolean })[]> {
    const rows = await this.deps.db.raw.all<Record<string, unknown>>(`SELECT * FROM indexers ORDER BY priority, name`);
    return rows.map((r) => this.mapPublic(r));
  }

  async get(id: string): Promise<IndexerConfig & { health: unknown; lastTestAt: number | null; hasCredentials: boolean }> {
    const row = await this.deps.db.raw.get<Record<string, unknown>>(`SELECT * FROM indexers WHERE id = ?`, [id]);
    if (!row) throw notFound("Indexer");
    return this.mapPublic(row);
  }

  /** Internal config including decrypted secrets, for adapters only. */
  async getInternal(id: string): Promise<IndexerConfig> {
    const row = await this.deps.db.raw.get<Record<string, unknown>>(`SELECT * FROM indexers WHERE id = ?`, [id]);
    if (!row) throw notFound("Indexer");
    return this.mapInternal(row);
  }

  async save(input: Partial<IndexerConfig> & { id?: string; secrets?: IndexerSecrets }): Promise<IndexerConfig> {
    validateIndexerConfig(input);
    const id = input.id ?? ulid();
    const apiKeyEnc = input.apiKey ? this.deps.secrets.encrypt(input.apiKey) : null;
    const existing = await this.deps.db.raw.get<{ id: string; settings_enc: string | null }>(
      `SELECT id, settings_enc FROM indexers WHERE id = ?`,
      [id],
    );
    // Editing with blank credential fields must not wipe stored secrets: merge
    // only the values the caller actually supplied over the existing ones.
    const mergedSecrets = input.secrets
      ? {
          ...(existing ? (this.deps.secrets.decryptJson<IndexerSecrets>(existing.settings_enc) ?? {}) : {}),
          ...Object.fromEntries(Object.entries(input.secrets).filter(([, v]) => v !== undefined && v !== "")),
        }
      : null;
    const secretsEnc =
      mergedSecrets && Object.keys(mergedSecrets).length ? this.deps.secrets.encryptJson(mergedSecrets) : null;
    if (existing) {
      await this.deps.db.raw.run(
        `UPDATE indexers SET name = ?, kind = ?, base_url = ?, api_key_enc = COALESCE(?, api_key_enc),
           settings = COALESCE(?, settings), settings_enc = COALESCE(?, settings_enc),
           categories = ?, priority = ?, enabled = ?, enable_movies = ?, enable_tv = ?, enable_anime = ? WHERE id = ?`,
        [
          input.name, input.kind ?? "torznab", input.baseUrl, apiKeyEnc,
          input.settings === undefined ? null : JSON.stringify(input.settings), secretsEnc,
          JSON.stringify(input.categories ?? null), input.priority ?? 25,
          input.enabled === false ? 0 : 1, input.enableMovies === false ? 0 : 1,
          input.enableTv === false ? 0 : 1, input.enableAnime === false ? 0 : 1, id,
        ],
      );
    } else {
      await this.deps.db.raw.run(
        `INSERT INTO indexers (id, name, kind, base_url, api_key_enc, settings, settings_enc, categories, priority, enabled, enable_movies, enable_tv, enable_anime)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        [
          id, input.name, input.kind ?? "torznab", input.baseUrl, apiKeyEnc,
          input.settings === undefined ? null : JSON.stringify(input.settings), secretsEnc,
          JSON.stringify(input.categories ?? null), input.priority ?? 25,
          input.enabled === false ? 0 : 1, input.enableMovies === false ? 0 : 1,
          input.enableTv === false ? 0 : 1, input.enableAnime === false ? 0 : 1,
        ],
      );
    }
    return this.get(id);
  }

  async remove(id: string): Promise<void> {
    await this.deps.db.raw.run(`DELETE FROM indexers WHERE id = ?`, [id]);
  }

  /** Builds the adapter for a config (native tracker or Torznab). */
  adapter(config: IndexerConfig): IndexerAdapter {
    return createIndexerAdapter(config);
  }

  /** Adapter for a stored indexer, with credentials decrypted. */
  async adapterFor(id: string): Promise<IndexerAdapter> {
    return createIndexerAdapter(await this.getInternal(id));
  }

  async test(id: string): Promise<{ ok: boolean; caps?: unknown; error?: string; latencyMs: number }> {
    const config = await this.getInternal(id);
    const started = Date.now();
    const result = await this.adapter(config).test();
    const latencyMs = Date.now() - started;
    await this.deps.db.raw.run(`UPDATE indexers SET health = ?, last_test_at = ? WHERE id = ?`, [
      JSON.stringify({ ok: result.ok, error: result.error, latencyMs, at: Date.now() }),
      Date.now(),
      id,
    ]);
    if (!result.ok) {
      await this.deps.events?.emit("indexer.unavailable", { indexerId: id, name: config.name, reason: result.error ?? "test failed" });
    } else if (result.caps) {
      await this.deps.db.raw.run(`UPDATE indexers SET caps = ? WHERE id = ?`, [JSON.stringify(result.caps), id]);
    }
    return { ...result, latencyMs };
  }

  /** Search every enabled indexer for a kind; failures are isolated. */
  async search(
    kind: "movie" | "series" | "anime",
    request: IndexerSearchRequest,
  ): Promise<{ results: IndexerResult[]; errors: { indexer: string; error: string }[] }> {
    const all = await this.list();
    const eligible = all.filter(
      (i) => i.enabled && (kind === "movie" ? i.enableMovies : usesAbsoluteNumbering(kind) ? i.enableAnime : i.enableTv),
    );
    const errors: { indexer: string; error: string }[] = [];
    const settled = await Promise.all(
      eligible.map(async (config) => {
        try {
          const internal = await this.getInternal(config.id);
          const results = await this.adapter(internal).search({
            ...request,
            categories: request.categories ?? this.categoriesFor(config, kind),
          });
          await this.recordHealth(config.id, true);
          return results;
        } catch (err) {
          errors.push({ indexer: config.name, error: (err as Error).message });
          await this.recordHealth(config.id, false, (err as Error).message);
          this.deps.logger.warn({ indexer: config.name, err }, "indexer search failed");
          return [];
        }
      }),
    );
    return { results: settled.flat(), errors };
  }

  /** Fetches .torrent bytes through the indexer that produced a result. */
  async fetchTorrent(indexerId: string, url: string): Promise<Uint8Array | null> {
    const adapter = await this.adapterFor(indexerId);
    if (!adapter.fetchTorrent) return null;
    return adapter.fetchTorrent(url);
  }

  private categoriesFor(config: IndexerConfig, kind: "movie" | "series" | "anime"): number[] {
    const map = (config.categories ?? {}) as Record<string, number[]>;
    if (config.kind === "nyaa") return usesAbsoluteNumbering(kind) ? [5070] : kind === "movie" ? [2000] : [2000, 5070];
    if (kind === "movie") return map.movies ?? [2000];
    if (usesAbsoluteNumbering(kind)) return map.anime ?? [5070];
    return map.tv ?? [5000];
  }

  private async recordHealth(id: string, ok: boolean, error?: string): Promise<void> {
    const prev = await this.deps.db.raw.get<{ health: string | null }>(`SELECT health FROM indexers WHERE id = ?`, [id]);
    const health = prev?.health ? JSON.parse(prev.health) : { failures: 0 };
    health.failures = ok ? 0 : (health.failures ?? 0) + 1;
    health.ok = ok;
    health.error = error ?? null;
    health.at = Date.now();
    await this.deps.db.raw.run(`UPDATE indexers SET health = ? WHERE id = ?`, [JSON.stringify(health), id]);
  }

  private base(row: Record<string, unknown>): IndexerConfig {
    return {
      id: String(row.id),
      name: String(row.name),
      kind: String(row.kind) as IndexerConfig["kind"],
      baseUrl: String(row.base_url),
      apiKey: this.deps.secrets.decrypt(row.api_key_enc as string | null) ?? undefined,
      categories: row.categories ? JSON.parse(String(row.categories)) : null,
      settings: row.settings ? JSON.parse(String(row.settings)) : null,
      priority: Number(row.priority ?? 25),
      enabled: Boolean(row.enabled),
      enableMovies: Boolean(row.enable_movies),
      enableTv: Boolean(row.enable_tv),
      enableAnime: Boolean(row.enable_anime),
    };
  }

  private mapPublic(row: Record<string, unknown>): IndexerConfig & { health: unknown; lastTestAt: number | null; hasCredentials: boolean } {
    return {
      ...this.base(row),
      health: row.health ? JSON.parse(String(row.health)) : null,
      lastTestAt: row.last_test_at ? Number(row.last_test_at) : null,
      hasCredentials: !!row.settings_enc || !!row.api_key_enc,
    };
  }

  private mapInternal(row: Record<string, unknown>): IndexerConfig {
    const config = this.base(row);
    const secrets = this.deps.secrets.decryptJson<IndexerSecrets>(row.settings_enc as string | null);
    if (secrets) config.secretSettings = secrets;
    return config;
  }
}

export function assertIndexerKind(kind: string): asserts kind is IndexerConfig["kind"] {
  if (!["torznab", "newznab", "nyaa", "iptorrents", "custom"].includes(kind)) {
    throw badRequest(`Unknown indexer kind "${kind}"`);
  }
}
