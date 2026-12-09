#!/usr/bin/env node
import { createDb } from "@whydah/core";
import { loadConfig } from "./config.js";

/**
 * Admin CLI used inside the container:
 *   node server/index.js reset-password <user> <password>
 *   node server/index.js verify-password <hash> <password>
 * Reads the same environment as the app.
 */
const [command, ...args] = process.argv.slice(2);

async function main(): Promise<void> {
  const config = loadConfig();
  const db = await createDb(config.db);
  try {
    if (command === "reset-password") {
      const [username, password] = args;
      if (!username || !password || password.length < 8) {
        console.error("usage: reset-password <username> <password (min 8 chars)>");
        process.exit(2);
      }
      const { hashPassword } = await import("@whydah/core");
      const hash = await hashPassword(password);
      const row = await db.raw.get<{ id: string }>(`SELECT id FROM users WHERE username = ?`, [username]);
      if (!row) {
        console.error(`No user named ${username}`);
        process.exit(1);
      }
      await db.raw.run(`UPDATE users SET password_hash = ?, disabled = 0 WHERE id = ?`, [hash, row.id]);
      await db.raw.run(`DELETE FROM sessions WHERE user_id = ?`, [row.id]);
      console.log(`Password reset for ${username}; sessions revoked.`);
      return;
    }
    if (command === "verify-password") {
      const [hash, password] = args;
      const { verifyPassword } = await import("@whydah/core");
      console.log("verify:", await verifyPassword(hash!, password!));
      return;
    }
    console.error("usage: whydah-cli <reset-password|verify-password> ...");
    process.exit(2);
  } finally {
    await db.close();
  }
}

void main();
