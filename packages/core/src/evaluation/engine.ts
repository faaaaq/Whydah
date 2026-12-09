import type { MediaType, ParsedRelease } from "../release/types.js";
import { evaluateAllFormats, type CustomFormat } from "../quality/customFormats.js";
import { isUpgrade, type QualityProfile } from "../quality/profiles.js";
import { resolveQuality, type QualityDefinition } from "../quality/definitions.js";
import { matchEpisodes, matchTitle, type EpisodeTarget, type TitleTarget } from "./matcher.js";
import { evaluateAudioPolicy, type AudioPolicy } from "./audioPolicy.js";

/**
 * Centralized release evaluation engine (spec §18/§20).
 *
 * One pipeline serves movies, series, anime, announcements and automation:
 *  1. Hard rejects (title, episode, group blocklist, required/ignored terms, age, size, indexer scope)
 *  2. Profile checks (quality allowed, size limits, min custom-format score)
 *  3. Audio policy (anime especially) with confidence
 *  4. Custom format scoring
 *  5. Upgrade eligibility vs. existing file
 * Every step produces a `DecisionReason`, so the result is fully explainable and
 * can be replayed in the debugger without grabbing anything.
 */

export type ReasonStatus = "pass" | "fail" | "info" | "skip";

export interface DecisionReason {
  rule: string;
  status: ReasonStatus;
  detail: string;
  scoreDelta?: number;
}

export interface ReleaseCandidate {
  release: ParsedRelease;
  indexerId?: string;
  indexerPriority?: number;
  ageDays?: number;
  blocked?: boolean;
  blockReason?: string;
}

export interface ExistingFile {
  qualityRank: number;
  formatScore: number;
  qualityId?: number;
}

export interface EvaluationInput {
  candidate: ReleaseCandidate;
  mediaType: MediaType;
  /** Movie: title target. Series/anime: title target plus episode target. */
  title: TitleTarget;
  episodes?: EpisodeTarget;
  profile: QualityProfile;
  customFormats: CustomFormat[];
  qualities?: QualityDefinition[];
  releaseProfile?: {
    requiredTerms?: string[];
    ignoredTerms?: string[];
    preferredGroups?: string[];
    blockedGroups?: string[];
    audioPolicy?: AudioPolicy;
    allowUnverifiedAudio?: boolean;
    preferredSources?: string[];
    preferredCodecs?: string[];
    maxAgeDays?: number;
    minSizeMb?: number;
    maxSizeMb?: number;
  } | null;
  existing?: ExistingFile | null;
  /** Highest quality allowed by the root folder / version, if different from profile. */
  options?: { allowUnverifiedAudio?: boolean; simulate?: boolean };
}

export interface EvaluationResult {
  accepted: boolean;
  score: number;
  qualityId: number;
  qualityName: string;
  qualityRank: number;
  formatScore: number;
  reasons: DecisionReason[];
  matchedEpisodes?: number[];
  isUpgrade: boolean;
  titleMatch: ReturnType<typeof matchTitle>;
  audio?: ReturnType<typeof evaluateAudioPolicy>;
  /** Compact human summary of the decisive outcome. */
  summary: string;
}

