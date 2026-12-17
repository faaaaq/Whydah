/**
 * Comparison-only normalization for music names. It folds presentation
 * differences (case, accents, punctuation, spacing, reviewed aliases) but is
 * never treated as identity; stored display names are never changed by it.
 */

const UNICODE_EQUIVALENTS: [RegExp, string][] = [
  [/[\u00a0\u1680\u2000-\u200a\u202f\u205f\u3000]/g, " "],
  [/[\u2018\u2019\u201a\u201b\u2032]/g, "'"],
  [/[\u201c\u201d\u201e\u201f\u2033\u00ab\u00bb]/g, '"'],
  [/[\u2010-\u2015\u2212]/g, "-"],
  [/\u2026/g, "..."],
  [/\u2016/g, "|"],
];

const LATIN_FOLDS: Record<string, string> = {
  À: "a", Á: "a", Â: "a", Ã: "a", Ä: "a", Å: "a", Æ: "ae",
  Ç: "c", È: "e", É: "e", Ê: "e", Ë: "e", Ì: "i", Í: "i",
  Î: "i", Ï: "i", Ð: "d", Ñ: "n", Ò: "o", Ó: "o", Ô: "o",
  Õ: "o", Ö: "o", Ø: "o", Ù: "u", Ú: "u", Û: "u", Ü: "u",
  Ý: "y", Þ: "th", ß: "ss",
  à: "a", á: "a", â: "a", ã: "a", ä: "a", å: "a", æ: "ae",
  ç: "c", è: "e", é: "e", ê: "e", ë: "e", ì: "i", í: "i",
  î: "i", ï: "i", ð: "d", ñ: "n", ò: "o", ó: "o", ô: "o",
  õ: "o", ö: "o", ø: "o", ù: "u", ú: "u", û: "u", ü: "u",
  ý: "y", þ: "th", ÿ: "y",
  Ā: "a", ā: "a", Ă: "a", ă: "a", Ą: "a", ą: "a",
  Ć: "c", ć: "c", Ĉ: "c", ĉ: "c", Ċ: "c", ċ: "c", Č: "c", č: "c",
  Ď: "d", ď: "d", Đ: "d", đ: "d",
  Ē: "e", ē: "e", Ĕ: "e", ĕ: "e", Ė: "e", ė: "e",
  Ę: "e", ę: "e", Ě: "e", ě: "e",
  Ĝ: "g", ĝ: "g", Ğ: "g", ğ: "g", Ġ: "g", ġ: "g", Ģ: "g", ģ: "g",
  Ĥ: "h", ĥ: "h", Ħ: "h", ħ: "h",
  Ĩ: "i", ĩ: "i", Ī: "i", ī: "i", Ĭ: "i", ĭ: "i",
  Į: "i", į: "i", İ: "i", ı: "i",
  Ĳ: "ij", ĳ: "ij", Ĵ: "j", ĵ: "j", Ķ: "k", ķ: "k",
  Ĺ: "l", ĺ: "l", Ļ: "l", ļ: "l", Ľ: "l", ľ: "l",
  Ŀ: "l", ŀ: "l", Ł: "l", ł: "l",
  Ń: "n", ń: "n", Ņ: "n", ņ: "n", Ň: "n", ň: "n",
  ŉ: "n", Ŋ: "n", ŋ: "n",
  Ō: "o", ō: "o", Ŏ: "o", ŏ: "o", Ő: "o", ő: "o",
  Œ: "oe", œ: "oe",
  Ŕ: "r", ŕ: "r", Ŗ: "r", ŗ: "r", Ř: "r", ř: "r",
  Ś: "s", ś: "s", Ŝ: "s", ŝ: "s", Ş: "s", ş: "s", Š: "s", š: "s",
  Ţ: "t", ţ: "t", Ť: "t", ť: "t", Ŧ: "t", ŧ: "t",
  Ũ: "u", ũ: "u", Ū: "u", ū: "u", Ŭ: "u", ŭ: "u",
  Ů: "u", ů: "u", Ű: "u", ű: "u", Ų: "u", ų: "u",
  Ŵ: "w", ŵ: "w", Ŷ: "y", ŷ: "y", Ÿ: "y",
  Ź: "z", ź: "z", Ż: "z", ż: "z", Ž: "z", ž: "z",
  Ș: "s", ș: "s", Ț: "t", ț: "t",
};

const TITLE_WORD_SYNONYMS: Record<string, string> = { pt: "part", vol: "volume" };

const EDITION_MARKERS = [
  "deluxe", "remaster", "expanded", "edition", "explicit", "anniversary",
  "bonus", "reissue", "special", "collector", "mono", "stereo",
];

export function normalizeMatchName(value: string): string {
  let text = value ?? "";
  for (const [pattern, replacement] of UNICODE_EQUIVALENTS) text = text.replace(pattern, replacement);
  let out = "";
  for (const ch of text) {
    const fold = LATIN_FOLDS[ch];
    if (fold) {
      out += fold;
      continue;
    }
    // Combining marks (NFD accents)
    if (/\p{Mn}/u.test(ch)) continue;
    if (ch === "&") out += " and ";
    else if (/[\p{L}\p{N}]/u.test(ch)) out += ch.toLowerCase();
    else out += " ";
  }
  const words = out.split(/\s+/).filter(Boolean);
  for (let i = 0; i < words.length; i++) {
    const w = words[i]!;
    if (w === "and" || w === "n") continue;
    const syn = TITLE_WORD_SYNONYMS[w];
    if (syn) words[i] = syn;
  }
  return words.join(" ");
}

export function compactMatchName(value: string): string {
  return normalizeMatchName(value).replace(/\s+/g, "");
}

