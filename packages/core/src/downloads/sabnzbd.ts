import { httpRequest, HttpError } from "../lib/http.js";
import { WhydahError } from "../lib/errors.js";
import type {
  AddDownloadRequest,
  AddDownloadResult,
  DownloadClientAdapter,
  DownloadState,
  EngineDownload,
  EngineLimits,
  EngineStats,
  UsenetServerConfig,
} from "./types.js";

interface SabSlot {
  nzo_id: string;
  filename: string;
  status: string;
  mb: string;
  mbleft: string;
  percentage: string;
  mbmissing?: string;
  category?: string;
  script?: string;
  timeleft?: string;
  priority?: string;
  avg_age?: string;
}

const STATUS_MAP: Record<string, DownloadState> = {
  Downloading: "downloading",
  Queued: "queued",
  Paused: "paused",
  "Checking": "downloading",
  "Repairing": "downloading",
  Extracting: "moving",
  "Fetching": "downloading",
  "Verifying": "downloading",
  Completed: "completed",
  Failed: "failed",
  Deleted: "failed",
};

/**
 * SABnzbd adapter. Queue + history + servers + categories, mapped onto the
 * engine-agnostic download model. Auth via API key in the query string.
 */
export class SabnzbdAdapter implements DownloadClientAdapter {
  id: string;
  version = "1.0.0";
  label: string;
  kind = "usenet" as const;

  constructor(
    private readonly opts: { id?: string; label?: string; url: string; apiKey: string; category?: string },
  ) {
    this.id = opts.id ?? "sabnzbd";
    this.label = opts.label ?? "SABnzbd";
  }

  private base(): string {
    return `${this.opts.url.replace(/\/$/, "")}/api`;
  }

  private async call<T>(mode: string, extra: Record<string, string | number | boolean | undefined> = {}): Promise<T> {
    const res = await httpRequest<T & { status?: boolean; error?: string }>(this.base(), {
      query: { mode, output: "json", apikey: this.opts.apiKey, ...extra },
      timeoutMs: 30_000,
    });
    if (res.data && typeof res.data === "object" && "status" in res.data && res.data.status === false && res.data.error) {
      throw new WhydahError("sab_error", `SABnzbd: ${res.data.error}`, { status: 502 });
    }
    return res.data as T;
  }

  async test(): Promise<{ ok: boolean; version?: string; error?: string }> {
    try {
      const data = await this.call<{ version: string }>("version");
      return { ok: true, version: data.version };
    } catch (err) {
      return { ok: false, error: (err as Error).message };
    }
  }

  async defaultSavePath(): Promise<string | null> {
    try {
      const cfg = await this.call<{ config: { misc?: { download_dir?: string } } }>("get_config", { section: "misc" });
      return cfg.config?.misc?.download_dir?.trim() || null;
    } catch {
      return null;
    }
  }

  async add(request: AddDownloadRequest): Promise<AddDownloadResult> {
    if (request.source.type === "magnet") {
      throw new WhydahError("sab_invalid", "Magnet links are not supported by Usenet clients", { status: 400 });
    }
    const value = typeof request.source.value === "string" ? request.source.value : new TextDecoder().decode(request.source.value);
    const mode = request.source.type === "file" ? "addloc" : "addurl";
    const data = await this.call<{ nzo_ids?: string[] }>(mode, {
      name: value,
      nzbname: request.title,
      cat: request.category ?? this.opts.category,
      priority: request.priority === "high" ? 2 : request.priority === "low" ? 0 : 1,
      pp: 3,
    });
    const id = data.nzo_ids?.[0];
    if (!id) throw new WhydahError("sab_add_failed", "SABnzbd did not return an NZO id", { status: 502 });
    return { id };
  }

  async list(): Promise<EngineDownload[]> {
    const queue = await this.call<{ queue: { slots: SabSlot[] } }>("queue");
    const history = await this.call<{ history: { slots: SabSlot[] } }>("history", { limit: 50 });
    const map = (s: SabSlot, fromHistory: boolean, index: number): EngineDownload => {
      const size = Math.round(Number(s.mb || 0) * 1024 * 1024);
      const left = Math.round(Number(s.mbleft || 0) * 1024 * 1024);
      const pct = fromHistory ? (STATUS_MAP[s.status] === "completed" ? 100 : Number(s.percentage ?? 0)) : Number(s.percentage ?? 0);
      return {
        id: s.nzo_id,
        title: s.filename,
        kind: "usenet",
        state: STATUS_MAP[s.status] ?? (fromHistory ? "completed" : "downloading"),
        size,
        downloaded: Math.max(0, size - left),
        downSpeed: 0,
        upSpeed: 0,
        progress: pct / 100,
        category: s.category,
        queuePosition: fromHistory ? undefined : index,
        error: s.status === "Failed" ? (s.mbmissing ? `Missing ${s.mbmissing} MB` : "Download failed") : undefined,
      };
    };
    return [
      ...(queue.queue?.slots ?? []).map((s, i) => map(s, false, i)),
      ...(history.history?.slots ?? []).map((s, i) => map(s, true, i)),
    ];
  }

