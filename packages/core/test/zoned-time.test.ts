import { describe, expect, it } from "vitest";
import { isValidTimeZone, zonedWallTimeToUtc } from "../src/lib/zoned-time.js";

describe("zoned wall time", () => {
  it("applies standard and daylight offsets", () => {
    // 22:00 in New York is 03:00 UTC during EST and 02:00 UTC during EDT.
    expect(zonedWallTimeToUtc(Date.UTC(2026, 0, 6), "22:00", "America/New_York")).toBe(Date.UTC(2026, 0, 7, 3));
    expect(zonedWallTimeToUtc(Date.UTC(2026, 6, 6), "22:00", "America/New_York")).toBe(Date.UTC(2026, 6, 7, 2));
  });

  it("handles half-hour and whole-hour eastern zones", () => {
    expect(zonedWallTimeToUtc(Date.UTC(2026, 0, 6), "22:00", "Asia/Kolkata")).toBe(Date.UTC(2026, 0, 6, 16, 30));
    expect(zonedWallTimeToUtc(Date.UTC(2026, 0, 6), "22:00", "Asia/Tokyo")).toBe(Date.UTC(2026, 0, 6, 13));
  });

  it("rejects malformed times and unknown zones", () => {
    expect(zonedWallTimeToUtc(Date.UTC(2026, 0, 6), "25:00", "America/New_York")).toBeNull();
    expect(zonedWallTimeToUtc(Date.UTC(2026, 0, 6), "22:00", "Mars/Olympus_Mons")).toBeNull();
    expect(isValidTimeZone("Europe/London")).toBe(true);
    expect(isValidTimeZone("Not/AZone")).toBe(false);
  });
});
