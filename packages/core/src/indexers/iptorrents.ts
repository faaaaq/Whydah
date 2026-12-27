import { httpRequest } from "../lib/http.js";
import { WhydahError } from "../lib/errors.js";
import {
  absoluteUrl,
  decodeMagnet,
  magnetInfoHash,
  parseSizeToBytes,
  stripTags,
  xmlText,
  decodeEntities,
} from "../lib/html.js";
import { bestTitleMatch } from "./release.js";
import type { IndexerAdapter, IndexerCaps, IndexerConfig, IndexerResult, IndexerSearchRequest, IndexerSecrets } from "./types.js";

/**
 * IPTorrents adapter — native, no Jackett/Prowlarr.
 *
 * IPT has no API: searches are HTML pages behind a session cookie, and
 * downloads require that same session. The adapter:
 *  - logs in with the user's credentials (or accepts a pasted cookie / RSS URL),
 *  - parses the torrent table into the canonical result model,
 *  - can fetch .torrent bytes with the session so qBittorrent gets a file it
 *    can actually add (private trackers reject anonymous download URLs),
 *  - polls the personal RSS feed for announcements when configured.
 */
export interface IptorrentsSettings {
  baseUrl?: string;
  username?: string;
  /** Optional: use a stored cookie instead of logging in. */
  useCookies?: boolean;
  /** Optional personal RSS feed (profile → RSS), used for announcements. */
  rssUrl?: string;
}

const DEFAULT_BASE = "https://iptorrents.com";
// Cloudflare treats obvious script user agents more harshly; look like a browser.
const BROWSER_UA =
  "Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36";

export class IptorrentsAdapter implements IndexerAdapter {
  private readonly base: string;
  private cookies?: string;
  private readonly settings: IptorrentsSettings;
  private readonly secrets: IndexerSecrets;

  constructor(private readonly config: IndexerConfig) {
    this.settings = (config.settings ?? {}) as IptorrentsSettings;
    this.secrets = config.secretSettings ?? {};
    this.base = (this.settings.baseUrl || DEFAULT_BASE).replace(/\/$/, "");
    this.cookies = this.secrets.cookies || undefined;
  }

  async caps(): Promise<IndexerCaps> {
    return {
      search: true,
      tvSearch: true,
      movieSearch: true,
      musicSearch: false,
      bookSearch: false,
      tvRss: true,
      movieRss: true,
      categories: [2000, 5000],
      limits: { default: 50, max: 50 },
    };
  }

  async test(): Promise<{ ok: boolean; caps?: IndexerCaps; error?: string }> {
    try {
      const html = await this.searchPage("test");
      const rows = parseIptorrentsTable(html, this.base, this.config);
      if (rows.length === 0 && !/do-login\.php/.test(html) && looksLoggedIn(html)) {
        // Logged in but no matches for "test" — still a healthy session.
        return { ok: true, caps: await this.caps() };
      }
      if (rows.length === 0) {
        return { ok: false, error: "Not logged in (IPTorrents returned the sign-in page). Add credentials." };
      }
      return { ok: true, caps: await this.caps() };
    } catch (err) {
      return { ok: false, error: (err as Error).message };
    }
  }

  async search(request: IndexerSearchRequest): Promise<IndexerResult[]> {
    // IPT's search tokenizer breaks on "&" and apostrophes: "Georgie & Mandy's
    // First Marriage" returns zero rows while "Georgie and Mandys First
    // Marriage" finds the releases. Normalize the term, not the matching title.
    let query = cleanSearchTerm(request.query ?? "");
    if (request.mediaType === "series" && request.season !== undefined && request.episode !== undefined) {
      query += ` S${String(request.season).padStart(2, "0")}E${String(request.episode).padStart(2, "0")}`;
    } else if (request.mediaType === "series" && request.season !== undefined) {
      // Season-pack search: "Show S02" rather than an episode term.
      query += ` S${String(request.season).padStart(2, "0")}`;
    } else if (request.packType === "series" && request.mediaType === "series") {
      // Whole-series search: complete packs are titled "… Complete".
      query += " Complete";
    } else if (request.absoluteEpisode !== undefined) {
      query += ` ${String(request.absoluteEpisode).padStart(2, "0")}`;
    }
    const html = await this.searchPage(query.trim());
    const results = parseIptorrentsTable(html, this.base, this.config);
    return results.slice(0, request.limit ?? 50);
  }

