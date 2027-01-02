import type { FastifyInstance } from "fastify";
import { badRequest } from "@whydah/core";

export async function imageRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;
  app.get("/images", async (req, reply) => {
    const rawUrl = (req.query as { url?: string }).url?.trim();
    if (!rawUrl) throw badRequest("A URL is required");
    const image = await c.imageCache.get(rawUrl);
    const etag = `"${image.key}"`;
    reply.header("content-type", image.mime);
    reply.header("cache-control", "public, max-age=31536000, immutable");
    reply.header("etag", etag);
    if (req.headers["if-none-match"] === etag || req.headers["if-none-match"] === "*") return reply.status(304).send();
    return reply.send(image.data);
  });
}
