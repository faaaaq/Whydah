import { kindLabel, type LibraryKindDescriptor, type ModuleId, type ModulesResponse } from "./modules.js";
import { SETTINGS_SECTIONS } from "./settings-sections.js";

export type WatchingView = "live" | "history" | "stats" | "servers";
export type PeopleView = "members" | "accounts" | "rules";
export type RequestsView = "mine" | "notifications";

export type Route =
  | { name: "dashboard" }
  | { name: "calendar" }
  | { name: "collections" }
  | { name: "requests"; view?: RequestsView }
  | { name: "library"; kind: "movie" | "series" | "anime" }
  | { name: "item"; kind: "movie" | "series" | "anime"; id: string }
  | { name: "discover" }
  | { name: "activity" }
  | { name: "watching"; view: WatchingView }
  | { name: "people"; view: PeopleView }
  | { name: "announcements" }
  | { name: "indexers" }
  | { name: "torrents" }
  | { name: "usenet" }
  | { name: "jobs" }
  | { name: "subtitles" }
  | { name: "music" }
  | { name: "music-artist"; id: string }
  | { name: "music-album"; id: string }
  | { name: "music-import" }
  | { name: "music-organize" }
  | { name: "music-wanted" }
  | { name: "music-player" }
  | { name: "music-discover" }
  | { name: "music-server" }
  | { name: "settings"; section?: string }
  /** A URL that moved; the app replaces it with `to`. */
  | { name: "redirect"; to: string }
  /** A URL that matches nothing. Never silently falls back to another page. */
  | { name: "not-found"; path: string };

export type AccessScope = "full" | "limited" | "requests";
export type AccessUser = { role: string; accessScope?: AccessScope };
export type NavSection = "today" | "library" | "calendar" | "discover" | "requests" | "music" | "people" | "manage";

/** Labelled clusters inside the Operations row. */
type NavCluster = "Downloads" | "Acquisition" | "Monitor";

export interface NavEntry {
  label: string;
  path: string;
  section: NavSection;
  routeNames: Route["name"][];
  scopes: AccessScope[];
  modules?: ModuleId[];
  kind?: LibraryKindDescriptor["id"];
  adminOnly?: boolean;
  badge?: "jobs" | "requests";
  /** When several entries share a route, the `view` each one is active for. */
  views?: readonly string[];
  /** Indexed by the command palette but not listed in a context row. */
  paletteOnly?: boolean;
  group?: NavCluster;
  /** Extra words that find this entry in the command palette. */
  keywords?: string[];
}

export const WATCHING_VIEWS: { id: WatchingView; label: string }[] = [
  { id: "live", label: "Now playing" },
  { id: "history", label: "Watch history" },
  { id: "stats", label: "Statistics" },
  { id: "servers", label: "Servers" },
];

export const PEOPLE_VIEWS: { id: PeopleView; label: string }[] = [
  { id: "members", label: "Members" },
  { id: "accounts", label: "Media accounts" },
  { id: "rules", label: "Request rules" },
];

export function watchingPath(view: WatchingView): string {
  return view === "live" ? "/watching" : `/watching/${view}`;
}

export function peoplePath(view: PeopleView): string {
  return view === "members" ? "/people" : `/people/${view}`;
}

const ROUTES: Record<string, Route> = {
  "": { name: "dashboard" },
  "/": { name: "dashboard" },
  "/calendar": { name: "calendar" },
  "/collections": { name: "collections" },
  "/requests": { name: "requests" },
  "/movies": { name: "library", kind: "movie" },
  "/series": { name: "library", kind: "series" },
  "/anime": { name: "library", kind: "anime" },
  "/discover": { name: "discover" },
  "/activity": { name: "activity" },
  "/watching": { name: "watching", view: "live" },
  "/watching/history": { name: "watching", view: "history" },
  "/watching/stats": { name: "watching", view: "stats" },
  "/watching/servers": { name: "watching", view: "servers" },
  "/people": { name: "people", view: "members" },
  "/people/accounts": { name: "people", view: "accounts" },
  "/people/rules": { name: "people", view: "rules" },
  "/announcements": { name: "announcements" },
  "/indexers": { name: "indexers" },
  "/torrents": { name: "torrents" },
  "/usenet": { name: "usenet" },
  "/jobs": { name: "jobs" },
  "/subtitles": { name: "subtitles" },
  "/music": { name: "music" },
  "/music/import": { name: "music-import" },
  "/music/organize": { name: "music-organize" },
  "/music/wanted": { name: "music-wanted" },
  "/music/player": { name: "music-player" },
  "/music/discover": { name: "music-discover" },
  "/music/server": { name: "music-server" },
  "/settings": { name: "settings" },
};

