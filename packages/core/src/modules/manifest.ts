export type ModuleId = | "core" | "embedded-engines" | "vpn" | "anime" | "playback" | "requests" | "subtitles" | "music" | "music-server";
export type ModuleKind = "core" | "feature" | "deployment";
export interface ModuleManifest { id: ModuleId; name: string; description: string; kind: ModuleKind; dependsOn: ModuleId[]; defaultEnabled: boolean; }
export const MODULE_MANIFEST: readonly ModuleManifest[] = [
  { id: "core", name: "Core", description: "Libraries, metadata, indexers, search, announcements, download clients and imports.", kind: "core", dependsOn: [], defaultEnabled: true },
  { id: "embedded-engines", name: "Embedded download engines", description: "Runs qBittorrent and SABnzbd inside the Whydah container. Without this, connect to existing clients.", kind: "deployment", dependsOn: ["core"], defaultEnabled: true },
  { id: "vpn", name: "Embedded VPN", description: "WireGuard tunnel and killswitch for the embedded download engines.", kind: "deployment", dependsOn: ["core", "embedded-engines"], defaultEnabled: true },
  { id: "anime", name: "Anime", description: "Anime library, absolute numbering, and English dub / dual-audio acquisition policy.", kind: "feature", dependsOn: ["core"], defaultEnabled: true },
  { id: "playback", name: "Playback tracking", description: "Media-server watch history, live sessions, statistics, watched-state sync and delete-after-watch timers.", kind: "feature", dependsOn: ["core"], defaultEnabled: true },
  { id: "requests", name: "Requests", description: "Non-admin request intake and approval, request lists, watched-request cleanup and request notifications.", kind: "feature", dependsOn: ["core"], defaultEnabled: true },
  { id: "subtitles", name: "Subtitles", description: "Automatic subtitle downloading from providers like OpenSubtitles.", kind: "feature", dependsOn: ["core"], defaultEnabled: false },
  { id: "music", name: "Music", description: "Music catalog, library scanning and import, Tidal/YouTube acquisition, tagging, playback and quality profiles.", kind: "feature", dependsOn: ["core"], defaultEnabled: false },
  { id: "music-server", name: "Music server (Subsonic)", description: "Subsonic-compatible API for existing music clients, served on the same port at /rest/*.", kind: "feature", dependsOn: ["core", "music"], defaultEnabled: false },
] as const;
export function moduleAvailability(env: Record<string, string | undefined> = {}): Record<ModuleId, boolean> {
  return { core: true, "embedded-engines": env.WHYDAH_EMBEDDED_ENGINES === "1", vpn: env.WHYDAH_VPN_EMBEDDED === "1" && !!env.WHYDAH_VPN_CONTROL_URL && !!env.WHYDAH_VPN_CONTROL_TOKEN, anime: true, playback: true, requests: true, subtitles: true, music: true, "music-server": true };
}
