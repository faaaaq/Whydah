import { afterEach, describe, expect, it, vi } from "vitest";
import { mkdtempSync, readFileSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { SubtitleService } from "../src/subtitles/service.js";
import type { SubtitleProviderAdapter } from "../src/subtitles/providers.js";
import type { SubtitleSearchResult } from "../src/subtitles/types.js";

const directories: string[] = [];
afterEach(() => {
  vi.unstubAllGlobals();
  while (directories.length) rmSync(directories.pop()!, { recursive: true, force: true });
});

function result(fileId = 42): SubtitleSearchResult {
  return {
    id: "provider-subtitle",
    providerId: "opensubtitles",
    fileId,
    language: "en",
    format: "srt",
    flags: [],
    release: "Example.2024.1080p.WEB",
    movieName: "Example",
    bytes: 0,
    downloadUrl: "",
  };
}

describe("SubtitleService exact selection and writes", () => {
  it("resolves opaque selections only for their original media file", () => {
    const service = new SubtitleService({});
    const [cached] = service.cacheSearchResults("mf1", [result()]);
    expect(cached?.searchId).toBeTruthy();
    expect(service.resolveSearchResult("mf1", cached!.searchId!)).toMatchObject({ fileId: 42, id: "provider-subtitle" });
    expect(() => service.resolveSearchResult("mf2", cached!.searchId!)).toThrow(/different media file/);
  });

  it("downloads the selected file ID and writes a correctly named sidecar", async () => {
    const dir = mkdtempSync(join(tmpdir(), "whydah-subtitle-service-"));
    directories.push(dir);
    const mediaPath = join(dir, "Example.2024.mkv");
    writeFileSync(mediaPath, "video");
    const downloadedIds: string[] = [];
    const adapter: SubtitleProviderAdapter = {
      id: "opensubtitles",
      name: "OpenSubtitles",
      search: async () => [],
      download: async (id) => {
        downloadedIds.push(id);
        return {
          language: "en",
          format: "srt",
          flags: [],
          fileName: "chosen.srt",
          downloadUrl: "https://download.example/chosen.srt",
          providerId: "opensubtitles",
        };
      },
      test: async () => undefined,
    };
    const service = new SubtitleService({});
    service.registerAdapter(adapter);
    vi.stubGlobal("fetch", vi.fn(async () => new Response("1\n00:00:01,000 --> 00:00:02,000\nHello")));

    const downloaded = await service.download(result(42), mediaPath);
    expect(downloadedIds).toEqual(["42"]);
    expect(downloaded.path).toBe(join(dir, "Example.2024.en.srt"));
    expect(readFileSync(downloaded.path, "utf8")).toContain("Hello");
    await expect(service.download(result(43), mediaPath)).rejects.toThrow(/already exists/);
    expect(readFileSync(downloaded.path, "utf8")).toContain("Hello");

    await service.download(result(44), mediaPath, { replace: true });
    expect(downloadedIds).toEqual(["42", "43", "44"]);
  });
});
