import { transient, WhydahError } from "./errors.js";

export interface HttpOptions {
  method?: "GET" | "POST" | "PUT" | "DELETE" | "PATCH" | "HEAD";
  headers?: Record<string, string>;
  query?: Record<string, string | number | boolean | undefined | null>;
  body?: unknown;
  /** JSON object, form-urlencoded, raw string, or bytes. */
  bodyType?: "json" | "form" | "raw" | "binary";
  timeoutMs?: number;
  signal?: AbortSignal;
  /** Retry only idempotent requests; disabled for grabs/posts by default. */
  retries?: number;
  expect?: "json" | "text" | "buffer" | "none";
}

export interface HttpResponse<T = unknown> {
  status: number;
  ok: boolean;
  headers: Headers;
  data: T;
}

export class HttpError extends WhydahError {
  readonly statusCode: number;
  readonly retryAfterMs?: number;
  readonly bodyText?: string;

  constructor(
    message: string,
    opts: { status: number; retryAfterMs?: number; bodyText?: string; transient: boolean },
  ) {
    super(opts.status === 429 ? "http_rate_limited" : "http_error", message, {
      status: 502,
      transient: opts.transient,
    });
    this.statusCode = opts.status;
    this.retryAfterMs = opts.retryAfterMs;
    this.bodyText = opts.bodyText;
  }
}

/**
 * SSRF guard: rejects private/loopback/link-local targets unless explicitly
 * allowed (local indexers and download engines legitimately live on the LAN).
 */
export function assertUrlAllowed(raw: string, allowPrivate: boolean): URL {
  let url: URL;
  try {
    url = new URL(raw);
  } catch {
    throw new WhydahError("invalid_url", `Invalid URL: ${raw}`, { status: 400 });
  }
  if (url.protocol !== "http:" && url.protocol !== "https:") {
    throw new WhydahError("invalid_url", `Unsupported protocol: ${url.protocol}`, { status: 400 });
  }
  if (allowPrivate) return url;
  const host = url.hostname.toLowerCase();
  const blocked =
    host === "localhost" ||
    host === "0.0.0.0" ||
    host === "::1" ||
    host.endsWith(".local") ||
    /^127\./.test(host) ||
    /^10\./.test(host) ||
    /^192\.168\./.test(host) ||
    /^169\.254\./.test(host) ||
    /^172\.(1[6-9]|2\d|3[01])\./.test(host);
  if (blocked) {
    throw new WhydahError("blocked_url", `Refusing to connect to private address: ${host}`, {
      status: 400,
    });
  }
  return url;
}

export function buildQuery(query: HttpOptions["query"]): string {
  if (!query) return "";
  // Encode values but keep common query delimiters (space → %20, not '+') —
  // some APIs treat '+' literally and silently return no results.
  const params = new URLSearchParams();
  for (const [k, v] of Object.entries(query)) {
    if (v === undefined || v === null) continue;
    params.append(k, String(v));
  }
  const encoded = params.toString().replace(/\+/g, "%20");
  return encoded ? `?${encoded}` : "";
}

const sleep = (ms: number) => new Promise((r) => setTimeout(r, ms));

/** fetch wrapper with timeouts, JSON handling, retries and Retry-After parsing. */
export async function httpRequest<T = unknown>(
  url: string,
  opts: HttpOptions = {},
): Promise<HttpResponse<T>> {
  const method = opts.method ?? "GET";
  const idempotent = method === "GET" || method === "HEAD";
  const retries = opts.retries ?? (idempotent ? 2 : 0);
  const timeoutMs = opts.timeoutMs ?? 30_000;

  let attempt = 0;
  let lastErr: unknown;
  while (attempt <= retries) {
    const controller = new AbortController();
    const timer = setTimeout(() => controller.abort(new Error("timeout")), timeoutMs);
    const onAbort = () => controller.abort(opts.signal?.reason);
    opts.signal?.addEventListener("abort", onAbort, { once: true });

    const headers: Record<string, string> = { "user-agent": "Whydah/0.1", ...opts.headers };
    let body: BodyInit | undefined;
    if (opts.body !== undefined) {
      if (opts.bodyType === "form") {
        const params = new URLSearchParams();
        for (const [k, v] of Object.entries(opts.body as Record<string, unknown>)) {
          if (v !== undefined && v !== null) params.append(k, String(v));
        }
        body = params;
        headers["content-type"] ??= "application/x-www-form-urlencoded";
      } else if (opts.bodyType === "raw" || opts.bodyType === "binary") {
        body = opts.body as BodyInit;
      } else {
        body = JSON.stringify(opts.body);
        headers["content-type"] ??= "application/json";
      }
    }

    try {
      const target = url + buildQuery(opts.query);
      const res = await fetch(target, { method, headers, body, signal: controller.signal });
      const expect = opts.expect ?? "json";
      let text = "";
      let buffer: ArrayBuffer | undefined;
      if (expect === "buffer") buffer = await res.arrayBuffer();
      else if (expect !== "none") text = await res.text();
      const data =
        expect === "json"
          ? text
            ? safeJson(text)
            : undefined
          : expect === "buffer"
            ? buffer
            : expect === "text"
              ? text
              : undefined;

      if (res.status === 429) {
        const ra = Number(res.headers.get("retry-after") ?? "0");
        throw new HttpError(`Rate limited by ${new URL(url).host}`, {
          status: 429,
          retryAfterMs: Number.isFinite(ra) && ra > 0 ? ra * 1000 : undefined,
          transient: true,
          bodyText: text.slice(0, 500),
        });
      }
      if (!res.ok) {
        throw new HttpError(`HTTP ${res.status} from ${new URL(url).host}`, {
          status: res.status,
          transient: res.status >= 500,
          bodyText: text.slice(0, 500),
        });
      }
      return { status: res.status, ok: true, headers: res.headers, data: data as T };
    } catch (err) {
      lastErr = err;
      const retryable =
        (err instanceof HttpError && err.transient) ||
        (err instanceof Error && (err.name === "AbortError" || err.message === "timeout"));
      if (!retryable || attempt === retries) break;
      const backoff =
        err instanceof HttpError && err.retryAfterMs
          ? err.retryAfterMs
          : Math.min(8_000, 250 * 2 ** attempt) + Math.random() * 250;
      await sleep(backoff);
      attempt++;
    } finally {
      clearTimeout(timer);
      opts.signal?.removeEventListener("abort", onAbort);
    }
  }
  if (lastErr instanceof Error && lastErr.message === "timeout") {
    throw transient("http_timeout", `Request to ${new URL(url).host} timed out`, {
      url,
    });
  }
  throw lastErr instanceof Error ? lastErr : new Error(String(lastErr));
}

function safeJson(text: string): unknown {
  try {
    return JSON.parse(text);
  } catch {
    return text;
  }
}
