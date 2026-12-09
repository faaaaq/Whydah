import { randomBytes, scrypt as scryptCb, timingSafeEqual } from "node:crypto";
import { promisify } from "node:util";

/**
 * Password hashing. Argon2id is preferred (native module, installed on all
 * supported platforms); when the native binding is unavailable — e.g. a
 * pnpm-copied image layout — we fall back to scrypt with parameters that give
 * comparable work factors. Hashes are self-describing so both verify forever.
 *
 * Format: `argon2id$…` (native) or `scrypt$N$r$p$salt$hash` (fallback).
 */
const scrypt = promisify(scryptCb) as (password: string, salt: Buffer, keylen: number, opts: { N: number; r: number; p: number }) => Promise<Buffer>;

// N=2^14 keeps scrypt inside Node's default maxmem (32 MiB) while still being
// a meaningful work factor (~64 MiB for N=2^15 would throw).
const SCRYPT_N = 2 ** 14;
const SCRYPT_R = 8;
const SCRYPT_P = 1;

let argon2Module: { hash: (p: string, o?: unknown) => Promise<string>; verify: (h: string, p: string) => Promise<boolean>; argon2id: number } | null | undefined;

async function argon2(): Promise<typeof argon2Module> {
  if (argon2Module !== undefined) return argon2Module;
  try {
    argon2Module = (await import("argon2")).default as never;
  } catch {
    argon2Module = null;
  }
  return argon2Module;
}

export async function hashPassword(password: string): Promise<string> {
  const a = await argon2();
  if (a) return a.hash(password, { type: a.argon2id });
  const salt = randomBytes(16);
  const hash = await scrypt(password, salt, 64, { N: SCRYPT_N, r: SCRYPT_R, p: SCRYPT_P });
  return `scrypt$${SCRYPT_N}$${SCRYPT_R}$${SCRYPT_P}$${salt.toString("base64")}$${hash.toString("base64")}`;
}

export async function verifyPassword(stored: string, password: string): Promise<boolean> {
  if (stored.startsWith("scrypt$")) {
    const [, n, r, p, saltB64, hashB64] = stored.split("$");
    if (!n || !r || !p || !saltB64 || !hashB64) return false;
    const expected = Buffer.from(hashB64, "base64");
    const actual = await scrypt(password, Buffer.from(saltB64, "base64"), expected.length, { N: Number(n), r: Number(r), p: Number(p) });
    return actual.length === expected.length && timingSafeEqual(actual, expected);
  }
  const a = await argon2();
  if (!a) return false;
  try {
    return await a.verify(stored, password);
  } catch {
    return false;
  }
}

/** True when the stored hash uses the legacy (non-Argon2) scheme. */
export function needsRehash(stored: string): boolean {
  return stored.startsWith("scrypt$");
}
