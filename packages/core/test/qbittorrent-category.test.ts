import { createServer, type Server } from "node:http";
import { afterEach, describe, expect, it } from "vitest";
import { QbittorrentAdapter } from "../src/downloads/qbittorrent.js";

let server: Server | null = null;

afterEach(async () => {
  await new Promise<void>((resolve) => server?.close(() => resolve()) ?? resolve());
  server = null;
});

async function startQbt() {
  const categories = new Set<string>(["movies"]);
  const calls: string[] = [];
  server = createServer((req, res) => {
    const url = req.url ?? "";
    calls.push(`${req.method} ${url}`);
    if (url === "/api/v2/auth/login") {
      res.writeHead(200, { "set-cookie": "SID=test; path=/", "content-type": "text/plain" });
      res.end("Ok.");
      return;
    }
    if (url === "/api/v2/torrents/categories") {
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify(Object.fromEntries([...categories].map((name) => [name, { name, savePath: "" }]))));
      return;
    }
    if (url === "/api/v2/app/defaultSavePath") {
      res.writeHead(200, { "content-type": "text/plain" });
      res.end("/downloads\n");
      return;
    }
    if (url === "/api/v2/torrents/createCategory") {
      let body = "";
      req.on("data", (chunk) => (body += chunk));
      req.on("end", () => {
        const category = new URLSearchParams(body).get("category");
        if (category) categories.add(category);
        res.writeHead(200);
        res.end();
      });
      return;
    }
    res.writeHead(404);
    res.end();
  });
  await new Promise<void>((resolve) => server!.listen(0, "127.0.0.1", () => resolve()));
  const address = server.address();
  if (!address || typeof address === "string") throw new Error("test server did not bind");
  return { url: `http://127.0.0.1:${address.port}`, categories, calls };
}

describe("qBittorrent categories", () => {
  it("creates a missing category once and reuses existing ones", async () => {
    const { url, categories, calls } = await startQbt();
    const adapter = new QbittorrentAdapter({ url, username: "admin", password: "admin" });
    expect(await adapter.ensureCategory("whydah")).toEqual({ created: true });
    expect(categories.has("whydah")).toBe(true);
    expect(await adapter.ensureCategory("whydah")).toEqual({ created: false });
    expect(await adapter.ensureCategory("movies")).toEqual({ created: false });
    expect(calls.filter((call) => call.includes("createCategory"))).toHaveLength(1);
    expect(await adapter.defaultSavePath()).toBe("/downloads");
  });
});