  async get(id: string): Promise<EngineDownload | null> {
    const all = await this.list();
    return all.find((d) => d.id === id) ?? null;
  }

  async pause(ids: string[]): Promise<void> {
    for (const id of ids) await this.call("queue", { name: "pause", value: id });
  }

  async resume(ids: string[]): Promise<void> {
    for (const id of ids) await this.call("queue", { name: "resume", value: id });
  }

  async remove(id: string, deleteFiles: boolean): Promise<void> {
    const inQueue = (await this.list()).some((d) => d.id === id && (d.state === "downloading" || d.state === "queued" || d.state === "paused"));
    if (inQueue) await this.call("queue", { name: "delete", value: id, del_files: deleteFiles ? 1 : 0 });
    else await this.call("history", { name: "delete", value: id, del_files: deleteFiles ? 1 : 0 });
  }

  async setPriority(ids: string[], priority: "low" | "normal" | "high"): Promise<void> {
    const p = priority === "high" ? 2 : priority === "low" ? 0 : 1;
    for (const id of ids) await this.call("queue", { name: "priority", value: id, value2: p });
  }

  async moveQueue(id: string, position: "top" | "up" | "down" | "bottom"): Promise<void> {
    const map = { top: "switch", up: "switch", down: "switch", bottom: "switch" } as const;
    // SAB exposes switch (top) and switch_prev/switch_next semantics via value2 offsets.
    const action = position === "top" ? "switch" : position === "up" ? "switch_prev" : position === "down" ? "switch_next" : "switch";
    await this.call("queue", { name: action, value: id, value2: map[position] });
  }

  async limits(): Promise<EngineLimits> {
    const cfg = await this.call<{ config: { misc?: { speedlimit?: string } } }>("get_config", { section: "misc" });
    const limit = Number(cfg.config?.misc?.speedlimit ?? 0);
    return { downloadLimit: limit > 0 ? limit * 1024 : 0, uploadLimit: 0 };
  }

  async setLimits(limits: Partial<EngineLimits>): Promise<void> {
    if (limits.downloadLimit !== undefined) {
      await this.call("config", { name: "set_speedlimit", value: limits.downloadLimit > 0 ? Math.round(limits.downloadLimit / 1024) : 0 });
    }
  }

  async stats(): Promise<EngineStats> {
    const queue = await this.call<{ queue: { speed?: string; kbpersec?: string; diskspace1?: string; diskspace1_norm?: string } }>("queue");
    const kb = Number(queue.queue?.kbpersec ?? 0);
    const all = await this.list();
    return {
      downSpeed: Math.round(kb * 1024),
      upSpeed: 0,
      activeDownloads: all.filter((d) => d.state === "downloading").length,
      queued: all.filter((d) => d.state === "queued").length,
      seeding: 0,
      paused: all.filter((d) => d.state === "paused").length,
    };
  }

  async pauseAll(): Promise<void> {
    await this.call("pause");
  }

  async resumeAll(): Promise<void> {
    await this.call("resume");
  }

  async servers(): Promise<UsenetServerConfig[]> {
    const cfg = await this.call<{ config: { servers: { name: string; host: string; port: number; username?: string; enable: number; priority: number; connections: number; ssl?: number }[] } }>(
      "get_config",
      { section: "servers" },
    );
    return (cfg.config?.servers ?? []).map((s) => ({
      name: s.name,
      host: s.host,
      port: s.port,
      username: s.username,
      ssl: !!s.ssl,
      priority: s.priority,
      connections: s.connections,
      enabled: !!s.enable,
    }));
  }

  async setServers(servers: UsenetServerConfig[]): Promise<void> {
    const cfg = await this.call<{ config: { servers: Record<string, unknown>[] } }>("get_config", { section: "servers" });
    const existing = cfg.config?.servers ?? [];
    for (const server of servers) {
      const match = existing.find((e) => e.name === server.name || e.host === server.host);
      const payload: Record<string, string | number> = {
        name: server.name,
        host: server.host,
        port: server.port,
        username: server.username ?? "",
        password: server.password ?? "",
        ssl: server.ssl ? 1 : 0,
        priority: server.priority,
        connections: server.connections,
        enable: server.enabled ? 1 : 0,
      };
      if (match && match.section) {
        await this.call("config", { section: "servers", keyword: String(match.section), ...payload });
      } else {
        await this.call("config", { section: "servers", name: "create", ...payload });
      }
    }
  }
}

/** Kept for callers that need to distinguish SAB HTTP failures. */
export { HttpError };
