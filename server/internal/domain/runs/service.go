package runs

import (
	"context"
	"fmt"
	"time"

	"gorm.io/datatypes"
	"gorm.io/gorm"

	"model-test-platform/server/internal/domain"
)

type JobEnqueuer interface {
	EnqueueRunJob(ctx context.Context, runID uint64, jobID uint64, queue string) error
}

type Progress struct {
	Run           domain.Run
	TotalJobs     int
	QueuedJobs    int
	RunningJobs   int
	PollingJobs   int
	PassedJobs    int
	FailedJobs    int
	SkippedJobs   int
	CanceledJobs  int
	TimedOutJobs  int
	CompletedJobs int
	ProgressPct   int
}

type Service struct {
	db       *gorm.DB
	enqueuer JobEnqueuer
	now      func() time.Time
}

func NewService(db *gorm.DB, enqueuer JobEnqueuer) *Service {
	return &Service{db: db, enqueuer: enqueuer, now: time.Now}
}

type CreateRunInput struct {
	SuiteID        uint64
	SuiteVersionID uint64
	Name           string
	InitiatedBy    string
	RequestID      string
	Selectors      map[string]any
	BudgetPolicy   map[string]any
	Targets        []JobTarget
}

type JobTarget struct {
	TestCaseID        uint64
	TestCaseVersionID uint64
	ProviderID        uint64
	ProviderKeyID     uint64
	ModelID           uint64
	Capability        domain.Capability
	Queue             string
	Priority          int
	TargetCandidateID *uint64
	AdapterID         string
	EndpointFamily    string
	InvocationMode    domain.InvocationMode
	ProfileSource     string
	ProfileSnapshot   map[string]any
	ExecutionHints    map[string]any
}

func (s *Service) CreateRun(ctx context.Context, input CreateRunInput) (*domain.Run, []domain.Job, error) {
	if len(input.Targets) == 0 {
		return nil, nil, fmt.Errorf("run target set is empty")
	}
	queueNow := s.now()
	run := &domain.Run{
		SuiteID:        input.SuiteID,
		SuiteVersionID: input.SuiteVersionID,
		Name:           input.Name,
		Status:         domain.RunPending,
		InitiatedBy:    input.InitiatedBy,
		RequestID:      input.RequestID,
		Selectors:      datatypes.JSONMap(input.Selectors),
		BudgetPolicy:   datatypes.JSONMap(input.BudgetPolicy),
		TotalJobs:      len(input.Targets),
		QueuedJobs:     len(input.Targets),
	}
	jobs := make([]domain.Job, 0, len(input.Targets))
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.Create(run).Error; err != nil {
			return err
		}
		for idx, target := range input.Targets {
			queue := target.Queue
			if queue == "" {
				queue = "default"
			}
			job := domain.Job{
				RunID:             run.ID,
				SuiteID:           input.SuiteID,
				SuiteVersionID:    input.SuiteVersionID,
				TestCaseID:        target.TestCaseID,
				TestCaseVersionID: target.TestCaseVersionID,
				ProviderID:        target.ProviderID,
				ProviderKeyID:     target.ProviderKeyID,
				ModelID:           target.ModelID,
				Capability:        target.Capability,
				Status:            domain.JobQueued,
				Priority:          target.Priority,
				Queue:             queue,
				IdempotencyKey:    fmt.Sprintf("run:%d:%d", run.ID, idx+1),
				TargetCandidateID: target.TargetCandidateID,
				AdapterID:         target.AdapterID,
				EndpointFamily:    target.EndpointFamily,
				InvocationMode:    target.InvocationMode,
				ProfileSource:     target.ProfileSource,
				ProfileSnapshot:   datatypes.JSONMap(target.ProfileSnapshot),
				ExecutionHints:    datatypes.JSONMap(target.ExecutionHints),
				QueuedAt:          &queueNow,
			}
			if err := tx.Create(&job).Error; err != nil {
				return err
			}
			jobs = append(jobs, job)
		}
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	if s.enqueuer != nil {
		for _, job := range jobs {
			if err := s.enqueuer.EnqueueRunJob(ctx, run.ID, job.ID, job.Queue); err != nil {
				return run, jobs, err
			}
		}
	}
	return run, jobs, nil
}

func (s *Service) CancelRun(ctx context.Context, runID uint64, actor string, requestID string) (*domain.Run, error) {
	now := s.now().UTC()
	var run domain.Run
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&run, runID).Error; err != nil {
			return err
		}
		if isTerminalRun(run.Status) {
			return nil
		}
		if err := tx.Model(&domain.Job{}).
			Where("run_id = ? AND status IN ?", runID, cancelableJobStatuses()).
			Updates(map[string]any{
				"status":        domain.JobCanceled,
				"policy_reason": controlReason("run canceled", actor, requestID),
				"finished_at":   &now,
			}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Run{}).Where("id = ?", runID).Updates(map[string]any{
			"status":      domain.RunCanceled,
			"finished_at": &now,
		}).Error; err != nil {
			return err
		}
		return s.recomputeProgress(tx, runID, now, true)
	})
	if err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).First(&run, runID).Error; err != nil {
		return nil, err
	}
	return &run, nil
}

