// ToolDraft Schema（REQ-0204/0208）：Tool 草稿、目标 Server 与单一状态。
// 约束：unique(target_server_id, name)；Status 为单一枚举（Draft/Published/Disabled），
// 不设独立 Enabled 字段（ADR-0013、V2R-04）。

package schema

import (
	"errors"
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Tool status values from domain-model-v0.2.md §5 and ADR-0013.
const (
	ToolStatusDraft     = "Draft"
	ToolStatusPublished = "Published"
	ToolStatusDisabled  = "Disabled"
)

// ToolDraft is the editable Tool definition. Its Status is the single
// authoritative mutable visibility state; there is deliberately no separate
// Enabled field (V2R-04 / ADR-0013).
type ToolDraft struct {
	ent.Schema
}

// Fields of the ToolDraft.
func (ToolDraft) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("target_server_id").
			NotEmpty(),
		field.String("name").
			NotEmpty(),
		field.String("description").
			Default(""),
		field.String("source_operation_id").
			NotEmpty(),
		field.String("source_spec_version_id").
			NotEmpty(),
		field.String("status").
			Default(ToolStatusDraft).
			Validate(func(v string) error {
				switch v {
				case ToolStatusDraft, ToolStatusPublished, ToolStatusDisabled:
					return nil
				default:
					return errors.New("tool_draft.status must be Draft, Published or Disabled")
				}
			}),
		field.JSON("input_schema", map[string]any{}).
			Optional(),
		field.Time("created_at").
			Default(time.Now).
			Immutable(),
		field.Time("updated_at").
			Default(time.Now).
			UpdateDefault(time.Now),
	}
}

// Edges of the ToolDraft.
func (ToolDraft) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("target_server", McpServer.Type).
			Ref("tool_drafts").
			Field("target_server_id").
			Unique().
			Required(),
		edge.From("source_operation", Operation.Type).
			Ref("tool_drafts").
			Field("source_operation_id").
			Unique().
			Required(),
		edge.From("source_spec_version", SpecVersion.Type).
			Ref("tool_drafts").
			Field("source_spec_version_id").
			Unique().
			Required(),
		edge.To("parameter_mappings", ParameterMapping.Type),
		edge.To("output_mappings", OutputMapping.Type),
		edge.To("published_versions", PublishedToolVersion.Type),
		edge.To("server_associations", ServerToolAssociation.Type),
	}
}

// Indexes of the ToolDraft.
func (ToolDraft) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("target_server_id", "name").Unique(),
	}
}
