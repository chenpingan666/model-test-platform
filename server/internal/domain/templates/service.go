package templates

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"gorm.io/datatypes"

	"model-test-platform/server/internal/domain"
)

var (
	ErrValidation      = errors.New("request template validation failed")
	ErrFixtureNotFound = errors.New("fixture not found")
	placeholderPattern = regexp.MustCompile(`\{\{\s*([A-Za-z_][A-Za-z0-9_]*(?:[.\[][^{}]+)*)\s*\}\}`)
)

type ValidationError struct {
	Message string
	Path    string
	Fields  map[string]any
}

func (e *ValidationError) Error() string {
	if e == nil {
		return ErrValidation.Error()
	}
	if e.Path != "" {
		return fmt.Sprintf("%s at %s", e.Message, e.Path)
	}
	return e.Message
}

func (e *ValidationError) Unwrap() error {
	return ErrValidation
}

type FixtureLoader interface {
	LoadFixture(ctx context.Context, ref FixtureRef) (any, error)
}

type FixtureLoaderFunc func(context.Context, FixtureRef) (any, error)

func (f FixtureLoaderFunc) LoadFixture(ctx context.Context, ref FixtureRef) (any, error) {
	return f(ctx, ref)
}

type FixtureRef struct {
	Name string
	ID   uint64
	Kind string
	Ref  map[string]any
}

type Service struct {
	fixtures FixtureLoader
	now      func() time.Time
}

func NewService(loader FixtureLoader) *Service {
	return &Service{
		fixtures: loader,
		now:      func() time.Time { return time.Now().UTC() },
	}
}

type RenderInput struct {
	Template     datatypes.JSON
	Model        domain.Model
	Provider     domain.Provider
	ProviderKey  domain.ProviderKey
	FixtureRefs  datatypes.JSONMap
	Fixtures     map[string]any
	Suite        domain.Suite
	SuiteVersion domain.SuiteVersion
	Run          domain.Run
	Job          domain.Job
	TestCase     domain.TestCase
	CaseVersion  domain.TestCaseVersion
	Runtime      map[string]any
}

func Render(ctx context.Context, input RenderInput) (map[string]any, error) {
	return NewService(nil).Render(ctx, input)
}

func (s *Service) Render(ctx context.Context, input RenderInput) (map[string]any, error) {
	if len(input.Template) == 0 {
		return map[string]any{}, nil
	}
	var template any
	if err := json.Unmarshal(input.Template, &template); err != nil {
		return nil, validationError("$", "decode request template: "+err.Error(), nil)
	}
	rendered, err := s.renderValue(ctx, template, "$", input)
	if err != nil {
		return nil, err
	}
	body, ok := rendered.(map[string]any)
	if !ok {
		return nil, validationError("$", "request template must render to a JSON object", map[string]any{"type": fmt.Sprintf("%T", rendered)})
	}
	return body, nil
}

func (s *Service) renderValue(ctx context.Context, value any, path string, input RenderInput) (any, error) {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			rendered, err := s.renderValue(ctx, item, path+"."+key, input)
			if err != nil {
				return nil, err
			}
			out[key] = rendered
		}
		return out, nil
	case []any:
		out := make([]any, len(typed))
		for idx, item := range typed {
			rendered, err := s.renderValue(ctx, item, fmt.Sprintf("%s[%d]", path, idx), input)
			if err != nil {
				return nil, err
			}
			out[idx] = rendered
		}
		return out, nil
	case string:
		return s.renderString(ctx, typed, path, input)
	default:
		return value, nil
	}
}

func (s *Service) renderString(ctx context.Context, value string, path string, input RenderInput) (any, error) {
	matches := placeholderPattern.FindAllStringSubmatchIndex(value, -1)
	if len(matches) == 0 {
		return value, nil
	}
	if len(matches) == 1 && matches[0][0] == 0 && matches[0][1] == len(value) {
		expr := strings.TrimSpace(value[matches[0][2]:matches[0][3]])
		resolved, ok, err := s.resolve(ctx, expr, input)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, missingVariable(path, expr)
		}
		return cloneJSONValue(resolved), nil
	}

	var builder strings.Builder
	last := 0
	for _, match := range matches {
		builder.WriteString(value[last:match[0]])
		expr := strings.TrimSpace(value[match[2]:match[3]])
		resolved, ok, err := s.resolve(ctx, expr, input)
		if err != nil {
			return nil, err
		}
		if !ok {
			return nil, missingVariable(path, expr)
		}
		builder.WriteString(stringify(resolved))
		last = match[1]
	}
	builder.WriteString(value[last:])
	return builder.String(), nil
}

