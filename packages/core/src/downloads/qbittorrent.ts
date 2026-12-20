import { httpRequest, HttpError } from "../lib/http.js";
import { magnetInfoHash } from "../lib/html.js";
import { WhydahError } from "../lib/errors.js";
import { normalizeTitle } from "../evaluation/matcher.js";
import { classifyTrackerPrivacy } from "./tracker-kind.js";
import { infoHashFromTorrent } from "./torrent.js";
import type {
  AddDownloadRequest,
  AddDownloadResult,
  DownloadClientAdapter,
  DownloadState,
  DownloadTrackerInfo,
  EngineDownload,
  EngineLimits,
  EngineStats,
} from "./types.js";

interface QbtTorrent {
  hash: string;
  name: string;
  state: string;
  size: number;
  completed: number;
  uploaded: number;
  ratio: number;
  dlspeed: number;
  upspeed: number;
  eta: number;
  progress: number;
  category: string;
  tags: string;
  save_path: string;
  content_path: string;
  priority: number;
  seeding_time: number;
  added_on: number;
  completion_on: number;
  tracker?: string;
  num_seeds?: number;
  num_leechs?: number;
}

const STATE_MAP: Record<string, DownloadState> = {
  error: "failed",
  missingFiles: "missing",
  uploading: "seeding",
  pausedUP: "paused",
  queuedUP: "queued",
  stalledUP: "seeding",
  checkingUP: "seeding",
  forcedUP: "seeding",
  allocating: "downloading",
  downloading: "downloading",
  metaDL: "downloading",
  forcedMetaDL: "downloading",
  pausedDL: "paused",
  queuedDL: "queued",
  stalledDL: "stalled",
  checkingDL: "downloading",
  forcedDL: "downloading",
  checkingResumeData: "downloading",
  moving: "moving",
  unknown: "queued",
};

/**
 * qBittorrent Web API v2 adapter. Handles cookie session auth, cookie re-login
 * on 403, and maps every operation the UI exposes. No qBittorrent types leak
 * outside this file.
 */
export class QbittorrentAdapter implements DownloadClientAdapter {
  id: string;
  version = "1.0.0";
  label: string;
  kind = "torrent" as const;
  private cookie: string | null = null;
  private knownCategories: Set<string> | null = null;
  private addQueue: Promise<void> = Promise.resolve();

  constructor(
    private readonly opts: {
      id?: string;
      label?: string;
      url: string;
      username?: string;
      password?: string;
    },
  ) {
    this.id = opts.id ?? "qbittorrent";
    this.label = opts.label ?? "qBittorrent";
  }

  private base(path: string): string {
    return `${this.opts.url.replace(/\/$/, "")}/api/v2${path}`;
  }

  private async login(): Promise<void> {
    const res = await fetch(this.base("/auth/login"), {
      method: "POST",
      headers: { "content-type": "application/x-www-form-urlencoded" },
      body: new URLSearchParams({ username: this.opts.username ?? "", password: this.opts.password ?? "" }),
      signal: AbortSignal.timeout(15_000),
    });
    if (!res.ok) throw new WhydahError("qbt_login_failed", `qBittorrent login failed (${res.status})`, { status: 502 });
    const setCookie = res.headers.get("set-cookie");
    if (!setCookie) throw new WhydahError("qbt_login_failed", "qBittorrent did not return a session cookie", { status: 502 });
    this.cookie = setCookie.split(";")[0]!;
  }

