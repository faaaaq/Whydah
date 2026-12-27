import type { ModuleId } from "./manifest.js";

export type LibraryKindId = "movie" | "series" | "anime";
export interface LibraryKindCapabilities { episodic: boolean; movieVersions: boolean; absoluteNumbering: boolean; animeAudioPolicy: boolean; }
export interface LibraryKindDescriptor { id: LibraryKindId; module: ModuleId; route: string; label: string; noun: string; singular: string; searchNoun: string; statusFilters: readonly { id: string; label: string }[]; capabilities: LibraryKindCapabilities; }
export const LIBRARY_KINDS: readonly LibraryKindDescriptor[] = [
  { id: "movie", module: "core", route: "movies", label: "Movies", noun: "movies", singular: "Movie", searchNoun: "movie", statusFilters: [{ id: "all", label: "All" }, { id: "released", label: "Released" }, { id: "upcoming", label: "Not yet released" }], capabilities: { episodic: false, movieVersions: true, absoluteNumbering: false, animeAudioPolicy: false } },
  { id: "series", module: "core", route: "series", label: "TV Shows", noun: "TV shows", singular: "TV Show", searchNoun: "TV show", statusFilters: [{ id: "all", label: "All" }, { id: "airing", label: "Airing & upcoming" }, { id: "completed", label: "Completed" }], capabilities: { episodic: true, movieVersions: false, absoluteNumbering: false, animeAudioPolicy: false } },
  { id: "anime", module: "anime", route: "anime", label: "Anime", noun: "anime", singular: "Anime", searchNoun: "anime", statusFilters: [{ id: "all", label: "All" }, { id: "airing", label: "Airing & upcoming" }, { id: "completed", label: "Completed" }], capabilities: { episodic: true, movieVersions: false, absoluteNumbering: true, animeAudioPolicy: true } },
] as const;
export function libraryKind(id: string): LibraryKindDescriptor | undefined { return LIBRARY_KINDS.find((kind) => kind.id === id); }
export function libraryKindsForModules(isEnabled: (id: ModuleId) => boolean): LibraryKindDescriptor[] { return LIBRARY_KINDS.filter((kind) => isEnabled(kind.module)); }
export function isEpisodicKind(id: string): boolean { return libraryKind(id)?.capabilities.episodic ?? false; }
export function usesAnimeAudioPolicy(id: string): boolean { return libraryKind(id)?.capabilities.animeAudioPolicy ?? id === "anime"; }
export function usesAbsoluteNumbering(id: string): boolean { return libraryKind(id)?.capabilities.absoluteNumbering ?? id === "anime"; }