func (s *Service) resolve(ctx context.Context, expr string, input RenderInput) (any, bool, error) {
	root, rest := splitRoot(expr)
	switch root {
	case "model":
		return lookup(modelMap(input.Model), rest)
	case "provider":
		return lookup(providerMap(input.Provider), rest)
	case "key":
		return lookup(keyMap(input.ProviderKey), rest)
	case "fixture":
		return s.resolveFixture(ctx, rest, input)
	case "suite":
		return lookup(suiteMap(input.Suite, input.SuiteVersion), rest)
	case "runtime":
		return lookup(runtimeMap(input, s.now), rest)
	default:
		return nil, false, nil
	}
}

func (s *Service) resolveFixture(ctx context.Context, rest string, input RenderInput) (any, bool, error) {
	if rest == "" {
		fixtures, err := s.allFixtures(ctx, input)
		if err != nil {
			return nil, false, err
		}
		return fixtures, true, nil
	}
	name, tail := splitRoot(rest)
	fixture, ok := input.Fixtures[name]
	if !ok {
		ref, refOK := fixtureRef(name, input.FixtureRefs)
		if !refOK {
			return nil, false, nil
		}
		if s.fixtures == nil {
			return nil, false, validationError("fixture."+name, "fixture loader is required", map[string]any{"fixture": name})
		}
		loaded, err := s.fixtures.LoadFixture(ctx, ref)
		if err != nil {
			return nil, false, validationError("fixture."+name, "load fixture: "+err.Error(), map[string]any{"fixture": name, "id": ref.ID})
		}
		fixture = loaded
	}
	if tail == "" {
		return fixture, true, nil
	}
	return lookup(fixture, tail)
}

func (s *Service) allFixtures(ctx context.Context, input RenderInput) (map[string]any, error) {
	out := make(map[string]any, len(input.Fixtures)+len(input.FixtureRefs))
	for key, value := range input.Fixtures {
		out[key] = value
	}
	keys := make([]string, 0, len(input.FixtureRefs))
	for key := range input.FixtureRefs {
		if _, exists := out[key]; !exists {
			keys = append(keys, key)
		}
	}
	sort.Strings(keys)
	for _, key := range keys {
		ref, ok := fixtureRef(key, input.FixtureRefs)
		if !ok {
			continue
		}
		if s.fixtures == nil {
			return nil, validationError("fixture."+key, "fixture loader is required", map[string]any{"fixture": key})
		}
		loaded, err := s.fixtures.LoadFixture(ctx, ref)
		if err != nil {
			return nil, validationError("fixture."+key, "load fixture: "+err.Error(), map[string]any{"fixture": key, "id": ref.ID})
		}
		out[key] = loaded
	}
	return out, nil
}

func modelMap(model domain.Model) map[string]any {
	return map[string]any{
		"id":               model.ID,
		"provider_id":      model.ProviderID,
		"external_id":      model.ExternalID,
		"display_name":     model.DisplayName,
		"owner":            model.Owner,
		"family":           model.Family,
		"discovery_source": model.DiscoverySource,
		"status":           model.Status,
		"adapter_override": model.AdapterOverride,
		"metadata":         map[string]any(model.Metadata),
	}
}

func providerMap(provider domain.Provider) map[string]any {
	return map[string]any{
		"id":             provider.ID,
		"name":           provider.Name,
		"display_name":   provider.DisplayName,
		"protocol":       provider.Protocol,
		"base_url":       provider.BaseURL,
		"proxy_url":      provider.ProxyURL,
		"timeout_millis": provider.TimeoutMillis,
		"status":         provider.Status,
		"health_status":  provider.HealthStatus,
		"rate_policy":    map[string]any(provider.RatePolicy),
		"budget_policy":  map[string]any(provider.BudgetPolicy),
		"metadata":       map[string]any(provider.Metadata),
	}
}

func keyMap(key domain.ProviderKey) map[string]any {
	return map[string]any{
		"id":               key.ID,
		"provider_id":      key.ProviderID,
		"name":             key.Name,
		"fingerprint":      key.KeyFingerprint,
		"prefix":           key.KeyPrefix,
		"suffix":           key.KeySuffix,
		"owner":            key.Owner,
		"labels":           map[string]any(key.Labels),
		"status":           key.Status,
		"health_status":    key.HealthStatus,
		"rate_policy":      map[string]any(key.RatePolicy),
		"budget_policy":    map[string]any(key.BudgetPolicy),
		"metadata":         map[string]any(key.Metadata),
		"last_check_at":    key.LastCheckedAt,
		"last_check":       key.LastCheckStatus,
		"last_check_error": key.LastCheckError,
	}
}

