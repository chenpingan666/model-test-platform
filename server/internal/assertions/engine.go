package assertions

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strconv"
	"strings"

	"github.com/santhosh-tekuri/jsonschema/v6"
	"gorm.io/datatypes"

	"model-test-platform/server/internal/domain"
)

const (
	KindContains       = "contains"
	KindRegex          = "regex"
	KindJSONPath       = "json_path"
	KindJSONSchema     = "json_schema"
	KindUsageField     = "usage_field"
	KindArtifactExists = "artifact_exists"
	KindStatusCode     = "status_code"
	KindErrorClass     = "error_class"
)

type Evidence struct {
	Content      string
	StatusCode   int
	Output       map[string]any
	Response     map[string]any
	Usage        map[string]any
	ErrorClass   string
	ErrorMessage string
	Artifacts    []ArtifactEvidence
	Metadata     map[string]any
}

type ArtifactEvidence struct {
	ID        string
	Kind      string
	MIMEType  string
	Checksum  string
	SourceURL string
	ObjectURI string
	Metadata  map[string]any
}

type Result struct {
	Passed      bool
	Total       int
	PassedCount int
	FailedCount int
	Items       []ItemResult
}

type ItemResult struct {
	ID       uint64 `json:"id"`
	Kind     string `json:"kind"`
	Path     string `json:"path,omitempty"`
	Operator string `json:"operator,omitempty"`
	Expected any    `json:"expected,omitempty"`
	Actual   any    `json:"actual,omitempty"`
	Passed   bool   `json:"passed"`
	Message  string `json:"message,omitempty"`
}

func Evaluate(assertions []domain.Assertion, evidence Evidence) Result {
	result := Result{
		Passed: true,
		Total:  len(assertions),
		Items:  make([]ItemResult, 0, len(assertions)),
	}
	for _, assertion := range assertions {
		item := evaluateOne(assertion, evidence)
		result.Items = append(result.Items, item)
		if item.Passed {
			result.PassedCount++
			continue
		}
		result.Passed = false
		result.FailedCount++
	}
	return result
}

func (r Result) Summary() datatypes.JSONMap {
	items := make([]any, 0, len(r.Items))
	for _, item := range r.Items {
		entry := map[string]any{
			"id":      item.ID,
			"kind":    item.Kind,
			"path":    item.Path,
			"passed":  item.Passed,
			"message": item.Message,
		}
		if item.Operator != "" {
			entry["operator"] = item.Operator
		}
		if item.Expected != nil {
			entry["expected"] = item.Expected
		}
		if item.Actual != nil {
			entry["actual"] = item.Actual
		}
		items = append(items, entry)
	}
	return datatypes.JSONMap{
		"status":     status(r.Passed),
		"total":      r.Total,
		"passed":     r.PassedCount,
		"failed":     r.FailedCount,
		"assertions": items,
	}
}

func evaluateOne(assertion domain.Assertion, evidence Evidence) ItemResult {
	item := ItemResult{ID: assertion.ID, Kind: assertion.Kind, Path: assertion.Path}
	expected := expectedString(assertion.Expected)
	switch assertion.Kind {
	case KindContains:
		item.Expected = expected
		target := stringAtPath(evidence, assertion.Path)
		item.Actual = target
		item.Passed = strings.Contains(target, expected)
		if !item.Passed {
			item.Message = fmt.Sprintf("expected %q to contain %q", assertion.Path, expected)
		}
	case KindRegex:
		item.Expected = expected
		target := stringAtPath(evidence, assertion.Path)
		item.Actual = target
		re, err := regexp.Compile(expected)
		if err != nil {
			item.Message = fmt.Sprintf("invalid regex: %v", err)
			return item
		}
		item.Passed = re.MatchString(target)
		if !item.Passed {
			item.Message = fmt.Sprintf("expected %q to match %q", assertion.Path, expected)
		}
	case KindJSONPath:
		actual, ok := valueAtPath(evidenceMap(evidence), assertion.Path)
		if !ok {
			item.Message = fmt.Sprintf("path %q not found", assertion.Path)
			return item
		}
		expectedValue := expectedAny(assertion.Expected)
		item.Expected = expectedValue
		item.Actual = actual
		item.Passed = equalJSONValue(actual, expectedValue)
		if !item.Passed {
			item.Message = fmt.Sprintf("expected %q to equal %v, got %v", assertion.Path, expectedValue, actual)
		}
	case KindJSONSchema:
		evaluateJSONSchema(assertion, evidence, &item)
	case KindUsageField:
		evaluateUsageField(assertion, evidence, &item)
	case KindArtifactExists:
		evaluateArtifactExists(assertion, evidence, &item)
	case KindStatusCode:
		expectedCode, err := strconv.Atoi(expected)
		if err != nil {
			item.Message = fmt.Sprintf("invalid status code %q", expected)
			return item
		}
		item.Expected = expectedCode
		item.Actual = evidence.StatusCode
		item.Passed = evidence.StatusCode == expectedCode
		if !item.Passed {
			item.Message = fmt.Sprintf("expected status code %d, got %d", expectedCode, evidence.StatusCode)
		}
	case KindErrorClass:
		item.Expected = expected
		item.Actual = evidence.ErrorClass
		item.Passed = evidence.ErrorClass == expected
		if !item.Passed {
			item.Message = fmt.Sprintf("expected error class %q, got %q", expected, evidence.ErrorClass)
		}
	default:
		item.Message = fmt.Sprintf("unsupported assertion kind %q", assertion.Kind)
	}
	return item
}

