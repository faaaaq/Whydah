import { AsyncLocalStorage } from "node:async_hooks";
import { DatabaseSync } from "node:sqlite";
import { drizzle } from "drizzle-orm/sqlite-proxy";
import type { Db, SqlRaw } from "./index.js";
import * as schema from "./schema.js";

type Row = Record<string, unknown>;

const isRead = (sql: string) => /^(SELECT|PRAGMA|WITH|EXPLAIN)\b/i.test(sql.trimStart());

/**
 * node:sqlite driver. The Node binding is synchronous, but we expose the same
 * async contract as the Postgres driver so domain code is driver-agnostic.
 */
export function createSqliteDb(path: string): Db {
  const sqlite = new DatabaseSync(path);
  // Bound reference to DatabaseSync#exec for multi-statement SQL scripts.
  const runScript = sqlite.exec.bind(sqlite);
  sqlite.exec("PRAGMA journal_mode = WAL;");
  sqlite.exec("PRAGMA foreign_keys = ON;");
  sqlite.exec("PRAGMA busy_timeout = 5000;");
  // WAL + NORMAL is durable against process crashes (only an OS crash can lose
  // the last transactions) and avoids an fsync on every commit.
  sqlite.exec("PRAGMA synchronous = NORMAL;");
  sqlite.exec("PRAGMA temp_store = MEMORY;");
  sqlite.exec("PRAGMA cache_size = -32000;");

  let txTail: Promise<void> = Promise.resolve();
  const txContext = new AsyncLocalStorage<boolean>();

  const execute = (sql: string, params: unknown[] = []): Row[] => {
    const stmt = sqlite.prepare(sql);
    if (isRead(sql)) return stmt.all(...(params as never[])) as Row[];
    stmt.run(...(params as never[]));
    return [];
  };

  /**
   * Transactions are serialized across async callers. A single SQLite
   * connection cannot interleave BEGIN/COMMIT from concurrent jobs; otherwise
   * one task can join or roll back another task's transaction, which surfaces
   * as SQLITE_ERROR "cannot start a transaction within a transaction" or lost
   * writes. Nested calls inside an active transaction run inline.
   */
  const transaction = async <T>(fn: () => Promise<T>): Promise<T> => {
    if (txContext.getStore()) return fn();
    let release!: () => void;
    const gate = new Promise<void>((resolve) => { release = resolve; });
    const previous = txTail;
    txTail = previous.then(() => gate);
    await previous;
    try {
      sqlite.exec("BEGIN IMMEDIATE;");
      const result = await txContext.run(true, fn);
      sqlite.exec("COMMIT;");
      return result;
    } catch (err) {
      try {
        sqlite.exec("ROLLBACK;");
      } catch {
        // The transaction may already have been rolled back by SQLite.
      }
      throw err;
    } finally {
      release();
    }
  };

  const raw: SqlRaw = {
    async all<T>(sql: string, params?: unknown[]) {
      return execute(sql, params) as T[];
    },
    async get<T>(sql: string, params?: unknown[]) {
      return (execute(sql, params)[0] ?? undefined) as T | undefined;
    },
    async run(sql, params) {
      execute(sql, params);
    },
    async execScript(sql) {
      runScript(sql);
    },
    async transaction(fn) {
      return transaction(fn);
    },
  };

  const orm = drizzle(
    (sql, params, method) => {
      try {
        const rows = execute(sql, params as unknown[]);
        return Promise.resolve({ rows: (method === "get" ? rows.slice(0, 1) : rows) as never });
      } catch (err) {
        return Promise.reject(err);
      }
    },
    { schema, casing: "snake_case" },
  );

  const handle = Object.assign(orm, {
    driver: "sqlite" as const,
    raw,
    schema,
    async transaction<T>(fn: (tx: Db) => Promise<T>): Promise<T> {
      return raw.transaction(() => fn(handle));
    },
    async close() {
      sqlite.close();
    },
  });

  return handle as unknown as Db;
}
