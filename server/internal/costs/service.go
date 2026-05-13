package costs

import (
	"gorm.io/datatypes"

	"model-test-platform/server/internal/adapters"
	"model-test-platform/server/internal/domain"
)

const (
	ReasonPricingUnavailable      = "pricing_unavailable"
	ReasonUsageUnavailable        = "usage_unavailable"
	ReasonTokenUsageUnavailable   = "token_usage_unavailable"
	ReasonTokenPricingUnavailable = "token_pricing_unavailable"
)

const defaultCurrency = "USD"

type Service struct{}

func NewService() Service {
	return Service{}
}

func (Service) Estimate(job domain.Job, result domain.Result, pricing *domain.ModelPricing, usage adapters.Usage) domain.CostEstimate {
	estimate := domain.CostEstimate{
		RunID:  job.RunID,
		JobID:  job.ID,
		Inputs: estimateInputs(pricing, usage),
	}
	if result.ID != 0 {
		estimate.ResultID = &result.ID
	}

	if pricing == nil {
		return unavailable(estimate, defaultCurrency, ReasonPricingUnavailable)
	}
	estimate.Currency = currency(pricing.Currency)
	if pricing.ID != 0 {
		estimate.ModelPricingID = &pricing.ID
	}

	if !hasUsage(usage) {
		return unavailable(estimate, estimate.Currency, ReasonUsageUnavailable)
	}

	amount, ok := tokenAmount(pricing, usage)
	if !ok {
		if usage.PromptTokens == nil && usage.CompletionTokens == nil && usage.TotalTokens == nil {
			return unavailable(estimate, estimate.Currency, ReasonTokenUsageUnavailable)
		}
		return unavailable(estimate, estimate.Currency, ReasonTokenPricingUnavailable)
	}

	estimate.Amount = &amount
	return estimate
}

func tokenAmount(pricing *domain.ModelPricing, usage adapters.Usage) (float64, bool) {
	var amount float64
	var priced bool

	if usage.PromptTokens != nil {
		if pricing.InputTokenUnitPrice == nil {
			return 0, false
		}
		amount += float64(*usage.PromptTokens) * *pricing.InputTokenUnitPrice
		priced = true
	}

	if usage.CompletionTokens != nil {
		if pricing.OutputTokenUnitPrice == nil {
			return 0, false
		}
		amount += float64(*usage.CompletionTokens) * *pricing.OutputTokenUnitPrice
		priced = true
	}

	if !priced && usage.TotalTokens != nil {
		if pricing.InputTokenUnitPrice == nil || pricing.OutputTokenUnitPrice == nil || *pricing.InputTokenUnitPrice != *pricing.OutputTokenUnitPrice {
			return 0, false
		}
		amount = float64(*usage.TotalTokens) * *pricing.InputTokenUnitPrice
		priced = true
	}

	return amount, priced
}

func unavailable(estimate domain.CostEstimate, currencyValue string, reason string) domain.CostEstimate {
	estimate.Currency = currency(currencyValue)
	estimate.Unavailable = true
	estimate.Reason = reason
	return estimate
}

func hasUsage(usage adapters.Usage) bool {
	return usage.PromptTokens != nil || usage.CompletionTokens != nil || usage.TotalTokens != nil || len(usage.Details) > 0
}

func currency(value string) string {
	if value == "" {
		return defaultCurrency
	}
	return value
}

func estimateInputs(pricing *domain.ModelPricing, usage adapters.Usage) datatypes.JSONMap {
	inputs := datatypes.JSONMap{
		"prompt_tokens":     int64PtrValue(usage.PromptTokens),
		"completion_tokens": int64PtrValue(usage.CompletionTokens),
		"total_tokens":      int64PtrValue(usage.TotalTokens),
	}
	if pricing != nil {
		inputs["model_pricing_id"] = pricing.ID
		inputs["input_token_unit_price"] = float64PtrValue(pricing.InputTokenUnitPrice)
		inputs["output_token_unit_price"] = float64PtrValue(pricing.OutputTokenUnitPrice)
	}
	return inputs
}

func int64PtrValue(value *int64) any {
	if value == nil {
		return nil
	}
	return *value
}

func float64PtrValue(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}
