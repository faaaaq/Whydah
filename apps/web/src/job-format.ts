import type { JobRow } from "./api.js";

interface JobCopy {
  label: string;
  description: string;
}

const JOBS: Record<string, JobCopy> = {
  "search.monitored": { label: "Search monitored library", description: "Checks monitored movies and shows for missing or upgradeable releases and grabs the best accepted result." },
  "search.item": { label: "Search for a title", description: "Runs an automatic search for one library item." },
  "download.import": { label: "Transcode and import download", description: "Unpacks, optionally transcodes to the item profile, then verifies, renames and links the download into the library." },
  "transcode.item": { label: "Transcode existing media", description: "Re-encodes an item's existing library files with its transcode profile; failures keep the original." },
  "library.sync": { label: "Import library folder", description: "Scans a root folder, matches folders to metadata and links files to episodes." },
  "scan.library": { label: "Scan library folder", description: "Walks a root folder and records new or changed media files." },
  "scan.reconcile": { label: "Reconcile library", description: "Checks known media paths on disk and reports files that moved or disappeared." },
  "media.analyze": { label: "Analyze media file", description: "Runs ffprobe to record resolution, HDR, codecs and audio tracks." },
  "media.clean_titles": { label: "Clean MKV titles", description: "Removes embedded MKV segment and track titles that override the real filename." },
  "metadata.backfill_details": { label: "Backfill title metadata", description: "Fetches genres, studios and ratings for existing library items." },
  "metadata.movie_release_dates": { label: "Backfill movie release dates", description: "Fetches theatrical, digital and physical release windows for movies." },
  "metadata.series_air_times": { label: "Backfill TV air times", description: "Fetches network broadcast times and timezones for series episodes." },
  "artwork.overlays": { label: "Apply poster overlays", description: "Renders resolution, HDR, audio and codec badges onto library posters." },
  "import_list.sync": { label: "Sync import list", description: "Adds new titles from a TMDB trending or popular list to the library." },
  "request_list.sync": { label: "Sync request lists", description: "Reads users' TMDB, Trakt and IMDb lists and creates requests for new titles." },
  "vpn.health": { label: "Check VPN health", description: "Verifies the tunnel is connected and network isolation is active." },
  "vpn.port_forward": { label: "Refresh forwarded port", description: "Requests or renews the VPN provider's inbound torrent port." },
  "seeding.check": { label: "Apply seeding rules", description: "Pauses, stops or removes torrents that meet a seeding policy." },
  "downloads.refresh": { label: "Refresh download status", description: "Reads the download clients and updates progress, speed and completion state." },
  "announcements.poll": { label: "Poll announcements", description: "Checks RSS feeds and announcement sources for new releases." },
  "watch.sync": { label: "Sync watch history", description: "Reads completed plays from Emby, Jellyfin and Plex for cleanup and request availability." },
  "watch.sessions": { label: "Sync playback sessions", description: "Polls Emby, Jellyfin and Plex for currently playing sessions and playback progress." },
  "watch.state_sync": { label: "Sync watched state", description: "Copies completed plays to other media servers for users with linked accounts." },
  "system.backup": { label: "Back up configuration", description: "Creates a consistent copy of the SQLite database and configuration." },
  "maintenance.cleanup": { label: "Run maintenance cleanup", description: "Prunes old jobs, cache entries, logs and staging files." },
  "storage.check": { label: "Check storage roots", description: "Verifies that every root folder is reachable and records offline/online transitions." },
  "import.manual": { label: "Import uploaded files", description: "Moves browser-uploaded files into the library through the normal import pipeline." },
  "music.scan": { label: "Scan music folders", description: "Walks the configured music roots, probes tags, hashes files and matches them against the saved catalog and complete tags." },
  "music.match": { label: "Match music files", description: "Runs Match All: saved catalog and tag matching, AcoustID fingerprinting when configured, then MusicBrainz discovery." },
  "music.finalize": { label: "Finalize music import", description: "Registers matched files in place, then moves and retags them into Artist/Album/NN Title with retained backups." },
  "music.discover": { label: "Discover music catalog entries", description: "Looks up unresolved files on MusicBrainz using exact artist and album evidence." },
  "music.edit": { label: "Organize music files", description: "Applies a reviewed move/retag plan one file at a time and keeps backups for rollback." },
  "music.acquire": { label: "Download music", description: "Searches the configured source (Tidal, then YouTube as fallback), downloads tracks and imports them into the music library." },
  "music.convert": { label: "Convert music quality", description: "Converts registered music files to a quality profile and publishes the result as a track variant." },
  "music.monitor": { label: "Check music monitors", description: "Re-resolves monitored playlists and artists and queues unseen tracks for download." },
  "music.wanted": { label: "Search wanted music", description: "Processes monitored albums with no files according to the wanted schedule." },
  "subtitle.download": { label: "Download subtitle", description: "Downloads one selected subtitle file for a media file." },
  "subtitle.inventory": { label: "Refresh subtitle inventory", description: "Rescans embedded and sidecar subtitle tracks." },
  "subtitle.wanted": { label: "Search wanted subtitles", description: "Searches providers for missing subtitles on opted-in items." },
  "subtitle.upgrades": { label: "Upgrade subtitles", description: "Checks managed sidecar subtitles for meaningful provider score improvements." },
};

export function jobLabel(type: string): string {
  return JOBS[type]?.label ?? type.replace(/[._]/g, " ").replace(/\b\w/g, (c) => c.toUpperCase());
}

export function jobDescription(type: string): string {
  return JOBS[type]?.description ?? "Background work queued by Whydah.";
}

