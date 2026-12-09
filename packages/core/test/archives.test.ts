import { describe, expect, it } from "vitest";
import { existsSync, mkdirSync, mkdtempSync, rmSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { unpackArchives } from "../src/storage/archives.js";

function fakeSevenZip(dir: string): string {
  const script = join(dir, "fake-7z.cjs");
  writeFileSync(
    script,
    `const fs = require("node:fs");
const path = require("node:path");
const args = process.argv.slice(2);
if (args[0] === "l") {
  const archive = args[args.length - 1];
  console.log("Path = " + archive);
  console.log("Path = " + (process.env.FAKE_LIST === "unsafe" ? "../escape.mkv" : "video.mkv"));
  process.exit(0);
}
if (args[0] === "x") {
  const outArg = args.find((a) => a.startsWith("-o"));
  const out = outArg ? outArg.slice(2) : ".";
  fs.mkdirSync(out, { recursive: true });
  fs.writeFileSync(path.join(out, "video.mkv"), "video");
  process.exit(0);
}
process.exit(1);
`,
  );
  return script;
}

describe("archive unpacker", () => {
  it("extracts supported archives inside the download folder", async () => {
    const dir = mkdtempSync(join(tmpdir(), "whydah-unpack-"));
    const script = fakeSevenZip(dir);
    const archive = join(dir, "release.rar");
    writeFileSync(archive, "not a real archive");
    process.env.FAKE_LIST = "safe";
    const result = await unpackArchives(dir, undefined, { command: [process.execPath, script] });
    expect(result.extracted).toEqual([archive]);
    expect(result.failed).toEqual([]);
    expect(existsSync(join(dir, "video.mkv"))).toBe(true);
    rmSync(dir, { recursive: true, force: true });
  });

  it("refuses archives containing path traversal", async () => {
    const dir = mkdtempSync(join(tmpdir(), "whydah-unpack-unsafe-"));
    const script = fakeSevenZip(dir);
    const archive = join(dir, "release.zip");
    mkdirSync(join(dir, "sub"), { recursive: true });
    writeFileSync(archive, "not a real archive");
    process.env.FAKE_LIST = "unsafe";
    const result = await unpackArchives(dir, undefined, { command: [process.execPath, script] });
    expect(result.extracted).toEqual([]);
    expect(result.skipped).toHaveLength(1);
    expect(result.skipped[0]?.reason).toMatch(/path traversal/);
    rmSync(dir, { recursive: true, force: true });
  });
});
