import { describe, expect, it } from "vitest";
import { subtitleSuffix } from "../src/import/service.js";
import { SubtitleService } from "../src/subtitles/service.js";
import type { SubtitleProviderAdapter } from "../src/subtitles/providers.js";

function fakeAdapter(id: string): SubtitleProviderAdapter {
  return {
    id,
    name: id,
    search: async () => [],
    download: async () => { throw new Error("not used"); },
    test: async () => undefined,
  };
}

describe("subtitle provider configuration", () => {
  it("replaces and clears adapters without duplicate registration", () => {
    const service = new SubtitleService({});
    service.registerAdapter(fakeAdapter("opensubtitles"));
    service.registerAdapter(fakeAdapter("opensubtitles"));
    expect(service.listProviders()).toEqual([{ id: "opensubtitles", name: "opensubtitles", enabled: true }]);

    service.replaceAdapters([fakeAdapter("custom")]);
    expect(service.listProviders()).toEqual([{ id: "custom", name: "custom", enabled: true }]);

    service.clearAdapters();
    expect(service.listProviders()).toEqual([]);
  });
});

describe("subtitle sidecar naming", () => {
  it("adds ISO-639-1 language suffixes", () => {
    expect(subtitleSuffix("Show.S01E01.eng.ass", "Show.S01E01")).toBe(".en.ass");
    expect(subtitleSuffix("Show.S01E01.en.srt", "Show.S01E01")).toBe(".en.srt");
    expect(subtitleSuffix("Show.S01E01.jpn.forced.srt", "Show.S01E01")).toBe(".ja.forced.srt");
    expect(subtitleSuffix("Show.S01E01.srt", "Show.S01E01")).toBe(".srt");
  });

  it("keeps known flags and ignores unrelated files", () => {
    expect(subtitleSuffix("Show.S01E01.eng.sdh.ass", "Show.S01E01")).toBe(".en.sdh.ass");
    expect(subtitleSuffix("Other.S01E01.en.srt", "Show.S01E01")).toBeNull();
    expect(subtitleSuffix("Show.S01E01.1080p.mkv", "Show.S01E01")).toBeNull();
  });
});
