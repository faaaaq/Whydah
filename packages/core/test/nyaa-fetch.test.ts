import { createServer, type Server } from "node:http";
import { afterEach, describe, expect, it } from "vitest";
import { NyaaAdapter } from "../src/indexers/nyaa.js";
import type { IndexerConfig } from "../src/indexers/types.js";

let server: Server | null = null;

afterEach(async () => {
  await new Promise<void>((resolve) => (server ? server.close(() => resolve()) : resolve()));
  server = null;
});

describe("Nyaa fetchTorrent", () => {
  it("downloads .torrent bytes from the result URL", async () => {
    const payload = Buffer.from("d8:announce3:url4:infod4:name3:abcee", "utf8");
    server = createServer((req, res) => {
      if (req.url === "/download/123.torrent") {
        res.writeHead(200, { "content-type": "application/x-bittorrent" });
        res.end(payload);
        return;
      }
      res.writeHead(404);
      res.end();
    });
    await new Promise<void>((resolve) => server!.listen(0, "127.0.0.1", () => resolve()));
    const address = server.address();
    if (!address || typeof address === "string") throw new Error("test server did not bind");
    const base = `http://127.0.0.1:${address.port}`;
    const config: IndexerConfig = {
      id: "nyaa", name: "Nyaa", kind: "nyaa", baseUrl: base, priority: 10, enabled: true,
      enableMovies: true, enableTv: true, enableAnime: true,
    };
    const adapter = new NyaaAdapter(config);
    const bytes = await adapter.fetchTorrent(`${base}/download/123.torrent`);
    expect(Buffer.from(bytes).toString("utf8")).toBe(payload.toString("utf8"));
  });
});