func (s *Service) PauseRun(ctx context.Context, runID uint64, actor string, requestID string) (*domain.Run, error) {
	now := s.now().UTC()
	var run domain.Run
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&run, runID).Error; err != nil {
			return err
		}
		if isTerminalRun(run.Status) {
			return nil
		}
		if err := tx.Model(&domain.Run{}).Where("id = ?", runID).Updates(map[string]any{
			"status": domain.RunPaused,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).
			Where("run_id = ? AND status IN ?", runID, resumableJobStatuses()).
			Updates(map[string]any{"policy_reason": controlReason("run paused", actor, requestID)}).Error; err != nil {
			return err
		}
		return s.recomputeProgress(tx, runID, now, true)
	})
	if err != nil {
		return nil, err
	}
	if err := s.db.WithContext(ctx).First(&run, runID).Error; err != nil {
		return nil, err
	}
	return &run, nil
}

func (s *Service) ResumeRun(ctx context.Context, runID uint64, actor string, requestID string) (*domain.Run, error) {
	now := s.now().UTC()
	var run domain.Run
	var jobs []domain.Job
	err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		if err := tx.First(&run, runID).Error; err != nil {
			return err
		}
		if isTerminalRun(run.Status) {
			return nil
		}
		if err := tx.Model(&domain.Run{}).Where("id = ?", runID).Updates(map[string]any{
			"status":      domain.RunRunning,
			"finished_at": nil,
		}).Error; err != nil {
			return err
		}
		if err := tx.Model(&domain.Job{}).
			Where("run_id = ? AND status IN ?", runID, resumableJobStatuses()).
			Updates(map[string]any{"policy_reason": controlReason("run resumed", actor, requestID)}).Error; err != nil {
			return err
		}
		if err := tx.Where("run_id = ? AND status IN ?", runID, resumableJobStatuses()).Find(&jobs).Error; err != nil {
			return err
		}
		return s.recomputeProgress(tx, runID, now, true)
	})
	if err != nil {
		return nil, err
	}
	if s.enqueuer != nil {
		for _, job := range jobs {
			if err := s.enqueuer.EnqueueRunJob(ctx, runID, job.ID, job.Queue); err != nil {
				return nil, err
			}
		}
	}
	if err := s.db.WithContext(ctx).First(&run, runID).Error; err != nil {
		return nil, err
	}
	return &run, nil
}

func (s *Service) GetProgress(ctx context.Context, runID uint64) (Progress, error) {
	var run domain.Run
	if err := s.db.WithContext(ctx).First(&run, runID).Error; err != nil {
		return Progress{}, err
	}
	progress := progressFromRun(run)
	return progress, nil
}

func (s *Service) RepairProgress(ctx context.Context, runID uint64) (Progress, error) {
	now := s.now().UTC()
	if err := s.db.WithContext(ctx).Transaction(func(tx *gorm.DB) error {
		return s.recomputeProgress(tx, runID, now, false)
	}); err != nil {
		return Progress{}, err
	}
	return s.GetProgress(ctx, runID)
}

func (s *Service) recomputeProgress(tx *gorm.DB, runID uint64, now time.Time, preserveControlStatus bool) error {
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
	terminal := *counts[domain.JobPassed] + *counts[domain.JobFailed] + *counts[domain.JobSkipped] + *counts[domain.JobCanceled] + *counts[domain.JobTimedOut]
	status := run.Status
	finishedAt := run.FinishedAt
	if total > 0 && terminal == total {
		finishedAt = &now
		if run.Status == domain.RunCanceled {
			status = domain.RunCanceled
		} else {
			status = domain.RunFinished
		}
	} else if !preserveControlStatus {
		finishedAt = nil
		switch run.Status {
		case domain.RunCanceled, domain.RunPaused:
			status = run.Status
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

func progressFromRun(run domain.Run) Progress {
	completed := run.PassedJobs + run.FailedJobs + run.SkippedJobs + run.CanceledJobs + run.TimedOutJobs
	progressPct := 0
	if run.TotalJobs > 0 {
		progressPct = completed * 100 / run.TotalJobs
	}
	return Progress{
		Run:           run,
		TotalJobs:     run.TotalJobs,
		QueuedJobs:    run.QueuedJobs,
		RunningJobs:   run.RunningJobs,
		PollingJobs:   run.PollingJobs,
		PassedJobs:    run.PassedJobs,
		FailedJobs:    run.FailedJobs,
		SkippedJobs:   run.SkippedJobs,
		CanceledJobs:  run.CanceledJobs,
		TimedOutJobs:  run.TimedOutJobs,
		CompletedJobs: completed,
		ProgressPct:   progressPct,
	}
}

func isTerminalRun(status domain.RunStatus) bool {
	switch status {
	case domain.RunFinished, domain.RunCanceled, domain.RunFailed:
		return true
	default:
		return false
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

func resumableJobStatuses() []domain.JobStatus {
	return []domain.JobStatus{
		domain.JobPending,
		domain.JobQueued,
		domain.JobRetrying,
		domain.JobPolling,
	}
}

func controlReason(action string, actor string, requestID string) string {
	if actor == "" && requestID == "" {
		return action
	}
	return fmt.Sprintf("%s by %s request %s", action, actor, requestID)
}