  async resolveByTitle(title: string): Promise<IndexerResult | null> {
    // Private trackers match queries token-wise; the full release name works.
    const results = await this.search({ query: title, limit: 20 });
    return bestTitleMatch(results, title);
  }

  async rss(_categories?: number[], signal?: AbortSignal): Promise<IndexerResult[]> {
    const url = this.secrets.rssUrl || this.settings.rssUrl;
    if (!url) return [];
    const res = await httpRequest<string>(url, {
      expect: "text",
      timeoutMs: 25_000,
      headers: this.cookieHeaders(),
      signal,
    });
    return parseIptorrentsRss(res.data, this.base, this.config);
  }

  /** Downloads a .torrent using the logged-in session. */
  async fetchTorrent(url: string): Promise<Uint8Array> {
    // Adapters are built per call, so a grab may not have run a search first:
    // establish/validate the session before requesting the private .torrent.
    await this.ensureLogin();
    const res = await httpRequest<ArrayBuffer>(url, {
      expect: "buffer",
      timeoutMs: 30_000,
      headers: this.cookieHeaders(),
    });
    return new Uint8Array(res.data);
  }

  private cookieHeaders(): Record<string, string> {
    return {
      "user-agent": BROWSER_UA,
      accept: "text/html,application/xhtml+xml,application/xml;q=0.9,*/*;q=0.8",
      "accept-language": "en-US,en;q=0.9",
      ...(this.cookies ? { cookie: this.cookies } : {}),
    };
  }

  /** Ensures a session, then fetches the search page. */
  private async searchPage(query: string): Promise<string> {
    await this.ensureLogin();
    const params = new URLSearchParams({ q: query });
    const res = await httpRequest<string>(`${this.base}/t?${params.toString()}`, {
      expect: "text",
      timeoutMs: 25_000,
      headers: this.cookieHeaders(),
    });
    return res.data;
  }

  private async ensureLogin(): Promise<void> {
    if (this.cookies) {
      if (await this.sessionWorks()) return;
      throw new WhydahError(
        "ipt_cookie_invalid",
        "IPTorrents session cookie is invalid or expired. Log in to IPTorrents in your browser and paste a fresh Cookie header (pass=… and uid=…).",
        { status: 401, transient: false },
      );
    }
    const username = this.settings.username;
    const password = this.secrets.password;
    if (!username || !password) {
      throw new WhydahError(
        "ipt_not_configured",
        "IPTorrents now requires a Cloudflare Turnstile challenge for password login. Paste a browser session cookie instead (or configure a personal RSS URL).",
        { status: 400 },
      );
    }
    try {
      this.cookies = await iptLogin(this.base, username, password);
    } catch {
      throw new WhydahError(
        "ipt_login_failed",
        "IPTorrents password login was rejected. IPTorrents uses a Cloudflare Turnstile challenge that a background app cannot solve — paste a browser session cookie instead.",
        { status: 401, transient: false },
      );
    }
  }

  private async sessionWorks(): Promise<boolean> {
    try {
      const res = await httpRequest<string>(`${this.base}/t?q=`, {
        expect: "text",
        timeoutMs: 20_000,
        headers: this.cookieHeaders(),
        retries: 0,
      });
      return looksLoggedIn(res.data);
    } catch {
      return false;
    }
  }
}

/** Performs the login form POST and returns a Cookie header. */
export async function iptLogin(base: string, username: string, password: string): Promise<string> {
  const body = new URLSearchParams({ username, password, submit: "Log in", torrents: "1" });
  const res = await fetch(`${base}/do-login.php`, {
    method: "POST",
    headers: {
      "content-type": "application/x-www-form-urlencoded",
      "user-agent": "Mozilla/5.0 (X11; Linux x86_64) Whydah/0.1",
      referer: `${base}/login.php`,
    },
    body,
    redirect: "manual",
  });
  const setCookies = typeof res.headers.getSetCookie === "function" ? res.headers.getSetCookie() : [];
  const jar = setCookies.map((c) => c.split(";")[0]!.trim()).filter(Boolean);
  if (!jar.some((c) => /^pass=/.test(c))) {
    throw new WhydahError("ipt_login_failed", "IPTorrents password login was rejected (Cloudflare Turnstile may be required; use a pasted session cookie).", {
      status: 401,
      transient: false,
    });
  }
  return jar.join("; ");
}