  private async call<T = unknown>(
    path: string,
    opts: { method?: string; query?: Record<string, string | number | boolean | undefined>; form?: Record<string, string | number | boolean | undefined>; body?: BodyInit; headers?: Record<string, string>; expect?: "json" | "text" | "none" } = {},
  ): Promise<T> {
    const attempt = async (): Promise<Response> => {
      const url = this.base(path);
      const headers: Record<string, string> = { ...(this.opts.username ? { cookie: this.cookie ?? "" } : {}), ...opts.headers };
      let body = opts.body;
      if (opts.form) {
        body = new URLSearchParams(Object.entries(opts.form).filter(([, v]) => v !== undefined).map(([k, v]) => [k, String(v)])).toString();
        headers["content-type"] = "application/x-www-form-urlencoded";
      }
      const query = opts.query
        ? "?" + Object.entries(opts.query).filter(([, v]) => v !== undefined).map(([k, v]) => `${encodeURIComponent(k)}=${encodeURIComponent(String(v))}`).join("&")
        : "";
      return fetch(url + query, { method: opts.method ?? "GET", headers, body, signal: AbortSignal.timeout(20_000) });
    };

    if (this.opts.username && !this.cookie) await this.login();
    let res = await attempt();
    if (res.status === 403) {
      await this.login();
      res = await attempt();
    }
    if (!res.ok) {
      throw new HttpError(`qBittorrent ${path} returned ${res.status}`, { status: res.status, transient: res.status >= 500 });
    }
    if (opts.expect === "none") return undefined as T;
    const text = await res.text();
    if (opts.expect === "text") return text as T;
    if (!text) return undefined as T;
    try {
      return JSON.parse(text) as T;
    } catch {
      return text as T;
    }
  }

  async test(): Promise<{ ok: boolean; version?: string; error?: string }> {
    try {
      const version = await this.call<string>("/app/version", { expect: "text" });
      return { ok: true, version };
    } catch (err) {
      return { ok: false, error: (err as Error).message };
    }
  }

  async defaultSavePath(): Promise<string | null> {
    try {
      const path = await this.call<string>("/app/defaultSavePath", { expect: "text" });
      return path.trim() || null;
    } catch {
      return null;
    }
  }

  async add(request: AddDownloadRequest): Promise<AddDownloadResult> {
    // Serialize adds so an untracked URL add can be identified as the one new
    // torrent that appeared after this request (qBittorrent returns no hash).
    const run = this.addQueue.then(() => this.addNow(request), () => this.addNow(request));
    this.addQueue = run.then(() => undefined, () => undefined);
    return run;
  }

  private async addNow(request: AddDownloadRequest): Promise<AddDownloadResult> {
    if (request.category) await this.ensureCategory(request.category).catch(() => undefined);
    // Private trackers hand over .torrent bytes, so derive the hash from the
    // metainfo; magnets carry it in the URI. qBittorrent's torrent id is the
    // info hash, which lets a grab be matched without title guessing.
    const fileHash =
      request.source.type === "file" && request.source.value instanceof Uint8Array
        ? infoHashFromTorrent(request.source.value)
        : null;
    const hash = extractHash(request) ?? fileHash;
    // A URL add carries no hash. qBittorrent answers "Ok." before fetching the
    // .torrent, and the resulting torrent's name is the inner file name (often
    // unrelated to the release title), so snapshot the existing ids and find
    // the new one afterwards instead of failing a grab that did work.
    const before = hash ? null : await this.torrentIds().catch(() => null);
    const form: Record<string, string> = {};
    if (request.category) form.category = request.category;
    if (request.tags?.length) form.tags = request.tags.join(",");
    if (request.savePath) form.savepath = request.savePath;
    if (request.paused) form.paused = "true";
    if (request.sequential) form.sequentialDownload = "true";
    if (request.priority === "high") form.upLimit = "";
    let body: BodyInit | undefined;
    const headers: Record<string, string> = {};
    let path = "/torrents/add";
    if (request.source.type === "file" && request.source.value instanceof Uint8Array) {
      const fd = new FormData();
      for (const [k, v] of Object.entries(form)) fd.append(k, v);
      fd.append("torrents", new Blob([request.source.value as BlobPart]), request.title ? `${request.title}.torrent` : "upload.torrent");
      body = fd;
    } else {
      const value = typeof request.source.value === "string" ? request.source.value : new TextDecoder().decode(request.source.value);
      if (request.source.type === "magnet") form.urls = value;
      else {
        // URL source: let qBittorrent fetch it (keeps the auth/cookies in one place).
        form.urls = value;
      }
    }
    let responseText = "";
    if (body) {
      const res = await fetch(this.base(path), { method: "POST", headers: { ...headers, ...(this.cookie ? { cookie: this.cookie } : {}) }, body, signal: AbortSignal.timeout(60_000) });
      if (!res.ok) throw new WhydahError("qbt_add_failed", `qBittorrent rejected the torrent (${res.status})`, { status: 502 });
      responseText = await res.text().catch(() => "");
    } else {
      responseText = (await this.call<string>("/torrents/add", { method: "POST", form, expect: "text" })) ?? "";
    }
    if (/fail/i.test(responseText)) {
      // qBittorrent answers "Fails." for any add error, including a torrent
      // that is already in the session. Reuse it instead of failing a grab
      // that was already satisfied.
      const existing = (hash ? await this.findByHash(hash) : null) ?? (await this.findByTitle(request.title ?? ""));
      if (existing) return { id: existing };
      throw new WhydahError("qbt_add_failed", `qBittorrent rejected the torrent: ${responseText.trim() || "Fails."}`, { status: 502 });
    }
    if (hash) return { id: hash };
    const found = (await this.waitForAddedTorrent(before, request.title ?? "")) ?? (await this.findByTitle(request.title ?? ""));
    if (!found) throw new WhydahError("qbt_add_unresolved", "Torrent was added but could not be located in qBittorrent", { status: 502 });
    return { id: found };
  }

