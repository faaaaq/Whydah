import { httpRequest } from "../lib/http.js";
import { WhydahError } from "../lib/errors.js";
import { absoluteUrl, decodeEntities, decodeMagnet, magnetInfoHash, parseSizeToBytes, stripTags, xmlText } from "../lib/html.js";
import { bestTitleMatch } from "./release.js";
import type { IndexerAdapter, IndexerCaps, IndexerConfig, IndexerResult, IndexerSearchRequest } from "./types.js";

/**
 * Nyaa.si adapter — a native tracker (no Jackett/Prowlarr proxy).
 *
 * Nyaa exposes plain HTML search pages and an RSS feed; both are parsed here.
 * The search page gives seeders/leechers and an exact size per row, so results
 * are complete without a second request per release.
 */
export interface NyaaSettings {
  /** Mirror (nyaa.si is canonical). */
  baseUrl?: string;
  /** Nyaa category, e.g. "1_2" (Anime – English-translated), "4_0" (Live Action). */
  category?: string;
  sort?: "seeders" | "date";
}

const DEFAULT_BASE = "https://nyaa.si";

export class NyaaAdapter implements IndexerAdapter {
  private readonly base: string;
  private readonly category: string;
  private readonly sort: "seeders" | "date";

  constructor(private readonly config: IndexerConfig) {
    const settings = (config.settings ?? {}) as NyaaSettings;
    this.base = (settings.baseUrl || DEFAULT_BASE).replace(/\/$/, "");
    this.category = settings.category ?? "1_2";
    this.sort = settings.sort ?? "seeders";
  }

  async caps(): Promise<IndexerCaps> {
    return {
      search: true,
      tvSearch: true,
      movieSearch: true,
      musicSearch: false,
      bookSearch: false,
      animeSearch: true,
      tvRss: true,
      movieRss: true,
      categories: [5070, 2000],
      limits: { default: 75, max: 75 },
    };
  }

  async test(): Promise<{ ok: boolean; caps?: IndexerCaps; error?: string }> {
    try {
      const res = await httpRequest<string>(`${this.base}/?page=rss&c=${this.category}&f=0`, {
        expect: "text",
        timeoutMs: 20_000,
      });
      const items = countItems(res.data);
      if (items === 0) return { ok: false, error: "Feed returned no items" };
      return { ok: true, caps: await this.caps() };
    } catch (err) {
      return { ok: false, error: (err as Error).message };
    }
  }

  async search(request: IndexerSearchRequest): Promise<IndexerResult[]> {
    const query = buildQuery(request);
    const fetchPage = async (term: string, sort: "seeders" | "date"): Promise<IndexerResult[]> => {
      const params = new URLSearchParams({ c: this.category, f: "0", s: sort === "seeders" ? "seeders" : "id", o: "desc" });
      if (term) params.set("q", term);
      const res = await httpRequest<string>(`${this.base}/?${params.toString()}`, {
        expect: "text",
        timeoutMs: 25_000,
        signal: request.signal,
      });
      return parseNyaaSearch(res.data, this.base, this.config);
    };
    const results = await fetchPage(query, this.sort);
    if (results.length > 0) return results;
    // "Frieren 29" can miss releases numbered as "2nd Season - 01". Fall back
    // to the newest releases for the title and let the matcher decide.
    const titleOnly = buildQuery({ ...request, episode: undefined, absoluteEpisode: undefined, packType: undefined });
    if (titleOnly && titleOnly !== query) return fetchPage(titleOnly, "date");
    return results;
  }

  async resolveByTitle(title: string): Promise<IndexerResult | null> {
    const results = await this.search({ query: title, limit: 75 });
    return bestTitleMatch(results, title);
  }

  async rss(_categories?: number[], signal?: AbortSignal): Promise<IndexerResult[]> {
    const url = `${this.base}/?page=rss&c=${this.category}&f=0`;
    const res = await httpRequest<string>(url, { expect: "text", timeoutMs: 25_000, signal });
    return parseNyaaRss(res.data, this.base, this.config);
  }

