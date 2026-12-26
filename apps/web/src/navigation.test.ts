import { describe, expect, it } from "vitest";
import { FALLBACK_MODULES, type ModulesResponse } from "./modules.js";
import { accessDenial, activeSection, contextGroups, entryActive, mobileSections, navEntries, parseRoute, routeAllowed, routeTitle, visibleNavigation } from "./navigation.js";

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

const everything = moduleData(allModules);
const allEntries = navEntries(everything.capabilities.libraryKinds);

describe("route parsing", () => {
  it("keeps existing static, item, music, and settings URLs stable", () => {
    expect(parseRoute("/movies/")).toEqual({ name: "library", kind: "movie" });
    expect(parseRoute("/series/abc")).toEqual({ name: "item", kind: "series", id: "abc" });
    expect(parseRoute("/music/artists/artist-1")).toEqual({ name: "music-artist", id: "artist-1" });
    expect(parseRoute("/settings/media-analysis")).toEqual({ name: "settings", section: "media-analysis" });
    expect(parseRoute("/settings")).toEqual({ name: "settings" });
  });

  it("redirects addresses that moved instead of showing something else", () => {
    expect(parseRoute("/playback")).toEqual({ name: "redirect", to: "/watching" });
    expect(parseRoute("/settings/users")).toEqual({ name: "redirect", to: "/people" });
    expect(parseRoute("/settings/users/")).toEqual({ name: "redirect", to: "/people" });
  });

  it("reports an address that matches nothing rather than falling back", () => {
    expect(parseRoute("/nowhere")).toEqual({ name: "not-found", path: "/nowhere" });
    expect(parseRoute("/settings/nope")).toEqual({ name: "not-found", path: "/settings/nope" });
    expect(activeSection({ name: "not-found", path: "/nowhere" })).toBeNull();
    expect(activeSection({ name: "redirect", to: "/watching" })).toBeNull();
    expect(routeTitle({ name: "not-found", path: "/nowhere" })).toBe("Page not found");
  });

  it("reads the view of Watching, People and Requests from the address", () => {
    expect(parseRoute("/watching")).toEqual({ name: "watching", view: "live" });
    expect(parseRoute("/watching/history")).toEqual({ name: "watching", view: "history" });
    expect(parseRoute("/watching/stats")).toEqual({ name: "watching", view: "stats" });
    expect(parseRoute("/watching/servers")).toEqual({ name: "watching", view: "servers" });
    expect(parseRoute("/people")).toEqual({ name: "people", view: "members" });
    expect(parseRoute("/people/accounts?server=plex-1")).toEqual({ name: "people", view: "accounts" });
    expect(parseRoute("/people/rules")).toEqual({ name: "people", view: "rules" });
    expect(parseRoute("/requests")).toEqual({ name: "requests" });
    expect(parseRoute("/requests?view=mine")).toEqual({ name: "requests", view: "mine" });
    expect(parseRoute("/requests?view=notifications")).toEqual({ name: "requests", view: "notifications" });
    expect(parseRoute("/requests?view=bogus")).toEqual({ name: "requests" });
  });
});

