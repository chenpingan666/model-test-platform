package adapters

import (
	"context"
	"errors"
	"io"
	"net/http"
	"time"

	"model-test-platform/server/internal/domain"
)

var (
	ErrUnsupportedCapability = errors.New("unsupported adapter capability")
	ErrAdapterNotFound       = errors.New("adapter not found")
)

type ProviderConfig struct {
	ProviderID    uint64
	ProviderKeyID uint64
	BaseURL       string
	APIKey        string
	Timeout       time.Duration
	ProxyURL      string
	Metadata      map[string]any
}

type CallProfile struct {
	ID               string
	Version          string
	Source           string
	Confidence       string
	AdapterID        string
	ProviderProtocol domain.ProtocolType
	EndpointFamily   string
	InvocationMode   domain.InvocationMode
	RequestShape     string
	Timeout          time.Duration
	StreamSupported  bool
	AsyncPollPolicy  map[string]any
	ArtifactPolicy   map[string]any
	RatePolicyHints  map[string]any
	Metadata         map[string]any
}

type ProviderAdapter interface {
	ID() string
	Protocols() []domain.ProtocolType
	Capabilities() []domain.Capability
	CheckKey(ctx context.Context, req KeyCheckRequest) (KeyCheckResult, error)
	ListModels(ctx context.Context, req ListModelsRequest) (ListModelsResult, error)
	Probe(ctx context.Context, req ProbeRequest) (ProbeResult, error)
}

type SyncInvoker interface {
	Invoke(ctx context.Context, req InvokeRequest) (InvokeResult, error)
}

type StreamInvoker interface {
	InvokeStream(ctx context.Context, req InvokeRequest, sink StreamEventSink) (InvokeResult, error)
}

type AsyncTaskInvoker interface {
	CreateTask(ctx context.Context, req InvokeRequest) (TaskCreateResult, error)
	PollTask(ctx context.Context, req TaskPollRequest) (TaskPollResult, error)
	DownloadArtifacts(ctx context.Context, req ArtifactRequest) ([]ArtifactResult, error)
}

type KeyCheckRequest struct {
	Config     ProviderConfig
	ProbeModel string
}

type KeyCheckResult struct {
	Status      string
	Health      domain.HealthStatus
	ErrorClass  domain.ErrorClass
	Message     string
	Balance     *float64
	Quota       map[string]any
	Permissions map[string]any
	ModelIDs    []string
	RawEvidence map[string]any
}

type ListModelsRequest struct {
	Config ProviderConfig
}

type ListedModel struct {
	ExternalID  string
	DisplayName string
	Owner       string
	CreatedAt   *time.Time
	Metadata    map[string]any
}

type ListModelsResult struct {
	Models      []ListedModel
	RawEvidence map[string]any
}

type ProbeRequest struct {
	Config     ProviderConfig
	Model      string
	Capability domain.Capability
	Payload    map[string]any
	Profile    *CallProfile
}

type ProbeResult struct {
	Supported   bool
	Status      domain.ProbeStatus
	ErrorClass  domain.ErrorClass
	Message     string
	RawEvidence map[string]any
}

type InvokeRequest struct {
	Config      ProviderConfig
	Model       string
	Capability  domain.Capability
	RequestBody map[string]any
	Headers     map[string]string
	Metadata    map[string]any
	Profile     *CallProfile
}

type InvokeResult struct {
	StatusCode      int
	Content         string
	Output          map[string]any
	Usage           Usage
	Artifacts       []ArtifactRef
	Headers         map[string]string
	Latency         time.Duration
	TimeToFirstByte time.Duration
	StreamMetrics   StreamMetrics
	ErrorClass      domain.ErrorClass
	ErrorMessage    string
	RawRequest      map[string]any
	RawResponse     map[string]any
}

type ArtifactRef struct {
	ID        string
	Kind      domain.ArtifactKind
	MIMEType  string
	SizeBytes int64
	Checksum  string
	SourceURL string
	ObjectURI string
	Body      io.ReadCloser
	Metadata  map[string]any
}

type Usage struct {
	PromptTokens     *int64
	CompletionTokens *int64
	TotalTokens      *int64
	Details          map[string]any
}

type StreamMetrics struct {
	EventCount     int
	Interrupted    bool
	PartialContent string
}

type StreamEvent struct {
	Type    string
	Data    []byte
	Content string
	Error   error
	At      time.Time
}

type StreamEventSink interface {
	OnEvent(ctx context.Context, event StreamEvent) error
}

type StreamEventSinkFunc func(context.Context, StreamEvent) error

func (f StreamEventSinkFunc) OnEvent(ctx context.Context, event StreamEvent) error {
	return f(ctx, event)
}

type TaskCreateResult struct {
	UpstreamTaskID string
	Status         string
	NextPollAt     time.Time
	DeadlineAt     time.Time
	ErrorClass     domain.ErrorClass
	Message        string
	Metadata       map[string]any
}

type TaskPollRequest struct {
	Config         ProviderConfig
	UpstreamTaskID string
	Metadata       map[string]any
	Profile        *CallProfile
}

type TaskPollResult struct {
	Status     string
	NextPollAt *time.Time
	ErrorClass domain.ErrorClass
	Message    string
	Metadata   map[string]any
}

type ArtifactRequest struct {
	Config         ProviderConfig
	UpstreamTaskID string
	URLs           []string
	Metadata       map[string]any
	Profile        *CallProfile
}

type ArtifactResult struct {
	Kind      domain.ArtifactKind
	SourceURL string
	MimeType  string
	SizeBytes int64
	Checksum  string
	Body      io.ReadCloser
	Metadata  map[string]any
}

type HTTPStatusError struct {
	StatusCode int
	ErrorClass domain.ErrorClass
	Message    string
	Body       []byte
}

func (e *HTTPStatusError) Error() string {
	if e.Message != "" {
		return e.Message
	}
	return http.StatusText(e.StatusCode)
}
