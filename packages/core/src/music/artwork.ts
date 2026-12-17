import { spawn } from "node:child_process";
import { createHash } from "node:crypto";
import { existsSync, mkdirSync } from "node:fs";
import { readFile, writeFile } from "node:fs/promises";
import { join } from "node:path";
import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import { editionlessTitleKey, normalizeArtistName, normalizeMatchName, trimArticle } from "./normalize.js";
import { resolveInsideRoot } from "./scanner.js";

const CACHE_TTL_MS = 30 * 24 * 60 * 60 * 1000;
const ALLOWED_IMAGE_HOSTS = new Set([
  "coverartarchive.org",
  "i.scdn.co",
  "cdn-images.dzcdn.net",
  "e-cdns-images.dzcdn.net",
  "is1-ssl.mzstatic.com",
  "is2-ssl.mzstatic.com",
  "is3-ssl.mzstatic.com",
  "is4-ssl.mzstatic.com",
  "is5-ssl.mzstatic.com",
]);

type Row = Record<string, unknown>;

function allowedHost(url: URL): boolean {
  return url.protocol === "https:" && ALLOWED_IMAGE_HOSTS.has(url.hostname.toLowerCase());
}

/** Comparison keys for album titles; artwork tolerates article/edition/bracket differences. */
function albumTitleKeys(title: string): Set<string> {
  const base = normalizeMatchName(title);
  const withoutBrackets = normalizeMatchName(title.replace(/\s*[([][^)\]]*[)\]]\s*$/, "").trim());
  const editionless = editionlessTitleKey(title);
  const keys = new Set<string>();
  for (const key of [base, withoutBrackets, editionless]) {
    if (!key) continue;
    keys.add(key);
    if (key.startsWith("the ")) keys.add(key.slice(4));
  }
  return keys;
}

function albumTitlesMatch(candidate: string, target: string): boolean {
  const targetKeys = albumTitleKeys(target);
  if (targetKeys.size === 0) return false;
  for (const key of albumTitleKeys(candidate)) {
    if (targetKeys.has(key)) return true;
  }
  return false;
}

function artistNamesMatch(candidate: string, target: string): boolean {
  const targetKey = normalizeArtistName(target);
  const candidateKey = normalizeArtistName(candidate);
  if (!targetKey || !candidateKey) return false;
  if (targetKey === candidateKey) return true;
  if (targetKey === "various artists" || candidateKey === "various artists") return false;
  return trimArticle(targetKey) === trimArticle(candidateKey);
}

function artworkUrl(url: string): string {
  return url.replace(/\/\d+x\d+bb\./, "/600x600bb.");
}

function detectImageType(bytes: Buffer): string {
  if (bytes.length >= 8 && bytes[0] === 0x89 && bytes[1] === 0x50) return "image/png";
  if (bytes.length >= 3 && bytes[0] === 0xff && bytes[1] === 0xd8) return "image/jpeg";
  if (bytes.length >= 12 && bytes.subarray(8, 12).toString("ascii") === "WEBP") return "image/webp";
  return "application/octet-stream";
}

export class MusicArtworkService {
  private readonly cacheDir: string;
  constructor(
    private readonly deps: {
      db: Db;
      configDir: string;
      logger?: Logger;
      fetchImpl?: typeof fetch;
      ffmpegPath?: string;
    },
  ) {
    this.cacheDir = join(deps.configDir, "artwork", "music");
  }

