import { describe, expect, it } from "vitest";
import { buildMkvPurgeArgs, isMkvPath, parseFfprobeIdentification, parseMkvIdentification, parseMkvTagsXml } from "../src/storage/mkv-titles.js";

const identification = JSON.stringify({
  container: {
    type: "Matroska",
    properties: { title: "Some.Release.2024.1080p.WEB-DL-GROUP" },
  },
  tracks: [
    { id: 0, type: "video", properties: { number: 1 } },
    { id: 1, type: "audio", properties: { number: 2, track_name: "English DTS-HD MA 5.1" } },
    { id: 2, type: "subtitle", properties: { number: 3, track_name: "English SDH" } },
  ],
  // Only a count is reported by mkvmerge; values come from mkvextract.
  global_tags: [{ num_entries: 1 }],
});

const tagsXml = `<?xml version="1.0"?>
<Tags>
  <Tag>
    <Targets><TargetTypeValue>50</TargetTypeValue></Targets>
    <Simple><Name>TITLE</Name><String>Tagged Global Title</String></Simple>
    <Simple><Name>ENCODER</Name><String>Test Encoder</String></Simple>
  </Tag>
  <Tag>
    <Targets><TrackUID>42</TrackUID></Targets>
    <Simple><Name>TITLE</Name><String>Track &amp; Tag Title</String></Simple>
  </Tag>
</Tags>`;

describe("MKV identification parsing", () => {
  it("reads the segment title and track names", () => {
    const info = parseMkvIdentification(identification);
    expect(info).not.toBeNull();
    expect(info!.segmentTitle).toBe("Some.Release.2024.1080p.WEB-DL-GROUP");
    expect(info!.tagTitles).toEqual([]);
    expect(info!.trackNames).toEqual([
      { position: 2, type: "audio", name: "English DTS-HD MA 5.1" },
      { position: 3, type: "subtitle", name: "English SDH" },
    ]);
  });

  it("returns null for non-Matroska or malformed JSON", () => {
    expect(parseMkvIdentification("not json")).toBeNull();
    expect(parseMkvIdentification(JSON.stringify({ tracks: [] }))).toBeNull();
  });

  it("ignores empty titles and whitespace-only names", () => {
    const info = parseMkvIdentification(
      JSON.stringify({
        container: { properties: { title: "   " } },
        tracks: [{ id: 0, type: "audio", properties: { track_name: "  " } }],
      }),
    );
    expect(info!.segmentTitle).toBeNull();
    expect(info!.trackNames).toEqual([]);
    expect(buildMkvPurgeArgs(info!)).toEqual([]);
  });
});

describe("MKV tag parsing", () => {
  it("finds TITLE entries at global and track scope, decoding entities", () => {
    expect(parseMkvTagsXml(tagsXml)).toEqual(["Tagged Global Title", "Track & Tag Title"]);
  });

  it("ignores other tag names and empty documents", () => {
    expect(parseMkvTagsXml("<Tags><Tag><Simple><Name>ENCODER</Name><String>x</String></Simple></Tag></Tags>")).toEqual([]);
    expect(parseMkvTagsXml("")).toEqual([]);
  });
});

describe("ffprobe fallback parsing", () => {
  const probe = JSON.stringify({
    format: { format_name: "matroska,webm", tags: { title: "Legacy Release Title" } },
    streams: [
      { index: 0, codec_type: "video", tags: {} },
      { index: 1, codec_type: "audio", tags: { title: "English DTS-HDMA core 5.1" } },
      { index: 2, codec_type: "subtitle", tags: { title: "English SDH" } },
    ],
  });

  it("reads the format title and per-stream names", () => {
    const info = parseFfprobeIdentification(probe);
    expect(info).not.toBeNull();
    expect(info!.segmentTitle).toBe("Legacy Release Title");
    expect(info!.trackNames).toEqual([
      { position: 2, type: "audio", name: "English DTS-HDMA core 5.1" },
      { position: 3, type: "subtitle", name: "English SDH" },
    ]);
  });

  it("accepts a Matroska file with no titles", () => {
    const info = parseFfprobeIdentification(JSON.stringify({ format: { format_name: "matroska,webm" }, streams: [{ index: 0, codec_type: "video" }] }));
    expect(info).toEqual({ segmentTitle: null, tagTitles: [], trackNames: [] });
  });

  it("rejects non-Matroska containers and malformed JSON", () => {
    expect(parseFfprobeIdentification(JSON.stringify({ format: { format_name: "mov,mp4,m4a,3gp,3g2,mj2" } }))).toBeNull();
    expect(parseFfprobeIdentification("not json")).toBeNull();
  });
});

describe("mkvpropedit arguments", () => {
  it("deletes the segment title and keeps track names by default", () => {
    const info = parseMkvIdentification(identification)!;
    expect(buildMkvPurgeArgs(info)).toEqual(["--edit", "info", "--delete", "title"]);
  });

  it("clears the tag block when a TITLE tag exists (mkvpropedit cannot delete one key)", () => {
    const info = parseMkvIdentification(identification)!;
    info.tagTitles = ["Tagged Global Title"];
    expect(buildMkvPurgeArgs(info)).toEqual(["--edit", "info", "--delete", "title", "--tags", "all:"]);
  });

  it("adds one name deletion per named track when track names are enabled", () => {
    const info = parseMkvIdentification(identification)!;
    expect(buildMkvPurgeArgs(info, { trackNames: true })).toEqual([
      "--edit", "info", "--delete", "title",
      "--edit", "track:@2", "--delete", "name",
      "--edit", "track:@3", "--delete", "name",
    ]);
  });

  it("only deletes the track names that exist", () => {
    const info = parseMkvIdentification(
      JSON.stringify({
        container: { properties: {} },
        tracks: [
          { id: 0, type: "audio", properties: {} },
          { id: 1, type: "audio", properties: { number: 2, track_name: "Japanese" } },
        ],
      }),
    )!;
    expect(buildMkvPurgeArgs(info, { trackNames: true })).toEqual(["--edit", "track:@2", "--delete", "name"]);
  });
});

describe("MKV path detection", () => {
  it("accepts .mkv regardless of casing and rejects other containers", () => {
    expect(isMkvPath("/movies/Film.mkv")).toBe(true);
    expect(isMkvPath("/movies/Film.MKV")).toBe(true);
    expect(isMkvPath("/movies/Film.mp4")).toBe(false);
    expect(isMkvPath("/movies/Film.mkv.part")).toBe(false);
  });
});
