package domain

import (
	"time"

	"gorm.io/datatypes"
)

type Provider struct {
	ID               uint64       `gorm:"primaryKey;autoIncrement"`
	Name             string       `gorm:"size:160;not null;uniqueIndex"`
	DisplayName      string       `gorm:"size:200;not null"`
	Protocol         ProtocolType `gorm:"size:64;not null;index"`
	BaseURL          string       `gorm:"size:2048;not null"`
	ProxyURL         *string      `gorm:"size:2048"`
	TimeoutMillis    int          `gorm:"not null;default:30000"`
	Status           Status       `gorm:"size:32;not null;default:pending;index"`
	HealthStatus     HealthStatus `gorm:"size:32;not null;default:unknown;index"`
	RatePolicy       datatypes.JSONMap
	BudgetPolicy     datatypes.JSONMap
	Metadata         datatypes.JSONMap
	LastCheckedAt    *time.Time
	LastCheckMessage string `gorm:"size:1024"`
	Timestamped
}

type ProviderKey struct {
	ID                uint64   `gorm:"primaryKey;autoIncrement"`
	ProviderID        uint64   `gorm:"not null;index"`
	Provider          Provider `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE"`
	Name              string   `gorm:"size:160;not null"`
	KeyCiphertext     []byte   `gorm:"type:varbinary(4096);not null"`
	KeyNonce          []byte   `gorm:"type:varbinary(32);not null"`
	KeyFingerprint    string   `gorm:"size:128;not null;index"`
	KeyPrefix         string   `gorm:"size:32"`
	KeySuffix         string   `gorm:"size:32"`
	Owner             string   `gorm:"size:160"`
	Labels            datatypes.JSONMap
	Status            Status       `gorm:"size:32;not null;default:pending;index"`
	HealthStatus      HealthStatus `gorm:"size:32;not null;default:unknown;index"`
	RatePolicy        datatypes.JSONMap
	BudgetPolicy      datatypes.JSONMap
	Metadata          datatypes.JSONMap
	LastCheckedAt     *time.Time
	LastCheckStatus   string `gorm:"size:64"`
	LastCheckError    string `gorm:"size:1024"`
	LastCheckEvidence *uint64
	Timestamped
}

type KeyCheck struct {
	ID                  uint64       `gorm:"primaryKey;autoIncrement"`
	ProviderID          uint64       `gorm:"not null;index"`
	ProviderKeyID       uint64       `gorm:"not null;index"`
	AdapterID           string       `gorm:"size:96;not null"`
	Status              string       `gorm:"size:64;not null;index"`
	HealthStatus        HealthStatus `gorm:"size:32;not null;default:unknown"`
	ErrorClass          *ErrorClass  `gorm:"size:64;index"`
	ErrorMessage        string       `gorm:"size:2048"`
	Balance             *float64
	Quota               datatypes.JSONMap
	PermissionSummary   datatypes.JSONMap
	AvailableModelCount int
	EvidenceArtifactID  *uint64
	StartedAt           time.Time
	FinishedAt          *time.Time
	Timestamped
}

type KeyModelAvailability struct {
	ID                 uint64      `gorm:"primaryKey;autoIncrement"`
	ProviderID         uint64      `gorm:"not null;index"`
	ProviderKeyID      uint64      `gorm:"not null;uniqueIndex:idx_key_model"`
	ModelID            uint64      `gorm:"not null;uniqueIndex:idx_key_model"`
	ExternalModelID    string      `gorm:"size:255;not null;index"`
	Available          bool        `gorm:"not null;default:true;index"`
	Status             ProbeStatus `gorm:"size:32;not null;default:unknown"`
	ErrorClass         *ErrorClass `gorm:"size:64"`
	LastCheckedAt      *time.Time
	EvidenceArtifactID *uint64
	Metadata           datatypes.JSONMap
	Timestamped
}

type AuditLog struct {
	ID         uint64 `gorm:"primaryKey;autoIncrement"`
	Actor      string `gorm:"size:160;not null;index"`
	Action     string `gorm:"size:128;not null;index"`
	EntityType string `gorm:"size:96;not null;index"`
	EntityID   string `gorm:"size:96;not null;index"`
	RequestID  string `gorm:"size:128;index"`
	BeforeDiff datatypes.JSONMap
	AfterDiff  datatypes.JSONMap
	Summary    string    `gorm:"size:2048"`
	CreatedAt  time.Time `gorm:"index"`
}

