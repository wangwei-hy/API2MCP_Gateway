// 领域实体与不变量：SpecDocument、Operation、Parameter、ToolView、InputSchemaConversion 与 ExecutionEvent。
// ExecutionEvent 的 8 个领域字段映射到日志 10 字段，ts 与 level 由日志适配器在 Emit 时补充。

// Package domain defines the in-process domain model for API2MCP Gateway
// v0.1. Every type here is a pure Go value or struct with no framework,
// transport, persistence or infrastructure dependency (ADR-0001). The model
// is built once during import and then read-only; it is never persisted.
//
// Authoritative contract: docs/design/contracts/domain-model-v0.1.md.
package domain

import "time"

// JSONPointer is a JSON Pointer (RFC 6901) into a document, for example
// "#/paths/~1pets/get". It identifies remote $ref locations or diagnostic
// positions without requiring the referenced content to be fetched.
type JSONPointer string

// JSONSchemaObject is an in-memory JSON Schema object.
//
// It is built once during import and is read-only afterwards. Serialization
// must go through encoding/json, which writes map keys in sorted order and
// therefore guarantees deterministic output; callers must not rely on Go map
// iteration order.
type JSONSchemaObject map[string]any

// SpecFormat identifies the source format of a local OpenAPI document.
type SpecFormat string

const (
	// FormatJSON marks an OpenAPI document in JSON format.
	FormatJSON SpecFormat = "json"
	// FormatYAML marks an OpenAPI document in YAML format.
	FormatYAML SpecFormat = "yaml"
)

// SpecDocument is the imported local OpenAPI document (REQ-0102).
//
// It holds the normalized in-memory spec context; network-fetched content is
// never stored. Data is read-only after construction.
type SpecDocument struct {
	// Path is the local source file path; it is never a URL.
	Path           string
	SHA256         string
	Title          string
	Version        string
	Format         SpecFormat
	OpenAPIVersion string
	// Data is the normalized spec context (in memory only).
	Data      map[string]any
	SizeBytes int64
	// RemoteRefLocations records remote or non-local $ref locations. They are
	// recorded only and never resolved or accessed (R-04).
	RemoteRefLocations []JSONPointer
}

// SpecSummary is the non-sensitive import summary (R-03).
//
// Format and OpenAPIVersion are deliberately plain strings per contract
// §3.2, not SpecFormat/enum types. OperationCount has a single authoritative
// source: ExtractionResult.Count from REQ-0103, filled in by orchestration.
type SpecSummary struct {
	FilePath       string
	SHA256         string
	Title          string
	Version        string
	Format         string
	OpenAPIVersion string
	SizeBytes      int64
	OperationCount int
}

// ParameterIn identifies where a parameter or property is bound.
//
// The contract defines two value sets: Parameter.In allows only
// path/query/header/cookie, while PropertyBinding.In allows only
// path/query/header/body. They are merged into one named type because both
// are location metadata over the same conceptual axis and the domain has no
// need for two identical string aliases; each consuming struct documents and
// enforces its own subset.
type ParameterIn string

const (
	// InPath is a path parameter or property binding.
	InPath ParameterIn = "path"
	// InQuery is a query parameter or property binding.
	InQuery ParameterIn = "query"
	// InHeader is a header parameter or property binding.
	InHeader ParameterIn = "header"
	// InCookie is a cookie parameter. It may be extracted and marked
	// unsupported, but is never mapped to a Tool input.
	InCookie ParameterIn = "cookie"
	// InBody is a request body property binding only; it is not a valid
	// Parameter.In value.
	InBody ParameterIn = "body"
)

// Parameter is an OpenAPI operation parameter (REQ-0103).
type Parameter struct {
	Name        string
	In          ParameterIn
	SchemaRef   string
	Required    bool
	Description string
	// Unsupported marks an unsupported structure such as a cookie parameter
	// or a remote $ref.
	Unsupported bool
}

// RequestBodyInfo describes an operation request body. v0.1 only executes
// JSON bodies; non-JSON media types are marked Supported=false with a
// DiagnosticReason{NonJSONBody}.
type RequestBodyInfo struct {
	MediaType string
	SchemaRef string
	Supported bool
}

// ResponseInfo records an operation response without accessing remote refs.
type ResponseInfo struct {
	Status      string
	Description string
	SchemaRef   string
}

