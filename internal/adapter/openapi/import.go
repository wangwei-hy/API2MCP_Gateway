// 本地 OpenAPI 3.0/3.1 文件导入器：单次读取、体积/深度/节点上限校验与摘要生成。
// 远程 $ref 只记录位置不发起网络访问；导入阶段绝不依赖外部网络。

// Package openapi implements the local-only OpenAPI document importer
// (REQ-0102). It reads a single local JSON or YAML file, validates the basic
// OpenAPI 3.0/3.1 structure, enforces byte/depth/node limits and records
// remote $ref locations without ever resolving or fetching them.
//
// The package performs no network access of any kind (including DNS) and does
// not parse any $ref target, not even local "#/..." pointers; local reference
// resolution belongs to REQ-0104 (ADR-0003, R-04).
package openapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
	"github.com/api2mcp/gateway/internal/platform/redact"
)

// SpecImporter imports one local OpenAPI document into the in-memory domain
// model (module-interfaces-v0.1.md §3.1).
type SpecImporter interface {
	Import(ctx context.Context, path string, limits ImportLimits) (*domain.SpecDocument, error)
}

// ImportLimits bounds the cost of one import. Every field must be greater than
// zero for the value to be usable.
type ImportLimits struct {
	MaxBytes int64
	MaxDepth int
	MaxNodes int
}

// openAPIVersionPattern accepts the supported OpenAPI 3.0.x / 3.1.x versions
// (both "3.0"/"3.1" and "3.0.x"/"3.1.x" spellings).
var openAPIVersionPattern = regexp.MustCompile(`^3\.(0|1)(\.\d+)?$`)

// Sentinels used to distinguish which bound was exceeded while walking Data.
var (
	errMaxDepthExceeded = errors.New("maximum nesting depth exceeded")
	errMaxNodesExceeded = errors.New("maximum node count exceeded")
)

// Adapter is the REQ-0102 SpecImporter implementation.
//
// The optional NetworkGuard is stored only so callers can prove that the
// import path never dials or resolves: this adapter never invokes it. There is
// no network client in this package at all (AR-09).
type Adapter struct {
	limits ImportLimits
	guard  ports.NetworkGuard
}

var _ SpecImporter = (*Adapter)(nil)

// NewAdapter builds an importer whose limits act as defaults when Import is
// called with invalid limits. Production passes nil for guard; tests pass a
// counting guard and assert zero dial/DNS calls.
func NewAdapter(limits ImportLimits, guard ports.NetworkGuard) *Adapter {
	return &Adapter{limits: limits, guard: guard}
}

// Import reads and validates one local OpenAPI document. The returned
// SpecDocument.RawSpec is a copy of the exact bytes read from the local file
// after limit checks (CR-V02-0002).
//
// limits is used when all of its fields are positive; otherwise the limits
// given to NewAdapter are used. If neither set is valid the call fails with an
// Internal/INTERNAL error instead of silently running without bounds.
func (a *Adapter) Import(ctx context.Context, path string, limits ImportLimits) (*domain.SpecDocument, error) {
	effective, ok := resolveLimits(limits, a.limits)
	if !ok {
		return nil, newInternalError("import limits are invalid: max_bytes, max_depth and max_nodes must all be greater than zero")
	}

	if err := ctx.Err(); err != nil {
		return nil, err
	}

	content, err := readLocalFile(ctx, path, effective.MaxBytes)
	if err != nil {
		return nil, err
	}
	if int64(len(content)) > effective.MaxBytes {
		return nil, newValidationError(
			domain.CodeRequestTooLarge,
			"spec file %q exceeds the maximum size of %d bytes",
			path, effective.MaxBytes,
		)
	}
	if len(content) == 0 {
		return nil, newValidationError(domain.CodeInvalidSpec, "spec file %q is empty", path)
	}

	sum := sha256.Sum256(content)
	format := detectFormat(path, content)

	spec, err := parseSpec(path, format, content)
	if err != nil {
		return nil, err
	}

	openAPIVersion, title, documentVersion, err := validateStructure(path, spec)
	if err != nil {
		return nil, err
	}

	if err := enforceLimits(ctx, spec, effective); err != nil {
		switch {
		case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
			return nil, err
		case errors.Is(err, errMaxDepthExceeded):
			return nil, newValidationError(
				domain.CodeInvalidSpec,
				"spec file %q exceeds the maximum nesting depth of %d",
				path, effective.MaxDepth,
			)
		case errors.Is(err, errMaxNodesExceeded):
			return nil, newValidationError(
				domain.CodeInvalidSpec,
				"spec file %q exceeds the maximum node count of %d",
				path, effective.MaxNodes,
			)
		default:
			return nil, newValidationError(domain.CodeInvalidSpec, "spec file %q: %v", path, err)
		}
	}

	return &domain.SpecDocument{
		Path:               path,
		SHA256:             hex.EncodeToString(sum[:]),
		Title:              title,
		Version:            documentVersion,
		Format:             format,
		OpenAPIVersion:     openAPIVersion,
		Data:               spec,
		RawSpec:            append([]byte(nil), content...),
		SizeBytes:          int64(len(content)),
		RemoteRefLocations: collectRemoteRefs(spec),
	}, nil
}

