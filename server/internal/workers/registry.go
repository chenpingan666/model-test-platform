package workers

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	mysqlDriver "github.com/go-sql-driver/mysql"
	"github.com/hibiken/asynq"
	"gorm.io/datatypes"
	"gorm.io/gorm"

	"model-test-platform/server/internal/adapters"
	artifactstore "model-test-platform/server/internal/artifacts"
	assertionengine "model-test-platform/server/internal/assertions"
	"model-test-platform/server/internal/circuit"
	"model-test-platform/server/internal/costs"
	"model-test-platform/server/internal/domain"
	exportservice "model-test-platform/server/internal/domain/exports"
	probeservice "model-test-platform/server/internal/domain/probes"
	templateservice "model-test-platform/server/internal/domain/templates"
	"model-test-platform/server/internal/ratelimit"
	"model-test-platform/server/internal/routing"
	"model-test-platform/server/internal/security"
)

const circuitFailureThreshold = 3

const (
	defaultRetryBaseDelay           = 5 * time.Second
	defaultRetryMaxDelay            = 2 * time.Minute
	defaultDBTransactionRetries     = 4
	defaultDBTransactionRetryDelay  = 25 * time.Millisecond
	defaultPausedRunDelay           = 30 * time.Second
	defaultPollDelay                = 15 * time.Second
	defaultAsyncDeadline            = 30 * time.Minute
	maxCollectedArtifactBytes       = 100 << 20
	defaultArtifactDownloadAttempts = 3
)

type Dependencies struct {
	DB              *gorm.DB
	Adapters        *adapters.Registry
	Logger          *slog.Logger
	ProviderSecrets SecretResolver
	RateLimiter     ratelimit.Limiter
	JobRequeuer     RateLimitRequeuer
	PollRequeuer    PollRequeuer
	ArtifactStore   artifactstore.Store
	CostEstimator   costs.Service
	CircuitRecorder CircuitRecorder
}

type SecretResolver interface {
	ResolveProviderKey(ctx context.Context, providerKeyID uint64) (string, error)
}

type RateLimitRequeuer interface {
	RequeueRunJob(ctx context.Context, runID uint64, jobID uint64, queue string, delay time.Duration) error
}

type PollRequeuer interface {
	RequeuePollAsync(ctx context.Context, payload PollAsyncPayload, delay time.Duration) error
}

type CircuitRecorder interface {
	RecordOutcome(ctx context.Context, scope string, id uint64, errorClass domain.ErrorClass, threshold int) error
}

type HandlerRegistry struct {
	deps Dependencies
}

func NewHandlerRegistry(deps Dependencies) (*HandlerRegistry, error) {
	if deps.Logger == nil {
		deps.Logger = slog.Default()
	}
	if deps.Adapters == nil {
		return nil, errors.New("adapter registry is required")
	}
	if deps.RateLimiter == nil {
		deps.RateLimiter = ratelimit.NoopLimiter{}
	}
	if deps.CostEstimator == (costs.Service{}) {
		deps.CostEstimator = costs.NewService()
	}
	return &HandlerRegistry{deps: deps}, nil
}

func (r *HandlerRegistry) Register(mux *asynq.ServeMux) {
	mux.HandleFunc(TaskKeyCheck, r.HandleKeyCheck)
	mux.HandleFunc(TaskRunJob, r.HandleRunJob)
	mux.HandleFunc(TaskPollAsync, r.HandlePollAsync)
	mux.HandleFunc(TaskExportReport, r.HandleExport)
	mux.HandleFunc(TaskModelProbe, r.HandleModelProbe)
}

func (r *HandlerRegistry) withDBTransaction(ctx context.Context, fn func(tx *gorm.DB) error) error {
	if r.deps.DB == nil {
		return errors.New("database is required")
	}
	var err error
	for attempt := 0; attempt <= defaultDBTransactionRetries; attempt++ {
		err = r.deps.DB.WithContext(ctx).Transaction(fn)
		if err == nil || !isRetryableDBTransactionError(err) || attempt == defaultDBTransactionRetries {
			return err
		}
		delay := defaultDBTransactionRetryDelay * time.Duration(1<<attempt)
		r.deps.Logger.WarnContext(ctx, "retrying database transaction",
			"attempt", attempt+1,
			"delay", delay,
			"error", err,
		)
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return err
}

func isRetryableDBTransactionError(err error) bool {
	if err == nil {
		return false
	}
	var mysqlErr *mysqlDriver.MySQLError
	if errors.As(err, &mysqlErr) {
		switch mysqlErr.Number {
		case 1205, 1213:
			return true
		}
	}
	message := strings.ToLower(err.Error())
	return strings.Contains(message, "deadlock found") ||
		strings.Contains(message, "lock wait timeout") ||
		strings.Contains(message, "database is locked")
}

func QueueForTask(taskType string) string {
	switch taskType {
	case TaskKeyCheck:
		return QueueCritical
	case TaskModelProbe:
		return QueueCritical
	case TaskPollAsync:
		return QueuePoll
	case TaskExportReport:
		return QueueExport
	default:
		return QueueDefault
	}
}

func QueueConfig() map[string]int {
	return map[string]int{
		QueueCritical: 10,
		QueueDefault:  5,
		QueueMedia:    2,
		QueuePoll:     5,
		QueueExport:   2,
	}
}

func (r *HandlerRegistry) HandleKeyCheck(ctx context.Context, task *asynq.Task) error {
	payload, err := DecodePayload[KeyCheckPayload](task)
	if err != nil {
		return err
	}
	r.deps.Logger.InfoContext(ctx, "key check task received",
		"provider_id", payload.ProviderID,
		"provider_key_id", payload.ProviderKeyID,
		"request_id", payload.RequestID,
	)
	return r.runKeyCheck(ctx, payload)
}

func (r *HandlerRegistry) HandleRunJob(ctx context.Context, task *asynq.Task) error {
	payload, err := DecodePayload[RunJobPayload](task)
	if err != nil {
		return err
	}
	r.deps.Logger.InfoContext(ctx, "run job task received",
		"run_id", payload.RunID,
		"job_id", payload.JobID,
		"attempt", payload.Attempt,
		"queue", payload.Queue,
	)
	return r.runJob(ctx, payload)
}

func (r *HandlerRegistry) HandlePollAsync(ctx context.Context, task *asynq.Task) error {
	payload, err := DecodePayload[PollAsyncPayload](task)
	if err != nil {
		return err
	}
	r.deps.Logger.InfoContext(ctx, "async poll task received",
		"run_id", payload.RunID,
		"job_id", payload.JobID,
		"attempt_id", payload.AttemptID,
		"async_task_id", payload.AsyncTaskID,
	)
	return r.pollAsync(ctx, payload)
}

func (r *HandlerRegistry) HandleExport(ctx context.Context, task *asynq.Task) error {
	payload, err := DecodePayload[ExportPayload](task)
	if err != nil {
		return err
	}
	r.deps.Logger.InfoContext(ctx, "export task received",
		"export_id", payload.ExportID,
		"request_id", payload.RequestID,
	)
	_, err = exportservice.NewService(r.deps.DB, r.deps.ArtifactStore).GenerateExport(ctx, payload.ExportID)
	return err
}

func (r *HandlerRegistry) HandleModelProbe(ctx context.Context, task *asynq.Task) error {
	payload, err := DecodePayload[ModelProbePayload](task)
	if err != nil {
		return err
	}
	r.deps.Logger.InfoContext(ctx, "model probe task received",
		"model_id", payload.ModelID,
		"provider_key_id", payload.ProviderKeyID,
		"capability", payload.Capability,
		"request_id", payload.RequestID,
	)
	var providerKeyID *uint64
	if payload.ProviderKeyID != 0 {
		providerKeyID = &payload.ProviderKeyID
	}
	_, err = probeservice.NewService(r.deps.DB, r.deps.Adapters, r.deps.ProviderSecrets).Trigger(ctx, probeservice.TriggerInput{
		ModelID:       payload.ModelID,
		ProviderKeyID: providerKeyID,
		Capability:    domain.Capability(payload.Capability),
		Actor:         "worker",
		Reason:        firstNonEmptyString(payload.RequestID, "queued_probe"),
	})
	return err
}

func (r *HandlerRegistry) runKeyCheck(ctx context.Context, payload KeyCheckPayload) error {
	if r.deps.DB == nil {
		return errors.New("database is required")
	}
	if r.deps.ProviderSecrets == nil {
		return errors.New("provider secret resolver is required")
	}

	var provider domain.Provider
	if err := r.deps.DB.WithContext(ctx).First(&provider, payload.ProviderID).Error; err != nil {
		return err
	}
	var key domain.ProviderKey
	if err := r.deps.DB.WithContext(ctx).First(&key, payload.ProviderKeyID).Error; err != nil {
		return err
	}
	secret, err := r.deps.ProviderSecrets.ResolveProviderKey(ctx, key.ID)
	if err != nil {
		return err
	}

	adapter, err := r.deps.Adapters.Select(provider.Protocol, domain.CapabilityChat, "")
	if err != nil {
		return err
	}

	startedAt := time.Now().UTC()
	check := domain.KeyCheck{
		ProviderID:    provider.ID,
		ProviderKeyID: key.ID,
		AdapterID:     adapter.ID(),
		Status:        "running",
		HealthStatus:  domain.HealthUnknown,
		StartedAt:     startedAt,
	}
	if err := r.deps.DB.WithContext(ctx).Create(&check).Error; err != nil {
		return err
	}

	result, checkErr := adapter.CheckKey(ctx, adapters.KeyCheckRequest{
		Config: adapters.ProviderConfig{
			ProviderID:    provider.ID,
			ProviderKeyID: key.ID,
			BaseURL:       provider.BaseURL,
			APIKey:        secret,
			Timeout:       time.Duration(provider.TimeoutMillis) * time.Millisecond,
			ProxyURL:      stringPtrValue(provider.ProxyURL),
			Metadata:      map[string]any(provider.Metadata),
		},
	})

	finishedAt := time.Now().UTC()
	status := result.Status
	if status == "" {
		status = "passed"
	}
	health := result.Health
	if health == "" {
		health = domain.HealthHealthy
	}
	var errorClass *domain.ErrorClass
	errorMessage := result.Message
	if checkErr != nil {
		status = "failed"
		if result.ErrorClass != "" {
			errorClass = &result.ErrorClass
		} else {
			unknown := domain.ErrorUnknown
			errorClass = &unknown
		}
		if errorMessage == "" {
			errorMessage = checkErr.Error()
		}
		if health == "" || health == domain.HealthHealthy {
			health = domain.HealthUnhealthy
		}
	}

	return r.withDBTransaction(ctx, func(tx *gorm.DB) error {
		updates := map[string]any{
			"status":                status,
			"health_status":         health,
			"error_class":           errorClass,
			"error_message":         errorMessage,
			"balance":               result.Balance,
			"quota":                 datatypes.JSONMap(result.Quota),
			"permission_summary":    datatypes.JSONMap(result.Permissions),
			"available_model_count": len(result.ModelIDs),
			"finished_at":           &finishedAt,
		}
		if err := tx.Model(&domain.KeyCheck{}).Where("id = ?", check.ID).Updates(updates).Error; err != nil {
			return err
		}
		keyUpdates := map[string]any{
			"health_status":     health,
			"last_checked_at":   &finishedAt,
			"last_check_status": status,
			"last_check_error":  errorMessage,
		}
		if status == "passed" {
			keyUpdates["status"] = domain.StatusActive
		}
		if err := tx.Model(&domain.ProviderKey{}).Where("id = ?", key.ID).Updates(keyUpdates).Error; err != nil {
			return err
		}
		providerUpdates := map[string]any{
			"health_status":      health,
			"last_checked_at":    &finishedAt,
			"last_check_message": errorMessage,
		}
		if status == "passed" {
			providerUpdates["status"] = domain.StatusActive
		}
		return tx.Model(&domain.Provider{}).Where("id = ?", provider.ID).Updates(providerUpdates).Error
	})
}

func (r *HandlerRegistry) runJob(ctx context.Context, payload RunJobPayload) error {
	if r.deps.DB == nil {
		return errors.New("database is required")
	}
	if r.deps.ProviderSecrets == nil {
		return errors.New("provider secret resolver is required")
	}

	var job domain.Job
	if err := r.deps.DB.WithContext(ctx).First(&job, payload.JobID).Error; err != nil {
		return err
	}
	if payload.RunID != 0 && payload.RunID != job.RunID {
		return fmt.Errorf("run job payload mismatch: payload run %d does not match job run %d", payload.RunID, job.RunID)
	}
	if isTerminalJob(job.Status) {
		return nil
	}
	if job.Status == domain.JobRetrying && job.QueuedAt != nil && time.Now().UTC().Before(*job.QueuedAt) {
		return r.requeueDelayedRetry(ctx, job, time.Until(*job.QueuedAt))
	}

	var run domain.Run
	if err := r.deps.DB.WithContext(ctx).First(&run, job.RunID).Error; err != nil {
		return err
	}
	if handled, err := r.handleRunControlState(ctx, run, job); handled || err != nil {
		return err
	}
	var provider domain.Provider
	if err := r.deps.DB.WithContext(ctx).First(&provider, job.ProviderID).Error; err != nil {
		return err
	}
	var key domain.ProviderKey
	if err := r.deps.DB.WithContext(ctx).First(&key, job.ProviderKeyID).Error; err != nil {
		return err
	}
	var model domain.Model
	if err := r.deps.DB.WithContext(ctx).First(&model, job.ModelID).Error; err != nil {
		return err
	}
	capability := job.Capability
	if capability == "" {
		capability = domain.CapabilityChat
	}
	profile, err := r.profileForJob(ctx, run, job, provider, model, capability)
	if err != nil {
		return err
	}
	preflight, err := r.preflightJob(ctx, run, job, provider, key, model, capability)
	if err != nil {
		return err
	}
	if !preflight.Allowed {
		finishedAt := time.Now().UTC()
		return r.finalizePolicySkip(ctx, job, capability, preflight.Reason, preflight.ErrorClass, finishedAt)
	}
	rateDecision, err := r.checkRateLimit(ctx, run, job, provider, key, capability)
	if err != nil {
		return err
	}
	if !rateDecision.Allowed {
		return r.requeueRateLimitedJob(ctx, run, job, rateDecision)
	}
	adapter, err := r.adapterForProfile(provider, model, capability, profile)
	if err != nil {
		finishedAt := time.Now().UTC()
		reason := adapterUnsupportedReason(provider, model, capability, err)
		metadata := datatypes.JSONMap{
			"adapter_select_failed": true,
			"adapter_error":         err.Error(),
			"provider_protocol":     provider.Protocol,
			"capability":            capability,
			"model":                 model.ExternalID,
			"adapter_override":      model.AdapterOverride,
			"profile_snapshot":      routing.ToJSONMap(profile),
		}
		return r.finalizePolicySkip(ctx, job, capability, reason, domain.ErrorCapabilityUnsupported, finishedAt, metadata)
	}
	secret, err := r.deps.ProviderSecrets.ResolveProviderKey(ctx, job.ProviderKeyID)
	if err != nil {
		return err
	}
	requestBody, err := requestBodyForJob(ctx, r.deps.DB, job, run, provider, key, model, capability, profile)
	if err != nil {
		if errors.Is(err, templateservice.ErrValidation) {
			finishedAt := time.Now().UTC()
			return r.finalizePreInvokeFailure(ctx, job, capability, domain.ErrorValidation, err.Error(), finishedAt)
		}
		return err
	}
	invokeReq := adapters.InvokeRequest{
		Config: adapters.ProviderConfig{
			ProviderID:    provider.ID,
			ProviderKeyID: job.ProviderKeyID,
			BaseURL:       provider.BaseURL,
			APIKey:        secret,
			Timeout:       time.Duration(provider.TimeoutMillis) * time.Millisecond,
			ProxyURL:      stringPtrValue(provider.ProxyURL),
			Metadata:      configMetadataForProfile(provider, profile),
		},
		Model:       model.ExternalID,
		Capability:  capability,
		RequestBody: requestBody,
		Metadata:    map[string]any(job.ExecutionHints),
		Profile:     routing.ToAdapterProfile(profile),
	}

	if profile.InvocationMode == domain.InvocationModeAsync || isAsyncCapability(provider.Protocol, capability) {
		return r.createAsyncTask(ctx, run, job, provider, key, model, adapter, invokeReq, capability, profile)
	}

	startedAt := time.Now().UTC()
	attemptNo := job.AttemptCount + 1
	attempt := domain.Attempt{
		RunID:           job.RunID,
		JobID:           job.ID,
		AttemptNo:       attemptNo,
		ProviderID:      job.ProviderID,
		ProviderKeyID:   job.ProviderKeyID,
		ModelID:         job.ModelID,
		TestCaseID:      job.TestCaseID,
		Capability:      capability,
		AdapterID:       adapter.ID(),
		Status:          domain.ResultError,
		EndpointFamily:  profile.EndpointFamily,
		InvocationMode:  profile.InvocationMode,
		ProfileSource:   profile.Source,
		ProfileSnapshot: routing.ToJSONMap(profile),
		RequestMetadata: requestMetadataForInvoke(provider, model, capability, requestBody, profile),
		StartedAt:       startedAt,
	}
	if err := r.withDBTransaction(ctx, func(tx *gorm.DB) error {
		if err := closeDanglingAttempts(tx, job.ID, startedAt, domain.ErrorUnknown, "attempt superseded by a new invocation"); err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status":           domain.JobRunning,
			"attempt_count":    attemptNo,
			"started_at":       &startedAt,
			"adapter_id":       adapter.ID(),
			"endpoint_family":  profile.EndpointFamily,
			"invocation_mode":  profile.InvocationMode,
			"profile_source":   profile.Source,
			"profile_snapshot": routing.ToJSONMap(profile),
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Run{}).Where("id = ?", job.RunID).Updates(map[string]any{
			"status":     domain.RunRunning,
			"started_at": &startedAt,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&attempt).Error; err != nil {
			return err
		}
		return recomputeRunCounts(tx, job.RunID, startedAt)
	}); err != nil {
		return err
	}

	invokeResult, invokeErr := invokeAdapter(ctx, adapter, capability, profile, invokeReq)
	finishedAt := time.Now().UTC()
	artifactRows, collectedRefs, collectErr := r.collectInvokeArtifacts(ctx, job, attempt.ID, invokeResult.Artifacts)
	if collectErr != nil && invokeErr == nil {
		invokeErr = collectErr
		invokeResult.ErrorClass = domain.ErrorArtifactDownloadFailed
		invokeResult.ErrorMessage = collectErr.Error()
	}
	if len(collectedRefs) > 0 {
		invokeResult.Artifacts = collectedRefs
	}
	status, jobStatus := resultStatusFromInvoke(invokeErr, invokeResult)
	assertionSummary := datatypes.JSONMap{"status": "not_evaluated"}
	assertionsEvaluated := false
	assertionsPassed := false
	assertions, err := loadAssertions(ctx, r.deps.DB, job)
	if err != nil {
		return err
	}
	errorAssertionsAllowed := allowsErrorAssertions(assertions)
	if len(assertions) > 0 {
		assertionResult := assertionengine.Evaluate(assertions, assertionEvidence(invokeResult))
		assertionSummary = assertionResult.Summary()
		assertionsEvaluated = true
		assertionsPassed = assertionResult.Passed
		if assertionResult.Passed && (invokeErr == nil || errorAssertionsAllowed) {
			status = domain.ResultPassed
			jobStatus = domain.JobPassed
		} else if assertionResult.Passed && invokeErr != nil {
			assertionSummary["status"] = "failed"
			assertionSummary["invoke_error_unexpected"] = true
			assertionsPassed = false
			status = domain.ResultFailed
			jobStatus = domain.JobFailed
		} else if invokeErr != nil {
			assertionSummary["invoke_error_unexpected"] = true
		} else {
			status = domain.ResultFailed
			jobStatus = domain.JobFailed
		}
	} else if invokeErr == nil {
		assertionSummary = assertionengine.Evaluate(nil, assertionEvidence(invokeResult)).Summary()
	}
	var errorClass *domain.ErrorClass
	errorMessage := invokeResult.ErrorMessage
	if invokeErr != nil {
		if invokeResult.ErrorClass != "" {
			errorClass = &invokeResult.ErrorClass
		} else {
			unknown := domain.ErrorUnknown
			errorClass = &unknown
		}
		if assertionsEvaluated && !assertionsPassed {
			assertionSummary["invoke_error_unexpected"] = true
		}
		if errorMessage == "" {
			errorMessage = invokeErr.Error()
		}
	} else if assertionsEvaluated && !assertionsPassed {
		assertionFailed := domain.ErrorAssertionFailed
		errorClass = &assertionFailed
		errorMessage = "one or more assertions failed"
	} else if status == domain.ResultFailed {
		assertionFailed := domain.ErrorAssertionFailed
		errorClass = &assertionFailed
		errorMessage = "one or more assertions failed"
	}
	latencyMillis := durationMillisPtr(invokeResult.Latency)
	ttfbMillis := durationMillisPtr(invokeResult.TimeToFirstByte)
	statusCode := statusCodePtr(invokeResult.StatusCode)
	if decision := retryDecisionFor(job, attemptNo, errorClass, invokeErr, invokeResult, assertionsEvaluated, assertionsPassed, status); decision.ShouldRetry && r.deps.JobRequeuer != nil {
		return r.retryJobAfterAttempt(ctx, run.ID, job, attempt.ID, status, errorClass, errorMessage, invokeResult, latencyMillis, ttfbMillis, decision, finishedAt)
	}

	return r.withDBTransaction(ctx, func(tx *gorm.DB) error {
		if err := tx.Model(&domain.Attempt{}).Where("id = ?", attempt.ID).Updates(map[string]any{
			"status":             status,
			"error_class":        errorClass,
			"error_message":      errorMessage,
			"request_metadata":   mergeRequestMetadata(attempt.RequestMetadata, datatypes.JSONMap(invokeResult.RawRequest)),
			"response_metadata":  datatypes.JSONMap(invokeResult.RawResponse),
			"latency_millis":     latencyMillis,
			"ttfb_millis":        ttfbMillis,
			"stream_event_count": invokeResult.StreamMetrics.EventCount,
			"finished_at":        &finishedAt,
		}).Error; err != nil {
			return err
		}
		result := domain.Result{
			RunID:              job.RunID,
			JobID:              job.ID,
			AttemptID:          attempt.ID,
			ProviderID:         job.ProviderID,
			ProviderKeyID:      job.ProviderKeyID,
			ModelID:            job.ModelID,
			TestCaseID:         job.TestCaseID,
			Capability:         capability,
			Status:             status,
			ErrorClass:         errorClass,
			ErrorMessage:       errorMessage,
			TargetCandidateID:  job.TargetCandidateID,
			AdapterID:          adapter.ID(),
			EndpointFamily:     profile.EndpointFamily,
			InvocationMode:     profile.InvocationMode,
			ProfileSource:      profile.Source,
			ProfileSnapshot:    routing.ToJSONMap(profile),
			ProviderStatusCode: statusCode,
			OutputSummary:      outputSummary(invokeResult),
			AssertionSummary:   assertionSummary,
			LatencyMillis:      latencyMillis,
			TTFBMillis:         ttfbMillis,
			StreamMetrics:      streamMetricsMap(invokeResult.StreamMetrics),
			ArtifactRefs:       artifactRefsMap(invokeResult.Artifacts),
			FinishedAt:         &finishedAt,
		}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		if len(artifactRows) > 0 {
			for idx := range artifactRows {
				artifactRows[idx].ResultID = &result.ID
			}
			if err := tx.Create(&artifactRows).Error; err != nil {
				return err
			}
			if err := tx.Model(&domain.Result{}).Where("id = ?", result.ID).Update("artifact_refs", artifactRefsMapFromArtifacts(artifactRows)).Error; err != nil {
				return err
			}
			result.ArtifactRefs = artifactRefsMapFromArtifacts(artifactRows)
		}
		if err := r.recordCostEstimate(tx, job, model, result, invokeResult); err != nil {
			return err
		}
		if hasUsage(invokeResult.Usage) {
			usage := domain.UsageRecord{
				RunID:            job.RunID,
				JobID:            job.ID,
				AttemptID:        attempt.ID,
				ResultID:         &result.ID,
				ProviderID:       job.ProviderID,
				ModelID:          job.ModelID,
				PromptTokens:     invokeResult.Usage.PromptTokens,
				CompletionTokens: invokeResult.Usage.CompletionTokens,
				TotalTokens:      invokeResult.Usage.TotalTokens,
				ProviderDetails:  datatypes.JSONMap(invokeResult.Usage.Details),
			}
			if err := tx.Create(&usage).Error; err != nil {
				return err
			}
			if err := tx.Model(&domain.Result{}).Where("id = ?", result.ID).Update("usage_record_id", usage.ID).Error; err != nil {
				return err
			}
		} else {
			usage := domain.UsageRecord{
				RunID:           job.RunID,
				JobID:           job.ID,
				AttemptID:       attempt.ID,
				ResultID:        &result.ID,
				ProviderID:      job.ProviderID,
				ModelID:         job.ModelID,
				Unavailable:     true,
				ProviderDetails: datatypes.JSONMap{"reason": "provider_usage_unavailable"},
			}
			if err := tx.Create(&usage).Error; err != nil {
				return err
			}
			if err := tx.Model(&domain.Result{}).Where("id = ?", result.ID).Update("usage_record_id", usage.ID).Error; err != nil {
				return err
			}
		}
		summary := domain.ResultSummary{
			RunID:         job.RunID,
			JobID:         job.ID,
			ResultID:      &result.ID,
			Status:        status,
			ErrorClass:    errorClass,
			LatencyMillis: latencyMillis,
			Summary:       resultSummaryMap(invokeResult, assertionSummary),
		}
		if err := tx.Create(&summary).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status":        jobStatus,
			"policy_reason": errorMessage,
			"finished_at":   &finishedAt,
		}).Error; err != nil {
			return err
		}
		if err := recordRuntimeCapabilityEvidence(tx, job, capability, errorClass, errorMessage, finishedAt); err != nil {
			return err
		}
		if err := r.recordCircuitOutcome(ctx, provider.ID, key.ID, model.ID, errorClass); err != nil {
			return err
		}
		return recomputeRunCounts(tx, job.RunID, finishedAt)
	})
}

