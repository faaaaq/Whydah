import { createHash } from "node:crypto";

/**
 * Returns the BitTorrent info hash (SHA-1 of the bencoded `info` dict) for a
 * .torrent file. Private trackers hand Whydah .torrent bytes instead of
 * magnets, so this is how a grab can be matched to the torrent qBittorrent
 * just created. Returns null for malformed input.
 */
export function infoHashFromTorrent(bytes: Uint8Array): string | null {
  const info = findInfoRange(bytes);
  if (!info) return null;
  return createHash("sha1").update(bytes.subarray(info.start, info.end)).digest("hex");
}

/** Locates the raw byte range of the top-level `info` value in a torrent. */
function findInfoRange(bytes: Uint8Array): { start: number; end: number } | null {
  if (bytes[0] !== 0x64 /* d */) return null;
  let pos = 1;
  while (pos < bytes.length && bytes[pos] !== 0x65 /* e */) {
    const key = readString(bytes, pos);
    if (!key) return null;
    pos = key.end;
    const valueStart = pos;
    const valueEnd = skipValue(bytes, pos);
    if (valueEnd < 0) return null;
    if (decodeText(bytes, key.start, key.end) === "info") return { start: valueStart, end: valueEnd };
    pos = valueEnd;
  }
  return null;
}

function readString(bytes: Uint8Array, pos: number): { start: number; end: number } | null {
  let cursor = pos;
  while (cursor < bytes.length && bytes[cursor]! >= 0x30 && bytes[cursor]! <= 0x39) cursor++;
  if (cursor >= bytes.length || bytes[cursor] !== 0x3a /* : */) return null;
  const length = Number(decodeText(bytes, pos, cursor));
  if (!Number.isFinite(length)) return null;
  const start = cursor + 1;
  const end = start + length;
  return end <= bytes.length ? { start, end } : null;
}

/** Skips one bencoded value and returns the position just past it. */
function skipValue(bytes: Uint8Array, pos: number): number {
  const byte = bytes[pos];
  if (byte === 0x69 /* i */) {
    const end = bytes.indexOf(0x65 /* e */, pos + 1);
    return end < 0 ? -1 : end + 1;
  }
  if (byte === 0x6c /* l */ || byte === 0x64 /* d */) {
    let cursor = pos + 1;
    while (cursor < bytes.length && bytes[cursor] !== 0x65) {
      if (byte === 0x64) {
        const key = readString(bytes, cursor);
        if (!key) return -1;
        cursor = key.end;
      }
      cursor = skipValue(bytes, cursor);
      if (cursor < 0) return -1;
    }
    return cursor < bytes.length ? cursor + 1 : -1;
  }
  if (byte !== undefined && byte >= 0x30 && byte <= 0x39) {
    const str = readString(bytes, pos);
    return str ? str.end : -1;
  }
  return -1;
}

function decodeText(bytes: Uint8Array, start: number, end: number): string {
  return new TextDecoder("latin1").decode(bytes.subarray(start, end));
}
