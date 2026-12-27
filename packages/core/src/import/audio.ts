import { evaluateAudioPolicy, type AudioPolicyResult } from "../evaluation/audioPolicy.js";
import type { AudioLanguageEvidence } from "../release/types.js";

export function animeAudioVerdict(analyzedLanguages: string[], parsedEvidence: AudioLanguageEvidence[], config: { policy: string; allowUnverified: boolean }, titleText = ""): AudioPolicyResult {
  const evidence: AudioLanguageEvidence[] = analyzedLanguages.length ? analyzedLanguages.map((language) => ({ language, source: "analysis", confidence: "verified", detail: "ffprobe audio track" })) : parsedEvidence;
  return evaluateAudioPolicy(config.policy as never, evidence, { allowUnverified: config.allowUnverified, titleText });
}
