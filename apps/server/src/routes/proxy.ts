import type { FastifyInstance, FastifyReply, FastifyRequest } from "fastify";
import { toParsedRelease } from "@whydah/core";
import { guard } from "../http.js";

/**
 * Torznab endpoint (the Prowlarr/Jackett role): lets any Torznab client —
 * including an existing Sonarr/Radarr — consume Whydah's configured indexers
 * through one URL. Authenticate with a Whydah API key (?apikey=).
 */

function xmlEscape(value: string): string {
  return value
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&quot;")
    .replace(/'/g, "&apos;");
}

function itemXml(item: {
  title: string;
  guid: string;
  link: string;
  size: number;
  pubDate?: number;
  seeders?: number;
  leechers?: number;
  grabs?: number;
  category?: number;
  magnet?: string;
  infoHash?: string;
}): string {
  const attrs: string[] = [];
  if (item.seeders !== undefined) attrs.push(`<torznab:attr name="seeders" value="${item.seeders}"/>`);
  if (item.leechers !== undefined) attrs.push(`<torznab:attr name="peers" value="${item.leechers}"/>`);
  if (item.grabs !== undefined) attrs.push(`<torznab:attr name="grabs" value="${item.grabs}"/>`);
  if (item.magnet) attrs.push(`<torznab:attr name="magneturl" value="${xmlEscape(item.magnet)}"/>`);
  if (item.infoHash) attrs.push(`<torznab:attr name="infohash" value="${item.infoHash}"/>`);
  if (item.category) attrs.push(`<torznab:attr name="category" value="${item.category}"/>`);
  return [
    "<item>",
    `<title>${xmlEscape(item.title)}</title>`,
    `<guid isPermaLink="false">${xmlEscape(item.guid)}</guid>`,
    `<link>${xmlEscape(item.link)}</link>`,
    `<pubDate>${new Date(item.pubDate ?? Date.now()).toUTCString()}</pubDate>`,
    `<enclosure url="${xmlEscape(item.link)}" length="${item.size}" type="application/x-bittorrent"/>`,
    ...attrs,
    "</item>",
  ].join("");
}

const CAPS = `<?xml version="1.0" encoding="UTF-8"?>
<caps>
  <server version="0.1" title="Whydah"/>
  <limits default="100" max="100"/>
  <searching>
    <search available="yes" supportedParams="q"/>
    <tv-search available="yes" supportedParams="q,season,ep"/>
    <movie-search available="yes" supportedParams="q,imdbid"/>
  </searching>
  <categories>
    <category id="2000" name="Movies"/>
    <category id="5000" name="TV"/>
    <category id="5070" name="TV/Anime"/>
  </categories>
</caps>`;

export async function proxyRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  const run = async (req: FastifyRequest, reply: FastifyReply, indexerId?: string) => {
    guard(req);
    const query = req.query as Record<string, string | undefined>;
    const t = query.t ?? "search";
    reply.type("application/xml; charset=utf-8");

    if (t === "caps") return CAPS;

    const kind: "movie" | "series" = t === "movie" || query.cat?.startsWith("2") ? "movie" : "series";
    const { results } = await c.indexers.search(kind, {
      query: query.q,
      season: query.season ? Number(query.season) : undefined,
      episode: query.ep ? Number(query.ep) : undefined,
      imdbId: query.imdbid,
      limit: Math.min(Number(query.limit ?? 100), 100),
    });
    const filtered = indexerId ? results.filter((r) => r.indexerId === indexerId) : results;
    const items = filtered
      .map((raw) => {
        const release = toParsedRelease(raw);
        return itemXml({
          title: raw.title,
          guid: raw.guid,
          link: raw.downloadUrl ?? raw.magnetUrl ?? raw.infoUrl ?? raw.guid,
          size: raw.size,
          pubDate: raw.publishDate,
          seeders: raw.seeders,
          leechers: raw.leechers,
          grabs: raw.grabs,
          category: release.categories?.[0],
          magnet: raw.magnetUrl,
          infoHash: raw.infoHash,
        });
      })
      .join("");
    return `<?xml version="1.0" encoding="UTF-8"?><rss version="2.0" xmlns:atom="http://www.w3.org/2005/Atom" xmlns:torznab="http://torznab.com/schemas/2015/feed"><channel><title>Whydah</title><description>Whydah unified indexers</description>${items}</channel></rss>`;
  };

  app.get("/proxy/torznab", (req, reply) => run(req, reply));
  app.get("/proxy/torznab/api", (req, reply) => run(req, reply));
  app.get("/proxy/torznab/:id", (req, reply) => run(req, reply, (req.params as { id: string }).id));
  app.get("/proxy/torznab/:id/api", (req, reply) => run(req, reply, (req.params as { id: string }).id));
}
