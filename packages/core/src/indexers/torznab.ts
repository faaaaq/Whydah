import { httpRequest } from "../lib/http.js";
import { WhydahError } from "../lib/errors.js";
import { toParsedRelease } from "./release.js";
import type { ParsedRelease } from "../release/types.js";
import type { IndexerAdapter, IndexerCaps, IndexerConfig, IndexerResult, IndexerSearchRequest } from "./types.js";

/**
 * Torznab / Newznab adapter (same protocol, different enclosure type).
 * Handles caps discovery, search parameters per capability, magnet/attr
 * extraction and category mapping. XML parsing is deliberately tolerant of
 * the many slightly-invalid feeds in the wild.
 */
export class TorznabAdapter implements IndexerAdapter {
  constructor(private readonly config: IndexerConfig) {}

  private url(params: Record<string, string | number | undefined>): string {
    const base = this.config.baseUrl.replace(/\/$/, "");
    const endpoint = base.endsWith("/api") ? base : `${base}/api`;
    const search = new URLSearchParams({ t: "caps", apikey: this.config.apiKey ?? "" });
    for (const [k, v] of Object.entries(params)) {
      if (v !== undefined && v !== "") search.set(k, String(v));
    }
    return `${endpoint}?${search.toString()}`;
  }

  async caps(): Promise<IndexerCaps> {
    const res = await httpRequest<string>(this.url({}), { expect: "text", timeoutMs: 20_000 });
    const xml = res.data;
    const categories = [...xml.matchAll(/<category\s+id="(\d+)"[^>]*>/g)].map((m) => Number(m[1]));
    const searching = /<searching>([\s\S]*?)<\/searching>/.exec(xml)?.[1] ?? "";
    return {
      search: /search available="yes"/.test(searching),
      tvSearch: /tv-search available="yes"/.test(searching),
      movieSearch: /movie-search available="yes"/.test(searching),
      musicSearch: /music-search available="yes"/.test(searching),
      bookSearch: /book-search available="yes"/.test(searching),
      tvRss: true,
      movieRss: true,
      categories: categories.length ? categories : [2000, 5000],
    };
  }

  async test(): Promise<{ ok: boolean; caps?: IndexerCaps; error?: string }> {
    try {
      const caps = await this.caps();
      return { ok: true, caps };
    } catch (err) {
      return { ok: false, error: (err as Error).message };
    }
  }

  async search(request: IndexerSearchRequest): Promise<IndexerResult[]> {
    const caps = await this.caps().catch(() => null);
    const params: Record<string, string | number | undefined> = {
      t: "search",
      q: request.query,
      limit: request.limit ?? 100,
      offset: request.offset ?? 0,
      cat: request.categories?.join(","),
    };
    if (request.season !== undefined && caps?.tvSearch) {
      params.t = "tvsearch";
      params.season = request.season;
      if (request.episode !== undefined) params.ep = request.episode;
      if (request.absoluteEpisode !== undefined) params.ep = request.absoluteEpisode;
      if (request.tvdbId) params.tvdbid = request.tvdbId;
      if (request.tmdbId) params.tmdbid = request.tmdbId;
      if (request.imdbId) params.imdbid = request.imdbId;
    } else if (caps?.movieSearch && (request.imdbId || request.tmdbId || request.query)) {
      params.t = "movie";
      if (request.imdbId) params.imdbid = request.imdbId;
      if (request.tmdbId) params.tmdbid = request.tmdbId;
    }
    const res = await httpRequest<string>(this.url(params), { expect: "text", timeoutMs: 30_000, signal: request.signal });
    return this.parseItems(res.data);
  }

  async rss(categories?: number[], signal?: AbortSignal): Promise<IndexerResult[]> {
    const res = await httpRequest<string>(this.url({ t: "search", cat: categories?.join(",") }), { expect: "text", timeoutMs: 30_000, signal });
    return this.parseItems(res.data);
  }

  parseItems(xml: string): IndexerResult[] {
    const items = [...xml.matchAll(/<item>([\s\S]*?)<\/item>/g)].map((m) => m[1]!);
    return items.map((item) => {
      const tag = (name: string) => decodeXml(new RegExp(`<${name}[^>]*>([\\s\\S]*?)</${name}>`).exec(item)?.[1]?.replace(/<!\[CDATA\[|\]\]>/g, "").trim() ?? "");
      const enclosure = /<enclosure[^>]*url="([^"]+)"[^>]*\/?>/.exec(item);
      const magnet = /<torznab:attr\s+name="magneturl"\s+value="([^"]+)"/.exec(item)?.[1];
      const infoHash = /<torznab:attr\s+name="infohash"\s+value="([^"]+)"/.exec(item)?.[1];
      const attrs = [...item.matchAll(/<torznab:attr\s+name="([^"]+)"\s+value="([^"]*)"/g)].reduce<Record<string, string>>((acc, m) => {
        acc[m[1]!] = m[2]!;
        return acc;
      }, {});
      const cats = [...item.matchAll(/<category>(\d+)<\/category>/g)].map((m) => Number(m[1]));
      const size = Number(tag("size") || attrs.size || 0);
      const pub = tag("pubDate");
      return {
        title: tag("title"),
        guid: tag("guid") || tag("link") || `${this.config.id}:${tag("title")}`,
        downloadUrl: enclosure?.[1] ? decodeXml(enclosure[1]) : undefined,
        infoUrl: tag("comments") || tag("link"),
        magnetUrl: magnet ? decodeXml(magnet) : undefined,
        infoHash: infoHash,
        size,
        publishDate: pub ? new Date(pub).getTime() : Date.now(),
        categories: cats,
        indexerId: this.config.id,
        indexerName: this.config.name,
        indexerPriority: this.config.priority,
        seeders: Number(attrs.seeders ?? attrs.seed ?? NaN) || undefined,
        leechers: Number(attrs.peers ?? NaN) || undefined,
        grabs: Number(attrs.grabs ?? NaN) || undefined,
        freeleech: attrs.freeleech === "1" || attrs.downloadvolumefactor === "0",
        flags: attrs.freeleech === "1" ? ["freeleech"] : [],
        attributes: attrs,
      };
    });
  }

  toRelease(result: IndexerResult, knownTitles?: string[]): ParsedRelease {
    return toParsedRelease(result, knownTitles);
  }

  /** Torznab/Newznab downloads are usually plain URLs; no session is needed. */
  async fetchTorrent(url: string): Promise<Uint8Array> {
    const res = await httpRequest<ArrayBuffer>(url, { expect: "buffer", timeoutMs: 30_000 });
    return new Uint8Array(res.data);
  }
}

function decodeXml(value: string): string {
  return value
    .replace(/&amp;/g, "&")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&quot;/g, '"')
    .replace(/&#39;/g, "'");
}

export function validateIndexerConfig(config: Partial<IndexerConfig>): void {
  if (!config.name) throw new WhydahError("invalid_indexer", "Indexer name is required", { status: 400 });
  // Native adapters have sensible defaults; API indexers need an explicit URL.
  if (config.kind === "nyaa" || config.kind === "iptorrents") return;
  if (!config.baseUrl || !/^https?:\/\//.test(config.baseUrl)) {
    throw new WhydahError("invalid_indexer", "Indexer base URL must be http(s)", { status: 400 });
  }
}
