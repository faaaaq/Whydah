import { DatabaseSync } from "node:sqlite";
import type { Db } from "../db/index.js";
import { WhydahError } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";

type Row = Record<string, unknown>;

export interface MediaMonkeyImportOptions {
  importRatings?: boolean;
  importPlaylists?: boolean;
}

export interface MediaMonkeyImportResult {
  songs: { total: number; matched: number; unmatched: number };
  ratings: { imported: number; unchanged: number; unmatched: number; ignored: number };
  playlists: {
    total: number;
    created: number;
    updated: number;
    unchanged: number;
    skipped: number;
    tracksAdded: number;
    tracksMatched: number;
    tracksUnmatched: number;
  };
  unmatchedSongs: Array<{ title: string; artist: string; album: string }>;
}

interface SourceSong {
  id: string;
  title: string;
  artist: string;
  album: string;
  path: string;
  rating: number | null;
  durationMs: number;
}

interface CatalogTrack {
  id: string;
  title: string;
  artist: string;
  album: string;
  durationMs: number;
  rating: number;
  paths: string[];
}

function quoteIdent(name: string): string {
  return `"${name.replace(/"/g, '""')}"`;
}

function normalizeText(value: unknown): string {
  return String(value ?? "")
    .normalize("NFKD")
    .replace(/\p{M}+/gu, "")
    .toLowerCase()
    .replace(/&/g, " and ")
    .replace(/[^\p{L}\p{N}]+/gu, " ")
    .trim()
    .replace(/^the\s+/, "");
}

function normalizePath(value: unknown): string {
  return String(value ?? "").trim().replace(/\\/g, "/").replace(/\/+/g, "/").toLowerCase();
}

function pathParts(value: string): string[] {
  return normalizePath(value).split("/").filter(Boolean);
}

function columnMap(columns: Row[]): Map<string, string> {
  return new Map(columns.map((column) => [String(column.name).toLowerCase(), String(column.name)]));
}

function pickColumn(columns: Map<string, string>, candidates: string[]): string | undefined {
  for (const candidate of candidates) {
    const found = columns.get(candidate);
    if (found) return found;
  }
  return undefined;
}

function tableInfo(source: DatabaseSync, table: string): Map<string, string> {
  return columnMap(source.prepare(`PRAGMA table_info(${quoteIdent(table)})`).all() as Row[]);
}

function tablesOf(source: DatabaseSync): string[] {
  return (source.prepare("SELECT name FROM sqlite_master WHERE type = 'table'").all() as Row[])
    .map((row) => String(row.name ?? ""))
    .filter(Boolean);
}

function buildTrackLookup(tracks: CatalogTrack[]) {
  const byMeta = new Map<string, CatalogTrack[]>();
  const byTitleArtist = new Map<string, CatalogTrack[]>();
  const byTitle = new Map<string, CatalogTrack[]>();
  const byPath = new Map<string, CatalogTrack[]>();
  const byTail3 = new Map<string, CatalogTrack[]>();
  const byTail2 = new Map<string, CatalogTrack[]>();
  const push = (map: Map<string, CatalogTrack[]>, key: string, track: CatalogTrack) => {
    if (!key) return;
    const list = map.get(key) ?? [];
    list.push(track);
    map.set(key, list);
  };
  for (const track of tracks) {
    const title = normalizeText(track.title);
    const artist = normalizeText(track.artist);
    const album = normalizeText(track.album);
    push(byMeta, `${title}|${artist}|${album}`, track);
    push(byTitleArtist, `${title}|${artist}`, track);
    push(byTitle, title, track);
    for (const filePath of track.paths) {
      const normalized = normalizePath(filePath);
      const parts = pathParts(filePath);
      push(byPath, normalized, track);
      if (parts.length >= 3) push(byTail3, parts.slice(-3).join("/"), track);
      if (parts.length >= 2) push(byTail2, parts.slice(-2).join("/"), track);
    }
  }
  return { byMeta, byTitleArtist, byTitle, byPath, byTail3, byTail2 };
}

function chooseCandidate(candidates: CatalogTrack[] | undefined, song: SourceSong): CatalogTrack | null {
  if (!candidates?.length) return null;
  const unique = [...new Map(candidates.map((track) => [track.id, track])).values()];
  if (unique.length === 1) return unique[0]!;
  if (song.durationMs > 0) {
    const near = unique.filter((track) => track.durationMs > 0 && Math.abs(track.durationMs - song.durationMs) <= 3000);
    if (near.length === 1) return near[0]!;
  }
  return null;
}

