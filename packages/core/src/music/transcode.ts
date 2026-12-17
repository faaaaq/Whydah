import type { MusicQualityProfile } from "./profiles.js";
import { isLosslessCodec, isLosslessFormat, profileFileExtension } from "./profiles.js";

export interface TranscodeDecision {
  needed: boolean;
  reason: string;
  /** Set when the profile fails closed (lossless-required against a lossy source). */
  skipped?: "lossless_required";
}

const CODEC_FORMAT: Record<string, string> = {
  flac: "flac",
  mp3: "mp3",
  aac: "m4a",
  opus: "ogg",
  ogg: "ogg",
  vorbis: "ogg",
  wav: "wav",
  aiff: "aiff",
  alac: "m4a",
};

/**
 * Honest conversion decision: a source that already satisfies the profile is
 * copied unchanged. Lossless output from a lossy source is only produced when
 * allowed; a `requireLossless` profile against a lossy source fails closed.
 */
export function decideConversion(format: string, bitrateKbps: number, profile: MusicQualityProfile): TranscodeDecision {
  if (profile.codec === "original") return { needed: false, reason: "The original profile keeps the source unchanged." };
  const sourceFormat = (format ?? "").toLowerCase();
  const sourceLossless = isLosslessFormat(sourceFormat);
  if (profile.requireLossless && !sourceLossless) {
    return { needed: false, reason: "The source is lossy and this profile requires a lossless source.", skipped: "lossless_required" };
  }
  if (profile.codec === "flac") {
    if (sourceFormat === "flac") return { needed: false, reason: "The source is already FLAC." };
    return { needed: true, reason: "Convert to FLAC." };
  }
  const sameFamily = CODEC_FORMAT[sourceFormat] === profile.codec || sourceFormat === profile.codec;
  if (sameFamily) {
    if (sourceLossless) return { needed: false, reason: "The source is already lossless; keep it." };
    if (bitrateKbps > 0 && profile.bitrateKbps > 0 && bitrateKbps <= profile.bitrateKbps) {
      return { needed: false, reason: `The source bitrate (${bitrateKbps} kbps) already satisfies the ${profile.bitrateKbps} kbps target.` };
    }
    return { needed: true, reason: `Re-encode ${sourceFormat} to ${profile.codec} ${profile.bitrateKbps} kbps.` };
  }
  return { needed: true, reason: `Convert ${sourceFormat} to ${profile.codec} ${profile.bitrateKbps} kbps.` };
}

export interface MusicFfmpegOptions {
  /** Keep tags and embedded artwork (file conversions/exports). */
  preserveMetadata: boolean;
}

/** FFmpeg arguments for a music conversion or stream transcoding. */
export function buildMusicFfmpegArgs(
  source: string,
  destination: string,
  profile: MusicQualityProfile,
  opts: MusicFfmpegOptions,
): string[] {
  const args = ["-hide_banner", "-loglevel", "error", "-nostdin", "-y", "-i", source];
  if (!opts.preserveMetadata) {
    args.push("-vn", "-sn", "-dn", "-map_metadata", "-1");
  } else if (profile.codec === "mp3" || profile.codec === "flac") {
    args.push("-map_metadata", "0");
  }
  switch (profile.codec) {
    case "flac":
      if (opts.preserveMetadata) args.push("-map", "0:a", "-map", "0:v?", "-c:v", "copy", "-disposition:v", "attached_pic");
      else args.push("-map", "0:a");
      args.push("-c:a", "flac", "-compression_level", String(profile.compressionLevel ?? 8), "-f", "flac", destination);
      break;
    case "mp3":
      if (opts.preserveMetadata) args.push("-map", "0:a", "-map", "0:v?", "-c:v", "copy", "-disposition:v", "attached_pic");
      else args.push("-map", "0:a");
      args.push("-c:a", "libmp3lame");
      if (profile.vbr) args.push("-q:a", String(Math.max(0, Math.min(9, 9 - Math.round((profile.bitrateKbps / 320) * 9)))));
      else args.push("-b:a", `${profile.bitrateKbps}k`);
      args.push("-f", "mp3", destination);
      break;
    case "aac":
      args.push("-vn", "-c:a", "aac", "-b:a", `${profile.bitrateKbps}k`, "-f", "ipod", "-movflags", "+faststart", destination);
      break;
    case "opus":
      args.push("-vn", "-c:a", "libopus", "-b:a", `${profile.bitrateKbps}k`, "-f", "ogg", destination);
      break;
    default:
      args.push(destination);
      break;
  }
  return args;
}

/**
 * Streaming conversion arguments (pipe input on stdin, output on stdout).
 * Same codec table as streaming playback in ReelScarey.
 */
export function buildStreamFfmpegArgs(
  codec: string,
  bitrateKbps: number,
  timeOffsetSeconds = 0,
): string[] {
  const args = ["-hide_banner", "-loglevel", "error", "-nostdin", "-i", "pipe:0"];
  if (timeOffsetSeconds > 0) args.push("-ss", String(timeOffsetSeconds));
  args.push("-vn", "-sn", "-dn", "-map_metadata", "-1");
  const rate = bitrateKbps > 0 ? Math.min(320, Math.max(1, Math.round(bitrateKbps))) : 192;
  switch (codec) {
    case "mp3":
      args.push("-c:a", "libmp3lame", "-b:a", `${rate}k`, "-f", "mp3", "pipe:1");
      break;
    case "flac":
      args.push("-c:a", "flac", "-f", "flac", "pipe:1");
      break;
    case "aac":
      args.push("-c:a", "aac", "-b:a", `${rate}k`, "-f", "adts", "pipe:1");
      break;
    case "ogg":
      args.push("-c:a", "libvorbis", "-b:a", `${rate}k`, "-f", "ogg", "pipe:1");
      break;
    case "wav":
      args.push("-c:a", "pcm_s16le", "-f", "wav", "pipe:1");
      break;
    case "opus":
    default:
      args.push("-c:a", "libopus", "-b:a", `${rate}k`, "-f", "ogg", "pipe:1");
      break;
  }
  return args;
}

export function outputCodec(value: string): string {
  const normalized = (value ?? "").toLowerCase().trim();
  if (normalized === "m4a" || normalized === "mp4" || normalized === "alac") return "aac";
  if (normalized === "oga") return "opus";
  if (normalized === "aif" || normalized === "aiff") return "wav";
  if (["mp3", "flac", "aac", "opus", "ogg", "wav"].includes(normalized)) return normalized;
  return "opus";
}

export const CLIENT_PLAYABLE_SUFFIXES = new Set([
  ".mp3", ".flac", ".m4a", ".mp4", ".aac", ".opus", ".ogg", ".oga", ".wav", ".aif", ".aiff",
]);

export function streamContentType(codec: string): string {
  switch (codec) {
    case "mp3":
      return "audio/mpeg";
    case "flac":
      return "audio/flac";
    case "aac":
      return "audio/aac";
    case "ogg":
      return "audio/ogg";
    case "wav":
      return "audio/wav";
    case "opus":
    default:
      return "audio/ogg";
  }
}

export function profileDestinationSuffix(profile: MusicQualityProfile): string {
  return profileFileExtension(profile);
}

export { isLosslessCodec, profileFileExtension };
