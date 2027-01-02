package notifications

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"

	"github.com/faaaaq/whydah/internal/apierr"
	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
	"github.com/faaaaq/whydah/internal/providers"
	"github.com/faaaaq/whydah/internal/security/secretbox"
)

// Options configures the notification service.
type Options struct {
	DB       *db.Raw
	Logger   *slog.Logger
	Secrets  *secretbox.Box
	Registry *providers.Registry[Provider]
}

// Service stores notification providers/rules and delivers messages.
type Service struct {
	db       *db.Raw
	logger   *slog.Logger
	secrets  *secretbox.Box
	registry *providers.Registry[Provider]
}

// NewService creates a notification service. A nil registry gets the built-in
// providers registered.
func NewService(opts Options) *Service {
	registry := opts.Registry
	if registry == nil {
		registry = providers.NewRegistry[Provider]("notification", "1", opts.Logger)
		for _, provider := range DefaultProviders() {
			_ = registry.Register(provider)
		}
	}
	return &Service{db: opts.DB, logger: opts.Logger, secrets: opts.Secrets, registry: registry}
}

func providerRowMap(row map[string]any) map[string]any {
	hasSettings := false
	if value, ok := row["settings_enc"].(string); ok && value != "" {
		hasSettings = true
	}
	enabled := false
	switch v := row["enabled"].(type) {
	case int64:
		enabled = v != 0
	case bool:
		enabled = v
	case float64:
		enabled = v != 0
	}
	return map[string]any{
		"id": row["id"], "kind": row["kind"], "name": row["name"],
		"enabled": enabled, "hasSettings": hasSettings,
	}
}

func (s *Service) queryMaps(ctx context.Context, query string, args ...any) ([]map[string]any, error) {
	rows, err := s.db.Query(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	columns, err := rows.Columns()
	if err != nil {
		return nil, err
	}
	out := []map[string]any{}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			return nil, err
		}
		row := map[string]any{}
		for i, column := range columns {
			if bytes, ok := values[i].([]byte); ok {
				row[column] = string(bytes)
			} else {
				row[column] = values[i]
			}
		}
		out = append(out, row)
	}
	return out, rows.Err()
}

// List lists global providers.
func (s *Service) List(ctx context.Context) ([]map[string]any, error) {
	rows, err := s.queryMaps(ctx, `SELECT * FROM notification_providers WHERE user_id IS NULL ORDER BY name`)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, providerRowMap(row))
	}
	return out, nil
}

// ListForUser lists a user's personal channels.
func (s *Service) ListForUser(ctx context.Context, userID string) ([]map[string]any, error) {
	rows, err := s.queryMaps(ctx, `SELECT * FROM notification_providers WHERE user_id = ? ORDER BY name`, userID)
	if err != nil {
		return nil, err
	}
	out := make([]map[string]any, 0, len(rows))
	for _, row := range rows {
		out = append(out, providerRowMap(row))
	}
	return out, nil
}

var discordUserIDPattern = regexp.MustCompile(`^\d{5,25}$`)

