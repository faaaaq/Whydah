import { httpRequest } from "../lib/http.js";
import type { AdapterBase } from "../providers/registry.js";

/**
 * Notification providers (spec §25). Each adapter is registered by kind; rules
 * choose which providers fire for which trigger.
 */
export interface NotificationMessage {
  title: string;
  message: string;
  level?: "info" | "success" | "warning" | "error";
  url?: string;
}

export interface NotificationProviderAdapter extends AdapterBase {
  kind: string;
  send(settings: Record<string, unknown>, message: NotificationMessage): Promise<void>;
}

export class DiscordProvider implements NotificationProviderAdapter {
  id = "discord";
  version = "1.0.0";
  label = "Discord";
  kind = "discord";

  async send(settings: Record<string, unknown>, message: NotificationMessage): Promise<void> {
    const webhook = String(settings.webhookUrl ?? "");
    if (!webhook) throw new Error("Discord webhook URL is not configured");
    const color = { info: 0x3b82f6, success: 0x22c55e, warning: 0xf59e0b, error: 0xef4444 }[message.level ?? "info"];
    const discordUserId = String(settings.discordUserId ?? "").replace(/\D/g, "");
    await httpRequest(webhook, {
      method: "POST",
      body: {
        ...(discordUserId ? { content: `<@${discordUserId}>` } : {}),
        embeds: [{ title: message.title, description: message.message, color, url: message.url }],
      },
      retries: 1,
    });
  }
}

export class TelegramProvider implements NotificationProviderAdapter {
  id = "telegram";
  version = "1.0.0";
  label = "Telegram";
  kind = "telegram";

  async send(settings: Record<string, unknown>, message: NotificationMessage): Promise<void> {
    const token = String(settings.botToken ?? "");
    const chatId = String(settings.chatId ?? "");
    if (!token || !chatId) throw new Error("Telegram bot token and chat id are required");
    await httpRequest(`https://api.telegram.org/bot${token}/sendMessage`, {
      method: "POST",
      body: { chat_id: chatId, text: `*${message.title}*\n${message.message}`, parse_mode: "Markdown" },
      retries: 1,
    });
  }
}

export class PushoverProvider implements NotificationProviderAdapter {
  id = "pushover";
  version = "1.0.0";
  label = "Pushover";
  kind = "pushover";

  async send(settings: Record<string, unknown>, message: NotificationMessage): Promise<void> {
    const token = String(settings.appToken ?? "");
    const user = String(settings.userKey ?? "");
    if (!token || !user) throw new Error("Pushover app token and user key are required");
    await httpRequest("https://api.pushover.net/1/messages.json", {
      method: "POST",
      bodyType: "form",
      body: { token, user, title: message.title, message: message.message, priority: message.level === "error" ? 1 : 0 },
      retries: 1,
    });
  }
}

export class WebhookProvider implements NotificationProviderAdapter {
  id = "webhook";
  version = "1.0.0";
  label = "Webhook";
  kind = "webhook";

  async send(settings: Record<string, unknown>, message: NotificationMessage): Promise<void> {
    const url = String(settings.url ?? "");
    if (!url) throw new Error("Webhook URL is not configured");
    const headers: Record<string, string> = {};
    if (settings.secret) headers["x-whydah-signature"] = await sign(String(settings.secret), JSON.stringify(message));
    await httpRequest(url, { method: "POST", body: message, headers, retries: 1 });
  }
}

export class EmailProvider implements NotificationProviderAdapter {
  id = "email";
  version = "1.0.0";
  label = "Email (SMTP)";
  kind = "email";

  async send(settings: Record<string, unknown>, message: NotificationMessage): Promise<void> {
    // SMTP is configured on the server; this adapter hands the message to the
    // configured mailer through the SMTP relay URL when one is present.
    const relay = String(settings.smtpRelayUrl ?? "");
    if (!relay) throw new Error("Email notifications require an SMTP relay URL");
    await httpRequest(relay, {
      method: "POST",
      body: { to: settings.to, subject: message.title, text: message.message },
      headers: settings.smtpKey ? { authorization: `Bearer ${String(settings.smtpKey)}` } : {},
      retries: 1,
    });
  }
}

async function sign(secret: string, payload: string): Promise<string> {
  const { createHmac } = await import("node:crypto");
  return createHmac("sha256", secret).update(payload).digest("hex");
}
