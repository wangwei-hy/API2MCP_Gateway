// Package schemaconv converts extracted OpenAPI operations (REQ-0103) into
// MCP tool input schemas with authoritative property location metadata
// (REQ-0104, R-05).
//
// Conversion is a pure in-memory transformation. It never performs network
// access (including DNS), never resolves remote $refs, and never panics for
// malformed input. Unsupported structures are either marked with a
// domain.DiagnosticReason and skipped, or rejected with Validation/INVALID_SPEC
// when silently dropping them would produce a misleading tool
// (module-interfaces-v0.1.md §3.3, DD-v0.1.md §3.4/§5.4).
package schemaconv

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

const (
	// ctxCheckEvery bounds how many schema nodes may be converted between
	// context cancellation checks. Conversion is pure CPU work, but a large
	// document must still stop promptly when the caller cancels.
	ctxCheckEvery = 1024
	// maxLocalRefDepth bounds a local $ref chain independently of
	// ConvertLimits.MaxDepth so a crafted document cannot recurse forever
	// while following references (NFR-0104-2).
	maxLocalRefDepth = 64
)

// ConvertLimits bounds the cost of one conversion. Every field must be
// greater than zero for the value to be usable. MaxDepth counts schema
// nesting from the merged root (0); MaxNodes counts convertSchema calls.
type ConvertLimits struct {
	MaxDepth int
	MaxNodes int
}

// SchemaConverter is the REQ-0104 port (module-interfaces-v0.1.md §3.3).
//
// The signature is frozen: results are keyed by Operation.CountKey, ops may
// be empty, and the input slice is never modified.
type SchemaConverter interface {
	Convert(ctx context.Context, ops []domain.Operation, limits ConvertLimits) (map[string]domain.InputSchemaConversion, error)
}

// Converter implements SchemaConverter.
//
// doc supplies the source document used for local $ref resolution. guard is a
// test-only NetworkGuard; it is stored so the caller can prove the conversion
// path performs zero dial/DNS calls, and is deliberately never invoked here.
// There is no network client in this package at all (AR-09).
type Converter struct {
	doc      *domain.SpecDocument
	defaults ConvertLimits
	guard    ports.NetworkGuard
}

var _ SchemaConverter = (*Converter)(nil)

// NewConverter builds a converter over the imported source document.
//
// defaults are used when Convert receives invalid limits. Production passes
// nil for guard; tests pass a counting guard and assert zero dial/DNS calls.
func NewConverter(doc *domain.SpecDocument, defaults ConvertLimits, guard ports.NetworkGuard) *Converter {
	return &Converter{doc: doc, defaults: defaults, guard: guard}
}

// Convert implements SchemaConverter. Diagnostics are discarded; use
// ConvertWithDiagnostics when actionable warnings are needed.
func (c *Converter) Convert(ctx context.Context, ops []domain.Operation, limits ConvertLimits) (map[string]domain.InputSchemaConversion, error) {
	conversions, _, err := c.convert(ctx, ops, limits)
	return conversions, err
}

// ConvertWithDiagnostics returns the same conversion result together with the
// actionable warnings produced while converting. Warnings are sorted by
// Location, Code and Message and de-duplicated so repeated calls are
// byte-for-byte identical.
func (c *Converter) ConvertWithDiagnostics(ctx context.Context, ops []domain.Operation, limits ConvertLimits) (map[string]domain.InputSchemaConversion, []domain.Warning, error) {
	return c.convert(ctx, ops, limits)
}