func suiteMap(suite domain.Suite, version domain.SuiteVersion) map[string]any {
	return map[string]any{
		"id":                 suite.ID,
		"name":               suite.Name,
		"description":        suite.Description,
		"current_version_id": suite.CurrentVersionID,
		"status":             suite.Status,
		"tags":               map[string]any(suite.Tags),
		"metadata":           map[string]any(suite.Metadata),
		"version": map[string]any{
			"id":                 version.ID,
			"suite_id":           version.SuiteID,
			"version":            version.Version,
			"case_selectors":     map[string]any(version.CaseSelectors),
			"target_selectors":   map[string]any(version.TargetSelectors),
			"schedule":           map[string]any(version.Schedule),
			"concurrency_policy": map[string]any(version.ConcurrencyPolicy),
			"budget_policy":      map[string]any(version.BudgetPolicy),
			"created_by":         version.CreatedBy,
			"created_at":         version.CreatedAt,
		},
	}
}

func runtimeMap(input RenderInput, now func() time.Time) map[string]any {
	nowValue := time.Now().UTC()
	if now != nil {
		nowValue = now()
	}
	runtime := make(map[string]any, len(input.Runtime)+5)
	for key, value := range input.Runtime {
		runtime[key] = value
	}
	runtime["now"] = nowValue.Format(time.RFC3339Nano)
	runtime["capability"] = input.Job.Capability
	if runtime["capability"] == "" {
		runtime["capability"] = input.CaseVersion.Capability
	}
	runtime["run"] = map[string]any{
		"id":               input.Run.ID,
		"suite_id":         input.Run.SuiteID,
		"suite_version_id": input.Run.SuiteVersionID,
		"name":             input.Run.Name,
		"status":           input.Run.Status,
		"initiated_by":     input.Run.InitiatedBy,
		"request_id":       input.Run.RequestID,
		"selectors":        map[string]any(input.Run.Selectors),
		"budget_policy":    map[string]any(input.Run.BudgetPolicy),
	}
	runtime["job"] = map[string]any{
		"id":                   input.Job.ID,
		"run_id":               input.Job.RunID,
		"suite_id":             input.Job.SuiteID,
		"suite_version_id":     input.Job.SuiteVersionID,
		"test_case_id":         input.Job.TestCaseID,
		"test_case_version_id": input.Job.TestCaseVersionID,
		"provider_id":          input.Job.ProviderID,
		"provider_key_id":      input.Job.ProviderKeyID,
		"model_id":             input.Job.ModelID,
		"capability":           input.Job.Capability,
		"priority":             input.Job.Priority,
		"queue":                input.Job.Queue,
		"attempt_count":        input.Job.AttemptCount,
		"max_attempts":         input.Job.MaxAttempts,
		"execution_hints":      map[string]any(input.Job.ExecutionHints),
	}
	runtime["test_case"] = map[string]any{
		"id":          input.TestCase.ID,
		"name":        input.TestCase.Name,
		"description": input.TestCase.Description,
		"capability":  input.TestCase.Capability,
		"status":      input.TestCase.Status,
		"tags":        map[string]any(input.TestCase.Tags),
		"metadata":    map[string]any(input.TestCase.Metadata),
		"version": map[string]any{
			"id":             input.CaseVersion.ID,
			"test_case_id":   input.CaseVersion.TestCaseID,
			"version":        input.CaseVersion.Version,
			"capability":     input.CaseVersion.Capability,
			"fixture_refs":   map[string]any(input.CaseVersion.FixtureRefs),
			"timeout_millis": input.CaseVersion.TimeoutMillis,
			"tags":           map[string]any(input.CaseVersion.Tags),
			"cost_weight":    input.CaseVersion.CostWeight,
			"created_by":     input.CaseVersion.CreatedBy,
			"created_at":     input.CaseVersion.CreatedAt,
		},
	}
	return runtime
}

func fixtureRef(name string, refs datatypes.JSONMap) (FixtureRef, bool) {
	raw, ok := refs[name]
	if !ok {
		return FixtureRef{}, false
	}
	ref := FixtureRef{Name: name}
	switch typed := raw.(type) {
	case map[string]any:
		ref.Ref = typed
		ref.ID = firstUintValue(typed["id"], typed["fixture_id"], typed["fixtureId"])
		ref.Kind, _ = typed["kind"].(string)
	case datatypes.JSONMap:
		ref.Ref = map[string]any(typed)
		ref.ID = firstUintValue(typed["id"], typed["fixture_id"], typed["fixtureId"])
		ref.Kind, _ = typed["kind"].(string)
	case float64:
		ref.ID = uint64(typed)
	case int:
		ref.ID = uint64(typed)
	case int64:
		ref.ID = uint64(typed)
	case uint64:
		ref.ID = typed
	case json.Number:
		if parsed, err := strconv.ParseUint(string(typed), 10, 64); err == nil {
			ref.ID = parsed
		}
	case string:
		if parsed := uintValue(typed); parsed > 0 {
			ref.ID = parsed
		} else {
			ref.Name = typed
		}
	default:
		ref.Ref = map[string]any{"value": typed}
	}
	return ref, true
}

