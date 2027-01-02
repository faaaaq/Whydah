import { existsSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import type { Db } from "../src/db/index.js";
import { ImageCacheService } from "../src/artwork/image-cache.js";
import { createSqliteDb } from "../src/db/sqlite.js";
import { migrate } from "../src/db/migrate.js";

const JPEG = Buffer.from([0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0x4a, 0x46, 0x49, 0x46, 0x00, 0x01]);
const tempDirs: string[] = [];
function tempDir(): string { const dir = mkdtempSync(join(tmpdir(), "whydah-images-")); tempDirs.push(dir); return dir; }
afterEach(() => { for (const dir of tempDirs.splice(0)) rmSync(dir, { recursive: true, force: true }); });

function fakeDb() {
  const rows = new Map<string, { path: string; content_type: string | null }>();
  const raw = {
    async get(sql: string, params: unknown[]) {
      if (sql.includes("FROM artwork_cache")) return rows.get(String(params[0]));
      return undefined;
    },
    async run(sql: string, params: unknown[]) {
      if (sql.includes("INSERT INTO artwork_cache")) rows.set(String(params[1]), { path: String(params[3]), content_type: String(params[4]) });
    },
    async all() { return []; },
    async exec() { return undefined; },
    async transaction<T>(fn: () => Promise<T>) { return fn(); },
  };
  const db = { raw, transaction<T>(fn: () => Promise<T>) { return fn(); } } as unknown as Db;
  return { db, rows };
}

describe("image cache", () => {
  it("fetches a remote cover once and serves later reads from disk", async () => {
    const configDir = tempDir();
    const { db, rows } = fakeDb();
    let calls = 0;
    const fetchImpl = (async () => { calls++; return new Response(JPEG, { status: 200, headers: { "content-type": "image/jpeg" } }); }) as typeof fetch;
    const service = new ImageCacheService({ db, configDir, logger: { warn() {}, info() {}, debug() {}, error() {} } as never, fetchImpl });
    const url = "https://image.tmdb.org/t/p/w500/poster.jpg";
    const first = await service.get(url);
    expect(first.mime).toBe("image/jpeg");
    expect(first.data).toEqual(JPEG);
    expect(existsSync(join(configDir, "artwork", "cache", first.key))).toBe(true);
    expect(rows.size).toBe(1);
    const second = await service.get(url);
    expect(second.data).toEqual(JPEG);
    expect(calls).toBe(1);
  });

  it("rejects hosts outside the artwork allowlist", async () => {
    const { db } = fakeDb();
    const service = new ImageCacheService({ db, configDir: tempDir(), logger: { warn() {}, info() {}, debug() {}, error() {} } as never });
    await expect(service.get("https://example.com/poster.jpg")).rejects.toThrow(/not allowed/i);
    await expect(service.get("http://image.tmdb.org/t/p/w500/poster.jpg")).rejects.toThrow(/not allowed/i);
  });

  it("prunes expired entries and oldest entries beyond the byte budget", async () => {
    const db = createSqliteDb(":memory:");
    try {
      const migrations = new URL("../drizzle", import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, "$1");
      await migrate(db, migrations);
      const dir = tempDir();
      const service = new ImageCacheService({ db, configDir: dir, logger: { warn() {}, info() {}, debug() {}, error() {} } as never });
      const now = Date.now();
      const entries = [
        { id: "newest", fetchedAt: now, keep: true },
        { id: "second", fetchedAt: now - 1000, keep: false },
        { id: "expired", fetchedAt: now - 200 * 86_400_000, keep: false },
      ];
      for (const entry of entries) {
        const path = join(dir, `${entry.id}.img`);
        writeFileSync(path, Buffer.alloc(10));
        await db.raw.run(
          `INSERT INTO artwork_cache (id, url_hash, url, path, content_type, size, fetched_at) VALUES (?, ?, ?, ?, 'image/jpeg', 10, ?)`,
          [entry.id, `hash-${entry.id}`, `https://image.tmdb.org/t/p/w500/${entry.id}.jpg`, path, entry.fetchedAt],
        );
      }
      const result = await service.prune({ maxAgeMs: 180 * 86_400_000, maxBytes: 15 });
      expect(result).toEqual({ deleted: 2, freedBytes: 20 });
      for (const entry of entries) expect(existsSync(join(dir, `${entry.id}.img`))).toBe(entry.keep);
      const remaining = await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM artwork_cache`);
      expect(remaining?.n).toBe(1);
    } finally {
      await db.close();
    }
  });
});