func (c *Converter) convert(ctx context.Context, ops []domain.Operation, limits ConvertLimits) (map[string]domain.InputSchemaConversion, []domain.Warning, error) {
	if c == nil || c.doc == nil || c.doc.Data == nil {
		return nil, nil, invalidSpecError("missing specification document")
	}
	effective, ok := resolveConvertLimits(limits, c.defaults)
	if !ok {
		return nil, nil, internalError("schema conversion limits are invalid: max_depth and max_nodes must both be greater than zero")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, nil, err
	}

	r := &run{doc: c.doc.Data, limits: effective, ctx: ctx}
	conversions := make(map[string]domain.InputSchemaConversion, len(ops))
	for i := range ops {
		if err := ctx.Err(); err != nil {
			return nil, nil, err
		}
		// Copy the operation so the caller's slice is never modified.
		op := ops[i]
		conversion, err := r.convertOperation(op)
		if err != nil {
			return nil, nil, err
		}
		conversions[op.CountKey] = conversion
	}
	return conversions, r.sortedWarnings(), nil
}

// resolveConvertLimits picks the effective limits: per-call values win when
// both are positive, otherwise constructor defaults, otherwise failure.
func resolveConvertLimits(requested, defaults ConvertLimits) (ConvertLimits, bool) {
	if requested.isValid() {
		return requested, true
	}
	if defaults.isValid() {
		return defaults, true
	}
	return ConvertLimits{}, false
}

func (l ConvertLimits) isValid() bool {
	return l.MaxDepth > 0 && l.MaxNodes > 0
}

// run holds per-call mutable state. It is not shared between calls.
type run struct {
	doc      map[string]any
	limits   ConvertLimits
	ctx      context.Context
	nodes    int
	warnings []domain.Warning
}

// opState accumulates the diagnostic reasons discovered for one operation.
type opState struct {
	reasons map[domain.DiagnosticReason]struct{}
}

// candidate is one merged input property before duplicate/sensitive
// filtering.
type candidate struct {
	name        string
	in          domain.ParameterIn
	required    bool
	sourceRef   string
	schema      domain.JSONSchemaObject
	bodyPointer string
	// location is the source-document pointer used for sensitive-name
	// warnings on parameters.
	location string
}

// schemaOutcome is the result of converting one schema node.
type schemaOutcome struct {
	schema    domain.JSONSchemaObject
	sourceRef string
	pointer   string
	omitted   bool
	reason    domain.DiagnosticReason
}

func (r *run) convertOperation(op domain.Operation) (domain.InputSchemaConversion, error) {
	state := &opState{reasons: make(map[domain.DiagnosticReason]struct{}, len(op.Unsupported))}
	for _, reason := range op.Unsupported {
		state.reasons[reason] = struct{}{}
	}

	candidates := make([]candidate, 0, len(op.Parameters))
	for _, param := range op.Parameters {
		switch param.In {
		case domain.InPath, domain.InQuery, domain.InHeader:
			// Supported locations.
		case domain.InCookie:
			// Cookie parameters are extracted but not mapped into the tool
			// input; REQ-0103 already marks them CookieParam. No error.
			continue
		default:
			// Unknown locations are not fabricated into bindings.
			continue
		}
		candidate, err := r.convertParameter(op, param, state)
		if err != nil {
			return domain.InputSchemaConversion{}, err
		}
		if candidate != nil {
			candidates = append(candidates, *candidate)
		}
	}

	if op.RequestBody != nil && op.RequestBody.Supported && isJSONMediaType(op.RequestBody.MediaType) {
		bodyCandidates, err := r.convertRequestBody(op, state)
		if err != nil {
			return domain.InputSchemaConversion{}, err
		}
		candidates = append(candidates, bodyCandidates...)
	}

	return r.finalizeConversion(op, candidates, state), nil
}