const PAYLOAD_LABELS: Record<string, string> = {
  kinds: "Libraries",
  scheduled: "Scheduled run",
  itemId: "Library item",
  downloadId: "Download",
  rootFolderId: "Root folder",
  path: "Path",
  kind: "Library type",
  season: "Season",
  episode: "Episode",
  scope: "Search scope",
  source: "Source",
  id: "Target",
  options: "Options",
  itemIds: "Items",
  scanId: "Scan",
  jobId: "Job",
  manual: "Manual run",
};


const RESULT_LABELS: Record<string, string> = {
  searched: "Titles searched",
  grabbed: "Releases grabbed",
  failed: "Failures",
  skipped: "Skipped",
  imported: "Files imported",
  transcoded: "Files transcoded",
  transcodeSkipped: "Already compliant",
  transcodeFailed: "Kept original after transcode failure",
  added: "Titles added",
  updated: "Items updated",
  found: "Titles found",
  requested: "Requests created",
  alreadyOwned: "Already in library",
  alreadyRequested: "Already requested",
  skippedKind: "Wrong type skipped",
  total: "Total considered",
  synced: "Lists synced",
  applied: "Posters updated",
  renewed: "Port renewed",
  port: "Port",
  state: "State",
  verified: "Isolation verified",
  errors: "Errors",
  failures: "Failed items",
  queued: "Queued",
  running: "Running",
  completed: "Completed",
  linked: "Files linked",
  folders: "Folders scanned",
  unmapped: "Unmatched files",
  unresolved: "Unresolved folders",
  archived: "Archives extracted",
  matched: "Matched",
  deferred: "Deferred",
  remaining: "Remaining",
  processed: "Tracks processed",
  checked: "Sources checked",
  wanted: "Wanted albums",
  mode: "Mode",
  restored: "Files restored",
  portForward: "Forwarded port",
  categories: "Categories",
};

function humanKey(key: string): string {
  return RESULT_LABELS[key] ?? PAYLOAD_LABELS[key] ?? key.replace(/([a-z])([A-Z])/g, "$1 $2").replace(/_/g, " ").replace(/^\w/, (c) => c.toUpperCase());
}

function asObject(value: unknown): unknown {
  if (typeof value !== "string") return value;
  const text = value.trim();
  if (!text.startsWith("{") && !text.startsWith("[") && text !== "null") return value;
  try {
    return JSON.parse(text);
  } catch {
    return value;
  }
}

function displayValue(value: unknown): string {
  if (value === null || value === undefined) return "—";
  if (typeof value === "boolean") return value ? "Yes" : "No";
  if (Array.isArray(value)) {
    if (value.length === 0) return "—";
    return value.map((entry) => (typeof entry === "object" ? JSON.stringify(entry) : String(entry))).join(", ");
  }
  if (typeof value === "object") return JSON.stringify(value);
  return String(value);
}

export interface DetailRow {
  label: string;
  value: string;
}

export function payloadRows(payload: unknown): DetailRow[] {
  payload = asObject(payload);
  if (!payload || typeof payload !== "object") return [];
  return Object.entries(payload as Record<string, unknown>)
    .filter(([, value]) => value !== null && value !== undefined && !(Array.isArray(value) && value.length === 0))
    .map(([key, value]) => ({ label: humanKey(key), value: displayValue(value) }));
}

export function resultRows(result: unknown): DetailRow[] {
  result = asObject(result);
  if (!result || typeof result !== "object") return result === null || result === undefined ? [] : [{ label: "Outcome", value: displayValue(result) }];
  return Object.entries(result as Record<string, unknown>)
    .filter(([key, value]) => !["failures", "errors"].includes(key) && value !== null && value !== undefined)
    .map(([key, value]) => ({ label: humanKey(key), value: displayValue(value) }));
}

const SUMMARY_ORDER = ["searched", "grabbed", "imported", "added", "updated", "applied", "found", "synced", "linked", "folders", "unmapped", "failed", "skipped", "errors"];

export function resultSummary(result: unknown): string {
  result = asObject(result);
  if (!result || typeof result !== "object" || Array.isArray(result)) return displayValue(result);
  const rows = result as Record<string, unknown>;
  const parts: string[] = [];
  for (const key of SUMMARY_ORDER) {
    if (typeof rows[key] === "number" && rows[key] !== 0) parts.push(`${humanKey(key).toLowerCase()}: ${rows[key]}`);
    if (parts.length === 3) break;
  }
  return parts.join(" · ");
}

export function failureHint(error: string | null): string | null {
  if (!error) return null;
  const text = error.toLowerCase();
  if (text.includes("no longer exists") || text.includes("missing from client")) return "The download was removed from the download client before it finished. Whydah cannot import it.";
  if (text.includes("no download client")) return "No matching download client is enabled. Add one in Settings → Download Clients.";
  if (text.includes("timed out") || text.includes("timeout")) return "A network request timed out. The job will retry automatically; check indexer or provider connectivity if it keeps failing.";
  if (text.includes("401") || text.includes("403") || text.includes("unauthor")) return "A provider or tracker rejected the credentials. Check the account/session in Settings or the indexer editor.";
  if (text.includes("not found") || text.includes("404")) return "Something the job expected is gone. Re-check the source folder, download or metadata id.";
  if (text.includes("audio_policy") || text.includes("audio policy")) return "The release audio did not satisfy the anime audio policy (English dub or dual audio).";
  if (text.includes("null") || text.includes("undefined")) return "Whydah hit an internal data problem. The technical error below identifies the missing value.";
  return "Open the technical details below for the exact error.";
}

export function actionSummary(job: JobRow): string {
  if (job.status === "failed") return job.error ?? "Failed";
  if (job.status === "running") return job.progress != null ? `${job.progress}% complete` : "Running";
  if (job.status === "queued") return "Waiting to run";
  return resultSummary(job.result);
}
