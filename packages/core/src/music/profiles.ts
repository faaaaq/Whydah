import type { Db } from "../db/index.js";
import { WhydahError } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";

export type MusicCodec = "original" | "flac" | "mp3" | "aac" | "opus";

export interface MusicQualityProfile {
  key: string;
  id?: string;
  name: string;
  codec: MusicCodec;
  container: string;
  bitrateKbps: number;
  compressionLevel?: number;
  vbr?: boolean;
  requireLossless?: boolean;
  keepOriginal?: boolean;
  builtin: boolean;
}

/** The twelve builtin profiles, in the fixed order they are listed everywhere. */
export const BUILTIN_MUSIC_PROFILES: readonly MusicQualityProfile[] = [
  { key: "original", name: "Original", codec: "original", container: "source", bitrateKbps: 0, builtin: true },
  { key: "lossless-archive", name: "Lossless Archive", codec: "flac", container: "flac", bitrateKbps: 0, compressionLevel: 8, keepOriginal: true, builtin: true },
  { key: "lossless-opus", name: "Lossless Opus", codec: "opus", container: "opus", bitrateKbps: 128, keepOriginal: true, builtin: true },
  { key: "opus-economy", name: "Opus Economy", codec: "opus", container: "opus", bitrateKbps: 64, builtin: true },
  { key: "opus-balanced", name: "Opus Balanced", codec: "opus", container: "opus", bitrateKbps: 96, builtin: true },
  { key: "opus-high", name: "Opus High", codec: "opus", container: "opus", bitrateKbps: 128, builtin: true },
  { key: "opus-premium", name: "Opus Premium", codec: "opus", container: "opus", bitrateKbps: 160, builtin: true },
  { key: "opus-maximum", name: "Opus Maximum", codec: "opus", container: "opus", bitrateKbps: 192, builtin: true },
  { key: "mp3-compatible", name: "MP3 Compatible", codec: "mp3", container: "mp3", bitrateKbps: 192, builtin: true },
  { key: "mp3-maximum", name: "MP3 Maximum", codec: "mp3", container: "mp3", bitrateKbps: 320, builtin: true },
  { key: "aac-compatible", name: "AAC Compatible", codec: "aac", container: "m4a", bitrateKbps: 128, builtin: true },
  { key: "aac-high", name: "AAC High", codec: "aac", container: "m4a", bitrateKbps: 256, vbr: true, builtin: true },
];

export const MUSIC_PROFILE_KEYS = ["original", ...BUILTIN_MUSIC_PROFILES.map((profile) => profile.key)];

export function profileFileExtension(profile: MusicQualityProfile): string {
  switch (profile.codec) {
    case "flac":
      return ".flac";
    case "mp3":
      return ".mp3";
    case "aac":
      return ".m4a";
    case "opus":
      return ".opus";
    default:
      return "";
  }
}

export function profileContentType(profile: MusicQualityProfile): string {
  switch (profile.codec) {
    case "flac":
      return "audio/flac";
    case "mp3":
      return "audio/mpeg";
    case "aac":
      return "audio/mp4";
    case "opus":
      return "audio/ogg";
    default:
      return "application/octet-stream";
  }
}

const LOSSLESS_FORMATS = new Set(["flac", "wav", "aiff", "aif", "alac", "ape", "wv"]);

export function isLosslessFormat(format: string): boolean {
  return LOSSLESS_FORMATS.has((format ?? "").toLowerCase());
}

export function isLosslessCodec(codec: MusicCodec | string): boolean {
  return codec === "flac" || codec === "wav" || codec === "alac" || codec === "aiff";
}

type Row = Record<string, unknown>;

function mapCustomProfile(row: Row): MusicQualityProfile {
  const codec = String(row.codec) as MusicCodec;
  const container = codec === "aac" ? "m4a" : codec === "original" ? "source" : codec;
  return {
    key: `custom-${String(row.id)}`,
    id: String(row.id),
    name: String(row.name),
    codec,
    container,
    bitrateKbps: Number(row.bitrate_kbps ?? 0) || 0,
    compressionLevel: row.compression_level === null || row.compression_level === undefined ? undefined : Number(row.compression_level),
    vbr: isTrue(row.vbr),
    requireLossless: isTrue(row.require_lossless),
    keepOriginal: isTrue(row.keep_original),
    builtin: false,
  };
}

function isTrue(value: unknown): boolean {
  return value === true || value === 1 || value === "1" || value === "true";
}

export interface CustomProfileInput {
  name: string;
  codec: MusicCodec;
  bitrateKbps?: number;
  compressionLevel?: number;
  vbr?: boolean;
  requireLossless?: boolean;
  keepOriginal?: boolean;
}

export class MusicProfileStore {
  constructor(private readonly deps: { db: Db }) {}

