// Package providers ports packages/core/src/providers/registry.ts.
package providers

import (
	"fmt"
	"log/slog"
	"strings"
	"sync"

	"github.com/faaaaq/whydah/internal/apierr"
)

// Adapter is the base contract every pluggable adapter implements.
type Adapter interface {
	ID() string
	Version() string
	Label() string
}

// Registry stores adapters for a single kind (metadata, vpn, ...).
type Registry[T Adapter] struct {
	kind       string
	apiVersion string
	logger     *slog.Logger
	mu         sync.RWMutex
	adapters   map[string]T
	order      []string
}

// NewRegistry creates an empty registry.
func NewRegistry[T Adapter](kind, apiVersion string, logger *slog.Logger) *Registry[T] {
	if apiVersion == "" {
		apiVersion = "1"
	}
	return &Registry[T]{
		kind:       kind,
		apiVersion: apiVersion,
		logger:     logger,
		adapters:   map[string]T{},
	}
}

// Register adds or replaces an adapter, checking API major versions.
func (r *Registry[T]) Register(adapter T) error {
	major := func(version string) string {
		parts := strings.Split(version, ".")
		return parts[0]
	}
	if major(adapter.Version()) != major(r.apiVersion) {
		msg := fmt.Sprintf("Adapter %s has API version %s, registry %s requires %s", adapter.ID(), adapter.Version(), r.kind, r.apiVersion)
		if r.logger != nil {
			r.logger.Error(msg, "adapter", adapter.ID())
		}
		return apierr.New("adapter_incompatible", msg, 500, nil)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.adapters[adapter.ID()]; exists && r.logger != nil {
		r.logger.Warn(fmt.Sprintf("replacing registered %s adapter", r.kind), "adapter", adapter.ID())
	}
	if _, exists := r.adapters[adapter.ID()]; !exists {
		r.order = append(r.order, adapter.ID())
	}
	r.adapters[adapter.ID()] = adapter
	return nil
}

// RegisterAll registers several adapters in order.
func (r *Registry[T]) RegisterAll(adapters []T) error {
	for _, adapter := range adapters {
		if err := r.Register(adapter); err != nil {
			return err
		}
	}
	return nil
}

// Get returns an adapter or a not_found API error.
func (r *Registry[T]) Get(id string) T {
	if adapter, ok := r.TryGet(id); ok {
		return adapter
	}
	var zero T
	return zero
}

// GetOrError returns an adapter or a not_found error. Go's zero value makes
// Get unsuitable for telling missing adapters apart, so callers that need the
// error use this helper.
func (r *Registry[T]) GetOrError(id string) (T, error) {
	adapter, ok := r.TryGet(id)
	if !ok {
		return adapter, apierr.New("not_found", fmt.Sprintf(`%s adapter "%s" not found`, r.kind, id), 404, nil)
	}
	return adapter, nil
}

// TryGet looks up an adapter.
func (r *Registry[T]) TryGet(id string) (T, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	adapter, ok := r.adapters[id]
	return adapter, ok
}

// List returns adapters in registration order.
func (r *Registry[T]) List() []T {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]T, 0, len(r.order))
	for _, id := range r.order {
		if adapter, ok := r.adapters[id]; ok {
			out = append(out, adapter)
		}
	}
	return out
}

// IDs returns registered adapter ids in registration order.
func (r *Registry[T]) IDs() []string {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]string, 0, len(r.order))
	for _, id := range r.order {
		if _, ok := r.adapters[id]; ok {
			out = append(out, id)
		}
	}
	return out
}

// Has reports whether an adapter is registered.
func (r *Registry[T]) Has(id string) bool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	_, ok := r.adapters[id]
	return ok
}

// Unregister removes an adapter.
func (r *Registry[T]) Unregister(id string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, ok := r.adapters[id]; !ok {
		return false
	}
	delete(r.adapters, id)
	for i, existing := range r.order {
		if existing == id {
			r.order = append(r.order[:i], r.order[i+1:]...)
			break
		}
	}
	return true
}
