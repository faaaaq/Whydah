import { z } from "zod";
import type { Db } from "../db/index.js";

/**
 * Typed global settings with defaults. Every setting has a zod schema; reads
 * are cached in memory and refreshed on write. Environment variables override
 * nothing except infrastructure config (DB URL, port, secret key) — product
 * settings live in the database so they survive container rebuilds.
 */
export const settingsSchema = z.object({
  instanceName: z.string().default("Whydah"),
  theme: z.enum(["dark", "light", "system"]).default("dark"),
  dateFormat: z.enum(["iso", "us", "eu"]).default("iso"),
  firstRunComplete: z.boolean().default(false),

  /** Per-module toggles. Missing keys use the module manifest defaults. */
  modules: z.record(z.string(), z.boolean()).default({}),

  mediaAnalysis: z
    .object({
      enabled: z.boolean().default(true),
      concurrency: z.number().int().min(1).max(8).default(1),
      timeoutMs: z.number().int().min(5_000).default(60_000),
      analyzeOnImport: z.boolean().default(true),
      reanalysisPolicy: z.enum(["never", "on_change", "on_version", "always"]).default("on_change"),
      allowUnverifiedAudio: z.boolean().default(false),
      cacheRetentionDays: z.number().int().min(0).default(180),
    })
    .prefault({}),

  scanning: z
    .object({
      reconciliationIntervalMin: z.number().int().min(15).default(360),
      discoveryBatchSize: z.number().int().min(50).default(500),
      followSymlinks: z.boolean().default(false),
      videoExtensions: z
        .array(z.string())
        .default([".mkv", ".mp4", ".avi", ".m4v", ".mov", ".ts", ".m2ts", ".webm", ".wmv"]),
    })
    .prefault({}),

  library: z
    .object({
      /** Monitoring for titles discovered by a library scan/import. */
      importMonitoring: z.enum(["unmonitored", "airing", "monitored"]).default("airing"),
      /** When automatic search may start looking for a movie. */
      minimumAvailability: z.enum(["announced", "inCinemas", "released"]).default("released"),
    })
    .prefault({}),

  anime: z
    .object({
      /** Audio gate for anime searches/automatic grabs. */
      audioPolicy: z.enum(["any", "english-dub", "dual-audio", "english-dub-or-dual", "japanese-subs"]).default("any"),
      allowUnverifiedAudio: z.boolean().default(false),
    })
    .prefault({}),

  metadata: z
    .object({
      cacheTtlMinutes: z
        .object({
          search: z.number().default(60),
          item: z.number().default(10_080),
          trending: z.number().default(360),
          artwork: z.number().default(43_200),
        })
        .prefault({}),
      circuitBreakerThreshold: z.number().int().min(1).default(5),
      circuitBreakerCooldownSec: z.number().int().default(120),
    })
    .prefault({}),

  mkvCleaner: z
    .object({
      /** Purge embedded MKV titles from files imported into the library. */
      purgeTitlesOnImport: z.boolean().default(true),
      /** Also delete audio/subtitle track names when purging titles. */
      purgeTrackTitles: z.boolean().default(false),
    })
    .prefault({}),

  requestLists: z
    .object({
      /** Trakt application client id; public lists are readable with this alone. */
      traktClientId: z.string().max(200).default(""),
    })
    .prefault({}),

  subtitles: z
    .object({
      defaultProfileId: z.string().default("default-english"),
      autoDownload: z.boolean().default(false),
      autoUpgrade: z.boolean().default(false),
      batchLimit: z.number().int().min(1).max(100).default(5),
      dailyDownloadLimit: z.number().int().min(1).max(500).default(5),
      searchCacheMinutes: z.number().int().min(1).max(1440).default(15),
      upgradeMinScore: z.number().min(0).max(1000).default(70),
    })
    .prefault({}),

  /** Music module preferences; per-album overrides live on `music_albums`. */
  music: z
    .object({
      allowLossless: z.boolean().default(true),
      minBitrate: z.number().int().min(0).max(320).default(0),
      preferredFormats: z.array(z.string()).default(["FLAC", "ALAC", "MP3"]),
      /** Builtin profile key or custom profile id; `original` means no conversion. */
      downloadProfile: z.string().default("original"),
      streamingQuality: z.enum(["auto", "data-saver", "balanced", "high", "premium", "original"]).default("balanced"),
      originalRetention: z.enum(["keep", "delete", "ask"]).default("keep"),
      fallbackPolicy: z.enum(["best", "skip", "approve"]).default("best"),
      transcodingEnabled: z.boolean().default(true),
      cacheLimitMb: z.number().int().min(64).max(4096).default(512),
      maxConversions: z.number().int().min(1).max(4).default(2),
      /** `automatic` = Tidal first with YouTube fallback; otherwise force one source. */
      downloadSource: z.enum(["automatic", "tidal", "youtube"]).default("automatic"),
      tidalQuality: z.enum(["LOW", "HIGH", "LOSSLESS", "HI_RES_LOSSLESS"]).default("HI_RES_LOSSLESS"),
      /** Default relative root (below storage) used for music imports and downloads. */
      defaultRoot: z.string().default("Music"),
      /** Where the wanted-album schedule stores its state (mode/interval/next run). */
      scheduleEnabled: z.boolean().default(false),
      scheduleIntervalHours: z.number().int().min(1).max(168).default(24),
      scheduleMode: z.enum(["search", "download"]).default("search"),
      monitorEnabled: z.boolean().default(false),
      monitorIntervalHours: z.number().int().min(1).max(168).default(24),
    })
    .prefault({}),

  transcode: z
    .object({
      /** Maximum concurrent transcode jobs; takes effect after restart. */
      concurrency: z.number().int().min(1).max(8).default(1),
    })
    .prefault({}),

  jobs: z
    .object({
      workerCount: z.number().int().min(1).max(32).default(4),
      resourceLimits: z.record(z.string(), z.number().int().min(1)).default({
        ffprobe: 1,
        metadata: 4,
        disk_io: 2,
        network: 6,
      }),
      historyRetentionDays: z.number().int().default(30),
    })
    .prefault({}),

  retention: z
    .object({
      activityDays: z.number().int().default(90),
      releaseDecisionsDays: z.number().int().default(180),
      announcementsDays: z.number().int().default(30),
      fileHistoryDays: z.number().int().default(180),
    })
    .prefault({}),

  auth: z
    .object({
      sessionIdleMinutes: z.number().int().default(60 * 24 * 7),
      sessionAbsoluteDays: z.number().int().default(30),
      requireAuth: z.boolean().default(true),
    })
    .prefault({}),

  seeding: z
    .object({
      publicTrackerAction: z.enum(["pause", "stop", "keep"]).default("pause"),
      pausePublicOnComplete: z.boolean().default(true),
      checkIntervalSec: z.number().int().default(60),
    })
    .prefault({}),

  downloads: z
    .object({
      completionPollSeconds: z.number().int().default(15),
      maxImportRetries: z.number().int().default(3),
      category: z.string().default("whydah"),
    })
    .prefault({}),

  network: z
    .object({
      allowPrivateUrls: z.boolean().default(true),
      proxy: z.string().optional(),
    })
    .prefault({}),

  discovery: z
    .object({
      enabled: z.boolean().default(true),
      region: z.string().default("US"),
      language: z.string().default("en-US"),
    })
    .prefault({}),

  backups: z
    .object({
      enabled: z.boolean().default(false),
      intervalHours: z.number().int().default(24),
      retention: z.number().int().default(7),
    })
    .prefault({}),
});

