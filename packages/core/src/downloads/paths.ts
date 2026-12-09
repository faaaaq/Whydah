/**
 * Remote download-client path translation.
 *
 * A download client may run on another host (or in another container) and
 * report paths like `/downloads/Show.S01E01`. Whydah only sees its own mount,
 * usually `/storage/downloads`. A client can declare one prefix mapping:
 *
 *   remotePath: /downloads        (what the client reports)
 *   localPath:  /storage/downloads (where that storage is mounted here)
 *
 * Translation is a longest-prefix replacement, not a guess: paths outside the
 * remote prefix are returned unchanged so the failure is visible at import.
 */
export interface DownloadPathMapping {
  remotePath?: string | null;
  localPath?: string | null;
}

function slash(path: string): string {
  return path.replace(/\\/g, "/");
}

function stripTrailing(path: string): string {
  const normalized = slash(path.trim());
  if (normalized === "" || normalized === "/") return normalized;
  if (/^[A-Za-z]:\/?$/.test(normalized)) return normalized.slice(0, 2) + "/";
  return normalized.replace(/\/+$/, "");
}

function isWindowsLike(path: string): boolean {
  return /^[A-Za-z]:\//.test(path) || path.startsWith("//");
}

function joinLocal(local: string, suffix: string): string {
  const base = stripTrailing(local);
  const tail = slash(suffix).replace(/^\/+/, "");
  if (!tail) return base || "/";
  return `${base.replace(/\/+$/, "")}/${tail}`;
}

/** Replaces the client's reported path prefix with Whydah's local mount. */
export function translateDownloadPath(path: string, mapping: DownloadPathMapping): string {
  const remote = stripTrailing(mapping.remotePath ?? "");
  const local = (mapping.localPath ?? "").trim();
  if (!path || !remote || !local) return path;

  const normalized = slash(path.trim());
  const fold = isWindowsLike(remote);
  const candidate = fold ? normalized.toLowerCase() : normalized;
  const prefix = fold ? remote.toLowerCase() : remote;

  if (candidate === prefix) return stripTrailing(local) || local;
  const withSep = prefix.endsWith("/") ? prefix : `${prefix}/`;
  if (!candidate.startsWith(withSep)) return path;
  return joinLocal(local, normalized.slice(withSep.length));
}

/** True when both halves are present or both are empty. */
export function isValidPathMapping(remotePath?: string | null, localPath?: string | null): boolean {
  const remote = (remotePath ?? "").trim();
  const local = (localPath ?? "").trim();
  return (!!remote && !!local) || (!remote && !local);
}

/** Absolute POSIX path or Windows drive/UNC path, as a client may report. */
export function isValidRemotePath(path: string): boolean {
  const value = path.trim();
  return value.startsWith("/") || /^[A-Za-z]:[\\/]/.test(value) || value.startsWith("\\\\");
}

/** Path inside the Whydah container; the container is Linux, so POSIX only. */
export function isValidLocalPath(path: string): boolean {
  return path.trim().startsWith("/");
}
