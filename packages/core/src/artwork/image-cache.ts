import { createHash } from "node:crypto";
import { mkdir, readFile, rename, stat, unlink, writeFile } from "node:fs/promises";
import { join } from "node:path";
import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import { ulid } from "../lib/ids.js";
import { badRequest, WhydahError } from "../lib/errors.js";

const MAX_IMAGE_BYTES = 25 * 1024 * 1024;
export const IMAGE_CACHE_MAX_AGE_MS = 180 * 86_400_000;
export const IMAGE_CACHE_MAX_BYTES = 512 * 1024 * 1024;
export const CACHED_IMAGE_HOSTS = ["image.tmdb.org", "artworks.thetvdb.com"] as const;

export interface ImageCachePruneOptions { maxAgeMs?: number; maxBytes?: number; }
export interface ImageCachePruneResult { deleted: number; freedBytes: number; }

export function cachedImageKey(url: string): string {
  return createHash("sha256").update(url).digest("hex");
}

export interface CachedImage { data: Buffer; mime: string; key: string; }
interface CacheRow { path: string; content_type: string | null; }

function detectImageMime(buffer: Buffer): string | null {
  if (buffer.length >= 3 && buffer[0] === 0xff && buffer[1] === 0xd8 && buffer[2] === 0xff) return "image/jpeg";
  if (buffer.length >= 8 && buffer[0] === 0x89 && buffer[1] === 0x50 && buffer[2] === 0x4e && buffer[3] === 0x47) return "image/png";
  if (buffer.length >= 12 && buffer.toString("ascii", 0, 4) === "RIFF" && buffer.toString("ascii", 8, 12) === "WEBP") return "image/webp";
  if (buffer.length >= 6 && buffer.toString("ascii", 0, 3) === "GIF") return "image/gif";
  return null;
}

function imageMime(buffer: Buffer, declared: string | null): string | null {
  const type = (declared ?? "").split(";")[0]?.trim().toLowerCase() ?? "";
  if (type.startsWith("image/")) return type;
  return detectImageMime(buffer);
}

/**
 * Caches remote cover art on disk and serves it through a stable local URL, so
 * revisiting the library reuses both the server cache and the browser cache
 * instead of refetching from TMDB/TVDB.
 */
export class ImageCacheService {
  private readonly allowedHosts: Set<string>;
  private readonly fetchImpl: typeof fetch;
  constructor(private readonly deps: { db: Db; logger: Logger; configDir: string; allowedHosts?: readonly string[]; fetchImpl?: typeof fetch }) {
    this.allowedHosts = new Set(deps.allowedHosts ?? CACHED_IMAGE_HOSTS);
    this.fetchImpl = deps.fetchImpl ?? fetch;
  }

  async get(rawUrl: string): Promise<CachedImage> {
    let parsed: URL;
    try { parsed = new URL(rawUrl.trim()); }
    catch { throw badRequest("Image URL is not allowed"); }
    if (parsed.protocol !== "https:" || !this.allowedHosts.has(parsed.hostname.toLowerCase())) {
      throw badRequest("Image URL is not allowed");
    }
    const url = parsed.toString();
    const key = cachedImageKey(url);
    const row = await this.deps.db.raw.get<CacheRow>(`SELECT path, content_type FROM artwork_cache WHERE url_hash = ?`, [key]);
    if (row) {
      const data = await readFile(row.path).catch(() => null);
      if (data && data.length > 0) {
        return { data, mime: imageMime(data, row.content_type) ?? "application/octet-stream", key };
      }
    }
    const fetched = await this.fetchImage(url);
    if (!fetched) throw new WhydahError("image_unavailable", "Could not fetch image", { status: 502 });
    const dir = join(this.deps.configDir, "artwork", "cache");
    await mkdir(dir, { recursive: true });
    const filePath = join(dir, key);
    const tmpPath = `${filePath}.${ulid()}.tmp`;
    await writeFile(tmpPath, fetched.data);
    await rename(tmpPath, filePath);
    await this.deps.db.raw.run(
      `INSERT INTO artwork_cache (id, url_hash, url, path, content_type, size, fetched_at)
       VALUES (?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(url_hash) DO UPDATE SET url = excluded.url, path = excluded.path, content_type = excluded.content_type,
         size = excluded.size, fetched_at = excluded.fetched_at`,
      [ulid(), key, url, filePath, fetched.mime, fetched.data.length, Date.now()],
    );
    return { data: fetched.data, mime: fetched.mime, key };
  }

  /**
   * Removes cover cache entries older than the retention window and, if needed,
   * the oldest entries until the remaining cache fits within the byte budget.
   */
  async prune(options: ImageCachePruneOptions = {}): Promise<ImageCachePruneResult> {
    const maxAgeMs = options.maxAgeMs ?? IMAGE_CACHE_MAX_AGE_MS;
    const maxBytes = options.maxBytes ?? IMAGE_CACHE_MAX_BYTES;
    const rows = await this.deps.db.raw.all<{ id: string; path: string; size: number | null; fetched_at: number }>(
      `SELECT id, path, size, fetched_at FROM artwork_cache ORDER BY fetched_at DESC`,
    );
    const now = Date.now();
    let keptBytes = 0;
    let deleted = 0;
    let freedBytes = 0;
    for (const row of rows) {
      let size = row.size === null || row.size === undefined ? null : Number(row.size);
      if (size === null || !Number.isFinite(size)) {
        size = await stat(row.path).then((info) => info.size).catch(() => 0);
      }
      const expired = maxAgeMs > 0 && Number(row.fetched_at) < now - maxAgeMs;
      const overBudget = maxBytes > 0 && keptBytes + size > maxBytes;
      if (expired || overBudget) {
        await unlink(row.path).catch(() => undefined);
        await this.deps.db.raw.run(`DELETE FROM artwork_cache WHERE id = ?`, [row.id]);
        deleted += 1;
        freedBytes += size;
        continue;
      }
      keptBytes += size;
    }
    return { deleted, freedBytes };
  }

  private async fetchImage(url: string): Promise<{ data: Buffer; mime: string } | null> {
    try {
      const res = await this.fetchImpl(url, { headers: { "user-agent": "Whydah/1.5", accept: "image/*" }, signal: AbortSignal.timeout(20_000) });
      if (!res.ok) return null;
      const length = Number(res.headers.get("content-length") ?? "0");
      if (Number.isFinite(length) && length > MAX_IMAGE_BYTES) return null;
      const buffer = Buffer.from(await res.arrayBuffer());
      if (buffer.length === 0 || buffer.length > MAX_IMAGE_BYTES) return null;
      const mime = imageMime(buffer, res.headers.get("content-type"));
      if (!mime) return null;
      return { data: buffer, mime };
    } catch (err) {
      this.deps.logger.warn({ err, url }, "cached image fetch failed");
      return null;
    }
  }
}
