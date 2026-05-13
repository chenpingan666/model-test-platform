package adapters

import (
	"bufio"
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"model-test-platform/server/internal/domain"
	"model-test-platform/server/internal/security"
)

const OpenAICompatibleAdapterID = "openai-compatible"

type OpenAICompatibleAdapter struct {
	id             string
	protocols      []domain.ProtocolType
	client         *http.Client
	bodyNormalizer func(statusCode int, body []byte) ([]byte, *HTTPStatusError)
}

func NewOpenAICompatibleAdapter(client *http.Client) *OpenAICompatibleAdapter {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &OpenAICompatibleAdapter{
		id:        OpenAICompatibleAdapterID,
		protocols: []domain.ProtocolType{domain.ProtocolOpenAICompatible},
		client:    client,
	}
}

func (a *OpenAICompatibleAdapter) ID() string {
	return a.id
}

func (a *OpenAICompatibleAdapter) Protocols() []domain.ProtocolType {
	return append([]domain.ProtocolType(nil), a.protocols...)
}

func (a *OpenAICompatibleAdapter) Capabilities() []domain.Capability {
	return []domain.Capability{
		domain.CapabilityChat,
		domain.CapabilityChatStream,
		domain.CapabilityVision,
		domain.CapabilityEmbedding,
		domain.CapabilityImage,
		domain.CapabilityFunctionTools,
	}
}

func (a *OpenAICompatibleAdapter) CheckKey(ctx context.Context, req KeyCheckRequest) (KeyCheckResult, error) {
	models, err := a.ListModels(ctx, ListModelsRequest{Config: req.Config})
	if err != nil {
		class := classifyError(err)
		return KeyCheckResult{
			Status:     "failed",
			Health:     healthForError(class),
			ErrorClass: class,
			Message:    err.Error(),
		}, err
	}
	modelIDs := make([]string, 0, len(models.Models))
	for _, model := range models.Models {
		modelIDs = append(modelIDs, model.ExternalID)
	}
	return KeyCheckResult{
		Status:      "passed",
		Health:      domain.HealthHealthy,
		ModelIDs:    modelIDs,
		Permissions: map[string]any{"list_models": true},
		RawEvidence: models.RawEvidence,
	}, nil
}

func (a *OpenAICompatibleAdapter) ListModels(ctx context.Context, req ListModelsRequest) (ListModelsResult, error) {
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
	applyHeaders(httpReq, req.Config.APIKey, nil)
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
	normalized, httpErr := a.normalizeBody(resp.StatusCode, body)
	if httpErr != nil {
		return ListModelsResult{}, httpErr
	}
	var parsed struct {
		Data []struct {
			ID      string `json:"id"`
			Object  string `json:"object"`
			OwnedBy string `json:"owned_by"`
			Created int64  `json:"created"`
		} `json:"data"`
	}
	if err := json.Unmarshal(normalized, &parsed); err != nil {
		return ListModelsResult{}, err
	}
	models := make([]ListedModel, 0, len(parsed.Data))
	for _, item := range parsed.Data {
		var created *time.Time
		if item.Created > 0 {
			t := time.Unix(item.Created, 0)
			created = &t
		}
		models = append(models, ListedModel{
			ExternalID:  item.ID,
			DisplayName: item.ID,
			Owner:       item.OwnedBy,
			CreatedAt:   created,
			Metadata:    map[string]any{"object": item.Object},
		})
	}
	return ListModelsResult{
		Models: models,
		RawEvidence: map[string]any{
			"status_code": resp.StatusCode,
			"duration_ms": time.Since(start).Milliseconds(),
			"body":        safeJSON(body),
			"normalized":  safeJSON(normalized),
		},
	}, nil
}

func (a *OpenAICompatibleAdapter) Probe(ctx context.Context, req ProbeRequest) (ProbeResult, error) {
	if !openAISyncCapability(req.Capability) && req.Capability != domain.CapabilityChatStream {
		return ProbeResult{Supported: false, Status: domain.ProbeUnsupported, ErrorClass: domain.ErrorCapabilityUnsupported}, ErrUnsupportedCapability
	}
	body := req.Payload
	if body == nil {
		body = defaultOpenAIProbePayload(req.Model, req.Capability)
	}
	capability := req.Capability
	if capability == domain.CapabilityChatStream {
		capability = domain.CapabilityChat
	}
	result, err := a.Invoke(ctx, InvokeRequest{Config: req.Config, Model: req.Model, Capability: capability, RequestBody: body})
	if err != nil {
		class := classifyError(err)
		return ProbeResult{Supported: false, Status: domain.ProbeFailed, ErrorClass: class, Message: err.Error(), RawEvidence: result.RawResponse}, err
	}
	return ProbeResult{Supported: true, Status: domain.ProbePassed, RawEvidence: result.RawResponse}, nil
}

