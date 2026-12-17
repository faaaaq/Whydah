import { createHash } from "node:crypto";
import { isIP } from "node:net";
import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";

export const DEFAULT_MUSICBRAINZ_BASE_URL = "https://musicbrainz.org/ws/2";
const PUBLIC_INTERVAL_MS = 1000;
const LOCAL_INTERVAL_MS = 50;
const POSITIVE_TTL_MS = 30 * 24 * 60 * 60 * 1000;
const SEARCH_TTL_MS = 7 * 24 * 60 * 60 * 1000;
const NEGATIVE_TTL_MS = 24 * 60 * 60 * 1000;

export interface MbArtist {
  id: string;
  name: string;
  sortName: string;
  disambiguation: string;
  country: string;
  type: string;
  overview: string;
  imageUrl: string;
}

export interface MbAlbum {
  musicbrainzId: string;
  title: string;
  primaryType: string;
  secondaryTypes: string;
  year: number | null;
  releaseDate: string;
  coverUrl: string;
  artistId?: string;
  artistName?: string;
  releaseId?: string;
}

export interface MbTrack {
  musicbrainzId: string;
  recordingId: string;
  disc: number;
  number: number;
  title: string;
  durationMs: number;
}

export interface MbRecordingHit {
  recordingId: string;
  title: string;
  artist: string;
  durationMs: number;
  score: number;
  releaseGroupIds: string[];
}

export interface MbStatus {
  baseUrl: string;
  defaultBaseUrl: string;
  usingDefault: boolean;
  cooldownUntil: number;
  message: string;
  cacheEntries: number;
}

export class MusicBrainzError extends Error {
  readonly code: string;
  readonly retryAfterMs?: number;
  constructor(code: string, message: string, retryAfterMs?: number) {
    super(message);
    this.name = "MusicBrainzError";
    this.code = code;
    this.retryAfterMs = retryAfterMs;
  }
}

function isPrivateHost(host: string): boolean {
  const lower = host.toLowerCase();
  if (lower === "localhost") return true;
  const kind = isIP(lower);
  if (kind === 4) {
    const parts = lower.split(".").map(Number);
    const [a, b] = parts;
    if (a === 127 || a === 10) return true;
    if (a === 192 && b === 168) return true;
    if (a === 172 && b !== undefined && b >= 16 && b <= 31) return true;
    if (a === 169 && b === 254) return true;
    return false;
  }
  if (kind === 6) {
    return lower === "::1" || lower.startsWith("fc") || lower.startsWith("fd") || lower.startsWith("fe80");
  }
  return false;
}

export function normalizeMusicBrainzBaseUrl(raw: string): string {
  const value = (raw ?? "").trim();
  if (!value || value.length > 2048 || /[\r\n\t]/.test(value)) {
    throw new MusicBrainzError("musicbrainz_invalid_url", "Enter a MusicBrainz base URL.");
  }
  let parsed: URL;
  try {
    parsed = new URL(value);
  } catch {
    throw new MusicBrainzError(
      "musicbrainz_invalid_url",
      "Enter a complete MusicBrainz URL such as https://musicbrainz.org or a local mirror address.",
    );
  }
  if (!parsed.hostname) throw new MusicBrainzError("musicbrainz_invalid_url", "Enter a MusicBrainz URL with a hostname.");
  const scheme = parsed.protocol.toLowerCase();
  if (scheme !== "http:" && scheme !== "https:") {
    throw new MusicBrainzError(
      "musicbrainz_invalid_url",
      "MusicBrainz base URLs must use HTTPS. Plain HTTP is allowed only for localhost or a private LAN address.",
    );
  }
  if (parsed.username || parsed.password) {
    throw new MusicBrainzError("musicbrainz_invalid_url", "MusicBrainz base URLs cannot include a username or password.");
  }
  if (parsed.search || parsed.hash) {
    throw new MusicBrainzError("musicbrainz_invalid_url", "MusicBrainz base URLs cannot include a query string or fragment.");
  }
  if (scheme === "http:" && !isPrivateHost(parsed.hostname)) {
    throw new MusicBrainzError(
      "musicbrainz_invalid_url",
      "Plain HTTP is only allowed for localhost or a private LAN address. Use HTTPS for a public MusicBrainz base URL.",
    );
  }
  if (parsed.pathname.includes("\\")) {
    throw new MusicBrainzError("musicbrainz_invalid_url", "MusicBrainz base URLs cannot contain a backslash in the path.");
  }
  for (const segment of parsed.pathname.split("/").filter(Boolean)) {
    let decoded = segment;
    try {
      decoded = decodeURIComponent(segment);
    } catch {
      throw new MusicBrainzError("musicbrainz_invalid_url", "MusicBrainz base URLs cannot contain invalid encoding.");
    }
    if (decoded === "." || decoded === ".." || /[\\/]/.test(decoded) || /[\x00-\x1f]/.test(decoded)) {
      throw new MusicBrainzError(
        "musicbrainz_invalid_url",
        "MusicBrainz base URLs cannot contain path traversal or control characters.",
      );
    }
  }
  let cleanPath = parsed.pathname.replace(/\/+$/, "");
  if (!cleanPath || cleanPath === "/") cleanPath = "/ws/2";
  else if (!cleanPath.endsWith("/ws/2")) cleanPath += "/ws/2";
  return `${scheme}//${parsed.host}${cleanPath}`;
}

