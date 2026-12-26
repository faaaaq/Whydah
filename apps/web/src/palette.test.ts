import { describe, expect, it } from "vitest";
import { FALLBACK_MODULES, type ModulesResponse } from "./modules.js";
import { visibleNavigation } from "./navigation.js";
import { highlight, paletteDestinations, searchPalette } from "./palette.js";
import { SETTINGS_SECTIONS, settingsGroupLabel } from "./settings-sections.js";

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

const everything = moduleData(["anime", "playback", "requests", "subtitles", "music", "music-server"]);
const admin = { role: "admin" } as const;
const nav = visibleNavigation(everything.capabilities.libraryKinds, admin, everything);
const items = paletteDestinations(nav.entries, SETTINGS_SECTIONS);
const labels = (query: string, limit = 6) => searchPalette(items, query, limit).map((match) => match.item.label);

describe("palette destinations", () => {
  it("lists every page and every Settings section, each under its group", () => {
    for (const section of SETTINGS_SECTIONS) {
      const item = items.find((candidate) => candidate.id === `settings:${section.id}`);
      expect(item, section.id).toMatchObject({ label: section.label, path: `/settings/${section.id}`, group: `Settings · ${settingsGroupLabel(section.group)}` });
    }
    expect(items.find((item) => item.label === "Servers")).toMatchObject({ group: "Watching", path: "/watching/servers" });
    expect(items.find((item) => item.label === "Media accounts")).toMatchObject({ group: "People", path: "/people/accounts" });
  });
});

describe("palette matching", () => {
  it("finds Members by the old word for them", () => {
    expect(labels("users")[0]).toBe("Members");
    expect(labels("user")[0]).toBe("Members");
    expect(labels("invite")[0]).toBe("Members");
    expect(labels("api key")[0]).toBe("Members");
  });

  it("answers a server name with everything that touches it", () => {
    const plex = labels("plex", 8);
    expect(plex).toContain("Media accounts");
    expect(plex).toContain("Servers");
    expect(plex).toContain("Media Servers");
  });

  it("lets a Settings section be named with or without the word settings", () => {
    expect(labels("quality")[0]).toBe("Quality");
    expect(labels("settings quality")[0]).toBe("Quality");
    expect(labels("vpn")[0]).toBe("VPN");
    // A person's own Discord alerts live on Requests; the shared providers live in Settings.
    expect(labels("discord", 4)).toEqual(expect.arrayContaining(["Requests", "Notifications"]));
    expect(labels("notification")[0]).toBe("Notifications");
    expect(labels("rename")).toContain("Import & Migration");
    expect(labels("sonarr")).toContain("Import & Migration");
  });

  it("matches a fuzzy spelling and a word of a longer name", () => {
    expect(labels("qulty")[0]).toBe("Quality");
    expect(labels("stat")).toContain("Statistics");
    expect(labels("watched")).toContain("Watch history");
    expect(labels("now playing")).toContain("Now playing");
  });

  it("relaxes to any word when no page matches all of them", () => {
    expect(labels("settings users")).toContain("Members");
    expect(labels("settings users")).toContain("Settings");
    expect(labels("settings users")).not.toContain("Storage");
  });

  it("returns nothing for gibberish and keeps the navigation's order for an empty query", () => {
    expect(searchPalette(items, "zzzzqq", 5)).toEqual([]);
    expect(labels("", 3)).toEqual(["Today", "Movies", "TV Shows"]);
    expect(searchPalette(items, "settings", 2)).toHaveLength(2);
  });
});

describe("palette highlighting", () => {
  it("splits a label into plain and matched runs", () => {
    expect(highlight("Media accounts", [0, 1])).toEqual([
      { text: "Me", hit: true },
      { text: "dia accounts", hit: false },
    ]);
    expect(highlight("Quality", [])).toEqual([{ text: "Quality", hit: false }]);
  });
});
