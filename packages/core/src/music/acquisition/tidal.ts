import { writeFile } from "node:fs/promises";
import { join } from "node:path";
import type { AudioCandidate, AudioFile, AudioInspection, AudioSource } from "./types.js";
const AUTH_BASE = "https://auth.tidal.com/v1/oauth2";
const API_BASE = "https://api.tidal.com/v1";
const SCOPE = "r_usr+w_usr+w_sub";
const DEFAULT_CLIENT_ID = "4N3n6Q1x95LL5K7p";
const DEFAULT_CLIENT_KEY = "oKOXfJW371cX6xaZ0PyhgGNBdNLlBZd4AKKYougMjik=";
const TRACK_URL = /^https:\/\/(?:www\.)?tidal\.com\/(?:browse\/)?track\/[0-9]{1,20}$/;
const ALBUM_URL = /^https:\/\/(?:www\.)?tidal\.com\/(?:browse\/)?album\/[0-9]{1,20}$/;
const QUALITIES = new Set(["LOW", "HIGH", "LOSSLESS", "HI_RES_LOSSLESS"]);
export const DEFAULT_TIDAL_QUALITY = "HI_RES_LOSSLESS";
export type TidalQuality = "LOW" | "HIGH" | "LOSSLESS" | "HI_RES_LOSSLESS";
export interface TidalToken { accessToken: string; refreshToken: string; expiresAt: number; userId?: string; }
export interface TidalLoginState { phase: "idle" | "waiting" | "done"; result?: string; error?: string; lines: string[]; verificationUri?: string; verificationUriComplete?: string; userCode?: string; startedAt?: number; }
export interface TidalStatus { available: boolean; loggedIn: boolean; tokenPresent: boolean; quality: string; verificationState: "not_checked" | "verified" | "failed" | "unavailable"; verifiedAt?: number; detail?: string; login?: TidalLoginState; }
export class TidalError extends Error { readonly code: string; constructor(code: string, message: string) { super(message); this.name = "TidalError"; this.code = code; } }
export interface TidalIntegrationData { token?: TidalToken; verifiedAt?: number; verificationState?: "not_checked" | "verified" | "failed"; quality?: string; login?: TidalLoginState; }
export interface TidalStore { load(): Promise<TidalIntegrationData | null>; save(data: TidalIntegrationData | null): Promise<void>; }
export interface TidalArtistSummary { id: string; name: string; }
export interface TidalAlbumSummary { tidalId: string; title: string; releaseDate: string; year: number | null; primaryType: string; trackCount: number | null; coverUrl: string; artistName: string; }
export interface TidalTrackSummary { tidalId: string; title: string; disc: number; number: number; durationMs: number; }
export interface TidalAlbumDetail { album: TidalAlbumSummary; tracks: TidalTrackSummary[]; }
export interface TidalTrackSearchItem {
  tidalId: string; title: string; artist: string; primaryArtist: string;
  album: string; albumArtist: string; durationMs: number; coverUrl: string;
}
function tidalCoverUrl(value: unknown): string {
  const raw = String(value ?? "").trim();
  if (!raw) return "";
  if (/^https?:\/\//i.test(raw)) return raw;
  if (!/^[0-9a-f-]{36}$/i.test(raw)) return "";
  return `https://resources.tidal.com/images/${raw.replace(/-/g, "/")}/640x640.jpg`;
}
function tidalYear(value: unknown): number | null {
  const match = String(value ?? "").match(/^(\d{4})/);
  return match ? Number(match[1]) : null;
}
function tidalAlbumType(item: Record<string, unknown>): string {
  const raw = String(item.type ?? item.albumType ?? "").toUpperCase().trim();
  if (raw) return raw;
  const tracks = Number(item.numberOfTracks ?? 0) || 0;
  if (tracks > 0 && tracks <= 3) return "SINGLE";
  if (tracks > 0 && tracks <= 6) return "EP";
  return "ALBUM";
}
function albumItemPayload(entry: Record<string, unknown>): Record<string, unknown> | null {
  const wrapped = entry.item;
  if (wrapped && typeof wrapped === "object") {
    const type = String(entry.type ?? "").toLowerCase();
    if (type && type !== "track") return null;
    return wrapped as Record<string, unknown>;
  }
  if (String(entry.type ?? "").toLowerCase() === "video") return null;
  return entry;
}
function tidalAlbumSummary(item: Record<string, unknown>): TidalAlbumSummary | null {
  const tidalId = String(item.id ?? "").trim();
  const title = String(item.title ?? "").trim();
  if (!/^\d{1,20}$/.test(tidalId) || !title) return null;
  const artist = item.artist as { name?: string } | undefined;
  const artists = Array.isArray(item.artists) ? (item.artists as Array<{ name?: string }>) : [];
  const releaseDate = String(item.releaseDate ?? "");
  return {
    tidalId, title, releaseDate, year: tidalYear(releaseDate), primaryType: tidalAlbumType(item),
    trackCount: Number(item.numberOfTracks ?? 0) || null, coverUrl: tidalCoverUrl(item.cover),
    artistName: String(artist?.name ?? artists[0]?.name ?? "").trim(),
  };
}
function credentials(): { clientId: string; clientSecret: string } {
  const envId = process.env.WHYDAH_TIDAL_CLIENT_ID?.trim();
  const envSecret = process.env.WHYDAH_TIDAL_CLIENT_SECRET?.trim();
  if (envId && envSecret) return { clientId: envId, clientSecret: envSecret };
  const combo = process.env.TIDDL_AUTH?.trim();
  if (combo && combo.includes(";")) { const [id, secret] = combo.split(";"); if (id && secret) return { clientId: id.trim(), clientSecret: secret.trim() }; }
  return { clientId: DEFAULT_CLIENT_ID, clientSecret: DEFAULT_CLIENT_KEY };
}
function basicAuth(id: string, secret: string): string { return `Basic ${Buffer.from(`${id}:${secret}`).toString("base64")}`; }
export function tidalTrackId(id: string): string | null { const match = id.match(/tidal\.com\/(?:browse\/)?track\/(\d{1,20})/); return match ? match[1]! : null; }
export function tidalAlbumId(id: string): string | null { const match = id.match(/tidal\.com\/(?:browse\/)?album\/(\d{1,20})/); return match ? match[1]! : null; }
export class TidalClient {
  private quality: TidalQuality; private login: TidalLoginState = { phase: "idle", lines: [] };
  private pendingDevice: { deviceCode: string; expiresAt: number; intervalMs: number } | null = null; private pollTimer: ReturnType<typeof setTimeout> | null = null;
  private readonly clientId: string; private readonly clientSecret: string;
  constructor(private readonly store: TidalStore, opts: { quality?: TidalQuality; fetchImpl?: typeof fetch } = {},) {
    const creds = credentials(); this.clientId = creds.clientId; this.clientSecret = creds.clientSecret; this.quality = opts.quality ?? DEFAULT_TIDAL_QUALITY; this.fetchImpl = opts.fetchImpl ?? fetch;
  }
  private readonly fetchImpl: typeof fetch;
  setQuality(quality: string | null | undefined): void { const value = (quality ?? "").toUpperCase().trim(); this.quality = (QUALITIES.has(value) ? value : DEFAULT_TIDAL_QUALITY) as TidalQuality; }
  getQuality(): TidalQuality { return this.quality; }
  async loadState(): Promise<TidalIntegrationData> { return (await this.store.load()) ?? {}; }
  async status(): Promise<TidalStatus> {
    const data = await this.loadState();
    const tokenPresent = !!data.token?.accessToken;
    const state = data.verificationState ?? "not_checked";
    return { available: true, loggedIn: tokenPresent && state === "verified", tokenPresent, quality: this.quality, verificationState: state, verifiedAt: data.verifiedAt, detail: tokenPresent ? state === "verified" ? "TIDAL accepted the stored session." : "A TIDAL session is stored but has not been verified." : "No TIDAL session is stored. Connect TIDAL to authorize this server.", login: this.login.phase === "idle" && data.login ? data.login : this.login, };
  }
  private async saveData(patch: Partial<TidalIntegrationData>): Promise<TidalIntegrationData> {
    const existing = await this.loadState(); const merged = { ...existing, ...patch }; await this.store.save(merged); return merged;
  }
  private async refreshIfNeeded(data: TidalIntegrationData): Promise<TidalToken> {
    const token = data.token;
    if (!token?.accessToken) throw new TidalError("tidal_session", "No valid TIDAL session. Connect TIDAL in Settings.");
    if (token.expiresAt > Date.now() + 60_000) return token;
    if (!token.refreshToken) return token;
    const body = new URLSearchParams({ client_id: this.clientId, refresh_token: token.refreshToken, grant_type: "refresh_token", scope: SCOPE, });
    let response: Response;
    try { response = await this.fetchImpl(`${AUTH_BASE}/token`, { method: "POST", headers: { "content-type": "application/x-www-form-urlencoded", authorization: basicAuth(this.clientId, this.clientSecret) }, body, signal: AbortSignal.timeout(20_000), }); } catch (err) { throw new TidalError("tidal_unavailable", `TIDAL could not be reached: ${err instanceof Error ? err.message : String(err)}`); }
    if (!response.ok) { throw new TidalError("tidal_session", "TIDAL did not accept the stored session. Reconnect TIDAL."); }
    const payload = (await response.json()) as { access_token?: string; refresh_token?: string; expires_in?: number; user_id?: string };
    if (!payload.access_token) throw new TidalError("tidal_session", "TIDAL returned no access token while refreshing.");
    const refreshed: TidalToken = { accessToken: payload.access_token, refreshToken: payload.refresh_token ?? token.refreshToken, expiresAt: Date.now() + (Number(payload.expires_in) || 3600) * 1000, userId: payload.user_id ?? token.userId, };
    await this.saveData({ token: refreshed });
    return refreshed;
  }
  private async apiGet<T>(path: string, params: Record<string, string | number | undefined> = {}): Promise<T> {
    const query = new URLSearchParams({ countryCode: "US" });
    for (const [key, value] of Object.entries(params)) { if (value !== undefined && value !== "") query.set(key, String(value)); }
    const data = await this.loadState(); let token = await this.refreshIfNeeded(data);
    const doFetch = async (bearer: string) => {
      try { return await this.fetchImpl(`${API_BASE}${path}?${query.toString()}`, { headers: { authorization: `Bearer ${bearer}`, accept: "application/json" }, signal: AbortSignal.timeout(30_000), }); } catch (err) { throw new TidalError("tidal_unavailable", `TIDAL could not be reached: ${err instanceof Error ? err.message : String(err)}`); }
    };
    let response = await doFetch(token.accessToken);
    if (response.status === 401 && token.refreshToken) {
      const stale = await this.loadState();
      if (stale.token) { await this.saveData({ token: { ...stale.token, expiresAt: 0 } }); token = await this.refreshIfNeeded(await this.loadState()); response = await doFetch(token.accessToken); }
    }
    if (response.status === 401) throw new TidalError("tidal_session", "TIDAL did not accept the stored session. Reconnect TIDAL.");
    if (response.status === 404) throw new TidalError("tidal_not_found", "TIDAL does not have this item.");
    if (response.status === 403) throw new TidalError("tidal_forbidden", "TIDAL refused this request for the connected account.");
    if (!response.ok) throw new TidalError("tidal_error", `TIDAL returned HTTP ${response.status}.`);
    return (await response.json()) as T;
  }
  async verify(): Promise<TidalStatus> {
    const data = await this.loadState();
    if (!data.token?.accessToken) { return this.status(); }
    try {
      await this.apiGet("/search", { query: "tidal", types: "TRACKS", limit: 1 });
      await this.saveData({ verificationState: "verified", verifiedAt: Date.now() });
      return { ...(await this.status()), loggedIn: true, verificationState: "verified" };
    } catch (err) {
      await this.saveData({ verificationState: "failed" });
      return { ...(await this.status()), loggedIn: false, verificationState: "failed", detail: `TIDAL did not accept the stored session: ${err instanceof Error ? err.message : String(err)}`, };
    }
  }
  async beginLogin(): Promise<{ started: boolean; reason?: string; error?: string; state: TidalLoginState }> {
    if (this.login.phase === "waiting" && this.pendingDevice && this.pendingDevice.expiresAt > Date.now()) { return { started: false, reason: "already_running", state: this.login }; }
    const body = new URLSearchParams({ client_id: this.clientId, scope: SCOPE });
    let response: Response;
    try { response = await this.fetchImpl(`${AUTH_BASE}/device_authorization`, { method: "POST", headers: { "content-type": "application/x-www-form-urlencoded", accept: "application/json" }, body, signal: AbortSignal.timeout(20_000), }); } catch (err) { return { started: false, reason: "request_failed", error: `TIDAL could not be reached: ${err instanceof Error ? err.message : String(err)}`, state: this.login }; }
    if (!response.ok) { return { started: false, reason: "request_failed", error: `TIDAL device login failed (HTTP ${response.status}).`, state: this.login }; }
    const payload = (await response.json()) as { deviceCode?: string; userCode?: string; verificationUri?: string; verificationUriComplete?: string; expiresIn?: number; interval?: number; };
    if (!payload.deviceCode) { return { started: false, reason: "request_failed", error: "TIDAL returned no device code.", state: this.login }; }
    const intervalMs = Math.max(Number(payload.interval) || 5, 1) * 1000;
    const expiresIn = Number(payload.expiresIn) || 300;
    this.pendingDevice = { deviceCode: payload.deviceCode, expiresAt: Date.now() + expiresIn * 1000, intervalMs };
    this.login = { phase: "waiting", lines: [ payload.verificationUriComplete ? `Open: ${payload.verificationUriComplete}` : `Open: ${payload.verificationUri ?? "https://link.tidal.com"}`, `Code: ${payload.userCode ?? ""}`, ], verificationUri: payload.verificationUri, verificationUriComplete: payload.verificationUriComplete, userCode: payload.userCode, startedAt: Date.now(), };
    await this.saveData({ login: this.login });
    void this.pollDeviceLogin();
    return { started: true, state: this.login };
  }
  private async pollDeviceLogin(): Promise<void> {
    const pending = this.pendingDevice;
    if (!pending) return;
    if (Date.now() >= pending.expiresAt) { this.finishLogin("failed", "TIDAL device authorization expired. Try again."); return; }
    const body = new URLSearchParams({ client_id: this.clientId, device_code: pending.deviceCode, grant_type: "urn:ietf:params:oauth:grant-type:device_code", scope: SCOPE, });
    try {
      const response = await this.fetchImpl(`${AUTH_BASE}/token`, { method: "POST", headers: { "content-type": "application/x-www-form-urlencoded", authorization: basicAuth(this.clientId, this.clientSecret) }, body, signal: AbortSignal.timeout(20_000), });
      if (response.ok) {
        const payload = (await response.json()) as { access_token?: string; refresh_token?: string; expires_in?: number; user_id?: string };
        if (payload.access_token) {
          const token: TidalToken = { accessToken: payload.access_token, refreshToken: payload.refresh_token ?? "", expiresAt: Date.now() + (Number(payload.expires_in) || 3600) * 1000, userId: payload.user_id, };
          await this.saveData({ token, verificationState: "not_checked", verifiedAt: 0 });
          this.pendingDevice = null;
          this.finishLogin("success", undefined, "TIDAL connected.");
          await this.verify();
          return;
        }
      } else if (response.status === 400) {
        const error = (await response.json().catch(() => ({}))) as { error?: string };
        const code = error.error ?? "";
        if (code !== "authorization_pending" && code !== "slow_down") { this.finishLogin("failed", code === "access_denied" ? "TIDAL authorization was denied." : "TIDAL device authorization did not complete. Try again."); return; }
      }
    } catch {
    }
    this.pollTimer = setTimeout(() => void this.pollDeviceLogin(), pending.intervalMs);
  }
  private finishLogin(result: string, error?: string, line?: string): void {
    const lines = [...this.login.lines]; if (line) lines.push(line);
    this.login = { ...this.login, phase: "done", result, error, lines }; void this.saveData({ login: this.login });
  }
  loginStatus(): TidalLoginState {
    if (this.login.phase === "waiting" && this.pendingDevice && this.pendingDevice.expiresAt <= Date.now()) { this.finishLogin("failed", "TIDAL device authorization expired. Try again."); }
    return this.login;
  }
  async disconnect(): Promise<void> {
    if (this.pollTimer) clearTimeout(this.pollTimer);
    this.pollTimer = null; this.pendingDevice = null; this.login = { phase: "idle", lines: [] }; await this.store.save(null);
  }
  async searchTrackDetails(query: string, limit: number): Promise<TidalTrackSearchItem[]> {
    const trimmed = query.trim();
    if (!trimmed || trimmed.length > 300) throw new TidalError("tidal_search", "TIDAL search needs a query between 1 and 300 characters.");
    const capped = Math.min(Math.max(limit, 1), 25);
    const data = await this.apiGet<{ tracks?: { items?: Array<Record<string, unknown>> }; items?: Array<Record<string, unknown>>; }>("/search", { query: trimmed, types: "TRACKS", limit: capped });
    const items = data.tracks?.items ?? data.items ?? [];
    const tracks: TidalTrackSearchItem[] = [];
    for (const item of items) {
      const id = String(item.id ?? "").trim();
      const title = String(item.title ?? (item as { name?: string }).name ?? "").trim();
      if (!/^\d{1,20}$/.test(id) || !title) continue;
      const names = Array.isArray(item.artists) ? (item.artists as Array<{ name?: string }>).map((artist) => String(artist?.name ?? "").trim()).filter(Boolean) : [];
      const fallback = String((item.artist as { name?: string } | undefined)?.name ?? "").trim();
      const primaryArtist = names[0] || fallback;
      const artist = names.length > 0 ? names.join(", ") : fallback;
      const album = item.album as { title?: string; cover?: string } | undefined;
      const albumArtist = primaryArtist || artist;
      tracks.push({
        tidalId: id, title, artist, primaryArtist,
        album: String(album?.title ?? "").trim(), albumArtist,
        durationMs: Math.round((Number(item.duration ?? 0) || 0) * 1000),
        coverUrl: tidalCoverUrl(album?.cover ?? item.cover),
      });
      if (tracks.length >= capped) break;
    }
    return tracks;
  }
  async searchTracks(query: string, limit: number): Promise<AudioCandidate[]> {
    const tracks = await this.searchTrackDetails(query, limit);
    return tracks.map((track) => ({
      id: `https://tidal.com/browse/track/${track.tidalId}`, title: track.title, channel: track.artist,
      durationSeconds: Math.trunc(track.durationMs / 1000),
    }));
  }
  async searchArtists(query: string, limit = 10): Promise<TidalArtistSummary[]> {
    const trimmed = query.trim();
    if (!trimmed || trimmed.length > 300 || /[\x00-\x1f\x7f]/.test(trimmed)) throw new TidalError("tidal_search", "TIDAL artist search needs a query between 1 and 300 characters.");
    const capped = Math.min(Math.max(limit, 1), 25);
    const data = await this.apiGet<{ artists?: { items?: Array<Record<string, unknown>> }; items?: Array<Record<string, unknown>> }>("/search", { query: trimmed, types: "ARTISTS", limit: capped });
    const items = data.artists?.items ?? data.items ?? [];
    const artists: TidalArtistSummary[] = [];
    for (const item of items) {
      const id = String(item.id ?? "").trim();
      const name = String(item.name ?? item.title ?? "").trim();
      if (/^\d{1,20}$/.test(id) && name) artists.push({ id, name });
      if (artists.length >= capped) break;
    }
    return artists;
  }
  async getArtistAlbums(artistId: string): Promise<TidalAlbumSummary[]> {
    if (!/^\d{1,20}$/.test(artistId)) throw new TidalError("tidal_link", "Invalid TIDAL artist id.");
    const albums: TidalAlbumSummary[] = [];
    const seen = new Set<string>();
    for (let offset = 0; offset < 2000; offset += 100) {
      const data = await this.apiGet<{ items?: Array<Record<string, unknown>> }>(`/artists/${artistId}/albums`, { limit: 100, offset });
      const items = data.items ?? [];
      for (const item of items) {
        const summary = tidalAlbumSummary(item);
        if (!summary || seen.has(summary.tidalId)) continue;
        seen.add(summary.tidalId);
        albums.push(summary);
      }
      if (items.length < 100 || albums.length >= 2000) break;
    }
    return albums;
  }
  async getAlbum(albumId: string): Promise<TidalAlbumDetail> {
    if (!/^\d{1,20}$/.test(albumId)) throw new TidalError("tidal_link", "Invalid TIDAL album id.");
    const raw = await this.apiGet<Record<string, unknown>>(`/albums/${albumId}`);
    const summary = tidalAlbumSummary({ ...raw, id: raw.id ?? albumId });
    if (!summary) throw new TidalError("tidal_not_found", "TIDAL returned an unreadable album.");
    const tracks: TidalTrackSummary[] = [];
    const seen = new Set<string>();
    for (let offset = 0; offset < 2000; offset += 100) {
      const data = await this.apiGet<{ items?: Array<Record<string, unknown>> }>(`/albums/${albumId}/items`, { limit: 100, offset });
      const items = data.items ?? [];
      for (const entry of items) {
        const item = albumItemPayload(entry);
        if (!item) continue;
        const tidalId = String(item.id ?? "").trim();
        const title = String(item.title ?? "").trim();
        if (!/^\d{1,20}$/.test(tidalId) || !title || seen.has(tidalId)) continue;
        seen.add(tidalId);
        const disc = Math.max(1, Math.trunc(Number(item.volumeNumber ?? item.discNumber ?? 1) || 1));
        const number = Math.max(1, Math.trunc(Number(item.trackNumber ?? item.number ?? tracks.length + 1) || (tracks.length + 1)));
        tracks.push({ tidalId, title, disc, number, durationMs: Math.round((Number(item.duration ?? 0) || 0) * 1000) });
      }
      if (items.length < 100 || tracks.length >= 2000) break;
    }
    tracks.sort((a, b) => a.disc - b.disc || a.number - b.number);
    const used = new Set<string>();
    for (const track of tracks) {
      while (used.has(`${track.disc}:${track.number}`)) track.number++;
      used.add(`${track.disc}:${track.number}`);
    }
    return { album: { ...summary, trackCount: summary.trackCount ?? (tracks.length || null) }, tracks };
  }
  async inspectRaw(rawUrl: string): Promise<AudioInspection> {
    const trackId = tidalTrackId(rawUrl); const albumId = tidalAlbumId(rawUrl);
    if (!trackId && !albumId) throw new TidalError("tidal_link", "Only TIDAL track and album links are supported.");
    if (trackId) { const data = await this.apiGet<Record<string, unknown>>(`/tracks/${trackId}`); const artist = data.artist as { name?: string } | undefined; return { kind: "track", title: String(data.title ?? ""), channel: String(artist?.name ?? ""), entries: [] }; }
    const album = await this.apiGet<Record<string, unknown>>(`/albums/${albumId}`);
    const entries: AudioCandidate[] = [];
    for (let offset = 0; offset < 100; offset += 100) {
      const data = await this.apiGet<{ items?: Array<Record<string, unknown>> }>(`/albums/${albumId}/items`, { limit: 100, offset });
      const items = data.items ?? [];
      for (const entry of items) {
        const item = albumItemPayload(entry);
        if (!item) continue;
        const id = item.id; if (!id) continue;
        const artists = Array.isArray(item.artists) ? (item.artists as Array<{ name?: string }>).map((artist) => artist?.name ?? "").filter(Boolean).join(", ") : "";
        entries.push({ id: `https://tidal.com/browse/track/${String(id)}`, title: String(item.title ?? ""), channel: artists, durationSeconds: Math.trunc(Number(item.duration ?? 0) || 0), });
        if (entries.length >= 100) break;
      }
      if (items.length < 100 || entries.length >= 100) break;
    }
    return { kind: "album", title: String(album.title ?? ""), channel: "", entries };
  }
  private async fetchStreamUrls(trackId: string): Promise<{ urls: string[]; extension: string }> {
    const info = await this.apiGet<{ manifest?: string; manifestMimeType?: string; audioQuality?: string }>(`/tracks/${trackId}/playbackinfopostpaywall`, { audioquality: this.quality, playbackmode: "STREAM", assetpresentation: "FULL" },);
    if (!info.manifest) throw new TidalError("tidal_stream", "TIDAL returned no playback manifest for this track.");
    const mime = (info.manifestMimeType ?? "").toLowerCase();
    const decoded = Buffer.from(info.manifest, "base64").toString("utf8");
    if (mime.includes("bts") || mime.includes("json")) {
      let manifest: { urls?: string[]; codecs?: string; mimeType?: string; encryptionType?: string };
      try { manifest = JSON.parse(decoded) as typeof manifest; } catch { throw new TidalError("tidal_stream", "TIDAL returned an unreadable stream manifest."); }
      const encryption = (manifest.encryptionType ?? "NONE").toUpperCase();
      if (encryption && encryption !== "NONE") { throw new TidalError("tidal_encrypted", `TIDAL returned an encrypted stream (${encryption}). The native client cannot decrypt it; configure WHYDAH_TIDAL_PROVIDER to use an external provider.`,); }
      if (!manifest.urls?.length) throw new TidalError("tidal_stream", "TIDAL stream manifest contained no media URLs.");
      return { urls: manifest.urls, extension: extensionFor(manifest.codecs, manifest.mimeType) };
    }
    if (mime.includes("dash") || decoded.trimStart().startsWith("<?xml") || decoded.includes("<MPD")) {
      const parsed = parseDashManifest(decoded);
      if (parsed.urls.length === 0) throw new TidalError("tidal_stream", "TIDAL DASH manifest contained no segments.");
      return { urls: parsed.urls, extension: extensionFor(parsed.codecs, parsed.mimeType) };
    }
    throw new TidalError("tidal_stream", `Unsupported TIDAL manifest type: ${info.manifestMimeType ?? "unknown"}.`);
  }
  async downloadTrack(trackUrl: string, directory: string): Promise<AudioFile> {
    const trackId = tidalTrackId(trackUrl);
    if (!trackId) throw new TidalError("tidal_link", "Only single TIDAL track links can be downloaded here.");
    const { urls, extension } = await this.fetchStreamUrls(trackId);
    const chunks: Buffer[] = [];
    for (const url of urls) {
      let response: Response;
      try { response = await this.fetchImpl(url, { signal: AbortSignal.timeout(120_000) }); } catch (err) { throw new TidalError("tidal_stream", `TIDAL media download failed: ${err instanceof Error ? err.message : String(err)}`); }
      if (!response.ok) throw new TidalError("tidal_stream", `TIDAL media segment returned HTTP ${response.status}.`);
      chunks.push(Buffer.from(await response.arrayBuffer()));
    }
    const full = join(directory, `${trackId}${extension}`);
    await writeFile(full, Buffer.concat(chunks));
    return { path: full, format: extension.replace(/^\./, "") };
  }
}
function extensionFor(codecs: string | undefined, mimeType: string | undefined): string {
  const codec = (codecs ?? "").toLowerCase().split(".")[0] ?? "";
  if (codec === "flac") return ".flac";
  if (codec.startsWith("mp4") || codec.includes("aac") || codec === "alac") return ".m4a";
  if (codec.startsWith("opus")) return ".opus";
  if (codec.startsWith("mp3")) return ".mp3";
  const mime = (mimeType ?? "").toLowerCase();
  if (mime.includes("flac")) return ".flac";
  if (mime.includes("mp4") || mime.includes("m4a") || mime.includes("aac")) return ".m4a";
  return ".flac";
}
function parseDashManifest(xml: string): { urls: string[]; codecs?: string; mimeType?: string } {
  const repMatch = xml.match(/<Representation\b[^>]*>/);
  const repTag = repMatch?.[0] ?? "";
  const codecs = repTag.match(/codecs="([^"]+)"/)?.[1];
  const mimeType = repTag.match(/mimeType="([^"]+)"/)?.[1];
  const segmentTemplate = xml.match(/<SegmentTemplate\b[^>]*>/)?.[0] ?? "";
  const attr = (tag: string, name: string): string | undefined => { const match = tag.match(new RegExp(`${name}="([^"]*)"`)); return match?.[1]; };
  const media = attr(segmentTemplate, "media");
  if (!media) { const inline = attr(repTag, "media"); if (!inline) return { urls: [], codecs, mimeType }; }
  const template = media ?? attr(repTag, "media")!;
  const initTemplate = attr(segmentTemplate, "initialization") ?? attr(repTag, "initialization");
  const startNumber = Number(attr(segmentTemplate, "startNumber") ?? 1) || 1;
  const timescale = Number(attr(segmentTemplate, "timescale") ?? 1000) || 1000;
  const duration = Number(attr(segmentTemplate, "duration") ?? 0) || 0;
  const urls: string[] = [];
  if (initTemplate) { urls.push(initTemplate.replace(/\$RepresentationID\$/g, "0")); }
  const timeline = xml.match(/<SegmentTimeline>([\s\S]*?)<\/SegmentTimeline>/)?.[1] ?? "";
  const segments = [...timeline.matchAll(/<S\b[^>]*>/g)].map((match) => match[0]);
  if (segments.length > 0) {
    let number = startNumber; let time = 0;
    for (const segment of segments) {
      const t = segment.match(/t="(\d+)"/); if (t) time = Number(t[1]);
      const d = Number(segment.match(/d="(\d+)"/)?.[1] ?? duration) || 0;
      const r = Number(segment.match(/r="(-?\d+)"/)?.[1] ?? 0) || 0;
      const count = Math.max(1, r + 1);
      for (let i = 0; i < count; i++) { urls.push(template.replace(/\$Number\$/g, String(number)).replace(/\$Time\$/g, String(time))); number++; time += d; }
    }
    return { urls, codecs, mimeType };
  }
  const totalDuration = xml.match(/mediaPresentationDuration="PT([\d.]+)S"/)?.[1];
  if (duration > 0 && totalDuration) {
    const count = Math.max(1, Math.ceil((Number(totalDuration) * timescale) / duration));
    for (let i = 0; i < count; i++) { urls.push(template.replace(/\$Number\$/g, String(startNumber + i))); }
  }
  return { urls, codecs, mimeType };
}
export class TidalAudioSource implements AudioSource {
  readonly name = "TIDAL";
  constructor(private readonly client: TidalClient) {}
  owns(id: string): boolean { return TRACK_URL.test(id) || ALBUM_URL.test(id); }
  async available(): Promise<boolean> { const status = await this.client.status(); return status.tokenPresent; }
  async search(query: string, limit: number): Promise<AudioCandidate[]> { return this.client.searchTracks(query, limit); }
  async download(id: string, directory: string): Promise<AudioFile> {
    if (!TRACK_URL.test(id)) throw new TidalError("tidal_link", "Only single TIDAL track links can be downloaded here.");
    return this.client.downloadTrack(id, directory);
  }
  async inspect(rawUrl: string): Promise<AudioInspection> { return this.client.inspectRaw(rawUrl); }
}
