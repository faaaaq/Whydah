// Package automation ports packages/core/src/automation/engine.ts.
package automation

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/events"
	"github.com/faaaaq/whydah/internal/filters"
	"github.com/faaaaq/whydah/internal/ids"
)

// Action is one rule action.
type Action struct {
	Type   string         `json:"type"`
	Params map[string]any `json:"params"`
}

// Rule is a stored automation rule.
type Rule struct {
	ID          string        `json:"id"`
	Name        string        `json:"name"`
	TriggerType string        `json:"triggerType"`
	Conditions  *filters.Node `json:"conditions"`
	Actions     []Action      `json:"actions"`
	Enabled     bool          `json:"enabled"`
	DryRun      bool          `json:"dryRun"`
	LastRunAt   *int64        `json:"lastRunAt"`
}

// ActionHandlers are the side-effecting callbacks configured by the server.
type ActionHandlers struct {
	Monitor     func(ctx context.Context, itemID string, monitored bool) error
	Search      func(ctx context.Context, itemID string) error
	Grab        func(ctx context.Context, itemID string, params map[string]any) error
	ApplyTag    func(ctx context.Context, itemID, tag string) error
	Notify      func(ctx context.Context, title, message string) error
	Webhook     func(ctx context.Context, url string, payload any) error
	TriggerRule func(ctx context.Context, ruleID string) error
}

// Options configures the AutomationEngine.
type Options struct {
	DB       *db.Raw
	Logger   *slog.Logger
	Events   *events.Bus
	Handlers ActionHandlers
}

// Engine evaluates event-triggered rules.
type Engine struct {
	db          *db.Raw
	logger      *slog.Logger
	events      *events.Bus
	handlers    ActionHandlers
	unsubscribe func()
}

// New creates an automation engine subscribed to the event bus.
func New(opts Options) *Engine {
	engine := &Engine{db: opts.DB, logger: opts.Logger, events: opts.Events, handlers: opts.Handlers}
	if opts.Events != nil {
		engine.unsubscribe = opts.Events.OnAny(func(ctx context.Context, event events.Envelope) error {
			engine.handleEvent(ctx, event)
			return nil
		})
	}
	return engine
}

// Stop unsubscribes from the event bus.
func (e *Engine) Stop() {
	if e.unsubscribe != nil {
		e.unsubscribe()
		e.unsubscribe = nil
	}
}

func parseRuleRow(row map[string]any) Rule {
	rule := Rule{}
	rule.ID, _ = row["id"].(string)
	rule.Name, _ = row["name"].(string)
	rule.TriggerType, _ = row["trigger_type"].(string)
	if raw, ok := row["conditions"].(string); ok && raw != "" && raw != "null" {
		var node filters.Node
		if json.Unmarshal([]byte(raw), &node) == nil {
			rule.Conditions = &node
		}
	}
	rule.Actions = []Action{}
	if raw, ok := row["actions"].(string); ok && raw != "" && raw != "null" {
		var actions []Action
		if json.Unmarshal([]byte(raw), &actions) == nil && actions != nil {
			for i := range actions {
				if actions[i].Params == nil {
					actions[i].Params = map[string]any{}
				}
			}
			rule.Actions = actions
		}
	}
	rule.Enabled = dbBool(row["enabled"])
	rule.DryRun = dbBool(row["dry_run"])
	if raw, ok := row["last_run_at"]; ok && raw != nil {
		switch v := raw.(type) {
		case int64:
			value := v
			rule.LastRunAt = &value
		case float64:
			value := int64(v)
			rule.LastRunAt = &value
		case int:
			value := int64(v)
			rule.LastRunAt = &value
		}
	}
	return rule
}

func dbBool(value any) bool {
	switch v := value.(type) {
	case bool:
		return v
	case int64:
		return v != 0
	case int:
		return v != 0
	case float64:
		return v != 0
	default:
		return false
	}
}

