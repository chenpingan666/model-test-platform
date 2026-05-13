package templates

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"gorm.io/datatypes"

	"model-test-platform/server/internal/domain"
)

func TestRenderSubstitutesModelProviderKeyFixtureSuiteAndRuntime(t *testing.T) {
	service := NewService(nil)
	service.now = func() time.Time { return time.Date(2026, 5, 9, 10, 11, 12, 0, time.UTC) }

	body, err := service.Render(context.Background(), RenderInput{
		Template: datatypes.JSON(`{
			"model": "{{model.external_id}}",
			"messages": [
				{"role": "system", "content": "suite {{suite.name}} via {{provider.name}}"},
				{"role": "user", "content": "{{fixture.prompt.text}} using key {{key.suffix}} at {{runtime.now}}"}
			],
			"temperature": "{{runtime.temperature}}",
			"metadata": {
				"capability": "{{runtime.capability}}",
				"run_id": "{{runtime.run.id}}"
			}
		}`),
		Model: domain.Model{
			ID:         30,
			ExternalID: "gpt-4o-mini",
		},
		Provider: domain.Provider{
			ID:       10,
			Name:     "openai-main",
			Protocol: domain.ProtocolOpenAICompatible,
		},
		ProviderKey: domain.ProviderKey{
			ID:        20,
			Name:      "primary",
			KeySuffix: "abcd",
		},
		Fixtures: map[string]any{
			"prompt": map[string]any{"text": "Say pong"},
		},
		Suite: domain.Suite{ID: 40, Name: "smoke"},
		Run:   domain.Run{ID: 50},
		Job:   domain.Job{ID: 60, Capability: domain.CapabilityChat},
		Runtime: map[string]any{
			"temperature": 0.2,
		},
	})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	if body["model"] != "gpt-4o-mini" {
		t.Fatalf("model = %#v, want gpt-4o-mini", body["model"])
	}
	messages := body["messages"].([]any)
	if messages[0].(map[string]any)["content"] != "suite smoke via openai-main" {
		t.Fatalf("system message = %#v", messages[0])
	}
	if messages[1].(map[string]any)["content"] != "Say pong using key abcd at 2026-05-09T10:11:12Z" {
		t.Fatalf("user message = %#v", messages[1])
	}
	if body["temperature"] != 0.2 {
		t.Fatalf("temperature = %#v, want numeric 0.2", body["temperature"])
	}
	metadata := body["metadata"].(map[string]any)
	if metadata["capability"] != domain.CapabilityChat || metadata["run_id"] != uint64(50) {
		t.Fatalf("metadata = %#v", metadata)
	}
	assertJSONRoundTrips(t, body)
}

func TestRenderWholePlaceholderPreservesFixtureObject(t *testing.T) {
	body, err := Render(context.Background(), RenderInput{
		Template: datatypes.JSON(`{
			"image": "{{fixture.image}}",
			"first_label": "{{fixture.examples[0].label}}"
		}`),
		Fixtures: map[string]any{
			"image": map[string]any{
				"url":       "artifact://fixtures/1",
				"mime_type": "image/png",
			},
			"examples": []any{
				map[string]any{"label": "cat"},
			},
		},
	})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	image := body["image"].(map[string]any)
	if image["url"] != "artifact://fixtures/1" || image["mime_type"] != "image/png" {
		t.Fatalf("image = %#v", image)
	}
	if body["first_label"] != "cat" {
		t.Fatalf("first_label = %#v, want cat", body["first_label"])
	}
}

