#!/usr/bin/env node
/**
 * Single-container supervisor.
 *
 * Runs three processes in one container:
 *   - qBittorrent-nox (torrent engine), bound to 127.0.0.1
 *   - SABnzbd (Usenet engine), bound to 127.0.0.1
 *   - Whydah (API + UI + jobs + announcements)
 *
 * Engines are loopback-only: the only public surface is the Whydah web UI,
 * which talks to them through its adapters. Crashes are restarted with
 * backoff; SIGTERM stops everything gracefully.
 */
import { spawn } from "node:child_process";
import { randomBytes } from "node:crypto";
import { chownSync, existsSync, mkdirSync, readFileSync, readdirSync, statSync, writeFileSync, chmodSync } from "node:fs";
import { join } from "node:path";
import { resolveIdentity } from "./identity.mjs";

const CONFIG = process.env.WHYDAH_DATA_DIR ?? "/config";
let identity;
try {
  identity = resolveIdentity();
} catch (err) {
  process.stderr.write(`[supervisor] ${err instanceof Error ? err.message : String(err)}\n`);
  process.exit(1);
}
const { appUid: APP_UID, appGid: APP_GID, qbtUid: QBT_UID, sabUid: SAB_UID } = identity;
const SAB_GID = APP_GID;
// vpn.mjs is imported after these are resolved and reads them back.
process.env.WHYDAH_APP_UID = String(APP_UID);
process.env.WHYDAH_APP_GID = String(APP_GID);
const STORAGE = process.env.WHYDAH_STORAGE_DIR ?? "/storage";
const DOWNLOADS = join(STORAGE, "downloads");
const QBT_PROFILE = join(CONFIG, "qbittorrent");
const QBT_CONF = join(QBT_PROFILE, "qBittorrent", "config", "qBittorrent.conf");
const SAB_INI = join(CONFIG, "sabnzbd.ini");
const SAB_API_KEY_FILE = join(CONFIG, "sab-api-key");
/** Files/directories under /config that belong to the app (not the engines). */
const APP_CONFIG_ENTRIES = [".cache", "artwork", "backups", "secret.key"];

function moduleEnabled(id) {
  const requested = (process.env.WHYDAH_MODULES ?? "all").trim().toLowerCase();
  if (!requested || requested === "all") return true;
  if (requested === "base") return id === "core";
  return requested.split(",").map((part) => part.trim()).includes(id);
}
const EMBEDDED_ENABLED = moduleEnabled("embedded-engines");
const VPN_ENABLED = moduleEnabled("vpn") && EMBEDDED_ENABLED;

// Downloads and imports must be group-writable so the app can hardlink files
// written by qBittorrent/SABnzbd. Linux protected_hardlinks rejects cross-owner
// links unless the linking process can also write the source inode.
process.umask(0o002);

let shuttingDown = false;
const children = new Map();
const restarts = new Map();
/** VPN module, imported only when the VPN module is enabled. */
let vpn = null;

function log(message, extra) {
  process.stdout.write(`${new Date().toISOString()} [supervisor] ${message}${extra ? ` ${JSON.stringify(extra)}` : ""}\n`);
}

function ensureDirs() {
  for (const dir of [CONFIG, DOWNLOADS, join(DOWNLOADS, "incomplete"), join(DOWNLOADS, "complete"), join(QBT_PROFILE, "qBittorrent", "config")]) {
    mkdirSync(dir, { recursive: true });
  }
  // Each engine keeps its own uid so the VPN scope can target torrents and
  // Usenet independently; both share PGID so the app can hardlink their files
  // and SAB can write config backups in the group-writable /config directory.
  chownTree(QBT_PROFILE, QBT_UID, APP_GID);
  mkdirSync(join(DOWNLOADS, "incomplete"), { recursive: true });
  try {
    chownSync(DOWNLOADS, APP_UID, APP_GID);
    for (const entry of ["incomplete", "complete"]) {
      const dir = join(DOWNLOADS, entry);
      chownTree(dir, APP_UID, APP_GID);
      // qBittorrent (59991) and SABnzbd (59992) write here under different uids.
      chmodSync(dir, 0o777);
    }
    chmodSync(DOWNLOADS, 0o777);
  } catch {
    /* storage may be a read-only or shared mount; qbt writes via its own perms */
  }
}

/**
 * Hands the app's own /config state to PUID:PGID. Engine directories and the
 * root-only VPN directory are deliberately left alone.
 */
function ensureAppOwnership() {
  try {
    chownSync(CONFIG, APP_UID, APP_GID);
    chmodSync(CONFIG, 0o775);
    for (const entry of readdirSync(CONFIG)) {
      if (entry === "whydah.db" || entry.startsWith("whydah.db-") || APP_CONFIG_ENTRIES.includes(entry)) {
        chownTree(join(CONFIG, entry), APP_UID, APP_GID);
      }
    }
  } catch {
    /* a read-only config mount still runs if ownership already matches */
  }
}

