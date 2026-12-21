// PublishedToolVersion Schema（REQ-0208/0210）：不可变发布快照。
// 约束：unique(tool_id, version)；写入后不可变；Snapshot 只包含内容，
// 不包含 Status 字段（状态唯一权威是 ToolDraft.Status，A2-ARCH-01）。

package schema

import (
	"errors"
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// PublishedToolVersion is one immutable published snapshot of a ToolDraft.
// All fields are immutable at the Ent layer; snapshot_json carries the
// ToolSnapshot content (name/description/inputSchema/bindings/mappings/
// source references/credential placeholders/protocol metadata) without any
// mutable status field (domain-model-v0.2.md §7).
type PublishedToolVersion struct {
	ent.Schema
}

// Fields of the PublishedToolVersion.
func (PublishedToolVersion) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("tool_id").
			Immutable().
			NotEmpty(),
		field.Int("version").
			Immutable().
			Validate(func(v int) error {
				if v <= 0 {
					return errors.New("published_tool_version.version must be greater than zero")
				}
				return nil
			}),
		field.JSON("snapshot_json", map[string]any{}).
			Immutable(),
		field.Time("created_at").
			Default(time.Now).
			Immutable(),
	}
}

// Edges of the PublishedToolVersion.
func (PublishedToolVersion) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tool", ToolDraft.Type).
			Ref("published_versions").
			Field("tool_id").
			Unique().
			Required().
			Immutable(),
	}
}

// Indexes of the PublishedToolVersion.
func (PublishedToolVersion) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("tool_id", "version").Unique(),
	}
}
