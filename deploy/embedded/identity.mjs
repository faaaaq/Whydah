/**
 * Container identities shared by the full-image supervisor and VPN module.
 *
 * PUID/PGID follow the LinuxServer convention for the application. qBittorrent
 * and SABnzbd must keep separate UIDs because the embedded VPN scopes target
 * processes by uid; both engines use PGID as their group so downloads stay
 * group-writable and imports can hardlink across owners. The engine uids are
 * deliberately high and rarely used so common PUID choices (99, 100, 1000,
 * 1001, 1002, 1026, …) remain available for the app.
 */
export const QBT_UID = 59991;
export const SAB_UID = 59992;

function parseId(value, fallback, name) {
  if (value === undefined || value === null || String(value).trim() === "") return fallback;
  const text = String(value).trim();
  if (!/^\d+$/.test(text)) throw new Error(`${name} must be a positive integer (got "${text}")`);
  const id = Number(text);
  if (!Number.isSafeInteger(id) || id < 1 || id > 65535) {
    throw new Error(`${name} must be between 1 and 65535 (got ${text})`);
  }
  return id;
}

export function resolveIdentity(env = process.env) {
  const appUid = parseId(env.PUID, 1000, "PUID");
  const appGid = parseId(env.PGID, 1000, "PGID");
  if (appUid === QBT_UID || appUid === SAB_UID) {
    throw new Error(
      `PUID ${appUid} collides with an embedded engine uid ` +
        `(${QBT_UID}=qBittorrent, ${SAB_UID}=SABnzbd); choose another PUID`,
    );
  }
  return { appUid, appGid, qbtUid: QBT_UID, sabUid: SAB_UID };
}
