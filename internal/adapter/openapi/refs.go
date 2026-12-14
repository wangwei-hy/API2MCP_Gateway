// 远程/本地 $ref 的收集与判定：区分本地片段引用与远程/非本地引用。
// 为 NetworkGuard 测试钩子提供零 dial、零 DNS 的可验证路径（T-0102-5）。

package openapi

import (
	"fmt"
	"sort"
	"strings"

	"github.com/api2mcp/gateway/internal/domain"
)

// collectRemoteRefs walks the whole document and records the JSON Pointer of
// every $ref member whose value is not a local "#..." pointer.
//
// Remote/non-local means any value not starting with "#": http(s)://, protocol
// relative "//", file://, and plain relative file paths all qualify. The
// referenced content is never resolved or accessed (R-04). Local "#/..."
// references are ignored here; REQ-0104 resolves them.
//
// The result is de-duplicated and stable: map keys are visited in sorted
// order, so the same document always yields the same pointer sequence.
func collectRemoteRefs(spec map[string]any) []domain.JSONPointer {
	var locations []domain.JSONPointer
	seen := make(map[domain.JSONPointer]struct{})

	var walk func(value any, pointer string)
	walk = func(value any, pointer string) {
		switch node := value.(type) {
		case map[string]any:
			if ref, ok := node["$ref"]; ok {
				if refValue, ok := ref.(string); ok && !strings.HasPrefix(refValue, "#") {
					location := domain.JSONPointer(pointer + "/$ref")
					if _, exists := seen[location]; !exists {
						seen[location] = struct{}{}
						locations = append(locations, location)
					}
				}
			}

			keys := make([]string, 0, len(node))
			for key := range node {
				keys = append(keys, key)
			}
			sort.Strings(keys)
			for _, key := range keys {
				walk(node[key], pointer+"/"+escapePointerToken(key))
			}
		case []any:
			for index, child := range node {
				walk(child, fmt.Sprintf("%s/%d", pointer, index))
			}
		}
	}

	walk(spec, "")
	return locations
}

// escapePointerToken applies RFC 6901 escaping: "~" becomes "~0" before "/"
// becomes "~1", so a single pass cannot double-escape.
func escapePointerToken(token string) string {
	token = strings.ReplaceAll(token, "~", "~0")
	return strings.ReplaceAll(token, "/", "~1")
}
