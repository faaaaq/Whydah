import type { Db } from "../db/index.js";
import { WhydahError } from "../lib/errors.js";
import type { Logger } from "../lib/logger.js";
import { mapTrack, type MusicCatalog } from "./catalog.js";
import type { MusicBrainzClient, MbAlbum, MbArtist, MbTrack } from "./musicbrainz.js";
import { artistGroupKey, artistNamesEqual, editionlessTitleKey, isGenuineMusicBrainzId, matchNameEqual, normalizeArtistName, normalizeMatchName, primaryArtistName, stripFeaturedCredit, } from "./normalize.js";
import type { MusicTrack, ScanFileRow } from "./types.js";
export interface TrackMatch { trackId: string | null; ambiguous: boolean; reason: string; }
export interface MatchOutcome { matched: number; unresolved: number; remaining: number; deferred: number; artistsAdded: number; albumsAdded: number; warnings: string[]; }
function trackMatchesFile(track: { title: string; disc: number; number: number }, file: ScanFileRow): boolean {
  const titleA = normalizeMatchName(stripFeaturedCredit(track.title));
  const titleB = normalizeMatchName(stripFeaturedCredit(file.tagTitle));
  const fullA = normalizeMatchName(track.title);
  const fullB = normalizeMatchName(file.tagTitle);
  const titlesEqual = fullA === fullB || titleA === titleB || matchNameEqual(track.title, file.tagTitle);
  if (!titlesEqual) return false;
  if (file.tagDisc && track.disc !== file.tagDisc) return false;
  if (file.tagTrack && track.number !== file.tagTrack) return false;
  return true;
}
export function matchTrackInAlbum(tracks: MusicTrack[], file: ScanFileRow): TrackMatch {
  if (tracks.length === 0) return { trackId: null, ambiguous: false, reason: "The album has no tracks loaded." };
  if (isGenuineMusicBrainzId(file.tagMusicbrainzTrack)) {
    const byId = tracks.filter((track) => track.musicbrainzId === file.tagMusicbrainzTrack);
    if (byId.length === 1) return { trackId: byId[0]!.id, ambiguous: false, reason: "" };
  }
  if (isGenuineMusicBrainzId(file.tagMusicbrainzRecording)) {
    const byRecording = tracks.filter((track) => track.recordingId === file.tagMusicbrainzRecording);
    if (byRecording.length === 1) return { trackId: byRecording[0]!.id, ambiguous: false, reason: "" };
    if (byRecording.length > 1) {
      const byTitle = byRecording.filter((track) => trackMatchesFile(track, file));
      if (byTitle.length === 1) return { trackId: byTitle[0]!.id, ambiguous: false, reason: "" };
    }
  }
  if (file.tagTrack) {
    const discs = [...new Set(tracks.map((track) => track.disc))];
    let candidates: MusicTrack[];
    if (file.tagDisc) {
      candidates = tracks.filter((track) => track.disc === file.tagDisc && track.number === file.tagTrack);
    } else if (discs.length === 1) {
      candidates = tracks.filter((track) => track.number === file.tagTrack);
    } else {
      candidates = tracks.filter((track) => track.number === file.tagTrack && trackMatchesFile(track, file));
      if (candidates.length === 0) { candidates = tracks.filter((track) => track.number === file.tagTrack); }
    }
    if (candidates.length === 1) {
      if (file.tagTitle && !trackMatchesFile(candidates[0]!, file)) {
      } else {
        return { trackId: candidates[0]!.id, ambiguous: false, reason: "" };
      }
    } else if (candidates.length > 1) {
      const byTitle = candidates.filter((track) => trackMatchesFile(track, file));
      if (byTitle.length === 1) return { trackId: byTitle[0]!.id, ambiguous: false, reason: "" };
      if (byTitle.length > 1) { return { trackId: null, ambiguous: true, reason: "Several tracks share this disc, number and title." }; }
      return { trackId: null, ambiguous: true, reason: "Several tracks share this disc and number." };
    }
  }
  if (file.tagTitle) {
    const exact = tracks.filter((track) => normalizeMatchName(track.title) === normalizeMatchName(file.tagTitle));
    if (exact.length === 1) return { trackId: exact[0]!.id, ambiguous: false, reason: "" };
    if (exact.length > 1) { return { trackId: null, ambiguous: true, reason: "Several tracks in the album have this exact title." }; }
    const stripped = tracks.filter((track) => trackMatchesFile(track, file));
    if (stripped.length === 1) return { trackId: stripped[0]!.id, ambiguous: false, reason: "" };
    if (stripped.length > 1) { return { trackId: null, ambiguous: true, reason: "Several tracks match this title with/without featured credits." }; }
    const edition = editionlessTitleKey(file.tagTitle);
    if (edition) {
      const byEdition = tracks.filter((track) => { const key = normalizeMatchName(track.title); return key === edition || editionlessTitleKey(track.title) === edition; });
      if (byEdition.length === 1) return { trackId: byEdition[0]!.id, ambiguous: false, reason: "" };
    }
  }
  return { trackId: null, ambiguous: false, reason: "No track in the album matches these tags." };
}
export interface MatcherDeps { db: Db; catalog: MusicCatalog; brainz: MusicBrainzClient; logger?: Logger; }
export class MusicMatcher {
  constructor(private readonly deps: MatcherDeps) {}
  /**
   * Matches a tag-derived local artist to MusicBrainz by exact name and
   * reconciles its local catalog albums to MusicBrainz release groups.
   */
  async matchLocalArtist(artistId: string): Promise<{ matched: boolean; albumsLinked: number; message: string; musicbrainzId: string }> {
    const { db, brainz } = this.deps;
    const row = await db.raw.get<Record<string, unknown>>(`SELECT * FROM music_artists WHERE id = ?`, [artistId]);
    if (!row) return { matched: false, albumsLinked: 0, message: "Artist not found.", musicbrainzId: "" };
    const currentMbid = String(row.musicbrainz_id ?? "");
    if (isGenuineMusicBrainzId(currentMbid)) {
      return { matched: true, albumsLinked: 0, message: "This artist is already linked to MusicBrainz.", musicbrainzId: currentMbid };
    }
    const artistName = String(row.name ?? "").trim();
    const targetKey = normalizeArtistName(artistName);
    if (!artistName || !targetKey) return { matched: false, albumsLinked: 0, message: "The artist has no usable name to match.", musicbrainzId: "" };
    const matches: MbArtist[] = [];
    const seenIds = new Set<string>();
    for (let page = 1; page <= 3; page++) {
      const result = await brainz.searchArtists(`artist:"${artistName.replace(/"/g, "")}"`, page, 25);
      for (const candidate of result.artists) {
        if (candidate.id && !seenIds.has(candidate.id) && normalizeArtistName(candidate.name) === targetKey) {
          seenIds.add(candidate.id);
          matches.push(candidate);
        }
      }
      if (result.artists.length < 25) break;
    }
    if (matches.length === 0) {
      return { matched: false, albumsLinked: 0, message: `MusicBrainz has no artist named "${artistName}".`, musicbrainzId: "" };
    }
    const localAlbums = await db.raw.all<Record<string, unknown>>(`SELECT * FROM music_albums WHERE artist_id = ?`, [artistId]);
    const localTitleKeys = new Set<string>();
    for (const album of localAlbums) {
      const key = normalizeMatchName(String(album.title ?? ""));
      if (key) localTitleKeys.add(key);
      const edition = editionlessTitleKey(String(album.title ?? ""));
      if (edition) localTitleKeys.add(edition);
    }
    let chosen: MbArtist | null = null;
    let releases: MbAlbum[] | null = null;
    if (matches.length === 1) {
      chosen = matches[0]!;
    } else {
      let bestScore = 0;
      let tied = false;
      for (const candidate of matches.slice(0, 4)) {
        const candidateReleases = await brainz.getArtistReleaseGroups(candidate.id);
        let score = 0;
        for (const release of candidateReleases) {
          const key = normalizeMatchName(release.title);
          const edition = editionlessTitleKey(release.title);
          if ((key && localTitleKeys.has(key)) || (edition && localTitleKeys.has(edition))) score++;
        }
        if (score > bestScore) {
          bestScore = score;
          chosen = candidate;
          releases = candidateReleases;
          tied = false;
        } else if (score === bestScore && score > 0) {
          tied = true;
        }
      }
      if (!chosen || bestScore === 0 || tied) {
        const names = matches.slice(0, 4).map((candidate) => `${candidate.name}${candidate.disambiguation ? ` (${candidate.disambiguation})` : ""}`).join(", ");
        return { matched: false, albumsLinked: 0, message: `MusicBrainz has ${matches.length} matching artists (${names}); disambiguate them before linking.`, musicbrainzId: "" };
      }
    }
    const conflict = await db.raw.get<{ id: string }>(`SELECT id FROM music_artists WHERE musicbrainz_id = ? AND id != ?`, [chosen.id, artistId]);
    if (conflict) {
      return { matched: false, albumsLinked: 0, message: `MusicBrainz artist ${chosen.name} is already in the catalog as a separate artist.`, musicbrainzId: chosen.id };
    }
    const full = (await brainz.getArtist(chosen.id)) ?? chosen;
    if (!releases) releases = await brainz.getArtistReleaseGroups(chosen.id);
    const now = Date.now();
    await db.raw.run(
      `UPDATE music_artists SET musicbrainz_id = ?, name = ?, sort_name = ?, disambiguation = ?, country = ?, artist_type = ?, overview = ?, image_url = COALESCE(NULLIF(image_url, ''), ?), updated_at = ? WHERE id = ?`,
      [full.id, full.name, full.sortName || full.name, full.disambiguation, full.country, full.type, full.overview, full.imageUrl, now, artistId],
    );
    let albumsLinked = 0;
    for (const albumRow of localAlbums) {
      const albumId = String(albumRow.id);
      const currentAlbumMbid = String(albumRow.musicbrainz_id ?? "");
      let release: MbAlbum | null = currentAlbumMbid ? releases.find((entry) => entry.musicbrainzId === currentAlbumMbid) ?? null : null;
      if (!release) {
        const title = String(albumRow.title ?? "");
        const titleKey = normalizeMatchName(title);
        const editionKey = editionlessTitleKey(title);
        let candidates = releases.filter((entry) => {
          const key = normalizeMatchName(entry.title);
          if (!key || !titleKey) return false;
          return key === titleKey || (editionKey && (key === editionKey || editionlessTitleKey(entry.title) === titleKey));
        });
        if (candidates.length > 1 && albumRow.year !== null && albumRow.year !== undefined) {
          const year = Number(albumRow.year);
          const byYear = candidates.filter((entry) => entry.year === year);
          if (byYear.length > 0) candidates = byYear;
        }
        if (candidates.length === 1) release = candidates[0]!;
      }
      if (!release) continue;
      const duplicate = localAlbums.some((other) => String(other.id) !== albumId && String(other.musicbrainz_id ?? "") === release.musicbrainzId);
      if (duplicate) continue;
      await db.raw.run(
        `UPDATE music_albums SET musicbrainz_id = ?, title = ?, primary_type = ?, secondary_types = ?, year = ?, release_date = ?, cover_url = COALESCE(NULLIF(cover_url, ''), ?), updated_at = ? WHERE id = ?`,
        [release.musicbrainzId, release.title, release.primaryType, release.secondaryTypes, release.year, release.releaseDate, release.coverUrl, now, albumId],
      );
      albumsLinked++;
    }
    return {
      matched: true,
      albumsLinked,
      message: `Matched to MusicBrainz as ${full.name}${full.disambiguation ? ` (${full.disambiguation})` : ""}${albumsLinked ? `; linked ${albumsLinked} catalog album${albumsLinked === 1 ? "" : "s"}` : ""}.`,
      musicbrainzId: full.id,
    };
  }
  async findSavedAlbum(file: ScanFileRow): Promise<{ albumId: string; artistId: string } | null> {
    const { db } = this.deps;
    const rg = file.tagMusicbrainzReleaseGroup;
    if (isGenuineMusicBrainzId(rg)) {
      const row = await db.raw.get<{ id: string; artist_id: string }>(`SELECT id, artist_id FROM music_albums WHERE musicbrainz_id = ? LIMIT 1`, [rg],);
      if (row) return { albumId: row.id, artistId: row.artist_id };
    }
    const artistName = file.tagAlbumArtist || file.tagArtist;
    const albumTitle = file.tagAlbum;
    if (!artistName || !albumTitle) return null;
    const rows = await db.raw.all<{ id: string; artist_id: string; title: string; artist_name: string; musicbrainz_id: string }>(
      `SELECT al.id, al.artist_id, al.title, al.musicbrainz_id, a.name AS artist_name
       FROM music_albums al JOIN music_artists a ON a.id = al.artist_id`,
    );
    const titleKey = normalizeMatchName(albumTitle);
    const albumArtistKey = artistGroupKey(artistName);
    const matches = rows.filter((row) => {
      const rowTitle = normalizeMatchName(row.title);
      if (rowTitle !== titleKey && editionlessTitleKey(row.title) !== titleKey) return false;
      if (artistNamesEqual(row.artist_name, artistName)) return true;
      return artistGroupKey(row.artist_name) === "various artists" && false;
    });
    if (matches.length === 1) return { albumId: matches[0]!.id, artistId: matches[0]!.artist_id };
    if (matches.length > 1) {
      const artistExact = matches.filter((row) => normalizeArtistName(row.artist_name) === normalizeArtistName(artistName));
      if (artistExact.length === 1) return { albumId: artistExact[0]!.id, artistId: artistExact[0]!.artist_id };
      const withFiles = await Promise.all(matches.map(async (row) => ({ row, count: (await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_files WHERE album_id = ?`, [row.id]))?.n ?? 0, })),);
      withFiles.sort((a, b) => b.count - a.count);
      if (withFiles[0]!.count > (withFiles[1]?.count ?? 0)) { return { albumId: withFiles[0]!.row.id, artistId: withFiles[0]!.row.artist_id }; }
      return null;
    }
    void albumArtistKey;
    return null;
  }
  async matchLocally(file: ScanFileRow): Promise<{ artistId: string; albumId: string; trackId: string } | null> {
    const { catalog } = this.deps;
    const saved = await this.findSavedAlbum(file);
    if (saved) {
      const tracks = (await this.deps.db.raw.all<Record<string, unknown>>(`SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc, number, id`, [saved.albumId],)).map(mapTrack);
      if (tracks.length > 0) {
        const match = matchTrackInAlbum(tracks, file);
        if (match.trackId) return { artistId: saved.artistId, albumId: saved.albumId, trackId: match.trackId };
      }
    }
    const artistName = file.tagAlbumArtist || file.tagArtist;
    if (artistName && file.tagAlbum && file.tagTitle && file.tagTrack && file.tagTrack > 0) {
      try {
        const result = await catalog.ensureLocalTrackFromTags({
          artistName: file.tagArtist || artistName, albumArtist: artistName, albumTitle: file.tagAlbum, title: file.tagTitle,
          disc: file.tagDisc ?? 1, number: file.tagTrack, durationMs: file.durationMs, year: file.tagYear,
          musicbrainzArtistId: file.tagMusicbrainzArtist, musicbrainzAlbumArtistId: "",
          releaseGroupMbId: isGenuineMusicBrainzId(file.tagMusicbrainzReleaseGroup) ? file.tagMusicbrainzReleaseGroup : undefined,
          musicbrainzAlbumId: isGenuineMusicBrainzId(file.tagMusicbrainzAlbum) ? file.tagMusicbrainzAlbum : undefined,
          musicbrainzTrackId: isGenuineMusicBrainzId(file.tagMusicbrainzTrack) ? file.tagMusicbrainzTrack : undefined,
          recordingId: file.tagMusicbrainzRecording,
        });
        return { artistId: result.artist.id, albumId: result.album.id, trackId: result.track.id };
      } catch (err) {
        if (err instanceof WhydahError && err.code === "music_local_track" && !file.tagDisc && file.tagAlbum) {
          try {
            const result = await catalog.ensureLocalTrackFromTags({
              artistName: file.tagArtist || artistName, albumArtist: artistName, albumTitle: file.tagAlbum, title: file.tagTitle,
              disc: 1, number: 0, durationMs: file.durationMs, year: file.tagYear,
            }, { allowLateNumber: true });
            return { artistId: result.artist.id, albumId: result.album.id, trackId: result.track.id };
          } catch { return null; }
        }
        if (err instanceof WhydahError && err.code === "music_local_track") { return null; }
        throw err;
      }
    }
    return null;
  }
  async discoverForFile(file: ScanFileRow): Promise<{ artistId: string; albumId: string; trackId: string } | null> {
    const { brainz, catalog, logger } = this.deps;
    const releaseGroupId = isGenuineMusicBrainzId(file.tagMusicbrainzReleaseGroup) ? file.tagMusicbrainzReleaseGroup : "";
    let album: MbAlbum | null = null;
    let artistName = file.tagAlbumArtist || file.tagArtist;
    try {
      if (releaseGroupId) {
        const result = await brainz.getReleaseGroup(releaseGroupId);
        if (result) {
          album = result.album;
          artistName = result.artist?.name ?? artistName;
          if (result.artist) await catalog.resolveArtist(result.artist);
        }
      }
      if (!album) {
        if (!artistName || !file.tagAlbum) return null;
        const artistKey = normalizeArtistName(artistName);
        let artistMatch: { id: string; name: string } | null = null;
        for (let page = 1; page <= 5 && !artistMatch; page++) {
          const pageResult = await brainz.searchArtists(`artist:"${artistName.replace(/"/g, "")}"`, page, 25);
          const exact = pageResult.artists.filter((candidate) => normalizeArtistName(candidate.name) === artistKey);
          if (exact.length === 1) artistMatch = { id: exact[0]!.id, name: exact[0]!.name };
          else if (exact.length > 1) return null;
          if (pageResult.artists.length < 25) break;
        }
        const artistMbId = isGenuineMusicBrainzId(file.tagMusicbrainzArtist) ? file.tagMusicbrainzArtist : "";
        const lookupId = artistMbId || artistMatch?.id;
        if (!lookupId) return null;
        const releases = await brainz.getArtistReleaseGroups(lookupId);
        const titleKey = normalizeMatchName(file.tagAlbum);
        let exact = releases.filter((release) => normalizeMatchName(release.title) === titleKey);
        if (exact.length > 1 && file.tagYear) {
          const byYear = exact.filter((release) => release.year === file.tagYear);
          if (byYear.length >= 1) exact = byYear;
        }
        if (exact.length !== 1) return null;
        album = exact[0]!;
      }
      if (!album) return null;
      const mbArtist = album.artistId ? await brainz.getArtist(album.artistId) : null;
      const tracks: MbTrack[] = await brainz.getReleaseGroupTracks(album.musicbrainzId);
      if (!tracks.length) return null;
      const artistRow = mbArtist ? (await catalog.addArtistFromMusicBrainz(mbArtist)).artist : await catalog.findOrCreateLocalArtist({ name: artistName || album.artistName || "Unknown Artist", musicbrainzId: album.artistId });
      const { album: savedAlbum } = await catalog.addAlbumFromMusicBrainz(artistRow, album, tracks);
      const savedTracks = (await this.deps.db.raw.all<Record<string, unknown>>(`SELECT * FROM music_tracks WHERE album_id = ? ORDER BY disc, number, id`, [savedAlbum.id],)).map(mapTrack);
      let chosen: TrackMatch = matchTrackInAlbum(savedTracks, file);
      if (!chosen.trackId) {
        const title = stripFeaturedCredit(file.tagTitle);
        const searchArtist = primaryArtistName(file.tagArtist) ?? file.tagArtist ?? artistName;
        if (title && searchArtist) {
          const hits = await brainz.searchRecordings(`recording:"${title.replace(/"/g, "")}" AND artist:"${searchArtist.replace(/"/g, "")}"`, 25,);
          const scored = hits.map((hit) => {
            let score = 0;
            if (artistNamesEqual(hit.artist, file.tagArtist || artistName || "")) score += 0.45;
            if (matchNameEqual(hit.title, title) || normalizeMatchName(hit.title) === normalizeMatchName(title)) score += 0.45;
            if (hit.durationMs > 0 && file.durationMs > 0) {
              const tolerance = Math.max(2000, file.durationMs * 0.03);
              if (Math.abs(hit.durationMs - file.durationMs) <= tolerance) score += 0.1;
            }
            return { hit, score };
          });
          scored.sort((a, b) => b.score - a.score);
          const top = scored[0];
          const second = scored[1];
          if (top && top.score >= 0.85 && (!second || second.score < top.score)) {
            const trackByRecording = savedTracks.find((track) => track.recordingId === top.hit.recordingId);
            if (trackByRecording) chosen = { trackId: trackByRecording.id, ambiguous: false, reason: "" };
          }
        }
      }
      if (!chosen.trackId) { return null; }
      return { artistId: artistRow.id, albumId: savedAlbum.id, trackId: chosen.trackId };
    } catch (err) {
      logger?.warn({ err, relativePath: file.relativePath }, "music discovery failed");
      return null;
    }
  }
  async matchScanFiles(scanId: string, opts: { fileIds?: string[]; all?: boolean; providerDiscovery?: boolean; limit?: number; onProgress?: (done: number) => Promise<void> | void } = {},): Promise<MatchOutcome> {
    const { db } = this.deps;
    const rows = await db.raw.all<Record<string, unknown>>(`SELECT * FROM music_scan_files WHERE scan_id = ? AND state = 'unresolved' ORDER BY relative_path ASC`, [scanId],);
    let files = rows.map(rowToScanFile);
    if (opts.fileIds?.length) {
      const allowed = new Set(opts.fileIds);
      files = files.filter((file) => allowed.has(file.id));
    }
    const limit = opts.limit ?? 500;
    const deferred = Math.max(0, files.length - limit);
    files = files.slice(0, limit);
    const outcome: MatchOutcome = { matched: 0, unresolved: 0, remaining: 0, deferred, artistsAdded: 0, albumsAdded: 0, warnings: [], };
    let done = 0;
    for (const file of files) {
      let result: { artistId: string; albumId: string; trackId: string } | null = null;
      let reason = "No saved catalog album or complete tags match this file.";
      try {
        result = await this.matchLocally(file);
        if (!result && opts.providerDiscovery) {
          result = await this.discoverForFile(file);
          if (!result) reason = "MusicBrainz discovery found no unique matching album.";
        }
      } catch (err) {
        if (err instanceof WhydahError && err.code === "music_rate_limited") { outcome.warnings.push(err.message); break; }
        reason = err instanceof Error ? err.message : String(err);
      }
      if (result) {
        await db.raw.run(`UPDATE music_scan_files SET artist_id = ?, album_id = ?, track_id = ?, state = 'matched', ambiguous = 0, error = '', updated_at = ? WHERE id = ?`, [result.artistId, result.albumId, result.trackId, Date.now(), file.id],);
        outcome.matched++;
      } else {
        await db.raw.run(`UPDATE music_scan_files SET state = 'unresolved', error = ?, updated_at = ? WHERE id = ?`, [reason.slice(0, 500), Date.now(), file.id],);
      }
      done++;
      await opts.onProgress?.(done);
    }
    const remaining = await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_scan_files WHERE scan_id = ? AND state = 'unresolved'`, [scanId],);
    outcome.remaining = remaining?.n ?? 0;
    return outcome;
  }
}
export function rowToScanFile(row: Record<string, unknown>): ScanFileRow {
  return {
    id: String(row.id), scanId: String(row.scan_id), root: String(row.root ?? ""), relativePath: String(row.relative_path),
    sizeBytes: Number(row.size_bytes ?? 0), modifiedAt: Number(row.modified_at ?? 0), sha256: String(row.sha256 ?? ""),
    format: String(row.format ?? ""), durationMs: Number(row.duration_ms ?? 0), bitrate: Number(row.bitrate ?? 0),
    sampleRate: Number(row.sample_rate ?? 0), channels: Number(row.channels ?? 0), tagArtist: String(row.tag_artist ?? ""),
    tagAlbumArtist: String(row.tag_album_artist ?? ""), tagAlbum: String(row.tag_album ?? ""), tagTitle: String(row.tag_title ?? ""),
    tagTrack: row.tag_track === null || row.tag_track === undefined ? null : Number(row.tag_track),
    tagDisc: row.tag_disc === null || row.tag_disc === undefined ? null : Number(row.tag_disc),
    tagYear: row.tag_year === null || row.tag_year === undefined ? null : Number(row.tag_year),
    tagMusicbrainzArtist: String(row.tag_musicbrainz_artist ?? ""), tagMusicbrainzAlbum: String(row.tag_musicbrainz_album ?? ""),
    tagMusicbrainzReleaseGroup: String(row.tag_musicbrainz_release_group ?? ""), tagMusicbrainzTrack: String(row.tag_musicbrainz_track ?? ""),
    tagMusicbrainzRecording: String(row.tag_musicbrainz_recording ?? ""), tagJson: String(row.tag_json ?? "{}"),
    artistId: row.artist_id ? String(row.artist_id) : null, albumId: row.album_id ? String(row.album_id) : null, trackId: row.track_id ? String(row.track_id) : null,
    ambiguous: row.ambiguous === 1 || row.ambiguous === true || row.ambiguous === "1",
    state: (String(row.state ?? "unresolved") as ScanFileRow["state"]), error: String(row.error ?? ""),
  };
}
