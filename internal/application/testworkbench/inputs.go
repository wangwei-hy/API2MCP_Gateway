// Test workbench input/form types and schema helpers (REQ-0207).
// This package depends only on the standard library, internal/domain,
// internal/application/ports and internal/application/toolcall.
package testworkbench

import (
	"encoding/json"
	"math"
	"sort"
	"strconv"

	"github.com/api2mcp/gateway/internal/domain"
)

// ValidationStatus is the contract enum for TestRunResult.ValidationStatus
// (dto-v0.2.md §6).
type ValidationStatus string

const (
	// ValidationPassed means the arguments passed input-schema validation.
	ValidationPassed ValidationStatus = "passed"
	// ValidationFailed means validation rejected the arguments before any
	// upstream request was attempted.
	ValidationFailed ValidationStatus = "failed"
)

// InputFormSchema describes the parameter form rendered from a Tool draft's
// InputSchema (REQ-0207 FR-0207-1, T-0207-1). Fields are sorted by Name so
// rendering is deterministic.
type InputFormSchema struct {
	DraftID     string
	ToolName    string
	Description string
	Fields      []InputFormField
}

// InputFormField is one parameter input in the rendered test form. It carries
// the required marker, type (as JSON Schema type name), default value, enum
// options and description hint.
type InputFormField struct {
	Name         string
	Type         string
	Required     bool
	DefaultValue any
	EnumValues   []any
	Description  string
}

// TestRunInput is the test-perform request. RunID is an optional caller
// supplied identifier used to target Cancel; when empty the call is not
// registered for run-ID cancellation but still honors context cancellation.
type TestRunInput struct {
	DraftID string
	RunID   string
	Args    map[string]any
}

// TestRunResult is the test call result summary (module-interfaces-v0.2.md §4,
// dto-v0.2.md §6). ErrorCategory is empty on success. Test is fixed to true
// for workbench calls and CorrelationID matches the correlation_id carried by
// every execution event of that call (FR-0207-5, AC-0207-3).
type TestRunResult struct {
	ValidationStatus ValidationStatus
	UpstreamStatus   int
	DurationMS       int64
	MappedOutput     any
	ErrorCategory    domain.ErrorCategory
	Test             bool
	CorrelationID    string
}

// buildFormFields converts the properties of a draft InputSchema into the
// ordered form description. Nil schema yields no fields.
func buildFormFields(schema domain.JSONSchemaObject) ([]InputFormField, error) {
	if len(schema) == 0 {
		return nil, nil
	}
	rawProperties, present := schema["properties"]
	if !present || rawProperties == nil {
		return nil, nil
	}
	properties, ok := asSchemaMap(rawProperties)
	if !ok {
		return nil, internalError("tool input schema properties must be an object")
	}
	required := requiredNameSet(schema["required"])

	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	sort.Strings(names)

	fields := make([]InputFormField, 0, len(names))
	for _, name := range names {
		property, _ := asSchemaMap(properties[name])
		field := InputFormField{
			Name:     name,
			Required: required[name],
		}
		if property != nil {
			if typeName, ok := property["type"].(string); ok {
				field.Type = typeName
			}
			if description, ok := property["description"].(string); ok {
				field.Description = description
			}
			if defaultValue, present := property["default"]; present {
				field.DefaultValue = cloneValue(defaultValue)
			}
			if rawEnum, present := property["enum"]; present {
				if values, ok := sliceValues(rawEnum); ok {
					field.EnumValues = make([]any, len(values))
					for i, value := range values {
						field.EnumValues[i] = cloneValue(value)
					}
				}
			}
		}
		fields = append(fields, field)
	}
	return fields, nil
}

// validateTestArguments validates test arguments against the draft InputSchema
// before any call is routed. It mirrors the v0.1/v0.2 schema subset used by
// toolcall and reports field-level details without echoing client values or
// unknown field names. A nil args map is treated as an empty object.
func validateTestArguments(schema domain.JSONSchemaObject, args map[string]any) *domain.GatewayError {
	if args == nil {
		args = map[string]any{}
	}
	return validateSchemaValue(map[string]any(schema), args, "")
}

