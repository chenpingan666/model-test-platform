package adapters

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"model-test-platform/server/internal/domain"
)

func TestOpenAIListModelsAndInvokeSuccess(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer sk-test" {
			t.Fatalf("Authorization = %q", got)
		}
		switch r.URL.Path {
		case "/v1/models":
			_, _ = fmt.Fprint(w, `{"data":[{"id":"gpt-test","owned_by":"unit","created":1710000000}]}`)
		case "/v1/chat/completions":
			_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"pong"}}],"usage":{"prompt_tokens":2,"completion_tokens":3,"total_tokens":5}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	adapter := NewOpenAICompatibleAdapter(server.Client())
	config := ProviderConfig{BaseURL: server.URL, APIKey: "sk-test"}

	models, err := adapter.ListModels(context.Background(), ListModelsRequest{Config: config})
	if err != nil {
		t.Fatalf("ListModels() error = %v", err)
	}
	if len(models.Models) != 1 || models.Models[0].ExternalID != "gpt-test" {
		t.Fatalf("ListModels() = %#v", models.Models)
	}

	result, err := adapter.Invoke(context.Background(), InvokeRequest{
		Config:      config,
		Model:       "gpt-test",
		Capability:  domain.CapabilityChat,
		RequestBody: map[string]any{"messages": []map[string]string{{"role": "user", "content": "ping"}}},
	})
	if err != nil {
		t.Fatalf("Invoke() error = %v", err)
	}
	if result.Content != "pong" {
		t.Fatalf("Content = %q, want pong", result.Content)
	}
	if result.Usage.TotalTokens == nil || *result.Usage.TotalTokens != 5 {
		t.Fatalf("TotalTokens = %#v, want 5", result.Usage.TotalTokens)
	}
}

func TestOpenAIBaseURLVersionHandling(t *testing.T) {
	requestPaths := make([]string, 0, 2)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requestPaths = append(requestPaths, r.URL.Path)
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		_, _ = fmt.Fprint(w, `{"data":[]}`)
	}))
	defer server.Close()

	adapter := NewOpenAICompatibleAdapter(server.Client())
	if _, err := adapter.ListModels(context.Background(), ListModelsRequest{Config: ProviderConfig{BaseURL: server.URL, APIKey: "sk-test"}}); err != nil {
		t.Fatalf("ListModels(root base) error = %v", err)
	}
	if _, err := adapter.ListModels(context.Background(), ListModelsRequest{Config: ProviderConfig{BaseURL: server.URL + "/v1", APIKey: "sk-test"}}); err != nil {
		t.Fatalf("ListModels(versioned base) error = %v", err)
	}
	if len(requestPaths) != 2 {
		t.Fatalf("request paths = %#v", requestPaths)
	}
	for _, path := range requestPaths {
		if path != "/v1/models" {
			t.Fatalf("path = %q, want /v1/models", path)
		}
	}
}

func TestOpenAIErrorClassification(t *testing.T) {
	tests := []struct {
		name       string
		statusCode int
		want       domain.ErrorClass
	}{
		{name: "auth", statusCode: http.StatusUnauthorized, want: domain.ErrorConfigAuth},
		{name: "rate limit", statusCode: http.StatusTooManyRequests, want: domain.ErrorRateLimit},
		{name: "upstream", statusCode: http.StatusBadGateway, want: domain.ErrorUpstream5xx},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.statusCode)
				_, _ = fmt.Fprint(w, `{"error":{"message":"failure sk-test-secret123456"}}`)
			}))
			defer server.Close()
			adapter := NewOpenAICompatibleAdapter(server.Client())
			result, err := adapter.Invoke(context.Background(), InvokeRequest{
				Config:      ProviderConfig{BaseURL: server.URL, APIKey: "sk-test"},
				Model:       "gpt-test",
				Capability:  domain.CapabilityChat,
				RequestBody: map[string]any{"messages": []map[string]string{{"role": "user", "content": "ping"}}},
			})
			if err == nil {
				t.Fatal("Invoke() succeeded")
			}
			if result.ErrorClass != tt.want {
				t.Fatalf("ErrorClass = %s, want %s", result.ErrorClass, tt.want)
			}
			if result.ErrorMessage == "failure sk-test-secret123456" {
				t.Fatal("error message leaked secret")
			}
		})
	}
}

func TestOpenAIUnsupportedCapability(t *testing.T) {
	adapter := NewOpenAICompatibleAdapter(nil)
	_, err := adapter.Invoke(context.Background(), InvokeRequest{
		Config:     ProviderConfig{BaseURL: "http://example.test"},
		Capability: domain.CapabilityAudio,
	})
	if !errors.Is(err, ErrUnsupportedCapability) {
		t.Fatalf("Invoke() error = %v, want ErrUnsupportedCapability", err)
	}
}