/**
 * Creates the standard root folders on a fresh mount and gives them to the app.
 * Existing host folders are never re-chowned or chmodded.
 */
function ensureStorageRoots() {
  const storageExisted = existsSync(STORAGE);
  for (const name of ["Movies", "TV", "Anime"]) {
    const dir = join(STORAGE, name);
    if (existsSync(dir)) continue;
    try {
      mkdirSync(dir, { recursive: true });
      chownSync(dir, APP_UID, APP_GID);
      chmodSync(dir, 0o775);
      log(`created standard root ${dir}`, { uid: APP_UID, gid: APP_GID });
    } catch {
      /* read-only or unsupported mount */
    }
  }
  if (!storageExisted) {
    try {
      chownSync(STORAGE, APP_UID, APP_GID);
      chmodSync(STORAGE, 0o775);
    } catch {
      /* read-only mount */
    }
  }
}

function ensureSabApiKey() {
  if (process.env.WHYDAH_SAB_API_KEY) return process.env.WHYDAH_SAB_API_KEY;
  if (existsSync(SAB_API_KEY_FILE)) return readFileSync(SAB_API_KEY_FILE, "utf8").trim();
  const key = randomBytes(16).toString("hex");
  writeFileSync(SAB_API_KEY_FILE, key, { mode: 0o600 });
  return key;
}

function writeQbittorrentConfig() {
  if (existsSync(QBT_CONF)) return;
  // Loopback-only WebUI with local auth bypassed: Whydah connects from
  // 127.0.0.1, and nothing outside the container can reach port 8080.
  const conf = `[BitTorrent]
Session\\DefaultSavePath=${DOWNLOADS}
Session\\TempPath=${join(DOWNLOADS, "incomplete")}
Session\\TempPathEnabled=true
Session\\Port=6881
Session\\QueueingSystemEnabled=true
Session\\StartPaused=false
Session\\GlobalMaxSeedingMinutes=-1
Session\\GlobalMaxRatio=-1

[LegalNotice]
Accepted=true

[Preferences]
WebUI\\Address=127.0.0.1
WebUI\\Port=8080
WebUI\\LocalHostAuth=false
WebUI\\CSRFProtection=true
WebUI\\ClickjackingProtection=true
WebUI\\MaxAuthenticationFailCount=5
Connection\\PortRangeMin=6881
Downloads\\SavePath=${DOWNLOADS}
Downloads\\TempPath=${join(DOWNLOADS, "incomplete")}
`;
  writeFileSync(QBT_CONF, conf, { mode: 0o600 });
  log("wrote qBittorrent config");
}

function writeSabnzbdConfig(apiKey) {
  if (existsSync(SAB_INI)) {
    // Keep a stale/incorrect key from breaking the app: re-assert ours.
    const ini = readFileSync(SAB_INI, "utf8");
    if (!/^api_key = /m.test(ini)) {
      writeFileSync(SAB_INI, ini.replace(/^\[misc\]\n/m, `[misc]\napi_key = ${apiKey}\n`));
      log("added missing SABnzbd API key");
    }
    return;
  }
  const nzbKey = randomBytes(16).toString("hex");
  const ini = `[misc]
api_key = ${apiKey}
nzb_key = ${nzbKey}
host = 127.0.0.1
port = 8081
https_port =
web_dir = Glitter
web_color = auto
language = en
download_dir = ${join(DOWNLOADS, "incomplete")}
complete_dir = ${join(DOWNLOADS, "complete")}
complete_dir_temp = ${join(DOWNLOADS, "complete")}
host_whitelist = 127.0.0.1,localhost,whydah
permissions = 755
pre_check = 1
pause_on_post_processing = 0
enable_unrar = 1
enable_7zip = 1
enable_par_cleanup = 1
par_option = -t+
par2_multicore = 1
no_dupes = 1
autobrowser = 0
api_warnings = 0
username =
password =

[servers]

[categories]
[[*]]
name = *
order = 0
pp = 3
script = None
dir =

[sorting]
`;
  writeFileSync(SAB_INI, ini, { mode: 0o600 });
  log("wrote SABnzbd config");
}

function start(name, command, args, env = {}, credentials = {}) {
  const child = spawn(command, args, {
    env: { ...process.env, ...env },
    stdio: ["ignore", "inherit", "inherit"],
    ...credentials,
  });
  children.set(name, child);
  child.on("exit", (code, signal) => {
    children.delete(name);
    if (shuttingDown) return;
    log(`${name} exited`, { code, signal });
    if (name === "whydah") {
      shutdown(Math.max(1, code ?? 1));
      return;
    }
    const attempt = (restarts.get(name) ?? 0) + 1;
    restarts.set(name, attempt);
    const delay = Math.min(60_000, 2_000 * 2 ** Math.min(attempt, 5));
    log(`restarting ${name} in ${delay}ms`);
    setTimeout(() => {
      if (!shuttingDown) launch(name);
    }, delay).unref();
  });
  return child;
}

