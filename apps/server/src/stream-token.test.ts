import { describe, expect, it } from "vitest";
import { SecretBox } from "@whydah/core";
import { createMusicStreamToken, isMusicMediaPath, readMusicStreamToken } from "./stream-token.js";

const secrets = new SecretBox(SecretBox.generateKey());
const session = "session-token-0123456789abcdef";

describe("music stream tokens", () => {
  it("round-trips an encrypted session reference", () => {
    const issued = createMusicStreamToken(secrets, session, 1_000, 5_000);
    expect(issued.expiresAt).toBe(6_000);
    expect(issued.token).not.toContain(session);
    expect(readMusicStreamToken(secrets, issued.token, 2_000)).toEqual({ session, expiresAt: 6_000 });
  });

  it("rejects expired, tampered, malformed, and wrongly-keyed tokens", () => {
    const issued = createMusicStreamToken(secrets, session, 1_000, 5_000);
    expect(readMusicStreamToken(secrets, issued.token, 6_001)).toBeNull();
    const tampered = `${issued.token.slice(0, 12)}${issued.token[12] === "A" ? "B" : "A"}${issued.token.slice(13)}`;
    expect(readMusicStreamToken(secrets, tampered, 2_000)).toBeNull();
    expect(readMusicStreamToken(secrets, "not-a-token", 2_000)).toBeNull();
    expect(readMusicStreamToken(secrets, null, 2_000)).toBeNull();
    expect(readMusicStreamToken(new SecretBox(SecretBox.generateKey()), issued.token, 2_000)).toBeNull();
  });

  it("only authorizes music stream and music artwork GET paths", () => {
    expect(isMusicMediaPath("/api/v1/music/files/01ABC/stream")).toBe(true);
    expect(isMusicMediaPath("/api/v1/music/files/01ABC/export")).toBe(true);
    expect(isMusicMediaPath("/api/v1/music/albums/01ABC/cover")).toBe(true);
    expect(isMusicMediaPath("/api/v1/music/artists/01ABC/image")).toBe(true);
    expect(isMusicMediaPath("/api/v1/library")).toBe(false);
    expect(isMusicMediaPath("/api/v1/music/albums/01ABC")).toBe(false);
  });
});
