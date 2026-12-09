import type {
  AddDownloadRequest,
  AddDownloadResult,
  DownloadClientAdapter,
  DownloadFileInfo,
  DownloadPeerInfo,
  DownloadState,
  DownloadTrackerInfo,
  EngineDownload,
  EngineLimits,
  EngineStats,
} from "./types.js";
import { WhydahError } from "../lib/errors.js";

interface TransmissionTorrent {
  id: number;
  hashString: string;
  name: string;
  status: number;
  totalSize: number;
  percentDone: number;
  rateDownload: number;
  rateUpload: number;
  uploadRatio: number;
  eta: number;
  downloadDir: string;
  error: number;
  errorString?: string;
  isPrivate?: boolean;
  secondsSeeding?: number;
  peersConnected?: number;
  peersSendingToUs?: number;
  peersGettingFromUs?: number;
  trackerStats?: { host: string; announce: string; lastAnnounceSucceeded: boolean; lastAnnounceResult?: string; seederCount?: number; leecherCount?: number }[];
  files?: { name: string; length: number; bytesCompleted: number; wanted?: boolean; priority?: number }[];
  peers?: { address: string; clientName: string; progress: number; rateToClient: number; rateToPeer: number; flagStr?: string }[];
}

const STATE: Record<number, DownloadState> = {
  0: "paused",
  1: "queued",
  2: "downloading",
  3: "queued",
  4: "downloading",
  5: "seeding",
  6: "seeding",
};

/**
 * Transmission RPC adapter. Uses HTTP Basic auth and the session-id handshake
 * Transmission requires on the first request.
 */
export class TransmissionAdapter implements DownloadClientAdapter {
  id: string;
  version = "1.0.0";
  label: string;
  kind = "torrent" as const;
  private sessionId: string | null = null;

  constructor(private readonly opts: { id?: string; label?: string; url: string; username?: string; password?: string }) {
    this.id = opts.id ?? "transmission";
    this.label = opts.label ?? "Transmission";
  }

  private base(): string {
    return `${this.opts.url.replace(/\/$/, "")}/transmission/rpc`;
  }

  private authHeader(): Record<string, string> {
    if (!this.opts.username) return {};
    return { authorization: `Basic ${Buffer.from(`${this.opts.username}:${this.opts.password ?? ""}`).toString("base64")}` };
  }

  private async rpc<T>(method: string, args: Record<string, unknown> = {}): Promise<T> {
    const send = async (): Promise<Response> =>
      fetch(this.base(), {
        method: "POST",
        headers: {
          "content-type": "application/json",
          ...this.authHeader(),
          ...(this.sessionId ? { "x-transmission-session-id": this.sessionId } : {}),
        },
        body: JSON.stringify({ method, arguments: args }),
        signal: AbortSignal.timeout(20_000),
      });
    let res = await send();
    if (res.status === 409) {
      this.sessionId = res.headers.get("x-transmission-session-id");
      res = await send();
    }
    if (!res.ok) throw new WhydahError("transmission_error", `Transmission ${method} failed (${res.status})`, { status: 502 });
    const data = (await res.json()) as { result: string; arguments?: T };
    if (data.result !== "success") throw new WhydahError("transmission_error", `Transmission: ${data.result}`, { status: 502 });
    return (data.arguments ?? {}) as T;
  }

  async test(): Promise<{ ok: boolean; version?: string; error?: string }> {
    try {
      const data = await this.rpc<{ version: string }>("session-get");
      return { ok: true, version: data.version };
    } catch (err) {
      return { ok: false, error: (err as Error).message };
    }
  }

  async defaultSavePath(): Promise<string | null> {
    try {
      const data = await this.rpc<{ "download-dir": string }>("session-get");
      return data["download-dir"] || null;
    } catch {
      return null;
    }
  }

  async add(request: AddDownloadRequest): Promise<AddDownloadResult> {
    const args: Record<string, unknown> = {};
    if (request.savePath) args["download-dir"] = request.savePath;
    if (request.paused) args.paused = true;
    if (request.source.type === "file") {
      args.metainfo = Buffer.from(request.source.value as Uint8Array).toString("base64");
    } else {
      args.filename = String(request.source.value);
    }
    const data = await this.rpc<{ "torrent-added"?: { hashString: string }; "torrent-duplicate"?: { hashString: string } }>("torrent-add", args);
    const added = data["torrent-added"] ?? data["torrent-duplicate"];
    if (!added) throw new WhydahError("transmission_add_failed", "Transmission did not add the torrent", { status: 502 });
    return { id: added.hashString };
  }

  async list(): Promise<EngineDownload[]> {
    const data = await this.rpc<{ torrents: TransmissionTorrent[] }>("torrent-get", {
      fields: [
        "id", "hashString", "name", "status", "totalSize", "percentDone", "rateDownload", "rateUpload",
        "uploadRatio", "eta", "downloadDir", "error", "errorString", "isPrivate", "secondsSeeding",
        "peersConnected", "peersSendingToUs", "peersGettingFromUs", "trackerStats",
      ],
    });
    return (data.torrents ?? []).map((torrent) => this.map(torrent));
  }

