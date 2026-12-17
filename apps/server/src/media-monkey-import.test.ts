import { mkdirSync, mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { DatabaseSync } from "node:sqlite";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import type { FastifyInstance } from "fastify";
import { buildApp } from "./app.js";
import { createContainer, type Container } from "./container.js";
import { registerJobs } from "./jobs/index.js";

let container: Container;
let app: FastifyInstance;
let session: { cookie: string; csrf: string };
let tempDir: string;
let previousModules: string | undefined;
let previousStorage: string | undefined;

function call(method: "GET" | "POST" | "PUT" | "PATCH" | "DELETE", url: string, payload?: unknown, extraHeaders: Record<string, string> = {}) {
  return app.inject({
    method,
    url: `/api/v1${url}`,
    headers: { cookie: session.cookie, "x-whydah-csrf": session.csrf, ...extraHeaders },
    payload: payload as never,
  });
}

async function uploadMmdb(file: Buffer, token: string): Promise<void> {
  const middle = Math.max(1, Math.floor(file.length / 2));
  const parts = [file.subarray(0, middle), file.subarray(middle)];
  for (let index = 0; index < parts.length; index++) {
    const res = await call(
      "PUT",
      `/music/import/media-monkey/chunks/${token}?index=${index}&total=${parts.length}`,
      parts[index],
      { "content-type": "application/octet-stream" },
    );
    expect(res.statusCode).toBe(200);
  }
}

beforeEach(async () => {
  previousModules = process.env.WHYDAH_MODULES;
  previousStorage = process.env.WHYDAH_STORAGE_DIR;
  process.env.WHYDAH_MODULES = "core,music";
  tempDir = mkdtempSync(join(tmpdir(), "whydah-mm-import-"));
  process.env.WHYDAH_STORAGE_DIR = join(tempDir, "storage");
  mkdirSync(join(tempDir, "storage"), { recursive: true });
  container = await createContainer({
    host: "127.0.0.1",
    port: 0,
    dataDir: join(tempDir, "data"),
    configDir: join(tempDir, "config"),
    db: { driver: "sqlite", url: join(tempDir, "test.db") },
    logLevel: "silent",
    vpnIsolated: false,
    ffprobePath: "ffprobe",
    ffmpegPath: "ffmpeg",
    mkvpropeditPath: "mkvpropedit",
    mkvmergePath: "mkvmerge",
    mkvextractPath: "mkvextract",
    staticDir: undefined,
  });
  container.jobs.registerAll(registerJobs(container));
  app = await buildApp(container, { logger: false, serveStatic: false });
  const res = await app.inject({ method: "POST", url: "/api/v1/auth/setup", payload: { username: "admin", password: "adminadmin" } });
  const body = res.json();
  const setCookie = res.headers["set-cookie"];
  const cookie = (Array.isArray(setCookie) ? setCookie[0]! : String(setCookie)).split(";")[0]!;
  session = { cookie, csrf: body.csrfToken };

  const now = Date.now();
  const db = container.db.raw;
  await db.run(
    `INSERT INTO music_artists (id, musicbrainz_id, name, sort_name, disambiguation, country, artist_type, overview, image_url, monitored, status, created_at, updated_at)
     VALUES ('mm-artist', 'local-a', 'Nujabes', 'Nujabes', '', '', 'Group', '', '', 0, 'ok', ?, ?)`,
    [now, now],
  );
  await db.run(
    `INSERT INTO music_albums (id, artist_id, musicbrainz_id, title, primary_type, secondary_types, year, release_date, cover_url, monitored, status, revision, created_at, updated_at)
     VALUES ('mm-album', 'mm-artist', 'local-al', 'Modal Soul', 'Album', '[]', 2005, '', '', 1, 'ok', 1, ?, ?)`,
    [now, now],
  );
  await db.run(
    `INSERT INTO music_tracks (id, album_id, musicbrainz_id, recording_id, disc, number, title, duration_ms, rating, created_at, updated_at)
     VALUES ('mm-track-1', 'mm-album', '', '', 1, 1, 'Feather', 231000, 0, ?, ?), ('mm-track-2', 'mm-album', '', '', 1, 2, 'Sunset', 197000, 0, ?, ?)`,
    [now, now, now, now],
  );
  await db.run(
    `INSERT INTO music_files (id, artist_id, album_id, track_id, root, relative_path, size_bytes, sha256, format, bitrate, sample_rate, channels, duration_ms, tag_json, imported_at, origin, source_name, variant_role, variant_profile)
     VALUES ('mm-file-1', 'mm-artist', 'mm-album', 'mm-track-1', '/storage/Music', 'Nujabes/Modal Soul/01 Feather.mp3', 1000, 'sha1', 'mp3', 320, 44100, 2, 231000, '{}', ?, 'existing', '', 'primary', ''),
            ('mm-file-2', 'mm-artist', 'mm-album', 'mm-track-2', '/storage/Music', 'Nujabes/Modal Soul/02 Sunset.mp3', 1000, 'sha2', 'mp3', 320, 44100, 2, 197000, '{}', ?, 'existing', '', 'primary', '')`,
    [now, now],
  );
});

afterEach(async () => {
  await app.close();
  await container.db.close();
  if (previousModules === undefined) delete process.env.WHYDAH_MODULES;
  else process.env.WHYDAH_MODULES = previousModules;
  if (previousStorage === undefined) delete process.env.WHYDAH_STORAGE_DIR;
  else process.env.WHYDAH_STORAGE_DIR = previousStorage;
  rmSync(tempDir, { recursive: true, force: true });
});

function makeMmdb(): string {
  const path = join(tempDir, "MM.db");
  const db = new DatabaseSync(path);
  db.exec(`
    CREATE TABLE Songs (ID INTEGER PRIMARY KEY, SongTitle TEXT, Artist TEXT, Album TEXT, Path TEXT, Filename TEXT, Rating INTEGER, SongLength INTEGER);
    CREATE TABLE Playlists (ID INTEGER PRIMARY KEY, PlaylistName TEXT, IsAutoPlaylist INTEGER);
    CREATE TABLE PlaylistSongs (IDPlaylist INTEGER, IDSong INTEGER, SongOrder INTEGER);
  `);
  db.prepare("INSERT INTO Songs (ID, SongTitle, Artist, Album, Path, Filename, Rating, SongLength) VALUES (?, ?, ?, ?, ?, ?, ?, ?)").run(1, "Feather", "Nujabes", "Modal Soul", "D:\\\\Music\\\\Nujabes\\\\Modal Soul", "01 Feather.mp3", 90, 231000);
  db.prepare("INSERT INTO Songs (ID, SongTitle, Artist, Album, Path, Filename, Rating, SongLength) VALUES (?, ?, ?, ?, ?, ?, ?, ?)").run(2, "Sunset", "Nujabes", "Modal Soul", "D:\\\\Music\\\\Nujabes\\\\Modal Soul", "02 Sunset.mp3", 50, 197000);
  db.prepare("INSERT INTO Songs (ID, SongTitle, Artist, Album, Path, Filename, Rating, SongLength) VALUES (?, ?, ?, ?, ?, ?, ?, ?)").run(3, "Missing Track", "Nobody", "Nothing", "D:\\\\Music\\\\Nobody", "missing.mp3", 100, 100000);
  db.prepare("INSERT INTO Playlists (ID, PlaylistName, IsAutoPlaylist) VALUES (?, ?, ?)").run(1, "Chill", 0);
  db.prepare("INSERT INTO Playlists (ID, PlaylistName, IsAutoPlaylist) VALUES (?, ?, ?)").run(2, "Auto", 1);
  db.prepare("INSERT INTO PlaylistSongs (IDPlaylist, IDSong, SongOrder) VALUES (?, ?, ?)").run(1, 2, 1);
  db.prepare("INSERT INTO PlaylistSongs (IDPlaylist, IDSong, SongOrder) VALUES (?, ?, ?)").run(1, 1, 2);
  db.prepare("INSERT INTO PlaylistSongs (IDPlaylist, IDSong, SongOrder) VALUES (?, ?, ?)").run(1, 3, 3);
  db.prepare("INSERT INTO PlaylistSongs (IDPlaylist, IDSong, SongOrder) VALUES (?, ?, ?)").run(2, 1, 1);
  db.close();
  return path;
}

describe("MediaMonkey import and ratings", () => {
  it("imports ratings and playlists, preserves order, and is idempotent", async () => {
    const mmdb = readFileSync(makeMmdb());
    await uploadMmdb(mmdb, "mmtesttoken01");
    const imported = await call("POST", "/music/import/media-monkey", {
      uploadId: "mmtesttoken01",
      importRatings: true,
      importPlaylists: true,
    });
    expect(imported.statusCode).toBe(200);
    const result = imported.json();
    expect(result.songs).toMatchObject({ total: 3, matched: 2, unmatched: 1 });
    expect(result.ratings).toMatchObject({ imported: 2, unmatched: 1 });
    expect(result.playlists).toMatchObject({ total: 2, created: 1, skipped: 1, tracksAdded: 2, tracksMatched: 2, tracksUnmatched: 1 });

    const playlists = (await call("GET", "/music/playlists")).json() as { items: Array<{ id: string; name: string; trackCount: number }> };
    const chill = playlists.items.find((playlist) => playlist.name === "Chill");
    expect(chill?.trackCount).toBe(2);
    const detail = (await call("GET", `/music/playlists/${chill!.id}`)).json().playlist as { tracks: Array<{ id: string; rating: number }> };
    expect(detail.tracks.map((track) => [track.id, track.rating])).toEqual([["mm-track-2", 50], ["mm-track-1", 90]]);

    const tracks = (await call("GET", "/music/tracks?registered=1&sort=title")).json() as { items: Array<{ id: string; rating: number }> };
    expect(tracks.items.find((track) => track.id === "mm-track-1")?.rating).toBe(90);
    expect(tracks.items.find((track) => track.id === "mm-track-2")?.rating).toBe(50);

    await uploadMmdb(mmdb, "mmtesttoken02");
    const again = await call("POST", "/music/import/media-monkey", { uploadId: "mmtesttoken02" });
    expect(again.json()).toMatchObject({
      ratings: { imported: 0, unchanged: 2, unmatched: 1 },
      playlists: { created: 0, updated: 0, unchanged: 1, skipped: 1, tracksAdded: 0 },
    });
  });

  it("lets admins set half-star ratings and rejects invalid values", async () => {
    const updated = await call("PATCH", "/music/tracks/mm-track-1/rating", { rating: 70 });
    expect(updated.statusCode).toBe(200);
    expect(updated.json()).toEqual({ trackId: "mm-track-1", rating: 70 });
    const invalid = await call("PATCH", "/music/tracks/mm-track-1/rating", { rating: 55 });
    expect(invalid.statusCode).toBe(400);
    const tracks = (await call("GET", "/music/tracks?registered=1&sort=title")).json() as { items: Array<{ id: string; rating: number }> };
    expect(tracks.items.find((track) => track.id === "mm-track-1")?.rating).toBe(70);
  });
});
