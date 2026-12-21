package ent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/ent/outputmapping"
	"github.com/api2mcp/gateway/ent/parametermapping"
	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

type mappingDriverCall struct {
	kind  string // "exec" or "query"
	query string
	args  []any
}

// orderedFakeDriver is a zero-network dialect.Driver that records Exec and
// Query calls in one ordered log so tests can prove Replace deletes before it
// bulk-inserts. It can also serve canned rows for List mapping assertions.
type orderedFakeDriver struct {
	dialectName string
	calls       []mappingDriverCall
	execErr     error
	queryErr    error
	rowsFor     func(query string, args []any) *mappingRowsScanner
}

var _ dialect.Driver = (*orderedFakeDriver)(nil)

func newOrderedFakeDriver() *orderedFakeDriver {
	return &orderedFakeDriver{dialectName: dialect.Postgres}
}

func (d *orderedFakeDriver) Dialect() string { return d.dialectName }

func (d *orderedFakeDriver) Close() error { return nil }

func (d *orderedFakeDriver) Tx(context.Context) (dialect.Tx, error) {
	return dialect.NopTx(d), nil
}

func (d *orderedFakeDriver) Exec(_ context.Context, query string, args, v any) error {
	argv, _ := args.([]any)
	d.calls = append(d.calls, mappingDriverCall{kind: "exec", query: query, args: append([]any(nil), argv...)})
	if d.execErr != nil {
		return d.execErr
	}
	switch target := v.(type) {
	case nil:
	case *entsql.Result:
		*target = fakeSQLResult{}
	default:
		return fmt.Errorf("unexpected Exec target type %T", v)
	}
	return nil
}

func (d *orderedFakeDriver) Query(_ context.Context, query string, args, v any) error {
	argv, _ := args.([]any)
	d.calls = append(d.calls, mappingDriverCall{kind: "query", query: query, args: append([]any(nil), argv...)})
	if d.queryErr != nil {
		return d.queryErr
	}
	rows, ok := v.(*entsql.Rows)
	if !ok {
		return fmt.Errorf("unexpected Query target type %T", v)
	}
	scanner := &mappingRowsScanner{columns: []string{"id"}, index: -1}
	if d.rowsFor != nil {
		if custom := d.rowsFor(query, argv); custom != nil {
			scanner = custom
		}
	}
	*rows = entsql.Rows{ColumnScanner: scanner}
	return nil
}

// mappingRowsScanner serves canned rows to generated query code. It supports
// the scan destinations used by ParameterMapping and OutputMapping entities.
type mappingRowsScanner struct {
	columns []string
	rows    []map[string]any
	index   int
	closed  bool
}

func newMappingRowsScanner(columns []string, rows []map[string]any) *mappingRowsScanner {
	return &mappingRowsScanner{columns: append([]string(nil), columns...), rows: rows, index: -1}
}

func (s *mappingRowsScanner) Close() error {
	s.closed = true
	return nil
}

func (s *mappingRowsScanner) ColumnTypes() ([]*sql.ColumnType, error) { return nil, nil }
func (s *mappingRowsScanner) Columns() ([]string, error)              { return s.columns, nil }
func (s *mappingRowsScanner) Err() error                              { return nil }
func (s *mappingRowsScanner) NextResultSet() bool                     { return false }

func (s *mappingRowsScanner) Next() bool {
	if s.index+1 >= len(s.rows) {
		return false
	}
	s.index++
	return true
}

