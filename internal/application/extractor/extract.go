// 从导入的 OpenAPI 文档中确定性提取 Operation 的十字段。
// 缺失或非法的 operationId 采用 CountKey 派生，不支持结构记录 DiagnosticReason 而非静默生成。

// Package extractor turns an imported OpenAPI document (REQ-0102) into the
// stable, read-only Operation model (REQ-0103).
//
// It is a pure in-memory transformation: no file, network, database or MCP
// access is performed and no panic is used for control flow. The only
// project dependency is internal/domain (module-interfaces-v0.1.md §1.1);
// REQ-0103 must not import the REQ-0102 adapter and REQ-0104 owns local
// schema resolution.
package extractor

import (
	"context"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/api2mcp/gateway/internal/domain"
)

const (
	// ctxCheckEvery bounds how many work items may be processed between
	// context cancellation checks. Extraction is pure CPU work; a large spec
	// must still stop promptly on cancellation.
	ctxCheckEvery = 1024
	// maxLocalRefDepth bounds requestBody local-$ref chains so a crafted
	// document cannot recurse indefinitely.
	maxLocalRefDepth = 64
)

// OperationExtractor is the REQ-0103 port owned by this package
// (module-interfaces-v0.1.md §3.2).
type OperationExtractor interface {
	Extract(ctx context.Context, doc *domain.SpecDocument) (*ExtractionResult, error)
}

// ExtractionResult is the deterministic extraction outcome. Count is the
// single authoritative Operation count for SpecSummary (R-03).
type ExtractionResult struct {
	Operations []domain.Operation
	Count      int
	Warnings   []domain.Warning
}

// Extractor implements OperationExtractor. It is stateless and safe to
// reuse; all mutable state lives in a per-call run.
type Extractor struct{}

// NewExtractor returns a stateless OperationExtractor.
func NewExtractor() *Extractor {
	return &Extractor{}
}

var _ OperationExtractor = (*Extractor)(nil)

// httpMethods is the OpenAPI path-item method key set. Any other key
// (parameters, servers, summary, description, x-*, $ref, ...) is not an
// operation.
var httpMethods = map[string]struct{}{
	"get":     {},
	"put":     {},
	"post":    {},
	"delete":  {},
	"options": {},
	"head":    {},
	"patch":   {},
	"trace":   {},
}

// parameterNode carries a parameter object together with the JSON Pointer
// where it appears, so SchemaRef pointers stay traceable.
type parameterNode struct {
	node    map[string]any
	pointer string
}

// rawOperation is the pre-identity view of one path-item operation.
type rawOperation struct {
	path           string
	methodKey      string
	method         string
	pointer        string
	node           map[string]any
	pathParams     []parameterNode
	operationID    string
	hasOperationID bool
}

