import { existsSync, mkdirSync } from "node:fs";
import { join } from "node:path";
import {
  AcquisitionService,
  AnimeMappingService,
  AnnouncementService,
  ArtworkService,
  AutomationEngine,
  DiscordProvider,
  EmailProvider,
  NotificationService,
  PushoverProvider,
  StorageService,
  TelegramProvider,
  WebhookProvider,
  AuthService,
  CatalogService,
  ConfigService,
  ImportService,
  ImportListService,
  CollectionService,
  RequestService,
  RequestListService,
  LibrarySync,
  MovieService,
  OpenSubtitlesAdapter,
  SearchService,
  SeriesService,
  seedDefaults,
  ConfigFileVpnProvider,
  EmbeddedWireGuardProvider,
  createDb,
  createLogger,
  EventBus,
  IndexerService,
  JobEngine,
  LibraryScanner,
  MediaAnalyzer,
  MetadataService,
  MkvTitleCleaner,
  MullvadProvider,
  ProviderRegistry,
  QbittorrentAdapter,
  SabnzbdAdapter,
  TransmissionAdapter,
  NzbgetAdapter,
  Scheduler,
  SecretBox,
  SettingsStore,
  TmdbProvider,
  TranscodeService,
  ulid,
  TvdbProvider,
  VpnService,
  VpnPortForwardService,
  ModuleRegistry,
  moduleAvailability,
  migrate,
  SubtitleService,
  SubtitleInventoryService,
  MusicService,
  MusicServerService,
  MusicServerData,
  MusicServerState,
  type Db,
  type DownloadClientAdapter,
  type Logger,
  type MetadataProvider,
  type VpnProviderAdapter,
  type NotificationProviderAdapter,
  type SubtitleProviderAdapter,
} from "@whydah/core";
import type { ServerConfig } from "./config.js";

/**
 * Service container. One place wires domain services together; routes and jobs
 * receive it, so nothing reaches for globals.
 */
export interface Container {
  config: ServerConfig;
  appConfig: ConfigService;
  logger: Logger;
  db: Db;
  secrets: SecretBox;
  settings: SettingsStore;
  modules: ModuleRegistry;
  events: EventBus;
  jobs: JobEngine;
  scheduler: Scheduler;
  auth: AuthService;
  metadataRegistry: ProviderRegistry<MetadataProvider>;
  metadata: MetadataService;
  indexers: IndexerService;
  catalog: CatalogService;
  search: SearchService;
  acquisition: AcquisitionService;
  importer: ImportService;
  librarySync: LibrarySync;
  movies: MovieService;
  series: SeriesService;
  anime: AnimeMappingService;
  storage: StorageService;
  artwork: ArtworkService;
  importLists: ImportListService;
  collections: CollectionService;
  requests: RequestService;
  requestLists: RequestListService;
  notifications: NotificationService;
  notificationRegistry: ProviderRegistry<NotificationProviderAdapter>;
  announcements: AnnouncementService;
  automation: AutomationEngine;
  downloadRegistry: ProviderRegistry<DownloadClientAdapter>;
  vpnRegistry: ProviderRegistry<VpnProviderAdapter>;
  vpn: VpnService;
  vpnPortForward: VpnPortForwardService;
  analyzer: MediaAnalyzer;
  transcode: TranscodeService;
  mkvCleaner: MkvTitleCleaner;
  scanner: LibraryScanner;
  subtitles: SubtitleService;
  subtitleInventory: SubtitleInventoryService;
  music: MusicService;
  musicServerAuth: MusicServerService;
  musicServerData: MusicServerData;
  musicServerState: MusicServerState;
  startedAt: number;
}

