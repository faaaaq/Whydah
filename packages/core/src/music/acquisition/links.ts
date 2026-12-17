import { execFile } from "node:child_process";
import { promisify } from "node:util";
import type { AudioInspection, AudioSource } from "./types.js";

const execFileAsync = promisify(execFile);

export interface PreviewTrack {
  position: number;
  title: string;
  artist: string;
  album: string;
  albumArtist: string;
  year?: number | null;
  trackNumber: number;
  discNumber: number;
  durationMs: number;
  coverUrl: string;
  sourceUrl: string;
  searchQuery: string;
}

export interface LinkPreview {
  kind: "track" | "album" | "playlist" | "artist";
  provider: "spotify" | "deezer" | "youtube" | "search";
  title: string;
  sourceUrl: string;
  tracks: PreviewTrack[];
}

export interface LinkDeps {
  fetchImpl?: typeof fetch;
  youtubedlpPath?: string;
  tidal?: AudioSource;
}

function parseYear(value: unknown): number | null {
  const match = /(\d{4})/.exec(String(value ?? ""));
  return match ? Number(match[1]) : null;
}

async function fetchJson<T>(fetchImpl: typeof fetch, url: string): Promise<T> {
  let response: Response;
  try {
    response = await fetchImpl(url, {
      headers: { accept: "application/json", "user-agent": "Whydah/1.2" },
      signal: AbortSignal.timeout(20_000),
    });
  } catch (err) {
    throw new Error(`Could not reach ${new URL(url).host}: ${err instanceof Error ? err.message : String(err)}`);
  }
  if (!response.ok) throw new Error(`${new URL(url).host} returned HTTP ${response.status}`);
  return (await response.json()) as T;
}

export function detectLink(raw: string): { provider: "spotify" | "deezer" | "youtube" | "search"; url?: string } {
  const value = raw.trim();
  if (!value) return { provider: "search" };
  let parsed: URL;
  try {
    parsed = new URL(value);
  } catch {
    return { provider: "search" };
  }
  const host = parsed.hostname.toLowerCase();
  if (host === "open.spotify.com" || host === "play.spotify.com") return { provider: "spotify", url: parsed.toString() };
  if (host === "deezer.com" || host.endsWith(".deezer.com") || host === "deezer.app.link") return { provider: "deezer", url: parsed.toString() };
  if (host === "youtube.com" || host.endsWith(".youtube.com") || host === "youtu.be" || host === "music.youtube.com") return { provider: "youtube", url: parsed.toString() };
  return { provider: "deezer", url: parsed.toString() };
}

async function deezerTrackToPreview(fetchImpl: typeof fetch, raw: Record<string, unknown>, position: number): Promise<PreviewTrack> {
  const artist = raw.artist as { name?: string } | undefined;
  const album = raw.album as { title?: string; cover_xl?: string; cover_big?: string } | undefined;
  const title = String(raw.title ?? "").trim();
  const artistName = String(artist?.name ?? "").trim();
  return {
    position,
    title,
    artist: artistName,
    album: String(album?.title ?? ""),
    albumArtist: artistName,
    year: null,
    trackNumber: Number(raw.track_position ?? position) || position,
    discNumber: Number(raw.disk_number ?? 1) || 1,
    durationMs: Math.round((Number(raw.duration ?? 0) || 0) * 1000),
    coverUrl: String(album?.cover_xl ?? album?.cover_big ?? ""),
    sourceUrl: String(raw.link ?? ""),
    searchQuery: `${artistName} ${title}`.trim(),
  };
}

