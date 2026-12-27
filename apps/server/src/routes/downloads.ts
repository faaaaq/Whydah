import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { evaluatePolicy, selectPolicy } from "@whydah/core";
import { guard, parse } from "../http.js";

export async function downloadRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  const engine = (clientId: string) => {
    const adapter = c.downloadRegistry.tryGet(clientId);
    if (!adapter) return null;
    return adapter;
  };

  // ── Unified download list (all clients) ───────────────────────────────
  app.get("/downloads", async (req) => {
    guard(req);
    const q = parse(z.object({ clientId: z.string().optional(), kind: z.enum(["torrent", "usenet"]).optional() }), req.query);
    const clients = c.downloadRegistry.list().filter((a) => (!q.clientId || a.id === q.clientId) && (!q.kind || a.kind === q.kind));
    const results = await Promise.all(
      clients.map(async (adapter) => {
        try {
          const items = await adapter.list();
          return items.map((d) => ({ ...d, clientId: adapter.id, clientName: adapter.label }));
        } catch (err) {
          return [{ clientId: adapter.id, clientName: adapter.label, error: (err as Error).message }];
        }
      }),
    );
    return results.flat();
  });

  app.get("/downloads/:clientId/:id", async (req) => {
    guard(req);
    const { clientId, id } = req.params as { clientId: string; id: string };
    const adapter = engine(clientId);
    if (!adapter) return { error: "Client not configured" };
    const download = await adapter.get(id);
    const details = adapter instanceof Object && "details" in adapter && typeof (adapter as { details?: unknown }).details === "function"
      ? await (adapter as unknown as { details: (id: string) => Promise<unknown> }).details(id)
      : null;
    return { download, details };
  });

  app.post("/downloads", async (req) => {
    guard(req, "user");
    const body = parse(
      z.object({
        clientId: z.string(),
        magnet: z.string().optional(),
        url: z.string().optional(),
        torrentBase64: z.string().optional(),
        title: z.string().optional(),
        category: z.string().optional(),
        paused: z.boolean().optional(),
        sequential: z.boolean().optional(),
      }),
      req.body,
    );
    const adapter = engine(body.clientId);
    if (!adapter) return { error: "Client not configured" };
    const source = body.magnet
      ? ({ type: "magnet", value: body.magnet } as const)
      : body.torrentBase64
        ? ({ type: "file", value: new Uint8Array(Buffer.from(body.torrentBase64, "base64")) } as const)
        : body.url
          ? ({ type: "url", value: body.url } as const)
          : null;
    if (!source) return { error: "Provide a magnet, torrent file or URL" };
    return adapter.add({ kind: adapter.kind, source, title: body.title, category: body.category, paused: body.paused, sequential: body.sequential });
  });

  app.post("/downloads/:clientId/:id/:action", async (req) => {
    guard(req, "user");
    const { clientId, id, action } = req.params as { clientId: string; id: string; action: string };
    const adapter = engine(clientId);
    if (!adapter) return { error: "Client not configured" };
    const body = parse(z.object({ deleteFiles: z.boolean().optional(), priority: z.enum(["low", "normal", "high"]).optional(), sequential: z.boolean().optional(), position: z.enum(["top", "up", "down", "bottom"]).optional() }).default({}), req.body ?? {});
    const dispatch = (name: string, ...args: unknown[]) => {
      const method = (adapter as unknown as Record<string, ((...a: unknown[]) => Promise<unknown>) | undefined>)[name];
      return method ? method(...args) : undefined;
    };
    switch (action) {
      case "pause":
      case "resume":
      case "recheck":
      case "reannounce":
        await dispatch(action, [id]);
        break;
      case "remove":
        await dispatch(action, id, body.deleteFiles ?? false);
        break;
      case "priority":
        await dispatch("setPriority", [id], body.priority ?? "normal");
        break;
      case "sequential":
        await dispatch("setSequential", id, body.sequential ?? true);
        break;
      case "queue":
        await dispatch("moveQueue", id, body.position ?? "top");
        break;
      default:
        return { error: `Unknown action ${action}` };
    }
    return { ok: true };
  });

  app.post("/downloads/bulk/:clientId/:action", async (req) => {
    guard(req, "user");
    const { clientId, action } = req.params as { clientId: string; action: string };
    const body = parse(z.object({ ids: z.array(z.string()).min(1), deleteFiles: z.boolean().optional() }), req.body);
    const adapter = engine(clientId);
    if (!adapter) return { error: "Client not configured" };
    const dispatch = (name: string, ...args: unknown[]) => {
      const method = (adapter as unknown as Record<string, ((...a: unknown[]) => Promise<unknown>) | undefined>)[name];
      return method ? method(...args) : undefined;
    };
    if (action === "pause" || action === "resume") await dispatch(action, body.ids);
    else if (action === "remove") {
      for (const id of body.ids) await dispatch(action, id, body.deleteFiles ?? false);
    } else return { error: `Unknown action ${action}` };
    return { ok: true };
  });

  app.get("/downloads/stats/:clientId", async (req) => {
    guard(req);
    const adapter = engine((req.params as { clientId: string }).clientId);
    if (!adapter) return { error: "Client not configured" };
    return { stats: await adapter.stats(), limits: await adapter.limits() };
  });

  app.patch("/downloads/limits/:clientId", async (req) => {
    guard(req, "user");
    const adapter = engine((req.params as { clientId: string }).clientId);
    if (!adapter) return { error: "Client not configured" };
    const body = parse(
      z.object({
        downloadLimit: z.number().min(0).optional(),
        uploadLimit: z.number().min(0).optional(),
        altSpeedEnabled: z.boolean().optional(),
        queueingEnabled: z.boolean().optional(),
        maxActiveDownloads: z.number().int().min(1).max(1000).optional(),
        maxActiveUploads: z.number().int().min(1).max(1000).optional(),
        maxActiveTorrents: z.number().int().min(1).max(2000).optional(),
        maxActiveCheckingTorrents: z.number().int().min(1).max(100).optional(),
        dontCountSlowTorrents: z.boolean().optional(),
        slowTorrentDlRateThreshold: z.number().min(0).max(1_000_000).optional(),
        slowTorrentUpRateThreshold: z.number().min(0).max(1_000_000).optional(),
        maxConnections: z.number().int().min(1).max(100_000).optional(),
        maxConnectionsPerTorrent: z.number().int().min(1).max(10_000).optional(),
        maxUploads: z.number().int().min(1).max(10_000).optional(),
        maxUploadsPerTorrent: z.number().int().min(1).max(1_000).optional(),
        listenPort: z.number().int().min(1).max(65535).optional(),
      }),
      req.body,
    );
    await adapter.setLimits(body);
    return { limits: await adapter.limits() };
  });

  app.post("/downloads/pause-all/:clientId", async (req) => {
    guard(req, "user");
    const adapter = engine((req.params as { clientId: string }).clientId);
    if (adapter?.pauseAll) await adapter.pauseAll();
    return { ok: true };
  });

  app.post("/downloads/resume-all/:clientId", async (req) => {
    guard(req, "user");
    const adapter = engine((req.params as { clientId: string }).clientId);
    if (adapter?.resumeAll) await adapter.resumeAll();
    return { ok: true };
  });

  app.get("/downloads/servers/:clientId", async (req) => {
    guard(req);
    const adapter = engine((req.params as { clientId: string }).clientId);
    return adapter?.servers ? adapter.servers() : [];
  });

  app.put("/downloads/servers/:clientId", async (req) => {
    guard(req, "admin");
    const adapter = engine((req.params as { clientId: string }).clientId);
    if (!adapter?.setServers) return { error: "Client does not support server management" };
    const body = parse(z.object({ servers: z.array(z.object({
      name: z.string(), host: z.string(), port: z.number(), username: z.string().optional(), password: z.string().optional(),
      ssl: z.boolean(), priority: z.number(), connections: z.number(), enabled: z.boolean(),
    })) }), req.body);
    await adapter.setServers(body.servers);
    return { ok: true };
  });

  // ── Seeding policy preview (which policy governs a torrent, and why) ───
  app.get("/seeding/policies", async (req) => {
    guard(req);
    return c.appConfig.seedingPolicies();
  });

  app.post("/seeding/evaluate", async (req) => {
    guard(req);
    const body = parse(z.object({
      infoHash: z.string(),
      ratio: z.number(),
      seedingTimeHours: z.number(),
      uploadedBytes: z.number().default(0),
      isPrivate: z.boolean(),
      category: z.string().optional(),
      trackerHosts: z.array(z.string()).optional(),
    }), req.body);
    const policies = await c.appConfig.seedingPolicies();
    const selected = selectPolicy(policies, body);
    return evaluatePolicy(selected, body);
  });

  // ── Manual refresh trigger ─────────────────────────────────────────────
  app.post("/downloads/refresh", async (req) => {
    guard(req, "user");
    return c.acquisition.refreshDownloads();
  });
}
