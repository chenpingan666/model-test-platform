package ratelimit

import (
	"context"
	"encoding/json"
	"testing"

	"gorm.io/datatypes"
)

func TestNoopLimiterAllows(t *testing.T) {
	decision, err := NoopLimiter{}.Allow(context.Background(), "provider", 1, nil)
	if err != nil {
		t.Fatalf("Allow returned error: %v", err)
	}
	if !decision.Allowed {
		t.Fatalf("decision = %#v, want allowed", decision)
	}
}

func TestIntPolicyValueSupportsCommonShapes(t *testing.T) {
	value := json.Number("12")
	policy := datatypes.JSONMap{
		"requestsPerMinute": "10",
		"rpm":               value,
	}
	if got, ok := intPolicyValue(policy, "requests_per_minute", "requestsPerMinute"); !ok || got != 10 {
		t.Fatalf("requestsPerMinute = %d/%v, want 10/true", got, ok)
	}
	if got, ok := intPolicyValue(policy, "rpm"); !ok || got != 12 {
		t.Fatalf("rpm = %d/%v, want 12/true", got, ok)
	}
}

func TestSanitizeScope(t *testing.T) {
	if got := sanitize("Provider Key"); got != "provider_key" {
		t.Fatalf("sanitize = %q, want provider_key", got)
	}
	if got := sanitize(""); got != "unknown" {
		t.Fatalf("sanitize empty = %q, want unknown", got)
	}
}