func (r *run) convertParameter(op domain.Operation, param domain.Parameter, state *opState) (*candidate, error) {
	if param.SchemaRef == "" {
		// A parameter-level $ref cannot be resolved in v0.1. Reject instead of
		// silently emitting a parameter without a schema.
		return nil, invalidSpecError("parameter %q in %q has no resolvable schema; parameter-level $ref is not supported in v0.1", param.Name, param.In)
	}
	if isRemoteRef(param.SchemaRef) {
		state.reasons[domain.ReasonRemoteRef] = struct{}{}
		r.addWarning(domain.ReasonRemoteRef, operationPointer(op), fmt.Sprintf(
			"parameter %q in %q uses a remote or non-local $ref; the property was omitted and the reference was not accessed",
			param.Name, param.In,
		))
		return nil, nil
	}

	pointer := localPointer(param.SchemaRef)
	// When SchemaRef is a literal local $ref, it is the first reference on
	// the path to this property and therefore the traceable SourceRef.
	initialSourceRef := ""
	if strings.HasPrefix(param.SchemaRef, "#") {
		initialSourceRef = param.SchemaRef
	}
	outcome, err := r.convertSchema(pointer, 1, initialSourceRef, nil, state)
	if err != nil {
		return nil, err
	}
	if outcome.omitted {
		return nil, nil
	}
	return &candidate{
		name:      param.Name,
		in:        param.In,
		required:  param.Required,
		sourceRef: outcome.sourceRef,
		schema:    outcome.schema,
		location:  pointer,
	}, nil
}

func (r *run) convertRequestBody(op domain.Operation, state *opState) ([]candidate, error) {
	rb := op.RequestBody
	opPointer := operationPointer(op)
	if rb.SchemaRef == "" {
		return nil, invalidSpecError("operation %q: requestBody schema reference is empty", op.CountKey)
	}
	if isRemoteRef(rb.SchemaRef) {
		state.reasons[domain.ReasonRemoteRef] = struct{}{}
		r.addWarning(domain.ReasonRemoteRef, opPointer,
			"requestBody schema uses a remote or non-local $ref; body properties were skipped and the reference was not accessed")
		return nil, nil
	}

	resolved, err := r.resolveChain(localPointer(rb.SchemaRef), nil)
	if err != nil {
		return nil, err
	}
	if resolved.remote {
		state.reasons[domain.ReasonRemoteRef] = struct{}{}
		r.addWarning(domain.ReasonRemoteRef, opPointer,
			"requestBody schema uses a remote or non-local $ref; body properties were skipped and the reference was not accessed")
		return nil, nil
	}
	if keyword, ok := compositionKeyword(resolved.node); ok {
		state.reasons[domain.ReasonCompositionKeyword] = struct{}{}
		r.addWarning(domain.ReasonCompositionKeyword, domain.JSONPointer(resolved.pointer), fmt.Sprintf(
			"composition keyword %q is not supported in v0.1; body properties were skipped", keyword))
		return nil, nil
	}
	if !isObjectSchema(resolved.node) {
		return nil, invalidSpecError("requestBody schema at pointer %q is not an object", resolved.pointer)
	}

	var properties map[string]any
	if raw, exists := resolved.node["properties"]; exists {
		properties, _ = raw.(map[string]any)
		if properties == nil {
			return nil, invalidSpecError("requestBody schema at pointer %q: \"properties\" must be an object", resolved.pointer)
		}
	}

	requiredSet := make(map[string]struct{})
	if raw, exists := resolved.node["required"]; exists {
		names, err := stringList(raw, resolved.pointer+"/required")
		if err != nil {
			return nil, err
		}
		for _, name := range names {
			requiredSet[name] = struct{}{}
		}
	}

	// The request body's own literal local $ref is the first reference on
	// the path to every body property, so it wins over references found
	// deeper in the chain (ADR-0005 traceability).
	rootSourceRef := resolved.sourceRef
	if strings.HasPrefix(rb.SchemaRef, "#") {
		rootSourceRef = rb.SchemaRef
	}
	chain := []string{resolved.pointer}
	out := make([]candidate, 0, len(properties))
	for _, name := range sortedStringKeys(properties) {
		childPointer := resolved.pointer + "/properties/" + escapePointerToken(name)
		child, err := r.convertSchema(childPointer, 1, rootSourceRef, chain, state)
		if err != nil {
			return nil, err
		}
		if child.omitted {
			continue
		}
		_, required := requiredSet[name]
		out = append(out, candidate{
			name:        name,
			in:          domain.InBody,
			required:    required,
			sourceRef:   child.sourceRef,
			schema:      child.schema,
			bodyPointer: child.pointer,
		})
	}
	return out, nil
}