// NewSpecSummary maps a document to the non-sensitive import summary
// (domain-model-v0.1.md §3.2, R-03).
//
// OperationCount is deliberately fixed at zero: the single authoritative
// operation count is ExtractionResult.Count from REQ-0103, filled in by the
// orchestration layer (T-IMPL-09). The importer must never count operations on
// its own.
func NewSpecSummary(doc *domain.SpecDocument) domain.SpecSummary {
	if doc == nil {
		return domain.SpecSummary{}
	}
	return domain.SpecSummary{
		FilePath:       doc.Path,
		SHA256:         doc.SHA256,
		Title:          doc.Title,
		Version:        doc.Version,
		Format:         string(doc.Format),
		OpenAPIVersion: doc.OpenAPIVersion,
		SizeBytes:      doc.SizeBytes,
		// OperationCount intentionally left at 0 (REQ-0103 is authoritative).
	}
}

// resolveLimits picks the effective limits. The per-call value wins when it is
// fully positive; otherwise the constructor defaults are used.
func resolveLimits(requested, defaults ImportLimits) (ImportLimits, bool) {
	if requested.isValid() {
		return requested, true
	}
	if defaults.isValid() {
		return defaults, true
	}
	return ImportLimits{}, false
}

func (l ImportLimits) isValid() bool {
	return l.MaxBytes > 0 && l.MaxDepth > 0 && l.MaxNodes > 0
}

// contextReader aborts a read as soon as the context is cancelled, so a
// cancelled import stops local I/O instead of draining the file.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (cr contextReader) Read(p []byte) (int, error) {
	if err := cr.ctx.Err(); err != nil {
		return 0, err
	}
	return cr.r.Read(p)
}

// readLocalFile reads at most limit+1 bytes so the caller can detect an
// oversized file without allocating beyond the configured bound.
func readLocalFile(ctx context.Context, path string, limit int64) ([]byte, error) {
	file, err := os.Open(path)
	if err != nil {
		return nil, newValidationError(domain.CodeInvalidSpec, "cannot open spec file: %v", err)
	}
	defer file.Close()

	// Guard the +1 sentinel against int64 overflow for an extreme limit.
	readLimit := limit
	if readLimit < math.MaxInt64 {
		readLimit++
	}

	content, err := io.ReadAll(io.LimitReader(contextReader{ctx: ctx, r: file}, readLimit))
	if err != nil {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return nil, ctxErr
		}
		return nil, newValidationError(domain.CodeInvalidSpec, "cannot read spec file %q: %v", path, err)
	}
	return content, nil
}

// detectFormat prefers the file extension and falls back to content sniffing
// (JSON first, then YAML) for unknown extensions.
func detectFormat(path string, content []byte) domain.SpecFormat {
	switch strings.ToLower(filepath.Ext(path)) {
	case ".json":
		return domain.FormatJSON
	case ".yaml", ".yml":
		return domain.FormatYAML
	}
	if json.Valid(content) {
		return domain.FormatJSON
	}
	return domain.FormatYAML
}

