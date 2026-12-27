import { homedir } from "node:os";
import { join } from "node:path";
export interface ServerConfig {
  host: string; port: number; dataDir: string; configDir: string; db: { driver: "sqlite" | "postgres"; url: string }; logLevel: string; vpnIsolated: boolean;
  vpnSidecarUrl?: string; vpnSidecarKey?: string; ffprobePath: string; ffmpegPath: string; mkvpropeditPath: string; mkvmergePath: string; mkvextractPath: string;
  staticDir?: string; secretKey?: string;
}
export function loadConfig(env: NodeJS.ProcessEnv = process.env): ServerConfig {
  const dataDir = env.WHYDAH_DATA_DIR ?? join(homedir(), ".whydah");
  const configDir = env.WHYDAH_CONFIG_DIR ?? dataDir;
  const dbUrl = env.WHYDAH_DB_URL ?? join(dataDir, "whydah.db");
  const driver = env.WHYDAH_DB_DRIVER === "postgres" || /^postgres(ql)?:\/\//.test(dbUrl) ? "postgres" : "sqlite";
  return {
    host: env.WHYDAH_HOST ?? "0.0.0.0", port: Number(env.WHYDAH_PORT ?? 8787), dataDir, configDir, db: { driver, url: dbUrl }, logLevel: env.WHYDAH_LOG_LEVEL ?? "info",
    vpnIsolated: env.WHYDAH_VPN_ISOLATED === "1" || env.WHYDAH_VPN_ISOLATED === "true", vpnSidecarUrl: env.WHYDAH_VPN_SIDECAR_URL, vpnSidecarKey: env.WHYDAH_VPN_SIDECAR_KEY,
    ffprobePath: env.FFPROBE_PATH ?? "ffprobe", ffmpegPath: env.WHYDAH_FFMPEG_PATH ?? env.FFMPEG_PATH ?? "ffmpeg", mkvpropeditPath: env.WHYDAH_MKVPROPEDIT_PATH ?? "mkvpropedit",
    mkvmergePath: env.WHYDAH_MKVMERGE_PATH ?? "mkvmerge", mkvextractPath: env.WHYDAH_MKVEXTRACT_PATH ?? "mkvextract", staticDir: env.WHYDAH_STATIC_DIR, secretKey: env.WHYDAH_SECRET_KEY,
  };
}