/** Normalizes a library title into a term IPT's search tokenizer accepts. */
export function cleanSearchTerm(input: string): string {
  return input
    .replace(/['’`]/g, "")
    .replace(/&/g, " and ")
    .replace(/[^\p{L}\p{N}\s-]+/gu, " ")
    .replace(/\s+/g, " ")
    .trim();
}

/** True when the page is a torrent list rather than the sign-in form. */
export function looksLoggedIn(html: string): boolean {
  return (
    /\/t\/\d+/.test(html) ||
    /logout\.php/i.test(html) ||
    /class="tli/i.test(html) ||
    /<table[^>]*id=["']?torrents/i.test(html)
  );
}

/** Converts IPT's relative timestamps ("10.5 hours ago") to an epoch time. */
function relativeAgeMs(text: string): number | undefined {
  const match = /(\d+(?:\.\d+)?)\s*(min(?:ute)?|hour|day|week|month|year)s?\s+ago/i.exec(text);
  if (!match) return /yesterday/i.test(text) ? Date.now() - 86_400_000 : undefined;
  const value = Number(match[1]);
  const unit = match[2]!.toLowerCase();
  const ms =
    unit.startsWith("min") ? 60_000 : unit.startsWith("hour") ? 3_600_000 : unit.startsWith("day") ? 86_400_000
      : unit.startsWith("week") ? 7 * 86_400_000 : unit.startsWith("month") ? 30 * 86_400_000 : 365 * 86_400_000;
  return Date.now() - value * ms;
}

function classify(categoryText: string | undefined): number {
  const c = (categoryText ?? "").toLowerCase();
  if (c.includes("anime")) return 5070;
  if (c.includes("movie")) return 2000;
  if (c.includes("tv") || c.includes("series")) return 5000;
  return 0;
}

/** Parses IPTorrents' torrent table. Exported for fixture tests. */
export function parseIptorrentsTable(html: string, base: string, config: IndexerConfig): IndexerResult[] {
  // The search page also renders a "Top Torrents" sidebar table. Restrict
  // parsing to the results table so unrelated staff picks don't leak in.
  const tableStart = html.search(/<table[^>]*id=["']?torrents/i);
  const scope = tableStart >= 0 ? html.slice(tableStart) : html;
  // Keep the opening tag: row classes carry flags such as "freeleech".
  const rows = [...scope.matchAll(/<tr[^>]*>[\s\S]*?<\/tr>/gi)].map((m) => m[0]);
  const results: IndexerResult[] = [];
  for (const row of rows) {
    // Current markup links the title as `<a href="/t/7906188">Title</a>` while
    // older pages use `/t/1234567/Show.Name.S01E01...`. Both are accepted; the
    // bookmark/comment links carry a query string and are ignored.
    let link: { id: string; title: string; href: string } | undefined;
    for (const anchor of row.matchAll(/<a\b[^>]*href="([^"]+)"[^>]*>([\s\S]*?)<\/a>/gi)) {
      const href = decodeEntities(anchor[1] ?? "");
      const match = /\/t\/(\d+)(?:\/[^?#]*)?$/.exec(href);
      if (!match || href.includes("?")) continue;
      const text = decodeEntities(stripTags(anchor[2] ?? "")).trim();
      const titleAttr = /title="([^"]+)"/i.exec(anchor[0])?.[1];
      const title = text || (titleAttr ? decodeEntities(titleAttr).trim() : "");
      if (!title || /^\[?download/i.test(title)) continue;
      if (!link || title.length > link.title.length) link = { id: match[1]!, title, href };
    }
    if (!link) continue;
    const id = link.id;
    const title = link.title;
    const magnet = /href="(magnet:\?[^"]+)"/i.exec(row)?.[1];
    const sizeText =
      /<td[^>]*class="[^"]*\btsi\b[^"]*"[^>]*>([\s\S]*?)<\/td>/i.exec(row)?.[1] ??
      /([\d.,]+\s*[KMGT]i?B)/i.exec(row)?.[1];
    const dateText =
      /<td[^>]*class="[^"]*\bttr\b[^"]*"[^>]*>([\s\S]*?)<\/td>/i.exec(row)?.[1] ??
      /(\d{4}-\d{2}-\d{2}[ T]\d{2}:\d{2}(?::\d{2})?)/.exec(row)?.[1];
    const parsedDate = dateText ? new Date(stripTags(dateText)).getTime() : NaN;
    // New pages show relative times ("10.5 hours ago") instead of timestamps.
    const relative = relativeAgeMs(stripTags(row));
    const seeders =
      Number(/<td[^>]*class="[^"]*\btsn\b[^"]*"[^>]*>\s*([\d,]+)\s*<\/td>/i.exec(row)?.[1]?.replace(/,/g, "")) ||
      undefined;
    const leechers =
      Number(/<td[^>]*class="[^"]*\btle\b[^"]*"[^>]*>\s*([\d,]+)\s*<\/td>/i.exec(row)?.[1]?.replace(/,/g, "")) ||
      undefined;
    // IPT omits </td>; parse cells up to the next cell/row boundary.
    const numerics = [...row.matchAll(/<td[^>]*>([\s\S]*?)(?=<td\b|<\/tr>|<\/td>|$)/gi)]
      .map((m) => stripTags(m[1]!).trim())
      .filter((text) => /^[\d,]+$/.test(text))
      .map((text) => Number(text.replace(/,/g, "")));
    const fallbackSeeders = seeders ?? numerics.at(-2);
    const fallbackLeechers = leechers ?? numerics.at(-1);
    const category = classify(
      /<img[^>]*alt="([^"]+)"/i.exec(row)?.[1] ?? /<a href="\/t\?([^"]*)"[^>]*>/i.exec(row)?.[1],
    );
    const freeleech = /freeleech/i.test(row);
    const download =
      /href="([^"]*download\.php\/[^"]+\.torrent[^"]*)"/i.exec(row)?.[1] ??
      /href="([^"]*(?:download[^"]*\.torrent|download\.php\?torrent=\d+)[^"]*)"/i.exec(row)?.[1] ??
      `/download.php?torrent=${id}`;
    results.push({
      title,
      guid: `${base}/t/${id}`,
      infoUrl: absoluteUrl(base, /^https?:/i.test(link.href) ? link.href : `/t/${id}`),
      downloadUrl: absoluteUrl(base, decodeMagnet(decodeEntities(download))),
      magnetUrl: magnet ? decodeMagnet(magnet) : undefined,
      infoHash: magnetInfoHash(magnet ? decodeMagnet(magnet) : undefined),
      size: parseSizeToBytes(sizeText),
      publishDate: Number.isFinite(parsedDate) ? parsedDate : relative ?? Date.now(),
      categories: category ? [category] : [],
      indexerId: config.id,
      indexerName: config.name,
      indexerPriority: config.priority,
      seeders: fallbackSeeders,
      leechers: fallbackLeechers,
      freeleech,
      flags: freeleech ? ["freeleech"] : [],
      attributes: {
        ...(fallbackSeeders !== undefined ? { seeders: String(fallbackSeeders) } : {}),
        ...(fallbackLeechers !== undefined ? { peers: String(fallbackLeechers) } : {}),
      },
    });
  }
  return results;
}

