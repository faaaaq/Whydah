import { describe, expect, it } from "vitest";
import { parseTvMazeAirTime } from "../src/metadata/airtimes.js";

describe("TVMaze air times", () => {
  it("reads the network schedule and country timezone", () => {
    expect(
      parseTvMazeAirTime({
        name: "Example Show",
        schedule: { time: "22:00" },
        network: { country: { timezone: "America/New_York" } },
      }),
    ).toEqual({ time: "22:00", timezone: "America/New_York", showName: "Example Show" });
  });

  it("falls back to the web channel timezone for streaming shows", () => {
    expect(
      parseTvMazeAirTime({
        schedule: { time: "03:00" },
        network: null,
        webChannel: { country: { timezone: "Europe/London" } },
      }),
    ).toMatchObject({ time: "03:00", timezone: "Europe/London" });
  });

  it("rejects shows without a usable broadcast schedule", () => {
    expect(parseTvMazeAirTime({ schedule: { time: "" }, network: { country: { timezone: "America/New_York" } } })).toBeNull();
    expect(parseTvMazeAirTime({ schedule: { time: "22:00" }, network: { country: { timezone: "Mars/Olympus" } } })).toBeNull();
    expect(parseTvMazeAirTime(null)).toBeNull();
  });
});
