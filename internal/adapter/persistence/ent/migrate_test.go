package ent

import (
	"context"
	"errors"
	"sort"
	"strings"
	"testing"

	entgo "entgo.io/ent"
	"entgo.io/ent/dialect/sql/schema"
	"entgo.io/ent/schema/field"
	generated "github.com/api2mcp/gateway/ent"
	entmigrate "github.com/api2mcp/gateway/ent/migrate"
	entschema "github.com/api2mcp/gateway/ent/schema"
)

// TestSchemaTablesAndColumns verifies that the generated Ent metadata matches
// the nine accepted entities and their fields (domain-model-v0.2.md).
func TestSchemaTablesAndColumns(t *testing.T) {
	want := map[string][]string{
		"api_services": {
			"id", "name", "description", "tags", "base_url", "status",
			"created_at", "updated_at",
		},
		"spec_versions": {
			"id", "service_id", "version", "raw_spec", "sha256", "title",
			"format", "openapi_version", "size_bytes", "parse_report", "created_at",
		},
		"operations": {
			"id", "spec_version_id", "path", "method", "operation_id", "summary",
			"description", "parameters", "request_body", "responses", "security",
			"deprecated", "count_key", "unsupported",
		},
		"tool_drafts": {
			"id", "target_server_id", "name", "description",
			"source_operation_id", "source_spec_version_id", "status",
			"input_schema", "created_at", "updated_at",
		},
		"parameter_mappings": {
			"id", "tool_draft_id", "name", "renamed_to", "type", "required",
			"default_value", "enum_values", "location", "target_field",
			"hidden", "credential_ref_id",
		},
		"output_mappings": {
			"id", "tool_draft_id", "field_path", "new_name", "hidden", "sensitive",
		},
		"published_tool_versions": {
			"id", "tool_id", "version", "snapshot_json", "created_at",
		},
		"mcp_servers": {
			"id", "name", "endpoint", "transport", "enabled", "created_at", "updated_at",
		},
		"server_tool_associations": {
			"id", "server_id", "tool_id", "tool_name", "created_at",
		},
	}

	tables := map[string]*schema.Table{}
	for _, tbl := range entmigrate.Tables {
		tables[tbl.Name] = tbl
	}
	if len(tables) != len(want) {
		t.Fatalf("generated tables = %d, want %d", len(tables), len(want))
	}
	for name, wantCols := range want {
		tbl, ok := tables[name]
		if !ok {
			t.Fatalf("missing generated table %q", name)
		}
		assertColumnSet(t, name, tbl, wantCols)
	}
}

// TestSingleToolStatusAndSnapshotContentOnly enforces the ADR-0013/A2-ARCH-01
// rules: ToolDraft has one status field and no separate Enabled field, and
// PublishedToolVersion/ToolSnapshot content has no mutable status field.
func TestSingleToolStatusAndSnapshotContentOnly(t *testing.T) {
	draftFields := entFieldNames((entschema.ToolDraft{}).Fields())
	if _, ok := draftFields["status"]; !ok {
		t.Fatal("tool_drafts must have status field")
	}
	if _, ok := draftFields["enabled"]; ok {
		t.Fatal("tool_drafts must not have a separate enabled field (V2R-04)")
	}

	pubFields := entFieldNames((entschema.PublishedToolVersion{}).Fields())
	for _, forbidden := range []string{"status", "enabled"} {
		if _, ok := pubFields[forbidden]; ok {
			t.Fatalf("published_tool_versions must not have %q field (A2-ARCH-01)", forbidden)
		}
	}
	if _, ok := pubFields["snapshot_json"]; !ok {
		t.Fatal("published_tool_versions must have snapshot_json field")
	}
	if _, ok := pubFields["version"]; !ok {
		t.Fatal("published_tool_versions must have version field")
	}
}

