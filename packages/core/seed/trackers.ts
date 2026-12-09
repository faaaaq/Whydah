/** Tracker catalog seed data (definitions only; credentials are always user-supplied). */
export interface TrackerSeed {
  slug: string;
  name: string;
  type: "public" | "private";
  website: string | null;
  description: string;
  authKind: "api_key" | "cookie" | "irc" | "rss" | null;
  invitation: string | null;
  definition: { kind: "torznab" | "newznab" | "nyaa" | "iptorrents"; baseUrl: string };
}

export const TRACKER_CATALOG: TrackerSeed[] = [
  {
    slug: "nyaa",
    name: "Nyaa.si",
    type: "public",
    website: "https://nyaa.si",
    description:
      "Anime tracker with native support in Whydah: HTML search (seeders and sizes included) plus the RSS feed for announcements. No account required.",
    authKind: null,
    invitation: null,
    definition: { kind: "nyaa", baseUrl: "https://nyaa.si" },
  },
  {
    slug: "iptorrents",
    name: "IPTorrents",
    type: "private",
    website: "https://iptorrents.com",
    description:
      "Private general tracker with native support: Whydah signs in with your account, searches the torrent list, fetches .torrent files with your session, and can poll your personal RSS feed for announcements.",
    authKind: "cookie",
    invitation: "invitation only",
    definition: { kind: "iptorrents", baseUrl: "https://iptorrents.com" },
  },
  { slug: "yts", name: "YTS", type: "public", website: "https://yts.mx", description: "Public movie-only tracker with a Torznab feed.", authKind: "api_key", invitation: null, definition: { kind: "torznab", baseUrl: "https://yts.mx/api/v2/torznab" } },
  { slug: "thepiratebay", name: "The Pirate Bay", type: "public", website: "https://thepiratebay.org", description: "Long-running public index. Use a public Torznab proxy to expose it.", authKind: "api_key", invitation: null, definition: { kind: "torznab", baseUrl: "" } },
  { slug: "eztv", name: "EZTV", type: "public", website: "https://eztv.re", description: "TV-only public tracker; RSS/Torznab via a proxy.", authKind: "api_key", invitation: null, definition: { kind: "torznab", baseUrl: "" } },
  { slug: "nyaa", name: "Nyaa.si", type: "public", website: "https://nyaa.si", description: "Anime-focused public tracker (subs and dubs). Best exposed through a Torznab proxy.", authKind: "api_key", invitation: null, definition: { kind: "torznab", baseUrl: "" } },
  { slug: "animetosho", name: "AnimeTosho", type: "public", website: "https://animetosho.org", description: "Anime release aggregator with NZB and Torznab-style feeds.", authKind: "api_key", invitation: null, definition: { kind: "torznab", baseUrl: "https://animetosho.org/feed/torznab" } },
  { slug: "private-tracker", name: "Private tracker (generic Torznab)", type: "private", website: null, description: "Template for any private tracker exposing a Torznab/Newznab API. Enter your own API key and respect the tracker's ratio rules.", authKind: "api_key", invitation: "invitation only", definition: { kind: "torznab", baseUrl: "" } },
  { slug: "usenet-generic", name: "Usenet indexer (generic Newznab)", type: "private", website: null, description: "Template for Newznab-compatible Usenet indexers.", authKind: "api_key", invitation: null, definition: { kind: "newznab", baseUrl: "" } },
];
