package assertions

import (
	"testing"

	"gorm.io/datatypes"

	"model-test-platform/server/internal/domain"
)

func TestEvaluateSupportedAssertionKinds(t *testing.T) {
	assertions := []domain.Assertion{
		{ID: 1, Kind: KindContains, Path: "content", Expected: datatypes.JSON(`"pong"`)},
		{ID: 2, Kind: KindRegex, Path: "content", Expected: datatypes.JSON(`"p.ng"`)},
		{ID: 3, Kind: KindJSONPath, Path: "output.choices[0].finish_reason", Expected: datatypes.JSON(`"stop"`)},
		{ID: 4, Kind: KindJSONSchema, Path: "output", Expected: datatypes.JSON(`{"type":"object","required":["choices"]}`)},
		{ID: 5, Kind: KindUsageField, Path: "usage.total_tokens", Expected: datatypes.JSON(`1`), Config: map[string]any{"operator": "gte"}},
		{ID: 6, Kind: KindArtifactExists, Expected: datatypes.JSON(`{"kind":"image","mime_type":"image/png"}`)},
		{ID: 7, Kind: KindStatusCode, Expected: datatypes.JSON(`200`)},
		{ID: 8, Kind: KindErrorClass, Expected: datatypes.JSON(`"RATE_LIMIT"`)},
	}
	result := Evaluate(assertions, Evidence{
		Content:    "pong",
		StatusCode: 200,
		ErrorClass: "RATE_LIMIT",
		Output: map[string]any{
			"choices": []any{
				map[string]any{"finish_reason": "stop"},
			},
		},
		Usage: map[string]any{"total_tokens": int64(3)},
		Artifacts: []ArtifactEvidence{
			{ID: "artifact-1", Kind: "image", MIMEType: "image/png"},
		},
	})

	if !result.Passed {
		t.Fatalf("expected all assertions to pass: %#v", result)
	}
	if result.Total != 8 || result.PassedCount != 8 || result.FailedCount != 0 {
		t.Fatalf("unexpected counts: %#v", result)
	}
	if result.Summary()["status"] != "passed" {
		t.Fatalf("unexpected summary: %#v", result.Summary())
	}
}

func TestEvaluateFailure(t *testing.T) {
	result := Evaluate([]domain.Assertion{
		{ID: 1, Kind: KindContains, Path: "content", Expected: datatypes.JSON(`"needle"`)},
	}, Evidence{Content: "haystack"})

	if result.Passed {
		t.Fatal("expected assertion to fail")
	}
	if result.FailedCount != 1 {
		t.Fatalf("failed count = %d, want 1", result.FailedCount)
	}
	if result.Items[0].Message == "" {
		t.Fatal("expected failure message")
	}
}

func TestEvaluateUnsupportedKindFails(t *testing.T) {
	result := Evaluate([]domain.Assertion{
		{ID: 1, Kind: "semantic_score", Expected: datatypes.JSON(`{}`)},
	}, Evidence{})

	if result.Passed {
		t.Fatal("unsupported assertion should fail")
	}
	if result.Items[0].Message == "" {
		t.Fatal("expected unsupported kind message")
	}
}

func TestEvaluateUsageFieldComparisonFailures(t *testing.T) {
	result := Evaluate([]domain.Assertion{
		{ID: 1, Kind: KindUsageField, Path: "usage.total_tokens", Expected: datatypes.JSON(`10`), Config: map[string]any{"operator": "gte"}},
		{ID: 2, Kind: KindUsageField, Path: "usage.details.cached_tokens", Expected: datatypes.JSON(`1`), Config: map[string]any{"operator": "exists"}},
	}, Evidence{
		Usage: map[string]any{
			"total_tokens": int64(5),
			"details":      map[string]any{},
		},
	})

	if result.Passed {
		t.Fatal("expected usage assertions to fail")
	}
	if result.FailedCount != 2 {
		t.Fatalf("failed count = %d, want 2", result.FailedCount)
	}
}

func TestEvaluateJSONSchemaFailure(t *testing.T) {
	result := Evaluate([]domain.Assertion{
		{ID: 1, Kind: KindJSONSchema, Path: "output", Expected: datatypes.JSON(`{"type":"object","required":["answer"]}`)},
	}, Evidence{Output: map[string]any{"message": "pong"}})

	if result.Passed {
		t.Fatal("expected schema assertion to fail")
	}
	if result.Items[0].Message == "" {
		t.Fatal("expected schema failure message")
	}
}

func TestEvaluateArtifactExistsFailure(t *testing.T) {
	result := Evaluate([]domain.Assertion{
		{ID: 1, Kind: KindArtifactExists, Expected: datatypes.JSON(`{"kind":"video","mime_type":"video/mp4"}`)},
	}, Evidence{
		Artifacts: []ArtifactEvidence{{ID: "1", Kind: "image", MIMEType: "image/png"}},
	})

	if result.Passed {
		t.Fatal("expected artifact assertion to fail")
	}
	if result.Items[0].Actual == nil {
		t.Fatal("expected artifact match details")
	}
}

func TestEvaluateArtifactExistsIgnoresNonMatchConfig(t *testing.T) {
	result := Evaluate([]domain.Assertion{
		{
			ID:       1,
			Kind:     KindArtifactExists,
			Expected: datatypes.JSON(`{"kind":"image"}`),
			Config:   map[string]any{"severity": "warning"},
		},
	}, Evidence{
		Artifacts: []ArtifactEvidence{{ID: "1", Kind: "image", MIMEType: "image/png"}},
	})

	if !result.Passed {
		t.Fatalf("expected artifact assertion to ignore non-match config: %#v", result)
	}
}
