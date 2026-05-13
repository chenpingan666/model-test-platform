package routing

import (
	"fmt"
	"strings"
	"time"

	"gorm.io/datatypes"

	"model-test-platform/server/internal/adapters"
	"model-test-platform/server/internal/domain"
)

const SnapshotVersion = "profile.v1"

type ResolveInput struct {
	Provider      domain.Provider
	Model         domain.Model
	Capability    domain.Capability
	ProfilePreset *domain.ModelCallProfile
	RunOverride   map[string]any
	SuiteOverride map[string]any
	JobOverride   map[string]any
}

type Snapshot struct {
	ID               string                `json:"id,omitempty"`
	Version          string                `json:"version"`
	Source           string                `json:"source"`
	Confidence       string                `json:"confidence"`
	AdapterID        string                `json:"adapterId"`
	ProviderProtocol domain.ProtocolType   `json:"providerProtocol"`
	EndpointFamily   string                `json:"endpointFamily"`
	InvocationMode   domain.InvocationMode `json:"invocationMode"`
	RequestShape     string                `json:"requestShape"`
	TimeoutMillis    int                   `json:"timeoutMillis,omitempty"`
	StreamSupported  bool                  `json:"streamSupported,omitempty"`
	AsyncPollPolicy  map[string]any        `json:"asyncPollPolicy,omitempty"`
	ArtifactPolicy   map[string]any        `json:"artifactPolicy,omitempty"`
	RatePolicyHints  map[string]any        `json:"ratePolicyHints,omitempty"`
	Metadata         map[string]any        `json:"metadata,omitempty"`
}

func Resolve(input ResolveInput) (Snapshot, error) {
	capability := input.Capability
	if capability == "" {
		capability = domain.CapabilityChat
	}
	snapshot := heuristicSnapshot(input.Provider, input.Model, capability)
	if input.ProfilePreset != nil {
		snapshot = mergeSnapshot(snapshot, SnapshotFromModelCallProfile(*input.ProfilePreset))
	}
	applyOverride(&snapshot, input.Provider, capability, input.SuiteOverride, "suite_override")
	applyOverride(&snapshot, input.Provider, capability, input.RunOverride, "run_override")
	applyOverride(&snapshot, input.Provider, capability, input.JobOverride, "job_override")
	if snapshot.ProviderProtocol == "" {
		snapshot.ProviderProtocol = input.Provider.Protocol
	}
	if snapshot.AdapterID == "" {
		snapshot.AdapterID = adapterIDFor(input.Provider.Protocol, input.Model.AdapterOverride)
	}
	if snapshot.EndpointFamily == "" {
		snapshot.EndpointFamily = endpointFamilyFor(snapshot.ProviderProtocol, capability, snapshot.InvocationMode)
	}
	if snapshot.InvocationMode == "" {
		snapshot.InvocationMode = invocationModeFor(snapshot.ProviderProtocol, capability, snapshot.EndpointFamily)
	}
	if snapshot.RequestShape == "" {
		snapshot.RequestShape = requestShapeFor(snapshot.ProviderProtocol, snapshot.EndpointFamily)
	}
	if snapshot.Version == "" {
		snapshot.Version = SnapshotVersion
	}
	if snapshot.Source == "" {
		snapshot.Source = "heuristic"
	}
	if snapshot.Confidence == "" {
		snapshot.Confidence = "medium"
	}
	if snapshot.TimeoutMillis <= 0 {
		snapshot.TimeoutMillis = input.Provider.TimeoutMillis
	}
	if snapshot.TimeoutMillis <= 0 {
		snapshot.TimeoutMillis = 30000
	}
	if snapshot.InvocationMode == domain.InvocationModeStream {
		snapshot.StreamSupported = true
	}
	if snapshot.ArtifactPolicy == nil {
		snapshot.ArtifactPolicy = artifactPolicyFor(capability, snapshot.InvocationMode)
	}
	if snapshot.Metadata == nil {
		snapshot.Metadata = map[string]any{}
	}
	snapshot.Metadata["capability"] = string(capability)
	snapshot.Metadata["profile_name"] = ProfileName(snapshot)
	if snapshot.ID == "" {
		snapshot.ID = fmt.Sprintf("%s:%s:%s", snapshot.AdapterID, capability, snapshot.EndpointFamily)
	}
	return snapshot, nil
}