// SaveForUser validates and stores a personal Discord channel.
func (s *Service) SaveForUser(ctx context.Context, userID string, kind string, name *string, settings map[string]any, enabled *bool) (string, error) {
	if kind != "discord" {
		return "", apierr.BadRequest("Only Discord webhooks are supported for personal notifications", nil)
	}
	webhookURL := strings.TrimSpace(settingsString(settings, "webhookUrl"))
	parsed, err := url.Parse(webhookURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return "", apierr.BadRequest("Enter a valid Discord webhook URL", nil)
	}
	allowedHosts := map[string]bool{"discord.com": true, "discordapp.com": true, "ptb.discord.com": true, "canary.discord.com": true}
	if parsed.Scheme != "https" || !allowedHosts[strings.ToLower(parsed.Hostname())] || !strings.HasPrefix(parsed.Path, "/api/webhooks/") {
		return "", apierr.BadRequest("Personal notifications require a Discord webhook URL (https://discord.com/api/webhooks/.)", nil)
	}
	discordUserID := regexp.MustCompile(`\D`).ReplaceAllString(settingsString(settings, "discordUserId"), "")
	if discordUserID != "" && !discordUserIDPattern.MatchString(discordUserID) {
		return "", apierr.BadRequest("Discord user ID must be numeric", nil)
	}
	id := ""
	var existing string
	err = s.db.QueryRow(ctx, `SELECT id FROM notification_providers WHERE user_id = ? AND kind = 'discord' ORDER BY id LIMIT 1`, userID).Scan(&existing)
	if err == nil {
		id = existing
	} else if !errors.Is(err, sql.ErrNoRows) {
		return "", err
	}
	if id == "" {
		id = ids.NewULID()
	}
	payload := map[string]any{"webhookUrl": webhookURL}
	if discordUserID != "" {
		payload["discordUserId"] = discordUserID
	}
	if s.secrets == nil {
		return "", errors.New("secret box is not configured")
	}
	encrypted, err := s.secrets.EncryptJSON(payload)
	if err != nil {
		return "", err
	}
	channelName := "Discord"
	if name != nil && strings.TrimSpace(*name) != "" {
		channelName = strings.TrimSpace(*name)
	}
	enabledValue := 1
	if enabled != nil && !*enabled {
		enabledValue = 0
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO notification_providers (id, user_id, kind, name, settings_enc, enabled) VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET user_id = excluded.user_id, kind = excluded.kind, name = excluded.name,
		   settings_enc = excluded.settings_enc, enabled = excluded.enabled`,
		id, userID, "discord", channelName, encrypted, enabledValue); err != nil {
		return "", err
	}
	return id, nil
}

// DeleteForUser removes a personal channel.
func (s *Service) DeleteForUser(ctx context.Context, userID, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM notification_providers WHERE id = ? AND user_id = ?`, id, userID)
	return err
}

// TestResult reports the outcome of a test notification.
type TestResult struct {
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

// TestForUser sends a test notification to a personal channel.
func (s *Service) TestForUser(ctx context.Context, userID, id string) TestResult {
	var existing string
	if err := s.db.QueryRow(ctx, `SELECT id FROM notification_providers WHERE id = ? AND user_id = ?`, id, userID).Scan(&existing); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return TestResult{OK: false, Error: "Notification channel not found"}
		}
		return TestResult{OK: false, Error: err.Error()}
	}
	if err := s.deliver(ctx, []string{id}, Message{Title: "Whydah test notification", Message: "Your Discord notifications are working.", Level: "success"}, &userID); err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	return TestResult{OK: true}
}

// Save upserts a global provider.
func (s *Service) Save(ctx context.Context, id *string, kind, name string, settings map[string]any, enabled *bool) (string, error) {
	providerID := ""
	if id != nil {
		providerID = *id
	} else {
		providerID = ids.NewULID()
	}
	if s.secrets == nil {
		return "", errors.New("secret box is not configured")
	}
	encodedSettings, err := json.Marshal(settings)
	if err != nil {
		return "", err
	}
	_ = encodedSettings
	encrypted, err := s.secrets.EncryptJSON(settings)
	if err != nil {
		return "", err
	}
	enabledValue := 1
	if enabled != nil && !*enabled {
		enabledValue = 0
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO notification_providers (id, kind, name, settings_enc, enabled) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET kind = excluded.kind, name = excluded.name,
		   settings_enc = COALESCE(excluded.settings_enc, notification_providers.settings_enc), enabled = excluded.enabled`,
		providerID, kind, name, encrypted, enabledValue); err != nil {
		return "", err
	}
	return providerID, nil
}

// Delete removes a global provider.
func (s *Service) Delete(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM notification_providers WHERE id = ? AND user_id IS NULL`, id)
	return err
}

// Test sends a test notification to a global provider.
func (s *Service) Test(ctx context.Context, id string) TestResult {
	if err := s.dispatch(ctx, []string{id}, Message{Title: "Whydah test notification", Message: "If you can read this, notifications are working.", Level: "success"}); err != nil {
		return TestResult{OK: false, Error: err.Error()}
	}
	return TestResult{OK: true}
}

// Rules lists notification rules.
func (s *Service) Rules(ctx context.Context) ([]map[string]any, error) {
	return s.queryMaps(ctx, `SELECT * FROM notification_rules ORDER BY name`)
}