func evaluateJSONSchema(assertion domain.Assertion, evidence Evidence, item *ItemResult) {
	targetPath := assertion.Path
	if strings.TrimSpace(targetPath) == "" {
		targetPath = "output"
		item.Path = targetPath
	}
	actual, ok := valueAtPath(evidenceMap(evidence), targetPath)
	if !ok {
		item.Message = fmt.Sprintf("path %q not found", targetPath)
		return
	}
	item.Actual = actual

	compiler := jsonschema.NewCompiler()
	compiler.DefaultDraft(jsonschema.Draft2020)
	if err := compiler.AddResource("assertion-schema.json", expectedAny(assertion.Expected)); err != nil {
		item.Message = fmt.Sprintf("invalid JSON schema: %v", err)
		return
	}
	schema, err := compiler.Compile("assertion-schema.json")
	if err != nil {
		item.Message = fmt.Sprintf("invalid JSON schema: %v", err)
		return
	}
	if err := schema.Validate(actual); err != nil {
		item.Message = fmt.Sprintf("JSON schema validation failed: %v", err)
		return
	}
	item.Passed = true
}

func evaluateUsageField(assertion domain.Assertion, evidence Evidence, item *ItemResult) {
	path := strings.TrimSpace(assertion.Path)
	if path == "" {
		path = "usage.total_tokens"
	} else if !strings.HasPrefix(path, "usage.") && !strings.HasPrefix(path, "$.") && path != "$" {
		path = "usage." + path
	}
	item.Path = path
	item.Operator = assertionOperator(assertion, "eq")
	expectedValue := expectedAny(assertion.Expected)
	item.Expected = expectedValue

	actual, ok := valueAtPath(evidenceMap(evidence), path)
	if !ok {
		item.Message = fmt.Sprintf("path %q not found", path)
		return
	}
	item.Actual = actual
	passed, message := compareValue(actual, expectedValue, item.Operator)
	item.Passed = passed
	if !passed {
		item.Message = message
	}
}

func evaluateArtifactExists(assertion domain.Assertion, evidence Evidence, item *ItemResult) {
	criteria := artifactCriteria(assertion)
	matchedIDs := make([]string, 0)
	for index, artifact := range evidence.Artifacts {
		if artifactMatches(artifact, criteria) {
			if artifact.ID != "" {
				matchedIDs = append(matchedIDs, artifact.ID)
			} else {
				matchedIDs = append(matchedIDs, strconv.Itoa(index))
			}
		}
	}
	item.Expected = criteria
	item.Actual = map[string]any{"count": len(matchedIDs), "matched_ids": matchedIDs}
	item.Passed = len(matchedIDs) > 0
	if !item.Passed {
		item.Message = "expected at least one matching artifact"
	}
}

func status(passed bool) string {
	if passed {
		return "passed"
	}
	return "failed"
}