  /**
   * Extracts the embedded attached picture from a library file. This is the
   * primary source for tag-derived local albums that no provider knows.
   */
  private async extractCover(filePath: string): Promise<Buffer | null> {
    const bin = this.deps.ffmpegPath ?? process.env.WHYDAH_FFMPEG_PATH ?? process.env.FFMPEG_PATH ?? "ffmpeg";
    return new Promise((resolvePromise) => {
      let settled = false;
      const finish = (value: Buffer | null) => {
        if (settled) return;
        settled = true;
        resolvePromise(value);
      };
      let child;
      try {
        child = spawn(
          bin,
          ["-v", "error", "-i", filePath, "-map", "0:v:0", "-c", "copy", "-f", "image2pipe", "pipe:1"],
          { stdio: ["ignore", "pipe", "ignore"], windowsHide: true },
        );
      } catch {
        finish(null);
        return;
      }
      const chunks: Buffer[] = [];
      let total = 0;
      const timer = setTimeout(() => {
        child.kill();
        finish(null);
      }, 20_000);
      child.stdout?.on("data", (chunk: Buffer) => {
        total += chunk.length;
        if (total > 12 * 1024 * 1024) {
          clearTimeout(timer);
          child.kill();
          finish(null);
          return;
        }
        chunks.push(chunk);
      });
      child.once("error", () => {
        clearTimeout(timer);
        finish(null);
      });
      child.once("close", (code) => {
        clearTimeout(timer);
        if (code !== 0 || chunks.length === 0) {
          finish(null);
          return;
        }
        const bytes = Buffer.concat(chunks);
        const type = detectImageType(bytes);
        finish(type === "application/octet-stream" ? null : bytes);
      });
    });
  }

  private async embeddedAlbumCover(albumId: string): Promise<Buffer | null> {
    const row = await this.deps.db.raw.get<{ root: string; relative_path: string }>(
      `SELECT f.root, f.relative_path FROM music_files f
       WHERE f.album_id = ? AND f.variant_role = 'primary' ORDER BY f.id LIMIT 1`,
      [albumId],
    );
    if (!row) return null;
    try {
      return await this.extractCover(resolveInsideRoot(String(row.root), String(row.relative_path)));
    } catch {
      return null;
    }
  }

  private fileName(kind: "artist" | "album", id: string): string {
    // Must live inside the cache directory; a bare filename is resolved against
    // the app working directory, which is read-only in the image.
    return join(this.cacheDir, `${kind}-${createHash("sha1").update(id).digest("hex")}.img`);
  }

  private async cached(file: string): Promise<Buffer | null> {
    try {
      const metaPath = `${file}.json`;
      if (!existsSync(metaPath) || !existsSync(file)) return null;
      const meta = JSON.parse(await readFile(metaPath, "utf8")) as { expiresAt: number };
      if (!meta.expiresAt || meta.expiresAt < Date.now()) return null;
      return await readFile(file);
    } catch {
      return null;
    }
  }

  private async store(file: string, bytes: Buffer): Promise<void> {
    mkdirSync(this.cacheDir, { recursive: true });
    await writeFile(file, bytes);
    await writeFile(`${file}.json`, JSON.stringify({ expiresAt: Date.now() + CACHE_TTL_MS }));
  }

  private async fetchImage(url: string): Promise<{ bytes: Buffer; contentType: string } | null> {
    let parsed: URL;
    try {
      parsed = new URL(url);
    } catch {
      return null;
    }
    if (!allowedHost(parsed)) return null;
    const fetchImpl = this.deps.fetchImpl ?? fetch;
    try {
      const response = await fetchImpl(parsed.toString(), {
        headers: { "user-agent": "Whydah/1.2" },
        redirect: "follow",
        signal: AbortSignal.timeout(20_000),
      });
      if (!response.ok) return null;
      const finalUrl = new URL(response.url || parsed.toString());
      const contentType = (response.headers.get("content-type") ?? "").split(";")[0]!.trim().toLowerCase();
      if (!["image/jpeg", "image/jpg", "image/png", "image/webp"].includes(contentType)) return null;
      if (finalUrl.protocol !== "https:") return null;
      const buffer = Buffer.from(await response.arrayBuffer());
      if (buffer.byteLength === 0 || buffer.byteLength > 12 * 1024 * 1024) return null;
      return { bytes: buffer, contentType };
    } catch (err) {
      this.deps.logger?.warn({ err, url }, "music artwork download failed");
      return null;
    }
  }

  private async deezerArtistImage(artistName: string): Promise<string | null> {
    const fetchImpl = this.deps.fetchImpl ?? fetch;
    try {
      const response = await fetchImpl(`https://api.deezer.com/search/artist?q=${encodeURIComponent(artistName)}&limit=10`, {
        headers: { "user-agent": "Whydah/1.2" },
        signal: AbortSignal.timeout(15_000),
      });
      if (!response.ok) return null;
      const data = (await response.json()) as { data?: Array<{ name?: string; picture_xl?: string; picture_big?: string }> };
      // Fold a leading English article so "Carpenters" can match "The Carpenters".
      const match = (data.data ?? []).find((candidate) => candidate.name && artistNamesMatch(candidate.name, artistName));
      return match?.picture_xl ?? match?.picture_big ?? null;
    } catch {
      return null;
    }
  }