func SnapshotFromModelCallProfile(profile domain.ModelCallProfile) Snapshot {
	source := strings.TrimSpace(profile.OverrideSource)
	if source == "" {
		source = "provider_preset"
	}
	confidence := strings.TrimSpace(profile.Confidence)
	if confidence == "" {
		confidence = confidenceFor(source)
	}
	metadata := mapValue(profile.Metadata)
	if metadata == nil {
		metadata = map[string]any{}
	}
	metadata["profile_record_id"] = profile.ID
	if profile.ModelID != nil {
		metadata["model_profile_scope"] = "model"
	} else {
		metadata["model_profile_scope"] = "provider"
	}
	snapshot := Snapshot{
		ID:               fmt.Sprintf("model_call_profile:%d", profile.ID),
		Version:          SnapshotVersion,
		Source:           source,
		Confidence:       confidence,
		AdapterID:        strings.TrimSpace(profile.AdapterID),
		ProviderProtocol: profile.ProviderProtocol,
		EndpointFamily:   strings.TrimSpace(profile.EndpointFamily),
		InvocationMode:   profile.InvocationMode,
		RequestShape:     strings.TrimSpace(profile.RequestShape),
		TimeoutMillis:    profile.TimeoutMillis,
		StreamSupported:  profile.StreamSupported,
		AsyncPollPolicy:  mapValue(profile.AsyncPollPolicy),
		ArtifactPolicy:   mapValue(profile.ArtifactPolicy),
		RatePolicyHints:  mapValue(profile.RatePolicyHints),
		Metadata:         metadata,
	}
	return snapshot
}

func FromJSONMap(value datatypes.JSONMap) (Snapshot, bool) {
	if len(value) == 0 {
		return Snapshot{}, false
	}
	snapshot := Snapshot{
		ID:               stringValue(value["id"]),
		Version:          stringValue(value["version"]),
		Source:           stringValue(value["source"]),
		Confidence:       stringValue(value["confidence"]),
		AdapterID:        stringValue(value["adapterId"], value["adapter_id"]),
		ProviderProtocol: domain.ProtocolType(stringValue(value["providerProtocol"], value["provider_protocol"])),
		EndpointFamily:   stringValue(value["endpointFamily"], value["endpoint_family"]),
		InvocationMode:   domain.InvocationMode(stringValue(value["invocationMode"], value["invocation_mode"])),
		RequestShape:     stringValue(value["requestShape"], value["request_shape"]),
		TimeoutMillis:    intValue(value["timeoutMillis"], value["timeout_millis"]),
		StreamSupported:  boolValue(value["streamSupported"], value["stream_supported"]),
		AsyncPollPolicy:  mapValue(value["asyncPollPolicy"], value["async_poll_policy"]),
		ArtifactPolicy:   mapValue(value["artifactPolicy"], value["artifact_policy"]),
		RatePolicyHints:  mapValue(value["ratePolicyHints"], value["rate_policy_hints"]),
		Metadata:         mapValue(value["metadata"]),
	}
	if snapshot.Version == "" && snapshot.AdapterID == "" && snapshot.EndpointFamily == "" && snapshot.InvocationMode == "" {
		return Snapshot{}, false
	}
	return snapshot, true
}

