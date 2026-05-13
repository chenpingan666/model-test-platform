package adapters

import (
	"fmt"
	"slices"
	"sync"

	"model-test-platform/server/internal/domain"
)

type Registry struct {
	mu       sync.RWMutex
	adapters map[string]ProviderAdapter
}

func NewRegistry(adapters ...ProviderAdapter) (*Registry, error) {
	r := &Registry{adapters: map[string]ProviderAdapter{}}
	for _, adapter := range adapters {
		if err := r.Register(adapter); err != nil {
			return nil, err
		}
	}
	if err := r.Validate(); err != nil {
		return nil, err
	}
	return r, nil
}

func MustDefaultRegistry() *Registry {
	registry, err := NewRegistry(
		NewOpenAICompatibleAdapter(nil),
		NewNewAPICompatibleAdapter(nil),
		NewTuziCompatibleAdapter(nil),
		NewGeminiNativeAdapter(nil),
		NewGenericAsyncMediaAdapter(nil),
	)
	if err != nil {
		panic(err)
	}
	return registry
}

func (r *Registry) Register(adapter ProviderAdapter) error {
	if adapter == nil {
		return fmt.Errorf("adapter is nil")
	}
	id := adapter.ID()
	if id == "" {
		return fmt.Errorf("adapter ID is required")
	}
	if len(adapter.Protocols()) == 0 {
		return fmt.Errorf("adapter %q must declare at least one protocol", id)
	}
	if len(adapter.Capabilities()) == 0 {
		return fmt.Errorf("adapter %q must declare at least one capability", id)
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if _, exists := r.adapters[id]; exists {
		return fmt.Errorf("duplicate adapter ID %q", id)
	}
	r.adapters[id] = adapter
	return nil
}

func (r *Registry) Get(id string) (ProviderAdapter, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	adapter, ok := r.adapters[id]
	return adapter, ok
}

func (r *Registry) Select(protocol domain.ProtocolType, capability domain.Capability, overrideID string) (ProviderAdapter, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	if overrideID != "" {
		adapter, ok := r.adapters[overrideID]
		if !ok {
			return nil, fmt.Errorf("%w: %s", ErrAdapterNotFound, overrideID)
		}
		if !supports(adapter, protocol, capability) {
			return nil, fmt.Errorf("%w: adapter %s does not support %s/%s", ErrUnsupportedCapability, overrideID, protocol, capability)
		}
		return adapter, nil
	}
	for _, adapter := range r.adapters {
		if supports(adapter, protocol, capability) {
			return adapter, nil
		}
	}
	return nil, fmt.Errorf("%w: %s/%s", ErrUnsupportedCapability, protocol, capability)
}

func (r *Registry) Validate() error {
	r.mu.RLock()
	defer r.mu.RUnlock()
	seen := map[string]struct{}{}
	for id, adapter := range r.adapters {
		if id == "" {
			return fmt.Errorf("empty adapter ID")
		}
		if _, exists := seen[id]; exists {
			return fmt.Errorf("duplicate adapter ID %q", id)
		}
		seen[id] = struct{}{}
		for _, protocol := range adapter.Protocols() {
			if protocol == "" {
				return fmt.Errorf("adapter %q declares an empty protocol", id)
			}
		}
		for _, capability := range adapter.Capabilities() {
			if capability == "" {
				return fmt.Errorf("adapter %q declares an empty capability", id)
			}
		}
	}
	return nil
}

func (r *Registry) Health() map[string]any {
	r.mu.RLock()
	defer r.mu.RUnlock()
	ids := make([]string, 0, len(r.adapters))
	for id := range r.adapters {
		ids = append(ids, id)
	}
	slices.Sort(ids)
	return map[string]any{
		"valid":    true,
		"count":    len(ids),
		"adapters": ids,
	}
}

type AdapterSupport struct {
	ID           string
	Protocols    []domain.ProtocolType
	Capabilities []domain.Capability
}

func (r *Registry) Supports(protocol domain.ProtocolType, capability domain.Capability, overrideID string) bool {
	_, err := r.Select(protocol, capability, overrideID)
	return err == nil
}

func (r *Registry) SupportMatrix() []AdapterSupport {
	r.mu.RLock()
	defer r.mu.RUnlock()
	out := make([]AdapterSupport, 0, len(r.adapters))
	for _, adapter := range r.adapters {
		out = append(out, AdapterSupport{
			ID:           adapter.ID(),
			Protocols:    append([]domain.ProtocolType(nil), adapter.Protocols()...),
			Capabilities: append([]domain.Capability(nil), adapter.Capabilities()...),
		})
	}
	slices.SortFunc(out, func(a, b AdapterSupport) int {
		if a.ID < b.ID {
			return -1
		}
		if a.ID > b.ID {
			return 1
		}
		return 0
	})
	return out
}

func supports(adapter ProviderAdapter, protocol domain.ProtocolType, capability domain.Capability) bool {
	return slices.Contains(adapter.Protocols(), protocol) && slices.Contains(adapter.Capabilities(), capability)
}
