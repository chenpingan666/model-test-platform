package routing

import (
	"testing"

	"gorm.io/datatypes"

	"model-test-platform/server/internal/domain"
)

func TestResolveUsesRunOverrideBeforeHeuristic(t *testing.T) {
	provider := domain.Provider{Protocol: domain.ProtocolOpenAICompatible, TimeoutMillis: 30000}
	model := domain.Model{ExternalID: "gpt-4o-mini"}
	snapshot, err := Resolve(ResolveInput{
		Provider:   provider,
		Model:      model,
		Capability: domain.CapabilityChat,
		RunOverride: map[string]any{
			"invocationProfile": "openai.chat_completions.stream",
		},
	})
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if snapshot.InvocationMode != domain.InvocationModeStream || snapshot.EndpointFamily != "chat_completions" || snapshot.Source != "run_override" {
		t.Fatalf("snapshot = %#v, want stream chat_completions run_override", snapshot)
	}
	if got := ProfileName(snapshot); got != "openai.chat_completions.stream" {
		t.Fatalf("ProfileName = %s, want stream profile", got)
	}
}

func TestResolveUsesModelCallProfileBeforeHeuristic(t *testing.T) {
	modelID := uint64(42)
	provider := domain.Provider{ID: 7, Protocol: domain.ProtocolOpenAICompatible, TimeoutMillis: 30000}
	model := domain.Model{ID: modelID, ProviderID: provider.ID, ExternalID: "custom-image-model"}
	profile := domain.ModelCallProfile{
		ID:               99,
		ProviderID:       provider.ID,
		ModelID:          &modelID,
		Capability:       domain.CapabilityImage,
		ProviderProtocol: domain.ProtocolAsyncMedia,
		AdapterID:        "generic-async-media",
		EndpointFamily:   "async_media",
		InvocationMode:   domain.InvocationModeAsync,
		RequestShape:     "async_media.generic",
		TimeoutMillis:    120000,
		OverrideSource:   "manual",
		Confidence:       "high",
		ArtifactPolicy:   datatypes.JSONMap{"collect": true},
	}

	snapshot, err := Resolve(ResolveInput{
		Provider:      provider,
		Model:         model,
		Capability:    domain.CapabilityImage,
		ProfilePreset: &profile,
	})
	if err != nil {
		t.Fatalf("Resolve returned error: %v", err)
	}
	if snapshot.AdapterID != "generic-async-media" || snapshot.EndpointFamily != "async_media" || snapshot.InvocationMode != domain.InvocationModeAsync {
		t.Fatalf("snapshot route = %s/%s/%s, want generic async media", snapshot.AdapterID, snapshot.EndpointFamily, snapshot.InvocationMode)
	}
	if snapshot.Source != "manual" || snapshot.Confidence != "high" || snapshot.Metadata["profile_record_id"] != uint64(99) {
		t.Fatalf("snapshot metadata/source = %#v/%s/%s, want profile record metadata", snapshot.Metadata, snapshot.Source, snapshot.Confidence)
	}
}

func TestSnapshotRoundTripJSONMap(t *testing.T) {
	original := Snapshot{
		ID:               "profile-1",
		Version:          SnapshotVersion,
		Source:           "heuristic",
		Confidence:       "medium",
		AdapterID:        "generic-async-media",
		ProviderProtocol: domain.ProtocolAsyncMedia,
		EndpointFamily:   "async_media",
		InvocationMode:   domain.InvocationModeAsync,
		RequestShape:     "async_media.generic",
		TimeoutMillis:    120000,
		ArtifactPolicy:   map[string]any{"collect": true},
	}
	decoded, ok := FromJSONMap(datatypes.JSONMap(ToJSONMap(original)))
	if !ok {
		t.Fatal("FromJSONMap returned ok=false")
	}
	if decoded.AdapterID != original.AdapterID || decoded.InvocationMode != original.InvocationMode || decoded.EndpointFamily != original.EndpointFamily {
		t.Fatalf("decoded = %#v, want %#v", decoded, original)
	}
}
