import { describe, expect, it } from "vitest";
import { createSqliteDb } from "../src/db/sqlite.js";
import { migrate } from "../src/db/migrate.js";
import { AuthService } from "../src/auth/service.js";

const dir = new URL("../drizzle", import.meta.url).pathname.replace(/^\/([A-Za-z]:)/, "$1");

async function setup() {
  const db = createSqliteDb(":memory:");
  await migrate(db, dir);
  const auth = new AuthService({ db, sessionIdleMinutes: 60, sessionAbsoluteDays: 7 });
  return { db, auth };
}

describe("user provisioning invites", () => {
  it("creates a disabled account that can only be activated through its setup link", async () => {
    const { db, auth } = await setup();
    const user = await auth.createInactiveUser({ suggestedUsername: "Alice Example", role: "user", accessScope: "limited" });
    expect(user.disabled).toBe(true);
    expect(user.username).toBe("AliceExample");
    await expect(auth.login("AliceExample", "anything")).rejects.toThrow(/Invalid username or password/);

    const { token } = await auth.createInvite(user.id, "admin");
    const info = await auth.inviteInfo(token);
    expect(info).toMatchObject({ valid: true, suggestedUsername: "AliceExample" });
    expect((await auth.listUsers())[0]?.invitePending).toBe(true);

    const session = await auth.acceptInvite(token, { username: "alice", password: "supersecret" });
    expect(session.user.username).toBe("alice");
    expect(session.user.disabled).toBe(false);
    expect(await auth.inviteInfo(token)).toEqual({ valid: false });
    await expect(auth.acceptInvite(token, { username: "other", password: "supersecret" })).rejects.toThrow(/invalid or has expired/);

    const login = await auth.login("alice", "supersecret");
    expect(login.user.role).toBe("user");
    expect(login.user.accessScope).toBe("limited");
    expect((await auth.listUsers())[0]?.invitePending).toBe(false);
    await db.close();
  });

  it("rejects expired and taken usernames", async () => {
    const { db, auth } = await setup();
    await auth.createUser({ username: "taken", password: "password123", role: "user" });
    const user = await auth.createInactiveUser({ suggestedUsername: "bob" });
    const { token } = await auth.createInvite(user.id, "admin");
    await expect(auth.acceptInvite(token, { username: "taken", password: "password123" })).rejects.toThrow(/already exists/);

    await db.raw.run(`UPDATE user_invites SET expires_at = ? WHERE user_id = ?`, [Date.now() - 1_000, user.id]);
    expect(await auth.inviteInfo(token)).toEqual({ valid: false });
    await expect(auth.acceptInvite(token, { username: "bob2", password: "password123" })).rejects.toThrow(/invalid or has expired/);
    await db.close();
  });

  it("retires the previous link when a new one is issued", async () => {
    const { db, auth } = await setup();
    const user = await auth.createInactiveUser({ suggestedUsername: "carol" });
    const first = await auth.createInvite(user.id, "admin");
    const second = await auth.createInvite(user.id, "admin");
    expect(await auth.inviteInfo(first.token)).toEqual({ valid: false });
    await expect(auth.acceptInvite(first.token, { username: "carol", password: "password123" })).rejects.toThrow();
    const session = await auth.acceptInvite(second.token, { username: "carol", password: "password123" });
    expect(session.user.username).toBe("carol");
    await db.close();
  });

  it("removes invites, identities and playback mappings when a user is deleted", async () => {
    const { db, auth } = await setup();
    const admin = await auth.createUser({ username: "admin", password: "password123", role: "admin" });
    const user = await auth.createInactiveUser({ suggestedUsername: "dave" });
    await auth.createInvite(user.id, admin.id);
    await db.raw.run(
      `INSERT INTO user_media_identities (id, user_id, connection_id, provider, provider_user_id, username, created_at) VALUES (?, ?, 'c1', 'emby', 'u1', 'dave', ?)`,
      ["identity-1", user.id, Date.now()],
    );
    await db.raw.run(
      `INSERT INTO media_server_connections (id, provider, name, url, user_map_json, created_at) VALUES ('c1', 'emby', 'Emby', 'http://emby', ?, ?)`,
      [JSON.stringify({ dave: user.id, u1: user.id, keep: admin.id }), Date.now()],
    );
    await auth.deleteUser(admin.id, user.id);
    expect(await db.raw.get(`SELECT * FROM user_invites WHERE user_id = ?`, [user.id])).toBeUndefined();
    expect(await db.raw.get(`SELECT * FROM user_media_identities WHERE user_id = ?`, [user.id])).toBeUndefined();
    const mapping = await db.raw.get<{ user_map_json: string }>(`SELECT user_map_json FROM media_server_connections WHERE id = 'c1'`);
    expect(JSON.parse(mapping!.user_map_json)).toEqual({ keep: admin.id });
    await db.close();
  });
});