async function resolveDeezerLink(fetchImpl: typeof fetch, url: string): Promise<LinkPreview> {
  const match = /deezer\.com\/(?:(?:[a-z]{2,3})\/)?(track|album|playlist|artist)\/(\d+)/.exec(url);
  if (!match) throw new Error("Unrecognized Deezer link. Use a track, album, playlist or artist link.");
  const kind = match[1] as "track" | "album" | "playlist" | "artist";
  const id = match[2]!;
  if (kind === "track") {
    const raw = await fetchJson<Record<string, unknown>>(fetchImpl, `https://api.deezer.com/track/${id}`);
    if (raw.error) throw new Error("Deezer does not have that track.");
    const track = await deezerTrackToPreview(fetchImpl, raw, 1);
    return { kind, provider: "deezer", title: track.title, sourceUrl: url, tracks: [track] };
  }
  if (kind === "album") {
    const raw = await fetchJson<Record<string, unknown>>(fetchImpl, `https://api.deezer.com/album/${id}`);
    if (raw.error) throw new Error("Deezer does not have that album.");
    const artist = raw.artist as { name?: string } | undefined;
    const albumArtist = String(artist?.name ?? "").trim();
    const albumTitle = String(raw.title ?? "").trim();
    const cover = String(raw.cover_xl ?? raw.cover_big ?? "");
    const year = parseYear(raw.release_date);
    const tracksRaw = ((raw.tracks as { data?: Array<Record<string, unknown>> } | undefined)?.data ?? []).slice(0, 200);
    const tracks: PreviewTrack[] = tracksRaw.map((entry, index) => {
      const trackArtist = (entry.artist as { name?: string } | undefined)?.name ?? albumArtist;
      const title = String(entry.title ?? "").trim();
      return {
        position: index + 1,
        title,
        artist: String(trackArtist),
        album: albumTitle,
        albumArtist,
        year,
        trackNumber: Number(entry.track_position ?? index + 1) || index + 1,
        discNumber: Number(entry.disk_number ?? 1) || 1,
        durationMs: Math.round((Number(entry.duration ?? 0) || 0) * 1000),
        coverUrl: cover,
        sourceUrl: "",
        searchQuery: `${albumArtist} ${title}`.trim(),
      };
    });
    if (!tracks.length) throw new Error("Deezer returned no tracks for that album.");
    return { kind, provider: "deezer", title: `${albumArtist} — ${albumTitle}`.trim(), sourceUrl: url, tracks };
  }
  if (kind === "playlist") {
    const raw = await fetchJson<Record<string, unknown>>(fetchImpl, `https://api.deezer.com/playlist/${id}`);
    if (raw.error) throw new Error("Deezer does not have that playlist.");
    const tracksRaw = ((raw.tracks as { data?: Array<Record<string, unknown>> } | undefined)?.data ?? []).slice(0, 200);
    const tracks: PreviewTrack[] = [];
    for (let i = 0; i < tracksRaw.length; i++) {
      tracks.push(await deezerTrackToPreview(fetchImpl, tracksRaw[i]!, i + 1));
    }
    if (!tracks.length) throw new Error("Deezer returned no tracks for that playlist.");
    return { kind, provider: "deezer", title: String(raw.title ?? "Deezer playlist"), sourceUrl: url, tracks };
  }
  const raw = await fetchJson<Record<string, unknown>>(fetchImpl, `https://api.deezer.com/artist/${id}/top?limit=20`);
  if (raw.error) throw new Error("Deezer does not have that artist.");
  const data = (raw.data as Array<Record<string, unknown>> | undefined) ?? [];
  const tracks: PreviewTrack[] = [];
  for (let i = 0; i < data.length; i++) tracks.push(await deezerTrackToPreview(fetchImpl, data[i]!, i + 1));
  if (!tracks.length) throw new Error("Deezer returned no tracks for that artist.");
  return { kind, provider: "deezer", title: tracks[0]!.artist, sourceUrl: url, tracks };
}

interface SpotifyEmbedEntity {
  type?: string;
  name?: string;
  title?: string;
  artists?: Array<{ name?: string }>;
  trackList?: Array<{
    title?: string;
    subtitle?: string;
    duration?: number;
    uri?: string;
    uid?: string;
  }>;
  coverArt?: { sources?: Array<{ url?: string }> };
  visualIdentity?: { image?: Array<{ url?: string }> };
  audioPreview?: { url?: string };
  subtitle?: string;
}

