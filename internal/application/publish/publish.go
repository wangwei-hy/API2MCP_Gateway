// Tool 发布/停用用例（REQ-0208）：五项发布前校验、UnitOfWork 事务、
// 不可变发布快照与重发布新版本。
// 可见性唯一权威仍是 ToolDraft.Status（快照不含 Status/Enabled）。
// 本包只依赖标准库、domain 与 ports，不访问 adapter、不解析凭证值。

// Package publish implements the Tool publish/disable use cases
// (REQ-0208, module-interfaces-v0.2.md §3.3, ADR-0013). It depends only on
// the standard library, internal/domain and internal/application/ports.
//
// Publish runs five pre-publish validations inside one UnitOfWork.Within
// transaction: Input Schema, parameter mapping completeness, output mapping
// validity, source Operation/SpecVersion existence with an active source
// service, and CredentialRefID placeholder format. Any failure returns
// PUBLISH_VALIDATION_FAILED with field-level details and performs no write.
// On success a deep-copied immutable ToolSnapshot is stored as the next
// PublishedToolVersion and the draft status becomes Published atomically.
//
// Disable transitions Published -> Disabled inside a UnitOfWork.Within
// transaction, optionally invoking the DissolveOnDisable association hook.
// Association history and published versions are never deleted; visibility
// is decided solely by the current ToolDraft.Status.
package publish

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

// Bounds for output mapping field paths, mirrored from the mapping use case
// (NFR-0206-1). A stored path that violates the bounds fails publish validation.
const (
	maxOutputPathLength = 512
	maxOutputPathDepth  = 32
)

// frozen MCP protocol metadata recorded in every published snapshot.
const (
	protocolVersion       = "2025-06-18"
	protocolMetadataKeyPV = "protocol_version"
	protocolMetadataKeyTr = "transport"
)

// PublishUseCase is the approved application interface for publishing and
// disabling Tools (module-interfaces-v0.2.md §3.3).
type PublishUseCase interface {
	Publish(ctx context.Context, draftID string) (*domain.PublishedToolVersion, error)
	Disable(ctx context.Context, draftID string) error
}

// UseCase implements PublishUseCase through the UnitOfWork port. It owns no
// I/O and never imports adapter, transport or persistence packages directly.
type UseCase struct {
	uow   ports.UnitOfWork
	opLog ports.OperationEventSink
	newID func() (string, error)
	now   func() time.Time
}

// Option customizes a publish UseCase.
type Option func(*UseCase)

// WithOperationLog injects the v0.2 management operation log sink
// (log-fields-v0.2.md §5, CR-V02-0011). A nil sink disables the log; a write
// failure degrades and never fails the publish operation.
func WithOperationLog(sink ports.OperationEventSink) Option {
	return func(u *UseCase) {
		u.opLog = sink
	}
}

var _ PublishUseCase = (*UseCase)(nil)

// NewUseCase builds a publish use case backed by uow. A nil uow is reported as
// Internal/INTERNAL at call time instead of panicking.
func NewUseCase(uow ports.UnitOfWork, opts ...Option) *UseCase {
	u := &UseCase{
		uow:   uow,
		newID: randomID,
		now:   func() time.Time { return time.Now().UTC() },
	}
	for _, opt := range opts {
		if opt != nil {
			opt(u)
		}
	}
	return u
}

