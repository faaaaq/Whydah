import { describe, expect, it } from "vitest";
import { classifyTrackerPrivacy, hasPrivateTrackerToken, isPublicTrackerUrl, trackerHost } from "../src/downloads/tracker-kind.js";

describe("tracker classification", () => {
  it("recognises common public trackers", () => {
    expect(isPublicTrackerUrl("http://nyaa.tracker.wf:7777/announce")).toBe(true);
    expect(isPublicTrackerUrl("udp://open.demonii.com:1337/announce")).toBe(true);
    expect(isPublicTrackerUrl("https://tracker.opentrackr.org:443/announce")).toBe(true);
    expect(classifyTrackerPrivacy("https://tracker.nekobt.to/api/tracker/public/announce")).toBe("public");
    expect(isPublicTrackerUrl("https://unknown-tracker.example/api/tracker/public/announce")).toBe(true);
  });
  it("does not treat a passkey URL as public just because the path says public", () => {
    expect(classifyTrackerPrivacy("https://unknown-tracker.example/public/27e03ef4d947bb29ab6aed75c1c945e3/announce")).toBe("private");
  });
  it("treats private tracker hosts as private", () => {
    expect(isPublicTrackerUrl("https://iptorrents.com/announce")).toBe(false);
    expect(isPublicTrackerUrl("https://tracker.example-private.net/announce")).toBe(false);
  });
  it("extracts hosts safely", () => {
    expect(trackerHost("http://nyaa.tracker.wf:7777/announce")).toBe("nyaa.tracker.wf");
    expect(trackerHost("not a url")).toBeNull();
  });
  it("never classifies a missing/unknown tracker as public", () => {
    // qBittorrent's `tracker` field is empty while nothing is in working
    // status (e.g. right after a restart). That must not mean "public".
    expect(classifyTrackerPrivacy(undefined)).toBe("unknown");
    expect(classifyTrackerPrivacy("")).toBe("unknown");
    expect(classifyTrackerPrivacy("not a url")).toBe("unknown");
    expect(classifyTrackerPrivacy("https://tracker.example-private.net/announce")).toBe("private");
    expect(classifyTrackerPrivacy("http://nyaa.tracker.wf:7777/announce")).toBe("public");
  });
  it("detects passkeys even on generic announce hosts", () => {
    // IPTorrents announces through hosts that also appear in public tracker
    // lists, but the per-user passkey proves the torrent is private.
    expect(hasPrivateTrackerToken("https://localhost.stackoverflow.tech/27e03ef4d947bb29ab6aed75c1c945e3/announce")).toBe(true);
    expect(hasPrivateTrackerToken("https://ssl.empirehost.me/27e03ef4d947bb29ab6aed75c1c945e3/announce")).toBe(true);
    expect(hasPrivateTrackerToken("https://tracker.example.com/announce?passkey=abcdef")).toBe(true);
    expect(hasPrivateTrackerToken("http://nyaa.tracker.wf:7777/announce")).toBe(false);
    expect(classifyTrackerPrivacy("https://localhost.stackoverflow.tech/27e03ef4d947bb29ab6aed75c1c945e3/announce")).toBe("private");
  });
});
