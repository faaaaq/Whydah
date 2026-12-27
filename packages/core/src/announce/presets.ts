export interface IrcCandidate { port: number; tls: boolean; }
export interface TrackerIrcPreset { id: string; name: string; host: string; candidates: IrcCandidate[]; channels: string[]; requiresAccount: boolean; nickPrefix: string; regex?: string; details?: { pattern: string; downloadTemplate: string }; notes: string[]; }
export const TRACKER_IRC_PRESETS: TrackerIrcPreset[] = [
  {
    id: "iptorrents", name: "IPTorrents", host: "irc.iptorrents.com", candidates: [{ port: 6697, tls: true }, { port: 6667, tls: false }], channels: ["#ipt.announce"], requiresAccount: false, nickPrefix: "whydah",
    regex: "^\\s*\\[(?<category>[^\\]]+)\\]\\s*(?<title>.+?)\\s*-\\s*(?<url>https?://\\S+?)\\s*-\\s*(?<size>[\\d.,]+\\s*[KMGT]i?B)\\s*$",
    details: { pattern: "details\\.php\\?id=(\\d+)", downloadTemplate: "https://iptorrents.com/download.php?torrent={id}" },
    notes: ["The announce channel is read-only and needs no account.", "Whydah uses a unique nickname and answers keepalives automatically."],
  },
];
export function ircPreset(id: string | undefined | null): TrackerIrcPreset | undefined { if (!id) return undefined; return TRACKER_IRC_PRESETS.find((preset) => preset.id === id); }
export function presetNick(preset: TrackerIrcPreset, seed: string): string {
  let hash = 0;
  for (const char of seed) hash = (hash * 31 + char.charCodeAt(0)) >>> 0;
  const suffix = (hash % 1_679_616).toString(36).padStart(4, "0");
  return `${preset.nickPrefix}_${suffix}`;
}