func (s *mappingRowsScanner) Scan(dest ...any) error {
	if s.index < 0 || s.index >= len(s.rows) {
		return errors.New("scan called without a current row")
	}
	if len(dest) != len(s.columns) {
		return fmt.Errorf("scan destination count %d != column count %d", len(dest), len(s.columns))
	}
	row := s.rows[s.index]
	for i, column := range s.columns {
		value, present := row[column]
		if !present || value == nil {
			switch d := dest[i].(type) {
			case *sql.NullString:
				d.Valid = false
			case *sql.NullBool:
				d.Valid = false
			case *[]byte:
				*d = nil
			default:
				return fmt.Errorf("unsupported nullable scan destination %T for column %q", dest[i], column)
			}
			continue
		}
		switch d := dest[i].(type) {
		case *sql.NullString:
			switch v := value.(type) {
			case string:
				d.String, d.Valid = v, true
			case []byte:
				d.String, d.Valid = string(v), true
			default:
				return fmt.Errorf("unexpected value %T for column %q", value, column)
			}
		case *sql.NullBool:
			v, ok := value.(bool)
			if !ok {
				return fmt.Errorf("unexpected value %T for column %q", value, column)
			}
			d.Bool, d.Valid = v, true
		case *[]byte:
			switch v := value.(type) {
			case []byte:
				*d = v
			case string:
				*d = []byte(v)
			default:
				return fmt.Errorf("unexpected value %T for column %q", value, column)
			}
		default:
			return fmt.Errorf("unsupported scan destination %T for column %q", dest[i], column)
		}
	}
	return nil
}

func sampleParameterMappings() []domain.ParameterMapping {
	ref := "cred-ref-1"
	return []domain.ParameterMapping{
		{
			Name:            "id",
			RenamedTo:       "petId",
			Type:            "string",
			Required:        true,
			DefaultValue:    "42",
			EnumValues:      []any{"a", "b"},
			Location:        domain.LocationPath,
			TargetField:     "id",
			Hidden:          false,
			CredentialRefID: &ref,
		},
		{
			Name:        "verbose",
			RenamedTo:   "verbose",
			Type:        "boolean",
			Required:    false,
			Location:    domain.LocationQuery,
			TargetField: "verbose",
			Hidden:      true,
		},
	}
}

func sampleOutputMappings() []domain.OutputMapping {
	return []domain.OutputMapping{
		{FieldPath: "data.name", NewName: "name", Hidden: false, Sensitive: false},
		{FieldPath: "data.password", NewName: "", Hidden: true, Sensitive: true},
	}
}

var repoGeneratedIDPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

func generatedIDs(args []any) []string {
	var ids []string
	for _, arg := range args {
		text := argText(arg)
		if repoGeneratedIDPattern.MatchString(text) {
			ids = append(ids, text)
		}
	}
	return ids
}

func TestParameterMappingRepositoryReplaceDeletesThenBulkInserts(t *testing.T) {
	drv := newOrderedFakeDriver()
	client := generated.NewClient(generated.Driver(drv))
	defer func() { _ = client.Close() }()

	repos := NewRepositories(client)
	ms := sampleParameterMappings()
	if err := repos.ParameterMappings.Replace(context.Background(), "draft-arg", ms); err != nil {
		t.Fatalf("Replace returned error: %v", err)
	}
	if len(drv.calls) != 2 {
		t.Fatalf("Replace issued %d driver calls, want delete then bulk insert: %+v", len(drv.calls), drv.calls)
	}
	del, ins := drv.calls[0], drv.calls[1]
	if del.kind != "exec" || !strings.Contains(del.query, `DELETE FROM "parameter_mappings"`) {
		t.Fatalf("first call = %s %q, want DELETE exec on parameter_mappings", del.kind, del.query)
	}
	if !strings.Contains(del.query, `"tool_draft_id" =`) {
		t.Fatalf("delete query = %q, missing tool_draft_id predicate", del.query)
	}
	if !containsArg(del.args, "draft-arg") {
		t.Fatalf("delete args = %v, missing draft-arg", del.args)
	}
	if ins.kind != "query" || !strings.Contains(ins.query, `INSERT INTO "parameter_mappings"`) {
		t.Fatalf("second call = %s %q, want bulk INSERT on parameter_mappings", ins.kind, ins.query)
	}
	if !strings.Contains(ins.query, `"tool_draft_id"`) {
		t.Fatalf("insert query = %q, missing tool_draft_id column", ins.query)
	}
	if got := countArg(ins.args, "draft-arg"); got != len(ms) {
		t.Fatalf("draft-arg appears %d times in insert args, want %d (authoritative ownership)", got, len(ms))
	}
	ids := generatedIDs(ins.args)
	if len(ids) != len(ms) {
		t.Fatalf("generated IDs found %d, want %d: %v", len(ids), len(ms), ids)
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, duplicate := seen[id]; duplicate {
			t.Fatalf("generated ID %q was reused", id)
		}
		seen[id] = struct{}{}
	}

	for _, want := range []string{
		"id", "petId", "string", "path", "cred-ref-1",
		"verbose", "boolean", "query",
	} {
		if !containsArg(ins.args, want) {
			t.Errorf("bulk insert args missing %q: %v", want, ins.args)
		}
	}
	defaultJSON, err := json.Marshal(ms[0].DefaultValue)
	if err != nil {
		t.Fatalf("marshal default value: %v", err)
	}
	if !containsArg(ins.args, string(defaultJSON)) {
		t.Errorf("bulk insert args missing default_value JSON %s", defaultJSON)
	}
	enumJSON, err := json.Marshal(ms[0].EnumValues)
	if err != nil {
		t.Fatalf("marshal enum values: %v", err)
	}
	if !containsArg(ins.args, string(enumJSON)) {
		t.Errorf("bulk insert args missing enum_values JSON %s", enumJSON)
	}

	// Mapper ownership: the repository maps each domain value with draftID as
	// the authoritative owner before building the insert.
	e := parameterMappingToEnt("draft-arg", "map-id", ms[0])
	if e.ToolDraftID != "draft-arg" || e.ID != "map-id" {
		t.Fatalf("parameterMappingToEnt ownership = (%q, %q), want (draft-arg, map-id)", e.ToolDraftID, e.ID)
	}
}

