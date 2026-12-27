import { gzipSync } from "node:zlib";
import { createHash } from "node:crypto";
import { mkdirSync, writeFileSync, readFileSync } from "node:fs";
import { readdir, rm, stat } from "node:fs/promises";
import { dirname, join } from "node:path";
import { type ItemKind, type JobDefinition, type Scheduler, type SeriesAirTime, ulid, HttpError, fetchSeriesAirTime, isMkvPath, unpackArchives, extractEpisodeTitle, matchEpisodeByTitle, translateDownloadPath, scoreSubtitleResults, type SubtitleTarget, type SubtitleSearchResult } from "@whydah/core";
import type { Container } from "../container.js";
import { uploadRoot } from "../storage-paths.js";
import { mediaGet as fetchMedia } from "../media-http.js";
import { syncWatchedState } from "../watch-sync.js";
import { dispatchMethod } from "../routes/dispatch.js";
import { performSubtitleDownload, runSubtitleWanted, runSubtitleUpgrades, type SubtitleDownloadPayload } from "./subtitles.js";
import { musicJobDefinitions } from "./music.js";



/**
 * Background job definitions. Every expensive operation (scan, search,
 * analysis, backup) is a job so the web process stays responsive.
 */
export function registerJobs(c: Container): JobDefinition<never>[] {
  const jobs: JobDefinition<never>[] = [
    {
      type: "library.sync",
      category: "user",
      timeoutMs: 24 * 3_600_000,
      dedupeKey: (p: { rootFolderId: string }) => `sync:${p.rootFolderId}`,
      async run(ctx) {
        const payload = ctx.payload as { rootFolderId: string; path: string; kind: "movie" | "series" | "anime"; qualityProfileId: string };
        const settings = await c.settings.load();
        const result = await c.librarySync.syncRoot({
          ...payload,
          maxLookups: 5000,
          monitorNewItems: settings.library.importMonitoring,
          videoExtensions: settings.scanning.videoExtensions,
          followSymlinks: settings.scanning.followSymlinks,
          signal: ctx.signal,
          onProgress: () => undefined,
        });
        await c.db.raw.run(
          `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'scan', ?, ?)`,
          [ulid(), Date.now(), "Library sync finished", `${result.folders} folders · ${result.added} items added · ${result.linked} files linked${result.unresolvedFolders.length ? ` · ${result.unresolvedFolders.length} unresolved` : ""}`],
        );
        return result;
      },
    },
    {
      type: "scan.library",
      category: "user",
      timeoutMs: 3_600_000,
      dedupeKey: (p: { rootFolderId: string }) => `scan:${p.rootFolderId}`,
      async run(ctx) {
        const payload = ctx.payload as { rootFolderId: string; path: string; kind: "movie" | "series" | "anime" };
        const settings = await c.settings.load();
        const result = await c.scanner.scan({
          rootFolderId: payload.rootFolderId,
          path: payload.path,
          kind: payload.kind,
          videoExtensions: settings.scanning.videoExtensions,
          batchSize: settings.scanning.discoveryBatchSize,
          followSymlinks: settings.scanning.followSymlinks,
          signal: ctx.signal,
          onProgress: (p) => void ctx.setProgress(Math.min(99, (p.scanned / Math.max(1, p.scanned + 50)) * 100)),
        });
        // Stage 2: reconcile the catalog with the disk. Folders become items
        // (metadata-first, one lookup each, cached), files are linked to
        // episodes by filename. No media probing happens here.
        const profile = (await c.appConfig.qualityProfiles())[0];
        const synced = await c.librarySync.syncRoot({
          rootFolderId: payload.rootFolderId,
          path: payload.path,
          kind: payload.kind,
          qualityProfileId: profile?.id ?? "",
          maxLookups: 500,
          monitorNewItems: settings.library.importMonitoring,
          videoExtensions: settings.scanning.videoExtensions,
          followSymlinks: settings.scanning.followSymlinks,
          signal: ctx.signal,
          onProgress: (p) => void ctx.setProgress(Math.min(99, (p.folders / Math.max(1, p.folders)) * 90)),
        });
        const matched = synced.linked;
        await c.db.raw.run(
          `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'scan', ?, ?)`,
          [ulid(), Date.now(), "Library scan finished", `${result.scanned} files scanned, ${result.added} added, ${result.changed} changed, ${result.removed} missing · ${synced.added} library items added, ${synced.linked} files linked${synced.unresolvedFolders.length ? `, ${synced.unresolvedFolders.length} folders unresolved` : ""}`],
        );
        return { ...result, matched, sync: synced };
      },
    },
    {
      type: "library.match_unmapped",
      category: "user",
      timeoutMs: 15 * 60_000,
      dedupeKey: () => "match-unmapped",
      async run() {
        const matched = await matchUnmapped(c);
        await c.db.raw.run(
          `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'library', ?, ?)`,
          [ulid(), Date.now(), "Unmatched media review", `${matched} file${matched === 1 ? "" : "s"} matched to library items`],
        );
        return { matched };
      },
    },
    {
      type: "search.item",
      category: "user",
      timeoutMs: 300_000,
      dedupeKey: (p: { itemId: string; season?: number; episode?: number; scope?: string }) =>
        `search:${p.itemId}:${p.scope ?? "auto"}:${p.season ?? "all"}:${p.episode ?? "all"}`,
      async run(ctx) {
        const payload = ctx.payload as {
          itemId: string;
          season?: number;
          episode?: number;
          scope?: "auto" | "series" | "season" | "episode";
        };
        const result = await c.search.searchForItem(payload.itemId, {
          manual: false,
          season: payload.season,
          episode: payload.episode,
          scope: payload.scope,
        });
        const best = result.hits.find((h) => h.evaluation.accepted);
        if (best) {
          const active = await c.acquisition.activeReleaseTitles(payload.itemId);
          if (active.has(best.release.title.trim().toLowerCase())) {
            return { grabbed: null, skipped: "release already downloading" };
          }
          await c.acquisition.grabParsed(payload.itemId, best.release, "search", {
            evaluationReasons: best.evaluation.reasons,
            score: best.evaluation.score,
            season: payload.season,
          });
          return { grabbed: best.release.title, score: best.evaluation.score };
        }
        return { grabbed: null, evaluated: result.hits.length, errors: result.errors };
      },
    },
    {
      type: "search.monitored",
      category: "user",
      timeoutMs: 3_600_000,
      dedupeKey: (p: { kinds?: string[] }) => `search.monitored:${[...(p.kinds ?? [])].sort().join(",") || "all"}`,
      async run(ctx) {
        const payload = ctx.payload as { kinds?: string[]; scheduled?: boolean };
        const kinds = (payload.kinds?.length ? payload.kinds : c.modules.libraryKindIds()).filter((kind) =>
          c.modules.kindEnabled(kind),
        ) as ItemKind[];
        if (kinds.length === 0) return { searched: 0, grabbed: 0, failed: 0, skipped: 0, failures: [] };
        const scheduled = payload.scheduled === true;
        const settings = await c.settings.load();
        const rows = await c.catalog.searchableMonitored(kinds, Date.now(), {
          minimumAvailability: settings.library.minimumAvailability,
        });
        let searched = 0;
        let grabbed = 0;
        let failed = 0;
        let skipped = 0;
        const failures: { itemId: string; title: string; code: string | null; error: string; hint: string | null }[] = [];
        for (let i = 0; i < rows.length; i++) {
          ctx.checkCancelled();
          const row = rows[i]!;
          try {
            const result = await c.search.searchForItem(row.id, { manual: false });
            searched++;
            const best = result.hits.find((h) => h.evaluation.accepted);
            if (best) {
              const active = await c.acquisition.activeReleaseTitles(row.id);
              if (active.has(best.release.title.trim().toLowerCase())) {
                skipped++;
              } else {
                await c.acquisition.grabParsed(row.id, best.release, "search", {
                  evaluationReasons: best.evaluation.reasons,
                  score: best.evaluation.score,
                });
                grabbed++;
              }
            }
          } catch (err) {
            failed++;
            const message = errorMessage(err);
            const code = errorCode(err);
            const hint = searchFailureHint(code, message);
            failures.push({ itemId: row.id, title: row.title, code, error: message, hint });
            ctx.logger.warn({ itemId: row.id, title: row.title, code, message, err }, "monitored search failed");
          }
          await ctx.setProgress(Math.min(99, ((i + 1) / rows.length) * 100));
        }
        if (rows.length > 0 && (!scheduled || grabbed > 0 || failed > 0)) {
          const shown = failures.slice(0, 15);
          const failureLines = shown.map((f) => `• ${f.title} — ${f.error}${f.hint ? `\n  Fix: ${f.hint}` : ""}`);
          if (failures.length > shown.length) failureLines.push(`• …and ${failures.length - shown.length} more`);
          const hints = [...new Set(failures.map((f) => f.hint).filter((h): h is string => !!h))];
          const message = [
            `${searched} searched, ${grabbed} grabbed${skipped ? `, ${skipped} already downloading` : ""}${failed ? `, ${failed} failed` : ""}`,
            failureLines.length ? `Failures:\n${failureLines.join("\n")}` : "",
            hints.length ? `What to try:\n${hints.map((h) => `• ${h}`).join("\n")}` : "",
          ].filter(Boolean).join("\n\n");
          await c.db.raw.run(
            `INSERT INTO activity (id, at, level, category, title, message, job_id) VALUES (?, ?, ?, 'search', ?, ?, ?)`,
            [
              ulid(),
              Date.now(),
              failed > 0 ? "warn" : "info",
              failed > 0 ? "Monitored searches finished with failures" : "Monitored searches finished",
              message,
              ctx.jobId,
            ],
          );
        }
        return { checked: rows.length, searched, grabbed, skipped, failed, failures };
      },
    },
    {
      type: "media.analyze",
      category: "high",
      resources: ["ffprobe"],
      timeoutMs: 120_000,
      dedupeKey: (p: { path: string }) => `analyze:${p.path}`,
      async run(ctx) {
        const { path } = ctx.payload as { path: string };
        const result = await c.analyzer.analyze(path, { signal: ctx.signal, timeoutMs: 60_000 });
        await c.events.emit("media.analysis.completed", { path });
        return { audioLanguages: result.audioLanguages, resolution: result.resolution, hdr: result.hdr };
      },
    },
    {
      type: "media.clean_titles",
      category: "normal",
      resources: ["disk_io"],
      timeoutMs: 6 * 3_600_000,
      dedupeKey: (p: { paths?: string[] }) =>
        p.paths?.length ? `clean:${createHash("sha1").update([...p.paths].sort().join("\n")).digest("hex")}` : null,
      async run(ctx) {
        const payload = ctx.payload as { itemId?: string; paths: string[]; source?: "import" | "manual" };
        const settings = await c.settings.load();
        const trackNames = settings.mkvCleaner.purgeTrackTitles;
        const results = [];
        for (let i = 0; i < payload.paths.length; i++) {
          ctx.checkCancelled();
          results.push(await c.mkvCleaner.purgeFile(payload.paths[i]!, { trackNames }));
          await ctx.setProgress(Math.round(((i + 1) / Math.max(1, payload.paths.length)) * 100));
        }
        const purged = results.filter((r) => r.status === "purged");
        const failed = results.filter((r) => r.status === "failed");
        const unchanged = results.filter((r) => r.status === "unchanged");
        const skipped = results.filter((r) => r.status === "skipped");
        const detached = purged.filter((r) => r.hardlinkBroken).length;
        const manual = payload.source === "manual";
        // Manual runs always report an outcome (even "nothing to clean") so the
        // Activity feed confirms the action instead of leaving an older error as
        // the last word. Import runs stay quiet unless there was work/failure.
        if (purged.length > 0 || failed.length > 0 || manual) {
          const summary = purged.length > 0
            ? `${purged.length} of ${results.length} file${results.length === 1 ? "" : "s"} cleaned${detached ? `; ${detached} detached from seeding copies` : ""}`
            : `${results.length} file${results.length === 1 ? "" : "s"} checked — no embedded title metadata found`;
          const message = [
            summary,
            purged.length > 0 && unchanged.length > 0 ? `${unchanged.length} already clean` : "",
            skipped.length > 0 ? `${skipped.length} skipped (not an MKV file)` : "",
            failed.length
              ? `Failures:\n${failed.slice(0, 8).map((f) => `• ${f.path}: ${f.error ?? "unknown error"}`).join("\n")}`
              : "",
          ].filter(Boolean).join("\n");
          await c.db.raw.run(
            `INSERT INTO activity (id, at, level, category, title, message, item_id, job_id) VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
            [
              ulid(),
              Date.now(),
              failed.length ? "warn" : "info",
              manual ? "library" : "import",
              failed.length ? "MKV title cleanup finished with errors" : purged.length ? "MKV titles cleaned" : "MKV title check finished",
              message,
              payload.itemId ?? null,
              ctx.jobId,
            ],
          );
        }
        return {
          files: results.length,
          purged: purged.length,
          unchanged: unchanged.length,
          skipped: skipped.length,
          failed: failed.length,
          failures: failed.slice(0, 20).map((f) => ({ path: f.path, error: f.error })),
        };
      },
    },
    {
      type: "transcode.item",
      category: "normal",
      resources: ["transcode"],
      maxAttempts: 1,
      timeoutMs: 7 * 24 * 3_600_000,
      dedupeKey: (p: { itemId: string }) => `transcode:item:${p.itemId}`,
      async run(ctx) {
        const payload = ctx.payload as { itemId: string; fileIds?: string[]; scopeLabel?: string };
        const { itemId } = payload;
        const item = await c.catalog.get(itemId);
        const profile = await c.transcode.profileForItem(itemId);
        if (!profile) throw new Error(`Item "${item.title}" has no transcode profile`);
        const settings = await c.settings.load();
        let rows: { id: string; path: string; parsed_release: string | null }[];
        if (payload.fileIds) {
          if (payload.fileIds.length === 0) return { files: 0, transcoded: 0, skipped: 0, failed: 0 };
          rows = await c.db.raw.all<{ id: string; path: string; parsed_release: string | null }>(
            `SELECT id, path, parsed_release FROM media_files
             WHERE item_id = ? AND status != 'missing' AND id IN (${payload.fileIds.map(() => "?").join(",")})
             ORDER BY path`,
            [itemId, ...payload.fileIds],
          );
        } else {
          rows = await c.db.raw.all<{ id: string; path: string; parsed_release: string | null }>(
            `SELECT id, path, parsed_release FROM media_files WHERE item_id = ? AND status != 'missing' ORDER BY path`,
            [itemId],
          );
        }
        const files = rows.filter((row) => settings.scanning.videoExtensions.some((ext) => row.path.toLowerCase().endsWith(ext.toLowerCase())));
        if (files.length === 0) return { files: 0, transcoded: 0, skipped: 0, failed: 0 };
        const result = await c.transcode.transcodeExistingFiles({
          files: files.map((row) => ({ id: row.id, path: row.path, parsedRelease: row.parsed_release })),
          profile,
          signal: ctx.signal,
          jobId: ctx.jobId,
          onProgress: (percent) => void ctx.setProgress(Math.min(99, percent)),
        });
        await ctx.setProgress(100);
        const parts = [
          `${result.transcoded} transcoded`,
          result.skipped ? `${result.skipped} already compliant` : "",
          result.failed ? `${result.failed} kept original` : "",
        ].filter(Boolean).join(" · ");
        const scopeLabel = payload.scopeLabel && payload.scopeLabel !== "all files" ? ` — ${payload.scopeLabel}` : "";
        await c.db.raw.run(
          `INSERT INTO activity (id, at, level, category, title, message, item_id, job_id) VALUES (?, ?, ?, 'library', ?, ?, ?, ?)`,
          [
            ulid(),
            Date.now(),
            result.failed ? "warn" : "info",
            `Transcode existing files for "${item.title}"${scopeLabel}`,
            `${profile.name}: ${parts}${result.warnings.length ? ` · ${result.warnings.slice(0, 3).join("; ")}` : ""}`,
            itemId,
            ctx.jobId,
          ],
        );
        return {
          files: result.files.length,
          transcoded: result.transcoded,
          skipped: result.skipped,
          failed: result.failed,
          warnings: result.warnings.slice(0, 20),
        };
      },
    },
    {
      type: "downloads.refresh",
      category: "high",
      timeoutMs: 120_000,
      dedupeKey: () => "downloads.refresh",
      async run() {
        const result = await c.acquisition.refreshDownloads();
        // Completed downloads are imported by their own job (keeps this fast).
        for (const downloadId of result.completed) {
          const transcode = await c.db.raw.get<{ id: string }>(
            `SELECT tp.id FROM downloads d
             JOIN grabs g ON g.id = d.grab_id
             JOIN release_decisions rd ON rd.id = g.decision_id
             JOIN library_items li ON li.id = rd.item_id
             JOIN transcode_profiles tp ON tp.id = li.transcode_profile_id
             WHERE d.id = ?`,
            [downloadId],
          );
          await c.jobs.enqueue("download.import", {
            payload: { downloadId },
            category: "high",
            resources: transcode ? ["transcode"] : [],
          });
        }
        return result;
      },
    },
    {
      type: "download.import",
      category: "high",
      timeoutMs: 43_200_000,
      dedupeKey: (p: { downloadId: string }) => `import:${p.downloadId}`,
      async run(ctx) {
        const { downloadId } = ctx.payload as { downloadId: string };
        const download = await c.db.raw.get<{ id: string; client_id: string; external_id: string; title: string; info: string | null; grab_id: string | null }>(
          `SELECT id, client_id, external_id, title, info, grab_id FROM downloads WHERE id = ?`,
          [downloadId],
        );
        if (!download) return { skipped: "download row not found" };
        const adapter = c.downloadRegistry.tryGet(download.client_id);
        if (!adapter) return { skipped: "download client not configured" };
        const engineDownload = await adapter.get(download.external_id);
        if (!engineDownload) return { skipped: "download no longer exists in client" };
        const info = download.info ? JSON.parse(download.info) : {};
        const mapping = await c.db.raw.get<{ remote_path: string | null; local_path: string | null }>(
          `SELECT remote_path, local_path FROM download_clients WHERE id = ?`,
          [download.client_id],
        );
        const reportedPath: string | undefined = engineDownload.contentPath ?? info.contentPath ?? engineDownload.savePath;
        const contentPath = reportedPath
          ? translateDownloadPath(reportedPath, { remotePath: mapping?.remote_path, localPath: mapping?.local_path })
          : undefined;
        if (!contentPath) return { skipped: "client did not report a content path" };
        const decision = download.grab_id
          ? await c.db.raw.get<{ item_id: string | null; release: string | null; source: string | null }>(
              `SELECT item_id, release, source FROM release_decisions WHERE id = (SELECT decision_id FROM grabs WHERE id = ?)`,
              [download.grab_id],
            )
          : undefined;
        const itemId = decision?.item_id;
        if (!itemId) return { skipped: "download is not linked to a library item" };
        const settings = await c.settings.load();
        const parsed = decision?.release ? JSON.parse(decision.release) : {};
        const episodes = parsed?.episodes?.length
          ? await c.db.raw.all<{ id: string }>(
              `SELECT e.id FROM episodes e WHERE e.item_id = ? AND e.season_number = ? AND e.episode_number IN (${parsed.episodes.map(() => "?").join(",")})`,
              [itemId, parsed.season ?? 0, ...parsed.episodes],
            )
          : [];
        const unpacked = await unpackArchives(contentPath, c.logger);
        if (unpacked.extracted.length > 0 || unpacked.failed.length > 0 || unpacked.skipped.length > 0) {
          const details = [
            unpacked.extracted.length ? `${unpacked.extracted.length} archive(s) extracted` : "",
            unpacked.failed.length ? `failed: ${unpacked.failed.map((f) => `${f.archive}: ${f.error}`).join("; ")}` : "",
            unpacked.skipped.length ? `skipped: ${unpacked.skipped.map((s) => `${s.archive}: ${s.reason}`).join("; ")}` : "",
          ].filter(Boolean).join(" · ");
          await c.db.raw.run(`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, ?, 'import', ?, ?)`, [
            ulid(),
            Date.now(),
            unpacked.failed.length || unpacked.skipped.length ? "warn" : "info",
            `Archive unpack for "${download.title}"`,
            details,
          ]);
        }
        let importPath = unpacked.extracted.includes(contentPath) ? dirname(contentPath) : contentPath;
        const profile = await c.transcode.profileForItem(itemId);
        let transcodeSummary: { transcoded: number; skipped: number; failed: number; warnings: string[] } | null = null;
        let transcodeCleanup: (() => Promise<void>) | null = null;
        if (profile) {
          try {
            const prepared = await c.transcode.prepareForImport({
              rootPath: importPath,
              profile,
              videoExtensions: settings.scanning.videoExtensions,
              signal: ctx.signal,
              jobId: ctx.jobId,
              logger: ctx.logger,
              onProgress: (percent: number) => void ctx.setProgress(Math.min(89, percent * 0.9)),
            });
            transcodeSummary = prepared.summary;
            transcodeCleanup = prepared.cleanup;
            if (prepared.outputPath) importPath = prepared.outputPath;
            if (prepared.summary.transcoded > 0) await ctx.setProgress(90);
          } catch (err) {
            if (ctx.signal.aborted) throw err;
            transcodeSummary = { transcoded: 0, skipped: 0, failed: 1, warnings: [`Transcode failed: ${(err as Error).message}`] };
            ctx.logger.warn({ err, profile: profile.name }, "transcode failed; importing originals");
          }
        }
        let result;
        try {
          result = await c.importer.importDirectory({
            contentPath: importPath,
            itemId,
            episodeIds: episodes.map((e) => e.id),
            mode: "hardlink",
            videoExtensions: settings.scanning.videoExtensions,
            // Manual grabs are an explicit override of the anime audio policy.
            enforceAnimeAudio: decision?.source !== "manual",
          });
        } finally {
          await transcodeCleanup?.();
        }
        await ctx.setProgress(100);
        await c.db.raw.run(`UPDATE downloads SET status = ? WHERE id = ?`, [result.imported.length ? "imported" : "failed", downloadId]);
        if (transcodeSummary && (transcodeSummary.transcoded > 0 || transcodeSummary.failed > 0 || transcodeSummary.skipped > 0)) {
          const level = transcodeSummary.failed > 0 ? "warn" : "info";
          const parts = [
            transcodeSummary.transcoded ? `${transcodeSummary.transcoded} transcoded` : "",
            transcodeSummary.skipped ? `${transcodeSummary.skipped} already compliant` : "",
            transcodeSummary.failed ? `${transcodeSummary.failed} kept original` : "",
          ].filter(Boolean);
          await c.db.raw.run(`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, ?, 'import', ?, ?)`, [
            ulid(), Date.now(), level,
            `Transcode for "${download.title}"`,
            `${profile!.name}: ${parts.join(" · ")}${transcodeSummary.warnings.length ? ` · ${transcodeSummary.warnings.slice(0, 3).join("; ")}` : ""}`,
          ]);
        }
        if (result.imported.length === 0) {
          await c.db.raw.run(`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'error', 'import', ?, ?)`, [
            ulid(), Date.now(), `Import failed for "${download.title}"`, result.skipped.join("; ") || "no video files found",
          ]);
        } else if (settings.mkvCleaner.purgeTitlesOnImport) {
          const cleanPaths = [...new Set(result.imported.map((i) => i.path))].filter(isMkvPath);
          if (cleanPaths.length > 0) {
            await c.jobs.enqueue("media.clean_titles", {
              payload: { itemId, paths: cleanPaths, source: "import" },
              category: "low",
            });
          }
        }
        return {
          ...result,
          ...(transcodeSummary
            ? {
                transcoded: transcodeSummary.transcoded,
                transcodeSkipped: transcodeSummary.skipped,
                transcodeFailed: transcodeSummary.failed,
              }
            : {}),
        };
      },
    },
    {
      type: "import.manual",
      category: "normal",
      timeoutMs: 6 * 3_600_000,
      dedupeKey: (p: { itemId: string; path: string }) => `import.manual:${p.itemId}:${p.path}`,
      async run(ctx) {
        const payload = ctx.payload as {
          itemId: string;
          path: string;
          mode: "hardlink" | "copy" | "move";
          season?: number;
          episode?: number;
        };
        const settings = await c.settings.load();
        let episodeIds: string[] | undefined;
        if (payload.season !== undefined && payload.episode !== undefined) {
          const episode = await c.db.raw.get<{ id: string }>(
            `SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
            [payload.itemId, payload.season, payload.episode],
          );
          if (!episode) throw new Error(`No episode S${payload.season}E${payload.episode} for this item`);
          episodeIds = [episode.id];
        }
        const info = await stat(payload.path);
        let result: { imported: { path: string; action: string }[]; skipped: string[] };
        if (info.isFile()) {
          const one = await c.importer.importFile({
            sourcePath: payload.path,
            itemId: payload.itemId,
            episodeIds,
            mode: payload.mode,
            removeSource: payload.mode === "move",
            forceEpisodeIds: !!episodeIds,
            seasonOverride: payload.season,
          });
          result = { imported: [one], skipped: [] };
        } else {
          // A forced episode only makes sense for a single file; folders map
          // each file from its own SxxEyy name.
          result = await c.importer.importDirectory({
            contentPath: payload.path,
            itemId: payload.itemId,
            mode: payload.mode,
            removeSource: payload.mode === "move",
            videoExtensions: settings.scanning.videoExtensions,
            seasonOverride: payload.season,
          });
        }
        if (result.imported.length === 0 && result.skipped.length === 0) {
          await c.db.raw.run(
            `INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, 'warn', 'import', ?, ?, ?)`,
            [ulid(), Date.now(), "Manual import found no video files", payload.path, payload.itemId],
          );
        }
        if (result.imported.length > 0 || result.skipped.length > 0) {
          await c.db.raw.run(
            `INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, ?, 'import', ?, ?, ?)`,
            [
              ulid(),
              Date.now(),
              result.skipped.length ? "warn" : "info",
              "Manual import finished",
              `${result.imported.length} file${result.imported.length === 1 ? "" : "s"} imported${result.skipped.length ? `, ${result.skipped.length} skipped` : ""}${result.skipped.length ? `\n${result.skipped.slice(0, 8).join("\n")}` : ""}`,
              payload.itemId,
            ],
          );
        }
        if (settings.mkvCleaner.purgeTitlesOnImport && result.imported.length > 0) {
          const cleanPaths = [...new Set(result.imported.map((i) => i.path))].filter(isMkvPath);
          if (cleanPaths.length > 0) {
            await c.jobs.enqueue("media.clean_titles", {
              payload: { itemId: payload.itemId, paths: cleanPaths, source: "import" },
              category: "low",
            });
          }
        }
        return result;
      },
    },
    {
      type: "seeding.check",
      category: "normal",
      timeoutMs: 120_000,
      dedupeKey: () => "seeding.check",
      async run(ctx) {
        const policies = await c.appConfig.seedingPolicies();
        // `imported` is the terminal state after a successful import; those
        // torrents are still seeding in qBittorrent and must keep being
        // evaluated (the public auto-pause policy previously never saw them).
        // Also scan the live client lists, not only tracked rows: a torrent
        // that exists in the engine without a downloads row (interrupted grab,
        // manual add) is still shown as public/private in the UI and must
        // follow the seeding policies.
        const rows = await c.db.raw.all<{ id: string; client_id: string; external_id: string }>(
          `SELECT id, client_id, external_id FROM downloads WHERE kind = 'torrent' AND status IN ('seeding','completed','imported')`,
        );
        const tracked = new Map(rows.map((row) => [`${row.client_id}:${row.external_id.toLowerCase()}`, row]));
        const { selectPolicy, evaluatePolicy, classifyTrackerPrivacy } = await import("@whydah/core");
        let checked = 0;
        let acted = 0;
        for (const adapter of c.downloadRegistry.list().filter((a) => a.kind === "torrent")) {
          ctx.checkCancelled();
          let torrents;
          try {
            torrents = await adapter.list();
          } catch (err) {
            ctx.logger.warn({ err, clientId: adapter.id }, "seeding check could not list torrents");
            continue;
          }
          for (const dl of torrents) {
            ctx.checkCancelled();
            if (dl.state !== "seeding") continue;
            checked++;
            let trackerHosts = [
              ...(dl.trackers ?? []).map((t) => safeHost(t.url)),
              dl.trackerUrl ? safeHost(dl.trackerUrl) : null,
            ].filter((h): h is string => !!h);
            let privacy = dl.trackerPrivacy ?? (dl.isPrivate ? "private" : "public");
            // `/torrents/info` has no current tracker right after a restart or
            // while re-announcing. Resolve the full list instead of letting a
            // public torrent fall into the private policy by default.
            if (privacy === "unknown" && adapter.trackers) {
              const urls = (await adapter.trackers(dl.id).catch(() => []))
                .map((t) => t.url)
                .filter((url) => !url.startsWith("**"));
              const classes = urls.map((url) => classifyTrackerPrivacy(url));
              if (classes.includes("private")) privacy = "private";
              else privacy = "public"; // Default to public when no clear private indicator
              trackerHosts = urls.map((url) => safeHost(url)).filter((h): h is string => !!h);
            }
            const state = {
              infoHash: dl.id,
              ratio: dl.ratio ?? 0,
              seedingTimeHours: (dl.seedingTimeSeconds ?? 0) / 3600,
              uploadedBytes: dl.uploaded ?? 0,
              isPrivate: privacy !== "public",
              category: dl.category,
              trackerHosts,
            };
            const policy = selectPolicy(policies, state);
            const evaluation = evaluatePolicy(policy, state);
            const row = tracked.get(`${adapter.id}:${dl.id.toLowerCase()}`);
            if (row) {
              await c.db.raw.run(`UPDATE downloads SET seeding_policy_id = ?, policy_state = ? WHERE id = ?`, [
                policy?.id ?? null, JSON.stringify({ satisfied: evaluation.satisfied, reason: evaluation.reason, evaluatedAt: Date.now() }), row.id,
              ]);
            }
            if (evaluation.satisfied && policy && policy.action !== "keep") {
              if (policy.action === "remove") await adapter.remove(dl.id, false);
              else await adapter.pause([dl.id]);
              acted++;
              await c.events.emit("seeding.limit.reached", { downloadId: row?.id ?? dl.id, policyId: policy.id });
              await c.db.raw.run(`INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'seeding', ?, ?)`, [
                ulid(), Date.now(), `Seeding policy applied to "${dl.title}"`, evaluation.reason,
              ]);
            }
          }
        }
        return { checked, acted };
      },
    },
    {
      type: "metadata.movie_release_dates",
      category: "normal",
      timeoutMs: 3_600_000,
      dedupeKey: () => "metadata.movie_release_dates",
      async run(ctx) {
        const rows = await c.db.raw.all<{ id: string; tmdb_id: number }>(
          `SELECT id, tmdb_id FROM library_items
           WHERE kind = 'movie' AND tmdb_id IS NOT NULL
             AND theatrical_release_date IS NULL AND digital_release_date IS NULL AND physical_release_date IS NULL
           LIMIT 3000`,
        );
        let updated = 0;
        for (let i = 0; i < rows.length; i++) {
          ctx.checkCancelled();
          const row = rows[i]!;
          const dates = await c.metadata.getMovieReleaseDates({ tmdb: Number(row.tmdb_id) }, "refresh");
          if (!dates) continue;
          const ms = (value?: string) => {
            if (!value) return null;
            const parsed = new Date(value).getTime();
            return Number.isFinite(parsed) ? parsed : null;
          };
          await c.db.raw.run(
            `UPDATE library_items SET theatrical_release_date = ?, digital_release_date = ?, physical_release_date = ?, updated_at = ? WHERE id = ?`,
            [ms(dates.theatrical), ms(dates.digital), ms(dates.physical), Date.now(), row.id],
          );
          updated++;
          if (i % 25 === 0) await ctx.setProgress(Math.min(99, (i / Math.max(1, rows.length)) * 100));
        }
        if (rows.length > 0) {
          await c.db.raw.run(
            `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'metadata', ?, ?)`,
            [ulid(), Date.now(), "Movie release dates refreshed", `${updated} of ${rows.length} movies updated`],
          );
        }
        return { checked: rows.length, updated };
      },
    },
    {
      type: "metadata.series_air_times",
      category: "normal",
      timeoutMs: 3_600_000,
      dedupeKey: () => "metadata.series_air_times",
      async run(ctx) {
        const rows = await c.db.raw.all<{ id: string; title: string; tvdb_id: number | null; imdb_id: string | null }>(
          `SELECT id, title, tvdb_id, imdb_id FROM library_items
           WHERE kind != 'movie' AND airs_checked_at IS NULL
             AND (tvdb_id IS NOT NULL OR imdb_id IS NOT NULL)
           LIMIT 3000`,
        );
        let found = 0;
        let checked = 0;
        let failed = 0;
        for (let i = 0; i < rows.length; i++) {
          ctx.checkCancelled();
          const row = rows[i]!;
          let airTime: SeriesAirTime | null = null;
          try {
            airTime = await fetchSeriesAirTime({
              tvdb: row.tvdb_id ? Number(row.tvdb_id) : null,
              imdb: row.imdb_id,
            });
          } catch (err) {
            // Network/TVMaze failures stay unchecked so the hourly run retries.
            failed++;
            ctx.logger.warn({ err, itemId: row.id, title: row.title }, "series air-time lookup failed");
            continue;
          }
          await c.db.raw.run(
            `UPDATE library_items SET airs_time = ?, airs_timezone = ?, airs_checked_at = ?, updated_at = ? WHERE id = ?`,
            [airTime?.time ?? null, airTime?.timezone ?? null, Date.now(), Date.now(), row.id],
          );
          checked++;
          if (airTime) found++;
          if (i % 25 === 0) await ctx.setProgress(Math.min(99, (i / Math.max(1, rows.length)) * 100));
          // TVMaze asks for at most ~20 requests per 10 seconds.
          if (i < rows.length - 1) await new Promise((resolve) => setTimeout(resolve, 550));
        }
        if (checked > 0) {
          await c.db.raw.run(
            `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, 'info', 'metadata', ?, ?)`,
            [ulid(), Date.now(), "Series air times refreshed", `${found} of ${checked} series have a broadcast time`],
          );
        }
        return { checked, found, failed };
      },
    },
    {
      type: "system.backup",
      category: "user",
      timeoutMs: 600_000,
      dedupeKey: () => "system.backup",
      async run() {
        const dir = join(c.config.dataDir, "backups");
        mkdirSync(dir, { recursive: true });
        const stamp = new Date().toISOString().replace(/[:.]/g, "-");
        if (c.db.driver === "sqlite") {
          // VACUUM INTO creates a consistent copy while the DB is in use.
          const file = join(dir, `whydah-${stamp}.db`);
          await c.db.raw.execScript(`VACUUM INTO '${file.replace(/'/g, "''")}'`);
          await c.db.raw.run(`INSERT INTO backups (id, at, path, kind, status) VALUES (?, ?, ?, 'db', 'ok')`, [ulid(), Date.now(), file]);
          return { path: file };
        }
        // Postgres: logical dump of the core tables as NDJSON, gzipped.
        const file = join(dir, `whydah-${stamp}.jsonl.gz`);
        const tables = await c.db.raw.all<{ name: string }>(`SELECT tablename AS name FROM pg_tables WHERE schemaname = 'public'`);
        const lines: string[] = [];
        for (const t of tables) {
          const rows = await c.db.raw.all(`SELECT * FROM ${t.name}`);
          for (const row of rows) lines.push(JSON.stringify({ table: t.name, row }));
        }
        writeFileSync(file, gzipSync(lines.join("\n")));
        await c.db.raw.run(`INSERT INTO backups (id, at, path, kind, status) VALUES (?, ?, ?, 'db', 'ok')`, [ulid(), Date.now(), file]);
        return { path: file, tables: tables.length };
      },
    },
    {
      type: "scan.reconcile",
      category: "maintenance",
      timeoutMs: 3_600_000,
      dedupeKey: () => "scan.reconcile",
      async run(ctx) {
        const roots = await c.appConfig.rootFolders();
        const settings = await c.settings.load();
        let total = 0;
        for (const root of roots) {
          ctx.checkCancelled();
          const result = await c.scanner.scan({
            rootFolderId: root.id,
            path: root.path,
            kind: root.category === "movies" ? "movie" : root.category === "anime" ? "anime" : "series",
            videoExtensions: settings.scanning.videoExtensions,
            batchSize: settings.scanning.discoveryBatchSize,
            followSymlinks: settings.scanning.followSymlinks,
            signal: ctx.signal,
          });
          total += result.scanned;
        }
        return { roots: roots.length, files: total };
      },
    },
    {
      type: "announcements.poll",
      category: "high",
      timeoutMs: 300_000,
      dedupeKey: () => "announcements.poll",
      async run() {
        return c.announcements.poll();
      },
    },
    {
      type: "storage.check",
      category: "maintenance",
      timeoutMs: 60_000,
      dedupeKey: () => "storage.check",
      async run() {
        const roots = await c.storage.checkAvailability();
        return { checked: roots.length, unavailable: roots.filter((root) => !root.ok).length };
      },
    },
    {
      type: "maintenance.cleanup",
      category: "maintenance",
      timeoutMs: 300_000,
      dedupeKey: () => "maintenance.cleanup",
      async run() {
        const s = await c.settings.load();
        const now = Date.now();
        const cutoff = (days: number) => now - days * 86_400_000;
        await c.db.raw.run(`DELETE FROM activity WHERE at < ?`, [cutoff(s.retention.activityDays)]);
        await c.db.raw.run(`DELETE FROM release_decisions WHERE created_at < ?`, [cutoff(s.retention.releaseDecisionsDays)]);
        await c.db.raw.run(`DELETE FROM announcements WHERE at < ?`, [cutoff(s.retention.announcementsDays)]);
        await c.db.raw.run(`DELETE FROM jobs WHERE status IN ('completed','cancelled') AND finished_at < ?`, [cutoff(s.jobs.historyRetentionDays)]);
        await c.db.raw.run(`DELETE FROM metadata_cache WHERE expires_at < ?`, [now - 7 * 86_400_000]);
        await c.db.raw.run(`DELETE FROM file_history WHERE at < ?`, [cutoff(s.retention.fileHistoryDays)]);
        await c.db.raw.run(`DELETE FROM events_outbox WHERE processed_at IS NOT NULL AND processed_at < ?`, [cutoff(7)]);
        await c.db.raw.run(`DELETE FROM sessions WHERE expires_at < ?`, [now]);
        // Abandoned browser uploads that never became imports.
        const staleUploads = await readdir(uploadRoot(), { withFileTypes: true }).catch(() => []);
        for (const entry of staleUploads) {
          if (!entry.isDirectory()) continue;
          const dir = join(uploadRoot(), entry.name);
          const info = await stat(dir).catch(() => null);
          if (info && now - info.mtimeMs > 7 * 86_400_000) await rm(dir, { recursive: true, force: true }).catch(() => undefined);
        }
        return { ok: true };
      },
    },
    {
      type: "metadata.backfill_details",
      category: "normal",
      timeoutMs: 6 * 3_600_000,
      async run(ctx) {
        const rows = await c.db.raw.all<{ id: string; kind: string; tmdb_id: number | null; tvdb_id: number | null; imdb_id: string | null }>(
          `SELECT id, kind, tmdb_id, tvdb_id, imdb_id FROM library_items WHERE genres IS NULL LIMIT 2000`,
        );
        let updated = 0;
        for (let i = 0; i < rows.length; i++) {
          ctx.checkCancelled();
          const row = rows[i]!;
          const ids = { tmdb: row.tmdb_id ?? undefined, tvdb: row.tvdb_id ?? undefined, imdb: row.imdb_id ?? undefined };
          const meta = row.kind === "movie" ? await c.metadata.getMovie(ids, "refresh") : await c.metadata.getSeries(ids, "refresh");
          if (meta) {
            await c.db.raw.run(`UPDATE library_items SET genres = ?, studios = ?, rating = ?, votes = ? WHERE id = ?`, [
              JSON.stringify(meta.genres ?? []),
              JSON.stringify([...(meta.studios ?? []), ...(meta.networks ?? [])]),
              meta.rating ?? null,
              meta.votes ?? null,
              row.id,
            ]);
            updated++;
          }
          if (i % 10 === 0) await ctx.setProgress(Math.round(((i + 1) / Math.max(1, rows.length)) * 100));
        }
        return { updated, total: rows.length };
      },
    },
    {
      type: "watch.sync",
      category: "normal",
      timeoutMs: 30 * 60_000,
      async run(ctx) {
        if (!c.modules.isEnabled("playback")) return { skipped: "Playback tracking is disabled" };
        const payload = (ctx.payload ?? {}) as { id?: string };
        const rows = await c.db.raw.all<{ id: string; provider: string; url: string; resolve_ip: string | null; token_enc: string | null; user_map_json: string | null }>(
          `SELECT id, provider, url, resolve_ip, token_enc, user_map_json FROM media_server_connections WHERE enabled = 1 ${payload.id ? "AND id = ?" : ""}`,
          payload.id ? [payload.id] : [],
        );
        let recorded = 0;
        for (const connection of rows) {
          const token = c.secrets.decrypt(connection.token_enc) ?? "";
          const base = connection.url.replace(/\/$/, "");
          let userMap: Record<string, string> = {};
          try {
            userMap = connection.user_map_json ? (JSON.parse(connection.user_map_json) as Record<string, string>) : {};
          } catch {
            userMap = {};
          }
          try {
            if (connection.provider === "jellyfin" || connection.provider === "emby") {
              const usersRes = await fetchMedia(`${base}/Users?api_key=${encodeURIComponent(token)}`, connection.resolve_ip, { "x-emby-token": token });
              if (!usersRes.ok) continue;
              const users = (await usersRes.json()) as { Id: string; Name: string }[];
              for (const user of users) {
                const itemsRes = await fetchMedia(
                  `${base}/Users/${encodeURIComponent(user.Id)}/Items?Recursive=true&Filters=IsPlayed&IncludeItemTypes=Movie,Episode&Fields=ProviderIds,UserData&SortBy=DatePlayed&SortOrder=Descending&Limit=2000&api_key=${encodeURIComponent(token)}`,
                  connection.resolve_ip,
                  { "x-emby-token": token },
                );
                if (!itemsRes.ok) continue;
                const data = (await itemsRes.json()) as { Items?: { Id: string; Type: string; SeriesId?: string; IndexNumber?: number; ParentIndexNumber?: number; RunTimeTicks?: number; ProviderIds?: Record<string, string>; UserData?: { LastPlayedDate?: string } }[] };
                const seriesRes = await fetchMedia(
                  `${base}/Users/${encodeURIComponent(user.Id)}/Items?Recursive=true&IncludeItemTypes=Series&Fields=ProviderIds&Limit=5000&api_key=${encodeURIComponent(token)}`,
                  connection.resolve_ip,
                  { "x-emby-token": token },
                );
                const seriesMap = new Map<string, Record<string, string>>();
                if (seriesRes.ok) {
                  const seriesData = (await seriesRes.json()) as { Items?: { Id: string; ProviderIds?: Record<string, string> }[] };
                  for (const series of seriesData.Items ?? []) seriesMap.set(series.Id, series.ProviderIds ?? {});
                }
                // Emby list responses omit UserData.LastPlayedDate, but the per-item detail does
                // expose it. Look up the real play date for plays Whydah has not seen before, and
                // keep the DatePlayed sort order for anything still missing.
                const observedAt = Date.now();
                const known = new Set(
                  (
                    await c.db.raw.all<{ provider_item_id: string }>(
                      `SELECT provider_item_id FROM watch_history WHERE connection_id = ? AND provider_item_id LIKE ?`,
                      [connection.id, `${user.Id}:%`],
                    )
                  ).map((row) => row.provider_item_id),
                );
                const played = data.Items ?? [];
                const playedDates = new Map<string, number>();
                const unknown = played.filter((item) => !known.has(`${user.Id}:${item.Id}`) && !item.UserData?.LastPlayedDate);
                for (let start = 0; start < unknown.length; start += 6) {
                  await Promise.all(
                    unknown.slice(start, start + 6).map(async (item) => {
                      try {
                        const detailRes = await fetchMedia(
                          `${base}/Users/${encodeURIComponent(user.Id)}/Items/${encodeURIComponent(item.Id)}?api_key=${encodeURIComponent(token)}`,
                          connection.resolve_ip,
                          { "x-emby-token": token },
                        );
                        if (!detailRes.ok) return;
                        const detail = (await detailRes.json()) as { UserData?: { LastPlayedDate?: string } };
                        const raw = detail.UserData?.LastPlayedDate?.replace(/(\.\d{3})\d+/, "$1");
                        const parsed = raw ? Date.parse(raw) : NaN;
                        if (Number.isFinite(parsed)) playedDates.set(item.Id, parsed);
                      } catch {
                        /* fall back to the observed order */
                      }
                    }),
                  );
                }
                for (const [index, item] of played.entries()) {
                  const providerIds = item.Type === "Episode" && item.SeriesId ? seriesMap.get(item.SeriesId) ?? {} : item.ProviderIds ?? {};
                  const tmdb = Number(providerIds.Tmdb ?? providerIds.TmdbId ?? 0) || null;
                  const tvdb = Number(providerIds.Tvdb ?? providerIds.TvdbId ?? 0) || null;
                  if (!tmdb && !tvdb) continue;
                  const library = await c.db.raw.get<{ id: string }>(
                    `SELECT id FROM library_items WHERE (tmdb_id = ? AND ? IS NOT NULL) OR (tvdb_id = ? AND ? IS NOT NULL) LIMIT 1`,
                    [tmdb, tmdb, tvdb, tvdb],
                  );
                  if (!library) continue;
                  let episodeId: string | null = null;
                  if (item.Type === "Episode" && item.IndexNumber && item.ParentIndexNumber !== undefined) {
                    const episode = await c.db.raw.get<{ id: string }>(`SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`, [library.id, item.ParentIndexNumber, item.IndexNumber]);
                    episodeId = episode?.id ?? null;
                  }
                  const watchedAt = item.UserData?.LastPlayedDate ? Date.parse(item.UserData.LastPlayedDate) : playedDates.get(item.Id) ?? observedAt - index;
                  const mappedUserId = userMap[user.Name] ?? userMap[user.Id] ?? null;
                  const durationMs = item.RunTimeTicks ? Math.round(item.RunTimeTicks / 10_000) : null;
                  await c.db.raw.run(
                    `INSERT INTO watch_history (id, connection_id, provider_user, user_id, item_id, episode_id, provider_item_id, watched_at, completed, duration_ms, state, last_seen_at)
                     VALUES (?, ?, ?, ?, ?, ?, ?, ?, 1, ?, 'completed', ?)
                     ON CONFLICT(connection_id, provider_item_id) DO UPDATE SET watched_at = watch_history.watched_at, item_id = excluded.item_id, episode_id = excluded.episode_id,
                       user_id = COALESCE(excluded.user_id, watch_history.user_id), duration_ms = COALESCE(excluded.duration_ms, watch_history.duration_ms),
                       state = 'completed', last_seen_at = excluded.last_seen_at`,
                    [ulid(), connection.id, user.Name, mappedUserId, library.id, episodeId, `${user.Id}:${item.Id}`, watchedAt, durationMs, watchedAt],
                  );
                  recorded++;
                }
              }
            } else if (connection.provider === "plex") {
              const sectionsRes = await fetchMedia(`${base}/library/sections?X-Plex-Token=${encodeURIComponent(token)}`, connection.resolve_ip, { accept: "application/json" });
              if (!sectionsRes.ok) continue;
              const sections = (await sectionsRes.json()) as { MediaContainer?: { Directory?: { key: string; type: string }[] } };
              for (const section of sections.MediaContainer?.Directory ?? []) {
                const isShow = section.type === "show";
                if (!["movie", "show"].includes(section.type)) continue;
                // Show sections list series, not episodes, so ask for the watched episode leaf items.
                const query = isShow ? `type=4&unwatched=0` : `unwatched=0`;
                const itemsRes = await fetchMedia(`${base}/library/sections/${section.key}/all?${query}&X-Plex-Token=${encodeURIComponent(token)}`, connection.resolve_ip, { accept: "application/json" });
                if (!itemsRes.ok) continue;
                const data = (await itemsRes.json()) as {
                  MediaContainer?: {
                    Metadata?: {
                      ratingKey: string;
                      guid?: string;
                      grandparentGuid?: string;
                      Guid?: { id: string }[];
                      grandparentTitle?: string;
                      parentIndex?: number;
                      index?: number;
                      duration?: number;
                      lastViewedAt?: number;
                      viewedAt?: number;
                    }[];
                  };
                };
                for (const item of data.MediaContainer?.Metadata ?? []) {
                  const guidSource = isShow ? item.grandparentGuid : item.guid;
                  const guid = guidSource ?? item.Guid?.map((g) => g.id).find((id) => id.includes("themoviedb") || id.includes("tmdb"));
                  const tmdb = Number(guid?.match(/(\d+)/)?.[1] ?? 0) || null;
                  if (!tmdb) continue;
                  const library = await c.db.raw.get<{ id: string }>(`SELECT id FROM library_items WHERE tmdb_id = ? LIMIT 1`, [tmdb]);
                  if (!library) continue;
                  let episodeId: string | null = null;
                  if (isShow && item.parentIndex !== undefined && item.index !== undefined) {
                    const episode = await c.db.raw.get<{ id: string }>(`SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`, [library.id, item.parentIndex, item.index]);
                    episodeId = episode?.id ?? null;
                  }
                  const watchedAt = (item.lastViewedAt ?? item.viewedAt ?? Math.floor(Date.now() / 1000)) * 1000;
                  await c.db.raw.run(
                    `INSERT INTO watch_history (id, connection_id, provider_user, item_id, episode_id, provider_item_id, watched_at, completed, duration_ms, state, last_seen_at)
                     VALUES (?, ?, NULL, ?, ?, ?, ?, 1, ?, 'completed', ?)
                     ON CONFLICT(connection_id, provider_item_id) DO UPDATE SET watched_at = watch_history.watched_at, item_id = excluded.item_id, episode_id = excluded.episode_id,
                       duration_ms = COALESCE(excluded.duration_ms, watch_history.duration_ms), state = 'completed', last_seen_at = excluded.last_seen_at`,
                    [ulid(), connection.id, library.id, episodeId, `${section.key}:${item.ratingKey}`, watchedAt, item.duration ?? null, watchedAt],
                  );
                  recorded++;
                }
              }
            }
            await c.db.raw.run(`UPDATE media_server_connections SET last_sync_at = ? WHERE id = ?`, [Date.now(), connection.id]);
          } catch (err) {
            c.logger.warn({ err, connection: connection.id }, "watch history sync failed");
          }
        }
        if (c.modules.isEnabled("requests")) await c.requests.refreshAvailability();
        const sharing = await c.db.raw.get<{ n: number }>(
          `SELECT COUNT(*) AS n FROM media_server_connections WHERE enabled = 1 AND share_watched = 1`,
        );
        if (Number(sharing?.n ?? 0) > 0) {
          await c.jobs.enqueue("watch.state_sync", { category: "normal" });
        }
        return { recorded };
      },
    },
    {
      type: "watch.state_sync",
      category: "normal",
      timeoutMs: 10 * 60_000,
      dedupeKey: () => "watch-state-sync",
      async run() {
        if (!c.modules.isEnabled("playback")) return { skipped: "Playback tracking is disabled" };
        return syncWatchedState(c);
      },
    },
    {
      type: "watch.sessions",
      category: "normal",
      timeoutMs: 5 * 60_000,
      dedupeKey: () => "watch-sessions",
      async run() {
        if (!c.modules.isEnabled("playback")) return { skipped: "Playback tracking is disabled" };
        const recorded = await syncPlaybackSessions(c);
        return { recorded };
      },
    },
    {
      type: "maintenance.cleanup_watched_items",
      category: "normal",
      timeoutMs: 30 * 60_000,
      async run() {
        if (!c.modules.isEnabled("playback")) return { skipped: "Playback tracking is disabled" };
        const rows = await c.db.raw.all<{ id: string; cleanup_days: number }>(
          `SELECT id, cleanup_days FROM library_items WHERE cleanup_days IS NOT NULL`,
        );
        let removed = 0;
        for (const row of rows) {
          const watched = await c.db.raw.get<{ watched_at: number }>(
            `SELECT MAX(watched_at) AS watched_at FROM watch_history WHERE item_id = ? AND completed = 1`,
            [row.id],
          );
          if (!watched?.watched_at) continue;
          if (Date.now() < Number(watched.watched_at) + Number(row.cleanup_days) * 86_400_000) continue;
          await dispatchMethod(c.catalog, "remove", row.id, { deleteFiles: true })?.catch((err: Error) => c.logger.warn({ err, itemId: row.id }, "watched item cleanup failed"));
          removed++;
        }
        return { removed };
      },
    },
    {
      type: "maintenance.expire_items",
      category: "normal",
      timeoutMs: 30 * 60_000,
      async run() {
        const rows = await c.db.raw.all<{ id: string; title: string }>(
          `SELECT id, title FROM library_items WHERE expires_at IS NOT NULL AND expires_at <= ?`,
          [Date.now()],
        );
        let removed = 0;
        for (const row of rows) {
          await dispatchMethod(c.catalog, "remove", row.id, { deleteFiles: true })?.catch((err: Error) => c.logger.warn({ err, itemId: row.id }, "expired item removal failed"));
          removed++;
        }
        return { removed };
      },
    },
    {
      type: "requests.cleanup_watched",
      category: "normal",
      timeoutMs: 30 * 60_000,
      async run() {
        if (!c.modules.isEnabled("requests")) return { skipped: "Requests module is disabled" };
        if (!c.modules.isEnabled("playback")) return { skipped: "Playback tracking is disabled" };
        const rows = await c.db.raw.all<{ id: string; item_id: string; cleanup_days: number }>(
          `SELECT r.id, r.item_id, r.cleanup_days FROM media_requests r
           WHERE r.status = 'available' AND r.cleanup_days IS NOT NULL AND r.item_id IS NOT NULL`,
        );
        let removed = 0;
        for (const row of rows) {
          const watched = await c.db.raw.get<{ watched_at: number }>(
            `SELECT MAX(watched_at) AS watched_at FROM watch_history WHERE item_id = ? AND completed = 1`,
            [row.item_id],
          );
          if (!watched?.watched_at) continue;
          if (Date.now() < Number(watched.watched_at) + Number(row.cleanup_days) * 86_400_000) continue;
          await dispatchMethod(c.catalog, "remove", row.item_id, { deleteFiles: true })?.catch((err: Error) => c.logger.warn({ err, itemId: row.item_id }, "watched request cleanup failed"));
          await c.db.raw.run(`UPDATE media_requests SET status = 'rejected', note = 'Deleted after watching' WHERE id = ?`, [row.id]);
          removed++;
        }
        return { removed };
      },
    },
    {
      type: "metadata.external_ratings",
      category: "normal",
      timeoutMs: 3 * 3_600_000,
      async run(ctx) {
        const key = process.env.WHYDAH_OMDB_KEY?.trim();
        if (!key) return { updated: 0, skipped: "WHYDAH_OMDB_KEY is not configured" };
        const rows = await c.db.raw.all<{ id: string; imdb_id: string }>(
          `SELECT id, imdb_id FROM library_items WHERE imdb_id IS NOT NULL AND (imdb_rating IS NULL OR rt_rating IS NULL) LIMIT 1000`,
        );
        let updated = 0;
        let failed = 0;
        for (let i = 0; i < rows.length; i++) {
          ctx.checkCancelled();
          const row = rows[i]!;
          try {
            const url = `https://www.omdbapi.com/?apikey=${encodeURIComponent(key)}&i=${encodeURIComponent(row.imdb_id)}&tomatoes=true`;
            const res = await fetch(url, { signal: AbortSignal.timeout(15_000) });
            const data = (await res.json()) as { Response?: string; imdbRating?: string; Ratings?: { Source: string; Value: string }[] };
            if (data.Response !== "False") {
              const imdb = Number.parseFloat(data.imdbRating ?? "");
              const rt = (data.Ratings ?? []).find((rating) => rating.Source === "Rotten Tomatoes")?.Value;
              await c.db.raw.run(`UPDATE library_items SET imdb_rating = ?, rt_rating = ? WHERE id = ?`, [
                Number.isFinite(imdb) ? imdb : null,
                rt ? Number.parseInt(rt, 10) : null,
                row.id,
              ]);
              updated++;
            } else {
              failed++;
            }
          } catch {
            failed++;
          }
          if (i % 10 === 0) await ctx.setProgress(Math.round(((i + 1) / Math.max(1, rows.length)) * 100));
        }
        return { updated, failed, total: rows.length };
      },
    },
    {
      type: "artwork.overlays",
      category: "user",
      timeoutMs: 6 * 3_600_000,
      async run(ctx) {
        const payload = ctx.payload as {
          itemIds?: string[];
          options: { resolution: boolean; hdr: boolean; audio: boolean; codec: boolean };
        };
        const rows = payload.itemIds?.length
          ? await c.db.raw.all<{ id: string }>(`SELECT id FROM library_items WHERE id IN (${payload.itemIds.map(() => "?").join(",")})`, payload.itemIds)
          : await c.db.raw.all<{ id: string }>(`SELECT id FROM library_items WHERE kind IN ('movie', 'series', 'anime') ORDER BY title`);
        let applied = 0;
        let skipped = 0;
        const failures: string[] = [];
        for (let i = 0; i < rows.length; i++) {
          ctx.checkCancelled();
          try {
            await c.artwork.setOverlay(rows[i]!.id, payload.options);
            applied++;
          } catch {
            skipped++;
            if (failures.length < 10) failures.push(rows[i]!.id);
          }
          if (i % 10 === 0) await ctx.setProgress(Math.round(((i + 1) / Math.max(1, rows.length)) * 100));
        }
        await c.db.raw.run(
          `INSERT INTO activity (id, at, level, category, title, message) VALUES (?, ?, ?, 'library', 'Poster overlays applied', ?)`,
          [ulid(), Date.now(), failures.length ? "warn" : "info", `${applied} posters updated · ${skipped} skipped`],
        );
        return { applied, skipped, failures };
      },
    },
    {
      type: "import_list.sync",
      category: "user",
      timeoutMs: 30 * 60_000,
      async run(ctx) {
        const payload = (ctx.payload ?? {}) as { id?: string };
        if (payload.id) return c.importLists.sync(payload.id);
        const synced = await c.importLists.syncDue();
        return { synced };
      },
    },
    {
      type: "request_list.sync",
      category: "user",
      timeoutMs: 30 * 60_000,
      dedupeKey: (p: { listId?: string } | null) => p?.listId ?? "request-lists",
      async run(ctx) {
        if (!c.modules.isEnabled("requests")) return { skipped: "Requests module is disabled" };
        const payload = (ctx.payload ?? {}) as { listId?: string };
        if (payload.listId) return c.requestLists.sync(payload.listId);
        const synced = await c.requestLists.syncDue();
        return { synced };
      },
    },
    {
      type: "vpn.health",
      category: "high",
      timeoutMs: 60_000,
      dedupeKey: () => "vpn.health",
      async run() {
        if (!c.modules.isEnabled("vpn")) return { state: "disabled", verified: false };
        const status = await c.vpn.status(true);
        return { state: status.state, verified: status.isolationVerified };
      },
    },
    {
      type: "vpn.port_forward",
      category: "normal",
      timeoutMs: 120_000,
      dedupeKey: () => "vpn.port_forward",
      async run() {
        if (!c.modules.isEnabled("vpn")) return { renewed: false, port: null, expiresAt: null };
        const result = await c.vpnPortForward.ensureFresh();
        return { renewed: !!result, port: result?.port ?? null, expiresAt: result?.expiresAt ?? null };
      },
    },
    {
      type: "subtitle.download",
      category: "user",
      timeoutMs: 120_000,
      dedupeKey: (p: SubtitleDownloadPayload) => `subtitle:${p.target.mediaFileId}:${p.result.fileId ?? p.result.id}`,
      async run(ctx) {
        return performSubtitleDownload(c, ctx.payload as SubtitleDownloadPayload, ctx.jobId);
      },
    },
    {
      type: "subtitle.inventory",
      category: "maintenance",
      timeoutMs: 15 * 60_000,
      dedupeKey: (p: { mediaFileId?: string; itemId?: string }) => `subtitle-inventory:${p.mediaFileId ?? p.itemId ?? "all"}`,
      async run(ctx) {
        const payload = ctx.payload as { mediaFileId?: string; itemId?: string };
        const ids = payload.mediaFileId
          ? [payload.mediaFileId]
          : (await c.db.raw.all<{ id: string }>(
              `SELECT id FROM media_files WHERE status = 'ok' AND item_id IS NOT NULL${payload.itemId ? " AND item_id = ?" : ""}`,
              payload.itemId ? [payload.itemId] : [],
            )).map((row) => row.id);
        for (const id of ids) {
          if (ctx.signal.aborted) break;
          await c.subtitleInventory.refreshMediaFile(id);
        }
        return { refreshed: ids.length };
      },
    },
    {
      type: "subtitle.wanted",
      category: "normal",
      timeoutMs: 30 * 60_000,
      dedupeKey: () => "subtitle-wanted",
      async run(ctx) {
        return runSubtitleWanted(c, ctx.payload as { itemIds?: string[]; manual?: boolean } | null, ctx.jobId, ctx.signal);
      },
    },
    {
      type: "subtitle.upgrades",
      category: "normal",
      timeoutMs: 30 * 60_000,
      dedupeKey: () => "subtitle-upgrades",
      async run(ctx) {
        return runSubtitleUpgrades(c, ctx.jobId, ctx.signal);
      },
    },
    ...musicJobDefinitions(c),
  ];
  return jobs
    .filter((job) => !job.type.startsWith("vpn.") || c.modules.isEnabled("vpn"))
    .filter((job) => !job.type.startsWith("subtitle.") || c.modules.isEnabled("subtitles"))
    .filter((job) => !job.type.startsWith("music.") || c.modules.isEnabled("music"));
}

