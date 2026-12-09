import type { Db } from "../db/index.js";
import type { Logger } from "../lib/logger.js";
import { ulid } from "../lib/ids.js";
import type { SecretBox } from "../lib/crypto.js";
import { badRequest } from "../lib/errors.js";
import type { ProviderRegistry } from "../providers/registry.js";
import type { NotificationMessage, NotificationProviderAdapter } from "./providers.js";

/** Notification rules: trigger type + optional condition → providers. */
export class NotificationService {
  constructor(
    private readonly deps: {
      db: Db;
      logger: Logger;
      secrets: SecretBox;
      registry: ProviderRegistry<NotificationProviderAdapter>;
    },
  ) {}

  async list(): Promise<Record<string, unknown>[]> {
    const rows = await this.deps.db.raw.all<Record<string, unknown>>(`SELECT * FROM notification_providers WHERE user_id IS NULL ORDER BY name`);
    return rows.map((r) => ({
      id: r.id,
      kind: r.kind,
      name: r.name,
      enabled: !!r.enabled,
      // Secrets are never returned; only whether they exist.
      hasSettings: !!r.settings_enc,
    }));
  }

  private mapUserChannel(r: Record<string, unknown>): Record<string, unknown> {
    return {
      id: r.id,
      kind: r.kind,
      name: r.name,
      enabled: !!r.enabled,
      hasSettings: !!r.settings_enc,
    };
  }

  async listForUser(userId: string): Promise<Record<string, unknown>[]> {
    const rows = await this.deps.db.raw.all<Record<string, unknown>>(
      `SELECT * FROM notification_providers WHERE user_id = ? ORDER BY name`,
      [userId],
    );
    return rows.map((row) => this.mapUserChannel(row));
  }

  async saveForUser(
    userId: string,
    input: { kind: string; name?: string; settings: Record<string, unknown>; enabled?: boolean },
  ): Promise<{ id: string }> {
    if (input.kind !== "discord") throw badRequest("Only Discord webhooks are supported for personal notifications");
    const webhookUrl = String(input.settings?.webhookUrl ?? "").trim();
    let parsed: URL;
    try {
      parsed = new URL(webhookUrl);
    } catch {
      throw badRequest("Enter a valid Discord webhook URL");
    }
    const allowedHosts = new Set(["discord.com", "discordapp.com", "ptb.discord.com", "canary.discord.com"]);
    if (parsed.protocol !== "https:" || !allowedHosts.has(parsed.hostname.toLowerCase()) || !parsed.pathname.startsWith("/api/webhooks/")) {
      throw badRequest("Personal notifications require a Discord webhook URL (https://discord.com/api/webhooks/…)");
    }
    const discordUserId = String(input.settings?.discordUserId ?? "").replace(/\D/g, "");
    if (discordUserId && !/^\d{5,25}$/.test(discordUserId)) throw badRequest("Discord user ID must be numeric");
    const existing = await this.deps.db.raw.get<{ id: string }>(
      `SELECT id FROM notification_providers WHERE user_id = ? AND kind = 'discord' ORDER BY id LIMIT 1`,
      [userId],
    );
    const id = existing?.id ?? ulid();
    const encrypted = this.deps.secrets.encryptJson({
      webhookUrl,
      discordUserId: discordUserId || undefined,
    });
    await this.deps.db.raw.run(
      `INSERT INTO notification_providers (id, user_id, kind, name, settings_enc, enabled) VALUES (?, ?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET user_id = excluded.user_id, kind = excluded.kind, name = excluded.name,
         settings_enc = excluded.settings_enc, enabled = excluded.enabled`,
      [id, userId, "discord", input.name?.trim() || "Discord", encrypted, input.enabled === false ? 0 : 1],
    );
    return { id };
  }

  async deleteForUser(userId: string, id: string): Promise<void> {
    await this.deps.db.raw.run(`DELETE FROM notification_providers WHERE id = ? AND user_id = ?`, [id, userId]);
  }

  async testForUser(userId: string, id: string): Promise<{ ok: boolean; error?: string }> {
    try {
      const row = await this.deps.db.raw.get<{ id: string }>(
        `SELECT id FROM notification_providers WHERE id = ? AND user_id = ?`,
        [id, userId],
      );
      if (!row) throw new Error("Notification channel not found");
      await this.deliver([id], { title: "Whydah test notification", message: "Your Discord notifications are working.", level: "success" }, userId);
      return { ok: true };
    } catch (err) {
      return { ok: false, error: (err as Error).message };
    }
  }