func (a *OpenAICompatibleAdapter) Invoke(ctx context.Context, req InvokeRequest) (InvokeResult, error) {
	switch req.Capability {
	case "", domain.CapabilityChat, domain.CapabilityVision, domain.CapabilityFunctionTools:
		return a.invokeChat(ctx, req)
	case domain.CapabilityEmbedding:
		return a.invokeEmbedding(ctx, req)
	case domain.CapabilityImage:
		return a.invokeImage(ctx, req)
	default:
		return InvokeResult{ErrorClass: domain.ErrorCapabilityUnsupported}, ErrUnsupportedCapability
	}
}

func (a *OpenAICompatibleAdapter) invokeChat(ctx context.Context, req InvokeRequest) (InvokeResult, error) {
	body := ensureModel(req.RequestBody, req.Model)
	body["stream"] = false
	payload, err := json.Marshal(body)
	if err != nil {
		return InvokeResult{}, err
	}
	ctx, cancel := contextWithAdapterTimeout(ctx, req.Config)
	defer cancel()
	httpReq, err := a.chatRequest(ctx, req.Config, payload, req.Headers)
	if err != nil {
		return InvokeResult{}, err
	}
	start := time.Now()
	resp, err := a.httpClient(req.Config).Do(httpReq)
	if err != nil {
		return InvokeResult{ErrorClass: domain.ErrorTransientNetwork, ErrorMessage: err.Error()}, err
	}
	defer resp.Body.Close()
	rawBody, err := readLimited(resp.Body)
	if err != nil {
		return InvokeResult{}, err
	}
	latency := time.Since(start)
	result := InvokeResult{
		StatusCode: resp.StatusCode,
		Latency:    latency,
		Headers:    responseHeaders(resp.Header),
		RawRequest: security.RedactMap(map[string]any{
			"url":     httpReq.URL.String(),
			"headers": security.RedactHeaders(map[string]string{"authorization": httpReq.Header.Get("Authorization")}),
			"body":    body,
		}),
		RawResponse: map[string]any{
			"status_code": resp.StatusCode,
			"headers":     security.RedactHeaders(responseHeaders(resp.Header)),
			"body":        safeJSON(rawBody),
		},
	}
	normalizedBody, httpErr := a.normalizeBody(resp.StatusCode, rawBody)
	if httpErr != nil {
		result.ErrorClass = httpErr.ErrorClass
		result.ErrorMessage = httpErr.Error()
		return result, httpErr
	}
	content, usage, output, err := parseChatCompletion(normalizedBody)
	if err != nil {
		return result, err
	}
	result.Content = content
	result.Usage = usage
	result.Output = output
	return result, nil
}

func (a *OpenAICompatibleAdapter) invokeEmbedding(ctx context.Context, req InvokeRequest) (InvokeResult, error) {
	body := ensureModel(req.RequestBody, req.Model)
	payload, err := json.Marshal(body)
	if err != nil {
		return InvokeResult{}, err
	}
	return a.invokeJSON(ctx, req.Config, "/embeddings", payload, req.Headers, body, parseEmbeddingResult)
}

func (a *OpenAICompatibleAdapter) invokeImage(ctx context.Context, req InvokeRequest) (InvokeResult, error) {
	body := normalizeImageRequestBody(ensureModel(req.RequestBody, req.Model))
	payload, err := json.Marshal(body)
	if err != nil {
		return InvokeResult{}, err
	}
	return a.invokeJSON(ctx, req.Config, "/images/generations", payload, req.Headers, body, parseImageResult)
}

func normalizeImageRequestBody(input map[string]any) map[string]any {
	body := cloneMap(input)
	if prompt, ok := body["prompt"].(string); ok && strings.TrimSpace(prompt) != "" {
		delete(body, "messages")
		return body
	}
	if prompt := promptFromMessages(body["messages"]); prompt != "" {
		body["prompt"] = prompt
		delete(body, "messages")
	}
	return body
}

func promptFromMessages(value any) string {
	messages, ok := value.([]any)
	if !ok {
		return ""
	}
	for idx := len(messages) - 1; idx >= 0; idx-- {
		message, ok := messages[idx].(map[string]any)
		if !ok {
			continue
		}
		if role, _ := message["role"].(string); role != "" && role != "user" {
			continue
		}
		if text := strings.TrimSpace(contentPartsText(message["content"])); text != "" {
			return text
		}
	}
	return ""
}