// Extract implements OperationExtractor.
func (e *Extractor) Extract(ctx context.Context, doc *domain.SpecDocument) (*ExtractionResult, error) {
	if doc == nil || doc.Data == nil {
		return nil, &domain.GatewayError{
			Category: domain.CategoryValidation,
			Code:     domain.CodeInvalidSpec,
			Message:  "missing specification document",
		}
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	run := &run{
		doc:      doc,
		checker:  &ctxChecker{ctx: ctx},
		opIDUses: make(map[string]int),
	}
	return run.extract()
}

// run holds per-call mutable state.
type run struct {
	doc      *domain.SpecDocument
	checker  *ctxChecker
	warnings []domain.Warning
	opIDUses map[string]int
}

// ctxChecker counts work items and checks ctx every ctxCheckEvery items.
type ctxChecker struct {
	ctx context.Context
	n   int
}

func (c *ctxChecker) tick() error {
	c.n++
	if c.n%ctxCheckEvery != 0 {
		return nil
	}
	return c.ctx.Err()
}

func (r *run) extract() (*ExtractionResult, error) {
	paths, _ := r.doc.Data["paths"].(map[string]any)
	pathKeys := sortedKeys(paths)

	raws := make([]*rawOperation, 0, len(pathKeys))
	for _, path := range pathKeys {
		if err := r.checker.tick(); err != nil {
			return nil, err
		}
		item, ok := paths[path].(map[string]any)
		if !ok {
			continue
		}
		pathPtr := "/paths/" + escapePointerToken(path)
		pathParams := collectParameterNodes(item["parameters"], pathPtr+"/parameters")

		for _, methodKey := range sortedKeys(item) {
			method := strings.ToLower(methodKey)
			if _, ok := httpMethods[method]; !ok {
				continue
			}
			node, ok := item[methodKey].(map[string]any)
			if !ok {
				continue
			}
			if err := r.checker.tick(); err != nil {
				return nil, err
			}
			raw := &rawOperation{
				path:       path,
				methodKey:  methodKey,
				method:     strings.ToUpper(method),
				pointer:    pathPtr + "/" + methodKey,
				node:       node,
				pathParams: pathParams,
			}
			if id, ok := node["operationId"].(string); ok && id != "" {
				raw.operationID = id
				raw.hasOperationID = true
				r.opIDUses[id]++
			}
			raws = append(raws, raw)
		}
	}

	operations := make([]domain.Operation, 0, len(raws))
	for _, raw := range raws {
		if err := r.checker.tick(); err != nil {
			return nil, err
		}
		op, err := r.extractOperation(raw)
		if err != nil {
			return nil, err
		}
		operations = append(operations, op)
	}

	sort.Slice(operations, func(i, j int) bool {
		if operations[i].Path != operations[j].Path {
			return operations[i].Path < operations[j].Path
		}
		return operations[i].Method < operations[j].Method
	})

	for _, location := range r.doc.RemoteRefLocations {
		r.warnings = append(r.warnings, domain.Warning{
			Code:     domain.ReasonRemoteRef,
			Location: location,
			Message:  "remote or non-local $ref is not supported in v0.1; the reference was not accessed",
		})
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

	return &ExtractionResult{
		Operations: operations,
		Count:      len(operations),
		Warnings:   r.warnings,
	}, nil
}

func (r *run) extractOperation(raw *rawOperation) (domain.Operation, error) {
	op := domain.Operation{
		Path:        raw.path,
		Method:      raw.method,
		CountKey:    raw.method + " " + raw.path,
		Summary:     stringValue(raw.node["summary"]),
		Description: stringValue(raw.node["description"]),
		Deprecated:  boolValue(raw.node["deprecated"]),
	}
	unsupported := make(map[domain.DiagnosticReason]struct{})

	if raw.hasOperationID && r.opIDUses[raw.operationID] == 1 {
		op.OperationID = raw.operationID
	} else {
		op.OperationID = op.CountKey
		message := fmt.Sprintf("operationId is missing; derived operationId %q from Method + Path", op.CountKey)
		if raw.hasOperationID {
			message = fmt.Sprintf("operationId %q is duplicated; derived operationId %q from Method + Path", raw.operationID, op.CountKey)
		}
		r.warnings = append(r.warnings, domain.Warning{
			Code:     domain.ReasonMissingOrDerivedOperationID,
			Location: domain.JSONPointer(raw.pointer),
			Message:  message,
		})
	}

	opParams := collectParameterNodes(raw.node["parameters"], raw.pointer+"/parameters")
	parameters, err := r.extractParameters(raw.pathParams, opParams, unsupported)
	if err != nil {
		return domain.Operation{}, err
	}
	op.Parameters = parameters

	op.RequestBody, err = r.extractRequestBody(raw.node, raw.pointer, unsupported)
	if err != nil {
		return domain.Operation{}, err
	}

	op.Responses = extractResponses(raw.node, raw.pointer)

	op.Security = extractSecurity(r.doc.Data, raw.node)

	if containsRemoteRef(raw.node) || anyRemoteRef(raw.pathParams) {
		unsupported[domain.ReasonRemoteRef] = struct{}{}
	}

	op.Unsupported = sortedReasons(unsupported)
	return op, nil
}

func (r *run) extractParameters(pathParams, opParams []parameterNode, unsupported map[domain.DiagnosticReason]struct{}) ([]domain.Parameter, error) {
	type key struct {
		in   domain.ParameterIn
		name string
	}
	merged := make(map[key]domain.Parameter)

	groups := [][]parameterNode{pathParams, opParams}
	for _, group := range groups {
		for _, pn := range group {
			if err := r.checker.tick(); err != nil {
				return nil, err
			}
			if pn.node == nil {
				continue
			}
			inRaw, ok := pn.node["in"].(string)
			if !ok {
				continue
			}
			in := domain.ParameterIn(strings.ToLower(strings.TrimSpace(inRaw)))
			switch in {
			case domain.InPath, domain.InQuery, domain.InHeader, domain.InCookie:
			default:
				// Unknown locations are skipped entirely; v0.1 has no marker
				// for them and must not fabricate one.
				continue
			}
			name := stringValue(pn.node["name"])
			param := domain.Parameter{
				Name:        name,
				In:          in,
				SchemaRef:   parameterSchemaRef(pn.node, pn.pointer),
				Required:    boolValue(pn.node["required"]),
				Description: stringValue(pn.node["description"]),
				Unsupported: in == domain.InCookie,
			}
			if param.Unsupported {
				unsupported[domain.ReasonCookieParam] = struct{}{}
			}
			merged[key{in: in, name: name}] = param
		}
	}

	if len(merged) == 0 {
		return nil, nil
	}
	out := make([]domain.Parameter, 0, len(merged))
	for _, param := range merged {
		out = append(out, param)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].In != out[j].In {
			return out[i].In < out[j].In
		}
		return out[i].Name < out[j].Name
	})
	return out, nil
}