func validateSchemaValue(schema map[string]any, value any, propertyPath string) *domain.GatewayError {
	if schema == nil {
		return nil
	}

	if schemaType, ok := schema["type"].(string); ok {
		if err := validateType(schemaType, value, propertyPath); err != nil {
			return err
		}
	}

	if allowed, ok := schema["enum"]; ok {
		allowedValues, ok := sliceValues(allowed)
		if !ok {
			return nil
		}
		if !matchesEnum(value, allowedValues) {
			return invalidArguments(propertyPath, "must be one of the allowed values")
		}
	}

	if number, ok := numericValue(value); ok {
		if minimum, ok := numericValue(schema["minimum"]); ok && number < minimum {
			return invalidArguments(propertyPath, "must be greater than or equal to the minimum")
		}
		if maximum, ok := numericValue(schema["maximum"]); ok && number > maximum {
			return invalidArguments(propertyPath, "must be less than or equal to the maximum")
		}
	}

	if object, ok := value.(map[string]any); ok {
		if err := validateObject(schema, object, propertyPath); err != nil {
			return err
		}
	}

	if items, ok := asSchemaMap(schema["items"]); ok {
		if elements, ok := sliceValues(value); ok {
			for _, element := range elements {
				if err := validateSchemaValue(items, element, propertyPath); err != nil {
					return err
				}
			}
		}
	}

	return nil
}

func validateType(schemaType string, value any, propertyPath string) *domain.GatewayError {
	switch schemaType {
	case "string":
		if _, ok := value.(string); !ok {
			return invalidArguments(propertyPath, "must be a string")
		}
	case "integer":
		if !isInteger(value) {
			return invalidArguments(propertyPath, "must be an integer")
		}
	case "number":
		if _, ok := numericValue(value); !ok {
			return invalidArguments(propertyPath, "must be a number")
		}
	case "boolean":
		if _, ok := value.(bool); !ok {
			return invalidArguments(propertyPath, "must be a boolean")
		}
	case "object":
		if _, ok := value.(map[string]any); !ok {
			return invalidArguments(propertyPath, "must be an object")
		}
	case "array":
		if _, ok := sliceValues(value); !ok {
			return invalidArguments(propertyPath, "must be an array")
		}
	}
	return nil
}

func validateObject(schema map[string]any, object map[string]any, propertyPath string) *domain.GatewayError {
	properties, _ := asProperties(schema["properties"])

	for _, name := range requiredNames(schema["required"]) {
		if _, present := object[name]; !present {
			return invalidArguments(joinProperty(propertyPath, name), "is required")
		}
	}

	names := make([]string, 0, len(properties))
	for name := range properties {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		value, present := object[name]
		if !present {
			continue
		}
		if err := validateSchemaValue(properties[name], value, joinProperty(propertyPath, name)); err != nil {
			return err
		}
	}

	if additional, ok := schema["additionalProperties"].(bool); ok && !additional {
		for name := range object {
			if _, known := properties[name]; !known {
				// Unknown client field names are never echoed.
				return invalidArguments("", "unexpected additional argument")
			}
		}
	}
	return nil
}

func requiredNames(raw any) []string {
	switch typed := raw.(type) {
	case []any:
		names := make([]string, 0, len(typed))
		for _, value := range typed {
			if name, ok := value.(string); ok {
				names = append(names, name)
			}
		}
		return names
	case []string:
		return typed
	default:
		return nil
	}
}

func requiredNameSet(raw any) map[string]bool {
	names := requiredNames(raw)
	set := make(map[string]bool, len(names))
	for _, name := range names {
		set[name] = true
	}
	return set
}

func asProperties(raw any) (map[string]map[string]any, bool) {
	source, ok := asSchemaMap(raw)
	if !ok {
		return nil, false
	}
	properties := make(map[string]map[string]any, len(source))
	for name, value := range source {
		if schema, ok := asSchemaMap(value); ok {
			properties[name] = schema
		} else {
			properties[name] = nil
		}
	}
	return properties, true
}

