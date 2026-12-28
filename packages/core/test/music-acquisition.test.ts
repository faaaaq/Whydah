import { describe, expect, it } from "vitest";
import { mkdtempSync, readFileSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { audioCandidateMatchesTitle, audioChannelMatchesArtist, audioVersionQualifiers, evaluateAudioCandidates } from "../src/music/acquisition/candidates.js";
import { PriorityAudioSource } from "../src/music/acquisition/chain.js";
import { buildYtDlpDownloadArgs, buildYtDlpSearchArgs } from "../src/music/acquisition/youtube.js";
import { TidalClient, type TidalIntegrationData } from "../src/music/acquisition/tidal.js";
import type { AudioSource } from "../src/music/acquisition/types.js";
describe("audio candidate scoring", () => {
  it("matches titles as compact contiguous token windows", () => { expect(audioCandidateMatchesTitle("Artist - Song Name (Official Video)", "Song Name")).toBe(true); expect(audioCandidateMatchesTitle("Song Namesake", "Song Name")).toBe(false); expect(audioCandidateMatchesTitle("Song [Remastered] Name", "Song Name")).toBe(true); expect(audioCandidateMatchesTitle("Anything", "")).toBe(true); });
  it("extracts version qualifiers in table order", () => { expect(audioVersionQualifiers("Song (Radio Edit)")).toEqual(["radio edit"]); expect(audioVersionQualifiers("Song (Live Remix)")).toEqual(["remix", "live"]); expect(audioVersionQualifiers("Song (Sped Up)")).toEqual(["sped up"]); expect(audioVersionQualifiers("Song (Deluxe Remastered)")).toEqual(["remastered", "deluxe"]); });
  it("matches channels with artist suffixes", () => { expect(audioChannelMatchesArtist("Artist - Topic", "Artist")).toBe(true); expect(audioChannelMatchesArtist("ArtistVEVO", "Artist")).toBe(true); expect(audioChannelMatchesArtist("Artist Official", "Artist")).toBe(true); expect(audioChannelMatchesArtist("Someone Else", "Artist")).toBe(false); });
  it("scores title, version, channel and duration on the exact contract", () => { const selection = evaluateAudioCandidates([{ id: "a", title: "Song", channel: "Artist - Topic", durationSeconds: 200 }, { id: "b", title: "Song (Live)", channel: "Artist", durationSeconds: 200 }, { id: "c", title: "Song", channel: "Other Channel", durationSeconds: 200 }], { title: "Song", artist: "Artist", durationMs: 203_000 }); expect(selection.chosen?.id).toBe("a"); const top = selection.decisions[0]!; expect(top.score).toBe(177); expect(selection.decisions.find((decision) => decision.candidate.id === "b")?.eligible).toBe(false); expect(selection.decisions.find((decision) => decision.candidate.id === "c")?.eligible).toBe(false); });
  it("returns no choice on ties or missing evidence", () => { const tie = evaluateAudioCandidates([{ id: "a", title: "Song", channel: "Artist", durationSeconds: 100 }, { id: "b", title: "Song", channel: "Artist", durationSeconds: 100 }], { title: "Song", artist: "Artist", durationMs: 100_000 }); expect(tie.chosen).toBeNull(); expect(tie.reason).toContain("equally strong evidence"); const none = evaluateAudioCandidates([{ id: "a", title: "Song", channel: "Artist", durationSeconds: 140 }], { title: "Song", artist: "Artist", durationMs: 100_000 }); expect(none.chosen).toBeNull(); expect(none.reason).toContain("No candidate"); });
  it("treats release-variant qualifiers as compatible and collaboration channels as neutral", () => { const selection = evaluateAudioCandidates([{ id: "a", title: "Song (Remastered)", channel: "Some Uploader", durationSeconds: 100 }, { id: "b", title: "Song (Remastered)", channel: "Artist Official", durationSeconds: 100 }], { title: "Song", artist: "Artist", durationMs: 100_000 }); expect(selection.chosen?.id).toBe("b"); const collab = evaluateAudioCandidates([{ id: "c", title: "Song (feat. Guest)", channel: "Different Uploader", durationSeconds: 100 }], { title: "Song (feat. Guest)", artist: "Artist", durationMs: 100_000 }); expect(collab.decisions[0]?.eligible).toBe(true); });
});
describe("audio source chain", () => {
  function source(name: string, overrides: Partial<AudioSource>): AudioSource { return { name, available: async () => true, search: async () => [], download: async () => ({ path: "", format: "" }), owns: () => false, ...overrides }; }
  it("falls back only when primary search errors or returns zero", async () => { const primary = source("TIDAL", { search: async () => { throw new Error("no session"); } }); const fallback = source("YouTube", { search: async () => [{ id: "vid12345678", title: "Song", channel: "Artist", durationSeconds: 100 }] }); const chain = new PriorityAudioSource(primary, fallback); const results = await chain.search("artist song", 10); expect(results[0]?.id).toBe("vid12345678"); const zeroPrimary = source("TIDAL", { search: async () => [] }); const chainZero = new PriorityAudioSource(zeroPrimary, fallback); expect((await chainZero.search("q", 5))[0]?.id).toBe("vid12345678"); const hitPrimary = source("TIDAL", { search: async () => [{ id: "https://tidal.com/browse/track/1", title: "Song", channel: "Artist", durationSeconds: 100 }] }); let fallbackCalled = false; const watchedFallback = source("YouTube", { search: async () => { fallbackCalled = true; return []; } }); const chainHit = new PriorityAudioSource(hitPrimary, watchedFallback); expect((await chainHit.search("q", 5))[0]?.id).toBe("https://tidal.com/browse/track/1"); expect(fallbackCalled).toBe(false); });
  it("combines both search errors", async () => { const primary = source("TIDAL", { search: async () => { throw new Error("no session"); } }); const fallback = source("YouTube", { search: async () => { throw new Error("offline"); } }); const chain = new PriorityAudioSource(primary, fallback); await expect(chain.search("q", 5)).rejects.toThrow("TIDAL search: no session; YouTube search: offline"); });
  it("never reroutes a primary download failure to the fallback", async () => { const primaryOwns = "https://tidal.com/browse/track/1"; const primary = source("TIDAL", { owns: (id) => id === primaryOwns, download: async () => { throw new Error("TIDAL download failed"); } }); let fallbackDownloaded = false; const fallback = source("YouTube", { owns: (id) => /^[A-Za-z0-9_-]{11}$/.test(id), download: async () => { fallbackDownloaded = true; return { path: "/tmp/x", format: "m4a" }; } }); const chain = new PriorityAudioSource(primary, fallback); await expect(chain.download(primaryOwns, "/tmp")).rejects.toThrow("TIDAL download failed"); expect(fallbackDownloaded).toBe(false); });
});
describe("yt-dlp arguments", () => {
  it("builds the search and download command lines", () => { const search = buildYtDlpSearchArgs("artist song", 5); expect(search).toContain("--flat-playlist"); expect(search).toContain("--dump-single-json"); expect(search[search.length - 1]).toBe("ytsearch5:artist song"); const download = buildYtDlpDownloadArgs("vid12345678", "/downloads/stage"); expect(download).toContain("-f"); expect(download).toContain("bestaudio/best"); expect(download[download.length - 1]).toBe("https://www.youtube.com/watch?v=vid12345678"); });
});
describe("native Tidal client", () => {
  function clientWithFetch(fetchImpl: typeof fetch) { const data: TidalIntegrationData = { token: { accessToken: "token", refreshToken: "refresh", expiresAt: Date.now() + 3_600_000, userId: "1" }, verificationState: "verified" }; return new TidalClient({ load: async () => data, save: async () => undefined }, { fetchImpl }); }
  it("searches tracks and normalizes candidates", async () => { const client = clientWithFetch((async (input: string | URL) => { expect(String(input)).toContain("api.tidal.com/v1/search"); return new Response(JSON.stringify({ tracks: { items: [{ id: 42, title: "Song", artists: [{ name: "Artist" }], album: { title: "Album" }, duration: 180 }] } }), { status: 200, headers: { "content-type": "application/json" } }); }) as typeof fetch); const results = await client.searchTracks("song", 5); expect(results).toEqual([{ id: "https://tidal.com/browse/track/42", title: "Song", channel: "Artist", durationSeconds: 180 }]); });
  it("returns track search details with album and cover metadata", async () => {
    const client = clientWithFetch((async (input: string | URL) => {
      const url = String(input);
      if (url.includes("/search?") && url.includes("types=TRACKS")) {
        return new Response(JSON.stringify({ tracks: { items: [{ id: 42, title: "Song", artists: [{ name: "Artist" }, { name: "Guest" }], album: { title: "Album", cover: "11111111-2222-3333-4444-555555555555" }, duration: 180 }] } }), { status: 200 });
      }
      return new Response("not found", { status: 404 });
    }) as typeof fetch);
    const details = await client.searchTrackDetails("Artist Song", 5);
    expect(details).toEqual([{ tidalId: "42", title: "Song", artist: "Artist, Guest", primaryArtist: "Artist", album: "Album", albumArtist: "Artist", durationMs: 180_000, coverUrl: "https://resources.tidal.com/images/11111111/2222/3333/4444/555555555555/640x640.jpg" }]);
  });
  it("looks up artists, artist albums and album tracks for discography", async () => {
    const client = clientWithFetch((async (input: string | URL) => {
      const url = String(input);
      if (url.includes("/search?") && url.includes("types=ARTISTS")) {
        return new Response(JSON.stringify({ artists: { items: [{ id: 123, name: "Test Artist" }, { id: 124, name: "Other" }] } }), { status: 200 });
      }
      if (url.includes("/artists/123/albums")) {
        return new Response(JSON.stringify({ items: [
          { id: 900, title: "Album One", releaseDate: "2020-05-01", numberOfTracks: 12, type: "ALBUM", cover: "11111111-2222-3333-4444-555555555555", artist: { name: "Test Artist" } },
          { id: 901, title: "Short Player", releaseDate: "2022-01-01", numberOfTracks: 5, cover: "22222222-2222-3333-4444-555555555555" },
        ] }), { status: 200 });
      }
      if (url.includes("/albums/900/items")) {
        return new Response(JSON.stringify({ items: [
          { item: { id: 501, title: "Second", duration: 200, trackNumber: 2, volumeNumber: 1 }, type: "track" },
          { item: { id: 500, title: "First", duration: 100, trackNumber: 1, volumeNumber: 1 }, type: "track" },
        ] }), { status: 200 });
      }
      if (url.includes("/albums/900")) {
        return new Response(JSON.stringify({ id: 900, title: "Album One", releaseDate: "2020-05-01", numberOfTracks: 2, type: "ALBUM", cover: "11111111-2222-3333-4444-555555555555", artist: { name: "Test Artist" } }), { status: 200 });
      }
      return new Response("not found", { status: 404 });
    }) as typeof fetch);
    expect(await client.searchArtists("Test Artist")).toEqual([{ id: "123", name: "Test Artist" }, { id: "124", name: "Other" }]);
    const albums = await client.getArtistAlbums("123");
    expect(albums).toEqual([
      { tidalId: "900", title: "Album One", releaseDate: "2020-05-01", year: 2020, primaryType: "ALBUM", trackCount: 12, coverUrl: "https://resources.tidal.com/images/11111111/2222/3333/4444/555555555555/640x640.jpg", artistName: "Test Artist" },
      { tidalId: "901", title: "Short Player", releaseDate: "2022-01-01", year: 2022, primaryType: "EP", trackCount: 5, coverUrl: "https://resources.tidal.com/images/22222222/2222/3333/4444/555555555555/640x640.jpg", artistName: "" },
    ]);
    const detail = await client.getAlbum("900");
    expect(detail.album).toMatchObject({ tidalId: "900", title: "Album One", year: 2020, primaryType: "ALBUM", trackCount: 2, artistName: "Test Artist" });
    expect(detail.tracks).toEqual([
      { tidalId: "500", title: "First", disc: 1, number: 1, durationMs: 100_000 },
      { tidalId: "501", title: "Second", disc: 1, number: 2, durationMs: 200_000 },
    ]);
  });
  it("downloads BTS FLAC segments and refuses encrypted streams", async () => { const dir = mkdtempSync(join(tmpdir(), "whydah-tidal-")); try { const manifest = Buffer.from(JSON.stringify({ urls: ["https://cdn/1", "https://cdn/2"], codecs: "flac", mimeType: "audio/flac", encryptionType: "NONE" })).toString("base64"); const okFetch = (async (input: string | URL) => { const url = String(input); if (url.includes("playbackinfopostpaywall")) { return new Response(JSON.stringify({ manifest, manifestMimeType: "application/vnd.tidal.bts" }), { status: 200 }); } if (url === "https://cdn/1") return new Response(new Uint8Array([1, 2, 3]), { status: 200 }); if (url === "https://cdn/2") return new Response(new Uint8Array([4, 5]), { status: 200 }); return new Response("not found", { status: 404 }); }) as typeof fetch; const client = clientWithFetch(okFetch); const downloaded = await client.downloadTrack("https://tidal.com/browse/track/42", dir); expect(downloaded.format).toBe("flac"); expect(downloaded.path.endsWith(".flac")).toBe(true); expect([...readFileSync(downloaded.path)]).toEqual([1, 2, 3, 4, 5]); const encrypted = Buffer.from(JSON.stringify({ urls: ["https://cdn/1"], codecs: "mp4a.40.2", mimeType: "audio/mp4", encryptionType: "OLD_AES" })).toString("base64"); const encFetch = (async (input: string | URL) => { if (String(input).includes("playbackinfopostpaywall")) { return new Response(JSON.stringify({ manifest: encrypted, manifestMimeType: "application/vnd.tidal.bts" }), { status: 200 }); } return new Response("", { status: 404 }); }) as typeof fetch; await expect(clientWithFetch(encFetch).downloadTrack("https://tidal.com/browse/track/42", dir)).rejects.toThrow("encrypted stream"); } finally { rmSync(dir, { recursive: true, force: true }); } });
});
