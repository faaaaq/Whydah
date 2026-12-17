import type { LibraryKindDescriptor, ModuleId, ModulesResponse } from "./modules.js";

export type Route =
  | { name: "dashboard" }
  | { name: "calendar" }
  | { name: "collections" }
  | { name: "requests" }
  | { name: "library"; kind: "movie" | "series" | "anime" }
  | { name: "item"; kind: "movie" | "series" | "anime"; id: string }
  | { name: "discover" }
  | { name: "activity" }
  | { name: "playback" }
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
  | { name: "settings"; section?: string };

export type AccessScope = "full" | "limited" | "requests";
export type AccessUser = { role: string; accessScope?: AccessScope };
export type NavSection = "today" | "library" | "calendar" | "discover" | "requests" | "music" | "manage";

export interface NavEntry {
  label: string;
  path: string;
  section: NavSection;
  routeNames: Route["name"][];
  scopes: AccessScope[];
  modules?: ModuleId[];
  kind?: LibraryKindDescriptor["id"];
  adminOnly?: boolean;
  badge?: "jobs";
  primary?: boolean;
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
  "/playback": { name: "playback" },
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

const FULL: AccessScope[] = ["full"];
const FULL_AND_LIMITED: AccessScope[] = ["full", "limited"];
const EVERY_SCOPE: AccessScope[] = ["full", "limited", "requests"];

export function parseRoute(path: string): Route {
  const clean = path.replace(/\/+$/, "") || "/";
  if (ROUTES[clean]) return ROUTES[clean]!;
  const musicArtist = /^\/music\/artists\/([^/]+)$/.exec(clean);
  if (musicArtist) return { name: "music-artist", id: musicArtist[1]! };
  const musicAlbum = /^\/music\/albums\/([^/]+)$/.exec(clean);
  if (musicAlbum) return { name: "music-album", id: musicAlbum[1]! };
  const item = /^\/(movies|series|anime)\/([^/]+)$/.exec(clean);
  if (item) {
    const kind = item[1] === "movies" ? "movie" : item[1] === "series" ? "series" : "anime";
    return { name: "item", kind, id: item[2]! };
  }
  if (clean.startsWith("/settings/")) return { name: "settings", section: clean.slice("/settings/".length) };
  return { name: "dashboard" };
}

export function scopeFor(user: AccessUser): AccessScope {
  return user.accessScope ?? (user.role === "admin" ? "full" : "limited");
}

export function moduleEnabled(data: ModulesResponse, id: ModuleId): boolean {
  return data.modules.some((module) => module.id === id && module.enabled);
}

export function routeAllowed(route: Route, user: AccessUser, data: ModulesResponse): boolean {
  const scope = scopeFor(user);
  const enabledKinds = new Set(data.capabilities.libraryKinds.map((kind) => kind.id));
  if ((route.name === "library" || route.name === "item") && !enabledKinds.has(route.kind)) return false;
  if (route.name === "playback" && (user.role !== "admin" || !moduleEnabled(data, "playback"))) return false;
  if (route.name === "requests" && !moduleEnabled(data, "requests")) return false;
  if (route.name === "subtitles" && (scope !== "full" || !moduleEnabled(data, "subtitles"))) return false;

  const isMusicRoute = route.name.startsWith("music");
  if (isMusicRoute) {
    if (scope === "requests" || !moduleEnabled(data, "music")) return false;
    if (route.name === "music-server" && (scope !== "full" || user.role !== "admin" || !moduleEnabled(data, "music-server"))) return false;
    if (scope === "limited" && !["music", "music-artist", "music-album", "music-player"].includes(route.name)) return false;
    return true;
  }

  if (scope === "full") return true;
  if (scope === "requests") return ["discover", "requests"].includes(route.name);
  return ["calendar", "collections", "library", "item", "discover", "requests"].includes(route.name);
}

export function navEntries(kinds: LibraryKindDescriptor[]): NavEntry[] {
  return [
    { label: "Today", path: "/", section: "today", routeNames: ["dashboard"], scopes: FULL, primary: true },
    ...kinds.map((kind) => ({
      label: kind.label,
      path: `/${kind.route}`,
      section: "library" as const,
      routeNames: ["library", "item"] as Route["name"][],
      scopes: FULL_AND_LIMITED,
      modules: kind.module === "core" ? undefined : [kind.module],
      kind: kind.id,
    })),
    { label: "Collections", path: "/collections", section: "library", routeNames: ["collections"], scopes: FULL_AND_LIMITED },
    { label: "Calendar", path: "/calendar", section: "calendar", routeNames: ["calendar"], scopes: FULL_AND_LIMITED, primary: true },
    { label: "Discover", path: "/discover", section: "discover", routeNames: ["discover"], scopes: EVERY_SCOPE, primary: true },
    { label: "Requests", path: "/requests", section: "requests", routeNames: ["requests"], scopes: EVERY_SCOPE, modules: ["requests"], primary: true },
    { label: "Music", path: "/music", section: "music", routeNames: ["music", "music-artist", "music-album"], scopes: FULL_AND_LIMITED, modules: ["music"] },
    { label: "Player", path: "/music/player", section: "music", routeNames: ["music-player"], scopes: FULL_AND_LIMITED, modules: ["music"] },
    { label: "Discover", path: "/music/discover", section: "music", routeNames: ["music-discover"], scopes: FULL, modules: ["music"] },
    { label: "Import", path: "/music/import", section: "music", routeNames: ["music-import"], scopes: FULL, modules: ["music"] },
    { label: "Wanted", path: "/music/wanted", section: "music", routeNames: ["music-wanted"], scopes: FULL, modules: ["music"] },
    { label: "Organize", path: "/music/organize", section: "music", routeNames: ["music-organize"], scopes: FULL, modules: ["music"] },
    { label: "Server", path: "/music/server", section: "music", routeNames: ["music-server"], scopes: FULL, modules: ["music", "music-server"], adminOnly: true },
    { label: "Activity", path: "/activity", section: "manage", routeNames: ["activity"], scopes: FULL },
    { label: "Playback", path: "/playback", section: "manage", routeNames: ["playback"], scopes: FULL, modules: ["playback"], adminOnly: true },
    { label: "Announcements", path: "/announcements", section: "manage", routeNames: ["announcements"], scopes: FULL },
    { label: "Indexers", path: "/indexers", section: "manage", routeNames: ["indexers"], scopes: FULL },
    { label: "Subtitles", path: "/subtitles", section: "manage", routeNames: ["subtitles"], scopes: FULL, modules: ["subtitles"] },
    { label: "Torrents", path: "/torrents", section: "manage", routeNames: ["torrents"], scopes: FULL },
    { label: "Usenet", path: "/usenet", section: "manage", routeNames: ["usenet"], scopes: FULL },
    { label: "Jobs", path: "/jobs", section: "manage", routeNames: ["jobs"], scopes: FULL, badge: "jobs" },
    { label: "Settings", path: "/settings", section: "manage", routeNames: ["settings"], scopes: FULL },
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
  if (entry.kind && (route.name === "library" || route.name === "item")) return route.kind === entry.kind;
  return true;
}

export function activeSection(route: Route): NavSection {
  if (route.name === "dashboard") return "today";
  if (route.name === "library" || route.name === "item" || route.name === "collections") return "library";
  if (route.name.startsWith("music")) return "music";
  if (["activity", "playback", "announcements", "indexers", "torrents", "usenet", "jobs", "subtitles", "settings"].includes(route.name)) return "manage";
  return route.name as NavSection;
}

export function visibleNavigation(kinds: LibraryKindDescriptor[], user: AccessUser, data: ModulesResponse) {
  const entries = navEntries(kinds).filter((entry) => navEntryAllowed(entry, user, data));
  const primary: NavEntry[] = [];
  const today = entries.find((entry) => entry.section === "today");
  if (today) primary.push({ ...today, primary: true });
  const library = entries.find((entry) => entry.section === "library");
  if (library) primary.push({ ...library, label: "Library", routeNames: ["library", "item", "collections"], primary: true });
  for (const section of ["calendar", "discover", "requests"] as const) {
    const entry = entries.find((candidate) => candidate.section === section);
    if (entry) primary.push({ ...entry, primary: true });
  }
  const music = entries.find((entry) => entry.section === "music");
  if (music) primary.push({ ...music, routeNames: ["music", "music-artist", "music-album", "music-player", "music-import", "music-organize", "music-wanted", "music-discover", "music-server"], primary: true });
  const manage = entries.find((entry) => entry.section === "manage");
  if (manage) primary.push({ ...manage, label: "Manage", routeNames: ["activity", "playback", "announcements", "indexers", "torrents", "usenet", "jobs", "subtitles", "settings"], primary: true });
  return { entries, primary };
}
