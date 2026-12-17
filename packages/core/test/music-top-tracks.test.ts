import { describe, expect, it } from "vitest";
import type { Db } from "../src/db/index.js";
import { MusicArtistDiscovery } from "../src/music/top-tracks.js";

function dbWithLocalTracks(): Db {
  return {
    raw: {
      async get(sql: string) {
        if (sql.includes("FROM music_artists")) return { id: "artist1", name: "Test Artist" };
        return undefined;
      },
      async all(sql: string) {
        if (sql.includes("SELECT title FROM music_albums")) return [{ title: "Album" }];
        if (sql.includes("FROM music_tracks")) {
          return [
            { track_id: "t1", title: "One", album_id: "a1", file_id: "f1" },
            { track_id: "t2", title: "Two", album_id: "a1", file_id: null },
          ];
        }
        return [];
      },
      async run() {
        return undefined;
      },
      async exec() {
        return undefined;
      },
      async transaction<T>(fn: () => Promise<T>) {
        return fn();
      },
    },
    transaction<T>(fn: () => Promise<T>) {
      return fn();
    },
  } as unknown as Db;
}

function deezerFetch(): typeof fetch {
  return (async (input: string | URL) => {
    const url = String(input);
    if (url.includes("search/artist")) {
      return new Response(JSON.stringify({ data: [{ id: 1, name: "Test Artist" }, { id: 2, name: "Test Artist Tribute" }] }), { status: 200 });
    }
    if (url.includes("/artist/1/top")) {
      return new Response(
        JSON.stringify({
          data: [
            { title: "One", duration: 180, artist: { name: "Test Artist" }, album: { title: "Album", cover_xl: "https://cdn-images.dzcdn.net/cover1.jpg" } },
            { title: "Two", duration: 200, artist: { name: "Test Artist" }, album: { title: "Album", cover_xl: "https://cdn-images.dzcdn.net/cover2.jpg" } },
            { title: "One (feat. Guest)", duration: 181, artist: { name: "Test Artist" }, album: { title: "Album" } },
            { title: "Foreign Hit", duration: 100, artist: { name: "Someone Else" }, album: { title: "Other" } },
          ],
        }),
        { status: 200 },
      );
    }
    return new Response(JSON.stringify({ data: [] }), { status: 200 });
  }) as typeof fetch;
}

describe("artist popular tracks", () => {
  it("resolves Deezer top tracks, dedupes, filters artists and marks local files", async () => {
    const discovery = new MusicArtistDiscovery({ db: dbWithLocalTracks(), fetchImpl: deezerFetch() });
    const result = await discovery.topTracks("artist1", 50);
    expect(result.provider).toBe("deezer");
    expect(result.artistName).toBe("Test Artist");
    expect(result.tracks.map((track) => track.title)).toEqual(["One", "Two"]);
    expect(result.tracks[0]).toMatchObject({ inLibrary: true, fileId: "f1", trackId: "t1", albumId: "a1", durationMs: 180_000 });
    expect(result.tracks[1]).toMatchObject({ inLibrary: false, fileId: null, durationMs: 200_000 });
    expect(result.tracks[0]!.searchQuery).toBe("Test Artist One");
  });

  it("falls back to iTunes when Deezer has no exact artist", async () => {
    const fetchImpl = (async (input: string | URL) => {
      const url = String(input);
      if (url.includes("search/artist")) {
        return new Response(JSON.stringify({ data: [{ id: 9, name: "Someone Else" }] }), { status: 200 });
      }
      if (url.includes("itunes.apple.com")) {
        return new Response(
          JSON.stringify({
            results: [
              { trackName: "Hit One", artistName: "Test Artist", collectionName: "Album", trackTimeMillis: 210_000, artworkUrl100: "https://is1-ssl.mzstatic.com/image/thumb/x/100x100bb.jpg" },
              { trackName: "Foreign", artistName: "Another Artist", collectionName: "Other", trackTimeMillis: 100_000 },
            ],
          }),
          { status: 200 },
        );
      }
      return new Response(JSON.stringify({ data: [] }), { status: 200 });
    }) as typeof fetch;
    const discovery = new MusicArtistDiscovery({ db: dbWithLocalTracks(), fetchImpl });
    const result = await discovery.topTracks("artist1", 50);
    expect(result.provider).toBe("itunes");
    expect(result.tracks).toHaveLength(1);
    expect(result.tracks[0]).toMatchObject({ title: "Hit One", artist: "Test Artist", album: "Album", durationMs: 210_000 });
    expect(result.tracks[0]!.coverUrl).toContain("600x600bb");
  });

  it("returns an empty result with a message when no provider resolves", async () => {
    const discovery = new MusicArtistDiscovery({
      db: dbWithLocalTracks(),
      fetchImpl: (async () => new Response(JSON.stringify({ data: [], results: [] }), { status: 200 })) as typeof fetch,
    });
    const result = await discovery.topTracks("artist1", 50);
    expect(result.provider).toBe("none");
    expect(result.tracks).toEqual([]);
    expect(result.message).toContain("No popular-track list");
  });
});
