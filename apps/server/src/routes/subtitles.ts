import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { badRequest, notFound } from "@whydah/core";
import { guard, parse } from "../http.js";

const sortSchema = z.enum(["score", "downloads", "language"]);
const flagsSchema = z.enum(["forced", "sdh", "cc", "default"]);

export async function subtitleRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  // Guard the whole route block so the API surface disappears when module is disabled
  app.addHook("preHandler", async () => {
    if (!c.modules.isEnabled("subtitles")) throw notFound("Subtitles module is disabled");
  });

  // List available subtitle providers
  app.get("/subtitles/providers", async (req) => {
    guard(req, "readonly");
    return { providers: c.subtitles.listProviders() };
  });

  // Search for subtitles for a media item
  app.get("/subtitles", async (req) => {
    guard(req, "readonly");

    const query = parse(
      z.object({
        imdbId: z.string().optional(),
        tmdbId: z.number().int().optional(),
        tvdbId: z.number().int().optional(),
        title: z.string().optional(),
        year: z.number().int().optional(),
        language: z.string().length(2).default("en"),
        providerId: z.string().optional(),
        sort: sortSchema.default("score"),
        limit: z.number().int().min(1).max(100).default(10),
      }),
      req.query as any,
    );

    if (!query.imdbId && !query.tmdbId && !query.title) {
      throw badRequest("At least one of imdbId, tmdbId, or title is required");
    }

    const results = await c.subtitles.search({
      imdbId: query.imdbId,
      tmdbId: query.tmdbId,
      tvdbId: query.tvdbId,
      title: query.title,
      year: query.year,
      language: query.language,
      providerId: query.providerId,
    });

    return { subtitles: results.slice(0, query.limit) };
  });

  // Download a subtitle for a media file
  app.post("/subtitles/download", async (req) => {
    guard(req, "user");

    const body = parse(
      z.object({
        itemId: z.string(),
        subtitleId: z.string(),
        language: z.string().length(2),
        flags: flagsSchema.array().optional(),
      }),
      req.body,
    );

    const item = await c.catalog.get(body.itemId);
    if (!item) throw notFound("Item");

    // Find the media file for this item
    const mediaFiles = await c.db.raw.all<{ id: string; path: string }>(
      `SELECT id, path FROM media_files WHERE item_id = ? AND status != 'missing'`,
      [item.id],
    );

    if (mediaFiles.length === 0) {
      throw badRequest("No media files found for this item");
    }

    // Get subtitle search result (simplified - in production would cache results)
    const provider = body.flags?.[0] === "forced" ? "opensubtitles" : body.itemId;

    // Return action for the worker to handle
    const jobId = await c.jobs.enqueue("subtitle.download", {
      payload: {
        itemId: body.itemId,
        mediaPath: mediaFiles[0]!.path,
        language: body.language,
        flags: body.flags,
      },
      category: "user",
    });

    return { queued: true, jobId };
  });

  // Auto-download subtitles for a file
  app.post("/files/:id/subtitles/auto", async (req) => {
    guard(req, "user");

    const id = (req.params as { id: string }).id;
    const body = parse(
      z.object({
        language: z.string().length(2).default("en"),
      }),
      req.body ?? {},
    );

    const file = await c.db.raw.get<{ id: string; item_id: string; path: string }>(
      `SELECT id, item_id, path FROM media_files WHERE id = ?`,
      [id],
    );

    if (!file) throw notFound("File");

    const item = await c.catalog.get(file.item_id);
    if (!item) throw notFound("Item");

    const result = await c.subtitles.autoDownload(
      { id: item.id, imdbId: item.imdbId ?? undefined, tmdbId: item.tmdbId ?? undefined },
      file.path,
      { language: body.language },
    );

    if (!result) {
      return { downloaded: false, reason: "No subtitles found or already exists" };
    }

    return { downloaded: true, path: result.path };
  });
}