function launch(name) {
  if (name === "qbittorrent") {
    return start(
      "qbittorrent",
      "qbittorrent-nox",
      // 4.6 (Ubuntu 24.04) has no --confirm-legal-notice; the config already
      // contains [LegalNotice] Accepted=true.
      ["--profile=" + QBT_PROFILE, "--webui-port=8080"],
      {},
      { uid: QBT_UID, gid: APP_GID },
    );
  }
  if (name === "sabnzbd") {
    return start("sabnzbd", "sabnzbdplus", ["-f", SAB_INI, "-s", "127.0.0.1:8081", "-b", "0"], {}, { uid: SAB_UID, gid: SAB_GID });
  }
  return start(
    "whydah",
    process.execPath,
    ["server/index.js", "serve"],
    {
      ...(EMBEDDED_ENABLED
        ? { WHYDAH_EMBEDDED_ENGINES: "1", WHYDAH_SAB_API_KEY: ensureSabApiKey() }
        : { WHYDAH_EMBEDDED_ENGINES: "0" }),
      ...(VPN_ENABLED
        ? {
            WHYDAH_VPN_EMBEDDED: "1",
            WHYDAH_VPN_CONTROL_URL: "http://127.0.0.1:8099",
            WHYDAH_VPN_CONTROL_TOKEN: vpn.controlToken(),
          }
        : { WHYDAH_VPN_EMBEDDED: "0" }),
    },
    { uid: APP_UID, gid: APP_GID },
  );
}

function shutdown(exitCode = 0) {
  if (shuttingDown) return;
  shuttingDown = true;
  log("shutting down");
  for (const [name, child] of children) {
    try {
      child.kill("SIGTERM");
    } catch {
      /* already gone */
    }
    log(`sent SIGTERM to ${name}`);
  }
  const deadline = setTimeout(() => {
    for (const [name, child] of children) {
      try {
        child.kill("SIGKILL");
      } catch {
        /* ignore */
      }
      log(`force-killed ${name}`);
    }
    process.exit(exitCode);
  }, 45_000);
  deadline.unref();
  const check = setInterval(() => {
    if (children.size === 0) {
      clearInterval(check);
      clearTimeout(deadline);
      process.exit(exitCode);
    }
  }, 250);
}

process.on("SIGTERM", () => shutdown(0));
process.on("SIGINT", () => shutdown(0));

if (EMBEDDED_ENABLED) {
  ensureDirs();
  const sabKey = ensureSabApiKey();
  writeQbittorrentConfig();
  writeSabnzbdConfig(sabKey);
  chmodSafe(SAB_API_KEY_FILE);
  // The supervisor runs as root; the engines run unprivileged, so hand the
  // generated configs to their owners.
  chownSafe(SAB_API_KEY_FILE, SAB_UID, SAB_GID);
  chownSafe(SAB_INI, SAB_UID, SAB_GID);
  chownSafe(`${SAB_INI}.bak`, SAB_UID, SAB_GID);
  // Group-readable so the app/host can still back up the config volume.
  for (const file of [SAB_API_KEY_FILE, SAB_INI, `${SAB_INI}.bak`]) chmodTo(file, 0o640);
  chownTree(join(CONFIG, "admin"), SAB_UID, SAB_GID);
  chownTree(join(CONFIG, "logs"), SAB_UID, SAB_GID);
  chownTree(QBT_PROFILE, QBT_UID, APP_GID);
}
ensureAppOwnership();
ensureStorageRoots();

function chownTree(path, uid, gid) {
  try {
    chownSync(path, uid, gid);
    if (!statSync(path).isDirectory()) return;
    for (const entry of readdirSync(path, { withFileTypes: true })) {
      const child = join(path, entry.name);
      if (entry.isDirectory()) chownTree(child, uid, gid);
      else chownSync(child, uid, gid);
    }
  } catch {
    /* best effort */
  }
}

if (VPN_ENABLED) {
  log("initializing VPN subsystem");
  vpn = await import("./vpn.mjs");
  await vpn.initialize();
  await vpn.startControlServer();
}

log(EMBEDDED_ENABLED ? "starting engines and application" : "starting application");
if (EMBEDDED_ENABLED) {
  launch("qbittorrent");
  launch("sabnzbd");
}
// Give engines a moment to bind their ports before the API starts.
setTimeout(() => {
  if (!shuttingDown) launch("whydah");
}, EMBEDDED_ENABLED ? 2_000 : 0);

function chmodTo(path, mode) {
  try {
    chmodSync(path, mode);
  } catch {
    /* best effort */
  }
}

function chmodSafe(path) {
  try {
    chmodSync(path, 0o600);
  } catch {
    /* non-POSIX or already set */
  }
}

function chownSafe(path, uid, gid) {
  try {
    chownSync(path, uid, gid);
  } catch {
    /* best effort */
  }
}

