import type { FastifyInstance, FastifyRequest } from "fastify";
import { z } from "zod";
import {
  badRequest,
  notFound,
  normalizeLanguage,
  scoreSubtitleResults,
  subtitleSidecarPath,
  ulid,
  writeSubtitleAtomic,
  type SubtitleFileInventory,
  type SubtitleSearchResult,
  type SubtitleTarget,
  type SubtitleTrack,
} from "@whydah/core";
import { guard, parse } from "../http.js";
import { assertReadablePath } from "../storage-paths.js";
import { lstat } from "node:fs/promises";
import { dirname, resolve } from "node:path";

interface SubtitleProviderRow {
  id: string;
  kind: string;
  name: string;
  api_key_enc: string | null;
  settings_enc: string | null;
  quota_json: string | null;
  enabled: number;
}

interface ProfileRow {
  id: string;
  name: string;
  languages: string;
  is_default: number;
  created_at: number;
  updated_at: number;
}

const requirementSchema = z.object({
  language: z.string().min(2).max(20),
  forced: z.enum(["any", "only", "never"]).default("any"),
  hearingImpaired: z.enum(["any", "only", "never"]).default("any"),
});

const profileInput = z.object({
  name: z.string().trim().min(1).max(80),
  languages: z.array(requirementSchema).min(1).max(20),
  isDefault: z.boolean().optional(),
});