type CapabilityDefinition struct {
	ID              uint64     `gorm:"primaryKey;autoIncrement"`
	Name            Capability `gorm:"size:96;not null;uniqueIndex"`
	DisplayName     string     `gorm:"size:160;not null"`
	Category        string     `gorm:"size:64;not null;index"`
	Description     string     `gorm:"size:2048"`
	SyncSupported   bool       `gorm:"not null;default:false"`
	StreamSupported bool       `gorm:"not null;default:false"`
	AsyncSupported  bool       `gorm:"not null;default:false"`
	MediaKind       string     `gorm:"size:64"`
	Metadata        datatypes.JSONMap
	Timestamped
}

type Model struct {
	ID              uint64   `gorm:"primaryKey;autoIncrement"`
	ProviderID      uint64   `gorm:"not null;uniqueIndex:idx_provider_external_model"`
	Provider        Provider `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE"`
	ExternalID      string   `gorm:"size:255;not null;uniqueIndex:idx_provider_external_model"`
	DisplayName     string   `gorm:"size:255;not null"`
	Owner           string   `gorm:"size:160"`
	Family          string   `gorm:"size:160;index"`
	DiscoverySource string   `gorm:"size:64;not null;default:manual;index"`
	Status          Status   `gorm:"size:32;not null;default:active;index"`
	AdapterOverride string   `gorm:"size:96"`
	Metadata        datatypes.JSONMap
	DiscoveredAt    *time.Time
	LastSeenAt      *time.Time
	StaleAt         *time.Time
	Timestamped
}

type DiscoveryRun struct {
	ID                 uint64      `gorm:"primaryKey;autoIncrement"`
	ProviderID         uint64      `gorm:"not null;index"`
	ProviderKeyID      *uint64     `gorm:"index"`
	AdapterID          string      `gorm:"size:96;not null"`
	Status             string      `gorm:"size:64;not null;index"`
	ErrorClass         *ErrorClass `gorm:"size:64;index"`
	ErrorMessage       string      `gorm:"size:2048"`
	DiscoveredCount    int
	AddedCount         int
	RemovedCount       int
	ChangedCount       int
	StaleCount         int
	EvidenceArtifactID *uint64
	StartedAt          time.Time
	FinishedAt         *time.Time
	Timestamped
}

type ModelCapability struct {
	ID                 uint64           `gorm:"primaryKey;autoIncrement"`
	ProviderID         uint64           `gorm:"not null;index"`
	ModelID            uint64           `gorm:"not null;uniqueIndex:idx_model_capability"`
	Model              Model            `gorm:"constraint:OnUpdate:CASCADE,OnDelete:CASCADE"`
	Capability         Capability       `gorm:"size:96;not null;uniqueIndex:idx_model_capability;index"`
	Source             CapabilitySource `gorm:"size:32;not null;index"`
	Confidence         string           `gorm:"size:32;not null;default:unknown"`
	ProbeStatus        ProbeStatus      `gorm:"size:32;not null;default:unknown;index"`
	Details            datatypes.JSONMap
	LastProbedAt       *time.Time
	EvidenceArtifactID *uint64
	Timestamped
}

type CapabilityHistory struct {
	ID                 uint64           `gorm:"primaryKey;autoIncrement"`
	ProviderID         uint64           `gorm:"not null;index"`
	ModelID            uint64           `gorm:"not null;index"`
	ModelCapabilityID  uint64           `gorm:"not null;index"`
	Capability         Capability       `gorm:"size:96;not null;index"`
	PreviousSource     CapabilitySource `gorm:"size:32"`
	NewSource          CapabilitySource `gorm:"size:32;not null"`
	PreviousStatus     ProbeStatus      `gorm:"size:32"`
	NewStatus          ProbeStatus      `gorm:"size:32;not null"`
	ErrorClass         *ErrorClass      `gorm:"size:64"`
	EvidenceArtifactID *uint64
	ChangedBy          string    `gorm:"size:160"`
	ChangeReason       string    `gorm:"size:512"`
	CreatedAt          time.Time `gorm:"index"`
}