func (a *OpenAICompatibleAdapter) invokeJSON(ctx context.Context, config ProviderConfig, path string, payload []byte, headers map[string]string, body map[string]any, parser func([]byte) (InvokeResult, error)) (InvokeResult, error) {
	ctx, cancel := contextWithAdapterTimeout(ctx, config)
	defer cancel()
	httpReq, err := a.jsonRequest(ctx, config, path, payload, headers)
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
			"headers": security.RedactHeaders(map[string]string{"authorization": httpReq.Header.Get("Authorization")}),
			"body":    body,
		}),
		RawResponse: map[string]any{
			"status_code": resp.StatusCode,
			"headers":     security.RedactHeaders(responseHeaders(resp.Header)),
			"body":        safeJSON(rawBody),
		},
	}
	normalizedBody, httpErr := a.normalizeBody(resp.StatusCode, rawBody)
	if httpErr != nil {
		result.ErrorClass = httpErr.ErrorClass
		result.ErrorMessage = httpErr.Error()
		return result, httpErr
	}
	parsed, err := parser(normalizedBody)
	if err != nil {
		return result, err
	}
	parsed.StatusCode = result.StatusCode
	parsed.Latency = result.Latency
	parsed.Headers = result.Headers
	parsed.RawRequest = result.RawRequest
	parsed.RawResponse = result.RawResponse
	return parsed, nil
}

func (a *OpenAICompatibleAdapter) InvokeStream(ctx context.Context, req InvokeRequest, sink StreamEventSink) (InvokeResult, error) {
	if req.Capability != "" && req.Capability != domain.CapabilityChatStream {
		return InvokeResult{ErrorClass: domain.ErrorCapabilityUnsupported}, ErrUnsupportedCapability
	}
	body := ensureModel(req.RequestBody, req.Model)
	body["stream"] = true
	payload, err := json.Marshal(body)
	if err != nil {
		return InvokeResult{}, err
	}
	ctx, cancel := contextWithAdapterTimeout(ctx, req.Config)
	defer cancel()
	httpReq, err := a.chatRequest(ctx, req.Config, payload, req.Headers)
	if err != nil {
		return InvokeResult{}, err
	}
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
			"headers": security.RedactHeaders(map[string]string{"authorization": httpReq.Header.Get("Authorization")}),
			"body":    body,
		}),
	}
	if resp.StatusCode >= 400 {
		rawBody, _ := readLimited(resp.Body)
		_, httpErr := a.normalizeBody(resp.StatusCode, rawBody)
		if httpErr == nil {
			httpErr = statusError(resp.StatusCode, rawBody)
		}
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
	completed := false
	firstEvent := time.Time{}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" || strings.HasPrefix(line, ":") {
			continue
		}
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		now := time.Now()
		if firstEvent.IsZero() {
			firstEvent = now
			result.TimeToFirstByte = now.Sub(start)
		}
		if data == "[DONE]" {
			completed = true
			if sink != nil {
				if err := sink.OnEvent(ctx, StreamEvent{Type: "done", At: now}); err != nil {
					return result, err
				}
			}
			break
		}
		eventCount++
		if len(eventsPreview) < 20 {
			eventsPreview = append(eventsPreview, safeJSON([]byte(data)))
		}
		delta := parseStreamDelta([]byte(data))
		content.WriteString(delta)
		if sink != nil {
			if err := sink.OnEvent(ctx, StreamEvent{Type: "delta", Data: []byte(data), Content: delta, At: now}); err != nil {
				return result, err
			}
		}
	}
	result.Latency = time.Since(start)
	result.Content = content.String()
	result.StreamMetrics = StreamMetrics{EventCount: eventCount, Interrupted: !completed}
	if !completed {
		result.StreamMetrics.PartialContent = content.String()
	}
	result.RawResponse = map[string]any{
		"status_code":    resp.StatusCode,
		"headers":        security.RedactHeaders(responseHeaders(resp.Header)),
		"event_count":    eventCount,
		"completed":      completed,
		"events_preview": eventsPreview,
	}
	if err := scanner.Err(); err != nil {
		result.ErrorClass = domain.ErrorStreamInterrupted
		result.ErrorMessage = err.Error()
		return result, err
	}
	if !completed {
		result.ErrorClass = domain.ErrorStreamInterrupted
		result.ErrorMessage = "stream ended before completion marker"
		return result, &HTTPStatusError{StatusCode: resp.StatusCode, ErrorClass: domain.ErrorStreamInterrupted, Message: result.ErrorMessage}
	}
	return result, nil
}