func TestParameterMappingRepositoryReplaceEmptySliceClears(t *testing.T) {
	drv := newOrderedFakeDriver()
	client := generated.NewClient(generated.Driver(drv))
	defer func() { _ = client.Close() }()
	repos := NewRepositories(client)

	for i, empty := range [][]domain.ParameterMapping{nil, {}} {
		if err := repos.ParameterMappings.Replace(context.Background(), "draft-clear", empty); err != nil {
			t.Fatalf("Replace(empty #%d) returned error: %v", i, err)
		}
	}
	if len(drv.calls) != 2 {
		t.Fatalf("Replace(empty) issued %d calls, want one delete per call: %+v", len(drv.calls), drv.calls)
	}
	for i, call := range drv.calls {
		if call.kind != "exec" || !strings.Contains(call.query, `DELETE FROM "parameter_mappings"`) {
			t.Fatalf("call %d = %s %q, want DELETE exec", i, call.kind, call.query)
		}
		if strings.Contains(call.query, "INSERT") {
			t.Fatalf("empty Replace must not insert: %q", call.query)
		}
		if !containsArg(call.args, "draft-clear") {
			t.Fatalf("call %d args = %v, missing draft-clear", i, call.args)
		}
	}
}

func TestOutputMappingRepositoryReplaceDeletesThenBulkInserts(t *testing.T) {
	drv := newOrderedFakeDriver()
	client := generated.NewClient(generated.Driver(drv))
	defer func() { _ = client.Close() }()

	repos := NewRepositories(client)
	ms := sampleOutputMappings()
	if err := repos.OutputMappings.Replace(context.Background(), "draft-arg", ms); err != nil {
		t.Fatalf("Replace returned error: %v", err)
	}
	if len(drv.calls) != 2 {
		t.Fatalf("Replace issued %d driver calls, want delete then bulk insert: %+v", len(drv.calls), drv.calls)
	}
	del, ins := drv.calls[0], drv.calls[1]
	if del.kind != "exec" || !strings.Contains(del.query, `DELETE FROM "output_mappings"`) {
		t.Fatalf("first call = %s %q, want DELETE exec on output_mappings", del.kind, del.query)
	}
	if !strings.Contains(del.query, `"tool_draft_id" =`) {
		t.Fatalf("delete query = %q, missing tool_draft_id predicate", del.query)
	}
	if !containsArg(del.args, "draft-arg") {
		t.Fatalf("delete args = %v, missing draft-arg", del.args)
	}
	if ins.kind != "query" || !strings.Contains(ins.query, `INSERT INTO "output_mappings"`) {
		t.Fatalf("second call = %s %q, want bulk INSERT on output_mappings", ins.kind, ins.query)
	}
	if !strings.Contains(ins.query, `"tool_draft_id"`) {
		t.Fatalf("insert query = %q, missing tool_draft_id column", ins.query)
	}
	if got := countArg(ins.args, "draft-arg"); got != len(ms) {
		t.Fatalf("draft-arg appears %d times in insert args, want %d (authoritative ownership)", got, len(ms))
	}
	ids := generatedIDs(ins.args)
	if len(ids) != len(ms) {
		t.Fatalf("generated IDs found %d, want %d: %v", len(ids), len(ms), ids)
	}
	seen := make(map[string]struct{}, len(ids))
	for _, id := range ids {
		if _, duplicate := seen[id]; duplicate {
			t.Fatalf("generated ID %q was reused", id)
		}
		seen[id] = struct{}{}
	}
	for _, want := range []string{"data.name", "name", "data.password"} {
		if !containsArg(ins.args, want) {
			t.Errorf("bulk insert args missing %q: %v", want, ins.args)
		}
	}

	e := outputMappingToEnt("draft-arg", "out-id", ms[1])
	if e.ToolDraftID != "draft-arg" || e.ID != "out-id" {
		t.Fatalf("outputMappingToEnt ownership = (%q, %q), want (draft-arg, out-id)", e.ToolDraftID, e.ID)
	}
}