type ModelPricing struct {
	ID                   uint64 `gorm:"primaryKey;autoIncrement"`
	ProviderID           uint64 `gorm:"not null;index"`
	ModelID              uint64 `gorm:"not null;uniqueIndex:idx_model_pricing"`
	Currency             string `gorm:"size:16;not null;default:USD"`
	InputTokenUnitPrice  *float64
	OutputTokenUnitPrice *float64
	ImageUnitPrice       *float64
	AudioSecondUnitPrice *float64
	VideoSecondUnitPrice *float64
	Details              datatypes.JSONMap
	EffectiveFrom        *time.Time
	EffectiveTo          *time.Time
	Timestamped
}

type ModelCallProfile struct {
	ID               uint64         `gorm:"primaryKey;autoIncrement"`
	ProviderID       uint64         `gorm:"not null;index;uniqueIndex:idx_model_call_profile_route"`
	ModelID          *uint64        `gorm:"index;uniqueIndex:idx_model_call_profile_route"`
	Capability       Capability     `gorm:"size:96;not null;index;uniqueIndex:idx_model_call_profile_route"`
	ProviderProtocol ProtocolType   `gorm:"size:64;not null;index"`
	AdapterID        string         `gorm:"size:96;not null;index"`
	EndpointFamily   string         `gorm:"size:128;not null;index"`
	InvocationMode   InvocationMode `gorm:"size:32;not null;index;uniqueIndex:idx_model_call_profile_route"`
	RequestShape     string         `gorm:"size:128;not null"`
	TimeoutMillis    int            `gorm:"not null;default:0"`
	StreamSupported  bool           `gorm:"not null;default:false"`
	AsyncPollPolicy  datatypes.JSONMap
	ArtifactPolicy   datatypes.JSONMap
	RatePolicyHints  datatypes.JSONMap
	OverrideSource   string `gorm:"size:64;not null;default:heuristic;index"`
	Confidence       string `gorm:"size:32;not null;default:medium;index"`
	Metadata         datatypes.JSONMap
	Timestamped
}

type Fixture struct {
	ID         uint64 `gorm:"primaryKey;autoIncrement"`
	Name       string `gorm:"size:200;not null;index"`
	Kind       string `gorm:"size:64;not null;index"`
	Content    datatypes.JSON
	ArtifactID *uint64
	SourceURL  string `gorm:"size:2048"`
	Checksum   string `gorm:"size:128"`
	Metadata   datatypes.JSONMap
	Timestamped
}

type Assertion struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	OwnerType string `gorm:"size:64;not null;index"`
	OwnerID   uint64 `gorm:"not null;index"`
	Kind      string `gorm:"size:64;not null;index"`
	Path      string `gorm:"size:512"`
	Expected  datatypes.JSON
	Config    datatypes.JSONMap
	SortOrder int
	Timestamped
}

type TestCase struct {
	ID               uint64     `gorm:"primaryKey;autoIncrement"`
	Name             string     `gorm:"size:200;not null;index"`
	Description      string     `gorm:"size:2048"`
	Capability       Capability `gorm:"size:96;not null;index"`
	CurrentVersionID *uint64
	Status           Status `gorm:"size:32;not null;default:active;index"`
	Tags             datatypes.JSONMap
	TimeoutMillis    int     `gorm:"not null;default:60000"`
	CostWeight       float64 `gorm:"not null;default:1"`
	Metadata         datatypes.JSONMap
	Timestamped
}

type TestCaseVersion struct {
	ID              uint64     `gorm:"primaryKey;autoIncrement"`
	TestCaseID      uint64     `gorm:"not null;uniqueIndex:idx_case_version;index"`
	Version         int        `gorm:"not null;uniqueIndex:idx_case_version"`
	Capability      Capability `gorm:"size:96;not null;index"`
	RequestTemplate datatypes.JSON
	FixtureRefs     datatypes.JSONMap
	AssertionRefs   datatypes.JSONMap
	TimeoutMillis   int `gorm:"not null;default:60000"`
	Tags            datatypes.JSONMap
	CostWeight      float64   `gorm:"not null;default:1"`
	CreatedBy       string    `gorm:"size:160"`
	CreatedAt       time.Time `gorm:"index"`
}

type Suite struct {
	ID               uint64 `gorm:"primaryKey;autoIncrement"`
	Name             string `gorm:"size:200;not null;index"`
	Description      string `gorm:"size:2048"`
	CurrentVersionID *uint64
	Status           Status `gorm:"size:32;not null;default:active;index"`
	Tags             datatypes.JSONMap
	Metadata         datatypes.JSONMap
	Timestamped
}

