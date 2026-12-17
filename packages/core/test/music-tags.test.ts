import { describe, expect, it } from "vitest";
import { buildWriteTagsArgs, parseProbeJson, verifyTagDocument } from "../src/music/tags.js";

describe("music tags", () => {
  const probe = JSON.stringify({
    format: {
      format_name: "flac",
      duration: "183.5",
      bit_rate: "900000",
      tags: {
        ARTIST: "Artist",
        ALBUMARTIST: "Album Artist",
        album: "Album",
        title: "Title",
        Track: "3/12",
        disc: "1/2",
        DATE: "1999-05-01",
        MUSICBRAINZ_ALBUMID: "11111111-2222-3333-4444-555555555555",
        musicbrainz_releasegroupid: "22222222-2222-3333-4444-555555555555",
        musicbrainz_albumartistid: "33333333-2222-3333-4444-555555555555",
      },
    },
    streams: [
      { codec_type: "audio", sample_rate: "44100", channels: 2, tags: { TITLE: "Stream title" } },
    ],
  });

  it("parses ffprobe output with format tags winning", () => {
    const doc = parseProbeJson(probe);
    expect(doc.format).toBe("flac");
    expect(doc.durationMs).toBe(183500);
    expect(doc.bitrate).toBe(900);
    expect(doc.sampleRate).toBe(44100);
    expect(doc.channels).toBe(2);
    expect(doc.artist).toBe("Artist");
    expect(doc.albumArtist).toBe("Album Artist");
    expect(doc.track).toBe(3);
    expect(doc.trackTotal).toBe(12);
    expect(doc.disc).toBe(1);
    expect(doc.discTotal).toBe(2);
    expect(doc.year).toBe(1999);
    expect(doc.musicbrainzReleaseGroupId).toBe("22222222-2222-3333-4444-555555555555");
    expect(doc.musicbrainzAlbumArtistId).toBe("33333333-2222-3333-4444-555555555555");
    expect(doc.raw.title).toBe("Title");
  });

  it("falls back album artist to artist", () => {
    const doc = parseProbeJson(JSON.stringify({ format: { format_name: "mp3", tags: { artist: "Just Artist", album: "A", title: "T" } } }));
    expect(doc.albumArtist).toBe("Just Artist");
    expect(doc.format).toBe("mp3");
  });

  it("builds ffmpeg args with codec copy and container flags", () => {
    const args = buildWriteTagsArgs("in.flac", "out.flac", {
      artist: "A",
      albumArtist: "AA",
      album: "Album",
      title: "T",
      track: 2,
      trackTotal: 10,
      disc: 1,
      discTotal: 2,
      year: 2001,
      musicbrainzArtistId: "44444444-2222-3333-4444-555555555555",
      musicbrainzReleaseGroupId: "local-album:deadbeef",
    });
    expect(args).toContain("-c");
    expect(args).toContain("-map_metadata");
    expect(args).toContain("track=2/10");
    expect(args).toContain("disc=1/2");
    expect(args).toContain("date=2001");
    expect(args).toContain("musicbrainz_artistid=44444444-2222-3333-4444-555555555555");
    expect(args.join(" ")).not.toContain("local-album");
    expect(args[args.length - 1]).toBe("out.flac");

    const mp3 = buildWriteTagsArgs("in.mp3", "out.mp3", { title: "T" });
    expect(mp3).toContain("-id3v2_version");
    const m4a = buildWriteTagsArgs("in.m4a", "out.m4a", { title: "T" });
    expect(m4a).toContain("use_metadata_tags");
  });

  it("verifies written tag fields", () => {
    const doc = parseProbeJson(probe);
    expect(verifyTagDocument(doc, { artist: "Artist", album: "Album", title: "Title", track: 3, disc: 1, year: 1999 })).toBeNull();
    expect(verifyTagDocument(doc, { title: "Wrong" })).toContain("title");
    expect(verifyTagDocument(doc, { track: 4 })).toContain("track");
  });
});