export async function createContainer(config: ServerConfig): Promise<Container> {
  const logger = createLogger({
    level: config.logLevel as never,
    pretty: config.logLevel === "debug" || process.env.NODE_ENV !== "production",
  });
  mkdirSync(config.dataDir, { recursive: true });
  mkdirSync(config.configDir, { recursive: true });

  const db = await createDb(config.db);
  const migrationsDir = findMigrationsDir();
  const applied = await migrate(db, migrationsDir);
  if (applied.length) logger.info({ applied }, "applied database migrations");

  const secrets = SecretBox.fromEnvOrFile(config.configDir);
  const events = new EventBus({ db, logger });
  const settings = new SettingsStore(db);
  const initial = await settings.load(true);
  const modules = ModuleRegistry.resolve({
    available: moduleAvailability(process.env),
    requested: process.env.WHYDAH_MODULES,
    baseDefaults: (process.env.WHYDAH_MODULES ?? "").trim().toLowerCase() === "base",
    overrides: initial.modules,
  });
  logger.info({ enabled: modules.enabled().map((module) => module.id) }, "module set loaded");
  await seedDefaults(db, { enabledKinds: modules.libraryKindIds() });
  await seedDeploymentDefaults({ db, secrets, modules });

  const jobs = new JobEngine({
    db,
    logger,
    events,
    concurrency: initial.jobs.workerCount,
    resourceLimits: { ...initial.jobs.resourceLimits, transcode: initial.transcode.concurrency },
  });
  const scheduler = new Scheduler({ db, jobs, logger });

  const auth = new AuthService({
    db,
    events,
    logger,
    sessionIdleMinutes: initial.auth.sessionIdleMinutes,
    sessionAbsoluteDays: initial.auth.sessionAbsoluteDays,
  });

  const metadataRegistry = new ProviderRegistry<MetadataProvider>("metadata", "1", logger);
  const metadata = new MetadataService({
    db,
    registry: metadataRegistry,
    logger,
    ttlMinutes: initial.metadata.cacheTtlMinutes,
    breaker: {
      threshold: initial.metadata.circuitBreakerThreshold,
      cooldownMs: initial.metadata.circuitBreakerCooldownSec * 1000,
    },
    providers: async () => {
      const rows = await db.raw.all<{ kind: string; enabled: number; priority: number; rate_limit: string | null }>(
        `SELECT kind, enabled, priority, rate_limit FROM metadata_providers`,
      );
      return rows.map((r) => ({
        id: r.kind,
        priority: r.priority,
        enabled: !!r.enabled,
        rateLimit: r.rate_limit ? JSON.parse(r.rate_limit) : null,
      }));
    },
  });
  await configureMetadataProviders({ db, secrets, registry: metadataRegistry });

  const indexers = new IndexerService({ db, logger, secrets, events });

  const downloadRegistry = new ProviderRegistry<DownloadClientAdapter>("download-client", "1", logger);
  await configureDownloadClients({ db, secrets, registry: downloadRegistry });

  const vpnRegistry = new ProviderRegistry<VpnProviderAdapter>("vpn", "1", logger);
  vpnRegistry.register(
    new MullvadProvider({ sidecarUrl: config.vpnSidecarUrl, sidecarKey: config.vpnSidecarKey }),
  );
  vpnRegistry.register(new ConfigFileVpnProvider("wireguard", { sidecarUrl: config.vpnSidecarUrl, sidecarKey: config.vpnSidecarKey }));
  vpnRegistry.register(new ConfigFileVpnProvider("openvpn", { sidecarUrl: config.vpnSidecarUrl, sidecarKey: config.vpnSidecarKey }));
  if (process.env.WHYDAH_VPN_CONTROL_URL && process.env.WHYDAH_VPN_CONTROL_TOKEN) {
    vpnRegistry.register(
      new EmbeddedWireGuardProvider({
        url: process.env.WHYDAH_VPN_CONTROL_URL,
        token: process.env.WHYDAH_VPN_CONTROL_TOKEN,
      }),
    );
  }
  const vpnPortForward = new VpnPortForwardService({ db, logger, secrets, vpn: vpnRegistry, clients: downloadRegistry });
  const vpn = new VpnService({
    db,
    registry: vpnRegistry,
    logger,
    secrets,
    events,
    // In the single container the supervisor enforces a uid-based killswitch,
    // so isolation is real; sidecar deployments opt in via env.
    isolationVerified: () => config.vpnIsolated || process.env.WHYDAH_VPN_EMBEDDED === "1",
  });

  const analyzer = new MediaAnalyzer({ db, logger, ffprobePath: config.ffprobePath });
  const transcode = new TranscodeService({ db, logger, analyzer, ffmpegPath: config.ffmpegPath });
  const mkvCleaner = new MkvTitleCleaner({
    logger,
    mkvpropeditPath: config.mkvpropeditPath,
    mkvmergePath: config.mkvmergePath,
    mkvextractPath: config.mkvextractPath,
    ffprobePath: config.ffprobePath,
  });
  const scanner = new LibraryScanner({ db, logger });
  const catalog = new CatalogService({ db, events, logger });
  const configService = new ConfigService(db);
  const search = new SearchService({ db, logger, catalog, config: configService, indexers, metadata, settings });
  const importer = new ImportService({
    db, logger, events, catalog, config: configService, analyzer,
    animeAudio: async () => {
      const current = await settings.load();
      return { policy: current.anime.audioPolicy, allowUnverified: current.anime.allowUnverifiedAudio };
    },
  });
  const librarySync = new LibrarySync({ db, logger, catalog, metadata, scanner });
  const movies = new MovieService({ db, catalog });
  const series = new SeriesService({ db, catalog });
  const anime = new AnimeMappingService({ db, catalog });
  const storage = new StorageService({ db, config: configService, events });
  const artwork = new ArtworkService({ db, logger, configDir: config.configDir });
  const importLists = new ImportListService({ db, logger, metadata, catalog, config: configService });
  const collections = new CollectionService({ db });
  const notificationRegistry = new ProviderRegistry<NotificationProviderAdapter>("notification", "1", logger);
  notificationRegistry.registerAll([
    new DiscordProvider(), new TelegramProvider(), new PushoverProvider(), new WebhookProvider(), new EmailProvider(),
  ]);
  const notifications = new NotificationService({ db, logger, secrets, registry: notificationRegistry });
  const requests = new RequestService({ db, logger, metadata, catalog, config: configService, jobs, notifications });
  const requestLists = new RequestListService({
    db,
    logger,
    metadata,
    requests,
    settings,
    notifications,
    // Same precedence as provider wiring: a UI-saved key wins over the env key.
    tmdbKey: async () => {
      try {
        const row = await db.raw.get<{ api_key_enc: string | null }>(`SELECT api_key_enc FROM metadata_providers WHERE kind = 'tmdb'`);
        return (row?.api_key_enc ? secrets.decrypt(row.api_key_enc) : "") || process.env.WHYDAH_TMDB_KEY || "";
      } catch {
        return process.env.WHYDAH_TMDB_KEY || "";
      }
    },
  });
  const acquisition = new AcquisitionService({
    db,
    logger,
    events,
    clients: downloadRegistry,
    indexers,
    settings,
    defaultCategory: async () => (await settings.load()).downloads.category,
  });
  const announcements = new AnnouncementService({
    db, logger, secrets, events, indexers, acquisition, search,
    requestSearch: async (itemId, opts) => {
      await jobs.enqueue("search.item", { payload: { itemId, ...opts }, category: "user" });
    },
    notify: (title, message) => notifications.notifyTrigger("announcement", { title, message }),
  });
  const automation = new AutomationEngine({
    db,
    logger,
    events,
    handlers: {
      monitor: async (itemId, monitored) => {
        await catalog.update(itemId, { monitored });
      },
      search: async (itemId) => {
        await jobs.enqueue("search.item", { payload: { itemId }, category: "user" });
      },
      grab: async () => {
        throw new Error("Grab actions must be configured from a search result");
      },
      applyTag: async (itemId, tag) => {
        const item = await catalog.get(itemId);
        await catalog.update(itemId, { tags: [...new Set([...item.tags, tag])] });
      },
      notify: (title, message) => notifications.notifyTrigger("automation", { title, message }),
      webhook: async (url, payload) => {
        const { httpRequest } = await import("@whydah/core");
        await httpRequest(url, { method: "POST", body: payload, retries: 1 });
      },
    },
  });

  // First-boot defaults: an indexer and announcement sources so the app is
  // usable immediately. Embedded engines are seeded only when that module is
  // installed.
  const sourceCount = await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM announce_sources`);
  if ((process.env.WHYDAH_EMBEDDED_ENGINES === "1" || process.env.WHYDAH_SEED_DEFAULTS === "1") && (sourceCount?.n ?? 0) === 0) {
    const nyaa = await db.raw.get<{ id: string }>(`SELECT id FROM indexers WHERE kind = 'nyaa' ORDER BY priority LIMIT 1`);
    if (nyaa && modules.kindEnabled("anime")) {
      await announcements.saveSource({ name: "Nyaa anime feed", kind: "rss", settings: { indexerId: nyaa.id }, enabled: true }).catch((err) => logger.warn({ err }, "could not seed Nyaa RSS source"));
    }
    await announcements.ensureTrackerSource("iptorrents").catch((err) => logger.warn({ err }, "could not seed IPTorrents IRC source"));
  }

  const subtitleInventory = new SubtitleInventoryService({ db, logger, analyzer });
  const subtitles = new SubtitleService({
    downloadDir: "/config/subtitles",
  });
  await configureSubtitleProviders({ db, secrets, service: subtitles, modules, logger });
  events.on("media.imported", async ({ payload }) => {
    if (!payload.itemId) return;
    try {
      await subtitleInventory.refreshMediaFile(payload.mediaFileId);
      const current = await settings.load();
      const item = await catalog.get(payload.itemId);
      if (current.subtitles.autoDownload && item.subtitleAuto) {
        await jobs.enqueue("subtitle.wanted", { payload: { itemIds: [item.id], manual: false }, category: "normal" });
      }
    } catch (err) {
      logger.warn({ err, mediaFileId: payload.mediaFileId }, "could not refresh subtitle inventory after import");
    }
  });

  const music = new MusicService({
    db,
    logger,
    secrets,
    settings,
    configDir: config.configDir,
    storageDir: process.env.WHYDAH_STORAGE_DIR,
    ffmpegPath: config.ffmpegPath,
    ffprobePath: config.ffprobePath,
    fpcalcPath: process.env.WHYDAH_FPCALC_PATH,
    ytdlpPath: process.env.WHYDAH_YTDLP_PATH,
    events,
  });
  await music.init();
  if (modules.isEnabled("music")) {
    await music.ensureMusicRoots().catch((err) => logger.warn({ err }, "could not ensure music root"));
  }
  const musicServerAuth = new MusicServerService({
    db,
    secrets,
    logger,
    getIntegration: (kind) => music.getIntegration(kind),
    saveIntegration: (kind, value) => music.saveIntegration(kind, value),
    deleteIntegration: (kind) => music.deleteIntegration(kind),
  });
  const musicServerData = new MusicServerData({ db });
  const musicServerState = new MusicServerState({ db });

  return {
    config,
    logger,
    db,
    secrets,
    settings,
    modules,
    events,
    jobs,
    scheduler,
    auth,
    metadataRegistry,
    metadata,
    indexers,
    catalog,
    appConfig: configService,
    search,
    acquisition,
    importer,
    librarySync,
    movies,
    series,
    anime,
    storage,
    artwork,
    importLists,
    collections,
    requests,
    requestLists,
    notifications,
    notificationRegistry,
    announcements,
    automation,
    downloadRegistry,
    vpnRegistry,
    vpn,
    vpnPortForward,
    analyzer,
    transcode,
    mkvCleaner,
    scanner,
    subtitles,
    subtitleInventory,
    music,
    musicServerAuth,
    musicServerData,
    musicServerState,
    startedAt: Date.now(),
  };
}

/** Rebuilds subtitle adapters from encrypted settings without restarting. */
export async function configureSubtitleProviders(deps: {
  db: Db;
  secrets: SecretBox;
  service: SubtitleService;
  modules: ModuleRegistry;
  logger: Logger;
}): Promise<void> {
  if (!deps.modules.isEnabled("subtitles")) {
    deps.service.clearAdapters();
    return;
  }
  const rows = await deps.db.raw.all<{ kind: string; api_key_enc: string | null; settings_enc: string | null }>(
    `SELECT kind, api_key_enc, settings_enc FROM subtitle_providers WHERE enabled = 1`,
  );
  const adapters: SubtitleProviderAdapter[] = [];
  for (const row of rows) {
    const apiKey = deps.secrets.decrypt(row.api_key_enc);
    const account = deps.secrets.decryptJson<{ username?: string; password?: string }>(row.settings_enc);
    if (row.kind === "opensubtitles" && apiKey) {
      adapters.push(new OpenSubtitlesAdapter({
        apiKey,
        logger: deps.logger,
        username: account?.username,
        password: account?.password,
      }));
    }
  }
  deps.service.replaceAdapters(adapters);
}

/** Rebuilds metadata provider adapters from DB config (called on boot and after edits). */
export async function configureMetadataProviders(deps: {
  db: Db;
  secrets: SecretBox;
  registry: ProviderRegistry<MetadataProvider>;
}): Promise<void> {
  const rows = await deps.db.raw.all<{ kind: string; api_key_enc: string | null }>(`SELECT kind, api_key_enc FROM metadata_providers`);
  for (const id of deps.registry.ids()) deps.registry.unregister(id);
  const keys = new Map(rows.map((r) => [r.kind, deps.secrets.decrypt(r.api_key_enc) ?? ""]));
  // UI-saved keys win; otherwise fall back to environment keys.
  const tmdbKey = keys.get("tmdb") || process.env.WHYDAH_TMDB_KEY || "";
  const tvdbKey = keys.get("tvdb") || process.env.WHYDAH_TVDB_KEY || "";
  // Always register TMDB: without a key its calls fail fast with a clear
  // "not configured" error instead of a confusing empty search.
  deps.registry.register(new TmdbProvider(tmdbKey));
  if (tvdbKey) deps.registry.register(new TvdbProvider(tvdbKey));
}

/** Builds download client adapters from DB config. */
export async function configureDownloadClients(deps: {
  db: Db;
  secrets: SecretBox;
  registry: ProviderRegistry<DownloadClientAdapter>;
}): Promise<void> {
  const rows = await deps.db.raw.all<{
    id: string;
    name: string;
    kind: string;
    engine: string;
    url: string;
    username: string | null;
    password_enc: string | null;
    api_key_enc: string | null;
    category: string | null;
  }>(`SELECT * FROM download_clients WHERE enabled = 1`);
  for (const id of deps.registry.ids()) deps.registry.unregister(id);
  for (const row of rows) {
    if (row.engine === "qbittorrent") {
      deps.registry.register(
        new QbittorrentAdapter({
          id: row.id,
          label: row.name,
          url: row.url,
          username: row.username ?? undefined,
          password: deps.secrets.decrypt(row.password_enc) ?? undefined,
        }),
      );
    } else if (row.engine === "transmission") {
      deps.registry.register(
        new TransmissionAdapter({
          id: row.id,
          label: row.name,
          url: row.url,
          username: row.username ?? undefined,
          password: deps.secrets.decrypt(row.password_enc) ?? undefined,
        }),
      );
    } else if (row.engine === "nzbget") {
      deps.registry.register(
        new NzbgetAdapter({
          id: row.id,
          label: row.name,
          url: row.url,
          username: row.username ?? undefined,
          password: deps.secrets.decrypt(row.password_enc) ?? undefined,
          category: row.category ?? undefined,
        }),
      );
    } else if (row.engine === "sabnzbd") {
      deps.registry.register(
        new SabnzbdAdapter({
          id: row.id,
          label: row.name,
          url: row.url,
          apiKey: deps.secrets.decrypt(row.api_key_enc) ?? "",
          category: row.category ?? undefined,
        }),
      );
    }
  }
}

function findMigrationsDir(): string {
  const candidates = [
    process.env.WHYDAH_MIGRATIONS_DIR,
    join(process.cwd(), "packages/core/drizzle"),
    join(process.cwd(), "drizzle"),
    join(process.cwd(), "..", "..", "packages", "core", "drizzle"),
    "/app/drizzle",
  ].filter((p): p is string => !!p);
  const found = candidates.find((p) => existsSync(p));
  if (!found) throw new Error(`Migrations directory not found (looked in: ${candidates.join(", ")})`);
  return found;
}


/**
 * First-boot defaults: library roots, the Nyaa indexer, and — only when the
 * embedded-engines module is enabled — loopback download clients. All are
 * no-ops once the tables have rows.
 */
async function seedDeploymentDefaults(deps: { db: Db; secrets: SecretBox; modules: ModuleRegistry }): Promise<void> {
  if (process.env.WHYDAH_EMBEDDED_ENGINES !== "1" && process.env.WHYDAH_SEED_DEFAULTS !== "1") return;
  const { db, secrets, modules } = deps;
  const count = async (table: string) => (await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM ${table}`))?.n ?? 0;

  if (modules.isEnabled("embedded-engines") && (await count("download_clients")) === 0) {
    const sabKey = process.env.WHYDAH_SAB_API_KEY ? secrets.encrypt(process.env.WHYDAH_SAB_API_KEY) : null;
    await db.raw.run(
      `INSERT INTO download_clients (id, name, kind, engine, url, category, priority, enabled, download_dir)
       VALUES ('qbittorrent', 'qBittorrent', 'torrent', 'qbittorrent', 'http://127.0.0.1:8080', 'whydah', 1, 1, '/storage/downloads')`,
    );
    await db.raw.run(
      `INSERT INTO download_clients (id, name, kind, engine, url, api_key_enc, category, priority, enabled, download_dir)
       VALUES ('sabnzbd', 'SABnzbd', 'usenet', 'sabnzbd', 'http://127.0.0.1:8081', ?, 'whydah', 1, 1, '/storage/downloads')`,
      [sabKey],
    );
  }

  if ((await count("root_folders")) === 0) {
    const roots: [string, string][] = [
      ["/storage/Movies", "movies"],
      ["/storage/TV", "series"],
    ];
    for (const [path, category] of roots) {
      await db.raw.run(`INSERT INTO root_folders (id, path, category, naming_preset) VALUES (?, ?, ?, 'plex')`, [ulid(), path, category]);
    }
  }
  if (modules.kindEnabled("anime")) {
    const animeRoot = await db.raw.get<{ id: string }>(`SELECT id FROM root_folders WHERE category = 'anime' LIMIT 1`);
    if (!animeRoot) {
      await db.raw.run(`INSERT INTO root_folders (id, path, category, naming_preset) VALUES (?, '/storage/Anime', 'anime', 'plex')`, [ulid()]);
    }
  }

  if ((await count("indexers")) === 0) {
    await db.raw.run(
      `INSERT INTO indexers (id, name, kind, base_url, settings, priority, enabled, enable_movies, enable_tv, enable_anime)
       VALUES (?, 'Nyaa', 'nyaa', 'https://nyaa.si', ?, 5, 1, 0, 1, ?)`,
      [ulid(), JSON.stringify({ category: "1_2" }), modules.kindEnabled("anime") ? 1 : 0],
    );
  }
}
