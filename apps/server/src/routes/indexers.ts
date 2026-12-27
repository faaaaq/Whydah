import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { notFound } from "@whydah/core";
import { guard, parse } from "../http.js";
import { dispatchMethod } from "./dispatch.js";

export async function indexerRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  app.get("/indexers", async (req) => {
    guard(req);
    return c.indexers.list();
  });

  app.post("/indexers", async (req) => {
    guard(req, "admin");
    const body = parse(
      z.object({
        id: z.string().optional(),
        name: z.string().min(1),
        kind: z.enum(["torznab", "newznab", "nyaa", "iptorrents", "custom"]).default("torznab"),
        baseUrl: z.string().optional().default(""),
        apiKey: z.string().optional(),
        categories: z.record(z.string(), z.array(z.number())).nullable().optional(),
        settings: z.record(z.string(), z.unknown()).optional(),
        secrets: z
          .object({
            password: z.string().optional(),
            cookies: z.string().optional(),
            passkey: z.string().optional(),
            rssUrl: z.string().optional(),
          })
          .optional(),
        priority: z.number().min(1).max(50).default(25),
        enabled: z.boolean().default(true),
        enableMovies: z.boolean().default(true),
        enableTv: z.boolean().default(true),
        enableAnime: z.boolean().default(true),
      }),
      req.body,
    );
    const defaults: Record<string, string> = {
      nyaa: "https://nyaa.si",
      iptorrents: "https://iptorrents.com",
    };
    if (!c.modules.kindEnabled("anime")) body.enableAnime = false;
    const saved = await c.indexers.save({ ...body, baseUrl: body.baseUrl || defaults[body.kind] || "" });
    // When a native tracker's credentials are supplied, verify them now so the
    // dialog can report an expired cookie instead of silently saving it.
    if (saved.kind === "iptorrents" && (body.secrets?.cookies || body.secrets?.password)) {
      const check = await c.indexers
        .test(saved.id)
        .catch((err: Error) => ({ ok: false, error: err.message, latencyMs: 0 }));
      if (!check.ok) return { ...saved, error: check.error ?? "IPTorrents verification failed." };
    }
    return saved;
  });

  app.delete("/indexers/:id", async (req) => {
    guard(req, "admin");
    await dispatchMethod(c.indexers, "remove", (req.params as { id: string }).id);
    return { ok: true };
  });

  app.post("/indexers/:id/test", async (req) => {
    guard(req, "user");
    return c.indexers.test((req.params as { id: string }).id);
  });

  app.get("/indexers/:id/search", async (req) => {
    guard(req);
    const id = (req.params as { id: string }).id;
    const q = parse(z.object({ query: z.string().min(1) }), req.query);
    // adapterFor decrypts stored credentials (cookies, API keys); get() would
    // return a config without them and native trackers would look unconfigured.
    return (await c.indexers.adapterFor(id)).search({ query: q.query, limit: 50 });
  });

  // ── Tracker catalog (data-driven; users supply their own credentials) ──
  app.get("/trackers", async (req) => {
    guard(req);
    const q = parse(z.object({ search: z.string().optional(), type: z.string().optional() }), req.query);
    const where: string[] = [];
    const params: unknown[] = [];
    if (q.search) {
      where.push("(LOWER(name) LIKE ? OR LOWER(description) LIKE ?)");
      params.push(`%${q.search.toLowerCase()}%`, `%${q.search.toLowerCase()}%`);
    }
    if (q.type) {
      where.push("type = ?");
      params.push(q.type);
    }
    const rows = await c.db.raw.all<Record<string, unknown>>(
      `SELECT * FROM tracker_catalog ${where.length ? `WHERE ${where.join(" AND ")}` : ""} ORDER BY name`,
      params,
    );
    return rows.map((r) => ({
      id: r.id,
      slug: r.slug,
      name: r.name,
      type: r.type,
      website: r.website,
      description: r.description,
      categories: r.categories ? JSON.parse(String(r.categories)) : [],
      authKind: r.auth_kind,
      invitation: r.invitation,
      definition: r.definition ? JSON.parse(String(r.definition)) : null,
    }));
  });

  app.get("/trackers/:slug", async (req) => {
    guard(req);
    const slug = (req.params as { slug: string }).slug;
    const row = await c.db.raw.get<Record<string, unknown>>(`SELECT * FROM tracker_catalog WHERE slug = ? OR id = ?`, [slug, slug]);
    if (!row) throw notFound("Tracker");
    return row;
  });

  app.post("/trackers/:slug/add", async (req) => {
    guard(req, "admin");
    const slug = (req.params as { slug: string }).slug;
    const row = await c.db.raw.get<Record<string, unknown>>(`SELECT * FROM tracker_catalog WHERE slug = ?`, [slug]);
    if (!row) throw notFound("Tracker");
    const definition = row.definition ? (JSON.parse(String(row.definition)) as { baseUrl?: string; apiPath?: string; kind?: string }) : {};
    const body = parse(
      z.object({
        apiKey: z.string().optional(),
        username: z.string().optional(),
        password: z.string().optional(),
        cookies: z.string().optional(),
        rssUrl: z.string().optional(),
        baseUrl: z.string().optional(),
        name: z.string().optional(),
      }),
      req.body,
    );
    const baseUrl = body.baseUrl ?? definition.baseUrl;
    const kind = (definition.kind ?? "torznab") as "torznab" | "newznab" | "nyaa" | "iptorrents";
    if (!baseUrl && kind !== "nyaa" && kind !== "iptorrents") {
      return { error: "This tracker has no API endpoint; configure it manually." };
    }
    if (kind === "torznab" || kind === "newznab") {
      if (!body.apiKey) return { error: "This tracker needs an API key." };
    }
    const pastedCookies = body.cookies || (kind === "iptorrents" ? body.apiKey : undefined);
    if (kind === "iptorrents" && !(body.username && body.password) && !pastedCookies) {
      return { error: "IPTorrents password login is blocked by Cloudflare Turnstile. Paste a browser session cookie (or a personal RSS URL)." };
    }
    // Native trackers are singletons: re-adding IPTorrents with a fresh cookie
    // should repair the existing entry, not create a duplicate that double-searches.
    const nativeKind = kind === "iptorrents" || kind === "nyaa" ? kind : null;
    const existing = nativeKind
      ? await c.db.raw.get<Record<string, unknown>>(`SELECT * FROM indexers WHERE kind = ? ORDER BY priority LIMIT 1`, [nativeKind])
      : undefined;
    const indexer = await c.indexers.save({
      id: existing ? String(existing.id) : undefined,
      name: body.name ?? String(existing?.name ?? row.name),
      kind,
      baseUrl: baseUrl || (kind === "nyaa" ? "https://nyaa.si" : "https://iptorrents.com"),
      apiKey: kind === "iptorrents" ? undefined : body.apiKey,
      settings: body.username ? { username: body.username } : null,
      secrets:
        body.password || body.rssUrl || pastedCookies
          ? { password: body.password, rssUrl: body.rssUrl, cookies: pastedCookies }
          : undefined,
      priority: existing ? Number(existing.priority) : 25,
      enabled: existing ? existing.enabled === 1 || existing.enabled === true : true,
      enableMovies: existing ? existing.enable_movies === 1 || existing.enable_movies === true : true,
      enableTv: existing ? existing.enable_tv === 1 || existing.enable_tv === true : true,
      enableAnime: existing ? existing.enable_anime === 1 || existing.enable_anime === true : true,
    });
    // Native trackers with an IRC preset also get their announce source, so
    // "add tracker" is the only setup step.
    const ircSource = kind === "iptorrents" ? await c.announcements.ensureTrackerSource("iptorrents").catch(() => null) : null;
    // Verify a pasted session immediately: a dead cookie saved silently would
    // resurface later as mysterious search failures.
    if (kind === "iptorrents" || kind === "nyaa") {
      const check = await c.indexers.test(indexer.id).catch((err: Error) => ({ ok: false, error: err.message }));
      if (!check.ok) {
        // Roll back only a new entry; never delete a tracker the user already had.
        if (!existing) await dispatchMethod(c.indexers, "remove", indexer.id)?.catch(() => undefined);
        return { error: check.error ?? "Tracker verification failed." };
      }
    }
    return { ...indexer, ircSource };
  });
}
