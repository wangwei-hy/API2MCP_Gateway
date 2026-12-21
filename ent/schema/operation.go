// Operation Schema（REQ-0203）：持久化的 OpenAPI 提取结果与诊断标记。
// 浏览只读且零网络；诊断标记原样存储（不返回 Client）。

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Operation is one extracted OpenAPI operation persisted for browsing and
// tool design. Parameters, request body, responses, security requirements
// and diagnostic markers are stored as JSON.
type Operation struct {
	ent.Schema
}

// Fields of the Operation.
func (Operation) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("spec_version_id").
			NotEmpty(),
		field.String("path").
			NotEmpty(),
		field.String("method").
			NotEmpty(),
		field.String("operation_id").
			Default(""),
		field.String("summary").
			Default(""),
		field.String("description").
			Default(""),
		field.JSON("parameters", []map[string]any{}).
			Optional(),
		field.JSON("request_body", map[string]any{}).
			Optional(),
		field.JSON("responses", []map[string]any{}).
			Optional(),
		field.JSON("security", []map[string]any{}).
			Optional(),
		field.Bool("deprecated").
			Default(false),
		field.String("count_key").
			NotEmpty(),
		field.JSON("unsupported", []string{}).
			Optional(),
	}
}

// Edges of the Operation.
func (Operation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("spec_version", SpecVersion.Type).
			Ref("operations").
			Field("spec_version_id").
			Unique().
			Required(),
		edge.To("tool_drafts", ToolDraft.Type),
	}
}

// Indexes of the Operation.
func (Operation) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("spec_version_id"),
	}
}
