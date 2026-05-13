package costs

import (
	"testing"

	"model-test-platform/server/internal/adapters"
	"model-test-platform/server/internal/domain"
)

func TestEstimateTokenCostFromPromptAndCompletionUsage(t *testing.T) {
	inputPrice := 0.001
	outputPrice := 0.002
	promptTokens := int64(100)
	completionTokens := int64(50)

	estimate := NewService().Estimate(
		domain.Job{ID: 10, RunID: 20},
		domain.Result{ID: 30},
		&domain.ModelPricing{
			ID:                   40,
			Currency:             "USD",
			InputTokenUnitPrice:  &inputPrice,
			OutputTokenUnitPrice: &outputPrice,
		},
		adapters.Usage{
			PromptTokens:     &promptTokens,
			CompletionTokens: &completionTokens,
		},
	)

	if estimate.Unavailable {
		t.Fatalf("estimate unavailable = true, reason %q", estimate.Reason)
	}
	if estimate.Amount == nil || *estimate.Amount != 0.2 {
		t.Fatalf("amount = %v, want 0.2", estimate.Amount)
	}
	if estimate.RunID != 20 || estimate.JobID != 10 {
		t.Fatalf("ids = run %d job %d, want run 20 job 10", estimate.RunID, estimate.JobID)
	}
	if estimate.ResultID == nil || *estimate.ResultID != 30 {
		t.Fatalf("result id = %v, want 30", estimate.ResultID)
	}
	if estimate.ModelPricingID == nil || *estimate.ModelPricingID != 40 {
		t.Fatalf("model pricing id = %v, want 40", estimate.ModelPricingID)
	}
	if estimate.Currency != "USD" {
		t.Fatalf("currency = %q, want USD", estimate.Currency)
	}
	if estimate.Inputs["prompt_tokens"] != promptTokens || estimate.Inputs["completion_tokens"] != completionTokens {
		t.Fatalf("unexpected inputs: %#v", estimate.Inputs)
	}
}

func TestEstimateTokenCostFromTotalUsageWhenPricesMatch(t *testing.T) {
	price := 0.001
	totalTokens := int64(25)

	estimate := NewService().Estimate(
		domain.Job{ID: 1, RunID: 2},
		domain.Result{},
		&domain.ModelPricing{
			InputTokenUnitPrice:  &price,
			OutputTokenUnitPrice: &price,
		},
		adapters.Usage{TotalTokens: &totalTokens},
	)

	if estimate.Unavailable {
		t.Fatalf("estimate unavailable = true, reason %q", estimate.Reason)
	}
	if estimate.Amount == nil || *estimate.Amount != 0.025 {
		t.Fatalf("amount = %v, want 0.025", estimate.Amount)
	}
	if estimate.ResultID != nil {
		t.Fatalf("result id = %v, want nil for unsaved result", estimate.ResultID)
	}
	if estimate.Currency != "USD" {
		t.Fatalf("currency = %q, want default USD", estimate.Currency)
	}
}

func TestEstimateUnavailableWithoutPricing(t *testing.T) {
	totalTokens := int64(1)

	estimate := NewService().Estimate(
		domain.Job{ID: 1, RunID: 2},
		domain.Result{ID: 3},
		nil,
		adapters.Usage{TotalTokens: &totalTokens},
	)

	if !estimate.Unavailable || estimate.Reason != ReasonPricingUnavailable {
		t.Fatalf("unavailable = %v reason = %q, want pricing unavailable", estimate.Unavailable, estimate.Reason)
	}
	if estimate.Amount != nil {
		t.Fatalf("amount = %v, want nil", estimate.Amount)
	}
}

func TestEstimateUnavailableWithoutUsage(t *testing.T) {
	price := 0.001

	estimate := NewService().Estimate(
		domain.Job{ID: 1, RunID: 2},
		domain.Result{},
		&domain.ModelPricing{
			Currency:             "EUR",
			InputTokenUnitPrice:  &price,
			OutputTokenUnitPrice: &price,
		},
		adapters.Usage{},
	)

	if !estimate.Unavailable || estimate.Reason != ReasonUsageUnavailable {
		t.Fatalf("unavailable = %v reason = %q, want usage unavailable", estimate.Unavailable, estimate.Reason)
	}
	if estimate.Currency != "EUR" {
		t.Fatalf("currency = %q, want EUR", estimate.Currency)
	}
}

func TestEstimateUnavailableWhenOnlyUsageDetailsExist(t *testing.T) {
	price := 0.001

	estimate := NewService().Estimate(
		domain.Job{ID: 1, RunID: 2},
		domain.Result{},
		&domain.ModelPricing{
			InputTokenUnitPrice:  &price,
			OutputTokenUnitPrice: &price,
		},
		adapters.Usage{Details: map[string]any{"provider": "reported"}},
	)

	if !estimate.Unavailable || estimate.Reason != ReasonTokenUsageUnavailable {
		t.Fatalf("unavailable = %v reason = %q, want token usage unavailable", estimate.Unavailable, estimate.Reason)
	}
}

func TestEstimateUnavailableWhenTokenPriceMissing(t *testing.T) {
	inputPrice := 0.001
	completionTokens := int64(10)

	estimate := NewService().Estimate(
		domain.Job{ID: 1, RunID: 2},
		domain.Result{},
		&domain.ModelPricing{InputTokenUnitPrice: &inputPrice},
		adapters.Usage{CompletionTokens: &completionTokens},
	)

	if !estimate.Unavailable || estimate.Reason != ReasonTokenPricingUnavailable {
		t.Fatalf("unavailable = %v reason = %q, want token pricing unavailable", estimate.Unavailable, estimate.Reason)
	}
}

func TestEstimateUnavailableForTotalTokensWithSplitPricing(t *testing.T) {
	inputPrice := 0.001
	outputPrice := 0.002
	totalTokens := int64(10)

	estimate := NewService().Estimate(
		domain.Job{ID: 1, RunID: 2},
		domain.Result{},
		&domain.ModelPricing{
			InputTokenUnitPrice:  &inputPrice,
			OutputTokenUnitPrice: &outputPrice,
		},
		adapters.Usage{TotalTokens: &totalTokens},
	)

	if !estimate.Unavailable || estimate.Reason != ReasonTokenPricingUnavailable {
		t.Fatalf("unavailable = %v reason = %q, want token pricing unavailable", estimate.Unavailable, estimate.Reason)
	}
}

func TestEstimateCountsZeroTokenPointersAsAvailableUsage(t *testing.T) {
	price := 0.001
	promptTokens := int64(0)

	estimate := NewService().Estimate(
		domain.Job{ID: 1, RunID: 2},
		domain.Result{},
		&domain.ModelPricing{
			InputTokenUnitPrice:  &price,
			OutputTokenUnitPrice: &price,
		},
		adapters.Usage{PromptTokens: &promptTokens},
	)

	if estimate.Unavailable {
		t.Fatalf("estimate unavailable = true, reason %q", estimate.Reason)
	}
	if estimate.Amount == nil || *estimate.Amount != 0 {
		t.Fatalf("amount = %v, want 0", estimate.Amount)
	}
}
