import type { ParsedRelease } from "../release/types.js";
import { resolveQuality } from "../quality/definitions.js";

/**
 * Naming template engine (spec §16). Templates are user-editable strings with
 * `{Token}` placeholders and `[optional]` sections. Rendering never produces
 * illegal filesystem characters.
 */

export interface NamingContext {
  title: string;
  year?: number | null;
  edition?: string | null;
  imdbId?: string | null;
  tvdbId?: number | null;
  tmdbId?: number | null;
  season?: number;
  episode?: number;
  episodeEnd?: number;
  episodeTitle?: string | null;
  airDate?: string | null;
  release?: ParsedRelease | null;
  qualityName?: string | null;
  /** Values from ffprobe (authoritative over release-name guesses). */
  resolution?: number | null;
  videoDynamicRange?: string | null;
  videoCodec?: string | null;
  audioCodec?: string | null;
  audioChannels?: string | null;
  hdr?: string | null;
  group?: string | null;
  absolute?: number | null;
}

const ILLEGAL = /[<>:"/\\|?*\u0000-\u001f]/g;

export function sanitizeSegment(value: string): string {
  return value
    .replace(ILLEGAL, "")
    .replace(/\s{2,}/g, " ")
    .replace(/^[.\s]+|[.\s]+$/g, "")
    .slice(0, 200);
}

/** Human labels used by media servers to distinguish versions. */
function dynamicRange(hdr: string | null | undefined): string | null {
  switch (hdr) {
    case "dolby_vision":
      return "DV";
    case "hdr10_plus":
      return "HDR10+";
    case "hdr10":
      return "HDR10";
    case "hlg":
      return "HLG";
    case "sdr":
      return "SDR";
    default:
      return null;
  }
}

/** Parser placeholders such as "unknown" must render as absent, not literal. */
function known(value: string | null | undefined): string | null {
  if (!value) return null;
  const trimmed = String(value).trim();
  return trimmed && trimmed.toLowerCase() !== "unknown" ? trimmed : null;
}

function token(name: string, ctx: NamingContext): string | null {
  const key = name.trim();
  // Strip a numeric format suffix ({season:00} → season) after deciding padding.
  const lower = key.replace(/:\d+$/, "").toLowerCase();
  const pad = (n: number, width = 2) => String(n).padStart(width, "0");
  switch (lower) {
    case "movie title":
    case "series title":
    case "title":
      return ctx.title;
    case "release year":
      return ctx.year ? String(ctx.year) : null;
    case "edition":
      return ctx.edition ?? null;
    case "imdbid":
      return ctx.imdbId ?? null;
    case "tvdbid":
      return ctx.tvdbId ? String(ctx.tvdbId) : null;
    case "tmdbid":
      return ctx.tmdbId ? String(ctx.tmdbId) : null;
    case "tmdb tag":
    case "tmdbidtag":
    case "tmdbtag":
      return ctx.tmdbId ? `[tmdbid-${ctx.tmdbId}]` : null;
    case "tvdb tag":
    case "tvdbidtag":
    case "tvdbtag":
      return ctx.tvdbId ? `[tvdbid-${ctx.tvdbId}]` : null;
    case "imdb tag":
    case "imdbidtag":
    case "imdbtag":
      return ctx.imdbId ? `[imdbid-${ctx.imdbId}]` : null;
    case "season":
      return ctx.season !== undefined ? pad(ctx.season) : null;
    case "episode":
      return ctx.episode !== undefined ? pad(ctx.episode) : null;
    case "episodeend":
      return ctx.episodeEnd !== undefined ? pad(ctx.episodeEnd) : null;
    case "absolute":
      return ctx.absolute !== undefined && ctx.absolute !== null ? String(ctx.absolute).padStart(3, "0") : null;
    case "episode title":
      return ctx.episodeTitle ?? null;
    case "air date":
      return ctx.airDate ?? null;
    case "resolution": {
      const resolution = ctx.resolution ?? ctx.release?.resolution;
      return resolution && resolution > 0 ? `${resolution}p` : null;
    }
    case "dynamic range":
    case "video dynamic range":
      return ctx.videoDynamicRange ?? (ctx.release ? dynamicRange(ctx.release.hdr) : null);
    case "video format":
    case "format": {
      const resolution = ctx.resolution ?? ctx.release?.resolution;
      const resolutionText = resolution && resolution > 0 ? `${resolution}p` : null;
      const range = ctx.videoDynamicRange ?? (ctx.release ? dynamicRange(ctx.release.hdr) : null);
      return [resolutionText, range].filter(Boolean).join(" ") || null;
    }
    case "quality full":
    case "quality": {
      const quality = ctx.qualityName ?? (ctx.release ? resolveQuality(ctx.release).name : null);
      return known(quality);
    }
    case "mediainfo videocodec":
    case "video codec":
      return known(ctx.videoCodec ?? ctx.release?.videoCodec);
    case "mediainfo audiocodec":
    case "audio codec":
      return known(ctx.audioCodec ?? ctx.release?.audioCodec);
    case "mediainfo audiochannels":
      return known(ctx.audioChannels ?? ctx.release?.audioChannels);
    case "mediainfo videodepth":
    case "hdr":
      return ctx.hdr ?? (ctx.release && ctx.release.hdr !== "sdr" ? ctx.release.hdr.toUpperCase() : null);
    case "release group":
      return ctx.group ?? ctx.release?.releaseGroup ?? null;
    default:
      return null;
  }
}

/** Substitutes tokens without trimming meaningful separator prefixes. */
function substituteTokens(template: string, ctx: NamingContext): string {
  return template
    .replace(/\{([^}]+)\}/g, (_m, name: string) => {
      const value = token(name, ctx);
      if (value === null || value === undefined) return "";
      // Spaced tokens (titles, names) get padding; glued tokens (S{season:00}E{episode:00}) do not.
      return /[\s.]/.test(value) || / (title|edition|year|quality|codec|channels|group)$/i.test(name) ? ` ${value} ` : value;
    })
    .replace(/\{\}/g, "")
    .replace(/\s+/g, " ")
    // Re-tighten brackets around values: "( 1995 )" → "(1995)".
    .replace(/\(\s+/g, "(")
    .replace(/\s+\)/g, ")")
    .replace(/\[\s+/g, "[")
    .replace(/\s+\]/g, "]")
    .trim();
}