func expectedString(raw datatypes.JSON) string {
	value := expectedAny(raw)
	switch typed := value.(type) {
	case string:
		return typed
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10)
		}
		return strconv.FormatFloat(typed, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(typed)
	default:
		bytes, _ := json.Marshal(typed)
		return string(bytes)
	}
}

func expectedAny(raw datatypes.JSON) any {
	if len(raw) == 0 {
		return nil
	}
	var value any
	if err := json.Unmarshal(raw, &value); err != nil {
		return string(raw)
	}
	return value
}

func stringAtPath(evidence Evidence, path string) string {
	if path == "" || path == "content" {
		return evidence.Content
	}
	value, ok := valueAtPath(evidenceMap(evidence), path)
	if !ok || value == nil {
		return ""
	}
	if text, ok := value.(string); ok {
		return text
	}
	bytes, _ := json.Marshal(value)
	return string(bytes)
}

func evidenceMap(evidence Evidence) map[string]any {
	return map[string]any{
		"content":       evidence.Content,
		"status_code":   evidence.StatusCode,
		"output":        evidence.Output,
		"response":      evidence.Response,
		"usage":         evidence.Usage,
		"error_class":   evidence.ErrorClass,
		"error_message": evidence.ErrorMessage,
		"artifacts":     evidence.Artifacts,
		"metadata":      evidence.Metadata,
	}
}

func valueAtPath(root map[string]any, path string) (any, bool) {
	path = strings.TrimSpace(path)
	if path == "$" {
		return root, true
	}
	path = strings.TrimPrefix(path, "$.")
	if path == "" {
		return root, true
	}
	var current any = root
	for _, part := range strings.Split(path, ".") {
		if part == "" {
			continue
		}
		next, ok := descend(current, part)
		if !ok {
			return nil, false
		}
		current = next
	}
	return current, true
}

func descend(current any, part string) (any, bool) {
	if indexStart := strings.Index(part, "["); indexStart >= 0 && strings.HasSuffix(part, "]") {
		name := part[:indexStart]
		indexText := strings.TrimSuffix(part[indexStart+1:], "]")
		if name != "" {
			var ok bool
			current, ok = descend(current, name)
			if !ok {
				return nil, false
			}
		}
		index, err := strconv.Atoi(indexText)
		if err != nil {
			return nil, false
		}
		values, ok := current.([]any)
		if !ok || index < 0 || index >= len(values) {
			return nil, false
		}
		return values[index], true
	}
	object, ok := current.(map[string]any)
	if ok {
		value, ok := object[part]
		return value, ok
	}
	jsonMap, ok := current.(datatypes.JSONMap)
	if ok {
		value, ok := jsonMap[part]
		return value, ok
	}
	return nil, false
}

func equalJSONValue(actual any, expected any) bool {
	actualBytes, err := json.Marshal(actual)
	if err != nil {
		return false
	}
	expectedBytes, err := json.Marshal(expected)
	if err != nil {
		return false
	}
	return string(actualBytes) == string(expectedBytes)
}

func assertionOperator(assertion domain.Assertion, fallback string) string {
	for _, key := range []string{"operator", "op"} {
		if value, ok := assertion.Config[key].(string); ok && strings.TrimSpace(value) != "" {
			return strings.ToLower(strings.TrimSpace(value))
		}
	}
	return fallback
}

func compareValue(actual any, expected any, operator string) (bool, string) {
	operator = strings.ToLower(strings.TrimSpace(operator))
	if operator == "" {
		operator = "eq"
	}
	switch operator {
	case "exists":
		if actual != nil {
			return true, ""
		}
		return false, "expected value to exist"
	case "eq", "equals":
		if equalJSONValue(actual, expected) {
			return true, ""
		}
		return false, fmt.Sprintf("expected %v to equal %v", actual, expected)
	case "neq", "not_eq", "not_equals":
		if !equalJSONValue(actual, expected) {
			return true, ""
		}
		return false, fmt.Sprintf("expected %v not to equal %v", actual, expected)
	case "gt", "gte", "lt", "lte":
		actualNumber, actualOK := numericValue(actual)
		expectedNumber, expectedOK := numericValue(expected)
		if !actualOK || !expectedOK {
			return false, fmt.Sprintf("operator %q requires numeric values", operator)
		}
		switch operator {
		case "gt":
			return actualNumber > expectedNumber, fmt.Sprintf("expected %v to be > %v", actual, expected)
		case "gte":
			return actualNumber >= expectedNumber, fmt.Sprintf("expected %v to be >= %v", actual, expected)
		case "lt":
			return actualNumber < expectedNumber, fmt.Sprintf("expected %v to be < %v", actual, expected)
		default:
			return actualNumber <= expectedNumber, fmt.Sprintf("expected %v to be <= %v", actual, expected)
		}
	default:
		return false, fmt.Sprintf("unsupported operator %q", operator)
	}
}

func numericValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case int:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case float64:
		return typed, true
	case float32:
		return float64(typed), true
	case json.Number:
		parsed, err := typed.Float64()
		return parsed, err == nil
	case *int:
		if typed == nil {
			return 0, false
		}
		return float64(*typed), true
	case *int64:
		if typed == nil {
			return 0, false
		}
		return float64(*typed), true
	case *float64:
		if typed == nil {
			return 0, false
		}
		return *typed, true
	case string:
		parsed, err := strconv.ParseFloat(typed, 64)
		return parsed, err == nil
	default:
		return 0, false
	}
}

func artifactCriteria(assertion domain.Assertion) map[string]string {
	criteria := map[string]string{}
	mergeArtifactCriteria(criteria, expectedAny(assertion.Expected))
	if match, ok := assertion.Config["match"]; ok {
		mergeArtifactCriteria(criteria, match)
	}
	if assertion.Path != "" && len(criteria) == 0 {
		criteria[normalizeArtifactKey(assertion.Path)] = expectedString(assertion.Expected)
	}
	return criteria
}

func mergeArtifactCriteria(criteria map[string]string, value any) {
	switch typed := value.(type) {
	case map[string]any:
		for key, raw := range typed {
			if text, ok := stringValue(raw); ok && text != "" {
				criteria[normalizeArtifactKey(key)] = text
			}
		}
	case datatypes.JSONMap:
		for key, raw := range typed {
			if text, ok := stringValue(raw); ok && text != "" {
				criteria[normalizeArtifactKey(key)] = text
			}
		}
	case string:
		if typed != "" {
			criteria["kind"] = typed
		}
	}
}

func artifactMatches(artifact ArtifactEvidence, criteria map[string]string) bool {
	if len(criteria) == 0 {
		return true
	}
	for key, expected := range criteria {
		if artifactField(artifact, key) != expected {
			return false
		}
	}
	return true
}

func artifactField(artifact ArtifactEvidence, key string) string {
	switch normalizeArtifactKey(key) {
	case "id":
		return artifact.ID
	case "kind":
		return artifact.Kind
	case "mime_type":
		return artifact.MIMEType
	case "checksum":
		return artifact.Checksum
	case "source_url":
		return artifact.SourceURL
	case "object_uri":
		return artifact.ObjectURI
	default:
		if strings.HasPrefix(key, "metadata.") {
			value, ok := valueAtPath(map[string]any{"metadata": artifact.Metadata}, key)
			if !ok {
				return ""
			}
			text, _ := stringValue(value)
			return text
		}
		return ""
	}
}

func normalizeArtifactKey(key string) string {
	key = strings.TrimSpace(key)
	key = strings.ReplaceAll(key, "-", "_")
	key = strings.ReplaceAll(key, "mimeType", "mime_type")
	key = strings.ReplaceAll(key, "sourceUrl", "source_url")
	key = strings.ReplaceAll(key, "objectUri", "object_uri")
	return strings.ToLower(key)
}

func stringValue(value any) (string, bool) {
	switch typed := value.(type) {
	case string:
		return typed, true
	case fmt.Stringer:
		return typed.String(), true
	case int:
		return strconv.Itoa(typed), true
	case int64:
		return strconv.FormatInt(typed, 10), true
	case float64:
		if typed == float64(int64(typed)) {
			return strconv.FormatInt(int64(typed), 10), true
		}
		return strconv.FormatFloat(typed, 'f', -1, 64), true
	case bool:
		return strconv.FormatBool(typed), true
	default:
		return "", false
	}
}
