// 领域实体与不变量：SpecDocument、Operation、Parameter、ToolView、InputSchemaConversion 与 ExecutionEvent。
// ExecutionEvent 的 12 个领域字段映射到日志 14 字段（v0.1 十字段 + v0.2 四个可选字段），
// ts 与 level 由日志适配器在 Emit 时补充（CR-V02-0004）。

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
	Data map[string]any
	// RawSpec is the exact byte content read from the local spec file
	// (CR-V02-0002). It carries the original document to import persistence
	// (SpecVersion.RawSpec); Data keeps its normalized in-memory meaning and
	// RawSpec is never part of MCP Tool output or any network request.
	RawSpec   []byte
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

// Operation is an extracted OpenAPI operation (REQ-0103, REQ-0210).
//
// v0.2 adds the persisted identity fields ID and SpecVersionID; the remaining
// twelve fields keep their v0.1 meaning. Security uses
// []SecurityRequirement rather than the DD §3.3 code sketch "SecurityRaw
// any": the approved contract is authoritative here, so SecurityRaw is
// intentionally not retained.
type Operation struct {
	ID            string
	SpecVersionID string
	Path          string
	Method        string
	OperationID   string
	Summary       string
	Description   string
	Parameters    []Parameter
	RequestBody   *RequestBodyInfo
	Responses     []ResponseInfo
	Security      []SecurityRequirement
	Deprecated    bool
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
	// PhaseOutput is the output mapping stage between upstream and result
	// (log-fields-v0.2 §2, CR-V02-0009).
	PhaseOutput ExecutionPhase = "output"
)

// ResultStatus is the outcome of an execution event.
type ResultStatus string

const (
	ResultSuccess ResultStatus = "success"
	ResultFailure ResultStatus = "failure"
)

// ExecutionEvent is one execution log event (REQ-0107).
//
// It has exactly twelve domain fields: the eight v0.1 fields plus four
// optional v0.2 fields (Test, ServerID, ServerName, Warning) added by
// CR-V02-0004. The contract §3.9 types ErrorCategory as string; this struct
// uses the named ErrorCategory type instead. Its underlying type is string, so
// its serialized value is identical. The complete fourteen-field log record
// adds ts and level at Emit time; those are generated by adapter/logging and
// are not domain fields. Zero values of the four optional v0.2 fields are
// omitted from the log record so the v0.1 ten-field line stays unchanged. All
// text must be redacted before it is written.
type ExecutionEvent struct {
	CorrelationID  string
	Phase          ExecutionPhase
	Tool           string
	StartedAt      time.Time
	DurationMS     int64
	ResultStatus   ResultStatus
	ErrorCategory  ErrorCategory
	UpstreamStatus int

	// v0.2 optional fields (log-fields-v0.2.md §2, CR-V02-0004).
	// Test marks a test-workbench call; ServerID/ServerName identify the
	// routed MCP Server; Warning carries a fixed warning marker such as
	// NON_LOOPBACK_NO_AUTH. False/empty values are not emitted.
	Test       bool
	ServerID   string
	ServerName string
	Warning    string
}

// ServiceStatus is the lifecycle state of an ApiService
// (domain-model-v0.2.md §2).
type ServiceStatus string

const (
	// ServiceStatusActive means the service and its Tools are eligible to be
	// visible and callable (subject to the remaining visibility predicates).
	ServiceStatusActive ServiceStatus = "Active"
	// ServiceStatusDisabled means every Tool sourced from the service is not
	// visible and cannot be called; re-enabling does not alter published
	// versions.
	ServiceStatusDisabled ServiceStatus = "Disabled"
)

// Valid reports whether s is a defined ServiceStatus value.
func (s ServiceStatus) Valid() bool {
	return s == ServiceStatusActive || s == ServiceStatusDisabled
}

