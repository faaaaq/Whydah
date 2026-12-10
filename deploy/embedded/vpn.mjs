/**
 * Embedded WireGuard + killswitch for the single-container deployment.
 *
 * Runs as root inside the container (the supervisor owns networking); the app,
 * qBittorrent and SABnzbd run unprivileged. Torrent traffic is pinned to the
 * tunnel by uid:
 *
 *   uid 59991 (qBittorrent) → policy route table 51820 → wg0
 *   any other egress from uid 59991 is DROPped by iptables (killswitch)
 *
 * The app runs as PUID (default 1000); qBittorrent/SABnzbd keep the high
 * internal uids 59991/59992 so the scopes stay independent. The supervisor
 * passes WHYDAH_APP_UID/GID.
 *
 * The app talks to this module over a loopback control API with a token.
 */
import { execFile } from "node:child_process";
import { chmodSync, existsSync, mkdirSync, readFileSync, writeFileSync } from "node:fs";
import { join } from "node:path";
import { promisify } from "node:util";
import { randomBytes } from "node:crypto";
import { QBT_UID, SAB_UID } from "./identity.mjs";

export { QBT_UID };

const exec = promisify(execFile);

function envId(value, fallback) {
  const id = Number(value);
  return Number.isInteger(id) && id > 0 && id <= 65535 ? id : fallback;
}
const APP_UID = envId(process.env.WHYDAH_APP_UID, 1000);
const APP_GID = envId(process.env.WHYDAH_APP_GID, 1000);
export const VPN_DIR = "/config/vpn";
const CONFIG_FILE = join(VPN_DIR, "wg0.conf");
const ENABLED_FILE = join(VPN_DIR, "enabled");
const SCOPE_FILE = join(VPN_DIR, "scope");
const TOKEN_FILE = join(VPN_DIR, "control-token");
const ROUTE_TABLE = "51820";
const CHAIN = "WHYDAH_VPN_KS";
const APP_CHAIN = "WHYDAH_VPN_APP";
const APP_PORT = "8787";
/** Every uid the supervisor can place behind the tunnel. */
const MANAGED_UIDS = [APP_UID, QBT_UID, SAB_UID];
const QBT_SCOPED_UIDS = [QBT_UID];
const DOWNLOAD_UIDS = [QBT_UID, SAB_UID];
const ALL_SCOPED_UIDS = [APP_UID, QBT_UID, SAB_UID];
const RULE_PREF_LOOPBACK = "90";
const RULE_PREF_SUBNET = "91";
const RULE_PREF_APP_REPLIES = "92";
// Replies from sockets bound to eth0's address (the published peer port) must
// leave via eth0; without this the uid catch-all sends SYN-ACKs into wg0.
const RULE_PREF_LOCAL_IP = "93";
const RULE_PREF_UID = 100;

let lastStatus = { state: "disconnected", error: null, since: null };
let originalResolv = null;
let killswitchActive = false;
/** IPv4 resolvers currently routed through wg0 from the main table. */
let dnsRoutes = [];

const log = (message, extra) =>
  process.stdout.write(`${new Date().toISOString()} [vpn] ${message}${extra ? ` ${JSON.stringify(extra)}` : ""}\n`);

async function sh(cmd, args, opts = {}) {
  try {
    const { stdout } = await exec(cmd, args, { timeout: 20_000, ...opts });
    return stdout.trim();
  } catch (err) {
    if (opts.ignoreFailure) return "";
    throw new Error(`${cmd} ${args.join(" ")}: ${err.message}`);
  }
}

export async function ensureDirs() {
  mkdirSync(VPN_DIR, { recursive: true, mode: 0o700 });
  if (!existsSync(TOKEN_FILE)) {
    writeFileSync(TOKEN_FILE, randomBytes(24).toString("hex"), { mode: 0o600 });
    chmodSync(TOKEN_FILE, 0o600);
  }
  if (existsSync(CONFIG_FILE)) chmodSync(CONFIG_FILE, 0o600);
}