  private async deezerArtistId(artistName: string): Promise<number | null> {
    const fetchImpl = this.deps.fetchImpl ?? fetch;
    try {
      const response = await fetchImpl(`https://api.deezer.com/search/artist?q=${encodeURIComponent(artistName)}&limit=10`, {
        headers: { "user-agent": "Whydah/1.2" },
        signal: AbortSignal.timeout(15_000),
      });
      if (!response.ok) return null;
      const data = (await response.json()) as { data?: Array<{ id?: number; name?: string }> };
      const match = (data.data ?? []).find((candidate) => candidate.name && artistNamesMatch(candidate.name, artistName));
      return match?.id ?? null;
    } catch {
      return null;
    }
  }

  /** Deezer's album search misses compilations; fall back to the artist's album list. */
  private async deezerArtistAlbumCover(artistName: string, albumTitle: string): Promise<string | null> {
    const artistId = await this.deezerArtistId(artistName);
    if (!artistId) return null;
    const fetchImpl = this.deps.fetchImpl ?? fetch;
    try {
      const response = await fetchImpl(`https://api.deezer.com/artist/${artistId}/albums?limit=100`, {
        headers: { "user-agent": "Whydah/1.2" },
        signal: AbortSignal.timeout(15_000),
      });
      if (!response.ok) return null;
      const data = (await response.json()) as { data?: Array<{ title?: string; cover_xl?: string; cover_big?: string }> };
      const match = (data.data ?? []).find((candidate) => candidate.title && albumTitlesMatch(candidate.title, albumTitle));
      return match?.cover_xl ?? match?.cover_big ?? null;
    } catch {
      return null;
    }
  }

  /** Last album-cover fallback: search by the title alone and corroborate the artist. */
  private async deezerAlbumCoverByTitle(artistName: string, albumTitle: string): Promise<string | null> {
    const fetchImpl = this.deps.fetchImpl ?? fetch;
    try {
      const response = await fetchImpl(`https://api.deezer.com/search/album?q=${encodeURIComponent(albumTitle)}&limit=20`, {
        headers: { "user-agent": "Whydah/1.2" },
        signal: AbortSignal.timeout(15_000),
      });
      if (!response.ok) return null;
      const data = (await response.json()) as {
        data?: Array<{ title?: string; cover_xl?: string; cover_big?: string; artist?: { name?: string } }>;
      };
      const match = (data.data ?? []).find(
        (candidate) =>
          candidate.title &&
          albumTitlesMatch(candidate.title, albumTitle) &&
          (!candidate.artist?.name || artistNamesMatch(candidate.artist.name, artistName)),
      );
      return match?.cover_xl ?? match?.cover_big ?? null;
    } catch {
      return null;
    }
  }

  /** iTunes catalog fallback; its collection list covers many compilations Deezer omits. */
  private async itunesAlbumCover(artistName: string, albumTitle: string): Promise<string | null> {
    const fetchImpl = this.deps.fetchImpl ?? fetch;
    try {
      const response = await fetchImpl(
        `https://itunes.apple.com/search?term=${encodeURIComponent(`${artistName} ${albumTitle}`)}&entity=album&limit=25&country=US`,
        { headers: { "user-agent": "Whydah/1.2" }, signal: AbortSignal.timeout(15_000) },
      );
      if (!response.ok) return null;
      const data = (await response.json()) as {
        results?: Array<{ collectionName?: string; artistName?: string; artworkUrl100?: string; artworkUrl60?: string }>;
      };
      const match = (data.results ?? []).find(
        (candidate) =>
          candidate.collectionName &&
          albumTitlesMatch(candidate.collectionName, albumTitle) &&
          (!candidate.artistName || artistNamesMatch(candidate.artistName, artistName)),
      );
      const artwork = match?.artworkUrl100 ?? match?.artworkUrl60 ?? "";
      return artwork ? artworkUrl(artwork) : null;
    } catch {
      return null;
    }
  }

