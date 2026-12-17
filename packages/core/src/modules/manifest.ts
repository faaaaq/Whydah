/**
 * First-party module catalog.
 *
 * Whydah modules are trusted, compiled-in feature packs — not third-party
 * plugins. A module is either:
 *   - `core`       always present;
 *   - `feature`    a runtime-selectable product area (anime, subtitles, music);
 *   - `deployment` a package/process capability that must be present in the
 *                  image and granted the right container capabilities
 *                  (embedded engines, VPN).
 *
 * The manifest is pure data so both the server and tooling can consume it.
 */

export type ModuleId =
  | "core"
  | "embedded-engines"
  | "vpn"
  | "anime"
  | "playback"
  | "requests"
  | "subtitles"
  | "music"
  | "music-server";

export type ModuleKind = "core" | "feature" | "deployment";

export interface ModuleManifest {
  id: ModuleId;
  name: string;
  description: string;
  kind: ModuleKind;
  /** Modules that must be enabled for this one to work. */
  dependsOn: ModuleId[];
  /** Whether a present module is enabled when nothing else says otherwise. */
  defaultEnabled: boolean;
}

export const MODULE_MANIFEST: readonly ModuleManifest[] = [
  {
    id: "core",
    name: "Core",
    description: "Libraries, metadata, indexers, search, announcements, download clients and imports.",
    kind: "core",
    dependsOn: [],
    defaultEnabled: true,
  },
  {
    id: "embedded-engines",
    name: "Embedded download engines",
    description: "Runs qBittorrent and SABnzbd inside the Whydah container. Without this, connect to existing clients.",
    kind: "deployment",
    dependsOn: ["core"],
    defaultEnabled: true,
  },
  {
    id: "vpn",
    name: "Embedded VPN",
    description: "WireGuard tunnel and killswitch for the embedded download engines.",
    kind: "deployment",
    dependsOn: ["core", "embedded-engines"],
    defaultEnabled: true,
  },
  {
    id: "anime",
    name: "Anime",
    description: "Anime library, absolute numbering, and English dub / dual-audio acquisition policy.",
    kind: "feature",
    dependsOn: ["core"],
    defaultEnabled: true,
  },
  {
    id: "playback",
    name: "Playback tracking",
    description:
      "Media-server watch history, live sessions, statistics, watched-state sync and delete-after-watch timers.",
    kind: "feature",
    dependsOn: ["core"],
    defaultEnabled: true,
  },
  {
    id: "requests",
    name: "Requests",
    description:
      "Non-admin request intake and approval, request lists, watched-request cleanup and request notifications.",
    kind: "feature",
    dependsOn: ["core"],
    defaultEnabled: true,
  },
  {
    id: "subtitles",
    name: "Subtitles",
    description: "Automatic subtitle downloading from providers like OpenSubtitles.",
    kind: "feature",
    dependsOn: ["core"],
    defaultEnabled: false,
  },
  {
    id: "music",
    name: "Music",
    description:
      "Music catalog, library scanning and import, Tidal/YouTube acquisition, tagging, playback and quality profiles.",
    kind: "feature",
    dependsOn: ["core"],
    defaultEnabled: false,
  },
  {
    id: "music-server",
    name: "Music server (Subsonic)",
    description: "Subsonic-compatible API for existing music clients, served on the same port at /rest/*.",
    kind: "feature",
    dependsOn: ["core", "music"],
    defaultEnabled: false,
  },
] as const;

export const MODULE_IDS = MODULE_MANIFEST.map((module) => module.id);

export function moduleManifest(id: string): ModuleManifest | undefined {
  return MODULE_MANIFEST.find((module) => module.id === id);
}

/**
 * Which modules physically exist in this deployment. Feature modules ship in
 * every image; deployment modules depend on packages/processes installed by
 * the image target and started by the supervisor.
 */
export function moduleAvailability(env: Record<string, string | undefined> = {}): Record<ModuleId, boolean> {
  return {
    core: true,
    "embedded-engines": env.WHYDAH_EMBEDDED_ENGINES === "1",
    vpn:
      env.WHYDAH_VPN_EMBEDDED === "1" &&
      !!env.WHYDAH_VPN_CONTROL_URL &&
      !!env.WHYDAH_VPN_CONTROL_TOKEN,
    anime: true,
    playback: true,
    requests: true,
    subtitles: true,
    music: true,
    "music-server": true,
  };
}
