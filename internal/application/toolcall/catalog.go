// 不可变 ToolCatalog：仅暴露通过转换与过滤的 ToolView，构建后无 mutator，List 返回副本。
// 查找失败由 toolcall.Call 映射为 Validation/UNKNOWN_TOOL，零上游请求。

// Package toolcall owns the MCP Runtime use case (REQ-0105). This file builds
// the read-only ToolCatalog from extracted operations plus their input schema
// conversions; tools/call is added by T-10 in call.go.
//
// BuildCatalog is the catalog-construction half of the MCP runtime contract
// (module-interfaces-v0.1.md §1.2): operations that carry any
// domain.DiagnosticReason marker are filtered out and never exposed through
// tools/list (ADR-0003 / ADR-0004, domain-model-v0.1.md §3.6).
//
// The package's non-test code depends only on the standard library,
// internal/domain and internal/application/ports.
package toolcall

import (
	"fmt"
	"sort"

	"github.com/api2mcp/gateway/internal/domain"
)

// Catalog is an immutable, read-only collection of ToolViews. It is built once
// during import and shared read-only afterwards; there are no mutating
// methods and no Draft/Published/Disabled state or version field (ADR-0004).
type Catalog struct {
	tools  []domain.ToolView
	byName map[string]int
}

// BuildCatalog filters operations that carry any Unsupported diagnostic
// marker and builds a name-unique, Name-sorted ToolView set.
//
// Invariants that indicate an orchestration bug are reported as
// Internal/INTERNAL rather than silently dropping or overwriting:
//   - a missing conversion entry for an operation's CountKey;
//   - a duplicate Tool name among the exposed (non-filtered) operations;
//   - an empty operation id (REQ-0103 derives one deterministically, so this
//     means the extraction result was malformed).
//
// An empty ops slice yields an empty catalog and no error.
func BuildCatalog(ops []domain.Operation, conversions map[string]domain.InputSchemaConversion) (*Catalog, error) {
	tools := make([]domain.ToolView, 0, len(ops))
	seen := make(map[string]struct{}, len(ops))

	for _, op := range ops {
		conv, ok := conversions[op.CountKey]
		if !ok {
			return nil, internalError(fmt.Sprintf("missing input schema conversion for operation %q", op.CountKey))
		}
		// Any diagnostic marker (RemoteRef, CompositionKeyword, CookieParam,
		// NonJSONBody, DuplicatePropertyName, SensitiveParameterName, ...)
		// removes the operation from the exposed tool set.
		if len(conv.Unsupported) > 0 {
			continue
		}
		if op.OperationID == "" {
			return nil, internalError(fmt.Sprintf("operation %q has an empty operation id", op.CountKey))
		}
		if _, duplicate := seen[op.OperationID]; duplicate {
			return nil, internalError(fmt.Sprintf("duplicate tool name %q", op.OperationID))
		}
		seen[op.OperationID] = struct{}{}

		description := op.Summary
		if description == "" {
			description = op.Description
		}
		tools = append(tools, domain.ToolView{
			Name:         op.OperationID,
			Description:  description,
			InputSchema:  conv.JSONSchema,
			Bindings:     conv.Bindings,
			OperationKey: op.CountKey,
		})
	}

	sort.Slice(tools, func(i, j int) bool { return tools[i].Name < tools[j].Name })

	byName := make(map[string]int, len(tools))
	for index := range tools {
		byName[tools[index].Name] = index
	}
	return &Catalog{tools: tools, byName: byName}, nil
}

// Len reports the number of exposed tools.
func (c *Catalog) Len() int {
	if c == nil {
		return 0
	}
	return len(c.tools)
}

// List returns the tools sorted by Name ascending. The returned slice is a
// copy, so changing or appending to it never affects the catalog or later
// reads.
func (c *Catalog) List() []domain.ToolView {
	if c == nil || len(c.tools) == 0 {
		return nil
	}
	out := make([]domain.ToolView, len(c.tools))
	copy(out, c.tools)
	return out
}

// Lookup returns the ToolView with the given name. A miss returns the zero
// ToolView and false.
func (c *Catalog) Lookup(name string) (domain.ToolView, bool) {
	if c == nil {
		return domain.ToolView{}, false
	}
	index, ok := c.byName[name]
	if !ok {
		return domain.ToolView{}, false
	}
	return c.tools[index], true
}

func internalError(message string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryInternal,
		Code:     domain.CodeInternal,
		Message:  message,
	}
}