/** URLs that moved. Old links and bookmarks keep working. */
const MOVED: Record<string, string> = {
  "/playback": "/watching",
  "/settings/users": "/people",
};

const REQUEST_VIEWS: RequestsView[] = ["mine", "notifications"];

const FULL: AccessScope[] = ["full"];
const FULL_AND_LIMITED: AccessScope[] = ["full", "limited"];
const EVERY_SCOPE: AccessScope[] = ["full", "limited", "requests"];

const MANAGE_ROUTE_NAMES: Route["name"][] = ["activity", "watching", "announcements", "indexers", "torrents", "usenet", "jobs", "subtitles", "settings"];

const MUSIC_ROUTE_NAMES: Route["name"][] = ["music", "music-artist", "music-album", "music-player", "music-import", "music-organize", "music-wanted", "music-discover", "music-server"];

const ARTIST_PATH = /^\/music\/artists\/([^/]+)$/;
const ALBUM_PATH = /^\/music\/albums\/([^/]+)$/;
const ITEM_PATH = /^\/(movies|series|anime)\/([^/]+)$/;

export function parseRoute(path: string): Route {
  const queryAt = path.indexOf("?");
  const rawPath = queryAt >= 0 ? path.slice(0, queryAt) : path;
  const query = new URLSearchParams(queryAt >= 0 ? path.slice(queryAt + 1) : "");
  const clean = rawPath.replace(/\/+$/, "") || "/";
  const moved = MOVED[clean];
  if (moved) return { name: "redirect", to: moved };
  const staticRoute = ROUTES[clean];
  if (staticRoute) {
    if (staticRoute.name !== "requests") return staticRoute;
    const view = query.get("view") as RequestsView | null;
    return view && REQUEST_VIEWS.includes(view) ? { name: "requests", view } : { name: "requests" };
  }
  const artist = clean.match(ARTIST_PATH);
  if (artist) return { name: "music-artist", id: artist[1]! };
  const album = clean.match(ALBUM_PATH);
  if (album) return { name: "music-album", id: album[1]! };
  const item = clean.match(ITEM_PATH);
  if (item) {
    const kind = item[1] === "movies" ? "movie" : item[1] === "series" ? "series" : "anime";
    return { name: "item", kind, id: item[2]! };
  }
  if (clean.startsWith("/settings/")) {
    const section = clean.slice("/settings/".length);
    return SETTINGS_SECTIONS.some((entry) => entry.id === section) ? { name: "settings", section } : { name: "not-found", path: clean };
  }
  return { name: "not-found", path: clean };
}

export function scopeFor(user: AccessUser): AccessScope {
  return user.accessScope ?? (user.role === "admin" ? "full" : "limited");
}

export function moduleEnabled(data: ModulesResponse, id: ModuleId): boolean {
  return data.modules.some((module) => module.id === id && module.enabled);
}

export function routeAllowed(route: Route, user: AccessUser, data: ModulesResponse): boolean {
  if (route.name === "not-found" || route.name === "redirect") return true;
  const scope = scopeFor(user);
  const enabledKinds = new Set(data.capabilities.libraryKinds.map((kind) => kind.id));
  if ((route.name === "library" || route.name === "item") && !enabledKinds.has(route.kind)) return false;
  if (route.name === "watching" && (user.role !== "admin" || !moduleEnabled(data, "playback"))) return false;
  if (route.name === "people" && (user.role !== "admin" || (route.view === "rules" && !moduleEnabled(data, "requests")))) return false;
  if (route.name === "requests" && !moduleEnabled(data, "requests")) return false;
  if (route.name === "subtitles" && (scope !== "full" || !moduleEnabled(data, "subtitles"))) return false;
  // A Settings page whose module is off is refused, not swapped for General.
  if (route.name === "settings" && route.section) {
    const section = SETTINGS_SECTIONS.find((entry) => entry.id === route.section);
    if (section?.module && !moduleEnabled(data, section.module)) return false;
  }

  const isMusicRoute = route.name.startsWith("music");
  if (isMusicRoute) {
    if (scope === "requests" || !moduleEnabled(data, "music")) return false;
    if (route.name === "music-server" && (scope !== "full" || user.role !== "admin" || !moduleEnabled(data, "music-server"))) return false;
    if (scope === "limited" && !["music", "music-artist", "music-album", "music-player"].includes(route.name)) return false;
    return true;
  }

  if (scope === "full") return true;
  if (scope === "requests") return route.name === "discover" || route.name === "requests";
  return ["calendar", "collections", "library", "item", "discover", "requests"].includes(route.name);
}

