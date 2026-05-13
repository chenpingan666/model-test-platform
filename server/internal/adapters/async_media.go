package adapters

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"model-test-platform/server/internal/domain"
	"model-test-platform/server/internal/security"
)

const GenericAsyncMediaAdapterID = "generic-async-media"

type GenericAsyncMediaAdapter struct {
	client *http.Client
}

func NewGenericAsyncMediaAdapter(client *http.Client) *GenericAsyncMediaAdapter {
	if client == nil {
		client = &http.Client{Timeout: 30 * time.Second}
	}
	return &GenericAsyncMediaAdapter{client: client}
}

func (a *GenericAsyncMediaAdapter) ID() string { return GenericAsyncMediaAdapterID }

func (a *GenericAsyncMediaAdapter) Protocols() []domain.ProtocolType {
	return []domain.ProtocolType{domain.ProtocolAsyncMedia}
}

func (a *GenericAsyncMediaAdapter) Capabilities() []domain.Capability {
	return []domain.Capability{domain.CapabilityImage, domain.CapabilityVideo, domain.CapabilityAudio, domain.CapabilityAsyncTask}
}

func (a *GenericAsyncMediaAdapter) CheckKey(ctx context.Context, req KeyCheckRequest) (KeyCheckResult, error) {
	path := metadataString(req.Config.Metadata, "health_path", "models_path")
	if path == "" {
		return KeyCheckResult{Status: "passed", Health: domain.HealthHealthy, Permissions: map[string]any{"metadata_configured": true}}, nil
	}
	httpReq, err := a.request(ctx, req.Config, http.MethodGet, path, nil, nil)
	if err != nil {
		return KeyCheckResult{Status: "failed", Health: domain.HealthUnhealthy, ErrorClass: domain.ErrorValidation, Message: err.Error()}, err
	}
	resp, err := a.httpClient(req.Config).Do(httpReq)
	if err != nil {
		return KeyCheckResult{Status: "failed", Health: domain.HealthDegraded, ErrorClass: domain.ErrorTransientNetwork, Message: err.Error()}, err
	}
	defer resp.Body.Close()
	body, _ := readLimited(resp.Body)
	if resp.StatusCode >= 400 {
		httpErr := statusError(resp.StatusCode, body)
		return KeyCheckResult{Status: "failed", Health: healthForError(httpErr.ErrorClass), ErrorClass: httpErr.ErrorClass, Message: httpErr.Error()}, httpErr
	}
	return KeyCheckResult{
		Status:      "passed",
		Health:      domain.HealthHealthy,
		Permissions: map[string]any{"async_media": true},
		RawEvidence: map[string]any{"status_code": resp.StatusCode, "body": safeJSON(body)},
	}, nil
}

func (a *GenericAsyncMediaAdapter) ListModels(context.Context, ListModelsRequest) (ListModelsResult, error) {
	return ListModelsResult{}, ErrUnsupportedCapability
}

func (a *GenericAsyncMediaAdapter) Probe(context.Context, ProbeRequest) (ProbeResult, error) {
	return ProbeResult{Supported: true, Status: domain.ProbePassed, RawEvidence: map[string]any{"configured": true}}, nil
}

func (a *GenericAsyncMediaAdapter) CreateTask(ctx context.Context, req InvokeRequest) (TaskCreateResult, error) {
	path := metadataString(req.Config.Metadata, "create_path")
	if path == "" {
		return TaskCreateResult{ErrorClass: domain.ErrorValidation, Message: "async media create_path is required"}, ErrUnsupportedCapability
	}
	body := ensureModel(req.RequestBody, req.Model)
	payload, err := json.Marshal(body)
	if err != nil {
		return TaskCreateResult{}, err
	}
	httpReq, err := a.request(ctx, req.Config, http.MethodPost, path, payload, req.Headers)
	if err != nil {
		return TaskCreateResult{}, err
	}
	start := time.Now()
	resp, err := a.httpClient(req.Config).Do(httpReq)
	if err != nil {
		return TaskCreateResult{ErrorClass: domain.ErrorTransientNetwork, Message: err.Error()}, err
	}
	defer resp.Body.Close()
	rawBody, err := readLimited(resp.Body)
	if err != nil {
		return TaskCreateResult{}, err
	}
	if resp.StatusCode >= 400 {
		httpErr := statusError(resp.StatusCode, rawBody)
		return TaskCreateResult{ErrorClass: httpErr.ErrorClass, Message: httpErr.Error()}, httpErr
	}
	parsed := map[string]any{}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return TaskCreateResult{ErrorClass: domain.ErrorValidation, Message: err.Error()}, err
	}
	taskID := stringAtPath(parsed, metadataStringDefault(req.Config.Metadata, "task_id_path", "id"))
	if taskID == "" {
		return TaskCreateResult{ErrorClass: domain.ErrorValidation, Message: "async media create response missing task id"}, fmt.Errorf("async media create response missing task id")
	}
	now := time.Now()
	return TaskCreateResult{
		UpstreamTaskID: taskID,
		Status:         stringAtPath(parsed, metadataStringDefault(req.Config.Metadata, "status_path", "status")),
		NextPollAt:     now.Add(metadataDuration(req.Config.Metadata, "poll_interval_ms", 5*time.Second)),
		DeadlineAt:     now.Add(metadataDuration(req.Config.Metadata, "deadline_ms", 10*time.Minute)),
		Metadata: map[string]any{
			"create_status_code": resp.StatusCode,
			"create_duration_ms": time.Since(start).Milliseconds(),
			"create_response":    security.RedactMap(parsed),
		},
	}, nil
}

