/** Small HTML/XML helpers shared by native tracker adapters. */

const NAMED: Record<string, string> = {
  amp: "&",
  lt: "<",
  gt: ">",
  quot: '"',
  apos: "'",
  nbsp: " ",
  "#39": "'",
  "#x27": "'",
  "#34": '"',
  "#x2F": "/",
};

export function decodeEntities(value: string): string {
  return value
    .replace(/&(#x?[0-9a-f]+|[a-z]+);/gi, (match, entity: string) => {
      const key = entity.toLowerCase();
      if (key.startsWith("#x")) {
        const code = Number.parseInt(key.slice(2), 16);
        return Number.isFinite(code) ? String.fromCodePoint(code) : match;
      }
      if (key.startsWith("#")) {
        const code = Number.parseInt(key.slice(1), 10);
        return Number.isFinite(code) ? String.fromCodePoint(code) : match;
      }
      return NAMED[key] ?? match;
    });
}

export function stripTags(value: string): string {
  return decodeEntities(value.replace(/<[^>]*>/g, " ")).replace(/\s+/g, " ").trim();
}

/** Extracts the raw text of an element, tolerating CDATA. */
export function xmlText(xml: string, tag: string): string {
  const re = new RegExp(`<${tag}[^>]*>([\\s\\S]*?)</${tag}>`, "i");
  const raw = re.exec(xml)?.[1] ?? "";
  return decodeEntities(raw.replace(/<!\[CDATA\[|\]\]>/g, "").trim());
}

/** Parses "1.4 GiB", "512 MB", "12,3 GB" into bytes (1024-based). */
export function parseSizeToBytes(text: string | undefined | null): number {
  if (!text) return 0;
  const match = /([\d.,]+)\s*([KMGT]?i?B)\b/i.exec(text.replace(/\u00a0/g, " "));
  if (!match) return 0;
  const value = Number(match[1]!.replace(/,/g, "."));
  if (!Number.isFinite(value)) return 0;
  const unit = match[2]!.toUpperCase().replace("I", "");
  const exponent = { B: 0, KB: 1, MB: 2, GB: 3, TB: 4 }[unit] ?? 0;
  return Math.round(value * 1024 ** exponent);
}

/** Absolute URL from a possibly relative href. */
export function absoluteUrl(base: string, href: string): string {
  try {
    return new URL(href, base.endsWith("/") ? base : `${base}/`).toString();
  } catch {
    return href;
  }
}

/** Extracts the info hash from a magnet link (hex or base32). */
export function magnetInfoHash(magnet: string | undefined): string | undefined {
  if (!magnet) return undefined;
  const hex = magnet.match(/xt=urn:btih:([a-f0-9]{40})/i)?.[1];
  if (hex) return hex.toLowerCase();
  const b32 = magnet.match(/xt=urn:btih:([a-z2-7]{32})/i)?.[1];
  if (!b32) return undefined;
  // Base32 → hex for a stable id.
  const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567";
  let bits = "";
  for (const char of b32.toUpperCase()) bits += alphabet.indexOf(char).toString(2).padStart(5, "0");
  let decoded = "";
  for (let i = 0; i + 4 <= bits.length; i += 4) decoded += Number.parseInt(bits.slice(i, i + 4), 2).toString(16);
  return decoded;
}

/** Extracts a magnet link from an href attribute value (already entity-decoded). */
export function decodeMagnet(href: string): string {
  return decodeEntities(href).replace(/&amp;/g, "&");
}
