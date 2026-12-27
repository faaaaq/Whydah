export interface DownloadPathMapping { remotePath?: string | null; localPath?: string | null; }
function slash(path: string): string { return path.replace(/\\/g, "/"); }
function stripTrailing(path: string): string {
  const normalized = slash(path.trim());
  if (normalized === "" || normalized === "/") return normalized;
  if (/^[A-Za-z]:\/?$/.test(normalized)) return normalized.slice(0, 2) + "/";
  return normalized.replace(/\/+$/, "");
}
function isWindowsLike(path: string): boolean { return /^[A-Za-z]:\//.test(path) || path.startsWith("//"); }
function joinLocal(local: string, suffix: string): string {
  const base = stripTrailing(local); const tail = slash(suffix).replace(/^\/+/, "");
  if (!tail) return base || "/";
  return `${base.replace(/\/+$/, "")}/${tail}`;
}
export function translateDownloadPath(path: string, mapping: DownloadPathMapping): string {
  const remote = stripTrailing(mapping.remotePath ?? ""); const local = (mapping.localPath ?? "").trim();
  if (!path || !remote || !local) return path;
  const normalized = slash(path.trim()); const fold = isWindowsLike(remote);
  const candidate = fold ? normalized.toLowerCase() : normalized; const prefix = fold ? remote.toLowerCase() : remote;
  if (candidate === prefix) return stripTrailing(local) || local;
  const withSep = prefix.endsWith("/") ? prefix : `${prefix}/`;
  if (!candidate.startsWith(withSep)) return path;
  return joinLocal(local, normalized.slice(withSep.length));
}
export function isValidPathMapping(remotePath?: string | null, localPath?: string | null): boolean {
  const remote = (remotePath ?? "").trim(); const local = (localPath ?? "").trim();
  return (!!remote && !!local) || (!remote && !local);
}
export function isValidRemotePath(path: string): boolean { const value = path.trim(); return value.startsWith("/") || /^[A-Za-z]:[\\/]/.test(value) || value.startsWith("\\\\"); }
export function isValidLocalPath(path: string): boolean { return path.trim().startsWith("/"); }