func ToJSONMap(snapshot Snapshot) datatypes.JSONMap {
	out := datatypes.JSONMap{
		"id":               snapshot.ID,
		"version":          snapshot.Version,
		"source":           snapshot.Source,
		"confidence":       snapshot.Confidence,
		"adapterId":        snapshot.AdapterID,
		"providerProtocol": string(snapshot.ProviderProtocol),
		"endpointFamily":   snapshot.EndpointFamily,
		"invocationMode":   string(snapshot.InvocationMode),
		"requestShape":     snapshot.RequestShape,
		"timeoutMillis":    snapshot.TimeoutMillis,
		"streamSupported":  snapshot.StreamSupported,
	}
	if len(snapshot.AsyncPollPolicy) > 0 {
		out["asyncPollPolicy"] = snapshot.AsyncPollPolicy
	}
	if len(snapshot.ArtifactPolicy) > 0 {
		out["artifactPolicy"] = snapshot.ArtifactPolicy
	}
	if len(snapshot.RatePolicyHints) > 0 {
		out["ratePolicyHints"] = snapshot.RatePolicyHints
	}
	if len(snapshot.Metadata) > 0 {
		out["metadata"] = snapshot.Metadata
	}
	return out
}

func ToAdapterProfile(snapshot Snapshot) *adapters.CallProfile {
	timeout := time.Duration(snapshot.TimeoutMillis) * time.Millisecond
	return &adapters.CallProfile{
		ID:               snapshot.ID,
		Version:          snapshot.Version,
		Source:           snapshot.Source,
		Confidence:       snapshot.Confidence,
		AdapterID:        snapshot.AdapterID,
		ProviderProtocol: snapshot.ProviderProtocol,
		EndpointFamily:   snapshot.EndpointFamily,
		InvocationMode:   snapshot.InvocationMode,
		RequestShape:     snapshot.RequestShape,
		Timeout:          timeout,
		StreamSupported:  snapshot.StreamSupported,
		AsyncPollPolicy:  copyMap(snapshot.AsyncPollPolicy),
		ArtifactPolicy:   copyMap(snapshot.ArtifactPolicy),
		RatePolicyHints:  copyMap(snapshot.RatePolicyHints),
		Metadata:         copyMap(snapshot.Metadata),
	}
}

func ProfileName(snapshot Snapshot) string {
	switch snapshot.ProviderProtocol {
	case domain.ProtocolGeminiNative:
		if snapshot.InvocationMode == domain.InvocationModeStream {
			return "gemini.stream_generate_content"
		}
		return "gemini.generate_content"
	case domain.ProtocolAsyncMedia:
		return "generic.async_media"
	case domain.ProtocolTuziCompatible:
		if snapshot.InvocationMode == domain.InvocationModeAsync {
			return "tuzi.async_media"
		}
	}
	switch snapshot.EndpointFamily {
	case "chat_completions":
		if snapshot.InvocationMode == domain.InvocationModeStream {
			return "openai.chat_completions.stream"
		}
		return "openai.chat_completions"
	case "embeddings":
		return "openai.embeddings"
	case "images_generations":
		return "openai.images_generations"
	case "async_media":
		return "generic.async_media"
	default:
		if snapshot.EndpointFamily != "" {
			return string(snapshot.ProviderProtocol) + "." + snapshot.EndpointFamily
		}
		return string(snapshot.ProviderProtocol)
	}
}

func heuristicSnapshot(provider domain.Provider, model domain.Model, capability domain.Capability) Snapshot {
	protocol := provider.Protocol
	source := "heuristic"
	if raw := stringFromMap(model.Metadata, "invocation_profile"); raw != "" {
		source = "model_override"
		snapshot := snapshotFromProfileName(raw, protocol, capability)
		snapshot.Source = source
		snapshot.Metadata = map[string]any{"profile_name": raw}
		if model.AdapterOverride != "" {
			snapshot.AdapterID = strings.TrimSpace(model.AdapterOverride)
		}
		return snapshot
	}
	mode := invocationModeFor(protocol, capability, "")
	endpoint := endpointFamilyFor(protocol, capability, mode)
	return Snapshot{
		Version:          SnapshotVersion,
		Source:           source,
		Confidence:       confidenceFor(source),
		AdapterID:        adapterIDFor(protocol, model.AdapterOverride),
		ProviderProtocol: protocol,
		EndpointFamily:   endpoint,
		InvocationMode:   mode,
		RequestShape:     requestShapeFor(protocol, endpoint),
		TimeoutMillis:    provider.TimeoutMillis,
		StreamSupported:  mode == domain.InvocationModeStream,
		AsyncPollPolicy:  asyncPolicyFromProvider(provider),
		ArtifactPolicy:   artifactPolicyFor(capability, mode),
	}
}

