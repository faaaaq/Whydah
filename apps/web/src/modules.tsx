import { createContext, useContext, useMemo, type ReactNode } from "react";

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

export interface ModuleState {
  id: ModuleId;
  name: string;
  description: string;
  kind: "core" | "feature" | "deployment";
  dependsOn: ModuleId[];
  available: boolean;
  enabled: boolean;
  reason: string | null;
}

export interface LibraryKindDescriptor {
  id: "movie" | "series" | "anime";
  module: ModuleId;
  route: string;
  label: string;
  noun: string;
  singular: string;
  searchNoun: string;
  statusFilters: { id: string; label: string }[];
  capabilities: {
    episodic: boolean;
    movieVersions: boolean;
    absoluteNumbering: boolean;
    animeAudioPolicy: boolean;
  };
}

export interface ModulesResponse {
  modules: ModuleState[];
  capabilities: {
    libraryKinds: LibraryKindDescriptor[];
    embeddedEngines: boolean;
    vpn: boolean;
    restartRequiredForChanges: boolean;
  };
}

const FALLBACK_KINDS: LibraryKindDescriptor[] = [
  {
    id: "movie",
    module: "core",
    route: "movies",
    label: "Movies",
    noun: "movies",
    singular: "Movie",
    searchNoun: "movie",
    statusFilters: [{ id: "all", label: "All" }, { id: "released", label: "Released" }, { id: "upcoming", label: "Not yet released" }],
    capabilities: { episodic: false, movieVersions: true, absoluteNumbering: false, animeAudioPolicy: false },
  },
  {
    id: "series",
    module: "core",
    route: "series",
    label: "TV Shows",
    noun: "TV shows",
    singular: "TV Show",
    searchNoun: "TV show",
    statusFilters: [{ id: "all", label: "All" }, { id: "airing", label: "Airing & upcoming" }, { id: "completed", label: "Completed" }],
    capabilities: { episodic: true, movieVersions: false, absoluteNumbering: false, animeAudioPolicy: false },
  },
  {
    id: "anime",
    module: "anime",
    route: "anime",
    label: "Anime",
    noun: "anime",
    singular: "Anime",
    searchNoun: "anime",
    statusFilters: [{ id: "all", label: "All" }, { id: "airing", label: "Airing & upcoming" }, { id: "completed", label: "Completed" }],
    capabilities: { episodic: true, movieVersions: false, absoluteNumbering: true, animeAudioPolicy: true },
  },
];

export const FALLBACK_MODULES: ModulesResponse = {
  modules: [
    { id: "core", name: "Core", description: "", kind: "core", dependsOn: [], available: true, enabled: true, reason: null },
    { id: "embedded-engines", name: "Embedded download engines", description: "", kind: "deployment", dependsOn: ["core"], available: false, enabled: false, reason: "Not included in this deployment" },
    { id: "vpn", name: "Embedded VPN", description: "", kind: "deployment", dependsOn: ["core", "embedded-engines"], available: false, enabled: false, reason: "Not included in this deployment" },
    { id: "anime", name: "Anime", description: "", kind: "feature", dependsOn: ["core"], available: true, enabled: true, reason: null },
    { id: "playback", name: "Playback tracking", description: "", kind: "feature", dependsOn: ["core"], available: true, enabled: true, reason: null },
    { id: "requests", name: "Requests", description: "", kind: "feature", dependsOn: ["core"], available: true, enabled: true, reason: null },
    { id: "subtitles", name: "Subtitles", description: "", kind: "feature", dependsOn: ["core"], available: true, enabled: false, reason: null },
    { id: "music", name: "Music", description: "", kind: "feature", dependsOn: ["core"], available: true, enabled: false, reason: null },
    { id: "music-server", name: "Music server (Subsonic)", description: "", kind: "feature", dependsOn: ["core", "music"], available: true, enabled: false, reason: "Requires Music" },
  ],
  capabilities: { libraryKinds: FALLBACK_KINDS, embeddedEngines: false, vpn: false, restartRequiredForChanges: true },
};

const ModuleContext = createContext<ModulesResponse>(FALLBACK_MODULES);

export function ModulesProvider({ value, children }: { value: ModulesResponse; children: ReactNode }) {
  return <ModuleContext.Provider value={value}>{children}</ModuleContext.Provider>;
}

export function useModules(): ModulesResponse {
  return useContext(ModuleContext);
}

export function useModuleEnabled(id: ModuleId): boolean {
  const { modules } = useModules();
  return modules.find((module) => module.id === id)?.enabled ?? false;
}

export function useLibraryKinds(): LibraryKindDescriptor[] {
  const { capabilities } = useModules();
  return capabilities.libraryKinds;
}

export function useLibraryKind(id: string): LibraryKindDescriptor | undefined {
  return useLibraryKinds().find((kind) => kind.id === id);
}

export function useKindEnabled(id: string): boolean {
  return useLibraryKinds().some((kind) => kind.id === id);
}

/** Lookup helper for components that only need a label/path. */
export function kindLabel(id: string): string {
  return FALLBACK_KINDS.find((kind) => kind.id === id)?.label ?? id;
}

export function kindPath(id: string): string {
  return FALLBACK_KINDS.find((kind) => kind.id === id)?.route ?? id;
}

/** Memo helper so pages can keep stable arrays in deps. */
export function useEnabledKindIds(): string[] {
  const kinds = useLibraryKinds();
  return useMemo(() => kinds.map((kind) => kind.id), [kinds]);
}