func TestOpenAIEmbeddingAndImageInvoke(t *testing.T) {
	var imageBody map[string]any
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/embeddings":
			_, _ = fmt.Fprint(w, `{"data":[{"embedding":[0.1,0.2]}],"usage":{"prompt_tokens":4,"total_tokens":4}}`)
		case "/v1/images/generations":
			if err := json.NewDecoder(r.Body).Decode(&imageBody); err != nil {
				t.Fatalf("decode image request: %v", err)
			}
			_, _ = fmt.Fprint(w, `{"data":[{"url":"https://cdn.example.test/image.png"}]}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	adapter := NewOpenAICompatibleAdapter(server.Client())
	config := ProviderConfig{BaseURL: server.URL, APIKey: "sk-test"}
	embedding, err := adapter.Invoke(context.Background(), InvokeRequest{
		Config:      config,
		Model:       "text-embedding-test",
		Capability:  domain.CapabilityEmbedding,
		RequestBody: map[string]any{"input": "ping"},
	})
	if err != nil {
		t.Fatalf("embedding Invoke() error = %v", err)
	}
	if embedding.Content != "embedding vectors: 1" || embedding.Usage.TotalTokens == nil || *embedding.Usage.TotalTokens != 4 {
		t.Fatalf("embedding result = %#v", embedding)
	}
	image, err := adapter.Invoke(context.Background(), InvokeRequest{
		Config:      config,
		Model:       "image-test",
		Capability:  domain.CapabilityImage,
		RequestBody: map[string]any{"messages": []any{map[string]any{"role": "user", "content": "ping image"}}},
	})
	if err != nil {
		t.Fatalf("image Invoke() error = %v", err)
	}
	if len(image.Artifacts) != 1 || image.Artifacts[0].SourceURL != "https://cdn.example.test/image.png" {
		t.Fatalf("image artifacts = %#v", image.Artifacts)
	}
	if imageBody["prompt"] != "ping image" || imageBody["model"] != "image-test" {
		t.Fatalf("image request body = %#v, want normalized prompt and model", imageBody)
	}
	if _, exists := imageBody["messages"]; exists {
		t.Fatalf("image request body = %#v, should not include chat messages", imageBody)
	}
}

func TestOpenAIImageResultParsesBase64AndSanitizesPayload(t *testing.T) {
	encoded := base64.StdEncoding.EncodeToString([]byte("svg-bytes"))
	result, err := parseImageResult([]byte(fmt.Sprintf(`{"data":[{"b64_json":"data:image/svg+xml;base64,%s"}]}`, encoded)))
	if err != nil {
		t.Fatalf("parseImageResult() error = %v", err)
	}
	if len(result.Artifacts) != 1 {
		t.Fatalf("artifacts = %#v, want one", result.Artifacts)
	}
	artifact := result.Artifacts[0]
	if artifact.MIMEType != "image/svg+xml" || artifact.SizeBytes != int64(len("svg-bytes")) || artifact.Body == nil {
		t.Fatalf("artifact = %#v, want decoded svg body", artifact)
	}
	body, err := io.ReadAll(artifact.Body)
	if err != nil {
		t.Fatalf("read artifact body: %v", err)
	}
	if string(body) != "svg-bytes" {
		t.Fatalf("artifact body = %q", body)
	}
	if _, exists := artifact.Metadata["b64_json"]; exists {
		t.Fatalf("metadata leaked b64_json: %#v", artifact.Metadata)
	}
	data := result.Output["data"].([]any)
	entry := data[0].(map[string]any)
	if redacted, ok := entry["b64_json"].(map[string]any); ok && redacted["redacted"] != true {
		t.Fatalf("redacted output = %#v", redacted)
	} else if !ok {
		t.Fatalf("output did not redact b64_json: %#v", entry)
	}
}

func TestOpenAIImageResultDetectsURLMIMEType(t *testing.T) {
	result, err := parseImageResult([]byte(`{"data":[{"url":"https://cdn.example.test/image.svg?token=secret"}]}`))
	if err != nil {
		t.Fatalf("parseImageResult() error = %v", err)
	}
	if len(result.Artifacts) != 1 || result.Artifacts[0].MIMEType != "image/svg+xml" {
		t.Fatalf("artifacts = %#v, want svg mime", result.Artifacts)
	}
}

func TestOpenAIInvokeTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(50 * time.Millisecond)
		_, _ = fmt.Fprint(w, `{}`)
	}))
	defer server.Close()
	adapter := NewOpenAICompatibleAdapter(&http.Client{Timeout: 5 * time.Millisecond})
	result, err := adapter.Invoke(context.Background(), InvokeRequest{
		Config:      ProviderConfig{BaseURL: server.URL, APIKey: "sk-test"},
		Model:       "gpt-test",
		Capability:  domain.CapabilityChat,
		RequestBody: map[string]any{"messages": []map[string]string{{"role": "user", "content": "ping"}}},
	})
	if err == nil {
		t.Fatal("Invoke() succeeded")
	}
	if result.ErrorClass != domain.ErrorTransientNetwork {
		t.Fatalf("ErrorClass = %s, want %s", result.ErrorClass, domain.ErrorTransientNetwork)
	}
}

func TestOpenAIInvokeUsesProviderConfigTimeout(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(20 * time.Millisecond)
		w.Header().Set("Content-Type", "application/json")
		_, _ = fmt.Fprint(w, `{"choices":[{"message":{"content":"ok"}}]}`)
	}))
	defer server.Close()
	adapter := NewOpenAICompatibleAdapter(&http.Client{Timeout: 5 * time.Millisecond})
	result, err := adapter.Invoke(context.Background(), InvokeRequest{
		Config:      ProviderConfig{BaseURL: server.URL, APIKey: "sk-test", Timeout: 200 * time.Millisecond},
		Model:       "gpt-test",
		Capability:  domain.CapabilityChat,
		RequestBody: map[string]any{"messages": []map[string]string{{"role": "user", "content": "ping"}}},
	})
	if err != nil {
		t.Fatalf("Invoke() returned error: %v", err)
	}
	if result.StatusCode != http.StatusOK || result.Content != "ok" {
		t.Fatalf("result = %#v, want successful response with provider timeout override", result)
	}
}

func TestOpenAIStreamSuccessAndInterruption(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hel\"}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"lo\"}}]}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer server.Close()
		adapter := NewOpenAICompatibleAdapter(server.Client())
		var events int
		result, err := adapter.InvokeStream(context.Background(), InvokeRequest{
			Config:      ProviderConfig{BaseURL: server.URL, APIKey: "sk-test"},
			Model:       "gpt-test",
			Capability:  domain.CapabilityChatStream,
			RequestBody: map[string]any{"messages": []map[string]string{{"role": "user", "content": "ping"}}},
		}, StreamEventSinkFunc(func(context.Context, StreamEvent) error {
			events++
			return nil
		}))
		if err != nil {
			t.Fatalf("InvokeStream() error = %v", err)
		}
		if result.Content != "hello" || result.StreamMetrics.EventCount != 2 || events != 3 {
			t.Fatalf("stream result = %#v, events=%d", result.StreamMetrics, events)
		}
	})

	t.Run("interrupted", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"partial\"}}]}\n\n")
		}))
		defer server.Close()
		adapter := NewOpenAICompatibleAdapter(server.Client())
		result, err := adapter.InvokeStream(context.Background(), InvokeRequest{
			Config:      ProviderConfig{BaseURL: server.URL, APIKey: "sk-test"},
			Model:       "gpt-test",
			Capability:  domain.CapabilityChatStream,
			RequestBody: map[string]any{"messages": []map[string]string{{"role": "user", "content": "ping"}}},
		}, nil)
		if err == nil {
			t.Fatal("InvokeStream() succeeded")
		}
		if result.ErrorClass != domain.ErrorStreamInterrupted {
			t.Fatalf("ErrorClass = %s, want %s", result.ErrorClass, domain.ErrorStreamInterrupted)
		}
		if result.StreamMetrics.PartialContent != "partial" {
			t.Fatalf("PartialContent = %q", result.StreamMetrics.PartialContent)
		}
	})

	t.Run("responses api text delta", func(t *testing.T) {
		server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"he\"}\n\n")
			_, _ = fmt.Fprint(w, "data: {\"type\":\"response.output_text.delta\",\"delta\":\"llo\"}\n\n")
			_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
		}))
		defer server.Close()
		adapter := NewOpenAICompatibleAdapter(server.Client())
		result, err := adapter.InvokeStream(context.Background(), InvokeRequest{
			Config:      ProviderConfig{BaseURL: server.URL, APIKey: "sk-test"},
			Model:       "gpt-test",
			Capability:  domain.CapabilityChatStream,
			RequestBody: map[string]any{"messages": []map[string]string{{"role": "user", "content": "ping"}}},
		}, nil)
		if err != nil {
			t.Fatalf("InvokeStream() error = %v", err)
		}
		if result.Content != "hello" {
			t.Fatalf("Content = %q, want hello", result.Content)
		}
		if result.RawResponse["events_preview"] == nil {
			t.Fatalf("RawResponse missing events preview: %#v", result.RawResponse)
		}
	})
}
