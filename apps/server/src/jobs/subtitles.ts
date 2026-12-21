import { scoreSubtitleResults, ulid, type SubtitleSearchResult, type SubtitleTarget } from "@whydah/core";
import type { Container } from "../container.js";

export interface SubtitleDownloadPayload {
  target: SubtitleTarget;
  result: SubtitleSearchResult;
  replace?: boolean;
}

export async function performSubtitleDownload(c: Container, payload: SubtitleDownloadPayload, jobId: string) {
  const { target, result } = payload;
  const action = payload.replace ? "upgrade" : "download";
  try {
    const downloaded = await c.subtitles.download(result, target.mediaPath, {
      language: result.language,
      replace: payload.replace,
    });
    await c.subtitleInventory.refreshMediaFile(target.mediaFileId);
    await c.db.raw.run(
      `UPDATE subtitle_tracks SET origin = 'provider', provider_id = ?, provider_subtitle_id = ?, provider_file_id = ?, release_name = ?, score = ? WHERE path = ?`,
      [result.providerId, result.id, String(result.fileId ?? result.id), result.release ?? result.fileName ?? result.movieName, result.score ?? null, downloaded.path],
    );
    const quota = downloaded.subtitle.remaining === undefined ? null : {
      remaining: downloaded.subtitle.remaining,
      requests: downloaded.subtitle.requests ?? null,
      resetTime: downloaded.subtitle.resetTime ?? null,
      resetTimeUtc: downloaded.subtitle.resetTimeUtc ?? null,
      updatedAt: Date.now(),
    };
    if (quota) await c.db.raw.run(`UPDATE subtitle_providers SET quota_json = ? WHERE id = ?`, [JSON.stringify(quota), result.providerId]);
    await c.subtitleInventory.recordHistory({
      mediaFileId: target.mediaFileId,
      itemId: target.itemId,
      episodeId: target.episodeId,
      action,
      status: "completed",
      providerId: result.providerId,
      language: result.language,
      flags: result.flags,
      releaseName: result.release ?? result.fileName ?? result.movieName,
      path: downloaded.path,
      jobId,
      detail: quota ? `${quota.remaining} downloads remaining` : undefined,
    });
    await c.db.raw.run(
      `INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, 'info', 'subtitle', ?, ?, ?)`,
      [ulid(), Date.now(), `Subtitle ${payload.replace ? "upgraded" : "downloaded"} for "${target.title}"`, `${result.language} · ${result.release ?? result.fileName ?? result.movieName}`, target.itemId],
    );
    await c.events.emit("subtitle.downloaded", { itemId: target.itemId, mediaFileId: target.mediaFileId, path: downloaded.path, language: result.language });
    await c.notifications.notifyTrigger("subtitle", {
      title: `Subtitle ${payload.replace ? "upgraded" : "downloaded"} for ${target.title}`,
      message: `${result.language} · ${result.release ?? result.fileName ?? result.movieName}`,
    });
    return { downloaded: true, path: downloaded.path, remaining: downloaded.subtitle.remaining ?? null };
  } catch (err) {
    const message = (err as Error).message;
    await c.subtitleInventory.recordHistory({
      mediaFileId: target.mediaFileId,
      itemId: target.itemId,
      episodeId: target.episodeId,
      action,
      status: "failed",
      providerId: result.providerId,
      language: result.language,
      flags: result.flags,
      releaseName: result.release ?? result.fileName ?? result.movieName,
      jobId,
      detail: message,
    });
    await c.events.emit("subtitle.failed", { itemId: target.itemId, mediaFileId: target.mediaFileId, error: message });
    throw err;
  }
}

