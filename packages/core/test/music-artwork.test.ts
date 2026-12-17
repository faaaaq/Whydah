import { spawnSync } from "node:child_process";
import { existsSync, mkdtempSync, readdirSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { afterEach, describe, expect, it } from "vitest";
import type { Db } from "../src/db/index.js";
import { MusicArtworkService } from "../src/music/artwork.js";

const tempDirs: string[] = [];

function hasTool(bin: string): boolean {
  try {
    return spawnSync(bin, ["-version"], { stdio: "ignore" }).status === 0;
  } catch {
    return false;
  }
}

function tempDir(): string {
  const dir = mkdtempSync(join(tmpdir(), "whydah-artwork-"));
  tempDirs.push(dir);
  return dir;
}

afterEach(() => {
  for (const dir of tempDirs.splice(0)) rmSync(dir, { recursive: true, force: true });
});

function fakeDb(artist: Record<string, unknown>, album: Record<string, unknown>, file?: Record<string, unknown>) {
  const updates: string[] = [];
  const db = {
    raw: {
      async get(sql: string) {
        if (sql.includes("FROM music_artists")) return artist;
        if (sql.includes("FROM music_albums")) return album;
        if (sql.includes("FROM music_files")) return file;
        return undefined;
      },
      async all() {
        return [];
      },
      async run(sql: string) {
        updates.push(sql);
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
  return { db, updates };
}

const JPEG = Buffer.from([0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10, 0x4a, 0x46, 0x49, 0x46, 0x00, 0x01]);

function artworkFetch(): typeof fetch {
  return (async (input: string | URL) => {
    const url = String(input);
    if (url.includes("search/album")) {
      return new Response(JSON.stringify({ data: [{ title: "Something Else", artist: { name: "Test Artist" }, cover_xl: "https://cdn-images.dzcdn.net/images/cover/wrong.jpg" }] }), { status: 200 });
    }
    if (url.includes("search/artist")) {
      return new Response(
        JSON.stringify({ data: [{ id: 1, name: "Test Artist", picture_xl: "https://cdn-images.dzcdn.net/images/artist/a.jpg" }] }),
        { status: 200 },
      );
    }
    if (url.includes("/artist/1/albums")) {
      return new Response(
        JSON.stringify({ data: [{ title: "Test Album", cover_xl: "https://cdn-images.dzcdn.net/images/cover/b.jpg" }] }),
        { status: 200 },
      );
    }
    if (url.startsWith("https://cdn-images.dzcdn.net/")) {
      return new Response(JPEG, { status: 200, headers: { "content-type": "image/jpeg" } });
    }
    return new Response("not found", { status: 404 });
  }) as typeof fetch;
}

describe("music artwork cache", () => {
  it("writes artist images inside the cache directory (not the app cwd)", async () => {
    const configDir = tempDir();
    const { db } = fakeDb(
      { id: "artist1", name: "Test Artist", image_url: "" },
      { id: "album1", title: "Test Album", cover_url: "", artist_name: "Test Artist", musicbrainz_id: "local-album:x" },
    );
    const service = new MusicArtworkService({ db, configDir, fetchImpl: artworkFetch() });
    const bytes = await service.getArtistImage("artist1");
    expect(bytes?.length).toBe(JPEG.length);
    const cacheDir = join(configDir, "artwork", "music");
    expect(existsSync(cacheDir)).toBe(true);
    const files = readdirSync(cacheDir);
    expect(files.some((name) => name.startsWith("artist-") && name.endsWith(".img"))).toBe(true);
    // The second read comes from cache without another download.
    const cached = await service.getArtistImage("artist1");
    expect(cached?.length).toBe(JPEG.length);
  });

  it("falls back to the Deezer artist album list when album search misses compilations", async () => {
    const configDir = tempDir();
    const { db } = fakeDb(
      { id: "artist1", name: "Test Artist", image_url: "" },
      { id: "album1", title: "Test Album", cover_url: "", artist_name: "Test Artist", musicbrainz_id: "local-album:x" },
    );
    const service = new MusicArtworkService({ db, configDir, fetchImpl: artworkFetch() });
    const bytes = await service.getAlbumCover("album1");
    expect(bytes?.length).toBe(JPEG.length);
    const files = readdirSync(join(configDir, "artwork", "music"));
    expect(files.some((name) => name.startsWith("album-") && name.endsWith(".img"))).toBe(true);
  });

  it("matches artist names without a leading article and falls back to iTunes albums", async () => {
    const configDir = tempDir();
    const { db } = fakeDb(
      { id: "artist2", name: "The Carpenters", image_url: "" },
      { id: "album2", title: "Their Greatest Hits", cover_url: "", artist_name: "The Carpenters", musicbrainz_id: "local-album:y" },
    );
    const fetchImpl = (async (input: string | URL) => {
      const url = String(input);
      if (url.includes("api.deezer.com/search/artist")) {
        return new Response(JSON.stringify({ data: [{ id: 7, name: "Carpenters", picture_xl: "https://cdn-images.dzcdn.net/images/artist/carpenters.jpg" }] }), { status: 200 });
      }
      if (url.includes("api.deezer.com")) {
        return new Response(JSON.stringify({ data: [] }), { status: 200 });
      }
      if (url.includes("itunes.apple.com")) {
        return new Response(
          JSON.stringify({
            results: [
              { collectionName: "Their Greatest Hits", artistName: "Carpenters", artworkUrl100: "https://is1-ssl.mzstatic.com/image/thumb/x/100x100bb.jpg" },
            ],
          }),
          { status: 200 },
        );
      }
      if (url.startsWith("https://cdn-images.dzcdn.net/") || url.startsWith("https://is1-ssl.mzstatic.com/")) {
        return new Response(JPEG, { status: 200, headers: { "content-type": "image/jpeg" } });
      }
      return new Response("not found", { status: 404 });
    }) as typeof fetch;
    const service = new MusicArtworkService({ db, configDir, fetchImpl });
    await expect(service.getArtistImage("artist2")).resolves.toHaveLength(JPEG.length);
    await expect(service.getAlbumCover("album2")).resolves.toHaveLength(JPEG.length);
  });

  it.skipIf(!hasTool("ffmpeg"))("extracts embedded artwork from a library file before calling providers", async () => {
    const dir = tempDir();
    const audio = join(dir, "audio.flac");
    const cover = join(dir, "cover.jpg");
    const tagged = join(dir, "tagged.flac");
    const madeCover = spawnSync("ffmpeg", ["-y", "-v", "error", "-f", "lavfi", "-i", "color=c=teal:s=64x64:d=0.1", "-frames:v", "1", cover], { encoding: "utf8" });
    const madeAudio = spawnSync("ffmpeg", ["-y", "-v", "error", "-f", "lavfi", "-i", "sine=frequency=440:duration=0.2", audio], { encoding: "utf8" });
    expect(madeCover.status).toBe(0);
    expect(madeAudio.status).toBe(0);
    const muxed = spawnSync("ffmpeg", ["-y", "-v", "error", "-i", audio, "-i", cover, "-map", "0:a", "-map", "1", "-c", "copy", "-disposition:v", "attached_pic", tagged], { encoding: "utf8" });
    expect(muxed.status).toBe(0);

    const { db } = fakeDb(
      { id: "artist1", name: "No Provider Artist", image_url: "" },
      { id: "album1", title: "Local Album", cover_url: "", artist_name: "No Provider Artist", musicbrainz_id: "local-album:x" },
      { root: dir, relative_path: "tagged.flac" },
    );
    const service = new MusicArtworkService({
      db,
      configDir: dir,
      ffmpegPath: "ffmpeg",
      // No network may be used for this album.
      fetchImpl: (async () => new Response("should not be called", { status: 500 })) as typeof fetch,
    });
    const bytes = await service.getAlbumCover("album1");
    expect(bytes && bytes.length).toBeGreaterThan(100);
    expect([0xff, 0xd8].includes(bytes![0]!)).toBe(true);
  });

  it("returns null (not a throw) when no provider has art", async () => {
    const configDir = tempDir();
    const { db } = fakeDb(
      { id: "artist1", name: "Obscure Artist", image_url: "" },
      { id: "album1", title: "Obscure Album", cover_url: "", artist_name: "Obscure Artist", musicbrainz_id: "local-album:x" },
    );
    const service = new MusicArtworkService({
      db,
      configDir,
      fetchImpl: (async () => new Response(JSON.stringify({ data: [] }), { status: 200 })) as typeof fetch,
    });
    await expect(service.getArtistImage("artist1")).resolves.toBeNull();
    await expect(service.getAlbumCover("album1")).resolves.toBeNull();
  });
});
