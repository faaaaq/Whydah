import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { statfs } from "node:fs/promises";
import { guard, parse } from "../http.js";

export async function systemRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  app.get("/system/version", async () => ({ version: process.env.WHYDAH_VERSION ?? "1.2.11", node: process.version, driver: c.db.driver }));

  /** Dashboard aggregate: one request for the widgets. */
  app.get("/dashboard", async (req) => {
    guard(req);
    const db = c.db;
    const now = Date.now();
    const [recentMovies, recentEpisodes, downloads, wanted, storage, activity, grabs, jobStats, vpn, indexers, health] = await Promise.all([
      db.raw.all(`SELECT id, title, year, images, added_at FROM library_items WHERE kind = 'movie' ORDER BY added_at DESC LIMIT 8`),
      db.raw.all(
        `SELECT * FROM (
           SELECT e.id, e.item_id, i.title AS series, e.season_number, e.episode_number, e.title AS episode_title, e.has_file, e.air_date
           FROM episodes e JOIN library_items i ON i.id = e.item_id
           WHERE e.air_date IS NOT NULL
           ORDER BY ABS(e.air_date - ?) LIMIT 8
         ) ORDER BY air_date ASC, series ASC`,
        [now],
      ),
      db.raw.all(`SELECT id, title, kind, size, downloaded, speed, status, info FROM downloads WHERE status IN ('downloading','queued','stalled','moving') ORDER BY last_update_at DESC LIMIT 8`),
      db.raw.all(
        `SELECT e.item_id, i.title AS series, i.kind, COUNT(*) AS missing FROM episodes e JOIN library_items i ON i.id = e.item_id
         WHERE e.monitored = 1 AND e.has_file = 0 AND i.monitored = 1
         GROUP BY e.item_id, i.title, i.kind ORDER BY missing DESC LIMIT 8`,
      ),
      c.storage.overview().catch(() => null),
      db.raw.all(`SELECT * FROM activity ORDER BY at DESC LIMIT 12`),
      db.raw.all(`SELECT * FROM grabs ORDER BY added_at DESC LIMIT 6`),
      c.jobs.stats(),
      c.modules.isEnabled("vpn")
        ? c.vpn.status()
        : Promise.resolve({ state: "disabled", provider: null, isolationVerified: false }),
      db.raw.all(`SELECT id, name, health, enabled FROM indexers ORDER BY name`),
      db.raw.all(`SELECT kind, COUNT(*) AS n FROM library_items GROUP BY kind`),
    ]);
    const counts = await db.raw.all<{ kind: string; n: number }>(`SELECT kind, COUNT(*) AS n FROM library_items GROUP BY kind`);
    const libraryCounts: Record<string, number> = { movie: 0, series: 0, anime: 0 };
    for (const row of counts) libraryCounts[row.kind] = Number(row.n);
    void health;
    return {
      counts: libraryCounts,
      recentMovies: recentMovies.map((r) => ({ ...r, images: r.images ? JSON.parse(String(r.images)) : [] })),
      recentEpisodes,
      downloads: downloads.map((d) => ({ ...d, info: d.info ? JSON.parse(String(d.info)) : null })),
      wanted,
      storage,
      activity,
      grabs,
      jobs: jobStats,
      vpn,
      indexers: indexers.map((i) => ({ ...i, health: i.health ? JSON.parse(String(i.health)) : null })),
      now,
    };
  });

  app.get("/system/health", async (req) => {
    guard(req);
    const dbOk = await c.db.raw.get<{ ok: number }>(`SELECT 1 AS ok`).then(() => true).catch(() => false);
    const vpn = c.modules.isEnabled("vpn")
      ? await c.vpn.status()
      : { state: "disabled", provider: null, isolationVerified: false };
    const jobStats = await c.jobs.stats();
    const indexerRows = await c.db.raw.all<{ id: string; name: string; health: string | null }>(`SELECT id, name, health FROM indexers WHERE enabled = 1`);
    const clientRows = await c.db.raw.all<{ id: string; name: string; health: string | null }>(`SELECT id, name, health FROM download_clients WHERE enabled = 1`);
    const storage = await c.storage.overview().catch(() => null);
    const indexers = indexerRows.map((r) => ({ id: r.id, name: r.name, health: r.health ? JSON.parse(r.health) : null }));
    const clients = clientRows.map((r) => ({ id: r.id, name: r.name, health: r.health ? JSON.parse(r.health) : null }));
    const alerts: { severity: "fatal" | "warning"; message: string }[] = [];
    if (!dbOk) alerts.push({ severity: "fatal", message: "The database is unavailable. Searches, imports and the UI cannot make progress." });
    if (clients.length > 0 && clients.every((client) => client.health?.ok === false)) {
      alerts.push({ severity: "fatal", message: "Every enabled download client is unhealthy. Grabs will fail until one reconnects." });
    }
    if (indexers.length > 0 && indexers.every((indexer) => indexer.health?.ok === false)) {
      alerts.push({ severity: "warning", message: "Every enabled indexer is unhealthy. Searches will return no results." });
    }
    for (const root of storage?.roots ?? []) {
      if (root.error) alerts.push({ severity: "fatal", message: `Library root ${root.path} is unavailable: ${root.error}` });
      else if (root.belowMinimum) alerts.push({ severity: "warning", message: `Library root ${root.path} is below its minimum free space.` });
      else if (root.freeBytes != null && root.freeBytes < 5 * 1024 ** 3) alerts.push({ severity: "warning", message: `Library root ${root.path} has less than 5 GB free.` });
    }
    if (c.modules.isEnabled("vpn") && vpn.state !== "connected") {
      alerts.push({ severity: "warning", message: "VPN is not connected. Download engines remain blocked by the killswitch." });
    }
    return {
      uptimeMs: Date.now() - c.startedAt,
      database: { ok: dbOk, driver: c.db.driver },
      jobs: jobStats,
      vpn,
      metadata: c.metadata.health(),
      indexers,
      downloadClients: clients,
      storage: storage
        ? {
            roots: storage.roots.map((root) => ({
              path: root.path,
              freeBytes: root.freeBytes,
              belowMinimum: root.belowMinimum,
              ...(root.error ? { error: root.error } : {}),
            })),
          }
        : null,
      alerts,
      memory: process.memoryUsage(),
    };
  });

  app.get("/system/jobs", async (req) => {
    guard(req);
    const q = parse(z.object({ status: z.string().optional(), limit: z.coerce.number().default(100) }), req.query);
    const rows = await c.db.raw.all(
      `SELECT id, type, category, priority, status, attempts, max_attempts, run_at, started_at, finished_at, heartbeat_at, progress, error, result, payload, dedupe_key, acknowledged_at FROM jobs ${q.status ? "WHERE status = ?" : "WHERE status IN ('queued','running') OR (status = 'failed' AND acknowledged_at IS NULL)"} ORDER BY CASE status WHEN 'running' THEN 0 WHEN 'queued' THEN 1 ELSE 2 END, priority DESC, run_at DESC LIMIT ?`,
      q.status ? [q.status, q.limit] : [q.limit],
    );
    return { stats: await c.jobs.stats(), jobs: rows };
  });

  // Compact feed for the top-right activity/progress widget: active work first,
  // then recent meaningful jobs and the newest activity entries. High-frequency
  // housekeeping jobs are excluded from "recent" so they do not drown out real
  // scans, searches, imports and failures.
  app.get("/system/activity-feed", async (req) => {
    guard(req);
    const routine = ["downloads.refresh", "seeding.check", "vpn.health", "announcements.poll", "scan.reconcile", "maintenance.cleanup"];
    const routinePlaceholders = routine.map(() => "?").join(", ");
    const active = await c.db.raw.all(
      `SELECT id, type, category, priority, status, attempts, max_attempts, run_at, started_at, finished_at, progress, error, dedupe_key
       FROM jobs WHERE status IN ('queued','running')
       ORDER BY CASE status WHEN 'running' THEN 0 ELSE 1 END, priority DESC, run_at ASC LIMIT 20`,
    );
    const recentJobs = await c.db.raw.all(
      `SELECT id, type, category, priority, status, attempts, max_attempts, run_at, started_at, finished_at, progress, error, dedupe_key
       FROM jobs
       WHERE status IN ('completed','failed','cancelled') AND type NOT IN (${routinePlaceholders})
       ORDER BY COALESCE(finished_at, started_at, run_at) DESC LIMIT 10`,
      routine,
    );
    const activity = await c.db.raw.all(`SELECT * FROM activity ORDER BY at DESC LIMIT 10`);
    return { stats: await c.jobs.stats(), active, recentJobs, activity, now: Date.now() };
  });

  app.post("/system/jobs", async (req) => {
    guard(req, "user");
    const body = parse(z.object({ type: z.string(), payload: z.unknown().optional() }), req.body);
    const id = await c.jobs.enqueue(body.type, { payload: body.payload, category: "user" });
    return { id };
  });

  app.post("/system/jobs/acknowledge", async (req) => {
    guard(req, "user");
    const body = parse(z.object({ ids: z.array(z.string()).optional() }), req.body ?? {});
    const now = Date.now();
    if (body.ids?.length) {
      await c.db.raw.run(
        `UPDATE jobs SET acknowledged_at = ? WHERE status = 'failed' AND acknowledged_at IS NULL AND id IN (${body.ids.map(() => "?").join(",")})`,
        [now, ...body.ids],
      );
    } else {
      await c.db.raw.run(`UPDATE jobs SET acknowledged_at = ? WHERE status = 'failed' AND acknowledged_at IS NULL`, [now]);
    }
    return { ok: true };
  });

  app.delete("/system/jobs/:id", async (req) => {
    guard(req, "user");
    return { cancelled: await c.jobs.cancel((req.params as { id: string }).id) };
  });

  app.get("/system/metadata/health", async (req) => {
    guard(req);
    const cache = await c.db.raw.get<{ n: number; expired: number }>(
      `SELECT COUNT(*) AS n, SUM(CASE WHEN expires_at < ? THEN 1 ELSE 0 END) AS expired FROM metadata_cache`,
      [Date.now()],
    );
    return { providers: c.metadata.health(), cache: { entries: cache?.n ?? 0, expired: cache?.expired ?? 0 } };
  });

  app.post("/system/metadata/refresh", async (req) => {
    guard(req, "user");
    await c.metadata.invalidate();
    return { ok: true };
  });

  app.get("/activity", async (req) => {
    guard(req);
    const q = parse(z.object({ limit: z.coerce.number().default(100), category: z.string().optional(), level: z.string().optional() }), req.query);
    const where: string[] = [];
    const params: unknown[] = [];
    if (q.category) {
      where.push("a.category = ?");
      params.push(q.category);
    }
    if (q.level) {
      where.push("a.level = ?");
      params.push(q.level);
    }
    return c.db.raw.all(
      `SELECT a.*, i.kind AS item_kind
       FROM activity a
       LEFT JOIN library_items i ON i.id = a.item_id
       ${where.length ? `WHERE ${where.join(" AND ")}` : ""}
       ORDER BY a.at DESC LIMIT ?`,
      [...params, q.limit],
    );
  });

  app.get("/activity/trace/:grabId", async (req) => {
    guard(req);
    const { grabId } = req.params as { grabId: string };
    const grab = await c.db.raw.get<Record<string, unknown>>(`SELECT * FROM grabs WHERE id = ?`, [grabId]);
    const decision = grab ? await c.db.raw.get<Record<string, unknown>>(`SELECT * FROM release_decisions WHERE id = ?`, [grab.decision_id]) : undefined;
    const download = await c.db.raw.get<Record<string, unknown>>(`SELECT * FROM downloads WHERE grab_id = ?`, [grabId]);
    const activity = await c.db.raw.all(`SELECT * FROM activity WHERE grab_id = ? ORDER BY at`, [grabId]);
    return { grab, decision, download, activity };
  });

  app.get("/decisions", async (req) => {
    guard(req);
    const q = parse(z.object({ itemId: z.string().optional(), limit: z.coerce.number().default(50) }), req.query);
    const rows = await c.db.raw.all<Record<string, unknown>>(
      `SELECT * FROM release_decisions ${q.itemId ? "WHERE item_id = ?" : ""} ORDER BY created_at DESC LIMIT ?`,
      q.itemId ? [q.itemId, q.limit] : [q.limit],
    );
    return rows.map((r) => ({ ...r, release: r.release ? JSON.parse(String(r.release)) : null, reasons: r.reasons ? JSON.parse(String(r.reasons)) : [] }));
  });

  app.get("/system/storage", async (req) => {
    guard(req);
    const roots = await c.appConfig.rootFolders();
    const usage = await c.db.raw.all<{ item_id: string; bytes: number }>(`SELECT item_id, SUM(size) AS bytes FROM media_files WHERE item_id IS NOT NULL AND status != 'missing' GROUP BY item_id`);
    const byKind = await c.db.raw.all<{ kind: string; bytes: number; files: number }>(
      `SELECT i.kind, SUM(f.size) AS bytes, COUNT(*) AS files FROM media_files f JOIN library_items i ON i.id = f.item_id WHERE f.status != 'missing' GROUP BY i.kind`,
    );
    const filesystems = await Promise.all(
      roots.map(async (root) => {
        try {
          const st = await statfs(root.path);
          const total = st.blocks * st.bsize;
          const free = st.bavail * st.bsize;
          return { root: root.path, totalBytes: total, freeBytes: free, usedBytes: total - free };
        } catch (err) {
          return { root: root.path, error: (err as Error).message };
        }
      }),
    );
    const totalLibraryBytes = usage.reduce((a, u) => a + Number(u.bytes), 0);
    return { roots, filesystems, byKind, totalLibraryBytes, largestItems: usage.sort((a, b) => b.bytes - a.bytes).slice(0, 10) };
  });

  app.get("/system/scan", async (req) => {
    guard(req);
    const q = parse(z.object({ status: z.string().optional(), limit: z.coerce.number().default(200) }), req.query);
    return c.db.raw.all(
      `SELECT id, path, size, status, parsed_title, parsed_season, parsed_episode, parsed_absolute, item_id, last_seen_at FROM media_files ${q.status ? "WHERE status = ?" : ""} ORDER BY last_seen_at DESC LIMIT ?`,
      q.status ? [q.status, q.limit] : [q.limit],
    );
  });

  app.post("/system/scan", async (req) => {
    guard(req, "user");
    const body = parse(z.object({ rootFolderId: z.string() }), req.body);
    const roots = await c.appConfig.rootFolders();
    const root = roots.find((r) => r.id === body.rootFolderId);
    if (!root) return { error: "Root folder not found" };
    const kind = root.category === "movies" ? "movie" : root.category === "anime" ? "anime" : "series";
    const jobId = await c.jobs.enqueue("scan.library", { payload: { rootFolderId: root.id, path: root.path, kind }, category: "user" });
    return { jobId };
  });

  app.post("/system/analyze/:mediaFileId", async (req) => {
    guard(req, "user");
    const { mediaFileId } = req.params as { mediaFileId: string };
    const row = await c.db.raw.get<{ path: string }>(`SELECT path FROM media_files WHERE id = ?`, [mediaFileId]);
    if (!row) return { error: "File not found" };
    const jobId = await c.jobs.enqueue("media.analyze", { payload: { path: row.path, mediaFileId }, category: "user" });
    return { jobId };
  });

  // Per-file variant of the item-level purge: edit one MKV's header metadata.
  app.post("/system/purge-titles/:mediaFileId", async (req) => {
    guard(req, "user");
    const { mediaFileId } = req.params as { mediaFileId: string };
    const row = await c.db.raw.get<{ path: string; item_id: string | null }>(`SELECT path, item_id FROM media_files WHERE id = ?`, [mediaFileId]);
    if (!row) return { error: "File not found" };
    if (!row.path.toLowerCase().endsWith(".mkv")) return { jobId: null, queued: false, files: 0 };
    const jobId = await c.jobs.enqueue("media.clean_titles", {
      payload: { itemId: row.item_id ?? undefined, paths: [row.path], source: "manual" },
      category: "user",
    });
    return { jobId, queued: jobId !== null, files: 1 };
  });

  app.get("/media-files/:id/analysis", async (req) => {
    guard(req);
    const { id } = req.params as { id: string };
    const row = await c.db.raw.get<{ path: string }>(`SELECT path FROM media_files WHERE id = ?`, [id]);
    if (!row) return { error: "File not found" };
    return c.analyzer.lookup(row.path);
  });

  app.get("/system/backups", async (req) => {
    guard(req, "admin");
    return c.db.raw.all(`SELECT * FROM backups ORDER BY at DESC LIMIT 20`);
  });

  app.post("/system/backup", async (req) => {
    guard(req, "admin");
    const jobId = await c.jobs.enqueue("system.backup", { payload: {}, category: "user" });
    return { jobId };
  });

  app.get("/system/logs", async (req) => {
    guard(req, "admin");
    const q = parse(z.object({ limit: z.coerce.number().default(200) }), req.query);
    return c.db.raw.all(
      `SELECT id, at, level, category, title, message, item_id FROM activity WHERE level IN ('warn','error') ORDER BY at DESC LIMIT ?`,
      [q.limit],
    );
  });
}

