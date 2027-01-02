// Package events ports the Node EventBus (packages/core/src/lib/events.ts):
// events are appended to the events_outbox table, dispatched to in-process
// listeners, and marked processed afterwards.
package events

import (
	"bytes"
	"context"
	"encoding/json"
	"log/slog"
	"sync"
	"time"

	"github.com/faaaaq/whydah/internal/db"
	"github.com/faaaaq/whydah/internal/ids"
)

// Envelope is one event delivered to listeners.
type Envelope struct {
	ID      string
	Type    string
	Payload any
	At      int64
}

// Listener handles one event type (or any type).
type Listener func(ctx context.Context, event Envelope) error

// Bus persists and dispatches events.
type Bus struct {
	db        *db.Raw
	logger    *slog.Logger
	mu        sync.RWMutex
	listeners map[string][]Listener
	any       []Listener
}

// New creates an event bus. A nil database disables outbox persistence.
func New(raw *db.Raw, logger *slog.Logger) *Bus {
	return &Bus{db: raw, logger: logger, listeners: map[string][]Listener{}}
}

// On registers a listener for one event type and returns an unsubscribe func.
func (b *Bus) On(eventType string, listener Listener) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.listeners[eventType] = append(b.listeners[eventType], listener)
	index := len(b.listeners[eventType]) - 1
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		current := b.listeners[eventType]
		if index < len(current) {
			b.listeners[eventType] = append(current[:index], current[index+1:]...)
		}
	}
}

// OnAny registers a wildcard listener and returns an unsubscribe func.
func (b *Bus) OnAny(listener Listener) func() {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.any = append(b.any, listener)
	index := len(b.any) - 1
	return func() {
		b.mu.Lock()
		defer b.mu.Unlock()
		if index < len(b.any) {
			b.any = append(b.any[:index], b.any[index+1:]...)
		}
	}
}

func marshalPayload(payload any) (string, error) {
	var buf bytes.Buffer
	encoder := json.NewEncoder(&buf)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(payload); err != nil {
		return "", err
	}
	return string(bytes.TrimSuffix(buf.Bytes(), []byte("\n"))), nil
}

// Emit records an event in the outbox, dispatches it and marks it processed.
func (b *Bus) Emit(ctx context.Context, eventType string, payload any) Envelope {
	event := Envelope{ID: ids.NewULID(), Type: eventType, Payload: payload, At: time.Now().UnixMilli()}
	if b.db != nil {
		encoded, err := marshalPayload(payload)
		if err != nil {
			encoded = "null"
		}
		if _, err := b.db.Exec(ctx, `INSERT INTO events_outbox (id, at, type, payload) VALUES (?, ?, ?, ?)`,
			event.ID, event.At, event.Type, encoded); err != nil && b.logger != nil {
			b.logger.Warn("failed to persist event to outbox", "type", eventType, "err", err)
		}
	}
	if err := b.dispatch(ctx, event); err != nil && b.logger != nil {
		b.logger.Error("event listener failed", "type", event.Type, "id", event.ID, "err", err)
	}
	if b.db != nil {
		if _, err := b.db.Exec(ctx, `UPDATE events_outbox SET processed_at = ? WHERE id = ?`, time.Now().UnixMilli(), event.ID); err != nil && b.logger != nil {
			b.logger.Debug("failed to mark event processed", "id", event.ID, "err", err)
		}
	}
	return event
}

func (b *Bus) dispatch(ctx context.Context, event Envelope) error {
	b.mu.RLock()
	typed := append([]Listener{}, b.listeners[event.Type]...)
	any := append([]Listener{}, b.any...)
	b.mu.RUnlock()
	var firstErr error
	for _, listener := range append(typed, any...) {
		if err := listener(ctx, event); err != nil {
			if b.logger != nil {
				b.logger.Error("event listener failed", "type", event.Type, "id", event.ID, "err", err)
			}
			if firstErr == nil {
				firstErr = err
			}
		}
	}
	return firstErr
}

// ReplayPending dispatches unprocessed outbox rows and returns how many were
// replayed.
func (b *Bus) ReplayPending(ctx context.Context, limit int) (int, error) {
	if b.db == nil {
		return 0, nil
	}
	if limit <= 0 {
		limit = 200
	}
	rows, err := b.db.Query(ctx,
		`SELECT id, at, type, payload FROM events_outbox WHERE processed_at IS NULL ORDER BY at LIMIT ?`, limit)
	if err != nil {
		return 0, err
	}
	type row struct {
		id      string
		at      int64
		typ     string
		payload string
	}
	list := []row{}
	for rows.Next() {
		var r row
		var payload *string
		if err := rows.Scan(&r.id, &r.at, &r.typ, &payload); err != nil {
			rows.Close()
			return 0, err
		}
		if payload != nil {
			r.payload = *payload
		}
		list = append(list, r)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return 0, err
	}
	rows.Close()
	for _, r := range list {
		var payload any
		if r.payload != "" {
			_ = json.Unmarshal([]byte(r.payload), &payload)
		}
		event := Envelope{ID: r.id, Type: r.typ, Payload: payload, At: r.at}
		if err := b.dispatch(ctx, event); err != nil && b.logger != nil {
			b.logger.Error("event listener failed", "type", event.Type, "id", event.ID, "err", err)
		}
		if _, err := b.db.Exec(ctx, `UPDATE events_outbox SET processed_at = ? WHERE id = ?`, time.Now().UnixMilli(), r.id); err != nil {
			return 0, err
		}
	}
	return len(list), nil
}
