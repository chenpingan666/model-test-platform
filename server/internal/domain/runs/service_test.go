package runs

import (
	"context"
	"strings"
	"testing"
	"time"

	"gorm.io/driver/sqlite"
	"gorm.io/gorm"

	"model-test-platform/server/internal/domain"
)

type fakeRunEnqueuer struct {
	jobs []uint64
}

func (f *fakeRunEnqueuer) EnqueueRunJob(_ context.Context, _ uint64, jobID uint64, _ string) error {
	f.jobs = append(f.jobs, jobID)
	return nil
}

func TestCancelRunCancelsQueuedRetryingAndPollingJobs(t *testing.T) {
	db := newRunsTestDB(t)
	service := NewService(db, nil)
	service.now = func() time.Time { return time.Date(2026, 5, 9, 10, 0, 0, 0, time.UTC) }
	run := seedRunWithJobs(t, db, []domain.JobStatus{
		domain.JobQueued,
		domain.JobRetrying,
		domain.JobPolling,
		domain.JobRunning,
		domain.JobPassed,
	})

	updated, err := service.CancelRun(context.Background(), run.ID, "tester", "req-1")
	if err != nil {
		t.Fatalf("CancelRun returned error: %v", err)
	}
	if updated.Status != domain.RunCanceled {
		t.Fatalf("run status = %s, want canceled", updated.Status)
	}
	if updated.CanceledJobs != 3 || updated.RunningJobs != 1 || updated.PassedJobs != 1 || updated.TotalJobs != 5 {
		t.Fatalf("run counts = canceled %d running %d passed %d total %d, want 3/1/1/5", updated.CanceledJobs, updated.RunningJobs, updated.PassedJobs, updated.TotalJobs)
	}

	var jobs []domain.Job
	if err := db.Where("run_id = ?", run.ID).Order("id asc").Find(&jobs).Error; err != nil {
		t.Fatalf("load jobs: %v", err)
	}
	want := []domain.JobStatus{
		domain.JobCanceled,
		domain.JobCanceled,
		domain.JobCanceled,
		domain.JobRunning,
		domain.JobPassed,
	}
	for idx, job := range jobs {
		if job.Status != want[idx] {
			t.Fatalf("job[%d] status = %s, want %s", idx, job.Status, want[idx])
		}
	}
}

func TestPauseAndResumeRunPreserveJobsAndReenqueuePendingWork(t *testing.T) {
	db := newRunsTestDB(t)
	enqueuer := &fakeRunEnqueuer{}
	service := NewService(db, enqueuer)
	run := seedRunWithJobs(t, db, []domain.JobStatus{
		domain.JobQueued,
		domain.JobRetrying,
		domain.JobRunning,
	})

	paused, err := service.PauseRun(context.Background(), run.ID, "tester", "req-pause")
	if err != nil {
		t.Fatalf("PauseRun returned error: %v", err)
	}
	if paused.Status != domain.RunPaused || paused.QueuedJobs != 2 || paused.RunningJobs != 1 {
		t.Fatalf("paused run = status %s queued %d running %d, want paused/2/1", paused.Status, paused.QueuedJobs, paused.RunningJobs)
	}

	resumed, err := service.ResumeRun(context.Background(), run.ID, "tester", "req-resume")
	if err != nil {
		t.Fatalf("ResumeRun returned error: %v", err)
	}
	if resumed.Status != domain.RunRunning || resumed.QueuedJobs != 2 || resumed.RunningJobs != 1 {
		t.Fatalf("resumed run = status %s queued %d running %d, want running/2/1", resumed.Status, resumed.QueuedJobs, resumed.RunningJobs)
	}
	if len(enqueuer.jobs) != 2 {
		t.Fatalf("reenqueued jobs = %v, want 2 jobs", enqueuer.jobs)
	}
}

