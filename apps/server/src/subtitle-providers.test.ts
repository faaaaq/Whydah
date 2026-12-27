import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { mkdtempSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import type { FastifyInstance } from "fastify";
import { buildApp } from "./app.js";
import { createContainer, type Container } from "./container.js";

/** Placeholder credential for tests; never a real API key. */
const placeholder = (value: string): string => value;

let container: Container;
let app: FastifyInstance;
let session: { cookie: string; csrf: string };
let previousModules: string | undefined;
let previousApiKey: string | undefined;

function call(method: "GET" | "PATCH", url: string, payload?: unknown) {
  return app.inject({
    method,
    url: `/api/v1${url}`,
    headers: { cookie: session.cookie, "x-whydah-csrf": session.csrf },
    payload: payload as never,
  });
}

beforeEach(async () => {
  previousModules = process.env.WHYDAH_MODULES;
  previousApiKey = process.env.WHYDAH_OPENSUBTITLES_KEY;
  process.env.WHYDAH_MODULES = "core,subtitles";
  delete process.env.WHYDAH_OPENSUBTITLES_KEY;

  const dir = mkdtempSync(join(tmpdir(), "whydah-subtitle-settings-"));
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
  const res = await app.inject({ method: "POST", url: "/api/v1/auth/setup", payload: { username: "admin", password: "adminadmin" } });
  const body = res.json();
  const setCookie = res.headers["set-cookie"];
  const cookie = (Array.isArray(setCookie) ? setCookie[0]! : String(setCookie)).split(";")[0]!;
  session = { cookie, csrf: body.csrfToken };
});

afterEach(async () => {
  await app.close();
  await container.db.close();
  if (previousModules === undefined) delete process.env.WHYDAH_MODULES;
  else process.env.WHYDAH_MODULES = previousModules;
  if (previousApiKey === undefined) delete process.env.WHYDAH_OPENSUBTITLES_KEY;
  else process.env.WHYDAH_OPENSUBTITLES_KEY = previousApiKey;
});

describe("subtitle provider settings", () => {
  it("lists an unconfigured provider without environment credentials", async () => {
    const res = await call("GET", "/subtitles/providers");
    expect(res.statusCode).toBe(200);
    expect(res.json()).toEqual({
      providers: [{ id: "opensubtitles", kind: "opensubtitles", name: "OpenSubtitles", enabled: true, hasApiKey: false, hasAccount: false, quota: null }],
    });
    expect(container.subtitles.listProviders()).toEqual([]);
  });

  it("encrypts credentials and applies changes without restarting", async () => {
    const saved = await call("PATCH", "/subtitles/providers/opensubtitles", { apiKey: placeholder("  first-secret  "), enabled: true });
    expect(saved.statusCode).toBe(200);
    expect(saved.json().provider).toMatchObject({ enabled: true, hasApiKey: true });
    expect(JSON.stringify(saved.json())).not.toContain("first-secret");
    expect(container.subtitles.listProviders().map((provider) => provider.id)).toEqual(["opensubtitles"]);

    const firstRow = await container.db.raw.get<{ api_key_enc: string | null }>(`SELECT api_key_enc FROM subtitle_providers WHERE id = 'opensubtitles'`);
    expect(firstRow?.api_key_enc).toMatch(/^v1:/);
    expect(firstRow?.api_key_enc).not.toContain("first-secret");
    expect(container.secrets.decrypt(firstRow?.api_key_enc)).toBe("first-secret");

    const blank = await call("PATCH", "/subtitles/providers/opensubtitles", { apiKey: "   " });
    expect(blank.statusCode).toBe(200);
    const blankRow = await container.db.raw.get<{ api_key_enc: string }>(`SELECT api_key_enc FROM subtitle_providers WHERE id = 'opensubtitles'`);
    expect(blankRow?.api_key_enc).toBe(firstRow?.api_key_enc);

    const replaced = await call("PATCH", "/subtitles/providers/opensubtitles", { apiKey: placeholder("second-secret") });
    expect(JSON.stringify(replaced.json())).not.toContain("second-secret");
    const secondRow = await container.db.raw.get<{ api_key_enc: string }>(`SELECT api_key_enc FROM subtitle_providers WHERE id = 'opensubtitles'`);
    expect(secondRow?.api_key_enc).not.toBe(firstRow?.api_key_enc);
    expect(container.secrets.decrypt(secondRow?.api_key_enc)).toBe("second-secret");
    expect(container.subtitles.listProviders()).toHaveLength(1);

    const disabled = await call("PATCH", "/subtitles/providers/opensubtitles", { enabled: false });
    expect(disabled.json().provider).toMatchObject({ enabled: false, hasApiKey: true });
    expect(container.subtitles.listProviders()).toEqual([]);

    await call("PATCH", "/subtitles/providers/opensubtitles", { enabled: true });
    expect(container.subtitles.listProviders()).toHaveLength(1);
    const cleared = await call("PATCH", "/subtitles/providers/opensubtitles", { clearApiKey: true });
    expect(cleared.json().provider).toMatchObject({ hasApiKey: false });
    expect(JSON.stringify(cleared.json())).not.toContain(secondRow?.api_key_enc ?? "missing");
    expect(container.subtitles.listProviders()).toEqual([]);
    const clearedRow = await container.db.raw.get<{ api_key_enc: string | null }>(`SELECT api_key_enc FROM subtitle_providers WHERE id = 'opensubtitles'`);
    expect(clearedRow?.api_key_enc).toBeNull();
  });

  it("encrypts optional account login without exposing it", async () => {
    const saved = await call("PATCH", "/subtitles/providers/opensubtitles", { username: "subtitle-user", password: "subtitle-pass" });
    expect(saved.statusCode).toBe(200);
    expect(saved.json().provider.hasAccount).toBe(true);
    expect(JSON.stringify(saved.json())).not.toContain("subtitle-pass");
    const row = await container.db.raw.get<{ settings_enc: string | null }>(`SELECT settings_enc FROM subtitle_providers WHERE id = 'opensubtitles'`);
    expect(row?.settings_enc).toMatch(/^v1:/);
    expect(row?.settings_enc).not.toContain("subtitle-pass");
    expect(container.secrets.decryptJson(row?.settings_enc)).toEqual({ username: "subtitle-user", password: "subtitle-pass" });

    const cleared = await call("PATCH", "/subtitles/providers/opensubtitles", { clearAccount: true });
    expect(cleared.json().provider.hasAccount).toBe(false);
    expect((await container.db.raw.get<{ settings_enc: string | null }>(`SELECT settings_enc FROM subtitle_providers WHERE id = 'opensubtitles'`))?.settings_enc).toBeNull();
  });

  it("rejects unknown providers and incompatible credential changes", async () => {
    expect((await call("PATCH", "/subtitles/providers/unknown", { apiKey: "secret" })).statusCode).toBe(404);
    expect((await call("PATCH", "/subtitles/providers/opensubtitles", { apiKey: "secret", clearApiKey: true })).statusCode).toBe(400);
  });
});