// convertSchema converts a schema located at pointer and follows local $ref
// chains. It adds warnings and diagnostic reasons directly to state.
func (r *run) convertSchema(pointer string, depth int, inheritedSourceRef string, ancestors []string, state *opState) (schemaOutcome, error) {
	if depth > r.limits.MaxDepth {
		return schemaOutcome{}, invalidSpecError("schema nesting depth exceeds the maximum of %d at pointer %q", r.limits.MaxDepth, pointer)
	}
	r.nodes++
	if r.nodes > r.limits.MaxNodes {
		return schemaOutcome{}, invalidSpecError("schema node count exceeds the maximum of %d", r.limits.MaxNodes)
	}
	if r.nodes%ctxCheckEvery == 0 {
		if err := r.ctx.Err(); err != nil {
			return schemaOutcome{}, err
		}
	}

	resolved, err := r.resolveChain(pointer, ancestors)
	if err != nil {
		return schemaOutcome{}, err
	}
	if resolved.remote {
		state.reasons[domain.ReasonRemoteRef] = struct{}{}
		r.addWarning(domain.ReasonRemoteRef, domain.JSONPointer(resolved.remoteAt),
			"remote or non-local $ref is not supported in v0.1; the property was omitted and the reference was not accessed")
		return schemaOutcome{omitted: true, reason: domain.ReasonRemoteRef}, nil
	}

	sourceRef := inheritedSourceRef
	if sourceRef == "" {
		sourceRef = resolved.sourceRef
	}

	if keyword, ok := compositionKeyword(resolved.node); ok {
		state.reasons[domain.ReasonCompositionKeyword] = struct{}{}
		r.addWarning(domain.ReasonCompositionKeyword, domain.JSONPointer(resolved.pointer), fmt.Sprintf(
			"composition keyword %q is not supported in v0.1; the property was omitted", keyword))
		return schemaOutcome{omitted: true, reason: domain.ReasonCompositionKeyword}, nil
	}

	return r.buildSchema(resolved, depth, sourceRef, ancestors, state)
}

