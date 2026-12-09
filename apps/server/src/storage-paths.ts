import { sep } from "node:path";

/** Directories never exposed to the file browser or manual import. */
const BLOCKED = ["/config", "/proc", "/sys", "/dev", "/etc", "/root", "/var/lib"];

export function isBlockedPath(path: string): boolean {
  for (const prefix of BLOCKED) {
    if (path === prefix || path.startsWith(prefix + sep)) return true;
  }
  return false;
}

export function assertReadablePath(path: string): void {
  if (isBlockedPath(path)) throw new Error(`Path is restricted: ${path}`);
}

/** Staging area for browser-uploaded media awaiting a manual import. */
export function uploadRoot(): string {
  const storage = process.env.WHYDAH_STORAGE_DIR ?? "/storage";
  return `${storage.replace(/\/$/, "")}/downloads/.whydah-uploads`;
}

export function uploadPath(token: string): string {
  return `${uploadRoot()}/${token}`;
}

export const UPLOAD_TOKEN = /^[A-Za-z0-9_-]{8,64}$/;

/** Validates a browser-supplied relative path and returns its segments. */
export function uploadSegments(relative: string): string[] {
  const parts = relative.split("/").filter(Boolean);
  if (parts.length === 0) throw new Error("File path is required");
  for (const part of parts) {
    if (part === "." || part === ".." || part.includes("\\") || part.includes("\0")) {
      throw new Error("Invalid file path");
    }
  }
  return parts;
}