export async function subtitleRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  app.addHook("preHandler", async () => {
    if (!c.modules.isEnabled("subtitles")) throw notFound("Subtitles module is disabled");
  });

  // ── Providers ────────────────────────────────────────────────────────────
  app.get("/subtitles/providers", async (req) => {
    guard(req, "readonly");
    const rows = await c.db.raw.all<SubtitleProviderRow>(`SELECT * FROM subtitle_providers ORDER BY name`);
    return { providers: rows.map((row) => publicProvider(row, c.secrets.decryptJson(row.settings_enc))) };
  });

  app.patch("/subtitles/providers/:id", async (req) => {
    guard(req, "admin");
    const id = (req.params as { id: string }).id;
    if (id !== "opensubtitles") throw notFound("Subtitle provider");
    const body = parse(
      z.object({
        apiKey: z.string().max(4096).optional(),
        username: z.string().max(256).optional(),
        password: z.string().max(4096).optional(),
        enabled: z.boolean().optional(),
        clearApiKey: z.boolean().optional(),
        clearAccount: z.boolean().optional(),
      }),
      req.body ?? {},
    );
    const apiKey = body.apiKey?.trim();
    if (body.clearApiKey && apiKey) throw badRequest("Cannot replace and clear the API key in the same request");
    if (body.clearAccount && (body.username !== undefined || body.password !== undefined)) {
      throw badRequest("Cannot replace and clear the account in the same request");
    }

    const existing = await c.db.raw.get<SubtitleProviderRow>(`SELECT * FROM subtitle_providers WHERE id = ?`, [id]);
    const previousAccount = c.secrets.decryptJson<{ username?: string; password?: string }>(existing?.settings_enc) ?? {};
    const username = body.username === undefined ? previousAccount.username : body.username.trim();
    const password = body.password ? body.password : previousAccount.password;
    if (!body.clearAccount && ((username && !password) || (!username && password))) {
      throw badRequest("OpenSubtitles account login requires both username and password");
    }
    const settingsEnc = body.clearAccount || !username ? null : c.secrets.encryptJson({ username, password });
    const apiKeyEnc = body.clearApiKey ? null : apiKey ? c.secrets.encrypt(apiKey) : existing?.api_key_enc ?? null;
    const enabled = body.enabled === undefined ? (existing?.enabled ?? 1) : body.enabled ? 1 : 0;
    await c.db.raw.run(
      `INSERT INTO subtitle_providers (id, kind, name, api_key_enc, settings_enc, enabled) VALUES (?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET api_key_enc = excluded.api_key_enc, settings_enc = excluded.settings_enc, enabled = excluded.enabled`,
      [id, id, "OpenSubtitles", apiKeyEnc, settingsEnc, enabled],
    );

    const { configureSubtitleProviders } = await import("../container.js");
    await configureSubtitleProviders({ db: c.db, secrets: c.secrets, service: c.subtitles, modules: c.modules, logger: c.logger });
    const saved = await c.db.raw.get<SubtitleProviderRow>(`SELECT * FROM subtitle_providers WHERE id = ?`, [id]);
    return { provider: publicProvider(saved!, c.secrets.decryptJson(saved?.settings_enc)) };
  });

  app.post("/subtitles/providers/:id/test", async (req) => {
    guard(req, "admin");
    const id = (req.params as { id: string }).id;
    await c.subtitles.testProvider(id);
    return { ok: true };
  });

  // ── Language profiles ────────────────────────────────────────────────────
  app.get("/subtitles/profiles", async (req) => {
    guard(req, "readonly");
    const rows = await c.db.raw.all<ProfileRow>(`SELECT * FROM subtitle_profiles ORDER BY is_default DESC, name`);
    return { profiles: rows.map(publicProfile) };
  });

  app.post("/subtitles/profiles", async (req) => {
    guard(req, "admin");
    const body = parse(profileInput.extend({ id: z.string().optional() }), req.body);
    const now = Date.now();
    const id = body.id ?? ulid();
    const languages = normalizeRequirements(body.languages);
    await c.db.raw.transaction(async () => {
      if (body.isDefault) await c.db.raw.run(`UPDATE subtitle_profiles SET is_default = 0, updated_at = ?`, [now]);
      await c.db.raw.run(
        `INSERT INTO subtitle_profiles (id, name, languages, is_default, created_at, updated_at) VALUES (?, ?, ?, ?, ?, ?)
         ON CONFLICT(id) DO UPDATE SET name = excluded.name, languages = excluded.languages, is_default = excluded.is_default, updated_at = excluded.updated_at`,
        [id, body.name, JSON.stringify(languages), body.isDefault ? 1 : 0, now, now],
      );
    });
    return { profile: publicProfile((await c.db.raw.get<ProfileRow>(`SELECT * FROM subtitle_profiles WHERE id = ?`, [id]))!) };
  });

  app.patch("/subtitles/profiles/:id", async (req) => {
    guard(req, "admin");
    const id = (req.params as { id: string }).id;
    const body = parse(profileInput.partial(), req.body);
    const existing = await c.db.raw.get<ProfileRow>(`SELECT * FROM subtitle_profiles WHERE id = ?`, [id]);
    if (!existing) throw notFound("Subtitle profile");
    const now = Date.now();
    await c.db.raw.transaction(async () => {
      if (body.isDefault) await c.db.raw.run(`UPDATE subtitle_profiles SET is_default = 0, updated_at = ?`, [now]);
      await c.db.raw.run(
        `UPDATE subtitle_profiles SET name = ?, languages = ?, is_default = ?, updated_at = ? WHERE id = ?`,
        [
          body.name ?? existing.name,
          body.languages ? JSON.stringify(normalizeRequirements(body.languages)) : existing.languages,
          body.isDefault === undefined ? existing.is_default : body.isDefault ? 1 : 0,
          now,
          id,
        ],
      );
    });
    return { profile: publicProfile((await c.db.raw.get<ProfileRow>(`SELECT * FROM subtitle_profiles WHERE id = ?`, [id]))!) };
  });

  app.delete("/subtitles/profiles/:id", async (req) => {
    guard(req, "admin");
    const id = (req.params as { id: string }).id;
    if (id === "default-english") throw badRequest("The fallback English profile cannot be deleted");
    await c.db.raw.transaction(async () => {
      await c.db.raw.run(`UPDATE library_items SET subtitle_profile_id = NULL WHERE subtitle_profile_id = ?`, [id]);
      await c.db.raw.run(`DELETE FROM subtitle_profiles WHERE id = ?`, [id]);
    });
    return { ok: true };
  });

  // ── Wanted, item inventory, and history ──────────────────────────────────
  app.get("/subtitles/wanted", async (req) => {
    guard(req, "readonly");
    const query = parse(
      z.object({
        kind: z.enum(["movie", "series", "anime"]).optional(),
        language: z.string().optional(),
        autoOnly: z.coerce.boolean().optional(),
        limit: z.coerce.number().int().min(1).max(100).default(50),
        offset: z.coerce.number().int().min(0).default(0),
      }),
      req.query,
    );
    const all = await c.subtitleInventory.listWanted({ ...query, limit: 500, offset: 0 });
    const admin = isAdmin(req);
    const languages: Record<string, number> = {};
    for (const file of all) for (const requirement of file.missing) languages[requirement.language] = (languages[requirement.language] ?? 0) + 1;
    return {
      items: all.slice(query.offset, query.offset + query.limit).map((file) => publicInventory(file, admin)),
      total: all.length,
      hasMore: all.length === 500,
      summary: {
        movies: all.filter((file) => file.target.itemKind === "movie").length,
        series: all.filter((file) => file.target.itemKind === "series").length,
        anime: all.filter((file) => file.target.itemKind === "anime").length,
        languages,
      },
    };
  });

  app.get("/library/:id/subtitles", async (req) => {
    guard(req, "readonly");
    const id = (req.params as { id: string }).id;
    return { files: (await c.subtitleInventory.listItem(id)).map((file) => publicInventory(file, isAdmin(req))) };
  });

  app.patch("/library/:id/subtitles", async (req) => {
    guard(req, "admin");
    const id = (req.params as { id: string }).id;
    const body = parse(
      z.object({
        profileId: z.string().nullable().optional(),
        autoDownload: z.boolean().optional(),
        autoUpgrade: z.boolean().optional(),
      }),
      req.body,
    );
    if (body.profileId) await requireProfile(c.db, body.profileId);
    return c.catalog.update(id, {
      subtitleProfileId: body.profileId,
      subtitleAuto: body.autoDownload,
      subtitleUpgrade: body.autoUpgrade,
    });
  });

  app.patch("/subtitles/bulk", async (req) => {
    guard(req, "admin");
    const body = parse(
      z.object({
        ids: z.array(z.string()).min(1).max(1000),
        profileId: z.string().nullable().optional(),
        autoDownload: z.boolean().optional(),
        autoUpgrade: z.boolean().optional(),
      }),
      req.body,
    );
    if (body.profileId) await requireProfile(c.db, body.profileId);
    for (const id of body.ids) {
      await c.catalog.update(id, {
        subtitleProfileId: body.profileId,
        subtitleAuto: body.autoDownload,
        subtitleUpgrade: body.autoUpgrade,
      });
    }
    return { updated: body.ids.length };
  });

  app.get("/subtitles/history", async (req) => {
    guard(req, "readonly");
    const query = parse(
      z.object({
        itemId: z.string().optional(),
        mediaFileId: z.string().optional(),
        action: z.string().optional(),
        status: z.enum(["completed", "failed"]).optional(),
        limit: z.coerce.number().int().min(1).max(200).default(50),
        offset: z.coerce.number().int().min(0).default(0),
      }),
      req.query,
    );
    const conditions: string[] = [];
    const params: unknown[] = [];
    if (query.itemId) { conditions.push(`h.item_id = ?`); params.push(query.itemId); }
    if (query.mediaFileId) { conditions.push(`h.media_file_id = ?`); params.push(query.mediaFileId); }
    if (query.action) { conditions.push(`h.action = ?`); params.push(query.action); }
    if (query.status) { conditions.push(`h.status = ?`); params.push(query.status); }
    params.push(query.limit, query.offset);
    const rows = await c.db.raw.all<Record<string, unknown>>(
      `SELECT h.*, li.title AS item_title, e.season_number, e.episode_number, e.title AS episode_title
       FROM subtitle_history h
       LEFT JOIN library_items li ON li.id = h.item_id
       LEFT JOIN episodes e ON e.id = h.episode_id
       ${conditions.length ? `WHERE ${conditions.join(" AND ")}` : ""}
       ORDER BY h.created_at DESC LIMIT ? OFFSET ?`,
      params,
    );
    const admin = isAdmin(req);
    return { items: rows.map((row) => ({ ...row, path: admin ? row.path : null, flags: parseJson(row.flags, []) })) };
  });

  // ── Search and exact-result download ─────────────────────────────────────
  app.post("/subtitles/search", async (req) => {
    guard(req, "user");
    const body = parse(z.object({ mediaFileId: z.string(), language: z.string().optional(), providerId: z.string().optional() }), req.body);
    const target = await requireTarget(c.subtitleInventory, body.mediaFileId);
    const results = await searchTarget(c, target, body.language, body.providerId);
    return { results: c.subtitles.cacheSearchResults(target.mediaFileId, results) };
  });

  app.post("/subtitles/download", async (req) => {
    guard(req, "user");
    const body = parse(z.object({ mediaFileId: z.string(), searchId: z.string(), replace: z.boolean().default(false) }), req.body);
    const target = await requireTarget(c.subtitleInventory, body.mediaFileId);
    const result = c.subtitles.resolveSearchResult(target.mediaFileId, body.searchId);
    const jobId = await c.jobs.enqueue("subtitle.download", {
      payload: { target, result, replace: body.replace },
      category: "user",
      dedupeKey: `subtitle:${target.mediaFileId}:${result.fileId ?? result.id}`,
    });
    return { queued: jobId !== null, jobId };
  });

  app.post("/subtitles/auto", async (req) => {
    guard(req, "user");
    const body = parse(z.object({ mediaFileId: z.string(), language: z.string().optional(), replace: z.boolean().default(false) }), req.body);
    const target = await requireTarget(c.subtitleInventory, body.mediaFileId);
    const results = await searchTarget(c, target, body.language);
    if (results.length === 0) return { queued: false, reason: "No matching subtitles found" };
    const selected = results[0]!;
    const cached = c.subtitles.cacheSearchResults(target.mediaFileId, [selected])[0]!;
    const jobId = await c.jobs.enqueue("subtitle.download", {
      payload: { target, result: selected, replace: body.replace },
      category: "user",
      dedupeKey: `subtitle:${target.mediaFileId}:${selected.fileId ?? selected.id}`,
    });
    return { queued: jobId !== null, jobId, searchId: cached.searchId };
  });

  app.post("/subtitles/wanted", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ itemIds: z.array(z.string()).max(1000).optional() }), req.body ?? {});
    const jobId = await c.jobs.enqueue("subtitle.wanted", { payload: { itemIds: body.itemIds, manual: true }, category: "user" });
    return { queued: jobId !== null, jobId };
  });

  app.post("/subtitles/inventory", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ mediaFileId: z.string().optional(), itemId: z.string().optional() }), req.body ?? {});
    const jobId = await c.jobs.enqueue("subtitle.inventory", { payload: body, category: "maintenance" });
    return { queued: jobId !== null, jobId };
  });

  // ── External sidecar upload/delete ───────────────────────────────────────
  app.put("/subtitles/upload", { bodyLimit: 8 * 1024 * 1024 }, async (req) => {
    guard(req, "admin");
    const query = parse(
      z.object({
        mediaFileId: z.string(),
        language: z.string().min(2).max(20),
        format: z.enum(["srt", "ass", "ssa", "vtt", "sub", "idx", "sup"]),
        forced: z.coerce.boolean().default(false),
        hearingImpaired: z.coerce.boolean().default(false),
        replace: z.coerce.boolean().default(false),
      }),
      req.query,
    );
    const target = await requireTarget(c.subtitleInventory, query.mediaFileId);
    const language = normalizeLanguage(query.language);
    if (!language) throw badRequest("A known subtitle language is required");
    const flags = [query.forced ? "forced" : null, query.hearingImpaired ? "sdh" : null].filter((flag): flag is "forced" | "sdh" => !!flag);
    const destination = subtitleSidecarPath(target.mediaPath, language, query.format, flags);
    const mediaDir = resolve(dirname(target.mediaPath));
    if (dirname(destination) !== mediaDir) throw badRequest("Invalid subtitle destination");
    assertReadablePath(destination);
    const existing = await lstat(destination).catch(() => null);
    if (existing?.isSymbolicLink()) throw badRequest("Subtitle destination cannot be a symlink");

    const chunks: Buffer[] = [];
    let size = 0;
    for await (const chunk of req.body as NodeJS.ReadableStream) {
      const bytes = Buffer.isBuffer(chunk) ? chunk : Buffer.from(chunk);
      size += bytes.length;
      if (size > 8 * 1024 * 1024) throw badRequest("Subtitle upload exceeds the 8 MB limit");
      chunks.push(bytes);
    }
    if (size === 0) throw badRequest("Subtitle upload is empty");
    await writeSubtitleAtomic(destination, Buffer.concat(chunks), query.replace);
    await c.subtitleInventory.refreshMediaFile(target.mediaFileId);
    await c.subtitleInventory.recordHistory({
      mediaFileId: target.mediaFileId, itemId: target.itemId, episodeId: target.episodeId,
      action: "upload", status: "completed", language, flags, path: destination,
    });
    await c.events.emit("subtitle.uploaded", { itemId: target.itemId, mediaFileId: target.mediaFileId, path: destination, language });
    await c.notifications.notifyTrigger("subtitle", { title: `Subtitle uploaded for ${target.title}`, message: `${language} · ${query.format}` });
    return { ok: true, path: isAdmin(req) ? destination : null };
  });

  app.delete("/subtitles/tracks/:id", async (req) => {
    guard(req, "admin");
    const id = (req.params as { id: string }).id;
    const track = await c.db.raw.get<TrackRow & { item_id: string; episode_id: string | null; title: string }>(
      `SELECT st.*, mf.item_id, mf.episode_id, li.title FROM subtitle_tracks st
       JOIN media_files mf ON mf.id = st.media_file_id JOIN library_items li ON li.id = mf.item_id WHERE st.id = ?`,
      [id],
    );
    if (!track) throw notFound("Subtitle track");
    if (track.kind !== "external" || !track.path) throw badRequest("Embedded subtitle streams cannot be deleted");
    assertReadablePath(track.path);
    const existing = await lstat(track.path).catch(() => null);
    if (existing?.isSymbolicLink()) throw badRequest("Subtitle destination cannot be a symlink");
    const { unlink } = await import("node:fs/promises");
    await unlink(track.path);
    await c.subtitleInventory.refreshMediaFile(track.media_file_id);
    await c.subtitleInventory.recordHistory({
      mediaFileId: track.media_file_id, itemId: track.item_id, episodeId: track.episode_id ?? undefined,
      action: "delete", status: "completed", language: track.language ?? undefined, path: track.path,
    });
    await c.events.emit("subtitle.deleted", { itemId: track.item_id, mediaFileId: track.media_file_id, path: track.path, language: track.language ?? undefined });
    await c.notifications.notifyTrigger("subtitle", { title: `Subtitle deleted for ${track.title}`, message: track.language ?? "Unknown language" });
    return { ok: true };
  });
}

