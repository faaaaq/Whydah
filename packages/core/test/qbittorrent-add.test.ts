import { createServer, type Server } from "node:http";
import { afterEach, describe, expect, it } from "vitest";
import { QbittorrentAdapter } from "../src/downloads/qbittorrent.js";

let server: Server | null = null;

afterEach(async () => {
  await new Promise<void>((resolve) => (server ? server.close(() => resolve()) : resolve()));
  server = null;
});

function torrent(hash: string, name: string, extra: Record<string, unknown> = {}) {
  return {
    hash,
    name,
    state: "pausedUP",
    size: 1000,
    completed: 1000,
    uploaded: 0,
    ratio: 0,
    dlspeed: 0,
    upspeed: 0,
    eta: 0,
    progress: 1,
    category: "whydah",
    tags: "whydah,item-1",
    save_path: "/storage/downloads",
    content_path: `/storage/downloads/${name}`,
    priority: 1,
    seeding_time: 0,
    added_on: Math.floor(Date.now() / 1000),
    completion_on: 0,
    tracker: "https://tracker.nekobt.to/api/tracker/public/announce",
    ...extra,
  };
}

async function startQbt(opts: { torrents: ReturnType<typeof torrent>[]; onAdd: (urls: string, state: ReturnType<typeof torrent>[]) => string | void }) {
  const state = [...opts.torrents];
  server = createServer((req, res) => {
    const url = req.url ?? "";
    if (url.startsWith("/api/v2/torrents/categories")) {
      res.writeHead(200, { "content-type": "application/json" });
      res.end("{}");
      return;
    }
    if (url === "/api/v2/torrents/createCategory") {
      res.writeHead(200);
      res.end();
      return;
    }
    if (url.startsWith("/api/v2/torrents/info")) {
      res.writeHead(200, { "content-type": "application/json" });
      res.end(JSON.stringify(state));
      return;
    }
    if (url === "/api/v2/torrents/add") {
      let body = "";
      req.on("data", (chunk) => (body += chunk));
      req.on("end", () => {
        const urls = new URLSearchParams(body).get("urls") ?? "";
        const result = opts.onAdd(urls, state);
        res.writeHead(200, { "content-type": "text/plain" });
        res.end(result ?? "Ok.");
      });
      return;
    }
    res.writeHead(404);
    res.end();
  });
  await new Promise<void>((resolve) => server!.listen(0, "127.0.0.1", () => resolve()));
  const address = server.address();
  if (!address || typeof address === "string") throw new Error("test server did not bind");
  return `http://127.0.0.1:${address.port}`;
}

describe("qBittorrent URL add resolution", () => {
  it("trims comma-separated tags from torrents/info", async () => {
    const url = await startQbt({
      torrents: [torrent("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Existing.mkv", { tags: "item-1, whydah" })],
      onAdd: () => "Ok.",
    });
    const adapter = new QbittorrentAdapter({ url, username: "", password: "" });
    const [item] = await adapter.list();
    expect(item!.tags).toEqual(["item-1", "whydah"]);
  });

  it("finds the torrent that appears after an async URL add even when its name is unrelated", async () => {
    const url = await startQbt({
      torrents: [torrent("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa", "Existing.mkv")],
      onAdd: (_urls, state) => {
        // qBittorrent answers "Ok." before the .torrent is fetched and added.
        setTimeout(() => {
          state.push(torrent("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb", "Black.Clover.2017.S02E10.1080p.CR.WEB-DL.DUAL.DDP2.0.H.264-AnoZu.mkv"));
        }, 700);
      },
    });
    const adapter = new QbittorrentAdapter({ url, username: "", password: "" });
    const result = await adapter.add({
      kind: "torrent",
      source: { type: "url", value: "https://nyaa.si/download/123.torrent" },
      title: "[AnoZu] Black Clover S02E10 1080p CR WEB-DL Dual-Audio DDP 2.0 H.264 | Black Clover 2nd Season",
      category: "whydah",
      tags: ["whydah", "item-1"],
    });
    expect(result.id).toBe("bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb");
  });

  it("reuses an existing torrent on a duplicate URL add by normalized episode title", async () => {
    const url = await startQbt({
      torrents: [
        torrent("cccccccccccccccccccccccccccccccccccccccc", "Black.Clover.2017.S02E09.1080p.CR.WEB-DL.DUAL.DDP2.0.H.264-AnoZu.mkv"),
        torrent("dddddddddddddddddddddddddddddddddddddddd", "Black.Clover.2017.S02E10.1080p.CR.WEB-DL.DUAL.DDP2.0.H.264-AnoZu.mkv"),
      ],
      onAdd: () => "Fails.",
    });
    const adapter = new QbittorrentAdapter({ url, username: "", password: "" });
    const result = await adapter.add({
      kind: "torrent",
      source: { type: "url", value: "https://nyaa.si/download/123.torrent" },
      title: "[AnoZu] Black Clover S02E10 1080p CR WEB-DL Dual-Audio DDP 2.0 H.264 | Black Clover 2nd Season",
      category: "whydah",
      tags: ["whydah", "item-1"],
    });
    expect(result.id).toBe("dddddddddddddddddddddddddddddddddddddddd");
  });
});
