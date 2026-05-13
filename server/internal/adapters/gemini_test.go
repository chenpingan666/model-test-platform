package adapters

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"model-test-platform/server/internal/domain"
)

func TestGeminiListModelsInvokeAndStream(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("x-goog-api-key"); got != "sk-gemini" {
			t.Fatalf("x-goog-api-key = %q", got)
		}
		switch r.URL.Path {
		case "/v1beta/models":
			_, _ = fmt.Fprint(w, `{"models":[{"name":"models/gemini-test","displayName":"Gemini Test","supportedGenerationMethods":["generateContent","streamGenerateContent"]}]}`)
		case "/v1beta/models/gemini-test:generateContent":
			_, _ = fmt.Fprint(w, `{"candidates":[{"content":{"parts":[{"text":"pong"}]}}],"usageMetadata":{"promptTokenCount":2,"candidatesTokenCount":3,"totalTokenCount":5}}`)
		case "/v1beta/models/gemini-test:streamGenerateContent":
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"po\"}]}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"ng\"}]}}]}\n\n")
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	adapter := NewGeminiNativeAdapter(server.Client())
	config := ProviderConfig{BaseURL: server.URL + "/v1beta", APIKey: "sk-gemini"}
	models, err := adapter.ListModels(context.Background(), ListModelsRequest{Config: config})
	if err != nil {
		t.Fatalf("ListModels() error = %v", err)
	}
	if len(models.Models) != 1 || models.Models[0].ExternalID != "gemini-test" {
		t.Fatalf("models = %#v", models.Models)
	}
	result, err := adapter.Invoke(context.Background(), InvokeRequest{
		Config:      config,
		Model:       "gemini-test",
		Capability:  domain.CapabilityChat,
		RequestBody: map[string]any{"messages": []any{map[string]any{"role": "user", "content": "ping"}}},
	})
	if err != nil {
		t.Fatalf("Invoke() error = %v", err)
	}
	if result.Content != "pong" || result.Usage.TotalTokens == nil || *result.Usage.TotalTokens != 5 {
		t.Fatalf("result = %#v", result)
	}
	stream, err := adapter.InvokeStream(context.Background(), InvokeRequest{
		Config:      config,
		Model:       "gemini-test",
		Capability:  domain.CapabilityChatStream,
		RequestBody: map[string]any{"prompt": "ping"},
	}, nil)
	if err != nil {
		t.Fatalf("InvokeStream() error = %v", err)
	}
	if stream.Content != "pong" || stream.StreamMetrics.EventCount != 2 {
		t.Fatalf("stream = %#v", stream)
	}
}
