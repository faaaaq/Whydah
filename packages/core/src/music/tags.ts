import { execFile } from "node:child_process";
import { extname } from "node:path";
import { promisify } from "node:util";
import { isGenuineMusicBrainzId } from "./normalize.js";
import { TAG_PARSER_VERSION, type TagDocument, type TagWriteFields } from "./types.js";

const execFileAsync = promisify(execFile);

export interface ToolOptions {
  ffprobePath?: string;
  ffmpegPath?: string;
}

function formatName(raw: string): string {
  const first = (raw ?? "").split(",")[0]!.trim().toLowerCase();
  switch (first) {
    case "mov":
    case "mp4":
    case "m4a":
    case "3gp":
      return "m4a";
    case "ogg":
      return "ogg";
    case "matroska":
    case "webm":
      return "webm";
    default:
      return first;
  }
}

function parsePair(value: string | undefined): { value: number | null; total: number | null } {
  if (!value) return { value: null, total: null };
  const match = /^\s*(\d+)(?:\s*\/\s*(\d+))?/.exec(value);
  if (!match) return { value: null, total: null };
  const first = Number(match[1]);
  const second = match[2] ? Number(match[2]) : null;
  return {
    value: Number.isFinite(first) && first > 0 ? first : null,
    total: second && Number.isFinite(second) && second > 0 ? second : null,
  };
}

function parseYear(value: string | undefined): number | null {
  if (!value) return null;
  const match = /(\d{4})/.exec(value);
  if (!match) return null;
  const year = Number(match[1]);
  return year >= 1000 && year <= 2999 ? year : null;
}

function normaliseTagKey(key: string): string {
  return key.toLowerCase().replace(/[\s-]+/g, "_");
}

/** Runs ffprobe and returns the normalized tag document for one audio file. */
export async function probeTags(filePath: string, opts: ToolOptions = {}): Promise<TagDocument> {
  const bin = opts.ffprobePath ?? process.env.WHYDAH_FFPROBE_PATH ?? process.env.FFPROBE_PATH ?? "ffprobe";
  const args = [
    "-v", "error",
    "-show_entries",
    "format=format_name,duration,bit_rate:format_tags:stream=codec_type,sample_rate,channels,bit_rate:stream_tags",
    "-of", "json",
    filePath,
  ];
  const { stdout } = await execFileAsync(bin, args, {
    timeout: 20_000,
    maxBuffer: 1024 * 1024,
    windowsHide: true,
  });
  return parseProbeJson(stdout);
}

export function parseProbeJson(raw: string): TagDocument {
  const parsed = JSON.parse(raw) as {
    format?: { format_name?: string; duration?: string | number; bit_rate?: string | number; tags?: Record<string, string> };
    streams?: Array<{ codec_type?: string; sample_rate?: string | number; channels?: number; bit_rate?: string | number; tags?: Record<string, string> }>;
  };
  const format = parsed.format ?? {};
  const streams = parsed.streams ?? [];
  const audio = streams.find((stream) => stream.codec_type === "audio");
  const tags: Record<string, string> = {};
  for (const [key, value] of Object.entries(audio?.tags ?? {})) {
    if (value !== undefined && value !== null) tags[normaliseTagKey(key)] = String(value);
  }
  // Format-level tags win over stream tags.
  for (const [key, value] of Object.entries(format.tags ?? {})) {
    if (value !== undefined && value !== null) tags[normaliseTagKey(key)] = String(value);
  }
  const durationSec = Number(format.duration ?? 0);
  const bitrateBps = Number(format.bit_rate ?? audio?.bit_rate ?? 0);
  const track = parsePair(tags.track ?? tags.tracknumber);
  const disc = parsePair(tags.disc ?? tags.discnumber);
  const artist = tags.artist ?? "";
  const albumArtist = tags.album_artist ?? tags.albumartist ?? artist;
  return {
    format: formatName(format.format_name ?? ""),
    durationMs: Number.isFinite(durationSec) && durationSec > 0 ? Math.round(durationSec * 1000) : 0,
    bitrate: Number.isFinite(bitrateBps) && bitrateBps > 0 ? Math.round(bitrateBps / 1000) : 0,
    sampleRate: Number(audio?.sample_rate ?? 0) || 0,
    channels: Number(audio?.channels ?? 0) || 0,
    artist,
    albumArtist,
    album: tags.album ?? "",
    title: tags.title ?? "",
    track: track.value,
    trackTotal: track.total,
    disc: disc.value,
    discTotal: disc.total,
    year: parseYear(tags.date ?? tags.year ?? tags.originaldate),
    musicbrainzArtistId: tags.musicbrainz_artistid ?? "",
    musicbrainzAlbumArtistId: tags.musicbrainz_albumartistid ?? "",
    musicbrainzAlbumId: tags.musicbrainz_albumid ?? "",
    musicbrainzReleaseGroupId: tags.musicbrainz_releasegroupid ?? "",
    musicbrainzTrackId: tags.musicbrainz_trackid ?? "",
    musicbrainzRecordingId: tags.musicbrainz_recordingid ?? "",
    raw: tags,
    parserVersion: TAG_PARSER_VERSION,
  };
}