describe("route and navigation access", () => {
  it("shows the complete editorial navigation to an administrator when modules are enabled", () => {
    const { primary, entries } = visibleNavigation(everything.capabilities.libraryKinds, admin, everything);
    expect(primary.map((entry) => entry.label)).toEqual(["Today", "Library", "Calendar", "Discover", "Requests", "Music", "People", "Manage"]);
    expect(entries.some((entry) => entry.path === "/music/server")).toBe(true);
    expect(routeAllowed({ name: "music-server" }, admin, everything)).toBe(true);
  });

  it("never exposes management-only music destinations to limited users", () => {
    const { entries } = visibleNavigation(everything.capabilities.libraryKinds, limited, everything);
    const musicPaths = entries.filter((entry) => entry.section === "music").map((entry) => entry.path);
    expect(musicPaths).toEqual(["/music", "/music/player"]);
    expect(routeAllowed({ name: "music-player" }, limited, everything)).toBe(true);
    expect(routeAllowed({ name: "music-import" }, limited, everything)).toBe(false);
    expect(routeAllowed({ name: "music-discover" }, limited, everything)).toBe(false);
    expect(routeAllowed({ name: "music-server" }, limited, everything)).toBe(false);
  });

  it("requires admin for Music Server, Watching and People even with full scope", () => {
    const user = { role: "readonly", accessScope: "full" } as const;
    const { entries } = visibleNavigation(everything.capabilities.libraryKinds, user, everything);
    expect(entries.some((entry) => entry.path === "/music/server")).toBe(false);
    expect(entries.some((entry) => entry.path === "/watching")).toBe(false);
    expect(entries.some((entry) => entry.path === "/people")).toBe(false);
    expect(routeAllowed({ name: "music-server" }, user, everything)).toBe(false);
    expect(routeAllowed({ name: "watching", view: "live" }, user, everything)).toBe(false);
    expect(routeAllowed({ name: "people", view: "members" }, user, everything)).toBe(false);
    expect(routeAllowed({ name: "jobs" }, user, everything)).toBe(true);
  });

  it("limits requests-only users to Discover and Requests", () => {
    const { entries } = visibleNavigation(everything.capabilities.libraryKinds, requestsOnly, everything);
    expect(entries.map((entry) => entry.path)).toEqual(["/discover", "/requests"]);
    expect(routeAllowed({ name: "dashboard" }, requestsOnly, everything)).toBe(false);
    expect(routeAllowed({ name: "music" }, requestsOnly, everything)).toBe(false);
    expect(routeAllowed({ name: "discover" }, requestsOnly, everything)).toBe(true);
    expect(routeAllowed({ name: "requests", view: "notifications" }, requestsOnly, everything)).toBe(true);
  });

  it("removes routes and navigation for disabled modules and library kinds", () => {
    const data = moduleData(["requests"]);
    const { entries } = visibleNavigation(data.capabilities.libraryKinds, admin, data);
    expect(entries.some((entry) => entry.path === "/anime")).toBe(false);
    expect(entries.some((entry) => entry.path === "/music")).toBe(false);
    expect(entries.some((entry) => entry.path === "/watching")).toBe(false);
    expect(routeAllowed({ name: "library", kind: "anime" }, admin, data)).toBe(false);
    expect(routeAllowed({ name: "subtitles" }, admin, data)).toBe(false);
    expect(routeAllowed({ name: "music" }, admin, data)).toBe(false);
    expect(routeAllowed({ name: "watching", view: "live" }, admin, data)).toBe(false);
    // Members and media accounts do not depend on the playback module.
    expect(routeAllowed({ name: "people", view: "accounts" }, admin, data)).toBe(true);
  });

  it("hides Request rules with the Requests module", () => {
    const data = moduleData(["anime"]);
    const { entries } = visibleNavigation(data.capabilities.libraryKinds, admin, data);
    expect(entries.some((entry) => entry.path === "/people/rules")).toBe(false);
    expect(entries.some((entry) => entry.path === "/people")).toBe(true);
    expect(routeAllowed({ name: "people", view: "rules" }, admin, data)).toBe(false);
  });

  it("refuses a Settings page whose module is off instead of showing General", () => {
    const data = moduleData(["requests"]);
    expect(routeAllowed({ name: "settings", section: "subtitles" }, admin, data)).toBe(false);
    expect(routeAllowed({ name: "settings", section: "general" }, admin, data)).toBe(true);
    expect(accessDenial({ name: "settings", section: "subtitles" }, admin, data)).toEqual({
      title: "Subtitles is turned off",
      detail: "It is part of the Subtitles module, which this Whydah is not running.",
      fix: { label: "Open Settings → Modules", path: "/settings/modules" },
    });
  });

  it("explains a refused page and names a fix when the person can act", () => {
    expect(accessDenial({ name: "people", view: "members" }, limited, everything).title).toBe("Only administrators can open People");
    expect(accessDenial({ name: "watching", view: "history" }, limited, everything).title).toBe("Only administrators can open Watch history");
    const off = moduleData(["anime", "subtitles"]);
    expect(accessDenial({ name: "people", view: "rules" }, admin, off).fix).toEqual({ label: "Open Settings → Modules", path: "/settings/modules" });
    expect(accessDenial({ name: "requests" }, admin, off).title).toBe("Requests is turned off");
    expect(accessDenial({ name: "requests" }, requestsOnly, off).fix).toBeUndefined();
    expect(accessDenial({ name: "dashboard" }, requestsOnly, everything).title).toBe("Your account doesn't include Today");
    expect(accessDenial({ name: "settings", section: "subtitles" }, limited, everything).title).toBe("Your account doesn't include Settings → Subtitles");
  });
});

