import type { ParsedRelease } from "../release/types.js";
import { resolveQuality, type QualityDefinition } from "./definitions.js";

/**
 * Custom format engine. A custom format is a spec tree evaluated against a
 * parsed release. Specs are data (stored as JSON) so users can create them
 * without code; built-ins ship as seed data.
 */
export type FormatSpec =
  | { kind: "releaseTitle"; pattern: string; negate?: boolean }
  | { kind: "releaseGroup"; groups: string[]; negate?: boolean }
  | { kind: "resolution"; values: number[]; negate?: boolean }
  | { kind: "source"; values: string[]; negate?: boolean }
  | { kind: "videoCodec"; values: string[]; negate?: boolean }
  | { kind: "audioCodec"; values: string[]; negate?: boolean }
  | { kind: "audioChannels"; values: string[]; negate?: boolean }
  | { kind: "hdr"; values: string[]; negate?: boolean }
  | { kind: "language"; languages: string[]; negate?: boolean }
  | { kind: "subtitleLanguage"; languages: string[]; negate?: boolean }
  | { kind: "dualAudio"; expected: boolean }
  | { kind: "multiAudio"; expected: boolean }
  | { kind: "uncensored"; expected: boolean }
  | { kind: "edition"; values: string[]; negate?: boolean }
  | { kind: "size"; minBytes?: number; maxBytes?: number }
  | { kind: "quality"; qualityIds: number[]; negate?: boolean }
  | { kind: "indexerFlag"; flag: string; negate?: boolean }
  | { kind: "all"; specs: FormatSpec[] }
  | { kind: "any"; specs: FormatSpec[] }
  | { kind: "none"; specs: FormatSpec[] };

export interface CustomFormat {
  id: string;
  name: string;
  includeWhen: FormatSpec;
  excludeWhen?: FormatSpec | null;
  scoreDefault: number;
}

export interface SpecResult {
  ok: boolean;
  label: string;
  detail?: string;
}

function regex(pattern: string): RegExp | null {
  try {
    return new RegExp(pattern, "i");
  } catch {
    return null;
  }
}

export function evaluateSpec(
  spec: FormatSpec,
  release: ParsedRelease,
  ctx: { qualities?: QualityDefinition[] } = {},
): SpecResult {
  const neg = "negate" in spec && spec.negate === true;
  const finish = (ok: boolean, label: string, detail?: string): SpecResult => ({
    ok: neg ? !ok : ok,
    label: neg ? `NOT ${label}` : label,
    detail,
  });
  switch (spec.kind) {
    case "releaseTitle": {
      const re = regex(spec.pattern);
      return finish(re ? re.test(release.title) : false, `title ~ /${spec.pattern}/`);
    }
    case "releaseGroup":
      return finish(
        !!release.releaseGroup && spec.groups.some((g) => g.toLowerCase() === release.releaseGroup!.toLowerCase()),
        `group ∈ [${spec.groups.join(", ")}]`,
        release.releaseGroup,
      );
    case "resolution":
      return finish(spec.values.includes(release.resolution), `resolution ∈ [${spec.values.join(",")}]`, String(release.resolution));
    case "source":
      return finish(spec.values.includes(release.source), `source ∈ [${spec.values.join(",")}]`, release.source);
    case "videoCodec":
      return finish(spec.values.includes(release.videoCodec), `video ∈ [${spec.values.join(",")}]`, release.videoCodec);
    case "audioCodec":
      return finish(spec.values.includes(release.audioCodec), `audio ∈ [${spec.values.join(",")}]`, release.audioCodec);
    case "audioChannels":
      return finish(
        !!release.audioChannels && spec.values.includes(release.audioChannels),
        `channels ∈ [${spec.values.join(",")}]`,
        release.audioChannels,
      );
    case "hdr":
      return finish(spec.values.includes(release.hdr), `hdr ∈ [${spec.values.join(",")}]`, release.hdr);
    case "language": {
      const langs = release.audioLanguages.map((l) => l.language);
      return finish(
        spec.languages.some((l) => langs.includes(l)),
        `audio language ∈ [${spec.languages.join(",")}]`,
        langs.join(","),
      );
    }
    case "subtitleLanguage":
      return finish(
        spec.languages.some((l) => release.subtitleLanguages.includes(l)),
        `subtitle language ∈ [${spec.languages.join(",")}]`,
        release.subtitleLanguages.join(","),
      );
    case "dualAudio":
      return finish(release.isDualAudio === spec.expected, `dual audio = ${spec.expected}`);
    case "multiAudio":
      return finish(release.isMultiAudio === spec.expected, `multi audio = ${spec.expected}`);
    case "uncensored":
      return finish(!!release.isUncensored === spec.expected, `uncensored = ${spec.expected}`);
    case "edition":
      return finish(
        !!release.edition && spec.values.some((v) => v.toLowerCase() === release.edition!.toLowerCase()),
        `edition ∈ [${spec.values.join(",")}]`,
        release.edition,
      );
    case "size": {
      const ok =
        (spec.minBytes === undefined || release.sizeBytes >= spec.minBytes) &&
        (spec.maxBytes === undefined || release.sizeBytes <= spec.maxBytes);
      return finish(ok, `size within [${spec.minBytes ?? 0}, ${spec.maxBytes ?? "∞"}]`, String(release.sizeBytes));
    }
    case "quality": {
      const q = resolveQuality(release, ctx.qualities);
      return finish(spec.qualityIds.includes(q.id), `quality ∈ [${spec.qualityIds.join(",")}]`, q.name);
    }
    case "indexerFlag":
      return finish((release.indexerFlags ?? []).includes(spec.flag), `flag ${spec.flag}`);
    case "all":
    case "any":
    case "none": {
      const results = spec.specs.map((s) => evaluateSpec(s, release, ctx));
      const ok =
        spec.kind === "all"
          ? results.every((r) => r.ok)
          : spec.kind === "any"
            ? results.some((r) => r.ok)
            : results.every((r) => !r.ok);
      return {
        ok: neg ? !ok : ok,
        label: `${spec.kind.toUpperCase()}(${results.map((r) => r.label).join(", ")})`,
      };
    }
    default:
      return { ok: false, label: "unknown spec" };
  }
}