func applyOverride(snapshot *Snapshot, provider domain.Provider, capability domain.Capability, override map[string]any, source string) {
	if len(override) == 0 {
		return
	}
	applied := false
	rawProfile := stringValue(override["invocationProfile"], override["invocation_profile"], override["profile"])
	if rawProfile != "" {
		replacement := snapshotFromProfileName(rawProfile, provider.Protocol, capability)
		replacement.Source = source
		replacement.Metadata = mergeMaps(replacement.Metadata, map[string]any{"profile_name": rawProfile})
		*snapshot = mergeSnapshot(*snapshot, replacement)
		applied = true
	}
	if raw := stringValue(override["adapterId"], override["adapter_id"]); raw != "" {
		snapshot.AdapterID = raw
		applied = true
	}
	if raw := stringValue(override["endpointFamily"], override["endpoint_family"]); raw != "" {
		snapshot.EndpointFamily = raw
		applied = true
	}
	if raw := stringValue(override["invocationMode"], override["invocation_mode"]); raw != "" {
		snapshot.InvocationMode = domain.InvocationMode(raw)
		applied = true
	}
	if raw := stringValue(override["requestShape"], override["request_shape"]); raw != "" {
		snapshot.RequestShape = raw
		applied = true
	}
	if timeout := intValue(override["timeoutMillis"], override["timeout_millis"]); timeout > 0 {
		snapshot.TimeoutMillis = timeout
		applied = true
	}
	if artifact := mapValue(override["artifactPolicy"], override["artifact_policy"]); len(artifact) > 0 {
		snapshot.ArtifactPolicy = artifact
		applied = true
	}
	if async := mapValue(override["asyncPollPolicy"], override["async_poll_policy"]); len(async) > 0 {
		snapshot.AsyncPollPolicy = async
		applied = true
	}
	if !applied {
		return
	}
	snapshot.Source = source
	snapshot.Confidence = confidenceFor(source)
}

func mergeSnapshot(base Snapshot, next Snapshot) Snapshot {
	if next.ID != "" {
		base.ID = next.ID
	}
	if next.Version != "" {
		base.Version = next.Version
	}
	if next.Source != "" {
		base.Source = next.Source
	}
	if next.Confidence != "" {
		base.Confidence = next.Confidence
	}
	if next.AdapterID != "" {
		base.AdapterID = next.AdapterID
	}
	if next.ProviderProtocol != "" {
		base.ProviderProtocol = next.ProviderProtocol
	}
	if next.EndpointFamily != "" {
		base.EndpointFamily = next.EndpointFamily
	}
	if next.InvocationMode != "" {
		base.InvocationMode = next.InvocationMode
	}
	if next.RequestShape != "" {
		base.RequestShape = next.RequestShape
	}
	if next.TimeoutMillis > 0 {
		base.TimeoutMillis = next.TimeoutMillis
	}
	base.StreamSupported = base.StreamSupported || next.StreamSupported
	base.AsyncPollPolicy = mergeMaps(base.AsyncPollPolicy, next.AsyncPollPolicy)
	base.ArtifactPolicy = mergeMaps(base.ArtifactPolicy, next.ArtifactPolicy)
	base.RatePolicyHints = mergeMaps(base.RatePolicyHints, next.RatePolicyHints)
	base.Metadata = mergeMaps(base.Metadata, next.Metadata)
	return base
}