// CanTransitionTo reports whether the service state machine permits a
// transition from s to next: Active <-> Disabled (DD §5.2).
func (s ServiceStatus) CanTransitionTo(next ServiceStatus) bool {
	switch s {
	case ServiceStatusActive:
		return next == ServiceStatusDisabled
	case ServiceStatusDisabled:
		return next == ServiceStatusActive
	default:
		return false
	}
}

// ApiService is the persisted API service metadata (REQ-0202,
// domain-model-v0.2.md §2). Same-name services are allowed; uniqueness is
// enforced on ToolDraft, McpServer and SpecVersion instead.
type ApiService struct {
	ID          string
	Name        string
	Description string
	Tags        []string
	BaseURL     string
	Status      ServiceStatus
	CreatedAt   time.Time
	UpdatedAt   time.Time
	// ActiveCredentialID optionally points at the single active Credential
	// used by this service (domain-model-v0.3.md §3).
	ActiveCredentialID *string
}

// ParseReport holds the non-fatal diagnostics produced while importing an
// OpenAPI document. Diagnostics use DiagnosticReason markers only and are
// never returned as GatewayError.Code values.
type ParseReport struct {
	Diagnostics []DiagnosticReason
}

// SpecVersion is one immutable imported OpenAPI document belonging to an
// ApiService (REQ-0202/REQ-0210, domain-model-v0.2.md §3).
// unique(service_id, version); imported content is insert-only.
type SpecVersion struct {
	ID             string
	ServiceID      string
	Version        string
	RawSpec        []byte
	SHA256         string
	Title          string
	Format         string
	OpenAPIVersion string
	SizeBytes      int64
	ParseReport    ParseReport
	CreatedAt      time.Time
}

// ToolStatus is the single mutable Tool state (ADR-0013, V2R-04).
// There is deliberately no separate Enabled field: "Published and enabled"
// is normalized to Status == ToolStatusPublished.
type ToolStatus string

const (
	// ToolStatusDraft means the Tool has not been published yet.
	ToolStatusDraft ToolStatus = "Draft"
	// ToolStatusPublished means the Tool is published and, when the remaining
	// visibility predicates hold, visible on its associated Servers.
	ToolStatusPublished ToolStatus = "Published"
	// ToolStatusDisabled means the Tool is removed from tools/list and calls
	// are rejected with zero upstream requests.
	ToolStatusDisabled ToolStatus = "Disabled"
)

// Valid reports whether s is a defined ToolStatus value.
func (s ToolStatus) Valid() bool {
	switch s {
	case ToolStatusDraft, ToolStatusPublished, ToolStatusDisabled:
		return true
	default:
		return false
	}
}

// IsPublished reports whether the Tool is in the Published state. It is
// equivalent to the PRD "Published and Enabled" wording (ADR-0013).
func (s ToolStatus) IsPublished() bool {
	return s == ToolStatusPublished
}

// IsDisabled reports whether the Tool is in the Disabled state.
func (s ToolStatus) IsDisabled() bool {
	return s == ToolStatusDisabled
}

// CanTransitionTo reports whether the Tool state machine permits a
// transition from s to next (domain-model-v0.2.md §5):
//
//	Draft --publish--> Published --disable--> Disabled --publish(v+1)--> Published
func (s ToolStatus) CanTransitionTo(next ToolStatus) bool {
	switch s {
	case ToolStatusDraft:
		return next == ToolStatusPublished
	case ToolStatusPublished:
		return next == ToolStatusDisabled
	case ToolStatusDisabled:
		return next == ToolStatusPublished
	default:
		return false
	}
}

// ToolDraft is the editable Tool definition (REQ-0204/REQ-0208,
// domain-model-v0.2.md §5). Status is the single authoritative mutable
// visibility state; there is intentionally no Enabled field.
type ToolDraft struct {
	ID                  string
	TargetServerID      string
	Name                string
	Description         string
	SourceOperationID   string
	SourceSpecVersionID string
	Status              ToolStatus
	InputSchema         JSONSchemaObject
	CreatedAt           time.Time
	UpdatedAt           time.Time
}

// ParameterLocation is the upstream location targeted by a ParameterMapping.
type ParameterLocation string