export type Settings = z.infer<typeof settingsSchema>;

export class SettingsStore {
  private cache: Settings | null = null;

  constructor(
    private readonly db: Db,
    private readonly onChange?: (s: Settings) => void,
  ) {}

  async load(force = false): Promise<Settings> {
    if (this.cache && !force) return this.cache;
    const rows = await this.db.raw.all<{ key: string; value: string }>(
      `SELECT key, value FROM settings`,
    );
    const raw: Record<string, unknown> = {};
    for (const row of rows) {
      try {
        raw[row.key] = JSON.parse(row.value);
      } catch {
        /* ignore corrupt value, fall back to default */
      }
    }
    this.cache = settingsSchema.parse(raw);
    return this.cache;
  }

  async get<K extends keyof Settings>(key: K): Promise<Settings[K]> {
    return (await this.load())[key];
  }

  /** Deep-merges a partial patch into the stored settings and validates it. */
  async update(patch: Record<string, unknown>): Promise<Settings> {
    const current = await this.load();
    const merged = settingsSchema.parse(deepMerge(current as Record<string, unknown>, patch));
    await this.db.raw.transaction(async () => {
      for (const [key, value] of Object.entries(merged)) {
        await this.db.raw.run(
          `INSERT INTO settings (key, value, updated_at) VALUES (?, ?, ?)
           ON CONFLICT(key) DO UPDATE SET value = excluded.value, updated_at = excluded.updated_at`,
          [key, JSON.stringify(value), Date.now()],
        );
      }
    });
    this.cache = merged;
    this.onChange?.(merged);
    return merged;
  }
}

export function deepMerge<T extends Record<string, unknown>>(base: T, patch: Record<string, unknown>): T {
  const out: Record<string, unknown> = { ...base };
  for (const [k, v] of Object.entries(patch)) {
    const prev = out[k];
    if (
      v &&
      typeof v === "object" &&
      !Array.isArray(v) &&
      prev &&
      typeof prev === "object" &&
      !Array.isArray(prev)
    ) {
      out[k] = deepMerge(prev as Record<string, unknown>, v as Record<string, unknown>);
    } else {
      out[k] = v;
    }
  }
  return out as T;
}
