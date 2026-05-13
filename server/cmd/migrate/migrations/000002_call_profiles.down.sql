ALTER TABLE results
  DROP KEY idx_results_profile_source,
  DROP KEY idx_results_invocation_mode,
  DROP KEY idx_results_endpoint_family,
  DROP KEY idx_results_adapter_id,
  DROP KEY idx_results_target_candidate_id,
  DROP COLUMN profile_snapshot,
  DROP COLUMN profile_source,
  DROP COLUMN invocation_mode,
  DROP COLUMN endpoint_family,
  DROP COLUMN adapter_id,
  DROP COLUMN target_candidate_id;

ALTER TABLE async_tasks
  DROP KEY idx_async_tasks_profile_source,
  DROP KEY idx_async_tasks_invocation_mode,
  DROP KEY idx_async_tasks_endpoint_family,
  DROP COLUMN profile_snapshot,
  DROP COLUMN profile_source,
  DROP COLUMN invocation_mode,
  DROP COLUMN endpoint_family;

ALTER TABLE attempts
  DROP KEY idx_attempts_profile_source,
  DROP KEY idx_attempts_invocation_mode,
  DROP KEY idx_attempts_endpoint_family,
  DROP COLUMN profile_snapshot,
  DROP COLUMN profile_source,
  DROP COLUMN invocation_mode,
  DROP COLUMN endpoint_family;

ALTER TABLE jobs
  DROP KEY idx_jobs_profile_source,
  DROP KEY idx_jobs_invocation_mode,
  DROP KEY idx_jobs_endpoint_family,
  DROP KEY idx_jobs_adapter_id,
  DROP KEY idx_jobs_target_candidate_id,
  DROP COLUMN profile_snapshot,
  DROP COLUMN profile_source,
  DROP COLUMN invocation_mode,
  DROP COLUMN endpoint_family,
  DROP COLUMN adapter_id,
  DROP COLUMN target_candidate_id;

DROP TABLE IF EXISTS model_call_profiles;
