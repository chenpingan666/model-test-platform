package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"net/http"
	"net/url"
	"strings"
	"time"

	"model-test-platform/server/internal/domain"
	"model-test-platform/server/internal/security"
)

const GeminiNativeAdapterID = "gemini-native"

type GeminiNativeAdapter struct {
	client *http.Client
}

func NewGeminiNativeAdapter(client *http.Client) *GeminiNativeAdapter {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &GeminiNativeAdapter{client: client}
}

func (a *GeminiNativeAdapter) ID() string { return GeminiNativeAdapterID }

func (a *GeminiNativeAdapter) Protocols() []domain.ProtocolType {
	return []domain.ProtocolType{domain.ProtocolGeminiNative}
}

func (a *GeminiNativeAdapter) Capabilities() []domain.Capability {
	return []domain.Capability{
		domain.CapabilityChat,
		domain.CapabilityChatStream,
		domain.CapabilityVision,
		domain.CapabilityAudio,
		domain.CapabilityVideo,
	}
}

func (a *GeminiNativeAdapter) CheckKey(ctx context.Context, req KeyCheckRequest) (KeyCheckResult, error) {
	models, err := a.ListModels(ctx, ListModelsRequest{Config: req.Config})
	if err != nil {
		class := classifyError(err)
		return KeyCheckResult{Status: "failed", Health: healthForError(class), ErrorClass: class, Message: err.Error()}, err
	}
	modelIDs := make([]string, 0, len(models.Models))
	for _, model := range models.Models {
		modelIDs = append(modelIDs, model.ExternalID)
	}
	return KeyCheckResult{
		Status:      "passed",
		Health:      domain.HealthHealthy,
		ModelIDs:    modelIDs,
		Permissions: map[string]any{"list_models": true, "gemini_native": true},
		RawEvidence: models.RawEvidence,
	}, nil
}