const MODULE_NAMES: Partial<Record<ModuleId, string>> = {
  anime: "Anime",
  playback: "Playback tracking",
  requests: "Requests",
  subtitles: "Subtitles",
  music: "Music",
  "music-server": "Music server",
  vpn: "VPN",
};

export interface AccessDenial {
  title: string;
  detail: string;
  /** A button that resolves the denial, when the signed-in person can act on it. */
  fix?: { label: string; path: string };
}

const KIND_MODULES: Record<"movie" | "series" | "anime", ModuleId> = { movie: "core", series: "core", anime: "anime" };

/** Explains why `route` was refused, for someone who typed the URL or followed an old link. */
export function accessDenial(route: Route, user: AccessUser, data: ModulesResponse): AccessDenial {
  const admin = user.role === "admin";
  const section = route.name === "settings" ? SETTINGS_SECTIONS.find((entry) => entry.id === route.section) : undefined;
  const page = section ? `Settings → ${section.label}` : (routeTitle(route) ?? "This page");
  const needsModule = (id: ModuleId): AccessDenial => {
    const name = MODULE_NAMES[id] ?? id;
    return {
      title: `${page} is turned off`,
      detail: `It needs the ${name} module, which this Whydah is not running.`,
      fix: admin ? { label: "Open Settings → Modules", path: "/settings/modules" } : undefined,
    };
  };
  const adminsOnly = { title: `Only administrators can open ${page}`, detail: "Ask an administrator if you need it." };

  if ((route.name === "library" || route.name === "item") && !moduleEnabled(data, KIND_MODULES[route.kind])) return needsModule(KIND_MODULES[route.kind]);
  if (route.name === "requests") return needsModule("requests");
  if (route.name === "subtitles") return needsModule("subtitles");
  if (route.name === "settings" && route.section) {
    const section = SETTINGS_SECTIONS.find((entry) => entry.id === route.section);
    if (section?.module && !moduleEnabled(data, section.module)) {
      return {
        title: `${section.label} is turned off`,
        detail: `It is part of the ${MODULE_NAMES[section.module] ?? section.module} module, which this Whydah is not running.`,
        fix: admin ? { label: "Open Settings → Modules", path: "/settings/modules" } : undefined,
      };
    }
  }
  if (route.name === "people") {
    if (!admin) return adminsOnly;
    return needsModule("requests");
  }
  if (route.name === "watching") {
    if (!admin) return adminsOnly;
    return needsModule("playback");
  }
  if (route.name.startsWith("music")) {
    if (!moduleEnabled(data, "music")) return needsModule("music");
    if (route.name === "music-server") return admin ? needsModule("music-server") : adminsOnly;
  }
  const scopeName = scopeFor(user) === "requests" ? "Requests access" : "Library access";
  return {
    title: `Your account doesn't include ${page}`,
    detail: `It is signed in with ${scopeName}. An administrator can widen what this account can open.`,
  };
}

const VIEW_TITLE: Record<WatchingView, string> = { live: "Watching", history: "Watch history", stats: "Watching statistics", servers: "Watching servers" };

