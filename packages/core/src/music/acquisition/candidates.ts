import { normalizeMatchName } from "../normalize.js";
import type { AudioCandidate, AudioMatchRequest, CandidateDecision, CandidateSelection } from "./types.js";

const VERSION_TABLE: Array<{ key: string; patterns: string[] }> = [
  { key: "radio edit", patterns: ["radio edit", "radio-edit"] },
  { key: "sped up", patterns: ["sped up", "speed up", "sped-up", "nightcore"] },
  { key: "instrumental", patterns: ["instrumental"] },
  { key: "acoustic", patterns: ["acoustic"] },
  { key: "remastered", patterns: ["remaster", "remastered"] },
  { key: "deluxe", patterns: ["deluxe"] },
  { key: "extended", patterns: ["extended"] },
  { key: "remix", patterns: ["remix"] },
  { key: "cover", patterns: ["cover"] },
  { key: "live", patterns: ["live"] },
  { key: "demo", patterns: ["demo"] },
];

const RELEASE_QUALIFIERS = new Set(["remastered", "deluxe"]);

function normalizeQualifierInput(value: string): string {
  return value
    .toLowerCase()
    .replace(/[_\-\u2010-\u2015]/g, " ")
    .replace(/[()[\]{},]/g, " ")
    .replace(/\s+/g, " ")
    .trim();
}

function containsWholeWords(haystack: string, needle: string): boolean {
  if (!needle) return false;
  let index = 0;
  for (;;) {
    const found = haystack.indexOf(needle, index);
    if (found < 0) return false;
    const before = found === 0 ? "" : haystack[found - 1]!;
    const after = haystack[found + needle.length] ?? "";
    const boundary = (ch: string) => ch === "" || ch === " ";
    if (boundary(before) && boundary(after)) return true;
    index = found + 1;
  }
}

export function audioVersionQualifiers(value: string): string[] {
  const text = normalizeQualifierInput(value ?? "");
  if (!text) return [];
  const found = new Set<string>();
  for (const entry of VERSION_TABLE) {
    if (entry.patterns.some((pattern) => containsWholeWords(text, normalizeQualifierInput(pattern)))) {
      found.add(entry.key);
    }
  }
  return VERSION_TABLE.map((entry) => entry.key).filter((key) => found.has(key));
}

export function sameAudioVersion(left: string, right: string): boolean {
  return audioVersionQualifiers(left).join(",") === audioVersionQualifiers(right).join(",");
}

function recordingQualifiers(list: string[]): string[] {
  return list.filter((item) => !RELEASE_QUALIFIERS.has(item));
}

function stripDecorations(value: string): string {
  return value.replace(/\([^)]*\)/g, " ").replace(/\[[^\]]*\]/g, " ").trim();
}

/** Requested compact title must equal a contiguous token window of the candidate. */
export function audioCandidateMatchesTitle(candidateTitle: string, requestedTitle: string): boolean {
  const requested = normalizeMatchName(stripDecorations(requestedTitle));
  if (!requested) return true;
  const compactRequested = requested.replace(/\s+/g, "");
  const candidate = normalizeMatchName(stripDecorations(candidateTitle));
  const tokens = candidate.split(/\s+/).filter(Boolean);
  if (tokens.length === 0) return false;
  for (let start = 0; start < tokens.length; start++) {
    let acc = "";
    for (let end = start; end < tokens.length; end++) {
      acc += tokens[end]!;
      if (acc === compactRequested) return true;
      if (acc.length > compactRequested.length) break;
    }
  }
  return false;
}

function normalizeChannel(value: string): string {
  let text = value.trim().toLowerCase();
  for (const suffix of [" - topic", " vevo", " official"]) {
    if (text.endsWith(suffix)) text = text.slice(0, -suffix.length).trim();
  }
  return normalizeMatchName(text).replace(/\s+/g, "");
}

export function audioChannelMatchesArtist(channel: string, artist: string): boolean {
  const ch = normalizeChannel(channel);
  const artistKey = normalizeMatchName(artist).replace(/\s+/g, "");
  if (!ch || !artistKey) return false;
  if (ch === artistKey) return true;
  return artistKey.length >= 4 && ch.includes(artistKey);
}

