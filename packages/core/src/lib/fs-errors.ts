import { transient } from "./errors.js";

/** Filesystem errno values that usually mean a network mount blipped, not bad data. */
const TRANSIENT_FS_CODES = new Set([
  "ESTALE",
  "EIO",
  "ETIMEDOUT",
  "ENOTCONN",
  "ECONNRESET",
  "EPIPE",
  "ENETUNREACH",
  "EHOSTUNREACH",
  "ENETDOWN",
  "EHOSTDOWN",
]);

export function fsErrorCode(err: unknown): string | undefined {
  const code = (err as NodeJS.ErrnoException | undefined)?.code;
  return typeof code === "string" ? code : undefined;
}

export function isTransientFsError(err: unknown): boolean {
  const code = fsErrorCode(err);
  return !!code && TRANSIENT_FS_CODES.has(code);
}

/** Wraps a network/filesystem blip so the job engine retries with backoff. */
export function transientFsError(err: unknown, context: string): ReturnType<typeof transient> | null {
  if (!isTransientFsError(err)) return null;
  return transient("storage_io_transient", `${context}: ${(err as Error).message}`, {
    code: fsErrorCode(err),
  });
}
