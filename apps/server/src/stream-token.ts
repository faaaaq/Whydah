import type { SecretBox } from "@whydah/core";

const PURPOSE = "music-stream";
export const MUSIC_STREAM_TOKEN_TTL_MS = 12 * 60 * 60 * 1000;

interface StreamTokenPayload {
  v: 1;
  purpose: typeof PURPOSE;
  exp: number;
  session: string;
}

export function isMusicMediaPath(path: string): boolean {
  return (
    /^\/api\/v1\/music\/files\/[^/]+\/stream$/.test(path) ||
    /^\/api\/v1\/music\/files\/[^/]+\/export$/.test(path) ||
    /^\/api\/v1\/music\/albums\/[^/]+\/cover$/.test(path) ||
    /^\/api\/v1\/music\/artists\/[^/]+\/image$/.test(path)
  );
}

/**
 * Music streams are loaded by <audio>, which cannot attach the fallback
 * x-whydah-session header used by embedded browsers. The token encrypts the
 * session reference so a URL can authorize only music streaming without
 * exposing the session token itself.
 */
export function createMusicStreamToken(
  secrets: SecretBox,
  sessionToken: string,
  now = Date.now(),
  ttlMs = MUSIC_STREAM_TOKEN_TTL_MS,
): { token: string; expiresAt: number } {
  const expiresAt = now + ttlMs;
  const payload: StreamTokenPayload = { v: 1, purpose: PURPOSE, exp: expiresAt, session: sessionToken };
  const ciphertext = secrets.encrypt(JSON.stringify(payload));
  return { token: Buffer.from(ciphertext, "utf8").toString("base64url"), expiresAt };
}

export function readMusicStreamToken(
  secrets: SecretBox,
  token: string | null | undefined,
  now = Date.now(),
): { session: string; expiresAt: number } | null {
  if (!token || token.length > 2048) return null;
  try {
    const ciphertext = Buffer.from(token, "base64url").toString("utf8");
    const plain = secrets.decrypt(ciphertext);
    if (!plain) return null;
    const payload = JSON.parse(plain) as Partial<StreamTokenPayload>;
    if (payload.v !== 1 || payload.purpose !== PURPOSE) return null;
    if (typeof payload.exp !== "number" || payload.exp <= now) return null;
    if (typeof payload.session !== "string" || payload.session.length < 16) return null;
    return { session: payload.session, expiresAt: payload.exp };
  } catch {
    return null;
  }
}
