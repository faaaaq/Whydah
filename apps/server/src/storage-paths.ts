import { join, sep } from "node:path";
const BLOCKED = ["/config", "/proc", "/sys", "/dev", "/etc", "/root", "/var/lib"];
export function isBlockedPath(path: string): boolean {
  for (const prefix of BLOCKED) { if (path === prefix || path.startsWith(prefix + sep)) return true; }
  return false;
}
export function assertReadablePath(path: string): void { if (isBlockedPath(path)) throw new Error(`Path is restricted: ${path}`); }
export function uploadRoot(): string { return join(process.env.WHYDAH_STORAGE_DIR ?? "/storage", "downloads", ".whydah-uploads"); }
export function uploadPath(token: string): string { return join(uploadRoot(), token); }
export const UPLOAD_TOKEN = /^[A-Za-z0-9_-]{8,64}$/;
export function uploadSegments(relative: string): string[] {
  const parts = relative.split("/").filter(Boolean);
  if (parts.length === 0) throw new Error("File path is required");
  for (const part of parts) { if (part === "." || part === ".." || part.includes("\\") || part.includes("\0")) { throw new Error("Invalid file path"); } }
  return parts;
}