export function musicBrainzBaseIsLocal(base: string): boolean {
  try {
    const parsed = new URL(base);
    return isPrivateHost(parsed.hostname);
  } catch {
    return false;
  }
}

function parseRetryAfter(value: string | null, now = Date.now()): number {
  if (!value) return 0;
  const trimmed = value.trim();
  if (/^\d+$/.test(trimmed)) return Math.max(0, Number(trimmed) * 1000);
  const date = Date.parse(trimmed);
  return Number.isNaN(date) ? 0 : Math.max(0, date - now);
}

function endpointIsSearch(endpoint: string): boolean {
  return endpoint === "/artist" || endpoint === "/release-group" || endpoint === "/recording" || endpoint === "/release";
}

function emptyResponse(body: string): boolean {
  try {
    const parsed = JSON.parse(body) as Record<string, unknown>;
    for (const key of ["artists", "release-groups", "recordings", "releases", "media", "tracks"]) {
      if (Array.isArray(parsed[key])) return (parsed[key] as unknown[]).length === 0;
    }
    return false;
  } catch {
    return false;
  }
}

function cacheKey(base: string, endpoint: string, query: string): string {
  return createHash("sha256").update(`${base}\n${endpoint}\n${query}`).digest("hex");
}

function sanitizeQuery(query: Record<string, string | number | undefined>): string {
  return Object.entries(query)
    .filter(([, value]) => value !== undefined && value !== "")
    .sort(([a], [b]) => a.localeCompare(b))
    .map(([key, value]) => `${encodeURIComponent(key)}=${encodeURIComponent(String(value))}`)
    .join("&");
}

export class MusicBrainzClient {
  private base = DEFAULT_MUSICBRAINZ_BASE_URL;
  private lastRequestAt = 0;
  private cleanupCounter = 0;

  constructor(
    private readonly deps: { db: Db; logger?: Logger; fetchImpl?: typeof fetch },
  ) {}

  get baseUrl(): string {
    return this.base;
  }

  setBase(url: string | null | undefined): void {
    if (!url) {
      this.base = DEFAULT_MUSICBRAINZ_BASE_URL;
      return;
    }
    this.base = normalizeMusicBrainzBaseUrl(url);
  }

  async cooldown(): Promise<{ until: number; message: string }> {
    const row = await this.deps.db.raw.get<{ cooldown_until: number; message: string }>(
      `SELECT cooldown_until, message FROM musicbrainz_provider_state WHERE id = 1`,
    );
    if (!row || row.cooldown_until <= Date.now()) return { until: 0, message: "" };
    return { until: row.cooldown_until, message: row.message };
  }

  async status(): Promise<MbStatus> {
    const cooldown = await this.cooldown();
    const count = await this.deps.db.raw.get<{ n: number }>(
      `SELECT COUNT(*) AS n FROM musicbrainz_cache WHERE expires_at > ?`,
      [Date.now()],
    );
    return {
      baseUrl: this.base,
      defaultBaseUrl: DEFAULT_MUSICBRAINZ_BASE_URL,
      usingDefault: this.base === DEFAULT_MUSICBRAINZ_BASE_URL,
      cooldownUntil: cooldown.until,
      message: cooldown.message,
      cacheEntries: count?.n ?? 0,
    };
  }

