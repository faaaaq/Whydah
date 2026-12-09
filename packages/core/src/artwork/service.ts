import { mkdir, readFile, unlink, writeFile } from "node:fs/promises";
import { dirname, join } from "node:path";
import sharp from "sharp";
import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import { httpRequest } from "../lib/http.js";
import { ulid } from "../lib/ids.js";
import { notFound } from "../lib/errors.js";

export type ArtworkKind = "poster" | "fanart";

export interface OverlayOptions {
  resolution: boolean;
  hdr: boolean;
  audio: boolean;
  codec: boolean;
  position?: "top-right" | "bottom-right" | "top-left" | "bottom-left";
  size?: "small" | "normal" | "large";
  rating?: "none" | "tmdb" | "imdb" | "rt";
}

interface ArtworkRow {
  id: string;
  item_id: string;
  kind: ArtworkKind;
  source_url: string | null;
  file_path: string;
  original_images: string | null;
  updated_at: number;
}

/**
 * Per-item artwork overrides. Images are normalised to JPEG, kept under
 * /config/artwork, and mirrored into the item folder as poster.jpg/fanart.jpg
 * so media servers pick them up.
 */
export class ArtworkService {
  constructor(private readonly deps: { db: Db; logger: Logger; configDir: string }) {}

  private dir(itemId: string): string {
    return join(this.deps.configDir, "artwork", itemId);
  }

  private async item(itemId: string) {
    const item = await this.deps.db.raw.get<{ id: string; images: string | null }>(`SELECT id, images FROM library_items WHERE id = ?`, [itemId]);
    if (!item) throw notFound("Library item");
    return item;
  }

  private async itemFolder(itemId: string): Promise<string | null> {
    const row = await this.deps.db.raw.get<{ path: string }>(
      `SELECT path FROM media_files WHERE item_id = ? AND status != 'missing' ORDER BY id LIMIT 1`,
      [itemId],
    );
    return row?.path ? dirname(row.path) : null;
  }

  async list(itemId: string): Promise<{ kind: ArtworkKind; url: string; updatedAt: number }[]> {
    const rows = await this.deps.db.raw.all<ArtworkRow>(`SELECT * FROM artwork_overrides WHERE item_id = ?`, [itemId]);
    return rows.map((row) => ({
      kind: row.kind,
      url: `/api/v1/library/${itemId}/artwork/${row.kind}?v=${row.updated_at}`,
      updatedAt: Number(row.updated_at),
    }));
  }

  async saveUrl(itemId: string, kind: ArtworkKind, url: string): Promise<{ kind: ArtworkKind; url: string }> {
    const res = await httpRequest<Buffer>(url, { expect: "buffer", timeoutMs: 30_000 });
    return this.saveBuffer(itemId, kind, res.data);
  }

  async saveBuffer(itemId: string, kind: ArtworkKind, buffer: Buffer): Promise<{ kind: ArtworkKind; url: string }> {
    const item = await this.item(itemId);
    const normalized = await sharp(buffer).rotate().jpeg({ quality: 92 }).toBuffer();
    const dir = this.dir(itemId);
    await mkdir(dir, { recursive: true });
    const filePath = join(dir, `${kind}.jpg`);
    await writeFile(filePath, normalized);

    const existing = await this.deps.db.raw.get<ArtworkRow>(`SELECT * FROM artwork_overrides WHERE item_id = ? AND kind = ?`, [itemId, kind]);
    const originalImages = existing?.original_images ?? item.images ?? "[]";
    const now = Date.now();
    await this.deps.db.raw.run(
      `INSERT INTO artwork_overrides (id, item_id, kind, source_url, file_path, original_images, updated_at)
       VALUES (?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(item_id, kind) DO UPDATE SET source_url = excluded.source_url, file_path = excluded.file_path,
         updated_at = excluded.updated_at`,
      [existing?.id ?? ulid(), itemId, kind, null, filePath, originalImages, now],
    );

    const images = JSON.parse(originalImages) as { url: string; type: string; language?: string }[];
    const served = `/api/v1/library/${itemId}/artwork/${kind}?v=${now}`;
    const next = images.filter((image) => image.type !== kind);
    next.unshift({ url: served, type: kind });
    await this.deps.db.raw.run(`UPDATE library_items SET images = ? WHERE id = ?`, [JSON.stringify(next), itemId]);

    const folder = await this.itemFolder(itemId);
    if (folder) {
      const sidecar = join(folder, kind === "poster" ? "poster.jpg" : "fanart.jpg");
      await writeFile(sidecar, normalized).catch((err: Error) =>
        this.deps.logger.warn({ err, path: sidecar }, "could not write artwork sidecar"),
      );
    }
    return { kind, url: served };
  }

