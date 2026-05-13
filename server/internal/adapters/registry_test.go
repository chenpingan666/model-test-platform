package adapters

import (
	"context"
	"testing"

	"model-test-platform/server/internal/domain"
)

type fakeAdapter struct {
	id string
}

func (f fakeAdapter) ID() string { return f.id }
func (f fakeAdapter) Protocols() []domain.ProtocolType {
	return []domain.ProtocolType{domain.ProtocolOpenAICompatible}
}
func (f fakeAdapter) Capabilities() []domain.Capability {
	return []domain.Capability{domain.CapabilityChat}
}
func (f fakeAdapter) CheckKey(context.Context, KeyCheckRequest) (KeyCheckResult, error) {
	return KeyCheckResult{}, nil
}
func (f fakeAdapter) ListModels(context.Context, ListModelsRequest) (ListModelsResult, error) {
	return ListModelsResult{}, nil
}
func (f fakeAdapter) Probe(context.Context, ProbeRequest) (ProbeResult, error) {
	return ProbeResult{}, nil
}

func TestRegistryRejectsDuplicateIDs(t *testing.T) {
	_, err := NewRegistry(fakeAdapter{id: "dup"}, fakeAdapter{id: "dup"})
	if err == nil {
		t.Fatal("NewRegistry() succeeded with duplicate IDs")
	}
}

func TestRegistrySelectsByProtocolCapabilityAndOverride(t *testing.T) {
	registry, err := NewRegistry(fakeAdapter{id: "chat"})
	if err != nil {
		t.Fatalf("NewRegistry() error = %v", err)
	}
	adapter, err := registry.Select(domain.ProtocolOpenAICompatible, domain.CapabilityChat, "")
	if err != nil {
		t.Fatalf("Select() error = %v", err)
	}
	if adapter.ID() != "chat" {
		t.Fatalf("Select() adapter = %q, want chat", adapter.ID())
	}
	if _, err := registry.Select(domain.ProtocolOpenAICompatible, domain.CapabilityImage, "chat"); err == nil {
		t.Fatal("Select() override accepted unsupported capability")
	}
}