// TestUniqueConstraints verifies all contractual uniqueness rules are present
// in generated migration metadata and that no extra unique index constrains
// FK columns unexpectedly.
func TestUniqueConstraints(t *testing.T) {
	wantIndexes := map[string][][]string{
		"spec_versions":            {{"service_id", "version"}},
		"tool_drafts":              {{"target_server_id", "name"}},
		"published_tool_versions":  {{"tool_id", "version"}},
		"server_tool_associations": {{"server_id", "tool_id"}, {"server_id", "tool_name"}},
		"api_services":             {},
		"operations":               {},
		"parameter_mappings":       {},
		"output_mappings":          {},
		"mcp_servers":              {},
	}

	tables := tableMap()
	for name, want := range wantIndexes {
		tbl := tables[name]
		if tbl == nil {
			t.Fatalf("missing table %q", name)
		}
		got := uniqueIndexSets(tbl)
		if len(got) != len(want) {
			t.Fatalf("%s unique indexes = %v, want %v", name, got, want)
		}
		for _, cols := range want {
			key := sortedKey(cols)
			if !got[key] {
				t.Fatalf("%s missing unique index on (%s); got %v", name, strings.Join(cols, ","), got)
			}
		}
	}

	// McpServer name and endpoint are unique at column level.
	servers := tables["mcp_servers"]
	for _, colName := range []string{"name", "endpoint"} {
		col := columnByName(servers, colName)
		if col == nil || !col.Unique {
			t.Fatalf("mcp_servers.%s must be unique", colName)
		}
	}
}

// TestForeignKeys verifies the generated relational structure matches the
// accepted entity relationships.
func TestForeignKeys(t *testing.T) {
	want := map[string]map[string]string{
		"spec_versions": {
			"service_id": "api_services",
		},
		"operations": {
			"spec_version_id": "spec_versions",
		},
		"tool_drafts": {
			"target_server_id":       "mcp_servers",
			"source_operation_id":    "operations",
			"source_spec_version_id": "spec_versions",
		},
		"parameter_mappings": {
			"tool_draft_id": "tool_drafts",
		},
		"output_mappings": {
			"tool_draft_id": "tool_drafts",
		},
		"published_tool_versions": {
			"tool_id": "tool_drafts",
		},
		"server_tool_associations": {
			"server_id": "mcp_servers",
			"tool_id":   "tool_drafts",
		},
	}

	tables := tableMap()
	for tableName, wantFKs := range want {
		tbl := tables[tableName]
		if tbl == nil {
			t.Fatalf("missing table %q", tableName)
		}
		got := map[string]string{}
		for _, fk := range tbl.ForeignKeys {
			if len(fk.Columns) != 1 {
				t.Fatalf("%s foreign key has %d columns, want 1", tableName, len(fk.Columns))
			}
			if fk.RefTable == nil {
				t.Fatalf("%s foreign key %q has no referenced table", tableName, fk.Symbol)
			}
			got[fk.Columns[0].Name] = fk.RefTable.Name
		}
		if len(got) != len(wantFKs) {
			t.Fatalf("%s foreign keys = %v, want %v", tableName, got, wantFKs)
		}
		for col, ref := range wantFKs {
			if got[col] != ref {
				t.Fatalf("%s.%s references %q, want %q", tableName, col, got[col], ref)
			}
		}
	}
}