function isCollaboration(title: string): boolean {
  const normalized = ` ${normalizeMatchName(title)} `;
  return normalized.includes(" feat ") || normalized.includes(" ft ") || normalized.includes(" featuring ") || normalized.includes(" with ");
}

/**
 * Scores candidates with ReelScarey's exact contract: base 100, title must
 * match (compact contiguous token window), version qualifiers ±40, channel
 * +20, duration +20−diff within a 10-second tolerance. A tie at the top is
 * never broken by search order; the caller gets no chosen candidate.
 */
export function evaluateAudioCandidates(candidates: AudioCandidate[], request: AudioMatchRequest): CandidateSelection {
  const requestedVersionSource = request.version?.trim() ? request.version : request.title;
  const requestedVersion = audioVersionQualifiers(requestedVersionSource);
  const requestedRecording = recordingQualifiers(requestedVersion);
  const expectedSeconds = Math.floor((request.durationMs ?? 0) / 1000);

  const decisions: CandidateDecision[] = candidates.map((candidate) => {
    const reasons: string[] = [];
    let score = 100;
    let eligible = true;

    if (!audioCandidateMatchesTitle(candidate.title, request.title)) {
      reasons.push("Title is not a compatible match.");
      return { candidate, score: 0, reasons, eligible: false };
    }

    const candidateVersion = audioVersionQualifiers(candidate.title);
    const candidateRecording = recordingQualifiers(candidateVersion);
    if (candidateRecording.join(",") !== requestedRecording.join(",")) {
      reasons.push("Recording version qualifiers conflict.");
      return { candidate, score: 0, reasons, eligible: false };
    }
    if (candidateVersion.join(",") === requestedVersion.join(",")) {
      score += 40;
      reasons.push("Version qualifiers agree (+40).");
    } else {
      reasons.push("Release-variant qualifiers only; recording matches.");
    }

    if (candidate.channel.trim() && request.artist.trim()) {
      if (audioChannelMatchesArtist(candidate.channel, request.artist)) {
        score += 20;
        reasons.push("Channel matches artist (+20).");
      } else if (isCollaboration(request.title)) {
        reasons.push("Collaboration title; channel is neutral.");
      } else {
        reasons.push("Channel conflicts with artist.");
        return { candidate, score: 0, reasons, eligible: false };
      }
    } else {
      reasons.push("Channel or artist missing; neutral.");
    }

    let durationDifferenceSeconds: number | undefined;
    if (expectedSeconds > 0 && candidate.durationSeconds > 0) {
      const diff = Math.abs(candidate.durationSeconds - expectedSeconds);
      durationDifferenceSeconds = diff;
      if (diff > 10) {
        reasons.push(`Duration differs by ${diff}s, beyond the 10-second tolerance.`);
        return { candidate, score: 0, reasons, eligible: false, durationDifferenceSeconds };
      }
      score += 20 - diff;
      reasons.push(`Duration within tolerance (+${20 - diff}).`);
    } else {
      reasons.push("Duration missing; neutral.");
    }

    return { candidate, score, reasons, eligible, durationDifferenceSeconds };
  });

  decisions.sort((a, b) => {
    if (a.eligible !== b.eligible) return a.eligible ? -1 : 1;
    if (b.score !== a.score) return b.score - a.score;
    return a.candidate.id.localeCompare(b.candidate.id);
  });

  const eligible = decisions.filter((decision) => decision.eligible);
  if (eligible.length === 0) {
    return {
      chosen: null,
      reason: "No candidate has compatible title, artist, version and duration evidence. Review the returned candidates.",
      decisions,
    };
  }
  if (eligible.length > 1 && eligible[0]!.score === eligible[1]!.score) {
    return {
      chosen: null,
      reason: "Multiple candidates have equally strong evidence. Choose a source explicitly; search order is not used to decide.",
      decisions,
    };
  }
  return { chosen: eligible[0]!.candidate, reason: "One candidate has the strongest compatible evidence.", decisions };
}
