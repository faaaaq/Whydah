import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import type { MetadataService } from "../metadata/service.js";
import type { SettingsStore } from "../lib/settings.js";
import type { NotificationService } from "../notifications/service.js";
import type { RequestService } from "./service.js";
import { ulid } from "../lib/ids.js";
import { badRequest, notFound } from "../lib/errors.js";

/**
 * User-owned request lists. A list points at a public TMDB list, a public Trakt
 * list, or an IMDb list CSV export, and turns new entries into media requests
 * through the same request pipeline (approval policy, auto-monitor, search).
 *
 * IMDb blocks server-side list fetches behind an AWS WAF challenge, so IMDb
 * lists are populated from the CSV export the user downloads in their browser.
 */

export type RequestListProvider = "tmdb" | "imdb" | "trakt";
export type RequestListKind = "movie" | "series" | "mixed";

export interface RequestListCandidate {
  kind: "movie" | "series";
  tmdbId?: number;
  imdbId?: string;
  title: string;
  year?: number;
}

export interface RequestListResult {
  found: number;
  requested: number;
  alreadyOwned: number;
  alreadyRequested: number;
  unresolved: number;
  skippedKind: number;
}

export interface RequestList {
  id: string;
  userId: string;
  username?: string;
  provider: RequestListProvider;
  reference: string;
  name: string;
  kind: RequestListKind;
  enabled: boolean;
  autoRequest: boolean;
  pendingItems: number;
  lastSyncAt: number | null;
  lastError: string | null;
  lastResult: RequestListResult | null;
  createdAt: number;
}

interface Row {
  id: string;
  user_id: string;
  provider: RequestListProvider;
  reference: string;
  name: string;
  kind: RequestListKind;
  enabled: number;
  auto_request: number;
  items_json: string | null;
  items_at: number | null;
  last_sync_at: number | null;
  last_error: string | null;
  last_result_json: string | null;
  created_at: number;
}

const MAX_ITEMS = 500;