func splitRoot(expr string) (string, string) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return "", ""
	}
	dot := strings.Index(expr, ".")
	bracket := strings.Index(expr, "[")
	cut := -1
	switch {
	case dot >= 0 && bracket >= 0 && dot < bracket:
		cut = dot
	case dot >= 0 && bracket < 0:
		cut = dot
	case bracket >= 0:
		cut = bracket
	}
	if cut < 0 {
		return expr, ""
	}
	root := expr[:cut]
	rest := expr[cut:]
	rest = strings.TrimPrefix(rest, ".")
	return root, rest
}

func lookup(root any, path string) (any, bool, error) {
	if path == "" || path == "$" {
		return root, true, nil
	}
	path = strings.TrimPrefix(path, "$.")
	var current any = root
	for _, part := range splitPath(path) {
		if part == "" {
			continue
		}
		next, ok := descend(current, part)
		if !ok {
			return nil, false, nil
		}
		current = next
	}
	return current, true, nil
}

func splitPath(path string) []string {
	parts := make([]string, 0)
	for path != "" {
		dot := strings.Index(path, ".")
		bracket := strings.Index(path, "[")
		switch {
		case dot == 0:
			path = path[1:]
		case bracket == 0:
			end := strings.Index(path, "]")
			if end < 0 {
				parts = append(parts, path)
				path = ""
				continue
			}
			parts = append(parts, path[:end+1])
			path = path[end+1:]
		case dot < 0 && bracket < 0:
			parts = append(parts, path)
			path = ""
		case dot >= 0 && (bracket < 0 || dot < bracket):
			parts = append(parts, path[:dot])
			path = path[dot+1:]
		case bracket >= 0:
			if bracket > 0 {
				parts = append(parts, path[:bracket])
				path = path[bracket:]
				continue
			}
			end := strings.Index(path, "]")
			if end < 0 {
				parts = append(parts, path)
				path = ""
				continue
			}
			parts = append(parts, path[:end+1])
			path = path[end+1:]
		}
	}
	return parts
}

func descend(current any, part string) (any, bool) {
	if strings.HasPrefix(part, "[") && strings.HasSuffix(part, "]") {
		index, err := strconv.Atoi(strings.TrimSuffix(strings.TrimPrefix(part, "["), "]"))
		if err != nil {
			return nil, false
		}
		values, ok := current.([]any)
		if !ok || index < 0 || index >= len(values) {
			return nil, false
		}
		return values[index], true
	}
	if indexStart := strings.Index(part, "["); indexStart >= 0 && strings.HasSuffix(part, "]") {
		value, ok := descend(current, part[:indexStart])
		if !ok {
			return nil, false
		}
		return descend(value, part[indexStart:])
	}
	switch typed := current.(type) {
	case map[string]any:
		value, ok := typed[part]
		return value, ok
	case datatypes.JSONMap:
		value, ok := typed[part]
		return value, ok
	case map[string]string:
		value, ok := typed[part]
		return value, ok
	default:
		return nil, false
	}
}

func missingVariable(path string, expr string) error {
	return validationError(path, "missing template variable", map[string]any{"variable": expr})
}

func validationError(path string, message string, fields map[string]any) error {
	return &ValidationError{Message: message, Path: path, Fields: fields}
}

func uintValue(value any) uint64 {
	switch typed := value.(type) {
	case float64:
		return uint64(typed)
	case int:
		return uint64(typed)
	case int64:
		return uint64(typed)
	case uint64:
		return typed
	case json.Number:
		parsed, _ := strconv.ParseUint(string(typed), 10, 64)
		return parsed
	case string:
		parsed, _ := strconv.ParseUint(strings.TrimSpace(typed), 10, 64)
		return parsed
	default:
		return 0
	}
}

func firstUintValue(values ...any) uint64 {
	for _, value := range values {
		if parsed := uintValue(value); parsed > 0 {
			return parsed
		}
	}
	return 0
}

func stringify(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case fmt.Stringer:
		return typed.String()
	case time.Time:
		return typed.Format(time.RFC3339Nano)
	default:
		bytes, err := json.Marshal(typed)
		if err == nil {
			return string(bytes)
		}
		return fmt.Sprint(typed)
	}
}

func cloneJSONValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for key, item := range typed {
			out[key] = cloneJSONValue(item)
		}
		return out
	case datatypes.JSONMap:
		return cloneJSONValue(map[string]any(typed))
	case []any:
		out := make([]any, len(typed))
		for idx, item := range typed {
			out[idx] = cloneJSONValue(item)
		}
		return out
	default:
		return value
	}
}
