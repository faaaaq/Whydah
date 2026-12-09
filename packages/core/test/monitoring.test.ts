import { describe, expect, it } from "vitest";
import { isStillAiringStatus, shouldMonitorImport } from "../src/import/monitoring.js";
import { normalizeSortTitle, sortLetter } from "../src/lib/sort-title.js";

describe("import monitoring", () => {
  it("recognises continuing statuses across providers", () => {
    expect(isStillAiringStatus("Returning Series")).toBe(true);
    expect(isStillAiringStatus("Continuing")).toBe(true);
    expect(isStillAiringStatus("In Production")).toBe(true);
    expect(isStillAiringStatus("Ended")).toBe(false);
    expect(isStillAiringStatus("Canceled")).toBe(false);
  });

  it("monitors only airing series in airing mode", () => {
    expect(shouldMonitorImport({ status: "Returning Series" }, "series", "airing")).toBe(true);
    expect(shouldMonitorImport({ status: "Ended" }, "series", "airing")).toBe(false);
    expect(shouldMonitorImport({ status: "Returning Series" }, "movie", "airing")).toBe(false);
    expect(shouldMonitorImport({ status: "Ended" }, "series", "monitored")).toBe(true);
    expect(shouldMonitorImport({ status: "Returning Series" }, "series", "unmonitored")).toBe(false);
  });
});

describe("sort titles", () => {
  it("ignores leading articles and groups by the following letter", () => {
    expect(normalizeSortTitle("The Adam Project")).toBe("adam project");
    expect(normalizeSortTitle("A Quiet Place")).toBe("quiet place");
    expect(normalizeSortTitle("An American Tail")).toBe("american tail");
    expect(normalizeSortTitle("The")).toBe("the");
    expect(sortLetter("The Adam Project")).toBe("A");
    expect(sortLetter("1917")).toBe("#");
  });
});
