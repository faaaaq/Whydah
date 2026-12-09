import { evaluateAudioPolicy, type AudioPolicyResult } from "../evaluation/audioPolicy.js";
import type { AudioLanguageEvidence } from "../release/types.js";

/**
 * Verifies real audio tracks against the anime policy. ffprobe languages are
 * authoritative; release-name evidence is only used when the file has no
 * language tags (otherwise a name-only "Dual Audio" could hide a Japanese
 * single-audio file).
 */
export function animeAudioVerdict(
  analyzedLanguages: string[],
  parsedEvidence: AudioLanguageEvidence[],
  config: { policy: string; allowUnverified: boolean },
  titleText = "",
): AudioPolicyResult {
  const evidence: AudioLanguageEvidence[] = analyzedLanguages.length
    ? analyzedLanguages.map((language) => ({ language, source: "analysis", confidence: "verified", detail: "ffprobe audio track" }))
    : parsedEvidence;
  return evaluateAudioPolicy(config.policy as never, evidence, {
    allowUnverified: config.allowUnverified,
    titleText,
  });
}
