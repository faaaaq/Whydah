import * as schema from "./schema.js";

export * from "./schema.js";
export interface DbConfig { driver: "sqlite" | "postgres"; url: string; }
export type Db = { driver: DbConfig["driver"]; raw: SqlRaw; schema: typeof schema; transaction<T>(fn: (tx: Db) => Promise<T>): Promise<T>; close(): Promise<void>; };
export interface SqlRaw { all<T = Record<string, unknown>>(sql: string, params?: unknown[]): Promise<T[]>; get<T = Record<string, unknown>>(sql: string, params?: unknown[]): Promise<T | undefined>; run(sql: string, params?: unknown[]): Promise<void>; execScript(sql: string): Promise<void>; transaction<T>(fn: () => Promise<T>): Promise<T>; }
export async function createDb(config: DbConfig): Promise<Db> {
  if (config.driver === "sqlite") { const { createSqliteDb } = await import("./sqlite.js"); return createSqliteDb(config.url); }
  const { createPostgresDb } = await import("./postgres.js");
  return createPostgresDb(config.url);
}