// TestSchemaValidatorsAndImmutability checks the field-level invariants
// declared by the Ent schema source.
func TestSchemaValidatorsAndImmutability(t *testing.T) {
	t.Run("ApiServiceStatus", func(t *testing.T) {
		d := entField(t, (entschema.ApiService{}).Fields(), "status")
		if d.Default != entschema.ServiceStatusActive {
			t.Fatalf("default = %v, want %q", d.Default, entschema.ServiceStatusActive)
		}
		assertStringValidation(t, d, []string{"Active", "Disabled"}, []string{"active", "Enabled", ""})
	})

	t.Run("ToolDraftStatusSingleEnum", func(t *testing.T) {
		d := entField(t, (entschema.ToolDraft{}).Fields(), "status")
		if d.Default != entschema.ToolStatusDraft {
			t.Fatalf("default = %v, want %q", d.Default, entschema.ToolStatusDraft)
		}
		assertStringValidation(t, d, []string{"Draft", "Published", "Disabled"}, []string{"Enabled", "draft", ""})
	})

	t.Run("PublishedToolVersionImmutable", func(t *testing.T) {
		fields := (entschema.PublishedToolVersion{}).Fields()
		for _, name := range []string{"id", "tool_id", "version", "snapshot_json", "created_at"} {
			d := entField(t, fields, name)
			if !d.Immutable {
				t.Fatalf("published_tool_versions.%s must be immutable", name)
			}
		}
		v := entField(t, fields, "version")
		runIntValidators(t, v, 1)
		if err := firstIntValidatorError(v, 0); err == nil {
			t.Fatal("version=0 should be rejected")
		}
		if err := firstIntValidatorError(v, -1); err == nil {
			t.Fatal("version=-1 should be rejected")
		}
	})

	t.Run("SpecVersionImmutableContent", func(t *testing.T) {
		for _, f := range (entschema.SpecVersion{}).Fields() {
			d := f.Descriptor()
			if !d.Immutable {
				t.Fatalf("spec_versions.%s must be immutable", d.Name)
			}
		}
	})

	t.Run("McpServerTransport", func(t *testing.T) {
		d := entField(t, (entschema.McpServer{}).Fields(), "transport")
		if d.Default != entschema.McpServerTransportStreamableHTTP {
			t.Fatalf("default = %v, want streamable_http", d.Default)
		}
		assertStringValidation(t, d, []string{"streamable_http"}, []string{"stdio", "", "SSE"})
	})

	t.Run("ParameterMappingLocation", func(t *testing.T) {
		d := entField(t, (entschema.ParameterMapping{}).Fields(), "location")
		assertStringValidation(t, d, []string{"path", "query", "header", "body"}, []string{"cookie", "", "Path"})
	})

	t.Run("ParameterMappingCredentialRefID", func(t *testing.T) {
		d := entField(t, (entschema.ParameterMapping{}).Fields(), "credential_ref_id")
		if !d.Optional || !d.Nillable {
			t.Fatal("credential_ref_id must be optional and nillable")
		}
		longValid := strings.Repeat("a", 64)
		assertStringValidation(t, d,
			[]string{"", "petstore_key", "A1_-", longValid},
			[]string{"bad key", "bad.key", strings.Repeat("a", 65), "密钥"},
		)
	})

	t.Run("ServerToolAssociationToolName", func(t *testing.T) {
		d := entField(t, (entschema.ServerToolAssociation{}).Fields(), "tool_name")
		if d.Info == nil || d.Info.Type != field.TypeString {
			t.Fatal("server_tool_associations.tool_name must be a string field")
		}
		if len(d.Validators) == 0 {
			t.Fatal("tool_name must be validated as non-empty")
		}
	})
}

// TestMigrateGuards verifies failure behaviour without a real database.
func TestMigrateGuards(t *testing.T) {
	t.Run("NilClient", func(t *testing.T) {
		if err := Migrate(context.Background(), nil); !errors.Is(err, ErrNilClient) {
			t.Fatalf("err = %v, want ErrNilClient", err)
		}
	})

	t.Run("NilSchema", func(t *testing.T) {
		if err := Migrate(context.Background(), &generated.Client{}); !errors.Is(err, ErrNilSchema) {
			t.Fatalf("err = %v, want ErrNilSchema", err)
		}
	})

	t.Run("CanceledContext", func(t *testing.T) {
		ctx, cancel := context.WithCancel(context.Background())
		cancel()
		err := Migrate(ctx, generated.NewClient())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	})

	t.Run("NilContextUsesBackground", func(t *testing.T) {
		//nolint:staticcheck // explicitly checking defensive nil-context handling
		if err := Migrate(nil, nil); !errors.Is(err, ErrNilClient) {
			t.Fatalf("err = %v, want ErrNilClient", err)
		}
	})

	t.Run("MigrateIfEnabled", func(t *testing.T) {
		if err := MigrateIfEnabled(context.Background(), false, nil); err != nil {
			t.Fatalf("disabled migrate returned error: %v", err)
		}
		if err := MigrateIfEnabled(context.Background(), true, nil); !errors.Is(err, ErrNilClient) {
			t.Fatalf("enabled migrate err = %v, want ErrNilClient", err)
		}
	})
}

