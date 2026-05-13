## ADDED Requirements

### Requirement: Provider Configuration
The system SHALL allow operators to create, update, list, disable, and delete provider configurations with protocol type, display name, base URL, timeout, proxy, rate limit policy, metadata, and health status.

#### Scenario: Create provider
- **WHEN** an operator submits a valid provider configuration
- **THEN** the system SHALL persist the provider and mark it as pending health check

#### Scenario: Reject invalid base URL
- **WHEN** an operator submits a provider with an invalid or unsupported base URL
- **THEN** the system SHALL reject the provider and return field-level validation errors

#### Scenario: Disable provider
- **WHEN** an operator disables a provider
- **THEN** the scheduler SHALL stop creating new jobs for that provider while preserving historical results

### Requirement: API Key Storage
The system SHALL store API keys encrypted at rest and SHALL never return plaintext key values after creation.

#### Scenario: Add API key
- **WHEN** an operator adds a key for a provider
- **THEN** the system SHALL encrypt the key, store only redacted display metadata, and schedule a key check job

#### Scenario: List API keys
- **WHEN** the UI requests keys for a provider
- **THEN** the system SHALL return key ID, name, prefix or suffix, labels, status, and last check data without plaintext secret material

#### Scenario: Rotate API key
- **WHEN** an operator replaces an existing key value
- **THEN** the system SHALL encrypt the new value, invalidate cached key health, and schedule a fresh key check

### Requirement: Key Capability And Balance Checks
The system SHALL support provider-specific key checks for balance, quota, permission state, reachable base URL, and available model evidence where the provider supports those checks.

#### Scenario: Provider has key metadata endpoint
- **WHEN** a provider adapter supports a key metadata endpoint
- **THEN** the key check SHALL call that endpoint and store normalized balance, quota, and permission fields

#### Scenario: Provider lacks key metadata endpoint
- **WHEN** a provider adapter lacks a key metadata endpoint
- **THEN** the key check SHALL run a low-cost health probe and store the limitation as part of the check evidence

#### Scenario: Key authentication fails
- **WHEN** a key check receives an authentication or authorization failure
- **THEN** the system SHALL classify the key as unhealthy with error class `CONFIG_AUTH`

### Requirement: Key-To-Model Availability
The system SHALL track model availability per provider key because different keys on the same base may have different permissions or quotas.

#### Scenario: Discovery with multiple keys
- **WHEN** model discovery runs for a provider with multiple active keys
- **THEN** the system SHALL record which keys can access each discovered model

#### Scenario: Key cannot access a listed model
- **WHEN** a model is listed by a provider but a probe with a specific key fails with permission or model unavailable errors
- **THEN** the system SHALL mark that key-model pair as unavailable without deleting the model from the provider catalog

### Requirement: Provider Rate And Budget Policies
The system SHALL allow rate and budget policies at provider and key level, including maximum concurrency, requests per minute, tokens per minute, media task concurrency, and optional budget ceilings.

#### Scenario: Apply provider rate policy
- **WHEN** the scheduler creates jobs for a provider
- **THEN** workers SHALL enforce the provider and key rate policies before invoking upstream APIs

#### Scenario: Budget exhausted
- **WHEN** a run would exceed a configured key or suite budget
- **THEN** the system SHALL pause or skip remaining jobs according to the budget policy and record the reason

### Requirement: Audit Provider And Key Operations
The system SHALL record audit logs for provider and key creation, updates, disabling, deletion, rotation, and manual health override.

#### Scenario: Operator edits provider
- **WHEN** an operator changes provider configuration
- **THEN** the system SHALL create an audit entry with actor, entity, action, timestamp, and redacted diff summary

#### Scenario: Operator rotates key
- **WHEN** an operator rotates a key
- **THEN** the audit log SHALL record that rotation occurred without storing the old or new plaintext key