  private async waitForPacing(signal?: AbortSignal): Promise<void> {
    const interval = musicBrainzBaseIsLocal(this.base) ? LOCAL_INTERVAL_MS : PUBLIC_INTERVAL_MS;
    const wait = this.lastRequestAt + interval - Date.now();
    if (wait > 0) await new Promise<void>((resolve, reject) => {
      const timer = setTimeout(resolve, wait);
      signal?.addEventListener("abort", () => {
        clearTimeout(timer);
        reject(new MusicBrainzError("musicbrainz_cancelled", "MusicBrainz request cancelled"));
      }, { once: true });
    });
    this.lastRequestAt = Date.now();
  }

  private async cleanupExpired(): Promise<void> {
    if (++this.cleanupCounter % 50 !== 0) return;
    try {
      await this.deps.db.raw.run(
        `DELETE FROM musicbrainz_cache WHERE key IN (SELECT key FROM musicbrainz_cache WHERE expires_at <= ? LIMIT 500)`,
        [Date.now()],
      );
    } catch (err) {
      this.deps.logger?.warn({ err }, "musicbrainz cache cleanup failed");
    }
  }

  private async saveCooldown(untilMs: number, message: string): Promise<void> {
    try {
      await this.deps.db.raw.run(
        `INSERT INTO musicbrainz_provider_state (id, cooldown_until, message, updated_at) VALUES (1, ?, ?, ?)
         ON CONFLICT(id) DO UPDATE SET cooldown_until = excluded.cooldown_until, message = excluded.message, updated_at = excluded.updated_at`,
        [untilMs, message.slice(0, 500), Date.now()],
      );
    } catch (err) {
      this.deps.logger?.warn({ err }, "could not persist musicbrainz cooldown");
    }
  }

  private async request<T>(
    endpoint: string,
    query: Record<string, string | number | undefined>,
    opts: { maxBytes?: number; signal?: AbortSignal; allow404?: boolean } = {},
  ): Promise<T | null> {
    const { signal } = opts;
    const cooldown = await this.cooldown();
    if (cooldown.until > Date.now()) {
      throw new MusicBrainzError(
        "music_rate_limited",
        cooldown.message || `MusicBrainz asked to wait until ${new Date(cooldown.until).toISOString()}.`,
        cooldown.until - Date.now(),
      );
    }
    const normalizedQuery = sanitizeQuery({ ...query, fmt: "json" });
    const key = cacheKey(this.base, endpoint, normalizedQuery);
    const cached = await this.deps.db.raw.get<{ body: string; expires_at: number }>(
      `SELECT body, expires_at FROM musicbrainz_cache WHERE key = ?`,
      [key],
    );
    if (cached && cached.expires_at > Date.now()) {
      try {
        return JSON.parse(cached.body) as T;
      } catch {
        // fall through and refetch
      }
    }

    await this.waitForPacing(signal);
    const url = `${this.base}${endpoint}?${normalizedQuery}`;
    const fetchImpl = this.deps.fetchImpl ?? fetch;
    let response: Response;
    try {
      response = await fetchImpl(url, {
        headers: {
          "user-agent": process.env.WHYDAH_MUSICBRAINZ_USER_AGENT ?? "Whydah/1.2 (https://github.com/faaaaq/Whydah)",
          accept: "application/json",
        },
        redirect: "error",
        signal: signal ?? AbortSignal.timeout(20_000),
      });
    } catch (err) {
      throw new MusicBrainzError(
        "musicbrainz_unavailable",
        `MusicBrainz could not be reached: ${err instanceof Error ? err.message : String(err)}`,
      );
    }

    if (response.status === 429 || response.status === 503) {
      const delay = parseRetryAfter(response.headers.get("retry-after")) || 60_000;
      const until = Date.now() + delay;
      const message = `MusicBrainz is rate limiting requests. Try again after ${new Date(until).toISOString()}.`;
      await this.saveCooldown(until, message);
      throw new MusicBrainzError("music_rate_limited", message, delay);
    }
    if (response.status === 404) {
      if (opts.allow404 !== false) return null;
      throw new MusicBrainzError("musicbrainz_not_found", "MusicBrainz does not know that item.");
    }
    if (!response.ok) {
      throw new MusicBrainzError(
        "musicbrainz_unavailable",
        `MusicBrainz returned HTTP ${response.status}.`,
      );
    }
    const text = await response.text();
    const maxBytes = opts.maxBytes ?? 2 * 1024 * 1024;
    if (Buffer.byteLength(text) > maxBytes) {
      throw new MusicBrainzError("musicbrainz_unavailable", "MusicBrainz response exceeded the size limit.");
    }
    let parsed: T;
    try {
      parsed = JSON.parse(text) as T;
    } catch {
      throw new MusicBrainzError("musicbrainz_unavailable", "MusicBrainz returned an unreadable response.");
    }
    const empty = emptyResponse(text);
    const ttl = empty ? NEGATIVE_TTL_MS : endpointIsSearch(endpoint) ? SEARCH_TTL_MS : POSITIVE_TTL_MS;
    try {
      await this.deps.db.raw.run(
        `INSERT INTO musicbrainz_cache (key, base_url, endpoint, query, body, expires_at, created_at)
         VALUES (?, ?, ?, ?, ?, ?, ?)
         ON CONFLICT(key) DO UPDATE SET body = excluded.body, expires_at = excluded.expires_at, created_at = excluded.created_at`,
        [key, this.base, endpoint, normalizedQuery, text, Date.now() + ttl, Date.now()],
      );
    } catch (err) {
      this.deps.logger?.warn({ err }, "could not write musicbrainz cache");
    }
    void this.cleanupExpired();
    return parsed;
  }