func (r *run) extractRequestBody(opNode map[string]any, opPtr string, unsupported map[domain.DiagnosticReason]struct{}) (*domain.RequestBodyInfo, error) {
	raw, exists := opNode["requestBody"]
	if !exists || raw == nil {
		return nil, nil
	}
	rbPtr := opPtr + "/requestBody"
	rb, ok := raw.(map[string]any)
	if !ok {
		return nil, nil
	}

	if ref, ok := rb["$ref"].(string); ok {
		if !strings.HasPrefix(ref, "#") {
			// Remote request bodies are never resolved or accessed. The
			// operation-level RemoteRef marker is added by the subtree scan.
			return &domain.RequestBodyInfo{SchemaRef: ref}, nil
		}
		resolved, targetPtr, ok := resolveLocalRef(r.doc.Data, ref)
		if !ok {
			r.warnings = append(r.warnings, domain.Warning{
				Code:     domain.ReasonMissingRefTarget,
				Location: domain.JSONPointer(rbPtr),
				Message:  "requestBody $ref target is missing or unresolvable; request body was not extracted",
			})
			unsupported[domain.ReasonMissingRefTarget] = struct{}{}
			return &domain.RequestBodyInfo{SchemaRef: ref}, nil
		}
		rb = resolved
		rbPtr = targetPtr
	}

	info := &domain.RequestBodyInfo{}
	content, ok := rb["content"].(map[string]any)
	if !ok || len(content) == 0 {
		return info, nil
	}

	mediaType, isJSON := selectMediaType(content)
	info.MediaType = mediaType
	info.Supported = isJSON
	if !isJSON {
		unsupported[domain.ReasonNonJSONBody] = struct{}{}
	}
	if media, ok := content[mediaType].(map[string]any); ok {
		info.SchemaRef = mediaSchemaRef(media, rbPtr+"/content/"+escapePointerToken(mediaType))
	}
	return info, nil
}

func extractResponses(opNode map[string]any, opPtr string) []domain.ResponseInfo {
	responses, ok := opNode["responses"].(map[string]any)
	if !ok || len(responses) == 0 {
		return nil
	}
	statuses := sortedKeys(responses)
	out := make([]domain.ResponseInfo, 0, len(statuses))
	for _, status := range statuses {
		node, _ := responses[status].(map[string]any)
		respPtr := opPtr + "/responses/" + escapePointerToken(status)
		info := domain.ResponseInfo{
			Status:      status,
			Description: stringValue(node["description"]),
		}
		if content, ok := node["content"].(map[string]any); ok {
			if media, ok := content["application/json"].(map[string]any); ok {
				info.SchemaRef = mediaSchemaRef(media, respPtr+"/content/"+escapePointerToken("application/json"))
			}
		}
		out = append(out, info)
	}
	return out
}

func extractSecurity(root, opNode map[string]any) []domain.SecurityRequirement {
	raw, exists := opNode["security"]
	if !exists {
		raw = root["security"]
	}
	requirements, ok := raw.([]any)
	if !ok {
		return nil
	}

	var out []domain.SecurityRequirement
	for _, item := range requirements {
		requirement, ok := item.(map[string]any)
		if !ok {
			continue
		}
		for scheme, rawScopes := range requirement {
			entry := domain.SecurityRequirement{Scheme: scheme}
			if scopes, ok := rawScopes.([]any); ok {
				entry.Scopes = make([]string, 0, len(scopes))
				for _, scope := range scopes {
					if value, ok := scope.(string); ok {
						entry.Scopes = append(entry.Scopes, value)
					}
				}
			}
			out = append(out, entry)
		}
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Scheme != out[j].Scheme {
			return out[i].Scheme < out[j].Scheme
		}
		return strings.Join(out[i].Scopes, "\x00") < strings.Join(out[j].Scopes, "\x00")
	})
	return out
}

// selectMediaType picks the executable request media type. An exact
// application/json wins, then the lexicographically first *+json media type;
// otherwise the lexicographically first media type is reported unsupported.
func selectMediaType(content map[string]any) (string, bool) {
	keys := sortedKeys(content)
	var exactJSON string
	var suffixJSON []string
	for _, key := range keys {
		base := mediaTypeBase(key)
		if strings.EqualFold(base, "application/json") {
			if exactJSON == "" {
				exactJSON = key
			}
			continue
		}
		if strings.HasSuffix(strings.ToLower(base), "+json") {
			suffixJSON = append(suffixJSON, key)
		}
	}
	if exactJSON != "" {
		return exactJSON, true
	}
	if len(suffixJSON) > 0 {
		return suffixJSON[0], true
	}
	if len(keys) > 0 {
		return keys[0], false
	}
	return "", false
}