  /**
   * Downloads a Nyaa .torrent. RSS items only expose the download link (no
   * magnet), so fetching the metainfo lets the grab carry an exact info hash
   * instead of relying on qBittorrent title matching.
   */
  async fetchTorrent(url: string): Promise<Uint8Array> {
    const res = await httpRequest<ArrayBuffer>(url, { expect: "buffer", timeoutMs: 30_000 });
    return new Uint8Array(res.data);
  }
}

/** Appends the episode number for anime-style searches (absolute numbering). */
export function buildQuery(request: IndexerSearchRequest): string {
  // Fan releases use the short title ("Sousou no Frieren - 38"), not the
  // localized subtitle ("Frieren: Beyond Journey's End"). Search engines here
  // treat extra words as AND constraints, so narrow to the primary title.
  let base = (request.query ?? "").trim();
  const primary = base.split(/[:–—]/)[0]?.trim();
  if (primary && primary.length >= 3) base = primary;
  base = base.replace(/['’]/g, "").replace(/\s{2,}/g, " ").trim();
  if (!base) return "";
  if (request.mediaType === "series" && request.season !== undefined && request.episode !== undefined) {
    return `${base} S${String(request.season).padStart(2, "0")}E${String(request.episode).padStart(2, "0")}`;
  }
  if (request.mediaType === "series" && request.season !== undefined) {
    return `${base} S${String(request.season).padStart(2, "0")}`;
  }
  if (request.mediaType === "series" && request.packType === "series") {
    return `${base} Complete`;
  }
  // Anime complete-series packs are almost always titled "Batch".
  if (request.mediaType === "anime" && request.packType === "series") {
    return `${base} Batch`;
  }
  const episode = request.absoluteEpisode ?? (request.season !== undefined && request.season <= 1 ? request.episode : undefined);
  if (episode === undefined) return base;
  return `${base} ${String(episode).padStart(2, "0")}`;
}

function countItems(xml: string): number {
  return (xml.match(/<item>/g) ?? []).length;
}

function mapCategory(categoryId: string | undefined): number {
  // Nyaa 1_x = anime, 4_x = live action. Map onto the newznab-ish ids the
  // rest of the app understands.
  if (!categoryId) return 5070;
  if (categoryId.startsWith("1_")) return 5070;
  if (categoryId.startsWith("4_")) return 2000;
  return 5070;
}

function result(
  config: IndexerConfig,
  fields: {
    title: string;
    guid: string;
    infoUrl: string;
    downloadUrl?: string;
    magnet?: string;
    size: number;
    publishDate: number;
    categoryId?: string;
    seeders?: number;
    leechers?: number;
    grabs?: number;
  },
): IndexerResult {
  return {
    title: fields.title,
    guid: fields.guid,
    infoUrl: fields.infoUrl,
    downloadUrl: fields.downloadUrl,
    magnetUrl: fields.magnet,
    infoHash: magnetInfoHash(fields.magnet),
    size: fields.size,
    publishDate: fields.publishDate,
    categories: [mapCategory(fields.categoryId)],
    indexerId: config.id,
    indexerName: config.name,
    indexerPriority: config.priority,
    seeders: fields.seeders,
    leechers: fields.leechers,
    grabs: fields.grabs,
    freeleech: false,
    flags: [],
    attributes: {
      ...(fields.seeders !== undefined ? { seeders: String(fields.seeders) } : {}),
      ...(fields.leechers !== undefined ? { peers: String(fields.leechers) } : {}),
      ...(fields.grabs !== undefined ? { grabs: String(fields.grabs) } : {}),
    },
  };
}

/** Parses Nyaa's HTML search results. Exported for fixture tests. */
export function parseNyaaSearch(html: string, base: string, config: IndexerConfig): IndexerResult[] {
  const rows = [...html.matchAll(/<tr[^>]*>([\s\S]*?)<\/tr>/gi)].map((m) => m[1]!);
  const results: IndexerResult[] = [];
  for (const row of rows) {
    if (/<th[^>]*>/i.test(row)) continue;
    // Skip the "#comments" anchor; the title anchor has no fragment.
    const view = /<a href="\/view\/(\d+)"([^>]*)>([\s\S]*?)<\/a>/i.exec(row);
    if (!view || /class="comments"/i.test(view[2] ?? "")) continue;
    const id = view[1]!;
    const title = decodeTitle(/title="([^"]*)"/i.exec(view[2] ?? "")?.[1]) ?? stripTags(view[3] ?? "");
    if (!title) continue;
    const category = /<a href="\/\?c=([\d_]+)"/i.exec(row)?.[1];
    const torrent = /href="(\/download\/\d+\.torrent)"/i.exec(row)?.[1];
    const magnet = /href="(magnet:\?[^"]+)"/i.exec(row)?.[1];
    const sizeText = /<td class="text-center">([\d.,]+\s*[KMGT]i?B)<\/td>/i.exec(row)?.[1];
    const timestamp = /data-timestamp="(\d+)"/i.exec(row)?.[1];
    const numerics = [...row.matchAll(/<td class="text-center">\s*([\d,]+)\s*<\/td>/gi)].map((m) => Number(m[1]!.replace(/,/g, "")));
    const [seeders, leechers, grabs] = numerics.slice(-3);
    results.push(
      result(config, {
        title,
        guid: `${base}/view/${id}`,
        infoUrl: `${base}/view/${id}`,
        downloadUrl: torrent ? absoluteUrl(base, decodeMagnet(torrent)) : undefined,
        magnet: magnet ? decodeMagnet(magnet) : undefined,
        size: parseSizeToBytes(sizeText),
        publishDate: timestamp ? Number(timestamp) * 1000 : Date.now(),
        categoryId: category,
        seeders,
        leechers,
        grabs,
      }),
    );
  }
  return results;
}