  async list(): Promise<MusicQualityProfile[]> {
    const rows = await this.deps.db.raw.all<Row>(`SELECT * FROM music_quality_profiles ORDER BY lower(name) ASC`);
    return [...BUILTIN_MUSIC_PROFILES, ...rows.map(mapCustomProfile)];
  }

  async find(keyOrName: string | null | undefined): Promise<MusicQualityProfile | null> {
    const value = (keyOrName ?? "").trim();
    if (!value) return null;
    const builtin = BUILTIN_MUSIC_PROFILES.find((profile) => profile.key === value.toLowerCase());
    if (builtin) return builtin;
    const customKey = value.toLowerCase().startsWith("custom-") ? value.slice("custom-".length) : value;
    const row = await this.deps.db.raw.get<Row>(
      `SELECT * FROM music_quality_profiles WHERE id = ? OR lower(name) = lower(?) LIMIT 1`,
      [customKey, value],
    );
    return row ? mapCustomProfile(row) : null;
  }

  async resolve(explicitKey: string | undefined | null, globalKey: string): Promise<MusicQualityProfile> {
    const explicit = explicitKey ? await this.find(explicitKey) : null;
    if (explicit) return explicit;
    const global = globalKey ? await this.find(globalKey) : null;
    if (global) return global;
    return BUILTIN_MUSIC_PROFILES[0]!;
  }

  private validate(input: CustomProfileInput): void {
    const name = input.name?.trim() ?? "";
    if (!name || name.length > 100 || /[\x00-\x1f\x7f]/.test(name)) {
      throw new WhydahError("music_profile_invalid", "Profile names must be 1–100 characters.", { status: 400 });
    }
    if (!["original", "flac", "mp3", "aac", "opus"].includes(input.codec)) {
      throw new WhydahError("music_profile_invalid", "Choose a valid codec (original, FLAC, MP3, AAC or Opus).", { status: 400 });
    }
    if (BUILTIN_MUSIC_PROFILES.some((profile) => profile.name.toLowerCase() === name.toLowerCase())) {
      throw new WhydahError("music_profile_invalid", "That name is reserved for a builtin profile.", { status: 400 });
    }
    if (input.codec === "original") {
      if (input.bitrateKbps || input.compressionLevel !== undefined) {
        throw new WhydahError("music_profile_invalid", "The original profile has no bitrate or compression level.", { status: 400 });
      }
    } else if (input.codec === "flac") {
      if (input.compressionLevel !== undefined && (input.compressionLevel < 0 || input.compressionLevel > 8)) {
        throw new WhydahError("music_profile_invalid", "FLAC compression level must be 0–8.", { status: 400 });
      }
    } else {
      const bitrate = input.bitrateKbps ?? 0;
      if (!Number.isInteger(bitrate) || bitrate < 1 || bitrate > 320) {
        throw new WhydahError("music_profile_invalid", "Lossy profiles need a bitrate between 1 and 320 kbps.", { status: 400 });
      }
    }
  }

  async create(input: CustomProfileInput & { id?: string }): Promise<MusicQualityProfile> {
    this.validate(input);
    const existingName = await this.deps.db.raw.get<Row>(`SELECT id FROM music_quality_profiles WHERE lower(name) = lower(?)`, [input.name.trim()]);
    if (existingName && existingName.id !== input.id) {
      throw new WhydahError("music_profile_exists", "A custom profile with that name already exists.", { status: 409 });
    }
    const id = input.id ?? ulid();
    const now = Date.now();
    await this.deps.db.raw.run(
      `INSERT INTO music_quality_profiles (id, name, codec, bitrate_kbps, compression_level, vbr, require_lossless, keep_original, created_at, updated_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, codec = excluded.codec, bitrate_kbps = excluded.bitrate_kbps,
         compression_level = excluded.compression_level, vbr = excluded.vbr, require_lossless = excluded.require_lossless,
         keep_original = excluded.keep_original, updated_at = excluded.updated_at`,
      [
        id,
        input.name.trim(),
        input.codec,
        input.codec === "original" || input.codec === "flac" ? null : input.bitrateKbps ?? null,
        input.codec === "flac" ? input.compressionLevel ?? 8 : null,
        input.vbr ? 1 : 0,
        input.requireLossless ? 1 : 0,
        input.keepOriginal ? 1 : 0,
        now,
        now,
      ],
    );
    return (await this.find(`custom-${id}`))!;
  }

  async remove(key: string): Promise<{ deleted: boolean; id: string | null }> {
    const profile = await this.find(key);
    if (!profile) return { deleted: false, id: null };
    if (profile.builtin) throw new WhydahError("music_profile_builtin", "Builtin profiles cannot be deleted.", { status: 400 });
    await this.deps.db.raw.run(`DELETE FROM music_quality_profiles WHERE id = ?`, [profile.id]);
    return { deleted: true, id: profile.id ?? null };
  }
}