  async setOverlay(itemId: string, options: OverlayOptions): Promise<{ kind: ArtworkKind; url: string }> {
    const item = await this.item(itemId);
    const existing = await this.deps.db.raw.get<ArtworkRow>(`SELECT * FROM artwork_overrides WHERE item_id = ? AND kind = 'poster'`, [itemId]);
    const dir = this.dir(itemId);
    await mkdir(dir, { recursive: true });
    const basePath = join(dir, "poster-base.jpg");
    let base: Buffer;
    if (existing?.source_url?.startsWith("/")) {
      base = await readFile(existing.source_url);
    } else if (existing) {
      base = await readFile(existing.file_path);
      await writeFile(basePath, base);
    } else {
      const images = JSON.parse(item.images ?? "[]") as { url: string; type: string }[];
      const poster = images.find((image) => image.type === "poster")?.url;
      if (!poster) throw notFound("Poster artwork");
      const res = await httpRequest<Buffer>(poster, { expect: "buffer", timeoutMs: 30_000 });
      base = await sharp(res.data).rotate().jpeg({ quality: 92 }).toBuffer();
      await writeFile(basePath, base);
    }
    const rendered = await this.renderOverlay(base, itemId, options);
    const filePath = join(dir, "poster.jpg");
    await writeFile(filePath, rendered);
    const now = Date.now();
    const originalImages = existing?.original_images ?? item.images ?? "[]";
    await this.deps.db.raw.run(
      `INSERT INTO artwork_overrides (id, item_id, kind, source_url, file_path, original_images, updated_at)
       VALUES (?, ?, 'poster', ?, ?, ?, ?)
       ON CONFLICT(item_id, kind) DO UPDATE SET source_url = excluded.source_url, file_path = excluded.file_path, updated_at = excluded.updated_at`,
      [existing?.id ?? ulid(), itemId, basePath, filePath, originalImages, now],
    );
    const images = JSON.parse(originalImages) as { url: string; type: string }[];
    const served = `/api/v1/library/${itemId}/artwork/poster?v=${now}`;
    const next = images.filter((image) => image.type !== "poster");
    next.unshift({ url: served, type: "poster" });
    await this.deps.db.raw.run(`UPDATE library_items SET images = ? WHERE id = ?`, [JSON.stringify(next), itemId]);
    const folder = await this.itemFolder(itemId);
    if (folder) await writeFile(join(folder, "poster.jpg"), rendered).catch(() => undefined);
    return { kind: "poster", url: served };
  }