async function searchTarget(
  c: import("../container.js").Container,
  target: SubtitleTarget,
  language?: string,
  providerId?: string,
): Promise<SubtitleSearchResult[]> {
  const inventory = await c.subtitleInventory.listItem(target.itemId);
  const file = inventory.find((entry) => entry.target.mediaFileId === target.mediaFileId);
  const requirements = language
    ? [{ language: normalizeLanguage(language) ?? language, forced: "any" as const, hearingImpaired: "any" as const }]
    : file?.missing ?? [];
  const results: SubtitleSearchResult[] = [];
  for (const requirement of requirements) {
    try {
      const found = await c.subtitles.search({
        imdbId: target.imdbId,
        tmdbId: target.tmdbId,
        tvdbId: target.tvdbId,
        title: target.title,
        year: target.year ?? undefined,
        seasonNumber: target.seasonNumber,
        episodeNumber: target.episodeNumber,
        language: requirement.language,
        videoSize: (await c.db.raw.get<{ size: number }>(`SELECT size FROM media_files WHERE id = ?`, [target.mediaFileId]))?.size,
        providerId,
      });
      const ranked = scoreSubtitleResults(found, {
        mediaName: target.mediaPath,
        forced: requirement.forced,
        hearingImpaired: requirement.hearingImpaired,
      });
      results.push(...ranked);
      await c.subtitleInventory.recordHistory({
        mediaFileId: target.mediaFileId, itemId: target.itemId, episodeId: target.episodeId,
        action: "search", status: "completed", language: requirement.language, detail: `${ranked.length} results`,
      });
    } catch (err) {
      await c.subtitleInventory.recordHistory({
        mediaFileId: target.mediaFileId, itemId: target.itemId, episodeId: target.episodeId,
        action: "search", status: "failed", language: requirement.language, detail: (err as Error).message,
      });
      throw err;
    }
  }
  return results.sort((a, b) => (b.score ?? 0) - (a.score ?? 0));
}

