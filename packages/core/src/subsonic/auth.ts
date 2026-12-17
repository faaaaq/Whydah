import { createHash, randomBytes, timingSafeEqual } from "node:crypto";
import type { Db } from "../db/index.js";
import { WhydahError } from "../lib/errors.js";
import { ulid } from "../lib/ids.js";
import type { Logger } from "../lib/logger.js";
import type { SecretBox } from "../lib/crypto.js";

type Row = Record<string, unknown>;

const CROCKFORD = "0123456789ABCDEFGHJKMNPQRSTVWXYZ";

export function generateCrockford(length = 20): string {
  const bytes = randomBytes(length);
  let out = "";
  for (let i = 0; i < length; i++) out += CROCKFORD[bytes[i]! % 32];
  return out;
}

export interface MusicServerAuthUser {
  id: string;
  username: string;
  legacy: boolean;
  enabled: boolean;
  scrobblingEnabled: boolean;
  adminRole: boolean;
  settingsRole: boolean;
  downloadRole: boolean;
  uploadRole: boolean;
  playlistRole: boolean;
  coverArtRole: boolean;
  shareRole: boolean;
  streamQuality: string;
  downloadProfile: string;
}

export interface MusicServerRolePatch {
  enabled?: boolean;
  scrobblingEnabled?: boolean;
  adminRole?: boolean;
  settingsRole?: boolean;
  downloadRole?: boolean;
  uploadRole?: boolean;
  playlistRole?: boolean;
  coverArtRole?: boolean;
  shareRole?: boolean;
  streamQuality?: string;
  downloadProfile?: string;
}

function bool(value: unknown): boolean {
  return value === true || value === 1 || value === "1" || value === "true";
}

function mapUser(row: Row): MusicServerAuthUser {
  return {
    id: String(row.id),
    username: String(row.username),
    legacy: false,
    enabled: bool(row.enabled),
    scrobblingEnabled: bool(row.scrobbling_enabled),
    adminRole: bool(row.admin_role),
    settingsRole: bool(row.settings_role),
    downloadRole: bool(row.download_role),
    uploadRole: bool(row.upload_role),
    playlistRole: bool(row.playlist_role),
    coverArtRole: bool(row.cover_art_role),
    shareRole: bool(row.share_role),
    streamQuality: String(row.stream_quality ?? ""),
    downloadProfile: String(row.download_profile ?? ""),
  };
}

function safeEqualText(a: string, b: string): boolean {
  const left = Buffer.from(a);
  const right = Buffer.from(b);
  if (left.length !== right.length) {
    // Compare against a same-length dummy so timing does not reveal length.
    timingSafeEqual(left, left);
    return false;
  }
  return timingSafeEqual(left, right);
}

function normalizeCrockford(value: string): string {
  return value.toUpperCase().replace(/[\s\-_]/g, "").replace(/O/g, "0").replace(/I|L/g, "1").replace(/U/g, "V");
}

function md5Hex(value: string): string {
  return createHash("md5").update(value).digest("hex");
}

export class MusicServerService {
  constructor(
    private readonly deps: {
      db: Db;
      secrets: SecretBox;
      logger?: Logger;
      getIntegration<T>(kind: string): Promise<T | null>;
      saveIntegration(kind: string, value: unknown): Promise<void>;
      deleteIntegration(kind: string): Promise<void>;
    },
  ) {}

  private get db(): Db {
    return this.deps.db;
  }

