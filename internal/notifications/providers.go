// Package notifications ports packages/core/src/notifications: provider
// adapters (Discord, Telegram, Pushover, Webhook, Email) and the notification
// service that stores encrypted provider settings and rules.
package notifications

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/httpclient"
)

// Message is the content sent to notification providers.
type Message struct {
	Title   string  `json:"title"`
	Message string  `json:"message"`
	Level   string  `json:"level,omitempty"`
	URL     *string `json:"url,omitempty"`
}

// Provider is a notification provider adapter.
type Provider interface {
	ID() string
	Version() string
	Label() string
	Kind() string
	Send(ctx context.Context, settings map[string]any, message Message) error
}

func settingsString(settings map[string]any, key string) string {
	if settings == nil {
		return ""
	}
	value, ok := settings[key]
	if !ok || value == nil {
		return ""
	}
	if str, ok := value.(string); ok {
		return str
	}
	return fmt.Sprint(value)
}

func retriesOne() *int {
	value := 1
	return &value
}

func defaultHTTPError(err error) error {
	if err == nil {
		return nil
	}
	return err
}

// DiscordProvider sends embeds to a Discord webhook.
type DiscordProvider struct{}

func (p *DiscordProvider) ID() string      { return "discord" }
func (p *DiscordProvider) Version() string { return "1.0.0" }
func (p *DiscordProvider) Label() string   { return "Discord" }
func (p *DiscordProvider) Kind() string    { return "discord" }
func (p *DiscordProvider) Send(ctx context.Context, settings map[string]any, message Message) error {
	webhook := settingsString(settings, "webhookUrl")
	if webhook == "" {
		return errors.New("Discord webhook URL is not configured")
	}
	colors := map[string]int{"info": 0x3b82f6, "success": 0x22c55e, "warning": 0xf59e0b, "error": 0xef4444}
	color, ok := colors[message.Level]
	if !ok {
		color = colors["info"]
	}
	discordUserID := regexp.MustCompile(`\D`).ReplaceAllString(settingsString(settings, "discordUserId"), "")
	embed := map[string]any{"title": message.Title, "description": message.Message, "color": color}
	if message.URL != nil {
		embed["url"] = *message.URL
	}
	body := map[string]any{"embeds": []any{embed}}
	if discordUserID != "" {
		body["content"] = "<@" + discordUserID + ">"
	}
	_, err := httpclient.Request(ctx, webhook, httpclient.Options{Method: http.MethodPost, Body: body, Retries: retriesOne()})
	return defaultHTTPError(err)
}

// TelegramProvider sends Markdown messages through the Telegram Bot API.
type TelegramProvider struct{}

func (p *TelegramProvider) ID() string      { return "telegram" }
func (p *TelegramProvider) Version() string { return "1.0.0" }
func (p *TelegramProvider) Label() string   { return "Telegram" }
func (p *TelegramProvider) Kind() string    { return "telegram" }
func (p *TelegramProvider) Send(ctx context.Context, settings map[string]any, message Message) error {
	token := settingsString(settings, "botToken")
	chatID := settingsString(settings, "chatId")
	if token == "" || chatID == "" {
		return errors.New("Telegram bot token and chat id are required")
	}
	target := "https://api.telegram.org/bot" + token + "/sendMessage"
	_, err := httpclient.Request(ctx, target, httpclient.Options{
		Method:  http.MethodPost,
		Body:    map[string]any{"chat_id": chatID, "text": "*" + message.Title + "*\n" + message.Message, "parse_mode": "Markdown"},
		Retries: retriesOne(),
	})
	return defaultHTTPError(err)
}

// PushoverProvider sends form-encoded Pushover notifications.
type PushoverProvider struct{}

func (p *PushoverProvider) ID() string      { return "pushover" }
func (p *PushoverProvider) Version() string { return "1.0.0" }
func (p *PushoverProvider) Label() string   { return "Pushover" }
func (p *PushoverProvider) Kind() string    { return "pushover" }
func (p *PushoverProvider) Send(ctx context.Context, settings map[string]any, message Message) error {
	token := settingsString(settings, "appToken")
	user := settingsString(settings, "userKey")
	if token == "" || user == "" {
		return errors.New("Pushover app token and user key are required")
	}
	priority := 0
	if message.Level == "error" {
		priority = 1
	}
	values := url.Values{}
	values.Set("token", token)
	values.Set("user", user)
	values.Set("title", message.Title)
	values.Set("message", message.Message)
	values.Set("priority", fmt.Sprint(priority))
	_, err := httpclient.Request(ctx, "https://api.pushover.net/1/messages.json", httpclient.Options{
		Method: http.MethodPost, BodyType: "form", Body: values, Retries: retriesOne(),
	})
	return defaultHTTPError(err)
}

// WebhookProvider POSTs the JSON message, optionally HMAC-signed.
type WebhookProvider struct{}

func (p *WebhookProvider) ID() string      { return "webhook" }
func (p *WebhookProvider) Version() string { return "1.0.0" }
func (p *WebhookProvider) Label() string   { return "Webhook" }
func (p *WebhookProvider) Kind() string    { return "webhook" }
func (p *WebhookProvider) Send(ctx context.Context, settings map[string]any, message Message) error {
	target := settingsString(settings, "url")
	if target == "" {
		return errors.New("Webhook URL is not configured")
	}
	headers := map[string]string{}
	if secret := settingsString(settings, "secret"); secret != "" {
		payload, err := json.Marshal(message)
		if err != nil {
			return err
		}
		mac := hmac.New(sha256.New, []byte(secret))
		_, _ = mac.Write(payload)
		headers["x-whydah-signature"] = hex.EncodeToString(mac.Sum(nil))
	}
	_, err := httpclient.Request(ctx, target, httpclient.Options{Method: http.MethodPost, Body: message, Headers: headers, Retries: retriesOne()})
	return defaultHTTPError(err)
}

// EmailProvider POSTs to an SMTP relay URL.
type EmailProvider struct{}

func (p *EmailProvider) ID() string      { return "email" }
func (p *EmailProvider) Version() string { return "1.0.0" }
func (p *EmailProvider) Label() string   { return "Email (SMTP)" }
func (p *EmailProvider) Kind() string    { return "email" }
func (p *EmailProvider) Send(ctx context.Context, settings map[string]any, message Message) error {
	relay := settingsString(settings, "smtpRelayUrl")
	if relay == "" {
		return errors.New("Email notifications require an SMTP relay URL")
	}
	body := map[string]any{"subject": message.Title, "text": message.Message}
	if to, ok := settings["to"]; ok && to != nil {
		body["to"] = to
	}
	headers := map[string]string{}
	if smtpKey := settingsString(settings, "smtpKey"); smtpKey != "" {
		headers["authorization"] = "Bearer " + smtpKey
	}
	_, err := httpclient.Request(ctx, relay, httpclient.Options{Method: http.MethodPost, Body: body, Headers: headers, Retries: retriesOne()})
	return defaultHTTPError(err)
}

// DefaultProviders returns the built-in provider catalogue.
func DefaultProviders() []Provider {
	return []Provider{
		&DiscordProvider{}, &TelegramProvider{}, &PushoverProvider{}, &WebhookProvider{}, &EmailProvider{},
	}
}

var _ = strings.TrimSpace
var _ = time.Second