export class MediaMonkeyImporter {
  constructor(private readonly deps: { db: Db }) {}

  async importDatabase(filePath: string, options: MediaMonkeyImportOptions = {}): Promise<MediaMonkeyImportResult> {
    const importRatings = options.importRatings !== false;
    const importPlaylists = options.importPlaylists !== false;
    let source: DatabaseSync;
    try {
      source = new DatabaseSync(filePath, { readOnly: true });
      source.prepare("PRAGMA query_only = ON;").run();
    } catch (error) {
      throw new WhydahError("mediamonkey_invalid_database", `Could not open MediaMonkey database: ${error instanceof Error ? error.message : String(error)}`, { status: 400 });
    }

    try {
      const tables = tablesOf(source);
      const tableByLower = new Map(tables.map((table) => [table.toLowerCase(), table]));
      const songsTable = tableByLower.get("songs") ?? tableByLower.get("song");
      if (!songsTable) {
        throw new WhydahError("mediamonkey_invalid_database", "This SQLite database does not contain a MediaMonkey Songs table.", { status: 400 });
      }
      const songCols = tableInfo(source, songsTable);
      const songIdCol = pickColumn(songCols, ["id", "songid", "song_id"]);
      const titleCol = pickColumn(songCols, ["songtitle", "song_title", "title"]);
      const artistCol = pickColumn(songCols, ["artist", "artistname", "artist_name"]);
      const albumCol = pickColumn(songCols, ["album", "albumtitle", "album_title"]);
      if (!songIdCol || !titleCol) {
        throw new WhydahError("mediamonkey_invalid_database", "The MediaMonkey Songs table is missing its ID or title columns.", { status: 400 });
      }
      const ratingCol = pickColumn(songCols, ["rating"]);
      const pathCol = pickColumn(songCols, ["path", "filepath", "file_path", "fullpath", "full_path"]);
      const filenameCol = pickColumn(songCols, ["filename", "file_name"]);
      const durationCol = pickColumn(songCols, ["songlength", "duration", "duration_ms", "length"]);

      const songRows = source.prepare(`SELECT * FROM ${quoteIdent(songsTable)}`).all() as Row[];
      const songs: SourceSong[] = songRows.map((row) => {
        const pathValue = pathCol ? String(row[pathCol] ?? "") : "";
        const filenameValue = filenameCol ? String(row[filenameCol] ?? "") : "";
        const combinedPath = pathValue && filenameValue && !normalizePath(pathValue).endsWith(`/${normalizePath(filenameValue)}`)
          ? `${pathValue.replace(/[\\/]$/, "")}/${filenameValue}`
          : filenameValue || pathValue;
        const rawRating = ratingCol ? Number(row[ratingCol]) : null;
        const rawDuration = durationCol ? Number(row[durationCol]) : 0;
        return {
          id: String(row[songIdCol] ?? ""),
          title: String(row[titleCol] ?? ""),
          artist: artistCol ? String(row[artistCol] ?? "") : "",
          album: albumCol ? String(row[albumCol] ?? "") : "",
          path: combinedPath,
          rating: rawRating === null || !Number.isFinite(rawRating) ? null : rawRating,
          durationMs: Number.isFinite(rawDuration) ? rawDuration : 0,
        };
      });

      const catalogRows = await this.deps.db.raw.all<Row>(
        `SELECT t.id, t.title, t.duration_ms, t.rating,
           al.title AS album_title, a.name AS artist_name
         FROM music_tracks t
         JOIN music_albums al ON al.id = t.album_id
         JOIN music_artists a ON a.id = al.artist_id`,
      );
      const fileRows = await this.deps.db.raw.all<Row>(
        `SELECT track_id, root, relative_path FROM music_files
         WHERE track_id IS NOT NULL AND variant_role = 'primary'`,
      );
      const pathsByTrack = new Map<string, string[]>();
      for (const file of fileRows) {
        const trackId = String(file.track_id);
        const list = pathsByTrack.get(trackId) ?? [];
        list.push(`${String(file.root ?? "")}/${String(file.relative_path ?? "")}`);
        pathsByTrack.set(trackId, list);
      }
      const tracks: CatalogTrack[] = catalogRows.map((row) => ({
        id: String(row.id),
        title: String(row.title ?? ""),
        artist: String(row.artist_name ?? ""),
        album: String(row.album_title ?? ""),
        durationMs: Number(row.duration_ms ?? 0) || 0,
        rating: Number(row.rating ?? 0) || 0,
        paths: pathsByTrack.get(String(row.id)) ?? [],
      }));
      const lookup = buildTrackLookup(tracks);

      const resolveSong = (song: SourceSong): CatalogTrack | null => {
        if (song.path) {
          const normalizedPath = normalizePath(song.path);
          const parts = pathParts(song.path);
          const pathTries = [
            lookup.byPath.get(normalizedPath),
            parts.length >= 3 ? lookup.byTail3.get(parts.slice(-3).join("/")) : undefined,
            parts.length >= 2 ? lookup.byTail2.get(parts.slice(-2).join("/")) : undefined,
          ];
          for (const candidate of pathTries) {
            const chosen = chooseCandidate(candidate, song);
            if (chosen) return chosen;
          }
        }
        const title = normalizeText(song.title);
        const artist = normalizeText(song.artist);
        const album = normalizeText(song.album);
        for (const candidate of [
          lookup.byMeta.get(`${title}|${artist}|${album}`),
          lookup.byTitleArtist.get(`${title}|${artist}`),
          lookup.byTitle.get(title),
        ]) {
          const chosen = chooseCandidate(candidate, song);
          if (chosen) return chosen;
        }
        return null;
      };

      const matchedBySourceId = new Map<string, CatalogTrack>();
      const unmatchedSamples: Array<{ title: string; artist: string; album: string }> = [];
      for (const song of songs) {
        const track = resolveSong(song);
        if (track) matchedBySourceId.set(song.id, track);
        else if (unmatchedSamples.length < 25) unmatchedSamples.push({ title: song.title, artist: song.artist, album: song.album });
      }

      const result: MediaMonkeyImportResult = {
        songs: { total: songs.length, matched: matchedBySourceId.size, unmatched: songs.length - matchedBySourceId.size },
        ratings: { imported: 0, unchanged: 0, unmatched: 0, ignored: 0 },
        playlists: { total: 0, created: 0, updated: 0, unchanged: 0, skipped: 0, tracksAdded: 0, tracksMatched: 0, tracksUnmatched: 0 },
        unmatchedSongs: unmatchedSamples,
      };

      if (importRatings && ratingCol) {
        const updates: Array<{ trackId: string; rating: number }> = [];
        for (const song of songs) {
          if (song.rating === null) { result.ratings.ignored++; continue; }
          if (song.rating <= 0) { result.ratings.ignored++; continue; }
          const normalized = Math.min(100, Math.max(10, Math.round(song.rating / 10) * 10));
          const track = matchedBySourceId.get(song.id);
          if (!track) { result.ratings.unmatched++; continue; }
          if (track.rating === normalized) { result.ratings.unchanged++; continue; }
          updates.push({ trackId: track.id, rating: normalized });
          track.rating = normalized;
        }
        const deduped = [...new Map(updates.map((entry) => [entry.trackId, entry])).values()];
        const now = Date.now();
        await this.deps.db.raw.transaction(async () => {
          for (const update of deduped) {
            await this.deps.db.raw.run(`UPDATE music_tracks SET rating = ?, updated_at = ? WHERE id = ?`, [update.rating, now, update.trackId]);
          }
        });
        result.ratings.imported = deduped.length;
      } else if (importRatings) {
        result.ratings.ignored = songs.length;
      }

      if (importPlaylists) {
        const playlistsTable = tableByLower.get("playlists");
        if (playlistsTable) {
          const playlistCols = tableInfo(source, playlistsTable);
          const playlistIdCol = pickColumn(playlistCols, ["id", "playlistid", "playlist_id"]);
          const playlistNameCol = pickColumn(playlistCols, ["playlistname", "playlist_name", "name", "title"]);
          const autoCol = pickColumn(playlistCols, ["isautoplaylist", "autoplaylist", "auto_playlist", "is_auto_playlist"]);
          const queryCol = pickColumn(playlistCols, ["querydata", "query_data"]);
          const mappingTable = tables.find((table) => {
            const lower = table.toLowerCase();
            if (lower === playlistsTable.toLowerCase() || lower === songsTable.toLowerCase()) return false;
            const cols = tableInfo(source, table);
            const hasPlaylist = Boolean(pickColumn(cols, ["idplaylist", "playlistid", "playlist_id", "id_playlist"]));
            const hasSong = Boolean(pickColumn(cols, ["idsong", "songid", "song_id", "id_song", "trackid", "track_id"]));
            return hasPlaylist && hasSong && (lower.includes("playlist") || lower.includes("song"));
          });
          if (playlistIdCol && playlistNameCol && mappingTable) {
            const cols = tableInfo(source, mappingTable);
            const linkPlaylistCol = pickColumn(cols, ["idplaylist", "playlistid", "playlist_id", "id_playlist"])!;
            const linkSongCol = pickColumn(cols, ["idsong", "songid", "song_id", "id_song", "trackid", "track_id"])!;
            const orderCol = pickColumn(cols, ["songorder", "sortorder", "sort_order", "position", "order", "trackorder", "track_order"]);
            const playlistRows = source.prepare(`SELECT * FROM ${quoteIdent(playlistsTable)}`).all() as Row[];
            const links = source.prepare(`SELECT * FROM ${quoteIdent(mappingTable)}`).all() as Row[];
            const linksByPlaylist = new Map<string, Array<{ songId: string; order: number }>>();
            links.forEach((link, index) => {
              const playlistId = String(link[linkPlaylistCol] ?? "");
              const songId = String(link[linkSongCol] ?? "");
              const order = orderCol ? Number(link[orderCol]) : index;
              const list = linksByPlaylist.get(playlistId) ?? [];
              list.push({ songId, order: Number.isFinite(order) ? order : index });
              linksByPlaylist.set(playlistId, list);
            });
            for (const playlist of playlistRows) {
              result.playlists.total++;
              if (autoCol && Boolean(playlist[autoCol])) { result.playlists.skipped++; continue; }
              if (queryCol && String(playlist[queryCol] ?? "").trim()) { result.playlists.skipped++; continue; }
              const name = String(playlist[playlistNameCol] ?? "").trim().slice(0, 100);
              if (!name) { result.playlists.skipped++; continue; }
              const linkRows = (linksByPlaylist.get(String(playlist[playlistIdCol] ?? "")) ?? []).sort((a, b) => a.order - b.order);
              const trackIds: string[] = [];
              const seen = new Set<string>();
              for (const linkRow of linkRows) {
                const track = matchedBySourceId.get(linkRow.songId);
                if (!track) { result.playlists.tracksUnmatched++; continue; }
                result.playlists.tracksMatched++;
                if (seen.has(track.id)) continue;
                seen.add(track.id);
                if (trackIds.length < 10_000) trackIds.push(track.id);
              }
              if (trackIds.length === 0) { result.playlists.skipped++; continue; }
              const existing = await this.deps.db.raw.get<{ id: string; revision: number }>(
                `SELECT id, revision FROM music_library_playlists WHERE lower(name) = lower(?) ORDER BY created_at ASC LIMIT 1`,
                [name],
              );
              const now = Date.now();
              if (!existing) {
                const id = ulid();
                await this.deps.db.raw.transaction(async () => {
                  await this.deps.db.raw.run(
                    `INSERT INTO music_library_playlists (id, name, revision, created_at, updated_at) VALUES (?, ?, 1, ?, ?)`,
                    [id, name, now, now],
                  );
                  for (let index = 0; index < trackIds.length; index++) {
                    await this.deps.db.raw.run(
                      `INSERT INTO music_library_playlist_entries (playlist_id, track_id, position) VALUES (?, ?, ?)`,
                      [id, trackIds[index], index + 1],
                    );
                  }
                });
                result.playlists.created++;
                result.playlists.tracksAdded += trackIds.length;
              } else {
                const currentRows = await this.deps.db.raw.all<{ track_id: string }>(
                  `SELECT track_id FROM music_library_playlist_entries WHERE playlist_id = ? ORDER BY position ASC`,
                  [existing.id],
                );
                const existingIds = new Set(currentRows.map((row) => row.track_id));
                const missing = trackIds.filter((trackId) => !existingIds.has(trackId));
                if (missing.length === 0) {
                  result.playlists.unchanged++;
                } else {
                  await this.deps.db.raw.transaction(async () => {
                    let position = currentRows.length;
                    for (const trackId of missing) {
                      position++;
                      await this.deps.db.raw.run(
                        `INSERT INTO music_library_playlist_entries (playlist_id, track_id, position) VALUES (?, ?, ?)`,
                        [existing.id, trackId, position],
                      );
                    }
                    await this.deps.db.raw.run(
                      `UPDATE music_library_playlists SET revision = revision + 1, updated_at = ? WHERE id = ?`,
                      [now, existing.id],
                    );
                  });
                  result.playlists.updated++;
                  result.playlists.tracksAdded += missing.length;
                }
              }
            }
          }
        }
      }
      return result;
    } finally {
      try { source.close(); } catch { /* ignore close failure */ }
    }
  }
}