  async get(id: string): Promise<EngineDownload | null> {
    const data = await this.rpc<{ torrents: TransmissionTorrent[] }>("torrent-get", {
      ids: [id],
      fields: [
        "id", "hashString", "name", "status", "totalSize", "percentDone", "rateDownload", "rateUpload",
        "uploadRatio", "eta", "downloadDir", "error", "errorString", "isPrivate", "secondsSeeding",
        "peersConnected", "peersSendingToUs", "peersGettingFromUs", "trackerStats",
      ],
    });
    return data.torrents?.[0] ? this.map(data.torrents[0]) : null;
  }

  private map(torrent: TransmissionTorrent): EngineDownload {
    const state = torrent.status === 0 && torrent.percentDone >= 1 ? "seeding" : STATE[torrent.status] ?? "queued";
    return {
      id: torrent.hashString,
      title: torrent.name,
      kind: "torrent",
      state: torrent.error ? "failed" : state,
      size: torrent.totalSize,
      downloaded: Math.round(torrent.totalSize * torrent.percentDone),
      uploaded: undefined,
      ratio: torrent.uploadRatio,
      downSpeed: torrent.rateDownload,
      upSpeed: torrent.rateUpload,
      eta: torrent.eta > 0 ? torrent.eta : undefined,
      progress: torrent.percentDone,
      savePath: torrent.downloadDir,
      contentPath: torrent.downloadDir,
      seedingTimeSeconds: torrent.secondsSeeding,
      isPrivate: torrent.isPrivate,
      seeds: torrent.peersSendingToUs,
      leechers: torrent.peersGettingFromUs,
      trackers: (torrent.trackerStats ?? []).map((tracker) => ({
        url: tracker.announce,
        status: tracker.lastAnnounceSucceeded ? "working" : "error",
        message: tracker.lastAnnounceResult,
        seeds: tracker.seederCount,
        peers: tracker.leecherCount,
      })),
      error: torrent.errorString || undefined,
    };
  }

  async pause(ids: string[]): Promise<void> {
    await this.rpc("torrent-stop", { ids });
  }

  async resume(ids: string[]): Promise<void> {
    await this.rpc("torrent-start", { ids });
  }

  async remove(id: string, deleteFiles: boolean): Promise<void> {
    await this.rpc("torrent-remove", { ids: [id], "delete-local-data": deleteFiles });
  }

  async recheck(ids: string[]): Promise<void> {
    await this.rpc("torrent-verify", { ids });
  }

  async reannounce(ids: string[]): Promise<void> {
    await this.rpc("torrent-reannounce", { ids });
  }

  async setLocation(ids: string[], path: string): Promise<void> {
    await this.rpc("torrent-set-location", { ids, location: path, move: true });
  }

  async limits(): Promise<EngineLimits> {
    const data = await this.rpc<{ "speed-limit-down": number; "speed-limit-down-enabled": boolean; "speed-limit-up": number; "speed-limit-up-enabled": boolean; "alt-speed-enabled": boolean }>("session-get");
    return {
      downloadLimit: data["speed-limit-down-enabled"] ? data["speed-limit-down"] * 1024 : 0,
      uploadLimit: data["speed-limit-up-enabled"] ? data["speed-limit-up"] * 1024 : 0,
      altSpeedEnabled: data["alt-speed-enabled"],
    };
  }

  async setLimits(limits: Partial<EngineLimits>): Promise<void> {
    const args: Record<string, unknown> = {};
    if (limits.downloadLimit !== undefined) {
      args["speed-limit-down-enabled"] = limits.downloadLimit > 0;
      args["speed-limit-down"] = Math.round(limits.downloadLimit / 1024);
    }
    if (limits.uploadLimit !== undefined) {
      args["speed-limit-up-enabled"] = limits.uploadLimit > 0;
      args["speed-limit-up"] = Math.round(limits.uploadLimit / 1024);
    }
    if (Object.keys(args).length) await this.rpc("session-set", args);
  }

  async stats(): Promise<EngineStats> {
    const data = await this.rpc<{ torrentCount: number; activeTorrentCount: number; downloadSpeed: number; uploadSpeed: number; pausedTorrentCount: number }>("session-stats");
    return {
      downSpeed: data.downloadSpeed,
      upSpeed: data.uploadSpeed,
      activeDownloads: data.activeTorrentCount,
      queued: Math.max(0, data.torrentCount - data.activeTorrentCount - data.pausedTorrentCount),
      seeding: 0,
      paused: data.pausedTorrentCount,
    };
  }

  async files(id: string): Promise<DownloadFileInfo[]> {
    const torrent = await this.getTorrent(id, ["files"]);
    return (torrent?.files ?? []).map((file) => ({
      name: file.name,
      size: file.length,
      progress: file.length ? file.bytesCompleted / file.length : 0,
      priority: file.wanted === false ? "skip" : "normal",
    }));
  }

  async peers(id: string): Promise<DownloadPeerInfo[]> {
    const torrent = await this.getTorrent(id, ["peers"]);
    return (torrent?.peers ?? []).map((peer) => ({
      ip: peer.address,
      client: peer.clientName,
      progress: peer.progress,
      downSpeed: peer.rateToClient,
      upSpeed: peer.rateToPeer,
      flags: peer.flagStr,
    }));
  }

  private async getTorrent(id: string, fields: string[]): Promise<TransmissionTorrent | null> {
    const data = await this.rpc<{ torrents: TransmissionTorrent[] }>("torrent-get", { ids: [id], fields });
    return data.torrents?.[0] ?? null;
  }
}