export function buildWriteTagsArgs(sourcePath: string, stagePath: string, fields: TagWriteFields): string[] {
  const args = [
    "-y", "-v", "error", "-i", sourcePath,
    "-c", "copy",
    "-map_metadata", "0",
    "-fflags", "+bitexact",
  ];
  const set = (key: string, value: string | undefined) => {
    if (value === undefined) return;
    args.push("-metadata", `${key}=${value}`);
  };
  set("artist", fields.artist);
  set("album_artist", fields.albumArtist);
  set("album", fields.album);
  set("title", fields.title);
  if (fields.track !== undefined) {
    const trackValue = fields.trackTotal && fields.trackTotal > 0 ? `${fields.track}/${fields.trackTotal}` : `${fields.track}`;
    set("track", trackValue);
  }
  if (fields.disc !== undefined) {
    const discValue = fields.discTotal && fields.discTotal > 0 ? `${fields.disc}/${fields.discTotal}` : `${fields.disc}`;
    set("disc", discValue);
  }
  if (fields.year && fields.year > 0) set("date", String(fields.year));
  if (isGenuineMusicBrainzId(fields.musicbrainzArtistId)) set("musicbrainz_artistid", fields.musicbrainzArtistId!);
  if (isGenuineMusicBrainzId(fields.musicbrainzAlbumId)) set("musicbrainz_albumid", fields.musicbrainzAlbumId!);
  if (isGenuineMusicBrainzId(fields.musicbrainzReleaseGroupId)) set("musicbrainz_releasegroupid", fields.musicbrainzReleaseGroupId!);
  if (isGenuineMusicBrainzId(fields.musicbrainzTrackId)) set("musicbrainz_trackid", fields.musicbrainzTrackId!);
  if (isGenuineMusicBrainzId(fields.musicbrainzRecordingId)) set("musicbrainz_recordingid", fields.musicbrainzRecordingId!);
  const ext = extname(stagePath).toLowerCase();
  if (ext === ".mp3") args.push("-id3v2_version", "3");
  if (ext === ".m4a" || ext === ".mp4") args.push("-movflags", "use_metadata_tags");
  args.push(stagePath);
  return args;
}

/** Writes tags to a staged copy without re-encoding (`-c copy`). */
export async function writeTags(
  sourcePath: string,
  stagePath: string,
  fields: TagWriteFields,
  opts: ToolOptions = {},
): Promise<void> {
  const bin = opts.ffmpegPath ?? process.env.WHYDAH_FFMPEG_PATH ?? process.env.FFMPEG_PATH ?? "ffmpeg";
  const args = buildWriteTagsArgs(sourcePath, stagePath, fields);
  await execFileAsync(bin, args, { timeout: 90_000, maxBuffer: 1024 * 1024, windowsHide: true });
}

/** Field values that must be present after a tag write (for post-write verification). */
export function fieldsToVerify(fields: TagWriteFields): Array<{ key: string; expected: string }> {
  const result: Array<{ key: string; expected: string }> = [];
  if (fields.artist !== undefined) result.push({ key: "artist", expected: fields.artist });
  if (fields.albumArtist !== undefined) result.push({ key: "albumArtist", expected: fields.albumArtist });
  if (fields.album !== undefined) result.push({ key: "album", expected: fields.album });
  if (fields.title !== undefined) result.push({ key: "title", expected: fields.title });
  if (fields.year && fields.year > 0) result.push({ key: "year", expected: String(fields.year) });
  if (fields.musicbrainzArtistId && isGenuineMusicBrainzId(fields.musicbrainzArtistId)) {
    result.push({ key: "musicbrainzArtistId", expected: fields.musicbrainzArtistId });
  }
  if (fields.musicbrainzAlbumId && isGenuineMusicBrainzId(fields.musicbrainzAlbumId)) {
    result.push({ key: "musicbrainzAlbumId", expected: fields.musicbrainzAlbumId });
  }
  if (fields.musicbrainzReleaseGroupId && isGenuineMusicBrainzId(fields.musicbrainzReleaseGroupId)) {
    result.push({ key: "musicbrainzReleaseGroupId", expected: fields.musicbrainzReleaseGroupId });
  }
  return result;
}

export function verifyTagDocument(doc: TagDocument, fields: TagWriteFields): string | null {
  for (const check of fieldsToVerify(fields)) {
    const actual = String((doc as unknown as Record<string, unknown>)[check.key] ?? "");
    if (check.key === "year") {
      if (String(doc.year ?? "") !== check.expected) return `year expected ${check.expected}, found ${doc.year ?? ""}`;
      continue;
    }
    if (actual !== check.expected) return `${check.key} expected "${check.expected}", found "${actual}"`;
  }
  if (fields.track !== undefined && doc.track !== fields.track) {
    return `track expected ${fields.track}, found ${doc.track ?? ""}`;
  }
  if (fields.disc !== undefined && doc.disc !== fields.disc) {
    return `disc expected ${fields.disc}, found ${doc.disc ?? ""}`;
  }
  return null;
}
