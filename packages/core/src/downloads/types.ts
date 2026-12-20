import type { AdapterBase } from "../providers/registry.js";

/**
 * Engine-agnostic download model. The UI and orchestration only ever see this;
 * qBittorrent/SABnzbd specifics stay inside their adapters.
 */
export type DownloadKind = "torrent" | "usenet";

export type DownloadState =
  | "queued"
  | "downloading"
  | "stalled"
  | "paused"
  | "seeding"
  | "completed"
  | "moving"
  | "importing"
  | "failed"
  | "missing";

export interface DownloadFileInfo {
  name: string;
  size: number;
  progress: number;
  priority: "skip" | "low" | "normal" | "high";
}

export interface DownloadTrackerInfo {
  url: string;
  status: "working" | "updating" | "error" | "unknown";
  message?: string;
  peers?: number;
  seeds?: number;
  tier?: number;
}

export interface DownloadPeerInfo {
  ip: string;
  client: string;
  progress: number;
  downSpeed: number;
  upSpeed: number;
  flags?: string;
  country?: string;
}

export interface EngineDownload {
  /** Engine-native id (info hash for torrents, nzo_id for usenet). */
  id: string;
  title: string;
  kind: DownloadKind;
  state: DownloadState;
  size: number;
  downloaded: number;
  uploaded?: number;
  ratio?: number;
  downSpeed: number;
  upSpeed: number;
  eta?: number;
  progress: number;
  category?: string;
  tags?: string[];
  savePath?: string;
  contentPath?: string;
  queuePosition?: number;
  seedingTimeSeconds?: number;
  isPrivate?: boolean;
  isPublic?: boolean;
  /** Tracker privacy as reported by the engine ("unknown" when no current tracker). */
  trackerPrivacy?: "public" | "private" | "unknown";
  seeds?: number;
  leechers?: number;
  trackerUrl?: string;
  trackers?: DownloadTrackerInfo[];
  files?: DownloadFileInfo[];
  peers?: DownloadPeerInfo[];
  error?: string;
  completedAt?: number;
  addedAt?: number;
}

export interface AddDownloadRequest {
  kind: DownloadKind;
  /** magnet:, torrent bytes, or NZB URL/bytes. */
  source: { type: "magnet" | "url" | "file"; value: string | Uint8Array };
  title?: string;
  category?: string;
  tags?: string[];
  savePath?: string;
  paused?: boolean;
  sequential?: boolean;
  priority?: "low" | "normal" | "high";
}

export interface AddDownloadResult {
  id: string;
}

export interface EngineLimits {
  downloadLimit: number; // bytes/s, 0 = unlimited
  uploadLimit: number;
  alternativeLimit?: number;
  altSpeedEnabled?: boolean;
  /** Torrent queueing (qBittorrent). Omitted by clients without a queue. */
  queueingEnabled?: boolean;
  maxActiveDownloads?: number;
  maxActiveUploads?: number;
  maxActiveTorrents?: number;
  maxActiveCheckingTorrents?: number;
  dontCountSlowTorrents?: boolean;
  slowTorrentDlRateThreshold?: number; // KiB/s
  slowTorrentUpRateThreshold?: number; // KiB/s
  /** Connection and upload-slot ceilings (qBittorrent). */
  maxConnections?: number;
  maxConnectionsPerTorrent?: number;
  maxUploads?: number;
  maxUploadsPerTorrent?: number;
  /** Incoming peer port (must match a VPN-forwarded port when one is used). */
  listenPort?: number;
}

export interface EngineStats {
  downSpeed: number;
  upSpeed: number;
  activeDownloads: number;
  queued: number;
  seeding: number;
  paused: number;
  freeSpaceBytes?: number;
}

export interface UsenetServerConfig {
  host: string;
  port: number;
  username?: string;
  password?: string;
  ssl: boolean;
  priority: number;
  connections: number;
  enabled: boolean;
  name: string;
}

export interface DownloadClientAdapter extends AdapterBase {
  kind: DownloadKind;
  /** Verifies connectivity + credentials; returns version string on success. */
  test(): Promise<{ ok: boolean; version?: string; error?: string }>;
  /** Engine default download folder, used to prefill external-client paths. */
  defaultSavePath?(): Promise<string | null>;
  add(request: AddDownloadRequest): Promise<AddDownloadResult>;
  list(): Promise<EngineDownload[]>;
  get(id: string): Promise<EngineDownload | null>;
  /** Optional: full tracker list for one torrent (needed when list omits them). */
  trackers?(id: string): Promise<DownloadTrackerInfo[]>;
  pause(ids: string[]): Promise<void>;
  resume(ids: string[]): Promise<void>;
  remove(id: string, deleteFiles: boolean): Promise<void>;
  /** Torrent-only operations; adapters may throw "unsupported". */
  recheck?(ids: string[]): Promise<void>;
  reannounce?(ids: string[]): Promise<void>;
  setPriority?(ids: string[], priority: "low" | "normal" | "high"): Promise<void>;
  setFilePriority?(id: string, files: { name: string; priority: DownloadFileInfo["priority"] }[]): Promise<void>;
  setCategory?(ids: string[], category: string): Promise<void>;
  /** Create the category if the engine does not have it. */
  ensureCategory?(category: string): Promise<{ created: boolean; error?: string }>;
  setTags?(ids: string[], tags: string[]): Promise<void>;
  setLocation?(ids: string[], path: string): Promise<void>;
  setSequential?(id: string, sequential: boolean): Promise<void>;
  moveQueue?(id: string, position: "top" | "up" | "down" | "bottom"): Promise<void>;
  limits(): Promise<EngineLimits>;
  setLimits(limits: Partial<EngineLimits>): Promise<void>;
  stats(): Promise<EngineStats>;
  /** Usenet: server configuration and health. */
  servers?(): Promise<UsenetServerConfig[]>;
  setServers?(servers: UsenetServerConfig[]): Promise<void>;
  /** Usenet: pause the whole queue or individual items. */
  pauseAll?(): Promise<void>;
  resumeAll?(): Promise<void>;
}