/** Extracts a provider + canonical reference from a pasted list URL or id. */
export function parseRequestListReference(input: string, provider?: RequestListProvider): { provider: RequestListProvider; reference: string } {
  const value = input.trim();
  if (!value) throw badRequest("Enter a list URL or id");
  if (/themoviedb\.org\/list\//i.test(value) || /^tmdb:/i.test(value) || (provider === "tmdb" && /^\d+$/.test(value))) {
    const id = value.match(/list\/(\d+)/)?.[1] ?? value.replace(/^tmdb:/i, "").trim();
    if (!/^\d+$/.test(id)) throw badRequest("That does not look like a TMDB list id");
    return { provider: "tmdb", reference: id };
  }
  if (/trakt\.tv\/users\//i.test(value) || /^trakt:/i.test(value)) {
    const parts = value
      .replace(/^trakt:/i, "")
      .replace(/^https?:\/\/[^/]+/i, "")
      .replace(/[?#].*$/, "")
      .split("/")
      .filter(Boolean);
    if (parts[0] === "users") parts.shift();
    const user = parts[0];
    const listIndex = parts.indexOf("lists");
    const slug = listIndex >= 0 ? parts[listIndex + 1] : parts[1];
    if (!user || !slug) throw badRequest("Use a Trakt list URL like https://trakt.tv/users/name/lists/slug");
    return { provider: "trakt", reference: `${user}/${slug}` };
  }
  if (/imdb\.com\/list\//i.test(value) || /^imdb:/i.test(value) || (provider === "imdb" && /^ls\d+$/i.test(value)) || /^ls\d+$/i.test(value)) {
    const id = value.match(/list\/(ls\d+)/i)?.[1] ?? value.replace(/^imdb:/i, "").trim();
    if (!/^ls\d+$/i.test(id)) throw badRequest("That does not look like an IMDb list id (ls…)");
    return { provider: "imdb", reference: id.toLowerCase() };
  }
  throw badRequest("Paste a TMDB, Trakt or IMDb list URL (or a list id)");
}

/** Parses IMDb's list/ratings CSV export into candidates. */
export function parseImdbCsv(csv: string): RequestListCandidate[] {
  const rows = parseCsv(csv);
  if (rows.length === 0) return [];
  const headerIndex = rows.findIndex((row) => row.some((cell) => /^const$/i.test(cell.trim())));
  if (headerIndex < 0) throw badRequest("The CSV has no IMDb Const column. Export the list from IMDb and upload that file.");
  const header = rows[headerIndex]!.map((cell) => cell.trim().toLowerCase());
  const col = (name: string) => header.indexOf(name);
  const constCol = col("const");
  const titleCol = col("title");
  const yearCol = col("year");
  const typeCol = col("title type");
  const candidates: RequestListCandidate[] = [];
  const seen = new Set<string>();
  for (const row of rows.slice(headerIndex + 1)) {
    const imdbId = (row[constCol] ?? "").trim();
    if (!/^tt\d+$/.test(imdbId) || seen.has(imdbId)) continue;
    const rawType = typeCol >= 0 ? (row[typeCol] ?? "").trim().toLowerCase().replace(/[\s_-]+/g, "") : "";
    if (rawType === "tvepisode" || rawType === "videogame") continue;
    const kind: "movie" | "series" | undefined =
      rawType.startsWith("tvseries") || rawType.startsWith("tvminiseries")
        ? "series"
        : rawType
          ? "movie"
          : undefined;
    const year = yearCol >= 0 ? Number((row[yearCol] ?? "").match(/\d{4}/)?.[0]) || undefined : undefined;
    seen.add(imdbId);
    candidates.push({
      imdbId,
      kind: kind ?? "movie",
      title: titleCol >= 0 ? (row[titleCol] ?? "").trim() : "",
      year,
    });
    if (candidates.length >= MAX_ITEMS) break;
  }
  if (candidates.length === 0) throw badRequest("No titles were found in that CSV");
  return candidates;
}

/** Minimal RFC 4180 parser: quoted fields, escaped quotes, CRLF. */
export function parseCsv(text: string): string[][] {
  const rows: string[][] = [];
  let row: string[] = [];
  let field = "";
  let quoted = false;
  for (let i = 0; i < text.length; i++) {
    const ch = text[i]!;
    if (quoted) {
      if (ch === '"') {
        if (text[i + 1] === '"') {
          field += '"';
          i++;
        } else quoted = false;
      } else field += ch;
      continue;
    }
    if (ch === '"') quoted = true;
    else if (ch === ",") {
      row.push(field);
      field = "";
    } else if (ch === "\n" || ch === "\r") {
      if (ch === "\r" && text[i + 1] === "\n") i++;
      row.push(field);
      field = "";
      if (row.some((cell) => cell.length > 0)) rows.push(row);
      row = [];
    } else field += ch;
  }
  row.push(field);
  if (row.some((cell) => cell.length > 0)) rows.push(row);
  return rows;
}

export class RequestListService {
  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      metadata: MetadataService;
      requests: RequestService;
      settings: SettingsStore;
      notifications?: NotificationService;
      tmdbKey: () => Promise<string>;
      fetchImpl?: typeof fetch;
    },
  ) {}

  private get fetch(): typeof fetch {
    return this.deps.fetchImpl ?? fetch;
  }

  private map(row: Row & { username?: string | null }): RequestList {
    let result: RequestListResult | null = null;
    if (row.last_result_json) {
      try {
        result = JSON.parse(row.last_result_json) as RequestListResult;
      } catch {
        result = null;
      }
    }
    let pendingItems = 0;
    if (row.items_json) {
      try {
        pendingItems = (JSON.parse(row.items_json) as unknown[]).length;
      } catch {
        pendingItems = 0;
      }
    }
    return {
      id: row.id,
      userId: row.user_id,
      username: row.username ?? undefined,
      provider: row.provider,
      reference: row.reference,
      name: row.name,
      kind: row.kind,
      enabled: !!row.enabled,
      autoRequest: !!row.auto_request,
      pendingItems,
      lastSyncAt: row.last_sync_at ? Number(row.last_sync_at) : null,
      lastError: row.last_error,
      lastResult: result,
      createdAt: Number(row.created_at),
    };
  }

  async list(userId?: string): Promise<RequestList[]> {
    const rows = await this.deps.db.raw.all<Row & { username: string | null }>(
      `SELECT l.*, u.username FROM request_lists l LEFT JOIN users u ON u.id = l.user_id
       ${userId ? "WHERE l.user_id = ?" : ""} ORDER BY l.created_at DESC`,
      userId ? [userId] : [],
    );
    return rows.map((row) => this.map(row));
  }

  async get(id: string): Promise<RequestList | null> {
    const row = await this.deps.db.raw.get<Row & { username: string | null }>(
      `SELECT l.*, u.username FROM request_lists l LEFT JOIN users u ON u.id = l.user_id WHERE l.id = ?`,
      [id],
    );
    return row ? this.map(row) : null;
  }

  /**
   * Creates a list. TMDB and Trakt references are validated against the provider
   * so a typo fails immediately instead of on the next scheduled sync.
   */
  async create(input: { userId: string; url: string; name?: string; kind?: RequestListKind; autoRequest?: boolean; provider?: RequestListProvider }): Promise<RequestList> {
    const parsed = parseRequestListReference(input.url, input.provider);
    const duplicate = await this.deps.db.raw.get<{ id: string }>(
      `SELECT id FROM request_lists WHERE user_id = ? AND provider = ? AND reference = ?`,
      [input.userId, parsed.provider, parsed.reference],
    );
    if (duplicate) throw badRequest("You already have this list");
    let name = input.name?.trim();
    let kind: RequestListKind = input.kind ?? "mixed";
    if (parsed.provider === "tmdb") {
      const body = await this.fetchTmdbList(parsed.reference, 1);
      name = name || body.name;
      kind = input.kind ?? (body.items.every((item) => item.kind === body.items[0]?.kind) ? (body.items[0]?.kind ?? "mixed") : "mixed");
    } else if (parsed.provider === "trakt") {
      const info = await this.fetchTraktList(parsed.reference, true);
      name = name || info.name;
    }
    if (!name) name = parsed.reference;
    const id = ulid();
    await this.deps.db.raw.run(
      `INSERT INTO request_lists (id, user_id, provider, reference, name, kind, enabled, auto_request, created_at)
       VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?)`,
      [id, input.userId, parsed.provider, parsed.reference, name.slice(0, 200), kind, input.autoRequest === false ? 0 : 1, Date.now()],
    );
    return (await this.get(id))!;
  }

  async update(
    id: string,
    actor: { userId: string; admin: boolean },
    patch: { name?: string; kind?: RequestListKind; enabled?: boolean; autoRequest?: boolean },
  ): Promise<RequestList> {
    const list = await this.requireOwned(id, actor);
    await this.deps.db.raw.run(
      `UPDATE request_lists SET name = ?, kind = ?, enabled = ?, auto_request = ? WHERE id = ?`,
      [
        (patch.name ?? list.name).slice(0, 200),
        patch.kind ?? list.kind,
        (patch.enabled ?? list.enabled) ? 1 : 0,
        (patch.autoRequest ?? list.autoRequest) ? 1 : 0,
        id,
      ],
    );
    return (await this.get(id))!;
  }

  async remove(id: string, actor: { userId: string; admin: boolean }): Promise<void> {
    await this.requireOwned(id, actor);
    await this.deps.db.raw.run(`DELETE FROM request_lists WHERE id = ?`, [id]);
  }

  /** Stores the IMDb CSV export so the list can be synced without IMDb access. */
  async importCsv(id: string, actor: { userId: string; admin: boolean }, csv: string): Promise<{ items: number }> {
    const list = await this.requireOwned(id, actor);
    if (list.provider !== "imdb") throw badRequest("CSV import is only used for IMDb lists");
    if (csv.length > 1_000_000) throw badRequest("That CSV is too large (limit 1 MB)");
    const items = parseImdbCsv(csv);
    await this.deps.db.raw.run(`UPDATE request_lists SET items_json = ?, items_at = ?, last_error = NULL WHERE id = ?`, [
      JSON.stringify(items),
      Date.now(),
      id,
    ]);
    return { items: items.length };
  }

  /** Which list providers can be used right now, for the add-list form. */
  async providers(): Promise<{ tmdb: boolean; trakt: boolean; imdb: "csv" }> {
    let tmdb = false;
    try {
      tmdb = !!(await this.deps.tmdbKey()).trim();
    } catch {
      tmdb = false;
    }
    const trakt = !!(await this.deps.settings.get("requestLists")).traktClientId.trim();
    return { tmdb, trakt, imdb: "csv" };
  }

  async requireOwned(id: string, actor: { userId: string; admin: boolean }): Promise<RequestList> {
    const list = await this.get(id);
    if (!list) throw notFound("Request list");
    if (!actor.admin && list.userId !== actor.userId) throw notFound("Request list");
    return list;
  }

  async sync(id: string): Promise<RequestListResult> {
    const list = await this.get(id);
    if (!list) throw notFound("Request list");
    try {
      const candidates = await this.loadCandidates(list);
      const result: RequestListResult = { found: candidates.length, requested: 0, alreadyOwned: 0, alreadyRequested: 0, unresolved: 0, skippedKind: 0 };
      for (const candidate of candidates.slice(0, MAX_ITEMS)) {
        if (list.kind !== "mixed" && candidate.kind !== list.kind) {
          result.skippedKind++;
          continue;
        }
        const resolved = await this.resolve(list, candidate);
        if (!resolved) {
          result.unresolved++;
          continue;
        }
        const owned = resolved.tmdbId
          ? await this.deps.db.raw.get<{ id: string }>(`SELECT id FROM library_items WHERE tmdb_id = ? LIMIT 1`, [resolved.tmdbId])
          : null;
        if (owned) {
          result.alreadyOwned++;
          continue;
        }
        const existing = await this.deps.db.raw.get<{ id: string }>(
          `SELECT id FROM media_requests WHERE user_id = ? AND ((tmdb_id IS NOT NULL AND tmdb_id = ?) OR (imdb_id IS NOT NULL AND imdb_id = ?)) LIMIT 1`,
          [list.userId, resolved.tmdbId ?? null, resolved.imdbId ?? null],
        );
        if (existing) {
          result.alreadyRequested++;
          continue;
        }
        if (!list.autoRequest) continue;
        await this.deps.requests.create(
          {
            userId: list.userId,
            kind: resolved.kind,
            tmdbId: resolved.tmdbId,
            imdbId: resolved.imdbId,
            title: resolved.title,
            year: resolved.year,
            note: `From list “${list.name}”`,
          },
          { silent: true },
        );
        result.requested++;
      }
      await this.deps.db.raw.run(`UPDATE request_lists SET last_sync_at = ?, last_error = NULL, last_result_json = ? WHERE id = ?`, [
        Date.now(),
        JSON.stringify(result),
        id,
      ]);
      await this.deps.db.raw.run(`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'request', ?, ?)`, [
        ulid(),
        Date.now(),
        `Request list synced: ${list.name}`,
        `${result.found} titles · ${result.requested} requests · ${result.alreadyOwned} in library · ${result.alreadyRequested} already requested`,
      ]);
      if (result.requested > 0 && this.deps.notifications) {
        await this.deps.notifications
          .notifyUser(list.userId, {
            title: "Request list synced",
            message: `${list.name}: ${result.requested} new request${result.requested === 1 ? "" : "s"} created.`,
            level: "success",
          })
          .catch((error) => this.deps.logger.warn({ err: error, list: id }, "request list notification failed"));
      }
      this.deps.logger.info({ list: id, ...result }, "request list synced");
      return result;
    } catch (error) {
      const message = (error as Error).message;
      await this.deps.db.raw.run(`UPDATE request_lists SET last_error = ? WHERE id = ?`, [message.slice(0, 500), id]);
      throw error;
    }
  }

  /** Syncs every enabled list that has not run in the last six hours. */
  async syncDue(): Promise<number> {
    const rows = await this.deps.db.raw.all<{ id: string }>(`SELECT id FROM request_lists WHERE enabled = 1`);
    let synced = 0;
    for (const row of rows) {
      const list = await this.get(row.id);
      if (!list) continue;
      if (list.lastSyncAt && Date.now() - list.lastSyncAt < 6 * 60 * 60_000) continue;
      await this.sync(row.id).catch((error: Error) => this.deps.logger.warn({ err: error, list: row.id }, "scheduled request list sync failed"));
      synced++;
    }
    return synced;
  }

  private async loadCandidates(list: RequestList): Promise<RequestListCandidate[]> {
    if (list.provider === "imdb") {
      const row = await this.deps.db.raw.get<{ items_json: string | null }>(`SELECT items_json FROM request_lists WHERE id = ?`, [list.id]);
      if (!row?.items_json) throw badRequest("Upload the IMDb CSV export for this list before syncing");
      try {
        return JSON.parse(row.items_json) as RequestListCandidate[];
      } catch {
        throw badRequest("The stored IMDb list data is unreadable; upload the CSV again");
      }
    }
    if (list.provider === "tmdb") {
      const [id] = list.reference.split("/");
      const body = await this.fetchTmdbList(id!, MAX_ITEMS);
      return body.items;
    }
    const info = await this.fetchTraktList(list.reference, false);
    return info.items;
  }

  /** Resolves an IMDb-only entry through metadata; list entries keep their ids. */
  private async resolve(list: RequestList, candidate: RequestListCandidate): Promise<RequestListCandidate | null> {
    if (candidate.tmdbId) return candidate;
    if (!candidate.imdbId) return null;
    const ids = { imdb: candidate.imdbId };
    const tryMovie = async () => this.deps.metadata.getMovie(ids, "newItem");
    const trySeries = async () => this.deps.metadata.getSeries(ids, "newItem");
    const meta =
      candidate.kind === "series"
        ? (await trySeries()) ?? (await tryMovie())
        : (await tryMovie()) ?? (await trySeries());
    if (!meta) return null;
    return {
      kind: meta.kind === "series" ? "series" : "movie",
      tmdbId: meta.ids.tmdb,
      imdbId: meta.ids.imdb ?? candidate.imdbId,
      title: meta.title || candidate.title,
      year: meta.year ?? candidate.year,
    };
  }

  private async fetchTmdbList(id: string, limit: number): Promise<{ name: string; items: RequestListCandidate[] }> {
    const key = (await this.deps.tmdbKey()).trim();
    if (!key) throw badRequest("TMDB is not configured. Add a TMDB key in Settings → Metadata.");
    const bearer = key.includes(".");
    const url = new URL(`https://api.themoviedb.org/3/list/${encodeURIComponent(id)}`);
    url.searchParams.set("language", "en-US");
    if (!bearer) url.searchParams.set("api_key", key);
    const res = await this.rawFetch(url, bearer ? { headers: { authorization: `Bearer ${key}` } } : {});
    if (res.status === 404) throw badRequest("TMDB could not find that list (it must be public)");
    if (!res.ok) throw badRequest(`TMDB list request failed (${res.status})`);
    const body = (await res.json()) as {
      name?: string;
      items?: { media_type?: string; id?: number; title?: string; name?: string; release_date?: string; first_air_date?: string }[];
    };
    const items: RequestListCandidate[] = [];
    for (const item of body.items ?? []) {
      if (!item.id || (item.media_type !== "movie" && item.media_type !== "tv")) continue;
      items.push({
        kind: item.media_type === "tv" ? "series" : "movie",
        tmdbId: item.id,
        title: item.title ?? item.name ?? "",
        year: Number((item.release_date ?? item.first_air_date ?? "").slice(0, 4)) || undefined,
      });
      if (items.length >= limit) break;
    }
    return { name: body.name ?? `TMDB list ${id}`, items };
  }

  private async fetchTraktList(reference: string, metadataOnly: boolean): Promise<{ name: string; items: RequestListCandidate[] }> {
    const clientId = (await this.deps.settings.get("requestLists")).traktClientId.trim();
    if (!clientId) throw badRequest("Trakt lists need a Trakt API client id. Ask an admin to add one in Settings → Import Lists.");
    const [user, slug] = reference.split("/");
    const headers = { "content-type": "application/json", "trakt-api-version": "2", "trakt-api-key": clientId };
    const watchlist = slug === "watchlist";
    const base = `https://api.trakt.tv/users/${encodeURIComponent(user!)}/${watchlist ? "watchlist" : `lists/${encodeURIComponent(slug!)}`}`;
    const fallbackName = watchlist ? `${user}'s Trakt watchlist` : `${user}'s Trakt list`;
    if (metadataOnly) {
      if (watchlist) return { name: fallbackName, items: [] };
      return { name: (await this.fetchTraktListName(base, headers)) ?? fallbackName, items: [] };
    }
    if (watchlist) {
      const items: RequestListCandidate[] = [];
      for (const type of ["movies", "shows"] as const) {
        items.push(...(await this.fetchTraktPages(`${base}/${type}`, headers)));
      }
      return { name: fallbackName, items };
    }
    const items = await this.fetchTraktPages(`${base}/items`, headers);
    return { name: (await this.fetchTraktListName(base, headers)) ?? fallbackName, items };
  }

  private async fetchTraktPages(url: string, headers: Record<string, string>): Promise<RequestListCandidate[]> {
    const items: RequestListCandidate[] = [];
    for (let page = 1; page <= 5; page++) {
      const res = await this.rawFetch(`${url}${url.includes("?") ? "&" : "?"}extended=full&limit=100&page=${page}`, { headers });
      if (res.status === 404) throw badRequest("Trakt could not find that list (it must be public)");
      if (res.status === 401 || res.status === 403) throw badRequest("Trakt rejected the client id. Check Settings → Import Lists.");
      if (!res.ok) throw badRequest(`Trakt request failed (${res.status})`);
      const body = (await res.json()) as TraktItem[];
      items.push(...this.mapTraktItems(body));
      const pageCount = Number(res.headers.get("x-pagination-page-count") ?? 1);
      if (body.length === 0 || page >= pageCount || items.length >= MAX_ITEMS) break;
    }
    return items.slice(0, MAX_ITEMS);
  }

  private async fetchTraktListName(base: string, headers: Record<string, string>): Promise<string | null> {
    try {
      const res = await this.rawFetch(base, { headers });
      if (!res.ok) return null;
      const body = (await res.json()) as { name?: string };
      return body.name ?? null;
    } catch {
      return null;
    }
  }

  private mapTraktItems(items: TraktItem[]): RequestListCandidate[] {
    const out: RequestListCandidate[] = [];
    for (const item of items) {
      const media = item.movie ?? item.show;
      if (!media) continue;
      out.push({
        kind: item.type === "show" || item.show ? "series" : "movie",
        tmdbId: media.ids?.tmdb,
        imdbId: media.ids?.imdb,
        title: media.title ?? "",
        year: media.year,
      });
      if (out.length >= MAX_ITEMS) break;
    }
    return out;
  }

  private rawFetch(url: URL | string, init: RequestInit): Promise<Response> {
    return this.fetch(url.toString(), { ...init, signal: AbortSignal.timeout(20_000) });
  }
}

interface TraktItem {
  type?: string;
  movie?: { title?: string; year?: number; ids?: { tmdb?: number; imdb?: string } };
  show?: { title?: string; year?: number; ids?: { tmdb?: number; imdb?: string } };
}
