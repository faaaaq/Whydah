import * as schema from "./schema.js";

export * from "./schema.js";

export interface DbConfig {
  /** "sqlite" for dev/tests, "postgres" for the production container. */
  driver: "sqlite" | "postgres";
  /** sqlite: file path; postgres: connection string. */
  url: string;
}

export type Db = {
  driver: DbConfig["driver"];
  /** raw escape hatch used by the job store and migrations */
  raw: SqlRaw;
  schema: typeof schema;
  /** Runs fn inside a transaction. */
  transaction<T>(fn: (tx: Db) => Promise<T>): Promise<T>;
  close(): Promise<void>;
};

/** Minimal SQL interface shared by both drivers so infra code stays portable. */
export interface SqlRaw {
  all<T = Record<string, unknown>>(sql: string, params?: unknown[]): Promise<T[]>;
  get<T = Record<string, unknown>>(sql: string, params?: unknown[]): Promise<T | undefined>;
  run(sql: string, params?: unknown[]): Promise<void>;
  /** Runs one or more raw SQL statements without bound parameters. */
  execScript(sql: string): Promise<void>;
  /** Serialized write transaction; on postgres uses BEGIN … COMMIT. */
  transaction<T>(fn: () => Promise<T>): Promise<T>;
}

/**
 * Loads the driver lazily. The SQLite driver is the only one bundled for local
 * development; the Postgres driver is selected at runtime in Docker.
 */
export async function createDb(config: DbConfig): Promise<Db> {
  if (config.driver === "sqlite") {
    const { createSqliteDb } = await import("./sqlite.js");
    return createSqliteDb(config.url);
  }
  const { createPostgresDb } = await import("./postgres.js");
  return createPostgresDb(config.url);
}
