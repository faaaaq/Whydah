import { describe, expect, it } from "vitest";
import { assertUrlAllowed, buildQuery } from "../src/lib/http.js";
import { SecretBox } from "../src/lib/crypto.js";
import { hashPassword, verifyPassword, needsRehash } from "../src/lib/password.js";

describe("http guards", () => {
  it("blocks private addresses unless explicitly allowed", () => {
    expect(() => assertUrlAllowed("http://127.0.0.1:8080/api", false)).toThrow(/private/);
    expect(() => assertUrlAllowed("http://192.168.1.5/", false)).toThrow(/private/);
    expect(assertUrlAllowed("http://192.168.1.5:8080/api", true).host).toBe("192.168.1.5:8080");
    expect(assertUrlAllowed("https://api.themoviedb.org/3", false).host).toBe("api.themoviedb.org");
  });

  it("rejects non-http protocols", () => {
    expect(() => assertUrlAllowed("file:///etc/passwd", true)).toThrow(/protocol/);
  });

  it("builds query strings skipping empty values", () => {
    // Spaces are %20 (not '+') so APIs that treat '+' literally still match.
    expect(buildQuery({ a: 1, b: undefined, c: "x y" })).toBe("?a=1&c=x%20y");
  });
});

describe("secret box", () => {
  it("round-trips values and detects tampering", () => {
    const box = new SecretBox(SecretBox.generateKey());
    const enc = box.encrypt("super-secret-api-key");
    expect(enc).not.toContain("super-secret");
    expect(box.decrypt(enc)).toBe("super-secret-api-key");
    const tampered = enc.slice(0, -4) + "AAAA";
    expect(() => box.decrypt(tampered)).toThrow();
  });

  it("round-trips JSON settings", () => {
    const box = new SecretBox(SecretBox.generateKey());
    const enc = box.encryptJson({ webhookUrl: "https://example.com/hook", token: "abc" });
    expect(box.decryptJson(enc)).toEqual({ webhookUrl: "https://example.com/hook", token: "abc" });
  });
});

describe("password hashing", () => {
  it("verifies correct passwords and rejects wrong ones", async () => {
    const hash = await hashPassword("correct horse battery staple");
    expect(await verifyPassword(hash, "correct horse battery staple")).toBe(true);
    expect(await verifyPassword(hash, "wrong")).toBe(false);
    expect(needsRehash(hash)).toBe(false);
  });

  it("verifies legacy scrypt hashes", async () => {
    const { scryptSync, randomBytes } = await import("node:crypto");
    const salt = randomBytes(16);
    const key = scryptSync("pw123456", salt, 64, { N: 2 ** 14, r: 8, p: 1 });
    const stored = `scrypt$16384$8$1$${salt.toString("base64")}$${key.toString("base64")}`;
    expect(await verifyPassword(stored, "pw123456")).toBe(true);
    expect(needsRehash(stored)).toBe(true);
  });
});
