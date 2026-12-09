import type {
  AddDownloadRequest,
  AddDownloadResult,
  DownloadClientAdapter,
  DownloadState,
  EngineDownload,
  EngineLimits,
  EngineStats,
} from "./types.js";
import { WhydahError } from "../lib/errors.js";

interface NzbGroup {
  NZBID: number;
  NZBName: string;
  Category?: string;
  FileSizeMB: number;
  DownloadedMB: number;
  RemainingSizeMB: number;
  Status: string;
  DestDir?: string;
  MaxPriority?: number;
  Health?: number;
}

interface NzbHistory extends NzbGroup {
  ID?: number;
}

const STATE: Record<string, DownloadState> = {
  QUEUED: "queued",
  PAUSED: "paused",
  DOWNLOADING: "downloading",
  FETCHING: "downloading",
  PP_QUEUED: "moving",
  LOADING_PARS: "moving",
  VERIFYING_SOURCES: "moving",
  REPAIRING: "moving",
  VERIFYING_REPAIRED: "moving",
  RENAMING: "moving",
  UNPACKING: "moving",
  MOVING: "moving",
  EXECUTING: "moving",
  FAILURE: "failed",
  DELETED: "failed",
  SUCCESS: "completed",
  POSTPROCESSING: "moving",
};

/** NZBGet JSON-RPC adapter. */
export class NzbgetAdapter implements DownloadClientAdapter {
  id: string;
  version = "1.0.0";
  label: string;
  kind = "usenet" as const;

  constructor(private readonly opts: { id?: string; label?: string; url: string; username?: string; password?: string; category?: string }) {
    this.id = opts.id ?? "nzbget";
    this.label = opts.label ?? "NZBGet";
  }

  private base(): string {
    return `${this.opts.url.replace(/\/$/, "")}/jsonrpc`;
  }

  private headers(): Record<string, string> {
    const headers: Record<string, string> = { "content-type": "application/json" };
    if (this.opts.username) {
      headers.authorization = `Basic ${Buffer.from(`${this.opts.username}:${this.opts.password ?? ""}`).toString("base64")}`;
    }
    return headers;
  }

  private async rpc<T>(method: string, params: unknown[] = []): Promise<T> {
    const res = await fetch(this.base(), {
      method: "POST",
      headers: this.headers(),
      body: JSON.stringify({ version: "1.1", method, params }),
      signal: AbortSignal.timeout(20_000),
    });
    if (!res.ok) throw new WhydahError("nzbget_error", `NZBGet ${method} failed (${res.status})`, { status: 502 });
    const data = (await res.json()) as { result?: T; error?: { message?: string } };
    if (data.error) throw new WhydahError("nzbget_error", `NZBGet: ${data.error.message ?? "request failed"}`, { status: 502 });
    return data.result as T;
  }

  async test(): Promise<{ ok: boolean; version?: string; error?: string }> {
    try {
      const version = await this.rpc<string>("version");
      return { ok: true, version };
    } catch (err) {
      return { ok: false, error: (err as Error).message };
    }
  }

  async defaultSavePath(): Promise<string | null> {
    try {
      const status = await this.rpc<{ DownloadDir?: string }>("status");
      return status.DownloadDir || null;
    } catch {
      return null;
    }
  }

  async add(request: AddDownloadRequest): Promise<AddDownloadResult> {
    const isFile = request.source.type === "file";
    const params: Record<string, unknown> = {
      NZBFilename: request.title ? `${request.title}.nzb` : "download.nzb",
      Category: request.category ?? this.opts.category ?? "",
      Priority: request.priority === "high" ? 1 : request.priority === "low" ? -1 : 0,
      AddPaused: !!request.paused,
    };
    if (isFile) params.Content = Buffer.from(request.source.value as Uint8Array).toString("base64");
    else params.URL = String(request.source.value);
    const id = await this.rpc<number>("append", [params]);
    if (!id) throw new WhydahError("nzbget_add_failed", "NZBGet did not return an NZB id", { status: 502 });
    return { id: String(id) };
  }

  private map(item: NzbGroup, fromHistory = false): EngineDownload {
    const size = Math.round(Number(item.FileSizeMB || 0) * 1024 * 1024);
    const remaining = Math.round(Number(item.RemainingSizeMB || 0) * 1024 * 1024);
    const downloaded = fromHistory ? size : Math.min(size, Math.round(Number(item.DownloadedMB || 0) * 1024 * 1024));
    const status = fromHistory && item.Status === "SUCCESS" ? "completed" : STATE[item.Status] ?? "queued";
    return {
      id: String(item.NZBID ?? (item as NzbHistory).ID ?? ""),
      title: item.NZBName,
      kind: "usenet",
      state: status,
      size,
      downloaded,
      downSpeed: 0,
      upSpeed: 0,
      progress: size ? downloaded / size : 0,
      category: item.Category || undefined,
      savePath: item.DestDir,
      contentPath: item.DestDir,
      error: item.Status === "FAILURE" ? "NZBGet reported a failure" : undefined,
      completedAt: fromHistory ? undefined : undefined,
    };
  }

  async list(): Promise<EngineDownload[]> {
    const [queue, history] = await Promise.all([
      this.rpc<{ groups?: NzbGroup[] }>("listgroups"),
      this.rpc<{ history?: NzbHistory[] }>("history", [false]).catch(() => ({ history: [] })),
    ]);
    return [
      ...(queue.groups ?? []).map((group) => this.map(group)),
      ...(history.history ?? []).map((item) => this.map(item, true)),
    ];
  }

  async get(id: string): Promise<EngineDownload | null> {
    const list = await this.list();
    return list.find((item) => item.id === id) ?? null;
  }

  async pause(ids: string[]): Promise<void> {
    await this.rpc("editqueue", ["GroupPause", "", ids.map(Number)]);
  }

  async resume(ids: string[]): Promise<void> {
    await this.rpc("editqueue", ["GroupResume", "", ids.map(Number)]);
  }

  async remove(id: string, deleteFiles: boolean): Promise<void> {
    const numeric = Number(id);
    try {
      await this.rpc("editqueue", [deleteFiles ? "GroupDelete" : "GroupPark", "", [numeric]]);
    } catch {
      await this.rpc("editqueue", [deleteFiles ? "HistoryDelete" : "HistoryPark", "", [numeric]]);
    }
  }

  async pauseAll(): Promise<void> {
    await this.rpc("pausedownload");
  }

  async resumeAll(): Promise<void> {
    await this.rpc("resumedownload");
  }

  async limits(): Promise<EngineLimits> {
    const status = await this.rpc<{ DownloadLimit?: number }>("status");
    return { downloadLimit: Number(status.DownloadLimit ?? 0) * 1024, uploadLimit: 0 };
  }

  async setLimits(limits: Partial<EngineLimits>): Promise<void> {
    if (limits.downloadLimit !== undefined) {
      await this.rpc("config", [{ DownloadLimit: Math.round(limits.downloadLimit / 1024) }]);
    }
  }

  async stats(): Promise<EngineStats> {
    const status = await this.rpc<{ DownloadRate?: number; RemainingSizeMB?: number; FreeDiskSpaceMB?: number; DownloadLimit?: number }>("status");
    return {
      downSpeed: Number(status.DownloadRate ?? 0) * 1024,
      upSpeed: 0,
      activeDownloads: 0,
      queued: 0,
      seeding: 0,
      paused: 0,
      freeSpaceBytes: status.FreeDiskSpaceMB ? Number(status.FreeDiskSpaceMB) * 1024 * 1024 : undefined,
    };
  }
}