  private async torrentIds(): Promise<Set<string>> {
    return new Set((await this.list()).map((d) => d.id.toLowerCase()));
  }

  /** Waits for the single torrent added after the pre-add snapshot to appear. */
  private async waitForAddedTorrent(before: Set<string> | null, title: string, timeoutMs = 15_000): Promise<string | null> {
    if (!before) return null;
    const deadline = Date.now() + timeoutMs;
    let fallback: string | null = null;
    while (Date.now() < deadline) {
      const fresh = (await this.list().catch(() => [])).filter((d) => !before.has(d.id.toLowerCase()));
      if (fresh.length === 1) return fresh[0]!.id;
      if (fresh.length > 1) {
        const byTitle = this.pickByTitle(fresh, title);
        if (byTitle) return byTitle.id;
        fallback ??= fresh[0]!.id;
      }
      await new Promise((r) => setTimeout(r, 500));
    }
    return fallback;
  }

  /** Picks the torrent whose name best matches a release title. */
  private pickByTitle(list: EngineDownload[], title: string): EngineDownload | null {
    if (!title) return null;
    const exact = list.find((d) => d.title === title);
    if (exact) return exact;
    const wanted = normalizeTitle(title);
    if (!wanted) return null;
    const wantedTokens = new Set(wanted.split(" ").filter(Boolean));
    const ep = (value: string) => /(?:^|\s)s\d{1,3}e\d{1,4}(?:\s|$)/i.exec(value)?.[0]?.trim().toLowerCase() ?? null;
    const wantedEp = ep(wanted);
    let best: { item: EngineDownload; score: number } | null = null;
    for (const item of list) {
      const candidate = normalizeTitle(item.title.replace(/\.[a-z0-9]{2,4}$/i, ""));
      if (!candidate) continue;
      let score = 0;
      if (candidate === wanted) score = 100;
      else if (candidate.includes(wanted) || wanted.includes(candidate)) score = 80;
      else {
        const tokens = new Set(candidate.split(" ").filter(Boolean));
        const common = [...wantedTokens].filter((t) => tokens.has(t)).length;
        score = Math.round((common / Math.max(1, Math.min(wantedTokens.size, tokens.size))) * 70);
      }
      // A different SxxEyy is a different episode, not a duplicate release.
      const candidateEp = ep(candidate);
      if (wantedEp && candidateEp && wantedEp !== candidateEp) score = 0;
      if (score > 0 && (!best || score > best.score)) best = { item, score };
    }
    return best && best.score >= 55 ? best.item : null;
  }

  private async findByHash(hash: string): Promise<string | null> {
    const list = await this.list();
    return list.find((d) => d.id.toLowerCase() === hash.toLowerCase())?.id ?? null;
  }

  private async findByTitle(title: string): Promise<string | null> {
    if (!title) return null;
    for (let i = 0; i < 10; i++) {
      const list = await this.list();
      const hit = this.pickByTitle(list, title);
      if (hit) return hit.id;
      await new Promise((r) => setTimeout(r, 500));
    }
    return null;
  }

  /** Full tracker list for one torrent; used when /torrents/info has no current tracker. */
  async trackers(id: string): Promise<DownloadTrackerInfo[]> {
    const trackers = await this.call<{ url: string; status: number; num_peers: number; num_seeds: number; tier: number; msg?: string }[]>(
      "/torrents/trackers",
      { query: { hash: id } },
    );
    return (trackers ?? []).map(mapQbtTracker);
  }