type SuiteVersion struct {
	ID                uint64 `gorm:"primaryKey;autoIncrement"`
	SuiteID           uint64 `gorm:"not null;uniqueIndex:idx_suite_version"`
	Version           int    `gorm:"not null;uniqueIndex:idx_suite_version"`
	CaseSelectors     datatypes.JSONMap
	TargetSelectors   datatypes.JSONMap
	Schedule          datatypes.JSONMap
	ConcurrencyPolicy datatypes.JSONMap
	BudgetPolicy      datatypes.JSONMap
	CreatedBy         string    `gorm:"size:160"`
	CreatedAt         time.Time `gorm:"index"`
}

type SuiteCaseVersionBinding string

const (
	SuiteCaseVersionFollowLatest SuiteCaseVersionBinding = "follow_latest"
	SuiteCaseVersionPinned       SuiteCaseVersionBinding = "pinned"
)

type SuiteCase struct {
	ID                uint64                  `gorm:"primaryKey;autoIncrement"`
	SuiteVersionID    uint64                  `gorm:"not null;uniqueIndex:idx_suite_case"`
	TestCaseID        uint64                  `gorm:"not null;uniqueIndex:idx_suite_case"`
	TestCaseVersionID uint64                  `gorm:"not null"`
	VersionBinding    SuiteCaseVersionBinding `gorm:"size:32;not null;default:follow_latest;index"`
	SortOrder         int
	CreatedAt         time.Time
}

type Selector struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	OwnerType string `gorm:"size:64;not null;index"`
	OwnerID   uint64 `gorm:"not null;index"`
	Kind      string `gorm:"size:64;not null;index"`
	Criteria  datatypes.JSONMap
	Enabled   bool `gorm:"not null;default:true;index"`
	Timestamped
}

type BudgetPolicy struct {
	ID                    uint64 `gorm:"primaryKey;autoIncrement"`
	OwnerType             string `gorm:"size:64;not null;index"`
	OwnerID               uint64 `gorm:"not null;index"`
	Currency              string `gorm:"size:16;not null;default:USD"`
	MaxCost               *float64
	MaxJobs               *int
	MaxMediaTasks         *int
	ConfirmationThreshold *float64
	OnExhaustion          string `gorm:"size:64;not null;default:pause"`
	Config                datatypes.JSONMap
	Timestamped
}

type SuiteSchedule struct {
	ID             uint64 `gorm:"primaryKey;autoIncrement"`
	SuiteID        uint64 `gorm:"not null;index"`
	SuiteVersionID uint64 `gorm:"not null;index"`
	CronExpression string `gorm:"size:128;not null"`
	Timezone       string `gorm:"size:64;not null;default:UTC"`
	Enabled        bool   `gorm:"not null;default:false;index"`
	NextRunAt      *time.Time
	Metadata       datatypes.JSONMap
	Timestamped
}

type SuiteTargetCandidate struct {
	ID                      uint64                `gorm:"primaryKey;autoIncrement"`
	PreviewID               string                `gorm:"size:64;not null;index"`
	SuiteID                 uint64                `gorm:"not null;index"`
	SuiteVersionID          uint64                `gorm:"not null;index"`
	TestCaseID              uint64                `gorm:"not null;index"`
	TestCaseVersionID       uint64                `gorm:"not null;index"`
	ProviderID              uint64                `gorm:"not null;index"`
	ProviderKeyID           uint64                `gorm:"not null;index"`
	ModelID                 uint64                `gorm:"not null;index"`
	Capability              Capability            `gorm:"size:96;not null;index"`
	Status                  TargetCandidateStatus `gorm:"size:32;not null;default:included;index"`
	ExclusionReason         string                `gorm:"size:1024"`
	SelectorSnapshot        datatypes.JSONMap
	ProfileSnapshot         datatypes.JSONMap
	ProfileSource           string         `gorm:"size:64;index"`
	AdapterID               string         `gorm:"size:96;index"`
	EndpointFamily          string         `gorm:"size:128;index"`
	InvocationMode          InvocationMode `gorm:"size:32;index"`
	EstimatedQueue          string         `gorm:"size:64"`
	EstimatedMediaTaskCount int
	EstimatedCost           *float64
	Currency                string `gorm:"size:16;not null;default:USD"`
	Metadata                datatypes.JSONMap
	Timestamped
}

