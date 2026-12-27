import { describe, expect, it } from "vitest";
import { OpenSubtitlesAdapter } from "../src/subtitles/opensubtitles.js";
import { WhydahError } from "../src/lib/errors.js";

/** Placeholder credential for contract tests; never a real API key. */
const placeholder = (value: string): string => value;

function json(payload: unknown, status = 200, headers: Record<string, string> = {}) {
  return new Response(JSON.stringify(payload), { status, headers: { "content-type": "application/json", ...headers } });
}

const searchPayload = {
  data: [{
    id: "subtitle-1",
    attributes: {
      language: "en",
      release: "Example.Show.S02E05.1080p.WEB",
      download_count: 321,
      ratings: 8.5,
      hearing_impaired: true,
      foreign_parts_only: false,
      ai_translated: false,
      machine_translated: false,
      feature_details: { title: "Example Show", year: 2024, season_number: 2, episode_number: 5 },
      files: [{ file_id: 456, file_name: "example.en.sdh.srt" }],
    },
  }],
};

describe("OpenSubtitles.com API contract", () => {
  it("searches with an API key and normalizes episode results and file IDs", async () => {
    const calls: { url: string; init?: RequestInit }[] = [];
    const adapter = new OpenSubtitlesAdapter({
      apiKey: placeholder("test-key"),
      fetchFn: async (url, init) => {
        calls.push({ url: String(url), init });
        return json(searchPayload);
      },
    });

    const results = await adapter.search({ tmdbId: 100, seasonNumber: 2, episodeNumber: 5, language: "en", title: "Example Show" });
    const url = new URL(calls[0]!.url);
    expect(url.origin + url.pathname).toBe("https://api.opensubtitles.com/api/v1/subtitles");
    expect(url.searchParams.get("parent_tmdb_id")).toBe("100");
    expect(url.searchParams.get("season_number")).toBe("2");
    expect(url.searchParams.get("episode_number")).toBe("5");
    expect(url.searchParams.get("languages")).toBe("en");
    expect((calls[0]!.init?.headers as Record<string, string>)["Api-Key"]).toBe("test-key");
    expect((calls[0]!.init?.headers as Record<string, string>).Authorization).toBeUndefined();

    expect(results).toHaveLength(1);
    expect(results[0]).toMatchObject({
      id: "subtitle-1",
      providerId: "opensubtitles",
      fileId: 456,
      fileName: "example.en.sdh.srt",
      release: "Example.Show.S02E05.1080p.WEB",
      language: "en",
      format: "srt",
      seasonNumber: 2,
      episodeNumber: 5,
      downloadCount: 321,
      hearingImpaired: true,
      flags: ["sdh"],
    });
  });

  it("downloads the exact selected file and parses top-level quota fields", async () => {
    const calls: { url: string; init?: RequestInit }[] = [];
    const adapter = new OpenSubtitlesAdapter({
      apiKey: placeholder("test-key"),
      fetchFn: async (url, init) => {
        calls.push({ url: String(url), init });
        return json({ link: "https://download.example/subtitle.srt", file_name: "subtitle.srt", requests: 4, remaining: 1, reset_time: "2 hours", reset_time_utc: "2026-12-14T12:00:00Z" });
      },
    });

    const result = await adapter.download("456", "opensubtitles");
    expect(calls[0]!.url).toBe("https://api.opensubtitles.com/api/v1/download");
    expect(JSON.parse(String(calls[0]!.init?.body))).toEqual({ file_id: 456 });
    expect((calls[0]!.init?.headers as Record<string, string>)["Api-Key"]).toBe("test-key");
    expect(result).toMatchObject({
      providerId: "opensubtitles",
      fileName: "subtitle.srt",
      format: "srt",
      downloadUrl: "https://download.example/subtitle.srt",
      requests: 4,
      remaining: 1,
      resetTime: "2 hours",
    });
  });

  it("uses optional account login and retries an expired token once", async () => {
    const calls: { url: string; init?: RequestInit }[] = [];
    let loginCount = 0;
    const adapter = new OpenSubtitlesAdapter({
      apiKey: placeholder("test-key"),
      username: "user",
      password: "pass",
      fetchFn: async (url, init) => {
        calls.push({ url: String(url), init });
        if (String(url).endsWith("/login")) {
          loginCount++;
          return json({ token: `token-${loginCount}` });
        }
        if (loginCount === 1) return json({ message: "expired" }, 401);
        return json({ data: [] });
      },
    });

    await adapter.search({ language: "en" });
    expect(loginCount).toBe(2);
    const logins = calls.filter((call) => call.url.endsWith("/login"));
    expect(JSON.parse(String(logins[0]!.init?.body))).toEqual({ username: "user", password: "pass" });
    expect((logins[0]!.init?.headers as Record<string, string>)["Api-Key"]).toBe("test-key");
    const searches = calls.filter((call) => call.url.includes("/subtitles?"));
    expect((searches[0]!.init?.headers as Record<string, string>).Authorization).toBe("Bearer token-1");
    expect((searches[1]!.init?.headers as Record<string, string>).Authorization).toBe("Bearer token-2");
  });

  it("surfaces rate-limit retry and quota metadata", async () => {
    const adapter = new OpenSubtitlesAdapter({
      apiKey: placeholder("test-key"),
      fetchFn: async () => json({ message: "quota exhausted", remaining: 0, reset_time: "1 hour" }, 429, { "retry-after": "12" }),
    });

    const error = await adapter.search({ language: "en" }).catch((err) => err);
    expect(error).toBeInstanceOf(WhydahError);
    expect(error.details).toMatchObject({ retryAfterSeconds: 12, remaining: 0, resetTime: "1 hour" });
  });
});
