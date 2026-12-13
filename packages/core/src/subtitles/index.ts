/**
 * Subtitles module for automatic subtitle downloading.
 *
 * Supports providers like OpenSubtitles via API key authentication.
 * Downloads subtitles matched by IMDB/TMDB ID or filename hash.
 */

export * from "./providers.js";
export * from "./registry.js";
export * from "./types.js";
export * from "./service.js";
export { OpenSubtitlesAdapter } from "./opensubtitles.js";