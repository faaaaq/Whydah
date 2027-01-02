// Package jobs holds the job queue primitives shared by the Go services. The
// execution engine is ported in a later slice; Enqueue mirrors the queue row
// behaviour of packages/core/src/jobs/engine.ts.
package jobs

import (
	"context"
	"encoding/json"
	"strings"
	"time"

	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// CategoryPriority mirrors CATEGORY_PRIORITY (jobs/types.ts).
var CategoryPriority = map[string]int{
	"critical":    10,
	"user":        8,
	"high":        6,
	"normal":      5,
	"low":         3,
	"maintenance": 1,
}

// EnqueueInput describes a job row to insert.
type EnqueueInput struct {
	Type        string
	Category    string
	Priority    *int
	Payload     any
	DedupeKey   *string
	MaxAttempts int
	TimeoutMs   int
	Resources   []string
	RunAt       int64
}

// Enqueue inserts a queued job. A duplicate active dedupe key returns an empty
// id with no error, matching JobEngine.enqueue returning null.
func Enqueue(ctx context.Context, raw *db.Raw, input EnqueueInput) (string, error) {
	definition, hasDefinition := definitions[input.Type]
	payloadMap := payloadObject(input.Payload)
	category := input.Category
	if category == "" {
		category = "normal"
		if hasDefinition && definition.Category != "" {
			category = definition.Category
		}
	}
	priority := CategoryPriority[category]
	if priority == 0 {
		priority = 5
	}
	if input.Priority != nil {
		priority = *input.Priority
	}
	dedupeKey := ""
	if input.DedupeKey != nil {
		dedupeKey = *input.DedupeKey
	} else if hasDefinition && definition.DedupeKey != nil {
		if computed := definition.DedupeKey(payloadMap); computed != nil {
			dedupeKey = *computed
		}
	}
	if dedupeKey != "" {
		var existing string
		err := raw.QueryRow(ctx,
			`SELECT id FROM jobs WHERE dedupe_key = ? AND status IN ('queued', 'running') LIMIT 1`, dedupeKey).
			Scan(&existing)
		if err == nil {
			return "", nil
		}
	}
	maxAttempts := input.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = 3
		if hasDefinition && definition.MaxAttempts > 0 {
			maxAttempts = definition.MaxAttempts
		}
	}
	timeoutMs := input.TimeoutMs
	if timeoutMs == 0 {
		timeoutMs = 300000
		if hasDefinition && definition.TimeoutMs > 0 {
			timeoutMs = definition.TimeoutMs
		}
	}
	resources := input.Resources
	if resources == nil {
		if hasDefinition && definition.Resources != nil {
			resources = append([]string{}, definition.Resources...)
		} else {
			resources = []string{}
		}
	}
	resourcesJSON, err := json.Marshal(resources)
	if err != nil {
		return "", err
	}
	var payloadJSON any
	if input.Payload != nil {
		encoded, err := json.Marshal(input.Payload)
		if err != nil {
			return "", err
		}
		payloadJSON = string(encoded)
	}
	var dedupeValue any
	if dedupeKey != "" {
		dedupeValue = dedupeKey
	}
	runAt := input.RunAt
	if runAt == 0 {
		runAt = time.Now().UnixMilli()
	}
	id := ids.NewULID()
	_, err = raw.Exec(ctx,
		`INSERT INTO jobs (id, type, category, priority, status, dedupe_key, payload, attempts, max_attempts, timeout_ms, resources, run_at)
		 VALUES (?, ?, ?, ?, 'queued', ?, ?, 0, ?, ?, ?, ?)`,
		id, input.Type, category, priority, dedupeValue, payloadJSON, maxAttempts, timeoutMs, string(resourcesJSON), runAt)
	if err != nil {
		lower := strings.ToLower(err.Error())
		if strings.Contains(lower, "unique") || strings.Contains(lower, "duplicate") {
			return "", nil
		}
		return "", err
	}
	return id, nil
}