func TestRenderLoadsFixtureFromLoader(t *testing.T) {
	var loaded FixtureRef
	service := NewService(FixtureLoaderFunc(func(_ context.Context, ref FixtureRef) (any, error) {
		loaded = ref
		return map[string]any{"text": "loaded prompt"}, nil
	}))

	body, err := service.Render(context.Background(), RenderInput{
		Template:    datatypes.JSON(`{"messages":[{"role":"user","content":"{{fixture.prompt.text}}"}]}`),
		FixtureRefs: datatypes.JSONMap{"prompt": map[string]any{"id": float64(7), "kind": "text"}},
	})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}

	if loaded.Name != "prompt" || loaded.ID != 7 || loaded.Kind != "text" {
		t.Fatalf("loaded ref = %#v", loaded)
	}
	messages := body["messages"].([]any)
	if messages[0].(map[string]any)["content"] != "loaded prompt" {
		t.Fatalf("message = %#v", messages[0])
	}
}

func TestRenderLoadsFixtureFromFixtureIDAlias(t *testing.T) {
	var loaded FixtureRef
	service := NewService(FixtureLoaderFunc(func(_ context.Context, ref FixtureRef) (any, error) {
		loaded = ref
		return map[string]any{"text": "loaded by alias"}, nil
	}))

	body, err := service.Render(context.Background(), RenderInput{
		Template:    datatypes.JSON(`{"content":"{{fixture.prompt.text}}"}`),
		FixtureRefs: datatypes.JSONMap{"prompt": map[string]any{"fixtureId": "11", "kind": "text"}},
	})
	if err != nil {
		t.Fatalf("Render() error = %v", err)
	}
	if loaded.ID != 11 || loaded.Name != "prompt" || loaded.Kind != "text" {
		t.Fatalf("loaded ref = %#v, want fixtureId alias", loaded)
	}
	if body["content"] != "loaded by alias" {
		t.Fatalf("body = %#v, want loaded content", body)
	}
}

func TestRenderMissingVariableReturnsValidationError(t *testing.T) {
	_, err := Render(context.Background(), RenderInput{
		Template: datatypes.JSON(`{"messages":[{"role":"user","content":"{{fixture.prompt.text}}"}]}`),
	})
	if err == nil {
		t.Fatal("expected validation error")
	}
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("error = %v, want ErrValidation", err)
	}
	var validationErr *ValidationError
	if !errors.As(err, &validationErr) {
		t.Fatalf("error = %T, want *ValidationError", err)
	}
	if validationErr.Fields["variable"] != "fixture.prompt.text" {
		t.Fatalf("validation fields = %#v", validationErr.Fields)
	}
}

func TestRenderFixtureLoaderFailureIsValidationError(t *testing.T) {
	service := NewService(FixtureLoaderFunc(func(context.Context, FixtureRef) (any, error) {
		return nil, ErrFixtureNotFound
	}))

	_, err := service.Render(context.Background(), RenderInput{
		Template:    datatypes.JSON(`{"content":"{{fixture.prompt.text}}"}`),
		FixtureRefs: datatypes.JSONMap{"prompt": map[string]any{"id": float64(9), "kind": "text"}},
	})
	if err == nil {
		t.Fatal("expected validation error")
	}
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("error = %v, want ErrValidation", err)
	}
}

func TestRenderRejectsInvalidTemplateOutput(t *testing.T) {
	_, err := Render(context.Background(), RenderInput{
		Template: datatypes.JSON(`["{{model.external_id}}"]`),
		Model:    domain.Model{ExternalID: "gpt-4o-mini"},
	})
	if err == nil {
		t.Fatal("expected validation error")
	}
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("error = %v, want ErrValidation", err)
	}
}

func TestRenderRejectsInvalidJSON(t *testing.T) {
	_, err := Render(context.Background(), RenderInput{
		Template: datatypes.JSON(`{"model":`),
	})
	if err == nil {
		t.Fatal("expected validation error")
	}
	if !errors.Is(err, ErrValidation) {
		t.Fatalf("error = %v, want ErrValidation", err)
	}
}

func assertJSONRoundTrips(t *testing.T, body map[string]any) {
	t.Helper()
	bytes, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("Marshal() error = %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal(bytes, &decoded); err != nil {
		t.Fatalf("Unmarshal() error = %v", err)
	}
}
