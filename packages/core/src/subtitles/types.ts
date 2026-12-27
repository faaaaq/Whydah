export type SubtitleProviderKind = "opensubtitles" | "custom";
export interface SubtitleDownload { language: string; format: string; flags: SubtitleFlags[]; downloadUrl: string; providerId: string; fileName?: string; requests?: number; remaining?: number; message?: string; resetTime?: string; resetTimeUtc?: string; }
export interface SubtitleProvider { id: string; name: string; kind: SubtitleProviderKind; apiKeyEnc?: string; enabled: boolean; settings?: Record<string, unknown>; }
export interface SubtitleSearchResult { id: string; providerId: string; fileId?: number; searchId?: string; fileName?: string; release?: string; language: string; format: string; flags: SubtitleFlags[]; movieName: string; movieYear?: number; seasonNumber?: number; episodeNumber?: number; downloadCount?: number; score?: number; hearingImpaired?: boolean; foreignPartsOnly?: boolean; aiTranslated?: boolean; machineTranslated?: boolean; videoHash?: string; bytes: number; downloadUrl: string; }
export type SubtitleFlags = "forced" | "sdh" | "cc" | "default";
export interface OpenSubtitlesConfig { apiKey: string; languages: string[]; minScore: number; }
export interface SubtitleServiceConfig { providers: SubtitleProvider[]; defaultLanguage: string; autoDownload: boolean; }
