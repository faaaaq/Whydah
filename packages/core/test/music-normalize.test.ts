import { describe, expect, it } from "vitest";
import {
  artistNamesEqual,
  compactMatchName,
  editionlessTitleKey,
  isGenuineMusicBrainzId,
  localAlbumId,
  localArtistId,
  matchNameEqual,
  normalizeArtistName,
  normalizeMatchName,
  primaryArtistName,
  stripTrailingEditionNote,
  trimArticle,
} from "../src/music/normalize.js";

describe("music normalize", () => {
  it("folds case, accents, punctuation and compatibility characters", () => {
    expect(normalizeMatchName("  Beyoncé  ")).toBe("beyonce");
    expect(normalizeMatchName("AC/DC")).toBe("ac dc");
    expect(normalizeMatchName("Jay‐Z")).toBe("jay z");
    expect(normalizeMatchName("Rock & Roll")).toBe("rock and roll");
    expect(normalizeMatchName("Vol. 2 Pt. 1")).toBe("volume 2 part 1");
    expect(normalizeMatchName("Café\u00a0München")).toBe("cafe munchen");
  });

  it("compares compact names", () => {
    expect(compactMatchName("AC/DC")).toBe("acdc");
    expect(matchNameEqual("AC/DC", "ACDC")).toBe(true);
    expect(matchNameEqual("The Cure", "Cure")).toBe(false);
    expect(matchNameEqual("", "")).toBe(false);
  });

  it("strips trailing edition notes", () => {
    expect(stripTrailingEditionNote("Album (Deluxe Edition)")).toEqual({ value: "Album", stripped: true });
    expect(stripTrailingEditionNote("Album [Remastered]")).toEqual({ value: "Album", stripped: true });
    expect(stripTrailingEditionNote("Album - Special Edition")).toEqual({ value: "Album", stripped: true });
    expect(stripTrailingEditionNote("Album (Live)")).toEqual({ value: "Album (Live)", stripped: false });
    expect(editionlessTitleKey("Album (Deluxe)")).toBe("album");
    expect(editionlessTitleKey("Album (Live)")).toBe("");
  });

  it("folds reviewed artist aliases and leading articles", () => {
    expect(normalizeArtistName("(hed) p.e.")).toBe("hed planet earth");
    expect(normalizeArtistName("ABK")).toBe("anybody killa");
    expect(artistNamesEqual("The Beatles", "Beatles")).toBe(true);
    expect(artistNamesEqual("Various", "Various Artists")).toBe(true);
    expect(artistNamesEqual("The Cure", "Cure")).toBe(true);
    expect(trimArticle("the")).toBe("the");
    expect(primaryArtistName("Artist feat. Guest")).toBe("Artist");
    expect(primaryArtistName("Artist & Guest")).toBeUndefined();
  });

  it("builds deterministic local identifiers", () => {
    expect(localArtistId("Beyoncé")).toBe(localArtistId("BEYONCE"));
    expect(localArtistId("Beyoncé")).toMatch(/^local-artist:[0-9a-f]{16}$/);
    expect(localAlbumId("Artist", "Album (Deluxe)")).toBe(localAlbumId("artist", "Album (Deluxe)"));
    expect(localAlbumId("Artist", "Album")).toBe(localAlbumId("Artist", "album!"));
    expect(localAlbumId("Artist", "Album")).not.toBe(localAlbumId("Artist", "Other"));
    expect(isGenuineMusicBrainzId("11111111-2222-3333-4444-555555555555")).toBe(true);
    expect(isGenuineMusicBrainzId("local-track:abc")).toBe(false);
  });
});