// Publish validates the draft against the five publish rules and, on success,
// creates the next immutable PublishedToolVersion and marks the draft
// Published in one UnitOfWork.Within transaction. Draft and Disabled drafts may
// be published; an already Published draft is rejected with RESOURCE_IMMUTABLE
// (it must be disabled first). Any validation failure returns
// PUBLISH_VALIDATION_FAILED with field-level details and performs no write.
// Any persistence failure rolls the whole transaction back, leaving the draft
// unchanged and no partial published version.
func (u *UseCase) Publish(ctx context.Context, draftID string) (*domain.PublishedToolVersion, error) {
	if err := u.ready(); err != nil {
		return nil, err
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if strings.TrimSpace(draftID) == "" {
		return nil, fieldValidationError("id", "tool draft id is required")
	}

	versionID, err := u.generateID()
	if err != nil {
		return nil, internalError("failed to generate a published version identifier")
	}

	var published *domain.PublishedToolVersion
	err = u.uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.Tools == nil || repos.ParameterMappings == nil || repos.OutputMappings == nil ||
			repos.Operations == nil || repos.Specs == nil || repos.Services == nil {
			return internalError("publish use case requires tool, mapping, operation, spec and service repositories")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		draft, err := repos.Tools.GetDraft(ctx, draftID)
		if err != nil {
			return translateNotFound(err, "tool draft not found")
		}
		if draft == nil {
			return notFoundError()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !draft.Status.CanTransitionTo(domain.ToolStatusPublished) {
			return publishStateError(draft.Status)
		}

		parameterMappings, err := repos.ParameterMappings.List(ctx, draftID)
		if err != nil {
			return err
		}
		outputMappings, err := repos.OutputMappings.List(ctx, draftID)
		if err != nil {
			return err
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		operation, details, err := u.validateSource(ctx, repos, draft)
		if err != nil {
			return err
		}
		details = append(details, validateInputSchema(draft.InputSchema)...)
		details = append(details, validateParameterMappings(parameterMappings, operation)...)
		details = append(details, validateOutputMappings(outputMappings)...)
		if len(details) > 0 {
			return publishValidationError(details)
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		latest, err := repos.Tools.LatestPublished(ctx, draftID)
		if err != nil && !domain.HasCode(err, domain.CodeNotFound) {
			return err
		}
		if err != nil || latest == nil {
			latest = nil
		}
		nextVersion := 1
		if latest != nil {
			nextVersion = latest.Version + 1
		}
		if err := ctx.Err(); err != nil {
			return err
		}

		now := u.nowUTC()
		version := domain.PublishedToolVersion{
			ID:        versionID,
			ToolID:    draft.ID,
			Version:   nextVersion,
			Snapshot:  buildSnapshot(*draft, parameterMappings, outputMappings),
			CreatedAt: now,
		}
		if err := repos.Tools.CreatePublishedVersion(ctx, &version); err != nil {
			return err
		}
		updated := *draft
		updated.Status = domain.ToolStatusPublished
		updated.UpdatedAt = now
		if err := repos.Tools.UpdateDraft(ctx, &updated); err != nil {
			return translateNotFound(err, "tool draft not found")
		}

		result := version
		result.Snapshot = version.Snapshot.Clone()
		published = &result
		return nil
	})
	if err != nil {
		return nil, normalizeError(err)
	}
	if published == nil {
		return nil, internalError("tool publish completed without a result")
	}
	return published, nil
}

// Disable transitions a Published Tool to Disabled inside one
// UnitOfWork.Within transaction. Draft and already Disabled tools are rejected
// with PUBLISH_CONFLICT. When the Server repository is supplied, the
// DissolveOnDisable association hook runs in the same transaction; historical
// association rows and published versions are retained (A2-ARCH-10), and the
// visibility authority remains ToolDraft.Status.
func (u *UseCase) Disable(ctx context.Context, draftID string) error {
	if err := u.ready(); err != nil {
		return err
	}
	ctx = normalizeContext(ctx)
	if err := ctx.Err(); err != nil {
		return err
	}
	if strings.TrimSpace(draftID) == "" {
		return fieldValidationError("id", "tool draft id is required")
	}

	var previousStatus domain.ToolStatus
	err := u.uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.Tools == nil {
			return internalError("publish use case requires a tool repository")
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		draft, err := repos.Tools.GetDraft(ctx, draftID)
		if err != nil {
			return translateNotFound(err, "tool draft not found")
		}
		if draft == nil {
			return notFoundError()
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if !draft.Status.CanTransitionTo(domain.ToolStatusDisabled) {
			return disableStateError(draft.Status)
		}
		updated := *draft
		updated.Status = domain.ToolStatusDisabled
		updated.UpdatedAt = u.nowUTC()
		if err := repos.Tools.UpdateDraft(ctx, &updated); err != nil {
			return translateNotFound(err, "tool draft not found")
		}
		if repos.Servers != nil {
			if err := repos.Servers.DissolveOnDisable(ctx, draftID); err != nil {
				return err
			}
		}
		previousStatus = draft.Status
		return nil
	})
	if err != nil {
		return normalizeError(err)
	}
	u.logOperation(ctx, domain.OperationEvent{
		Operation:    domain.OperationToolStatusChanged,
		ResourceKind: "tool",
		ResourceID:   draftID,
		StatusFrom:   string(previousStatus),
		StatusTo:     string(domain.ToolStatusDisabled),
	})
	return nil
}

// logOperation writes one management operation log record; a nil sink or a
// degraded write never fails the publish operation.
func (u *UseCase) logOperation(ctx context.Context, e domain.OperationEvent) {
	if u == nil || u.opLog == nil {
		return
	}
	_ = u.opLog.EmitOperation(ctx, e)
}

func (u *UseCase) ready() error {
	if u == nil {
		return internalError("publish use case is not initialized")
	}
	if u.uow == nil {
		return internalError("publish use case is missing a unit of work")
	}
	return nil
}

func (u *UseCase) generateID() (string, error) {
	generator := u.newID
	if generator == nil {
		generator = randomID
	}
	id, err := generator()
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(id) == "" {
		return "", errors.New("generated identifier is empty")
	}
	return id, nil
}

func (u *UseCase) nowUTC() time.Time {
	if u.now == nil {
		return time.Now().UTC()
	}
	return u.now()
}

func randomID() (string, error) {
	var raw [16]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", err
	}
	return hex.EncodeToString(raw[:]), nil
}

// ---------------------------------------------------------------------------
// Five pre-publish validations.
// ---------------------------------------------------------------------------

// validateSource checks validation (d): the source Operation and SpecVersion
// exist and the SpecVersion's API service is active. Repository NOT_FOUND
// responses become field-level validation details; other errors (e.g. database
// unavailable or context cancellation) propagate so the transaction rolls back.
// The Operation is returned even when a later source detail was recorded so
// parameter completeness can still be evaluated.
func (u *UseCase) validateSource(ctx context.Context, repos ports.Repositories, draft *domain.ToolDraft) (*domain.Operation, []domain.FieldDetail, error) {
	var details []domain.FieldDetail
	var operation *domain.Operation

	if strings.TrimSpace(draft.SourceOperationID) == "" {
		details = append(details, domain.FieldDetail{
			Field:  "source_operation_id",
			Reason: "source operation id is required before publish",
		})
	} else {
		op, err := repos.Operations.Get(ctx, draft.SourceOperationID)
		switch {
		case err != nil && domain.HasCode(err, domain.CodeNotFound):
			details = append(details, domain.FieldDetail{
				Field:  "source_operation_id",
				Reason: "source operation does not exist",
			})
		case err != nil:
			return nil, nil, err
		case op == nil:
			details = append(details, domain.FieldDetail{
				Field:  "source_operation_id",
				Reason: "source operation does not exist",
			})
		default:
			operation = op
			if op.SpecVersionID != "" && op.SpecVersionID != draft.SourceSpecVersionID {
				details = append(details, domain.FieldDetail{
					Field:  "source_operation_id",
					Reason: "source operation does not belong to the draft source spec version",
				})
			}
		}
	}

	if strings.TrimSpace(draft.SourceSpecVersionID) == "" {
		details = append(details, domain.FieldDetail{
			Field:  "source_spec_version_id",
			Reason: "source spec version id is required before publish",
		})
		return operation, details, nil
	}
	spec, err := repos.Specs.Get(ctx, draft.SourceSpecVersionID)
	switch {
	case err != nil && domain.HasCode(err, domain.CodeNotFound):
		details = append(details, domain.FieldDetail{
			Field:  "source_spec_version_id",
			Reason: "source spec version does not exist",
		})
		return operation, details, nil
	case err != nil:
		return nil, nil, err
	case spec == nil:
		details = append(details, domain.FieldDetail{
			Field:  "source_spec_version_id",
			Reason: "source spec version does not exist",
		})
		return operation, details, nil
	}

	if strings.TrimSpace(spec.ServiceID) == "" {
		details = append(details, domain.FieldDetail{
			Field:  "source_service",
			Reason: "source spec version has no API service",
		})
		return operation, details, nil
	}
	service, err := repos.Services.Get(ctx, spec.ServiceID)
	switch {
	case err != nil && domain.HasCode(err, domain.CodeNotFound):
		details = append(details, domain.FieldDetail{
			Field:  "source_service",
			Reason: "source API service does not exist",
		})
	case err != nil:
		return nil, nil, err
	case service == nil:
		details = append(details, domain.FieldDetail{
			Field:  "source_service",
			Reason: "source API service does not exist",
		})
	case !domain.ServiceActive(*service):
		details = append(details, domain.FieldDetail{
			Field:  "source_service",
			Reason: "source API service is disabled",
		})
	}
	return operation, details, nil
}

// validateInputSchema checks validation (a): the snapshot input schema must be
// an object schema with additionalProperties=false, an object properties map
// and a required list whose entries are strings present in properties.
func validateInputSchema(schema domain.JSONSchemaObject) []domain.FieldDetail {
	var details []domain.FieldDetail
	if len(schema) == 0 {
		return append(details, domain.FieldDetail{
			Field:  "input_schema",
			Reason: "input schema is required before publish",
		})
	}

	rawType, ok := schema["type"]
	schemaType, typeOK := rawType.(string)
	if !ok || !typeOK || schemaType != "object" {
		details = append(details, domain.FieldDetail{
			Field:  "input_schema.type",
			Reason: "input schema type must be object",
		})
	}

	rawAdditional, ok := schema["additionalProperties"]
	additional, additionalOK := rawAdditional.(bool)
	if !ok || !additionalOK || additional {
		details = append(details, domain.FieldDetail{
			Field:  "input_schema.additionalProperties",
			Reason: "input schema additionalProperties must be false",
		})
	}

	properties := map[string]any{}
	rawProperties, hasProperties := schema["properties"]
	if !hasProperties {
		details = append(details, domain.FieldDetail{
			Field:  "input_schema.properties",
			Reason: "input schema properties object is required",
		})
	} else {
		props, ok := asStringAnyMap(rawProperties)
		if !ok || props == nil {
			details = append(details, domain.FieldDetail{
				Field:  "input_schema.properties",
				Reason: "input schema properties must be an object",
			})
		} else {
			properties = props
			for name, value := range props {
				if strings.TrimSpace(name) == "" {
					details = append(details, domain.FieldDetail{
						Field:  "input_schema.properties",
						Reason: "input schema property name must not be blank",
					})
					continue
				}
				propSchema, ok := asStringAnyMap(value)
				if !ok || propSchema == nil {
					details = append(details, domain.FieldDetail{
						Field:  "input_schema.properties." + name,
						Reason: "input schema property definition must be an object",
					})
				}
			}
		}
	}

	rawRequired, hasRequired := schema["required"]
	if !hasRequired {
		return details
	}
	required, ok := stringList(rawRequired)
	if !ok {
		return append(details, domain.FieldDetail{
			Field:  "input_schema.required",
			Reason: "input schema required must be an array of property names",
		})
	}
	seen := make(map[string]struct{}, len(required))
	for _, name := range required {
		if strings.TrimSpace(name) == "" {
			details = append(details, domain.FieldDetail{
				Field:  "input_schema.required",
				Reason: "input schema required entries must be non-empty strings",
			})
			continue
		}
		if _, duplicate := seen[name]; duplicate {
			details = append(details, domain.FieldDetail{
				Field:  "input_schema.required",
				Reason: fmt.Sprintf("input schema required entry %q is duplicated", name),
			})
			continue
		}
		seen[name] = struct{}{}
		if _, exists := properties[name]; !exists {
			details = append(details, domain.FieldDetail{
				Field:  "input_schema.required",
				Reason: fmt.Sprintf("required property %q is not defined in input schema properties", name),
			})
		}
	}
	return details
}

// validateParameterMappings checks validation (b) and (e): every mapping row is
// structurally valid, tool parameter names/effective names are unique, path
// variables are mapped at most once, every CredentialRefID placeholder is
// non-empty and matches [A-Za-z0-9_-]{1,64}, and every required upstream
// Operation parameter is covered by a mapping (a hidden fixed value satisfies
// it; a credential placeholder alone does not, U2-ARCH-03).
func validateParameterMappings(ms []domain.ParameterMapping, operation *domain.Operation) []domain.FieldDetail {
	var details []domain.FieldDetail
	names := make(map[string]int, len(ms))
	effectiveNames := make(map[string]int, len(ms))
	pathVariables := make(map[string]int)

	for i, m := range ms {
		prefix := fmt.Sprintf("parameter_mappings[%d]", i)

		if strings.TrimSpace(m.Name) == "" {
			details = append(details, domain.FieldDetail{
				Field:  prefix + ".name",
				Reason: "parameter mapping name is required",
			})
		}
		if !m.Location.Valid() {
			details = append(details, domain.FieldDetail{
				Field:  prefix + ".location",
				Reason: "parameter mapping location must be path, query, header or body",
			})
		}
		if strings.TrimSpace(m.TargetField) == "" {
			details = append(details, domain.FieldDetail{
				Field:  prefix + ".target_field",
				Reason: "parameter mapping target field is required",
			})
		}
		if m.Hidden && m.DefaultValue == nil && m.CredentialRefID == nil {
			details = append(details, domain.FieldDetail{
				Field:  prefix + ".hidden",
				Reason: "hidden parameter requires a fixed default value or a credential reference placeholder",
			})
		}
		if m.Hidden && m.CredentialRefID != nil && m.DefaultValue != nil {
			details = append(details, domain.FieldDetail{
				Field:  prefix + ".hidden",
				Reason: "hidden parameter cannot combine a fixed value with a credential reference placeholder",
			})
		}
		if m.CredentialRefID != nil && !domain.ValidCredentialRefID(*m.CredentialRefID) {
			details = append(details, domain.FieldDetail{
				Field:  prefix + ".credential_ref_id",
				Reason: "credential reference placeholder must be non-empty and match [A-Za-z0-9_-]{1,64}",
			})
		}

		if m.Name != "" {
			if prev, duplicate := names[m.Name]; duplicate {
				details = append(details, domain.FieldDetail{
					Field:  prefix + ".name",
					Reason: fmt.Sprintf("duplicate tool parameter name in the same tool; first defined at index %d", prev),
				})
			} else {
				names[m.Name] = i
			}
		}
		if effective := effectiveParameterName(m); effective != "" {
			if prev, duplicate := effectiveNames[effective]; duplicate {
				details = append(details, domain.FieldDetail{
					Field:  prefix + ".renamed_to",
					Reason: fmt.Sprintf("duplicate tool input parameter name in the same tool; first defined at index %d", prev),
				})
			} else {
				effectiveNames[effective] = i
			}
		}
		if m.Location == domain.LocationPath && m.TargetField != "" {
			if prev, duplicate := pathVariables[m.TargetField]; duplicate {
				details = append(details, domain.FieldDetail{
					Field:  prefix + ".target_field",
					Reason: fmt.Sprintf("two parameters map to the same path variable; first defined at index %d", prev),
				})
			} else {
				pathVariables[m.TargetField] = i
			}
		}
	}

	if operation != nil {
		for _, param := range operation.Parameters {
			if !param.Required {
				continue
			}
			location := domain.ParameterLocation(param.In)
			index := -1
			for i, m := range ms {
				if m.Location == location && m.TargetField == param.Name {
					index = i
					break
				}
			}
			if index < 0 {
				details = append(details, domain.FieldDetail{
					Field:  "parameter_mappings",
					Reason: fmt.Sprintf("required upstream parameter %q (%s) has no parameter mapping", param.Name, param.In),
				})
				continue
			}
			m := ms[index]
			if m.Hidden && m.CredentialRefID != nil && m.DefaultValue == nil {
				details = append(details, domain.FieldDetail{
					Field:  fmt.Sprintf("parameter_mappings[%d].credential_ref_id", index),
					Reason: fmt.Sprintf("required upstream parameter %q (%s) is bound to a credential reference placeholder without a fixed value and cannot be satisfied in v0.2", param.Name, param.In),
				})
			}
		}
	}
	return details
}

// validateOutputMappings checks validation (c): field paths use the supported
// dot/array grammar, field paths and effective output names are unique,
// sensitive fields remain hidden by default, and unsupported expressions are
// rejected.
func validateOutputMappings(ms []domain.OutputMapping) []domain.FieldDetail {
	var details []domain.FieldDetail
	fieldPaths := make(map[string]int, len(ms))
	outputNames := make(map[string]int, len(ms))

	for i, m := range ms {
		prefix := fmt.Sprintf("output_mappings[%d]", i)
		if strings.TrimSpace(m.FieldPath) == "" {
			details = append(details, domain.FieldDetail{
				Field:  prefix + ".field_path",
				Reason: "output mapping field path is required",
			})
			continue
		}
		segments, canonical, err := parseFieldPath(m.FieldPath)
		if err != nil {
			details = append(details, domain.FieldDetail{
				Field:  prefix + ".field_path",
				Reason: err.Error(),
			})
			continue
		}
		if prev, duplicate := fieldPaths[canonical]; duplicate {
			details = append(details, domain.FieldDetail{
				Field:  prefix + ".field_path",
				Reason: fmt.Sprintf("duplicate output mapping field path; first defined at index %d", prev),
			})
		} else {
			fieldPaths[canonical] = i
		}

		if m.NewName != "" {
			if strings.TrimSpace(m.NewName) == "" || !validOutputName(m.NewName) {
				details = append(details, domain.FieldDetail{
					Field:  prefix + ".new_name",
					Reason: "output field new name contains unsupported characters",
				})
			}
		}
		effective := m.NewName
		if effective == "" {
			effective = segments[len(segments)-1]
		}
		if effective != "" {
			if prev, duplicate := outputNames[effective]; duplicate {
				details = append(details, domain.FieldDetail{
					Field:  prefix + ".new_name",
					Reason: fmt.Sprintf("duplicate output field name in the same tool; first defined at index %d", prev),
				})
			} else {
				outputNames[effective] = i
			}
		}

		sensitivePath := pathContainsSensitiveName(segments) ||
			(m.NewName != "" && isSensitiveFieldName(m.NewName))
		if m.Sensitive && !m.Hidden {
			details = append(details, domain.FieldDetail{
				Field:  prefix + ".hidden",
				Reason: "sensitive output field must be hidden by default",
			})
		}
		if sensitivePath && (!m.Sensitive || !m.Hidden) {
			details = append(details, domain.FieldDetail{
				Field:  prefix + ".hidden",
				Reason: "sensitive output field name must be marked sensitive and hidden by default",
			})
		}
	}
	return details
}

// ---------------------------------------------------------------------------
// Snapshot construction (deep copy, no Status/Enabled).
// ---------------------------------------------------------------------------

func buildSnapshot(draft domain.ToolDraft, parameterMappings []domain.ParameterMapping, outputMappings []domain.OutputMapping) domain.ToolSnapshot {
	hiddenNames := make(map[string]struct{})
	for _, m := range parameterMappings {
		if m.Hidden {
			if name := effectiveParameterName(m); name != "" {
				hiddenNames[name] = struct{}{}
			}
		}
	}
	inputSchema := cloneSchema(draft.InputSchema)
	if len(hiddenNames) > 0 {
		removeHiddenProperties(inputSchema, hiddenNames)
	}

	bindings := make([]domain.PropertyBinding, 0, len(parameterMappings))
	for _, m := range parameterMappings {
		if m.Hidden {
			continue
		}
		name := effectiveParameterName(m)
		if name == "" {
			continue
		}
		bodyPointer := ""
		if m.Location == domain.LocationBody {
			bodyPointer = m.TargetField
		}
		bindings = append(bindings, domain.PropertyBinding{
			Name:        name,
			In:          domain.ParameterIn(m.Location),
			BodyPointer: bodyPointer,
			Required:    m.Required,
		})
	}

	credentialRefs := make([]string, 0)
	seenRefs := make(map[string]struct{})
	for _, m := range parameterMappings {
		if m.CredentialRefID == nil {
			continue
		}
		ref := *m.CredentialRefID
		if _, exists := seenRefs[ref]; exists {
			continue
		}
		seenRefs[ref] = struct{}{}
		credentialRefs = append(credentialRefs, ref)
	}
	sort.Strings(credentialRefs)

	snapshot := domain.ToolSnapshot{
		Name:                draft.Name,
		Description:         draft.Description,
		InputSchema:         inputSchema,
		Bindings:            bindings,
		ParameterMappings:   cloneParameterMappings(parameterMappings),
		OutputMappings:      append([]domain.OutputMapping(nil), outputMappings...),
		SourceOperationID:   draft.SourceOperationID,
		SourceSpecVersionID: draft.SourceSpecVersionID,
		CredentialRefIDs:    credentialRefs,
		ProtocolMetadata: map[string]any{
			protocolMetadataKeyPV: protocolVersion,
			protocolMetadataKeyTr: domain.McpServerTransportStreamableHTTP,
		},
	}
	return snapshot.Clone()
}

func effectiveParameterName(m domain.ParameterMapping) string {
	if m.RenamedTo != "" {
		return m.RenamedTo
	}
	return m.Name
}

func removeHiddenProperties(schema domain.JSONSchemaObject, hidden map[string]struct{}) {
	if schema == nil {
		return
	}
	if rawProps, ok := schema["properties"]; ok {
		if props, ok := asStringAnyMap(rawProps); ok && props != nil {
			for name := range hidden {
				delete(props, name)
			}
			schema["properties"] = props
		}
	}
	rawRequired, ok := schema["required"]
	if !ok {
		return
	}
	required, ok := stringList(rawRequired)
	if !ok {
		return
	}
	kept := make([]string, 0, len(required))
	for _, name := range required {
		if _, hiddenName := hidden[name]; hiddenName {
			continue
		}
		kept = append(kept, name)
	}
	if len(kept) == 0 {
		delete(schema, "required")
		return
	}
	values := make([]any, len(kept))
	for i, name := range kept {
		values[i] = name
	}
	schema["required"] = values
}

// ---------------------------------------------------------------------------
// Output field path grammar (mirrors mapping use case normalization).
// ---------------------------------------------------------------------------

func parseFieldPath(path string) ([]string, string, error) {
	if path == "" {
		return nil, "", errors.New("output mapping field path is required")
	}
	if len(path) > maxOutputPathLength {
		return nil, "", errors.New("output mapping field path is too long")
	}
	if strings.TrimSpace(path) != path {
		return nil, "", errors.New("output mapping field path must not contain leading or trailing whitespace")
	}
	normalized := path
	switch {
	case strings.HasPrefix(normalized, "$."):
		normalized = normalized[2:]
	case strings.HasPrefix(normalized, "$"):
		return nil, "", errors.New("unsupported output mapping expression")
	}
	if normalized == "" {
		return nil, "", errors.New("output mapping field path is required")
	}
	parts := strings.Split(normalized, ".")
	if len(parts) > maxOutputPathDepth {
		return nil, "", errors.New("output mapping field path exceeds the supported depth")
	}
	segments := make([]string, 0, len(parts))
	for _, part := range parts {
		if part == "" {
			return nil, "", errors.New("output mapping field path contains an empty segment")
		}
		base := strings.TrimSuffix(part, "[]")
		if base == "" {
			return nil, "", errors.New("output mapping field path contains an empty segment")
		}
		if !validOutputName(base) {
			return nil, "", errors.New("output mapping field path contains unsupported syntax")
		}
		segments = append(segments, base)
	}
	return segments, normalized, nil
}

func validOutputName(name string) bool {
	if name == "" {
		return false
	}
	for _, r := range name {
		switch {
		case r >= 'a' && r <= 'z':
		case r >= 'A' && r <= 'Z':
		case r >= '0' && r <= '9':
		case r == '_' || r == '-':
		default:
			return false
		}
	}
	return true
}

func pathContainsSensitiveName(segments []string) bool {
	for _, segment := range segments {
		if isSensitiveFieldName(segment) {
			return true
		}
	}
	return false
}

// isSensitiveFieldName mirrors the shared sensitive-name set without importing
// platform (the application layer stays limited to stdlib + ports + domain).
func isSensitiveFieldName(name string) bool {
	normalized := strings.ToLower(strings.TrimSpace(name))
	if normalized == "" {
		return false
	}
	compact := strings.Map(func(r rune) rune {
		switch r {
		case '-', '_', '.', ' ', '\t':
			return -1
		default:
			return r
		}
	}, normalized)
	switch compact {
	case "authorization", "cookie", "setcookie", "apikey", "xapikey",
		"token", "password", "secret", "credential":
		return true
	}
	for _, suffix := range []string{"token", "password", "secret", "credential", "apikey"} {
		if strings.HasSuffix(compact, suffix) {
			return true
		}
	}
	return strings.HasPrefix(compact, "authorization")
}

// ---------------------------------------------------------------------------
// Errors and small helpers.
// ---------------------------------------------------------------------------

func publishValidationError(details []domain.FieldDetail) *domain.GatewayError {
	copied := append([]domain.FieldDetail(nil), details...)
	message := "tool publish validation failed; fix the listed fields and retry"
	if len(copied) == 1 {
		message = "tool publish validation failed: " + copied[0].Reason
	}
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodePublishValidationFailed,
		Message:  message,
		Details:  copied,
	}
}

func publishStateError(status domain.ToolStatus) *domain.GatewayError {
	if status == domain.ToolStatusPublished {
		reason := "tool draft is already Published; published versions are immutable and the tool must be disabled before republishing"
		return &domain.GatewayError{
			Category: domain.CategoryValidation,
			Code:     domain.CodeResourceImmutable,
			Message:  "published tool versions are immutable in v0.2; disable the tool before publishing a new version",
			Details:  []domain.FieldDetail{{Field: "status", Reason: reason}},
		}
	}
	reason := fmt.Sprintf("tool draft status %q cannot transition to Published", status)
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodePublishConflict,
		Message:  reason,
		Details:  []domain.FieldDetail{{Field: "status", Reason: reason}},
	}
}