func snapshotFromProfileName(profile string, protocol domain.ProtocolType, capability domain.Capability) Snapshot {
	profile = strings.TrimSpace(profile)
	snapshot := Snapshot{
		Version:          SnapshotVersion,
		Source:           "override",
		Confidence:       "high",
		ProviderProtocol: protocol,
		Metadata:         map[string]any{"profile_name": profile},
	}
	switch profile {
	case "openai.chat_completions":
		snapshot.EndpointFamily = "chat_completions"
		snapshot.InvocationMode = domain.InvocationModeSync
		snapshot.RequestShape = "openai.chat"
	case "openai.chat_completions.stream":
		snapshot.EndpointFamily = "chat_completions"
		snapshot.InvocationMode = domain.InvocationModeStream
		snapshot.RequestShape = "openai.chat"
		snapshot.StreamSupported = true
	case "openai.embeddings":
		snapshot.EndpointFamily = "embeddings"
		snapshot.InvocationMode = domain.InvocationModeSync
		snapshot.RequestShape = "openai.embeddings"
	case "openai.images_generations":
		snapshot.EndpointFamily = "images_generations"
		snapshot.InvocationMode = domain.InvocationModeSync
		snapshot.RequestShape = "openai.image"
	case "gemini.generate_content":
		snapshot.EndpointFamily = "generate_content"
		snapshot.InvocationMode = domain.InvocationModeSync
		snapshot.RequestShape = "gemini.contents"
	case "gemini.stream_generate_content":
		snapshot.EndpointFamily = "stream_generate_content"
		snapshot.InvocationMode = domain.InvocationModeStream
		snapshot.RequestShape = "gemini.contents"
		snapshot.StreamSupported = true
	case "tuzi.async_media", "generic.async_media":
		snapshot.EndpointFamily = "async_media"
		snapshot.InvocationMode = domain.InvocationModeAsync
		snapshot.RequestShape = "async_media.generic"
	default:
		snapshot.EndpointFamily = endpointFamilyFor(protocol, capability, invocationModeFor(protocol, capability, ""))
		snapshot.InvocationMode = invocationModeFor(protocol, capability, snapshot.EndpointFamily)
		snapshot.RequestShape = requestShapeFor(protocol, snapshot.EndpointFamily)
	}
	snapshot.AdapterID = adapterIDFor(protocol, "")
	snapshot.ArtifactPolicy = artifactPolicyFor(capability, snapshot.InvocationMode)
	return snapshot
}

func adapterIDFor(protocol domain.ProtocolType, override string) string {
	if strings.TrimSpace(override) != "" {
		return strings.TrimSpace(override)
	}
	switch protocol {
	case domain.ProtocolOpenAICompatible:
		return adapters.OpenAICompatibleAdapterID
	case domain.ProtocolNewAPICompatible:
		return adapters.NewAPICompatibleAdapterID
	case domain.ProtocolTuziCompatible:
		return adapters.TuziCompatibleAdapterID
	case domain.ProtocolGeminiNative:
		return adapters.GeminiNativeAdapterID
	case domain.ProtocolAsyncMedia:
		return adapters.GenericAsyncMediaAdapterID
	default:
		return string(protocol)
	}
}

func endpointFamilyFor(protocol domain.ProtocolType, capability domain.Capability, mode domain.InvocationMode) string {
	switch protocol {
	case domain.ProtocolGeminiNative:
		if mode == domain.InvocationModeStream || capability == domain.CapabilityChatStream {
			return "stream_generate_content"
		}
		return "generate_content"
	case domain.ProtocolAsyncMedia:
		return "async_media"
	}
	switch capability {
	case domain.CapabilityChatStream:
		return "chat_completions"
	case domain.CapabilityEmbedding:
		return "embeddings"
	case domain.CapabilityImage:
		return "images_generations"
	case domain.CapabilityAudio, domain.CapabilityVideo, domain.CapabilityAsyncTask:
		return "async_media"
	default:
		return "chat_completions"
	}
}

