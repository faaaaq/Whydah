import { describe, expect, it } from "vitest";
import { animeAudioVerdict } from "../src/import/audio.js";

const dualName = [{ language: "ja", source: "title" as const, confidence: "likely" as const }, { language: "en", source: "title" as const, confidence: "likely" as const }];

describe("anime audio verification at import", () => {
  it("rejects a name-only dual release whose real tracks are Japanese-only", () => {
    const verdict = animeAudioVerdict(["ja"], dualName, { policy: "english-dub-or-dual", allowUnverified: false }, "Show S01E01 Dual Audio");
    expect(verdict.satisfied).toBe(false);
  });

  it("accepts real English + Japanese tracks", () => {
    const verdict = animeAudioVerdict(["ja", "en"], [], { policy: "english-dub-or-dual", allowUnverified: false });
    expect(verdict.satisfied).toBe(true);
  });

  it("falls back to release-name evidence when the file has no language tags", () => {
    const verdict = animeAudioVerdict([], dualName, { policy: "english-dub-or-dual", allowUnverified: false }, "Show Dual Audio");
    expect(verdict.satisfied).toBe(true);
  });
});