// buildSchema converts an already-resolved schema node. It never sees a
// top-level $ref because resolveChain removed it.
func (r *run) buildSchema(resolved resolvedNode, depth int, sourceRef string, ancestors []string, state *opState) (schemaOutcome, error) {
	node := resolved.node
	base := schemaOutcome{sourceRef: sourceRef, pointer: resolved.pointer}

	rawType, hasType := node["type"]
	rawProperties, hasProperties := node["properties"]

	var schemaType string
	switch {
	case hasType:
		typeName, ok := rawType.(string)
		if !ok {
			return schemaOutcome{}, invalidSpecError("schema at pointer %q: \"type\" must be a string", resolved.pointer)
		}
		switch typeName {
		case "object", "array", "string", "integer", "number", "boolean":
			schemaType = typeName
		default:
			return schemaOutcome{}, invalidSpecError("schema at pointer %q: unsupported type %q", resolved.pointer, typeName)
		}
	case hasProperties:
		// A schema with properties but no type is an object.
		schemaType = "object"
	default:
		// No type and no properties: emit an empty schema rather than
		// inventing semantics (v0.1 support boundary).
		base.schema = domain.JSONSchemaObject{}
		return base, nil
	}

	out := domain.JSONSchemaObject{"type": schemaType}
	nextAncestors := append(append([]string{}, ancestors...), resolved.pointer)

	var propertyNames map[string]struct{}
	switch schemaType {
	case "object":
		if hasProperties {
			properties, ok := rawProperties.(map[string]any)
			if !ok {
				return schemaOutcome{}, invalidSpecError("schema at pointer %q: \"properties\" must be an object", resolved.pointer)
			}
			outProperties := make(domain.JSONSchemaObject, len(properties))
			propertyNames = make(map[string]struct{}, len(properties))
			for _, name := range sortedStringKeys(properties) {
				childPointer := resolved.pointer + "/properties/" + escapePointerToken(name)
				child, err := r.convertSchema(childPointer, depth+1, sourceRef, nextAncestors, state)
				if err != nil {
					return schemaOutcome{}, err
				}
				if child.omitted {
					continue
				}
				outProperties[name] = child.schema
				propertyNames[name] = struct{}{}
			}
			out["properties"] = outProperties
		}
		if rawRequired, exists := node["required"]; exists {
			names, err := stringList(rawRequired, resolved.pointer+"/required")
			if err != nil {
				return schemaOutcome{}, err
			}
			names = filterRequired(names, propertyNames)
			if len(names) > 0 {
				out["required"] = stringsToAny(names)
			}
		}
	case "array":
		if rawItems, exists := node["items"]; exists {
			if _, ok := rawItems.(map[string]any); !ok {
				return schemaOutcome{}, invalidSpecError("schema at pointer %q: tuple-style \"items\" is not supported in v0.1", resolved.pointer)
			}
			childPointer := resolved.pointer + "/items"
			child, err := r.convertSchema(childPointer, depth+1, sourceRef, nextAncestors, state)
			if err != nil {
				return schemaOutcome{}, err
			}
			if child.omitted {
				// An array whose item schema is unsupported cannot be
				// represented; omit the enclosing property instead of
				// silently widening it.
				return schemaOutcome{omitted: true, reason: child.reason}, nil
			}
			out["items"] = child.schema
		}
	}

	if rawEnum, exists := node["enum"]; exists {
		values, ok := rawEnum.([]any)
		if !ok {
			return schemaOutcome{}, invalidSpecError("schema at pointer %q: \"enum\" must be an array", resolved.pointer)
		}
		out["enum"] = append([]any{}, values...)
	}
	if rawMinimum, exists := node["minimum"]; exists {
		value, ok := numericValue(rawMinimum)
		if !ok {
			return schemaOutcome{}, invalidSpecError("schema at pointer %q: \"minimum\" must be a number", resolved.pointer)
		}
		out["minimum"] = value
	}
	if rawMaximum, exists := node["maximum"]; exists {
		value, ok := numericValue(rawMaximum)
		if !ok {
			return schemaOutcome{}, invalidSpecError("schema at pointer %q: \"maximum\" must be a number", resolved.pointer)
		}
		out["maximum"] = value
	}
	if rawDescription, exists := node["description"]; exists {
		if description, ok := rawDescription.(string); ok {
			out["description"] = description
		}
	}
	if rawFormat, exists := node["format"]; exists {
		if format, ok := rawFormat.(string); ok {
			out["format"] = format
		}
	}

	base.schema = out
	return base, nil
}

// resolvedNode is the outcome of following a local $ref chain.
type resolvedNode struct {
	node      map[string]any
	pointer   string
	sourceRef string
	remote    bool
	remoteAt  string
}

// resolveChain follows local $ref nodes until it reaches a schema object. It
// reports a remote reference (without accessing it) or an INVALID_SPEC error
// for a cycle, a missing target or a chain that exceeds maxLocalRefDepth.
func (r *run) resolveChain(startPointer string, ancestors []string) (resolvedNode, error) {
	seen := make(map[string]struct{})
	current := startPointer
	sourceRef := ""
	for depth := 0; depth < maxLocalRefDepth; depth++ {
		if containsString(ancestors, current) || containsKey(seen, current) {
			return resolvedNode{}, invalidSpecError("circular local $ref detected at pointer %q", current)
		}
		seen[current] = struct{}{}

		raw, ok := lookupPointer(r.doc, current)
		if !ok {
			return resolvedNode{}, invalidSpecError("local $ref target does not exist at pointer %q", current)
		}
		node, ok := raw.(map[string]any)
		if !ok {
			return resolvedNode{}, invalidSpecError("schema at pointer %q is not an object", current)
		}

		rawRef, hasRef := node["$ref"]
		if !hasRef {
			return resolvedNode{node: node, pointer: current, sourceRef: sourceRef}, nil
		}
		ref, ok := rawRef.(string)
		if !ok {
			return resolvedNode{}, invalidSpecError("$ref at pointer %q must be a string", current)
		}
		if isRemoteRef(ref) {
			return resolvedNode{remote: true, remoteAt: current + "/$ref", sourceRef: sourceRef}, nil
		}
		if sourceRef == "" {
			sourceRef = ref
		}
		current = localPointer(ref)
	}
	return resolvedNode{}, invalidSpecError("local $ref chain from pointer %q exceeds the maximum of %d", startPointer, maxLocalRefDepth)
}

