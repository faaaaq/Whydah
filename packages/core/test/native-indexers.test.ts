import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { parseNyaaRss, parseNyaaSearch, buildQuery } from "../src/indexers/nyaa.js";
import { parseIptorrentsTable, parseIptorrentsRss, looksLoggedIn, cleanSearchTerm } from "../src/indexers/iptorrents.js";
import { createIndexerAdapter } from "../src/indexers/factory.js";
import type { IndexerConfig } from "../src/indexers/types.js";

const fixture = (name: string) => readFileSync(new URL(`./fixtures/${name}`, import.meta.url), "utf8");

const nyaaConfig: IndexerConfig = {
  id: "nyaa",
  name: "Nyaa",
  kind: "nyaa",
  baseUrl: "https://nyaa.si",
  priority: 10,
  enabled: true,
  enableMovies: true,
  enableTv: true,
  enableAnime: true,
};

describe("Nyaa adapter", () => {
  it("parses search rows (title, size, seeders, magnet)", () => {
    const results = parseNyaaSearch(fixture("nyaa-search.html"), "https://nyaa.si", nyaaConfig);
    expect(results.length).toBe(2);
    const first = results[0]!;
    expect(first.title).toMatch(/Sousou no Frieren/);
    expect(first.size).toBeGreaterThan(0);
    expect(first.seeders).toBeGreaterThan(0);
    expect(first.infoHash).toMatch(/^[a-f0-9]{40}$/);
    expect(first.downloadUrl).toMatch(/^https:\/\/nyaa\.si\/download\/\d+\.torrent$/);
    expect(first.categories).toContain(5070);
    expect(first.indexerName).toBe("Nyaa");
  });

  it("parses the RSS feed", () => {
    const results = parseNyaaRss(fixture("nyaa.rss"), "https://nyaa.si", nyaaConfig);
    expect(results.length).toBe(2);
    expect(results[0]!.size).toBeGreaterThan(0);
    expect(results[0]!.categories).toContain(5070);
  });

  it("appends absolute episode numbers to anime searches", () => {
    expect(buildQuery({ query: "Frieren", season: 1, episode: 9 })).toBe("Frieren 09");
    expect(buildQuery({ query: "Frieren", absoluteEpisode: 28 })).toBe("Frieren 28");
    expect(buildQuery({ query: "Frieren" })).toBe("Frieren");
    expect(buildQuery({ query: "Frieren: Beyond Journey's End", absoluteEpisode: 38 })).toBe("Frieren 38");
    // Short colon titles keep their full form ("Re" alone is too broad).
    expect(buildQuery({ query: "Re:Zero", season: 1, episode: 5 })).toBe("Re:Zero 05");
    expect(buildQuery({ query: "The Simpsons", mediaType: "series", season: 38, episode: 10 })).toBe("The Simpsons S38E10");
    // Season-pack scope searches the season without an episode number.
    expect(buildQuery({ query: "The Simpsons", mediaType: "series", season: 38 })).toBe("The Simpsons S38");
    // Whole-series scope biases the tracker search toward complete packs.
    expect(buildQuery({ query: "The Simpsons", mediaType: "series", packType: "series" })).toBe("The Simpsons Complete");
    expect(buildQuery({ query: "Frieren", mediaType: "anime", packType: "series" })).toBe("Frieren Batch");
  });

  it("builds a Nyaa adapter with settings", () => {
    const adapter = createIndexerAdapter({ ...nyaaConfig, settings: { category: "1_1" } });
    expect(adapter.constructor.name).toBe("NyaaAdapter");
  });
});

/**
 * IPTorrents markup is not reachable without an account; the fixture mirrors
 * the column layout (title link, size, date, snatched, seeders, leechers) so
 * the parser is covered even though the live site can only be verified with
 * the user's credentials.
 */
const IPT_HTML = `<html><body><table id="torrents"><tbody>
<tr class="alt1">
  <td class="tli"><a href="/t/1234567/Show.Name.S02E03.1080p.WEB-DL" title="Show.Name.S02E03.1080p.WEB-DL.DDP5.1.H.264-GRP">Show.Name.S02E03.1080p.WEB-DL.DDP5.1.H.264-GRP</a></td>
  <td class="tsi">1.6 GB</td>
  <td class="ttr">2026-11-28 10:15:00</td>
  <td class="tsn">214</td>
  <td class="tle">12</td>
  <td>5</td>
</tr>
<tr class="freeleech">
  <td class="tli"><a href="/t/7654321/Movie.2024.2160p.WEB-DL" title="Movie.2024.2160p.WEB-DL.DV.HDR.HEVC-GRP">Movie.2024.2160p.WEB-DL.DV.HDR.HEVC-GRP</a></td>
  <td class="tsi">8.2 GB</td>
  <td class="ttr">2026-11-30 08:00:00</td>
  <td class="tsn">42</td>
  <td class="tle">1</td>
</tr>
</tbody></table></body></html>`;