func tableMap() map[string]*schema.Table {
	tables := make(map[string]*schema.Table, len(entmigrate.Tables))
	for _, tbl := range entmigrate.Tables {
		tables[tbl.Name] = tbl
	}
	return tables
}

func assertColumnSet(t *testing.T, tableName string, tbl *schema.Table, want []string) {
	t.Helper()
	got := make(map[string]bool, len(tbl.Columns))
	for _, col := range tbl.Columns {
		got[col.Name] = true
	}
	if len(got) != len(want) {
		t.Fatalf("%s columns = %d, want %d", tableName, len(got), len(want))
	}
	for _, name := range want {
		if !got[name] {
			t.Fatalf("%s missing column %q", tableName, name)
		}
	}
}

func columnByName(tbl *schema.Table, name string) *schema.Column {
	for _, col := range tbl.Columns {
		if col.Name == name {
			return col
		}
	}
	return nil
}

func uniqueIndexSets(tbl *schema.Table) map[string]bool {
	sets := map[string]bool{}
	for _, idx := range tbl.Indexes {
		if !idx.Unique {
			continue
		}
		names := make([]string, len(idx.Columns))
		for i, col := range idx.Columns {
			names[i] = col.Name
		}
		sets[sortedKey(names)] = true
	}
	return sets
}

func sortedKey(cols []string) string {
	c := append([]string(nil), cols...)
	sort.Strings(c)
	return strings.Join(c, ",")
}

func entFieldNames(fields []entgo.Field) map[string]*field.Descriptor {
	out := make(map[string]*field.Descriptor, len(fields))
	for _, f := range fields {
		d := f.Descriptor()
		out[d.Name] = d
	}
	return out
}

func entField(t *testing.T, fields []entgo.Field, name string) *field.Descriptor {
	t.Helper()
	d := entFieldNames(fields)[name]
	if d == nil {
		t.Fatalf("missing field %q", name)
	}
	return d
}

func stringValidatorError(d *field.Descriptor, value string) error {
	for _, v := range d.Validators {
		fn, ok := v.(func(string) error)
		if !ok {
			continue
		}
		if err := fn(value); err != nil {
			return err
		}
	}
	return nil
}

func assertStringValidation(t *testing.T, d *field.Descriptor, valid, invalid []string) {
	t.Helper()
	for _, v := range valid {
		if err := stringValidatorError(d, v); err != nil {
			t.Fatalf("field %s rejected valid value %q: %v", d.Name, v, err)
		}
	}
	for _, v := range invalid {
		if err := stringValidatorError(d, v); err == nil {
			t.Fatalf("field %s accepted invalid value %q", d.Name, v)
		}
	}
}

func firstIntValidatorError(d *field.Descriptor, value int) error {
	for _, v := range d.Validators {
		fn, ok := v.(func(int) error)
		if !ok {
			continue
		}
		if err := fn(value); err != nil {
			return err
		}
	}
	return nil
}

func runIntValidators(t *testing.T, d *field.Descriptor, value int) {
	t.Helper()
	if err := firstIntValidatorError(d, value); err != nil {
		t.Fatalf("field %s rejected valid value %d: %v", d.Name, value, err)
	}
}
