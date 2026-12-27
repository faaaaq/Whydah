import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { badRequest, isValidLocalPath, isValidPathMapping, isValidRemotePath, notFound, QbittorrentAdapter, SabnzbdAdapter, TransmissionAdapter, NzbgetAdapter, ulid, type DownloadClientAdapter } from "@whydah/core";
import { guard, parse } from "../http.js";
import { listMediaServerAccounts } from "../media-users.js";
import { dispatchMethod } from "./dispatch.js";

/** Rewrites existing playback history so a claimed/merged account carries its history. */
async function relinkWatchHistory(
  c: import("../container.js").Container,
  connectionId: string,
  providerUser: string,
  userId: string,
): Promise<void> {
  await c.db.raw.run(`UPDATE watch_history SET user_id = ? WHERE connection_id = ? AND provider_user = ?`, [userId, connectionId, providerUser]);
}

/** Adds provider-account → Whydah-user mappings without losing existing ones. */
async function mergeConnectionUserMap(
  c: import("../container.js").Container,
  connectionId: string,
  entries: Record<string, string>,
): Promise<void> {
  const row = await c.db.raw.get<{ user_map_json: string | null }>(`SELECT user_map_json FROM media_server_connections WHERE id = ?`, [connectionId]);
  let mapping: Record<string, string> = {};
  try {
    mapping = row?.user_map_json ? (JSON.parse(row.user_map_json) as Record<string, string>) : {};
  } catch {
    mapping = {};
  }
  Object.assign(mapping, entries);
  await c.db.raw.run(`UPDATE media_server_connections SET user_map_json = ? WHERE id = ?`, [JSON.stringify(mapping), connectionId]);
}

