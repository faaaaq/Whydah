import { useEffect, useState } from "react";
import { api } from "../api.js";
type MediaToken = { token: string; expiresAt: number };
let cached: MediaToken | null = null; let pending: Promise<MediaToken> | null = null;
export async function getMusicMediaToken(force = false): Promise<MediaToken> {
  if (!force && cached && cached.expiresAt - Date.now() > 5 * 60_000) return cached;
  if (!pending) {
    pending = api<MediaToken>("/music/stream-token").then((result) => { cached = result; return result; }).finally(() => { pending = null; });
  }
  return pending;
}
export function musicMediaUrl(path: string, token: string | null): string {
  if (!token) return path;
  return `${path}${path.includes("?") ? "&" : "?"}stream_token=${encodeURIComponent(token)}`;
}
/**
 * Music covers use the session cookie first so normal browsers get a stable,
 * cacheable URL immediately. Only if that request fails do we fetch the
 * stream token used by browsers that do not persist the session cookie.
 */
export function MusicArtwork({ path, alt = "", className, loading = "lazy" }: { path: string; alt?: string; className?: string; loading?: "eager" | "lazy"; }) {
  const [token, setToken] = useState<string | null>(null);
  const [failed, setFailed] = useState(false);
  useEffect(() => { setToken(null); setFailed(false); }, [path]);
  if (failed) return null;
  const src = token ? musicMediaUrl(path, token) : path;
  return <img className={className} src={src} alt={alt} loading={loading} onError={() => {
    if (token) { setFailed(true); return; }
    void getMusicMediaToken().then((result) => setToken(result.token)).catch(() => setFailed(true));
  }} />;
}
