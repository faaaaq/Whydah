import type { Db } from "../db/index.js";
import { ulid } from "../lib/ids.js";
import { notFound, badRequest } from "../lib/errors.js";

export interface CollectionRules {
  kinds?: ("movie" | "series" | "anime")[];
  yearFrom?: number;
  yearTo?: number;
  tags?: string[];
  genres?: string[];
  studios?: string[];
  minRating?: number;
  monitored?: boolean;
}

export interface Collection {
  id: string;
  name: string;
  description: string | null;
  rules: CollectionRules | null;
  createdAt: number;
  updatedAt: number;
  itemCount: number;
  posters: string[];
}

interface Row {
  id: string;
  name: string;
  description: string | null;
  rules_json: string | null;
  created_at: number;
  updated_at: number;
}

/** Local collections: manual membership plus optional smart rules. */
export class CollectionService {
  constructor(private readonly deps: { db: Db }) {}

  async list(): Promise<Collection[]> {
    const rows = await this.deps.db.raw.all<Row>(`SELECT * FROM collections ORDER BY name`);
    const out: Collection[] = [];
    for (const row of rows) {
      const items = await this.resolve(row);
      out.push({ ...this.map(row), itemCount: items.length, posters: this.posters(items) });
    }
    return out;
  }

  async get(id: string): Promise<{ collection: Collection; items: Record<string, unknown>[] }> {
    const row = await this.deps.db.raw.get<Row>(`SELECT * FROM collections WHERE id = ?`, [id]);
    if (!row) throw notFound("Collection");
    const items = await this.resolve(row);
    return { collection: { ...this.map(row), itemCount: items.length, posters: this.posters(items) }, items };
  }

  async save(input: { id?: string; name: string; description?: string | null; rules?: CollectionRules | null }): Promise<Collection> {
    if (!input.name?.trim()) throw badRequest("Collection name is required");
    const id = input.id ?? ulid();
    const now = Date.now();
    await this.deps.db.raw.run(
      `INSERT INTO collections (id, name, description, rules_json, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, description = excluded.description, rules_json = excluded.rules_json, updated_at = excluded.updated_at`,
      [id, input.name.trim(), input.description ?? null, input.rules ? JSON.stringify(input.rules) : null, now, now],
    );
    const row = await this.deps.db.raw.get<Row>(`SELECT * FROM collections WHERE id = ?`, [id]);
    const items = await this.resolve(row!);
    return { ...this.map(row!), itemCount: items.length };
  }

  async remove(id: string): Promise<void> {
    await this.deps.db.raw.run(`DELETE FROM collection_items WHERE collection_id = ?`, [id]);
    await this.deps.db.raw.run(`DELETE FROM collections WHERE id = ?`, [id]);
  }

  async addItems(id: string, itemIds: string[]): Promise<{ added: number }> {
    const collection = await this.deps.db.raw.get<{ id: string }>(`SELECT id FROM collections WHERE id = ?`, [id]);
    if (!collection) throw notFound("Collection");
    let added = 0;
    for (const itemId of [...new Set(itemIds)]) {
      const existing = await this.deps.db.raw.get<{ item_id: string }>(`SELECT item_id FROM collection_items WHERE collection_id = ? AND item_id = ?`, [id, itemId]);
      if (existing) continue;
      await this.deps.db.raw.run(`INSERT INTO collection_items (collection_id, item_id, added_at) VALUES (?, ?, ?)`, [id, itemId, Date.now()]);
      added++;
    }
    await this.deps.db.raw.run(`UPDATE collections SET updated_at = ? WHERE id = ?`, [Date.now(), id]);
    return { added };
  }

  async removeItem(id: string, itemId: string): Promise<void> {
    await this.deps.db.raw.run(`DELETE FROM collection_items WHERE collection_id = ? AND item_id = ?`, [id, itemId]);
    await this.deps.db.raw.run(`UPDATE collections SET updated_at = ? WHERE id = ?`, [Date.now(), id]);
  }

  private map(row: Row): Collection {
    let rules: CollectionRules | null = null;
    try {
      rules = row.rules_json ? JSON.parse(row.rules_json) : null;
    } catch {
      rules = null;
    }
    return {
      id: row.id,
      name: row.name,
      description: row.description,
      rules,
      createdAt: Number(row.created_at),
      updatedAt: Number(row.updated_at),
      itemCount: 0,
      posters: [],
    };
  }

  private posters(items: Record<string, unknown>[]): string[] {
    const out: string[] = [];
    for (const item of items) {
      try {
        const images = JSON.parse(String(item.images ?? "[]")) as { url: string; type: string }[];
        const poster = images.find((image) => image.type === "poster")?.url;
        if (poster) out.push(poster);
      } catch {
        /* ignore */
      }
      if (out.length === 4) break;
    }
    return out;
  }

  private async resolve(row: Row): Promise<Record<string, unknown>[]> {
    const items = new Map<string, Record<string, unknown>>();
    const manual = await this.deps.db.raw.all<Record<string, unknown>>(
      `SELECT i.* FROM collection_items c JOIN library_items i ON i.id = c.item_id WHERE c.collection_id = ? ORDER BY c.added_at DESC`,
      [row.id],
    );
    for (const item of manual) items.set(String(item.id), item);
    if (row.rules_json) {
      let rules: CollectionRules;
      try {
        rules = JSON.parse(row.rules_json) as CollectionRules;
      } catch {
        rules = {};
      }
      const where: string[] = [];
      const params: unknown[] = [];
      if (rules.kinds?.length) {
        where.push(`kind IN (${rules.kinds.map(() => "?").join(",")})`);
        params.push(...rules.kinds);
      }
      if (rules.yearFrom !== undefined) {
        where.push(`year >= ?`);
        params.push(rules.yearFrom);
      }
      if (rules.yearTo !== undefined) {
        where.push(`year <= ?`);
        params.push(rules.yearTo);
      }
      if (rules.monitored !== undefined) {
        where.push(`monitored = ?`);
        params.push(rules.monitored ? 1 : 0);
      }
      for (const tag of rules.tags ?? []) {
        where.push(`tags LIKE ?`);
        params.push(`%"${tag}"%`);
      }
      for (const genre of rules.genres ?? []) {
        where.push(`genres LIKE ?`);
        params.push(`%"${genre}"%`);
      }
      for (const studio of rules.studios ?? []) {
        where.push(`studios LIKE ?`);
        params.push(`%"${studio}"%`);
      }
      if (rules.minRating !== undefined) {
        where.push(`rating >= ?`);
        params.push(rules.minRating);
      }
      const smart = await this.deps.db.raw.all<Record<string, unknown>>(
        `SELECT * FROM library_items ${where.length ? `WHERE ${where.join(" AND ")}` : ""} ORDER BY sort_title`,
        params,
      );
      for (const item of smart) items.set(String(item.id), item);
    }
    return [...items.values()];
  }
}