// parseSpec decodes the raw bytes, normalizes every value into the allowed
// JSON value set and requires an object at the top level.
func parseSpec(path string, format domain.SpecFormat, content []byte) (map[string]any, error) {
	var raw any
	switch format {
	case domain.FormatJSON:
		if err := json.Unmarshal(content, &raw); err != nil {
			return nil, newJSONError(path, content, err)
		}
	case domain.FormatYAML:
		if err := yaml.Unmarshal(content, &raw); err != nil {
			return nil, newValidationError(domain.CodeInvalidSpec, "spec file %q: invalid YAML: %v", path, err)
		}
	default:
		return nil, newValidationError(domain.CodeInvalidSpec, "spec file %q: unsupported format %q", path, format)
	}

	normalized, err := normalizeValue(raw)
	if err != nil {
		return nil, newValidationError(domain.CodeInvalidSpec, "spec file %q: %v", path, err)
	}
	spec, ok := normalized.(map[string]any)
	if !ok {
		return nil, newValidationError(domain.CodeInvalidSpec, "spec file %q: top-level document must be an object", path)
	}
	return spec, nil
}

// normalizeValue maps YAML's richer value set onto the JSON value set:
// nil/bool/string/float64/[]any/map[string]any. JSON nodes already satisfy it;
// YAML integers are widened to float64 to match JSON, and any value outside
// the allowed set (for example a time.Time or a non-string mapping key) is
// rejected instead of being silently coerced.
func normalizeValue(value any) (any, error) {
	switch v := value.(type) {
	case nil, bool, string, float64:
		return v, nil
	case int:
		return float64(v), nil
	case int8:
		return float64(v), nil
	case int16:
		return float64(v), nil
	case int32:
		return float64(v), nil
	case int64:
		return float64(v), nil
	case uint:
		return float64(v), nil
	case uint8:
		return float64(v), nil
	case uint16:
		return float64(v), nil
	case uint32:
		return float64(v), nil
	case uint64:
		return float64(v), nil
	case uintptr:
		return float64(v), nil
	case float32:
		return float64(v), nil
	case json.Number:
		number, err := v.Float64()
		if err != nil {
			return nil, fmt.Errorf("number %q cannot be represented as a float64", v.String())
		}
		return number, nil
	case []any:
		out := make([]any, len(v))
		for i, item := range v {
			normalized, err := normalizeValue(item)
			if err != nil {
				return nil, fmt.Errorf("item %d: %w", i, err)
			}
			out[i] = normalized
		}
		return out, nil
	case map[string]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			normalized, err := normalizeValue(item)
			if err != nil {
				return nil, fmt.Errorf("key %q: %w", key, err)
			}
			out[key] = normalized
		}
		return out, nil
	case map[any]any:
		out := make(map[string]any, len(v))
		for key, item := range v {
			stringKey, ok := key.(string)
			if !ok {
				return nil, fmt.Errorf("mapping key of type %T is not a string", key)
			}
			normalized, err := normalizeValue(item)
			if err != nil {
				return nil, fmt.Errorf("key %q: %w", stringKey, err)
			}
			out[stringKey] = normalized
		}
		return out, nil
	default:
		return nil, fmt.Errorf("value of type %T is not a supported JSON value", value)
	}
}