// SecurityRequirement is an OpenAPI security requirement recorded verbatim.
// It never participates in authentication or authorization decisions (v0.1
// has neither), and must not be used to forward client credentials.
type SecurityRequirement struct {
	Scheme string
	Scopes []string
}

// Operation is an extracted OpenAPI operation (REQ-0103, twelve fields).
//
// Security uses []SecurityRequirement rather than the DD §3.3 code sketch
// "SecurityRaw any": the approved contract (domain-model-v0.1.md §3.3) is
// authoritative here, so SecurityRaw is intentionally not retained.
type Operation struct {
	Path        string
	Method      string
	OperationID string
	Summary     string
	Description string
	Parameters  []Parameter
	RequestBody *RequestBodyInfo
	Responses   []ResponseInfo
	Security    []SecurityRequirement
	Deprecated  bool
	// CountKey is the stable sort/lookup key: Method + " " + Path.
	CountKey string
	// Unsupported lists diagnostic markers; they are never returned to
	// clients as error codes.
	Unsupported []DiagnosticReason
}

// ToolView is the immutable Tool definition derived from an Operation plus
// its input schema (REQ-0103/0104, R-02). It has no Draft/Published/Disabled
// state and no version field (ADR-0004).
type ToolView struct {
	Name        string
	Description string
	InputSchema JSONSchemaObject
	Bindings    []PropertyBinding
	// OperationKey points at the source Operation's CountKey.
	OperationKey string
}

// InputSchemaConversion is the deterministic result of converting an
// operation's inputs into one JSON Schema object (REQ-0104, R-05).
type InputSchemaConversion struct {
	JSONSchema  JSONSchemaObject
	Bindings    []PropertyBinding
	Unsupported []DiagnosticReason
}

// PropertyBinding is the authoritative location metadata for one input
// schema property. Name must match the source document exactly; renames are
// forbidden.
type PropertyBinding struct {
	Name        string
	In          ParameterIn
	BodyPointer string
	Required    bool
	SourceRef   string
}

// DiagnosticReason is a diagnostic marker enum, separate from
// GatewayError.Code (AR-05). It is used only for marking, filtering and
// warnings; it is never returned to clients and never enters MCP data.code.
type DiagnosticReason string

const (
	ReasonRemoteRef                   DiagnosticReason = "RemoteRef"
	ReasonCookieParam                 DiagnosticReason = "CookieParam"
	ReasonNonJSONBody                 DiagnosticReason = "NonJSONBody"
	ReasonCompositionKeyword          DiagnosticReason = "CompositionKeyword"
	ReasonCircularRef                 DiagnosticReason = "CircularRef"
	ReasonMissingRefTarget            DiagnosticReason = "MissingRefTarget"
	ReasonDuplicatePropertyName       DiagnosticReason = "DuplicatePropertyName"
	ReasonSensitiveParameterName      DiagnosticReason = "SensitiveParameterName"
	ReasonMissingOrDerivedOperationID DiagnosticReason = "MissingOrDerivedOperationID"
)

// Warning is an actionable, redacted diagnostic message. It must not contain
// full document bodies or sensitive values.
type Warning struct {
	Code     DiagnosticReason
	Location JSONPointer
	Message  string
}

// ExecutionPhase is the stage of a tools/call execution.
type ExecutionPhase string

const (
	PhaseMCP        ExecutionPhase = "mcp"
	PhaseValidation ExecutionPhase = "validation"
	PhaseUpstream   ExecutionPhase = "upstream"
	PhaseResult     ExecutionPhase = "result"
)

// ResultStatus is the outcome of an execution event.
type ResultStatus string

const (
	ResultSuccess ResultStatus = "success"
	ResultFailure ResultStatus = "failure"
)

// ExecutionEvent is one execution log event (REQ-0107).
//
// It has exactly eight domain fields. The contract §3.9 types ErrorCategory
// as string; this struct uses the named ErrorCategory type instead. Its
// underlying type is string, so its serialized value is identical. The
// complete ten-field log record adds ts and level at Emit time; those are
// generated by adapter/logging and are not domain fields. All text must be
// redacted before it is written.
type ExecutionEvent struct {
	CorrelationID  string
	Phase          ExecutionPhase
	Tool           string
	StartedAt      time.Time
	DurationMS     int64
	ResultStatus   ResultStatus
	ErrorCategory  ErrorCategory
	UpstreamStatus int
}
