import { useEffect, useState } from "react";
import { api } from "../api.js";

type MediaToken = { token: string; expiresAt: number };
let cached: MediaToken | null = null;
let pending: Promise<MediaToken> | null = null;

export async function getMusicMediaToken(force = false): Promise<MediaToken> {
  if (!force && cached && cached.expiresAt - Date.now() > 5 * 60_000) return cached;
  if (!pending) {
    pending = api<MediaToken>("/music/stream-token")
      .then((result) => {
        cached = result;
        return result;
      })
      .finally(() => {
        pending = null;
      });
  }
  return pending;
}

export function useMusicMediaToken(): string | null {
  const [token, setToken] = useState<string | null>(() => (cached && cached.expiresAt > Date.now() ? cached.token : null));
  useEffect(() => {
    let active = true;
    void getMusicMediaToken()
      .then((result) => {
        if (active) setToken(result.token);
      })
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, []);
  return token;
}

export function musicMediaUrl(path: string, token: string | null): string {
  if (!token) return path;
  return `${path}${path.includes("?") ? "&" : "?"}stream_token=${encodeURIComponent(token)}`;
}

export function MusicArtwork({
  path,
  alt = "",
  className,
  loading = "lazy",
}: {
  path: string;
  alt?: string;
  className?: string;
  loading?: "eager" | "lazy";
}) {
  const token = useMusicMediaToken();
  const [failed, setFailed] = useState(false);
  useEffect(() => setFailed(false), [path, token]);
  if (!token || failed) return null;
  return (
    <img
      className={className}
      src={musicMediaUrl(path, token)}
      alt={alt}
      loading={loading}
      onError={() => setFailed(true)}
    />
  );
}