export function registerSchedules(scheduler: Scheduler, modules: Container["modules"]): void {
  void scheduler.ensure({ jobType: "downloads.refresh", cron: "* * * * *" });
  void scheduler.ensure({ jobType: "seeding.check", cron: "* * * * *" });
  if (modules.isEnabled("vpn")) {
    void scheduler.ensure({ jobType: "vpn.health", cron: "*/2 * * * *" });
    void scheduler.ensure({ jobType: "vpn.port_forward", cron: "17 */6 * * *" });
  }
  void scheduler.ensure({ jobType: "maintenance.cleanup", cron: "17 4 * * *" });
  void scheduler.ensure({ jobType: "storage.check", cron: "*/15 * * * *" });
  void scheduler.ensure({ jobType: "announcements.poll", cron: "*/2 * * * *" });
  void scheduler.ensure({ jobType: "import_list.sync", cron: "23 * * * *" });
  void scheduler.ensure({ jobType: "maintenance.expire_items", cron: "43 4 * * *" });
  // Request-driven schedules live with the requests module. `requests.cleanup_watched`
  // also needs playback tracking (it keys off watched history).
  const requestSchedules: { jobType: string; cron: string; requiresPlayback?: boolean }[] = [
    { jobType: "request_list.sync", cron: "37 */6 * * *" },
    { jobType: "requests.cleanup_watched", cron: "53 4 * * *", requiresPlayback: true },
  ];
  const playbackSchedules = [
    { jobType: "maintenance.cleanup_watched_items", cron: "47 4 * * *" },
    { jobType: "watch.sync", cron: "*/30 * * * *" },
    { jobType: "watch.sessions", cron: "*/2 * * * *" },
    { jobType: "watch.state_sync", cron: "17,47 * * * *" },
  ] as const;
  if (modules.isEnabled("playback")) {
    for (const schedule of playbackSchedules) {
      void scheduler.ensure(schedule);
      void scheduler.enable(schedule.jobType);
    }
  } else {
    for (const schedule of playbackSchedules) void scheduler.disable(schedule.jobType);
  }
  for (const schedule of requestSchedules) {
    void scheduler.ensure(schedule);
    const active = modules.isEnabled("requests") && (!schedule.requiresPlayback || modules.isEnabled("playback"));
    if (active) void scheduler.enable(schedule.jobType);
    else void scheduler.disable(schedule.jobType);
  }
  const subtitleSchedules = [
    { jobType: "subtitle.wanted", cron: "41 */6 * * *" },
    { jobType: "subtitle.upgrades", cron: "41 3 * * *" },
    { jobType: "subtitle.inventory", cron: "9 5 * * 0" },
  ];
  for (const schedule of subtitleSchedules) {
    void scheduler.ensure(schedule);
    if (modules.isEnabled("subtitles")) void scheduler.enable(schedule.jobType);
    else void scheduler.disable(schedule.jobType);
  }
  const musicSchedules = [
    { jobType: "music.wanted", cron: "29 * * * *" },
    { jobType: "music.monitor", cron: "19 * * * *" },
  ];
  for (const schedule of musicSchedules) {
    void scheduler.ensure(schedule);
    if (modules.isEnabled("music")) void scheduler.enable(schedule.jobType);
    else void scheduler.disable(schedule.jobType);
  }
  void scheduler.ensure({ jobType: "scan.reconcile", cron: "0 */6 * * *" });
  void scheduler.ensure({ jobType: "metadata.series_air_times", cron: "23 * * * *" });
  void scheduler.ensure({
    jobType: "search.monitored",
    cron: "*/30 * * * *",
    payload: { kinds: modules.libraryKindIds(), scheduled: true },
  });
}

