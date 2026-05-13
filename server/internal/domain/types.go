package domain

import (
	"time"

	"gorm.io/datatypes"
)

type ProtocolType string

const (
	ProtocolOpenAICompatible ProtocolType = "openai-compatible"
	ProtocolNewAPICompatible ProtocolType = "newapi-compatible"
	ProtocolTuziCompatible   ProtocolType = "tuzi-compatible"
	ProtocolGeminiNative     ProtocolType = "gemini-native"
	ProtocolAnthropicNative  ProtocolType = "anthropic-native"
	ProtocolAsyncMedia       ProtocolType = "async-media"
)

type Status string

const (
	StatusPending   Status = "pending"
	StatusActive    Status = "active"
	StatusDisabled  Status = "disabled"
	StatusUnhealthy Status = "unhealthy"
	StatusDeleted   Status = "deleted"
)

type HealthStatus string

const (
	HealthUnknown   HealthStatus = "unknown"
	HealthHealthy   HealthStatus = "healthy"
	HealthDegraded  HealthStatus = "degraded"
	HealthUnhealthy HealthStatus = "unhealthy"
)

type JobStatus string

const (
	JobPending  JobStatus = "pending"
	JobQueued   JobStatus = "queued"
	JobRunning  JobStatus = "running"
	JobRetrying JobStatus = "retrying"
	JobPolling  JobStatus = "polling"
	JobPassed   JobStatus = "passed"
	JobFailed   JobStatus = "failed"
	JobSkipped  JobStatus = "skipped"
	JobCanceled JobStatus = "canceled"
	JobTimedOut JobStatus = "timed_out"
)

type ResultStatus string

const (
	ResultPassed   ResultStatus = "passed"
	ResultFailed   ResultStatus = "failed"
	ResultError    ResultStatus = "error"
	ResultSkipped  ResultStatus = "skipped"
	ResultCanceled ResultStatus = "canceled"
	ResultTimedOut ResultStatus = "timed_out"
)

type AsyncTaskStatus string

const (
	AsyncTaskCreated    AsyncTaskStatus = "created"
	AsyncTaskProcessing AsyncTaskStatus = "processing"
	AsyncTaskCompleted  AsyncTaskStatus = "completed"
	AsyncTaskFailed     AsyncTaskStatus = "failed"
	AsyncTaskCanceled   AsyncTaskStatus = "canceled"
	AsyncTaskTimedOut   AsyncTaskStatus = "timed_out"
)

type ErrorClass string

const (
	ErrorConfigAuth             ErrorClass = "CONFIG_AUTH"
	ErrorModelUnavailable       ErrorClass = "MODEL_UNAVAILABLE"
	ErrorCapabilityUnsupported  ErrorClass = "CAPABILITY_UNSUPPORTED"
	ErrorValidation             ErrorClass = "VALIDATION"
	ErrorRateLimit              ErrorClass = "RATE_LIMIT"
	ErrorQuotaExhausted         ErrorClass = "QUOTA_EXHAUSTED"
	ErrorTransientNetwork       ErrorClass = "TRANSIENT_NETWORK"
	ErrorUpstream5xx            ErrorClass = "UPSTREAM_5XX"
	ErrorStreamInterrupted      ErrorClass = "STREAM_INTERRUPTED"
	ErrorAsyncTimeout           ErrorClass = "ASYNC_TIMEOUT"
	ErrorAssertionFailed        ErrorClass = "ASSERTION_FAILED"
	ErrorArtifactDownloadFailed ErrorClass = "ARTIFACT_DOWNLOAD_FAILED"
	ErrorPolicySkipped          ErrorClass = "POLICY_SKIPPED"
	ErrorUnknown                ErrorClass = "UNKNOWN"
)

type Capability string

const (
	CapabilityChat          Capability = "chat"
	CapabilityChatStream    Capability = "chat_stream"
	CapabilityEmbedding     Capability = "embedding"
	CapabilityVision        Capability = "vision"
	CapabilityImage         Capability = "image"
	CapabilityAudio         Capability = "audio"
	CapabilityVideo         Capability = "video"
	CapabilityAsyncTask     Capability = "async_task"
	CapabilityFunctionTools Capability = "function_tools"
)

type InvocationMode string

const (
	InvocationModeSync   InvocationMode = "sync"
	InvocationModeStream InvocationMode = "stream"
	InvocationModeAsync  InvocationMode = "async"
)

type CapabilitySource string

const (
	CapabilitySourceDeclared  CapabilitySource = "declared"
	CapabilitySourceHeuristic CapabilitySource = "heuristic"
	CapabilitySourceProbed    CapabilitySource = "probed"
	CapabilitySourceFailed    CapabilitySource = "failed"
	CapabilitySourceManual    CapabilitySource = "manual"
)

type ProbeStatus string

const (
	ProbeUnknown     ProbeStatus = "unknown"
	ProbePending     ProbeStatus = "pending"
	ProbePassed      ProbeStatus = "passed"
	ProbeFailed      ProbeStatus = "failed"
	ProbeUnsupported ProbeStatus = "unsupported"
)

type ArtifactKind string

const (
	ArtifactRawRequest  ArtifactKind = "raw_request"
	ArtifactRawResponse ArtifactKind = "raw_response"
	ArtifactImage       ArtifactKind = "image"
	ArtifactAudio       ArtifactKind = "audio"
	ArtifactVideo       ArtifactKind = "video"
	ArtifactMusic       ArtifactKind = "music"
	ArtifactExport      ArtifactKind = "export"
)

type ExportStatus string

const (
	ExportPending ExportStatus = "pending"
	ExportRunning ExportStatus = "running"
	ExportReady   ExportStatus = "ready"
	ExportFailed  ExportStatus = "failed"
)

type ExportType string

const (
	ExportJSON ExportType = "json"
	ExportCSV  ExportType = "csv"
	ExportXLSX ExportType = "xlsx"
	ExportHTML ExportType = "html"
)

type RunStatus string

const (
	RunPending  RunStatus = "pending"
	RunRunning  RunStatus = "running"
	RunPaused   RunStatus = "paused"
	RunFinished RunStatus = "finished"
	RunCanceled RunStatus = "canceled"
	RunFailed   RunStatus = "failed"
)

type TargetCandidateStatus string

const (
	TargetCandidateIncluded TargetCandidateStatus = "included"
	TargetCandidateExcluded TargetCandidateStatus = "excluded"
)

type Timestamped struct {
	CreatedAt time.Time
	UpdatedAt time.Time
	DeletedAt *time.Time `gorm:"index"`
}

func JSONMap(v map[string]any) datatypes.JSONMap {
	if v == nil {
		return datatypes.JSONMap{}
	}
	return datatypes.JSONMap(v)
}
