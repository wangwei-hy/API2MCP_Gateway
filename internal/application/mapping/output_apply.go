// 输出映射运行期执行（CR-V02-0009，REQ-0206）：纯函数按持久化映射选择、
// 重命名、隐藏上游响应字段；不修改输入、不读取凭证、错误不包含响应载荷。
// 路径语法与保存期校验共享 parseFieldPathSegments，不改变保存期行为。

package mapping

import "github.com/api2mcp/gateway/internal/domain"

const (
	// maxOutputNodes bounds the number of body nodes visited while applying
	// output mappings (NFR-0206-1), preventing traversal bombs. Exceeding the
	// bound returns the generic Internal/INTERNAL error.
	maxOutputNodes = 100000
	// maxOutputDepth bounds recursive traversal while applying mappings. It is
	// aligned with the save-time path depth limit.
	maxOutputDepth = maxOutputPathDepth
)

// ApplyOutput 按输出映射选择/重命名/隐藏上游响应字段（REQ-0206，
// FR-0206-1..6）。
//
// 不修改输入 value；不读取上游凭证；错误不包含任何响应载荷。
//
// len(mappings) == 0 时原样透传 body（保持 v0.1 兼容）。非空时仅输出
// Hidden==false 的映射，输出键为 NewName（非空时）否则字段路径最后一段。
// 路径语法与保存期 parseFieldPath 完全一致（点分对象段、可选 "$." 根前缀、
// 任意段带尾部 "[]" 数组标记）；数组路径按顺序提取为数组，缺失元素跳过，
// 数组存在但为空输出 []；路径不存在或类型不匹配时该输出字段缺省且不报错。
// 无法解析的持久化映射、有效输出名重复、或超出深度/节点上限时返回通用
// Internal/INTERNAL 错误，绝不回显原始载荷、字段值或堆栈。
func ApplyOutput(body any, mappings []domain.OutputMapping) (any, error) {
	if len(mappings) == 0 {
		return body, nil
	}

	type resolvedMapping struct {
		name     string
		segments []fieldPathSegment
		hidden   bool
	}

	resolved := make([]resolvedMapping, 0, len(mappings))
	seenNames := make(map[string]struct{}, len(mappings))
	for _, m := range mappings {
		segments, _, err := parseFieldPathSegments(m.FieldPath)
		if err != nil {
			return nil, outputMappingFailure()
		}
		name := m.NewName
		if name == "" {
			name = segments[len(segments)-1].name
		}
		if !validOutputName(name) {
			return nil, outputMappingFailure()
		}
		if _, duplicate := seenNames[name]; duplicate {
			return nil, outputMappingFailure()
		}
		seenNames[name] = struct{}{}
		resolved = append(resolved, resolvedMapping{name: name, segments: segments, hidden: m.Hidden})
	}

	state := &outputApplyState{}
	out := make(map[string]any, len(resolved))
	for _, m := range resolved {
		if m.hidden {
			continue
		}
		value, found, err := state.extract(body, m.segments, 0)
		if err != nil {
			return nil, err
		}
		if found {
			out[m.name] = value
		}
	}
	return out, nil
}

// outputMappingFailure is the fixed sanitized error for runtime mapping
// failures: it must never include raw payloads, field values or internals.
func outputMappingFailure() error {
	return domain.NewError(domain.CategoryInternal, domain.CodeInternal, "output mapping failed")
}

type outputApplyState struct {
	nodes int
}

func (s *outputApplyState) visit(depth int) error {
	if depth > maxOutputDepth {
		return outputMappingFailure()
	}
	s.nodes++
	if s.nodes > maxOutputNodes {
		return outputMappingFailure()
	}
	return nil
}

// extract walks segments from value. found=false means the path is absent or
// the value type does not match, so the output field is omitted. Array
// segments project over every element and skip elements where the remainder of
// the path is missing; an existing empty array still yields an empty slice [].
func (s *outputApplyState) extract(value any, segments []fieldPathSegment, depth int) (any, bool, error) {
	if err := s.visit(depth); err != nil {
		return nil, false, err
	}
	if len(segments) == 0 {
		return value, true, nil
	}

	segment := segments[0]
	rest := segments[1:]

	object, ok := value.(map[string]any)
	if !ok {
		return nil, false, nil
	}
	next, present := object[segment.name]
	if !present {
		return nil, false, nil
	}
	if !segment.array {
		return s.extract(next, rest, depth+1)
	}

	elements, ok := outputArrayElements(next)
	if !ok {
		return nil, false, nil
	}
	result := make([]any, 0, len(elements))
	for _, element := range elements {
		extracted, found, err := s.extract(element, rest, depth+1)
		if err != nil {
			return nil, false, err
		}
		if found {
			result = append(result, extracted)
		}
	}
	return result, true, nil
}

func outputArrayElements(value any) ([]any, bool) {
	switch typed := value.(type) {
	case []any:
		return typed, true
	case []string:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = item
		}
		return out, true
	case []map[string]any:
		out := make([]any, len(typed))
		for i, item := range typed {
			out[i] = item
		}
		return out, true
	default:
		return nil, false
	}
}
