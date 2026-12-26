import type { NavEntry, NavSection } from "./navigation.js";
import { settingsGroupLabel, type SettingsSection } from "./settings-sections.js";

/** One row of the command palette: a page to open or an action to run. */
export interface PaletteItem {
  id: string;
  label: string;
  /** Group name shown on the row, e.g. "People" or "Settings · Library". */
  group: string;
  /** Words that also find this item. */
  keywords: string[];
  /** A page to open. */
  path?: string;
  /** Work to run instead of opening a page. */
  run?: () => void;
}

export interface PaletteMatch {
  item: PaletteItem;
  score: number;
  /** Positions of the matched characters in `label`, for highlighting. */
  indices: number[];
  /** The keyword that matched when the label itself did not. */
  keyword?: string;
}

const SECTION_GROUP: Record<NavSection, string> = {
  today: "Today",
  library: "Library",
  calendar: "Calendar",
  discover: "Browse",
  requests: "Requests",
  music: "Music",
  people: "People",
  manage: "Operations",
};

/**
 * Everything the palette can open: every visible navigation entry plus every
 * Settings section. Pages that are tabs of another page ("Servers") are listed
 * under their parent's name.
 */
export function paletteDestinations(entries: NavEntry[], sections: SettingsSection[]): PaletteItem[] {
  const groupFor = (entry: NavEntry): string => {
    if (entry.paletteOnly) {
      const parent = entries.find((candidate) => !candidate.paletteOnly && candidate.section === entry.section && candidate.routeNames[0] === entry.routeNames[0]);
      if (parent) return parent.label;
    }
    return SECTION_GROUP[entry.section];
  };
  return [
    ...entries.map((entry) => ({ id: `page:${entry.label}`, label: entry.label, group: groupFor(entry), path: entry.path, keywords: entry.keywords ?? [] })),
    ...sections.map((section) => ({
      id: `settings:${section.id}`,
      label: section.label,
      group: `Settings · ${settingsGroupLabel(section.group)}`,
      path: `/settings/${section.id}`,
      keywords: ["settings", section.description, settingsGroupLabel(section.group), ...(section.keywords ?? [])],
    })),
  ];
}

const SCORE = {
  exact: 100,
  prefix: 80,
  wordStart: 70,
  substring: 60,
  keywordExact: 55,
  keywordPrefix: 48,
  keywordSubstring: 40,
  groupSubstring: 30,
  subsequence: 28,
  keywordSubsequence: 18,
};

function range(start: number, length: number): number[] {
  return Array.from({ length }, (_, offset) => start + offset);
}

/**
 * Positions of `token`'s characters in order inside `text`, or null. Only
 * near-adjacent letters count, so "qulty" finds "Quality" but "users" does not
 * find "pushover".
 */
function subsequence(text: string, token: string): number[] | null {
  const indices: number[] = [];
  let cursor = 0;
  for (const char of token) {
    const at = text.indexOf(char, cursor);
    if (at < 0) return null;
    indices.push(at);
    cursor = at + 1;
  }
  return indices[indices.length - 1]! - indices[0]! + 1 <= token.length + 2 ? indices : null;
}

/**
 * Fuzzy letter-order matching, one word at a time. Running it across a whole
 * phrase let "users" match the description "…Pushover…" and outrank Members.
 */
function fuzzySubsequence(text: string, token: string): number[] | null {
  let base = 0;
  for (const word of text.split(" ")) {
    const found = subsequence(word, token);
    if (found) return found.map((index) => index + base);
    base += word.length + 1;
  }
  return null;
}