describe("active navigation state", () => {
  it("keeps media and music detail pages in their parent sections", () => {
    const movie = allEntries.find((entry) => entry.path === "/movies")!;
    expect(entryActive(movie, { name: "item", kind: "movie", id: "movie-1" })).toBe(true);
    expect(entryActive(movie, { name: "item", kind: "series", id: "series-1" })).toBe(false);
    expect(activeSection({ name: "music-album", id: "album-1" })).toBe("music");
    expect(activeSection({ name: "settings", section: "general" })).toBe("manage");
    expect(activeSection({ name: "watching", view: "history" })).toBe("manage");
    expect(activeSection({ name: "people", view: "rules" })).toBe("people");
  });

  it("lights only the People tab being shown", () => {
    const members = allEntries.find((entry) => entry.path === "/people")!;
    const accounts = allEntries.find((entry) => entry.path === "/people/accounts")!;
    expect(entryActive(members, { name: "people", view: "members" })).toBe(true);
    expect(entryActive(members, { name: "people", view: "accounts" })).toBe(false);
    expect(entryActive(accounts, { name: "people", view: "accounts" })).toBe(true);
  });

  it("names the browser tab after the page", () => {
    expect(routeTitle({ name: "watching", view: "live" })).toBe("Watching");
    expect(routeTitle({ name: "watching", view: "history" })).toBe("Watch history");
    expect(routeTitle({ name: "people", view: "members" })).toBe("People");
    expect(routeTitle({ name: "people", view: "rules" })).toBe("People · Request rules");
    expect(routeTitle({ name: "settings", section: "media" })).toBe("Settings · Media Management");
    expect(routeTitle({ name: "settings" })).toBe("Settings");
    expect(routeTitle({ name: "item", kind: "movie", id: "movie-1" })).toBeNull();
  });
});

describe("context rows", () => {
  it("groups the Operations row into labelled clusters", () => {
    const groups = contextGroups(allEntries, "manage");
    expect(groups.map((group) => group.label)).toEqual(["Downloads", "Acquisition", "Monitor", null]);
    expect(groups[0]!.entries.map((entry) => entry.label)).toEqual(["Torrents", "Usenet"]);
    expect(groups[2]!.entries.map((entry) => entry.label)).toEqual(["Watching", "Activity", "Jobs"]);
    expect(groups[3]!.entries.map((entry) => entry.label)).toEqual(["Subtitles", "Settings"]);
  });

  it("lists the People tabs and skips palette-only pages", () => {
    const groups = contextGroups(allEntries, "people");
    expect(groups).toHaveLength(1);
    expect(groups[0]!.label).toBeNull();
    expect(groups[0]!.entries.map((entry) => entry.path)).toEqual(["/people", "/people/accounts", "/people/rules"]);
    expect(contextGroups(allEntries, "music")[0]!.entries.some((entry) => entry.label === "Now playing")).toBe(false);
  });

  it("adds no row for a section that is a single page", () => {
    expect(contextGroups(allEntries, "today")).toEqual([]);
    expect(contextGroups(allEntries, "requests")).toEqual([]);
    expect(contextGroups(allEntries, "discover")).toEqual([]);
  });
});

describe("mobile bar", () => {
  it("pins the destinations that match what the account does", () => {
    expect(mobileSections(admin)).toEqual(["today", "library", "manage"]);
    expect(mobileSections(limited)).toEqual(["library", "discover", "requests"]);
    expect(mobileSections(requestsOnly)).toEqual(["discover", "requests"]);
  });
});