func (a *GenericAsyncMediaAdapter) PollTask(ctx context.Context, req TaskPollRequest) (TaskPollResult, error) {
	path := metadataString(req.Config.Metadata, "poll_path")
	if path == "" {
		return TaskPollResult{ErrorClass: domain.ErrorValidation, Message: "async media poll_path is required"}, ErrUnsupportedCapability
	}
	path = strings.ReplaceAll(path, "{task_id}", url.PathEscape(req.UpstreamTaskID))
	httpReq, err := a.request(ctx, req.Config, http.MethodGet, path, nil, nil)
	if err != nil {
		return TaskPollResult{}, err
	}
	resp, err := a.httpClient(req.Config).Do(httpReq)
	if err != nil {
		return TaskPollResult{ErrorClass: domain.ErrorTransientNetwork, Message: err.Error()}, err
	}
	defer resp.Body.Close()
	rawBody, err := readLimited(resp.Body)
	if err != nil {
		return TaskPollResult{}, err
	}
	if resp.StatusCode >= 400 {
		httpErr := statusError(resp.StatusCode, rawBody)
		return TaskPollResult{ErrorClass: httpErr.ErrorClass, Message: httpErr.Error()}, httpErr
	}
	parsed := map[string]any{}
	if err := json.Unmarshal(rawBody, &parsed); err != nil {
		return TaskPollResult{ErrorClass: domain.ErrorValidation, Message: err.Error()}, err
	}
	status := stringAtPath(parsed, metadataStringDefault(req.Config.Metadata, "status_path", "status"))
	nextPoll := time.Now().Add(metadataDuration(req.Config.Metadata, "poll_interval_ms", 5*time.Second))
	return TaskPollResult{
		Status:     status,
		NextPollAt: &nextPoll,
		Metadata: map[string]any{
			"poll_status_code": resp.StatusCode,
			"poll_response":    security.RedactMap(parsed),
			"artifact_urls":    stringsAtPath(parsed, metadataString(req.Config.Metadata, "artifact_urls_path")),
		},
	}, nil
}

func (a *GenericAsyncMediaAdapter) DownloadArtifacts(ctx context.Context, req ArtifactRequest) ([]ArtifactResult, error) {
	urls := append([]string{}, req.URLs...)
	if len(urls) == 0 {
		urls = stringsFromAny(req.Metadata["artifact_urls"])
	}
	results := make([]ArtifactResult, 0, len(urls))
	for idx, rawURL := range urls {
		rawURL = strings.TrimSpace(rawURL)
		if rawURL == "" {
			continue
		}
		if result, ok, err := artifactResultFromEmbeddedPayload(rawURL, idx+1); ok || err != nil {
			if err != nil {
				return nil, err
			}
			results = append(results, result)
			continue
		}
		httpReq, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		resp, err := a.httpClient(req.Config).Do(httpReq)
		if err != nil {
			return nil, err
		}
		if resp.StatusCode >= 400 {
			body, _ := readLimited(resp.Body)
			_ = resp.Body.Close()
			return nil, statusError(resp.StatusCode, body)
		}
		results = append(results, ArtifactResult{
			Kind:      artifactKindFromContentType(resp.Header.Get("Content-Type")),
			SourceURL: rawURL,
			MimeType:  resp.Header.Get("Content-Type"),
			SizeBytes: resp.ContentLength,
			Body:      resp.Body,
			Metadata:  map[string]any{"status_code": resp.StatusCode},
		})
	}
	return results, nil
}

