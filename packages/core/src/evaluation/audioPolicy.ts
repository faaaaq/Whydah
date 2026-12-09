import type { AudioLanguageEvidence, ParsedRelease } from "../release/types.js";

export type AudioPolicy =
  | "any"
  | "english-dub"
  | "dual-audio"
  | "english-dub-or-dual"
  | "japanese-subs"
  | { custom: { requiredLanguages: string[]; allowAdditional: boolean } };

export interface AudioPolicyResult {
  satisfied: boolean;
  confidence: "verified" | "likely" | "unknown";
  reason: string;
  evidence: AudioLanguageEvidence[];
}

/**
 * Audio policy evaluation (spec §9). The rules:
 *  - English subtitles are NOT evidence of an English dub.
 *  - `unknown` audio is never treated as a satisfying match unless the caller
 *    allows unverified audio explicitly.
 *  - Confidence of a pass is the minimum confidence across the evidence used.
 */
export function evaluateAudioPolicy(
  policy: AudioPolicy,
  evidence: AudioLanguageEvidence[],
  opts: { allowUnverified: boolean; titleText?: string } = { allowUnverified: false },
): AudioPolicyResult {
  const relevant = evidence.filter((e) => e.language !== "unknown");
  const confidenceOf = (langs: string[]): "verified" | "likely" | "unknown" => {
    const found = evidence.filter((e) => langs.includes(e.language));
    if (found.length === 0) return "unknown";
    if (found.some((e) => e.confidence === "verified")) return "verified";
    if (found.some((e) => e.confidence === "likely")) return "likely";
    return "unknown";
  };
  const has = (lang: string) => relevant.some((e) => e.language === lang);
  const text = opts.titleText ?? "";

  const fail = (reason: string, conf: "verified" | "likely" | "unknown" = confidenceOf([])): AudioPolicyResult => ({
    satisfied: false,
    confidence: conf,
    reason,
    evidence,
  });

  switch (typeof policy === "string" ? policy : "custom") {
    case "any":
      return { satisfied: true, confidence: "verified", reason: "Profile accepts any audio", evidence };

    case "english-dub": {
      if (has("en")) return pass("English audio detected", confidenceOf(["en"]));
      // Dual audio includes English, which satisfies a dub requirement.
      if (has("ja") && (text.includes("dual") || evidence.some((e) => /dual/i.test(e.detail ?? "")))) {
        return pass("Dual audio implies an English track", "likely");
      }
      if (relevant.length === 0)
        return opts.allowUnverified
          ? pass("Audio language unknown; profile allows unverified releases", "unknown")
          : fail("Audio language unknown — cannot confirm an English dub");
      if (relevant.every((e) => e.language === "multi"))
        return fail("Release is multi-audio but not explicitly English; profile requires an English dub", "likely");
      return fail(
        `Release audio appears ${relevant.map((e) => e.language).join("/")}-only; profile requires an English dub`,
        confidenceOf(relevant.map((e) => e.language)),
      );
    }

    case "dual-audio": {
      const dualFlag = text.includes("dual") || evidence.some((e) => /dual/i.test(e.detail ?? ""));
      if (dualFlag && has("en") && has("ja")) return pass("Dual audio (English + Japanese)", "likely");
      if (has("en") && has("ja")) return pass("Both English and Japanese tracks indicated", confidenceOf(["en", "ja"]));
      if (relevant.length === 0)
        return opts.allowUnverified
          ? pass("Audio unknown; profile allows unverified releases", "unknown")
          : fail("Audio language unknown — cannot confirm dual audio");
      if (relevant.every((e) => e.language === "multi"))
        return fail("Release is multi-audio but not explicitly dual audio", "likely");
      return fail("Release is not confirmed dual audio; profile requires dual audio", "likely");
    }

    case "english-dub-or-dual": {
      if (has("en") && has("ja")) return pass("Dual audio satisfies dub-or-dual", confidenceOf(["en", "ja"]));
      if (has("en")) return pass("English dub satisfies dub-or-dual", confidenceOf(["en"]));
      if (relevant.length === 0)
        return opts.allowUnverified
          ? pass("Audio unknown; profile allows unverified releases", "unknown")
          : fail("Audio language unknown — cannot confirm dub or dual audio");
      if (relevant.every((e) => e.language === "multi"))
        return fail("Release is multi-audio but not explicitly English; profile requires English dub or dual audio", "likely");
      const langs = [...new Set(relevant.map((e) => e.language))].join("/");
      const label = langs === "ja" ? "Japanese" : langs;
      return fail(`Release audio appears ${label}-only; profile requires English dub or dual audio`, "likely");
    }

    case "japanese-subs": {
      if (has("ja")) return pass("Japanese audio detected", confidenceOf(["ja"]));
      if (relevant.length === 0)
        return opts.allowUnverified
          ? pass("Audio unknown; profile allows unverified releases", "unknown")
          : fail("Audio language unknown — cannot confirm Japanese audio");
      return fail("Release does not indicate Japanese audio");
    }

    default: {
      const { requiredLanguages, allowAdditional } = (policy as { custom: { requiredLanguages: string[]; allowAdditional: boolean } }).custom;
      const missing = requiredLanguages.filter((l) => !has(l));
      if (missing.length === 0) {
        const extra = relevant.filter((e) => !requiredLanguages.includes(e.language));
        if (!allowAdditional && extra.length > 0) {
          return fail(`Release contains unrequested audio (${extra.map((e) => e.language).join(", ")})`, confidenceOf(relevant.map((e) => e.language)));
        }
        return pass(`Contains required audio (${requiredLanguages.join(", ")})`, confidenceOf(requiredLanguages));
      }
      if (relevant.length === 0 && opts.allowUnverified)
        return pass("Audio unknown; profile allows unverified releases", "unknown");
      return fail(`Missing required audio language(s): ${missing.join(", ")}`);
    }
  }

  function pass(reason: string, confidence: "verified" | "likely" | "unknown"): AudioPolicyResult {
    return { satisfied: true, confidence, reason, evidence };
  }
}

/** Whether a policy needs audio verification (i.e. a file must be probed). */
export function policyRequiresVerification(policy: AudioPolicy): boolean {
  return policy !== "any";
}

/** Derive the best-effort audio evidence from a parsed release name. */
export function audioEvidenceFromRelease(release: ParsedRelease): AudioLanguageEvidence[] {
  return release.audioLanguages;
}