export function evaluateRelease(input: EvaluationInput): EvaluationResult {
  const { candidate, mediaType, title, profile, customFormats, qualities } = input;
  const r = candidate.release;
  const reasons: DecisionReason[] = [];
  let accepted = true;
  const reject = (rule: string, detail: string) => {
    accepted = false;
    reasons.push({ rule, status: "fail", detail });
  };
  const info = (rule: string, detail: string) => reasons.push({ rule, status: "info", detail });

  // ── 1. Identity ────────────────────────────────────────────────────────
  const titleMatch = matchTitle(r.cleanTitle, title, r.year);
  reasons.push({
    rule: "Title match",
    status: titleMatch.matched ? "pass" : "fail",
    detail: `${titleMatch.reason} (score ${titleMatch.score})`,
  });
  if (!titleMatch.matched) accepted = false;

  // A TV episode must never satisfy a movie (and vice versa); titles often
  // overlap (e.g. a Batman episode about "Clayface" vs the Clayface movie).
  if (mediaType === "movie" && r.mediaType !== "movie") {
    reject("Media type", `Release is classified as ${r.mediaType}, not a movie`);
  } else if (mediaType !== "movie" && r.mediaType === "movie") {
    reject("Media type", "Release is classified as a movie, not an episode");
  }

  let matchedEpisodes: number[] | undefined;
  if (mediaType !== "movie" && input.episodes) {
    const em = matchEpisodes(r, input.episodes);
    reasons.push({ rule: "Episode match", status: em.matched ? "pass" : "fail", detail: em.reason });
    if (!em.matched) accepted = false;
    matchedEpisodes = em.episodes;
  }

  if (candidate.blocked) reject("Blocklist", candidate.blockReason ?? "Release is blocklisted");

  // ── 2. Release profile hard rules ──────────────────────────────────────
  const rp = input.releaseProfile ?? null;
  if (rp) {
    if (rp.blockedGroups?.length && r.releaseGroup) {
      const blocked = rp.blockedGroups.find((g) => g.toLowerCase() === r.releaseGroup!.toLowerCase());
      if (blocked) reject("Blocked group", `Release group "${blocked}" is blocklisted`);
      else reasons.push({ rule: "Blocked group", status: "pass", detail: `"${r.releaseGroup}" is not blocklisted` });
    }
    for (const term of rp.requiredTerms ?? []) {
      const hit = new RegExp(term, "i").test(r.title);
      reasons.push({ rule: `Required term /${term}/`, status: hit ? "pass" : "fail", detail: hit ? "found" : "not present" });
      if (!hit) accepted = false;
    }
    for (const term of rp.ignoredTerms ?? []) {
      const hit = new RegExp(term, "i").test(r.title);
      if (hit) reject(`Ignored term /${term}/`, `Release title contains ignored term "${term}"`);
    }
    if (rp.maxAgeDays != null && candidate.ageDays != null && candidate.ageDays > rp.maxAgeDays) {
      reject("Max age", `Release is ${Math.round(candidate.ageDays)} days old (limit ${rp.maxAgeDays})`);
    }
    if (rp.minSizeMb != null && r.sizeBytes > 0 && r.sizeBytes < rp.minSizeMb * 1024 * 1024) {
      reject("Min size", `Release is smaller than ${rp.minSizeMb} MB`);
    }
    if (rp.maxSizeMb != null && r.sizeBytes > rp.maxSizeMb * 1024 * 1024) {
      reject("Max size", `Release is larger than ${rp.maxSizeMb} MB`);
    }
  }

  // ── 3. Quality & profile ───────────────────────────────────────────────
  const q = resolveQuality(r, qualities?.length ? qualities : undefined);
  reasons.push({ rule: "Quality", status: "info", detail: `Resolved to ${q.name} (rank ${q.rank})` });
  if (profile.items.length > 0 && !profile.items.includes(q.id)) {
    reject("Quality allowed", `${q.name} is not in quality profile "${profile.name}"`);
  } else if (profile.items.length > 0) {
    reasons.push({ rule: "Quality allowed", status: "pass", detail: `${q.name} is allowed` });
  }

  const sizeMb = r.sizeBytes / (1024 * 1024);
  if (r.sizeBytes > 0 && profile.minSizeMb != null && sizeMb < profile.minSizeMb) {
    reject("Profile size", `${sizeMb.toFixed(0)} MB below profile minimum ${profile.minSizeMb} MB`);
  }
  if (r.sizeBytes > 0 && profile.maxSizeMb != null && sizeMb > profile.maxSizeMb) {
    reject("Profile size", `${sizeMb.toFixed(0)} MB above profile maximum ${profile.maxSizeMb} MB`);
  }

  // ── 4. Audio policy (anime) ────────────────────────────────────────────
  let audio: ReturnType<typeof evaluateAudioPolicy> | undefined;
  const policy = rp?.audioPolicy ?? "any";
  if (policy !== "any") {
    audio = evaluateAudioPolicy(policy, r.audioLanguages, {
      allowUnverified: input.options?.allowUnverifiedAudio ?? rp?.allowUnverifiedAudio ?? false,
      titleText: r.title,
    });
    reasons.push({
      rule: "Audio policy",
      status: audio.satisfied ? "pass" : "fail",
      detail: `${audio.reason} (confidence: ${audio.confidence})`,
    });
    if (!audio.satisfied) accepted = false;
    if (audio.confidence === "unknown") {
      info("Audio evidence", "Audio could not be verified from the release name; an on-disk analysis will confirm after download");
    }
  }

  // ── 5. Custom formats ──────────────────────────────────────────────────
  const formatEvals = evaluateAllFormats(customFormats, r, profile.customFormatScores, { qualities });
  let formatScore = 0;
  for (const fe of formatEvals) {
    if (fe.score !== 0 || fe.matched) {
      reasons.push({
        rule: `Custom format: ${fe.name}`,
        status: fe.matched ? "pass" : "skip",
        detail: fe.matched
          ? `+${fe.score}`
          : `not matched${fe.exclude ? " (excluded)" : ""}`,
        scoreDelta: fe.matched ? fe.score : 0,
      });
    }
    formatScore += fe.score;
  }
  if (profile.minCustomFormatScore != null && formatScore < profile.minCustomFormatScore) {
    reject(
      "Minimum custom format score",
      `Score ${formatScore} is below profile minimum ${profile.minCustomFormatScore}`,
    );
  }

  // ── 6. Upgrade eligibility ─────────────────────────────────────────────
  let upgrade = false;
  if (input.existing) {
    upgrade = isUpgrade(
      profile,
      q.rank,
      input.existing.qualityRank,
      formatScore,
      input.existing.formatScore,
      qualities?.length ? qualities : [],
    );
    if (!upgrade) {
      const cutoff = profile.cutoffQualityId;
      const reason =
        !profile.upgradeAllowed
          ? "Upgrades disabled on this profile"
          : cutoff != null && input.existing.qualityRank >= (qualities?.find((x) => x.id === cutoff)?.rank ?? Infinity)
            ? "Existing file is at or above the cutoff"
            : "Release is not an improvement over the existing file";
      reject("Upgrade", reason);
    } else {
      reasons.push({
        rule: "Upgrade",
        status: "pass",
        detail: `Upgrade from rank ${input.existing.qualityRank} (format ${input.existing.formatScore}) to rank ${q.rank} (format ${formatScore})`,
      });
    }
  }

  // ── Score ──────────────────────────────────────────────────────────────
  const qualityScore = q.rank * 1000;
  let score = qualityScore + formatScore;
  const indexerBonus = Math.max(0, 30 - (candidate.indexerPriority ?? 25));
  score += indexerBonus;
  if (candidate.release.freeleech) {
    score += 5;
    info("Freeleech", "+5");
  }
  if (rp?.preferredGroups?.length && r.releaseGroup) {
    const pref = rp.preferredGroups.findIndex((g) => g.toLowerCase() === r.releaseGroup!.toLowerCase());
    if (pref >= 0) {
      const delta = Math.max(5, 40 - pref * 5);
      score += delta;
      reasons.push({ rule: "Preferred group", status: "pass", detail: `"${r.releaseGroup}" +${delta}`, scoreDelta: delta });
    }
  }
  if (rp?.preferredSources?.length && rp.preferredSources.includes(r.source)) {
    score += 15;
    reasons.push({ rule: "Preferred source", status: "pass", detail: `${r.source} +15`, scoreDelta: 15 });
  }
  if (rp?.preferredCodecs?.length && rp.preferredCodecs.includes(r.videoCodec)) {
    score += 10;
    reasons.push({ rule: "Preferred codec", status: "pass", detail: `${r.videoCodec} +10`, scoreDelta: 10 });
  }
  if (r.isProper || r.isRepack) {
    score += 2;
    reasons.push({ rule: "Proper/Repack", status: "pass", detail: "+2", scoreDelta: 2 });
  }

  const summary = accepted
    ? buildAcceptSummary(r, q.name, formatScore, upgrade, audio)
    : reasons.filter((x) => x.status === "fail").map((x) => `${x.rule}: ${x.detail}`).join(" · ");

  return {
    accepted,
    score: accepted ? score : 0,
    qualityId: q.id,
    qualityName: q.name,
    qualityRank: q.rank,
    formatScore,
    reasons,
    matchedEpisodes,
    isUpgrade: upgrade,
    titleMatch,
    audio,
    summary,
  };
}

function buildAcceptSummary(
  r: ParsedRelease,
  qualityName: string,
  formatScore: number,
  upgrade: boolean,
  audio?: ReturnType<typeof evaluateAudioPolicy>,
): string {
  const bits = [qualityName];
  if (r.releaseGroup) bits.push(r.releaseGroup);
  if (r.isDualAudio) bits.push("dual audio");
  if (audio && audio.confidence !== "unknown") bits.push(`audio ${audio.confidence}`);
  if (formatScore) bits.push(`format +${formatScore}`);
  if (upgrade) bits.push("upgrade");
  return `Accepted: ${bits.join(", ")}`;
}

/** Rank candidates: accepted first, then by score desc. */
export function rankCandidates(results: { result: EvaluationResult; index: number }[]): { result: EvaluationResult; index: number }[] {
  return [...results].sort((a, b) => {
    if (a.result.accepted !== b.result.accepted) return a.result.accepted ? -1 : 1;
    return b.result.score - a.result.score;
  });
}
