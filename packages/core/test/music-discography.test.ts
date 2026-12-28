import { describe, expect, it } from "vitest";
import { createSqliteDb } from "../src/db/sqlite.js";
import { migrate } from "../src/db/migrate.js";
import type { Db } from "../src/db/index.js";
import { MusicCatalog } from "../src/music/catalog.js";
import { MusicDiscographyService, type TidalDiscographyAccess } from "../src/music/discography.js";
import { MusicMatcher } from "../src/music/matcher.js";
import type { MusicBrainzClient, MbAlbum, MbArtist } from "../src/music/musicbrainz.js";
import type { TidalAlbumSummary } from "../src/music/acquisition/tidal.js";
const migrations = new URL("../drizzle", import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, "$1");
async function openDb(): Promise<Db> {
  const db = createSqliteDb(":memory:");
  await migrate(db, migrations);
  return db;
}
function mbArtist(id: string, name: string): MbArtist {
  return { id, name, sortName: name, disambiguation: "", country: "US", type: "Person", overview: "", imageUrl: "" };
}
function mbAlbum(id: string, title: string, year: number, primaryType = "Album"): MbAlbum {
  return { musicbrainzId: id, title, primaryType, secondaryTypes: "", year, releaseDate: `${year}-01-01`, coverUrl: `https://coverartarchive.org/release-group/${id}/front-500`, artistId: "", artistName: "" };
}
const MB_ARTIST_ID = "11111111-1111-1111-1111-111111111111";
const MB_ALBUM_ID = "22222222-2222-2222-2222-222222222222";
const MB_EXTRA_ID = "33333333-3333-3333-3333-333333333333";
function tidalAlbum(tidalId: string, title: string, year: number, primaryType = "ALBUM"): TidalAlbumSummary {
  return { tidalId, title, releaseDate: `${year}-01-01`, year, primaryType, trackCount: 2, coverUrl: `https://resources.tidal.com/images/${tidalId}/640x640.jpg`, artistName: "Test Artist" };
}
function fakeBrainz(opts: { artists?: MbArtist[]; releases?: MbAlbum[] } = {}): MusicBrainzClient {
  const artists = opts.artists ?? [mbArtist(MB_ARTIST_ID, "Test Artist")];
  const releases = opts.releases ?? [mbAlbum(MB_ALBUM_ID, "Album One", 2020)];
  return {
    searchArtists: async () => ({ artists, total: artists.length, page: 1 }),
    getArtist: async (id: string) => artists.find((artist) => artist.id === id) ?? null,
    getArtistReleaseGroups: async (id: string) => (artists.some((artist) => artist.id === id) ? releases : []),
  } as unknown as MusicBrainzClient;
}
function fakeTidal(albums: TidalAlbumSummary[], opts: { connected?: boolean; artists?: Array<{ id: string; name: string }> } = {}): TidalDiscographyAccess {
  const artists = opts.artists ?? [{ id: "123", name: "Test Artist" }];
  return {
    status: async () => ({ connected: opts.connected ?? true, message: opts.connected === false ? "TIDAL is not connected." : "TIDAL connected." }),
    searchArtists: async () => artists,
    artistAlbums: async () => albums,
    album: async (albumId: string) => {
      const summary = albums.find((album) => album.tidalId === albumId) ?? tidalAlbum(albumId, "Album", 2020);
      return { album: summary, tracks: [{ tidalId: "1", title: "Track One", disc: 1, number: 1, durationMs: 1000 }] };
    },
  };
}
describe("local artist MusicBrainz resolution", () => {
  it("matches an exact MusicBrainz artist and reconciles local albums", async () => {
    const db = await openDb();
    try {
      const catalog = new MusicCatalog({ db });
      const local = await catalog.findOrCreateLocalArtist({ name: "Test Artist" });
      const album = await catalog.findOrCreateLocalAlbum({ artistName: "Test Artist", albumTitle: "Album One", albumArtist: "Test Artist", year: 2020 });
      expect(local.musicbrainzId).toMatch(/^local-artist:/);
      expect(album.musicbrainzId).toMatch(/^local-album:/);
      const matcher = new MusicMatcher({ db, catalog, brainz: fakeBrainz() });
      const result = await matcher.matchLocalArtist(local.id);
      expect(result.matched).toBe(true);
      expect(result.albumsLinked).toBe(1);
      expect(result.musicbrainzId).toBe(MB_ARTIST_ID);
      const artistRow = await db.raw.get<{ musicbrainz_id: string }>(`SELECT musicbrainz_id FROM music_artists WHERE id = ?`, [local.id]);
      expect(artistRow?.musicbrainz_id).toBe(MB_ARTIST_ID);
      const albumRow = await db.raw.get<{ musicbrainz_id: string; title: string }>(`SELECT musicbrainz_id, title FROM music_albums WHERE id = ?`, [album.id]);
      expect(albumRow?.musicbrainz_id).toBe(MB_ALBUM_ID);
      expect(albumRow?.title).toBe("Album One");
    } finally {
      await db.close();
    }
  });
  it("reports no match instead of guessing", async () => {
    const db = await openDb();
    try {
      const catalog = new MusicCatalog({ db });
      const local = await catalog.findOrCreateLocalArtist({ name: "Unknown Local Artist" });
      const matcher = new MusicMatcher({ db, catalog, brainz: fakeBrainz({ artists: [] }) });
      const result = await matcher.matchLocalArtist(local.id);
      expect(result.matched).toBe(false);
      expect(result.message).toContain("no artist named");
      const artistRow = await db.raw.get<{ musicbrainz_id: string }>(`SELECT musicbrainz_id FROM music_artists WHERE id = ?`, [local.id]);
      expect(artistRow?.musicbrainz_id).toMatch(/^local-artist:/);
    } finally {
      await db.close();
    }
  });
});
describe("artist discography with MusicBrainz and TIDAL", () => {
  it("uses TIDAL as the discography backup for a local artist and marks catalog matches", async () => {
    const db = await openDb();
    try {
      const catalog = new MusicCatalog({ db });
      const local = await catalog.findOrCreateLocalArtist({ name: "Test Artist" });
      const album = await catalog.findOrCreateLocalAlbum({ artistName: "Test Artist", albumTitle: "Album One", albumArtist: "Test Artist", year: 2020 });
      const service = new MusicDiscographyService({
        db, catalog, brainz: fakeBrainz(),
        tidal: fakeTidal([tidalAlbum("900", "Album One", 2020), tidalAlbum("901", "New Single", 2022, "SINGLE"), tidalAlbum("902", "New Single", 2022, "SINGLE")]),
      });
      const result = await service.list(local.id);
      expect(result.sources.musicbrainz.ok).toBe(false);
      expect(result.sources.musicbrainz.message).toContain("Local tag-derived identity");
      expect(result.sources.tidal).toMatchObject({ connected: true, attempted: true, ok: true, artistId: "123" });
      expect(result.albums.map((entry) => entry.title)).toEqual(["New Single", "Album One"]);
      const single = result.albums.find((entry) => entry.title === "New Single")!;
      expect(single).toMatchObject({ source: "tidal", tidalId: "901", inCatalog: false });
      const existing = result.albums.find((entry) => entry.title === "Album One")!;
      expect(existing).toMatchObject({ source: "tidal", tidalId: "900", inCatalog: true, catalogAlbumId: album.id, catalogTrackCount: 0, catalogFileCount: 0, catalogMissingCount: 2 });
    } finally {
      await db.close();
    }
  });
  it("counts missing tracks from the discography track count for partially imported albums", async () => {
    const db = await openDb();
    try {
      const catalog = new MusicCatalog({ db });
      const local = await catalog.ensureLocalTrackFromTags({ artistName: "Test Artist", albumArtist: "Test Artist", albumTitle: "Next Time, Believe Me", title: "Was It Something?", disc: 1, number: 1, durationMs: 1000, year: 2026 });
      await db.raw.run(
        `INSERT INTO music_files (id, artist_id, album_id, track_id, root, relative_path, size_bytes, sha256, format, imported_at) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
        ["file-1", local.artist.id, local.album.id, local.track.id, "/music", "Test Artist/Next Time, Believe Me/01.flac", 10, "sha", "flac", Date.now()],
      );
      const service = new MusicDiscographyService({
        db, catalog, brainz: fakeBrainz(),
        tidal: fakeTidal([{ tidalId: "574729535", title: "Next Time, Believe Me", releaseDate: "2026-01-01", year: 2026, primaryType: "ALBUM", trackCount: 17, coverUrl: "", artistName: "Test Artist" }]),
      });
      const result = await service.list(local.artist.id);
      const item = result.albums.find((entry) => entry.title === "Next Time, Believe Me")!;
      expect(item).toMatchObject({ inCatalog: true, catalogAlbumId: local.album.id, trackCount: 17, catalogTrackCount: 1, catalogFileCount: 1, catalogMissingCount: 16 });
    } finally {
      await db.close();
    }
  });
  it("merges MusicBrainz release groups with TIDAL albums and keeps TIDAL-only releases", async () => {
    const db = await openDb();
    try {
      const catalog = new MusicCatalog({ db });
      const artist = (await catalog.addArtistFromMusicBrainz(mbArtist(MB_ARTIST_ID, "Test Artist"))).artist;
      const service = new MusicDiscographyService({
        db, catalog,
        brainz: fakeBrainz({ releases: [mbAlbum(MB_ALBUM_ID, "Album One", 2020), mbAlbum(MB_EXTRA_ID, "MB Exclusive", 2021)] }),
        tidal: fakeTidal([tidalAlbum("900", "Album One", 2020), tidalAlbum("901", "Tidal Exclusive", 2022)]),
      });
      const result = await service.list(artist.id);
      expect(result.sources.musicbrainz).toMatchObject({ attempted: true, ok: true });
      expect(result.sources.tidal).toMatchObject({ connected: true, ok: true });
      expect(result.albums).toHaveLength(3);
      const merged = result.albums.find((entry) => entry.title === "Album One")!;
      expect(merged).toMatchObject({ source: "musicbrainz", musicbrainzId: MB_ALBUM_ID, tidalId: "900", trackCount: 2 });
      expect(result.albums.find((entry) => entry.title === "MB Exclusive")).toMatchObject({ source: "musicbrainz" });
      expect(result.albums.find((entry) => entry.title === "Tidal Exclusive")).toMatchObject({ source: "tidal", tidalId: "901" });
    } finally {
      await db.close();
    }
  });
  it("returns MusicBrainz albums when TIDAL is disconnected", async () => {
    const db = await openDb();
    try {
      const catalog = new MusicCatalog({ db });
      const artist = (await catalog.addArtistFromMusicBrainz(mbArtist(MB_ARTIST_ID, "Test Artist"))).artist;
      const service = new MusicDiscographyService({
        db, catalog, brainz: fakeBrainz(),
        tidal: fakeTidal([tidalAlbum("900", "Album One", 2020)], { connected: false }),
      });
      const result = await service.list(artist.id);
      expect(result.sources.tidal).toMatchObject({ connected: false, attempted: false, ok: false });
      expect(result.sources.tidal.message).toContain("not connected");
      expect(result.albums.map((entry) => entry.source)).toEqual(["musicbrainz"]);
    } finally {
      await db.close();
    }
  });
});
describe("TIDAL catalog albums", () => {
  it("creates an album with tracks and reuses it on a second add", async () => {
    const db = await openDb();
    try {
      const catalog = new MusicCatalog({ db });
      const artist = await catalog.findOrCreateLocalArtist({ name: "Test Artist" });
      const album = { tidalId: "900", title: "Tidal Album", primaryType: "ALBUM", year: 2022, releaseDate: "2022-03-01", coverUrl: "https://resources.tidal.com/images/900/640x640.jpg" };
      const tracks = [
        { tidalId: "1", title: "Track One", disc: 1, number: 1, durationMs: 1000 },
        { tidalId: "2", title: "Track Two", disc: 1, number: 2, durationMs: 2000 },
      ];
      const created = await catalog.addAlbumFromTidal(artist, album, tracks);
      expect(created.created).toBe(true);
      expect(created.tracksLoaded).toBe(2);
      expect(created.album.tidalId).toBe("900");
      const savedTracks = await db.raw.all<{ tidal_id: string; title: string }>(`SELECT tidal_id, title FROM music_tracks WHERE album_id = ? ORDER BY number`, [created.album.id]);
      expect(savedTracks.map((track) => [track.tidal_id, track.title])).toEqual([["1", "Track One"], ["2", "Track Two"]]);
      const again = await catalog.addAlbumFromTidal(artist, album, tracks);
      expect(again.created).toBe(false);
      expect(again.album.id).toBe(created.album.id);
      expect(again.tracksLoaded).toBe(0);
      const count = await db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM music_tracks WHERE album_id = ?`, [created.album.id]);
      expect(count?.n).toBe(2);
    } finally {
      await db.close();
    }
  });
  it("links TIDAL ids to existing tag-derived tracks and adds missing tracks", async () => {
    const db = await openDb();
    try {
      const catalog = new MusicCatalog({ db });
      const result = await catalog.ensureLocalTrackFromTags({ artistName: "Test Artist", albumArtist: "Test Artist", albumTitle: "Tidal Album", title: "Track One", disc: 1, number: 1, durationMs: 1000, year: 2022 });
      const album = { tidalId: "900", title: "Tidal Album", primaryType: "ALBUM", year: 2022, releaseDate: "2022-03-01", coverUrl: "" };
      const added = await catalog.addAlbumFromTidal(result.artist, album, [
        { tidalId: "1", title: "Track One", disc: 1, number: 1, durationMs: 1000 },
        { tidalId: "2", title: "Track Two", disc: 1, number: 2, durationMs: 2000 },
      ]);
      expect(added.created).toBe(false);
      expect(added.album.id).toBe(result.album.id);
      expect(added.album.tidalId).toBe("900");
      expect(added.tracksLinked).toBe(1);
      expect(added.tracksLoaded).toBe(1);
      const savedTracks = await db.raw.all<{ tidal_id: string; title: string; id: string }>(`SELECT id, tidal_id, title FROM music_tracks WHERE album_id = ? ORDER BY number`, [result.album.id]);
      expect(savedTracks).toHaveLength(2);
      expect(savedTracks[0]).toMatchObject({ id: result.track.id, tidal_id: "1", title: "Track One" });
      expect(savedTracks[1]).toMatchObject({ tidal_id: "2", title: "Track Two" });
    } finally {
      await db.close();
    }
  });
  it("moves a file-backed track to its TIDAL number and fills the gap", async () => {
    const db = await openDb();
    try {
      const catalog = new MusicCatalog({ db });
      const result = await catalog.ensureLocalTrackFromTags({ artistName: "Test Artist", albumArtist: "Test Artist", albumTitle: "Next Time, Believe Me", title: "Was It Something?", disc: 1, number: 1, durationMs: 1000, year: 2026 });
      const added = await catalog.addAlbumFromTidal(result.artist, { tidalId: "900", title: "Next Time, Believe Me", primaryType: "ALBUM", year: 2026, releaseDate: "2026-01-01", coverUrl: "" }, [
        { tidalId: "10", title: "Should've Been Worse", disc: 1, number: 1, durationMs: 1000 },
        { tidalId: "20", title: "QUE TE DUELA", disc: 1, number: 2, durationMs: 1000 },
        { tidalId: "30", title: "Was It Something?", disc: 1, number: 3, durationMs: 1000 },
      ]);
      expect(added.created).toBe(false);
      expect(added.tracksLinked).toBe(1);
      expect(added.tracksLoaded).toBe(2);
      const savedTracks = await db.raw.all<{ id: string; tidal_id: string; title: string; number: number }>(`SELECT id, tidal_id, title, number FROM music_tracks WHERE album_id = ? ORDER BY number`, [result.album.id]);
      expect(savedTracks.map((track) => [track.number, track.title, track.tidal_id])).toEqual([
        [1, "Should've Been Worse", "10"],
        [2, "QUE TE DUELA", "20"],
        [3, "Was It Something?", "30"],
      ]);
      expect(savedTracks[2]!.id).toBe(result.track.id);
    } finally {
      await db.close();
    }
  });
});