const (
	LocationPath   ParameterLocation = "path"
	LocationQuery  ParameterLocation = "query"
	LocationHeader ParameterLocation = "header"
	LocationBody   ParameterLocation = "body"
)

// Valid reports whether l is a supported ParameterMapping location.
func (l ParameterLocation) Valid() bool {
	switch l {
	case LocationPath, LocationQuery, LocationHeader, LocationBody:
		return true
	default:
		return false
	}
}

// ParameterMapping maps one Tool input parameter to a unique upstream
// location and field path (REQ-0205, domain-model-v0.2.md §8).
//
// CredentialRefID is a format-only placeholder (^[A-Za-z0-9_-]{1,64}$). It
// never carries a credential value and is never resolved, stored or encrypted.
type ParameterMapping struct {
	Name            string
	RenamedTo       string
	Type            string
	Required        bool
	DefaultValue    any
	EnumValues      []any
	Location        ParameterLocation
	TargetField     string
	Hidden          bool
	CredentialRefID *string
}

// OutputMapping configures how one upstream response field is exposed in the
// Tool result (REQ-0206, domain-model-v0.2.md §9).
type OutputMapping struct {
	FieldPath string
	NewName   string
	Hidden    bool
	Sensitive bool
}

// ToolSnapshot is the immutable content snapshot captured at publish time
// (REQ-0208, domain-model-v0.2.md §7). It contains content only and
// deliberately has no Status or Enabled field: visibility reads the current
// ToolDraft.Status instead (A2-ARCH-01).
type ToolSnapshot struct {
	Name                string
	Description         string
	InputSchema         JSONSchemaObject
	Bindings            []PropertyBinding
	ParameterMappings   []ParameterMapping
	OutputMappings      []OutputMapping
	SourceOperationID   string
	SourceSpecVersionID string
	CredentialRefIDs    []string
	ProtocolMetadata    map[string]any
}

// Clone returns a deep copy that shares no mutable map, slice or pointer with
// the receiver (FR-0208-6).
func (s ToolSnapshot) Clone() ToolSnapshot {
	out := ToolSnapshot{
		Name:                s.Name,
		Description:         s.Description,
		SourceOperationID:   s.SourceOperationID,
		SourceSpecVersionID: s.SourceSpecVersionID,
	}
	if s.InputSchema != nil {
		out.InputSchema = cloneStringAnyMap(s.InputSchema)
	}
	if s.Bindings != nil {
		out.Bindings = append([]PropertyBinding(nil), s.Bindings...)
	}
	if s.ParameterMappings != nil {
		out.ParameterMappings = make([]ParameterMapping, len(s.ParameterMappings))
		for i, m := range s.ParameterMappings {
			out.ParameterMappings[i] = cloneParameterMapping(m)
		}
	}
	if s.OutputMappings != nil {
		out.OutputMappings = append([]OutputMapping(nil), s.OutputMappings...)
	}
	if s.CredentialRefIDs != nil {
		out.CredentialRefIDs = append([]string(nil), s.CredentialRefIDs...)
	}
	if s.ProtocolMetadata != nil {
		out.ProtocolMetadata = cloneStringAnyMap(s.ProtocolMetadata)
	}
	return out
}

func cloneParameterMapping(m ParameterMapping) ParameterMapping {
	out := m
	if m.DefaultValue != nil {
		out.DefaultValue = cloneAnyValue(m.DefaultValue)
	}
	if m.EnumValues != nil {
		out.EnumValues = make([]any, len(m.EnumValues))
		for i, v := range m.EnumValues {
			out.EnumValues[i] = cloneAnyValue(v)
		}
	}
	if m.CredentialRefID != nil {
		ref := *m.CredentialRefID
		out.CredentialRefID = &ref
	}
	return out
}

func cloneStringAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAnyValue(v)
	}
	return out
}