function decodeTitle(attribute: string | undefined): string | undefined {
  if (!attribute) return undefined;
  const decoded = decodeEntities(attribute).replace(/\s+/g, " ").trim();
  return decoded || undefined;
}

/** Parses Nyaa's RSS feed. Exported for fixture tests. */
export function parseNyaaRss(xml: string, base: string, config: IndexerConfig): IndexerResult[] {
  const items = [...xml.matchAll(/<item>([\s\S]*?)<\/item>/gi)].map((m) => m[1]!);
  return items.map((item) => {
    const title = xmlText(item, "title");
    const link = xmlText(item, "link");
    const guid = xmlText(item, "guid") || link;
    const sizeText = xmlText(item, "nyaa:size") || xmlText(item, "size");
    const seeders = Number(xmlText(item, "nyaa:seeders")) || undefined;
    const leechers = Number(xmlText(item, "nyaa:leechers")) || undefined;
    const grabs = Number(xmlText(item, "nyaa:downloads")) || undefined;
    const categoryText = xmlText(item, "nyaa:category");
    const pub = xmlText(item, "pubDate");
    const published = pub ? new Date(pub).getTime() : Date.now();
    const categoryId = categoryText.toLowerCase().startsWith("anime")
      ? "1_2"
      : categoryText.toLowerCase().startsWith("live action")
        ? "4_0"
        : undefined;
    const magnet = /<nyaa:magnet>([\s\S]*?)<\/nyaa:magnet>/i.exec(item)?.[1];
    return result(config, {
      title,
      guid: guid || `${base}/view/unknown`,
      infoUrl: guid || link,
      downloadUrl: link || undefined,
      magnet: magnet ? decodeMagnet(magnet.trim()) : undefined,
      size: parseSizeToBytes(sizeText),
      publishDate: Number.isFinite(published) ? published : Date.now(),
      categoryId,
      seeders,
      leechers,
      grabs,
    });
  }).filter((r) => r.title);
}