async function resolveSpotifyLink(fetchImpl: typeof fetch, url: string): Promise<LinkPreview> {
  const match = /open\.spotify\.com\/(?:intl-[a-z-]+\/)?(track|album|playlist|artist)\/([A-Za-z0-9]{10,40})/.exec(url);
  if (!match) throw new Error("Unrecognized Spotify link. Use a track, album, playlist or artist link.");
  const kind = match[1] as "track" | "album" | "playlist" | "artist";
  const id = match[2]!;
  let response: Response;
  try {
    response = await fetchImpl(`https://open.spotify.com/embed/${kind}/${id}`, {
      headers: { "user-agent": "Mozilla/5.0 (Whydah music link preview)" },
      signal: AbortSignal.timeout(20_000),
    });
  } catch (err) {
    throw new Error(`Spotify could not be reached: ${err instanceof Error ? err.message : String(err)}`);
  }
  if (!response.ok) throw new Error(`Spotify embed returned HTTP ${response.status}.`);
  const html = await response.text();
  const script = /<script[^>]+id="__NEXT_DATA__"[^>]*>([\s\S]*?)<\/script>/.exec(html);
  let entity: SpotifyEmbedEntity | undefined;
  if (script) {
    try {
      const parsed = JSON.parse(script[1]!) as {
        props?: { pageProps?: { state?: { data?: { entity?: SpotifyEmbedEntity } } } };
      };
      entity = parsed.props?.pageProps?.state?.data?.entity;
    } catch {
      entity = undefined;
    }
    if (!entity) {
      try {
        const parsed = JSON.parse(script[1]!) as {
          props?: { pageProps?: { state?: { data?: SpotifyEmbedEntity } } };
        };
        entity = parsed.props?.pageProps?.state?.data;
      } catch {
        entity = undefined;
      }
    }
  }
  if (!entity) throw new Error("Spotify returned an unreadable page. Paste a Deezer or YouTube link instead.");

  const cover =
    entity.coverArt?.sources?.[0]?.url ??
    entity.visualIdentity?.image?.[0]?.url ??
    "";
  const title = String(entity.name ?? entity.title ?? "").trim();
  const subtitleParts = String(entity.subtitle ?? "").split("•").map((part) => part.trim());
  const fallbackArtist = entity.artists?.map((artist) => artist.name ?? "").filter(Boolean).join(", ") || subtitleParts[0] || "";

  if (kind === "track") {
    const artist = fallbackArtist || String(entity.artists?.[0]?.name ?? "");
    const track: PreviewTrack = {
      position: 1,
      title,
      artist,
      album: String(subtitleParts[1] ?? ""),
      albumArtist: artist,
      year: null,
      trackNumber: 1,
      discNumber: 1,
      durationMs: 0,
      coverUrl: cover,
      sourceUrl: "",
      searchQuery: `${artist} ${title}`.trim(),
    };
    return { kind, provider: "spotify", title, sourceUrl: url, tracks: [track] };
  }
  const list = entity.trackList ?? [];
  if (!list.length) throw new Error("Spotify returned no tracks for that link.");
  const tracks: PreviewTrack[] = list.slice(0, 200).map((entry, index) => {
    const entryTitle = String(entry.title ?? "").trim();
    const entryArtist = String(entry.subtitle ?? fallbackArtist).trim() || fallbackArtist;
    return {
      position: index + 1,
      title: entryTitle,
      artist: entryArtist,
      album: kind === "album" ? title : String(subtitleParts[1] ?? ""),
      albumArtist: kind === "album" ? fallbackArtist : entryArtist,
      year: null,
      trackNumber: index + 1,
      discNumber: 1,
      durationMs: Number(entry.duration ?? 0) || 0,
      coverUrl: cover,
      sourceUrl: "",
      searchQuery: `${entryArtist} ${entryTitle}`.trim(),
    };
  });
  return { kind, provider: "spotify", title: title || "Spotify link", sourceUrl: url, tracks };
}