export async function runSubtitleWanted(
  c: Container,
  payload: { itemIds?: string[]; manual?: boolean } | null | undefined,
  jobId: string,
  signal: AbortSignal,
) {
  const manual = payload?.manual === true;
  const settings = (await c.settings.load()).subtitles;
  if (!manual && !settings.autoDownload) return { skipped: "Automatic subtitle downloads are disabled" };
  const selectedItems = payload?.itemIds?.length ? new Set(payload.itemIds) : null;
  const candidates = (await c.subtitleInventory.listWanted({ autoOnly: !manual, limit: 500 }))
    .filter((file) => !selectedItems || selectedItems.has(file.target.itemId));
  const alreadyDownloaded = await downloadsToday(c);
  const maxDownloads = Math.min(settings.batchLimit, Math.max(0, settings.dailyDownloadLimit - alreadyDownloaded));
  let downloaded = 0;
  let searched = 0;
  let skipped = 0;

  for (const file of candidates) {
    if (signal.aborted || downloaded >= maxDownloads) break;
    for (const requirement of file.missing) {
      if (signal.aborted || downloaded >= maxDownloads) break;
      let ranked: SubtitleSearchResult[];
      try {
        const found = await c.subtitles.search({
          imdbId: file.target.imdbId,
          tmdbId: file.target.tmdbId,
          tvdbId: file.target.tvdbId,
          title: file.target.title,
          year: file.target.year ?? undefined,
          seasonNumber: file.target.seasonNumber,
          episodeNumber: file.target.episodeNumber,
          language: requirement.language,
        });
        ranked = scoreSubtitleResults(found, {
          mediaName: file.target.mediaPath,
          forced: requirement.forced,
          hearingImpaired: requirement.hearingImpaired,
        }).filter((result) => eligible(result, requirement));
        searched++;
        await c.subtitleInventory.recordHistory({
          mediaFileId: file.target.mediaFileId,
          itemId: file.target.itemId,
          episodeId: file.target.episodeId,
          action: "search",
          status: "completed",
          language: requirement.language,
          jobId,
          detail: `${ranked.length} eligible results`,
        });
      } catch (err) {
        await c.subtitleInventory.recordHistory({
          mediaFileId: file.target.mediaFileId,
          itemId: file.target.itemId,
          episodeId: file.target.episodeId,
          action: "search",
          status: "failed",
          language: requirement.language,
          jobId,
          detail: (err as Error).message,
        });
        skipped++;
        if (quotaExhausted(err)) return { searched, downloaded, skipped, quotaExhausted: true };
        continue;
      }
      const selected = ranked[0];
      if (!selected) {
        skipped++;
        continue;
      }
      try {
        await performSubtitleDownload(c, { target: file.target, result: selected, replace: false }, jobId);
        downloaded++;
      } catch (err) {
        skipped++;
        if (quotaExhausted(err)) return { searched, downloaded, skipped, quotaExhausted: true };
      }
    }
  }
  return { searched, downloaded, skipped };
}

export async function runSubtitleUpgrades(c: Container, jobId: string, signal: AbortSignal) {
  const settings = (await c.settings.load()).subtitles;
  if (!settings.autoUpgrade) return { skipped: "Automatic subtitle upgrades are disabled" };
  const items = await c.db.raw.all<{ id: string }>(`SELECT id FROM library_items WHERE subtitle_upgrade = 1`);
  const alreadyDownloaded = await downloadsToday(c);
  const maxDownloads = Math.min(settings.batchLimit, Math.max(0, settings.dailyDownloadLimit - alreadyDownloaded));
  let searched = 0;
  let upgraded = 0;

  for (const item of items) {
    if (signal.aborted || upgraded >= maxDownloads) break;
    const files = await c.subtitleInventory.listItem(item.id);
    for (const file of files) {
      for (const track of file.tracks) {
        if (signal.aborted || upgraded >= maxDownloads) break;
        if (track.kind !== "external" || track.origin !== "provider" || !track.providerId || !track.language) continue;
        const requirement = file.profile.languages.find((entry) => entry.language === track.language)
          ?? { language: track.language, forced: "any" as const, hearingImpaired: "any" as const };
        const found = await c.subtitles.search({
          imdbId: file.target.imdbId,
          tmdbId: file.target.tmdbId,
          tvdbId: file.target.tvdbId,
          title: file.target.title,
          year: file.target.year ?? undefined,
          seasonNumber: file.target.seasonNumber,
          episodeNumber: file.target.episodeNumber,
          language: track.language,
          providerId: track.providerId,
        });
        searched++;
        const best = scoreSubtitleResults(found, {
          mediaName: file.target.mediaPath,
          forced: requirement.forced,
          hearingImpaired: requirement.hearingImpaired,
        }).find((result) => eligible(result, requirement));
        if (!best || (best.score ?? 0) < settings.upgradeMinScore || (best.score ?? 0) <= (track.score ?? 0) + 10) continue;
        try {
          await performSubtitleDownload(c, { target: file.target, result: best, replace: true }, jobId);
          upgraded++;
        } catch (err) {
          if (quotaExhausted(err)) return { searched, upgraded, quotaExhausted: true };
        }
      }
    }
  }
  return { searched, upgraded };
}

function eligible(result: SubtitleSearchResult, requirement: { forced: "any" | "only" | "never"; hearingImpaired: "any" | "only" | "never" }): boolean {
  const forced = !!result.foreignPartsOnly || result.flags.includes("forced");
  const hearingImpaired = !!result.hearingImpaired || result.flags.includes("sdh") || result.flags.includes("cc");
  if (requirement.forced === "only" && !forced) return false;
  if (requirement.forced !== "only" && forced) return false;
  if (requirement.hearingImpaired === "only" && !hearingImpaired) return false;
  if (requirement.hearingImpaired === "never" && hearingImpaired) return false;
  return true;
}

async function downloadsToday(c: Container): Promise<number> {
  const now = new Date();
  const start = Date.UTC(now.getUTCFullYear(), now.getUTCMonth(), now.getUTCDate());
  const row = await c.db.raw.get<{ n: number }>(
    `SELECT COUNT(*) AS n FROM subtitle_history WHERE action IN ('download', 'upgrade') AND status = 'completed' AND created_at >= ?`,
    [start],
  );
  return Number(row?.n ?? 0);
}

function quotaExhausted(err: unknown): boolean {
  const details = (err as { details?: { remaining?: number } }).details;
  return details?.remaining === 0;
}