  private async renderOverlay(buffer: Buffer, itemId: string, options: OverlayOptions): Promise<Buffer> {
    const row = await this.deps.db.raw.get<{ video: string | null; hdr: string | null; audio: string | null }>(
      `SELECT ma.video, ma.hdr, ma.audio FROM media_files mf JOIN media_analysis ma ON ma.id = mf.analysis_id
       WHERE mf.item_id = ? AND mf.status != 'missing' AND mf.analysis_id IS NOT NULL LIMIT 1`,
      [itemId],
    );
    const video = row?.video ? (JSON.parse(row.video) as { width?: number; height?: number; codec?: string }) : {};
    const hdr = row?.hdr ? (JSON.parse(row.hdr) as string[]) : [];
    const audio = row?.audio ? (JSON.parse(row.audio) as { codec?: string; channels?: number }[]) : [];
    const ratings = await this.deps.db.raw.get<{ rating: number | null; imdb_rating: number | null; rt_rating: number | null }>(
      `SELECT rating, imdb_rating, rt_rating FROM library_items WHERE id = ?`,
      [itemId],
    );
    const labels: string[] = [];
    if (options.rating === "tmdb" && ratings?.rating != null) labels.push(`TMDB ${Number(ratings.rating).toFixed(1)}`);
    if (options.rating === "imdb" && ratings?.imdb_rating != null) labels.push(`IMDb ${Number(ratings.imdb_rating).toFixed(1)}`);
    if (options.rating === "rt" && ratings?.rt_rating != null) labels.push(`RT ${Number(ratings.rt_rating)}%`);
    if (options.resolution && video.width && video.height) {
      labels.push(video.width >= 3800 ? "4K" : video.height >= 1000 || video.width >= 1900 ? "1080p" : video.height >= 700 ? "720p" : "SD");
    }
    if (options.hdr && hdr.length) {
      const label = hdr.includes("dolby_vision") ? "DV" : hdr.includes("hdr10_plus") ? "HDR10+" : hdr.includes("hdr10") ? "HDR10" : hdr.includes("hlg") ? "HLG" : null;
      if (label) labels.push(label);
    }
    if (options.audio && audio[0]?.codec) {
      const channels = audio[0].channels === 8 ? "7.1" : audio[0].channels === 6 ? "5.1" : audio[0].channels === 2 ? "2.0" : "";
      labels.push(`${audio[0].codec.toUpperCase()}${channels ? ` ${channels}` : ""}`);
    }
    if (options.codec && video.codec) labels.push(video.codec.toUpperCase());
    if (labels.length === 0) return buffer;
    const meta = await sharp(buffer).metadata();
    const width = meta.width ?? 1000;
    const height = meta.height ?? 1500;
    const scale = options.size === "small" ? 0.028 : options.size === "large" ? 0.045 : 0.035;
    const size = Math.max(18, Math.round(width * scale));
    const pad = Math.round(size * 0.45);
    const line = size + pad;
    const right = !options.position || options.position.endsWith("right");
    const bottom = options.position?.startsWith("bottom") ?? false;
    const svg = `<svg width="${width}" height="${height}" xmlns="http://www.w3.org/2000/svg">${labels
      .map((label, index) => {
        const offset = bottom ? labels.length - 1 - index : index;
        const y = bottom ? height - pad - offset * line : pad + size + offset * line;
        const boxWidth = Math.round(label.length * size * 0.62 + pad * 1.4);
        const boxX = right ? width - boxWidth - pad : pad;
        const textX = right ? width - pad - pad / 2 : pad + pad / 2 + boxWidth - pad * 1.4;
        return `<g><rect x="${boxX}" y="${y - size}" rx="${Math.round(size * 0.25)}" width="${boxWidth}" height="${size + pad * 0.8}" fill="rgba(0,0,0,0.72)"/><text x="${textX}" y="${y}" text-anchor="${right ? "end" : "start"}" font-family="Arial, Helvetica, sans-serif" font-size="${size}" font-weight="700" fill="#fff">${label}</text></g>`;
      })
      .join("")}</svg>`;
    return sharp(buffer).composite([{ input: Buffer.from(svg) }]).jpeg({ quality: 92 }).toBuffer();
  }

  async reset(itemId: string, kind?: ArtworkKind): Promise<void> {    const rows = kind
      ? await this.deps.db.raw.all<ArtworkRow>(`SELECT * FROM artwork_overrides WHERE item_id = ? AND kind = ?`, [itemId, kind])
      : await this.deps.db.raw.all<ArtworkRow>(`SELECT * FROM artwork_overrides WHERE item_id = ?`, [itemId]);
    if (rows.length === 0) return;
    const item = await this.item(itemId);
    const images = item.images ? (JSON.parse(item.images) as { url: string; type: string }[]) : [];
    const removedTypes = new Set(rows.map((row) => row.kind));
    const restored = rows.find((row) => row.original_images)?.original_images;
    const original = restored ? (JSON.parse(restored) as { url: string; type: string }[]) : images.filter((image) => !removedTypes.has(image.type as ArtworkKind));
    await this.deps.db.raw.run(`UPDATE library_items SET images = ? WHERE id = ?`, [JSON.stringify(original), itemId]);
    const folder = await this.itemFolder(itemId);
    for (const row of rows) {
      await unlink(row.file_path).catch(() => undefined);
      if (row.source_url?.startsWith("/")) await unlink(row.source_url).catch(() => undefined);
      if (folder) {
        await unlink(join(folder, row.kind === "poster" ? "poster.jpg" : "fanart.jpg")).catch(() => undefined);
      }
    }
    if (kind) await this.deps.db.raw.run(`DELETE FROM artwork_overrides WHERE item_id = ? AND kind = ?`, [itemId, kind]);
    else await this.deps.db.raw.run(`DELETE FROM artwork_overrides WHERE item_id = ?`, [itemId]);
  }

  async file(itemId: string, kind: ArtworkKind): Promise<{ data: Buffer; mime: string } | null> {
    const row = await this.deps.db.raw.get<ArtworkRow>(`SELECT * FROM artwork_overrides WHERE item_id = ? AND kind = ?`, [itemId, kind]);
    if (!row) return null;
    const data = await readFile(row.file_path).catch(() => null);
    if (!data) return null;
    return { data, mime: "image/jpeg" };
  }
}