/** Settings endpoints. Each section maps 1:1 to a settings sub-page. */
export async function configRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;
  const admin = (req: import("fastify").FastifyRequest, min: "user" | "admin" = "user") => guard(req, min);
  const assertVpn = () => {
    if (!c.modules.isEnabled("vpn")) throw badRequest("The VPN module is not enabled in this deployment");
  };

  app.get("/settings", async (req) => {
    admin(req);
    return c.settings.load();
  });

  app.patch("/settings", async (req) => {
    admin(req, "admin");
    const patch = parse(z.record(z.string(), z.unknown()), req.body);
    const updated = await c.settings.update(patch);
    await c.auth.audit(req.auth!.userId, "settings.update", Object.keys(patch).join(","));
    return updated;
  });

  // ── Root folders ───────────────────────────────────────────────────────
  app.get("/config/root-folders", async (req) => {
    admin(req);
    const roots = await c.appConfig.rootFolders();
    return roots.filter((root) => root.category !== "anime" || c.modules.kindEnabled("anime"));
  });
  app.post("/config/root-folders", async (req) => {
    admin(req, "admin");
    const body = parse(z.object({
      id: z.string().optional(),
      path: z.string().min(1),
      category: z.enum(["movies", "series", "anime", "mixed"]).default("mixed"),
      freeSpaceMinGb: z.number().nullable().optional(),
      quotaGb: z.number().nullable().optional(),
      namingPreset: z.string().nullable().optional(),
    }), req.body);
    if (body.category === "anime" && !c.modules.kindEnabled("anime")) {
      throw badRequest("The anime module is not enabled in this deployment");
    }
    const saved = await c.appConfig.saveRootFolder(body);
    const capabilities = await c.storage.probeRootCapabilities(body.path.trim());
    await c.appConfig.saveRootCapabilities(saved.id, capabilities);
    return { ...saved, capabilities };
  });
  app.delete("/config/root-folders/:id", async (req) => {
    admin(req, "admin");
    await c.appConfig.deleteRootFolder((req.params as { id: string }).id);
    return { ok: true };
  });

  // ── Quality ────────────────────────────────────────────────────────────
  app.get("/config/qualities", async (req) => {
    admin(req);
    return c.appConfig.qualityDefinitions();
  });
  app.patch("/config/qualities/:id", async (req) => {
    admin(req, "admin");
    await c.appConfig.saveQualityDefinition(Number((req.params as { id: string }).id), parse(z.object({ minSizeMb: z.number().optional(), maxSizeMb: z.number().optional() }), req.body));
    return { ok: true };
  });
  app.get("/config/quality-profiles", async (req) => {
    admin(req);
    return c.appConfig.qualityProfiles();
  });
  app.post("/config/quality-profiles", async (req) => {
    admin(req, "admin");
    return c.appConfig.saveQualityProfile(parse(z.object({
      id: z.string().optional(),
      name: z.string().min(1),
      items: z.array(z.number()).optional(),
      cutoffQualityId: z.number().nullable().optional(),
      upgradeAllowed: z.boolean().optional(),
      minSizeMb: z.number().nullable().optional(),
      maxSizeMb: z.number().nullable().optional(),
      customFormatScores: z.record(z.string(), z.number()).optional(),
    }), req.body));
  });
  app.delete("/config/quality-profiles/:id", async (req) => {
    admin(req, "admin");
    await c.appConfig.deleteQualityProfile((req.params as { id: string }).id);
    return { ok: true };
  });

  app.get("/config/custom-formats", async (req) => {
    admin(req);
    return c.appConfig.customFormats();
  });
  app.post("/config/custom-formats", async (req) => {
    admin(req, "admin");
    return c.appConfig.saveCustomFormat(parse(z.object({
      id: z.string().optional(),
      name: z.string().min(1),
      includeWhen: z.record(z.string(), z.unknown()),
      excludeWhen: z.record(z.string(), z.unknown()).nullable().optional(),
      scoreDefault: z.number().default(0),
    }), req.body) as never);
  });
  app.delete("/config/custom-formats/:id", async (req) => {
    admin(req, "admin");
    await c.appConfig.deleteCustomFormat((req.params as { id: string }).id);
    return { ok: true };
  });

  app.get("/config/release-profiles", async (req) => {
    admin(req);
    return c.appConfig.releaseProfiles();
  });
  app.post("/config/release-profiles", async (req) => {
    admin(req, "admin");
    return c.appConfig.saveReleaseProfile(parse(z.record(z.string(), z.unknown()).and(z.object({ name: z.string().min(1), id: z.string().optional() })), req.body));
  });
  app.delete("/config/release-profiles/:id", async (req) => {
    admin(req, "admin");
    await c.appConfig.deleteReleaseProfile((req.params as { id: string }).id);
    return { ok: true };
  });

  // ── Transcode profiles ─────────────────────────────────────────────────
  const transcodeProfileSchema = z.object({
    id: z.string().optional(),
    name: z.string().min(1).max(80),
    videoCodec: z.enum(["h264", "hevc", "av1"]),
    resolution: z.enum(["source", "2160p", "1440p", "1080p", "720p", "480p"]),
    rateControl: z.enum(["bitrate", "quality"]),
    videoBitrateKbps: z.number().int().min(100).max(200_000).nullable().optional(),
    quality: z.number().int().min(0).max(63).nullable().optional(),
    preset: z.enum(["fast", "medium", "slow"]),
    audioMode: z.enum(["copy", "aac", "opus"]),
    audioBitrateKbps: z.number().int().min(32).max(512).nullable().optional(),
    hardware: z.enum(["auto", "cpu", "nvenc", "qsv", "vaapi"]),
  });
  app.get("/config/transcode-profiles", async (req) => {
    admin(req, "admin");
    return c.transcode.list();
  });
  app.post("/config/transcode-profiles", async (req) => {
    admin(req, "admin");
    return c.transcode.save(parse(transcodeProfileSchema, req.body));
  });
  app.delete("/config/transcode-profiles/:id", async (req) => {
    admin(req, "admin");
    await c.transcode.delete((req.params as { id: string }).id);
    return { ok: true };
  });

  // ── Seeding policies ───────────────────────────────────────────────────
  app.get("/config/seeding-policies", async (req) => {
    admin(req);
    return c.appConfig.seedingPolicies();
  });
  app.post("/config/seeding-policies", async (req) => {
    admin(req, "admin");
    return c.appConfig.saveSeedingPolicy(parse(z.object({
      id: z.string().optional(),
      name: z.string().min(1),
      enabled: z.boolean().default(true),
      appliesTo: z.enum(["any", "public", "private", "category", "tracker", "torrent"]),
      match: z.record(z.string(), z.unknown()).nullable().optional(),
      conditions: z.object({ logic: z.enum(["all", "any"]), items: z.array(z.object({ metric: z.enum(["ratio", "time", "uploaded"]), value: z.number() })) }).nullable().optional(),
      action: z.enum(["pause", "stop", "remove", "keep"]),
      priority: z.number().default(10),
    }), req.body) as never);
  });
  app.delete("/config/seeding-policies/:id", async (req) => {
    admin(req, "admin");
    await c.appConfig.deleteSeedingPolicy((req.params as { id: string }).id);
    return { ok: true };
  });

  // ── Naming ─────────────────────────────────────────────────────────────
  app.get("/config/naming", async (req) => {
    admin(req);
    return c.appConfig.namingConfigs();
  });
  app.post("/config/naming", async (req) => {
    admin(req, "admin");
    return c.appConfig.saveNamingConfig(parse(z.record(z.string(), z.unknown()).and(z.object({ name: z.string().min(1) })), req.body));
  });

  // ── Metadata providers ─────────────────────────────────────────────────
  app.get("/config/metadata-providers", async (req) => {
    admin(req);
    const rows = await c.db.raw.all<{ id: string; kind: string; name: string; enabled: number; priority: number; rate_limit: string | null; api_key_enc: string | null }>(
      `SELECT * FROM metadata_providers ORDER BY priority`,
    );
    return rows.map((r) => ({
      id: r.id,
      kind: r.kind,
      name: r.name,
      enabled: !!r.enabled,
      priority: r.priority,
      rateLimit: r.rate_limit ? JSON.parse(r.rate_limit) : null,
      hasApiKey:
        !!r.api_key_enc ||
        (r.kind === "tmdb" && !!process.env.WHYDAH_TMDB_KEY) ||
        (r.kind === "tvdb" && !!process.env.WHYDAH_TVDB_KEY),
    }));
  });
  app.patch("/config/metadata-providers/:kind", async (req) => {
    admin(req, "admin");
    const kind = (req.params as { kind: string }).kind;
    const body = parse(z.object({
      apiKey: z.string().optional(),
      enabled: z.boolean().optional(),
      priority: z.number().optional(),
      rateLimit: z.object({ requests: z.number(), windowMs: z.number(), concurrency: z.number() }).optional(),
    }), req.body);
    const existing = await c.db.raw.get<{ id: string }>(`SELECT id FROM metadata_providers WHERE kind = ?`, [kind]);
    const apiKeyEnc = body.apiKey ? c.secrets.encrypt(body.apiKey) : null;
    if (existing) {
      await c.db.raw.run(
        `UPDATE metadata_providers SET api_key_enc = COALESCE(?, api_key_enc), enabled = COALESCE(?, enabled), priority = COALESCE(?, priority), rate_limit = COALESCE(?, rate_limit) WHERE kind = ?`,
        [apiKeyEnc, body.enabled === undefined ? null : body.enabled ? 1 : 0, body.priority ?? null, body.rateLimit ? JSON.stringify(body.rateLimit) : null, kind],
      );
    }
    const { configureMetadataProviders } = await import("../container.js");
    await configureMetadataProviders({ db: c.db, secrets: c.secrets, registry: c.metadataRegistry });
    return { ok: true };
  });

  // ── Download clients ───────────────────────────────────────────────────
  app.get("/config/download-clients", async (req) => {
    admin(req);
    const rows = await c.db.raw.all<Record<string, unknown>>(`SELECT * FROM download_clients ORDER BY priority`);
    return rows.map((r) => ({
      id: r.id, name: r.name, kind: r.kind, engine: r.engine, url: r.url, username: r.username,
      category: r.category, priority: r.priority, enabled: !!r.enabled, downloadDir: r.download_dir,
      remotePath: r.remote_path, localPath: r.local_path,
      hasCredentials: !!(r.password_enc || r.api_key_enc), health: r.health ? JSON.parse(String(r.health)) : null,
    }));
  });
  app.post("/config/download-clients", async (req) => {
    admin(req, "admin");
    const body = parse(z.object({
      id: z.string().optional(),
      name: z.string().min(1),
      kind: z.enum(["torrent", "usenet"]),
      engine: z.enum(["qbittorrent", "sabnzbd", "transmission", "nzbget"]),
      url: z.string().url(),
      username: z.string().optional(),
      password: z.string().optional(),
      apiKey: z.string().optional(),
      category: z.string().optional(),
      priority: z.number().default(1),
      enabled: z.boolean().default(true),
      downloadDir: z.string().optional(),
      remotePath: z.string().optional(),
      localPath: z.string().optional(),
    }), req.body);
    if (body.kind === "torrent" && !["qbittorrent", "transmission"].includes(body.engine)) throw badRequest("Torrent clients must use qBittorrent or Transmission");
    if (body.kind === "usenet" && !["sabnzbd", "nzbget"].includes(body.engine)) throw badRequest("Usenet clients must use SABnzbd or NZBGet");
    const remotePath = body.remotePath?.trim() || null;
    const localPath = body.localPath?.trim() || null;
    if (!isValidPathMapping(remotePath, localPath)) throw badRequest("Set both the client path and the local path, or leave both blank");
    if (remotePath && !isValidRemotePath(remotePath)) throw badRequest("The client path must be an absolute path (for example /downloads or D:\\Downloads)");
    if (localPath && !isValidLocalPath(localPath)) throw badRequest("The local path must be an absolute path inside the Whydah container (for example /storage/downloads)");
    const id = body.id ?? `${body.engine}-${Date.now().toString(36)}`;
    const passwordEnc = body.password ? c.secrets.encrypt(body.password) : null;
    const apiKeyEnc = body.apiKey ? c.secrets.encrypt(body.apiKey) : null;
    await c.db.raw.run(
      `INSERT INTO download_clients (id, name, kind, engine, url, username, password_enc, api_key_enc, category, priority, enabled, download_dir, remote_path, local_path)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, kind = excluded.kind, engine = excluded.engine, url = excluded.url, username = excluded.username,
         password_enc = COALESCE(excluded.password_enc, download_clients.password_enc), api_key_enc = COALESCE(excluded.api_key_enc, download_clients.api_key_enc),
         category = excluded.category, priority = excluded.priority, enabled = excluded.enabled, download_dir = excluded.download_dir,
         remote_path = excluded.remote_path, local_path = excluded.local_path`,
      [id, body.name, body.kind, body.engine, body.url, body.username ?? null, passwordEnc, apiKeyEnc, body.category ?? null, body.priority, body.enabled ? 1 : 0, body.downloadDir?.trim() || null, remotePath, localPath],
    );
    const { configureDownloadClients } = await import("../container.js");
    await configureDownloadClients({ db: c.db, secrets: c.secrets, registry: c.downloadRegistry });
    // qBittorrent refuses to add a torrent to a category that does not exist.
    // Create it now so a freshly linked external client works first time.
    let categoryCreated: boolean | undefined;
    let warning: string | undefined;
    if (body.engine === "qbittorrent" && body.category) {
      const adapter = c.downloadRegistry.tryGet(id);
      const ensured = adapter
        ? await dispatchMethod<{ created: boolean; error?: string }>(adapter, "ensureCategory", body.category)?.catch((err: Error) => ({ created: false, error: err.message }))
        : undefined;
      if (ensured) {
        categoryCreated = ensured.created;
        if (ensured.error) warning = `Client saved, but the category could not be created: ${ensured.error}`;
      }
    }
    return { id, categoryCreated, warning };
  });
  app.delete("/config/download-clients/:id", async (req) => {
    admin(req, "admin");
    await c.db.raw.run(`DELETE FROM download_clients WHERE id = ?`, [(req.params as { id: string }).id]);
    const { configureDownloadClients } = await import("../container.js");
    await configureDownloadClients({ db: c.db, secrets: c.secrets, registry: c.downloadRegistry });
    return { ok: true };
  });
  // Test an unsaved client so the Add dialog can prefill paths before saving.
  app.post("/config/download-clients/detect", async (req) => {
    admin(req);
    const body = parse(z.object({
      engine: z.enum(["qbittorrent", "sabnzbd", "transmission", "nzbget"]),
      url: z.string().url(),
      username: z.string().optional(),
      password: z.string().optional(),
      apiKey: z.string().optional(),
      category: z.string().optional(),
    }), req.body);
    const adapter: DownloadClientAdapter = body.engine === "qbittorrent"
      ? new QbittorrentAdapter({ url: body.url, username: body.username, password: body.password })
      : body.engine === "transmission"
        ? new TransmissionAdapter({ url: body.url, username: body.username, password: body.password })
        : body.engine === "nzbget"
          ? new NzbgetAdapter({ url: body.url, username: body.username, password: body.password })
          : new SabnzbdAdapter({ url: body.url, apiKey: body.apiKey ?? "" });
    const result = await adapter.test();
    if (!result.ok) return result;
    let categoryCreated: boolean | undefined;
    let categoryError: string | undefined;
    if (body.category && adapter.ensureCategory) {
      const ensured = (await dispatchMethod<{ created: boolean; error?: string }>(adapter, "ensureCategory", body.category)) ?? { created: false };
      categoryCreated = ensured.created;
      categoryError = ensured.error;
    }
    return {
      ...result,
      detectedSavePath: await adapter.defaultSavePath?.().catch(() => null),
      categoryCreated,
      categoryError,
    };
  });
  app.post("/config/download-clients/:id/test", async (req) => {
    admin(req);
    const id = (req.params as { id: string }).id;
    const adapter = c.downloadRegistry.tryGet(id);
    if (!adapter) return { ok: false, error: "Client is disabled or not configured" };
    const result = await adapter.test();
    await c.db.raw.run(`UPDATE download_clients SET health = ? WHERE id = ?`, [JSON.stringify({ ...result, at: Date.now() }), id]);
    if (result.ok && adapter.ensureCategory) {
      const row = await c.db.raw.get<{ category: string | null }>(`SELECT category FROM download_clients WHERE id = ?`, [id]);
      if (row?.category) {
        const ensured = (await dispatchMethod<{ created: boolean; error?: string }>(adapter, "ensureCategory", row.category)) ?? { created: false };
        return { ...result, detectedSavePath: await adapter.defaultSavePath?.().catch(() => null), categoryCreated: ensured.created, categoryError: ensured.error };
      }
    }
    return { ...result, detectedSavePath: result.ok ? await adapter.defaultSavePath?.().catch(() => null) : null };
  });

  // ── Media servers (watch history) ──────────────────────────────────────
  app.get("/config/media-servers", async (req) => {
    admin(req);
    const rows = await c.db.raw.all<{ id: string; provider: string; name: string; url: string; resolve_ip: string | null; enabled: number; share_watched: number; last_sync_at: number | null; token_enc: string | null; user_map_json: string | null }>(
      `SELECT id, provider, name, url, resolve_ip, enabled, share_watched, last_sync_at, token_enc, user_map_json FROM media_server_connections ORDER BY name`,
    );
    return rows.map((row) => ({
      id: row.id,
      provider: row.provider,
      name: row.name,
      url: row.url,
      resolveIp: row.resolve_ip,
      enabled: !!row.enabled,
      shareWatched: !!row.share_watched,
      lastSyncAt: row.last_sync_at ? Number(row.last_sync_at) : null,
      hasToken: !!row.token_enc,
      userMap: row.user_map_json ? (JSON.parse(row.user_map_json) as Record<string, string>) : {},
    }));
  });

  app.patch("/config/media-servers/:id", async (req) => {
    admin(req, "admin");
    if (!c.modules.isEnabled("playback")) throw badRequest("Playback tracking is disabled in this deployment");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ shareWatched: z.boolean().optional() }), req.body ?? {});
    if (body.shareWatched !== undefined) {
      await c.db.raw.run(`UPDATE media_server_connections SET share_watched = ? WHERE id = ?`, [body.shareWatched ? 1 : 0, id]);
    }
    return { ok: true };
  });

  app.post("/config/media-servers/watched-sync", async (req) => {
    admin(req, "admin");
    if (!c.modules.isEnabled("playback")) throw badRequest("Playback tracking is disabled in this deployment");
    const jobId = await c.jobs.enqueue("watch.state_sync", { category: "normal" });
    return { queued: !!jobId, jobId };
  });
  app.post("/config/media-servers", async (req) => {
    admin(req, "admin");
    const body = parse(z.object({
      id: z.string().optional(),
      provider: z.enum(["plex", "emby", "jellyfin"]),
      name: z.string().min(1),
      url: z.string().url(),
      resolveIp: z.string().optional(),
      token: z.string().optional(),
      enabled: z.boolean().default(true),
    }), req.body);
    const id = body.id ?? `media-${Date.now().toString(36)}`;
    const tokenEnc = body.token ? c.secrets.encrypt(body.token) : null;
    await c.db.raw.run(
      `INSERT INTO media_server_connections (id, provider, name, url, resolve_ip, token_enc, enabled, created_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET provider = excluded.provider, name = excluded.name, url = excluded.url, resolve_ip = excluded.resolve_ip,
         token_enc = COALESCE(excluded.token_enc, media_server_connections.token_enc), enabled = excluded.enabled`,
      [id, body.provider, body.name, body.url.replace(/\/$/, ""), body.resolveIp?.trim() || null, tokenEnc, body.enabled ? 1 : 0, Date.now()],
    );
    return { id };
  });
  app.delete("/config/media-servers/:id", async (req) => {
    admin(req, "admin");
    await c.db.raw.run(`DELETE FROM media_server_connections WHERE id = ?`, [(req.params as { id: string }).id]);
    return { ok: true };
  });
  app.post("/config/media-servers/:id/sync", async (req) => {
    admin(req, "admin");
    if (!c.modules.isEnabled("playback")) throw badRequest("Playback tracking is disabled in this deployment");
    const jobId = await c.jobs.enqueue("watch.sync", { payload: { id: (req.params as { id: string }).id }, category: "user" });
    return { jobId };
  });

  app.get("/config/media-servers/:id/users", async (req) => {
    admin(req);
    const { id } = req.params as { id: string };
    const row = await c.db.raw.get<{ user_map_json: string | null }>(`SELECT user_map_json FROM media_server_connections WHERE id = ?`, [id]);
    if (!row) return { users: [] };
    const mapped = row.user_map_json ? (JSON.parse(row.user_map_json) as Record<string, string>) : {};
    const rows = await c.db.raw.all<{ provider_user: string }>(
      `SELECT DISTINCT provider_user FROM watch_history WHERE connection_id = ? AND provider_user IS NOT NULL ORDER BY provider_user`,
      [id],
    );
    return { users: [...new Set([...rows.map((entry) => entry.provider_user), ...Object.keys(mapped)])].sort() };
  });

  app.patch("/config/media-servers/:id/user-map", async (req) => {
    admin(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ userMap: z.record(z.string(), z.string()) }), req.body);
    await c.db.raw.run(`UPDATE media_server_connections SET user_map_json = ? WHERE id = ?`, [JSON.stringify(body.userMap), id]);
    return { ok: true };
  });

  // ── Media-server accounts → Whydah users ────────────────────────────────

  app.get("/config/media-servers/:id/accounts", async (req) => {
    admin(req, "admin");
    const { id } = req.params as { id: string };
    const { connection, accounts } = await listMediaServerAccounts({ db: c.db, secrets: c.secrets, logger: c.logger }, id);
    const identities = await c.db.raw.all<{ id: string; user_id: string; provider_user_id: string }>(
      `SELECT id, user_id, provider_user_id FROM user_media_identities WHERE connection_id = ?`,
      [id],
    );
    const users = new Map((await c.auth.listUsers()).map((user) => [user.id, user.username]));
    const byAccount = new Map(identities.map((identity) => [identity.provider_user_id, identity]));
    const mapRow = await c.db.raw.get<{ user_map_json: string | null }>(`SELECT user_map_json FROM media_server_connections WHERE id = ?`, [id]);
    let mapping: Record<string, string> = {};
    try {
      mapping = mapRow?.user_map_json ? (JSON.parse(mapRow.user_map_json) as Record<string, string>) : {};
    } catch {
      mapping = {};
    }
    return {
      connection,
      accounts: accounts.map((account) => {
        const identity = byAccount.get(account.providerUserId);
        // Existing playback mappings also count as "linked", so importing does
        // not create a duplicate account for someone already using Whydah.
        const mappedUserId = identity?.user_id ?? mapping[account.username] ?? mapping[account.providerUserId] ?? null;
        return {
          ...account,
          identityId: identity?.id ?? null,
          linkedUserId: mappedUserId,
          linkedUsername: mappedUserId ? users.get(mappedUserId) ?? "unknown" : null,
        };
      }),
    };
  });

  app.post("/config/media-servers/:id/import-users", async (req) => {
    const auth = admin(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(
      z.object({
        accounts: z
          .array(z.object({ providerUserId: z.string().min(1), username: z.string().min(1), linkUserId: z.string().optional() }))
          .min(1)
          .max(500),
        role: z.enum(["admin", "user", "readonly"]).default("user"),
        accessScope: z.enum(["full", "limited", "requests"]).optional(),
        requestAutoApprove: z.boolean().optional(),
        requestAutoMonitor: z.boolean().optional(),
        requestAutoSearch: z.boolean().optional(),
        createInvites: z.boolean().default(true),
      }),
      req.body,
    );
    const connection = await c.db.raw.get<{ id: string; provider: string }>(
      `SELECT id, provider FROM media_server_connections WHERE id = ?`,
      [id],
    );
    if (!connection) throw notFound("Media server");
    const results: {
      providerUserId: string;
      username: string;
      userId: string | null;
      status: "created" | "linked" | "exists";
      invitePath?: string;
    }[] = [];
    const mapEntries: Record<string, string> = {};
    // Respect existing playback mappings: those people already have an account.
    const mapRow = await c.db.raw.get<{ user_map_json: string | null }>(`SELECT user_map_json FROM media_server_connections WHERE id = ?`, [id]);
    let existingMap: Record<string, string> = {};
    try {
      existingMap = mapRow?.user_map_json ? (JSON.parse(mapRow.user_map_json) as Record<string, string>) : {};
    } catch {
      existingMap = {};
    }
    let changed = false;
    for (const account of body.accounts) {
      const existing = await c.db.raw.get<{ user_id: string }>(
        `SELECT user_id FROM user_media_identities WHERE connection_id = ? AND provider_user_id = ?`,
        [id, account.providerUserId],
      );
      if (existing) {
        results.push({ ...account, userId: existing.user_id, status: "exists" });
        continue;
      }
      let userId = account.linkUserId ?? existingMap[account.username] ?? existingMap[account.providerUserId] ?? null;
      if (userId) {
        const target = await c.db.raw.get<{ id: string }>(`SELECT id FROM users WHERE id = ?`, [userId]);
        if (!target) throw notFound("User to link");
        results.push({ ...account, userId, status: "linked" });
      } else {
        const user = await c.auth.createInactiveUser({
          suggestedUsername: account.username,
          role: body.role,
          accessScope: body.accessScope,
          requestAutoApprove: body.requestAutoApprove,
          requestAutoMonitor: body.requestAutoMonitor,
          requestAutoSearch: body.requestAutoSearch,
        });
        userId = user.id;
        const result: (typeof results)[number] = { ...account, userId, status: "created" };
        if (body.createInvites) {
          const invite = await c.auth.createInvite(user.id, auth.userId);
          result.invitePath = `/invite/${invite.token}`;
        }
        results.push(result);
      }
      await c.db.raw.run(
        `INSERT INTO user_media_identities (id, user_id, connection_id, provider, provider_user_id, username, created_at)
         VALUES (?, ?, ?, ?, ?, ?, ?)`,
        [ulid(), userId, id, connection.provider, account.providerUserId, account.username, Date.now()],
      );
      await relinkWatchHistory(c, id, account.username, userId);
      mapEntries[account.username] = userId;
      mapEntries[account.providerUserId] = userId;
      changed = true;
    }
    if (changed) {
      await mergeConnectionUserMap(c, id, mapEntries);
      await c.jobs.enqueue("watch.sync", { payload: { id }, category: "user" });
    }
    await c.auth.audit(auth.userId, "user.media_import", id, {
      created: results.filter((result) => result.status === "created").length,
      linked: results.filter((result) => result.status === "linked").length,
    });
    return { results };
  });

  app.get("/config/media-identities", async (req) => {
    admin(req, "admin");
    return {
      identities: await c.db.raw.all<{ id: string; user_id: string; username: string; provider: string; connection_id: string; connection_name: string; user_username: string }>(
        `SELECT i.id, i.user_id, i.username, i.provider, i.connection_id, m.name AS connection_name, u.username AS user_username
         FROM user_media_identities i
         LEFT JOIN media_server_connections m ON m.id = i.connection_id
         LEFT JOIN users u ON u.id = i.user_id
         ORDER BY u.username, i.username`,
      ),
    };
  });

  app.post("/users/:id/media-identities", async (req) => {
    const auth = admin(req, "admin");
    const { id } = req.params as { id: string };
    const body = parse(
      z.object({ connectionId: z.string().min(1), providerUserId: z.string().min(1), username: z.string().min(1) }),
      req.body,
    );
    const [user, connection] = await Promise.all([
      c.db.raw.get<{ id: string }>(`SELECT id FROM users WHERE id = ?`, [id]),
      c.db.raw.get<{ id: string; provider: string }>(`SELECT id, provider FROM media_server_connections WHERE id = ?`, [body.connectionId]),
    ]);
    if (!user) throw notFound("User");
    if (!connection) throw notFound("Media server");
    const identityId = ulid();
    await c.db.raw.run(
      `INSERT INTO user_media_identities (id, user_id, connection_id, provider, provider_user_id, username, created_at)
       VALUES (?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(connection_id, provider_user_id) DO UPDATE SET user_id = excluded.user_id, username = excluded.username`,
      [identityId, id, body.connectionId, connection.provider, body.providerUserId, body.username, Date.now()],
    );
    await relinkWatchHistory(c, body.connectionId, body.username, id);
    await mergeConnectionUserMap(c, body.connectionId, { [body.username]: id, [body.providerUserId]: id });
    await c.jobs.enqueue("watch.sync", { payload: { id: body.connectionId }, category: "user" });
    await c.auth.audit(auth.userId, "user.media_identity.linked", id, { connectionId: body.connectionId, username: body.username });
    return { ok: true };
  });

  app.delete("/users/:id/media-identities/:identityId", async (req) => {
    const auth = admin(req, "admin");
    const { id, identityId } = req.params as { id: string; identityId: string };
    const identity = await c.db.raw.get<{ id: string; connection_id: string; provider_user_id: string; username: string }>(
      `SELECT id, connection_id, provider_user_id, username FROM user_media_identities WHERE id = ? AND user_id = ?`,
      [identityId, id],
    );
    if (!identity) throw notFound("Media account");
    await c.db.raw.run(`DELETE FROM user_media_identities WHERE id = ?`, [identity.id]);
    const row = await c.db.raw.get<{ user_map_json: string | null }>(`SELECT user_map_json FROM media_server_connections WHERE id = ?`, [identity.connection_id]);
    if (row?.user_map_json) {
      try {
        const mapping = JSON.parse(row.user_map_json) as Record<string, string>;
        for (const key of [identity.username, identity.provider_user_id]) {
          if (mapping[key] === id) delete mapping[key];
        }
        await c.db.raw.run(`UPDATE media_server_connections SET user_map_json = ? WHERE id = ?`, [JSON.stringify(mapping), identity.connection_id]);
      } catch {
        /* leave an unreadable map untouched */
      }
    }
    await c.auth.audit(auth.userId, "user.media_identity.unlinked", id, { connectionId: identity.connection_id, username: identity.username });
    return { ok: true };
  });

  // ── Import lists ────────────────────────────────────────────────────────
  app.get("/config/import-lists", async (req) => {
    admin(req);
    return c.importLists.list();
  });
  app.post("/config/import-lists", async (req) => {
    admin(req, "admin");
    const body = parse(z.object({
      id: z.string().optional(),
      name: z.string().min(1),
      kind: z.enum(["tmdb-trending-movie", "tmdb-trending-series", "tmdb-popular-movie", "tmdb-popular-series"]),
      enabled: z.boolean().default(true),
      autoMonitor: z.boolean().default(false),
      syncIntervalMin: z.number().int().min(15).default(1440),
      rootFolderId: z.string().optional(),
      qualityProfileId: z.string().optional(),
    }), req.body);
    return c.importLists.save({
      id: body.id,
      name: body.name,
      kind: body.kind,
      enabled: body.enabled,
      autoMonitor: body.autoMonitor,
      syncIntervalMin: body.syncIntervalMin,
      settings: { rootFolderId: body.rootFolderId, qualityProfileId: body.qualityProfileId },
    });
  });
  app.delete("/config/import-lists/:id", async (req) => {
    admin(req, "admin");
    await dispatchMethod(c.importLists, "remove", (req.params as { id: string }).id);
    return { ok: true };
  });
  app.post("/config/import-lists/:id/sync", async (req) => {
    admin(req, "admin");
    const jobId = await c.jobs.enqueue("import_list.sync", { payload: { id: (req.params as { id: string }).id }, category: "user" });
    return { jobId };
  });

  // ── VPN ────────────────────────────────────────────────────────────────
  app.get("/config/vpn", async (req) => {
    admin(req);
    assertVpn();
    const rows = await c.db.raw.all<Record<string, unknown>>(
      `SELECT id, provider, protocol, server, country, scope, enabled, auto_reconnect,
              port_provider, port_internal_ipv4, forwarded_port, port_expires_at, port_updated_at,
              (port_token_enc IS NOT NULL) AS has_port_token
         FROM vpn_configs`,
    );
    return rows;
  });
  app.post("/config/vpn", async (req) => {
    admin(req, "admin");
    assertVpn();
    const body = parse(z.object({
      id: z.string().optional(),
      provider: z.enum(["embedded", "mullvad", "wireguard", "openvpn"]),
      protocol: z.enum(["wireguard", "openvpn"]).default("wireguard"),
      server: z.string().optional(),
      country: z.string().optional(),
      config: z.string().optional(),
      scope: z.enum(["torrent", "usenet", "both", "everything"]).default("torrent"),
      enabled: z.boolean().default(true),
      autoReconnect: z.boolean().default(true),
      portForwarding: z
        .object({
          provider: z.literal("azire").default("azire"),
          token: z.string().optional(),
          internalIpv4: z.string().optional(),
          enabled: z.boolean().default(true),
        })
        .optional(),
    }), req.body);
    // Whydah runs a single tunnel, so a saved config replaces any previous one.
    // Reuse the existing row when no id is supplied (e.g. a scope-only edit) so
    // an omitted config does not discard the stored credentials.
    const existing = await c.db.raw.get<{ id: string; config_enc: string | null }>(
      `SELECT id, config_enc FROM vpn_configs ORDER BY rowid LIMIT 1`,
    );
    const id = body.id ?? existing?.id ?? `vpn-${Date.now().toString(36)}`;
    const configChanged = body.config
      ? !existing?.config_enc || c.secrets.decrypt(existing.config_enc) !== body.config
      : false;
    const pf = body.portForwarding;
    const tokenEnc = pf?.token ? c.secrets.encrypt(pf.token) : null;
    const ipv4 = pf?.internalIpv4 ?? (body.config ? configIpv4(body.config) : null);
    await c.db.raw.transaction(async () => {
      await c.db.raw.run(`DELETE FROM vpn_configs WHERE id <> ?`, [id]);
      await c.db.raw.run(
        `INSERT INTO vpn_configs (id, provider, protocol, server, country, config_enc, scope, enabled, auto_reconnect, port_provider, port_token_enc, port_internal_ipv4)
         VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
         ON CONFLICT(id) DO UPDATE SET provider = excluded.provider, protocol = excluded.protocol, server = excluded.server, country = excluded.country,
           config_enc = COALESCE(excluded.config_enc, vpn_configs.config_enc), scope = excluded.scope, enabled = excluded.enabled, auto_reconnect = excluded.auto_reconnect,
           port_provider = COALESCE(excluded.port_provider, vpn_configs.port_provider),
           port_token_enc = COALESCE(excluded.port_token_enc, vpn_configs.port_token_enc),
           port_internal_ipv4 = COALESCE(excluded.port_internal_ipv4, vpn_configs.port_internal_ipv4)`,
        [
          id, body.provider, body.protocol, body.server ?? null, body.country ?? null,
          body.config ? c.secrets.encrypt(body.config) : null, body.scope, body.enabled ? 1 : 0, body.autoReconnect ? 1 : 0,
          pf ? pf.provider : null, tokenEnc, ipv4 ?? null,
        ],
      );
      // A different WireGuard config means the old forwarded port is tied to
      // the wrong device/address; clear it so the next request/connect renews.
      if (configChanged) {
        await c.db.raw.run(
          `UPDATE vpn_configs SET forwarded_port = NULL, port_expires_at = NULL, port_updated_at = NULL WHERE id = ?`,
          [id],
        );
      }
      if (pf && pf.enabled === false) {
        await c.db.raw.run(
          `UPDATE vpn_configs SET port_provider = NULL, port_token_enc = NULL, port_internal_ipv4 = NULL,
             forwarded_port = NULL, port_expires_at = NULL, port_updated_at = NULL WHERE id = ?`,
          [id],
        );
      }
    });
    return { id };
  });
  app.get("/config/vpn/port-forwarding", async (req) => {
    admin(req);
    assertVpn();
    return c.vpnPortForward.status();
  });
  app.post("/config/vpn/port-forwarding", async (req) => {
    admin(req, "admin");
    assertVpn();
    const result = await c.vpnPortForward.request();
    await c.auth.audit(req.auth!.userId, "vpn.port_forward", String(result.port));
    return result;
  });
  app.delete("/config/vpn/port-forwarding", async (req) => {
    admin(req, "admin");
    assertVpn();
    await c.db.raw.run(
      `UPDATE vpn_configs SET port_provider = NULL, port_token_enc = NULL, port_internal_ipv4 = NULL,
         forwarded_port = NULL, port_expires_at = NULL, port_updated_at = NULL`,
    );
    return c.vpnPortForward.status();
  });
  app.delete("/config/vpn/:id", async (req) => {
    admin(req, "admin");
    assertVpn();
    const id = (req.params as { id: string }).id;
    const active = await c.vpn.activeConfig().catch(() => null);
    if (active?.id === id) await c.vpn.disconnect().catch(() => undefined);
    await c.db.raw.run(`DELETE FROM vpn_configs WHERE id = ?`, [id]);
    return { ok: true };
  });
}

/** First IPv4 in a WireGuard config's `Address` line. */
function configIpv4(config: string): string | null {
  const line = config.match(/^\s*Address\s*=\s*(.+)$/im)?.[1];
  const first = line?.split(",")[0]?.trim();
  return first && /^\d+\.\d+\.\d+\.\d+$/.test(first) ? first : null;
}
