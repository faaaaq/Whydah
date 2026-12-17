import { describe, expect, it } from "vitest";
import { FALLBACK_MODULES, type ModulesResponse } from "./modules.js";
import { activeSection, entryActive, navEntries, parseRoute, routeAllowed, visibleNavigation } from "./navigation.js";

function moduleData(enabled: string[]): ModulesResponse {
  const selected = new Set(["core", ...enabled]);
  return {
    ...FALLBACK_MODULES,
    modules: FALLBACK_MODULES.modules.map((module) => ({ ...module, enabled: selected.has(module.id) })),
    capabilities: {
      ...FALLBACK_MODULES.capabilities,
      libraryKinds: FALLBACK_MODULES.capabilities.libraryKinds.filter((kind) => selected.has(kind.module)),
    },
  };
}

const admin = { role: "admin" } as const;
const limited = { role: "readonly", accessScope: "limited" } as const;
const requestsOnly = { role: "readonly", accessScope: "requests" } as const;
const allModules = ["anime", "playback", "requests", "subtitles", "music", "music-server"];

describe("route parsing", () => {
  it("keeps existing static, item, music, and settings URLs stable", () => {
    expect(parseRoute("/movies/")).toEqual({ name: "library", kind: "movie" });
    expect(parseRoute("/series/abc")).toEqual({ name: "item", kind: "series", id: "abc" });
    expect(parseRoute("/music/artists/artist-1")).toEqual({ name: "music-artist", id: "artist-1" });
    expect(parseRoute("/settings/media-analysis")).toEqual({ name: "settings", section: "media-analysis" });
  });
});

describe("route and navigation access", () => {
  it("shows the complete editorial navigation to an administrator when modules are enabled", () => {
    const data = moduleData(allModules);
    const { primary, entries } = visibleNavigation(data.capabilities.libraryKinds, admin, data);
    expect(primary.map((entry) => entry.label)).toEqual(["Today", "Library", "Calendar", "Discover", "Requests", "Music", "Manage"]);
    expect(entries.some((entry) => entry.path === "/music/server")).toBe(true);
    expect(routeAllowed({ name: "music-server" }, admin, data)).toBe(true);
  });

  it("never exposes management-only music destinations to limited users", () => {
    const data = moduleData(allModules);
    const { entries } = visibleNavigation(data.capabilities.libraryKinds, limited, data);
    const musicPaths = entries.filter((entry) => entry.section === "music").map((entry) => entry.path);
    expect(musicPaths).toEqual(["/music", "/music/player"]);
    expect(routeAllowed({ name: "music-player" }, limited, data)).toBe(true);
    expect(routeAllowed({ name: "music-import" }, limited, data)).toBe(false);
    expect(routeAllowed({ name: "music-discover" }, limited, data)).toBe(false);
    expect(routeAllowed({ name: "music-server" }, limited, data)).toBe(false);
  });

  it("requires admin for Music Server and playback even with full scope", () => {
    const data = moduleData(allModules);
    const user = { role: "readonly", accessScope: "full" } as const;
    const { entries } = visibleNavigation(data.capabilities.libraryKinds, user, data);
    expect(entries.some((entry) => entry.path === "/music/server")).toBe(false);
    expect(entries.some((entry) => entry.path === "/playback")).toBe(false);
    expect(routeAllowed({ name: "music-server" }, user, data)).toBe(false);
    expect(routeAllowed({ name: "playback" }, user, data)).toBe(false);
    expect(routeAllowed({ name: "jobs" }, user, data)).toBe(true);
  });

  it("limits requests-only users to Discover and Requests", () => {
    const data = moduleData(allModules);
    const { entries } = visibleNavigation(data.capabilities.libraryKinds, requestsOnly, data);
    expect(entries.map((entry) => entry.path)).toEqual(["/discover", "/requests"]);
    expect(routeAllowed({ name: "dashboard" }, requestsOnly, data)).toBe(false);
    expect(routeAllowed({ name: "music" }, requestsOnly, data)).toBe(false);
    expect(routeAllowed({ name: "discover" }, requestsOnly, data)).toBe(true);
    expect(routeAllowed({ name: "requests" }, requestsOnly, data)).toBe(true);
  });

  it("removes routes and navigation for disabled modules and library kinds", () => {
    const data = moduleData(["requests"]);
    const { entries } = visibleNavigation(data.capabilities.libraryKinds, admin, data);
    expect(entries.some((entry) => entry.path === "/anime")).toBe(false);
    expect(entries.some((entry) => entry.path === "/music")).toBe(false);
    expect(routeAllowed({ name: "library", kind: "anime" }, admin, data)).toBe(false);
    expect(routeAllowed({ name: "subtitles" }, admin, data)).toBe(false);
    expect(routeAllowed({ name: "music" }, admin, data)).toBe(false);
  });
});

describe("active navigation state", () => {
  it("keeps media and music detail pages in their parent sections", () => {
    const data = moduleData(allModules);
    const movie = navEntries(data.capabilities.libraryKinds).find((entry) => entry.path === "/movies")!;
    expect(entryActive(movie, { name: "item", kind: "movie", id: "movie-1" })).toBe(true);
    expect(entryActive(movie, { name: "item", kind: "series", id: "series-1" })).toBe(false);
    expect(activeSection({ name: "music-album", id: "album-1" })).toBe("music");
    expect(activeSection({ name: "settings", section: "users" })).toBe("manage");
  });
});
