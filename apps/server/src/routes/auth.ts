import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { randomBytes } from "node:crypto";
import { badRequest, forbidden, unauthorized, type ModuleState } from "@whydah/core";
import { clearSessionCookie, clientIp, parse, SESSION_COOKIE, setSessionCookie } from "../http.js";
import { exchangeCode, oidcConfig, oidcDiscovery, oidcRedirectUrl, pkcePair, verifyIdToken } from "../oidc.js";

const loginSchema = z.object({ username: z.string().min(1), password: z.string().min(1) });
const setupSchema = z.object({
  username: z.string().min(3),
  password: z.string().min(8),
  /** Optional first-run module selection; omitted modules keep their defaults. */
  modules: z.record(z.string(), z.boolean()).optional(),
});

export async function authRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  app.get("/auth/status", async (req) => {
    const hasUsers = await c.auth.hasUsers();
    const settings = await c.settings.load();
    // Re-issue the CSRF token for an existing cookie/session so a reload (or a
    // browser shell that dropped sessionStorage) can still mutate.
    const sessionToken = req.cookies[SESSION_COOKIE] ?? (req.headers["x-whydah-session"] as string | undefined);
    const csrfToken = req.auth && sessionToken ? await c.auth.sessionCsrf(sessionToken) : null;
    const oidc = oidcConfig();
    return {
      firstRun: !hasUsers || !settings.firstRunComplete,
      authenticated: !!req.auth,
      csrfToken: csrfToken ?? undefined,
      oidcEnabled: !!oidc,
      oidcLabel: oidc ? (process.env.WHYDAH_OIDC_LABEL?.trim() || "Single sign-on") : undefined,
      user: req.auth ? { id: req.auth.userId, username: req.auth.username, role: req.auth.role, accessScope: req.auth.accessScope } : null,
    };
  });

  app.get("/auth/oidc/login", async (req, reply) => {
    const config = oidcConfig();
    if (!config) return reply.status(404).send({ error: { code: "oidc_disabled", message: "OIDC is not configured" } });
    const discovery = await oidcDiscovery(config);
    const state = randomBytes(16).toString("hex");
    const { verifier, challenge } = pkcePair();
    const redirectUrl = oidcRedirectUrl(config, req);
    const secure = (req.headers["x-forwarded-proto"] as string | undefined)?.split(",")[0] === "https";
    reply.setCookie("whydah-oidc-state", state, { path: "/api/v1/auth/oidc", httpOnly: true, sameSite: "lax", maxAge: 600, secure });
    reply.setCookie("whydah-oidc-verifier", verifier, { path: "/api/v1/auth/oidc", httpOnly: true, sameSite: "lax", maxAge: 600, secure });
    const url = new URL(discovery.authorization_endpoint);
    url.searchParams.set("client_id", config.clientId);
    url.searchParams.set("response_type", "code");
    url.searchParams.set("redirect_uri", redirectUrl);
    url.searchParams.set("scope", config.scopes);
    url.searchParams.set("state", state);
    url.searchParams.set("code_challenge", challenge);
    url.searchParams.set("code_challenge_method", "S256");
    return reply.redirect(url.toString());
  });

  app.get("/auth/oidc/callback", async (req, reply) => {
    const config = oidcConfig();
    if (!config) return reply.redirect("/?oidc_error=OIDC+is+not+configured");
    const query = req.query as { code?: string; state?: string; error?: string; error_description?: string };
    const fail = (message: string) => reply.redirect(`/?oidc_error=${encodeURIComponent(message)}`);
    if (query.error) return fail(query.error_description || query.error);
    const expectedState = req.cookies["whydah-oidc-state"];
    const verifier = req.cookies["whydah-oidc-verifier"];
    if (!query.code || !query.state || !expectedState || query.state !== expectedState || !verifier) {
      return fail("Invalid or expired sign-in response");
    }
    try {
      const redirectUrl = oidcRedirectUrl(config, req);
      const { idToken } = await exchangeCode(config, query.code, verifier, redirectUrl);
      const claims = await verifyIdToken(config, idToken);
      const subject = String(claims.sub ?? "");
      if (!subject) return fail("OIDC response had no subject");
      const groups = Array.isArray(claims.groups) ? claims.groups.map(String) : typeof claims.groups === "string" ? [claims.groups] : [];
      const role = config.adminGroup && groups.includes(config.adminGroup) ? "admin" : config.defaultRole;
      const session = await c.auth.loginOidc(
        {
          issuer: config.issuer,
          subject,
          username: typeof claims.preferred_username === "string" ? claims.preferred_username : typeof claims.name === "string" ? claims.name : undefined,
          email: typeof claims.email === "string" ? claims.email : undefined,
          role,
        },
        { ip: clientIp(req), userAgent: req.headers["user-agent"] },
      );
      setSessionCookie(reply, session.token, (await c.settings.load()).auth.sessionIdleMinutes * 60);
      reply.clearCookie("whydah-oidc-state", { path: "/api/v1/auth/oidc" });
      reply.clearCookie("whydah-oidc-verifier", { path: "/api/v1/auth/oidc" });
      return reply.redirect("/");
    } catch (err) {
      c.logger.warn({ err }, "OIDC sign-in failed");
      return fail((err as Error).message);
    }
  });

  /**
   * Module catalog for the first-run wizard. Public only while no admin exists:
   * the operator chooses which first-party modules the instance should run
   * before signing in for the first time.
   */
  app.get("/auth/setup/modules", async () => {
    if (await c.auth.hasUsers()) throw forbidden("Setup has already been completed");
    return {
      modules: c.modules.all().map((module) => {
        // Deployment modules (embedded engines, VPN) are provisioned by the image
        // and its supervisor, so they are shown for context but not toggled here.
        const selectable = module.kind === "feature" && module.available && c.modules.isRequested(module.id);
        return {
          id: module.id,
          name: module.name,
          description: module.description,
          kind: module.kind,
          dependsOn: module.dependsOn,
          available: module.available,
          enabled: module.enabled,
          selectable,
          lockReason:
            module.kind === "core"
              ? "Always on"
              : !module.available
                ? "Not included in this deployment"
                : module.kind === "deployment"
                  ? "Provisioned by this image"
                  : !c.modules.isRequested(module.id)
                    ? "Excluded by WHYDAH_MODULES"
                    : null,
        };
      }),
    };
  });

  app.post("/auth/setup", async (req, reply) => {
    if (await c.auth.hasUsers()) throw forbidden("Setup has already been completed");
    const body = parse(setupSchema, req.body);
    const states = new Map<string, ModuleState>(c.modules.all().map((module) => [module.id, module]));
    const overrides: Record<string, boolean> = {};
    if (body.modules) {
      for (const [id, enabled] of Object.entries(body.modules)) {
        const state = states.get(id);
        if (!state || state.kind === "core") throw badRequest(`Unknown module: ${id}`);
        if (!enabled) {
          // Only record opt-outs for modules this deployment can actually run.
          if (state.available && c.modules.isRequested(id)) overrides[id] = false;
          continue;
        }
        if (!state.available) throw badRequest(`${state.name} is not included in this deployment`);
        if (state.kind === "deployment") throw badRequest(`${state.name} is provisioned by the deployment, not selected during setup`);
        if (!c.modules.isRequested(id)) throw badRequest(`${state.name} is excluded by WHYDAH_MODULES`);
        overrides[id] = true;
      }
      const effective = (id: string) => overrides[id] ?? states.get(id)?.enabled ?? false;
      for (const state of states.values()) {
        if (!effective(state.id)) continue;
        const missing = state.dependsOn.find((dependency) => dependency !== "core" && !effective(dependency));
        if (missing) throw badRequest(`${state.name} requires ${states.get(missing)?.name ?? missing}`);
      }
    }
    const user = await c.auth.createUser({ username: body.username, password: body.password, role: "admin" });
    // Creating the admin also establishes the session; no separate login round
    // trip (which could fail transiently and leave the operator locked out).
    const session = await c.auth.login(body.username, body.password, { ip: clientIp(req), userAgent: req.headers["user-agent"] });
    await c.settings.update({ firstRunComplete: true, ...(body.modules ? { modules: overrides } : {}) });
    setSessionCookie(reply, session.token, (await c.settings.load()).auth.sessionIdleMinutes * 60);
    return { user: { id: user.id, username: user.username, role: user.role }, csrfToken: session.csrfToken, sessionToken: session.token };
  });

  app.post("/auth/login", async (req, reply) => {
    const body = parse(loginSchema, req.body);
    const session = await c.auth.login(body.username, body.password, { ip: clientIp(req), userAgent: req.headers["user-agent"] });
    setSessionCookie(reply, session.token, (await c.settings.load()).auth.sessionIdleMinutes * 60);
    // sessionToken is a fallback for embedded browsers that drop Set-Cookie.
    return { user: session.user, csrfToken: session.csrfToken, sessionToken: session.token };
  });

  // Public setup links: possession of the random token is the credential.
  app.get("/auth/invite/:token", async (req) => {
    const { token } = req.params as { token: string };
    return c.auth.inviteInfo(token);
  });

  app.post("/auth/invite/:token", async (req, reply) => {
    const { token } = req.params as { token: string };
    const body = parse(z.object({ username: z.string().min(3).max(64), password: z.string().min(8) }), req.body);
    const session = await c.auth.acceptInvite(token, body, { ip: clientIp(req), userAgent: req.headers["user-agent"] });
    setSessionCookie(reply, session.token, (await c.settings.load()).auth.sessionIdleMinutes * 60);
    return { user: session.user, csrfToken: session.csrfToken, sessionToken: session.token };
  });

  app.post("/auth/logout", async (req, reply) => {
    const token = req.cookies[SESSION_COOKIE] ?? (req.headers["x-whydah-session"] as string | undefined);
    if (token) await c.auth.logout(token);
    clearSessionCookie(reply);
    return { ok: true };
  });

  app.get("/auth/me", async (req) => {
    if (!req.auth) throw unauthorized();
    return { id: req.auth.userId, username: req.auth.username, role: req.auth.role };
  });

  app.post("/auth/password", async (req) => {
    const ctx = c.auth.requireRole(req.auth, "readonly");
    const body = parse(z.object({ current: z.string(), next: z.string().min(8) }), req.body);
    await c.auth.changePassword(ctx.userId, body.current, body.next);
    return { ok: true };
  });

  app.post("/auth/apikey", async (req) => {
    const ctx = c.auth.requireRole(req.auth, "admin");
    const key = await c.auth.createApiKey(ctx.userId);
    return { key };
  });

  app.delete("/auth/apikey", async (req) => {
    const ctx = c.auth.requireRole(req.auth, "admin");
    await c.auth.revokeApiKey(ctx.userId);
    return { ok: true };
  });

  app.get("/users", async (req) => {
    c.auth.requireRole(req.auth, "admin");
    return c.auth.listUsers();
  });

  app.post("/users", async (req) => {
    c.auth.requireRole(req.auth, "admin");
    const body = parse(z.object({ username: z.string(), password: z.string().min(8), role: z.enum(["admin", "user", "readonly"]).default("user"), accessScope: z.enum(["full", "limited", "requests"]).optional() }), req.body);
    return c.auth.createUser(body);
  });

  app.post("/users/:id/invite", async (req) => {
    const ctx = c.auth.requireRole(req.auth, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ ttlDays: z.number().int().min(1).max(30).optional() }), req.body ?? {});
    const invite = await c.auth.createInvite(id, ctx.userId, body.ttlDays);
    return { token: invite.token, expiresAt: invite.expiresAt, path: `/invite/${invite.token}` };
  });

  app.patch("/users/:id", async (req) => {
    c.auth.requireRole(req.auth, "admin");
    const { id } = req.params as { id: string };
    const body = parse(z.object({ role: z.enum(["admin", "user", "readonly"]).optional(), disabled: z.boolean().optional(), accessScope: z.enum(["full", "limited", "requests"]).optional(), requestAutoApprove: z.boolean().optional(), requestAutoMonitor: z.boolean().optional(), requestAutoSearch: z.boolean().optional() }), req.body);
    return c.auth.updateUser(id, body);
  });

  app.delete("/users/:id", async (req) => {
    const ctx = c.auth.requireRole(req.auth, "admin");
    const { id } = req.params as { id: string };
    await c.auth.deleteUser(ctx.userId, id);
    return { ok: true };
  });

  app.get("/audit", async (req) => {
    c.auth.requireRole(req.auth, "admin");
    const limit = Number((req.query as { limit?: string }).limit ?? 100);
    return c.db.raw.all(`SELECT * FROM audit_log ORDER BY at DESC LIMIT ?`, [limit]);
  });
}