  private artistFromRaw(raw: Record<string, unknown>): MbArtist {
    const area = raw.area as Record<string, unknown> | undefined;
    const beginArea = raw["begin-area"] as Record<string, unknown> | undefined;
    const relations = (raw.relations as Array<Record<string, unknown>> | undefined) ?? [];
    const imageRel = relations.find((rel) => rel.type === "image");
    return {
      id: String(raw.id ?? ""),
      name: String(raw.name ?? ""),
      sortName: String(raw["sort-name"] ?? raw.name ?? ""),
      disambiguation: String(raw.disambiguation ?? ""),
      country: String(raw.country ?? beginArea?.["iso-3166-1-codes"] ?? area ?? ""),
      type: String(raw.type ?? ""),
      overview: String(raw.disambiguation ?? ""),
      imageUrl: String(imageRel?.url ?? ""),
    };
  }

  async searchArtists(query: string, page = 1, limit = 25): Promise<{ artists: MbArtist[]; total: number; page: number }> {
    const offset = Math.max(0, (page - 1) * limit);
    const data = await this.request<{ artists?: Record<string, unknown>[]; count?: number }>("/artist", {
      query,
      limit,
      offset,
    });
    return {
      artists: (data?.artists ?? []).map((raw) => this.artistFromRaw(raw)),
      total: data?.count ?? 0,
      page,
    };
  }

  async getArtist(mbid: string): Promise<MbArtist | null> {
    const data = await this.request<Record<string, unknown>>(
      `/artist/${encodeURIComponent(mbid)}`,
      { inc: "url-rels" },
      { allow404: true },
    );
    return data ? this.artistFromRaw(data) : null;
  }

  private albumFromRaw(raw: Record<string, unknown>): MbAlbum {
    const credits = (raw["artist-credit"] as Array<Record<string, unknown>> | undefined) ?? [];
    const artist = credits[0]?.artist as Record<string, unknown> | undefined;
    const secondary = Array.isArray(raw["secondary-types"]) ? (raw["secondary-types"] as string[]).join(",") : "";
    const date = String(raw["first-release-date"] ?? "");
    const yearMatch = /^(\d{4})/.exec(date);
    return {
      musicbrainzId: String(raw.id ?? ""),
      title: String(raw.title ?? ""),
      primaryType: String(raw["primary-type"] ?? ""),
      secondaryTypes: secondary,
      year: yearMatch ? Number(yearMatch[1]) : null,
      releaseDate: date,
      coverUrl: raw.id ? `https://coverartarchive.org/release-group/${String(raw.id)}/front-500` : "",
      artistId: artist ? String(artist.id ?? "") : undefined,
      artistName: artist ? String(artist.name ?? "") : undefined,
    };
  }

  async getArtistReleaseGroups(artistMbid: string): Promise<MbAlbum[]> {
    const albums: MbAlbum[] = [];
    const limit = 100;
    for (let offset = 0; offset < 1000; offset += limit) {
      const data = await this.request<{ "release-groups"?: Record<string, unknown>[]; "release-group-count"?: number }>(
        "/release-group",
        { artist: artistMbid, inc: "artist-credits", limit, offset },
        { maxBytes: 4 * 1024 * 1024 },
      );
      const rows = data?.["release-groups"] ?? [];
      for (const raw of rows) albums.push(this.albumFromRaw(raw));
      if (rows.length < limit) break;
    }
    return albums;
  }