type Run struct {
	ID             uint64    `gorm:"primaryKey;autoIncrement"`
	SuiteID        uint64    `gorm:"not null;index"`
	SuiteVersionID uint64    `gorm:"not null;index"`
	Name           string    `gorm:"size:200;not null"`
	Status         RunStatus `gorm:"size:32;not null;default:pending;index"`
	InitiatedBy    string    `gorm:"size:160;index"`
	RequestID      string    `gorm:"size:128;index"`
	Selectors      datatypes.JSONMap
	BudgetPolicy   datatypes.JSONMap
	TotalJobs      int
	QueuedJobs     int
	RunningJobs    int
	PollingJobs    int
	PassedJobs     int
	FailedJobs     int
	SkippedJobs    int
	CanceledJobs   int
	TimedOutJobs   int
	EstimatedCost  *float64
	ActualCost     *float64
	StartedAt      *time.Time
	FinishedAt     *time.Time
	Timestamped
}

type Job struct {
	ID                uint64         `gorm:"primaryKey;autoIncrement"`
	RunID             uint64         `gorm:"not null;index:idx_run_status_priority,priority:1"`
	SuiteID           uint64         `gorm:"not null;index"`
	SuiteVersionID    uint64         `gorm:"not null"`
	TestCaseID        uint64         `gorm:"not null;index"`
	TestCaseVersionID uint64         `gorm:"not null"`
	ProviderID        uint64         `gorm:"not null;index"`
	ProviderKeyID     uint64         `gorm:"not null;index"`
	ModelID           uint64         `gorm:"not null;index"`
	Capability        Capability     `gorm:"size:96;not null;index"`
	Status            JobStatus      `gorm:"size:32;not null;default:pending;index:idx_run_status_priority,priority:2"`
	Priority          int            `gorm:"not null;default:0;index:idx_run_status_priority,priority:3"`
	Queue             string         `gorm:"size:64;not null;default:default;index"`
	IdempotencyKey    string         `gorm:"size:160;not null;uniqueIndex"`
	AttemptCount      int            `gorm:"not null;default:0"`
	MaxAttempts       int            `gorm:"not null;default:3"`
	PolicyReason      string         `gorm:"size:512"`
	TargetCandidateID *uint64        `gorm:"index"`
	AdapterID         string         `gorm:"size:96;index"`
	EndpointFamily    string         `gorm:"size:128;index"`
	InvocationMode    InvocationMode `gorm:"size:32;index"`
	ProfileSource     string         `gorm:"size:64;index"`
	ProfileSnapshot   datatypes.JSONMap
	ExecutionHints    datatypes.JSONMap
	QueuedAt          *time.Time
	StartedAt         *time.Time
	FinishedAt        *time.Time
	Timestamped
}

type Attempt struct {
	ID                 uint64         `gorm:"primaryKey;autoIncrement"`
	RunID              uint64         `gorm:"not null;index"`
	JobID              uint64         `gorm:"not null;uniqueIndex:idx_job_attempt"`
	AttemptNo          int            `gorm:"not null;uniqueIndex:idx_job_attempt"`
	ProviderID         uint64         `gorm:"not null;index"`
	ProviderKeyID      uint64         `gorm:"not null;index"`
	ModelID            uint64         `gorm:"not null;index"`
	TestCaseID         uint64         `gorm:"not null;index"`
	Capability         Capability     `gorm:"size:96;not null;index"`
	AdapterID          string         `gorm:"size:96;not null;index"`
	Status             ResultStatus   `gorm:"size:32;not null;index"`
	ErrorClass         *ErrorClass    `gorm:"size:64;index"`
	ErrorMessage       string         `gorm:"size:2048"`
	EndpointFamily     string         `gorm:"size:128;index"`
	InvocationMode     InvocationMode `gorm:"size:32;index"`
	ProfileSource      string         `gorm:"size:64;index"`
	ProfileSnapshot    datatypes.JSONMap
	RequestMetadata    datatypes.JSONMap
	ResponseMetadata   datatypes.JSONMap
	LatencyMillis      *int64
	TTFBMillis         *int64
	StreamEventCount   int
	RetryReason        string `gorm:"size:512"`
	TraceID            string `gorm:"size:128;index"`
	RequestArtifactID  *uint64
	ResponseArtifactID *uint64
	StartedAt          time.Time
	FinishedAt         *time.Time
	Timestamped
}