// finalizeConversion applies duplicate-name and sensitive-name rules, then
// builds the merged input schema and its bindings.
func (r *run) finalizeConversion(op domain.Operation, candidates []candidate, state *opState) domain.InputSchemaConversion {
	nameCounts := make(map[string]int, len(candidates))
	for _, c := range candidates {
		nameCounts[c.name]++
	}

	drop := make([]bool, len(candidates))

	// R-05: same-name properties are removed entirely; never rename and
	// never silently overwrite. Duplicate detection runs on the full merged
	// set so a name is still reported even when it is also sensitive.
	var duplicateNames []string
	for name, count := range nameCounts {
		if count > 1 {
			duplicateNames = append(duplicateNames, name)
		}
	}
	sort.Strings(duplicateNames)
	for _, name := range duplicateNames {
		locations := make([]string, 0, 2)
		seenLocations := make(map[string]struct{})
		for i, c := range candidates {
			if c.name != name {
				continue
			}
			drop[i] = true
			location := string(c.in)
			if _, exists := seenLocations[location]; !exists {
				seenLocations[location] = struct{}{}
				locations = append(locations, location)
			}
		}
		sort.Strings(locations)
		state.reasons[domain.ReasonDuplicatePropertyName] = struct{}{}
		r.addWarning(domain.ReasonDuplicatePropertyName, operationPointer(op), fmt.Sprintf(
			"property %q appears in multiple input locations (%s); all definitions were removed",
			name, strings.Join(locations, ", "),
		))
	}

	// AR-01: sensitive names in header/query/body are removed and warned per
	// occurrence. Path properties are not filtered (they name URL segments,
	// not client-supplied credential slots).
	for i, c := range candidates {
		switch c.in {
		case domain.InHeader, domain.InQuery, domain.InBody:
		default:
			continue
		}
		if _, sensitive := sensitivePropertyNames[normalizeName(c.name)]; !sensitive {
			continue
		}
		drop[i] = true
		state.reasons[domain.ReasonSensitiveParameterName] = struct{}{}
		location := c.location
		if c.in == domain.InBody {
			location = c.bodyPointer
		}
		if location == "" {
			location = string(operationPointer(op))
		}
		r.addWarning(domain.ReasonSensitiveParameterName, domain.JSONPointer(location), fmt.Sprintf(
			"property %q in %q is a sensitive parameter name; it was removed and will not be mapped upstream",
			c.name, c.in,
		))
	}

	properties := make(domain.JSONSchemaObject, len(candidates))
	bindings := make([]domain.PropertyBinding, 0, len(candidates))
	requiredSet := make(map[string]struct{})
	for i, c := range candidates {
		if drop[i] {
			continue
		}
		properties[c.name] = c.schema
		bindings = append(bindings, domain.PropertyBinding{
			Name:        c.name,
			In:          c.in,
			BodyPointer: c.bodyPointer,
			Required:    c.required,
			SourceRef:   c.sourceRef,
		})
		if c.required {
			requiredSet[c.name] = struct{}{}
		}
	}
	sort.Slice(bindings, func(i, j int) bool { return bindings[i].Name < bindings[j].Name })

	required := make([]string, 0, len(requiredSet))
	for name := range requiredSet {
		required = append(required, name)
	}
	sort.Strings(required)

	schema := domain.JSONSchemaObject{
		"type":                 "object",
		"properties":           properties,
		"additionalProperties": false,
	}
	if len(required) > 0 {
		schema["required"] = stringsToAny(required)
	}

	return domain.InputSchemaConversion{
		JSONSchema:  schema,
		Bindings:    bindings,
		Unsupported: sortedReasons(state.reasons),
	}
}