func cloneAnyValue(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return cloneStringAnyMap(typed)
	case JSONSchemaObject:
		return JSONSchemaObject(cloneStringAnyMap(typed))
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneAnyValue(item)
		}
		return out
	case []string:
		return append([]string(nil), typed...)
	case []map[string]any:
		out := make([]map[string]any, len(typed))
		for i, item := range typed {
			out[i] = cloneStringAnyMap(item)
		}
		return out
	default:
		return v
	}
}

// PublishedToolVersion is one immutable published snapshot of a ToolDraft
// (REQ-0208, domain-model-v0.2.md §7). unique(tool_id, version); published
// versions are written once and never modified (RESOURCE_IMMUTABLE).
type PublishedToolVersion struct {
	ID        string
	ToolID    string
	Version   int
	Snapshot  ToolSnapshot
	CreatedAt time.Time
}

// McpServerTransportStreamableHTTP is the only supported MCP Server
// transport (domain-model-v0.2.md §10).
const McpServerTransportStreamableHTTP = "streamable_http"

// McpServer is one path-routed Streamable HTTP MCP Server
// (REQ-0209, domain-model-v0.2.md §10).
type McpServer struct {
	ID        string
	Name      string
	Endpoint  string
	Transport string
	Enabled   bool
	CreatedAt time.Time
	UpdatedAt time.Time
}

// ServerToolAssociation links an McpServer to a ToolDraft
// (REQ-0209, domain-model-v0.2.md §10). Association records are retained
// when a Tool is disabled; visibility is determined by ToolDraft.Status.
type ServerToolAssociation struct {
	ID        string
	ServerID  string
	ToolID    string
	CreatedAt time.Time
}

// ValidCredentialRefID reports whether id matches the contractual
// CredentialRefID placeholder format ^[A-Za-z0-9_-]{1,64}$ (V2R-11).
func ValidCredentialRefID(id string) bool {
	if len(id) == 0 || len(id) > 64 {
		return false
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') ||
			(c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return false
	}
	return true
}

// Validate enforces the domain value-object invariants of ParameterMapping.
// Application-level permissions and cross-entity rules are enforced by the
// mapping use case; this method checks only local shape and exclusivity.
func (m ParameterMapping) Validate() error {
	if m.Name == "" {
		return NewError(CategoryValidation, CodeUnsupportedMapping, "parameter mapping name is required")
	}
	if !m.Location.Valid() {
		return NewError(CategoryValidation, CodeUnsupportedMapping, "parameter mapping location must be path, query, header or body")
	}
	if m.TargetField == "" {
		return NewError(CategoryValidation, CodeUnsupportedMapping, "parameter mapping target field is required")
	}
	if m.CredentialRefID != nil && !ValidCredentialRefID(*m.CredentialRefID) {
		return NewError(CategoryValidation, CodeInvalidCredentialRef, "credential reference placeholder is invalid")
	}
	if m.Hidden && m.CredentialRefID != nil && m.DefaultValue != nil {
		return NewError(CategoryValidation, CodeUnsupportedMapping, "hidden parameter cannot combine a fixed value with a credential reference placeholder")
	}
	return nil
}

// Validate enforces the domain value-object invariants of OutputMapping.
func (m OutputMapping) Validate() error {
	if m.FieldPath == "" {
		return NewError(CategoryValidation, CodeUnsupportedMapping, "output mapping field path is required")
	}
	return nil
}

// ServiceActive reports whether the service is active.
func ServiceActive(service ApiService) bool {
	return service.Status == ServiceStatusActive
}

// Visible evaluates the authoritative visibility predicate
// (domain-model-v0.2.md §10, DD §6.2):
//
//	Visible = server.Enabled
//	          && tool.Status == Published
//	          && AssociationExists
//	          && ServiceActive
//
// tool.Status is always the current ToolDraft.Status; ToolSnapshot never
// carries mutable status.
func Visible(tool ToolDraft, server McpServer, associationExists bool, service ApiService) bool {
	return server.Enabled &&
		tool.Status == ToolStatusPublished &&
		associationExists &&
		ServiceActive(service)
}
