// SpecVersion Schema（REQ-0202/0210）：上传的 OpenAPI 原始内容、摘要与解析报告。
// 约束：unique(service_id, version)；内容只增不改（FR-0202-5/FR-0210-2）。

package schema

import (
	"errors"
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// SpecVersion is an immutable imported OpenAPI version belonging to one
// ApiService. Content is insert-only; the unique (service_id, version) index
// rejects re-imports of the same version instead of overwriting history.
type SpecVersion struct {
	ent.Schema
}

// Fields of the SpecVersion. Every field is immutable at the Ent layer so an
// imported SpecVersion can never be overwritten (FR-0202-5 / FR-0210-2).
func (SpecVersion) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("service_id").
			Immutable().
			NotEmpty(),
		field.String("version").
			Immutable().
			NotEmpty(),
		field.Bytes("raw_spec").
			Immutable().
			NotEmpty(),
		field.String("sha256").
			Immutable().
			NotEmpty(),
		field.String("title").
			Default("").
			Immutable(),
		field.String("format").
			Immutable().
			NotEmpty(),
		field.String("openapi_version").
			Default("").
			Immutable(),
		field.Int64("size_bytes").
			Default(0).
			Immutable().
			Validate(func(v int64) error {
				if v < 0 {
					return errors.New("spec_version.size_bytes must not be negative")
				}
				return nil
			}),
		field.JSON("parse_report", map[string]any{}).
			Optional().
			Immutable(),
		field.Time("created_at").
			Default(time.Now).
			Immutable(),
	}
}

// Edges of the SpecVersion.
func (SpecVersion) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("service", ApiService.Type).
			Ref("spec_versions").
			Field("service_id").
			Unique().
			Required().
			Immutable(),
		edge.To("operations", Operation.Type),
		edge.To("tool_drafts", ToolDraft.Type),
	}
}

// Indexes of the SpecVersion.
func (SpecVersion) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("service_id", "version").Unique(),
	}
}
