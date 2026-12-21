// McpServer Schema（REQ-0209）：MCP Server 名称/Endpoint/传输与启停标志。
// Enabled 是 Server 启停标志，与 Tool 的“无独立 Enabled”不冲突（ADR-0013）。

package schema

import (
	"errors"
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
)

// McpServerTransport is the only supported MCP Server transport.
const McpServerTransportStreamableHTTP = "streamable_http"

// McpServer is one path-routed Streamable HTTP MCP Server. Name and Endpoint
// are globally unique; endpoint conflicts with reserved paths are checked in
// the application layer before saving (NFR-0209-1).
type McpServer struct {
	ent.Schema
}

// Fields of the McpServer.
func (McpServer) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("name").
			NotEmpty().
			Unique(),
		field.String("endpoint").
			NotEmpty().
			Unique(),
		field.String("transport").
			Default(McpServerTransportStreamableHTTP).
			Validate(func(v string) error {
				if v != McpServerTransportStreamableHTTP {
					return errors.New("mcp_server.transport must be streamable_http")
				}
				return nil
			}),
		field.Bool("enabled").
			Default(false),
		field.Time("created_at").
			Default(time.Now).
			Immutable(),
		field.Time("updated_at").
			Default(time.Now).
			UpdateDefault(time.Now),
	}
}

// Edges of the McpServer.
func (McpServer) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("tool_drafts", ToolDraft.Type),
		edge.To("server_tool_associations", ServerToolAssociation.Type),
	}
}