// sensitivePropertyNames is the frozen AR-01 set. Names are compared after
// normalizeName, so "api_key" maps onto "api-key" without listing both.
var sensitivePropertyNames = map[string]struct{}{
	"authorization": {},
	"cookie":        {},
	"set-cookie":    {},
	"api-key":       {},
	"x-api-key":     {},
	"token":         {},
	"password":      {},
	"secret":        {},
	"credential":    {},
}

// normalizeName lower-cases, trims and maps underscores to hyphens so
// "API_KEY", " api_key " and "api-key" all match the same entry.
func normalizeName(name string) string {
	normalized := strings.ToLower(strings.TrimSpace(name))
	return strings.ReplaceAll(normalized, "_", "-")
}

// compositionKeyword returns the first unsupported composition keyword in a
// fixed order so diagnostics are deterministic.
func compositionKeyword(node map[string]any) (string, bool) {
	for _, keyword := range []string{"allOf", "oneOf", "anyOf"} {
		if _, exists := node[keyword]; exists {
			return keyword, true
		}
	}
	return "", false
}

// isObjectSchema reports whether a resolved request body schema can act as
// the tool input object: it declares type=object or carries properties.
func isObjectSchema(node map[string]any) bool {
	if _, exists := node["properties"]; exists {
		return true
	}
	typeName, ok := node["type"].(string)
	return ok && typeName == "object"
}

// isRemoteRef classifies a $ref value. Local pointers are "#..." fragments or
// "/..." document pointers. Protocol-relative "//" values are remote per
// ADR-0003, as are absolute URLs and relative file paths.
func isRemoteRef(ref string) bool {
	if strings.HasPrefix(ref, "#") {
		return false
	}
	if strings.HasPrefix(ref, "//") {
		return true
	}
	return !strings.HasPrefix(ref, "/")
}

// localPointer strips the leading "#" from a local fragment. Plain "/..."
// pointers are returned unchanged.
func localPointer(ref string) string {
	if strings.HasPrefix(ref, "#") {
		return strings.TrimPrefix(ref, "#")
	}
	return ref
}

// isJSONMediaType reports whether a request media type is JSON (application/json
// or a +json suffix). REQ-0103 sets Supported=false for non-JSON bodies; this is
// a defensive re-check so conversion never maps a non-JSON body.
func isJSONMediaType(mediaType string) bool {
	base := mediaType
	if index := strings.IndexByte(base, ';'); index >= 0 {
		base = base[:index]
	}
	base = strings.ToLower(strings.TrimSpace(base))
	return base == "application/json" || strings.HasSuffix(base, "+json")
}

func operationPointer(op domain.Operation) domain.JSONPointer {
	return domain.JSONPointer("/paths/" + escapePointerToken(op.Path) + "/" + strings.ToLower(op.Method))
}

// lookupPointer resolves an RFC 6901 pointer against the document. An empty
// pointer identifies the document root.
func lookupPointer(root any, pointer string) (any, bool) {
	if pointer == "" {
		return root, true
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, false
	}
	current := root
	for _, rawToken := range strings.Split(pointer[1:], "/") {
		token := strings.ReplaceAll(strings.ReplaceAll(rawToken, "~1", "/"), "~0", "~")
		switch node := current.(type) {
		case map[string]any:
			next, exists := node[token]
			if !exists {
				return nil, false
			}
			current = next
		case []any:
			index, err := strconv.Atoi(token)
			if err != nil || index < 0 || index >= len(node) {
				return nil, false
			}
			current = node[index]
		default:
			return nil, false
		}
	}
	return current, true
}