func TestOutputMappingRepositoryReplaceEmptySliceClears(t *testing.T) {
	drv := newOrderedFakeDriver()
	client := generated.NewClient(generated.Driver(drv))
	defer func() { _ = client.Close() }()
	repos := NewRepositories(client)

	for i, empty := range [][]domain.OutputMapping{nil, {}} {
		if err := repos.OutputMappings.Replace(context.Background(), "draft-clear", empty); err != nil {
			t.Fatalf("Replace(empty #%d) returned error: %v", i, err)
		}
	}
	if len(drv.calls) != 2 {
		t.Fatalf("Replace(empty) issued %d calls, want one delete per call: %+v", len(drv.calls), drv.calls)
	}
	for i, call := range drv.calls {
		if call.kind != "exec" || !strings.Contains(call.query, `DELETE FROM "output_mappings"`) {
			t.Fatalf("call %d = %s %q, want DELETE exec", i, call.kind, call.query)
		}
		if strings.Contains(call.query, "INSERT") {
			t.Fatalf("empty Replace must not insert: %q", call.query)
		}
		if !containsArg(call.args, "draft-clear") {
			t.Fatalf("call %d args = %v, missing draft-clear", i, call.args)
		}
	}
}

func TestParameterMappingRepositoryListMapsRows(t *testing.T) {
	ref := "cred-ref-1"
	expected := []domain.ParameterMapping{
		{
			Name:            "id",
			RenamedTo:       "petId",
			Type:            "string",
			Required:        true,
			DefaultValue:    "42",
			EnumValues:      []any{"a", "b"},
			Location:        domain.LocationPath,
			TargetField:     "id",
			Hidden:          false,
			CredentialRefID: &ref,
		},
		{
			Name:        "verbose",
			RenamedTo:   "verbose",
			Type:        "boolean",
			Required:    false,
			Location:    domain.LocationQuery,
			TargetField: "verbose",
			Hidden:      true,
		},
	}
	rows := []map[string]any{
		{
			parametermapping.FieldID:              "map-1",
			parametermapping.FieldToolDraftID:     "draft-list",
			parametermapping.FieldName:            "id",
			parametermapping.FieldRenamedTo:       "petId",
			parametermapping.FieldType:            "string",
			parametermapping.FieldRequired:        true,
			parametermapping.FieldDefaultValue:    []byte(`"42"`),
			parametermapping.FieldEnumValues:      []byte(`["a","b"]`),
			parametermapping.FieldLocation:        "path",
			parametermapping.FieldTargetField:     "id",
			parametermapping.FieldHidden:          false,
			parametermapping.FieldCredentialRefID: "cred-ref-1",
		},
		{
			parametermapping.FieldID:              "map-2",
			parametermapping.FieldToolDraftID:     "draft-list",
			parametermapping.FieldName:            "verbose",
			parametermapping.FieldRenamedTo:       "verbose",
			parametermapping.FieldType:            "boolean",
			parametermapping.FieldRequired:        false,
			parametermapping.FieldDefaultValue:    nil,
			parametermapping.FieldEnumValues:      nil,
			parametermapping.FieldLocation:        "query",
			parametermapping.FieldTargetField:     "verbose",
			parametermapping.FieldHidden:          true,
			parametermapping.FieldCredentialRefID: nil,
		},
	}
	drv := newOrderedFakeDriver()
	drv.rowsFor = func(query string, _ []any) *mappingRowsScanner {
		if strings.Contains(query, `FROM "parameter_mappings"`) {
			return newMappingRowsScanner(parametermapping.Columns, rows)
		}
		return nil
	}
	client := generated.NewClient(generated.Driver(drv))
	defer func() { _ = client.Close() }()

	got, err := NewRepositories(client).ParameterMappings.List(context.Background(), "draft-list")
	if err != nil {
		t.Fatalf("List returned error: %v", err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("List mappings mismatch:\ngot  =%+v\nwant =%+v", got, expected)
	}
	if len(drv.calls) != 1 || drv.calls[0].kind != "query" {
		t.Fatalf("List calls = %+v, want one query", drv.calls)
	}
	stmt := drv.calls[0]
	if !strings.Contains(stmt.query, `"tool_draft_id" =`) || !strings.Contains(stmt.query, "ORDER BY") {
		t.Fatalf("List query = %q, want tool_draft_id predicate and deterministic ORDER BY", stmt.query)
	}
	if !containsArg(stmt.args, "draft-list") {
		t.Fatalf("List args = %v, missing draft-list", stmt.args)
	}
}

func TestOutputMappingRepositoryListMapsRows(t *testing.T) {
	expected := []domain.OutputMapping{
		{FieldPath: "data.name", NewName: "name", Hidden: false, Sensitive: false},
		{FieldPath: "data.password", NewName: "", Hidden: true, Sensitive: true},
	}
	rows := []map[string]any{
		{
			outputmapping.FieldID:          "out-1",
			outputmapping.FieldToolDraftID: "draft-list",
			outputmapping.FieldFieldPath:   "data.name",
			outputmapping.FieldNewName:     "name",
			outputmapping.FieldHidden:      false,
			outputmapping.FieldSensitive:   false,
		},
		{
			outputmapping.FieldID:          "out-2",
			outputmapping.FieldToolDraftID: "draft-list",
			outputmapping.FieldFieldPath:   "data.password",
			outputmapping.FieldNewName:     "",
			outputmapping.FieldHidden:      true,
			outputmapping.FieldSensitive:   true,
		},
	}
	drv := newOrderedFakeDriver()
	drv.rowsFor = func(query string, _ []any) *mappingRowsScanner {
		if strings.Contains(query, `FROM "output_mappings"`) {
			return newMappingRowsScanner(outputmapping.Columns, rows)
		}
		return nil
	}
	client := generated.NewClient(generated.Driver(drv))
	defer func() { _ = client.Close() }()

	got, err := NewRepositories(client).OutputMappings.List(context.Background(), "draft-list")
	if err != nil {
		t.Fatalf("List returned error: %v", err)
	}
	if !reflect.DeepEqual(got, expected) {
		t.Fatalf("List mappings mismatch:\ngot  =%+v\nwant =%+v", got, expected)
	}
	if len(drv.calls) != 1 || drv.calls[0].kind != "query" {
		t.Fatalf("List calls = %+v, want one query", drv.calls)
	}
	stmt := drv.calls[0]
	if !strings.Contains(stmt.query, `"tool_draft_id" =`) || !strings.Contains(stmt.query, "ORDER BY") {
		t.Fatalf("List query = %q, want tool_draft_id predicate and deterministic ORDER BY", stmt.query)
	}
	if !containsArg(stmt.args, "draft-list") {
		t.Fatalf("List args = %v, missing draft-list", stmt.args)
	}
}

func TestMappingRepositoriesRequireDatabase(t *testing.T) {
	repos := NewRepositories(nil)
	ctx := context.Background()
	calls := []struct {
		name string
		fn   func() error
	}{
		{"parameter list", func() error { _, err := repos.ParameterMappings.List(ctx, "draft-1"); return err }},
		{"parameter replace", func() error {
			return repos.ParameterMappings.Replace(ctx, "draft-1", sampleParameterMappings())
		}},
		{"output list", func() error { _, err := repos.OutputMappings.List(ctx, "draft-1"); return err }},
		{"output replace", func() error {
			return repos.OutputMappings.Replace(ctx, "draft-1", sampleOutputMappings())
		}},
	}
	for _, tc := range calls {
		err := tc.fn()
		var gatewayErr *domain.GatewayError
		if !errors.As(err, &gatewayErr) {
			t.Errorf("%s error type = %T, want *domain.GatewayError: %v", tc.name, err, err)
			continue
		}
		if gatewayErr.Code != domain.CodeDatabaseUnavailable {
			t.Errorf("%s error code = %q, want %q", tc.name, gatewayErr.Code, domain.CodeDatabaseUnavailable)
		}
	}
}

func TestMappingRepositoriesMapErrorsAndContext(t *testing.T) {
	t.Run("parameter_replace_delete_connectivity_failure", func(t *testing.T) {
		drv := newOrderedFakeDriver()
		drv.execErr = errors.New("dial tcp 127.0.0.1:5432: connect: connection refused")
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		err := NewRepositories(client).ParameterMappings.Replace(context.Background(), "draft-1", sampleParameterMappings())
		assertDatabaseUnavailableWithoutLeak(t, err, "127.0.0.1")
		if len(drv.calls) != 1 || drv.calls[0].kind != "exec" {
			t.Fatalf("failed delete should not proceed to insert: %+v", drv.calls)
		}
	})

	t.Run("parameter_replace_insert_connectivity_failure", func(t *testing.T) {
		drv := newOrderedFakeDriver()
		drv.queryErr = errors.New("dial tcp 127.0.0.1:5432: connect: connection refused")
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		err := NewRepositories(client).ParameterMappings.Replace(context.Background(), "draft-1", sampleParameterMappings())
		assertDatabaseUnavailableWithoutLeak(t, err, "127.0.0.1")
		if len(drv.calls) != 2 {
			t.Fatalf("insert failure calls = %d, want delete then insert", len(drv.calls))
		}
	})

	t.Run("parameter_replace_context_cancellation_is_preserved", func(t *testing.T) {
		drv := newOrderedFakeDriver()
		drv.execErr = context.Canceled
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		err := NewRepositories(client).ParameterMappings.Replace(context.Background(), "draft-1", sampleParameterMappings())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled preserved", err)
		}
	})

	t.Run("parameter_replace_canceled_context_skips_driver", func(t *testing.T) {
		drv := newOrderedFakeDriver()
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()
		ctx, cancel := context.WithCancel(context.Background())
		cancel()

		err := NewRepositories(client).ParameterMappings.Replace(ctx, "draft-1", sampleParameterMappings())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled preserved", err)
		}
		if len(drv.calls) != 0 {
			t.Fatalf("canceled Replace reached the driver: %+v", drv.calls)
		}
	})

	t.Run("parameter_list_context_cancellation_is_preserved", func(t *testing.T) {
		drv := newOrderedFakeDriver()
		drv.queryErr = context.DeadlineExceeded
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		_, err := NewRepositories(client).ParameterMappings.List(context.Background(), "draft-1")
		if !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("error = %v, want context.DeadlineExceeded preserved", err)
		}
	})

	t.Run("output_replace_delete_connectivity_failure", func(t *testing.T) {
		drv := newOrderedFakeDriver()
		drv.execErr = errors.New("dial tcp 127.0.0.1:5432: connect: connection refused")
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		err := NewRepositories(client).OutputMappings.Replace(context.Background(), "draft-1", sampleOutputMappings())
		assertDatabaseUnavailableWithoutLeak(t, err, "127.0.0.1")
		if len(drv.calls) != 1 || drv.calls[0].kind != "exec" {
			t.Fatalf("failed delete should not proceed to insert: %+v", drv.calls)
		}
	})

	t.Run("output_replace_insert_context_cancellation_is_preserved", func(t *testing.T) {
		drv := newOrderedFakeDriver()
		drv.queryErr = context.Canceled
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		err := NewRepositories(client).OutputMappings.Replace(context.Background(), "draft-1", sampleOutputMappings())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled preserved", err)
		}
		if len(drv.calls) != 2 {
			t.Fatalf("insert failure calls = %d, want delete then insert", len(drv.calls))
		}
	})

	t.Run("output_list_connectivity_failure", func(t *testing.T) {
		drv := newOrderedFakeDriver()
		drv.queryErr = errors.New("dial tcp 127.0.0.1:5432: connect: connection refused")
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		_, err := NewRepositories(client).OutputMappings.List(context.Background(), "draft-1")
		assertDatabaseUnavailableWithoutLeak(t, err, "127.0.0.1")
	})

	t.Run("parameter_replace_ent_validation_error_is_not_reclassified", func(t *testing.T) {
		drv := newOrderedFakeDriver()
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		invalid := []domain.ParameterMapping{{Name: "", Location: domain.LocationQuery, TargetField: "x"}}
		err := NewRepositories(client).ParameterMappings.Replace(context.Background(), "draft-1", invalid)
		if !generated.IsValidationError(err) {
			t.Fatalf("error = %v, want Ent ValidationError", err)
		}
		if len(drv.calls) != 1 || drv.calls[0].kind != "exec" {
			t.Fatalf("validation failure should stop after delete before insert: %+v", drv.calls)
		}
	})

	t.Run("output_replace_ent_validation_error_is_not_reclassified", func(t *testing.T) {
		drv := newOrderedFakeDriver()
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		invalid := []domain.OutputMapping{{FieldPath: "", Hidden: true}}
		err := NewRepositories(client).OutputMappings.Replace(context.Background(), "draft-1", invalid)
		if !generated.IsValidationError(err) {
			t.Fatalf("error = %v, want Ent ValidationError", err)
		}
		if len(drv.calls) != 1 || drv.calls[0].kind != "exec" {
			t.Fatalf("validation failure should stop after delete before insert: %+v", drv.calls)
		}
	})
}