// validateStructure checks the mandatory OpenAPI 3.0/3.1 base fields.
//
// A missing or wrongly-typed field is INVALID_SPEC; a string version that is
// not 3.0.x/3.1.x is UNSUPPORTED_VERSION (error-model-v0.1.md §3.1).
func validateStructure(path string, spec map[string]any) (openAPIVersion, title, documentVersion string, err error) {
	rawVersion, ok := spec["openapi"]
	if !ok {
		return "", "", "", newValidationError(domain.CodeInvalidSpec, "spec file %q: missing required field %q", path, "openapi")
	}
	openAPIVersion, ok = rawVersion.(string)
	if !ok {
		return "", "", "", newValidationError(domain.CodeInvalidSpec, "spec file %q: field %q must be a string", path, "openapi")
	}
	if !openAPIVersionPattern.MatchString(openAPIVersion) {
		return "", "", "", newValidationError(
			domain.CodeUnsupportedVersion,
			"spec file %q: unsupported OpenAPI version %q (supported: 3.0.x, 3.1.x)",
			path, openAPIVersion,
		)
	}

	info, ok := spec["info"].(map[string]any)
	if !ok {
		return "", "", "", newValidationError(domain.CodeInvalidSpec, "spec file %q: field %q must be an object", path, "info")
	}
	title, ok = info["title"].(string)
	if !ok || strings.TrimSpace(title) == "" {
		return "", "", "", newValidationError(domain.CodeInvalidSpec, "spec file %q: field %q must be a non-empty string", path, "info.title")
	}
	documentVersion, ok = info["version"].(string)
	if !ok || strings.TrimSpace(documentVersion) == "" {
		return "", "", "", newValidationError(domain.CodeInvalidSpec, "spec file %q: field %q must be a non-empty string", path, "info.version")
	}

	if _, ok := spec["paths"].(map[string]any); !ok {
		return "", "", "", newValidationError(domain.CodeInvalidSpec, "spec file %q: field %q must be an object", path, "paths")
	}

	return openAPIVersion, title, documentVersion, nil
}

// enforceLimits walks Data with bounded recursion: the root is depth 0 and
// every child value is one level deeper. Each value (map, slice or scalar)
// counts as one node; map keys are part of their map node. The context is
// checked every 1024 nodes so cancellation interrupts large documents.
func enforceLimits(ctx context.Context, spec map[string]any, limits ImportLimits) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	nodes := 0
	var walk func(value any, depth int) error
	walk = func(value any, depth int) error {
		if depth > limits.MaxDepth {
			return errMaxDepthExceeded
		}
		nodes++
		if nodes > limits.MaxNodes {
			return errMaxNodesExceeded
		}
		if nodes%1024 == 0 {
			if err := ctx.Err(); err != nil {
				return err
			}
		}

		switch node := value.(type) {
		case map[string]any:
			for _, child := range node {
				if err := walk(child, depth+1); err != nil {
					return err
				}
			}
		case []any:
			for _, child := range node {
				if err := walk(child, depth+1); err != nil {
					return err
				}
			}
		}
		return nil
	}

	if err := walk(spec, 0); err != nil {
		return err
	}
	return ctx.Err()
}

// newJSONError converts an encoding/json error into a redacted INVALID_SPEC
// error with a best-effort line/column derived from the error offset.
func newJSONError(path string, content []byte, err error) error {
	var syntaxErr *json.SyntaxError
	if errors.As(err, &syntaxErr) {
		line, column := lineColumn(content, syntaxErr.Offset)
		return newValidationError(
			domain.CodeInvalidSpec,
			"spec file %q: invalid JSON at line %d, column %d: %v",
			path, line, column, err,
		)
	}
	var typeErr *json.UnmarshalTypeError
	if errors.As(err, &typeErr) {
		line, column := lineColumn(content, typeErr.Offset)
		return newValidationError(
			domain.CodeInvalidSpec,
			"spec file %q: invalid JSON at line %d, column %d: %v",
			path, line, column, err,
		)
	}
	return newValidationError(domain.CodeInvalidSpec, "spec file %q: invalid JSON: %v", path, err)
}

// lineColumn converts a 1-based byte offset into a 1-based line and column.
func lineColumn(content []byte, offset int64) (int, int) {
	if offset < 0 {
		offset = 0
	}
	if offset > int64(len(content)) {
		offset = int64(len(content))
	}
	line := 1 + bytes.Count(content[:offset], []byte{'\n'})
	lastNewline := bytes.LastIndexByte(content[:offset], '\n')
	column := int(offset) - lastNewline
	return line, column
}

func newValidationError(code, format string, args ...any) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryValidation,
		Code:     code,
		Message:  redact.Error(fmt.Sprintf(format, args...)),
	}
}

func newInternalError(format string, args ...any) *domain.GatewayError {
	return &domain.GatewayError{
		Category: domain.CategoryInternal,
		Code:     domain.CodeInternal,
		Message:  redact.Error(fmt.Sprintf(format, args...)),
	}
}