func (a *OpenAICompatibleAdapter) CreateTask(context.Context, InvokeRequest) (TaskCreateResult, error) {
	return TaskCreateResult{}, ErrUnsupportedCapability
}

func (a *OpenAICompatibleAdapter) PollTask(context.Context, TaskPollRequest) (TaskPollResult, error) {
	return TaskPollResult{}, ErrUnsupportedCapability
}

func (a *OpenAICompatibleAdapter) DownloadArtifacts(context.Context, ArtifactRequest) ([]ArtifactResult, error) {
	return nil, ErrUnsupportedCapability
}

func (a *OpenAICompatibleAdapter) chatRequest(ctx context.Context, config ProviderConfig, body []byte, headers map[string]string) (*http.Request, error) {
	return a.jsonRequest(ctx, config, "/chat/completions", body, headers)
}

func (a *OpenAICompatibleAdapter) jsonRequest(ctx context.Context, config ProviderConfig, path string, body []byte, headers map[string]string) (*http.Request, error) {
	endpoint, err := joinURL(config.BaseURL, "/chat/completions")
	if path != "/chat/completions" {
		endpoint, err = joinURL(config.BaseURL, path)
	}
	if err != nil {
		return nil, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	applyHeaders(httpReq, config.APIKey, headers)
	httpReq.Header.Set("Content-Type", "application/json")
	return httpReq, nil
}

func applyHeaders(req *http.Request, apiKey string, headers map[string]string) {
	for key, value := range headers {
		req.Header.Set(key, value)
	}
	if apiKey != "" && req.Header.Get("Authorization") == "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
}

func joinURL(base, path string) (string, error) {
	if base == "" {
		return "", errors.New("base URL is required")
	}
	parsed, err := url.Parse(base)
	if err != nil {
		return "", err
	}
	if parsed.Scheme == "" || parsed.Host == "" {
		return "", fmt.Errorf("invalid base URL %q", base)
	}
	basePath := strings.TrimRight(parsed.Path, "/")
	if basePath == "" {
		basePath = "/v1"
	}
	parsed.Path = strings.TrimRight(basePath, "/") + "/" + strings.TrimLeft(path, "/")
	return parsed.String(), nil
}

func (a *OpenAICompatibleAdapter) httpClient(config ProviderConfig) *http.Client {
	base := a.client
	if base == nil {
		base = http.DefaultClient
	}
	timeout := base.Timeout
	if config.Timeout > 0 {
		timeout = config.Timeout
	}
	if config.ProxyURL == "" {
		if timeout == base.Timeout {
			return base
		}
		clone := *base
		clone.Timeout = timeout
		return &clone
	}
	proxyURL, err := url.Parse(config.ProxyURL)
	if err != nil {
		if timeout == base.Timeout {
			return base
		}
		clone := *base
		clone.Timeout = timeout
		return &clone
	}
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.Proxy = http.ProxyURL(proxyURL)
	return &http.Client{
		Timeout:   timeout,
		Transport: transport,
	}
}

func contextWithAdapterTimeout(ctx context.Context, config ProviderConfig) (context.Context, context.CancelFunc) {
	if config.Timeout <= 0 {
		return context.WithCancel(ctx)
	}
	return context.WithTimeout(ctx, config.Timeout)
}

func readLimited(body io.Reader) ([]byte, error) {
	return io.ReadAll(io.LimitReader(body, 10<<20))
}

func statusError(statusCode int, body []byte) *HTTPStatusError {
	class := domain.ErrorUnknown
	switch {
	case statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden:
		class = domain.ErrorConfigAuth
	case statusCode == http.StatusTooManyRequests:
		class = domain.ErrorRateLimit
	case statusCode >= 500:
		class = domain.ErrorUpstream5xx
	case statusCode == http.StatusNotFound:
		class = domain.ErrorModelUnavailable
	case statusCode >= 400:
		class = domain.ErrorValidation
	}
	msg := http.StatusText(statusCode)
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) == nil {
		if errObj, ok := parsed["error"].(map[string]any); ok {
			if m, ok := errObj["message"].(string); ok && m != "" {
				msg = security.RedactString(m)
			}
		}
		for _, key := range []string{"message", "msg", "error_description"} {
			if m, ok := parsed[key].(string); ok && m != "" {
				msg = security.RedactString(m)
				break
			}
		}
		if code, ok := parsed["code"]; ok {
			class = errorClassFromCode(code, msg, class)
		}
	}
	return &HTTPStatusError{StatusCode: statusCode, ErrorClass: class, Message: msg, Body: body}
}