func assertDatabaseUnavailableWithoutLeak(t *testing.T, err error, forbidden string) {
	t.Helper()
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("error type = %T, want *domain.GatewayError: %v", err, err)
	}
	if gatewayErr.Code != domain.CodeDatabaseUnavailable {
		t.Fatalf("error code = %q, want %q", gatewayErr.Code, domain.CodeDatabaseUnavailable)
	}
	if strings.Contains(gatewayErr.Message, forbidden) || strings.Contains(gatewayErr.Message, "dial tcp") {
		t.Fatalf("mapped error leaked connection details: %q", gatewayErr.Message)
	}
}

func TestUnitOfWorkProvidesMappingRepositories(t *testing.T) {
	drv := newOrderedFakeDriver()
	client := generated.NewClient(generated.Driver(drv))
	defer func() { _ = client.Close() }()

	uow := NewUnitOfWork(client)
	ctx := context.Background()
	err := uow.Within(ctx, func(repos ports.Repositories) error {
		if repos.ParameterMappings == nil || repos.OutputMappings == nil {
			return errors.New("mapping repositories missing from UnitOfWork bundle")
		}
		if err := repos.ParameterMappings.Replace(ctx, "draft-tx", sampleParameterMappings()); err != nil {
			return err
		}
		return repos.OutputMappings.Replace(ctx, "draft-tx", sampleOutputMappings())
	})
	if err != nil {
		t.Fatalf("Within returned error: %v", err)
	}
	if len(drv.calls) != 4 {
		t.Fatalf("Within issued %d driver calls, want 4 (delete+insert per repository): %+v", len(drv.calls), drv.calls)
	}
	wantKinds := []string{"exec", "query", "exec", "query"}
	for i, want := range wantKinds {
		if drv.calls[i].kind != want {
			t.Fatalf("call %d kind = %q, want %q: %+v", i, drv.calls[i].kind, want, drv.calls)
		}
		if !containsArg(drv.calls[i].args, "draft-tx") {
			t.Fatalf("call %d args = %v, missing draft-tx", i, drv.calls[i].args)
		}
	}
}
