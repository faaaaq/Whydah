import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { ACTION_CATALOG, TRIGGER_CATALOG } from "@whydah/core";
import { guard, parse } from "../http.js";
import { dispatchMethod } from "./dispatch.js";

const nodeSchema: z.ZodTypeAny = z.lazy(() =>
  z.union([
    z.object({
      type: z.literal("condition"),
      field: z.string(),
      operator: z.enum(["is", "isNot", "contains", "notContains", "matches", "greaterThan", "lessThan", "in", "notIn"]),
      value: z.union([z.string(), z.number(), z.boolean(), z.array(z.union([z.string(), z.number()]))]),
    }),
    z.object({ type: z.literal("group"), logic: z.enum(["and", "or"]), children: z.array(nodeSchema), negate: z.boolean().optional() }),
  ]),
);

export async function automationRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  app.get("/automation/catalog", async (req) => {
    guard(req);
    return { triggers: TRIGGER_CATALOG, actions: ACTION_CATALOG };
  });

  app.get("/automation/rules", async (req) => {
    guard(req);
    return c.automation.list();
  });

  app.post("/automation/rules", async (req) => {
    guard(req, "user");
    const body = parse(
      z.object({
        id: z.string().optional(),
        name: z.string().min(1),
        triggerType: z.string(),
        conditions: nodeSchema.nullable().optional(),
        actions: z.array(z.object({ type: z.string(), params: z.record(z.string(), z.unknown()).default({}) })).default([]),
        enabled: z.boolean().default(true),
        dryRun: z.boolean().default(false),
      }),
      req.body,
    );
    return c.automation.save(body as never);
  });

  app.delete("/automation/rules/:id", async (req) => {
    guard(req, "user");
    await c.automation.delete((req.params as { id: string }).id);
    return { ok: true };
  });

  // Dry-run a rule against a synthetic context (simulation in the builder).
  app.post("/automation/rules/:id/test", async (req) => {
    guard(req, "user");
    const rules = await c.automation.list();
    const rule = rules.find((r) => r.id === (req.params as { id: string }).id);
    if (!rule) return { error: "Rule not found" };
    const body = parse(z.object({ context: z.record(z.string(), z.unknown()).default({}) }), req.body ?? {});
    const { conditionsMatch } = await import("@whydah/core");
    const context = { ...body.context, eventType: rule.triggerType };
    if (rule.conditions && !conditionsMatch(rule.conditions, context)) return { matched: false, executed: [], skipped: [] };
    const execution = (await dispatchMethod<{ executed: string[]; skipped: string[] }>(c.automation, "runRule", { ...rule, dryRun: true }, context)) ?? { executed: [], skipped: [] };
    return { matched: true, ...execution };
  });

  // ── Notifications ──────────────────────────────────────────────────────
  app.get("/notifications", async (req) => {
    guard(req);
    return c.notifications.list();
  });

  app.post("/notifications", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({
      id: z.string().optional(),
      kind: z.enum(["discord", "telegram", "pushover", "webhook", "email"]),
      name: z.string().min(1),
      settings: z.record(z.string(), z.unknown()),
      enabled: z.boolean().optional(),
    }), req.body);
    return c.notifications.save(body);
  });

  app.delete("/notifications/:id", async (req) => {
    guard(req, "admin");
    await c.notifications.delete((req.params as { id: string }).id);
    return { ok: true };
  });

  app.post("/notifications/:id/test", async (req) => {
    guard(req, "admin");
    return c.notifications.test((req.params as { id: string }).id);
  });

  app.get("/notifications/rules", async (req) => {
    guard(req);
    return c.notifications.rules();
  });

  app.post("/notifications/rules", async (req) => {
    guard(req, "admin");
    const body = parse(z.object({ id: z.string().optional(), name: z.string(), triggerType: z.string(), providerIds: z.array(z.string()), enabled: z.boolean().optional() }), req.body);
    return c.notifications.saveRule(body);
  });

  app.delete("/notifications/rules/:id", async (req) => {
    guard(req, "admin");
    await c.notifications.deleteRule((req.params as { id: string }).id);
    return { ok: true };
  });

  // ── Personal notifications (request lifecycle) ────────────────────────
  app.get("/me/notifications", async (req) => {
    const auth = guard(req, "user");
    return c.notifications.listForUser(auth.userId);
  });

  app.post("/me/notifications", async (req) => {
    const auth = guard(req, "user");
    const body = parse(z.object({
      kind: z.enum(["discord"]).default("discord"),
      name: z.string().min(1).optional(),
      settings: z.object({
        webhookUrl: z.string().min(1),
        discordUserId: z.string().optional(),
      }),
      enabled: z.boolean().optional(),
    }), req.body);
    return c.notifications.saveForUser(auth.userId, body);
  });

  app.delete("/me/notifications/:id", async (req) => {
    const auth = guard(req, "user");
    await c.notifications.deleteForUser(auth.userId, (req.params as { id: string }).id);
    return { ok: true };
  });

  app.post("/me/notifications/:id/test", async (req) => {
    const auth = guard(req, "user");
    return c.notifications.testForUser(auth.userId, (req.params as { id: string }).id);
  });

  // ── Storage ────────────────────────────────────────────────────────────
  app.get("/storage", async (req) => {
    guard(req);
    return c.storage.overview();
  });

  app.get("/storage/permissions", async (req) => {
    guard(req);
    return c.storage.permissions();
  });

  app.get("/storage/forecast", async (req) => {
    guard(req);
    return c.storage.forecast();
  });

  app.get("/storage/duplicates", async (req) => {
    guard(req);
    return c.storage.duplicates();
  });

  app.get("/storage/cleanup-preview", async (req) => {
    guard(req, "admin");
    return c.storage.cleanupPreview();
  });
}
 