func (r *HandlerRegistry) collectInvokeArtifacts(ctx context.Context, job domain.Job, attemptID uint64, refs []adapters.ArtifactRef) ([]domain.Artifact, []adapters.ArtifactRef, error) {
	if len(refs) == 0 {
		return nil, nil, nil
	}
	artifacts := make([]domain.Artifact, 0, len(refs))
	collected := make([]adapters.ArtifactRef, 0, len(refs))
	for idx, ref := range refs {
		artifact, collectedRef, err := r.collectArtifactRef(ctx, job.RunID, job.ID, attemptID, 0, idx+1, ref)
		if err != nil {
			return artifacts, collected, err
		}
		artifacts = append(artifacts, artifact)
		collected = append(collected, collectedRef)
	}
	return artifacts, collected, nil
}

func recomputeRunCounts(tx *gorm.DB, runID uint64, now time.Time) error {
	counts := map[domain.JobStatus]*int64{
		domain.JobPending:  new(int64),
		domain.JobQueued:   new(int64),
		domain.JobRetrying: new(int64),
		domain.JobRunning:  new(int64),
		domain.JobPolling:  new(int64),
		domain.JobPassed:   new(int64),
		domain.JobFailed:   new(int64),
		domain.JobSkipped:  new(int64),
		domain.JobCanceled: new(int64),
		domain.JobTimedOut: new(int64),
	}
	for status, count := range counts {
		if err := tx.Model(&domain.Job{}).Where("run_id = ? AND status = ?", runID, status).Count(count).Error; err != nil {
			return err
		}
	}
	var total int64
	if err := tx.Model(&domain.Job{}).Where("run_id = ?", runID).Count(&total).Error; err != nil {
		return err
	}
	var run domain.Run
	if err := tx.First(&run, runID).Error; err != nil {
		return err
	}
	status := domain.RunRunning
	finishedAt := run.FinishedAt
	terminal := *counts[domain.JobPassed] + *counts[domain.JobFailed] + *counts[domain.JobSkipped] + *counts[domain.JobCanceled] + *counts[domain.JobTimedOut]
	if total > 0 && terminal == total {
		if run.Status == domain.RunCanceled {
			status = domain.RunCanceled
		} else {
			status = domain.RunFinished
		}
		finishedAt = &now
	} else {
		switch run.Status {
		case domain.RunCanceled:
			status = domain.RunCanceled
		case domain.RunPaused:
			status = domain.RunPaused
		case domain.RunPending:
			status = domain.RunPending
		default:
			status = domain.RunRunning
		}
	}
	queuedJobs := *counts[domain.JobPending] + *counts[domain.JobQueued] + *counts[domain.JobRetrying]
	return tx.Model(&domain.Run{}).Where("id = ?", runID).Updates(map[string]any{
		"status":         status,
		"total_jobs":     int(total),
		"queued_jobs":    int(queuedJobs),
		"running_jobs":   int(*counts[domain.JobRunning]),
		"polling_jobs":   int(*counts[domain.JobPolling]),
		"passed_jobs":    int(*counts[domain.JobPassed]),
		"failed_jobs":    int(*counts[domain.JobFailed]),
		"skipped_jobs":   int(*counts[domain.JobSkipped]),
		"canceled_jobs":  int(*counts[domain.JobCanceled]),
		"timed_out_jobs": int(*counts[domain.JobTimedOut]),
		"finished_at":    finishedAt,
	}).Error
}

func (r *HandlerRegistry) handleRunControlState(ctx context.Context, run domain.Run, job domain.Job) (bool, error) {
	switch run.Status {
	case domain.RunCanceled:
		if isTerminalJob(job.Status) {
			return true, nil
		}
		if job.Status == domain.JobRunning {
			return true, nil
		}
		finishedAt := time.Now().UTC()
		err := r.withDBTransaction(ctx, func(tx *gorm.DB) error {
			if err := tx.Model(&domain.Job{}).Where("id = ? AND status IN ?", job.ID, cancelableJobStatuses()).Updates(map[string]any{
				"status":        domain.JobCanceled,
				"policy_reason": "run canceled",
				"finished_at":   &finishedAt,
			}).Error; err != nil {
				return err
			}
			return recomputeRunCounts(tx, run.ID, finishedAt)
		})
		return true, err
	case domain.RunPaused:
		if job.Status == domain.JobRunning {
			return true, nil
		}
		delay := defaultPausedRunDelay
		if err := r.requeuePausedRunJob(ctx, job, delay); err != nil {
			return true, err
		}
		nextAttemptAt := time.Now().UTC().Add(delay)
		err := r.withDBTransaction(ctx, func(tx *gorm.DB) error {
			if err := tx.Model(&domain.Job{}).Where("id = ? AND status NOT IN ?", job.ID, terminalJobStatuses()).Updates(map[string]any{
				"queued_at":     &nextAttemptAt,
				"policy_reason": "run paused",
			}).Error; err != nil {
				return err
			}
			return recomputeRunCounts(tx, run.ID, nextAttemptAt)
		})
		return true, err
	default:
		return false, nil
	}
}

func (r *HandlerRegistry) requeuePausedRunJob(ctx context.Context, job domain.Job, delay time.Duration) error {
	if r.deps.JobRequeuer == nil {
		r.deps.Logger.WarnContext(ctx, "paused run job has no requeuer",
			"run_id", job.RunID,
			"job_id", job.ID,
			"delay", delay,
		)
		return nil
	}
	return r.deps.JobRequeuer.RequeueRunJob(ctx, job.RunID, job.ID, job.Queue, delay)
}

type preflightDecision struct {
	Allowed    bool
	Reason     string
	ErrorClass domain.ErrorClass
}