export function matchNameEqual(left: string, right: string): boolean {
  const l = normalizeMatchName(left);
  const r = normalizeMatchName(right);
  if (!l || !r) return false;
  return l === r || compactMatchName(l) === compactMatchName(r);
}

function hasEditionMarker(note: string): boolean {
  const key = normalizeMatchName(note);
  return EDITION_MARKERS.some((marker) => key.includes(marker));
}

export function stripTrailingEditionNote(value: string): { value: string; stripped: boolean } {
  const trimmed = value.trim();
  for (const [open, close] of [["(", ")"], ["[", "]"]] as const) {
    if (trimmed.endsWith(close)) {
      const index = trimmed.lastIndexOf(open);
      if (index > 0 && hasEditionMarker(trimmed.slice(index))) {
        return { value: trimmed.slice(0, index).trim(), stripped: true };
      }
    }
  }
  const dash = trimmed.lastIndexOf(" - ");
  if (dash > 0 && hasEditionMarker(trimmed.slice(dash + 3))) {
    return { value: trimmed.slice(0, dash).trim(), stripped: true };
  }
  return { value: trimmed, stripped: false };
}

export function editionlessTitleKey(value: string): string {
  let current = value;
  let stripped = false;
  for (;;) {
    const next = stripTrailingEditionNote(current);
    if (!next.stripped) break;
    current = next.value;
    stripped = true;
  }
  return stripped ? normalizeMatchName(current) : "";
}

export function isVariousArtistsKey(name: string): boolean {
  return name === "various artists" || name === "various" || name === "v a";
}

export interface ArtistAliasGroup {
  key: string;
  displayName: string;
  names: string[];
}

export const DEFAULT_ARTIST_ALIAS_GROUPS: ArtistAliasGroup[] = [
  { key: "anybody killa", displayName: "Anybody Killa", names: ["ABK", "Anybody Killa"] },
  {
    key: "hed planet earth",
    displayName: "(hed) Planet Earth",
    names: ["(hed) p.e.", "(hed)p.e.", "(hed) pe", "(hed) Planet Earth"],
  },
];

export function reviewedArtistAlias(
  value: string,
  groups: readonly ArtistAliasGroup[] = DEFAULT_ARTIST_ALIAS_GROUPS,
): ArtistAliasGroup | undefined {
  const name = normalizeMatchName(value);
  for (const group of groups) {
    for (const candidate of group.names) {
      if (name === normalizeMatchName(candidate)) return group;
    }
  }
  return undefined;
}

export function normalizeArtistName(
  value: string,
  aliasGroups: readonly ArtistAliasGroup[] = DEFAULT_ARTIST_ALIAS_GROUPS,
): string {
  const name = normalizeMatchName(value);
  if (isVariousArtistsKey(name)) return "various artists";
  const group = reviewedArtistAlias(value, aliasGroups);
  return group ? group.key : name;
}

export function trimArticle(name: string): string {
  const trimmed = name.startsWith("the ") ? name.slice(4) : name;
  return !trimmed || trimmed === "the" ? name : trimmed;
}

export function artistNamesEqual(
  left: string,
  right: string,
  aliasGroups: readonly ArtistAliasGroup[] = DEFAULT_ARTIST_ALIAS_GROUPS,
): boolean {
  const l = normalizeArtistName(left, aliasGroups);
  const r = normalizeArtistName(right, aliasGroups);
  if (!l || !r) return false;
  if (l === r) return true;
  if (l === "various artists" || r === "various artists") return false;
  return trimArticle(l) === trimArticle(r);
}

export function artistGroupKey(
  value: string,
  aliasGroups: readonly ArtistAliasGroup[] = DEFAULT_ARTIST_ALIAS_GROUPS,
): string {
  const name = normalizeArtistName(value, aliasGroups);
  return name === "various artists" ? name : trimArticle(name);
}

/** Returns the primary artist name before a featured credit. */
export function primaryArtistName(value: string): string | undefined {
  const words = value.split(/\s+/).filter(Boolean);
  for (let i = 1; i < words.length; i++) {
    const word = words[i]!.toLowerCase().replace(/^\.+|\.+$/g, "");
    if (word === "feat" || word === "ft" || word === "featuring") {
      const primary = words.slice(0, i).join(" ");
      if (normalizeMatchName(primary)) return primary;
    }
  }
  return undefined;
}

/** Stable small hash for deterministic local-row identifiers. */
export function stableHash(value: string): string {
  // FNV-1a 64-bit in BigInt, hex output; deterministic across processes.
  let hash = 0xcbf29ce484222325n;
  const prime = 0x100000001b3n;
  const bytes = new TextEncoder().encode(value);
  for (const byte of bytes) {
    hash ^= BigInt(byte);
    hash = (hash * prime) & 0xffffffffffffffffn;
  }
  return hash.toString(16).padStart(16, "0");
}

export function localArtistId(artistName: string, aliasGroups?: readonly ArtistAliasGroup[]): string {
  return `local-artist:${stableHash(artistGroupKey(artistName, aliasGroups))}`;
}

export function localAlbumId(artistName: string, albumTitle: string, aliasGroups?: readonly ArtistAliasGroup[]): string {
  const key = `${artistGroupKey(artistName, aliasGroups)}|${normalizeMatchName(albumTitle)}`;
  return `local-album:${stableHash(key)}`;
}

export function localTrackId(artistName: string, albumTitle: string, disc: number, number: number, title: string): string {
  const key = `${artistGroupKey(artistName)}|${normalizeMatchName(albumTitle)}|${disc}|${number}|${normalizeMatchName(title)}`;
  return `local-track:${stableHash(key)}`;
}

export function isGenuineMusicBrainzId(value: string | null | undefined): boolean {
  if (!value) return false;
  return /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(value.trim());
}