  async settings(): Promise<{ enabled: boolean; revision: number }> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_server_settings WHERE id = 1`);
    return { enabled: bool(row?.enabled), revision: Number(row?.revision ?? 1) };
  }

  async updateSettings(input: { enabled?: boolean; revision: number }): Promise<{ enabled: boolean; revision: number }> {
    const current = await this.settings();
    if (input.revision !== current.revision) {
      throw new WhydahError("plan_changed", "The music server settings changed since they were loaded. Refresh and try again.", { status: 409 });
    }
    const enabled = input.enabled ?? current.enabled;
    await this.db.raw.run(
      `UPDATE music_server_settings SET enabled = ?, revision = revision + 1, updated_at = ? WHERE id = 1`,
      [enabled ? 1 : 0, Date.now()],
    );
    return this.settings();
  }

  async listUsers(): Promise<{
    users: Array<MusicServerAuthUser & { userId: string; passwordGenerated: boolean; accountUsername: string | null; accountRole: string | null; createdAt: number; updatedAt: number; lastUsedAt: number }>;
    tokenConfigured: boolean;
    tokenHint: string | null;
  }> {
    const rows = await this.db.raw.all<Row>(
      `SELECT s.*, u.username AS account_username, u.role AS account_role, u.disabled AS account_disabled
       FROM music_server_users s LEFT JOIN users u ON u.id = s.user_id ORDER BY lower(s.username) ASC`,
    );
    const token = await this.getIntegration<{ token?: string }>("music-server-token");
    const tokenValue = token?.token ?? "";
    return {
      users: rows.map((row) => ({
        ...mapUser(row),
        userId: String(row.user_id),
        passwordGenerated: bool(row.password_generated),
        accountUsername: row.account_username ? String(row.account_username) : null,
        accountRole: row.account_role ? String(row.account_role) : null,
        createdAt: Number(row.created_at ?? 0),
        updatedAt: Number(row.updated_at ?? 0),
        lastUsedAt: Number(row.last_used_at ?? 0),
      })),
      tokenConfigured: !!tokenValue,
      tokenHint: tokenValue ? `••••${tokenValue.slice(-4)}` : null,
    };
  }

  async createUser(input: { userId: string; username: string; password?: string } & MusicServerRolePatch): Promise<{ user: MusicServerAuthUser; password?: string }> {
    const account = await this.db.raw.get<{ id: string; username: string }>(`SELECT id, username FROM users WHERE id = ?`, [input.userId]);
    if (!account) throw new WhydahError("music_server_user_invalid", "Choose an existing Whydah account.", { status: 400 });
    const username = (input.username ?? "").trim();
    if (!username || username.length > 64 || /[\x00-\x1f\x7f]/.test(username)) {
      throw new WhydahError("music_server_user_invalid", "Subsonic usernames must be 1–64 characters.", { status: 400 });
    }
    const existingName = await this.db.raw.get<Row>(`SELECT id FROM music_server_users WHERE lower(username) = lower(?)`, [username]);
    if (existingName) throw new WhydahError("music_server_user_exists", "A music server account with that username already exists.", { status: 409 });
    const existingUser = await this.db.raw.get<Row>(`SELECT id FROM music_server_users WHERE user_id = ?`, [input.userId]);
    if (existingUser) throw new WhydahError("music_server_user_exists", "That Whydah account already has music server credentials.", { status: 409 });
    let password = input.password?.trim();
    let generated = false;
    if (password) {
      if (password.length < 4 || password.length > 200) throw new WhydahError("music_server_user_invalid", "Passwords must be 4–200 characters.", { status: 400 });
    } else {
      password = generateCrockford(20);
      generated = true;
    }
    const id = ulid();
    const now = Date.now();
    await this.db.raw.run(
      `INSERT INTO music_server_users (id, user_id, username, password_enc, password_generated, enabled, scrobbling_enabled,
         admin_role, settings_role, download_role, upload_role, playlist_role, cover_art_role, share_role, stream_quality, download_profile, created_at, updated_at, last_used_at)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0)`,
      [
        id,
        input.userId,
        username,
        this.deps.secrets.encrypt(password) ?? "",
        generated ? 1 : 0,
        input.enabled === false ? 0 : 1,
        input.scrobblingEnabled === false ? 0 : 1,
        input.adminRole ? 1 : 0,
        input.settingsRole ? 1 : 0,
        input.downloadRole === false ? 0 : 1,
        input.uploadRole ? 1 : 0,
        input.playlistRole === false ? 0 : 1,
        input.coverArtRole === false ? 0 : 1,
        input.shareRole ? 1 : 0,
        input.streamQuality ?? "",
        input.downloadProfile ?? "",
        now,
        now,
      ],
    );
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_server_users WHERE id = ?`, [id]);
    return { user: mapUser(row!), ...(generated ? { password } : {}) };
  }

  async updateUser(id: string, patch: MusicServerRolePatch & { username?: string; password?: string }): Promise<MusicServerAuthUser> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_server_users WHERE id = ?`, [id]);
    if (!row) throw new WhydahError("music_server_user_not_found", "Music server account not found", { status: 404 });
    const updates: string[] = [];
    const params: unknown[] = [];
    if (patch.username !== undefined) {
      const username = patch.username.trim();
      if (!username || username.length > 64 || /[\x00-\x1f\x7f]/.test(username)) {
        throw new WhydahError("music_server_user_invalid", "Subsonic usernames must be 1–64 characters.", { status: 400 });
      }
      const conflict = await this.db.raw.get<Row>(`SELECT id FROM music_server_users WHERE lower(username) = lower(?) AND id != ?`, [username, id]);
      if (conflict) throw new WhydahError("music_server_user_exists", "A music server account with that username already exists.", { status: 409 });
      updates.push("username = ?");
      params.push(username);
    }
    if (patch.password !== undefined) {
      const password = patch.password.trim();
      if (password.length < 4 || password.length > 200) throw new WhydahError("music_server_user_invalid", "Passwords must be 4–200 characters.", { status: 400 });
      updates.push("password_enc = ?", "password_generated = 0");
      params.push(this.deps.secrets.encrypt(password) ?? "");
    }
    const flag = (column: string, value: boolean | undefined) => {
      if (value === undefined) return;
      updates.push(`${column} = ?`);
      params.push(value ? 1 : 0);
    };
    flag("enabled", patch.enabled);
    flag("scrobbling_enabled", patch.scrobblingEnabled);
    flag("admin_role", patch.adminRole);
    flag("settings_role", patch.settingsRole);
    flag("download_role", patch.downloadRole);
    flag("upload_role", patch.uploadRole);
    flag("playlist_role", patch.playlistRole);
    flag("cover_art_role", patch.coverArtRole);
    flag("share_role", patch.shareRole);
    if (patch.streamQuality !== undefined) {
      if (!["", "auto", "data-saver", "balanced", "high", "premium", "original"].includes(patch.streamQuality)) {
        throw new WhydahError("music_server_user_invalid", "Invalid stream quality override.", { status: 400 });
      }
      updates.push("stream_quality = ?");
      params.push(patch.streamQuality);
    }
    if (patch.downloadProfile !== undefined) {
      updates.push("download_profile = ?");
      params.push(patch.downloadProfile.slice(0, 100));
    }
    if (updates.length === 0) return mapUser(row);
    updates.push("updated_at = ?");
    params.push(Date.now(), id);
    await this.db.raw.run(`UPDATE music_server_users SET ${updates.join(", ")} WHERE id = ?`, params);
    return mapUser((await this.db.raw.get<Row>(`SELECT * FROM music_server_users WHERE id = ?`, [id]))!);
  }

  async deleteUser(id: string): Promise<boolean> {
    const row = await this.db.raw.get<Row>(`SELECT id FROM music_server_users WHERE id = ?`, [id]);
    if (!row) return false;
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(`DELETE FROM music_playback_marks WHERE server_user_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM music_now_playing WHERE server_user_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM music_play_queue_entries WHERE server_user_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM music_play_queue WHERE server_user_id = ?`, [id]);
      const playlists = await this.db.raw.all<{ id: string }>(`SELECT id FROM music_playlists WHERE server_user_id = ?`, [id]);
      for (const playlist of playlists) {
        await this.db.raw.run(`DELETE FROM music_playlist_entries WHERE playlist_id = ?`, [playlist.id]);
        await this.db.raw.run(`DELETE FROM music_playlists WHERE id = ?`, [playlist.id]);
      }
      await this.db.raw.run(`DELETE FROM music_play_events WHERE server_user_id = ?`, [id]);
      await this.db.raw.run(`DELETE FROM music_server_users WHERE id = ?`, [id]);
    });
    return true;
  }

  async resetPassword(id: string): Promise<{ password: string; user: MusicServerAuthUser }> {
    const row = await this.db.raw.get<Row>(`SELECT * FROM music_server_users WHERE id = ?`, [id]);
    if (!row) throw new WhydahError("music_server_user_not_found", "Music server account not found", { status: 404 });
    const password = generateCrockford(20);
    await this.db.raw.run(
      `UPDATE music_server_users SET password_enc = ?, password_generated = 1, updated_at = ? WHERE id = ?`,
      [this.deps.secrets.encrypt(password) ?? "", Date.now(), id],
    );
    return { password, user: mapUser((await this.db.raw.get<Row>(`SELECT * FROM music_server_users WHERE id = ?`, [id]))!) };
  }

  async generateSharedToken(): Promise<{ token: string; hint: string }> {
    const token = generateCrockford(20);
    await this.deps.saveIntegration("music-server-token", { token });
    return { token, hint: `••••${token.slice(-4)}` };
  }

  async deleteSharedToken(): Promise<void> {
    await this.deps.deleteIntegration("music-server-token");
  }

  /**
   * Authenticates a Subsonic request (`u`/`p`, `enc:` hex password, or `t`+`s`
   * md5 challenge against either a named account or the shared legacy token).
   * Returns null for wrong credentials; the caller maps that to error 40.
   */
  async authenticate(params: { u?: string; p?: string; t?: string; s?: string }): Promise<MusicServerAuthUser | null> {
    const settings = await this.settings();
    if (!settings.enabled) return null;
    const username = (params.u ?? "").trim();
    if (!username || username.length > 200) return null;
    const row = await this.db.raw.get<Row>(
      `SELECT s.*, u.disabled AS account_disabled FROM music_server_users s
       LEFT JOIN users u ON u.id = s.user_id WHERE lower(s.username) = lower(?) LIMIT 1`,
      [username],
    );
    if (row) {
      if (!bool(row.enabled)) return null;
      if (row.account_disabled !== undefined && row.account_disabled !== null && bool(row.account_disabled)) return null;
      if (row.user_id) {
        const account = await this.db.raw.get<{ id: string }>(`SELECT id FROM users WHERE id = ?`, [row.user_id]);
        if (!account) return null;
      }
      const expected = this.deps.secrets.decrypt(String(row.password_enc ?? "")) ?? "";
      if (expected && this.passwordMatches(expected, bool(row.password_generated), params)) {
        const now = Date.now();
        if (now - Number(row.last_used_at ?? 0) > 300_000) {
          await this.db.raw.run(`UPDATE music_server_users SET last_used_at = ? WHERE id = ?`, [now, row.id]).catch(() => undefined);
        }
        return mapUser(row);
      }
    }
    const token = (await this.getIntegration<{ token?: string }>("music-server-token"))?.token ?? "";
    if (token && this.passwordMatches(token, true, params)) {
      return {
        id: "-1",
        username,
        legacy: true,
        enabled: true,
        scrobblingEnabled: true,
        adminRole: true,
        settingsRole: true,
        downloadRole: true,
        uploadRole: false,
        playlistRole: true,
        coverArtRole: true,
        shareRole: true,
        streamQuality: "",
        downloadProfile: "",
      };
    }
    return null;
  }

  private passwordMatches(expected: string, generated: boolean, params: { p?: string; t?: string; s?: string }): boolean {
    if (params.t !== undefined && params.s !== undefined) {
      const challenge = md5Hex(expected + params.s).toLowerCase();
      return safeEqualText(challenge, String(params.t).toLowerCase());
    }
    let provided = params.p ?? "";
    if (provided.toLowerCase().startsWith("enc:")) {
      try {
        provided = Buffer.from(provided.slice(4), "hex").toString("utf8");
      } catch {
        return false;
      }
    }
    if (safeEqualText(provided, expected)) return true;
    if (generated) return safeEqualText(normalizeCrockford(provided), normalizeCrockford(expected));
    return false;
  }

  private getIntegration<T>(kind: string): Promise<T | null> {
    return this.deps.getIntegration<T>(kind);
  }
}
