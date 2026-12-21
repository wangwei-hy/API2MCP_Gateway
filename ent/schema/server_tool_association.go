// ServerToolAssociation Schema（REQ-0209）：Server 与 Tool 的关联。
// 关联层强制 unique(server_id, tool_id) 与 unique(server_id, tool_name)
// （A2-ARCH-02）；同一 Tool 可关联多个 Server，每个 Server 内 Tool 名称唯一。

package schema

import (
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// ServerToolAssociation links an McpServer to a ToolDraft. ToolName records
// the associated Tool name so the association layer can enforce the
// per-server unique Tool name rule (unique(server_id, tool_name)) in addition
// to unique(server_id, tool_id).
type ServerToolAssociation struct {
	ent.Schema
}

// Fields of the ServerToolAssociation.
func (ServerToolAssociation) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("server_id").
			NotEmpty(),
		field.String("tool_id").
			NotEmpty(),
		field.String("tool_name").
			NotEmpty(),
		field.Time("created_at").
			Default(time.Now).
			Immutable(),
	}
}

// Edges of the ServerToolAssociation.
func (ServerToolAssociation) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("server", McpServer.Type).
			Ref("server_tool_associations").
			Field("server_id").
			Unique().
			Required(),
		edge.From("tool", ToolDraft.Type).
			Ref("server_associations").
			Field("tool_id").
			Unique().
			Required(),
	}
}

// Indexes of the ServerToolAssociation.
func (ServerToolAssociation) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("server_id", "tool_id").Unique(),
		index.Fields("server_id", "tool_name").Unique(),
	}
}