/** Scores one search token against an item. Higher is better; null means no match. */
export function matchToken(item: PaletteItem, token: string): { score: number; indices: number[]; keyword?: string } | null {
  const label = item.label.toLowerCase();
  if (label === token) return { score: SCORE.exact, indices: range(0, token.length) };
  const at = label.indexOf(token);
  if (at === 0) return { score: SCORE.prefix, indices: range(0, token.length) };
  if (at > 0) {
    // "quality" in "Import & Quality" reads as a word hit, not a lucky substring.
    const wordStart = /[\s&/→-]/.test(label[at - 1] ?? "");
    return { score: wordStart ? SCORE.wordStart : SCORE.substring, indices: range(at, token.length) };
  }
  let best: { score: number; indices: number[]; keyword?: string } | null = null;
  const consider = (candidate: { score: number; indices: number[]; keyword?: string } | null) => {
    if (candidate && (!best || candidate.score > best.score)) best = candidate;
  };
  if (item.group.toLowerCase().includes(token)) consider({ score: SCORE.groupSubstring, indices: [] });
  const fuzzy = token.length >= 3;
  for (const raw of item.keywords) {
    const keyword = raw.toLowerCase();
    if (keyword === token) consider({ score: SCORE.keywordExact, indices: [], keyword: raw });
    else if (keyword.startsWith(token)) consider({ score: SCORE.keywordPrefix, indices: [], keyword: raw });
    else if (keyword.includes(token)) consider({ score: SCORE.keywordSubstring, indices: [], keyword: raw });
    else if (fuzzy && fuzzySubsequence(keyword, token)) consider({ score: SCORE.keywordSubsequence, indices: [], keyword: raw });
  }
  if (fuzzy) {
    const indices = fuzzySubsequence(label, token);
    if (indices) consider({ score: SCORE.subsequence, indices });
  }
  return best;
}

/**
 * Items matching `query`, best first. Every word must match; if nothing
 * matches all of them, items matching any word are offered rather than
 * nothing ("settings users" still finds Members).
 */
export function searchPalette(items: PaletteItem[], query: string, limit: number): PaletteMatch[] {
  const tokens = query.toLowerCase().split(/\s+/).filter(Boolean);
  if (tokens.length === 0) return items.slice(0, limit).map((item) => ({ item, score: 0, indices: [] }));
  const rank = (requireAll: boolean): PaletteMatch[] => {
    const matches: { match: PaletteMatch; order: number }[] = [];
    items.forEach((item, order) => {
      let score = 0;
      let hits = 0;
      let keyword: string | undefined;
      const indices = new Set<number>();
      for (const token of tokens) {
        const result = matchToken(item, token);
        if (!result) {
          if (requireAll) return;
          continue;
        }
        hits++;
        score += result.score;
        result.indices.forEach((position) => indices.add(position));
        keyword ??= result.keyword;
      }
      if (hits > 0) matches.push({ match: { item, score, indices: [...indices].sort((a, b) => a - b), keyword }, order });
    });
    // Equal scores keep the navigation's own order.
    return matches.sort((a, b) => b.match.score - a.match.score || a.order - b.order).map((entry) => entry.match).slice(0, limit);
  };
  const all = rank(true);
  return all.length > 0 ? all : rank(false);
}

/** Splits a label into plain and matched runs so the UI can highlight them. */
export function highlight(label: string, indices: number[]): { text: string; hit: boolean }[] {
  const hits = new Set(indices);
  const runs: { text: string; hit: boolean }[] = [];
  for (let index = 0; index < label.length; index++) {
    const hit = hits.has(index);
    const last = runs[runs.length - 1];
    if (last && last.hit === hit) last.text += label[index];
    else runs.push({ text: label[index]!, hit });
  }
  return runs;
}

// ── Recent destinations ────────────────────────────────────────────────────

const RECENT_KEY = "whydah-recent-destinations";
const RECENT_LIMIT = 5;

export interface RecentDestination {
  path: string;
  label: string;
  at: number;
}

function storage(): Storage | null {
  try {
    return typeof localStorage === "undefined" ? null : localStorage;
  } catch {
    return null;
  }
}

export function recentDestinations(): RecentDestination[] {
  const raw = storage()?.getItem(RECENT_KEY);
  if (!raw) return [];
  try {
    const parsed = JSON.parse(raw) as RecentDestination[];
    return Array.isArray(parsed) ? parsed.filter((entry) => typeof entry?.path === "string" && typeof entry?.label === "string").slice(0, RECENT_LIMIT) : [];
  } catch {
    return [];
  }
}

/** Remembers a visited page, most recent first, one entry per path. */
export function recordRecentDestination(path: string, label: string): void {
  const store = storage();
  if (!store) return;
  const next = [{ path, label, at: Date.now() }, ...recentDestinations().filter((entry) => entry.path !== path)].slice(0, RECENT_LIMIT);
  try {
    store.setItem(RECENT_KEY, JSON.stringify(next));
  } catch {
    /* storage full or blocked: recents are a convenience, not a requirement */
  }
}
