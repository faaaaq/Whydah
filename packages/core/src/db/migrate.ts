import { createHash } from "node:crypto";
import { existsSync, readdirSync, readFileSync } from "node:fs";
import { join } from "node:path";
import type { Db } from "./index.js";

/**
 * Forward-only migration runner. Migrations are plain SQL files in
 * `drizzle/NNNN_name.sql`, applied in filename order and recorded in
 * `schema_meta`. A checksum guards against edited migrations after apply.
 */
export const MIGRATION_TABLE = `CREATE TABLE IF NOT EXISTS schema_meta (
  key TEXT PRIMARY KEY NOT NULL,
  value TEXT NOT NULL
)`;

/**
 * Loads migrations for the active driver. SQLite migrations live in `dir`,
 * PostgreSQL variants in `dir/pg` (same filenames, dialect-translated).
 */
export function loadMigrations(dir: string, dialect: "sqlite" | "postgres" = "sqlite"): { name: string; sql: string; checksum: string }[] {
  const source = dialect === "postgres" ? join(dir, "pg") : dir;
  if (!existsSync(source)) return [];
  return readdirSync(source)
    .filter((f) => f.endsWith(".sql"))
    .sort()
    .map((name) => {
      // Normalise line endings so a CRLF checkout and an LF checkout produce
      // the same checksum; line endings are not part of the migration meaning.
      const sql = readFileSync(join(source, name), "utf8").replace(/\r\n/g, "\n");
      return { name, sql, checksum: createHash("sha256").update(sql).digest("hex").slice(0, 16) };
    });
}

export async function migrate(db: Db, migrationsDir: string): Promise<string[]> {
  const migrations = loadMigrations(migrationsDir, db.driver === "postgres" ? "postgres" : "sqlite");
  const applied: string[] = [];
  await db.raw.execScript(MIGRATION_TABLE);

  // Serialize concurrent migration attempts (app + worker booting together).
  await db.raw.transaction(async () => {
    const rows = await db.raw.all<{ key: string; value: string }>(
      `SELECT key, value FROM schema_meta WHERE key LIKE 'migration:%'`,
    );
    const done = new Map(rows.map((r) => [r.key.slice("migration:".length), r.value]));

    for (const m of migrations) {
      const prev = done.get(m.name);
      if (prev !== undefined) {
        if (prev !== m.checksum) {
          // Older checkouts recorded a checksum over CRLF SQL. Accept that
          // legacy value and heal the row; any real content change still
          // produces a different checksum and fails below.
          const legacy = createHash("sha256")
            .update(m.sql.replace(/\n/g, "\r\n"))
            .digest("hex")
            .slice(0, 16);
          if (prev !== legacy) {
            throw new Error(
              `Migration ${m.name} was modified after being applied (checksum mismatch). ` +
                `Migrations are immutable; add a new migration instead.`,
            );
          }
          await db.raw.run(`UPDATE schema_meta SET value = ? WHERE key = ?`, [
            m.checksum,
            `migration:${m.name}`,
          ]);
        }
        continue;
      }
      const statements = m.sql
        .split(/;\s*\n/)
        .map((s) => s.trim())
        .filter(Boolean);
      for (const stmt of statements) await db.raw.execScript(stmt.endsWith(";") ? stmt : `${stmt};`);
      await db.raw.run(`INSERT INTO schema_meta (key, value) VALUES (?, ?)`, [
        `migration:${m.name}`,
        m.checksum,
      ]);
      applied.push(m.name);
    }
  });

  return applied;
}
