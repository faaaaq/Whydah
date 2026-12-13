import { afterAll, beforeEach, describe, expect, it } from "vitest";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { FastifyInstance } from "fastify";
import { buildApp } from "./app.js";
import { createContainer, type Container } from "./container.js";

let container: Container;
let app: FastifyInstance;

const savedEnv = {
  WHYDAH_MODULES: process.env.WHYDAH_MODULES,
  WHYDAH_EMBEDDED_ENGINES: process.env.WHYDAH_EMBEDDED_ENGINES,
  WHYDAH_VPN_EMBEDDED: process.env.WHYDAH_VPN_EMBEDDED,
};

beforeEach(async () => {
  delete process.env.WHYDAH_MODULES;
  delete process.env.WHYDAH_EMBEDDED_ENGINES;
  delete process.env.WHYDAH_VPN_EMBEDDED;
  const dir = mkdtempSync(join(tmpdir(), "whydah-setup-test-"));
  container = await createContainer({
    host: "127.0.0.1",
    port: 0,
    dataDir: dir,
    configDir: dir,
    db: { driver: "sqlite", url: join(dir, "test.db") },
    logLevel: "silent",
    vpnIsolated: false,
    ffprobePath: "ffprobe",
    ffmpegPath: "ffmpeg",
    mkvpropeditPath: "mkvpropedit",
    mkvmergePath: "mkvmerge",
    mkvextractPath: "mkvextract",
    staticDir: undefined,
  });
  app = await buildApp(container, { logger: false, serveStatic: false });
});

afterAll(() => {
  for (const [key, value] of Object.entries(savedEnv)) {
    if (value === undefined) delete process.env[key];
    else process.env[key] = value;
  }
});

async function createAdmin(payload: Record<string, unknown>) {
  const res = await app.inject({ method: "POST", url: "/api/v1/auth/setup", payload: { username: "admin", password: "adminadmin", ...payload } });
  return { res, body: res.statusCode === 200 ? res.json() : res.json() };
}

function cookieOf(res: Awaited<ReturnType<typeof createAdmin>>["res"]): string {
  const raw = res.headers["set-cookie"];
  const header = Array.isArray(raw) ? raw[0]! : String(raw);
  return header.split(";")[0]!;
}

describe("first-run module selection", () => {
  it("exposes selectable modules before setup", async () => {
    const res = await app.inject({ method: "GET", url: "/api/v1/auth/setup/modules" });
    expect(res.statusCode).toBe(200);
    const modules = res.json().modules as { id: string; kind: string; selectable: boolean; enabled: boolean }[];
    expect(modules.find((module) => module.id === "core")).toMatchObject({ kind: "core", selectable: false, enabled: true });
    expect(modules.find((module) => module.id === "anime")).toMatchObject({ selectable: true, enabled: true });
    // Embedded engines are not part of the test image.
    expect(modules.find((module) => module.id === "embedded-engines")).toMatchObject({ selectable: false, enabled: false });
    expect(modules.find((module) => module.id === "vpn")).toMatchObject({ selectable: false, enabled: false });
  });

  it("persists the chosen modules with the admin account", async () => {
    const { res, body } = await createAdmin({ modules: { anime: false, playback: false } });
    expect(res.statusCode).toBe(200);
    const cookie = cookieOf(res);
    const settings = await app.inject({
      method: "GET",
      url: "/api/v1/settings",
      headers: { cookie, "x-whydah-csrf": body.csrfToken },
    });
    expect(settings.statusCode).toBe(200);
    expect(settings.json().modules).toMatchObject({ anime: false, playback: false });

    const status = await app.inject({ method: "GET", url: "/api/v1/auth/status" });
    expect(status.json()).toMatchObject({ firstRun: false });
    const again = await app.inject({ method: "GET", url: "/api/v1/auth/setup/modules" });
    expect(again.statusCode).toBe(403);
  });

  it("rejects unavailable or unknown modules", async () => {
    const unavailable = await createAdmin({ modules: { "embedded-engines": true } });
    expect(unavailable.res.statusCode).toBe(400);
    expect(unavailable.body.error.message).toMatch(/not included/);

    const unknown = await createAdmin({ modules: { nonexistent: true } });
    expect(unknown.res.statusCode).toBe(400);
    expect(unknown.body.error.message).toMatch(/Unknown module/);
  });

  it("keeps deployment-provisioned modules locked", async () => {
    // Simulate a full image where embedded engines exist.
    process.env.WHYDAH_EMBEDDED_ENGINES = "1";
    const dir = mkdtempSync(join(tmpdir(), "whydah-setup-test-"));
    container = await createContainer({
      host: "127.0.0.1",
      port: 0,
      dataDir: dir,
      configDir: dir,
      db: { driver: "sqlite", url: join(dir, "test.db") },
      logLevel: "silent",
      vpnIsolated: false,
      ffprobePath: "ffprobe",
    ffmpegPath: "ffmpeg",
      mkvpropeditPath: "mkvpropedit",
      mkvmergePath: "mkvmerge",
      mkvextractPath: "mkvextract",
      staticDir: undefined,
    });
    app = await buildApp(container, { logger: false, serveStatic: false });

    const catalog = await app.inject({ method: "GET", url: "/api/v1/auth/setup/modules" });
    const embedded = catalog.json().modules.find((module: { id: string }) => module.id === "embedded-engines");
    expect(embedded).toMatchObject({ selectable: false, enabled: true, lockReason: "Provisioned by this image" });

    const { res, body } = await createAdmin({ modules: { "embedded-engines": true } });
    expect(res.statusCode).toBe(400);
    expect(body.error.message).toMatch(/provisioned by the deployment/);
  });
});