/** The browser tab title for a route. Detail pages supply their own title. */
export function routeTitle(route: Route): string | null {
  switch (route.name) {
    case "dashboard": return "Today";
    case "calendar": return "Calendar";
    case "collections": return "Collections";
    case "requests": return "Requests";
    case "library": return kindLabel(route.kind);
    case "item": return null;
    case "discover": return "Discover";
    case "activity": return "Activity";
    case "watching": return VIEW_TITLE[route.view];
    case "people": {
      const view = PEOPLE_VIEWS.find((entry) => entry.id === route.view);
      return !view || view.id === "members" ? "People" : `People · ${view.label}`;
    }
    case "announcements": return "Announcements";
    case "indexers": return "Indexers";
    case "torrents": return "Torrents";
    case "usenet": return "Usenet";
    case "jobs": return "Jobs";
    case "subtitles": return "Subtitles";
    case "music": return "Music";
    case "music-artist":
    case "music-album": return null;
    case "music-import": return "Music import";
    case "music-organize": return "Music organize";
    case "music-wanted": return "Music wanted";
    case "music-player": return "Player";
    case "music-discover": return "Music discover";
    case "music-server": return "Music server";
    case "settings": {
      const section = SETTINGS_SECTIONS.find((entry) => entry.id === route.section);
      return section ? `Settings · ${section.label}` : "Settings";
    }
    case "not-found": return "Page not found";
    default: return null;
  }
}