func (r *HandlerRegistry) preflightJob(ctx context.Context, run domain.Run, job domain.Job, provider domain.Provider, key domain.ProviderKey, model domain.Model, capability domain.Capability) (preflightDecision, error) {
	if provider.Status != domain.StatusActive {
		return policySkip(fmt.Sprintf("provider status is %s", provider.Status), domain.ErrorPolicySkipped), nil
	}
	if provider.HealthStatus == domain.HealthUnhealthy {
		return policySkip("provider health is unhealthy", domain.ErrorPolicySkipped), nil
	}
	if key.Status != domain.StatusActive {
		return policySkip(fmt.Sprintf("provider key status is %s", key.Status), domain.ErrorPolicySkipped), nil
	}
	if key.HealthStatus == domain.HealthUnhealthy {
		return policySkip("provider key health is unhealthy", domain.ErrorPolicySkipped), nil
	}
	if key.ProviderID != provider.ID {
		return policySkip("provider key does not belong to provider", domain.ErrorValidation), nil
	}
	if model.Status != domain.StatusActive {
		return policySkip(fmt.Sprintf("model status is %s", model.Status), domain.ErrorModelUnavailable), nil
	}
	if model.ProviderID != provider.ID {
		return policySkip("model does not belong to provider", domain.ErrorValidation), nil
	}
	if decision, err := r.checkModelCapability(ctx, job, capability); err != nil || !decision.Allowed {
		return decision, err
	}
	if decision, err := r.checkKeyModelAvailability(ctx, job, model); err != nil || !decision.Allowed {
		return decision, err
	}
	if decision, err := r.checkCircuitState(ctx, circuit.ScopeKey, key.ID); err != nil || !decision.Allowed {
		return decision, err
	}
	if decision, err := r.checkCircuitState(ctx, circuit.ScopeProviderModel, modelCircuitScopeID(provider.ID, model.ID)); err != nil || !decision.Allowed {
		return decision, err
	}
	if decision, err := r.checkCircuitState(ctx, circuit.ScopeKeyModel, modelCircuitScopeID(key.ID, model.ID)); err != nil || !decision.Allowed {
		return decision, err
	}
	if decision := checkRunBudget(run); !decision.Allowed {
		return decision, nil
	}
	return preflightDecision{Allowed: true}, nil
}

func (r *HandlerRegistry) checkRateLimit(ctx context.Context, run domain.Run, job domain.Job, provider domain.Provider, key domain.ProviderKey, capability domain.Capability) (ratelimit.Decision, error) {
	decision, err := r.deps.RateLimiter.Allow(ctx, "provider", provider.ID, provider.RatePolicy)
	if err != nil || !decision.Allowed {
		return decision, err
	}
	decision, err = r.deps.RateLimiter.Allow(ctx, "provider_key", key.ID, key.RatePolicy)
	if err != nil || !decision.Allowed {
		return decision, err
	}
	decision, err = r.deps.RateLimiter.Allow(ctx, "capability", capabilityScopeID(capability), job.ExecutionHints)
	if err != nil || !decision.Allowed {
		return decision, err
	}
	decision, err = r.deps.RateLimiter.Allow(ctx, "run", run.ID, run.BudgetPolicy)
	if err != nil || !decision.Allowed {
		return decision, err
	}
	decision, err = r.deps.RateLimiter.Allow(ctx, "job", job.ID, job.ExecutionHints)
	if err != nil || !decision.Allowed {
		return decision, err
	}
	return ratelimit.Decision{Allowed: true}, nil
}

func capabilityScopeID(capability domain.Capability) uint64 {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(capability))
	return hash.Sum64()
}

func modelCircuitScopeID(ownerID uint64, modelID uint64) uint64 {
	hash := fnv.New64a()
	_, _ = hash.Write([]byte(strconv.FormatUint(ownerID, 10)))
	_, _ = hash.Write([]byte(":"))
	_, _ = hash.Write([]byte(strconv.FormatUint(modelID, 10)))
	return hash.Sum64() & uint64(1<<63-1)
}

func (r *HandlerRegistry) requeueRateLimitedJob(ctx context.Context, run domain.Run, job domain.Job, decision ratelimit.Decision) error {
	retryAfter := decision.RetryAfter
	if retryAfter <= 0 {
		retryAfter = time.Minute
	}
	reason := decision.Reason
	if reason == "" {
		reason = "rate limit reached"
	}
	if r.deps.JobRequeuer != nil {
		if err := r.deps.JobRequeuer.RequeueRunJob(ctx, run.ID, job.ID, job.Queue, retryAfter); err != nil {
			return err
		}
		if r.deps.DB == nil {
			return nil
		}
		nextAttemptAt := time.Now().UTC().Add(retryAfter)
		return r.withDBTransaction(ctx, func(tx *gorm.DB) error {
			if err := tx.Model(&domain.Job{}).Where("id = ?", job.ID).Updates(map[string]any{
				"status":        domain.JobRetrying,
				"policy_reason": reason,
				"queued_at":     &nextAttemptAt,
				"finished_at":   nil,
			}).Error; err != nil {
				return err
			}
			return recomputeRunCounts(tx, run.ID, nextAttemptAt)
		})
	}
	return fmt.Errorf("%s; retry after %s", reason, retryAfter)
}

func (r *HandlerRegistry) requeueDelayedRetry(ctx context.Context, job domain.Job, delay time.Duration) error {
	if delay <= 0 {
		return nil
	}
	if r.deps.JobRequeuer == nil {
		r.deps.Logger.WarnContext(ctx, "retrying job has no requeuer",
			"run_id", job.RunID,
			"job_id", job.ID,
			"delay", delay,
		)
		return nil
	}
	return r.deps.JobRequeuer.RequeueRunJob(ctx, job.RunID, job.ID, job.Queue, delay)
}

type retryDecision struct {
	ShouldRetry bool
	Delay       time.Duration
	Reason      string
}

func retryDecisionFor(job domain.Job, attemptNo int, errorClass *domain.ErrorClass, invokeErr error, result adapters.InvokeResult, assertionsEvaluated bool, assertionsPassed bool, status domain.ResultStatus) retryDecision {
	if invokeErr == nil || status == domain.ResultPassed {
		return retryDecision{}
	}
	if assertionsEvaluated && !assertionsPassed && status == domain.ResultFailed {
		return retryDecision{}
	}
	if errorClass == nil || !isRetryableErrorClass(*errorClass) {
		return retryDecision{}
	}
	if result.StreamMetrics.Interrupted && result.StreamMetrics.PartialContent != "" {
		return retryDecision{}
	}
	maxAttempts := job.MaxAttempts
	if maxAttempts <= 0 {
		maxAttempts = 1
	}
	if attemptNo >= maxAttempts {
		return retryDecision{}
	}
	delay := retryDelayFor(job, attemptNo, *errorClass, result)
	reason := fmt.Sprintf("retryable %s; attempt %d/%d; next attempt in %s", *errorClass, attemptNo, maxAttempts, delay)
	return retryDecision{ShouldRetry: true, Delay: delay, Reason: reason}
}

func isRetryableErrorClass(errorClass domain.ErrorClass) bool {
	switch errorClass {
	case domain.ErrorRateLimit, domain.ErrorTransientNetwork, domain.ErrorUpstream5xx:
		return true
	default:
		return false
	}
}

func retryDelayFor(job domain.Job, attemptNo int, errorClass domain.ErrorClass, result adapters.InvokeResult) time.Duration {
	minDelay := retryDurationFromPolicy(job.ExecutionHints, defaultRetryBaseDelay, "retry_min_delay_seconds", "retryMinDelaySeconds")
	maxDelay := retryDurationFromPolicy(job.ExecutionHints, defaultRetryMaxDelay, "retry_max_delay_seconds", "retryMaxDelaySeconds")
	if maxDelay < minDelay {
		maxDelay = minDelay
	}
	if errorClass == domain.ErrorRateLimit {
		if hinted := retryAfterFromHeaders(result.Headers); hinted > 0 {
			return clampDuration(hinted, minDelay, maxDelay)
		}
	}
	delay := minDelay
	for i := 1; i < attemptNo; i++ {
		delay *= 3
		if delay >= maxDelay {
			return maxDelay
		}
	}
	return clampDuration(applyRetryJitter(delay, job.ID, attemptNo), minDelay, maxDelay)
}

func retryDurationFromPolicy(policy datatypes.JSONMap, fallback time.Duration, keys ...string) time.Duration {
	value, ok := intPolicyValue(policy, keys...)
	if !ok || value <= 0 {
		return fallback
	}
	return time.Duration(value) * time.Second
}

func retryAfterFromHeaders(headers map[string]string) time.Duration {
	if len(headers) == 0 {
		return 0
	}
	for key, value := range headers {
		switch strings.ToLower(key) {
		case "retry-after":
			if seconds, err := strconv.Atoi(strings.TrimSpace(value)); err == nil && seconds > 0 {
				return time.Duration(seconds) * time.Second
			}
			if at, err := http.ParseTime(strings.TrimSpace(value)); err == nil {
				return time.Until(at)
			}
		case "x-ratelimit-reset", "x-rate-limit-reset":
			if unixSeconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 64); err == nil && unixSeconds > 0 {
				return time.Until(time.Unix(unixSeconds, 0))
			}
		}
	}
	return 0
}

func clampDuration(value time.Duration, minDelay time.Duration, maxDelay time.Duration) time.Duration {
	if value < minDelay {
		return minDelay
	}
	if value > maxDelay {
		return maxDelay
	}
	return value
}

func applyRetryJitter(delay time.Duration, jobID uint64, attemptNo int) time.Duration {
	if delay <= time.Second {
		return delay
	}
	buckets := int64(9)
	offsetBucket := int64((jobID + uint64(attemptNo*31)) % uint64(buckets))
	offset := time.Duration(offsetBucket-buckets/2) * delay / 20
	return delay + offset
}

func (r *HandlerRegistry) retryJobAfterAttempt(ctx context.Context, runID uint64, job domain.Job, attemptID uint64, status domain.ResultStatus, errorClass *domain.ErrorClass, errorMessage string, invokeResult adapters.InvokeResult, latencyMillis *int64, ttfbMillis *int64, decision retryDecision, finishedAt time.Time) error {
	nextAttemptAt := finishedAt.Add(decision.Delay)
	if err := r.withDBTransaction(ctx, func(tx *gorm.DB) error {
		var attempt domain.Attempt
		_ = tx.Select("request_metadata").Where("id = ?", attemptID).First(&attempt).Error
		if err := tx.Model(&domain.Attempt{}).Where("id = ?", attemptID).Updates(map[string]any{
			"status":             status,
			"error_class":        errorClass,
			"error_message":      errorMessage,
			"request_metadata":   mergeRequestMetadata(attempt.RequestMetadata, datatypes.JSONMap(invokeResult.RawRequest)),
			"response_metadata":  datatypes.JSONMap(invokeResult.RawResponse),
			"latency_millis":     latencyMillis,
			"ttfb_millis":        ttfbMillis,
			"stream_event_count": invokeResult.StreamMetrics.EventCount,
			"retry_reason":       decision.Reason,
			"finished_at":        &finishedAt,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status":        domain.JobRetrying,
			"policy_reason": decision.Reason,
			"queued_at":     &nextAttemptAt,
			"finished_at":   nil,
		}).Error; err != nil {
			return err
		}
		if err := r.recordCircuitOutcome(ctx, job.ProviderID, job.ProviderKeyID, job.ModelID, errorClass); err != nil {
			return err
		}
		return recomputeRunCounts(tx, runID, finishedAt)
	}); err != nil {
		return err
	}
	return r.deps.JobRequeuer.RequeueRunJob(ctx, runID, job.ID, job.Queue, decision.Delay)
}

func (r *HandlerRegistry) createAsyncTask(ctx context.Context, run domain.Run, job domain.Job, provider domain.Provider, key domain.ProviderKey, model domain.Model, adapter adapters.ProviderAdapter, invokeReq adapters.InvokeRequest, capability domain.Capability, profile routing.Snapshot) error {
	invoker, ok := adapter.(adapters.AsyncTaskInvoker)
	if !ok {
		finishedAt := time.Now().UTC()
		return r.finalizePolicySkip(ctx, job, capability, "capability is not supported by async adapter", domain.ErrorCapabilityUnsupported, finishedAt, datatypes.JSONMap{
			"adapter_select_failed": false,
			"adapter_error":         fmt.Sprintf("adapter %s does not implement async task invocation", adapter.ID()),
			"provider_protocol":     provider.Protocol,
			"capability":            capability,
			"model":                 model.ExternalID,
			"adapter_id":            adapter.ID(),
			"profile_snapshot":      routing.ToJSONMap(profile),
		})
	}
	startedAt := time.Now().UTC()
	attemptNo := job.AttemptCount + 1
	attempt := domain.Attempt{
		RunID:           job.RunID,
		JobID:           job.ID,
		AttemptNo:       attemptNo,
		ProviderID:      job.ProviderID,
		ProviderKeyID:   job.ProviderKeyID,
		ModelID:         job.ModelID,
		TestCaseID:      job.TestCaseID,
		Capability:      capability,
		AdapterID:       adapter.ID(),
		Status:          domain.ResultError,
		EndpointFamily:  profile.EndpointFamily,
		InvocationMode:  profile.InvocationMode,
		ProfileSource:   profile.Source,
		ProfileSnapshot: routing.ToJSONMap(profile),
		RequestMetadata: requestMetadataForInvoke(provider, model, capability, invokeReq.RequestBody, profile),
		StartedAt:       startedAt,
	}
	if err := r.withDBTransaction(ctx, func(tx *gorm.DB) error {
		if err := closeDanglingAttempts(tx, job.ID, startedAt, domain.ErrorUnknown, "attempt superseded by a new async invocation"); err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status":           domain.JobRunning,
			"attempt_count":    attemptNo,
			"started_at":       &startedAt,
			"adapter_id":       adapter.ID(),
			"endpoint_family":  profile.EndpointFamily,
			"invocation_mode":  profile.InvocationMode,
			"profile_source":   profile.Source,
			"profile_snapshot": routing.ToJSONMap(profile),
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Run{}).Where("id = ?", job.RunID).Updates(map[string]any{
			"status":     domain.RunRunning,
			"started_at": &startedAt,
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&attempt).Error; err != nil {
			return err
		}
		return recomputeRunCounts(tx, job.RunID, startedAt)
	}); err != nil {
		return err
	}

	createResult, createErr := invoker.CreateTask(ctx, invokeReq)
	finishedAt := time.Now().UTC()
	if createErr != nil {
		errorClass := createResult.ErrorClass
		if errorClass == "" {
			errorClass = domain.ErrorUnknown
		}
		errorMessage := createResult.Message
		if errorMessage == "" {
			errorMessage = createErr.Error()
		}
		if decision := retryDecisionFor(job, attemptNo, &errorClass, createErr, adapters.InvokeResult{ErrorClass: errorClass, ErrorMessage: errorMessage}, false, false, domain.ResultError); decision.ShouldRetry && r.deps.JobRequeuer != nil {
			return r.retryJobAfterAttempt(ctx, run.ID, job, attempt.ID, domain.ResultError, &errorClass, errorMessage, adapters.InvokeResult{ErrorClass: errorClass, ErrorMessage: errorMessage}, nil, nil, decision, finishedAt)
		}
		return r.finalizeAsyncCreateFailure(ctx, job, attempt.ID, capability, errorClass, errorMessage, finishedAt)
	}
	if createResult.UpstreamTaskID == "" {
		return r.finalizeAsyncCreateFailure(ctx, job, attempt.ID, capability, domain.ErrorValidation, "async adapter returned empty upstream task id", finishedAt)
	}
	nextPollAt := createResult.NextPollAt
	if nextPollAt.IsZero() {
		nextPollAt = finishedAt.Add(defaultPollDelay)
	}
	deadlineAt := createResult.DeadlineAt
	if deadlineAt.IsZero() {
		deadlineAt = finishedAt.Add(defaultAsyncDeadline)
	}
	status := normalizeAsyncStatus(createResult.Status)
	asyncTask := domain.AsyncTask{
		RunID:            job.RunID,
		JobID:            job.ID,
		AttemptID:        attempt.ID,
		ProviderID:       job.ProviderID,
		ProviderKeyID:    job.ProviderKeyID,
		ModelID:          job.ModelID,
		AdapterID:        adapter.ID(),
		EndpointFamily:   profile.EndpointFamily,
		InvocationMode:   profile.InvocationMode,
		ProfileSource:    profile.Source,
		ProfileSnapshot:  routing.ToJSONMap(profile),
		UpstreamTaskID:   createResult.UpstreamTaskID,
		Status:           status,
		NextPollAt:       &nextPollAt,
		DeadlineAt:       &deadlineAt,
		ProviderMetadata: datatypes.JSONMap(createResult.Metadata),
	}
	if err := r.withDBTransaction(ctx, func(tx *gorm.DB) error {
		if err := tx.Model(&domain.Attempt{}).Where("id = ?", attempt.ID).Updates(map[string]any{
			"status":            domain.ResultError,
			"response_metadata": datatypes.JSONMap{"upstream_task_id": createResult.UpstreamTaskID, "status": string(status), "metadata": createResult.Metadata},
		}).Error; err != nil {
			return err
		}
		if err := tx.Create(&asyncTask).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status":      domain.JobPolling,
			"queued_at":   &nextPollAt,
			"finished_at": nil,
		}).Error; err != nil {
			return err
		}
		return recomputeRunCounts(tx, job.RunID, finishedAt)
	}); err != nil {
		return err
	}
	if r.deps.PollRequeuer != nil {
		delay := time.Until(nextPollAt)
		if delay < 0 {
			delay = 0
		}
		return r.deps.PollRequeuer.RequeuePollAsync(ctx, PollAsyncPayload{
			RunID:       job.RunID,
			JobID:       job.ID,
			AttemptID:   attempt.ID,
			AsyncTaskID: asyncTask.ID,
		}, delay)
	}
	return nil
}

