package adapters

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"

	"model-test-platform/server/internal/domain"
)

func TestNewAPICompatibleUnwrapsGatewayEnvelopeAndClassifiesErrors(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = fmt.Fprint(w, `{"code":0,"message":"ok","data":[{"id":"gpt-newapi","owned_by":"gateway"}]}`)
		case "/v1/chat/completions":
			_, _ = fmt.Fprint(w, `{"code":10029,"message":"rate limit sk-test-secret123456"}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	adapter := NewNewAPICompatibleAdapter(server.Client())
	config := ProviderConfig{BaseURL: server.URL, APIKey: "sk-test"}
	models, err := adapter.ListModels(context.Background(), ListModelsRequest{Config: config})
	if err != nil {
		t.Fatalf("ListModels returned error: %v", err)
	}
	if len(models.Models) != 1 || models.Models[0].ExternalID != "gpt-newapi" {
		t.Fatalf("models = %#v, want wrapped NewAPI model", models.Models)
	}
	result, err := adapter.Invoke(context.Background(), InvokeRequest{
		Config:      config,
		Model:       "gpt-newapi",
		Capability:  domain.CapabilityChat,
		RequestBody: map[string]any{"messages": []map[string]string{{"role": "user", "content": "ping"}}},
	})
	if err == nil {
		t.Fatal("Invoke returned nil error, want gateway failure")
	}
	if result.ErrorClass != domain.ErrorRateLimit {
		t.Fatalf("error class = %s, want RATE_LIMIT", result.ErrorClass)
	}
	if result.ErrorMessage == "rate limit sk-test-secret123456" {
		t.Fatal("gateway error leaked secret")
	}
}

func TestTuziKeyCheckMergesAccountBalanceWhenAvailable(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			_, _ = fmt.Fprint(w, `{"data":[{"id":"gpt-tuzi","owned_by":"tuzi"}]}`)
		case "/v1/user/self":
			_, _ = fmt.Fprint(w, `{"code":0,"data":{"balance":12.5,"quota":{"daily":100}}}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	adapter := NewTuziCompatibleAdapter(server.Client())
	result, err := adapter.CheckKey(context.Background(), KeyCheckRequest{Config: ProviderConfig{BaseURL: server.URL, APIKey: "sk-test"}})
	if err != nil {
		t.Fatalf("CheckKey returned error: %v", err)
	}
	if result.Balance == nil || *result.Balance != 12.5 {
		t.Fatalf("balance = %#v, want 12.5", result.Balance)
	}
	if result.Permissions["account_metadata"] != true || len(result.ModelIDs) != 1 || result.ModelIDs[0] != "gpt-tuzi" {
		t.Fatalf("result = %#v, want account metadata and model IDs", result)
	}
}