/** Parses IPTorrents' personal RSS feed. */
export function parseIptorrentsRss(xml: string, base: string, config: IndexerConfig): IndexerResult[] {
  const items = [...xml.matchAll(/<item>([\s\S]*?)<\/item>/gi)].map((m) => m[1]!);
  return items
    .map((item) => {
      const title = xmlText(item, "title");
      const link = xmlText(item, "link");
      const guid = xmlText(item, "guid") || link;
      // Parse the enclosure tag's attributes independently: their order is not
      // guaranteed and an optional-regex approach silently drops `length`.
      const enclosureTag = /<enclosure[^>]*>/i.exec(item)?.[0] ?? "";
      const enclosureUrl = /url="([^"]+)"/i.exec(enclosureTag)?.[1];
      const enclosureLength = /length="(\d+)"/i.exec(enclosureTag)?.[1];
      const size = Number(enclosureLength) || parseSizeToBytes(xmlText(item, "size"));
      const pub = xmlText(item, "pubDate");
      const published = pub ? new Date(pub).getTime() : Date.now();
      const category = xmlText(item, "category");
      return {
        title,
        guid,
        infoUrl: guid,
        downloadUrl: enclosureUrl ? decodeEntities(enclosureUrl) : link || undefined,
        size,
        publishDate: Number.isFinite(published) ? published : Date.now(),
        categories: classify(category) ? [classify(category)] : [],
        indexerId: config.id,
        indexerName: config.name,
        indexerPriority: config.priority,
        freeleech: /freeleech/i.test(item),
        flags: /freeleech/i.test(item) ? ["freeleech"] : [],
        attributes: {},
      } satisfies IndexerResult;
    })
    .filter((r) => r.title);
}
