import type { FastifyInstance } from "fastify";
import { z } from "zod";
import { guard, parse } from "../http.js";

/**
 * Library sync endpoints: run the metadata-first reconciliation (folders →
 * items, filenames → episodes) for a root folder, and inspect its state.
 */
export async function librarySyncRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  app.post("/library-sync/:rootFolderId", async (req) => {
    guard(req, "user");
    const { rootFolderId } = req.params as { rootFolderId: string };
    const body = parse(z.object({ qualityProfileId: z.string().optional() }), req.body ?? {});
    const roots = await c.appConfig.rootFolders();
    const root = roots.find((r) => r.id === rootFolderId);
    if (!root) return { error: "Root folder not found" };
    const profiles = await c.appConfig.qualityProfiles();
    const profileId = body.qualityProfileId ?? profiles[0]?.id;
    if (!profileId) return { error: "No quality profile exists" };
    const kind = root.category === "movies" ? "movie" : root.category === "anime" ? "anime" : "series";
    const jobId = await c.jobs.enqueue(
      "library.sync",
      { payload: { rootFolderId: root.id, path: root.path, kind, qualityProfileId: profileId }, category: "user" },
    );
    return { jobId };
  });

  app.get("/library-sync/status", async (req) => {
    guard(req);
    const rows = await c.db.raw.all<{ status: string; n: number }>(`SELECT status, COUNT(*) AS n FROM media_files GROUP BY status`);
    const items = await c.db.raw.all<{ kind: string; n: number }>(`SELECT kind, COUNT(*) AS n FROM library_items GROUP BY kind`);
    const linked = await c.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM episodes WHERE has_file = 1`);
    const folders = await c.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM library_folder_hints`);
    return {
      files: Object.fromEntries(rows.map((r) => [r.status, Number(r.n)])),
      items: Object.fromEntries(items.map((r) => [r.kind, Number(r.n)])),
      episodesWithFiles: Number(linked?.n ?? 0),
      rememberedFolders: Number(folders?.n ?? 0),
    };
  });

  app.get("/library-sync/unresolved", async (req) => {
    guard(req);
    const rows = await c.db.raw.all<{ path: string }>(
      `SELECT path FROM media_files WHERE status = 'unmapped' ORDER BY path LIMIT 500`,
    );
    return rows.map((r) => r.path);
  });
}
