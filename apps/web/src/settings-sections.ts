import type { ModuleId } from "./modules.js";

export type SettingsGroupId = "library" | "downloads" | "people" | "server" | "modules";

export interface SettingsGroup {
  id: SettingsGroupId;
  label: string;
}

/** Groups give the Settings index an order a person can scan. */
export const SETTINGS_GROUPS: SettingsGroup[] = [
  { id: "library", label: "Library" },
  { id: "downloads", label: "Downloads" },
  { id: "people", label: "People & sharing" },
  { id: "server", label: "Server" },
  { id: "modules", label: "Modules" },
];

/** Every Settings section address, so a section can't exist without a page. */
export type SettingsSectionId =
  | "general"
  | "media"
  | "quality"
  | "clients"
  | "vpn"
  | "metadata"
  | "subtitles"
  | "music"
  | "automation"
  | "notifications"
  | "media-analysis"
  | "transcoding"
  | "storage"
  | "import"
  | "import-lists"
  | "media-servers"
  | "modules"
  | "system";

export interface SettingsSection {
  id: SettingsSectionId;
  label: string;
  /** One line under the page heading; the command palette matches it too. */
  description: string;
  group: SettingsGroupId;
  /** Hidden while this module is off. */
  module?: ModuleId;
  /** Words that also find the section in the palette and the section filter. */
  keywords?: string[];
}

/**
 * Every Settings section in one place. The Settings page, its section filter
 * and the command palette all read this list, so nothing can exist in Settings
 * without being findable from search.
 */
export const SETTINGS_SECTIONS: SettingsSection[] = [
  { id: "media", label: "Media Management", description: "Root folders, import monitoring and file naming", group: "library", keywords: ["root folders", "naming", "scan", "import monitoring", "library paths", "monitor", "unmatched"] },
  { id: "quality", label: "Quality", description: "Quality profiles, custom formats and quality definitions", group: "library", keywords: ["profiles", "custom formats", "definitions", "resolution", "1080p", "4k", "upgrade", "cutoff", "release profiles"] },
  { id: "metadata", label: "Metadata", description: "Metadata providers and their health", group: "library", keywords: ["tmdb", "tvdb", "providers", "poster", "fanart", "artwork", "language", "cache", "ratings"] },
  { id: "media-analysis", label: "Media Analysis", description: "FFprobe analysis, reanalysis policy and MKV title cleanup", group: "library", keywords: ["ffprobe", "probe", "mkv", "title cleanup", "cache retention", "reanalysis", "media info"] },
  { id: "import", label: "Import & Migration", description: "Migrate from Sonarr or Radarr and bulk-rename files", group: "library", keywords: ["sonarr", "radarr", "migrate", "migration", "bulk rename", "rename", "existing library"] },
  { id: "import-lists", label: "Import Lists", description: "Lists that add trending and popular titles automatically", group: "library", keywords: ["tmdb lists", "trending", "popular", "trakt", "lists", "auto add", "synclist"] },

  { id: "clients", label: "Download Clients", description: "qBittorrent, SABnzbd, Transmission and NZBGet connections", group: "downloads", keywords: ["qbittorrent", "sabnzbd", "transmission", "nzbget", "torrent client", "usenet client", "path mapping", "save path"] },
  { id: "vpn", label: "VPN", description: "WireGuard tunnel, killswitch and port forwarding", group: "downloads", module: "vpn", keywords: ["wireguard", "mullvad", "azire", "killswitch", "port forward", "tunnel", "proxy"] },

  { id: "media-servers", label: "Media Servers", description: "Connect Plex, Emby or Jellyfin with a URL and API token", group: "people", keywords: ["plex", "emby", "jellyfin", "connect", "token", "api key", "watch history", "server"] },
  { id: "notifications", label: "Notifications", description: "Discord, Telegram, Pushover, email and webhook providers", group: "people", keywords: ["discord", "telegram", "pushover", "email", "webhook", "alerts", "notify"] },

  { id: "general", label: "General", description: "Instance name, theme, date format and scheduled backups", group: "server", keywords: ["instance", "theme", "date format", "backups", "workers", "concurrency"] },
  { id: "storage", label: "Storage", description: "Disk usage, space forecast and file permissions", group: "server", keywords: ["disk", "space", "forecast", "permissions", "puid", "pgid", "usage", "free space"] },
  { id: "transcoding", label: "Transcoding", description: "Transcode profiles, codecs and concurrency", group: "server", keywords: ["transcode", "ffmpeg", "codec", "hardware", "qsv", "vaapi", "h264", "hevc", "opus", "bitrate"] },
  { id: "automation", label: "Automation", description: "Rules that react to downloads, VPN and disk events", group: "server", keywords: ["rules", "triggers", "events", "disk low", "auto"] },
  { id: "modules", label: "Modules", description: "Turn optional Whydah modules on or off", group: "server", keywords: ["features", "enable", "disable", "optional"] },
  { id: "system", label: "System", description: "Health, backups and recovery", group: "server", keywords: ["health", "backup", "restore", "version", "logs"] },

  { id: "subtitles", label: "Subtitles", description: "Subtitle providers, automation and quotas", group: "modules", module: "subtitles", keywords: ["opensubtitles", "language profiles", "quota", "wanted", "sidecar"] },
  { id: "music", label: "Music", description: "Music downloads, streaming quality and Tidal", group: "modules", module: "music", keywords: ["tidal", "streaming", "lossless", "download source", "cache", "subsonic"] },
];

export function settingsGroupLabel(id: SettingsGroupId): string {
  return SETTINGS_GROUPS.find((group) => group.id === id)?.label ?? id;
}
