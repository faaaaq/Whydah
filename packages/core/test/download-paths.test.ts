import { describe, expect, it } from "vitest";
import { isValidPathMapping, translateDownloadPath } from "../src/downloads/paths.js";

describe("download client path mapping", () => {
  it("translates a POSIX client path to the local mount", () => {
    expect(translateDownloadPath("/downloads/Show/S01E01.mkv", { remotePath: "/downloads", localPath: "/storage/downloads" })).toBe(
      "/storage/downloads/Show/S01E01.mkv",
    );
  });

  it("translates an exact path and trailing separators", () => {
    expect(translateDownloadPath("/downloads", { remotePath: "/downloads/", localPath: "/storage/downloads/" })).toBe("/storage/downloads");
    expect(translateDownloadPath("/downloads/", { remotePath: "/downloads", localPath: "/storage/downloads" })).toBe("/storage/downloads");
  });

  it("does not translate paths outside the remote prefix", () => {
    expect(translateDownloadPath("/other/Show", { remotePath: "/downloads", localPath: "/storage/downloads" })).toBe("/other/Show");
    expect(translateDownloadPath("/downloads-other/Show", { remotePath: "/downloads", localPath: "/storage/downloads" })).toBe("/downloads-other/Show");
  });

  it("translates Windows client paths", () => {
    expect(translateDownloadPath("D:\\Downloads\\Show\\S01E01.mkv", { remotePath: "D:\\Downloads", localPath: "/storage/downloads" })).toBe(
      "/storage/downloads/Show/S01E01.mkv",
    );
    expect(translateDownloadPath("d:/downloads/Show", { remotePath: "D:\\Downloads", localPath: "/storage/downloads" })).toBe(
      "/storage/downloads/Show",
    );
  });

  it("translates UNC paths case-insensitively", () => {
    expect(translateDownloadPath("\\\\NAS\\Media\\Show", { remotePath: "\\\\nas\\media", localPath: "/mnt/media" })).toBe(
      "/mnt/media/Show",
    );
  });

  it("maps a remote root prefix", () => {
    expect(translateDownloadPath("/downloads/Show", { remotePath: "/", localPath: "/storage/downloads" })).toBe(
      "/storage/downloads/downloads/Show",
    );
  });

  it("leaves paths alone without a complete mapping", () => {
    expect(translateDownloadPath("/downloads/Show", { remotePath: "/downloads" })).toBe("/downloads/Show");
    expect(translateDownloadPath("/downloads/Show", {})).toBe("/downloads/Show");
    expect(isValidPathMapping("/downloads", "/storage/downloads")).toBe(true);
    expect(isValidPathMapping("/downloads", "")).toBe(false);
    expect(isValidPathMapping("", "")).toBe(true);
  });
});