func (a *GeminiNativeAdapter) ListModels(ctx context.Context, req ListModelsRequest) (ListModelsResult, error) {
	ctx, cancel := contextWithAdapterTimeout(ctx, req.Config)
	defer cancel()
	endpoint, err := joinURL(req.Config.BaseURL, "/models")
	if err != nil {
		return ListModelsResult{}, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return ListModelsResult{}, err
	}
	applyGeminiHeaders(httpReq, req.Config.APIKey, nil)
	start := time.Now()
	resp, err := a.httpClient(req.Config).Do(httpReq)
	if err != nil {
		return ListModelsResult{}, err
	}
	defer resp.Body.Close()
	body, err := readLimited(resp.Body)
	if err != nil {
		return ListModelsResult{}, err
	}
	if resp.StatusCode >= 400 {
		return ListModelsResult{}, statusError(resp.StatusCode, body)
	}
	var parsed struct {
		Models []struct {
			Name             string   `json:"name"`
			DisplayName      string   `json:"displayName"`
			Description      string   `json:"description"`
			SupportedMethods []string `json:"supportedGenerationMethods"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return ListModelsResult{}, err
	}
	models := make([]ListedModel, 0, len(parsed.Models))
	for _, item := range parsed.Models {
		id := strings.TrimPrefix(item.Name, "models/")
		models = append(models, ListedModel{
			ExternalID:  id,
			DisplayName: firstNonEmptyLocal(item.DisplayName, id),
			Owner:       "google",
			Metadata: map[string]any{
				"name":                         item.Name,
				"description":                  item.Description,
				"supported_generation_methods": item.SupportedMethods,
			},
		})
	}
	return ListModelsResult{
		Models: models,
		RawEvidence: map[string]any{
			"status_code": resp.StatusCode,
			"duration_ms": time.Since(start).Milliseconds(),
			"body":        safeJSON(body),
		},
	}, nil
}

func (a *GeminiNativeAdapter) Probe(ctx context.Context, req ProbeRequest) (ProbeResult, error) {
	if !geminiCapability(req.Capability) {
		return ProbeResult{Supported: false, Status: domain.ProbeUnsupported, ErrorClass: domain.ErrorCapabilityUnsupported}, ErrUnsupportedCapability
	}
	body := req.Payload
	if body == nil {
		body = map[string]any{"contents": []map[string]any{{"parts": []map[string]any{{"text": "ping"}}}}}
	}
	result, err := a.Invoke(ctx, InvokeRequest{Config: req.Config, Model: req.Model, Capability: domain.CapabilityChat, RequestBody: body})
	if err != nil {
		return ProbeResult{Supported: false, Status: domain.ProbeFailed, ErrorClass: classifyError(err), Message: err.Error(), RawEvidence: result.RawResponse}, err
	}
	return ProbeResult{Supported: true, Status: domain.ProbePassed, RawEvidence: result.RawResponse}, nil
}

func (a *GeminiNativeAdapter) Invoke(ctx context.Context, req InvokeRequest) (InvokeResult, error) {
	if !geminiCapability(req.Capability) || req.Capability == domain.CapabilityChatStream {
		return InvokeResult{ErrorClass: domain.ErrorCapabilityUnsupported}, ErrUnsupportedCapability
	}
	body := geminiRequestBody(req.RequestBody)
	payload, err := json.Marshal(body)
	if err != nil {
		return InvokeResult{}, err
	}
	return a.invokeGeminiJSON(ctx, req.Config, req.Model, "generateContent", payload, req.Headers, body)
}

func (a *GeminiNativeAdapter) InvokeStream(ctx context.Context, req InvokeRequest, sink StreamEventSink) (InvokeResult, error) {
	if req.Capability != domain.CapabilityChatStream {
		return InvokeResult{ErrorClass: domain.ErrorCapabilityUnsupported}, ErrUnsupportedCapability
	}
	body := geminiRequestBody(req.RequestBody)
	payload, err := json.Marshal(body)
	if err != nil {
		return InvokeResult{}, err
	}
	ctx, cancel := contextWithAdapterTimeout(ctx, req.Config)
	defer cancel()
	httpReq, err := a.geminiRequest(ctx, req.Config, req.Model, "streamGenerateContent", payload, req.Headers)
	if err != nil {
		return InvokeResult{}, err
	}
	values := httpReq.URL.Query()
	values.Set("alt", "sse")
	httpReq.URL.RawQuery = values.Encode()
	start := time.Now()
	resp, err := a.httpClient(req.Config).Do(httpReq)
	if err != nil {
		return InvokeResult{ErrorClass: domain.ErrorTransientNetwork, ErrorMessage: err.Error()}, err
	}
	defer resp.Body.Close()
	result := InvokeResult{
		StatusCode: resp.StatusCode,
		Headers:    responseHeaders(resp.Header),
		RawRequest: security.RedactMap(map[string]any{
			"url":     httpReq.URL.String(),
			"headers": security.RedactHeaders(map[string]string{"x-goog-api-key": httpReq.Header.Get("x-goog-api-key")}),
			"body":    body,
		}),
	}
	if resp.StatusCode >= 400 {
		rawBody, _ := readLimited(resp.Body)
		httpErr := statusError(resp.StatusCode, rawBody)
		result.ErrorClass = httpErr.ErrorClass
		result.ErrorMessage = httpErr.Error()
		result.RawResponse = map[string]any{"status_code": resp.StatusCode, "body": safeJSON(rawBody)}
		return result, httpErr
	}
	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 1024), 1024*1024)
	var content strings.Builder
	eventsPreview := make([]any, 0, 20)
	eventCount := 0
	firstEvent := time.Time{}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, ":") || !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		now := time.Now()
		if firstEvent.IsZero() {
			firstEvent = now
			result.TimeToFirstByte = now.Sub(start)
		}
		eventCount++
		if len(eventsPreview) < 20 {
			eventsPreview = append(eventsPreview, safeJSON([]byte(data)))
		}
		delta := parseGeminiContent([]byte(data))
		content.WriteString(delta)
		if sink != nil {
			if err := sink.OnEvent(ctx, StreamEvent{Type: "delta", Data: []byte(data), Content: delta, At: now}); err != nil {
				return result, err
			}
		}
	}
	result.Latency = time.Since(start)
	result.Content = content.String()
	result.StreamMetrics = StreamMetrics{EventCount: eventCount}
	result.RawResponse = map[string]any{"status_code": resp.StatusCode, "headers": security.RedactHeaders(responseHeaders(resp.Header)), "event_count": eventCount, "events_preview": eventsPreview}
	if err := scanner.Err(); err != nil {
		result.ErrorClass = domain.ErrorStreamInterrupted
		result.ErrorMessage = err.Error()
		result.StreamMetrics.Interrupted = true
		result.StreamMetrics.PartialContent = content.String()
		return result, err
	}
	return result, nil
}

func (a *GeminiNativeAdapter) invokeGeminiJSON(ctx context.Context, config ProviderConfig, model, action string, payload []byte, headers map[string]string, body map[string]any) (InvokeResult, error) {
	ctx, cancel := contextWithAdapterTimeout(ctx, config)
	defer cancel()
	httpReq, err := a.geminiRequest(ctx, config, model, action, payload, headers)
	if err != nil {
		return InvokeResult{}, err
	}
	start := time.Now()
	resp, err := a.httpClient(config).Do(httpReq)
	if err != nil {
		return InvokeResult{ErrorClass: domain.ErrorTransientNetwork, ErrorMessage: err.Error()}, err
	}
	defer resp.Body.Close()
	rawBody, err := readLimited(resp.Body)
	if err != nil {
		return InvokeResult{}, err
	}
	result := InvokeResult{
		StatusCode: resp.StatusCode,
		Latency:    time.Since(start),
		Headers:    responseHeaders(resp.Header),
		RawRequest: security.RedactMap(map[string]any{
			"url":     httpReq.URL.String(),
			"headers": security.RedactHeaders(map[string]string{"x-goog-api-key": httpReq.Header.Get("x-goog-api-key")}),
			"body":    body,
		}),
		RawResponse: map[string]any{"status_code": resp.StatusCode, "headers": security.RedactHeaders(responseHeaders(resp.Header)), "body": safeJSON(rawBody)},
	}
	if resp.StatusCode >= 400 {
		httpErr := statusError(resp.StatusCode, rawBody)
		result.ErrorClass = httpErr.ErrorClass
		result.ErrorMessage = httpErr.Error()
		return result, httpErr
	}
	result.Content = parseGeminiContent(rawBody)
	var parsed map[string]any
	if err := json.Unmarshal(rawBody, &parsed); err == nil {
		result.Output = parsed
		result.Usage = parseGeminiUsage(parsed["usageMetadata"])
	}
	return result, nil
}

func (a *GeminiNativeAdapter) geminiRequest(ctx context.Context, config ProviderConfig, model, action string, body []byte, headers map[string]string) (*http.Request, error) {
	escapedModel := url.PathEscape(strings.TrimPrefix(model, "models/"))
	endpoint, err := joinURL(config.BaseURL, "/models/"+escapedModel+":"+action)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	applyGeminiHeaders(req, config.APIKey, headers)
	req.Header.Set("Content-Type", "application/json")
	return req, nil
}

func (a *GeminiNativeAdapter) httpClient(config ProviderConfig) *http.Client {
	base := a.client
	if base == nil {
		base = http.DefaultClient
	}
	if config.ProxyURL == "" {
		return base
	}
	proxyURL, err := url.Parse(config.ProxyURL)
	if err != nil {
		return base
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(proxyURL)
	return &http.Client{Timeout: base.Timeout, Transport: transport}
}

func applyGeminiHeaders(req *http.Request, apiKey string, headers map[string]string) {
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	if apiKey != "" && req.Header.Get("x-goog-api-key") == "" && req.Header.Get("X-Goog-Api-Key") == "" {
		req.Header.Set("x-goog-api-key", apiKey)
	}
}

func geminiCapability(capability domain.Capability) bool {
	switch capability {
	case "", domain.CapabilityChat, domain.CapabilityChatStream, domain.CapabilityVision, domain.CapabilityAudio, domain.CapabilityVideo:
		return true
	default:
		return false
	}
}

func geminiRequestBody(input map[string]any) map[string]any {
	if _, ok := input["contents"]; ok {
		return cloneMap(input)
	}
	out := cloneMap(input)
	delete(out, "model")
	delete(out, "messages")
	delete(out, "prompt")
	if messages, ok := input["messages"].([]any); ok && len(messages) > 0 {
		out["contents"] = geminiContentsFromMessages(messages)
		return out
	}
	if prompt, ok := input["prompt"].(string); ok && strings.TrimSpace(prompt) != "" {
		out["contents"] = []map[string]any{{"parts": []map[string]any{{"text": prompt}}}}
		return out
	}
	out["contents"] = []map[string]any{{"parts": []map[string]any{{"text": "ping"}}}}
	return out
}

func geminiContentsFromMessages(messages []any) []map[string]any {
	contents := make([]map[string]any, 0, len(messages))
	for _, item := range messages {
		message, ok := item.(map[string]any)
		if !ok {
			continue
		}
		role, _ := message["role"].(string)
		if role == "assistant" {
			role = "model"
		} else {
			role = "user"
		}
		contents = append(contents, map[string]any{"role": role, "parts": []map[string]any{{"text": contentPartsText(message["content"])}}})
	}
	return contents
}

func parseGeminiContent(body []byte) string {
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) != nil {
		return ""
	}
	candidates, ok := parsed["candidates"].([]any)
	if !ok || len(candidates) == 0 {
		return ""
	}
	first, ok := candidates[0].(map[string]any)
	if !ok {
		return ""
	}
	content, ok := first["content"].(map[string]any)
	if !ok {
		return ""
	}
	return contentPartsText(content["parts"])
}

func parseGeminiUsage(raw any) Usage {
	usage := Usage{Details: map[string]any{}}
	m, ok := raw.(map[string]any)
	if !ok {
		return usage
	}
	usage.PromptTokens = intPointer(m["promptTokenCount"])
	usage.CompletionTokens = intPointer(m["candidatesTokenCount"])
	usage.TotalTokens = intPointer(m["totalTokenCount"])
	usage.Details = m
	return usage
}

func cloneMap(input map[string]any) map[string]any {
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}

func firstNonEmptyLocal(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}