// SaveRule upserts a notification rule.
func (s *Service) SaveRule(ctx context.Context, id *string, name, triggerType string, providerIDs []string, enabled *bool) (string, error) {
	ruleID := ""
	if id != nil {
		ruleID = *id
	} else {
		ruleID = ids.NewULID()
	}
	if providerIDs == nil {
		providerIDs = []string{}
	}
	encoded, err := json.Marshal(providerIDs)
	if err != nil {
		return "", err
	}
	enabledValue := 1
	if enabled != nil && !*enabled {
		enabledValue = 0
	}
	if _, err := s.db.Exec(ctx,
		`INSERT INTO notification_rules (id, name, trigger_type, provider_ids, enabled) VALUES (?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, trigger_type = excluded.trigger_type, provider_ids = excluded.provider_ids, enabled = excluded.enabled`,
		ruleID, name, triggerType, string(encoded), enabledValue); err != nil {
		return "", err
	}
	return ruleID, nil
}

// DeleteRule removes a notification rule.
func (s *Service) DeleteRule(ctx context.Context, id string) error {
	_, err := s.db.Exec(ctx, `DELETE FROM notification_rules WHERE id = ?`, id)
	return err
}

// NotifyTrigger dispatches matching rules for an event trigger.
func (s *Service) NotifyTrigger(ctx context.Context, triggerType string, message Message) {
	rows, err := s.db.Query(ctx, `SELECT provider_ids FROM notification_rules WHERE enabled = 1 AND trigger_type = ?`, triggerType)
	if err != nil {
		if s.logger != nil {
			s.logger.Warn("notification rule lookup failed", "triggerType", triggerType, "err", err)
		}
		return
	}
	seen := map[string]bool{}
	idsList := []string{}
	for rows.Next() {
		var raw sql.NullString
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var list []string
		if raw.Valid && json.Unmarshal([]byte(raw.String), &list) == nil {
			for _, id := range list {
				if !seen[id] {
					seen[id] = true
					idsList = append(idsList, id)
				}
			}
		}
	}
	rows.Close()
	if len(idsList) == 0 {
		return
	}
	if err := s.dispatch(ctx, idsList, message); err != nil && s.logger != nil {
		s.logger.Warn("notification delivery failed", "triggerType", triggerType, "err", err)
	}
}

// NotifyUser dispatches to a user's enabled personal channels.
func (s *Service) NotifyUser(ctx context.Context, userID string, message Message) {
	rows, err := s.db.Query(ctx, `SELECT id FROM notification_providers WHERE user_id = ? AND enabled = 1`, userID)
	if err != nil {
		return
	}
	idsList := []string{}
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err == nil {
			idsList = append(idsList, id)
		}
	}
	rows.Close()
	if len(idsList) == 0 {
		return
	}
	if err := s.deliver(ctx, idsList, message, &userID); err != nil && s.logger != nil {
		s.logger.Warn("personal notification delivery failed", "userId", userID, "err", err)
	}
}

// Dispatch sends a message to the given global providers.
func (s *Service) Dispatch(ctx context.Context, providerIDs []string, message Message) error {
	return s.deliver(ctx, providerIDs, message, nil)
}

func (s *Service) dispatch(ctx context.Context, idsList []string, message Message) error {
	return s.deliver(ctx, idsList, message, nil)
}

func (s *Service) deliver(ctx context.Context, idsList []string, message Message, ownerUserID *string) error {
	for _, id := range idsList {
		var kind string
		var settingsEnc sql.NullString
		var enabled int
		var name string
		var err error
		if ownerUserID != nil {
			err = s.db.QueryRow(ctx, `SELECT kind, settings_enc, enabled, name FROM notification_providers WHERE id = ? AND user_id = ?`, id, *ownerUserID).
				Scan(&kind, &settingsEnc, &enabled, &name)
		} else {
			err = s.db.QueryRow(ctx, `SELECT kind, settings_enc, enabled, name FROM notification_providers WHERE id = ? AND user_id IS NULL`, id).
				Scan(&kind, &settingsEnc, &enabled, &name)
		}
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}
		if err != nil {
			return err
		}
		if enabled == 0 {
			continue
		}
		adapter, ok := s.registry.TryGet(kind)
		if !ok {
			if s.logger != nil {
				s.logger.Warn("notification provider kind is not registered", "id", id, "kind", kind)
			}
			continue
		}
		settings := map[string]any{}
		if settingsEnc.Valid && settingsEnc.String != "" {
			if s.secrets == nil {
				return errors.New("secret box is not configured")
			}
			if err := s.secrets.DecryptJSON(settingsEnc.String, &settings); err != nil {
				return err
			}
			if settings == nil {
				settings = map[string]any{}
			}
		}
		if err := adapter.Send(ctx, settings, message); err != nil {
			return err
		}
	}
	return nil
}

var _ = http.StatusOK