const iptConfig: IndexerConfig = {
  id: "ipt",
  name: "IPTorrents",
  kind: "iptorrents",
  baseUrl: "https://iptorrents.com",
  priority: 20,
  enabled: true,
  enableMovies: true,
  enableTv: true,
  enableAnime: true,
};

/** Current IPTorrents markup (2026-12): `/t/<id>` titles, relative dates. */
const IPT_HTML_V2 = `<html><body>
<table id="topTables"><tbody>
<tr><td><a href="/t/9999999">Unrelated Staff Pick S01E01</a></td><td>9 GB</td></tr>
</tbody></table>
<div id="torrents"></div>
<form><table id="torrents" class="t1"><thead><tr><th class="ac">Type<th class="al">Name</thead><tbody>
<tr>
<td class="i p73"><a href="?22"><img src="/img/cats/tvwebdl.png" alt="TV/Web-DL"></a>
<td class="al">
<a class="b hv" href="/t/7906188">The Simpsons S38E10 1080p x265-ELiTE</a> <span class="tag">New</span>
<div class="sub">8.0 1989 Animation Comedy 1080p | 10.5 hours ago by Lama</div>
<td><a href="/t/7906188?bookmark"><i class="fa fa-star"></i></a>
<td><a href="/download.php/7906188/The Simpsons S38E10 1080p x265-ELiTE.torrent"><i class="fa fa-download"></i></a>
<td><a href="/t/7906188?page=0#startcomments">0</a>
<td>398 MB<td>55<td>37<td>0</tr>
</tbody></table></form>
</body></html>`;

describe("IPTorrents adapter", () => {
  it("parses the torrent table", () => {
    const results = parseIptorrentsTable(IPT_HTML, "https://iptorrents.com", iptConfig);
    expect(results.length).toBe(2);
    const first = results[0]!;
    expect(first.title).toMatch(/Show\.Name\.S02E03/);
    expect(first.size).toBeGreaterThan(1_500_000_000);
    expect(first.seeders).toBe(214);
    expect(first.leechers).toBe(12);
    expect(first.downloadUrl).toContain("download.php?torrent=1234567");
    expect(first.publishDate).toBe(new Date("2026-11-28 10:15:00").getTime());
    expect(first.freeleech).toBe(false);
    expect(results[1]!.freeleech).toBe(true);
    expect(results[1]!.size).toBeGreaterThan(8_000_000_000);
  });

  it("parses the current table markup and skips top-torrent tables", () => {
    const results = parseIptorrentsTable(IPT_HTML_V2, "https://iptorrents.com", iptConfig);
    expect(results).toHaveLength(1);
    const hit = results[0]!;
    expect(hit.title).toBe("The Simpsons S38E10 1080p x265-ELiTE");
    expect(hit.infoUrl).toBe("https://iptorrents.com/t/7906188");
    expect(hit.size).toBe(398 * 1024 * 1024);
    expect(hit.seeders).toBe(37);
    expect(hit.leechers).toBe(0);
    expect(hit.categories).toEqual([5000]);
    expect(hit.downloadUrl).toContain("/download.php/7906188/");
    expect(hit.publishDate).toBeGreaterThan(Date.now() - 11 * 3_600_000);
    expect(hit.publishDate).toBeLessThan(Date.now() - 10 * 3_600_000);
  });

  it("normalizes titles for IPT search (ampersands and apostrophes)", () => {
    expect(cleanSearchTerm("Georgie & Mandy's First Marriage")).toBe("Georgie and Mandys First Marriage");
    expect(cleanSearchTerm("Bob’s Burgers")).toBe("Bobs Burgers");
    expect(cleanSearchTerm("  Law & Order: SVU ")).toBe("Law and Order SVU");
  });

  it("detects logged-in vs sign-in pages", () => {
    expect(looksLoggedIn(IPT_HTML)).toBe(true);
    expect(looksLoggedIn(`<form action="do-login.php"><input name="username"></form>`)).toBe(false);
  });

  it("parses the personal RSS feed", () => {
    const rss = `<?xml version="1.0"?><rss><channel><item><title>Show.S01E01.1080p</title><link>https://iptorrents.com/download.php?torrent=42</link><guid>https://iptorrents.com/t/42</guid><pubDate>Thu, 28 Nov 2026 10:00:00 GMT</pubDate><enclosure url="https://iptorrents.com/download.php?torrent=42" length="1500000000" type="application/x-bittorrent"/><category>TV</category></item></channel></rss>`;
    const results = parseIptorrentsRss(rss, "https://iptorrents.com", iptConfig);
    expect(results).toHaveLength(1);
    expect(results[0]!.size).toBe(1_500_000_000);
    expect(results[0]!.categories).toEqual([5000]);
    expect(results[0]!.downloadUrl).toContain("torrent=42");
  });

  it("requires a cookie or credentials for live searches", async () => {
    const adapter = createIndexerAdapter(iptConfig);
    await expect(adapter.search({ query: "anything" })).rejects.toThrow(/Cloudflare Turnstile/);
  });
});
