import type { Db } from "../db/index.js";
import { forbidden, notFound, unauthorized, WhydahError } from "../lib/errors.js";
import { sha256Hex, token, ulid } from "../lib/ids.js";
import { safeEqual } from "../lib/crypto.js";
import type { EventBus } from "../lib/events.js";
import { hashPassword, verifyPassword } from "../lib/password.js";

export type Role = "admin" | "user" | "readonly";
export type AccessScope = "full" | "limited" | "requests";

export interface User {
  id: string;
  username: string;
  role: Role;
  accessScope: AccessScope;
  requestAutoApprove: boolean;
  requestAutoMonitor: boolean;
  requestAutoSearch: boolean;
  createdAt: number;
  lastLoginAt: number | null;
  disabled: boolean;
  apiKeyPrefix: string | null;
  /** An unused setup link exists for this account. */
  invitePending?: boolean;
  inviteExpiresAt?: number | null;
}

export interface AuthContext {
  userId: string;
  username: string;
  role: Role;
  accessScope: AccessScope;
  via: "session" | "apiKey";
}

interface UserRow {
  id: string;
  username: string;
  password_hash: string;
  role: Role;
  api_key_hash: string | null;
  api_key_prefix: string | null;
  created_at: number;
  last_login_at: number | null;
  disabled: number;
  access_scope: AccessScope;
  request_auto_approve: number;
  request_auto_monitor: number;
  request_auto_search: number;
  invite_expires_at?: number | null;
}

export interface AuthServiceOptions {
  db: Db;
  events?: EventBus;
  logger?: import("../lib/logger.js").Logger;
  sessionIdleMinutes: number;
  sessionAbsoluteDays: number;
  /** Allows test/automation harnesses to skip auth. Never enabled by default. */
  disableAuth?: boolean;
}

const ROLE_RANK: Record<Role, number> = { readonly: 1, user: 2, admin: 3 };

/**
 * Authentication: Argon2id passwords, opaque server-side sessions (hashed
 * tokens in the DB, httpOnly cookie at the HTTP layer), API keys (hashed,
 * prefix shown once), role checks and audit logging.
 */
export class AuthService {
  constructor(private readonly opts: AuthServiceOptions) {}

  private get db() {
    return this.opts.db;
  }