export function controlToken() {
  return readFileSync(TOKEN_FILE, "utf8").trim();
}

/** Parses wg-quick style config into interface/peer data. */
export function parseWireGuardConfig(config) {
  const sections = { interface: {}, peers: [] };
  let current = "interface";
  for (const rawLine of config.split(/\r?\n/)) {
    const line = rawLine.replace(/#.*$/, "").trim();
    if (!line) continue;
    const header = /^\[(Interface|Peer)\]$/i.exec(line);
    if (header) {
      current = header[1].toLowerCase();
      if (current === "peer") sections.peers.push({});
      continue;
    }
    const kv = /^([A-Za-z]+)\s*=\s*(.+)$/.exec(line);
    if (!kv) continue;
    const target = current === "interface" ? sections.interface : sections.peers.at(-1);
    target[kv[1].toLowerCase()] = kv[2].trim();
  }
  if (!sections.interface.privatekey) throw new Error("WireGuard config is missing [Interface] PrivateKey");
  if (sections.peers.length === 0) throw new Error("WireGuard config has no [Peer] section");
  return sections;
}

/** Config file for `wg setconf` (no Address/DNS/MTU keys). */
function nativeConfig(config) {
  const lines = ["[Interface]"];
  for (const rawLine of config.split(/\r?\n/)) {
    const line = rawLine.trim();
    if (/^(Address|DNS|MTU|PostUp|PreDown|PostDown|SaveConfig)\s*=/i.test(line)) continue;
    if (line) lines.push(rawLine);
  }
  return lines.join("\n") + "\n";
}

function dnsServers(parsed) {
  return (parsed.interface.dns ?? "")
    .split(",")
    .map((entry) => entry.trim())
    .filter(Boolean);
}

/** The container's eth0 address (0.0.0.0/:: noise excluded). */
async function containerIp() {
  try {
    const out = await sh("ip", ["-o", "-f", "inet", "addr", "show", "eth0"]);
    return /\binet\s+(\d+\.\d+\.\d+\.\d+)\//.exec(out)?.[1] ?? null;
  } catch {
    return null;
  }
}

async function containerSubnet() {  try {
    const out = await sh("ip", ["-o", "-f", "inet", "addr", "show", "eth0"]);
    const match = /\binet\s+(\d+\.\d+\.\d+\.\d+)\/(\d+)/.exec(out);
    if (!match) return null;
    const prefix = Number(match[2]);
    const addr = match[1].split(".").map(Number);
    const mask = prefix === 0 ? 0 : (0xffffffff << (32 - prefix)) >>> 0;
    const ip = ((addr[0] << 24) | (addr[1] << 16) | (addr[2] << 8) | addr[3]) >>> 0;
    const network = (ip & mask) >>> 0;
    const dotted = [network >>> 24, (network >>> 16) & 255, (network >>> 8) & 255, network & 255].join(".");
    return `${dotted}/${prefix}`;
  } catch {
    return null;
  }
}

function normalizeScope(scope) {
  if (scope === "usenet" || scope === "both" || scope === "everything") return scope;
  return "torrent";
}

/** uids whose egress belongs behind the tunnel for a scope. */
export function scopedUids(scope) {
  switch (normalizeScope(scope)) {
    case "usenet":
      return [SAB_UID];
    case "both":
      return DOWNLOAD_UIDS;
    case "everything":
      return ALL_SCOPED_UIDS;
    default:
      return QBT_SCOPED_UIDS;
  }
}

async function ruleExists(cmd, args) {
  try {
    await exec(cmd, args, { timeout: 10_000 });
    return true;
  } catch {
    return false;
  }
}

async function ensureKillswitch(uids = QBT_SCOPED_UIDS, endpoint = null) {
  await sh("iptables", ["-N", CHAIN], { ignoreFailure: true });
  await sh("iptables", ["-F", CHAIN], { ignoreFailure: true });
  await sh("iptables", ["-N", APP_CHAIN], { ignoreFailure: true });
  await sh("iptables", ["-F", APP_CHAIN], { ignoreFailure: true });

  // Encapsulated WireGuard packets inherit the originating socket's uid, so
  // the tunnel's own UDP traffic must be allowed to the configured endpoint.
  const endpointRule = endpoint?.ip
    ? ["-d", endpoint.ip, "-p", "udp", "--dport", String(endpoint.port), "-j", "ACCEPT"]
    : null;

  // Strict chain: qBittorrent. Only loopback, the tunnel and the endpoint.
  if (endpointRule) await sh("iptables", ["-A", CHAIN, ...endpointRule]);
  await sh("iptables", ["-A", CHAIN, "-o", "lo", "-j", "ACCEPT"]);
  await sh("iptables", ["-A", CHAIN, "-o", "wg0", "-j", "ACCEPT"]);
  await sh("iptables", ["-A", CHAIN, "-j", "DROP"]);

  // The app also answers inbound HTTP on 8787. Those replies leave via eth0,
  // so allow only that source port (and the tunnel endpoint) outside wg0.
  await sh("iptables", ["-A", APP_CHAIN, "-p", "tcp", "--sport", APP_PORT, "-j", "ACCEPT"]);
  if (endpointRule) await sh("iptables", ["-A", APP_CHAIN, ...endpointRule]);
  await sh("iptables", ["-A", APP_CHAIN, "-o", "lo", "-j", "ACCEPT"]);
  await sh("iptables", ["-A", APP_CHAIN, "-o", "wg0", "-j", "ACCEPT"]);
  await sh("iptables", ["-A", APP_CHAIN, "-j", "DROP"]);

  // Remove stale jumps when the scope changes, then pin the active uids.
  for (const uid of MANAGED_UIDS) {
    for (const target of [CHAIN, APP_CHAIN]) {
      const jump = ["-m", "owner", "--uid-owner", String(uid), "-j", target];
      while (await ruleExists("iptables", ["-C", "OUTPUT", ...jump])) {
        await sh("iptables", ["-D", "OUTPUT", ...jump], { ignoreFailure: true });
      }
    }
  }
  for (const uid of uids) {
    const target = uid === APP_UID ? APP_CHAIN : CHAIN;
    await sh("iptables", ["-I", "OUTPUT", "1", "-m", "owner", "--uid-owner", String(uid), "-j", target]);
  }

  // IPv6 has no tunnel here: block it for every scoped uid.
  for (const uid of MANAGED_UIDS) {
    const drop = ["-m", "owner", "--uid-owner", String(uid), "-j", "DROP"];
    while (await ruleExists("ip6tables", ["-C", "OUTPUT", ...drop])) {
      await sh("ip6tables", ["-D", "OUTPUT", ...drop], { ignoreFailure: true });
    }
  }
  for (const uid of uids) {
    await sh("ip6tables", ["-I", "OUTPUT", "1", "-m", "owner", "--uid-owner", String(uid), "-j", "DROP"]);
  }
  killswitchActive = true;
  log("killswitch active", { uids });
}

async function setDns(servers) {
  if (servers.length === 0) return;
  if (originalResolv === null) {
    try {
      originalResolv = readFileSync("/etc/resolv.conf", "utf8");
    } catch {
      originalResolv = "";
    }
  }
  // The resolvers live inside the tunnel. Add host routes in the main table so
  // unscoped processes (app/SAB in Torrent scope) can still query them.
  for (const server of servers) {
    if (!/^\d+\.\d+\.\d+\.\d+$/.test(server) || server.startsWith("127.")) continue;
    await sh("ip", ["route", "replace", `${server}/32`, "dev", "wg0"], { ignoreFailure: true });
    if (!dnsRoutes.includes(server)) dnsRoutes.push(server);
  }
  writeFileSync("/etc/resolv.conf", servers.map((s) => `nameserver ${s}`).join("\n") + "\n");
}

async function restoreDns() {
  for (const server of dnsRoutes) {
    await sh("ip", ["route", "del", `${server}/32`, "dev", "wg0"], { ignoreFailure: true });
  }
  dnsRoutes = [];
  if (originalResolv === null) return;
  try {
    writeFileSync("/etc/resolv.conf", originalResolv);
  } catch {
    /* best effort */
  }
  originalResolv = null;
}

async function clearRules() {
  const prefs = [RULE_PREF_LOOPBACK, RULE_PREF_SUBNET, RULE_PREF_APP_REPLIES, RULE_PREF_LOCAL_IP, ...MANAGED_UIDS.map((_, index) => String(RULE_PREF_UID + index))];
  for (const pref of prefs) {
    await sh("ip", ["rule", "del", "pref", pref], { ignoreFailure: true });
  }
  await sh("ip", ["route", "flush", "table", ROUTE_TABLE], { ignoreFailure: true });
  await sh("ip", ["link", "del", "wg0"], { ignoreFailure: true });
}

async function applyRouting(uids = QBT_SCOPED_UIDS) {
  const subnet = await containerSubnet();
  // Exceptions must outrank the catch-all rules, hence explicit prefs.
  await sh("ip", ["rule", "add", "pref", RULE_PREF_LOOPBACK, "to", "127.0.0.0/8", "lookup", "main"], { ignoreFailure: true });
  if (subnet) {
    await sh("ip", ["rule", "add", "pref", RULE_PREF_SUBNET, "to", subnet, "lookup", "main"], { ignoreFailure: true });
  }
  if (uids.includes(APP_UID)) {
    await sh("ip", ["rule", "add", "pref", RULE_PREF_APP_REPLIES, "ipproto", "tcp", "sport", APP_PORT, "uidrange", `${APP_UID}-${APP_UID}`, "lookup", "main"], { ignoreFailure: true });
  }
  const localIp = await containerIp();
  if (localIp) {
    await sh("ip", ["rule", "add", "pref", RULE_PREF_LOCAL_IP, "from", `${localIp}/32`, "lookup", "main"], { ignoreFailure: true });
  }
  let pref = RULE_PREF_UID;
  for (const uid of uids) {
    await sh("ip", ["rule", "add", "pref", String(pref++), "uidrange", `${uid}-${uid}`, "lookup", ROUTE_TABLE], { ignoreFailure: true });
  }
  await sh("ip", ["route", "replace", "default", "dev", "wg0", "table", ROUTE_TABLE]);
}

/** Endpoint IP:port as resolved by wg, used to exempt encapsulated traffic. */
async function tunnelEndpoint() {
  const out = await sh("wg", ["show", "wg0", "endpoints"], { ignoreFailure: true });
  const value = out.split("\n").find(Boolean)?.split("\t")[1]?.trim() ?? "";
  const match = /^(\d+\.\d+\.\d+\.\d+):(\d+)$/.exec(value);
  return match ? { ip: match[1], port: Number(match[2]) } : null;
}

export async function up(config, scope = "torrent") {
  const normalizedScope = normalizeScope(scope);
  const uids = scopedUids(normalizedScope);
  const parsed = parseWireGuardConfig(config);
  writeFileSync(CONFIG_FILE, config, { mode: 0o600 });
  writeFileSync(ENABLED_FILE, "1", { mode: 0o600 });
  writeFileSync(SCOPE_FILE, normalizedScope, { mode: 0o600 });
  // Restore the container resolver before wg resolves a hostname endpoint;
  // the tunnel-only resolver is not reachable until the interface is up.
  await restoreDns();
  await clearRules();
  // Fail closed for the new scope before the interface exists.
  await ensureKillswitch(uids);
  const stripped = join(VPN_DIR, "wg0.setconf");
  writeFileSync(stripped, nativeConfig(config), { mode: 0o600 });
  await sh("ip", ["link", "add", "wg0", "type", "wireguard"]);
  await sh("wg", ["setconf", "wg0", stripped]);
  // Rebuild now that wg has resolved the endpoint hostname.
  await ensureKillswitch(uids, await tunnelEndpoint());
  const addresses = (parsed.interface.address ?? "")
    .split(",")
    .map((entry) => entry.trim())
    .filter((entry) => entry && !entry.includes(":"));
  for (const address of addresses) await sh("ip", ["addr", "add", address, "dev", "wg0"]);
  if (parsed.interface.mtu) await sh("ip", ["link", "set", "mtu", parsed.interface.mtu, "dev", "wg0"]);
  await sh("ip", ["link", "set", "up", "dev", "wg0"]);
  await applyRouting(uids);
  // Activated after the tunnel exists; DNS lookups are routed through wg0 for
  // every process, including the unscoped app/SAB in Torrent-only mode.
  await setDns(dnsServers(parsed));
  lastStatus = { state: "connected", error: null, since: Date.now() };
  log("tunnel up", { address: addresses[0] ?? null, peer: parsed.peers[0]?.endpoint ?? null, scope: normalizedScope, uids });
  return status();
}

export async function down() {
  writeFileSync(ENABLED_FILE, "0", { mode: 0o600 });
  await clearRules();
  await restoreDns();
  lastStatus = { state: "disconnected", error: null, since: Date.now() };
  log("tunnel down");
  return status();
}

export function currentScope() {
  try {
    return normalizeScope(readFileSync(SCOPE_FILE, "utf8").trim());
  } catch {
    return "torrent";
  }
}

export async function status() {
  try {
    const out = await sh("wg", ["show", "wg0", "dump"], { ignoreFailure: true });
    if (!out) return { state: "disconnected", killswitch: killswitchActive, scope: currentScope(), interface: null, peer: null, lastHandshake: null };
    const lines = out.split("\n");
    const peer = lines.find((line) => line.split("\t").length >= 8);
    const parts = peer?.split("\t") ?? [];
    const handshake = Number(parts[4] ?? 0);
    const endpoint = parts[2] ?? null;
    return {
      state: "connected",
      killswitch: killswitchActive,
      scope: currentScope(),
      interface: "wg0",
      endpoint,
      lastHandshake: handshake > 0 ? handshake * 1000 : null,
      handshakeAgeSec: handshake > 0 ? Math.round(Date.now() / 1000 - handshake) : null,
      rxBytes: Number(parts[5] ?? 0),
      txBytes: Number(parts[6] ?? 0),
    };
  } catch (err) {
    return { state: "error", killswitch: killswitchActive, scope: currentScope(), error: err.message };
  }
}

/** Exit IP as seen from the torrent uid (i.e. through the tunnel). */
export async function publicIp() {
  try {
    const out = await exec(
      "/usr/local/bin/node",
      ["-e", "fetch('https://api.ipify.org',{signal:AbortSignal.timeout(7000)}).then(r=>r.text()).then(t=>{process.stdout.write(t)})"],
      { timeout: 12_000, uid: QBT_UID, gid: APP_GID },
    );
    const ip = out.stdout.trim();
    return /^\d+\.\d+\.\d+\.\d+$/.test(ip) ? ip : null;
  } catch {
    return null;
  }
}

export async function initialize() {
  await ensureDirs();
  const scope = currentScope();
  const configured = existsSync(CONFIG_FILE);
  // A killswitch armed without a tunnel would silently cut off the torrent
  // client on a fresh install. Arm it when a WireGuard config exists; from
  // then on it stays fail-closed across disconnects and restarts.
  if (configured) await ensureKillswitch(scopedUids(scope));
  const enabled = existsSync(ENABLED_FILE) && readFileSync(ENABLED_FILE, "utf8").trim() === "1";
  if (enabled && existsSync(CONFIG_FILE)) {
    try {
      await up(readFileSync(CONFIG_FILE, "utf8"), scope);
      log("restored tunnel from last config", { scope });
    } catch (err) {
      log("could not restore tunnel", { error: err.message });
      lastStatus = { state: "error", error: err.message, since: Date.now() };
    }
  }
}

/** Loopback control API used by the Whydah app. */
/**
 * Requests a forwarded port from AzireVPN's API as the torrent uid, so the
 * request egresses through the tunnel (Azire refuses it otherwise). The
 * supervisor is root; uid/gid are dropped for the child.
 */
async function azirePortForward(token, internalIpv4) {
  const script = `
const r = await fetch("https://api.azirevpn.com/v3/portforwardings", {
  method: "POST",
  headers: { authorization: "Bearer " + process.env.AZIRE_TOKEN, "content-type": "application/json" },
  body: JSON.stringify({ internal_ipv4: process.env.AZIRE_IPV4 }),
  signal: AbortSignal.timeout(30000),
});
const text = await r.text();
let json = null;
try { json = JSON.parse(text); } catch {}
process.stdout.write(JSON.stringify({ status: r.status, json, text: text.slice(0, 500) }));
`;
  const { stdout } = await exec(process.execPath, ["--input-type=module", "-e", script], {
    uid: QBT_UID,
    gid: APP_GID,
    timeout: 45_000,
    env: { ...process.env, AZIRE_TOKEN: token, AZIRE_IPV4: internalIpv4 },
  });
  let result;
  try {
    result = JSON.parse(stdout);
  } catch {
    throw new Error("Azire port-forward helper returned invalid output");
  }
  if (result.status < 200 || result.status >= 300 || !result.json?.data?.port) {
    throw new Error(`Azire port forwarding failed (${result.status}): ${result.json?.message ?? result.text ?? "unknown error"}`);
  }
  const data = result.json.data;
  return {
    port: Number(data.port),
    expiresAt: Number(data.expires_at) * 1000,
    internalIpv4: data.internal_ipv4,
  };
}

export async function startControlServer() {
  const token = controlToken();
  const handler = async (req, res) => {
    const send = (code, body) => {
      res.writeHead(code, { "content-type": "application/json" });
      res.end(JSON.stringify(body));
    };
    if (req.headers["x-whydah-vpn-token"] !== token) return send(403, { error: "forbidden" });
    const url = req.url ?? "/";
    try {
      if (req.method === "GET" && url === "/v1/status") {
        return send(200, { ...(await status()), exitIp: await publicIp() });
      }
      if (req.method === "GET" && url === "/v1/publicip") return send(200, { ip: await publicIp() });
      if (req.method === "POST" && (url === "/v1/up" || url === "/v1/config")) {
        const body = await readJson(req);
        if (!body.config) return send(400, { error: "config required" });
        const result = await up(body.config, body.scope);
        return send(200, { ...result, exitIp: await publicIp() });
      }
      if (req.method === "POST" && url === "/v1/down") return send(200, await down());
      if (req.method === "POST" && url === "/v1/azire/portforward") {
        const body = await readJson(req);
        if (!body.token || !body.internalIpv4) return send(400, { error: "token and internalIpv4 required" });
        return send(200, await azirePortForward(String(body.token), String(body.internalIpv4)));
      }
      return send(404, { error: "not found" });
    } catch (err) {
      lastStatus = { state: "error", error: err.message, since: Date.now() };
      return send(500, { error: err.message });
    }
  };
  const server = (await import("node:http")).createServer((req, res) => void handler(req, res));
  return new Promise((resolve) => {
    server.listen(8099, "127.0.0.1", () => {
      log("control API listening on 127.0.0.1:8099");
      resolve(server);
    });
  });
}

function readJson(req) {
  return new Promise((resolve, reject) => {
    let data = "";
    req.on("data", (chunk) => {
      data += chunk;
      if (data.length > 256_000) reject(new Error("payload too large"));
    });
    req.on("end", () => {
      try {
        resolve(data ? JSON.parse(data) : {});
      } catch (err) {
        reject(err);
      }
    });
    req.on("error", reject);
  });
}
