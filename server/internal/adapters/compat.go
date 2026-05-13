package adapters

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"strings"

	"model-test-platform/server/internal/domain"
	"model-test-platform/server/internal/security"
)

const (
	NewAPICompatibleAdapterID = "newapi-compatible"
	TuziCompatibleAdapterID   = "tuzi-compatible"
)

type NewAPICompatibleAdapter struct {
	*OpenAICompatibleAdapter
}

func NewNewAPICompatibleAdapter(client *http.Client) *NewAPICompatibleAdapter {
	base := NewOpenAICompatibleAdapter(client)
	base.id = NewAPICompatibleAdapterID
	base.protocols = []domain.ProtocolType{domain.ProtocolNewAPICompatible}
	base.bodyNormalizer = normalizeGatewayEnvelope
	return &NewAPICompatibleAdapter{OpenAICompatibleAdapter: base}
}

type TuziCompatibleAdapter struct {
	*OpenAICompatibleAdapter
}

func NewTuziCompatibleAdapter(client *http.Client) *TuziCompatibleAdapter {
	base := NewOpenAICompatibleAdapter(client)
	base.id = TuziCompatibleAdapterID
	base.protocols = []domain.ProtocolType{domain.ProtocolTuziCompatible}
	base.bodyNormalizer = normalizeGatewayEnvelope
	return &TuziCompatibleAdapter{OpenAICompatibleAdapter: base}
}

func (a *TuziCompatibleAdapter) CheckKey(ctx context.Context, req KeyCheckRequest) (KeyCheckResult, error) {
	result, err := a.OpenAICompatibleAdapter.CheckKey(ctx, req)
	account, accountErr := a.fetchAccount(ctx, req.Config)
	if accountErr == nil && len(account) > 0 {
		if result.Permissions == nil {
			result.Permissions = map[string]any{}
		}
		result.Permissions["account_metadata"] = true
		result.Quota = mergeStringAny(result.Quota, account)
		if balance := extractBalance(account); balance != nil {
			result.Balance = balance
		}
		result.RawEvidence = mergeStringAny(result.RawEvidence, map[string]any{"account": security.RedactMap(account)})
		return result, err
	}
	if result.Permissions == nil {
		result.Permissions = map[string]any{}
	}
	result.Permissions["account_metadata"] = false
	if accountErr != nil {
		result.Permissions["account_metadata_error"] = security.RedactString(accountErr.Error())
	}
	return result, err
}

func (a *TuziCompatibleAdapter) fetchAccount(ctx context.Context, config ProviderConfig) (map[string]any, error) {
	endpoints := tuziAccountEndpoints(config)
	var lastErr error
	for _, endpoint := range endpoints {
		reqCtx, cancel := contextWithAdapterTimeout(ctx, config)
		httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
		if err != nil {
			cancel()
			lastErr = err
			continue
		}
		applyHeaders(httpReq, config.APIKey, nil)
		resp, err := a.httpClient(config).Do(httpReq)
		cancel()
		if err != nil {
			lastErr = err
			continue
		}
		body, readErr := readLimited(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			lastErr = readErr
			continue
		}
		normalized, httpErr := normalizeGatewayEnvelope(resp.StatusCode, body)
		if httpErr != nil {
			lastErr = httpErr
			continue
		}
		account, err := parseAccountPayload(normalized)
		if err != nil {
			lastErr = err
			continue
		}
		account["endpoint"] = endpoint
		return account, nil
	}
	if lastErr == nil {
		lastErr = ErrUnsupportedCapability
	}
	return nil, lastErr
}

func tuziAccountEndpoints(config ProviderConfig) []string {
	rawEndpoints, _ := config.Metadata["account_endpoints"].([]any)
	endpoints := make([]string, 0, len(rawEndpoints)+4)
	for _, raw := range rawEndpoints {
		if endpoint, ok := raw.(string); ok && strings.TrimSpace(endpoint) != "" {
			endpoints = append(endpoints, endpoint)
		}
	}
	for _, path := range []string{"/user/self", "/dashboard/billing/credit_grants", "/account", "/balance"} {
		if endpoint, err := joinURL(config.BaseURL, path); err == nil {
			endpoints = append(endpoints, endpoint)
		}
	}
	return endpoints
}

func parseAccountPayload(body []byte) (map[string]any, error) {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, err
	}
	return security.RedactMap(parsed), nil
}

func extractBalance(values map[string]any) *float64 {
	for _, key := range []string{"balance", "total_available", "available", "credit", "quota", "amount"} {
		if value, ok := numericValue(values[key]); ok {
			return &value
		}
	}
	for _, raw := range values {
		nested, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		if value := extractBalance(nested); value != nil {
			return value
		}
	}
	return nil
}

func numericValue(raw any) (float64, bool) {
	switch typed := raw.(type) {
	case float64:
		return typed, true
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case json.Number:
		value, err := typed.Float64()
		return value, err == nil
	case string:
		value, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		return value, err == nil
	default:
		return 0, false
	}
}

func mergeStringAny(base map[string]any, extra map[string]any) map[string]any {
	if base == nil {
		base = map[string]any{}
	}
	for key, value := range extra {
		base[key] = value
	}
	return base
}