func (r *HandlerRegistry) pollAsync(ctx context.Context, payload PollAsyncPayload) error {
	if r.deps.DB == nil {
		return errors.New("database is required")
	}
	if r.deps.ProviderSecrets == nil {
		return errors.New("provider secret resolver is required")
	}

	var asyncTask domain.AsyncTask
	query := r.deps.DB.WithContext(ctx)
	if payload.AsyncTaskID != 0 {
		query = query.Where("id = ?", payload.AsyncTaskID)
	} else {
		query = query.Where("attempt_id = ?", payload.AttemptID)
	}
	if err := query.First(&asyncTask).Error; err != nil {
		return err
	}
	var job domain.Job
	if err := r.deps.DB.WithContext(ctx).First(&job, asyncTask.JobID).Error; err != nil {
		return err
	}
	if isTerminalJob(job.Status) {
		return nil
	}
	var run domain.Run
	if err := r.deps.DB.WithContext(ctx).First(&run, asyncTask.RunID).Error; err != nil {
		return err
	}
	if run.Status == domain.RunPaused {
		return r.requeuePoll(ctx, asyncTask, defaultPausedRunDelay)
	}
	if run.Status == domain.RunCanceled || job.Status == domain.JobCanceled {
		return r.markAsyncCanceled(ctx, asyncTask, job, "run or job canceled")
	}
	now := time.Now().UTC()
	if asyncTask.DeadlineAt != nil && !now.Before(*asyncTask.DeadlineAt) {
		return r.finalizeAsyncTerminal(ctx, asyncTask, job, domain.ResultTimedOut, domain.JobTimedOut, domain.ErrorAsyncTimeout, "async task deadline exceeded", nil, datatypes.JSONMap{"timed_out": true}, now)
	}

	var provider domain.Provider
	if err := r.deps.DB.WithContext(ctx).First(&provider, asyncTask.ProviderID).Error; err != nil {
		return err
	}
	var key domain.ProviderKey
	if err := r.deps.DB.WithContext(ctx).First(&key, asyncTask.ProviderKeyID).Error; err != nil {
		return err
	}
	var model domain.Model
	if err := r.deps.DB.WithContext(ctx).First(&model, asyncTask.ModelID).Error; err != nil {
		return err
	}
	profile := profileFromAsyncTask(asyncTask, provider, model, job.Capability)
	adapter, err := r.adapterForProfile(provider, model, job.Capability, profile)
	if err != nil {
		return r.finalizeAsyncTerminal(ctx, asyncTask, job, domain.ResultSkipped, domain.JobSkipped, domain.ErrorCapabilityUnsupported, "capability is not supported by adapter", nil, datatypes.JSONMap{"adapter_unsupported": true}, now)
	}
	invoker, ok := adapter.(adapters.AsyncTaskInvoker)
	if !ok {
		return r.finalizeAsyncTerminal(ctx, asyncTask, job, domain.ResultSkipped, domain.JobSkipped, domain.ErrorCapabilityUnsupported, "adapter does not implement async polling", nil, datatypes.JSONMap{"adapter_unsupported": true}, now)
	}
	secret, err := r.deps.ProviderSecrets.ResolveProviderKey(ctx, asyncTask.ProviderKeyID)
	if err != nil {
		return err
	}
	pollResult, pollErr := invoker.PollTask(ctx, adapters.TaskPollRequest{
		Config: adapters.ProviderConfig{
			ProviderID:    provider.ID,
			ProviderKeyID: key.ID,
			BaseURL:       provider.BaseURL,
			APIKey:        secret,
			Timeout:       time.Duration(provider.TimeoutMillis) * time.Millisecond,
			ProxyURL:      stringPtrValue(provider.ProxyURL),
			Metadata:      configMetadataForProfile(provider, profile),
		},
		UpstreamTaskID: asyncTask.UpstreamTaskID,
		Metadata:       map[string]any(asyncTask.ProviderMetadata),
		Profile:        routing.ToAdapterProfile(profile),
	})
	polledAt := time.Now().UTC()
	if pollErr != nil {
		errorClass := pollResult.ErrorClass
		if errorClass == "" {
			errorClass = domain.ErrorTransientNetwork
		}
		message := pollResult.Message
		if message == "" {
			message = pollErr.Error()
		}
		delay := nextAsyncPollDelay(asyncTask.PollCount + 1)
		if pollResult.NextPollAt != nil {
			delay = time.Until(*pollResult.NextPollAt)
		}
		return r.updateAsyncProcessingAndRequeue(ctx, asyncTask, errorClass, message, datatypes.JSONMap(pollResult.Metadata), polledAt, delay)
	}

	status := normalizeAsyncStatus(pollResult.Status)
	switch status {
	case domain.AsyncTaskCreated, domain.AsyncTaskProcessing:
		delay := nextAsyncPollDelay(asyncTask.PollCount + 1)
		if pollResult.NextPollAt != nil {
			delay = time.Until(*pollResult.NextPollAt)
		}
		return r.updateAsyncProcessingAndRequeue(ctx, asyncTask, "", "", datatypes.JSONMap(pollResult.Metadata), polledAt, delay)
	case domain.AsyncTaskFailed:
		errorClass := pollResult.ErrorClass
		if errorClass == "" {
			errorClass = domain.ErrorUpstream5xx
		}
		message := pollResult.Message
		if message == "" {
			message = "async task failed upstream"
		}
		return r.finalizeAsyncTerminal(ctx, asyncTask, job, domain.ResultError, domain.JobFailed, errorClass, message, nil, datatypes.JSONMap(pollResult.Metadata), polledAt)
	case domain.AsyncTaskCanceled:
		message := pollResult.Message
		if message == "" {
			message = "async task canceled upstream"
		}
		return r.finalizeAsyncTerminal(ctx, asyncTask, job, domain.ResultCanceled, domain.JobCanceled, domain.ErrorPolicySkipped, message, nil, datatypes.JSONMap(pollResult.Metadata), polledAt)
	case domain.AsyncTaskCompleted:
		artifactRows, artifactRefs, collectErr := r.collectAsyncArtifacts(ctx, invoker, provider, key, asyncTask, pollResult, profile)
		if collectErr != nil {
			return r.finalizeAsyncTerminal(ctx, asyncTask, job, domain.ResultError, domain.JobFailed, domain.ErrorArtifactDownloadFailed, collectErr.Error(), artifactRows, datatypes.JSONMap(pollResult.Metadata), polledAt)
		}
		return r.finalizeAsyncTerminal(ctx, asyncTask, job, domain.ResultPassed, domain.JobPassed, "", "", artifactRows, datatypes.JSONMap{
			"metadata":  pollResult.Metadata,
			"artifacts": artifactRefs,
		}, polledAt)
	default:
		return r.updateAsyncProcessingAndRequeue(ctx, asyncTask, "", "", datatypes.JSONMap(pollResult.Metadata), polledAt, defaultPollDelay)
	}
}

func (r *HandlerRegistry) updateAsyncProcessingAndRequeue(ctx context.Context, asyncTask domain.AsyncTask, errorClass domain.ErrorClass, message string, metadata datatypes.JSONMap, polledAt time.Time, delay time.Duration) error {
	if delay < 0 {
		delay = 0
	}
	nextPollAt := polledAt.Add(delay)
	status := domain.AsyncTaskProcessing
	if asyncTask.Status == domain.AsyncTaskCreated {
		status = domain.AsyncTaskCreated
	}
	err := r.withDBTransaction(ctx, func(tx *gorm.DB) error {
		updates := map[string]any{
			"status":            status,
			"poll_count":        asyncTask.PollCount + 1,
			"next_poll_at":      &nextPollAt,
			"last_polled_at":    &polledAt,
			"provider_metadata": mergeJSONMaps(asyncTask.ProviderMetadata, metadata),
		}
		if errorClass != "" {
			updates["error_class"] = &errorClass
		}
		if message != "" {
			updates["error_message"] = message
		}
		if err := tx.Model(&domain.AsyncTask{}).Where("id = ?", asyncTask.ID).Updates(updates).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).Where("id = ?", asyncTask.JobID).Updates(map[string]any{
			"status":    domain.JobPolling,
			"queued_at": &nextPollAt,
		}).Error; err != nil {
			return err
		}
		return recomputeRunCounts(tx, asyncTask.RunID, polledAt)
	})
	if err != nil {
		return err
	}
	return r.requeuePoll(ctx, asyncTask, delay)
}

func (r *HandlerRegistry) requeuePoll(ctx context.Context, asyncTask domain.AsyncTask, delay time.Duration) error {
	if r.deps.PollRequeuer == nil {
		r.deps.Logger.WarnContext(ctx, "async poll has no requeuer",
			"run_id", asyncTask.RunID,
			"job_id", asyncTask.JobID,
			"attempt_id", asyncTask.AttemptID,
			"async_task_id", asyncTask.ID,
			"delay", delay,
		)
		return nil
	}
	if delay < 0 {
		delay = 0
	}
	return r.deps.PollRequeuer.RequeuePollAsync(ctx, PollAsyncPayload{
		RunID:       asyncTask.RunID,
		JobID:       asyncTask.JobID,
		AttemptID:   asyncTask.AttemptID,
		AsyncTaskID: asyncTask.ID,
	}, delay)
}

func (r *HandlerRegistry) markAsyncCanceled(ctx context.Context, asyncTask domain.AsyncTask, job domain.Job, message string) error {
	if message == "" {
		message = "async task canceled"
	}
	now := time.Now().UTC()
	return r.finalizeAsyncTerminal(ctx, asyncTask, job, domain.ResultCanceled, domain.JobCanceled, domain.ErrorPolicySkipped, message, nil, datatypes.JSONMap{"canceled": true}, now)
}

func (r *HandlerRegistry) finalizeAsyncTerminal(ctx context.Context, asyncTask domain.AsyncTask, job domain.Job, resultStatus domain.ResultStatus, jobStatus domain.JobStatus, errorClass domain.ErrorClass, message string, artifactRows []domain.Artifact, summary datatypes.JSONMap, finishedAt time.Time) error {
	return r.withDBTransaction(ctx, func(tx *gorm.DB) error {
		var existing domain.Result
		err := tx.Where("job_id = ?", job.ID).First(&existing).Error
		if err == nil {
			return nil
		}
		if err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
			return err
		}
		var errorClassPtr *domain.ErrorClass
		if errorClass != "" {
			errorClassPtr = &errorClass
		}
		attemptUpdates := map[string]any{
			"status":            resultStatus,
			"error_class":       errorClassPtr,
			"error_message":     message,
			"response_metadata": summary,
			"finished_at":       &finishedAt,
		}
		if err := tx.Model(&domain.Attempt{}).Where("id = ?", asyncTask.AttemptID).Updates(attemptUpdates).Error; err != nil {
			return err
		}
		result := domain.Result{
			RunID:             job.RunID,
			JobID:             job.ID,
			AttemptID:         asyncTask.AttemptID,
			ProviderID:        job.ProviderID,
			ProviderKeyID:     job.ProviderKeyID,
			ModelID:           job.ModelID,
			TestCaseID:        job.TestCaseID,
			Capability:        job.Capability,
			Status:            resultStatus,
			ErrorClass:        errorClassPtr,
			ErrorMessage:      message,
			TargetCandidateID: job.TargetCandidateID,
			AdapterID:         asyncTask.AdapterID,
			EndpointFamily:    asyncTask.EndpointFamily,
			InvocationMode:    asyncTask.InvocationMode,
			ProfileSource:     asyncTask.ProfileSource,
			ProfileSnapshot:   asyncTask.ProfileSnapshot,
			OutputSummary:     asyncOutputSummary(resultStatus, summary, len(artifactRows)),
			AssertionSummary:  datatypes.JSONMap{"status": "not_evaluated"},
			ArtifactRefs:      artifactRefsMapFromArtifacts(artifactRows),
			FinishedAt:        &finishedAt,
		}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		for idx := range artifactRows {
			artifactRows[idx].ResultID = &result.ID
			if err := tx.Create(&artifactRows[idx]).Error; err != nil {
				return err
			}
		}
		if err := tx.Model(&domain.Result{}).Where("id = ?", result.ID).Update("artifact_refs", artifactRefsMapFromArtifacts(artifactRows)).Error; err != nil {
			return err
		}
		if err := tx.Create(&domain.ResultSummary{
			RunID:      job.RunID,
			JobID:      job.ID,
			ResultID:   &result.ID,
			Status:     resultStatus,
			ErrorClass: errorClassPtr,
			Summary: datatypes.JSONMap{
				"status":         resultStatus,
				"error_message":  message,
				"artifact_count": len(artifactRows),
				"async":          summary,
			},
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.AsyncTask{}).Where("id = ?", asyncTask.ID).Updates(map[string]any{
			"status":            asyncTaskStatusFromResult(resultStatus),
			"poll_count":        asyncTask.PollCount + 1,
			"last_polled_at":    &finishedAt,
			"completed_at":      &finishedAt,
			"error_class":       errorClassPtr,
			"error_message":     message,
			"provider_metadata": mergeJSONMaps(asyncTask.ProviderMetadata, summary),
			"artifact_metadata": artifactRefsMapFromArtifacts(artifactRows),
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status":        jobStatus,
			"policy_reason": message,
			"finished_at":   &finishedAt,
		}).Error; err != nil {
			return err
		}
		if errorClassPtr != nil {
			if err := r.recordCircuitOutcome(ctx, job.ProviderID, job.ProviderKeyID, job.ModelID, errorClassPtr); err != nil {
				return err
			}
		}
		return recomputeRunCounts(tx, job.RunID, finishedAt)
	})
}

