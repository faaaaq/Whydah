import { describe, expect, it } from "vitest";
import { moduleAvailability, MODULE_MANIFEST } from "../src/modules/manifest.js";
import { ModuleRegistry } from "../src/modules/registry.js";

describe("music module manifest", () => {
  it("declares music and music-server as optional feature modules", () => {
    const music = MODULE_MANIFEST.find((entry) => entry.id === "music");
    const server = MODULE_MANIFEST.find((entry) => entry.id === "music-server");
    expect(music).toMatchObject({ kind: "feature", dependsOn: ["core"], defaultEnabled: false });
    expect(server).toMatchObject({ kind: "feature", dependsOn: ["core", "music"], defaultEnabled: false });
    const availability = moduleAvailability({});
    expect(availability.music).toBe(true);
    expect(availability["music-server"]).toBe(true);
  });

  it("keeps music-server disabled with Requires Music until music is enabled", () => {
    const registry = ModuleRegistry.resolve({
      available: moduleAvailability({}),
      requested: "all",
      overrides: { "music-server": true },
    });
    expect(registry.isEnabled("music")).toBe(false);
    const server = registry.state("music-server");
    expect(server?.enabled).toBe(false);
    expect(server?.reason).toBe("Requires Music");

    const enabled = ModuleRegistry.resolve({
      available: moduleAvailability({}),
      requested: "all",
      overrides: { music: true, "music-server": true },
    });
    expect(enabled.isEnabled("music-server")).toBe(true);
  });

  it("honors the allowlist for both modules", () => {
    const registry = ModuleRegistry.resolve({
      available: moduleAvailability({}),
      requested: "core,music",
      overrides: {},
    });
    expect(registry.isEnabled("music")).toBe(true);
    expect(registry.isEnabled("music-server")).toBe(false);
  });
});
