import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { badRequest, notFound } from "@whydah/core";
import { guard, parse } from "../http.js";
import { dispatchMethod } from "./dispatch.js";

const kindSchema = z.enum(["movie", "series", "anime"]);
const listKindSchema = z.enum(["movie", "series", "mixed"]);
const listProviderSchema = z.enum(["tmdb", "imdb", "trakt"]);

export async function requestRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  // The requests module can be disabled from Settings → Modules (takes effect
  // on restart). Guard the whole encapsulated route block so the API surface
  // disappears rather than returning stale request data. Per-route `guard()`
  // calls below still enforce auth and roles.
  app.addHook("preHandler", async () => {
    if (!c.modules.isEnabled("requests")) throw notFound("Requests module is disabled");
  });

  app.get("/requests", async (req) => {
    guard(req, "readonly");
    const all = await c.requests.list(req.auth!.role === "admin" ? undefined : req.auth!.userId);
    return { requests: all, pending: all.filter((request) => request.status === "pending").length };
  });

  app.post("/requests", async (req) => {
    guard(req, "user");
    const body = parse(z.object({
      kind: kindSchema,
      tmdbId: z.number().int().positive().optional(),
      tvdbId: z.number().int().positive().optional(),
      imdbId: z.string().optional(),
      title: z.string().min(1),
      year: z.number().int().optional(),
      seasons: z.array(z.number().int()).max(100).optional(),
      note: z.string().max(1000).optional(),
    }), req.body);
    return c.requests.create({ ...body, userId: req.auth!.userId });
  });

  app.post("/requests/:id/approve", async (req) => {
    guard(req, "admin");
    // Cleanup is an approver decision, not something the requester sets.
    const body = parse(z.object({ cleanupDays: z.number().int().min(1).max(3650).optional() }), req.body ?? {});
    const request = await c.requests.approve((req.params as { id: string }).id, req.auth!.userId, { cleanupDays: body.cleanupDays });
    await c.auth.audit(req.auth!.userId, "request.approved", request.id, { title: request.title, itemId: request.itemId, cleanupDays: body.cleanupDays });
    return request;
  });

  app.delete("/requests/:id", async (req) => {
    const auth = guard(req, "user");
    const { id } = req.params as { id: string };
    if (auth.role !== "admin") {
      const own = (await c.requests.list(auth.userId)).find((request) => request.id === id);
      if (!own) throw notFound("Request");
      if (own.status !== "pending") throw badRequest("Only pending requests can be cancelled");
    }
    await dispatchMethod(c.requests, "remove", id);
    return { ok: true };
  });

  app.post("/requests/:id/reject", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ note: z.string().max(1000).optional() }), req.body ?? {});
    const request = await c.requests.reject((req.params as { id: string }).id, req.auth!.userId, body.note);
    await c.auth.audit(req.auth!.userId, "request.rejected", request.id, { title: request.title });
    return request;
  });

  // ── Request lists (owner-managed; admins can see and manage all) ─────────

  app.get("/requests/lists", async (req) => {
    const auth = guard(req, "readonly");
    return { lists: await c.requestLists.list(auth.role === "admin" ? undefined : auth.userId) };
  });

  app.get("/requests/lists/providers", async (req) => {
    guard(req, "readonly");
    return c.requestLists.providers();
  });

  app.post("/requests/lists", async (req) => {
    const auth = guard(req, "user");
    const body = parse(
      z.object({
        url: z.string().min(1).max(500),
        provider: listProviderSchema.optional(),
        name: z.string().max(200).optional(),
        kind: listKindSchema.optional(),
        autoRequest: z.boolean().optional(),
      }),
      req.body,
    );
    const list = await c.requestLists.create({ ...body, userId: auth.userId });
    await c.auth.audit(auth.userId, "request_list.create", list.id, { provider: list.provider, reference: list.reference });
    return list;
  });

  app.patch("/requests/lists/:id", async (req) => {
    const auth = guard(req, "user");
    const body = parse(
      z.object({
        name: z.string().min(1).max(200).optional(),
        kind: listKindSchema.optional(),
        enabled: z.boolean().optional(),
        autoRequest: z.boolean().optional(),
      }),
      req.body ?? {},
    );
    return c.requestLists.update((req.params as { id: string }).id, { userId: auth.userId, admin: auth.role === "admin" }, body);
  });

  app.delete("/requests/lists/:id", async (req) => {
    const auth = guard(req, "user");
    await dispatchMethod(c.requestLists, "remove", (req.params as { id: string }).id, { userId: auth.userId, admin: auth.role === "admin" });
    return { ok: true };
  });

  app.post("/requests/lists/:id/sync", async (req) => {
    const auth = guard(req, "user");
    const id = (req.params as { id: string }).id;
    await c.requestLists.requireOwned(id, { userId: auth.userId, admin: auth.role === "admin" });
    const jobId = await c.jobs.enqueue("request_list.sync", { payload: { listId: id }, category: "user" });
    return { queued: true, jobId };
  });

  app.post("/requests/lists/:id/import", async (req) => {
    const auth = guard(req, "user");
    const body = parse(z.object({ csv: z.string().min(1) }), req.body);
    return c.requestLists.importCsv((req.params as { id: string }).id, { userId: auth.userId, admin: auth.role === "admin" }, body.csv);
  });
}