func (r *HandlerRegistry) collectAsyncArtifacts(ctx context.Context, invoker adapters.AsyncTaskInvoker, provider domain.Provider, key domain.ProviderKey, asyncTask domain.AsyncTask, pollResult adapters.TaskPollResult, profile routing.Snapshot) ([]domain.Artifact, []adapters.ArtifactRef, error) {
	rawURLs := stringSliceFromAny(pollResult.Metadata["artifact_urls"])
	if len(rawURLs) == 0 {
		rawURLs = stringSliceFromAny(pollResult.Metadata["artifacts"])
	}
	results, err := invoker.DownloadArtifacts(ctx, adapters.ArtifactRequest{
		Config: adapters.ProviderConfig{
			ProviderID:    provider.ID,
			ProviderKeyID: key.ID,
			BaseURL:       provider.BaseURL,
			APIKey:        "",
			Timeout:       time.Duration(provider.TimeoutMillis) * time.Millisecond,
			ProxyURL:      stringPtrValue(provider.ProxyURL),
			Metadata:      configMetadataForProfile(provider, profile),
		},
		UpstreamTaskID: asyncTask.UpstreamTaskID,
		URLs:           rawURLs,
		Metadata:       pollResult.Metadata,
		Profile:        routing.ToAdapterProfile(profile),
	})
	if err != nil {
		return nil, nil, err
	}
	artifacts := make([]domain.Artifact, 0, len(results))
	refs := make([]adapters.ArtifactRef, 0, len(results))
	for idx, result := range results {
		ref := adapters.ArtifactRef{
			Kind:      result.Kind,
			MIMEType:  result.MimeType,
			SizeBytes: result.SizeBytes,
			Checksum:  result.Checksum,
			SourceURL: result.SourceURL,
			Body:      result.Body,
			Metadata:  result.Metadata,
		}
		artifact, collectedRef, err := r.collectArtifactRef(ctx, asyncTask.RunID, asyncTask.JobID, asyncTask.AttemptID, asyncTask.ID, idx+1, ref)
		if err != nil {
			return artifacts, refs, err
		}
		artifacts = append(artifacts, artifact)
		refs = append(refs, collectedRef)
	}
	return artifacts, refs, nil
}

func (r *HandlerRegistry) collectArtifactRef(ctx context.Context, runID uint64, jobID uint64, attemptID uint64, asyncTaskID uint64, index int, ref adapters.ArtifactRef) (domain.Artifact, adapters.ArtifactRef, error) {
	if ref.Body != nil {
		defer ref.Body.Close()
	}
	if ref.Body == nil && ref.ObjectURI == "" && ref.SourceURL != "" && r.deps.ArtifactStore != nil && downloadableArtifactURL(ref.SourceURL) {
		downloaded, attempts, err := r.downloadArtifactRefWithRetry(ctx, ref)
		if err != nil {
			ref = degradedDownloadArtifactRef(ref, err, attempts)
		} else {
			ref = downloaded
			if ref.Body != nil {
				defer ref.Body.Close()
			}
		}
	}
	downloadedFromSource := metadataBool(ref.Metadata, "downloaded_from_source_url")
	if downloadedFromSource && ref.Body != nil {
		ref.Body = &artifactReadErrorRecorder{
			ReadCloser: ref.Body,
			onError: func(err error) {
				ref = degradedDownloadArtifactRef(ref, err, artifactDownloadAttempts(ref.Metadata))
			},
		}
	}
	objectURI := firstNonEmptyString(ref.ObjectURI, ref.SourceURL)
	sizeBytes := ref.SizeBytes
	checksum := ref.Checksum
	if r.deps.ArtifactStore != nil && ref.Body != nil {
		key := fmt.Sprintf("runs/%d/jobs/%d/attempts/%d/artifacts/%d", runID, jobID, attemptID, index)
		putResult, err := r.deps.ArtifactStore.Put(ctx, artifactstore.PutRequest{
			Key:         key,
			Body:        ref.Body,
			ContentType: ref.MIMEType,
		})
		if err != nil {
			if downloadedFromSource && ref.SourceURL != "" {
				ref = degradedDownloadArtifactRef(ref, err, artifactDownloadAttempts(ref.Metadata))
			} else {
				return domain.Artifact{}, adapters.ArtifactRef{}, err
			}
		} else {
			objectURI = putResult.ObjectURI
			if putResult.SizeBytes > 0 {
				sizeBytes = putResult.SizeBytes
			}
			if putResult.Checksum != "" {
				checksum = putResult.Checksum
			}
		}
	} else if ref.Body != nil {
		data, err := io.ReadAll(ref.Body)
		if err != nil {
			if downloadedFromSource && ref.SourceURL != "" {
				ref = degradedDownloadArtifactRef(ref, err, artifactDownloadAttempts(ref.Metadata))
			} else {
				return domain.Artifact{}, adapters.ArtifactRef{}, err
			}
		} else {
			sizeBytes = int64(len(data))
			if objectURI == "" {
				objectURI = fmt.Sprintf("artifact://inline/%d/%d", attemptID, index)
			}
		}
	}
	if metadataBool(ref.Metadata, "download_degraded") && ref.SourceURL != "" {
		objectURI = firstNonEmptyString(ref.ObjectURI, ref.SourceURL)
		sizeBytes = ref.SizeBytes
		checksum = ref.Checksum
	}
	if objectURI == "" {
		if asyncTaskID > 0 {
			objectURI = fmt.Sprintf("artifact://async/%d/%d", asyncTaskID, index)
		} else {
			objectURI = fmt.Sprintf("artifact://attempt/%d/%d", attemptID, index)
		}
	}
	kind := ref.Kind
	if kind == "" {
		kind = artifactKindFromMime(ref.MIMEType)
	}
	metadata := datatypes.JSONMap{}
	for key, value := range ref.Metadata {
		metadata[key] = value
	}
	if ref.ID != "" {
		metadata["ref_id"] = ref.ID
	}
	if ref.Body != nil && !metadataBool(ref.Metadata, "download_degraded") {
		metadata["body_collected"] = true
	}
	if ref.SourceURL != "" {
		if host := artifactSourceHost(ref.SourceURL); host != "" {
			metadata["source_host"] = host
		}
	}
	runIDCopy := runID
	jobIDCopy := jobID
	attemptIDCopy := attemptID
	artifact := domain.Artifact{
		RunID:          &runIDCopy,
		JobID:          &jobIDCopy,
		AttemptID:      &attemptIDCopy,
		Kind:           kind,
		ObjectURI:      objectURI,
		MimeType:       ref.MIMEType,
		SizeBytes:      sizeBytes,
		Checksum:       checksum,
		RedactionState: "safe",
		SourceURL:      ref.SourceURL,
		Metadata:       metadata,
	}
	collected := adapters.ArtifactRef{
		ID:        ref.ID,
		Kind:      artifact.Kind,
		MIMEType:  artifact.MimeType,
		SizeBytes: artifact.SizeBytes,
		Checksum:  artifact.Checksum,
		SourceURL: artifact.SourceURL,
		ObjectURI: artifact.ObjectURI,
		Metadata:  map[string]any(artifact.Metadata),
	}
	return artifact, collected, nil
}

func (r *HandlerRegistry) downloadArtifactRefWithRetry(ctx context.Context, ref adapters.ArtifactRef) (adapters.ArtifactRef, int, error) {
	attempts := artifactDownloadAttempts(ref.Metadata)
	var lastErr error
	for attempt := 1; attempt <= attempts; attempt++ {
		downloaded, err := r.downloadArtifactRef(ctx, ref)
		if err == nil {
			if downloaded.Metadata == nil {
				downloaded.Metadata = map[string]any{}
			}
			downloaded.Metadata["download_attempts"] = attempt
			return downloaded, attempt, nil
		}
		lastErr = err
		if attempt < attempts && ctx.Err() == nil {
			timer := time.NewTimer(time.Duration(attempt) * 150 * time.Millisecond)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ref, attempt, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return ref, attempts, lastErr
}

func artifactDownloadAttempts(metadata map[string]any) int {
	for _, key := range []string{"download_attempts", "downloadAttempts"} {
		if value, ok := numericMetadataValue(metadata[key]); ok && value > 0 {
			attempts := int(value)
			if attempts < 1 {
				return 1
			}
			if attempts > 5 {
				return 5
			}
			return attempts
		}
	}
	return defaultArtifactDownloadAttempts
}

func degradedDownloadArtifactRef(ref adapters.ArtifactRef, err error, attempts int) adapters.ArtifactRef {
	if ref.Metadata == nil {
		ref.Metadata = map[string]any{}
	}
	ref.Body = nil
	ref.ObjectURI = firstNonEmptyString(ref.ObjectURI, ref.SourceURL)
	ref.Metadata["download_degraded"] = true
	ref.Metadata["body_collected"] = false
	ref.Metadata["download_error"] = security.RedactString(err.Error())
	if attempts > 0 {
		ref.Metadata["download_attempts"] = attempts
	}
	if ref.SourceURL != "" {
		if host := artifactSourceHost(ref.SourceURL); host != "" {
			ref.Metadata["source_host"] = host
		}
	}
	return ref
}

func metadataBool(metadata map[string]any, key string) bool {
	if metadata == nil {
		return false
	}
	value, ok := metadata[key]
	if !ok {
		return false
	}
	switch typed := value.(type) {
	case bool:
		return typed
	case string:
		return strings.EqualFold(strings.TrimSpace(typed), "true")
	default:
		return false
	}
}

type artifactReadErrorRecorder struct {
	io.ReadCloser
	onError func(error)
}

func (r *artifactReadErrorRecorder) Read(p []byte) (int, error) {
	n, err := r.ReadCloser.Read(p)
	if err != nil && err != io.EOF && r.onError != nil {
		r.onError(err)
	}
	return n, err
}

func (r *artifactReadErrorRecorder) Close() error {
	return r.ReadCloser.Close()
}

func (r *HandlerRegistry) downloadArtifactRef(ctx context.Context, ref adapters.ArtifactRef) (adapters.ArtifactRef, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ref.SourceURL, nil)
	if err != nil {
		return ref, err
	}
	client := http.DefaultClient
	if timeout := artifactDownloadTimeout(ref.Metadata); timeout > 0 {
		client = &http.Client{Timeout: timeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return ref, err
	}
	if resp.StatusCode >= http.StatusBadRequest {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		_ = resp.Body.Close()
		return ref, fmt.Errorf("artifact download failed with status %d: %s", resp.StatusCode, security.RedactString(string(body)))
	}
	if resp.ContentLength > maxCollectedArtifactBytes {
		_ = resp.Body.Close()
		return ref, fmt.Errorf("artifact download exceeds size limit: %d > %d", resp.ContentLength, maxCollectedArtifactBytes)
	}
	ref.Body = &limitedReadCloser{ReadCloser: resp.Body, remaining: maxCollectedArtifactBytes + 1}
	if ref.MIMEType == "" {
		ref.MIMEType = strings.TrimSpace(strings.Split(resp.Header.Get("Content-Type"), ";")[0])
	}
	if ref.SizeBytes <= 0 && resp.ContentLength > 0 {
		ref.SizeBytes = resp.ContentLength
	}
	if ref.Metadata == nil {
		ref.Metadata = map[string]any{}
	}
	ref.Metadata["download_status_code"] = resp.StatusCode
	ref.Metadata["downloaded_from_source_url"] = true
	return ref, nil
}

func downloadableArtifactURL(rawURL string) bool {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return false
	}
	return parsed.Scheme == "http" || parsed.Scheme == "https"
}

func artifactSourceHost(rawURL string) string {
	parsed, err := url.Parse(rawURL)
	if err != nil {
		return ""
	}
	return parsed.Host
}

func artifactDownloadTimeout(metadata map[string]any) time.Duration {
	for _, key := range []string{"download_timeout_ms", "downloadTimeoutMs"} {
		if value, ok := numericMetadataValue(metadata[key]); ok && value > 0 {
			return time.Duration(value) * time.Millisecond
		}
	}
	return 2 * time.Minute
}

func numericMetadataValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case float64:
		return typed, true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	default:
		return 0, false
	}
}

type limitedReadCloser struct {
	io.ReadCloser
	remaining int64
}

func (r *limitedReadCloser) Read(p []byte) (int, error) {
	if r.remaining <= 0 {
		return 0, fmt.Errorf("artifact download exceeds size limit")
	}
	if int64(len(p)) > r.remaining {
		p = p[:r.remaining]
	}
	n, err := r.ReadCloser.Read(p)
	r.remaining -= int64(n)
	if r.remaining <= 0 && err == nil {
		return n, fmt.Errorf("artifact download exceeds size limit")
	}
	return n, err
}

func artifactKindFromMime(mimeType string) domain.ArtifactKind {
	switch {
	case strings.Contains(mimeType, "image"):
		return domain.ArtifactImage
	case strings.Contains(mimeType, "video"):
		return domain.ArtifactVideo
	case strings.Contains(mimeType, "audio"):
		return domain.ArtifactAudio
	default:
		return domain.ArtifactRawResponse
	}
}

func (r *HandlerRegistry) finalizeAsyncCreateFailure(ctx context.Context, job domain.Job, attemptID uint64, capability domain.Capability, errorClass domain.ErrorClass, errorMessage string, finishedAt time.Time) error {
	if errorClass == "" {
		errorClass = domain.ErrorUnknown
	}
	if errorMessage == "" {
		errorMessage = "async task creation failed"
	}
	return r.withDBTransaction(ctx, func(tx *gorm.DB) error {
		if err := tx.Model(&domain.Attempt{}).Where("id = ?", attemptID).Updates(map[string]any{
			"status":        domain.ResultError,
			"error_class":   &errorClass,
			"error_message": errorMessage,
			"finished_at":   &finishedAt,
		}).Error; err != nil {
			return err
		}
		result := domain.Result{
			RunID:             job.RunID,
			JobID:             job.ID,
			AttemptID:         attemptID,
			ProviderID:        job.ProviderID,
			ProviderKeyID:     job.ProviderKeyID,
			ModelID:           job.ModelID,
			TestCaseID:        job.TestCaseID,
			Capability:        capability,
			Status:            domain.ResultError,
			ErrorClass:        &errorClass,
			ErrorMessage:      errorMessage,
			TargetCandidateID: job.TargetCandidateID,
			AdapterID:         job.AdapterID,
			EndpointFamily:    job.EndpointFamily,
			InvocationMode:    job.InvocationMode,
			ProfileSource:     job.ProfileSource,
			ProfileSnapshot:   job.ProfileSnapshot,
			OutputSummary:     datatypes.JSONMap{"async_create_failed": true},
			AssertionSummary:  datatypes.JSONMap{"status": "not_evaluated"},
			FinishedAt:        &finishedAt,
		}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		if err := tx.Create(&domain.ResultSummary{
			RunID:      job.RunID,
			JobID:      job.ID,
			ResultID:   &result.ID,
			Status:     domain.ResultError,
			ErrorClass: &errorClass,
			Summary: datatypes.JSONMap{
				"status":  domain.ResultError,
				"message": errorMessage,
			},
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status":        domain.JobFailed,
			"policy_reason": errorMessage,
			"finished_at":   &finishedAt,
		}).Error; err != nil {
			return err
		}
		if err := r.recordCircuitOutcome(ctx, job.ProviderID, job.ProviderKeyID, job.ModelID, &errorClass); err != nil {
			return err
		}
		return recomputeRunCounts(tx, job.RunID, finishedAt)
	})
}

func (r *HandlerRegistry) finalizePreInvokeFailure(ctx context.Context, job domain.Job, capability domain.Capability, errorClass domain.ErrorClass, errorMessage string, finishedAt time.Time) error {
	if errorClass == "" {
		errorClass = domain.ErrorValidation
	}
	if errorMessage == "" {
		errorMessage = "request validation failed"
	}
	return r.withDBTransaction(ctx, func(tx *gorm.DB) error {
		if err := closeDanglingAttempts(tx, job.ID, finishedAt, errorClass, "attempt superseded by pre-invoke failure"); err != nil {
			return err
		}
		attemptNo := job.AttemptCount + 1
		attempt := domain.Attempt{
			RunID:           job.RunID,
			JobID:           job.ID,
			AttemptNo:       attemptNo,
			ProviderID:      job.ProviderID,
			ProviderKeyID:   job.ProviderKeyID,
			ModelID:         job.ModelID,
			TestCaseID:      job.TestCaseID,
			Capability:      capability,
			AdapterID:       "preflight",
			Status:          domain.ResultError,
			ErrorClass:      &errorClass,
			ErrorMessage:    errorMessage,
			EndpointFamily:  job.EndpointFamily,
			InvocationMode:  job.InvocationMode,
			ProfileSource:   job.ProfileSource,
			ProfileSnapshot: job.ProfileSnapshot,
			StartedAt:       finishedAt,
			FinishedAt:      &finishedAt,
		}
		if err := tx.Create(&attempt).Error; err != nil {
			return err
		}
		result := domain.Result{
			RunID:             job.RunID,
			JobID:             job.ID,
			AttemptID:         attempt.ID,
			ProviderID:        job.ProviderID,
			ProviderKeyID:     job.ProviderKeyID,
			ModelID:           job.ModelID,
			TestCaseID:        job.TestCaseID,
			Capability:        capability,
			Status:            domain.ResultError,
			ErrorClass:        &errorClass,
			ErrorMessage:      errorMessage,
			TargetCandidateID: job.TargetCandidateID,
			AdapterID:         job.AdapterID,
			EndpointFamily:    job.EndpointFamily,
			InvocationMode:    job.InvocationMode,
			ProfileSource:     job.ProfileSource,
			ProfileSnapshot:   job.ProfileSnapshot,
			OutputSummary:     datatypes.JSONMap{"validation_failed": true},
			AssertionSummary:  datatypes.JSONMap{"status": "not_evaluated"},
			FinishedAt:        &finishedAt,
		}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		if err := tx.Create(&domain.ResultSummary{
			RunID:      job.RunID,
			JobID:      job.ID,
			ResultID:   &result.ID,
			Status:     domain.ResultError,
			ErrorClass: &errorClass,
			Summary: datatypes.JSONMap{
				"status":  domain.ResultError,
				"message": errorMessage,
			},
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status":        domain.JobFailed,
			"attempt_count": attemptNo,
			"policy_reason": errorMessage,
			"started_at":    &finishedAt,
			"finished_at":   &finishedAt,
		}).Error; err != nil {
			return err
		}
		return recomputeRunCounts(tx, job.RunID, finishedAt)
	})
}