func asSchemaMap(raw any) (map[string]any, bool) {
	switch typed := raw.(type) {
	case domain.JSONSchemaObject:
		return map[string]any(typed), true
	case map[string]any:
		return typed, true
	default:
		return nil, false
	}
}

func sliceValues(value any) ([]any, bool) {
	switch typed := value.(type) {
	case []any:
		return typed, true
	case []string:
		out := make([]any, len(typed))
		for i, element := range typed {
			out[i] = element
		}
		return out, true
	default:
		return nil, false
	}
}

func numericValue(value any) (float64, bool) {
	switch typed := value.(type) {
	case json.Number:
		number, err := typed.Float64()
		if err != nil {
			return 0, false
		}
		return number, true
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return 0, false
		}
		return typed, true
	case float32:
		number := float64(typed)
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return 0, false
		}
		return number, true
	case int:
		return float64(typed), true
	case int8:
		return float64(typed), true
	case int16:
		return float64(typed), true
	case int32:
		return float64(typed), true
	case int64:
		return float64(typed), true
	case uint:
		return float64(typed), true
	case uint8:
		return float64(typed), true
	case uint16:
		return float64(typed), true
	case uint32:
		return float64(typed), true
	case uint64:
		return float64(typed), true
	default:
		return 0, false
	}
}

func isInteger(value any) bool {
	switch typed := value.(type) {
	case json.Number:
		if _, err := typed.Int64(); err == nil {
			return true
		}
		number, ok := numericValue(typed)
		if !ok {
			return false
		}
		return math.Trunc(number) == number
	case float64:
		if math.IsNaN(typed) || math.IsInf(typed, 0) {
			return false
		}
		return math.Trunc(typed) == typed
	case float32:
		number := float64(typed)
		if math.IsNaN(number) || math.IsInf(number, 0) {
			return false
		}
		return math.Trunc(number) == number
	case int, int8, int16, int32, int64, uint, uint8, uint16, uint32, uint64:
		return true
	default:
		return false
	}
}

func matchesEnum(value any, allowed []any) bool {
	for _, candidate := range allowed {
		if scalarEqual(value, candidate) {
			return true
		}
	}
	return false
}

func scalarEqual(left, right any) bool {
	if leftNumber, ok := numericValue(left); ok {
		if rightNumber, ok := numericValue(right); ok {
			return leftNumber == rightNumber
		}
		return false
	}
	switch typed := left.(type) {
	case string:
		other, ok := right.(string)
		return ok && typed == other
	case bool:
		other, ok := right.(bool)
		return ok && typed == other
	case nil:
		return right == nil
	default:
		return false
	}
}

func joinProperty(prefix, name string) string {
	if prefix == "" {
		return name
	}
	return prefix + "." + name
}

// invalidArguments builds the field-level Validation/INVALID_ARGUMENTS error
// required by AC-0207-2. The unknown-field case passes an empty field path so
// client-supplied names are never echoed; it is reported under "arguments".
func invalidArguments(propertyPath, reason string) *domain.GatewayError {
	message := reason
	if propertyPath != "" {
		message = "property " + strconv.Quote(propertyPath) + " " + reason
	}
	field := propertyPath
	if field == "" {
		field = "arguments"
	}
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeInvalidArguments,
		Message:  message,
		Details:  []domain.FieldDetail{{Field: field, Reason: reason}},
	}
}

func cloneValue(value any) any {
	switch typed := value.(type) {
	case map[string]any:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = cloneValue(v)
		}
		return out
	case domain.JSONSchemaObject:
		out := make(map[string]any, len(typed))
		for k, v := range typed {
			out[k] = cloneValue(v)
		}
		return out
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneValue(item)
		}
		return out
	case []string:
		return append([]string(nil), typed...)
	default:
		return value
	}
}
