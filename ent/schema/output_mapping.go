// OutputMapping Schema（REQ-0206）：输出字段选择/重命名/隐藏与敏感默认隐藏。

package schema

import (
	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// OutputMapping configures how one upstream response field is exposed in the
// Tool result. NewName uniqueness within one Tool output is enforced by the
// application layer on the draft before publishing.
type OutputMapping struct {
	ent.Schema
}

// Fields of the OutputMapping.
func (OutputMapping) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("tool_draft_id").
			NotEmpty(),
		field.String("field_path").
			NotEmpty(),
		field.String("new_name").
			Default(""),
		field.Bool("hidden").
			Default(false),
		field.Bool("sensitive").
			Default(false),
	}
}

// Edges of the OutputMapping.
func (OutputMapping) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tool_draft", ToolDraft.Type).
			Ref("output_mappings").
			Field("tool_draft_id").
			Unique().
			Required(),
	}
}

// Indexes of the OutputMapping.
func (OutputMapping) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("tool_draft_id"),
	}
}