func TestRepairProgressRecomputesAggregatesAndFinishesCompletedRun(t *testing.T) {
	db := newRunsTestDB(t)
	service := NewService(db, nil)
	service.now = func() time.Time { return time.Date(2026, 5, 9, 11, 0, 0, 0, time.UTC) }
	run := seedRunWithJobs(t, db, []domain.JobStatus{
		domain.JobPassed,
		domain.JobFailed,
		domain.JobSkipped,
		domain.JobTimedOut,
	})
	if err := db.Model(&domain.Run{}).Where("id = ?", run.ID).Updates(map[string]any{
		"status":         domain.RunRunning,
		"total_jobs":     99,
		"queued_jobs":    99,
		"running_jobs":   99,
		"passed_jobs":    0,
		"failed_jobs":    0,
		"skipped_jobs":   0,
		"timed_out_jobs": 0,
	}).Error; err != nil {
		t.Fatalf("dirty run counts: %v", err)
	}

	progress, err := service.RepairProgress(context.Background(), run.ID)
	if err != nil {
		t.Fatalf("RepairProgress returned error: %v", err)
	}
	if progress.Run.Status != domain.RunFinished || progress.TotalJobs != 4 || progress.CompletedJobs != 4 || progress.ProgressPct != 100 {
		t.Fatalf("progress = status %s total %d completed %d pct %d, want finished/4/4/100", progress.Run.Status, progress.TotalJobs, progress.CompletedJobs, progress.ProgressPct)
	}
	if progress.PassedJobs != 1 || progress.FailedJobs != 1 || progress.SkippedJobs != 1 || progress.TimedOutJobs != 1 {
		t.Fatalf("terminal counts = passed %d failed %d skipped %d timed_out %d, want 1/1/1/1", progress.PassedJobs, progress.FailedJobs, progress.SkippedJobs, progress.TimedOutJobs)
	}
}

func TestCreateRunPersistsProfileSnapshotOnJobs(t *testing.T) {
	db := newRunsTestDB(t)
	enqueuer := &fakeRunEnqueuer{}
	service := NewService(db, enqueuer)
	run, jobs, err := service.CreateRun(context.Background(), CreateRunInput{
		SuiteID:        1,
		SuiteVersionID: 1,
		Name:           "profile run",
		Targets: []JobTarget{
			{
				TestCaseID:        10,
				TestCaseVersionID: 11,
				ProviderID:        20,
				ProviderKeyID:     21,
				ModelID:           30,
				Capability:        domain.CapabilityVideo,
				AdapterID:         "generic-async-media",
				EndpointFamily:    "async_media",
				InvocationMode:    domain.InvocationModeAsync,
				ProfileSource:     "heuristic",
				ProfileSnapshot: map[string]any{
					"version":        "profile.v1",
					"adapterId":      "generic-async-media",
					"endpointFamily": "async_media",
					"invocationMode": "async",
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("CreateRun returned error: %v", err)
	}
	if run.TotalJobs != 1 || len(jobs) != 1 || len(enqueuer.jobs) != 1 {
		t.Fatalf("run/jobs/enqueued = %d/%d/%d, want 1/1/1", run.TotalJobs, len(jobs), len(enqueuer.jobs))
	}
	var stored domain.Job
	if err := db.First(&stored, jobs[0].ID).Error; err != nil {
		t.Fatalf("load stored job: %v", err)
	}
	if stored.AdapterID != "generic-async-media" || stored.EndpointFamily != "async_media" || stored.InvocationMode != domain.InvocationModeAsync {
		t.Fatalf("stored profile route = %s/%s/%s", stored.AdapterID, stored.EndpointFamily, stored.InvocationMode)
	}
	if stored.ProfileSnapshot["adapterId"] != "generic-async-media" {
		t.Fatalf("profile snapshot = %#v", stored.ProfileSnapshot)
	}
}

func newRunsTestDB(t *testing.T) *gorm.DB {
	t.Helper()
	name := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	db, err := gorm.Open(sqlite.Open("file:"+name+"?mode=memory&cache=shared"), &gorm.Config{})
	if err != nil {
		t.Fatalf("open sqlite: %v", err)
	}
	if err := db.AutoMigrate(&domain.Run{}, &domain.Job{}); err != nil {
		t.Fatalf("auto migrate: %v", err)
	}
	return db
}

func seedRunWithJobs(t *testing.T, db *gorm.DB, statuses []domain.JobStatus) domain.Run {
	t.Helper()
	run := domain.Run{
		SuiteID:        1,
		SuiteVersionID: 1,
		Name:           t.Name(),
		Status:         domain.RunRunning,
		TotalJobs:      len(statuses),
	}
	if err := db.Create(&run).Error; err != nil {
		t.Fatalf("seed run: %v", err)
	}
	for idx, status := range statuses {
		job := domain.Job{
			RunID:             run.ID,
			SuiteID:           run.SuiteID,
			SuiteVersionID:    run.SuiteVersionID,
			TestCaseID:        uint64(idx + 1),
			TestCaseVersionID: uint64(idx + 1),
			ProviderID:        1,
			ProviderKeyID:     1,
			ModelID:           1,
			Capability:        domain.CapabilityChat,
			Status:            status,
			Queue:             "default",
			IdempotencyKey:    t.Name() + "-" + time.Now().Format("150405.000000000") + "-" + string(rune(idx+'a')),
		}
		if err := db.Create(&job).Error; err != nil {
			t.Fatalf("seed job: %v", err)
		}
	}
	return run
}