type AsyncTask struct {
	ID               uint64         `gorm:"primaryKey;autoIncrement"`
	RunID            uint64         `gorm:"not null;index"`
	JobID            uint64         `gorm:"not null;index:idx_async_job_status,priority:1"`
	AttemptID        uint64         `gorm:"not null;index"`
	ProviderID       uint64         `gorm:"not null;index:idx_async_provider_task,priority:1"`
	ProviderKeyID    uint64         `gorm:"not null;index"`
	ModelID          uint64         `gorm:"not null;index"`
	AdapterID        string         `gorm:"size:96;not null;index"`
	EndpointFamily   string         `gorm:"size:128;index"`
	InvocationMode   InvocationMode `gorm:"size:32;index"`
	ProfileSource    string         `gorm:"size:64;index"`
	ProfileSnapshot  datatypes.JSONMap
	UpstreamTaskID   string          `gorm:"size:255;not null;index:idx_async_provider_task,priority:2"`
	Status           AsyncTaskStatus `gorm:"size:32;not null;index;index:idx_async_job_status,priority:2;index:idx_async_status_next_poll,priority:1"`
	PollCount        int             `gorm:"not null;default:0"`
	NextPollAt       *time.Time      `gorm:"index:idx_async_status_next_poll,priority:2"`
	DeadlineAt       *time.Time      `gorm:"index"`
	LastPolledAt     *time.Time
	CompletedAt      *time.Time
	ErrorClass       *ErrorClass `gorm:"size:64;index"`
	ErrorMessage     string      `gorm:"size:2048"`
	ProviderMetadata datatypes.JSONMap
	ArtifactMetadata datatypes.JSONMap
	Timestamped
}

type Result struct {
	ID                 uint64         `gorm:"primaryKey;autoIncrement"`
	RunID              uint64         `gorm:"not null;index"`
	JobID              uint64         `gorm:"not null;uniqueIndex"`
	AttemptID          uint64         `gorm:"not null;index"`
	ProviderID         uint64         `gorm:"not null;index"`
	ProviderKeyID      uint64         `gorm:"not null;index"`
	ModelID            uint64         `gorm:"not null;index"`
	TestCaseID         uint64         `gorm:"not null;index"`
	Capability         Capability     `gorm:"size:96;not null;index"`
	Status             ResultStatus   `gorm:"size:32;not null;index"`
	ErrorClass         *ErrorClass    `gorm:"size:64;index"`
	ErrorMessage       string         `gorm:"size:2048"`
	TargetCandidateID  *uint64        `gorm:"index"`
	AdapterID          string         `gorm:"size:96;index"`
	EndpointFamily     string         `gorm:"size:128;index"`
	InvocationMode     InvocationMode `gorm:"size:32;index"`
	ProfileSource      string         `gorm:"size:64;index"`
	ProfileSnapshot    datatypes.JSONMap
	ProviderStatusCode *int
	OutputSummary      datatypes.JSONMap
	AssertionSummary   datatypes.JSONMap
	UsageRecordID      *uint64
	CostEstimateID     *uint64
	LatencyMillis      *int64
	TTFBMillis         *int64
	StreamMetrics      datatypes.JSONMap
	ArtifactRefs       datatypes.JSONMap
	FinishedAt         *time.Time `gorm:"index"`
	Timestamped
}

type ResultSummary struct {
	ID            uint64       `gorm:"primaryKey;autoIncrement"`
	RunID         uint64       `gorm:"not null;index"`
	JobID         uint64       `gorm:"not null;uniqueIndex"`
	ResultID      *uint64      `gorm:"index"`
	Status        ResultStatus `gorm:"size:32;not null;index"`
	ErrorClass    *ErrorClass  `gorm:"size:64;index"`
	LatencyMillis *int64
	Summary       datatypes.JSONMap
	Timestamped
}

type UsageRecord struct {
	ID               uint64  `gorm:"primaryKey;autoIncrement"`
	RunID            uint64  `gorm:"not null;index"`
	JobID            uint64  `gorm:"not null;index"`
	AttemptID        uint64  `gorm:"not null;index"`
	ResultID         *uint64 `gorm:"index"`
	ProviderID       uint64  `gorm:"not null;index"`
	ModelID          uint64  `gorm:"not null;index"`
	PromptTokens     *int64
	CompletionTokens *int64
	TotalTokens      *int64
	MediaUnits       datatypes.JSONMap
	DurationMillis   *int64
	Unavailable      bool `gorm:"not null;default:false"`
	ProviderDetails  datatypes.JSONMap
	Timestamped
}