// List returns all rules ordered by name.
func (e *Engine) List(ctx context.Context) ([]Rule, error) {
	rows, err := e.db.Query(ctx, `SELECT * FROM automation_rules ORDER BY name`)
	if err != nil {
		return nil, err
	}
	columns, err := rows.Columns()
	if err != nil {
		rows.Close()
		return nil, err
	}
	out := []Rule{}
	for rows.Next() {
		values := make([]any, len(columns))
		pointers := make([]any, len(columns))
		for i := range values {
			pointers[i] = &values[i]
		}
		if err := rows.Scan(pointers...); err != nil {
			rows.Close()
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
		out = append(out, parseRuleRow(row))
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return nil, err
	}
	rows.Close()
	return out, nil
}

// SaveInput is the input to Save.
type SaveInput struct {
	ID          *string
	Name        string
	TriggerType string
	Conditions  *filters.Node
	Actions     []Action
	Enabled     *bool
	DryRun      bool
}

// Save upserts a rule.
func (e *Engine) Save(ctx context.Context, input SaveInput) (string, error) {
	id := ""
	if input.ID != nil {
		id = *input.ID
	} else {
		id = ids.NewULID()
	}
	var conditions any
	if input.Conditions != nil {
		encoded, err := json.Marshal(input.Conditions)
		if err != nil {
			return "", err
		}
		conditions = string(encoded)
	}
	actions := input.Actions
	if actions == nil {
		actions = []Action{}
	}
	for i := range actions {
		if actions[i].Params == nil {
			actions[i].Params = map[string]any{}
		}
	}
	encodedActions, err := json.Marshal(actions)
	if err != nil {
		return "", err
	}
	enabled := 1
	if input.Enabled != nil && !*input.Enabled {
		enabled = 0
	}
	dryRun := 0
	if input.DryRun {
		dryRun = 1
	}
	if _, err := e.db.Exec(ctx,
		`INSERT INTO automation_rules (id, name, trigger_type, conditions, actions, enabled, dry_run) VALUES (?, ?, ?, ?, ?, ?, ?)
		 ON CONFLICT(id) DO UPDATE SET name = excluded.name, trigger_type = excluded.trigger_type, conditions = excluded.conditions,
		   actions = excluded.actions, enabled = excluded.enabled, dry_run = excluded.dry_run`,
		id, input.Name, input.TriggerType, conditions, string(encodedActions), enabled, dryRun); err != nil {
		return "", err
	}
	return id, nil
}

// Delete removes a rule.
func (e *Engine) Delete(ctx context.Context, id string) error {
	_, err := e.db.Exec(ctx, `DELETE FROM automation_rules WHERE id = ?`, id)
	return err
}

func (e *Engine) handleEvent(ctx context.Context, event events.Envelope) {
	rules, err := e.List(ctx)
	if err != nil {
		if e.logger != nil {
			e.logger.Warn("could not load automation rules", "err", err)
		}
		return
	}
	for _, rule := range rules {
		if !rule.Enabled || rule.TriggerType != event.Type {
			continue
		}
		contextMap := map[string]any{}
		if payload, ok := event.Payload.(map[string]any); ok {
			for key, value := range payload {
				contextMap[key] = value
			}
		}
		contextMap["eventType"] = event.Type
		if rule.Conditions != nil && !filters.ConditionsMatch(*rule.Conditions, contextMap) {
			continue
		}
		if _, err := e.RunRule(ctx, rule, contextMap); err != nil && e.logger != nil {
			e.logger.Warn("automation rule failed", "rule", rule.Name, "err", err)
		}
	}
}

// RunResult reports executed/skipped action labels.
type RunResult struct {
	Executed []string `json:"executed"`
	Skipped  []string `json:"skipped"`
}

// RunRule executes a rule's actions against a context.
func (e *Engine) RunRule(ctx context.Context, rule Rule, contextMap map[string]any) (RunResult, error) {
	result := RunResult{Executed: []string{}, Skipped: []string{}}
	for _, action := range rule.Actions {
		params := action.Params
		if params == nil {
			params = map[string]any{}
		}
		encoded, _ := json.Marshal(params)
		label := action.Type + " " + string(encoded)
		if rule.DryRun {
			result.Skipped = append(result.Skipped, label)
			continue
		}
		if err := e.execute(ctx, action, contextMap); err != nil {
			result.Skipped = append(result.Skipped, fmt.Sprintf("%s (failed: %s)", label, err.Error()))
			if e.logger != nil {
				e.logger.Warn("automation action failed", "rule", rule.Name, "action", action.Type, "err", err)
			}
			continue
		}
		result.Executed = append(result.Executed, label)
	}
	now := time.Now().UnixMilli()
	if _, err := e.db.Exec(ctx, `UPDATE automation_rules SET last_run_at = ? WHERE id = ?`, now, rule.ID); err != nil {
		return result, err
	}
	level := "info"
	if len(result.Skipped) > 0 && len(result.Executed) == 0 {
		level = "warn"
	}
	title := rule.Name
	if rule.DryRun {
		title = "[dry run] " + title
	}
	eventType, _ := contextMap["eventType"].(string)
	if eventType == "" {
		eventType = "manual"
	}
	executedLabel := "none"
	if len(result.Executed) > 0 {
		executedLabel = strings.Join(result.Executed, ", ")
	}
	message := fmt.Sprintf("triggered by %s; executed: %s", eventType, executedLabel)
	var itemValue any
	if value, ok := contextMap["itemId"].(string); ok && value != "" {
		itemValue = value
	}
	if _, err := e.db.Exec(ctx,
		`INSERT INTO activity (id, at, level, category, title, message, item_id) VALUES (?, ?, ?, 'automation', ?, ?, ?)`,
		ids.NewULID(), now, level, title, message, itemValue); err != nil {
		return result, err
	}
	return result, nil
}

func stringParam(params map[string]any, key, fallback string) string {
	value, ok := params[key]
	if !ok || value == nil {
		return fallback
	}
	if str, ok := value.(string); ok {
		return str
	}
	return fmt.Sprint(value)
}

func (e *Engine) execute(ctx context.Context, action Action, contextMap map[string]any) error {
	params := action.Params
	if params == nil {
		params = map[string]any{}
	}
	itemID := ""
	if value, ok := contextMap["itemId"].(string); ok {
		itemID = value
	}
	if itemID == "" {
		itemID = stringParam(params, "itemId", "")
	}
	h := e.handlers
	switch action.Type {
	case "monitor":
		if itemID == "" || h.Monitor == nil {
			return errors.New("monitor requires an item")
		}
		monitored := true
		if value, ok := params["monitored"]; ok && value == false {
			monitored = false
		}
		return h.Monitor(ctx, itemID, monitored)
	case "unmonitor":
		if itemID == "" || h.Monitor == nil {
			return errors.New("unmonitor requires an item")
		}
		return h.Monitor(ctx, itemID, false)
	case "search":
		if itemID == "" || h.Search == nil {
			return errors.New("search requires an item")
		}
		return h.Search(ctx, itemID)
	case "grab":
		if itemID == "" || h.Grab == nil {
			return errors.New("grab requires an item")
		}
		return h.Grab(ctx, itemID, params)
	case "setDownloadPriority":
		return errors.New("priority handler missing")
	case "applyTag":
		if itemID == "" || h.ApplyTag == nil {
			return errors.New("tag handler missing")
		}
		return h.ApplyTag(ctx, itemID, stringParam(params, "tag", "automated"))
	case "selectDownloadClient":
		return errors.New("client selection handler missing")
	case "applySeedingPolicy":
		return errors.New("seeding handler missing")
	case "notify":
		if h.Notify == nil {
			return errors.New("notify handler missing")
		}
		message := stringParam(params, "message", "")
		if message == "" {
			encoded, _ := json.Marshal(contextMap)
			message = string(encoded)
		}
		return h.Notify(ctx, stringParam(params, "title", "Whydah automation"), message)
	case "webhook":
		if h.Webhook == nil {
			return errors.New("webhook handler missing")
		}
		return h.Webhook(ctx, stringParam(params, "url", ""), contextMap)
	case "triggerRule":
		if h.TriggerRule == nil {
			return errors.New("rule chaining handler missing")
		}
		return h.TriggerRule(ctx, stringParam(params, "ruleId", ""))
	default:
		return fmt.Errorf("Unknown action %s", action.Type)
	}
}

// TriggerEntry describes one automation trigger in the catalog.
type TriggerEntry struct {
	Type        string `json:"type"`
	Label       string `json:"label"`
	Description string `json:"description"`
}

// ActionEntry describes one automation action in the catalog.
type ActionEntry struct {
	Type   string   `json:"type"`
	Label  string   `json:"label"`
	Params []string `json:"params"`
}

// TriggerCatalog mirrors TRIGGER_CATALOG.
var TriggerCatalog = []TriggerEntry{
	{"movie.added", "Movie added", "A movie was added to the library"},
	{"series.added", "Series added", "A series was added to the library"},
	{"episode.aired", "Episode aired", "An episode's air date passed"},
	{"release.discovered", "Release discovered", "A release appeared in a feed"},
	{"release.grabbed", "Release grabbed", "A release was sent to a download client"},
	{"download.started", "Download started", "A download began"},
	{"download.completed", "Download completed", "A download finished"},
	{"download.failed", "Download failed", "A download failed"},
	{"media.imported", "Media imported", "A file was imported into the library"},
	{"upgrade.available", "Upgrade available", "A better release exists"},
	{"vpn.disconnected", "VPN disconnected", "The VPN tunnel dropped"},
	{"indexer.unavailable", "Indexer unavailable", "An indexer failed a health check"},
	{"disk.low", "Disk space low", "Free space fell below the threshold"},
	{"storage.threshold", "Storage threshold", "A root folder crossed its quota"},
	{"seeding.limit.reached", "Seeding limit reached", "A seeding policy was satisfied"},
}

// ActionCatalog mirrors ACTION_CATALOG.
var ActionCatalog = []ActionEntry{
	{"monitor", "Start monitoring", []string{}},
	{"unmonitor", "Stop monitoring", []string{}},
	{"search", "Search for releases", []string{}},
	{"grab", "Grab release", []string{"releaseTitle"}},
	{"setDownloadPriority", "Set download priority", []string{"priority"}},
	{"applyTag", "Apply tag", []string{"tag"}},
	{"selectDownloadClient", "Select download client", []string{"clientId"}},
	{"applySeedingPolicy", "Apply seeding policy", []string{"policyId"}},
	{"notify", "Send notification", []string{"title", "message"}},
	{"webhook", "Call webhook", []string{"url"}},
	{"triggerRule", "Trigger another rule", []string{"ruleId"}},
}

var _ = sql.ErrNoRows
