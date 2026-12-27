export type TranscodeScope = "item" | "season" | "episode";
export interface TranscodeScopeRecord { id: string; path: string; parsed_release: string | null; parsed_season: number | null; parsed_episode: number | null; ep_season: number | null; ep_episode: number | null; }
export function fileMatchesTranscodeScope(row: TranscodeScopeRecord, scope: TranscodeScope, season: number | undefined, episode: number | undefined): boolean {
  if (scope === "item") return true;
  let release: { season?: number; episodes?: number[] } | null = null;
  try { release = row.parsed_release ? JSON.parse(String(row.parsed_release)) : null; } catch { release = null; }
  const fileSeason = row.ep_season ?? row.parsed_season ?? release?.season ?? null;
  if (scope === "season") return fileSeason === season || release?.season === season;
  if (episode === undefined) return false;
  if (row.ep_season === season && row.ep_episode === episode) return true;
  if (fileSeason !== season) return false;
  if (row.parsed_episode === episode) return true;
  return (release?.episodes ?? []).includes(episode);
}
export function transcodeScopeLabel(scope: TranscodeScope, season: number | undefined, episode: number | undefined): string {
  if (scope === "item") return "all files";
  if (scope === "season") return season === 0 ? "Specials" : `Season ${season}`;
  return `S${String(season ?? 0).padStart(2, "0")}E${String(episode ?? 0).padStart(2, "0")}`;
}
