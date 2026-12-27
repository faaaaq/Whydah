import type { AudioCodec, AudioLanguageEvidence, HdrFormat, MediaType, ParsedRelease, Resolution, Source, VideoCodec, } from "./types.js";

const GROUP_PATTERNS: { group: string; audio: "dual" | "dub" | "jap" }[] = [{ group: "horriblesubs", audio: "jap" }, { group: "subsplease", audio: "jap" }, { group: "erai-raws", audio: "jap" }, { group: "judas", audio: "jap" }, { group: "ember", audio: "dual" }, { group: "dub", audio: "dub" }, { group: "kwg", audio: "dual" }, { group: "ntb", audio: "dual" }, { group: "utw", audio: "jap" }, { group: "commie", audio: "jap" }];
const DUAL_AUDIO_HINT = /\bdual[\s._+/-]?audio\b|\bdualaudio\b|\[dual\]|\(dual\)/i;
const MULTI_AUDIO_HINT = /\bmulti[\s._-]?audio\b|\bmulti\b(?![\s._-]?sub)/i;
const SUBS_HINT = /\bsub(?:s|bed|title[sd]?)?\b|\beng(?:lish)?[\s._-]?subs?\b|\besub/i;
const TAG_KEYWORDS = /^(?:dual[\s._-]?audio|multi[\s._-]?audio|uncensored|censored|batch|complete|proper|repack|uncut|unc|subs?|multi|hdr|dv|10-?bit|8-?bit|bd|web|eng|jpn|jap|en|ja|opus|aac|flac|hevc|x26[45]|av1)$/i;
const UNCENSORED = /\buncensored\b|\buncut\b|\bunrated\b/i;
const CENSORED = /\bcensored\b/i;
const VIDEO_EXT = /\.(mkv|mp4|avi|m4v|mov|ts|m2ts|webm|wmv|mpg|mpeg|flv|iso|vob)$/i;
export interface ParseContext { knownTitles?: string[]; mediaType?: MediaType; anime?: boolean; }