func disableStateError(status domain.ToolStatus) *domain.GatewayError {
	reason := fmt.Sprintf("tool draft status %q cannot transition to Disabled; only a Published tool can be disabled", status)
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodePublishConflict,
		Message:  reason,
		Details:  []domain.FieldDetail{{Field: "status", Reason: reason}},
	}
}

func fieldValidationError(field, reason string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeInvalidArguments,
		Message:  reason,
		Details:  []domain.FieldDetail{{Field: field, Reason: reason}},
	}
}

func notFoundError() *domain.GatewayError {
	return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, "tool draft not found")
}

func internalError(message string) *domain.GatewayError {
	return domain.NewError(domain.CategoryInternal, domain.CodeInternal, message)
}

// translateNotFound replaces a repository NOT_FOUND with an actionable
// draft-specific message while preserving every other error unchanged.
func translateNotFound(err error, message string) error {
	if err == nil {
		return nil
	}
	if domain.HasCode(err, domain.CodeNotFound) {
		return domain.NewError(domain.CategoryInternal, domain.CodeNotFound, message)
	}
	return err
}

// normalizeError preserves context cancellation/deadline errors and outward
// GatewayErrors, and maps any unexpected repository error to a generic
// Internal/INTERNAL message without leaking internal details.
func normalizeError(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return err
	}
	var gatewayErr *domain.GatewayError
	if errors.As(err, &gatewayErr) {
		return err
	}
	return internalError("tool publish operation failed")
}

