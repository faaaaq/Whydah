import type { FastifyInstance, FastifyReply, FastifyRequest } from "fastify";
import { z } from "zod";
import { WhydahError, type AuthContext } from "@whydah/core";
import type { Container } from "./container.js";

export const SESSION_COOKIE = "whydah_session";
export const CSRF_HEADER = "x-whydah-csrf";

declare module "fastify" {
  interface FastifyRequest {
    auth: AuthContext | null;
    container: Container;
  }
}

/**
 * Request-aware auth helper used by every route. Auth is enforced by the
 * onRequest hook (which populates req.auth); this returns the caller's context
 * and enforces the minimum role.
 */
export function guard(req: FastifyRequest, min: "readonly" | "user" | "admin" = "readonly"): AuthContext {
  const container = (req.server as unknown as { container: Container }).container;
  return container.auth.requireRole(req.auth, min);
}

/** Maps thrown errors to a consistent JSON envelope. */
export function registerErrorHandler(app: FastifyInstance): void {
  app.setErrorHandler((err, req, reply) => {
    if (err instanceof z.ZodError) {
      return reply.status(400).send({
        error: { code: "validation_error", message: "Invalid request", details: err.issues.map((i) => ({ path: i.path.join("."), message: i.message })) },
      });
    }
    if (err instanceof WhydahError) {
      return reply.status(err.status).send({ error: { code: err.code, message: err.message, details: err.details } });
    }
    const status = (err as { statusCode?: number } | null)?.statusCode ?? 500;
    if (status >= 500) req.log.error({ err }, "unhandled request error");
    return reply.status(status).send({
      error: { code: status >= 500 ? "internal_error" : "request_error", message: status >= 500 ? "Internal server error" : (err as Error)?.message },
    });
  });
}

export function parse<T extends z.ZodTypeAny>(schema: T, value: unknown): z.infer<T> {
  return schema.parse(value);
}

export function clientIp(req: FastifyRequest): string | undefined {
  return req.ip;
}

export function setSessionCookie(reply: FastifyReply, token: string, maxAgeSeconds: number): void {
  reply.setCookie(SESSION_COOKIE, token, {
    path: "/",
    httpOnly: true,
    sameSite: "lax",
    // Explicit domain so embedded browser shells store the cookie reliably.
    domain: process.env.WHYDAH_COOKIE_DOMAIN || undefined,
    secure: process.env.WHYDAH_SECURE_COOKIES === "1",
    maxAge: maxAgeSeconds,
  });
}

export function clearSessionCookie(reply: FastifyReply): void {
  reply.clearCookie(SESSION_COOKIE, { path: "/" });
}