func (a *OpenAICompatibleAdapter) normalizeBody(statusCode int, body []byte) ([]byte, *HTTPStatusError) {
	if statusCode >= 400 {
		return nil, statusError(statusCode, body)
	}
	if a.bodyNormalizer != nil {
		return a.bodyNormalizer(statusCode, body)
	}
	return body, nil
}

func classifyError(err error) domain.ErrorClass {
	var statusErr *HTTPStatusError
	if errors.As(err, &statusErr) {
		return statusErr.ErrorClass
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return domain.ErrorTransientNetwork
	}
	if errors.Is(err, ErrUnsupportedCapability) {
		return domain.ErrorCapabilityUnsupported
	}
	return domain.ErrorUnknown
}

func healthForError(class domain.ErrorClass) domain.HealthStatus {
	switch class {
	case domain.ErrorConfigAuth:
		return domain.HealthUnhealthy
	case domain.ErrorRateLimit, domain.ErrorUpstream5xx, domain.ErrorTransientNetwork:
		return domain.HealthDegraded
	default:
		return domain.HealthUnhealthy
	}
}

func ensureModel(input map[string]any, model string) map[string]any {
	out := make(map[string]any, len(input)+1)
	for key, value := range input {
		out[key] = value
	}
	if model != "" {
		out["model"] = model
	}
	return out
}

func openAISyncCapability(capability domain.Capability) bool {
	switch capability {
	case "", domain.CapabilityChat, domain.CapabilityVision, domain.CapabilityFunctionTools, domain.CapabilityEmbedding, domain.CapabilityImage:
		return true
	default:
		return false
	}
}

func defaultOpenAIProbePayload(model string, capability domain.Capability) map[string]any {
	switch capability {
	case domain.CapabilityEmbedding:
		return map[string]any{"model": model, "input": "ping"}
	case domain.CapabilityImage:
		return map[string]any{"model": model, "prompt": "simple smoke test image", "n": 1, "size": "256x256"}
	default:
		return map[string]any{
			"model":      model,
			"messages":   []map[string]string{{"role": "user", "content": "ping"}},
			"max_tokens": 1,
		}
	}
}

func parseChatCompletion(body []byte) (string, Usage, map[string]any, error) {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return "", Usage{}, nil, err
	}
	content := ""
	if choices, ok := parsed["choices"].([]any); ok && len(choices) > 0 {
		if first, ok := choices[0].(map[string]any); ok {
			if message, ok := first["message"].(map[string]any); ok {
				if value, ok := message["content"].(string); ok {
					content = value
				}
			}
		}
	}
	usage := parseUsage(parsed["usage"])
	return content, usage, parsed, nil
}

func parseEmbeddingResult(body []byte) (InvokeResult, error) {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return InvokeResult{}, err
	}
	count := 0
	if data, ok := parsed["data"].([]any); ok {
		count = len(data)
	}
	content := fmt.Sprintf("embedding vectors: %d", count)
	usage := parseUsage(parsed["usage"])
	return InvokeResult{Content: content, Output: parsed, Usage: usage}, nil
}

func parseImageResult(body []byte) (InvokeResult, error) {
	var parsed map[string]any
	if err := json.Unmarshal(body, &parsed); err != nil {
		return InvokeResult{}, err
	}
	artifacts := make([]ArtifactRef, 0)
	if data, ok := parsed["data"].([]any); ok {
		for idx, item := range data {
			entry, ok := item.(map[string]any)
			if !ok {
				continue
			}
			urlValue, _ := entry["url"].(string)
			b64Value, _ := entry["b64_json"].(string)
			ref := ArtifactRef{ID: fmt.Sprintf("image-%d", idx+1), Kind: domain.ArtifactImage, MIMEType: mimeTypeFromURL(urlValue, "image/png"), Metadata: security.RedactMap(entry)}
			if urlValue != "" {
				ref.SourceURL = urlValue
			}
			if b64Value != "" {
				mediaType, decoded, err := decodeBase64Payload(b64Value)
				if mediaType != "" {
					ref.MIMEType = mediaType
				}
				if err == nil {
					ref.SizeBytes = int64(len(decoded))
					ref.Body = io.NopCloser(bytes.NewReader(decoded))
				} else {
					ref.SizeBytes = int64(len(b64Value))
					ref.Metadata["base64_decode_error"] = security.RedactString(err.Error())
				}
				ref.Metadata["base64_truncated"] = truncateString(b64Value, 160)
				delete(ref.Metadata, "b64_json")
				ref.Metadata["embedded_base64"] = true
			}
			artifacts = append(artifacts, ref)
		}
	}
	return InvokeResult{
		Content:   fmt.Sprintf("image artifacts: %d", len(artifacts)),
		Output:    sanitizeMediaMap(parsed),
		Artifacts: artifacts,
	}, nil
}