/** Renders a template; unknown tokens render empty, `[...]` sections drop when empty. */
export function renderTemplate(template: string, ctx: NamingContext): string {
  // Resolve optional groups first (innermost, repeatedly for nesting).
  let out = template;
  for (let i = 0; i < 5; i++) {
    const next = out.replace(/\[([^[\]]*)\]/g, (_m, inner: string) => {
      // A group built around tokens (e.g. [tmdbid-{TmdbId}]) is dropped when
      // every token inside is empty, even if literal text remains.
      const tokens = [...inner.matchAll(/\{([^}]+)\}/g)].map((match) => match[1]!);
      if (tokens.length > 0 && tokens.every((name) => token(name, ctx) == null)) return "";
      const rendered = substituteTokens(inner, ctx);
      return rendered ? ` ${rendered}` : "";
    });
    if (next === out) break;
    out = next;
  }

  out = substituteTokens(out, ctx);

  // Clean separators that empty tokens left behind:
  //   "Title -"      → "Title"       (trailing)
  //   "- Title"      → "Title"       (leading)
  //   "A - - B"      → "A - B"       (collapsed)
  //   "()" / "[]"    → ""            (empty brackets)
  let prev = "";
  while (prev !== out) {
    prev = out;
    out = out
      .replace(/\(\s*\)|\[\s*\]/g, "")
      .replace(/^[-–.](?=\s|$)\s*/, "")
      .replace(/(^|[\s(\[])[-–]\s*(?=[-–.)\]]|$)/g, "$1")
      .replace(/\s*[-–.]+$/, "")
      .replace(/\s{2,}/g, " ")
      .trim();
  }
  return out;
}