func normalizeContext(ctx context.Context) context.Context {
	if ctx == nil {
		return context.Background()
	}
	return ctx
}

func asStringAnyMap(v any) (map[string]any, bool) {
	switch typed := v.(type) {
	case map[string]any:
		return typed, true
	case domain.JSONSchemaObject:
		return map[string]any(typed), true
	default:
		return nil, false
	}
}

func stringList(v any) ([]string, bool) {
	switch typed := v.(type) {
	case []string:
		return typed, true
	case []any:
		out := make([]string, len(typed))
		for i, item := range typed {
			s, ok := item.(string)
			if !ok {
				return nil, false
			}
			out[i] = s
		}
		return out, true
	default:
		return nil, false
	}
}

func cloneSchema(schema domain.JSONSchemaObject) domain.JSONSchemaObject {
	if schema == nil {
		return nil
	}
	return domain.JSONSchemaObject(cloneStringAnyMap(map[string]any(schema)))
}

func cloneParameterMappings(ms []domain.ParameterMapping) []domain.ParameterMapping {
	if ms == nil {
		return nil
	}
	out := make([]domain.ParameterMapping, len(ms))
	for i, m := range ms {
		copied := m
		if m.CredentialRefID != nil {
			ref := *m.CredentialRefID
			copied.CredentialRefID = &ref
		}
		if m.DefaultValue != nil {
			copied.DefaultValue = cloneAny(m.DefaultValue)
		}
		if m.EnumValues != nil {
			copied.EnumValues = make([]any, len(m.EnumValues))
			for j, item := range m.EnumValues {
				copied.EnumValues[j] = cloneAny(item)
			}
		}
		out[i] = copied
	}
	return out
}

func cloneStringAnyMap(in map[string]any) map[string]any {
	if in == nil {
		return nil
	}
	out := make(map[string]any, len(in))
	for k, v := range in {
		out[k] = cloneAny(v)
	}
	return out
}

func cloneAny(v any) any {
	switch typed := v.(type) {
	case map[string]any:
		return cloneStringAnyMap(typed)
	case domain.JSONSchemaObject:
		return domain.JSONSchemaObject(cloneStringAnyMap(map[string]any(typed)))
	case []any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = cloneAny(item)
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