  async list(): Promise<EngineDownload[]> {
    const torrents = await this.call<QbtTorrent[]>("/torrents/info");
    return (torrents ?? []).map((t) => this.map(t));
  }

  async get(id: string): Promise<EngineDownload | null> {
    const list = await this.call<QbtTorrent[]>("/torrents/info", { query: { hashes: id } });
    const t = list?.[0];
    return t ? this.map(t) : null;
  }

  async pause(ids: string[]): Promise<void> {
    await this.call("/torrents/pause", { method: "POST", form: { hashes: ids.join("|") } });
  }

  async resume(ids: string[]): Promise<void> {
    await this.call("/torrents/resume", { method: "POST", form: { hashes: ids.join("|") } });
  }

  async pauseAll(): Promise<void> {
    await this.pause((await this.list()).map((d) => d.id));
  }

  async resumeAll(): Promise<void> {
    await this.resume((await this.list()).map((d) => d.id));
  }

  async remove(id: string, deleteFiles: boolean): Promise<void> {
    await this.call("/torrents/delete", { method: "POST", form: { hashes: id, deleteFiles } });
  }

  async recheck(ids: string[]): Promise<void> {
    await this.call("/torrents/recheck", { method: "POST", form: { hashes: ids.join("|") } });
  }

  async reannounce(ids: string[]): Promise<void> {
    await this.call("/torrents/reannounce", { method: "POST", form: { hashes: ids.join("|") } });
  }

  async setPriority(ids: string[], priority: "low" | "normal" | "high"): Promise<void> {
    const top = priority === "high";
    await this.call(top ? "/torrents/topPrio" : "/torrents/bottomPrio", { method: "POST", form: { hashes: ids.join("|") } });
  }

  async setFilePriority(id: string, files: { name: string; priority: "skip" | "low" | "normal" | "high" }[]): Promise<void> {
    const info = await this.call<{ files: { name: string; index: number }[] }>("/torrents/files", { query: { hash: id } });
    const wanted = new Map(files.map((f) => [f.name, f.priority]));
    const value = { skip: 0, low: 1, normal: 6, high: 7 } as const;
    const indexes = (info.files ?? []).filter((f) => wanted.has(f.name)).map((f) => f.index);
    const priorities = (info.files ?? []).filter((f) => wanted.has(f.name)).map((f) => value[wanted.get(f.name)!]);
    if (indexes.length === 0) return;
    await this.call("/torrents/filePrio", { method: "POST", form: { hash: id, id: indexes.join("|"), priority: priorities.join("|") } });
  }

  async setCategory(ids: string[], category: string): Promise<void> {
    await this.call("/torrents/setCategory", { method: "POST", form: { hashes: ids.join("|"), category } });
  }

  async ensureCategory(category: string): Promise<{ created: boolean; error?: string }> {
    try {
      if (!this.knownCategories) {
        const categories = await this.call<Record<string, unknown>>("/torrents/categories");
        this.knownCategories = new Set(Object.keys(categories ?? {}));
      }
      if (this.knownCategories.has(category)) return { created: false };
      await this.call("/torrents/createCategory", { method: "POST", form: { category } });
      this.knownCategories.add(category);
      return { created: true };
    } catch (err) {
      return { created: false, error: (err as Error).message };
    }
  }

  async setTags(ids: string[], tags: string[]): Promise<void> {
    await this.call("/torrents/addTags", { method: "POST", form: { hashes: ids.join("|"), tags: tags.join(",") } });
  }

  async setLocation(ids: string[], path: string): Promise<void> {
    await this.call("/torrents/setLocation", { method: "POST", form: { hashes: ids.join("|"), location: path } });
  }

  async setSequential(id: string, sequential: boolean): Promise<void> {
    await this.call("/torrents/setSequentialDownload", { method: "POST", form: { hashes: id, value: sequential } });
  }

  async moveQueue(id: string, position: "top" | "up" | "down" | "bottom"): Promise<void> {
    await this.call(`/torrents/${position}Prio`, { method: "POST", form: { hashes: id } });
  }

