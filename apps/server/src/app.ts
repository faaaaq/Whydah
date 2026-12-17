import Fastify, { type FastifyInstance } from "fastify";
import cookie from "@fastify/cookie";
import { existsSync } from "node:fs";
import { join } from "node:path";
import { unauthorized } from "@whydah/core";
import type { Container } from "./container.js";
import { CSRF_HEADER, registerErrorHandler, SESSION_COOKIE } from "./http.js";
import { authRoutes } from "./routes/auth.js";
import { catalogRoutes } from "./routes/catalog.js";
import { configRoutes } from "./routes/config.js";
import { systemRoutes } from "./routes/system.js";
import { moduleRoutes } from "./routes/modules.js";
import { requestRoutes } from "./routes/requests.js";
import { indexerRoutes } from "./routes/indexers.js";
import { downloadRoutes } from "./routes/downloads.js";
import { vpnRoutes } from "./routes/vpn.js";
import { importRoutes } from "./routes/import.js";
import { librarySyncRoutes } from "./routes/library-sync.js";
import { proxyRoutes } from "./routes/proxy.js";
import { announceRoutes } from "./routes/announce.js";
import { automationRoutes } from "./routes/automation.js";
import { filesRoutes } from "./routes/files.js";
import { mediaFileRoutes } from "./routes/media-files.js";
import { playbackRoutes } from "./routes/playback.js";
import { subtitleRoutes } from "./routes/subtitles.js";
import { musicRoutes } from "./routes/music.js";
import { subsonicRoutes } from "./routes/subsonic.js";
import { isMusicMediaPath, readMusicStreamToken } from "./stream-token.js";

const SAFE_METHODS = new Set(["GET", "HEAD", "OPTIONS"]);
/** Endpoints reachable without a session (bootstrap + auth itself). */
const PUBLIC = new Set(["/api/v1/auth/status", "/api/v1/auth/setup", "/api/v1/auth/setup/modules", "/api/v1/auth/login", "/api/v1/auth/oidc/login", "/api/v1/auth/oidc/callback", "/api/v1/health", "/api/v1/system/version"]);

function limitedAccess(path: string, method: string, scope: "limited" | "requests"): boolean {
  if (path.startsWith("/api/v1/auth/")) return true;
  if (path === "/api/v1/health" || path === "/api/v1/system/version") return true;
  if (path === "/api/v1/system/health" || path === "/api/v1/system/activity-feed" || path === "/api/v1/vpn/status") return true;
  if (path === "/api/v1/modules") return true;
  if (path.startsWith("/api/v1/me/")) return true;
  if (path === "/api/v1/requests" || path.startsWith("/api/v1/requests?")) return true;
  if (scope === "requests") {
    return method === "GET" && (path.startsWith("/api/v1/discover/") || path.startsWith("/api/v1/people/"));
  }
  if (method !== "GET") return false;
  const musicRead =
    path.startsWith("/api/v1/music/artists") ||
    path.startsWith("/api/v1/music/albums") ||
    path.startsWith("/api/v1/music/tracks") ||
    path.startsWith("/api/v1/music/files") ||
    path.startsWith("/api/v1/music/playlists") ||
    path === "/api/v1/music/preferences" ||
    path === "/api/v1/music/roots" ||
    path === "/api/v1/music/wanted";
  if (musicRead) return true;
  return (
    path === "/api/v1/library" ||
    path.startsWith("/api/v1/library?") ||
    /^\/api\/v1\/library\/[^/]+(\/(credits|recommendations|franchise|episodes|artwork|artwork\/(poster|fanart)))?$/.test(path) ||
    path === "/api/v1/calendar" ||
    path.startsWith("/api/v1/calendar?") ||
    path === "/api/v1/collections" ||
    /^\/api\/v1\/collections\/[^/]+$/.test(path) ||
    path.startsWith("/api/v1/discover/") ||
    path.startsWith("/api/v1/people/")
  );
}

