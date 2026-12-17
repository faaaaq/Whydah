import { describe, expect, it } from "vitest";
import { matchTrackInAlbum } from "../src/music/matcher.js";
import type { MusicTrack, ScanFileRow } from "../src/music/types.js";

function track(overrides: Partial<MusicTrack> & { id: string; disc: number; number: number; title: string }): MusicTrack {
  return {
    albumId: "album",
    musicbrainzId: "",
    recordingId: "",
    durationMs: 180000,
    createdAt: 0,
    updatedAt: 0,
    ...overrides,
  };
}

function file(overrides: Partial<ScanFileRow> = {}): ScanFileRow {
  return {
    id: "file",
    scanId: "scan",
    root: "/music",
    relativePath: "x.flac",
    sizeBytes: 1,
    modifiedAt: 1,
    sha256: "",
    format: "flac",
    durationMs: 180000,
    bitrate: 900,
    sampleRate: 44100,
    channels: 2,
    tagArtist: "",
    tagAlbumArtist: "",
    tagAlbum: "Album",
    tagTitle: "",
    tagTrack: null,
    tagDisc: null,
    tagYear: null,
    tagMusicbrainzArtist: "",
    tagMusicbrainzAlbum: "",
    tagMusicbrainzReleaseGroup: "",
    tagMusicbrainzTrack: "",
    tagMusicbrainzRecording: "",
    tagJson: "{}",
    artistId: null,
    albumId: null,
    trackId: null,
    ambiguous: false,
    state: "unresolved",
    error: "",
    ...overrides,
  };
}

describe("music track matching", () => {
  const tracks = [
    track({ id: "t1", disc: 1, number: 1, title: "One", musicbrainzId: "11111111-1111-1111-1111-111111111111" }),
    track({ id: "t2", disc: 1, number: 2, title: "Two (feat. Guest)", recordingId: "22222222-2222-2222-2222-222222222222" }),
    track({ id: "t3", disc: 2, number: 1, title: "Three" }),
  ];

  it("matches by MusicBrainz track id first", () => {
    const result = matchTrackInAlbum(tracks, file({ tagMusicbrainzTrack: "11111111-1111-1111-1111-111111111111", tagTitle: "Something else" }));
    expect(result.trackId).toBe("t1");
  });

  it("matches by recording id", () => {
    const result = matchTrackInAlbum(tracks, file({ tagMusicbrainzRecording: "22222222-2222-2222-2222-222222222222", tagTitle: "Anything" }));
    expect(result.trackId).toBe("t2");
  });

  it("uses disc/number with missing disc on a single-disc album", () => {
    const single = tracks.filter((entry) => entry.disc === 1);
    expect(matchTrackInAlbum(single, file({ tagTrack: 2, tagTitle: "Two" })).trackId).toBe("t2");
  });

  it("uses title to disambiguate a multi-disc equal track number", () => {
    const result = matchTrackInAlbum(tracks, file({ tagTrack: 1, tagTitle: "Three" }));
    expect(result.trackId).toBe("t3");
  });

  it("matches featured-credit folding and rejects ambiguous base titles", () => {
    expect(matchTrackInAlbum(tracks, file({ tagTitle: "Two" })).trackId).toBe("t2");
    const ambiguous = [
      track({ id: "a", disc: 1, number: 1, title: "Song" }),
      track({ id: "b", disc: 1, number: 2, title: "Song (feat. X)" }),
    ];
    const result = matchTrackInAlbum(ambiguous, file({ tagTitle: "Song" }));
    expect(result.trackId).toBe("a");
    expect(result.ambiguous).toBe(false);
  });

  it("returns unresolved for unknown title without a number", () => {
    const result = matchTrackInAlbum(tracks, file({ tagTitle: "Nope" }));
    expect(result.trackId).toBeNull();
    expect(result.ambiguous).toBe(false);
  });
});
