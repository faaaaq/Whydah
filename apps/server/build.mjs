/**
 * Server build: bundle the API + worker into a single ESM file with esbuild.
 * Bundling (instead of per-file tsc output) makes the image small, keeps
 * `./x.js` imports working, and marks native modules as external.
 */
import { build } from "esbuild";
import { rmSync } from "node:fs";

rmSync("dist", { recursive: true, force: true });
await build({
  entryPoints: ["src/index.ts"],
  outfile: "dist/index.js",
  bundle: true,
  platform: "node",
  target: "node22",
  format: "esm",
  sourcemap: process.env.SOURCE_MAPS === "1",
  banner: {
    js: "import { createRequire as __cr } from 'node:module'; const require = __cr(import.meta.url);",
  },
  // Native/runtime modules stay external; their resolution root is the server
  // package's node_modules in the image.
  external: ["argon2", "pg", "pg-native", "sharp", "node:sqlite", "node:*"],
  logLevel: "info",
});