export interface FormatEvaluation {
  formatId: string;
  name: string;
  matched: boolean;
  score: number;
  include: SpecResult;
  exclude?: SpecResult;
}

export function evaluateCustomFormat(
  format: CustomFormat,
  release: ParsedRelease,
  ctx: { qualities?: QualityDefinition[]; scoreOverride?: number } = {},
): FormatEvaluation {
  const include = evaluateSpec(format.includeWhen, release, ctx);
  const exclude = format.excludeWhen ? evaluateSpec(format.excludeWhen, release, ctx) : undefined;
  const matched = include.ok && !(exclude?.ok ?? false);
  const score = ctx.scoreOverride ?? format.scoreDefault;
  return { formatId: format.id, name: format.name, matched, score: matched ? score : 0, include, exclude };
}

export function evaluateAllFormats(
  formats: CustomFormat[],
  release: ParsedRelease,
  scores: Record<string, number> = {},
  ctx: { qualities?: QualityDefinition[] } = {},
): FormatEvaluation[] {
  return formats.map((f) => evaluateCustomFormat(f, release, { ...ctx, scoreOverride: scores[f.id] }));
}

/**
 * Built-in custom formats seeded on first run. Keys are stable so profiles can
 * reference them before the user renames anything.
 */
export const BUILTIN_CUSTOM_FORMATS: (Omit<CustomFormat, "id"> & { builtinKey: string })[] = [
  {
    builtinKey: "dual-audio",
    name: "Dual Audio",
    includeWhen: { kind: "dualAudio", expected: true },
    scoreDefault: 50,
  },
  {
    builtinKey: "english-dub",
    name: "English Dub",
    includeWhen: { kind: "language", languages: ["en"] },
    excludeWhen: { kind: "dualAudio", expected: true },
    scoreDefault: 40,
  },
  {
    builtinKey: "japanese-audio",
    name: "Japanese Audio",
    includeWhen: { kind: "language", languages: ["ja"] },
    scoreDefault: 0,
  },
  {
    builtinKey: "uncensored",
    name: "Uncensored",
    includeWhen: { kind: "uncensored", expected: true },
    scoreDefault: 25,
  },
  {
    builtinKey: "x265",
    name: "HEVC / x265",
    includeWhen: { kind: "videoCodec", values: ["x265"] },
    scoreDefault: 20,
  },
  {
    builtinKey: "x264",
    name: "AVC / x264",
    includeWhen: { kind: "videoCodec", values: ["x264"] },
    scoreDefault: 0,
  },
  {
    builtinKey: "dolby-vision",
    name: "Dolby Vision",
    includeWhen: { kind: "hdr", values: ["dolby_vision"] },
    scoreDefault: 30,
  },
  {
    builtinKey: "hdr10",
    name: "HDR10",
    includeWhen: { kind: "hdr", values: ["hdr10", "hdr10_plus"] },
    scoreDefault: 20,
  },
  {
    builtinKey: "atmos",
    name: "Atmos / TrueHD",
    includeWhen: { kind: "audioCodec", values: ["truehd"] },
    scoreDefault: 15,
  },
  {
    builtinKey: "multi-audio",
    name: "Multi Audio",
    includeWhen: { kind: "multiAudio", expected: true },
    scoreDefault: 10,
  },
  {
    builtinKey: "remux",
    name: "Remux",
    includeWhen: { kind: "source", values: ["remux"] },
    scoreDefault: 35,
  },
  {
    builtinKey: "season-batch",
    name: "Season Pack",
    includeWhen: { kind: "releaseTitle", pattern: "\\b(complete|batch|S\\d{2})\\b" },
    scoreDefault: 5,
  },
];