async function requireTarget(inventory: import("../container.js").Container["subtitleInventory"], mediaFileId: string): Promise<SubtitleTarget> {
  const target = await inventory.getTarget(mediaFileId);
  if (!target) throw notFound("Mapped media file");
  return target;
}

function publicInventory(file: SubtitleFileInventory, admin: boolean) {
  return {
    ...file,
    target: publicTarget(file.target, admin),
    tracks: file.tracks.map((track) => publicTrack(track, admin)),
  };
}

function publicTarget(target: SubtitleTarget, admin: boolean) {
  return { ...target, mediaPath: admin ? target.mediaPath : null };
}

function publicTrack(track: SubtitleTrack, admin: boolean) {
  return { ...track, path: admin ? track.path : null };
}

function publicProvider(row: SubtitleProviderRow, account: { username?: string; password?: string } | null) {
  return {
    id: row.id,
    kind: row.kind,
    name: row.name,
    enabled: !!row.enabled,
    hasApiKey: !!row.api_key_enc,
    hasAccount: !!(account?.username && account.password),
    quota: parseJson(row.quota_json, null),
  };
}

function publicProfile(row: ProfileRow) {
  return {
    id: row.id,
    name: row.name,
    languages: parseJson(row.languages, []),
    isDefault: !!row.is_default,
    createdAt: row.created_at,
    updatedAt: row.updated_at,
  };
}

function normalizeRequirements(input: z.infer<typeof requirementSchema>[]) {
  return input.map((requirement) => {
    const language = normalizeLanguage(requirement.language);
    if (!language) throw badRequest(`Unknown subtitle language: ${requirement.language}`);
    return { ...requirement, language };
  });
}

async function requireProfile(db: import("../container.js").Container["db"], id: string): Promise<void> {
  if (!(await db.raw.get(`SELECT id FROM subtitle_profiles WHERE id = ?`, [id]))) throw badRequest("Subtitle profile not found");
}

function parseJson<T>(value: unknown, fallback: T): T {
  if (typeof value !== "string" || !value) return fallback;
  try { return JSON.parse(value) as T; } catch { return fallback; }
}

function isAdmin(req: FastifyRequest): boolean {
  return req.auth?.role === "admin";
}

interface TrackRow {
  id: string;
  media_file_id: string;
  kind: string;
  path: string | null;
  language: string | null;
}
