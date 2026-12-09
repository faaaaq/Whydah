import http from "node:http";
import https from "node:https";

export interface MediaResponse {
  ok: boolean;
  status: number;
  json: () => Promise<any>;
  text: () => Promise<string>;
}

/**
 * Fetch a media-server URL, optionally overriding DNS while preserving the
 * Host header and TLS SNI (needed when a public hostname resolves to a
 * different LAN address inside the container).
 */
export function mediaRequest(
  method: "GET" | "POST" | "PUT" | "DELETE",
  url: string,
  resolveIp: string | null,
  headers: Record<string, string>,
): Promise<MediaResponse> {
  if (!resolveIp) {
    return fetch(url, { method, headers, signal: AbortSignal.timeout(30_000) }).then((res) => ({
      ok: res.ok,
      status: res.status,
      json: () => res.json(),
      text: () => res.text(),
    }));
  }
  const parsed = new URL(url);
  const mod = parsed.protocol === "https:" ? https : http;
  return new Promise((resolve, reject) => {
    const req = mod.request(
      {
        hostname: resolveIp,
        port: parsed.port || (parsed.protocol === "https:" ? 443 : 80),
        path: `${parsed.pathname}${parsed.search}`,
        method,
        servername: parsed.hostname,
        headers: { ...headers, host: parsed.hostname },
        timeout: 30_000,
      },
      (res) => {
        const chunks: Buffer[] = [];
        res.on("data", (chunk) => chunks.push(Buffer.from(chunk)));
        res.on("end", () => {
          const body = Buffer.concat(chunks);
          resolve({
            ok: (res.statusCode ?? 500) < 400,
            status: res.statusCode ?? 500,
            json: async () => JSON.parse(body.toString("utf8")),
            text: async () => body.toString("utf8"),
          });
        });
      },
    );
    req.on("timeout", () => req.destroy(new Error("media server request timed out")));
    req.on("error", reject);
    req.end();
  });
}

export function mediaGet(url: string, resolveIp: string | null, headers: Record<string, string>): Promise<MediaResponse> {
  return mediaRequest("GET", url, resolveIp, headers);
}