func splitDataURL(value string) (string, string) {
	trimmed := strings.TrimSpace(value)
	if !strings.HasPrefix(trimmed, "data:") {
		return "", trimmed
	}
	header, body, ok := strings.Cut(trimmed, ",")
	if !ok {
		return "", trimmed
	}
	mediaType := strings.TrimPrefix(header, "data:")
	mediaType = strings.TrimSuffix(mediaType, ";base64")
	return mediaType, body
}

func decodeBase64Payload(value string) (string, []byte, error) {
	mediaType, encoded := splitDataURL(value)
	decoded, err := base64.StdEncoding.DecodeString(encoded)
	if err == nil {
		return mediaType, decoded, nil
	}
	decoded, rawErr := base64.RawStdEncoding.DecodeString(encoded)
	if rawErr == nil {
		return mediaType, decoded, nil
	}
	decoded, urlErr := base64.URLEncoding.DecodeString(encoded)
	if urlErr == nil {
		return mediaType, decoded, nil
	}
	decoded, rawURLErr := base64.RawURLEncoding.DecodeString(encoded)
	if rawURLErr == nil {
		return mediaType, decoded, nil
	}
	return mediaType, nil, err
}

func mimeTypeFromURL(rawURL string, fallback string) string {
	lower := strings.ToLower(strings.Split(rawURL, "?")[0])
	switch {
	case strings.HasSuffix(lower, ".svg"):
		return "image/svg+xml"
	case strings.HasSuffix(lower, ".webp"):
		return "image/webp"
	case strings.HasSuffix(lower, ".jpg"), strings.HasSuffix(lower, ".jpeg"):
		return "image/jpeg"
	case strings.HasSuffix(lower, ".gif"):
		return "image/gif"
	case strings.HasSuffix(lower, ".mp4"):
		return "video/mp4"
	case strings.HasSuffix(lower, ".webm"):
		return "video/webm"
	case strings.HasSuffix(lower, ".mp3"):
		return "audio/mpeg"
	case strings.HasSuffix(lower, ".wav"):
		return "audio/wav"
	case strings.HasSuffix(lower, ".png"):
		return "image/png"
	default:
		return fallback
	}
}

func sanitizeMediaMap(value map[string]any) map[string]any {
	sanitized, ok := sanitizeMediaPayloadAt("", value).(map[string]any)
	if !ok {
		return security.RedactMap(value)
	}
	return sanitized
}

func sanitizeMediaPayloadAt(key string, value any) any {
	normalizedKey := strings.ToLower(strings.ReplaceAll(strings.ReplaceAll(key, "-", "_"), " ", "_"))
	if shouldTruncateMediaField(normalizedKey, value) {
		if text, ok := value.(string); ok {
			return map[string]any{
				"redacted":          true,
				"reason":            "media_payload_truncated",
				"original_key":      key,
				"original_length":   len(text),
				"preview":           truncateString(text, 160),
				"artifact_expected": true,
			}
		}
	}
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for childKey, childValue := range typed {
			out[childKey] = sanitizeMediaPayloadAt(childKey, childValue)
		}
		return security.RedactMap(out)
	case []any:
		out := make([]any, len(typed))
		for idx, item := range typed {
			out[idx] = sanitizeMediaPayloadAt(key, item)
		}
		return out
	default:
		if key != "" {
			return security.RedactMap(map[string]any{key: typed})[key]
		}
		return typed
	}
}

func shouldTruncateMediaField(normalizedKey string, value any) bool {
	text, ok := value.(string)
	if !ok {
		return false
	}
	if normalizedKey == "b64_json" || normalizedKey == "base64" || normalizedKey == "base64_json" {
		return true
	}
	if strings.HasPrefix(strings.TrimSpace(text), "data:") && strings.Contains(text, ";base64,") {
		return true
	}
	return len(text) > 4096 && looksLikeBase64(text)
}

func looksLikeBase64(value string) bool {
	trimmed := strings.TrimSpace(value)
	if len(trimmed) < 256 {
		return false
	}
	for _, r := range trimmed {
		switch {
		case r >= 'A' && r <= 'Z':
		case r >= 'a' && r <= 'z':
		case r >= '0' && r <= '9':
		case r == '+' || r == '/' || r == '-' || r == '_' || r == '=' || r == '\r' || r == '\n':
		default:
			return false
		}
	}
	return true
}