  private async deezerAlbumCover(artistName: string, albumTitle: string): Promise<string | null> {
    const fetchImpl = this.deps.fetchImpl ?? fetch;
    try {
      const response = await fetchImpl(
        `https://api.deezer.com/search/album?q=${encodeURIComponent(`${artistName} ${albumTitle}`)}&limit=10`,
        { headers: { "user-agent": "Whydah/1.2" }, signal: AbortSignal.timeout(15_000) },
      );
      if (!response.ok) return null;
      const data = (await response.json()) as { data?: Array<{ title?: string; cover_xl?: string; cover_big?: string; artist?: { name?: string } }> };
      const match = (data.data ?? []).find(
        (candidate) =>
          candidate.title &&
          albumTitlesMatch(candidate.title, albumTitle) &&
          (!candidate.artist?.name || artistNamesMatch(candidate.artist.name, artistName)),
      );
      return match?.cover_xl ?? match?.cover_big ?? null;
    } catch {
      return null;
    }
  }

  async getArtistImage(artistId: string): Promise<Buffer | null> {
    const artist = await this.deps.db.raw.get<Row>(`SELECT * FROM music_artists WHERE id = ?`, [artistId]);
    if (!artist) return null;
    const file = this.fileName("artist", artistId);
    const cached = await this.cached(file);
    if (cached) return cached;
    let url = String(artist.image_url ?? "");
    if (!url) {
      url = (await this.deezerArtistImage(String(artist.name ?? ""))) ?? "";
      if (url) {
        await this.deps.db.raw.run(`UPDATE music_artists SET image_url = ? WHERE id = ?`, [url, artistId]).catch(() => undefined);
      }
    }
    if (url) {
      const fetched = await this.fetchImage(url);
      if (fetched) {
        await this.store(file, fetched.bytes);
        return fetched.bytes;
      }
    }
    // Last resort: a record-sleeve from the artist's first album, usually the
    // embedded artwork of a scanned file.
    const album = await this.deps.db.raw.get<{ id: string }>(
      `SELECT id FROM music_albums WHERE artist_id = ? ORDER BY COALESCE(year, 9999) ASC, id ASC LIMIT 1`,
      [artistId],
    );
    if (!album) return null;
    // Embedded artwork only here, so a missing artist image cannot fan out into
    // a chain of provider lookups for every artist on the library page.
    const cover = await this.embeddedAlbumCover(album.id);
    if (!cover) return null;
    await this.store(file, cover);
    return cover;
  }

  async getAlbumCover(albumId: string): Promise<Buffer | null> {
    const album = await this.deps.db.raw.get<Row>(
      `SELECT al.*, a.name AS artist_name FROM music_albums al JOIN music_artists a ON a.id = al.artist_id WHERE al.id = ?`,
      [albumId],
    );
    if (!album) return null;
    const file = this.fileName("album", albumId);
    const cached = await this.cached(file);
    if (cached) return cached;
    const embedded = await this.embeddedAlbumCover(albumId);
    if (embedded) {
      await this.store(file, embedded);
      return embedded;
    }
    let url = String(album.cover_url ?? "");
    if (!url && String(album.musicbrainz_id ?? "").match(/^[0-9a-f-]{36}$/i)) {
      url = `https://coverartarchive.org/release-group/${String(album.musicbrainz_id)}/front-500`;
    }
    if (!url) {
      const artistName = String(album.artist_name ?? "");
      const albumTitle = String(album.title ?? "");
      url =
        (await this.deezerAlbumCover(artistName, albumTitle)) ??
        (await this.deezerArtistAlbumCover(artistName, albumTitle)) ??
        (await this.deezerAlbumCoverByTitle(artistName, albumTitle)) ??
        (await this.itunesAlbumCover(artistName, albumTitle)) ??
        "";
      if (url) {
        await this.deps.db.raw.run(`UPDATE music_albums SET cover_url = ? WHERE id = ?`, [url, albumId]).catch(() => undefined);
      }
    }
    if (!url) return null;
    const fetched = await this.fetchImage(url);
    if (!fetched) return null;
    await this.store(file, fetched.bytes);
    return fetched.bytes;
  }
}
