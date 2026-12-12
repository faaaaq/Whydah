import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { FastifyInstance } from "fastify";
import { buildApp } from "./app.js";
import { createContainer, type Container } from "./container.js";
import { registerJobs } from "./jobs/index.js";

let container: Container;
let app: FastifyInstance;
let session: { cookie: string; csrf: string };
let previousModules: string | undefined;

async function build() {
  const dir = mkdtempSync(join(tmpdir(), "whydah-reqmodule-"));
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
  container.jobs.registerAll(registerJobs(container) as never[]);
  app = await buildApp(container, { logger: false, serveStatic: false });
  const res = await app.inject({ method: "POST", url: "/api/v1/auth/setup", payload: { username: "admin", password: "adminadmin" } });
  const body = res.json();
  const setCookie = res.headers["set-cookie"];
  const cookie = (Array.isArray(setCookie) ? setCookie[0]! : String(setCookie)).split(";")[0]!;
  session = { cookie, csrf: body.csrfToken };
}

function call(method: "GET" | "POST", url: string, payload?: unknown) {
  return app.inject({
    method,
    url: `/api/v1${url}`,
    headers: { cookie: session.cookie, "x-whydah-csrf": session.csrf },
    payload: payload as never,
  });
}

beforeEach(async () => {
  previousModules = process.env.WHYDAH_MODULES;
  // Only core enabled: requests, anime, playback, engines and VPN are all off.
  process.env.WHYDAH_MODULES = "core";
  await build();
});

afterEach(() => {
  if (previousModules === undefined) delete process.env.WHYDAH_MODULES;
  else process.env.WHYDAH_MODULES = previousModules;
});

describe("requests module gating", () => {
  it("reports the requests module as disabled", async () => {
    const modules = (await call("GET", "/modules")).json();
    const requests = modules.modules.find((module: { id: string }) => module.id === "requests");
    expect(requests.enabled).toBe(false);
  });

  it("does not serve request endpoints when disabled", async () => {
    const list = await call("GET", "/requests");
    expect(list.statusCode).toBe(404);
    expect(list.json().error.code).toBe("not_found");

    const create = await call("POST", "/requests", { kind: "movie", title: "Any Movie", year: 2024 });
    expect(create.statusCode).toBe(404);
  });

  it("still serves non-request routes", async () => {
    const library = await call("GET", "/library");
    expect(library.statusCode).toBe(200);
  });
});