func invocationModeFor(protocol domain.ProtocolType, capability domain.Capability, endpointFamily string) domain.InvocationMode {
	if endpointFamily == "async_media" {
		return domain.InvocationModeAsync
	}
	if capability == domain.CapabilityChatStream {
		return domain.InvocationModeStream
	}
	if protocol == domain.ProtocolAsyncMedia {
		return domain.InvocationModeAsync
	}
	if protocol == domain.ProtocolTuziCompatible {
		switch capability {
		case domain.CapabilityAudio, domain.CapabilityVideo, domain.CapabilityAsyncTask:
			return domain.InvocationModeAsync
		}
	}
	switch capability {
	case domain.CapabilityAudio, domain.CapabilityVideo, domain.CapabilityAsyncTask:
		return domain.InvocationModeAsync
	default:
		return domain.InvocationModeSync
	}
}

func requestShapeFor(protocol domain.ProtocolType, endpointFamily string) string {
	switch protocol {
	case domain.ProtocolGeminiNative:
		return "gemini.contents"
	case domain.ProtocolAsyncMedia:
		return "async_media.generic"
	}
	switch endpointFamily {
	case "embeddings":
		return "openai.embeddings"
	case "images_generations":
		return "openai.image"
	case "async_media":
		return "async_media.generic"
	default:
		return "openai.chat"
	}
}

func artifactPolicyFor(capability domain.Capability, mode domain.InvocationMode) map[string]any {
	if mode == domain.InvocationModeAsync {
		return map[string]any{"collect": true, "embedded_base64": true, "source_urls": true}
	}
	switch capability {
	case domain.CapabilityImage, domain.CapabilityAudio, domain.CapabilityVideo, domain.CapabilityAsyncTask:
		return map[string]any{"collect": true, "embedded_base64": true, "source_urls": true}
	default:
		return map[string]any{"collect": false}
	}
}

func asyncPolicyFromProvider(provider domain.Provider) map[string]any {
	out := map[string]any{}
	for _, key := range []string{"poll_interval_ms", "deadline_ms", "task_id_path", "status_path", "artifact_urls_path"} {
		if value, ok := provider.Metadata[key]; ok {
			out[key] = value
		}
	}
	return out
}

func confidenceFor(source string) string {
	switch source {
	case "suite_override", "run_override", "job_override", "model_override", "manual":
		return "high"
	case "provider_preset":
		return "medium"
	default:
		return "medium"
	}
}

func stringFromMap(value datatypes.JSONMap, key string) string {
	if value == nil {
		return ""
	}
	return stringValue(value[key])
}

func stringValue(values ...any) string {
	for _, value := range values {
		switch typed := value.(type) {
		case string:
			if strings.TrimSpace(typed) != "" {
				return strings.TrimSpace(typed)
			}
		case fmt.Stringer:
			text := strings.TrimSpace(typed.String())
			if text != "" {
				return text
			}
		}
	}
	return ""
}

func intValue(values ...any) int {
	for _, value := range values {
		switch typed := value.(type) {
		case int:
			return typed
		case int64:
			return int(typed)
		case float64:
			return int(typed)
		case jsonNumber:
			intValue, err := typed.Int64()
			if err == nil {
				return int(intValue)
			}
		}
	}
	return 0
}

type jsonNumber interface {
	Int64() (int64, error)
}

func boolValue(values ...any) bool {
	for _, value := range values {
		if typed, ok := value.(bool); ok {
			return typed
		}
	}
	return false
}

func mapValue(values ...any) map[string]any {
	for _, value := range values {
		switch typed := value.(type) {
		case map[string]any:
			return copyMap(typed)
		case datatypes.JSONMap:
			return copyMap(map[string]any(typed))
		}
	}
	return nil
}

func mergeMaps(base map[string]any, next map[string]any) map[string]any {
	if len(base) == 0 && len(next) == 0 {
		return nil
	}
	out := copyMap(base)
	if out == nil {
		out = map[string]any{}
	}
	for key, value := range next {
		out[key] = value
	}
	return out
}

func copyMap(input map[string]any) map[string]any {
	if input == nil {
		return nil
	}
	out := make(map[string]any, len(input))
	for key, value := range input {
		out[key] = value
	}
	return out
}