async function resolveYouTubeLink(fetchImpl: typeof fetch, url: string, opts: { youtubedlpPath?: string; tidal?: AudioSource }): Promise<LinkPreview> {
  const videoMatch = /(?:youtube\.com\/watch\?v=|youtu\.be\/|music\.youtube\.com\/watch\?v=)([A-Za-z0-9_-]{11})/.exec(url);
  const listMatch = /[?&]list=([A-Za-z0-9_-]{10,50})/.exec(url);
  if (!videoMatch && !listMatch) throw new Error("Unrecognized YouTube link. Use a video or playlist link.");

  if (videoMatch && !listMatch) {
    const videoId = videoMatch[1]!;
    // Prefer Tidal metadata for a matching track so album/artist tags stay canonical.
    if (opts.tidal) {
      try {
        const title = await youTubeVideoTitle(fetchImpl, opts.youtubedlpPath, url);
        if (title) {
          const candidates = await opts.tidal.search(title, 10);
          if (candidates[0]) {
            const candidate = candidates[0];
            const artist = candidate.channel;
            const track: PreviewTrack = {
              position: 1,
              title: candidate.title,
              artist,
              album: "",
              albumArtist: artist,
              year: null,
              trackNumber: 1,
              discNumber: 1,
              durationMs: candidate.durationSeconds * 1000,
              coverUrl: "",
              sourceUrl: videoId,
              searchQuery: title,
            };
            return { kind: "track", provider: "youtube", title: candidate.title, sourceUrl: url, tracks: [track] };
          }
        }
      } catch {
        // fall through to yt-dlp metadata
      }
    }
    const meta = await youTubeVideoMeta(fetchImpl, opts.youtubedlpPath, url);
    const track: PreviewTrack = {
      position: 1,
      title: meta.title,
      artist: meta.channel,
      album: "",
      albumArtist: meta.channel,
      year: null,
      trackNumber: 1,
      discNumber: 1,
      durationMs: Math.round(meta.durationSeconds * 1000),
      coverUrl: "",
      sourceUrl: videoId,
      searchQuery: `${meta.channel} ${meta.title}`.trim(),
    };
    return { kind: "track", provider: "youtube", title: meta.title, sourceUrl: url, tracks: [track] };
  }

  const executable = opts.youtubedlpPath ?? process.env.WHYDAH_YTDLP_PATH ?? "yt-dlp";
  let stdout: string;
  try {
    const result = await execFileAsync(
      executable,
      [
        "--ignore-config", "--no-cache-dir", "--no-cookies", "--no-cookies-from-browser",
        "--no-warnings", "--no-progress", "--skip-download", "--flat-playlist", "--dump-single-json", "--",
        url,
      ],
      { timeout: 60_000, maxBuffer: 8 * 1024 * 1024, windowsHide: true, env: { ...process.env, YTDLP_NO_PLUGINS: "1" } },
    );
    stdout = result.stdout;
  } catch (err) {
    const stderr = (err as { stderr?: string }).stderr;
    throw new Error(`YouTube playlist could not be read: ${(stderr || (err instanceof Error ? err.message : String(err))).trim().slice(0, 300)}`);
  }
  let parsed: { title?: string; entries?: Array<Record<string, unknown>> };
  try {
    parsed = JSON.parse(stdout) as typeof parsed;
  } catch {
    throw new Error("YouTube returned an unreadable playlist.");
  }
  const entries = (parsed.entries ?? []).filter((entry) => /^[A-Za-z0-9_-]{11}$/.test(String(entry.id ?? "")));
  if (!entries.length) throw new Error("YouTube returned no videos for that playlist.");
  const tracks: PreviewTrack[] = entries.slice(0, 200).map((entry, index) => {
    const id = String(entry.id);
    const title = String(entry.title ?? "").trim();
    const channel = String(entry.channel ?? entry.uploader ?? "").trim();
    return {
      position: index + 1,
      title,
      artist: channel,
      album: String(parsed.title ?? ""),
      albumArtist: channel,
      year: null,
      trackNumber: index + 1,
      discNumber: 1,
      durationMs: Math.trunc(Number(entry.duration ?? 0) || 0) * 1000,
      coverUrl: "",
      sourceUrl: id,
      searchQuery: `${channel} ${title}`.trim(),
    };
  });
  return { kind: "playlist", provider: "youtube", title: String(parsed.title ?? "YouTube playlist"), sourceUrl: url, tracks };
}