func (r *HandlerRegistry) recordCostEstimate(tx *gorm.DB, job domain.Job, model domain.Model, result domain.Result, invokeResult adapters.InvokeResult) error {
	var pricing domain.ModelPricing
	err := tx.Where("model_id = ?", model.ID).First(&pricing).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		costEstimate := r.deps.CostEstimator.Estimate(job, result, nil, invokeResult.Usage)
		if err := tx.Create(&costEstimate).Error; err != nil {
			return err
		}
		return tx.Model(&domain.Result{}).Where("id = ?", result.ID).Update("cost_estimate_id", costEstimate.ID).Error
	}
	if err != nil {
		return err
	}
	costEstimate := r.deps.CostEstimator.Estimate(job, result, &pricing, invokeResult.Usage)
	if err := tx.Create(&costEstimate).Error; err != nil {
		return err
	}
	return tx.Model(&domain.Result{}).Where("id = ?", result.ID).Update("cost_estimate_id", costEstimate.ID).Error
}

func recordRuntimeCapabilityEvidence(tx *gorm.DB, job domain.Job, capability domain.Capability, errorClass *domain.ErrorClass, errorMessage string, observedAt time.Time) error {
	if errorClass == nil || *errorClass != domain.ErrorCapabilityUnsupported {
		return nil
	}
	if tx == nil {
		return errors.New("database is required")
	}
	details := runtimeCapabilityEvidenceDetails(*errorClass, errorMessage, observedAt)
	var capabilityRecord domain.ModelCapability
	err := tx.Where("model_id = ? AND capability = ?", job.ModelID, capability).First(&capabilityRecord).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		capabilityRecord = domain.ModelCapability{
			ProviderID:   job.ProviderID,
			ModelID:      job.ModelID,
			Capability:   capability,
			Source:       domain.CapabilitySourceFailed,
			Confidence:   "runtime",
			ProbeStatus:  domain.ProbeUnsupported,
			Details:      details,
			LastProbedAt: &observedAt,
		}
		return tx.Create(&capabilityRecord).Error
	}
	if err != nil {
		return err
	}
	for key, value := range capabilityRecord.Details {
		if _, exists := details[key]; !exists {
			details[key] = value
		}
	}
	if capabilityRecord.Source != domain.CapabilitySourceFailed && capabilityRecord.Source != "" {
		return tx.Model(&domain.ModelCapability{}).Where("id = ?", capabilityRecord.ID).Updates(map[string]any{
			"details":        details,
			"last_probed_at": &observedAt,
		}).Error
	}
	return tx.Model(&domain.ModelCapability{}).Where("id = ?", capabilityRecord.ID).Updates(map[string]any{
		"source":         domain.CapabilitySourceFailed,
		"confidence":     "runtime",
		"probe_status":   domain.ProbeUnsupported,
		"details":        details,
		"last_probed_at": &observedAt,
	}).Error
}

func runtimeCapabilityEvidenceDetails(errorClass domain.ErrorClass, errorMessage string, observedAt time.Time) datatypes.JSONMap {
	return datatypes.JSONMap{
		"runtime_error_class":   string(errorClass),
		"runtime_error_message": errorMessage,
		"observed_from":         "worker",
		"observed_at":           observedAt.Format(time.RFC3339Nano),
	}
}

func (r *HandlerRegistry) recordCircuitOutcome(ctx context.Context, providerID uint64, providerKeyID uint64, modelID uint64, errorClass *domain.ErrorClass) error {
	if r.deps.CircuitRecorder == nil {
		return nil
	}
	outcome := domain.ErrorClass("")
	if errorClass != nil {
		outcome = *errorClass
	}
	if outcome == domain.ErrorConfigAuth {
		return r.deps.CircuitRecorder.RecordOutcome(ctx, circuit.ScopeKey, providerKeyID, outcome, circuitFailureThreshold)
	}
	if err := r.deps.CircuitRecorder.RecordOutcome(ctx, circuit.ScopeProviderModel, modelCircuitScopeID(providerID, modelID), outcome, circuitFailureThreshold); err != nil {
		return err
	}
	return r.deps.CircuitRecorder.RecordOutcome(ctx, circuit.ScopeKeyModel, modelCircuitScopeID(providerKeyID, modelID), outcome, circuitFailureThreshold)
}

func (r *HandlerRegistry) checkModelCapability(ctx context.Context, job domain.Job, capability domain.Capability) (preflightDecision, error) {
	var modelCapability domain.ModelCapability
	err := r.deps.DB.WithContext(ctx).
		Where("model_id = ? AND capability = ?", job.ModelID, capability).
		First(&modelCapability).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return preflightDecision{Allowed: true}, nil
	}
	if err != nil {
		return preflightDecision{}, err
	}
	switch modelCapability.ProbeStatus {
	case domain.ProbeFailed, domain.ProbeUnsupported:
		return policySkip(fmt.Sprintf("model capability %s is %s", capability, modelCapability.ProbeStatus), domain.ErrorCapabilityUnsupported), nil
	default:
		return preflightDecision{Allowed: true}, nil
	}
}

func (r *HandlerRegistry) checkKeyModelAvailability(ctx context.Context, job domain.Job, model domain.Model) (preflightDecision, error) {
	var availability domain.KeyModelAvailability
	err := r.deps.DB.WithContext(ctx).
		Where("provider_key_id = ? AND model_id = ?", job.ProviderKeyID, job.ModelID).
		First(&availability).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return preflightDecision{Allowed: true}, nil
	}
	if err != nil {
		return preflightDecision{}, err
	}
	if !availability.Available || availability.Status == domain.ProbeFailed || availability.Status == domain.ProbeUnsupported {
		reason := fmt.Sprintf("model %s is unavailable for key", model.ExternalID)
		if availability.Status != "" && availability.Status != domain.ProbeUnknown {
			reason = fmt.Sprintf("%s: %s", reason, availability.Status)
		}
		return policySkip(reason, domain.ErrorModelUnavailable), nil
	}
	return preflightDecision{Allowed: true}, nil
}

func (r *HandlerRegistry) checkCircuitState(ctx context.Context, scope string, scopeID uint64) (preflightDecision, error) {
	var state domain.CircuitState
	err := r.deps.DB.WithContext(ctx).
		Where("scope = ? AND scope_id = ? AND state = ?", scope, scopeID, "open").
		First(&state).Error
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return preflightDecision{Allowed: true}, nil
	}
	if err != nil {
		return preflightDecision{}, err
	}
	if ignoredBroadRuntimeCircuit(scope, state.Reason) {
		return preflightDecision{Allowed: true}, nil
	}
	reason := state.Reason
	if reason == "" {
		reason = fmt.Sprintf("%s circuit is open", scope)
	}
	return policySkip(reason, domain.ErrorPolicySkipped), nil
}

func ignoredBroadRuntimeCircuit(scope string, reason string) bool {
	if scope != circuit.ScopeProvider && scope != circuit.ScopeKey {
		return false
	}
	normalized := strings.ToUpper(reason)
	return strings.Contains(normalized, string(domain.ErrorUpstream5xx)) ||
		strings.Contains(normalized, string(domain.ErrorTransientNetwork)) ||
		strings.Contains(normalized, string(domain.ErrorRateLimit))
}

func closeDanglingAttempts(tx *gorm.DB, jobID uint64, finishedAt time.Time, errorClass domain.ErrorClass, message string) error {
	if errorClass == "" {
		errorClass = domain.ErrorUnknown
	}
	if message == "" {
		message = "attempt superseded by later worker state"
	}
	return tx.Model(&domain.Attempt{}).
		Where("job_id = ? AND status = ? AND finished_at IS NULL AND error_class IS NULL", jobID, domain.ResultError).
		Updates(map[string]any{
			"error_class":   &errorClass,
			"error_message": message,
			"finished_at":   &finishedAt,
		}).Error
}

func checkRunBudget(run domain.Run) preflightDecision {
	maxJobs, ok := intPolicyValue(run.BudgetPolicy, "max_jobs", "maxJobs")
	if ok && maxJobs >= 0 {
		completed := run.PassedJobs + run.FailedJobs + run.SkippedJobs + run.CanceledJobs + run.TimedOutJobs
		if completed >= maxJobs {
			return policySkip(fmt.Sprintf("run max jobs budget reached: %d", maxJobs), domain.ErrorPolicySkipped)
		}
	}
	maxCost, ok := floatPolicyValue(run.BudgetPolicy, "max_cost", "maxCost")
	if ok && run.ActualCost != nil && *run.ActualCost >= maxCost {
		return policySkip(fmt.Sprintf("run max cost budget reached: %.4f", maxCost), domain.ErrorQuotaExhausted)
	}
	return preflightDecision{Allowed: true}
}

func policySkip(reason string, errorClass domain.ErrorClass) preflightDecision {
	if errorClass == "" {
		errorClass = domain.ErrorPolicySkipped
	}
	return preflightDecision{Allowed: false, Reason: reason, ErrorClass: errorClass}
}

func intPolicyValue(policy datatypes.JSONMap, keys ...string) (int, bool) {
	for _, key := range keys {
		raw, ok := policy[key]
		if !ok {
			continue
		}
		switch value := raw.(type) {
		case int:
			return value, true
		case int64:
			return int(value), true
		case float64:
			return int(value), true
		case json.Number:
			parsed, err := value.Int64()
			return int(parsed), err == nil
		case string:
			parsed, err := strconv.Atoi(value)
			return parsed, err == nil
		}
	}
	return 0, false
}

func floatPolicyValue(policy datatypes.JSONMap, keys ...string) (float64, bool) {
	for _, key := range keys {
		raw, ok := policy[key]
		if !ok {
			continue
		}
		switch value := raw.(type) {
		case int:
			return float64(value), true
		case int64:
			return float64(value), true
		case float64:
			return value, true
		case json.Number:
			parsed, err := value.Float64()
			return parsed, err == nil
		case string:
			parsed, err := strconv.ParseFloat(value, 64)
			return parsed, err == nil
		}
	}
	return 0, false
}

func (r *HandlerRegistry) finalizePolicySkip(ctx context.Context, job domain.Job, capability domain.Capability, reason string, errorClass domain.ErrorClass, finishedAt time.Time, metadata ...datatypes.JSONMap) error {
	if reason == "" {
		reason = "job skipped by policy"
	}
	if errorClass == "" {
		errorClass = domain.ErrorPolicySkipped
	}
	requestMetadata := datatypes.JSONMap{"policy_skip": true}
	if len(metadata) > 0 {
		for key, value := range metadata[0] {
			requestMetadata[key] = value
		}
	}
	attemptNo := job.AttemptCount + 1
	startedAt := finishedAt
	return r.withDBTransaction(ctx, func(tx *gorm.DB) error {
		if err := closeDanglingAttempts(tx, job.ID, finishedAt, errorClass, "attempt superseded by policy skip"); err != nil {
			return err
		}
		attempt := domain.Attempt{
			RunID:           job.RunID,
			JobID:           job.ID,
			AttemptNo:       attemptNo,
			ProviderID:      job.ProviderID,
			ProviderKeyID:   job.ProviderKeyID,
			ModelID:         job.ModelID,
			TestCaseID:      job.TestCaseID,
			Capability:      capability,
			AdapterID:       "policy",
			Status:          domain.ResultSkipped,
			ErrorClass:      &errorClass,
			ErrorMessage:    reason,
			EndpointFamily:  job.EndpointFamily,
			InvocationMode:  job.InvocationMode,
			ProfileSource:   job.ProfileSource,
			ProfileSnapshot: job.ProfileSnapshot,
			RequestMetadata: requestMetadata,
			StartedAt:       startedAt,
			FinishedAt:      &finishedAt,
		}
		if err := tx.Create(&attempt).Error; err != nil {
			return err
		}
		result := domain.Result{
			RunID:             job.RunID,
			JobID:             job.ID,
			AttemptID:         attempt.ID,
			ProviderID:        job.ProviderID,
			ProviderKeyID:     job.ProviderKeyID,
			ModelID:           job.ModelID,
			TestCaseID:        job.TestCaseID,
			Capability:        capability,
			Status:            domain.ResultSkipped,
			ErrorClass:        &errorClass,
			ErrorMessage:      reason,
			TargetCandidateID: job.TargetCandidateID,
			AdapterID:         job.AdapterID,
			EndpointFamily:    job.EndpointFamily,
			InvocationMode:    job.InvocationMode,
			ProfileSource:     job.ProfileSource,
			ProfileSnapshot:   job.ProfileSnapshot,
			OutputSummary:     datatypes.JSONMap{"policy_reason": reason},
			AssertionSummary:  datatypes.JSONMap{"status": "not_evaluated"},
			FinishedAt:        &finishedAt,
		}
		if err := tx.Create(&result).Error; err != nil {
			return err
		}
		if err := tx.Create(&domain.ResultSummary{
			RunID:      job.RunID,
			JobID:      job.ID,
			ResultID:   &result.ID,
			Status:     domain.ResultSkipped,
			ErrorClass: &errorClass,
			Summary: datatypes.JSONMap{
				"status":        domain.ResultSkipped,
				"policy_reason": reason,
			},
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).Where("id = ?", job.ID).Updates(map[string]any{
			"status":        domain.JobSkipped,
			"attempt_count": attemptNo,
			"policy_reason": reason,
			"started_at":    &startedAt,
			"finished_at":   &finishedAt,
		}).Error; err != nil {
			return err
		}
		return recomputeRunCounts(tx, job.RunID, finishedAt)
	})
}

func requestBodyForJob(ctx context.Context, db *gorm.DB, job domain.Job, run domain.Run, provider domain.Provider, key domain.ProviderKey, model domain.Model, capability domain.Capability, profile routing.Snapshot) (map[string]any, error) {
	body := map[string]any{}
	runtime := runtimeForJob(job, capability)
	if job.TestCaseVersionID != 0 {
		var version domain.TestCaseVersion
		err := db.WithContext(ctx).First(&version, job.TestCaseVersionID).Error
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, templateservice.ErrValidation
		}
		if err != nil {
			return nil, err
		}
		if len(version.RequestTemplate) > 0 {
			var testCase domain.TestCase
			if job.TestCaseID != 0 {
				if err := db.WithContext(ctx).First(&testCase, job.TestCaseID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, err
				}
			}
			var suite domain.Suite
			var suiteVersion domain.SuiteVersion
			if run.SuiteID != 0 {
				if err := db.WithContext(ctx).First(&suite, run.SuiteID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, err
				}
			}
			if run.SuiteVersionID != 0 {
				if err := db.WithContext(ctx).First(&suiteVersion, run.SuiteVersionID).Error; err != nil && !errors.Is(err, gorm.ErrRecordNotFound) {
					return nil, err
				}
			}
			rendered, err := templateservice.NewService(dbFixtureLoader{db: db}).Render(ctx, templateservice.RenderInput{
				Template:     version.RequestTemplate,
				Model:        model,
				Provider:     provider,
				ProviderKey:  key,
				FixtureRefs:  version.FixtureRefs,
				Suite:        suite,
				SuiteVersion: suiteVersion,
				Run:          run,
				Job:          job,
				TestCase:     testCase,
				CaseVersion:  version,
				Runtime:      runtime,
			})
			if err != nil {
				return nil, err
			}
			body = rendered
		}
	}
	if len(body) == 0 {
		body = defaultRequestBodyForCapability(model.ExternalID, capability, runtime)
	}
	body = mergeFillMissing(body, requestDefaultsFromProfile(profile))
	for key, value := range job.ExecutionHints {
		if key == "request" || key == "request_body" {
			if typed, ok := value.(map[string]any); ok {
				for bodyKey, bodyValue := range typed {
					body[bodyKey] = bodyValue
				}
			}
		}
	}
	if _, exists := body["model"]; !exists {
		body["model"] = model.ExternalID
	}
	return body, nil
}