export async function buildApp(container: Container, opts: { logger?: boolean; serveStatic?: boolean } = {}): Promise<FastifyInstance> {
  const app = Fastify({
    logger: opts.logger === false ? false : { level: container.config.logLevel },
    bodyLimit: 64 * 1024 * 1024,
    trustProxy: true,
  });
  app.decorate("container", container);
  app.decorateRequest("auth", null);
  app.decorateRequest("container", null as never);

  await app.register(cookie);
  app.addHook("onSend", async (_req, reply, payload) => {
    reply.header("x-content-type-options", "nosniff");
    reply.header("x-frame-options", "DENY");
    reply.header("referrer-policy", "strict-origin-when-cross-origin");
    reply.header("permissions-policy", "camera=(), microphone=(), geolocation=()");
    reply.header("cross-origin-opener-policy", "same-origin");
    reply.header(
      "content-security-policy",
      "default-src 'self'; base-uri 'self'; object-src 'none'; frame-ancestors 'none'; img-src 'self' data: blob: https:; style-src 'self' 'unsafe-inline'; script-src 'self'; font-src 'self' data:; connect-src 'self'; form-action 'self'",
    );
    return payload;
  });
  const compress = (await import("@fastify/compress")).default;
  await app.register(compress, { global: true, threshold: 1024 });
  registerErrorHandler(app);
  // Raw streaming bodies for browser uploads (see routes/files.ts).
  app.addContentTypeParser("application/octet-stream", (_req, payload, done) => done(null, payload));
  // Subsonic clients sometimes POST form-encoded parameters.
  app.addContentTypeParser("application/x-www-form-urlencoded", { parseAs: "string" }, (_req, body, done) => {
    try {
      const search = new URLSearchParams(String(body));
      const parsed: Record<string, string | string[]> = {};
      for (const [key, value] of search) {
        const existing = parsed[key];
        if (existing === undefined) parsed[key] = value;
        else if (Array.isArray(existing)) existing.push(value);
        else parsed[key] = [existing, value];
      }
      done(null, parsed);
    } catch (err) {
      done(err as Error, undefined);
    }
  });

  // Simple auth rate limiting (per IP, in-memory sliding window). Registered
  // before the auth hook so it can short-circuit with 429.
  const attempts = new Map<string, { count: number; resetAt: number }>();
  app.addHook("onRequest", async (req, reply) => {
    if (!/\/api\/v1\/auth\/(login|setup)$/.test(req.url.split("?")[0]!)) return;
    const key = req.ip;
    const now = Date.now();
    const entry = attempts.get(key);
    if (!entry || entry.resetAt < now) {
      attempts.set(key, { count: 1, resetAt: now + 60_000 });
      return;
    }
    entry.count++;
    if (entry.count > 20) {
      return reply.status(429).send({ error: { code: "rate_limited", message: "Too many login attempts; try again shortly" } });
    }
  });

  app.addHook("onRequest", async (req, reply) => {
    const path = req.url.split("?")[0]!;
    if (!path.startsWith("/api/")) return;
    // Resolve the caller on every API request so /auth/status can report it;
    // public endpoints simply do not require the result.
    let sessionToken = req.cookies[SESSION_COOKIE] ?? (req.headers["x-whydah-session"] as string | undefined);
    if (!sessionToken && req.method === "GET" && isMusicMediaPath(path)) {
      const queryToken = new URL(req.url, "http://localhost").searchParams.get("stream_token");
      sessionToken = readMusicStreamToken(container.secrets, queryToken)?.session;
    }
    // `apikey` as a query parameter is the Torznab convention (Prowlarr/Jackett
    // clients append it), so accept it for the proxy endpoint.
    const queryKey = path.startsWith("/api/v1/proxy/")
      ? new URL(req.url, "http://localhost").searchParams.get("apikey") ?? undefined
      : undefined;
    const apiKey =
      queryKey ??
      (req.headers["x-api-key"] as string | undefined) ??
      (req.headers.authorization?.startsWith("ApiKey ") ? req.headers.authorization.slice(7) : undefined);
    if (apiKey) {
      req.auth = await container.auth.validateApiKey(apiKey);
    } else if (sessionToken) {
      req.auth = await container.auth.validateSession(sessionToken);
    }
    if (PUBLIC.has(path) || path.startsWith("/api/v1/auth/invite/")) return;

    if (!req.auth) {
      return reply.status(401).send({ error: { code: "unauthorized", message: sessionToken ? "Session expired" : "Authentication required" } });
    }
    // CSRF: cookie/header-authenticated mutations must echo the session CSRF token.
    if (!SAFE_METHODS.has(req.method) && req.auth.via === "session" && sessionToken) {
      const expected = await container.auth.sessionCsrf(sessionToken);
      const provided = req.headers[CSRF_HEADER] as string | undefined;
      if (!expected || !provided || provided !== expected) {
        return reply.status(403).send({ error: { code: "csrf_failed", message: "Missing or invalid CSRF token" } });
      }
    }
    if (req.auth.role !== "admin") {
      // Normal users are read-only. The only writes they may make are their
      // own requests (submit / cancel); the routes enforce ownership.
      const requestMutation = path === "/api/v1/requests" || path.startsWith("/api/v1/requests/");
      const authMutation = path.startsWith("/api/v1/auth/");
      const accountMutation = path.startsWith("/api/v1/me/");
      if (!SAFE_METHODS.has(req.method) && !requestMutation && !authMutation && !accountMutation) {
        return reply.status(403).send({ error: { code: "forbidden", message: "Your account is read-only" } });
      }
      if (!requestMutation && !accountMutation && req.auth.accessScope !== "full" && !limitedAccess(path, req.method, req.auth.accessScope)) {
        return reply.status(403).send({ error: { code: "forbidden", message: "This area is not available for your account" } });
      }
    }
  });

  await app.register(
    async (api) => {
      api.get("/health", async () => ({ ok: true, uptimeMs: Date.now() - container.startedAt }));
      await api.register(authRoutes);
      await api.register(catalogRoutes);
      await api.register(configRoutes);
      await api.register(systemRoutes);
      await api.register(moduleRoutes);
      await api.register(requestRoutes);
      await api.register(indexerRoutes);
      await api.register(downloadRoutes);
      await api.register(vpnRoutes);
      await api.register(importRoutes);
      await api.register(librarySyncRoutes);
      await api.register(proxyRoutes);
      await api.register(announceRoutes);
      await api.register(automationRoutes);
      await api.register(filesRoutes);
      await api.register(mediaFileRoutes);
      await api.register(playbackRoutes);
      await api.register(subtitleRoutes);
      await api.register(musicRoutes);
    },
    { prefix: "/api/v1" },
  );

  // Subsonic-compatible endpoint uses /rest/* on the same host/port (not /api/v1).
  await app.register(subsonicRoutes);

  if (opts.serveStatic !== false) {
    const staticDir = container.config.staticDir ?? findStaticDir();
    if (staticDir && existsSync(join(staticDir, "index.html"))) {
      const fastifyStatic = (await import("@fastify/static")).default;
      await app.register(fastifyStatic, {
        root: staticDir,
        wildcard: false,
        cacheControl: false,
        setHeaders: (res, filePath) => {
          const path = filePath.replace(/\\/g, "/");
          if (path.endsWith("/index.html")) res.setHeader("cache-control", "no-cache");
          else if (path.includes("/assets/")) res.setHeader("cache-control", "public, max-age=31536000, immutable");
          else res.setHeader("cache-control", "public, max-age=86400");
        },
      });
      app.setNotFoundHandler((req, reply) => {
        if (req.url.startsWith("/api/")) {
          return reply.status(404).send({ error: { code: "not_found", message: `No route for ${req.url}` } });
        }
        // SPA fallback
        return reply.sendFile("index.html");
      });
    }
  }

  void unauthorized;
  return app;
}

function findStaticDir(): string | undefined {
  const candidates = [join(process.cwd(), "apps/web/dist"), join(process.cwd(), "public"), "/app/public"];
  return candidates.find((p) => existsSync(p));
}
