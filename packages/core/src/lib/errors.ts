/**
 * Error taxonomy. `transient` errors are retried by the job engine with
 * exponential backoff; permanent ones are not. Every error carries a stable
 * `code` so the API can return machine-readable responses and the UI can show
 * specific guidance.
 */
export class WhydahError extends Error {
  readonly code: string;
  readonly status: number;
  readonly transient: boolean;
  readonly details?: unknown;

  constructor(
    code: string,
    message: string,
    opts: { status?: number; transient?: boolean; details?: unknown; cause?: unknown } = {},
  ) {
    super(message, { cause: opts.cause });
    this.name = "WhydahError";
    this.code = code;
    this.status = opts.status ?? 500;
    this.transient = opts.transient ?? false;
    this.details = opts.details;
  }
}

export const badRequest = (message: string, details?: unknown) =>
  new WhydahError("bad_request", message, { status: 400, details });

export const notFound = (what: string) =>
  new WhydahError("not_found", `${what} not found`, { status: 404 });

export const unauthorized = (message = "Authentication required") =>
  new WhydahError("unauthorized", message, { status: 401 });

export const forbidden = (message = "Insufficient permissions") =>
  new WhydahError("forbidden", message, { status: 403 });

export const conflict = (message: string, details?: unknown) =>
  new WhydahError("conflict", message, { status: 409, details });

export const transient = (code: string, message: string, details?: unknown) =>
  new WhydahError(code, message, { status: 503, transient: true, details });

export const rateLimited = (message: string, details?: unknown) =>
  new WhydahError("rate_limited", message, { status: 429, transient: true, details });

export const isTransient = (err: unknown): boolean =>
  err instanceof WhydahError ? err.transient : false;

export function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message;
  return String(err);
}