func parseUsage(raw any) Usage {
	usage := Usage{Details: map[string]any{}}
	m, ok := raw.(map[string]any)
	if !ok {
		return usage
	}
	usage.PromptTokens = intPointer(m["prompt_tokens"])
	usage.CompletionTokens = intPointer(m["completion_tokens"])
	usage.TotalTokens = intPointer(m["total_tokens"])
	usage.Details = m
	return usage
}

func intPointer(value any) *int64 {
	switch typed := value.(type) {
	case float64:
		v := int64(typed)
		return &v
	case int64:
		return &typed
	case int:
		v := int64(typed)
		return &v
	default:
		return nil
	}
}

func parseStreamDelta(data []byte) string {
	var parsed map[string]any
	if json.Unmarshal(data, &parsed) != nil {
		return ""
	}
	if text := responsesAPIStreamText(parsed); text != "" {
		return text
	}
	choices, ok := parsed["choices"].([]any)
	if !ok || len(choices) == 0 {
		return ""
	}
	first, ok := choices[0].(map[string]any)
	if !ok {
		return ""
	}
	delta, ok := first["delta"].(map[string]any)
	if !ok {
		return ""
	}
	content, _ := delta["content"].(string)
	if content == "" {
		content = contentPartsText(delta["content"])
	}
	return content
}

func responsesAPIStreamText(parsed map[string]any) string {
	for _, key := range []string{"delta", "text"} {
		if value, ok := parsed[key].(string); ok {
			return value
		}
	}
	if parsedType, _ := parsed["type"].(string); strings.Contains(parsedType, "output_text") {
		if value, ok := parsed["content"].(string); ok {
			return value
		}
	}
	if output, ok := parsed["output"].([]any); ok {
		return contentPartsText(output)
	}
	return ""
}

func contentPartsText(value any) string {
	switch typed := value.(type) {
	case string:
		return typed
	case []any:
		var out strings.Builder
		for _, item := range typed {
			switch part := item.(type) {
			case string:
				out.WriteString(part)
			case map[string]any:
				for _, key := range []string{"text", "content", "delta"} {
					if text, ok := part[key].(string); ok {
						out.WriteString(text)
						break
					}
				}
			}
		}
		return out.String()
	default:
		return ""
	}
}

func truncateString(value string, max int) string {
	if max <= 0 || len(value) <= max {
		return value
	}
	return value[:max] + "...[truncated]"
}

func responseHeaders(headers http.Header) map[string]string {
	out := make(map[string]string, len(headers))
	for key, values := range headers {
		out[key] = strings.Join(values, ",")
	}
	return out
}

func safeJSON(body []byte) any {
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) == nil {
		return security.RedactMap(parsed)
	}
	return security.RedactString(string(body))
}

func normalizeGatewayEnvelope(statusCode int, body []byte) ([]byte, *HTTPStatusError) {
	var parsed map[string]any
	if json.Unmarshal(body, &parsed) != nil {
		return body, nil
	}
	if isOpenAIShape(parsed) {
		return body, nil
	}
	if failure, ok := gatewayFailure(parsed); ok {
		return nil, &HTTPStatusError{
			StatusCode: statusCode,
			ErrorClass: classifyGatewayError(parsed, failure),
			Message:    security.RedactString(failure),
			Body:       body,
		}
	}
	data, hasData := parsed["data"]
	if !hasData {
		if result, ok := parsed["result"]; ok {
			data = result
			hasData = true
		}
	}
	if !hasData {
		return body, nil
	}
	switch typed := data.(type) {
	case map[string]any:
		normalized, err := json.Marshal(typed)
		if err != nil {
			return body, nil
		}
		return normalized, nil
	case []any:
		normalized, err := json.Marshal(map[string]any{"data": typed})
		if err != nil {
			return body, nil
		}
		return normalized, nil
	default:
		return body, nil
	}
}

func isOpenAIShape(parsed map[string]any) bool {
	if _, ok := parsed["choices"]; ok {
		return true
	}
	if data, ok := parsed["data"].([]any); ok {
		return data != nil
	}
	if _, ok := parsed["usage"]; ok {
		return true
	}
	if _, ok := parsed["object"].(string); ok {
		return true
	}
	return false
}

