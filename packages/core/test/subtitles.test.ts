import { describe, expect, it } from "vitest";
import { subtitleSuffix } from "../src/import/service.js";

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