export function navEntries(kinds: LibraryKindDescriptor[]): NavEntry[] {
  const watching = { section: "manage" as const, scopes: FULL, modules: ["playback" as const], adminOnly: true };
  return [
    { label: "Today", path: "/", section: "today", routeNames: ["dashboard"], scopes: FULL, keywords: ["dashboard", "home", "schedule", "upcoming", "overview"] },
    ...kinds.map((kind) => ({
      label: kind.label,
      path: `/${kind.route}`,
      section: "library" as const,
      routeNames: ["library", "item"] as Route["name"][],
      scopes: FULL_AND_LIMITED,
      modules: kind.module === "core" ? undefined : [kind.module],
      kind: kind.id,
      keywords: [kind.singular.toLowerCase(), kind.label.toLowerCase(), "library", "catalog"],
    })),
    { label: "Collections", path: "/collections", section: "library", routeNames: ["collections"], scopes: FULL_AND_LIMITED, keywords: ["collections", "groups", "box sets", "franchise", "curation"] },
    { label: "Calendar", path: "/calendar", section: "calendar", routeNames: ["calendar"], scopes: FULL_AND_LIMITED, keywords: ["calendar", "schedule", "upcoming", "air dates", "airs", "episodes"] },
    { label: "Discover", path: "/discover", section: "discover", routeNames: ["discover"], scopes: EVERY_SCOPE, keywords: ["discover", "find", "search", "new", "trending", "popular", "recommendations", "people", "actors"] },
    { label: "Requests", path: "/requests", section: "requests", routeNames: ["requests"], scopes: EVERY_SCOPE, modules: ["requests"], badge: "requests", keywords: ["requests", "request", "ask", "queue", "approve", "lists", "discord", "webhook", "notifications"] },
    { label: "Music", path: "/music", section: "music", routeNames: ["music", "music-artist", "music-album"], scopes: FULL_AND_LIMITED, modules: ["music"], keywords: ["music", "artists", "albums", "tracks", "songs", "library"] },
    { label: "Player", path: "/music/player", section: "music", routeNames: ["music-player"], scopes: FULL_AND_LIMITED, modules: ["music"], keywords: ["music player", "queue", "now playing", "listen", "playback"] },
    { label: "Discover", path: "/music/discover", section: "music", routeNames: ["music-discover"], scopes: FULL, modules: ["music"], keywords: ["music discover", "new music", "tidal", "albums", "find music"] },
    { label: "Import", path: "/music/import", section: "music", routeNames: ["music-import"], scopes: FULL, modules: ["music"], keywords: ["music import", "import", "files", "upload"] },
    { label: "Wanted", path: "/music/wanted", section: "music", routeNames: ["music-wanted"], scopes: FULL, modules: ["music"], keywords: ["music wanted", "missing", "wanted", "downloads"] },
    { label: "Organize", path: "/music/organize", section: "music", routeNames: ["music-organize"], scopes: FULL, modules: ["music"], keywords: ["music organize", "organize", "rename", "move", "tags"] },
    { label: "Server", path: "/music/server", section: "music", routeNames: ["music-server"], scopes: FULL, modules: ["music", "music-server"], adminOnly: true, keywords: ["music server", "subsonic", "streaming server", "clients"] },
    { label: "Members", path: "/people", section: "people", routeNames: ["people"], views: ["members"], scopes: FULL, adminOnly: true, keywords: ["users", "accounts", "people", "members", "login", "password", "invite", "invites", "role", "admin", "access", "security", "api key", "sign in"] },
    { label: "Media accounts", path: "/people/accounts", section: "people", routeNames: ["people"], views: ["accounts"], scopes: FULL, adminOnly: true, keywords: ["plex", "emby", "jellyfin", "link", "linked", "identity", "identities", "merge", "claim", "map", "mapping", "import"] },
    { label: "Request rules", path: "/people/rules", section: "people", routeNames: ["people"], views: ["rules"], scopes: FULL, adminOnly: true, modules: ["requests"], keywords: ["request rules", "request policy", "approval", "approve", "auto approve", "auto-approve", "auto monitor", "auto search", "rules"] },
    { label: "Torrents", path: "/torrents", section: "manage", routeNames: ["torrents"], scopes: FULL, group: "Downloads", keywords: ["torrents", "downloads", "seeding", "qbittorrent", "queue"] },
    { label: "Usenet", path: "/usenet", section: "manage", routeNames: ["usenet"], scopes: FULL, group: "Downloads", keywords: ["usenet", "nzb", "sabnzbd", "nzbget", "downloads"] },
    { label: "Announcements", path: "/announcements", section: "manage", routeNames: ["announcements"], scopes: FULL, group: "Acquisition", keywords: ["announcements", "announce", "irc", "rss", "autobrr", "filters"] },
    { label: "Indexers", path: "/indexers", section: "manage", routeNames: ["indexers"], scopes: FULL, group: "Acquisition", keywords: ["indexers", "trackers", "torznab", "nyaa", "iptorrents", "prowlarr", "search sources"] },
    { label: "Watching", path: "/watching", section: "manage", routeNames: ["watching"], scopes: FULL, group: "Monitor", modules: ["playback"], adminOnly: true, keywords: ["watching", "watch", "playback", "history", "sessions", "viewers", "stats", "statistics", "plex", "emby", "jellyfin", "sync", "servers"] },
    { label: "Now playing", path: "/watching", ...watching, routeNames: ["watching"], views: ["live"], paletteOnly: true, keywords: ["now playing", "live", "sessions", "streaming", "transcode"] },
    { label: "Watch history", path: "/watching/history", ...watching, routeNames: ["watching"], views: ["history"], paletteOnly: true, keywords: ["watch history", "history", "watched", "plays", "recently watched", "who watched"] },
    { label: "Statistics", path: "/watching/stats", ...watching, routeNames: ["watching"], views: ["stats"], paletteOnly: true, keywords: ["statistics", "stats", "jellystat", "tautulli", "most watched", "viewers", "watch time", "charts"] },
    { label: "Servers", path: "/watching/servers", ...watching, routeNames: ["watching"], views: ["servers"], paletteOnly: true, keywords: ["servers", "plex", "emby", "jellyfin", "sync", "watched state", "share", "scrobble", "connect", "media servers"] },
    { label: "Activity", path: "/activity", section: "manage", routeNames: ["activity"], scopes: FULL, group: "Monitor", keywords: ["activity", "log", "events", "history", "grabs", "imports"] },
    { label: "Jobs", path: "/jobs", section: "manage", routeNames: ["jobs"], scopes: FULL, badge: "jobs", group: "Monitor", keywords: ["jobs", "queue", "background", "tasks", "failed", "scheduled"] },
    { label: "Subtitles", path: "/subtitles", section: "manage", routeNames: ["subtitles"], scopes: FULL, modules: ["subtitles"], keywords: ["subtitles", "subs", "opensubtitles", "language", "wanted", "sidecar"] },
    { label: "Settings", path: "/settings", section: "manage", routeNames: ["settings"], scopes: FULL, keywords: ["settings", "configuration", "preferences", "options", "setup"] },
  ];
}

export function navEntryAllowed(entry: NavEntry, user: AccessUser, data: ModulesResponse): boolean {
  if (!entry.scopes.includes(scopeFor(user))) return false;
  if (entry.adminOnly && user.role !== "admin") return false;
  if (entry.modules?.some((id) => !moduleEnabled(data, id))) return false;
  if (entry.kind && !data.capabilities.libraryKinds.some((kind) => kind.id === entry.kind)) return false;
  return true;
}

export function entryActive(entry: NavEntry, route: Route): boolean {
  if (!entry.routeNames.includes(route.name)) return false;
  if (entry.kind) return (route.name === "library" || route.name === "item") && route.kind === entry.kind;
  if (entry.views && "view" in route) return entry.views.includes(String(route.view));
  return true;
}

