const CACHED_IMAGE_HOSTS = new Set(["image.tmdb.org", "artworks.thetvdb.com"]);

/**
 * Resolve remote cover images through Whydah's disk-backed image cache. Local
 * artwork endpoints, data URLs and unknown hosts are left untouched.
 */
export function imageSrc(url: string | null | undefined): string | undefined {
  if (!url) return undefined;
  if (!/^https?:\/\//i.test(url)) return url;
  try {
    if (!CACHED_IMAGE_HOSTS.has(new URL(url).hostname.toLowerCase())) return url;
  } catch {
    return url;
  }
  return `/api/v1/images?url=${encodeURIComponent(url)}`;
}
