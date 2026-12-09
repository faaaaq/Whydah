import { describe, expect, it } from "vitest";
import { parseCsv, parseImdbCsv, parseRequestListReference } from "../src/requests/lists.js";

describe("request list references", () => {
  it("accepts TMDB list URLs and ids", () => {
    expect(parseRequestListReference("https://www.themoviedb.org/list/8245061")).toEqual({ provider: "tmdb", reference: "8245061" });
    expect(parseRequestListReference("tmdb:8245061")).toEqual({ provider: "tmdb", reference: "8245061" });
    expect(parseRequestListReference("8245061", "tmdb")).toEqual({ provider: "tmdb", reference: "8245061" });
  });

  it("accepts Trakt list and watchlist URLs", () => {
    expect(parseRequestListReference("https://trakt.tv/users/alice/lists/favorites")).toEqual({
      provider: "trakt",
      reference: "alice/favorites",
    });
    expect(parseRequestListReference("https://trakt.tv/users/alice/watchlist")).toEqual({
      provider: "trakt",
      reference: "alice/watchlist",
    });
    expect(parseRequestListReference("trakt:alice/favorites")).toEqual({ provider: "trakt", reference: "alice/favorites" });
  });

  it("accepts IMDb list URLs", () => {
    expect(parseRequestListReference("https://www.imdb.com/list/ls004177261/")).toEqual({
      provider: "imdb",
      reference: "ls004177261",
    });
    expect(parseRequestListReference("imdb:LS004177261", "imdb")).toEqual({ provider: "imdb", reference: "ls004177261" });
  });

  it("rejects references it cannot classify", () => {
    expect(() => parseRequestListReference("https://example.com/list/1")).toThrow(/TMDB, Trakt or IMDb/);
    expect(() => parseRequestListReference("https://trakt.tv/users/alice")).toThrow(/Trakt list URL/);
  });
});

describe("IMDb CSV import", () => {
  it("parses the standard list export", () => {
    const csv = [
      "Position,Const,Title,Year,Title Type",
      "1,tt0111161,The Shawshank Redemption,1994,Movie",
      "2,tt0108052,Schindler's List,1993,Movie",
      '3,tt0903747,"Breaking Bad, Complete Series",2008,TV Series',
    ].join("\r\n");
    expect(parseImdbCsv(csv)).toEqual([
      { imdbId: "tt0111161", kind: "movie", title: "The Shawshank Redemption", year: 1994 },
      { imdbId: "tt0108052", kind: "movie", title: "Schindler's List", year: 1993 },
      { imdbId: "tt0903747", kind: "series", title: "Breaking Bad, Complete Series", year: 2008 },
    ]);
  });

  it("skips episodes and video games, and de-duplicates ids", () => {
    const csv = [
      "Const,Title,Year,Title Type",
      "tt1,An Episode,2020,TV Episode",
      "tt2,A Game,2020,Video Game",
      "tt3,A Movie,2020,Movie",
      "tt3,A Movie,2020,Movie",
    ].join("\n");
    expect(parseImdbCsv(csv)).toEqual([{ imdbId: "tt3", kind: "movie", title: "A Movie", year: 2020 }]);
  });

  it("supports ratings exports without a title type column", () => {
    const csv = ["Const,Title,Year,Your Rating,Date Rated", "tt0133093,The Matrix,1999,10,2026-01-01"].join("\n");
    expect(parseImdbCsv(csv)).toEqual([{ imdbId: "tt0133093", kind: "movie", title: "The Matrix", year: 1999 }]);
  });

  it("rejects files without an IMDb const column", () => {
    expect(() => parseImdbCsv("Title,Year\nSomething,2020")).toThrow(/Const column/);
  });

  it("parses quoted commas and escaped quotes", () => {
    expect(parseCsv('a,"b,c","d""e"\n1,2,3')).toEqual([
      ["a", "b,c", 'd"e'],
      ["1", "2", "3"],
    ]);
  });
});