  async getReleaseGroup(mbid: string): Promise<{ album: MbAlbum; artist: MbArtist | null } | null> {
    const data = await this.request<Record<string, unknown>>(
      `/release-group/${encodeURIComponent(mbid)}`,
      { inc: "artist-credits" },
      { allow404: true },
    );
    if (!data) return null;
    const album = this.albumFromRaw(data);
    const credits = (data["artist-credit"] as Array<Record<string, unknown>> | undefined) ?? [];
    const rawArtist = credits[0]?.artist as Record<string, unknown> | undefined;
    const artist = rawArtist ? this.artistFromRaw(rawArtist) : null;
    return { album, artist };
  }

  async getReleaseGroupReleases(releaseGroupId: string): Promise<Array<{ id: string; title: string; date: string; status: string; tracks: number }>> {
    const data = await this.request<{ releases?: Record<string, unknown>[] }>(
      "/release",
      { "release-group": releaseGroupId, inc: "media", limit: 100 },
      { maxBytes: 8 * 1024 * 1024 },
    );
    return (data?.releases ?? []).map((raw) => ({
      id: String(raw.id ?? ""),
      title: String(raw.title ?? ""),
      date: String(raw.date ?? ""),
      status: String(raw.status ?? ""),
      tracks: Array.isArray(raw.media)
        ? (raw.media as Array<Record<string, unknown>>).reduce((sum, medium) => sum + (Number(medium["track-count"]) || 0), 0)
        : 0,
    }));
  }

  async getReleaseTracks(releaseId: string): Promise<MbTrack[]> {
    const data = await this.request<{ media?: Array<Record<string, unknown>> }>(
      `/release/${encodeURIComponent(releaseId)}`,
      { inc: "recordings+artist-credits" },
      { maxBytes: 8 * 1024 * 1024 },
    );
    const tracks: MbTrack[] = [];
    const media = data?.media ?? [];
    media.forEach((medium, index) => {
      const disc = Number(medium.position ?? index + 1) || 1;
      const list = (medium.tracks as Array<Record<string, unknown>> | undefined) ?? [];
      for (const raw of list) {
        const recording = raw.recording as Record<string, unknown> | undefined;
        const title = String(raw.title ?? recording?.title ?? "");
        if (!title) continue;
        tracks.push({
          musicbrainzId: String(raw.id ?? ""),
          recordingId: String(recording?.id ?? raw.id ?? ""),
          disc,
          number: Number(raw.position ?? raw.number ?? tracks.length + 1) || tracks.length + 1,
          title,
          durationMs: Number(raw.length ?? recording?.length ?? 0) || 0,
        });
      }
    });
    return tracks;
  }

  /** Album tracks come from the earliest Official release in the group. */
  async getReleaseGroupTracks(releaseGroupId: string): Promise<MbTrack[]> {
    const releases = await this.getReleaseGroupReleases(releaseGroupId);
    const official = releases.filter((release) => release.status.toLowerCase() === "official");
    const pool = official.length > 0 ? official : releases;
    if (pool.length === 0) return [];
    pool.sort((a, b) => (a.date || "9999").localeCompare(b.date || "9999") || a.id.localeCompare(b.id));
    return this.getReleaseTracks(pool[0]!.id);
  }

  async searchRecordings(query: string, limit = 25): Promise<MbRecordingHit[]> {
    const data = await this.request<{ recordings?: Record<string, unknown>[] }>("/recording", {
      query,
      limit,
    });
    return (data?.recordings ?? []).map((raw) => {
      const credits = (raw["artist-credit"] as Array<Record<string, unknown>> | undefined) ?? [];
      const artist = credits
        .map((credit) => String((credit.artist as Record<string, unknown> | undefined)?.name ?? credit.name ?? ""))
        .filter(Boolean)
        .join(", ");
      const releases = (raw.releases as Array<Record<string, unknown>> | undefined) ?? [];
      const releaseGroupIds = [
        ...new Set(
          releases
            .map((release) => String((release["release-group"] as Record<string, unknown> | undefined)?.id ?? ""))
            .filter(Boolean),
        ),
      ];
      return {
        recordingId: String(raw.id ?? ""),
        title: String(raw.title ?? ""),
        artist,
        durationMs: Number(raw.length ?? 0) || 0,
        score: Number(raw.score ?? 0) || 0,
        releaseGroupIds,
      };
    });
  }
}
