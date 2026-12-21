// ParameterMapping Schema（REQ-0205）：Tool 参数到上游位置/字段的映射。
// CredentialRefID 仅为格式占位字符串，不存储凭证值（V2R-05/V2R-11）。

package schema

import (
	"errors"
	"regexp"

	"entgo.io/ent"
	"entgo.io/ent/schema/edge"
	"entgo.io/ent/schema/field"
	"entgo.io/ent/schema/index"
)

// credentialRefPattern is the contractual CredentialRefID placeholder format
// (domain-model-v0.2.md §8, V2R-11). It validates shape only; no credential
// value is ever parsed, stored or encrypted.
var credentialRefPattern = regexp.MustCompile(`^[A-Za-z0-9_-]{1,64}$`)

// ParameterMapping maps one Tool input parameter to a unique upstream location
// and field path. Hidden parameters are either a fixed value or a
// CredentialRefID placeholder (mutually exclusive, enforced in application).
type ParameterMapping struct {
	ent.Schema
}

// Fields of the ParameterMapping.
func (ParameterMapping) Fields() []ent.Field {
	return []ent.Field{
		field.String("id").
			Unique().
			Immutable().
			NotEmpty(),
		field.String("tool_draft_id").
			NotEmpty(),
		field.String("name").
			NotEmpty(),
		field.String("renamed_to").
			Default(""),
		field.String("type").
			Default(""),
		field.Bool("required").
			Default(false),
		field.Any("default_value").
			Optional(),
		field.JSON("enum_values", []any{}).
			Optional(),
		field.String("location").
			NotEmpty().
			Validate(func(v string) error {
				switch v {
				case "path", "query", "header", "body":
					return nil
				default:
					return errors.New("parameter_mapping.location must be path, query, header or body")
				}
			}),
		field.String("target_field").
			NotEmpty(),
		field.Bool("hidden").
			Default(false),
		field.String("credential_ref_id").
			Optional().
			Nillable().
			Validate(func(v string) error {
				if v == "" || credentialRefPattern.MatchString(v) {
					return nil
				}
				return errors.New("parameter_mapping.credential_ref_id must match ^[A-Za-z0-9_-]{1,64}$")
			}),
	}
}

// Edges of the ParameterMapping.
func (ParameterMapping) Edges() []ent.Edge {
	return []ent.Edge{
		edge.From("tool_draft", ToolDraft.Type).
			Ref("parameter_mappings").
			Field("tool_draft_id").
			Unique().
			Required(),
	}
}

// Indexes of the ParameterMapping.
func (ParameterMapping) Indexes() []ent.Index {
	return []ent.Index{
		index.Fields("tool_draft_id"),
	}
}