func artifactResultFromEmbeddedPayload(value string, index int) (ArtifactResult, bool, error) {
	if value == "" {
		return ArtifactResult{}, false, nil
	}
	if !strings.HasPrefix(value, "data:") && !looksLikeBase64(value) {
		return ArtifactResult{}, false, nil
	}
	mediaType, decoded, err := decodeAsyncBase64Payload(value)
	if err != nil {
		return ArtifactResult{}, true, err
	}
	if mediaType == "" {
		mediaType = "application/octet-stream"
	}
	return ArtifactResult{
		Kind:      artifactKindFromContentType(mediaType),
		MimeType:  mediaType,
		SizeBytes: int64(len(decoded)),
		Body:      io.NopCloser(bytes.NewReader(decoded)),
		Metadata: map[string]any{
			"embedded_base64": true,
			"ref_index":       index,
		},
	}, true, nil
}

func decodeAsyncBase64Payload(value string) (string, []byte, error) {
	mediaType, encoded := splitAsyncDataURL(value)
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

func splitAsyncDataURL(value string) (string, string) {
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

func (a *GenericAsyncMediaAdapter) request(ctx context.Context, config ProviderConfig, method, path string, body []byte, headers map[string]string) (*http.Request, error) {
	endpoint, err := joinURL(config.BaseURL, path)
	if err != nil {
		return nil, err
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, endpoint, reader)
	if err != nil {
		return nil, err
	}
	applyHeaders(req, config.APIKey, headers)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (a *GenericAsyncMediaAdapter) httpClient(config ProviderConfig) *http.Client {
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

func metadataString(values map[string]any, keys ...string) string {
	for _, key := range keys {
		if value, ok := values[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.TrimSpace(value)
		}
	}
	return ""
}

func metadataStringDefault(values map[string]any, key, fallback string) string {
	if value := metadataString(values, key); value != "" {
		return value
	}
	return fallback
}

func metadataDuration(values map[string]any, key string, fallback time.Duration) time.Duration {
	if value, ok := numericValue(values[key]); ok && value > 0 {
		return time.Duration(value) * time.Millisecond
	}
	return fallback
}

func stringAtPath(values map[string]any, path string) string {
	if path == "" {
		return ""
	}
	current := any(values)
	for _, part := range strings.Split(path, ".") {
		m, ok := current.(map[string]any)
		if !ok {
			return ""
		}
		current = m[part]
	}
	if value, ok := current.(string); ok {
		return value
	}
	return fmt.Sprint(current)
}

func stringsAtPath(values map[string]any, path string) []string {
	if path == "" {
		return nil
	}
	current := []any{values}
	for _, segment := range strings.Split(path, ".") {
		next := make([]any, 0, len(current))
		for _, item := range current {
			next = append(next, valuesForPathSegment(item, segment)...)
		}
		if len(next) == 0 {
			return nil
		}
		current = next
	}
	out := make([]string, 0, len(current))
	for _, item := range current {
		out = append(out, stringsFromAny(item)...)
	}
	return out
}

func valuesForPathSegment(value any, segment string) []any {
	if strings.HasSuffix(segment, "[*]") {
		key := strings.TrimSuffix(segment, "[*]")
		values := valuesForPathSegment(value, key)
		out := make([]any, 0)
		for _, item := range values {
			switch typed := item.(type) {
			case []any:
				out = append(out, typed...)
			case []string:
				for _, text := range typed {
					out = append(out, text)
				}
			case []map[string]any:
				for _, entry := range typed {
					out = append(out, entry)
				}
			}
		}
		return out
	}
	switch typed := value.(type) {
	case map[string]any:
		if child, ok := typed[segment]; ok {
			return []any{child}
		}
	case []any:
		out := make([]any, 0, len(typed))
		for _, item := range typed {
			out = append(out, valuesForPathSegment(item, segment)...)
		}
		return out
	}
	return nil
}

func stringsFromAny(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if text, ok := item.(string); ok {
				out = append(out, text)
			}
		}
		return out
	case string:
		if typed == "" {
			return nil
		}
		return []string{typed}
	default:
		return nil
	}
}

func artifactKindFromContentType(contentType string) domain.ArtifactKind {
	contentType = strings.ToLower(contentType)
	switch {
	case strings.Contains(contentType, "image"):
		return domain.ArtifactImage
	case strings.Contains(contentType, "video"):
		return domain.ArtifactVideo
	case strings.Contains(contentType, "audio"):
		return domain.ArtifactAudio
	default:
		return domain.ArtifactRawResponse
	}
}
