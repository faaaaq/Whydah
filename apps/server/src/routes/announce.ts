import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { badRequest } from "@whydah/core";
import { guard, parse } from "../http.js";

const filterNode: z.ZodTypeAny = z.lazy(() =>
  z.union([
    z.object({
      type: z.literal("condition"),
      field: z.enum(["title", "releaseName", "releaseGroup", "resolution", "source", "videoCodec", "audioCodec", "hdr", "audioLanguage", "dualAudio", "subtitleLanguage", "season", "episode", "category", "tracker", "size", "freeleech", "age", "uncensored", "batch", "seeders"]),
      operator: z.enum(["is", "isNot", "contains", "notContains", "matches", "greaterThan", "lessThan", "in", "notIn"]),
      value: z.union([z.string(), z.number(), z.boolean(), z.array(z.union([z.string(), z.number()]))]),
    }),
    z.object({ type: z.literal("group"), logic: z.enum(["and", "or"]), children: z.array(filterNode), negate: z.boolean().optional() }),
  ]),
);

/**
 * Announcement engine endpoints: sources (IRC networks / indexer feeds),
 * filters (Autobrr-style), simulation and the live feed.
 */
export async function announceRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  // ── Sources ────────────────────────────────────────────────────────────
  /** Tracker presets so IRC setup only needs the tracker name. */
  app.get("/announcements/tracker-presets", async (req) => {
    guard(req);
    return c.announcements.trackerPresets();
  });

  app.post("/announcements/irc/detect", async (req) => {
    guard(req, "user");
    const body = parse(z.object({ tracker: z.string().min(1) }), req.body);
    return c.announcements.detectIrc(body.tracker);
  });

  app.get("/announcements/sources", async (req) => {
    guard(req);
    return c.announcements.listSources();
  });

  app.post("/announcements/sources", async (req) => {
    guard(req, "user");
    const body = parse(
      z.object({
        id: z.string().optional(),
        name: z.string().min(1),
        kind: z.enum(["irc", "rss"]),
        tracker: z.string().optional(),
        indexerId: z.string().nullable().optional(),
        settings: z.record(z.string(), z.unknown()),
        secrets: z
          .object({ serverPassword: z.string().optional(), nickservPassword: z.string().optional() })
          .optional(),
        enabled: z.boolean().optional(),
      }),
      req.body,
    );
    return c.announcements.saveSource(body);
  });

  app.delete("/announcements/sources/:id", async (req) => {
    guard(req, "user");
    await c.announcements.deleteSource((req.params as { id: string }).id);
    return { ok: true };
  });

  app.post("/announcements/sources/:id/test", async (req) => {
    guard(req, "user");
    return c.announcements.testSource((req.params as { id: string }).id);
  });

  // ── Filters ────────────────────────────────────────────────────────────
  app.get("/announcements/presets", async (req) => {
    guard(req);
    const presets = c.announcements.presets();
    return c.modules.kindEnabled("anime") ? presets : presets.filter((preset) => !String(preset.key).includes("anime"));
  });

  app.get("/announcements/filters", async (req) => {
    guard(req);
    return c.announcements.listFilters();
  });

  app.post("/announcements/filters", async (req) => {
    guard(req, "user");
    const body = parse(
      z.object({
        id: z.string().optional(),
        name: z.string().min(1),
        enabled: z.boolean().optional(),
        sourceIds: z.array(z.string()).default([]),
        filter: filterNode,
        action: z.object({ type: z.enum(["grab", "notify", "assign", "acquire"]), clientId: z.string().optional(), itemId: z.string().optional() }),
        clientId: z.string().nullable().optional(),
        cooldownSec: z.number().default(600),
        priority: z.number().default(10),
        dryRun: z.boolean().default(false),
      }),
      req.body,
    );
    if (body.action.type === "grab" && body.action.itemId) {
      const item = await c.db.raw.get<{ id: string }>(`SELECT id FROM library_items WHERE id = ?`, [body.action.itemId]);
      if (!item) throw badRequest("The selected library item no longer exists");
    }
    return c.announcements.saveFilter(body as never);
  });

  app.delete("/announcements/filters/:id", async (req) => {
    guard(req, "user");
    await c.announcements.deleteFilter((req.params as { id: string }).id);
    return { ok: true };
  });

  // ── Feed, polling, simulation ──────────────────────────────────────────
  app.get("/announcements/feed", async (req) => {
    guard(req);
    return c.announcements.feed(Number((req.query as { limit?: string }).limit ?? 100));
  });

  app.post("/announcements/poll", async (req) => {
    guard(req, "user");
    return c.announcements.poll();
  });

  app.post("/announcements/simulate", async (req) => {
    guard(req);
    const body = parse(
      z.object({
        filter: filterNode,
        sourceIds: z.array(z.string()).default([]),
        lines: z.array(z.string()).optional(),
      }),
      req.body,
    );
    return c.announcements.simulate(body.filter as never, body.sourceIds, { lines: body.lines });
  });

  /** Parse one IRC line with a source's regex (UI "test line" box). */
  app.post("/announcements/parse-line", async (req) => {
    guard(req);
    const body = parse(z.object({ text: z.string().min(1), regex: z.string().optional() }), req.body);
    const { parseAnnounceLine } = await import("@whydah/core");
    return parseAnnounceLine(body.text, body.regex);
  });

  /** Live connection status for the Announcements page. */
  app.get("/announcements/status", async (req) => {
    guard(req);
    const sources = await c.announcements.listSources();
    return sources.map((s) => ({ id: s.id, name: s.name, kind: s.kind, status: s.status, lastError: s.lastError, lastEventAt: s.lastEventAt }));
  });
}
