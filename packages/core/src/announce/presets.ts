/**
 * Tracker IRC presets. Autobrr-style announce watching needs server, port,
 * TLS, channel and auth details; they are tracker-specific knowledge, so they
 * live here as data instead of asking every user to look them up.
 *
 * The IPTorrents values below were verified against the live network
 * (irc.iptorrents.com, UnrealIRCd; 6697/TLS and 6667 both open; #ipt.announce
 * is readable without an account).
 */
export interface IrcCandidate {
  port: number;
  tls: boolean;
}

export interface TrackerIrcPreset {
  id: string;
  name: string;
  host: string;
  /** Tried in order by "detect connection". */
  candidates: IrcCandidate[];
  channels: string[];
  /** True for networks where the announce channel requires account auth. */
  requiresAccount: boolean;
  /** Default nickname prefix; a short suffix is appended. */
  nickPrefix: string;
  /** Default announce-line regex; empty means the generic parser. */
  regex?: string;
  /**
   * How to turn the tracker page link in an announce line into a download URL.
   * Grabbing from the exact torrent avoids a search and its ambiguity.
   */
  details?: { pattern: string; downloadTemplate: string };
  /** Short explanation shown in the UI. */
  notes: string[];
}

export const TRACKER_IRC_PRESETS: TrackerIrcPreset[] = [
  {
    id: "iptorrents",
    name: "IPTorrents",
    host: "irc.iptorrents.com",
    candidates: [
      { port: 6697, tls: true },
      { port: 6667, tls: false },
    ],
    channels: ["#ipt.announce"],
    requiresAccount: false,
    nickPrefix: "whydah",
    // Verified format: "[Category] Title - https://…/details.php?id=N - 116 MB"
    regex:
      "^\\s*\\[(?<category>[^\\]]+)\\]\\s*(?<title>.+?)\\s*-\\s*(?<url>https?://\\S+?)\\s*-\\s*(?<size>[\\d.,]+\\s*[KMGT]i?B)\\s*$",
    details: {
      pattern: "details\\.php\\?id=(\\d+)",
      downloadTemplate: "https://iptorrents.com/download.php?torrent={id}",
    },
    notes: [
      "The announce channel is read-only and needs no account.",
      "Whydah uses a unique nickname and answers keepalives automatically.",
    ],
  },
];

export function ircPreset(id: string | undefined | null): TrackerIrcPreset | undefined {
  if (!id) return undefined;
  return TRACKER_IRC_PRESETS.find((preset) => preset.id === id);
}

/** Stable but unique nickname so two trackers/instances never collide. */
export function presetNick(preset: TrackerIrcPreset, seed: string): string {
  let hash = 0;
  for (const char of seed) hash = (hash * 31 + char.charCodeAt(0)) >>> 0;
  const suffix = (hash % 1_679_616).toString(36).padStart(4, "0");
  return `${preset.nickPrefix}_${suffix}`;
}
