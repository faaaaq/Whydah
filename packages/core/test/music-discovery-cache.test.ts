import { describe, expect, it } from "vitest";
import { createSqliteDb } from "../src/db/sqlite.js";
import { migrate } from "../src/db/migrate.js";
import { MusicArtistDiscovery } from "../src/music/top-tracks.js";
const migrations = new URL("../drizzle", import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, "$1");

describe("music discovery cache", () => {
  it("reuses provider top tracks until refreshed and keeps library state fresh", async () => {
    const db = createSqliteDb(":memory:");
    try {
      await migrate(db, migrations);
      await db.raw.run(`INSERT INTO music_artists (id, musicbrainz_id, name, created_at, updated_at) VALUES ('artist1', 'local-artist:x', 'Test Artist', 1, 1)`);
      await db.raw.run(`INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, created_at, updated_at) VALUES ('a1', 'artist1', 'local-album:x', 'Album', 1, 1)`);
      let calls = 0;
      const fetchImpl = (async (input: string | URL) => {
        calls++;
        const url = String(input);
        if (url.includes("search/artist")) return new Response(JSON.stringify({ data: [{ id: 1, name: "Test Artist" }] }), { status: 200 });
        if (url.includes("/artist/1/top")) {
          return new Response(JSON.stringify({ data: [{ title: "One", duration: 180, artist: { name: "Test Artist" }, album: { title: "Album" } }] }), { status: 200 });
        }
        return new Response(JSON.stringify({ data: [] }), { status: 200 });
      }) as typeof fetch;
      const discovery = new MusicArtistDiscovery({ db, fetchImpl });
      const first = await discovery.topTracks("artist1", 50);
      expect(first.tracks.map((track) => track.title)).toEqual(["One"]);
      expect(first.tracks[0]?.inLibrary).toBe(false);
      const firstCalls = calls;
      const second = await discovery.topTracks("artist1", 50);
      expect(second.tracks).toHaveLength(1);
      expect(calls).toBe(firstCalls);
      await db.raw.run(`INSERT INTO music_tracks (id, album_id, number, title, duration_ms, created_at, updated_at) VALUES ('t1', 'a1', 1, 'One', 180000, 1, 1)`);
      await db.raw.run(`INSERT INTO music_files (id, artist_id, album_id, track_id, root, relative_path, size_bytes, format, imported_at) VALUES ('f1', 'artist1', 'a1', 't1', '/music', 'one.flac', 10, 'flac', 1)`);
      const third = await discovery.topTracks("artist1", 50);
      expect(calls).toBe(firstCalls);
      expect(third.tracks[0]).toMatchObject({ inLibrary: true, fileId: "f1", trackId: "t1", albumId: "a1" });
      await discovery.topTracks("artist1", 50, true);
      expect(calls).toBeGreaterThan(firstCalls);
    } finally {
      await db.close();
    }
  });
});
