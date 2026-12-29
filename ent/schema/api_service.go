// ApiService Schema（REQ-0202）：API 服务元数据与启停状态。
// 定义源：docs/design/contracts/domain-model-v0.2.md §2、ADR-0012。

package schema

import (
	"errors"
	"time"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// Service status values from domain-model-v0.2.md §2.
const (
	ServiceStatusActive   = "Active"
	ServiceStatusDisabled = "Disabled"
)

// ApiService holds the API service metadata and enabled/disabled state.
//
// Same-name services are allowed (domain-model-v0.2.md §2); uniqueness is
// enforced on ToolDraft, McpServer and SpecVersion instead.
type ApiService struct {
	ent.Schema
}

// Fields of the ApiService.
func (ApiService) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("name").
			NotEmpty(),
		field.String("description").
			Default(""),
		field.JSON("tags", []string{}).
			Optional(),
		field.String("base_url").
			NotEmpty(),
		field.String("status").
			Default(ServiceStatusActive).
			Validate(func(v string) error {
				if v != ServiceStatusActive && v != ServiceStatusDisabled {
					return errors.New("api_service.status must be Active or Disabled")
				}
				return nil
			}),
		field.Time("created_at").
			Default(time.Now).
			Immutable(),
		field.Time("updated_at").
			Default(time.Now).
			UpdateDefault(time.Now),
		// ActiveCredentialID references the single active Credential used by
		// this service (domain-model-v0.3.md §3). Absent until configured.
		field.String("active_credential_id").
			Optional().
			Nillable(),
	}
}

// Indexes of the ApiService.
func (ApiService) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("active_credential_id"),
	}
}

// Edges of the ApiService.
func (ApiService) Edges() []ent.Edge {
	return []ent.Edge{
		edge.To("spec_versions", SpecVersion.Type),
	}
}