func gatewayFailure(parsed map[string]any) (string, bool) {
	message := firstGatewayMessage(parsed)
	if success, ok := parsed["success"].(bool); ok && !success {
		return firstNonEmptyString(message, "gateway request failed"), true
	}
	if status, ok := parsed["status"].(string); ok {
		normalized := strings.ToLower(status)
		if normalized == "error" || normalized == "failed" || normalized == "fail" {
			return firstNonEmptyString(message, status), true
		}
	}
	code, hasCode := parsed["code"]
	if !hasCode {
		return "", false
	}
	if isSuccessCode(code) {
		return "", false
	}
	return firstNonEmptyString(message, fmt.Sprint(code)), true
}

func firstGatewayMessage(parsed map[string]any) string {
	if errObj, ok := parsed["error"].(map[string]any); ok {
		for _, key := range []string{"message", "msg", "code"} {
			if value, ok := errObj[key].(string); ok && value != "" {
				return value
			}
		}
	}
	for _, key := range []string{"message", "msg", "error", "error_description"} {
		if value, ok := parsed[key].(string); ok && value != "" {
			return value
		}
	}
	return ""
}

func isSuccessCode(code any) bool {
	switch typed := code.(type) {
	case float64:
		return typed == 0 || typed == 200
	case int:
		return typed == 0 || typed == 200
	case int64:
		return typed == 0 || typed == 200
	case string:
		normalized := strings.ToLower(strings.TrimSpace(typed))
		return normalized == "" || normalized == "0" || normalized == "200" || normalized == "ok" || normalized == "success"
	default:
		return false
	}
}

func classifyGatewayError(parsed map[string]any, message string) domain.ErrorClass {
	class := domain.ErrorUnknown
	if code, ok := parsed["code"]; ok {
		class = errorClassFromCode(code, message, class)
	}
	return errorClassFromMessage(message, class)
}

func errorClassFromCode(code any, message string, fallback domain.ErrorClass) domain.ErrorClass {
	switch typed := code.(type) {
	case float64:
		return errorClassFromNumericCode(int(typed), message, fallback)
	case int:
		return errorClassFromNumericCode(typed, message, fallback)
	case int64:
		return errorClassFromNumericCode(int(typed), message, fallback)
	case string:
		normalized := strings.ToLower(strings.TrimSpace(typed))
		if numeric, err := strconv.Atoi(normalized); err == nil {
			return errorClassFromNumericCode(numeric, message, fallback)
		}
		return errorClassFromMessage(normalized+" "+message, fallback)
	default:
		return errorClassFromMessage(message, fallback)
	}
}

func errorClassFromNumericCode(code int, message string, fallback domain.ErrorClass) domain.ErrorClass {
	switch {
	case code == http.StatusUnauthorized || code == http.StatusForbidden || code == 10001 || code == 40101:
		return domain.ErrorConfigAuth
	case code == http.StatusTooManyRequests || code == 429 || code == 10029:
		return domain.ErrorRateLimit
	case code == http.StatusNotFound || code == 404:
		return domain.ErrorModelUnavailable
	case code == 402 || code == 10002:
		return domain.ErrorQuotaExhausted
	case code >= 500:
		return domain.ErrorUpstream5xx
	case code >= 400:
		return errorClassFromMessage(message, domain.ErrorValidation)
	default:
		return errorClassFromMessage(message, fallback)
	}
}

func errorClassFromMessage(message string, fallback domain.ErrorClass) domain.ErrorClass {
	normalized := strings.ToLower(message)
	switch {
	case strings.Contains(normalized, "unauthorized"), strings.Contains(normalized, "forbidden"), strings.Contains(normalized, "invalid key"), strings.Contains(normalized, "api key"), strings.Contains(normalized, "auth"), strings.Contains(normalized, "认证"), strings.Contains(normalized, "鉴权"), strings.Contains(normalized, "密钥"):
		return domain.ErrorConfigAuth
	case strings.Contains(normalized, "rate"), strings.Contains(normalized, "too many"), strings.Contains(normalized, "限流"), strings.Contains(normalized, "频率"):
		return domain.ErrorRateLimit
	case strings.Contains(normalized, "quota"), strings.Contains(normalized, "balance"), strings.Contains(normalized, "credit"), strings.Contains(normalized, "余额"), strings.Contains(normalized, "额度"):
		return domain.ErrorQuotaExhausted
	case strings.Contains(normalized, "model"), strings.Contains(normalized, "not found"), strings.Contains(normalized, "模型不存在"):
		return domain.ErrorModelUnavailable
	case strings.Contains(normalized, "unsupported"), strings.Contains(normalized, "not support"), strings.Contains(normalized, "不支持"):
		return domain.ErrorCapabilityUnsupported
	default:
		return fallback
	}
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}