// mediaTypeBase strips media type parameters such as "; charset=utf-8".
func mediaTypeBase(mediaType string) string {
	if i := strings.IndexByte(mediaType, ';'); i >= 0 {
		mediaType = mediaType[:i]
	}
	return strings.TrimSpace(mediaType)
}

// parameterSchemaRef prefers a literal schema $ref; otherwise it points at
// the parameter's schema node so the downstream converter can resolve it.
func parameterSchemaRef(param map[string]any, paramPtr string) string {
	schema, exists := param["schema"]
	if !exists {
		return ""
	}
	return schemaRefValue(schema, paramPtr+"/schema")
}

func mediaSchemaRef(media map[string]any, mediaPtr string) string {
	schema, exists := media["schema"]
	if !exists {
		return ""
	}
	return schemaRefValue(schema, mediaPtr+"/schema")
}

func schemaRefValue(schema any, pointer string) string {
	if object, ok := schema.(map[string]any); ok {
		if ref, ok := object["$ref"].(string); ok {
			return ref
		}
	}
	return pointer
}

// resolveLocalRef resolves a local "#/..." JSON Pointer to a request body
// object, following bounded chains of local $ref. The returned pointer is the
// location of the resolved object and is used for nested SchemaRef values.
func resolveLocalRef(root map[string]any, ref string) (map[string]any, string, bool) {
	seen := make(map[string]struct{})
	current := ref
	for depth := 0; depth < maxLocalRefDepth; depth++ {
		if !strings.HasPrefix(current, "#") {
			return nil, "", false
		}
		if _, exists := seen[current]; exists {
			return nil, "", false
		}
		seen[current] = struct{}{}

		pointer := strings.TrimPrefix(current, "#")
		node, ok := lookupPointer(root, pointer)
		if !ok {
			return nil, "", false
		}
		object, ok := node.(map[string]any)
		if !ok {
			return nil, "", false
		}
		if next, ok := object["$ref"].(string); ok {
			current = next
			continue
		}
		return object, pointer, true
	}
	return nil, "", false
}

func lookupPointer(root any, pointer string) (any, bool) {
	if pointer == "" {
		return root, true
	}
	if !strings.HasPrefix(pointer, "/") {
		return nil, false
	}
	current := root
	for _, rawToken := range strings.Split(strings.TrimPrefix(pointer, "/"), "/") {
		token := strings.ReplaceAll(strings.ReplaceAll(rawToken, "~1", "/"), "~0", "~")
		switch node := current.(type) {
		case map[string]any:
			next, ok := node[token]
			if !ok {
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

// containsRemoteRef reports whether a value directly contains a non-local
// $ref string. Local "#" refs are not followed; transitive remote refs reachable
// only through local components belong to REQ-0104 and are not marked here.
func containsRemoteRef(value any) bool {
	switch node := value.(type) {
	case map[string]any:
		if ref, ok := node["$ref"].(string); ok && !strings.HasPrefix(ref, "#") {
			return true
		}
		for _, child := range node {
			if containsRemoteRef(child) {
				return true
			}
		}
	case []any:
		for _, child := range node {
			if containsRemoteRef(child) {
				return true
			}
		}
	}
	return false
}

func anyRemoteRef(nodes []parameterNode) bool {
	for _, node := range nodes {
		if containsRemoteRef(node.node) {
			return true
		}
	}
	return false
}

func collectParameterNodes(raw any, basePointer string) []parameterNode {
	list, ok := raw.([]any)
	if !ok {
		return nil
	}
	out := make([]parameterNode, 0, len(list))
	for index, item := range list {
		node, _ := item.(map[string]any)
		out = append(out, parameterNode{
			node:    node,
			pointer: basePointer + "/" + strconv.Itoa(index),
		})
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

func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func stringValue(value any) string {
	if value, ok := value.(string); ok {
		return value
	}
	return ""
}

func boolValue(value any) bool {
	if value, ok := value.(bool); ok {
		return value
	}
	return false
}

// escapePointerToken applies RFC 6901 escaping: "~" becomes "~0" before "/"
// becomes "~1", so one pass cannot double-escape.
func escapePointerToken(token string) string {
	token = strings.ReplaceAll(token, "~", "~0")
	return strings.ReplaceAll(token, "/", "~1")
}
