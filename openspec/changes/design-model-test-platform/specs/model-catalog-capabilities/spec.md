## ADDED Requirements

### Requirement: Model Discovery
The system SHALL discover provider models through adapter-supported list-model operations and persist normalized model records.

#### Scenario: List models succeeds
- **WHEN** a provider adapter returns a model list
- **THEN** the system SHALL upsert model records with provider ID, external model ID, display name, owner, discovery source, and discovered timestamp

#### Scenario: List models unsupported
- **WHEN** a provider adapter does not support model listing
- **THEN** the system SHALL allow manual model definitions and mark discovery source as manual

#### Scenario: Model disappears
- **WHEN** a previously discovered model is absent in a later successful discovery run
- **THEN** the system SHALL mark the model as stale rather than deleting historical records

### Requirement: Model Grouping Metadata
The system SHALL maintain normalized grouping metadata for bulk model selection, including upstream vendor, brand, series or family, modality, aliases, and tags.

#### Scenario: Discover grouping metadata
- **WHEN** discovery returns a model ID that matches known provider or naming rules
- **THEN** the system SHALL populate vendor, brand, series or family, modality, and aliases with confidence metadata

#### Scenario: Manual grouping override
- **WHEN** an operator edits vendor, brand, series, alias, or modality metadata
- **THEN** the system SHALL store the override and preserve the previous inferred values in history

#### Scenario: Filter by brand and series
- **WHEN** the catalog API receives brand and series filters
- **THEN** it SHALL return matching models across providers without requiring exact model IDs

#### Scenario: Unknown grouping
- **WHEN** a model cannot be confidently grouped
- **THEN** the system SHALL keep the raw model ID available and mark grouping confidence as unknown instead of hiding the model

### Requirement: Capability Registry
The system SHALL maintain a normalized capability registry for each provider model, including capability name, source, confidence, probe status, and details JSON.

#### Scenario: Seed capability from preset
- **WHEN** a model belongs to a known provider family
- **THEN** the system SHALL seed likely capabilities from provider presets with source `declared`

#### Scenario: Infer capability from model name
- **WHEN** a model ID matches a configured capability heuristic
- **THEN** the system SHALL create a capability entry with source `heuristic`

#### Scenario: Manual capability override
- **WHEN** an operator manually overrides a capability
- **THEN** the system SHALL store source `manual` and preserve the previous probe evidence in history

### Requirement: Model Call Profile Catalog
The system SHALL maintain call profile metadata that describes how a provider model should be invoked for each supported capability.

#### Scenario: Create profile from provider preset
- **WHEN** a model capability is seeded from a provider preset
- **THEN** the system SHALL create or update a call profile with provider protocol, endpoint family, invocation mode, adapter ID, request shape, timeout, streaming support, async poll policy, artifact policy, source, and confidence

#### Scenario: Profile from capability probe
- **WHEN** an active probe succeeds through a specific adapter and endpoint family
- **THEN** the system SHALL raise profile confidence and record the adapter, endpoint family, invocation mode, and evidence reference

#### Scenario: Profile override
- **WHEN** an operator sets a model-level profile override
- **THEN** future candidate previews SHALL prefer that override over provider preset, heuristic, and adapter default routes

#### Scenario: Profile conflict
- **WHEN** multiple profiles match the same model, capability, and invocation mode
- **THEN** the system SHALL resolve by source precedence, confidence, and specificity while preserving non-selected profiles for audit

#### Scenario: Profile unavailable
- **WHEN** a capability exists but no profile can route it
- **THEN** the catalog SHALL expose the capability as not routable for suite preview and SHALL not mark it as probed

### Requirement: Active Capability Probing
The system SHALL verify important model capabilities by running safe probe test cases against selected provider keys.

#### Scenario: Probe succeeds
- **WHEN** a capability probe returns a valid response that satisfies its assertions
- **THEN** the system SHALL mark the capability as `probed` with passing status and evidence reference

#### Scenario: Probe unsupported
- **WHEN** a capability probe fails with unsupported parameter or unsupported endpoint errors
- **THEN** the system SHALL mark the capability as failed with error class `CAPABILITY_UNSUPPORTED`

#### Scenario: Probe unavailable
- **WHEN** a capability probe fails because the model is not accessible to the selected key
- **THEN** the system SHALL update key-model availability and preserve the model-level capability uncertainty

### Requirement: Capability Matrix
The system SHALL expose a capability matrix across providers, keys, models, and capabilities for UI display and export.

#### Scenario: View capability matrix
- **WHEN** the UI requests the capability matrix
- **THEN** the API SHALL return rows keyed by provider, model, vendor, brand, series, capability, source, confidence, probe status, routability, selected profile, last probed time, and key availability summary

#### Scenario: Filter by capability
- **WHEN** an operator filters the matrix by a capability
- **THEN** the system SHALL return only models with matching declared, inferred, probed, or manually enabled capability states

#### Scenario: Filter by routable profile
- **WHEN** an operator filters the matrix by invocation mode or routability
- **THEN** the system SHALL return only capabilities with matching model call profiles

### Requirement: Discovery History
The system SHALL retain discovery run history, including provider, key used, adapter, started time, finished time, status, count of discovered models, and error evidence.

#### Scenario: Discovery fails
- **WHEN** a discovery operation fails
- **THEN** the system SHALL record the failed run, classify the error, and leave the previous catalog usable

#### Scenario: Compare discovery runs
- **WHEN** an operator opens discovery history
- **THEN** the system SHALL show added, removed, changed, and stale model counts for each run where available
