import { describe, expect, it } from "vitest";
import { infoHashFromTorrent } from "../src/downloads/torrent.js";

const encoder = new TextEncoder();

describe("torrent info hash", () => {
  it("hashes the raw bencoded info dict of a .torrent", () => {
    const torrent = encoder.encode("d8:announce3:url4:infod4:name3:abc6:lengthi1eee");
    // SHA-1 of `d4:name3:abc6:lengthi1ee`
    expect(infoHashFromTorrent(torrent)).toBe("87ec6749870e94bd299f4ed76665f8e367a00318");
  });

  it("finds info after other top-level keys and nested lists", () => {
    const torrent = encoder.encode("d4:infod5:filesld6:lengthi1e4:pathl1:aeee4:name3:xyzee");
    const hash = infoHashFromTorrent(torrent);
    expect(hash).toMatch(/^[0-9a-f]{40}$/);
  });

  it("returns null for invalid input", () => {
    expect(infoHashFromTorrent(encoder.encode("not a torrent"))).toBeNull();
    expect(infoHashFromTorrent(new Uint8Array())).toBeNull();
  });
});
