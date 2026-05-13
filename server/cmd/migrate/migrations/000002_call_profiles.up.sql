CREATE TABLE IF NOT EXISTS model_call_profiles (
  id BIGINT UNSIGNED AUTO_INCREMENT PRIMARY KEY,
  provider_id BIGINT UNSIGNED NOT NULL,
  model_id BIGINT UNSIGNED NULL,
  capability VARCHAR(96) NOT NULL,
  provider_protocol VARCHAR(64) NOT NULL,
  adapter_id VARCHAR(96) NOT NULL,
  endpoint_family VARCHAR(128) NOT NULL,
  invocation_mode VARCHAR(32) NOT NULL,
  request_shape VARCHAR(128) NOT NULL,
  timeout_millis INT NOT NULL DEFAULT 0,
  stream_supported BOOLEAN NOT NULL DEFAULT FALSE,
  async_poll_policy JSON NULL,
  artifact_policy JSON NULL,
  rate_policy_hints JSON NULL,
  override_source VARCHAR(64) NOT NULL DEFAULT 'heuristic',
  confidence VARCHAR(32) NOT NULL DEFAULT 'medium',
  metadata JSON NULL,
  created_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3),
  updated_at DATETIME(3) NOT NULL DEFAULT CURRENT_TIMESTAMP(3) ON UPDATE CURRENT_TIMESTAMP(3),
  deleted_at DATETIME(3) NULL,
  UNIQUE KEY idx_model_call_profile_route (provider_id, model_id, capability, invocation_mode),
  KEY idx_model_call_profiles_provider_id (provider_id),
  KEY idx_model_call_profiles_model_id (model_id),
  KEY idx_model_call_profiles_capability (capability),
  KEY idx_model_call_profiles_provider_protocol (provider_protocol),
  KEY idx_model_call_profiles_adapter_id (adapter_id),
  KEY idx_model_call_profiles_endpoint_family (endpoint_family),
  KEY idx_model_call_profiles_invocation_mode (invocation_mode),
  KEY idx_model_call_profiles_override_source (override_source),
  KEY idx_model_call_profiles_confidence (confidence),
  KEY idx_model_call_profiles_deleted_at (deleted_at),
  CONSTRAINT fk_model_call_profiles_provider FOREIGN KEY (provider_id) REFERENCES providers(id) ON DELETE CASCADE ON UPDATE CASCADE,
  CONSTRAINT fk_model_call_profiles_model FOREIGN KEY (model_id) REFERENCES models(id) ON DELETE CASCADE ON UPDATE CASCADE
) ENGINE=InnoDB DEFAULT CHARSET=utf8mb4 COLLATE=utf8mb4_unicode_ci;

ALTER TABLE jobs
  ADD COLUMN target_candidate_id BIGINT UNSIGNED NULL AFTER policy_reason,
  ADD COLUMN adapter_id VARCHAR(96) NOT NULL DEFAULT '' AFTER target_candidate_id,
  ADD COLUMN endpoint_family VARCHAR(128) NOT NULL DEFAULT '' AFTER adapter_id,
  ADD COLUMN invocation_mode VARCHAR(32) NOT NULL DEFAULT '' AFTER endpoint_family,
  ADD COLUMN profile_source VARCHAR(64) NOT NULL DEFAULT '' AFTER invocation_mode,
  ADD COLUMN profile_snapshot JSON NULL AFTER profile_source,
  ADD KEY idx_jobs_target_candidate_id (target_candidate_id),
  ADD KEY idx_jobs_adapter_id (adapter_id),
  ADD KEY idx_jobs_endpoint_family (endpoint_family),
  ADD KEY idx_jobs_invocation_mode (invocation_mode),
  ADD KEY idx_jobs_profile_source (profile_source);

ALTER TABLE attempts
  ADD COLUMN endpoint_family VARCHAR(128) NOT NULL DEFAULT '' AFTER error_message,
  ADD COLUMN invocation_mode VARCHAR(32) NOT NULL DEFAULT '' AFTER endpoint_family,
  ADD COLUMN profile_source VARCHAR(64) NOT NULL DEFAULT '' AFTER invocation_mode,
  ADD COLUMN profile_snapshot JSON NULL AFTER profile_source,
  ADD KEY idx_attempts_endpoint_family (endpoint_family),
  ADD KEY idx_attempts_invocation_mode (invocation_mode),
  ADD KEY idx_attempts_profile_source (profile_source);

ALTER TABLE async_tasks
  ADD COLUMN endpoint_family VARCHAR(128) NOT NULL DEFAULT '' AFTER adapter_id,
  ADD COLUMN invocation_mode VARCHAR(32) NOT NULL DEFAULT '' AFTER endpoint_family,
  ADD COLUMN profile_source VARCHAR(64) NOT NULL DEFAULT '' AFTER invocation_mode,
  ADD COLUMN profile_snapshot JSON NULL AFTER profile_source,
  ADD KEY idx_async_tasks_endpoint_family (endpoint_family),
  ADD KEY idx_async_tasks_invocation_mode (invocation_mode),
  ADD KEY idx_async_tasks_profile_source (profile_source);

ALTER TABLE results
  ADD COLUMN target_candidate_id BIGINT UNSIGNED NULL AFTER error_message,
  ADD COLUMN adapter_id VARCHAR(96) NOT NULL DEFAULT '' AFTER target_candidate_id,
  ADD COLUMN endpoint_family VARCHAR(128) NOT NULL DEFAULT '' AFTER adapter_id,
  ADD COLUMN invocation_mode VARCHAR(32) NOT NULL DEFAULT '' AFTER endpoint_family,
  ADD COLUMN profile_source VARCHAR(64) NOT NULL DEFAULT '' AFTER invocation_mode,
  ADD COLUMN profile_snapshot JSON NULL AFTER profile_source,
  ADD KEY idx_results_target_candidate_id (target_candidate_id),
  ADD KEY idx_results_adapter_id (adapter_id),
  ADD KEY idx_results_endpoint_family (endpoint_family),
  ADD KEY idx_results_invocation_mode (invocation_mode),
  ADD KEY idx_results_profile_source (profile_source);