// escapePointerToken applies RFC 6901 escaping: "~" becomes "~0" before "/"
// becomes "~1" so a single pass cannot double-escape.
func escapePointerToken(token string) string {
	token = strings.ReplaceAll(token, "~", "~0")
	return strings.ReplaceAll(token, "/", "~1")
}

// stringList reads a "required" array, keeps only strings, de-duplicates and
// sorts by name. Both []any (decoded JSON/YAML) and []string are accepted.
func stringList(raw any, pointer string) ([]string, error) {
	var values []string
	switch list := raw.(type) {
	case []any:
		values = make([]string, 0, len(list))
		for _, item := range list {
			name, ok := item.(string)
			if !ok {
				return nil, invalidSpecError("schema at pointer %q: \"required\" must contain only strings", pointer)
			}
			values = append(values, name)
		}
	case []string:
		values = append(values, list...)
	default:
		return nil, invalidSpecError("schema at pointer %q: \"required\" must be an array", pointer)
	}

	seen := make(map[string]struct{}, len(values))
	unique := make([]string, 0, len(values))
	for _, name := range values {
		if _, exists := seen[name]; exists {
			continue
		}
		seen[name] = struct{}{}
		unique = append(unique, name)
	}
	sort.Strings(unique)
	return unique, nil
}

// filterRequired removes required names that no longer have a surviving
// property, so an omitted unsupported property does not leave an unsatisfiable
// required entry. When no properties object was processed, names are kept.
func filterRequired(names []string, propertyNames map[string]struct{}) []string {
	if propertyNames == nil {
		return names
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		if _, exists := propertyNames[name]; exists {
			out = append(out, name)
		}
	}
	return out
}

func numericValue(raw any) (float64, bool) {
	switch value := raw.(type) {
	case float64:
		return value, true
	case float32:
		return float64(value), true
	case int:
		return float64(value), true
	case int32:
		return float64(value), true
	case int64:
		return float64(value), true
	default:
		return 0, false
	}
}

func sortedStringKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func stringsToAny(values []string) []any {
	out := make([]any, len(values))
	for i, value := range values {
		out[i] = value
	}
	return out
}

func sortedReasons(set map[domain.DiagnosticReason]struct{}) []domain.DiagnosticReason {
	if len(set) == 0 {
		return nil
	}
	out := make([]domain.DiagnosticReason, 0, len(set))
	for reason := range set {
		out = append(out, reason)
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

func containsString(values []string, want string) bool {
	for _, value := range values {
		if value == want {
			return true
		}
	}
	return false
}

func containsKey(values map[string]struct{}, want string) bool {
	_, exists := values[want]
	return exists
}

func (r *run) addWarning(code domain.DiagnosticReason, location domain.JSONPointer, message string) {
	r.warnings = append(r.warnings, domain.Warning{
		Code:     code,
		Location: location,
		Message:  message,
	})
}

// sortedWarnings sorts by Location, Code and Message and drops exact
// duplicates so repeated conversion is deterministic.
func (r *run) sortedWarnings() []domain.Warning {
	if len(r.warnings) == 0 {
		return nil
	}
	sort.Slice(r.warnings, func(i, j int) bool {
		if r.warnings[i].Location != r.warnings[j].Location {
			return r.warnings[i].Location < r.warnings[j].Location
		}
		if r.warnings[i].Code != r.warnings[j].Code {
			return r.warnings[i].Code < r.warnings[j].Code
		}
		return r.warnings[i].Message < r.warnings[j].Message
	})
	out := make([]domain.Warning, 0, len(r.warnings))
	for i, warning := range r.warnings {
		if i > 0 && warning == r.warnings[i-1] {
			continue
		}
		out = append(out, warning)
	}
	return out
}

func invalidSpecError(format string, args ...any) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     domain.CodeInvalidSpec,
		Message:  fmt.Sprintf(format, args...),
	}
}

func internalError(message string) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryInternal,
		Code:     domain.CodeInternal,
		Message:  message,
	}
}
