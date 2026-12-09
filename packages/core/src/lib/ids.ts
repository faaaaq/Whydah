import { createHash, randomBytes } from "node:crypto";

const ALPHABET = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"; // Crockford base32
const TIME_LEN = 10;
const RANDOM_LEN = 16;

let lastTime = 0;
let lastRandom: number[] = [];

function randomChars(len: number): number[] {
  const bytes = randomBytes(len);
  const out = new Array<number>(len);
  for (let i = 0; i < len; i++) out[i] = bytes[i]! & 31;
  return out;
}

/** Monotonic ULID: sortable by creation time, collision-safe within a process. */
export function ulid(now = Date.now()): string {
  let time = now;
  let rand: number[];
  if (time === lastTime) {
    rand = lastRandom.slice();
    for (let i = rand.length - 1; i >= 0; i--) {
      if (rand[i]! < 31) {
        rand[i]!++;
        break;
      }
      rand[i] = 0;
    }
  } else {
    rand = randomChars(RANDOM_LEN);
  }
  lastTime = time;
  lastRandom = rand;

  let ts = "";
  for (let i = TIME_LEN - 1; i >= 0; i--) {
    ts = ALPHABET[time % 32]! + ts;
    time = Math.floor(time / 32);
  }
  return ts + rand.map((n) => ALPHABET[n]).join("");
}

export function token(bytes = 32): string {
  return randomBytes(bytes).toString("base64url");
}

export function sha256Hex(input: string): string {
  return createHash("sha256").update(input).digest("hex");
}