  async hasUsers(): Promise<boolean> {
    const row = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM users`);
    return (row?.n ?? 0) > 0;
  }

  async createUser(input: { username: string; password: string; role?: Role; accessScope?: AccessScope }): Promise<User> {
    const username = input.username.trim();
    if (!/^[A-Za-z0-9_.-]{3,64}$/.test(username)) {
      throw new WhydahError("invalid_username", "Username must be 3–64 characters (letters, digits, . _ -)", { status: 400 });
    }
    if (input.password.length < 8) {
      throw new WhydahError("weak_password", "Password must be at least 8 characters", { status: 400 });
    }
    const existing = await this.db.raw.get<{ id: string }>(`SELECT id FROM users WHERE username = ?`, [username]);
    if (existing) throw new WhydahError("conflict", `User "${username}" already exists`, { status: 409 });
    const id = ulid();
    const now = Date.now();
    const hash = await hashPassword(input.password);
    await this.db.raw.run(
      `INSERT INTO users (id, username, password_hash, role, created_at, disabled, access_scope) VALUES (?, ?, ?, ?, ?, 0, ?)`,
      [id, username, hash, input.role ?? "admin", now, input.accessScope ?? ((input.role ?? "admin") === "admin" ? "full" : "limited")],
    );
    return {
      id,
      username,
      role: input.role ?? "admin",
      accessScope: input.accessScope ?? ((input.role ?? "admin") === "admin" ? "full" : "limited"),
      requestAutoApprove: false,
      requestAutoMonitor: true,
      requestAutoSearch: true,
      createdAt: now,
      lastLoginAt: null,
      disabled: false,
      apiKeyPrefix: null,
    };
  }

  /**
   * Pre-provisions a disabled account for a media-server user. The random
   * password is never returned, so the account can only be activated through
   * an admin-issued setup link.
   */
  async createInactiveUser(input: {
    suggestedUsername: string;
    role?: Role;
    accessScope?: AccessScope;
    requestAutoApprove?: boolean;
    requestAutoMonitor?: boolean;
    requestAutoSearch?: boolean;
  }): Promise<User> {
    const cleaned = input.suggestedUsername
      .normalize("NFKD")
      .replace(/[^A-Za-z0-9_.-]/g, "")
      .replace(/^[-_.]+|[-_.]+$/g, "")
      .slice(0, 48);
    const base = cleaned.length >= 3 ? cleaned : `user-${token(3).replace(/[^A-Za-z0-9]/g, "").slice(0, 4) || "new"}`;
    let username = base;
    for (let i = 2; await this.db.raw.get<{ id: string }>(`SELECT id FROM users WHERE username = ?`, [username]); i++) {
      const suffix = `-${i}`;
      username = `${base.slice(0, 64 - suffix.length)}${suffix}`;
    }
    const id = ulid();
    const now = Date.now();
    const hash = await hashPassword(token(24));
    const role = input.role ?? "user";
    const scope = input.accessScope ?? (role === "admin" ? "full" : "limited");
    await this.db.raw.run(
      `INSERT INTO users (id, username, password_hash, role, created_at, disabled, access_scope, request_auto_approve, request_auto_monitor, request_auto_search)
       VALUES (?, ?, ?, ?, ?, 1, ?, ?, ?, ?)`,
      [
        id,
        username,
        hash,
        role,
        now,
        scope,
        input.requestAutoApprove ? 1 : 0,
        input.requestAutoMonitor === false ? 0 : 1,
        input.requestAutoSearch === false ? 0 : 1,
      ],
    );
    return this.toUser((await this.db.raw.get<UserRow>(`SELECT * FROM users WHERE id = ?`, [id]))!);
  }

  /** Issues a single-use setup link; any previous unused link for the user is retired. */
  async createInvite(userId: string, createdBy: string, ttlDays = 7): Promise<{ token: string; expiresAt: number }> {
    const user = await this.db.raw.get<{ id: string }>(`SELECT id FROM users WHERE id = ?`, [userId]);
    if (!user) throw notFound("User");
    const now = Date.now();
    await this.db.raw.run(`UPDATE user_invites SET used_at = ? WHERE user_id = ? AND used_at IS NULL`, [now, userId]);
    const raw = token(32);
    const expiresAt = now + Math.max(1, Math.min(30, ttlDays)) * 86_400_000;
    await this.db.raw.run(
      `INSERT INTO user_invites (id, user_id, token_hash, expires_at, created_by, created_at) VALUES (?, ?, ?, ?, ?, ?)`,
      [ulid(), userId, sha256Hex(raw), expiresAt, createdBy, now],
    );
    await this.audit(createdBy, "user.invite.created", userId, { expiresAt });
    return { token: raw, expiresAt };
  }

  async inviteInfo(rawToken: string): Promise<{ valid: boolean; suggestedUsername?: string; expiresAt?: number }> {
    const row = await this.db.raw.get<{ expires_at: number; username: string }>(
      `SELECT i.expires_at, u.username FROM user_invites i JOIN users u ON u.id = i.user_id
       WHERE i.token_hash = ? AND i.used_at IS NULL`,
      [sha256Hex(rawToken)],
    );
    if (!row || Number(row.expires_at) <= Date.now()) return { valid: false };
    return { valid: true, suggestedUsername: row.username, expiresAt: Number(row.expires_at) };
  }

  /** Completes a setup link: the invitee picks their own username and password. */
  async acceptInvite(
    rawToken: string,
    input: { username: string; password: string },
    meta: { ip?: string; userAgent?: string } = {},
  ): Promise<{ token: string; csrfToken: string; user: User }> {
    const username = input.username.trim();
    if (!/^[A-Za-z0-9_.-]{3,64}$/.test(username)) {
      throw new WhydahError("invalid_username", "Username must be 3–64 characters (letters, digits, . _ -)", { status: 400 });
    }
    if (input.password.length < 8) throw new WhydahError("weak_password", "Password must be at least 8 characters", { status: 400 });
    const invite = await this.db.raw.get<{ id: string; user_id: string; expires_at: number }>(
      `SELECT id, user_id, expires_at FROM user_invites WHERE token_hash = ? AND used_at IS NULL`,
      [sha256Hex(rawToken)],
    );
    if (!invite || Number(invite.expires_at) <= Date.now()) throw unauthorized("This setup link is invalid or has expired");
    const taken = await this.db.raw.get<{ id: string }>(`SELECT id FROM users WHERE username = ? AND id != ?`, [username, invite.user_id]);
    if (taken) throw new WhydahError("conflict", `User "${username}" already exists`, { status: 409 });
    const hash = await hashPassword(input.password);
    const now = Date.now();
    await this.db.raw.transaction(async () => {
      const fresh = await this.db.raw.get<{ used_at: number | null; expires_at: number }>(
        `SELECT used_at, expires_at FROM user_invites WHERE id = ?`,
        [invite.id],
      );
      if (!fresh || fresh.used_at != null || Number(fresh.expires_at) <= Date.now()) {
        throw unauthorized("This setup link was already used or has expired");
      }
      await this.db.raw.run(`UPDATE user_invites SET used_at = ? WHERE id = ?`, [now, invite.id]);
      await this.db.raw.run(`UPDATE users SET username = ?, password_hash = ?, disabled = 0, last_login_at = ? WHERE id = ?`, [
        username,
        hash,
        now,
        invite.user_id,
      ]);
    });
    await this.audit(invite.user_id, "user.invite.accepted", username, { ip: meta.ip });
    return this.createSession(invite.user_id, meta);
  }

  async login(username: string, password: string, meta: { ip?: string; userAgent?: string } = {}): Promise<{ token: string; csrfToken: string; user: User }> {
    const row = await this.db.raw.get<UserRow>(`SELECT * FROM users WHERE username = ?`, [username]);
    // PostgreSQL returns integer columns as strings; normalize before checks.
    if (!row || Number(row.disabled) !== 0) {
      this.opts.logger?.warn({ username, found: !!row, disabled: row?.disabled }, "login: user missing or disabled");
      throw unauthorized("Invalid username or password");
    }
    const ok = await verifyPassword(row.password_hash, password).catch((err) => {
      this.opts.logger?.error({ err, username, hashPrefix: row.password_hash.slice(0, 10) }, "login: password verification threw");
      return false;
    });
    if (!ok) {
      this.opts.logger?.warn({ username, hashPrefix: row.password_hash.slice(0, 10) }, "login: password mismatch");
      await this.audit(row.id, "auth.login.failed", username, { ip: meta.ip });
      throw unauthorized("Invalid username or password");
    }
    return this.createSession(row.id, meta);
  }

  /** Creates a session for an already-authenticated user (OIDC, trusted SSO). */
  async createSession(userId: string, meta: { ip?: string; userAgent?: string } = {}): Promise<{ token: string; csrfToken: string; user: User }> {
    const row = await this.db.raw.get<UserRow>(`SELECT * FROM users WHERE id = ?`, [userId]);
    if (!row || Number(row.disabled) !== 0) throw unauthorized("Account is disabled");
    const tokenValue = token(32);
    const csrfToken = token(24);
    const now = Date.now();
    const expiresAt = now + this.opts.sessionIdleMinutes * 60_000;
    await this.db.raw.run(
      `INSERT INTO sessions (id, user_id, token_hash, csrf_token, created_at, expires_at, last_seen_at, ip, user_agent)
       VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?)`,
      [ulid(), row.id, sha256Hex(tokenValue), csrfToken, now, expiresAt, now, meta.ip ?? null, meta.userAgent ?? null],
    );
    await this.db.raw.run(`UPDATE users SET last_login_at = ? WHERE id = ?`, [now, row.id]);
    await this.audit(row.id, "auth.login", row.username, { ip: meta.ip });
    await this.opts.events?.emit("auth.login", { userId: row.id, ip: meta.ip });
    return { token: tokenValue, csrfToken, user: this.toUser(row) };
  }

  async loginOidc(
    input: { issuer: string; subject: string; username?: string; email?: string; role?: Role },
    meta: { ip?: string; userAgent?: string } = {},
  ): Promise<{ token: string; csrfToken: string; user: User }> {
    const identity = await this.db.raw.get<{ user_id: string }>(
      `SELECT user_id FROM oidc_identities WHERE issuer = ? AND subject = ?`,
      [input.issuer, input.subject],
    );
    const now = Date.now();
    if (identity) {
      await this.db.raw.run(`UPDATE oidc_identities SET last_login_at = ?, email = COALESCE(?, email) WHERE issuer = ? AND subject = ?`, [
        now,
        input.email ?? null,
        input.issuer,
        input.subject,
      ]);
      return this.createSession(identity.user_id, meta);
    }

    const base = (input.username || input.email?.split("@")[0] || "sso")
      .replace(/[^A-Za-z0-9_.-]/g, "")
      .slice(0, 48) || "sso";
    let username = base;
    for (let i = 2; await this.db.raw.get<{ id: string }>(`SELECT id FROM users WHERE username = ?`, [username]); i++) {
      username = `${base}-${i}`;
    }
    const id = ulid();
    const hash = await hashPassword(token(24));
    const role = input.role ?? "user";
    await this.db.raw.transaction(async () => {
      await this.db.raw.run(
        `INSERT INTO users (id, username, password_hash, role, created_at, disabled, access_scope) VALUES (?, ?, ?, ?, ?, 0, ?)`,
        [id, username, hash, role, now, role === "admin" ? "full" : "limited"],
      );
      await this.db.raw.run(
        `INSERT INTO oidc_identities (id, user_id, issuer, subject, email, created_at, last_login_at) VALUES (?, ?, ?, ?, ?, ?, ?)`,
        [ulid(), id, input.issuer, input.subject, input.email ?? null, now, now],
      );
    });
    await this.audit(id, "auth.oidc.created", username, { issuer: input.issuer });
    return this.createSession(id, meta);
  }

  async validateSession(sessionToken: string): Promise<AuthContext | null> {
    const hash = sha256Hex(sessionToken);
    const row = await this.db.raw.get<{ id: string; user_id: string; expires_at: number; created_at: number; csrf_token: string }>(
      `SELECT id, user_id, expires_at, created_at, csrf_token FROM sessions WHERE token_hash = ?`,
      [hash],
    );
    if (!row) return null;
    const now = Date.now();
    const absoluteExpiry = row.created_at + this.opts.sessionAbsoluteDays * 86_400_000;
    if (row.expires_at < now || absoluteExpiry < now) {
      await this.db.raw.run(`DELETE FROM sessions WHERE id = ?`, [row.id]);
      return null;
    }
    const user = await this.db.raw.get<UserRow>(`SELECT * FROM users WHERE id = ?`, [row.user_id]);
    if (!user || Number(user.disabled) !== 0) return null;
    // Sliding idle expiry, written at most once a minute.
    if (row.expires_at - now < this.opts.sessionIdleMinutes * 60_000 - 60_000) {
      await this.db.raw.run(`UPDATE sessions SET expires_at = ?, last_seen_at = ? WHERE id = ?`, [
        now + this.opts.sessionIdleMinutes * 60_000,
        now,
        row.id,
      ]);
    }
    return { userId: user.id, username: user.username, role: user.role, accessScope: user.access_scope ?? "full", via: "session" };
  }

  async sessionCsrf(sessionToken: string): Promise<string | null> {
    const row = await this.db.raw.get<{ csrf_token: string }>(
      `SELECT csrf_token FROM sessions WHERE token_hash = ?`,
      [sha256Hex(sessionToken)],
    );
    return row?.csrf_token ?? null;
  }

  async logout(sessionToken: string): Promise<void> {
    await this.db.raw.run(`DELETE FROM sessions WHERE token_hash = ?`, [sha256Hex(sessionToken)]);
  }

  async validateApiKey(key: string): Promise<AuthContext | null> {
    const prefix = key.slice(0, 10);
    const row = await this.db.raw.get<UserRow>(`SELECT * FROM users WHERE api_key_prefix = ? AND disabled = 0`, [prefix]);
    if (!row || !row.api_key_hash) return null;
    const hash = sha256Hex(key);
    if (!safeEqual(hash, row.api_key_hash)) return null;
    return { userId: row.id, username: row.username, role: row.role, accessScope: row.access_scope, via: "apiKey" };
  }

  /** Issues a new API key; the plaintext is returned exactly once. */
  async createApiKey(userId: string): Promise<string> {
    const user = await this.db.raw.get<{ id: string }>(`SELECT id FROM users WHERE id = ?`, [userId]);
    if (!user) throw notFound("User");
    const key = `why_${token(24)}`;
    await this.db.raw.run(`UPDATE users SET api_key_hash = ?, api_key_prefix = ? WHERE id = ?`, [
      sha256Hex(key),
      key.slice(0, 10),
      userId,
    ]);
    await this.audit(userId, "auth.apikey.created", userId);
    return key;
  }

  async revokeApiKey(userId: string): Promise<void> {
    await this.db.raw.run(`UPDATE users SET api_key_hash = NULL, api_key_prefix = NULL WHERE id = ?`, [userId]);
    await this.audit(userId, "auth.apikey.revoked", userId);
  }

  async changePassword(userId: string, currentPassword: string, newPassword: string): Promise<void> {
    const row = await this.db.raw.get<UserRow>(`SELECT * FROM users WHERE id = ?`, [userId]);
    if (!row) throw notFound("User");
    const ok = await verifyPassword(row.password_hash, currentPassword).catch(() => false);
    if (!ok) throw unauthorized("Current password is incorrect");
    if (newPassword.length < 8) throw new WhydahError("weak_password", "Password must be at least 8 characters", { status: 400 });
    const hash = await hashPassword(newPassword);
    await this.db.raw.run(`UPDATE users SET password_hash = ? WHERE id = ?`, [hash, userId]);
    // Invalidate other sessions after a password change.
    await this.db.raw.run(`DELETE FROM sessions WHERE user_id = ?`, [userId]);
    await this.audit(userId, "auth.password.changed", userId);
  }

  async listUsers(): Promise<User[]> {
    const rows = await this.db.raw.all<UserRow>(
      `SELECT u.*,
         (SELECT MIN(i.expires_at) FROM user_invites i WHERE i.user_id = u.id AND i.used_at IS NULL AND i.expires_at > ?) AS invite_expires_at
       FROM users u ORDER BY u.created_at`,
      [Date.now()],
    );
    return rows.map((r) => this.toUser(r));
  }

  async updateUser(
    userId: string,
    patch: {
      role?: Role;
      disabled?: boolean;
      accessScope?: AccessScope;
      requestAutoApprove?: boolean;
      requestAutoMonitor?: boolean;
      requestAutoSearch?: boolean;
    },
  ): Promise<User> {
    const row = await this.db.raw.get<UserRow>(`SELECT * FROM users WHERE id = ?`, [userId]);
    if (!row) throw notFound("User");
    if (patch.role) await this.db.raw.run(`UPDATE users SET role = ? WHERE id = ?`, [patch.role, userId]);
    if (patch.accessScope) await this.db.raw.run(`UPDATE users SET access_scope = ? WHERE id = ?`, [patch.accessScope, userId]);
    if (patch.requestAutoApprove !== undefined) await this.db.raw.run(`UPDATE users SET request_auto_approve = ? WHERE id = ?`, [patch.requestAutoApprove ? 1 : 0, userId]);
    if (patch.requestAutoMonitor !== undefined) await this.db.raw.run(`UPDATE users SET request_auto_monitor = ? WHERE id = ?`, [patch.requestAutoMonitor ? 1 : 0, userId]);
    if (patch.requestAutoSearch !== undefined) await this.db.raw.run(`UPDATE users SET request_auto_search = ? WHERE id = ?`, [patch.requestAutoSearch ? 1 : 0, userId]);
    if (patch.disabled !== undefined) {
      await this.db.raw.run(`UPDATE users SET disabled = ? WHERE id = ?`, [patch.disabled ? 1 : 0, userId]);
      if (patch.disabled) await this.db.raw.run(`DELETE FROM sessions WHERE user_id = ?`, [userId]);
    }
    const updated = await this.db.raw.get<UserRow>(`SELECT * FROM users WHERE id = ?`, [userId]);
    return this.toUser(updated!);
  }

  async deleteUser(actorId: string, userId: string): Promise<void> {
    if (actorId === userId) throw new WhydahError("self_delete", "You cannot delete your own account", { status: 400 });
    const admins = await this.db.raw.get<{ n: number }>(`SELECT COUNT(*) AS n FROM users WHERE role = 'admin' AND disabled = 0`);
    const target = await this.db.raw.get<UserRow>(`SELECT * FROM users WHERE id = ?`, [userId]);
    if (!target) throw notFound("User");
    if (target.role === "admin" && (admins?.n ?? 0) <= 1) {
      throw new WhydahError("last_admin", "Cannot delete the last administrator", { status: 400 });
    }
    await this.db.raw.run(`DELETE FROM sessions WHERE user_id = ?`, [userId]);
    await this.db.raw.run(`DELETE FROM user_invites WHERE user_id = ?`, [userId]);
    await this.db.raw.run(`DELETE FROM user_media_identities WHERE user_id = ?`, [userId]);
    // Playback mappings are JSON blobs; drop entries that pointed at this user.
    const connections = await this.db.raw.all<{ id: string; user_map_json: string | null }>(
      `SELECT id, user_map_json FROM media_server_connections WHERE user_map_json IS NOT NULL`,
    );
    for (const connection of connections) {
      try {
        const mapping = JSON.parse(connection.user_map_json ?? "{}") as Record<string, string>;
        const filtered = Object.fromEntries(Object.entries(mapping).filter(([, owner]) => owner !== userId));
        if (Object.keys(filtered).length !== Object.keys(mapping).length) {
          await this.db.raw.run(`UPDATE media_server_connections SET user_map_json = ? WHERE id = ?`, [JSON.stringify(filtered), connection.id]);
        }
      } catch {
        /* leave an unreadable mapping untouched */
      }
    }
    await this.db.raw.run(`DELETE FROM users WHERE id = ?`, [userId]);
    await this.audit(actorId, "user.deleted", userId);
  }

  requireRole(ctx: AuthContext | null, minimum: Role): AuthContext {
    if (!ctx) {
      if (this.opts.disableAuth) return { userId: "system", username: "system", role: "admin", accessScope: "full", via: "apiKey" };
      throw unauthorized();
    }
    if (ROLE_RANK[ctx.role] < ROLE_RANK[minimum]) throw forbidden();
    return ctx;
  }

  async audit(userId: string | null, action: string, target?: string, detail?: unknown, ip?: string): Promise<void> {
    await this.db.raw
      .run(`INSERT INTO audit_log (id, at, user_id, action, target, detail, ip) VALUES (?, ?, ?, ?, ?, ?, ?)`, [
        ulid(),
        Date.now(),
        userId,
        action,
        target ?? null,
        detail ? JSON.stringify(detail) : null,
        ip ?? null,
      ])
      .catch(() => undefined);
  }

  private toUser(row: UserRow): User {
    return {
      id: row.id,
      username: row.username,
      role: row.role,
      accessScope: row.access_scope ?? "full",
      requestAutoApprove: Number(row.request_auto_approve) !== 0,
      requestAutoMonitor: Number(row.request_auto_monitor) !== 0,
      requestAutoSearch: Number(row.request_auto_search) !== 0,
      createdAt: row.created_at,
      lastLoginAt: row.last_login_at,
      disabled: Number(row.disabled) !== 0,
      apiKeyPrefix: row.api_key_prefix,
      invitePending: row.invite_expires_at != null,
      inviteExpiresAt: row.invite_expires_at != null ? Number(row.invite_expires_at) : null,
    };
  }
}
