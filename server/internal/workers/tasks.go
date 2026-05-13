package workers

import (
	"encoding/json"
	"fmt"

	"github.com/hibiken/asynq"
)

const (
	QueueCritical = "critical"
	QueueDefault  = "default"
	QueueMedia    = "media"
	QueuePoll     = "poll"
	QueueExport   = "export"

	TaskKeyCheck     = "provider.key_check"
	TaskRunJob       = "run.job.execute"
	TaskPollAsync    = "async.poll"
	TaskExportReport = "export.report"
	TaskModelProbe   = "model.probe"
)

type KeyCheckPayload struct {
	ProviderID    uint64 `json:"provider_id"`
	ProviderKeyID uint64 `json:"provider_key_id"`
	RequestID     string `json:"request_id,omitempty"`
}

type RunJobPayload struct {
	RunID   uint64 `json:"run_id"`
	JobID   uint64 `json:"job_id"`
	Attempt int    `json:"attempt,omitempty"`
	Queue   string `json:"queue,omitempty"`
}

type PollAsyncPayload struct {
	RunID       uint64 `json:"run_id"`
	JobID       uint64 `json:"job_id"`
	AttemptID   uint64 `json:"attempt_id"`
	AsyncTaskID uint64 `json:"async_task_id,omitempty"`
}

type ExportPayload struct {
	ExportID  uint64 `json:"export_id"`
	RequestID string `json:"request_id,omitempty"`
}

type ModelProbePayload struct {
	ModelID       uint64 `json:"model_id"`
	ProviderKeyID uint64 `json:"provider_key_id,omitempty"`
	Capability    string `json:"capability"`
	RequestID     string `json:"request_id,omitempty"`
}

func NewKeyCheckTask(payload KeyCheckPayload) (*asynq.Task, error) {
	return newJSONTask(TaskKeyCheck, payload)
}

func NewRunJobTask(payload RunJobPayload) (*asynq.Task, error) {
	return newJSONTask(TaskRunJob, payload)
}

func NewPollAsyncTask(payload PollAsyncPayload) (*asynq.Task, error) {
	return newJSONTask(TaskPollAsync, payload)
}

func NewExportTask(payload ExportPayload) (*asynq.Task, error) {
	return newJSONTask(TaskExportReport, payload)
}

func NewModelProbeTask(payload ModelProbePayload) (*asynq.Task, error) {
	return newJSONTask(TaskModelProbe, payload)
}

func DecodePayload[T any](task *asynq.Task) (T, error) {
	var payload T
	if task == nil {
		return payload, fmt.Errorf("task is nil")
	}
	if err := json.Unmarshal(task.Payload(), &payload); err != nil {
		return payload, err
	}
	return payload, nil
}

func newJSONTask(taskType string, payload any) (*asynq.Task, error) {
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	return asynq.NewTask(taskType, body), nil
}