/** Removes separators that empty tokens left dangling ("Title -", "Title ."). */
function stripDangling(value: string): string {
  let out = value.replace(/\s+/g, " ").trim();
  // Trailing separators left by empty tokens ("Title -", "Title .").
  out = out.replace(/(\S)\s*[-–.]+\s*$/, "$1").trim();
  // Leading separators ("- Title", "-").
  out = out.replace(/^[-–.]+\s*/, "");
  // Separators with nothing on either side ("A - - B", "A - B" kept).
  out = out.replace(/\s[-–]\s(?=[-–.\s]|$)/g, " ");
  return out.replace(/\s{2,}/g, " ").trim();
}

export interface NamingConfig {
  movieFolder: string;
  movieFile: string;
  editionSuffix: string;
  seriesFolder: string;
  seasonFolder: string;
  episodeFile: string;
  multiEpisodeFile: string;
  specialsFolder: string;
}

export interface PlannedPath {
  folder: string;
  fileName: string;
  relativePath: string;
}

export function planMoviePath(ctx: NamingContext, naming: NamingConfig): PlannedPath {
  const folder = sanitizeSegment(renderTemplate(naming.movieFolder, ctx));
  const file = sanitizeSegment(renderTemplate(naming.movieFile, ctx));
  return { folder, fileName: file, relativePath: `${folder}/${file}` };
}

/** Series root folder, before any season/file tokens are applied. */
export function planSeriesFolder(ctx: NamingContext, naming: NamingConfig): string {
  return sanitizeSegment(renderTemplate(naming.seriesFolder, ctx));
}

export function planEpisodePath(ctx: NamingContext, naming: NamingConfig): PlannedPath {
  const series = sanitizeSegment(renderTemplate(naming.seriesFolder, ctx));
  const seasonFolder =
    ctx.season === 0
      ? sanitizeSegment(renderTemplate(naming.specialsFolder, ctx))
      : sanitizeSegment(renderTemplate(naming.seasonFolder, ctx));
  const template = ctx.episodeEnd !== undefined && ctx.episodeEnd !== ctx.episode ? naming.multiEpisodeFile : naming.episodeFile;
  const file = sanitizeSegment(renderTemplate(template, ctx));
  return { folder: `${series}/${seasonFolder}`, fileName: file, relativePath: `${series}/${seasonFolder}/${file}` };
}

/**
 * Preview for the settings screen: shows the rendered path for a sample item
 * so users see exactly what files will be called.
 */
export function previewNaming(naming: NamingConfig, kind: "movie" | "episode"): PlannedPath {
  const release = {
    title: "Example.Movie.2024.1080p.WEB-DL.DDP5.1.H.264-GROUP",
    cleanTitle: "Example Movie",
    year: 2024,
    mediaType: "movie",
    episodes: [],
    absoluteEpisodes: [],
    resolution: 1080,
    source: "webdl",
    videoCodec: "x264",
    audioCodec: "eac3",
    audioChannels: "5.1",
    hdr: "sdr",
    isDualAudio: false,
    isMultiAudio: false,
    audioLanguages: [],
    subtitleLanguages: [],
    sizeBytes: 4_000_000_000,
    releaseGroup: "GROUP",
  } as unknown as ParsedRelease;
  const ctx: NamingContext = {
    title: kind === "movie" ? "Example Movie" : "Example Series",
    year: kind === "movie" ? 2024 : 2022,
    edition: kind === "movie" ? "Director's Cut" : null,
    imdbId: "tt1234567",
    tmdbId: 12345,
    tvdbId: 12345,
    season: kind === "movie" ? undefined : 1,
    episode: kind === "movie" ? undefined : 2,
    episodeTitle: kind === "movie" ? null : "Pilot",
    release,
  };
  return kind === "movie" ? planMoviePath(ctx, naming) : planEpisodePath(ctx, naming);
}
