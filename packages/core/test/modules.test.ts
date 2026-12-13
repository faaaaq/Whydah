import { describe, expect, it } from "vitest";
import { ModuleRegistry } from "../src/modules/registry.js";
import { moduleAvailability } from "../src/modules/manifest.js";
import { libraryKindsForModules } from "../src/modules/kinds.js";

const allAvailable = { core: true, "embedded-engines": true, vpn: true, anime: true, playback: true };

describe("module registry", () => {
  it("enables every available module by default", () => {
    const modules = ModuleRegistry.resolve({ available: allAvailable });
    expect(modules.enabled().map((module) => module.id)).toEqual(["core", "embedded-engines", "vpn", "anime", "playback"]);
    expect(modules.libraryKindIds()).toEqual(["movie", "series", "anime"]);
  });

  it("keeps non-core modules opt-in in the base profile", () => {
    const modules = ModuleRegistry.resolve({ available: allAvailable, baseDefaults: true });
    expect(modules.enabled().map((module) => module.id)).toEqual(["core"]);
    expect(modules.libraryKindIds()).toEqual(["movie", "series"]);
    expect(modules.state("anime")?.reason).toMatch(/base profile/);
  });

  it("lets a base install opt into a feature module", () => {
    const modules = ModuleRegistry.resolve({
      available: allAvailable,
      baseDefaults: true,
      overrides: { anime: true, playback: true },
    });
    expect(modules.isEnabled("anime")).toBe(true);
    expect(modules.isEnabled("playback")).toBe(true);
    expect(modules.libraryKindIds()).toEqual(["movie", "series", "anime"]);
  });

  it("keeps playback tracking optional without affecting library kinds", () => {
    const modules = ModuleRegistry.resolve({ available: allAvailable, overrides: { playback: false } });
    expect(modules.isEnabled("playback")).toBe(false);
    expect(modules.state("playback")?.reason).toBeNull();
    expect(modules.libraryKindIds()).toEqual(["movie", "series", "anime"]);
  });

  it("leaves an off-by-default module to the Settings toggle without a hint", () => {
    const modules = ModuleRegistry.resolve({ available: { ...allAvailable, subtitles: true } });
    expect(modules.isEnabled("subtitles")).toBe(false);
    expect(modules.state("subtitles")?.reason).toBeNull();
  });

  it("honors an explicit WHYDAH_MODULES allowlist", () => {
    const modules = ModuleRegistry.resolve({ available: allAvailable, requested: "core,anime" });
    expect(modules.enabled().map((module) => module.id)).toEqual(["core", "anime"]);
    expect(modules.state("embedded-engines")?.reason).toMatch(/WHYDAH_MODULES/);
  });

  it("disables dependents when their dependency is unavailable", () => {
    const modules = ModuleRegistry.resolve({
      available: { core: true, "embedded-engines": false, vpn: true, anime: true },
    });
    expect(modules.isEnabled("vpn")).toBe(false);
    expect(modules.state("vpn")?.reason).toMatch(/Embedded download engines/);
  });

  it("lets settings disable a module but not an absent one", () => {
    const modules = ModuleRegistry.resolve({
      available: { core: true, "embedded-engines": false, vpn: false, anime: true },
      overrides: { anime: false, "embedded-engines": true },
    });
    expect(modules.isEnabled("anime")).toBe(false);
    expect(modules.isEnabled("embedded-engines")).toBe(false);
    expect(modules.state("embedded-engines")?.reason).toMatch(/deployment/);
  });

  it("detects deployment availability from environment flags", () => {
    expect(moduleAvailability({})).toMatchObject({ core: true, "embedded-engines": false, vpn: false, anime: true, playback: true });
    expect(
      moduleAvailability({
        WHYDAH_EMBEDDED_ENGINES: "1",
        WHYDAH_VPN_EMBEDDED: "1",
        WHYDAH_VPN_CONTROL_URL: "http://127.0.0.1:8099",
        WHYDAH_VPN_CONTROL_TOKEN: "token",
      }),
    ).toMatchObject({ "embedded-engines": true, vpn: true });
  });

  it("filters library kinds by their owning module", () => {
    const kinds = libraryKindsForModules((id) => id === "core");
    expect(kinds.map((kind) => kind.id)).toEqual(["movie", "series"]);
  });
});