  async save(input: { id?: string; kind: string; name: string; settings: Record<string, unknown>; enabled?: boolean }): Promise<{ id: string }> {
    const id = input.id ?? ulid();
    const encrypted = this.deps.secrets.encryptJson(input.settings);
    await this.deps.db.raw.run(
      `INSERT INTO notification_providers (id, kind, name, settings_enc, enabled) VALUES (?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET kind = excluded.kind, name = excluded.name, settings_enc = COALESCE(excluded.settings_enc, notification_providers.settings_enc), enabled = excluded.enabled`,
      [id, input.kind, input.name, encrypted, input.enabled === false ? 0 : 1],
    );
    return { id };
  }

  async delete(id: string): Promise<void> {
    await this.deps.db.raw.run(`DELETE FROM notification_providers WHERE id = ? AND user_id IS NULL`, [id]);
  }

  async test(id: string): Promise<{ ok: boolean; error?: string }> {
    try {
      await this.dispatch([id], { title: "Whydah test notification", message: "If you can read this, notifications are working.", level: "success" });
      return { ok: true };
    } catch (err) {
      return { ok: false, error: (err as Error).message };
    }
  }

  async rules(): Promise<Record<string, unknown>[]> {
    return this.deps.db.raw.all(`SELECT * FROM notification_rules ORDER BY name`);
  }

  async saveRule(input: { id?: string; name: string; triggerType: string; providerIds: string[]; enabled?: boolean }): Promise<{ id: string }> {
    const id = input.id ?? ulid();
    await this.deps.db.raw.run(
      `INSERT INTO notification_rules (id, name, trigger_type, provider_ids, enabled) VALUES (?, ?, ?, ?, ?)
       ON CONFLICT(id) DO UPDATE SET name = excluded.name, trigger_type = excluded.trigger_type, provider_ids = excluded.provider_ids, enabled = excluded.enabled`,
      [id, input.name, input.triggerType, JSON.stringify(input.providerIds), input.enabled === false ? 0 : 1],
    );
    return { id };
  }

  async deleteRule(id: string): Promise<void> {
    await this.deps.db.raw.run(`DELETE FROM notification_rules WHERE id = ?`, [id]);
  }

  /** Sends to every global provider configured for a trigger type. */
  async notifyTrigger(triggerType: string, message: NotificationMessage): Promise<void> {
    const rules = await this.deps.db.raw.all<{ provider_ids: string }>(
      `SELECT provider_ids FROM notification_rules WHERE enabled = 1 AND trigger_type = ?`,
      [triggerType],
    );
    const ids = [...new Set(rules.flatMap((r) => JSON.parse(r.provider_ids) as string[]))];
    if (ids.length === 0) return;
    await this.dispatch(ids, message).catch((err) => this.deps.logger.warn({ err, triggerType }, "notification delivery failed"));
  }

  /** Sends a message to one user's enabled personal channels. */
  async notifyUser(userId: string, message: NotificationMessage): Promise<void> {
    const rows = await this.deps.db.raw.all<{ id: string }>(
      `SELECT id FROM notification_providers WHERE user_id = ? AND enabled = 1`,
      [userId],
    );
    if (rows.length === 0) return;
    await this.deliver(rows.map((row) => row.id), message, userId).catch((err) =>
      this.deps.logger.warn({ err, userId }, "personal notification delivery failed"),
    );
  }

  async dispatch(providerIds: string[], message: NotificationMessage): Promise<void> {
    await this.deliver(providerIds, message, null);
  }

  private async deliver(providerIds: string[], message: NotificationMessage, ownerUserId: string | null): Promise<void> {
    for (const id of providerIds) {
      const row = ownerUserId
        ? await this.deps.db.raw.get<{ kind: string; settings_enc: string | null; enabled: number; name: string }>(
            `SELECT kind, settings_enc, enabled, name FROM notification_providers WHERE id = ? AND user_id = ?`,
            [id, ownerUserId],
          )
        : await this.deps.db.raw.get<{ kind: string; settings_enc: string | null; enabled: number; name: string }>(
            `SELECT kind, settings_enc, enabled, name FROM notification_providers WHERE id = ? AND user_id IS NULL`,
            [id],
          );
      if (!row || !row.enabled) continue;
      const adapter = this.deps.registry.tryGet(row.kind);
      if (!adapter) {
        this.deps.logger.warn({ id, kind: row.kind }, "notification provider kind is not registered");
        continue;
      }
      const settings = this.deps.secrets.decryptJson<Record<string, unknown>>(row.settings_enc) ?? {};
      await adapter.send(settings, message);
    }
  }
}