export function parseReleaseName(rawName: string, ctx: ParseContext = {}): ParsedRelease {
  let name = rawName;
  if (rawName.includes("\\") || rawName.startsWith("/") || /^[A-Za-z]:[\\/]/.test(rawName) || (rawName.includes("/") && VIDEO_EXT.test(rawName))) { name = rawName.split(/[/\\]/).pop() ?? rawName; }
  name = name.replace(VIDEO_EXT, "");
  const original = name;
  const fansub = name.match(/^\[([^\]]+)\]\s*(.+)$/);
  let releaseGroup: string | undefined;
  let body = name;
  if (fansub) {
    releaseGroup = fansub[1]!.trim(); body = fansub[2]!.trim();
    const trailingGroup = body.match(/\[([^\]]+)\]\s*$/);
    if (trailingGroup && trailingGroup[1]!.length < 24 && !/^\d/.test(trailingGroup[1]!) && !TAG_KEYWORDS.test(trailingGroup[1]!)) { body = body.slice(0, trailingGroup.index).trim(); }
  }
  const brackets = [...body.matchAll(/\[([^\]]+)\]/g)].map((m) => m[1]!);
  const tagsText = brackets.join(" ");
  const { season, episodes, absolute, isSeasonPack, isCompleteSeries, daily } = extractEpisodes(body);
  const { title, year } = extractTitle(body, { season, episodes, absolute, knownTitles: ctx.knownTitles });
  const haystack = `${body} ${tagsText}`;
  const resolution = detectResolution(haystack); const source = detectSource(haystack); const videoCodec = detectVideoCodec(haystack);
  const { audioCodec, audioChannels } = detectAudio(haystack); const hdr = detectHdr(haystack); const edition = detectEdition(haystack);
  const isProper = /\bproper\b/i.test(haystack); const isRepack = /\brepack\b/i.test(haystack); const isReal = /\breal\b/i.test(haystack); const isRemux = /\bremux\b/i.test(haystack);
  const container = (rawName.match(VIDEO_EXT)?.[1] ?? detectContainer(haystack))?.toLowerCase();
  const isDualAudio = DUAL_AUDIO_HINT.test(haystack); const isMultiAudio = MULTI_AUDIO_HINT.test(haystack);
  const audioLanguages = detectAudioLanguages(haystack, releaseGroup, isDualAudio, isMultiAudio); const subtitleLanguages = detectSubtitleLanguages(haystack);
  const isBatch = isSeasonPack || /\bbatch\b/i.test(haystack);
  const mediaType: MediaType = ctx.anime || ctx.mediaType === "anime" ? "anime" : (ctx.mediaType ?? "series");
  const resolvedType: MediaType = !season && episodes.length === 0 && absolute.length === 0 && !isBatch ? ctx.mediaType === "anime" ? "anime" : "movie" : mediaType;
  if (!releaseGroup) releaseGroup = detectSceneGroup(body);
  return {
    title: original, cleanTitle: title, year, mediaType: resolvedType, season, episodes, absoluteEpisodes: absolute,
    isSeasonPack: isSeasonPack || (isCompleteSeries && resolvedType !== "movie"), isBatch: isBatch && !isSeasonPack, isCompleteSeries, edition, resolution, source, videoCodec, audioCodec, audioChannels, hdr,
    isRemux, isProper, isRepack, isReal, isUncensored: UNCENSORED.test(haystack) || undefined, isCensored: CENSORED.test(haystack) || undefined, isDualAudio, isMultiAudio, audioLanguages, subtitleLanguages, releaseGroup, container,
    sizeBytes: 0, freeleech: false, ...(daily ? { attributes: { daily: "1" } } : {}),
  };
}
interface EpisodeInfo { season?: number; episodes: number[]; absolute: number[]; isSeasonPack: boolean; isCompleteSeries: boolean; daily?: boolean; }
export function extractEpisodes(body: string): EpisodeInfo {
  const result: EpisodeInfo = { episodes: [], absolute: [], isSeasonPack: false, isCompleteSeries: false };
  const sxe = body.match(/[Ss](\d{1,2})[Ee](\d{1,3})((?:[-–]?[Ee]?\d{1,3})*)/);
  if (sxe) {
    result.season = Number(sxe[1]); const first = Number(sxe[2]); result.episodes.push(first);
    const rest = sxe[3] ?? ""; const range = rest.match(/^[-–](?:[Ee])?(\d{1,3})/);
    if (range) { const end = Number(range[1]); for (let e = first + 1; e <= end && e - first < 100; e++) result.episodes.push(e); }
    else { for (const p of rest.match(/\d{1,3}/g) ?? []) { const n = Number(p); if (Number.isFinite(n) && n !== first) result.episodes.push(n); } }
    return result;
  }
  const nxn = body.match(/\b(\d{1,2})[xX](\d{1,3})(?:[-–](\d{1,2})[xX](\d{1,3}))?/);
  if (nxn) {
    result.season = Number(nxn[1]); const a = Number(nxn[2]); result.episodes.push(a);
    if (nxn[3] && nxn[4]) { const end = Number(nxn[4]); for (let e = a + 1; e <= end && e - a < 50; e++) result.episodes.push(e); }
    return result;
  }
  const ordinalSeason = body.match(/\b(\d{1,2})(?:st|nd|rd|th)\s+season\s*[-–:]\s*(\d{1,4})\b/i);
  if (ordinalSeason) { result.season = Number(ordinalSeason[1]); result.episodes.push(Number(ordinalSeason[2])); return result; }
  const seasonWithEpisode = body.match(/\bseason\s*(\d{1,2})\s*(?:[-–:]\s*|episode\s*)(\d{1,4})\b/i);
  if (seasonWithEpisode) { result.season = Number(seasonWithEpisode[1]); result.episodes.push(Number(seasonWithEpisode[2])); return result; }
  const seasonOnly = body.match(/\b(?:season|series)[\s._]+(\d{1,2})\b/i);
  if (seasonOnly) { result.season = Number(seasonOnly[1]); result.isSeasonPack = true; result.isCompleteSeries = /\bcomplete\b/i.test(body); return result; }
  const sxx = body.match(/\bS(\d{2})\b(?![\d])/);
  if (sxx) { result.season = Number(sxx[1]); result.isSeasonPack = true; result.isCompleteSeries = /\bcomplete\b/i.test(body); return result; }
  const daily = body.match(/\b(19|20)\d{2}[.\s-]\d{2}[.\s-]\d{2}\b/);
  if (daily) { result.daily = true; const d = new Date(daily[0].replace(/[.\s]/g, "-")); if (!Number.isNaN(d.getTime())) { result.season = d.getFullYear(); result.episodes = [monthDayOrdinal(d)]; } return result; }
  const absDash = body.match(/\s-\s(\d{1,4})(?:v\d)?(?:\s|\[|$)/);
  if (absDash) { const n = Number(absDash[1]); result.absolute.push(n); result.episodes.push(n); return result; }
  const bracketEp = body.match(/\[(\d{1,4})(?:v\d)?\]/);
  if (bracketEp && !/\d{3,4}p/i.test(bracketEp[1]!)) { const n = Number(bracketEp[1]); if (n > 0 && n < 2000) { result.absolute.push(n); result.episodes.push(n); return result; } }
  const trailing = body.match(/\s(\d{1,3})(?:v\d)?\s*(?:\[|\(|$)/);
  if (trailing) { const n = Number(trailing[1]); if (n > 0 && n < 1000) { result.absolute.push(n); result.episodes.push(n); } }
  return result;
}
function monthDayOrdinal(d: Date): number { const start = Date.UTC(d.getUTCFullYear(), 0, 1); return Math.floor((d.getTime() - start) / 86_400_000) + 1; }
const QUALITY_STOPWORDS = /(?:^|[\s.\-_])(?:\d{3,4}p|4k|uhd|2160p|1080p|720p|480p|bluray|blu-ray|bdrip|brrip|webrip|web-dl|webdl|web|hdtv|dvdrip|dvd|remux|hdcam|cam|telesync|ts|x264|x265|h264|h265|hevc|avc|av1|xvid|aac|ac3|eac3|dts(?:-hd)?|truehd|atmos|flac|opus|mp3|ddp?5[.\s]?1|5[.\s]1|7[.\s]1|2[.\s]0|hdr10\+?|hdr|dv|dolby[.\s]vision|proper|repack|real|extended|unrated|directors?[.\s]cut|imax|remastered|uncensored|multi|dual[.\s]?audio|eng(?:lish)?[.\s]?dub|subs?|hardsub|softsub)(?=[\s.\-_\[\(]|$)/i;
const TRAILING_TECH = /\b(?:bluray|blu-ray|bdrip|brrip|webrip|web-dl|webdl|web|hdtv|dvdrip|remux|hdcam|x264|x265|h264|h265|hevc|avc|aac|ac3|eac3|dts(?:-hd)?|truehd|atmos|flac|opus|proper|repack|real|complete|batch|uncensored|multi|dual)\b/i;
function stripYear(t: string): { title: string; year?: number } {
  const matches = [...t.matchAll(/(?:^|[\s._(\[])((?:19|20)\d{2})(?=$|[\s._)\]])/g)];
  const last = matches.at(-1);
  if (!last || last.index === undefined) return { title: t };
  const rest = t.slice(last.index + last[0].length);
  if (TRAILING_TECH.test(rest) || rest.trim() === "") { return { title: t.slice(0, last.index), year: Number(last[1]) }; }
  return { title: t };
}
export function extractTitle(body: string, info: { season?: number; episodes: number[]; absolute: number[]; knownTitles?: string[] }): { title: string; year?: number } {
  if (info.knownTitles?.length) {
    const lower = body.toLowerCase().replace(/[._]/g, " ");
    const match = [...info.knownTitles].sort((a, b) => b.length - a.length).find((t) => {
      const needle = t.toLowerCase(); const idx = lower.indexOf(needle);
      if (idx < 0) return false;
      const before = lower.slice(0, idx).trim();
      return before === "" || /^[\s\-–—|:()[\]{}]+$/.test(before);
    });
    if (match) {
      const idx = lower.indexOf(match.toLowerCase()); const after = body.slice(idx + match.length);
      const year = after.match(/^(?:[\s.\-(\[]*)((?:19|20)\d{2})/)?.[1];
      return { title: match, year: year ? Number(year) : undefined };
    }
  }
  let t = body;
  const qm = t.match(QUALITY_STOPWORDS);
  if (qm && (qm.index ?? 0) > 0) t = t.slice(0, qm.index);
  t = t.replace(/[Ss]\d{1,2}[Ee]\d{1,3}(?:[-–]?[Ee]?\d{1,3})*/g, " ").replace(/\b\d{1,2}[xX]\d{1,3}\b/g, " ").replace(/\b(?:season|series)\s*\d{1,2}\b/gi, " ").replace(/\bS\d{2}\b(?!\d)/g, " ").replace(/\b(?:19|20)\d{2}[.\s-]\d{2}[.\s-]\d{2}\b/g, " ").replace(/\s-\s\d{1,4}(?:v\d)?\b.*$/, " ").replace(/\s\d{1,3}(?:v\d)?\s*$/, " ");
  const { title: tWithoutYear, year } = stripYear(t);
  t = tWithoutYear;
  const title = t.replace(/[._]/g, " ").replace(/[\[\](){}]/g, " ").replace(/\s{2,}/g, " ").trim();
  return { title: title || body.trim(), year };
}
export function detectResolution(text: string): Resolution {
  const t = text.replace(/[\[\](){}]/g, " ");
  if (/\b(?:2160p|4k|uhd)\b/i.test(t)) return 2160;
  if (/\b1080[pi]\b/i.test(t)) return 1080;
  if (/\b720p\b/i.test(t)) return 720;
  if (/\b(?:480p|576p|dvd)\b/i.test(t)) return 480;
  return 0;
}
export function detectSource(text: string): Source {
  if (/\bremux\b/i.test(text)) return "remux";
  if (/\bblu-?ray\b|\bbdrip\b|\bbrrip\b|\bbd(?:25|50)\b|\bbdmv\b/i.test(text)) return "bluray";
  if (/\bweb-?dl\b/i.test(text)) return "webdl";
  if (/\bweb-?rip\b/i.test(text)) return "webrip";
  if (/\b(?:hd|sd)tv\b|\bhdtv\b/i.test(text)) return "hdtv";
  if (/\bdvd(?:rip)?\b/i.test(text)) return "dvd";
  if (/\b(?:hdcam|cam|telesync|hdts|\bts\b)\b/i.test(text)) return "telesync";
  return "unknown";
}
export function detectVideoCodec(text: string): VideoCodec {
  if (/\b(?:x265|h\.?265|hevc)\b/i.test(text)) return "x265";
  if (/\b(?:x264|h\.?264|avc)\b/i.test(text)) return "x264";
  if (/\bav1\b/i.test(text)) return "av1";
  if (/\bxvid\b/i.test(text)) return "xvid";
  if (/\bmpeg-?2\b/i.test(text)) return "mpeg2";
  if (/\bvc-?1\b/i.test(text)) return "vc1";
  return "unknown";
}
export function detectAudio(text: string): { audioCodec: AudioCodec; audioChannels?: string } {
  let codec: AudioCodec = "unknown";
  if (/\btruehd\b/i.test(text)) codec = "truehd";
  else if (/\bdts-?hd\b/i.test(text)) codec = "dts-hd";
  else if (/\bdts\b/i.test(text)) codec = "dts";
  else if (/\b(?:e-?ac-?3|dd\+|ddp\d?(?:\.\d)?)\b/i.test(text)) codec = "eac3";
  else if (/\b(?:ac-?3|dd5\.1|dd\b)/i.test(text)) codec = "ac3";
  else if (/\bflac\b/i.test(text)) codec = "flac";
  else if (/\baac\b/i.test(text)) codec = "aac";
  else if (/\bopus\b/i.test(text)) codec = "opus";
  else if (/\bmp3\b/i.test(text)) codec = "mp3";
  else if (/\b(?:pcm|lpcm)\b/i.test(text)) codec = "pcm";
  const channels = text.match(/\b(7\.1|5\.1|2\.0|1\.0)\b/)?.[1];
  return { audioCodec: codec, audioChannels: channels };
}
export function detectHdr(text: string): HdrFormat {
  if (/\bdolby[.\s]?vision\b|\bDoVi\b|\bDV\b/.test(text)) return "dolby_vision";
  if (/\bhdr10\+\b|\bhdr10plus\b/i.test(text)) return "hdr10_plus";
  if (/\bhdr10\b/i.test(text)) return "hdr10";
  if (/\bhdr\b/i.test(text)) return "hdr10";
  if (/\bhlg\b/i.test(text)) return "hlg";
  return "sdr";
}
function detectEdition(text: string): string | undefined {
  const patterns: [RegExp, string][] = [
    [/\bdirector'?s?[.\s-]?cut\b/i, "Directors Cut"], [/\bextended(?:[.\s-]?(?:cut|edition))?\b/i, "Extended"], [/\bunrated\b/i, "Unrated"], [/\btheatrical\b/i, "Theatrical"], [/\bimax\b/i, "IMAX"],
    [/\bremastered\b/i, "Remastered"], [/\bcriterion\b/i, "Criterion"], [/\bspecial[.\s-]?edition\b/i, "Special Edition"], [/\bcollector'?s?[.\s-]?edition\b/i, "Collectors Edition"], [/\bfinal[.\s-]?cut\b/i, "Final Cut"],
  ];
  for (const [re, label] of patterns) if (re.test(text)) return label;
  return undefined;
}
function detectContainer(text: string): string | undefined { const m = text.match(/\b(mkv|mp4|avi|m4v|mov|ts)\b/i); return m?.[1]; }
function detectSceneGroup(body: string): string | undefined {
  const m = body.trim().match(/-([A-Za-z0-9@._]+)$/);
  if (!m) return undefined;
  const candidate = m[1]!;
  if (/^\d/.test(candidate)) return undefined;
  if (QUALITY_STOPWORDS.test(`-${candidate}`)) return undefined;
  return candidate;
}
const LANGUAGE_NAMES: [string, RegExp][] = [
  ["en", /\benglish\b/i], ["ja", /\bjapanese\b/i], ["es", /\bspanish\b|\bespanol\b|español|\bcastellano\b/i], ["fr", /\bfrench\b|français|francais/i], ["de", /\bgerman\b|\bdeutsch\b/i], ["it", /\bitalian\b|\bitaliano\b/i],
  ["pt", /\bportuguese\b|português|portugues/i], ["ru", /\brussian\b|русский/i], ["ar", /\barabic\b|العربية/i], ["fi", /\bfinnish\b|\bsuomi\b/i], ["sv", /\bswedish\b|\bsvenska\b/i], ["no", /\bnorwegian\b|\bnorsk\b/i],
  ["da", /\bdanish\b|\bdansk\b/i], ["nl", /\bdutch\b|\bnederlands\b/i], ["pl", /\bpolish\b|\bpolski\b/i], ["tr", /\bturkish\b|türkçe|turkce/i], ["ko", /\bkorean\b|한국어/i], ["zh", /\bchinese\b|\bmandarin\b|\bcantonese\b|中文/i],
  ["cs", /\bczech\b/i], ["hu", /\bhungarian\b|\bmagyar\b/i], ["he", /\bhebrew\b/i], ["el", /\bgreek\b/i], ["ro", /\bromanian\b/i], ["id", /\bindonesian\b/i], ["th", /\bthai\b/i], ["vi", /\bvietnamese\b/i], ["uk", /\bukrainian\b/i], ["hr", /\bcroatian\b/i], ["ms", /\bmalay\b/i], ["fil", /\bfilipino\b/i],
];
const LANGUAGE_CODES: Record<string, string> = { ENG: "en", JAP: "ja", JPN: "ja", SPA: "es", ESP: "es", FRE: "fr", FRA: "fr", GER: "de", DEU: "de", ITA: "it", POR: "pt", PTBR: "pt", "PT-BR": "pt", RUS: "ru", ARA: "ar", FIN: "fi", SWE: "sv", NOR: "no", NOB: "no", DAN: "da", DUT: "nl", NLD: "nl", POL: "pl", TUR: "tr", KOR: "ko", CHI: "zh", ZHO: "zh", CZE: "cs", HUN: "hu", HEB: "he", GRE: "el", RUM: "ro", IND: "id", THA: "th", VIE: "vi", UKR: "uk", HRV: "hr", MAY: "ms", FIL: "fil" };
function stripSubtitleText(text: string): string {
  let out = text.split(/multiple[ ._-]?subtitle/i)[0] ?? text;
  out = out.replace(/\b(?:eng(?:lish)?[ ._-]?)?subs?\s*[/+-]\s*(dub(?:bed|s)?)\b/gi, "$1");
  out = out.replace(/\b(?:[A-Za-zÀ-ÿ]+\s*[/,+-]\s*){1,}[A-Za-zÀ-ÿ]+\s+(?:subs?|subtitles?)\b/gi, " ");
  out = out.replace(/\b(?:english|spanish|french|german|italian|portuguese|russian|arabic|finnish|swedish|norwegian|danish|dutch|polish|turkish|korean|chinese|japanese|multi)\s+(?:subs?|subtitles?)\b/gi, " ");
  const replacer = (full: string, inner: string): string => { if (!/\bsub(?:s|titles?|bed)?\b/i.test(inner)) return full; if (/\b(?:dub(?:bed|s)?|funi[ ._-]?dub|e-?dub)\b/i.test(inner)) return full; return " "; };
  out = out.replace(/\[([^\]]*)\]/g, replacer).replace(/\(([^)]*)\)/g, replacer);
  out = out.replace(/\bsub(?:s|titles?|bed)?\b[^.;)\]]*/gi, " ");
  return out.replace(/\b(?:eng(?:lish)?[.\s-]?subs?|multi[.\s-]?subs?|subs?|subtitles?|subbed|hardsubs?|softsubs?)\b/gi, " ");
}
function audioTokens(text: string): string[] { return text.split(/[\s,+/|()[\]{} .]+/).filter(Boolean).flatMap((token) => (token.toUpperCase() === "PT-BR" ? [token] : token.split("-"))).filter(Boolean); }
function explicitAudioLanguages(text: string): string[] {
  const found = new Set<string>();
  for (const [code, pattern] of LANGUAGE_NAMES) if (pattern.test(text)) found.add(code);
  for (const token of audioTokens(text)) { if (token === token.toUpperCase() && LANGUAGE_CODES[token]) found.add(LANGUAGE_CODES[token]!); }
  for (const segment of text.matchAll(/\[[^\]]*\]|\([^)]*\)/g)) {
    const codes = new Set<string>();
    for (const token of audioTokens(segment[0])) { const code = LANGUAGE_CODES[token.toUpperCase()]; if (code) codes.add(code); }
    if (codes.size >= 2) for (const code of codes) found.add(code);
  }
  return [...found];
}
export function detectAudioLanguages(text: string, group: string | undefined, dualAudio: boolean, multiAudio: boolean): AudioLanguageEvidence[] {
  const out: AudioLanguageEvidence[] = [];
  const audioText = stripSubtitleText(text);
  const explicit = explicitAudioLanguages(audioText);
  const langs = new Set(explicit);
  const pair = audioText.match(/(?:\beng(?:lish)?\b|\bjap(?:anese)?\b|\bjpn\b)\s*[.,/+&_-]\s*(?:\beng(?:lish)?\b|\bjap(?:anese)?\b|\bjpn\b)/i);
  if (pair) { if (/\beng/i.test(pair[0])) langs.add("en"); if (/\bjap|\bjpn/i.test(pair[0])) langs.add("ja"); }
  const explicitEnglishDub = /\beng(?:lish)?[.\s-]?(?:dub(?:bed|s)?|audio)\b|\bfuni[ ._-]?dub\b|\be-?dub\b/i.test(audioText);
  const genericDub = /\bdub(?:bed|s)?\b/i.test(audioText);
  const other = [...langs].filter((lang) => lang !== "en" && lang !== "ja");
  const add = (language: string, detail: string) => { if (!out.some((e) => e.language === language)) { out.push({ language, source: "title", confidence: "likely", detail }); } };
  if (dualAudio) {
    if (langs.size === 0) { add("en", "Dual audio tag"); add("ja", "Dual audio tag"); }
    else { for (const language of langs) add(language, "Explicit dual-audio language"); }
  } else if (explicitEnglishDub || langs.has("en")) {
    if (!langs.has("en")) add("en", "English dub tag");
    for (const language of langs) add(language, language === "en" ? "English audio tag" : "Explicit audio language");
  } else if (genericDub && other.length === 0) { add("en", "English dub tag"); }
  else if (langs.size > 0) { for (const language of langs) add(language, "Explicit audio language"); }
  else if (multiAudio) { add("multi", "Multi-audio tag"); }
  if (out.length === 0 && group) {
    const table = GROUP_PATTERNS.find((g) => g.group === group.toLowerCase());
    if (table?.audio === "dub") add("en", `Group ${group} releases dubs`);
    else if (table?.audio === "jap") add("ja", `Group ${group} releases subs`);
    else if (table?.audio === "dual") { add("en", `Group ${group} dual audio`); add("ja", `Group ${group} dual audio`); }
  }
  if (out.length === 0) out.push({ language: "unknown", source: "title", confidence: "unknown" });
  return out;
}
export function detectSubtitleLanguages(text: string): string[] {
  const langs = new Set<string>();
  if (/\b(?:eng(?:lish)?[.\s-]?subs?|esubs?|softsubs?|subbed|hardsubs?|subs?)\b/i.test(text)) langs.add("en");
  if (/\b(?:multi[.\s-]?subs?|multisub)\b/i.test(text)) { langs.add("en"); langs.add("multi"); }
  if (langs.size === 0 && /\[[A-Za-z0-9@.]+\]/.test(text)) langs.add("en");
  if (SUBS_HINT.test(text) && langs.size === 0) langs.add("en");
  return [...langs];
}
export function qualityLabel(release: Pick<ParsedRelease, "resolution" | "source" | "hdr" | "isRemux" | "videoCodec">): string {
  const parts: string[] = [];
  if (release.resolution) parts.push(`${release.resolution}p`);
  if (release.isRemux) parts.push("REMUX");
  else if (release.source !== "unknown") parts.push(release.source.toUpperCase());
  if (release.hdr !== "sdr") parts.push(release.hdr.replace(/_/g, " ").toUpperCase());
  if (release.videoCodec !== "unknown") parts.push(release.videoCodec.toUpperCase());
  return parts.join(" ") || "Unknown";
}
