import type { FastifyInstance } from "fastify";
import { createWriteStream } from "node:fs";
import { mkdir, readdir, rename, rm, stat, unlink } from "node:fs/promises";
import { dirname, extname, isAbsolute, join, resolve, sep } from "node:path";
import { Transform } from "node:stream";
import { pipeline } from "node:stream/promises";
import { z } from "zod";
import { badRequest, SUBTITLE_EXTENSIONS } from "@whydah/core";
import { guard, parse } from "../http.js";
import { assertReadablePath, UPLOAD_TOKEN, uploadPath, uploadSegments } from "../storage-paths.js";

const MAX_UPLOAD_BYTES = 60 * 1024 ** 3;
const MAX_CHUNK_BYTES = 64 * 1024 * 1024;

/**
 * Server filesystem browsing for path fields, and streaming upload of files
 * from the user's computer into a staging area for manual import.
 */
export async function filesRoutes(app: FastifyInstance): Promise<void> {
  const c = (app as unknown as { container: import("../container.js").Container }).container;

  app.get("/files/browse", async (req) => {
    guard(req);
    const q = parse(z.object({ path: z.string().optional() }), req.query);
    const target = resolve(q.path ?? process.env.WHYDAH_STORAGE_DIR ?? "/storage");
    if (!isAbsolute(target)) throw badRequest("Use an absolute path");
    assertReadablePath(target);
    const info = await stat(target).catch(() => null);
    if (!info || !info.isDirectory()) throw badRequest("Not a directory");
    const dirents = await readdir(target, { withFileTypes: true });
    const entries: { name: string; path: string; type: "dir" | "file" }[] = [];
    for (const entry of dirents.slice(0, 5000)) {
      if (entry.isSymbolicLink()) continue;
      const full = join(target, entry.name);
      if (isBlocked(full)) continue;
      if (entry.isDirectory()) entries.push({ name: entry.name, path: full, type: "dir" });
      else if (entry.isFile()) entries.push({ name: entry.name, path: full, type: "file" });
    }
    entries.sort((a, b) => (a.type === b.type ? a.name.localeCompare(b.name) : a.type === "dir" ? -1 : 1));
    const parent = target === "/" || isBlocked(dirname(target)) ? null : dirname(target);
    return { path: target, parent, entries };
  });

  // Streaming upload (one file per request). The global body limit does not
  // apply to this route; the byte counter below enforces the real ceiling.
  app.put("/files/uploads/:token", { bodyLimit: MAX_UPLOAD_BYTES }, async (req) => {
    guard(req, "user");
    const token = (req.params as { token: string }).token;
    if (!UPLOAD_TOKEN.test(token)) throw badRequest("Invalid upload token");
    const q = parse(z.object({ path: z.string().min(1) }), req.query);
    const parts = uploadSegments(q.path);
    const root = uploadPath(token);
    const dest = resolve(root, ...parts);
    if (!dest.startsWith(root + sep)) throw badRequest("Invalid file path");
    const settings = await c.settings.load();
    const lower = dest.toLowerCase();
    if (!settings.scanning.videoExtensions.some((ext) => lower.endsWith(ext)) && !SUBTITLE_EXTENSIONS.has(extname(lower))) {
      throw badRequest("Only video and subtitle files can be uploaded");
    }
    await mkdir(dirname(dest), { recursive: true });

    const body = req.body as NodeJS.ReadableStream | undefined;
    if (!body || typeof (body as { pipe?: unknown }).pipe !== "function") throw badRequest("Upload body is missing");
    let bytes = 0;
    const counter = new Transform({
      transform(chunk: Buffer, _encoding, callback) {
        bytes += chunk.length;
        if (bytes > MAX_UPLOAD_BYTES) callback(badRequest("Upload exceeds the 60 GB limit"));
        else callback(null, chunk);
      },
    });
    const partial = `${dest}.part`;
    try {
      await pipeline(body, counter, createWriteStream(partial));
      await rename(partial, dest);
    } catch (err) {
      await unlink(partial).catch(() => undefined);
      throw err;
    }
    return { ok: true, path: dest, size: bytes };
  });

  // Chunked upload for browser imports. Each request stays below the
  // Cloudflare/NPM per-request ceiling; chunks append to one .part file and the
  // final chunk renames it into place. Clients upload chunks sequentially.
  app.put("/files/uploads/:token/chunk", { bodyLimit: MAX_CHUNK_BYTES }, async (req) => {
    guard(req, "user");
    const token = (req.params as { token: string }).token;
    if (!UPLOAD_TOKEN.test(token)) throw badRequest("Invalid upload token");
    const q = parse(
      z.object({
        path: z.string().min(1),
        index: z.coerce.number().int().min(0),
        total: z.coerce.number().int().min(1).max(100_000),
      }),
      req.query,
    );
    if (q.index >= q.total) throw badRequest("Invalid chunk index");
    const parts = uploadSegments(q.path);
    const root = uploadPath(token);
    const dest = resolve(root, ...parts);
    if (!dest.startsWith(root + sep)) throw badRequest("Invalid file path");
    const settings = await c.settings.load();
    const lower = dest.toLowerCase();
    if (!settings.scanning.videoExtensions.some((ext) => lower.endsWith(ext)) && !SUBTITLE_EXTENSIONS.has(extname(lower))) {
      throw badRequest("Only video and subtitle files can be uploaded");
    }
    await mkdir(dirname(dest), { recursive: true });
    const partial = `${dest}.part`;
    if (q.index === 0) {
      await rm(partial, { force: true }).catch(() => undefined);
    } else {
      const existing = await stat(partial).catch(() => null);
      if (!existing?.isFile()) throw badRequest("Upload chunk is out of order; restart the upload");
    }

    const body = req.body as NodeJS.ReadableStream | undefined;
    if (!body || typeof (body as { pipe?: unknown }).pipe !== "function") throw badRequest("Upload body is missing");
    let bytes = 0;
    const counter = new Transform({
      transform(chunk: Buffer, _encoding, callback) {
        bytes += chunk.length;
        if (bytes > MAX_CHUNK_BYTES) callback(badRequest("Upload chunk is too large"));
        else callback(null, chunk);
      },
    });
    try {
      await pipeline(body, counter, createWriteStream(partial, { flags: q.index === 0 ? "w" : "a" }));
      const size = (await stat(partial)).size;
      if (size > MAX_UPLOAD_BYTES) throw badRequest("Upload exceeds the 60 GB limit");
      if (q.index === q.total - 1) {
        await rename(partial, dest);
        return { ok: true, path: dest, size, complete: true };
      }
      return { ok: true, size, complete: false };
    } catch (err) {
      await unlink(partial).catch(() => undefined);
      throw err;
    }
  });

  app.delete("/files/uploads/:token", async (req) => {
    guard(req, "user");
    const token = (req.params as { token: string }).token;
    if (!UPLOAD_TOKEN.test(token)) throw badRequest("Invalid upload token");
    await rm(uploadPath(token), { recursive: true, force: true });
    return { ok: true };
  });
}

function isBlocked(path: string): boolean {
  try {
    assertReadablePath(path);
    return false;
  } catch {
    return true;
  }
}
