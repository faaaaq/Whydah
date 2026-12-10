import { describe, expect, it } from "vitest";
import { mkdtempSync, rmSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { StorageService } from "../src/storage/service.js";
import { LibraryScanner } from "../src/scan/scanner.js";
import { isTransientFsError, transientFsError } from "../src/lib/fs-errors.js";

describe("network storage helpers", () => {
  it("probes a writable root for hardlinks and renames", async () => {
    const dir = mkdtempSync(join(tmpdir(), "whydah-probe-"));
    const service = new StorageService({ db: {} as never, config: {} as never });
    const caps = await service.probeRootCapabilities(dir);
    expect(caps.exists).toBe(true);
    expect(caps.readable).toBe(true);
    expect(caps.writable).toBe(true);
    expect(caps.executable).toBe(true);
    expect(caps.rename).toBe(true);
    expect(caps.hardlink).toBe(true);
    if (process.platform !== "win32") expect(caps.symlink).toBe(true);
    rmSync(dir, { recursive: true, force: true });
  });

  it("reports a missing root as offline", async () => {
    const service = new StorageService({ db: {} as never, config: {} as never });
    const caps = await service.probeRootCapabilities(join(tmpdir(), `missing-${Date.now()}`));
    expect(caps.exists).toBe(false);
    expect(caps.error).toBeTruthy();
  });

  it("records offline and recovery transitions for a root", async () => {
    const base = mkdtempSync(join(tmpdir(), "whydah-availability-"));
    const root = join(base, "library");
    const activity: unknown[][] = [];
    const saved: unknown[] = [];
    const config = {
      rootFolders: async () => [{ id: "root", path: root, category: "mixed", capabilities: null }],
      saveRootCapabilities: async (_id: string, capabilities: unknown) => { saved.push(capabilities); },
    };
    const db = { raw: { run: async (_sql: string, params: unknown[]) => { activity.push(params); } } };
    const service = new StorageService({ db: db as never, config: config as never });
    expect((await service.checkAvailability())[0]?.ok).toBe(false);
    const { mkdirSync } = await import("node:fs");
    mkdirSync(root);
    expect((await service.checkAvailability())[0]?.ok).toBe(true);
    expect(activity.map((row) => String(row[2]))).toEqual([
      `Storage unavailable: ${root}`,
      `Storage available again: ${root}`,
    ]);
    expect(saved).toHaveLength(1);
    rmSync(base, { recursive: true, force: true });
  });

  it("classifies network filesystem errors as transient", () => {
    for (const code of ["ESTALE", "EIO", "ETIMEDOUT", "ENOTCONN", "ECONNRESET", "EHOSTUNREACH"]) {
      const err = Object.assign(new Error(code), { code });
      expect(isTransientFsError(err)).toBe(true);
      expect(transientFsError(err, "copy")?.transient).toBe(true);
    }
    expect(isTransientFsError(Object.assign(new Error("nope"), { code: "ENOENT" }))).toBe(false);
  });

  it("fails a scan transiently instead of marking a dropped root missing", async () => {
    const db = {
      raw: {
        all: async () => [],
        run: async () => undefined,
        transaction: async (fn: () => Promise<unknown>) => fn(),
      },
    };
    const scanner = new LibraryScanner({ db: db as never, logger: { warn: () => undefined } as never });
    await expect(
      scanner.scan({
        rootFolderId: "root",
        path: join(tmpdir(), `missing-root-${Date.now()}`),
        kind: "movie",
        videoExtensions: [".mkv"],
        batchSize: 50,
        followSymlinks: false,
      }),
    ).rejects.toMatchObject({ code: "storage_unavailable", transient: true });
  });
});