  async limits(): Promise<EngineLimits> {
    const prefs = await this.call<Record<string, unknown>>("/app/preferences");
    return {
      downloadLimit: Number(prefs.dl_limit ?? 0),
      uploadLimit: Number(prefs.up_limit ?? 0),
      altSpeedEnabled: Boolean(prefs.alt_dl_limit),
      alternativeLimit: Number(prefs.alt_dl_limit ?? 0),
      queueingEnabled: prefs.queueing_enabled !== false,
      maxActiveDownloads: Number(prefs.max_active_downloads ?? 3),
      maxActiveUploads: Number(prefs.max_active_uploads ?? 3),
      maxActiveTorrents: Number(prefs.max_active_torrents ?? 5),
      maxActiveCheckingTorrents: Number(prefs.max_active_checking_torrents ?? 1),
      dontCountSlowTorrents: prefs.dont_count_slow_torrents === true,
      slowTorrentDlRateThreshold: Number(prefs.slow_torrent_dl_rate_threshold ?? 2),
      slowTorrentUpRateThreshold: Number(prefs.slow_torrent_ul_rate_threshold ?? 2),
      maxConnections: Number(prefs.max_connec ?? 500),
      maxConnectionsPerTorrent: Number(prefs.max_connec_per_torrent ?? 100),
      maxUploads: Number(prefs.max_uploads ?? 20),
      maxUploadsPerTorrent: Number(prefs.max_uploads_per_torrent ?? 4),
      listenPort: Number(prefs.listen_port ?? 6881),
    };
  }

  async setLimits(limits: Partial<EngineLimits>): Promise<void> {
    const form: Record<string, string | number | boolean> = {};
    if (limits.downloadLimit !== undefined) form.dl_limit = limits.downloadLimit;
    if (limits.uploadLimit !== undefined) form.up_limit = limits.uploadLimit;
    if (limits.alternativeLimit !== undefined) form.alt_dl_limit = limits.alternativeLimit;
    if (limits.queueingEnabled !== undefined) form.queueing_enabled = limits.queueingEnabled;
    if (limits.maxActiveDownloads !== undefined) form.max_active_downloads = limits.maxActiveDownloads;
    if (limits.maxActiveUploads !== undefined) form.max_active_uploads = limits.maxActiveUploads;
    if (limits.maxActiveTorrents !== undefined) form.max_active_torrents = limits.maxActiveTorrents;
    if (limits.maxActiveCheckingTorrents !== undefined) form.max_active_checking_torrents = limits.maxActiveCheckingTorrents;
    if (limits.dontCountSlowTorrents !== undefined) form.dont_count_slow_torrents = limits.dontCountSlowTorrents;
    if (limits.slowTorrentDlRateThreshold !== undefined) form.slow_torrent_dl_rate_threshold = limits.slowTorrentDlRateThreshold;
    if (limits.slowTorrentUpRateThreshold !== undefined) form.slow_torrent_ul_rate_threshold = limits.slowTorrentUpRateThreshold;
    if (limits.maxConnections !== undefined) form.max_connec = limits.maxConnections;
    if (limits.maxConnectionsPerTorrent !== undefined) form.max_connec_per_torrent = limits.maxConnectionsPerTorrent;
    if (limits.maxUploads !== undefined) form.max_uploads = limits.maxUploads;
    if (limits.maxUploadsPerTorrent !== undefined) form.max_uploads_per_torrent = limits.maxUploadsPerTorrent;
    if (limits.listenPort !== undefined) {
      form.listen_port = limits.listenPort;
      // A forwarded port must stay fixed; random_port would silently break it.
      form.random_port = false;
    }
    if (limits.altSpeedEnabled !== undefined) {
      await this.call("/transfer/setAlternativeSpeedLimitsMode", { method: "POST", form: { enabled: limits.altSpeedEnabled } });
    }
    if (Object.keys(form).length) await this.call("/app/setPreferences", { method: "POST", form: { json: JSON.stringify(form) } });
  }

