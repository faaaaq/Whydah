package providers

import (
	"testing"

	"github.com/faaaaq/whydah/internal/apierr"
)

type stubAdapter struct {
	id, version, label string
}

func (s *stubAdapter) ID() string      { return s.id }
func (s *stubAdapter) Version() string { return s.version }
func (s *stubAdapter) Label() string   { return s.label }

func TestRegistryLifecycle(t *testing.T) {
	registry := NewRegistry[*stubAdapter]("metadata", "1", nil)
	if err := registry.Register(&stubAdapter{"a", "1.0.0", "A"}); err != nil {
		t.Fatalf("register: %v", err)
	}
	if err := registry.RegisterAll([]*stubAdapter{{"b", "1.2.0", "B"}, {"c", "1.0.0", "C"}}); err != nil {
		t.Fatalf("register all: %v", err)
	}
	if got := registry.IDs(); len(got) != 3 || got[0] != "a" || got[1] != "b" || got[2] != "c" {
		t.Fatalf("ids = %v", got)
	}
	// Replacing keeps original order.
	if err := registry.Register(&stubAdapter{"a", "1.9.0", "A2"}); err != nil {
		t.Fatalf("replace: %v", err)
	}
	if got := registry.List(); got[0].Label() != "A2" || got[1].ID() != "b" {
		t.Fatalf("list = %v", got)
	}
	if !registry.Has("b") {
		t.Fatal("expected b")
	}
	if adapter, ok := registry.TryGet("missing"); ok || adapter != nil {
		t.Fatalf("unexpected adapter %v", adapter)
	}
	if _, err := registry.GetOrError("missing"); err == nil {
		t.Fatal("expected not found error")
	} else if apiErr, ok := err.(*apierr.Error); !ok || apiErr.Code != "not_found" {
		t.Fatalf("err = %v", err)
	}
	if !registry.Unregister("b") || registry.Unregister("b") {
		t.Fatal("unregister mismatch")
	}
	if got := registry.IDs(); len(got) != 2 || got[0] != "a" || got[1] != "c" {
		t.Fatalf("ids after unregister = %v", got)
	}
}

func TestRegistryRejectsIncompatibleMajorVersion(t *testing.T) {
	registry := NewRegistry[*stubAdapter]("metadata", "1", nil)
	err := registry.Register(&stubAdapter{"bad", "2.0.0", "Bad"})
	if err == nil {
		t.Fatal("expected incompatible error")
	}
	apiErr, ok := err.(*apierr.Error)
	if !ok || apiErr.Code != "adapter_incompatible" || apiErr.Status != 500 {
		t.Fatalf("err = %v", err)
	}
	if registry.Has("bad") {
		t.Fatal("incompatible adapter must not be registered")
	}
}
