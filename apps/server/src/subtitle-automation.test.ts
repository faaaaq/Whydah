import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { mkdtempSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { createContainer, type Container } from "./container.js";
import { runSubtitleWanted } from "./jobs/subtitles.js";
import type { SubtitleProviderAdapter } from "@whydah/core";

let container: Container;
let previousModules: string | undefined;
let mediaDir: string;

beforeEach(async () => {
  previousModules = process.env.WHYDAH_MODULES;
  process.env.WHYDAH_MODULES = "core,subtitles";
  const dir = mkdtempSync(join(tmpdir(), "whydah-subtitle-auto-"));
  mediaDir = mkdtempSync(join(tmpdir(), "whydah-subtitle-auto-media-"));
  container = await createContainer({
    host: "127.0.0.1", port: 0, dataDir: dir, configDir: dir,
    db: { driver: "sqlite", url: join(dir, "test.db") }, logLevel: "silent", vpnIsolated: false,
    ffprobePath: "ffprobe", ffmpegPath: "ffmpeg", mkvpropeditPath: "mkvpropedit", mkvmergePath: "mkvmerge", mkvextractPath: "mkvextract", staticDir: undefined,
  });
  await container.db.raw.run(`INSERT INTO library_items (id, kind, title, sort_title, tmdb_id, subtitle_auto, added_at, updated_at) VALUES ('item1', 'series', 'Example Show', 'Example Show', 100, 1, 0, 0)`);
  for (const episode of [1, 2]) {
    const episodeId = `ep${episode}`;
    const mediaId = `mf${episode}`;
    const path = join(mediaDir, `Example.S01E0${episode}.mkv`);
    writeFileSync(path, "video");
    await container.db.raw.run(`INSERT INTO episodes (id, item_id, season_number, episode_number) VALUES (?, 'item1', 1, ?)`, [episodeId, episode]);
    await container.db.raw.run(
      `INSERT INTO media_files (id, path, size, mtime, item_id, episode_id, status, added_at, last_seen_at) VALUES (?, ?, 5, 0, 'item1', ?, 'ok', 0, 0)`,
      [mediaId, path, episodeId],
    );
  }
  const provider: SubtitleProviderAdapter = {
    id: "opensubtitles",
    name: "OpenSubtitles",
    search: async (opts) => [{
      id: `subtitle-${opts.episodeNumber ?? 0}`,
      fileId: opts.episodeNumber ?? 1,
      providerId: "opensubtitles",
      language: opts.language,
      format: "srt",
      flags: [],
      release: "Example.Show.1080p.WEB",
      movieName: "Example Show",
      bytes: 0,
      downloadUrl: "",
      score: 80,
    }],
    download: async (id) => ({
      language: "en", format: "srt", flags: [], fileName: "chosen.srt",
      downloadUrl: `https://download.example/${id}.srt`, providerId: "opensubtitles", remaining: 10,
    }),
    test: async () => undefined,
  };
  container.subtitles.registerAdapter(provider);
  vi.stubGlobal("fetch", vi.fn(async () => new Response("subtitle")));
});

afterEach(async () => {
  vi.unstubAllGlobals();
  await container.db.close();
  if (previousModules === undefined) delete process.env.WHYDAH_MODULES;
  else process.env.WHYDAH_MODULES = previousModules;
});

describe("subtitle Wanted automation", () => {
  it("requires the global switch and respects per-run and daily caps", async () => {
    const disabled = await runSubtitleWanted(container, {}, "job-disabled", new AbortController().signal);
    expect(disabled.skipped).toMatch(/disabled/);

    await container.settings.update({ subtitles: { autoDownload: true, batchLimit: 1, dailyDownloadLimit: 2 } });
    const first = await runSubtitleWanted(container, {}, "job-first", new AbortController().signal);
    expect(first.downloaded).toBe(1);
    expect((await container.subtitleInventory.listWanted({ limit: 10 })).length).toBe(1);

    const second = await runSubtitleWanted(container, {}, "job-second", new AbortController().signal);
    expect(second.downloaded).toBe(1);
    expect((await container.subtitleInventory.listWanted({ limit: 10 })).length).toBe(0);

    const third = await runSubtitleWanted(container, {}, "job-third", new AbortController().signal);
    expect(third.searched).toBe(0);
    expect(third.downloaded).toBe(0);
  });

  it("accepts a scheduled run with a null payload", async () => {
    await container.settings.update({ subtitles: { autoDownload: true, batchLimit: 1, dailyDownloadLimit: 2 } });
    const result = await runSubtitleWanted(container, null, "job-scheduled", new AbortController().signal);
    expect(result.downloaded).toBe(1);
  });

  it("skips items that have not opted into automatic subtitles", async () => {
    await container.db.raw.run(`UPDATE library_items SET subtitle_auto = 0 WHERE id = 'item1'`);
    await container.settings.update({ subtitles: { autoDownload: true } });
    const result = await runSubtitleWanted(container, {}, "job-opt-out", new AbortController().signal);
    expect(result.searched).toBe(0);
    expect(result.downloaded).toBe(0);
  });
});