func runtimeForJob(job domain.Job, capability domain.Capability) map[string]any {
	runtime := map[string]any{}
	for key, value := range job.ExecutionHints {
		if key == "request" || key == "request_body" {
			continue
		}
		runtime[key] = value
	}
	if capability == "" {
		capability = job.Capability
	}
	if capability == "" {
		capability = domain.CapabilityChat
	}
	runtime["capability"] = capability
	if text := strings.TrimSpace(stringFromAny(runtime["input"])); text == "" {
		runtime["input"] = defaultRuntimeInput(capability)
	}
	return runtime
}

func defaultRequestBodyForCapability(modelID string, capability domain.Capability, runtime map[string]any) map[string]any {
	input := strings.TrimSpace(stringFromAny(runtime["input"]))
	if input == "" {
		input = defaultRuntimeInput(capability)
	}
	switch capability {
	case domain.CapabilityEmbedding:
		return map[string]any{"model": modelID, "input": input}
	case domain.CapabilityImage:
		return map[string]any{"model": modelID, "prompt": input}
	case domain.CapabilityAudio, domain.CapabilityVideo, domain.CapabilityAsyncTask:
		return map[string]any{"model": modelID, "prompt": input}
	default:
		return map[string]any{
			"model": modelID,
			"messages": []map[string]string{
				{"role": "user", "content": input},
			},
			"max_tokens": 64,
		}
	}
}

func defaultRuntimeInput(capability domain.Capability) string {
	switch capability {
	case domain.CapabilityEmbedding:
		return "ping"
	case domain.CapabilityImage:
		return "生成一张简洁的 1:1 测试图：白色背景，中间是蓝色圆形徽章，徽章内写着 OK，画面清晰、无水印、无多余文字。"
	case domain.CapabilityVideo:
		return "生成一个 3 秒短视频：白色背景中蓝色圆形徽章缓慢放大，徽章内写着 OK，画面稳定清晰。"
	case domain.CapabilityAudio:
		return "请用自然清晰的中文朗读一句话：模型音频能力测试正常。"
	case domain.CapabilityAsyncTask:
		return "生成一个简洁的媒体测试结果：白色背景，中间蓝色 OK 标识，内容清晰。"
	default:
		return "请用一句简短的话说明当前模型可以正常响应，并保持自然语言回答。"
	}
}

func requestDefaultsFromProfile(profile routing.Snapshot) map[string]any {
	for _, key := range []string{"request_defaults", "requestDefaults", "default_request", "defaultRequest"} {
		if defaults, ok := mapFromAny(profile.Metadata[key]); ok && len(defaults) > 0 {
			return defaults
		}
	}
	return nil
}

func mergeFillMissing(body map[string]any, defaults map[string]any) map[string]any {
	if len(defaults) == 0 {
		return body
	}
	out := map[string]any{}
	for key, value := range defaults {
		out[key] = value
	}
	for key, value := range body {
		out[key] = value
	}
	return out
}

func mapFromAny(value any) (map[string]any, bool) {
	switch typed := value.(type) {
	case map[string]any:
		return typed, true
	case datatypes.JSONMap:
		return map[string]any(typed), true
	default:
		return nil, false
	}
}

type dbFixtureLoader struct {
	db *gorm.DB
}

func (l dbFixtureLoader) LoadFixture(ctx context.Context, ref templateservice.FixtureRef) (any, error) {
	if l.db == nil || ref.ID == 0 {
		return nil, templateservice.ErrFixtureNotFound
	}
	var fixture domain.Fixture
	if err := l.db.WithContext(ctx).Where("deleted_at IS NULL").First(&fixture, ref.ID).Error; err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			return nil, templateservice.ErrFixtureNotFound
		}
		return nil, err
	}
	out := map[string]any{
		"id":        fixture.ID,
		"name":      fixture.Name,
		"kind":      fixture.Kind,
		"sourceUrl": fixture.SourceURL,
		"checksum":  fixture.Checksum,
		"metadata":  map[string]any(fixture.Metadata),
	}
	if len(fixture.Content) > 0 {
		var content any
		if err := json.Unmarshal(fixture.Content, &content); err == nil {
			out["content"] = content
			if text, ok := content.(string); ok {
				out["text"] = text
			}
		}
	}
	if fixture.ArtifactID != nil {
		out["artifactId"] = *fixture.ArtifactID
		var artifact domain.Artifact
		if err := l.db.WithContext(ctx).Where("deleted_at IS NULL").First(&artifact, *fixture.ArtifactID).Error; err == nil {
			out["objectUri"] = artifact.ObjectURI
			out["mimeType"] = artifact.MimeType
			out["sizeBytes"] = artifact.SizeBytes
			out["artifact"] = map[string]any{
				"id":        artifact.ID,
				"kind":      artifact.Kind,
				"objectUri": artifact.ObjectURI,
				"mimeType":  artifact.MimeType,
				"sizeBytes": artifact.SizeBytes,
				"checksum":  artifact.Checksum,
				"sourceUrl": artifact.SourceURL,
				"metadata":  map[string]any(artifact.Metadata),
			}
		}
	}
	return out, nil
}

func loadAssertions(ctx context.Context, db *gorm.DB, job domain.Job) ([]domain.Assertion, error) {
	var assertions []domain.Assertion
	clauses := db.WithContext(ctx).Where("owner_type = ? AND owner_id = ?", "test_case", job.TestCaseID)
	if job.TestCaseVersionID != 0 {
		clauses = clauses.Or("owner_type = ? AND owner_id = ?", "test_case_version", job.TestCaseVersionID)
	}
	err := clauses.Order("sort_order asc, id asc").Find(&assertions).Error
	return assertions, err
}

func allowsErrorAssertions(assertions []domain.Assertion) bool {
	for _, assertion := range assertions {
		if assertion.Kind == assertionengine.KindErrorClass || assertion.Kind == assertionengine.KindStatusCode {
			return true
		}
	}
	return false
}

func invokeAdapter(ctx context.Context, adapter adapters.ProviderAdapter, capability domain.Capability, profile routing.Snapshot, req adapters.InvokeRequest) (adapters.InvokeResult, error) {
	switch profile.InvocationMode {
	case domain.InvocationModeStream:
		invoker, ok := adapter.(adapters.StreamInvoker)
		if !ok {
			return adapters.InvokeResult{ErrorClass: domain.ErrorCapabilityUnsupported}, adapters.ErrUnsupportedCapability
		}
		return invoker.InvokeStream(ctx, req, nil)
	case domain.InvocationModeSync, "":
	default:
		return adapters.InvokeResult{ErrorClass: domain.ErrorCapabilityUnsupported}, adapters.ErrUnsupportedCapability
	}
	switch capability {
	case domain.CapabilityChat, domain.CapabilityVision, domain.CapabilityEmbedding, domain.CapabilityImage, domain.CapabilityFunctionTools, domain.CapabilityChatStream:
		invoker, ok := adapter.(adapters.SyncInvoker)
		if !ok {
			return adapters.InvokeResult{ErrorClass: domain.ErrorCapabilityUnsupported}, adapters.ErrUnsupportedCapability
		}
		return invoker.Invoke(ctx, req)
	default:
		return adapters.InvokeResult{ErrorClass: domain.ErrorCapabilityUnsupported}, adapters.ErrUnsupportedCapability
	}
}

func resultStatusFromInvoke(err error, result adapters.InvokeResult) (domain.ResultStatus, domain.JobStatus) {
	if err != nil {
		if result.ErrorClass == domain.ErrorCapabilityUnsupported {
			return domain.ResultSkipped, domain.JobSkipped
		}
		return domain.ResultError, domain.JobFailed
	}
	return domain.ResultPassed, domain.JobPassed
}

func durationMillisPtr(value time.Duration) *int64 {
	if value <= 0 {
		return nil
	}
	millis := value.Milliseconds()
	return &millis
}

func (r *HandlerRegistry) adapterForProfile(provider domain.Provider, model domain.Model, capability domain.Capability, profile routing.Snapshot) (adapters.ProviderAdapter, error) {
	if strings.TrimSpace(profile.AdapterID) != "" {
		adapter, ok := r.deps.Adapters.Get(strings.TrimSpace(profile.AdapterID))
		if !ok {
			fallback, err := r.deps.Adapters.Select(provider.Protocol, capability, model.AdapterOverride)
			if err == nil {
				return fallback, nil
			}
			return nil, fmt.Errorf("%w: %s", adapters.ErrAdapterNotFound, profile.AdapterID)
		}
		return adapter, nil
	}
	return r.deps.Adapters.Select(provider.Protocol, capability, model.AdapterOverride)
}

func (r *HandlerRegistry) profileForJob(ctx context.Context, run domain.Run, job domain.Job, provider domain.Provider, model domain.Model, capability domain.Capability) (routing.Snapshot, error) {
	if snapshot, ok := routing.FromJSONMap(job.ProfileSnapshot); ok {
		return completeProfileSnapshot(snapshot, provider, model, capability), nil
	}
	if raw, ok := job.ExecutionHints["profileSnapshot"].(map[string]any); ok {
		if snapshot, ok := routing.FromJSONMap(datatypes.JSONMap(raw)); ok {
			return completeProfileSnapshot(snapshot, provider, model, capability), nil
		}
	}
	if raw, ok := job.ExecutionHints["profile"].(map[string]any); ok {
		if snapshot, ok := routing.FromJSONMap(datatypes.JSONMap(raw)); ok {
			return completeProfileSnapshot(snapshot, provider, model, capability), nil
		}
	}
	profilePreset, err := r.loadModelCallProfile(ctx, provider.ID, model.ID, capability)
	if err != nil {
		return routing.Snapshot{}, err
	}
	return routing.Resolve(routing.ResolveInput{
		Provider:      provider,
		Model:         model,
		Capability:    capability,
		ProfilePreset: profilePreset,
		RunOverride: map[string]any{
			"invocationProfile": stringFromJSONMap(run.Selectors, "invocationProfile", "invocation_profile", "profile"),
		},
		JobOverride: map[string]any{
			"adapterId":         job.AdapterID,
			"endpointFamily":    job.EndpointFamily,
			"invocationMode":    string(job.InvocationMode),
			"invocationProfile": stringFromJSONMap(job.ExecutionHints, "invocationProfile", "invocation_profile", "profile"),
		},
	})
}

func (r *HandlerRegistry) loadModelCallProfile(ctx context.Context, providerID uint64, modelID uint64, capability domain.Capability) (*domain.ModelCallProfile, error) {
	if r.deps.DB == nil || providerID == 0 || capability == "" {
		return nil, nil
	}
	var profiles []domain.ModelCallProfile
	query := r.deps.DB.WithContext(ctx).
		Where("provider_id = ? AND capability = ? AND deleted_at IS NULL", providerID, capability).
		Where("(model_id = ? OR model_id IS NULL)", modelID).
		Order("CASE WHEN model_id IS NULL THEN 1 ELSE 0 END ASC").
		Order("updated_at DESC").
		Limit(1)
	if err := query.Find(&profiles).Error; err != nil {
		return nil, err
	}
	if len(profiles) == 0 {
		return nil, nil
	}
	return &profiles[0], nil
}

func profileFromAsyncTask(asyncTask domain.AsyncTask, provider domain.Provider, model domain.Model, capability domain.Capability) routing.Snapshot {
	if snapshot, ok := routing.FromJSONMap(asyncTask.ProfileSnapshot); ok {
		return completeProfileSnapshot(snapshot, provider, model, capability)
	}
	snapshot, _ := routing.Resolve(routing.ResolveInput{Provider: provider, Model: model, Capability: capability})
	if asyncTask.AdapterID != "" {
		snapshot.AdapterID = asyncTask.AdapterID
	}
	if asyncTask.EndpointFamily != "" {
		snapshot.EndpointFamily = asyncTask.EndpointFamily
	}
	if asyncTask.InvocationMode != "" {
		snapshot.InvocationMode = asyncTask.InvocationMode
	}
	if asyncTask.ProfileSource != "" {
		snapshot.Source = asyncTask.ProfileSource
	}
	return snapshot
}

func completeProfileSnapshot(snapshot routing.Snapshot, provider domain.Provider, model domain.Model, capability domain.Capability) routing.Snapshot {
	resolved, _ := routing.Resolve(routing.ResolveInput{Provider: provider, Model: model, Capability: capability})
	if snapshot.ProviderProtocol == "" {
		snapshot.ProviderProtocol = resolved.ProviderProtocol
	}
	if snapshot.AdapterID == "" {
		snapshot.AdapterID = resolved.AdapterID
	}
	if snapshot.EndpointFamily == "" {
		snapshot.EndpointFamily = resolved.EndpointFamily
	}
	if snapshot.InvocationMode == "" {
		snapshot.InvocationMode = resolved.InvocationMode
	}
	if snapshot.RequestShape == "" {
		snapshot.RequestShape = resolved.RequestShape
	}
	if snapshot.TimeoutMillis <= 0 {
		snapshot.TimeoutMillis = resolved.TimeoutMillis
	}
	if snapshot.Version == "" {
		snapshot.Version = routing.SnapshotVersion
	}
	if snapshot.Source == "" {
		snapshot.Source = resolved.Source
	}
	if snapshot.Confidence == "" {
		snapshot.Confidence = resolved.Confidence
	}
	if len(snapshot.ArtifactPolicy) == 0 {
		snapshot.ArtifactPolicy = resolved.ArtifactPolicy
	}
	if len(snapshot.AsyncPollPolicy) == 0 {
		snapshot.AsyncPollPolicy = resolved.AsyncPollPolicy
	}
	if len(snapshot.Metadata) == 0 {
		snapshot.Metadata = resolved.Metadata
	}
	if snapshot.ID == "" {
		snapshot.ID = resolved.ID
	}
	return snapshot
}

func configMetadataForProfile(provider domain.Provider, profile routing.Snapshot) map[string]any {
	metadata := map[string]any{}
	for key, value := range provider.Metadata {
		metadata[key] = value
	}
	for key, value := range profile.AsyncPollPolicy {
		metadata[key] = value
	}
	if len(profile.ArtifactPolicy) > 0 {
		metadata["artifact_policy"] = profile.ArtifactPolicy
	}
	metadata["profile"] = routing.ToJSONMap(profile)
	return metadata
}

func stringFromJSONMap(value datatypes.JSONMap, keys ...string) string {
	for _, key := range keys {
		if raw, ok := value[key]; ok {
			if text := stringFromAny(raw); text != "" {
				return text
			}
		}
	}
	return ""
}

func stringFromAny(value any) string {
	switch typed := value.(type) {
	case string:
		return strings.TrimSpace(typed)
	case fmt.Stringer:
		return strings.TrimSpace(typed.String())
	default:
		return ""
	}
}

func statusCodePtr(value int) *int {
	if value <= 0 {
		return nil
	}
	return &value
}

func outputSummary(result adapters.InvokeResult) datatypes.JSONMap {
	summary := datatypes.JSONMap{
		"content": result.Content,
		"output":  result.Output,
	}
	if result.StatusCode > 0 {
		summary["status_code"] = result.StatusCode
	}
	return summary
}

