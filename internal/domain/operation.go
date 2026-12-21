// v0.2 管理操作内部日志事件（log-fields-v0.2.md §5、DD-v0.2.md §9、CR-V02-0011）。
// 仅领域层与标准库；不含用户主体字段（v0.2 无用户实体，v0.3 补主体审计表）。
package domain

// OperationKind identifies one management operation recorded in the v0.2
// internal operation log (log-fields-v0.2.md §5).
type OperationKind string

const (
	// OperationServiceBaseURLChanged records a Base URL change with the
	// redacted before/after values (NFR-0202-3, FR-0202-3).
	OperationServiceBaseURLChanged OperationKind = "service.base_url_changed"
	// OperationServiceStatusChanged records a service enable/disable
	// transition (NFR-0202-3).
	OperationServiceStatusChanged OperationKind = "service.status_changed"
	// OperationServerStatusChanged records a Server enable/disable
	// transition (log-fields-v0.2.md §5).
	OperationServerStatusChanged OperationKind = "server.status_changed"
	// OperationSensitiveFieldExposed records an explicitly confirmed
	// un-hiding of a sensitive output field (FR-0206-4, log-fields-v0.2.md §5).
	OperationSensitiveFieldExposed OperationKind = "output_mapping.sensitive_field_exposed"
	// OperationToolStatusChanged records a Published -> Disabled Tool
	// transition (REQ-0208/0209 disclose semantics).
	OperationToolStatusChanged OperationKind = "tool.status_changed"
	// OperationDeleteRejected records an application-layer rejection of a
	// delete while references exist (V2R-08, AC-0210-4).
	OperationDeleteRejected OperationKind = "delete.rejected"
)

// OperationReference lists one resource that blocked a delete. It carries
// identifiers only and never sensitive values.
type OperationReference struct {
	Kind string
	ID   string
}

// OperationEvent is one v0.2 internal management operation log record. It is
// not the v0.3 audit event table: it has no user/subject field because v0.2
// has no user entity. Adapter/logging generates ts and level at emit time and
// redacts every string value, including Base URLs. A write failure never fails
// the business operation (degraded log write).
type OperationEvent struct {
	Operation    OperationKind
	ResourceKind string
	ResourceID   string
	ResourceName string

	// Field is the sensitive output field path for
	// OperationSensitiveFieldExposed.
	Field string

	// FromBaseURL and ToBaseURL carry the previous and new Base URL for
	// OperationServiceBaseURLChanged; the sink redacts them before writing.
	FromBaseURL string
	ToBaseURL   string

	// StatusFrom and StatusTo carry the status transition for the status
	// change operations.
	StatusFrom string
	StatusTo   string

	// Confirmed is the explicit confirmation mark recorded for a forced
	// sensitive output field exposure (FR-0206-4).
	Confirmed bool

	// References lists the blocking references for OperationDeleteRejected.
	References []OperationReference
}