type CostEstimate struct {
	ID             uint64  `gorm:"primaryKey;autoIncrement"`
	RunID          uint64  `gorm:"not null;index"`
	JobID          uint64  `gorm:"not null;index"`
	ResultID       *uint64 `gorm:"index"`
	ModelPricingID *uint64
	Currency       string `gorm:"size:16;not null;default:USD"`
	Amount         *float64
	Unavailable    bool   `gorm:"not null;default:false"`
	Reason         string `gorm:"size:512"`
	Inputs         datatypes.JSONMap
	Timestamped
}

type Artifact struct {
	ID             uint64       `gorm:"primaryKey;autoIncrement"`
	RunID          *uint64      `gorm:"index"`
	JobID          *uint64      `gorm:"index"`
	AttemptID      *uint64      `gorm:"index"`
	ResultID       *uint64      `gorm:"index"`
	Kind           ArtifactKind `gorm:"size:64;not null;index"`
	ObjectURI      string       `gorm:"size:2048;not null"`
	MimeType       string       `gorm:"size:160"`
	SizeBytes      int64
	Checksum       string `gorm:"size:128;index"`
	RedactionState string `gorm:"size:64;not null;default:redacted;index"`
	SourceURL      string `gorm:"size:2048"`
	Metadata       datatypes.JSONMap
	Timestamped
}

type Export struct {
	ID           uint64       `gorm:"primaryKey;autoIncrement"`
	Type         ExportType   `gorm:"size:32;not null;index"`
	Status       ExportStatus `gorm:"size:32;not null;default:pending;index"`
	RequestedBy  string       `gorm:"size:160;index"`
	RequestID    string       `gorm:"size:128;index"`
	Filters      datatypes.JSONMap
	ArtifactID   *uint64
	ErrorMessage string `gorm:"size:2048"`
	StartedAt    *time.Time
	FinishedAt   *time.Time
	Timestamped
}

type ReportSnapshot struct {
	ID        uint64 `gorm:"primaryKey;autoIncrement"`
	RunID     uint64 `gorm:"not null;index"`
	Scope     string `gorm:"size:96;not null;index"`
	ScopeKey  string `gorm:"size:255;not null;index"`
	Summary   datatypes.JSONMap
	CreatedAt time.Time `gorm:"index"`
}

type CircuitState struct {
	ID           uint64 `gorm:"primaryKey;autoIncrement"`
	Scope        string `gorm:"size:64;not null;uniqueIndex:idx_circuit_scope"`
	ScopeID      uint64 `gorm:"not null;uniqueIndex:idx_circuit_scope"`
	State        string `gorm:"size:32;not null;default:closed;index"`
	Reason       string `gorm:"size:512"`
	FailureCount int
	OpenedAt     *time.Time
	HalfOpenAt   *time.Time
	ClosedAt     *time.Time
	Metadata     datatypes.JSONMap
	Timestamped
}

type SchedulerLock struct {
	ID          uint64    `gorm:"primaryKey;autoIncrement"`
	Name        string    `gorm:"size:160;not null;uniqueIndex"`
	Owner       string    `gorm:"size:160;not null"`
	ExpiresAt   time.Time `gorm:"not null;index"`
	HeartbeatAt time.Time `gorm:"not null"`
	CreatedAt   time.Time
	UpdatedAt   time.Time
}

func AllModels() []any {
	return []any{
		&Provider{}, &ProviderKey{}, &KeyCheck{}, &KeyModelAvailability{}, &AuditLog{},
		&CapabilityDefinition{}, &Model{}, &DiscoveryRun{}, &ModelCapability{}, &CapabilityHistory{}, &ModelPricing{}, &ModelCallProfile{},
		&Fixture{}, &Assertion{}, &TestCase{}, &TestCaseVersion{}, &Suite{}, &SuiteVersion{}, &SuiteCase{}, &Selector{}, &BudgetPolicy{}, &SuiteSchedule{}, &SuiteTargetCandidate{},
		&Run{}, &Job{}, &Attempt{}, &AsyncTask{}, &Result{}, &ResultSummary{}, &UsageRecord{}, &CostEstimate{}, &Artifact{}, &Export{}, &ReportSnapshot{},
		&CircuitState{}, &SchedulerLock{},
	}
}
