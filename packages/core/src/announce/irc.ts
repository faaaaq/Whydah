import { connect as netConnect, type Socket } from "node:net";
import { connect as tlsConnect, type TLSSocket } from "node:tls";
import type { Logger } from "../lib/logger.js";

export interface IrcClientOptions { host: string; port: number; tls: boolean; nick: string; serverPassword?: string; nickservPassword?: string; channels: string[]; onMessage: (message: { channel: string; nick: string; text: string }) => void; onState?: (state: "connecting" | "connected" | "disconnected" | "error", detail?: string) => void; logger?: Logger; connectTimeoutMs?: number; }
export interface IrcMessage { channel: string; nick: string; text: string; }
export class IrcClient {
  private socket?: Socket | TLSSocket; private buffer = ""; private ready = false; private readyResolve?: () => void; private readyReject?: (err: Error) => void; private readyPromise?: Promise<void>;
  constructor(private readonly opts: IrcClientOptions) {}
  get isReady(): boolean { return this.ready; }
  async connect(): Promise<void> {
    this.readyPromise = new Promise<void>((resolve, reject) => { this.readyResolve = resolve; this.readyReject = reject; });
    const timeout = setTimeout(() => { this.readyReject?.(new Error(`IRC connection to ${this.opts.host} timed out`)); this.close(); }, this.opts.connectTimeoutMs ?? 20_000);
    const clear = () => clearTimeout(timeout);
    this.opts.onState?.("connecting");
    try {
      this.socket = this.opts.tls ? (tlsConnect({ host: this.opts.host, port: this.opts.port, servername: this.opts.host }, () => this.sendRegistration()) as TLSSocket) : netConnect({ host: this.opts.host, port: this.opts.port }, () => this.sendRegistration());
    } catch (err) { clear(); this.opts.onState?.("error", (err as Error).message); throw err; }
    const socket = this.socket;
    socket.setEncoding("utf8"); socket.setKeepAlive(true, 30_000);
    socket.on("data", (chunk: string) => this.onData(chunk));
    socket.on("error", (err) => { clear(); if (!this.ready) this.readyReject?.(err); this.opts.onState?.("error", err.message); this.opts.logger?.warn({ err, host: this.opts.host }, "IRC socket error"); });
    socket.on("close", () => { clear(); const wasReady = this.ready; this.ready = false; this.opts.onState?.("disconnected"); if (!wasReady) this.readyReject?.(new Error("IRC connection closed before registration")); });
    await this.readyPromise;
    clear();
  }
  waitForReady(): Promise<void> { if (this.ready) return Promise.resolve(); return this.readyPromise ?? Promise.resolve(); }
  close(): void {
    if (!this.socket) return;
    try { this.write("QUIT :Whydah shutting down"); } catch {}
    this.socket.destroy(); this.socket = undefined; this.ready = false;
  }
  private sendRegistration(): void {
    if (this.opts.serverPassword) this.write(`PASS ${this.opts.serverPassword}`);
    this.write(`NICK ${this.opts.nick}`); this.write(`USER ${this.opts.nick} 0 * :Whydah`);
  }
  private write(line: string): void { this.socket?.write(`${line}\r\n`); }
  private onData(chunk: string): void {
    this.buffer += chunk; let index = this.buffer.indexOf("\n");
    while (index >= 0) { const line = this.buffer.slice(0, index).replace(/\r$/, ""); this.buffer = this.buffer.slice(index + 1); this.handleLine(line); index = this.buffer.indexOf("\n"); }
    if (this.buffer.length > 64_000) this.buffer = "";
  }
  private handleLine(line: string): void {
    if (!line) return;
    if (line.startsWith("PING")) { this.write(`PONG ${line.slice(5).trim()}`); return; }
    const numeric = line.match(/^:(\S+) (\d{3}) \S+ (.*)$/);
    if (numeric) {
      const code = numeric[2];
      if (code === "001") {
        if (this.opts.nickservPassword) this.write(`PRIVMSG NickServ :IDENTIFY ${this.opts.nickservPassword}`);
        for (const channel of this.opts.channels) this.write(`JOIN ${channel}`);
        this.ready = true; this.opts.onState?.("connected"); this.readyResolve?.();
      } else if (code === "433") { this.write(`NICK ${this.opts.nick}_`); }
      else if (code === "464") { this.opts.onState?.("error", "IRC password rejected"); }
      return;
    }
    const privateMessage = line.match(/^:([^!\s]+)!\S+ PRIVMSG (\S+) :(.*)$/);
    if (!privateMessage) return;
    const channel = privateMessage[2]!;
    if (!channel.startsWith("#")) return;
    if (!this.opts.channels.some((c) => c.toLowerCase() === channel.toLowerCase())) return;
    this.opts.onMessage({ channel, nick: privateMessage[1]!, text: privateMessage[3]! });
  }
}
export interface ParsedAnnounce { title: string; category?: string; sizeBytes?: number; freeleech: boolean; detailsUrl?: string; raw: string; }
const SIZE = /([\d.,]+)\s*([KMGT]i?B)\b/i;
export function parseAnnounceLine(text: string, pattern?: string): ParsedAnnounce {
  const raw = text.trim();
  let clean = stripIrcFormatting(raw).replace(/^\s*(?:new[:\s]|\[new\])\s*/i, "");
  const freeleech = /\bfreeleech\b|\bfl\b/i.test(clean);
  const detailsUrl = clean.match(/https?:\/\/\S+/i)?.[0]?.replace(/[),.]+$/, "");
  if (pattern) {
    try {
      const match = clean.match(new RegExp(pattern, "i"));
      if (match?.groups?.title) { const size = match.groups.size ? parseSizeText(match.groups.size) : undefined; return { title: match.groups.title.trim(), category: match.groups.category?.trim(), sizeBytes: size, freeleech, detailsUrl: match.groups.url ?? detailsUrl, raw }; }
    } catch {}
  }
  let category: string | undefined;
  const categoryMatch = clean.match(/^\s*\[([^\]]{2,24})\]\s*/);
  if (categoryMatch && /movie|tv|series|anime|music|game|app|book|documentary|ebook/i.test(categoryMatch[1]!)) { category = categoryMatch[1]!; clean = clean.slice(categoryMatch[0].length); }
  if (detailsUrl) clean = clean.split(detailsUrl).join(" ");
  const sizeMatch = clean.match(SIZE); const sizeBytes = sizeMatch ? parseSizeText(sizeMatch[0]) : undefined;
  clean = clean.replace(/\s*[-–]\s*[\d.,]+\s*[KMGT]i?B\s*$/i, "").trim();
  clean = clean.replace(/\s*\[\s*[\d.,]+\s*[KMGT]i?B\s*\]\s*$/i, "").trim();
  clean = clean.replace(/\s*[-–]\s*\[?\s*freeleech\s*\]?$/i, "").trim();
  clean = clean.replace(/\s*[-–]\s*$/g, "").replace(/\s{2,}/g, " ").trim();
  return { title: clean, category, sizeBytes, freeleech, detailsUrl, raw };
}
export function stripIrcFormatting(text: string): string {
  return text.replace(/\x03\d{1,2}(?:,\d{1,2})?/g, "").replace(/[\x02\x03\x0f\x16\x1d\x1f\x00]/g, "").replace(/[ \t]{2,}/g, " ").trim();
}
function parseSizeText(text: string): number | undefined {
  const match = text.match(/([\d.,]+)\s*([KMGT]i?B)/i);
  if (!match) return undefined;
  const value = Number(match[1]!.replace(/,/g, "."));
  if (!Number.isFinite(value)) return undefined;
  const unit = match[2]!.toUpperCase().replace("I", "");
  const exponent = { B: 0, KB: 1, MB: 2, GB: 3, TB: 4 }[unit] ?? 0;
  return Math.round(value * 1024 ** exponent);
}
