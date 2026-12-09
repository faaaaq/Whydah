import { createServer, type AddressInfo, type Server } from "node:net";
import { describe, expect, it } from "vitest";
import { IrcClient, parseAnnounceLine } from "../src/announce/irc.js";
import { filterApplies, filterSourceIds, type AnnounceSourceRecord } from "../src/announce/service.js";
import { ircPreset } from "../src/announce/presets.js";

describe("announce line parsing", () => {
  it("parses the default announce format", () => {
    const parsed = parseAnnounceLine("New: [TV] Show.Name.S01E02.1080p.WEB-DL-GRP [1.4 GB]");
    expect(parsed.title).toBe("Show.Name.S01E02.1080p.WEB-DL-GRP");
    expect(parsed.category).toBe("TV");
    expect(parsed.sizeBytes).toBeGreaterThan(1_300_000_000);
    expect(parsed.freeleech).toBe(false);
  });

  it("detects freeleech and strips leading markers", () => {
    const parsed = parseAnnounceLine("[New] [Movies] Movie.2024.2160p.REMUX-GRP [Freeleech]");
    expect(parsed.freeleech).toBe(true);
    expect(parsed.title).toMatch(/^Movie\.2024/);
    expect(parsed.category).toBe("Movies");
  });

  it("supports a custom regex with named groups", () => {
    const parsed = parseAnnounceLine(
      "GRP :: Movie.2024.1080p :: 2.5GB",
      "^(?<group>\\S+) :: (?<title>.+?) :: (?<size>[\\d.]+[KMGT]i?B)$",
    );
    expect(parsed.title).toBe("Movie.2024.1080p");
    expect(parsed.sizeBytes).toBeGreaterThan(2_400_000_000);
  });

  it("falls back to the default parser on an invalid regex", () => {
    const parsed = parseAnnounceLine("[TV] Show.S01E01-GRP", "([");
    expect(parsed.title).toBe("Show.S01E01-GRP");
  });
});

/** A tiny IRC server that mimics registration, PING and an announce line. */
async function startFakeIrc(): Promise<{ server: Server; port: number; state: { lines: string[]; joined: string[] } }> {
  const state = { lines: [] as string[], joined: [] as string[] };
  const server = createServer((socket) => {
    socket.setEncoding("utf8");
    let buffer = "";
    socket.on("data", (chunk: string) => {
      buffer += chunk;
      let index = buffer.indexOf("\r\n");
      while (index >= 0) {
        const line = buffer.slice(0, index);
        buffer = buffer.slice(index + 2);
        state.lines.push(line);
        if (line.startsWith("NICK")) {
          socket.write(":fake 001 whydah :Welcome to FakeNet\r\n");
        } else if (line.startsWith("JOIN")) {
          const channel = line.slice(5).trim();
          state.joined.push(channel);
          socket.write(`:whydah!w@host JOIN ${channel}\r\n`);
          setTimeout(() => {
            socket.write(":announcer!a@b PRIVMSG #announce :New: [TV] Show.S01E01.1080p.WEB-DL-GRP [1.4 GB]\r\n");
            socket.write("PING :keepalive\r\n");
          }, 30);
        } else if (line.startsWith("QUIT")) {
          socket.end();
        }
        index = buffer.indexOf("\r\n");
      }
    });
  });
  await new Promise<void>((resolve) => server.listen(0, "127.0.0.1", resolve));
  const port = (server.address() as AddressInfo).port;
  return { server, port, state };
}