  async stats(): Promise<EngineStats> {
    const transfer = await this.call<{ dl_info_speed: number; up_info_speed: number; free_space_on_disk?: number }>("/transfer/info");
    const list = await this.list();
    return {
      downSpeed: transfer?.dl_info_speed ?? 0,
      upSpeed: transfer?.up_info_speed ?? 0,
      activeDownloads: list.filter((d) => d.state === "downloading" || d.state === "stalled").length,
      queued: list.filter((d) => d.state === "queued").length,
      seeding: list.filter((d) => d.state === "seeding").length,
      paused: list.filter((d) => d.state === "paused").length,
      freeSpaceBytes: transfer?.free_space_on_disk,
    };
  }

  /** Torrent detail: files, trackers, peers — the parts of the drawer UI. */
  async details(id: string): Promise<{ files: EngineDownload["files"]; trackers: EngineDownload["trackers"]; peers: EngineDownload["peers"] }> {
    const [files, trackers, peers] = await Promise.all([
      this.call<{ name: string; size: number; progress: number; priority: number }[]>("/torrents/files", { query: { hash: id } }),
      this.call<{ url: string; status: number; num_peers: number; num_seeds: number; tier: number; msg?: string }[]>("/torrents/trackers", { query: { hash: id } }),
      this.call<{ ip: string; client: string; progress: number; dl_speed: number; up_speed: number; flags: string; country?: string }[]>("/sync/torrentPeers", { query: { hash: id } }),
    ]);
    const prio = ["skip", "low", "normal", "high"] as const;
    return {
      files: (files ?? []).map((f) => ({ name: f.name, size: f.size, progress: f.progress, priority: prio[f.priority] ?? "normal" })),
      trackers: (trackers ?? []).map(mapQbtTracker),
      peers: Object.values((peers as unknown as { peers?: Record<string, { ip: string; client: string; progress: number; dl_speed: number; up_speed: number; flags: string; country?: string }> })?.peers ?? {}).map((p) => ({
        ip: p.ip,
        client: p.client,
        progress: p.progress,
        downSpeed: p.dl_speed,
        upSpeed: p.up_speed,
        flags: p.flags,
        country: p.country,
      })),
    };
  }

  private map(t: QbtTorrent): EngineDownload {
    const trackerUrl = t.tracker?.trim() || undefined;
    // qBittorrent does not expose a reliable private flag in /torrents/info, so
    // classify from the current tracker URL. `tracker` is empty while nothing
    // is in "working" status (right after a restart, during announce backoff,
    // etc.); an unknown/absent tracker must NEVER be treated as public, or the
    // condition-less "pause public torrents" policy wipes out every torrent the
    // moment the container comes up. Only a positively-identified public
    // tracker (and no passkey) makes a torrent public.
    const trackerPrivacy = classifyTrackerPrivacy(trackerUrl);
    const isPrivate = trackerPrivacy !== "public";
    return {
      id: t.hash,
      title: t.name,
      kind: "torrent",
      state: STATE_MAP[t.state] ?? "queued",
      size: t.size,
      downloaded: t.completed,
      uploaded: t.uploaded,
      ratio: t.ratio,
      downSpeed: t.dlspeed,
      upSpeed: t.upspeed,
      eta: t.eta > 0 ? t.eta : undefined,
      progress: t.progress,
      category: t.category || undefined,
      tags: t.tags ? t.tags.split(",").map((tag) => tag.trim()).filter(Boolean) : [],
      savePath: t.save_path,
      contentPath: t.content_path,
      seedingTimeSeconds: t.seeding_time,
      seeds: t.num_seeds,
      leechers: t.num_leechs,
      trackerUrl,
      isPrivate,
      isPublic: !isPrivate,
      trackerPrivacy,
      addedAt: t.added_on ? t.added_on * 1000 : undefined,
      completedAt: t.completion_on && t.completion_on > 0 ? t.completion_on * 1000 : undefined,
    };
  }
}

function mapQbtTracker(t: { url: string; status: number; num_peers?: number; num_seeds?: number; tier?: number; msg?: string }): DownloadTrackerInfo {
  return {
    url: t.url,
    status: t.status === 2 ? "working" : t.status === 1 ? "updating" : t.status === 4 ? "error" : "unknown",
    peers: t.num_peers,
    seeds: t.num_seeds,
    tier: t.tier,
    message: t.msg,
  };
}

function extractHash(request: AddDownloadRequest): string | null {
  if (request.source.type === "magnet" && typeof request.source.value === "string") {
    return magnetInfoHash(request.source.value) ?? null;
  }
  return null;
}