/** Polls Emby/Jellyfin/Plex active sessions for now-playing progress. */
async function syncPlaybackSessions(c: Container): Promise<number> {
  const connections = await c.db.raw.all<{ id: string; provider: string; url: string; resolve_ip: string | null; token_enc: string | null; user_map_json: string | null }>(
    `SELECT id, provider, url, resolve_ip, token_enc, user_map_json FROM media_server_connections WHERE enabled = 1`,
  );
  const now = Date.now();
  let recorded = 0;
  for (const connection of connections) {
    const token = c.secrets.decrypt(connection.token_enc) ?? "";
    const base = connection.url.replace(/\/$/, "");
    let userMap: Record<string, string> = {};
    try {
      userMap = connection.user_map_json ? (JSON.parse(connection.user_map_json) as Record<string, string>) : {};
    } catch {
      userMap = {};
    }
    try {
      if (connection.provider === "emby" || connection.provider === "jellyfin") {
        const res = await fetchMedia(`${base}/Sessions?api_key=${encodeURIComponent(token)}`, connection.resolve_ip, { "x-emby-token": token });
        if (!res.ok) continue;
        const sessions = (await res.json()) as {
          UserId?: string;
          UserName?: string;
          DeviceName?: string;
          Client?: string;
          ApplicationVersion?: string;
          RemoteEndPoint?: string;
          PlayState?: {
            PositionTicks?: number;
            IsPaused?: boolean;
            PlayMethod?: string;
            AudioStreamIndex?: number;
            SubtitleStreamIndex?: number;
          };
          TranscodingInfo?: {
            AudioCodec?: string;
            VideoCodec?: string;
            Container?: string;
            IsVideoDirect?: boolean;
            IsAudioDirect?: boolean;
            Bitrate?: number;
            AudioBitrate?: number;
            VideoBitrate?: number;
            AudioChannels?: number;
            Width?: number;
            Height?: number;
            Framerate?: number;
            CompletionPercentage?: number;
            TranscodeReasons?: string[] | string;
            HardwareAccelerationType?: string;
          };
          NowPlayingItem?: {
            Id: string;
            Type: string;
            SeriesId?: string;
            IndexNumber?: number;
            ParentIndexNumber?: number;
            RunTimeTicks?: number;
            ProviderIds?: Record<string, string>;
            Container?: string;
            Bitrate?: number;
            MediaStreams?: {
              Type?: string;
              Codec?: string;
              Language?: string;
              DisplayTitle?: string;
              Title?: string;
              BitRate?: number;
              Channels?: number;
              ChannelLayout?: string;
              Width?: number;
              Height?: number;
              VideoRange?: string;
              Profile?: string;
              FrameRate?: number;
              IsDefault?: boolean;
              IsExternal?: boolean;
              Index?: number;
            }[];
          };
        }[];
        const seriesCache = new Map<string, Promise<Record<string, string>>>();
        const seriesIds = (seriesId: string, userId?: string): Promise<Record<string, string>> => {
          const cacheKey = `${userId ?? ""}:${seriesId}`;
          const cached = seriesCache.get(cacheKey);
          if (cached) return cached;
          // Emby rejects /Items/{id} without a user context (404); use the
          // user-scoped endpoint, same as the watch-history sync.
          const path = userId
            ? `Users/${encodeURIComponent(userId)}/Items/${encodeURIComponent(seriesId)}`
            : `Items/${encodeURIComponent(seriesId)}`;
          const pending = fetchMedia(
            `${base}/${path}?Fields=ProviderIds&api_key=${encodeURIComponent(token)}`,
            connection.resolve_ip,
            { "x-emby-token": token },
          )
            .then(async (response) => {
              if (!response.ok) return {};
              const data = (await response.json()) as { ProviderIds?: Record<string, string> };
              return data.ProviderIds ?? {};
            })
            .catch(() => ({}));
          seriesCache.set(cacheKey, pending);
          return pending;
        };
        for (const session of sessions) {
          const item = session.NowPlayingItem;
          if (!item?.Id) continue;
          const providerIds = item.Type === "Episode" && item.SeriesId ? await seriesIds(item.SeriesId, session.UserId) : item.ProviderIds ?? {};
          const tmdb = Number(providerIds.Tmdb ?? providerIds.TmdbId ?? 0) || null;
          const tvdb = Number(providerIds.Tvdb ?? providerIds.TvdbId ?? 0) || null;
          if (!tmdb && !tvdb) continue;
          const library = await c.db.raw.get<{ id: string }>(
            `SELECT id FROM library_items WHERE (tmdb_id = ? AND ? IS NOT NULL) OR (tvdb_id = ? AND ? IS NOT NULL) LIMIT 1`,
            [tmdb, tmdb, tvdb, tvdb],
          );
          if (!library) continue;
          let episodeId: string | null = null;
          if (item.Type === "Episode" && item.IndexNumber && item.ParentIndexNumber !== undefined) {
            const episode = await c.db.raw.get<{ id: string }>(
              `SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
              [library.id, item.ParentIndexNumber, item.IndexNumber],
            );
            episodeId = episode?.id ?? null;
          }
          const providerUser = session.UserName ?? session.UserId ?? "Unknown";
          const mappedUserId = userMap[providerUser] ?? (session.UserId ? userMap[session.UserId] : undefined) ?? null;
          const positionMs = Math.round((session.PlayState?.PositionTicks ?? 0) / 10_000);
          const durationMs = Math.round((item.RunTimeTicks ?? 0) / 10_000);
          const state = session.PlayState?.IsPaused ? "paused" : "playing";
          const seasonNumber = item.Type === "Episode" ? item.ParentIndexNumber ?? null : null;
          const episodeNumber = item.Type === "Episode" ? item.IndexNumber ?? null : null;
          const streams = item.MediaStreams ?? [];
          const videoStream = streams.find((stream) => stream.Type === "Video");
          const audioStreams = streams
            .filter((stream) => stream.Type === "Audio")
            .map((stream) => ({
              codec: stream.Codec ?? null,
              language: stream.Language ?? null,
              title: stream.DisplayTitle ?? stream.Title ?? null,
              channels: stream.Channels ?? null,
              layout: stream.ChannelLayout ?? null,
              bitrate: stream.BitRate ?? null,
              default: !!stream.IsDefault,
            }));
          const subtitleStreams = streams
            .filter((stream) => stream.Type === "Subtitle")
            .map((stream) => ({
              codec: stream.Codec ?? null,
              language: stream.Language ?? null,
              title: stream.DisplayTitle ?? stream.Title ?? null,
              external: !!stream.IsExternal,
              default: !!stream.IsDefault,
            }));
          const sessionInfo = JSON.stringify({
            device: session.DeviceName ?? null,
            client: session.Client ?? null,
            appVersion: session.ApplicationVersion ?? null,
            remote: session.RemoteEndPoint ?? null,
            playMethod: session.PlayState?.PlayMethod ?? null,
            bitrate: item.Bitrate ?? videoStream?.BitRate ?? null,
            container: item.Container ?? null,
            audioStreamIndex: session.PlayState?.AudioStreamIndex ?? null,
            subtitleStreamIndex: session.PlayState?.SubtitleStreamIndex ?? null,
            transcode: session.TranscodingInfo
              ? {
                  videoCodec: session.TranscodingInfo.VideoCodec ?? null,
                  audioCodec: session.TranscodingInfo.AudioCodec ?? null,
                  container: session.TranscodingInfo.Container ?? null,
                  videoDirect: !!session.TranscodingInfo.IsVideoDirect,
                  audioDirect: !!session.TranscodingInfo.IsAudioDirect,
                  bitrate: session.TranscodingInfo.Bitrate ?? null,
                  videoBitrate: session.TranscodingInfo.VideoBitrate ?? null,
                  audioBitrate: session.TranscodingInfo.AudioBitrate ?? null,
                  audioChannels: session.TranscodingInfo.AudioChannels ?? null,
                  width: session.TranscodingInfo.Width ?? null,
                  height: session.TranscodingInfo.Height ?? null,
                  framerate: session.TranscodingInfo.Framerate ?? null,
                  completion: session.TranscodingInfo.CompletionPercentage ?? null,
                  reasons: session.TranscodingInfo.TranscodeReasons ?? null,
                  hardware: session.TranscodingInfo.HardwareAccelerationType ?? null,
                }
              : null,
            video: videoStream
              ? {
                  codec: videoStream.Codec ?? null,
                  width: videoStream.Width ?? null,
                  height: videoStream.Height ?? null,
                  bitrate: videoStream.BitRate ?? null,
                  range: videoStream.VideoRange ?? null,
                  profile: videoStream.Profile ?? null,
                  framerate: videoStream.FrameRate ?? null,
                }
              : null,
            audio: audioStreams,
            subtitles: subtitleStreams,
          });
          await c.db.raw.run(
            `INSERT INTO watch_history (id, connection_id, provider_user, user_id, item_id, episode_id, provider_item_id, watched_at, completed, position_ms, duration_ms, season_number, episode_number, session_json, state, last_seen_at)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)
             ON CONFLICT(connection_id, provider_item_id) DO UPDATE SET provider_user = excluded.provider_user,
               user_id = COALESCE(excluded.user_id, watch_history.user_id), item_id = excluded.item_id, episode_id = excluded.episode_id,
               position_ms = excluded.position_ms, duration_ms = excluded.duration_ms, season_number = excluded.season_number,
               episode_number = excluded.episode_number, session_json = excluded.session_json, state = excluded.state, last_seen_at = excluded.last_seen_at`,
            [ulid(), connection.id, providerUser, mappedUserId, library.id, episodeId, `session:${providerUser}:${item.Id}`, now, positionMs, durationMs, seasonNumber, episodeNumber, sessionInfo, state, now],
          );
          recorded++;
        }
        await c.db.raw.run(
          `UPDATE watch_history SET state = 'stopped' WHERE connection_id = ? AND completed = 0 AND state IN ('playing','paused') AND COALESCE(last_seen_at, 0) < ?`,
          [connection.id, now - 10 * 60_000],
        );
      } else if (connection.provider === "plex") {
        const res = await fetchMedia(`${base}/status/sessions?X-Plex-Token=${encodeURIComponent(token)}`, connection.resolve_ip, { accept: "application/json" });
        if (!res.ok) continue;
        const data = (await res.json()) as {
          MediaContainer?: {
            Metadata?: {
              ratingKey?: string;
              type?: string;
              grandparentGuid?: string;
              guid?: string;
              Guid?: { id: string }[];
              index?: number;
              parentIndex?: number;
              viewOffset?: number;
              duration?: number;
              User?: { id?: string | number; title?: string };
              Player?: { state?: string; device?: string; platform?: string; product?: string; title?: string; local?: boolean; address?: string };
              Session?: { bandwidth?: number; location?: string };
              TranscodeSession?: {
                videoDecision?: string;
                audioDecision?: string;
                subtitleDecision?: string;
                throttled?: boolean;
                progress?: number;
                speed?: number;
                bitrate?: number;
                width?: number;
                height?: number;
                audioChannels?: number;
                videoCodec?: string;
                audioCodec?: string;
                container?: string;
                transcodeHwRequested?: boolean;
                transcodeHwFullPipeline?: boolean;
              };
              Media?: {
                bitrate?: number;
                width?: number;
                height?: number;
                videoResolution?: string;
                videoCodec?: string;
                audioCodec?: string;
                audioChannels?: number;
                container?: string;
                Part?: {
                  Stream?: {
                    streamType?: number;
                    codec?: string;
                    language?: string;
                    displayTitle?: string;
                    title?: string;
                    bitRate?: number;
                    channels?: number;
                    width?: number;
                    height?: number;
                    selected?: boolean;
                    default?: boolean;
                    forced?: boolean;
                  }[];
                }[];
              }[];
            }[];
          };
        };
        for (const item of data.MediaContainer?.Metadata ?? []) {
          if (!item.ratingKey) continue;
          const candidates = [item.type === "episode" ? item.grandparentGuid : item.guid, item.guid, ...(item.Guid ?? []).map((entry) => entry.id)];
          const guid = candidates.find((value) => value && /(themoviedb|tmdb)/i.test(value));
          const tmdb = Number(guid?.match(/(\d+)/)?.[1] ?? 0) || null;
          if (!tmdb) continue;
          const library = await c.db.raw.get<{ id: string }>(`SELECT id FROM library_items WHERE tmdb_id = ? LIMIT 1`, [tmdb]);
          if (!library) continue;
          let episodeId: string | null = null;
          if (item.type === "episode" && item.index && item.parentIndex !== undefined) {
            const episode = await c.db.raw.get<{ id: string }>(
              `SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`,
              [library.id, item.parentIndex, item.index],
            );
            episodeId = episode?.id ?? null;
          }
          const providerUser = item.User?.title ?? (item.User?.id ? String(item.User.id) : "Unknown");
          const mappedUserId = userMap[providerUser] ?? (item.User?.id !== undefined ? userMap[String(item.User.id)] : undefined) ?? null;
          const state = item.Player?.state === "paused" ? "paused" : "playing";
          const seasonNumber = item.type === "episode" ? item.parentIndex ?? null : null;
          const episodeNumber = item.type === "episode" ? item.index ?? null : null;
          const media = item.Media?.[0];
          const streams = media?.Part?.[0]?.Stream ?? [];
          const videoStream = streams.find((stream) => stream.streamType === 1);
          const audioStreams = streams
            .filter((stream) => stream.streamType === 2)
            .map((stream) => ({
              codec: stream.codec ?? null,
              language: stream.language ?? null,
              title: stream.displayTitle ?? stream.title ?? null,
              channels: stream.channels ?? null,
              bitrate: stream.bitRate ?? null,
              default: !!stream.default,
            }));
          const subtitleStreams = streams
            .filter((stream) => stream.streamType === 3)
            .map((stream) => ({
              codec: stream.codec ?? null,
              language: stream.language ?? null,
              title: stream.displayTitle ?? stream.title ?? null,
              external: false,
              default: !!stream.default,
            }));
          const transcode = item.TranscodeSession;
          const sessionInfo = JSON.stringify({
            device: item.Player?.device ?? null,
            client: item.Player?.product ?? item.Player?.platform ?? null,
            appVersion: item.Player?.platform ?? null,
            remote: [item.Player?.address, item.Session?.location].filter(Boolean).join(" · ") || null,
            playMethod: transcode ? "Transcode" : "DirectPlay",
            bitrate: media?.bitrate ?? item.Session?.bandwidth ?? null,
            container: media?.container ?? null,
            audioStreamIndex: null,
            subtitleStreamIndex: null,
            transcode: transcode
              ? {
                  videoCodec: transcode.videoCodec ?? null,
                  audioCodec: transcode.audioCodec ?? null,
                  container: transcode.container ?? null,
                  videoDirect: transcode.videoDecision !== "transcode",
                  audioDirect: transcode.audioDecision !== "transcode",
                  bitrate: transcode.bitrate ?? null,
                  videoBitrate: null,
                  audioBitrate: null,
                  audioChannels: transcode.audioChannels ?? null,
                  width: transcode.width ?? null,
                  height: transcode.height ?? null,
                  framerate: null,
                  completion: transcode.progress ?? null,
                  reasons: [transcode.videoDecision, transcode.audioDecision, transcode.subtitleDecision].filter(Boolean),
                  hardware: transcode.transcodeHwFullPipeline ? "hardware" : transcode.transcodeHwRequested ? "requested" : null,
                  speed: transcode.speed ?? null,
                  throttled: !!transcode.throttled,
                }
              : null,
            video: videoStream
              ? {
                  codec: videoStream.codec ?? null,
                  width: videoStream.width ?? media?.width ?? null,
                  height: videoStream.height ?? media?.height ?? null,
                  bitrate: videoStream.bitRate ?? media?.bitrate ?? null,
                  range: media?.videoResolution ?? null,
                  profile: null,
                  framerate: null,
                }
              : media
                ? {
                    codec: media.videoCodec ?? null,
                    width: media.width ?? null,
                    height: media.height ?? null,
                    bitrate: media.bitrate ?? null,
                    range: media.videoResolution ?? null,
                    profile: null,
                    framerate: null,
                  }
                : null,
            audio: audioStreams,
            subtitles: subtitleStreams,
          });
          await c.db.raw.run(
            `INSERT INTO watch_history (id, connection_id, provider_user, user_id, item_id, episode_id, provider_item_id, watched_at, completed, position_ms, duration_ms, season_number, episode_number, session_json, state, last_seen_at)
             VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)
             ON CONFLICT(connection_id, provider_item_id) DO UPDATE SET provider_user = excluded.provider_user,
               user_id = COALESCE(excluded.user_id, watch_history.user_id), item_id = excluded.item_id, episode_id = excluded.episode_id,
               position_ms = excluded.position_ms, duration_ms = excluded.duration_ms, season_number = excluded.season_number,
               episode_number = excluded.episode_number, session_json = excluded.session_json, state = excluded.state, last_seen_at = excluded.last_seen_at`,
            [ulid(), connection.id, providerUser, mappedUserId, library.id, episodeId, `session:${providerUser}:${item.ratingKey}`, now, Number(item.viewOffset ?? 0), Number(item.duration ?? 0), seasonNumber, episodeNumber, sessionInfo, state, now],
          );
          recorded++;
        }
        await c.db.raw.run(
          `UPDATE watch_history SET state = 'stopped' WHERE connection_id = ? AND completed = 0 AND state IN ('playing','paused') AND COALESCE(last_seen_at, 0) < ?`,
          [connection.id, now - 10 * 60_000],
        );
      }
    } catch (error) {
      c.logger.warn({ err: error, connection: connection.id }, "playback session sync failed");
    }
  }
  return recorded;
}

/** Stage 2 matching: title/season/episode against library items, no probing. */
async function matchUnmapped(c: Container): Promise<number> {
  const { parseReleaseName, matchTitle } = await import("@whydah/core");
  // Existing files are also considered: a rename or a new episode of an already
  // tracked item should link without a manual action.
  const files = await c.db.raw.all<{ id: string; path: string; kind: string | null; parsed_title: string | null; parsed_year: number | null; parsed_season: number | null; parsed_episode: number | null; parsed_absolute: number | null }>(
    `SELECT id, path, kind, parsed_title, parsed_year, parsed_season, parsed_episode, parsed_absolute FROM media_files WHERE status = 'unmapped' OR (status = 'ok' AND item_id IS NULL) LIMIT 500`,
  );
  if (files.length === 0) return 0;
  const items = await c.db.raw.all<{ id: string; kind: string; title: string; year: number | null }>(`SELECT id, kind, title, year FROM library_items`);
  let matched = 0;
  for (const file of files) {
    const title = file.parsed_title ?? parseReleaseName(file.path).cleanTitle;
    let best: { id: string; score: number } | null = null;
    for (const item of items) {
      const m = matchTitle(title, { titles: [item.title], year: item.year }, file.parsed_year ?? undefined);
      if (m.matched && (!best || m.score > best.score)) best = { id: item.id, score: m.score };
    }
    if (!best) continue;
    let episode = file.parsed_season !== null && file.parsed_episode !== null
      ? await c.db.raw.get<{ id: string }>(`SELECT id FROM episodes WHERE item_id = ? AND season_number = ? AND episode_number = ?`, [best.id, file.parsed_season, file.parsed_episode])
      : file.parsed_absolute !== null
        ? await c.db.raw.get<{ id: string }>(`SELECT id FROM episodes WHERE item_id = ? AND absolute_number = ?`, [best.id, file.parsed_absolute])
        : undefined;
    // Repacks often have correct episode titles but non-standard numbers.
    const titleCandidate = extractEpisodeTitle(file.path);
    if (titleCandidate) {
      const rows = await c.db.raw.all<{ id: string; season_number: number; episode_number: number; title: string | null }>(
        `SELECT id, season_number, episode_number, title FROM episodes WHERE item_id = ? AND title IS NOT NULL`,
        [best.id],
      );
      const titleMatch = matchEpisodeByTitle(
        [titleCandidate],
        rows.map((row) => ({ id: row.id, season: row.season_number, episode: row.episode_number, title: row.title ?? "" })),
      );
      if (titleMatch) episode = { id: titleMatch.episode.id };
    }
    const already = await c.db.raw.get<{ id: string }>(`SELECT id FROM media_files WHERE id = ? AND status = 'ok' AND item_id = ?`, [file.id, best.id]);
    if (already) continue;
    await c.db.raw.run(`UPDATE media_files SET item_id = ?, episode_id = ?, status = 'ok' WHERE id = ?`, [best.id, episode?.id ?? null, file.id]);
    if (episode?.id) await c.db.raw.run(`UPDATE episodes SET has_file = 1 WHERE id = ?`, [episode.id]);
    matched++;
  }
  return matched;
}

function errorMessage(err: unknown): string {
  if (err instanceof Error) return err.message || err.name;
  if (typeof err === "string") return err;
  try {
    return JSON.stringify(err);
  } catch {
    return String(err);
  }
}

function errorCode(err: unknown): string | null {
  if (err && typeof err === "object" && "code" in err) {
    const code = (err as { code?: unknown }).code;
    if (typeof code === "string") return code;
  }
  return null;
}

function searchFailureHint(code: string | null, message: string): string | null {
  const text = `${code ?? ""} ${message}`.toLowerCase();
  if (text.includes("transaction within a transaction") || text.includes("database is locked")) {
    return "A database transaction conflict stopped the grab; retry the search. If it repeats, check the job log.";
  }
  if (text.includes("audio_policy") || text.includes("audio policy")) {
    return "The release audio did not meet the anime audio policy (English dub or dual audio).";
  }
  if (text.includes("no_download_client") || text.includes("no download client")) {
    return "Add or enable a torrent/Usenet download client in Settings → Download Clients.";
  }
  if (text.includes("401") || text.includes("403") || text.includes("unauthor") || text.includes("forbidden")) {
    return "Check the indexer/tracker credentials or session — the request was rejected as unauthorized.";
  }
  if (text.includes("timeout") || text.includes("timed out") || text.includes("econn") || text.includes("enotfound")) {
    return "An indexer or network request timed out; retry later or check connectivity.";
  }
  if (text.includes("no download link")) {
    return "The chosen release had no magnet, torrent or NZB link.";
  }
  if (text.includes("syntax error") || text.includes("no such column")) {
    return "A database query failed inside Whydah; this needs a code/schema fix rather than a retry. Check the job log for the failing query.";
  }
  if (code === "ERR_SQLITE_ERROR") {
    return "A database error stopped the grab; retry the search. If it repeats, check the job log.";
  }
  return null;
}

function safeHost(url: string): string | null {
  try {
    return new URL(url).hostname;
  } catch {
    return null;
  }
}

void readFileSync;