export function activeSection(route: Route): NavSection | null {
  if (route.name === "dashboard") return "today";
  if (route.name === "library" || route.name === "item" || route.name === "collections") return "library";
  if (route.name.startsWith("music")) return "music";
  if (route.name === "people") return "people";
  if (MANAGE_ROUTE_NAMES.includes(route.name)) return "manage";
  if (route.name === "not-found" || route.name === "redirect") return null;
  return route.name as NavSection;
}

export interface NavGroup {
  label: string | null;
  entries: NavEntry[];
}

/** A section's listed entries, arranged into their labelled clusters. */
export function contextGroups(entries: NavEntry[], section: NavSection): NavGroup[] {
  const groups: NavGroup[] = [];
  // A row that only repeats the link already active in the masthead is noise.
  if (entries.filter((entry) => entry.section === section && !entry.paletteOnly).length <= 1) return groups;
  for (const entry of entries) {
    if (entry.section !== section || entry.paletteOnly) continue;
    const label = entry.group ?? null;
    const last = groups[groups.length - 1];
    if (last && last.label === label) last.entries.push(entry);
    else groups.push({ label, entries: [entry] });
  }
  return groups;
}

/** Section labels shown at the start of a context row. Operations labels its clusters instead. */
export const SECTION_LABEL: Partial<Record<NavSection, string>> = {
  library: "Browse library",
  music: "Music catalog",
  people: "People",
};

export function visibleNavigation(kinds: LibraryKindDescriptor[], user: AccessUser, data: ModulesResponse) {
  const entries = navEntries(kinds).filter((entry) => navEntryAllowed(entry, user, data));
  const primary: NavEntry[] = [];
  const promote = (section: NavSection, label: string, routeNames: Route["name"][]) => {
    const entry = entries.find((candidate) => candidate.section === section);
    if (entry) primary.push({ ...entry, label, routeNames, views: undefined });
  };
  promote("today", "Today", ["dashboard"]);
  promote("library", "Library", ["library", "item", "collections"]);
  promote("calendar", "Calendar", ["calendar"]);
  promote("discover", "Discover", ["discover"]);
  promote("requests", "Requests", ["requests"]);
  promote("music", "Music", MUSIC_ROUTE_NAMES);
  promote("people", "People", ["people"]);
  promote("manage", "Manage", MANAGE_ROUTE_NAMES);
  return { entries, primary };
}

/** The destinations pinned to the mobile bar, chosen by what this account does. */
export function mobileSections(user: AccessUser): NavSection[] {
  if (scopeFor(user) === "requests") return ["discover", "requests"];
  if (user.role === "admin") return ["today", "library", "manage"];
  return ["library", "discover", "requests"];
}

/** `g` then a key opens a destination. The original eight keys are unchanged. */
export interface NavChord {
  key: string;
  path: string;
  label: string;
  section: NavSection;
}

export const CHORDS: NavChord[] = [
  { key: "d", path: "/", label: "Today", section: "today" },
  { key: "l", path: "/movies", label: "Library", section: "library" },
  { key: "m", path: "/movies", label: "Movies", section: "library" },
  { key: "s", path: "/series", label: "TV Shows", section: "library" },
  { key: "a", path: "/anime", label: "Anime", section: "library" },
  { key: "e", path: "/calendar", label: "Calendar", section: "calendar" },
  { key: "o", path: "/discover", label: "Discover", section: "discover" },
  { key: "r", path: "/requests", label: "Requests", section: "requests" },
  { key: "v", path: "/music", label: "Music", section: "music" },
  { key: "p", path: "/people", label: "People", section: "people" },
  { key: "t", path: "/torrents", label: "Torrents", section: "manage" },
  { key: "u", path: "/usenet", label: "Usenet", section: "manage" },
  { key: "n", path: "/announcements", label: "Announcements", section: "manage" },
  { key: "i", path: "/indexers", label: "Indexers", section: "manage" },
  { key: "w", path: "/watching", label: "Watching", section: "manage" },
  { key: "c", path: "/activity", label: "Activity", section: "manage" },
  { key: "j", path: "/jobs", label: "Jobs", section: "manage" },
  { key: "b", path: "/subtitles", label: "Subtitles", section: "manage" },
  { key: ",", path: "/settings", label: "Settings", section: "manage" },
];
