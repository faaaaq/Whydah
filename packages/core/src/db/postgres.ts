import type { Db, SqlRaw } from "./index.js";
import * as schema from "./schema.js";

/**
 * PostgreSQL driver for the production container. Loaded lazily so local dev
 * and tests never require a `pg` install or a running server.
 *
 * The driver is intentionally thin: Drizzle's pg dialect handles typed queries
 * and this file provides the raw SQL surface used by the job engine, metadata
 * cache and migrations.
 */
export async function createPostgresDb(url: string): Promise<Db> {
  let pg: {
    Pool: new (config: { connectionString: string; max?: number }) => {
      query: (text: string, values?: unknown[]) => Promise<{ rows: Record<string, unknown>[] }>;
      connect: () => Promise<{
        query: (text: string, values?: unknown[]) => Promise<{ rows: Record<string, unknown>[] }>;
        release: () => void;
      }>;
      end: () => Promise<void>;
    };
  };
  let drizzlePg: typeof import("drizzle-orm/node-postgres");
  try {
    pg = (await import("pg")) as never;
    drizzlePg = await import("drizzle-orm/node-postgres");
  } catch {
    throw new Error(
      "PostgreSQL support requires the 'pg' and 'drizzle-orm' packages. Install them in the server image (see deploy/Dockerfile).",
    );
  }

  const pool = new pg.Pool({ connectionString: url, max: 12 });
  // Return bigint/int8 columns (ids, timestamps, flags) as JS numbers, matching
  // the SQLite driver. IDs are ULIDs/text, so 53-bit precision is sufficient.
  const pgModule = await import("pg");
  pgModule.types.setTypeParser(20, (value: string) => Number(value));

  const raw: SqlRaw = {
    async all<T>(sql: string, params?: unknown[]) {
      // Convert `?` placeholders to $1..$n for portability with the SQLite driver.
      const { text, values } = toPgParams(sql, params ?? []);
      const res = await pool.query(text, values);
      return res.rows as T[];
    },
    async get<T>(sql: string, params?: unknown[]) {
      const rows = await this.all<T>(sql, params);
      return rows[0];
    },
    async run(sql: string, params?: unknown[]) {
      const { text, values } = toPgParams(sql, params ?? []);
      await pool.query(text, values);
    },
    async execScript(sql: string) {
      await pool.query(sql);
    },
    async transaction<T>(fn: () => Promise<T>): Promise<T> {
      const client = await pool.connect();
      try {
        await client.query("BEGIN");
        const result = await fn();
        await client.query("COMMIT");
        return result;
      } catch (err) {
        await client.query("ROLLBACK");
        throw err;
      } finally {
        client.release();
      }
    },
  };

  const orm = drizzlePg.drizzle(pool as never, { schema, casing: "snake_case" });

  const handle = Object.assign(orm, {
    driver: "postgres" as const,
    raw,
    schema,
    async transaction<T>(fn: (tx: Db) => Promise<T>): Promise<T> {
      return raw.transaction(() => fn(handle));
    },
    async close() {
      await pool.end();
    },
  });
  return handle as unknown as Db;
}

/** Rewrites `?` placeholders into PostgreSQL `$n` placeholders. */
export function toPgParams(sql: string, params: unknown[]): { text: string; values: unknown[] } {
  let i = 0;
  let inString = false;
  let text = "";
  for (const ch of sql) {
    if (ch === "'") inString = !inString;
    if (ch === "?" && !inString) {
      i++;
      text += `$${i}`;
    } else {
      text += ch;
    }
  }
  return { text, values: params };
}