func requestMetadataForInvoke(provider domain.Provider, model domain.Model, capability domain.Capability, body map[string]any, profile routing.Snapshot) datatypes.JSONMap {
	return security.RedactMap(map[string]any{
		"provider_id":        provider.ID,
		"base_url":           provider.BaseURL,
		"endpoint":           endpointForProfile(provider.BaseURL, provider.Protocol, capability, profile),
		"model":              model.ExternalID,
		"capability":         capability,
		"request_body":       body,
		"adapter_family":     string(provider.Protocol),
		"adapter_id":         profile.AdapterID,
		"endpoint_family":    profile.EndpointFamily,
		"invocation_mode":    profile.InvocationMode,
		"invocation_profile": routing.ProfileName(profile),
		"profile_source":     profile.Source,
		"profile_snapshot":   routing.ToJSONMap(profile),
	})
}

func adapterUnsupportedReason(provider domain.Provider, model domain.Model, capability domain.Capability, err error) string {
	if err == nil {
		return fmt.Sprintf("%s/%s is not supported by adapter", provider.Protocol, capability)
	}
	if model.AdapterOverride != "" {
		return fmt.Sprintf("adapter override %s does not support %s/%s: %s", model.AdapterOverride, provider.Protocol, capability, security.RedactString(err.Error()))
	}
	return fmt.Sprintf("%s/%s has no registered adapter: %s", provider.Protocol, capability, security.RedactString(err.Error()))
}

func endpointForProfile(baseURL string, protocol domain.ProtocolType, capability domain.Capability, profile routing.Snapshot) string {
	path := ""
	switch profile.EndpointFamily {
	case "chat_completions":
		path = "/chat/completions"
	case "embeddings":
		path = "/embeddings"
	case "images_generations":
		path = "/images/generations"
	case "generate_content":
		path = "/models/{model}:generateContent"
	case "stream_generate_content":
		path = "/models/{model}:streamGenerateContent"
	case "async_media":
		if createPath, ok := profile.AsyncPollPolicy["create_path"].(string); ok && strings.TrimSpace(createPath) != "" {
			path = strings.TrimSpace(createPath)
		}
	}
	if path == "" {
		return compatibleEndpoint(baseURL, protocol, capability)
	}
	if strings.HasPrefix(path, "http://") || strings.HasPrefix(path, "https://") {
		return path
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return strings.TrimRight(baseURL, "/") + ensureLeadingSlash(path)
	}
	basePath := strings.TrimRight(parsed.Path, "/")
	if basePath == "" && profile.EndpointFamily != "async_media" {
		basePath = "/v1"
	}
	parsed.Path = strings.TrimRight(basePath, "/") + ensureLeadingSlash(path)
	return parsed.String()
}

func ensureLeadingSlash(path string) string {
	if strings.HasPrefix(path, "/") {
		return path
	}
	return "/" + path
}

func compatibleEndpoint(baseURL string, protocol domain.ProtocolType, capability domain.Capability) string {
	path := "/chat/completions"
	switch {
	case protocol == domain.ProtocolGeminiNative && capability == domain.CapabilityChatStream:
		path = "/models/{model}:streamGenerateContent"
	case protocol == domain.ProtocolGeminiNative:
		path = "/models/{model}:generateContent"
	case capability == domain.CapabilityEmbedding:
		path = "/embeddings"
	case capability == domain.CapabilityImage:
		path = "/images/generations"
	}
	parsed, err := url.Parse(baseURL)
	if err != nil || parsed.Scheme == "" || parsed.Host == "" {
		return strings.TrimRight(baseURL, "/") + path
	}
	basePath := strings.TrimRight(parsed.Path, "/")
	if basePath == "" {
		basePath = "/v1"
	}
	parsed.Path = strings.TrimRight(basePath, "/") + path
	return parsed.String()
}

func mergeRequestMetadata(base datatypes.JSONMap, overlay datatypes.JSONMap) datatypes.JSONMap {
	merged := datatypes.JSONMap{}
	for key, value := range base {
		merged[key] = value
	}
	if len(overlay) > 0 {
		merged["adapter_raw_request"] = overlay
		if _, ok := merged["endpoint"]; !ok {
			if url, exists := overlay["url"]; exists {
				merged["endpoint"] = url
			}
		}
		if _, ok := merged["request_body"]; !ok {
			if body, exists := overlay["body"]; exists {
				merged["request_body"] = body
			}
		}
	}
	return merged
}

func resultSummaryMap(result adapters.InvokeResult, assertionSummary datatypes.JSONMap) datatypes.JSONMap {
	summary := outputSummary(result)
	summary["assertions"] = assertionSummary
	if metrics := streamMetricsMap(result.StreamMetrics); len(metrics) > 0 {
		summary["stream_metrics"] = metrics
	}
	return summary
}

func assertionEvidence(result adapters.InvokeResult) assertionengine.Evidence {
	return assertionengine.Evidence{
		Content:      result.Content,
		StatusCode:   result.StatusCode,
		Output:       result.Output,
		Response:     result.RawResponse,
		ErrorClass:   string(result.ErrorClass),
		ErrorMessage: result.ErrorMessage,
		Artifacts:    artifactEvidence(result.Artifacts),
		Usage: map[string]any{
			"prompt_tokens":     result.Usage.PromptTokens,
			"completion_tokens": result.Usage.CompletionTokens,
			"total_tokens":      result.Usage.TotalTokens,
			"details":           result.Usage.Details,
		},
		Metadata: map[string]any{
			"headers": result.Headers,
		},
	}
}

func artifactEvidence(refs []adapters.ArtifactRef) []assertionengine.ArtifactEvidence {
	out := make([]assertionengine.ArtifactEvidence, 0, len(refs))
	for _, ref := range refs {
		out = append(out, assertionengine.ArtifactEvidence{
			ID:        ref.ID,
			Kind:      string(ref.Kind),
			MIMEType:  ref.MIMEType,
			Checksum:  ref.Checksum,
			SourceURL: ref.SourceURL,
			ObjectURI: ref.ObjectURI,
			Metadata:  ref.Metadata,
		})
	}
	return out
}

func artifactRefsMap(refs []adapters.ArtifactRef) datatypes.JSONMap {
	if len(refs) == 0 {
		return datatypes.JSONMap{}
	}
	items := make([]any, 0, len(refs))
	for _, ref := range refs {
		items = append(items, map[string]any{
			"id":         ref.ID,
			"kind":       ref.Kind,
			"mime_type":  ref.MIMEType,
			"size_bytes": ref.SizeBytes,
			"checksum":   ref.Checksum,
			"source_url": ref.SourceURL,
			"object_uri": ref.ObjectURI,
			"metadata":   ref.Metadata,
		})
	}
	return datatypes.JSONMap{"artifacts": items}
}

func artifactRefsMapFromArtifacts(artifacts []domain.Artifact) datatypes.JSONMap {
	if len(artifacts) == 0 {
		return datatypes.JSONMap{}
	}
	items := make([]any, 0, len(artifacts))
	for _, artifact := range artifacts {
		items = append(items, map[string]any{
			"id":         fmt.Sprint(artifact.ID),
			"kind":       artifact.Kind,
			"mime_type":  artifact.MimeType,
			"size_bytes": artifact.SizeBytes,
			"checksum":   artifact.Checksum,
			"source_url": artifact.SourceURL,
			"object_uri": artifact.ObjectURI,
			"metadata":   artifact.Metadata,
		})
	}
	return datatypes.JSONMap{"artifacts": items}
}

func streamMetricsMap(metrics adapters.StreamMetrics) datatypes.JSONMap {
	if metrics.EventCount == 0 && !metrics.Interrupted && metrics.PartialContent == "" {
		return datatypes.JSONMap{}
	}
	return datatypes.JSONMap{
		"event_count":     metrics.EventCount,
		"interrupted":     metrics.Interrupted,
		"partial_content": metrics.PartialContent,
	}
}

func hasUsage(usage adapters.Usage) bool {
	return usage.PromptTokens != nil || usage.CompletionTokens != nil || usage.TotalTokens != nil || len(usage.Details) > 0
}

func stringPtrValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func firstNonEmptyString(values ...string) string {
	for _, value := range values {
		if strings.TrimSpace(value) != "" {
			return value
		}
	}
	return ""
}

func isAsyncCapability(protocol domain.ProtocolType, capability domain.Capability) bool {
	switch protocol {
	case domain.ProtocolAsyncMedia:
		switch capability {
		case domain.CapabilityImage, domain.CapabilityAudio, domain.CapabilityVideo, domain.CapabilityAsyncTask:
			return true
		}
	case domain.ProtocolTuziCompatible:
		switch capability {
		case domain.CapabilityVideo, domain.CapabilityAsyncTask:
			return true
		}
	}
	switch capability {
	case domain.CapabilityAudio, domain.CapabilityVideo, domain.CapabilityAsyncTask:
		return true
	default:
		return false
	}
}

func normalizeAsyncStatus(raw string) domain.AsyncTaskStatus {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "created", "submitted", "queued":
		return domain.AsyncTaskCreated
	case "processing", "running", "polling", "pending", "in_progress":
		return domain.AsyncTaskProcessing
	case "completed", "complete", "succeeded", "success", "done", "finished":
		return domain.AsyncTaskCompleted
	case "failed", "error":
		return domain.AsyncTaskFailed
	case "canceled", "cancelled":
		return domain.AsyncTaskCanceled
	case "timed_out", "timeout", "expired":
		return domain.AsyncTaskTimedOut
	default:
		return domain.AsyncTaskProcessing
	}
}

func asyncTaskStatusFromResult(status domain.ResultStatus) domain.AsyncTaskStatus {
	switch status {
	case domain.ResultPassed:
		return domain.AsyncTaskCompleted
	case domain.ResultCanceled:
		return domain.AsyncTaskCanceled
	case domain.ResultTimedOut:
		return domain.AsyncTaskTimedOut
	default:
		return domain.AsyncTaskFailed
	}
}

func nextAsyncPollDelay(pollCount int) time.Duration {
	if pollCount < 1 {
		return defaultPollDelay
	}
	delay := defaultPollDelay
	for i := 1; i < pollCount && delay < time.Minute; i++ {
		delay *= 2
	}
	if delay > time.Minute {
		return time.Minute
	}
	return delay
}

func mergeJSONMaps(base datatypes.JSONMap, next datatypes.JSONMap) datatypes.JSONMap {
	merged := datatypes.JSONMap{}
	for key, value := range base {
		merged[key] = value
	}
	for key, value := range next {
		merged[key] = value
	}
	return merged
}

func asyncOutputSummary(status domain.ResultStatus, metadata datatypes.JSONMap, artifactCount int) datatypes.JSONMap {
	out := datatypes.JSONMap{
		"async":          true,
		"status":         status,
		"artifact_count": artifactCount,
	}
	for key, value := range metadata {
		out[key] = value
	}
	return out
}

func stringSliceFromAny(value any) []string {
	switch typed := value.(type) {
	case []string:
		return typed
	case []any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if item != nil {
				out = append(out, fmt.Sprint(item))
			}
		}
		return out
	case []map[string]any:
		out := make([]string, 0, len(typed))
		for _, item := range typed {
			if raw, ok := item["url"]; ok && raw != nil {
				out = append(out, fmt.Sprint(raw))
			}
		}
		return out
	default:
		return nil
	}
}

func isTerminalJob(status domain.JobStatus) bool {
	switch status {
	case domain.JobPassed, domain.JobFailed, domain.JobSkipped, domain.JobCanceled, domain.JobTimedOut:
		return true
	default:
		return false
	}
}

func terminalJobStatuses() []domain.JobStatus {
	return []domain.JobStatus{
		domain.JobPassed,
		domain.JobFailed,
		domain.JobSkipped,
		domain.JobCanceled,
		domain.JobTimedOut,
	}
}

func cancelableJobStatuses() []domain.JobStatus {
	return []domain.JobStatus{
		domain.JobPending,
		domain.JobQueued,
		domain.JobRetrying,
		domain.JobPolling,
	}
}

type GormSecretResolver struct {
	DB     *gorm.DB
	Cipher *security.SecretCipher
}

func (r GormSecretResolver) ResolveProviderKey(ctx context.Context, providerKeyID uint64) (string, error) {
	if r.DB == nil {
		return "", errors.New("database is required")
	}
	if r.Cipher == nil {
		return "", errors.New("secret cipher is required")
	}
	var key domain.ProviderKey
	if err := r.DB.WithContext(ctx).First(&key, providerKeyID).Error; err != nil {
		return "", err
	}
	aad := []byte(fmt.Sprintf("provider:%d", key.ProviderID))
	return r.Cipher.Decrypt(security.EncryptedSecret{Nonce: key.KeyNonce, Ciphertext: key.KeyCiphertext}, aad)
}

type AsynqKeyCheckEnqueuer struct {
	Client *asynq.Client
}

func (e AsynqKeyCheckEnqueuer) EnqueueKeyCheck(ctx context.Context, providerID uint64, providerKeyID uint64) error {
	if e.Client == nil {
		return fmt.Errorf("asynq client is nil")
	}
	task, err := NewKeyCheckTask(KeyCheckPayload{ProviderID: providerID, ProviderKeyID: providerKeyID})
	if err != nil {
		return err
	}
	_, err = e.Client.EnqueueContext(ctx, task, asynq.Queue(QueueCritical))
	return err
}

type AsynqModelProbeEnqueuer struct {
	Client *asynq.Client
}

func (e AsynqModelProbeEnqueuer) EnqueueModelProbe(ctx context.Context, modelID uint64, providerKeyID *uint64, capability domain.Capability, requestID string) error {
	if e.Client == nil {
		return fmt.Errorf("asynq client is nil")
	}
	payload := ModelProbePayload{ModelID: modelID, Capability: string(capability), RequestID: requestID}
	if providerKeyID != nil {
		payload.ProviderKeyID = *providerKeyID
	}
	task, err := NewModelProbeTask(payload)
	if err != nil {
		return err
	}
	_, err = e.Client.EnqueueContext(ctx, task, asynq.Queue(QueueCritical))
	return err
}

type AsynqRunJobEnqueuer struct {
	Client *asynq.Client
}

func (e AsynqRunJobEnqueuer) EnqueueRunJob(ctx context.Context, runID uint64, jobID uint64, queue string) error {
	if e.Client == nil {
		return fmt.Errorf("asynq client is nil")
	}
	if queue == "" {
		queue = QueueDefault
	}
	task, err := NewRunJobTask(RunJobPayload{RunID: runID, JobID: jobID, Queue: queue})
	if err != nil {
		return err
	}
	_, err = e.Client.EnqueueContext(ctx, task, asynq.Queue(queue))
	return err
}

func (e AsynqRunJobEnqueuer) RequeueRunJob(ctx context.Context, runID uint64, jobID uint64, queue string, delay time.Duration) error {
	if e.Client == nil {
		return fmt.Errorf("asynq client is nil")
	}
	if queue == "" {
		queue = QueueDefault
	}
	if delay <= 0 {
		delay = time.Minute
	}
	task, err := NewRunJobTask(RunJobPayload{RunID: runID, JobID: jobID, Queue: queue})
	if err != nil {
		return err
	}
	_, err = e.Client.EnqueueContext(ctx, task, asynq.Queue(queue), asynq.ProcessIn(delay))
	return err
}

func (e AsynqRunJobEnqueuer) RequeuePollAsync(ctx context.Context, payload PollAsyncPayload, delay time.Duration) error {
	if e.Client == nil {
		return fmt.Errorf("asynq client is nil")
	}
	if delay < 0 {
		delay = 0
	}
	task, err := NewPollAsyncTask(payload)
	if err != nil {
		return err
	}
	_, err = e.Client.EnqueueContext(ctx, task, asynq.Queue(QueuePoll), asynq.ProcessIn(delay))
	return err
}

type AsynqExportEnqueuer struct {
	Client *asynq.Client
}

func (e AsynqExportEnqueuer) EnqueueExport(ctx context.Context, exportID uint64, requestID string) error {
	if e.Client == nil {
		return fmt.Errorf("asynq client is nil")
	}
	task, err := NewExportTask(ExportPayload{ExportID: exportID, RequestID: requestID})
	if err != nil {
		return err
	}
	_, err = e.Client.EnqueueContext(ctx, task, asynq.Queue(QueueExport))
	return err
}
