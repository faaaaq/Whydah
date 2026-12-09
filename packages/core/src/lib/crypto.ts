import {
  createCipheriv,
  createDecipheriv,
  randomBytes,
  scryptSync,
  timingSafeEqual,
  createHmac,
  randomUUID,
} from "node:crypto";
import { existsSync, mkdirSync, readFileSync, writeFileSync, chmodSync } from "node:fs";
import { dirname, join } from "node:path";

/**
 * Secret encryption for stored credentials (indexer keys, client passwords,
 * VPN configs, notification tokens). AES-256-GCM with a per-value random IV.
 * Ciphertext format: `v1:<iv b64>:<tag b64>:<data b64>`.
 */

const VERSION = "v1";
const PREFIX = `${VERSION}:`;

export class SecretBox {
  private readonly key: Buffer;

  constructor(keyMaterial: Buffer | string) {
    if (typeof keyMaterial === "string") {
      this.key = Buffer.from(keyMaterial, "base64");
    } else {
      this.key = keyMaterial;
    }
    if (this.key.length !== 32) throw new Error("SecretBox key must be 32 bytes");
  }

  static generateKey(): string {
    return randomBytes(32).toString("base64");
  }

  /**
   * Loads the master key from WHYDAH_SECRET_KEY or a key file in the config
   * directory (created on first run with 0600 permissions).
   */
  static fromEnvOrFile(configDir: string): SecretBox {
    const env = process.env.WHYDAH_SECRET_KEY;
    if (env) {
      const raw = Buffer.from(env, "base64");
      if (raw.length === 32) return new SecretBox(raw);
      // Accept a passphrase too: derive a stable key from it.
      return new SecretBox(scryptSync(env, "whydah-secret-key", 32));
    }
    const file = join(configDir, "secret.key");
    if (!existsSync(file)) {
      mkdirSync(dirname(file), { recursive: true });
      writeFileSync(file, SecretBox.generateKey(), { mode: 0o600 });
      try {
        chmodSync(file, 0o600);
      } catch {
        /* best effort on non-POSIX */
      }
    }
    return new SecretBox(readFileSync(file, "utf8").trim());
  }

  encrypt(plaintext: string): string {
    const iv = randomBytes(12);
    const cipher = createCipheriv("aes-256-gcm", this.key, iv);
    const data = Buffer.concat([cipher.update(plaintext, "utf8"), cipher.final()]);
    const tag = cipher.getAuthTag();
    return [PREFIX + iv.toString("base64"), tag.toString("base64"), data.toString("base64")].join(
      ":",
    );
  }

  decrypt(payload: string | null | undefined): string | null {
    if (!payload) return null;
    const parts = payload.split(":");
    if (parts.length !== 4 || parts[0] !== VERSION) throw new Error("Invalid ciphertext format");
    const iv = Buffer.from(parts[1]!, "base64");
    const tag = Buffer.from(parts[2]!, "base64");
    const data = Buffer.from(parts[3]!, "base64");
    const decipher = createDecipheriv("aes-256-gcm", this.key, iv);
    decipher.setAuthTag(tag);
    return Buffer.concat([decipher.update(data), decipher.final()]).toString("utf8");
  }

  /** Encrypts an object as JSON, or returns null for empty values. */
  encryptJson(value: unknown): string | null {
    if (value === null || value === undefined) return null;
    return this.encrypt(JSON.stringify(value));
  }

  decryptJson<T = unknown>(payload: string | null | undefined): T | null {
    const plain = this.decrypt(payload);
    return plain === null ? null : (JSON.parse(plain) as T);
  }
}

export function safeEqual(a: string, b: string): boolean {
  const ab = Buffer.from(a);
  const bb = Buffer.from(b);
  if (ab.length !== bb.length) return false;
  return timingSafeEqual(ab, bb);
}

export function hmacSha256(secret: string, payload: string): string {
  return createHmac("sha256", secret).update(payload).digest("hex");
}

export function uuid(): string {
  return randomUUID();
}