async function youTubeVideoMeta(fetchImpl: typeof fetch, executable: string | undefined, url: string): Promise<{ title: string; channel: string; durationSeconds: number }> {
  const bin = executable ?? process.env.WHYDAH_YTDLP_PATH ?? "yt-dlp";
  try {
    const result = await execFileAsync(
      bin,
      [
        "--ignore-config", "--no-cache-dir", "--no-cookies", "--no-cookies-from-browser",
        "--no-warnings", "--no-progress", "--skip-download", "--dump-single-json", "--", url,
      ],
      { timeout: 45_000, maxBuffer: 4 * 1024 * 1024, windowsHide: true, env: { ...process.env, YTDLP_NO_PLUGINS: "1" } },
    );
    const parsed = JSON.parse(result.stdout) as Record<string, unknown>;
    return {
      title: String(parsed.title ?? "").trim() || "YouTube video",
      channel: String(parsed.channel ?? parsed.uploader ?? "").trim(),
      durationSeconds: Number(parsed.duration ?? 0) || 0,
    };
  } catch (err) {
    const stderr = (err as { stderr?: string }).stderr;
    throw new Error(`YouTube video could not be read: ${(stderr || (err instanceof Error ? err.message : String(err))).trim().slice(0, 300)}`);
  }
}

async function youTubeVideoTitle(_fetchImpl: typeof fetch, executable: string | undefined, url: string): Promise<string | null> {
  const meta = await youTubeVideoMeta(undefined as unknown as typeof fetch, executable, url);
  return meta.title || null;
}

async function freeTextSearch(fetchImpl: typeof fetch, query: string, limit: number): Promise<LinkPreview> {
  const raw = await fetchJson<{ data?: Array<Record<string, unknown>> }>(
    fetchImpl,
    `https://api.deezer.com/search?q=${encodeURIComponent(query)}&limit=${Math.min(Math.max(limit, 1), 50)}`,
  );
  const rows = raw.data ?? [];
  const tracks: PreviewTrack[] = [];
  for (let i = 0; i < rows.length; i++) tracks.push(await deezerTrackToPreview(fetchImpl, rows[i]!, i + 1));
  return { kind: "playlist", provider: "search", title: query, sourceUrl: "", tracks };
}

/** Previews a public Spotify/Deezer/YouTube link or a free-text search without downloading. */
export async function previewLink(input: string, opts: LinkDeps = {}): Promise<LinkPreview> {
  const fetchImpl = opts.fetchImpl ?? fetch;
  const value = input.trim();
  if (!value) throw new Error("Paste a public link or enter a search query.");
  if (value.length > 2048) throw new Error("The link is too long.");
  const detected = detectLink(value);
  if (detected.provider === "search") {
    if (value.length < 2) throw new Error("Enter at least two characters to search.");
    return freeTextSearch(fetchImpl, value, 25);
  }
  if (detected.provider === "spotify") return resolveSpotifyLink(fetchImpl, detected.url!);
  if (detected.provider === "deezer") return resolveDeezerLink(fetchImpl, detected.url!);
  return resolveYouTubeLink(fetchImpl, detected.url!, { youtubedlpPath: opts.youtubedlpPath, tidal: opts.tidal });
}

export interface ChartTrack {
  position: number;
  title: string;
  artist: string;
  album: string;
  albumArtist: string;
  durationMs: number;
  coverUrl: string;
  sourceUrl: string;
  searchQuery: string;
}

/** Deezer global chart tracks. */
export async function fetchDeezerChart(limit: number, opts: { fetchImpl?: typeof fetch } = {}): Promise<ChartTrack[]> {
  const fetchImpl = opts.fetchImpl ?? fetch;
  const raw = await fetchJson<{ data?: Array<Record<string, unknown>> }>(
    fetchImpl,
    `https://api.deezer.com/chart/0/tracks?limit=${Math.min(Math.max(limit, 1), 100)}`,
  );
  const rows = raw.data ?? [];
  const tracks: ChartTrack[] = [];
  for (let i = 0; i < rows.length; i++) {
    const preview = await deezerTrackToPreview(fetchImpl, rows[i]!, i + 1);
    tracks.push({
      position: preview.position,
      title: preview.title,
      artist: preview.artist,
      album: preview.album,
      albumArtist: preview.albumArtist,
      durationMs: preview.durationMs,
      coverUrl: preview.coverUrl,
      sourceUrl: preview.sourceUrl,
      searchQuery: preview.searchQuery,
    });
  }
  return tracks;
}

/** Inspects a link with the active source when the source owns it. */
export async function inspectWithSource(source: AudioSource, url: string): Promise<AudioInspection | null> {
  if (!source.inspect || !source.owns(url)) return null;
  return source.inspect(url);
}