describe("IRC client", () => {
  it("registers, joins, answers PING and delivers announce lines", async () => {
    const { server, port, state } = await startFakeIrc();
    const messages: { channel: string; text: string }[] = [];
    const client = new IrcClient({
      host: "127.0.0.1",
      port,
      tls: false,
      nick: "whydah",
      channels: ["#announce"],
      onMessage: (m) => messages.push({ channel: m.channel, text: m.text }),
      connectTimeoutMs: 5_000,
    });
    try {
      await client.connect();
      expect(client.isReady).toBe(true);
      // Give the JOIN, announce and PING a moment to arrive.
      const deadline = Date.now() + 3_000;
      while (
        (state.joined.length === 0 || messages.length === 0 || !state.lines.some((l) => l.startsWith("PONG"))) &&
        Date.now() < deadline
      ) {
        await new Promise((r) => setTimeout(r, 25));
      }
      expect(state.joined).toEqual(["#announce"]);
      expect(messages[0]?.channel).toBe("#announce");
      expect(messages[0]?.text).toContain("Show.S01E01");
      expect(state.lines.some((l) => l.startsWith("PONG"))).toBe(true);
      const parsed = parseAnnounceLine(messages[0]!.text);
      expect(parsed.title).toBe("Show.S01E01.1080p.WEB-DL-GRP");
    } finally {
      client.close();
      await new Promise((r) => setTimeout(r, 50));
      await new Promise<void>((resolve) => server.close(() => resolve()));
    }
  });
});

describe("filter bindings", () => {
  const source = (over: Partial<AnnounceSourceRecord> = {}): AnnounceSourceRecord => ({
    id: "src1",
    kind: "irc",
    name: "IPT IRC",
    indexerId: "ipt",
    settings: { indexerId: "ipt" },
    enabled: true,
    status: "idle",
    lastEventAt: null,
    lastError: null,
    ...over,
  });

  it("normalizes legacy and current bindings", () => {
    expect(filterSourceIds([{ type: "indexer", indexerId: "abc" }])).toEqual(["indexer:abc"]);
    expect(filterSourceIds(["src1", { sourceId: "src2" }])).toEqual(["src1", "src2"]);
    expect(filterSourceIds(null)).toEqual([]);
  });

  it("applies unbound filters to every source", () => {
    expect(filterApplies({ sourceIds: [] }, source())).toBe(true);
  });

  it("matches direct source ids and legacy indexer bindings", () => {
    expect(filterApplies({ sourceIds: ["src1"] }, source())).toBe(true);
    expect(filterApplies({ sourceIds: ["indexer:ipt"] }, source())).toBe(true);
    expect(filterApplies({ sourceIds: ["other"] }, source())).toBe(false);
  });
});

describe("IPTorrents announce lines", () => {
  const line =
    "\u000355[Anime]\u000310 Digimon Data Squad 2006 S01E01 VOSTFR 480p WEB-DL H264-2B1C - https://www.iptorrents.com/details.php?id=7905380 -\u000344 116.61 MB";

  it("strips IRC colours, title, category, size and details link", () => {
    const parsed = parseAnnounceLine(line);
    expect(parsed.category).toBe("Anime");
    expect(parsed.title).toBe("Digimon Data Squad 2006 S01E01 VOSTFR 480p WEB-DL H264-2B1C");
    expect(parsed.sizeBytes).toBeGreaterThan(116_000_000);
    expect(parsed.detailsUrl).toBe("https://www.iptorrents.com/details.php?id=7905380");
  });

  it("has a preset regex that produces the same fields", () => {
    const preset = ircPreset("iptorrents")!;
    expect(preset.host).toBe("irc.iptorrents.com");
    expect(preset.channels).toEqual(["#ipt.announce"]);
    expect(preset.requiresAccount).toBe(false);
    const parsed = parseAnnounceLine(line, preset.regex);
    expect(parsed.title).toBe("Digimon Data Squad 2006 S01E01 VOSTFR 480p WEB-DL H264-2B1C");
    expect(parsed.sizeBytes).toBeGreaterThan(116_000_000);
    const match = new RegExp(preset.details!.pattern, "i").exec(parsed.detailsUrl!);
    expect(preset.details!.downloadTemplate.replace("{id}", match![1]!)).toBe(
      "https://iptorrents.com/download.php?torrent=7905380",
    );
  });
});
