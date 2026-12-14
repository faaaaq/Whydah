/** Public-tracker hosts seen in the wild. Suffix matching covers subdomains. */
const PUBLIC_TRACKER_HOSTS = [
  "nyaa.tracker.wf",
  "tracker.opentrackr.org",
  "tracker.opentrackr.com",
  "open.demonii.com",
  "tracker.openbittorrent.com",
  "tracker.publicbt.com",
  "exodus.desync.com",
  "tracker.torrent.eu.org",
  "tracker.internetwarriors.net",
  "tracker.leechers-paradise.org",
  "9.rarbg.to",
  "p4p.arenabg.com",
  "tracker.coppersurfer.tk",
  "tracker.zer0day.to",
  "tracker.bt4g.com",
  "open.stealth.si",
  "tracker.dler.org",
  "tracker.tiny-vps.com",
  "tracker.qu.ax",
  "tracker.files.fm",
  "tracker.army",
  "explodie.org",
  "tracker.lelux.fi",
  "tracker.gtorrent.org",
  "tracker.holotorrent.net",
  "tracker.bittor.pw",
  "tracker6.open-internet.nl",
  "tracker2.itzmx.com",
  "t1.leech.ie",
  "tracker.torrenty.org",
  "tr.bangumi.moe",
  "open.acgnxtracker.com",
  "tracker.acgnxtracker.com",
  "tracker.kawaiiyuri.com",
  "tracker.squid.wtf",
  "tracker.ducks.party",
  "tracker.31337.ovh",
  "tracker.moecat.best",
  "tracker.moebox.moe",
  "tracker.myanimelist.net",
  "tracker.nekobt.to",
];

export function trackerHost(url: string | null | undefined): string | null {
  if (!url) return null;
  try {
    return new URL(url).hostname.toLowerCase().replace(/^www\./, "");
  } catch {
    return null;
  }
}

export function isPublicTrackerUrl(url: string | null | undefined): boolean {
  const host = trackerHost(url);
  if (!host) return false;
  if (PUBLIC_TRACKER_HOSTS.some((candidate) => host === candidate || host.endsWith(`.${candidate}`))) return true;
  // Some public trackers self-describe in the announce path
  // (e.g. tracker.nekobt.to/api/tracker/public/announce).
  try {
    const segments = new URL(url!).pathname.split("/").filter(Boolean);
    if (segments.some((segment) => segment.toLowerCase() === "public")) return true;
  } catch {
    return false;
  }
  return false;
}

/**
 * True when an announce URL carries a personal passkey. Private trackers put a
 * long hex token in the path (`/27e03ef4…/announce`) or a `passkey=` query,
 * even when the announce host itself is a generic CDN-style domain that also
 * appears in public tracker lists/text. This keeps such torrents private.
 */
export function hasPrivateTrackerToken(url: string | null | undefined): boolean {
  if (!url) return false;
  try {
    const parsed = new URL(url);
    if (parsed.searchParams.get("passkey") || parsed.searchParams.get("authkey")) return true;
  } catch {
    return false;
  }
  const path = url.split("?")[0]!.split("#")[0]!;
  return path.split("/").some((segment) => /^[a-f0-9]{32,64}$/i.test(segment));
}

export type TrackerPrivacy = "public" | "private" | "unknown";

/**
 * Classify a single announce URL. A missing/garbage URL is "unknown" — callers
 * must NOT treat unknown as public, because qBittorrent reports no working
 * tracker right after a restart or while re-announcing, and the "pause public
 * torrents" policy has no conditions. Unknown is effectively private for policy
 * purposes so a private tracker's seed obligation is never cut off.
 */
export function classifyTrackerPrivacy(url: string | null | undefined): TrackerPrivacy {
  if (!url || !trackerHost(url)) return "unknown";
  if (hasPrivateTrackerToken(url)) return "private";
  return isPublicTrackerUrl(url) ? "public" : "private";
}
