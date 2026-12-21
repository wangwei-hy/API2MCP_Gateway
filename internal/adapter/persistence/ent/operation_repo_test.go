package ent

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"entgo.io/ent/dialect"
	entsql "entgo.io/ent/dialect/sql"
	generated "github.com/api2mcp/gateway/ent"
	"github.com/api2mcp/gateway/internal/domain"
)

// recordedStatement captures one SQL statement issued through the test dialect
// driver so tests can assert what CreateBatch persisted without a PostgreSQL
// instance.
type recordedStatement struct {
	query string
	args  []any
}

// fakeSQLDriver is a minimal dialect.Driver that records Exec and Query calls
// and never touches the network or PostgreSQL. Query installs a zero-row
// ColumnScanner because generated Operation.CreateBulk only reads back RETURNING
// ids, which are already supplied by the repository.
type fakeSQLDriver struct {
	dialectName string
	execs       []recordedStatement
	queries     []recordedStatement
	execErr     error
	queryErr    error
}

var _ dialect.Driver = (*fakeSQLDriver)(nil)

func newFakeSQLDriver() *fakeSQLDriver {
	return &fakeSQLDriver{dialectName: dialect.Postgres}
}

func (d *fakeSQLDriver) Dialect() string { return d.dialectName }

func (d *fakeSQLDriver) Close() error { return nil }

func (d *fakeSQLDriver) Tx(context.Context) (dialect.Tx, error) {
	return dialect.NopTx(d), nil
}

func (d *fakeSQLDriver) Exec(_ context.Context, query string, args, v any) error {
	argv, _ := args.([]any)
	d.execs = append(d.execs, recordedStatement{query: query, args: append([]any(nil), argv...)})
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

func (d *fakeSQLDriver) Query(_ context.Context, query string, args, v any) error {
	argv, _ := args.([]any)
	d.queries = append(d.queries, recordedStatement{query: query, args: append([]any(nil), argv...)})
	if d.queryErr != nil {
		return d.queryErr
	}
	rows, ok := v.(*entsql.Rows)
	if !ok {
		return fmt.Errorf("unexpected Query target type %T", v)
	}
	*rows = entsql.Rows{ColumnScanner: &fakeColumnScanner{}}
	return nil
}

type fakeSQLResult struct{}

func (fakeSQLResult) LastInsertId() (int64, error) { return 0, nil }
func (fakeSQLResult) RowsAffected() (int64, error) { return 0, nil }

// fakeColumnScanner is an empty result set used for RETURNING "id" queries.
type fakeColumnScanner struct {
	closed bool
}

func (s *fakeColumnScanner) Close() error {
	s.closed = true
	return nil
}

func (s *fakeColumnScanner) ColumnTypes() ([]*sql.ColumnType, error) { return nil, nil }
func (s *fakeColumnScanner) Columns() ([]string, error)              { return []string{"id"}, nil }
func (s *fakeColumnScanner) Err() error                              { return nil }
func (s *fakeColumnScanner) Next() bool                              { return false }
func (s *fakeColumnScanner) NextResultSet() bool                     { return false }
func (s *fakeColumnScanner) Scan(...any) error                       { return nil }

// argText renders one SQL argument for substring assertions. JSON columns are
// passed as json.RawMessage/[]byte, while scalars are passed as-is.
func argText(arg any) string {
	switch v := arg.(type) {
	case nil:
		return ""
	case string:
		return v
	case []byte:
		return string(v)
	case json.RawMessage:
		return string(v)
	case fmt.Stringer:
		return v.String()
	default:
		return fmt.Sprint(v)
	}
}

func countArg(args []any, want string) int {
	n := 0
	for _, arg := range args {
		if argText(arg) == want {
			n++
		}
	}
	return n
}

func containsArg(args []any, want string) bool {
	return countArg(args, want) > 0
}

func absentArg(args []any, forbidden string) bool {
	return countArg(args, forbidden) == 0
}

func sampleBatchOperations() []domain.Operation {
	return []domain.Operation{
		{
			ID:            "op-1",
			SpecVersionID: "stale-spec-should-be-ignored",
			Path:          "/pets",
			Method:        "GET",
			OperationID:   "listPets",
			Summary:       "List pets",
			Description:   "List every pet",
			Parameters: []domain.Parameter{
				{Name: "limit", In: domain.InQuery, Required: false, Description: "page size"},
			},
			Responses:   []domain.ResponseInfo{{Status: "200", Description: "ok", SchemaRef: "#/components/schemas/Pet"}},
			Security:    []domain.SecurityRequirement{{Scheme: "api_key", Scopes: []string{"read"}}},
			Deprecated:  false,
			CountKey:    "GET /pets",
			Unsupported: []domain.DiagnosticReason{domain.ReasonRemoteRef},
		},
		{
			ID:            "op-2",
			SpecVersionID: "stale-spec-should-be-ignored",
			Path:          "/pets/{id}",
			Method:        "POST",
			OperationID:   "createPet",
			Summary:       "Create pet",
			Description:   "Create one pet",
			RequestBody:   &domain.RequestBodyInfo{MediaType: "application/json", SchemaRef: "#/components/schemas/Pet", Supported: true},
			Deprecated:    true,
			CountKey:      "POST /pets/{id}",
			Unsupported:   []domain.DiagnosticReason{domain.ReasonSensitiveParameterName},
		},
	}
}

func TestOperationRepositoryCreateBatchWithEmptySliceIsNoop(t *testing.T) {
	drv := newFakeSQLDriver()
	client := generated.NewClient(generated.Driver(drv))
	defer func() { _ = client.Close() }()

	repos := NewRepositories(client)
	ctx := context.Background()
	for _, ops := range [][]domain.Operation{nil, {}} {
		if err := repos.Operations.CreateBatch(ctx, "spec-1", ops); err != nil {
			t.Fatalf("CreateBatch(empty) returned error: %v", err)
		}
		if len(drv.execs) != 0 || len(drv.queries) != 0 {
			t.Fatalf("CreateBatch(empty) issued SQL: execs=%d queries=%d", len(drv.execs), len(drv.queries))
		}
	}
}

func TestOperationRepositoryCreateBatchInsertsAllRowsForSpecVersion(t *testing.T) {
	drv := newFakeSQLDriver()
	client := generated.NewClient(generated.Driver(drv))
	defer func() { _ = client.Close() }()

	repos := NewRepositories(client)
	ops := sampleBatchOperations()
	if err := repos.Operations.CreateBatch(context.Background(), "spec-arg", ops); err != nil {
		t.Fatalf("CreateBatch returned error: %v", err)
	}

	if len(drv.execs) != 0 {
		t.Fatalf("CreateBatch used Exec %d times, want 0 (Postgres bulk insert uses Query RETURNING)", len(drv.execs))
	}
	if len(drv.queries) != 1 {
		t.Fatalf("CreateBatch issued %d queries, want 1 batch insert", len(drv.queries))
	}
	stmt := drv.queries[0]
	if !strings.Contains(stmt.query, `INSERT INTO "operations"`) {
		t.Fatalf("batch query = %q, want INSERT INTO \"operations\"", stmt.query)
	}
	if !strings.Contains(stmt.query, `"spec_version_id"`) {
		t.Fatalf("batch query = %q, missing spec_version_id column", stmt.query)
	}
	if !strings.Contains(stmt.query, `RETURNING "id"`) {
		t.Fatalf("batch query = %q, want RETURNING \"id\"", stmt.query)
	}

	if got := countArg(stmt.args, "spec-arg"); got != len(ops) {
		t.Fatalf("spec-arg appears %d times in args, want %d (one per operation)", got, len(ops))
	}
	if !absentArg(stmt.args, "stale-spec-should-be-ignored") {
		t.Fatalf("per-operation SpecVersionID leaked into args: %v", stmt.args)
	}
	for _, want := range []string{
		"op-1", "op-2",
		"/pets", "/pets/{id}",
		"GET", "POST",
		"listPets", "createPet",
		"List pets", "Create pet",
		"List every pet", "Create one pet",
		"GET /pets", "POST /pets/{id}",
	} {
		if !containsArg(stmt.args, want) {
			t.Errorf("batch insert args missing %q: %v", want, stmt.args)
		}
	}

	parametersJSON, err := json.Marshal(parametersToEnt(ops[0].Parameters))
	if err != nil {
		t.Fatalf("marshal expected parameters: %v", err)
	}
	if !containsArg(stmt.args, string(parametersJSON)) {
		t.Errorf("batch insert args missing parameters JSON %s", parametersJSON)
	}
	requestBodyJSON, err := json.Marshal(requestBodyToEnt(ops[1].RequestBody))
	if err != nil {
		t.Fatalf("marshal expected request body: %v", err)
	}
	if !containsArg(stmt.args, string(requestBodyJSON)) {
		t.Errorf("batch insert args missing request_body JSON %s", requestBodyJSON)
	}
	unsupportedJSON, err := json.Marshal(diagnosticReasonsToStrings(ops[0].Unsupported))
	if err != nil {
		t.Fatalf("marshal expected unsupported markers: %v", err)
	}
	if !containsArg(stmt.args, string(unsupportedJSON)) {
		t.Errorf("batch insert args missing unsupported JSON %s", unsupportedJSON)
	}
}

func TestOperationRepositoryCreateBatchRequiresDatabase(t *testing.T) {
	err := NewRepositories(nil).Operations.CreateBatch(context.Background(), "spec-1", sampleBatchOperations())
	if err == nil {
		t.Fatal("CreateBatch with nil client returned nil error")
	}
	var gatewayErr *domain.GatewayError
	if !errors.As(err, &gatewayErr) {
		t.Fatalf("CreateBatch error type = %T, want *domain.GatewayError: %v", err, err)
	}
	if gatewayErr.Code != domain.CodeDatabaseUnavailable {
		t.Fatalf("CreateBatch error code = %q, want %q", gatewayErr.Code, domain.CodeDatabaseUnavailable)
	}
}

func TestOperationRepositoryCreateBatchMapsErrors(t *testing.T) {
	t.Run("connectivity_failure_becomes_database_unavailable", func(t *testing.T) {
		drv := newFakeSQLDriver()
		drv.queryErr = errors.New("dial tcp 127.0.0.1:5432: connect: connection refused")
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		err := NewRepositories(client).Operations.CreateBatch(context.Background(), "spec-1", sampleBatchOperations())
		var gatewayErr *domain.GatewayError
		if !errors.As(err, &gatewayErr) {
			t.Fatalf("error type = %T, want *domain.GatewayError: %v", err, err)
		}
		if gatewayErr.Code != domain.CodeDatabaseUnavailable {
			t.Fatalf("error code = %q, want %q", gatewayErr.Code, domain.CodeDatabaseUnavailable)
		}
		if strings.Contains(gatewayErr.Message, "127.0.0.1") || strings.Contains(gatewayErr.Message, "dial tcp") {
			t.Fatalf("mapped error leaked connection details: %q", gatewayErr.Message)
		}
	})

	t.Run("context_cancellation_is_preserved", func(t *testing.T) {
		drv := newFakeSQLDriver()
		drv.queryErr = context.Canceled
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		err := NewRepositories(client).Operations.CreateBatch(context.Background(), "spec-1", sampleBatchOperations())
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("error = %v, want context.Canceled preserved", err)
		}
	})

	t.Run("ent_validation_error_is_not_reclassified", func(t *testing.T) {
		drv := newFakeSQLDriver()
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		invalid := []domain.Operation{{ID: "op-1", Method: "GET", CountKey: "GET /"}}
		err := NewRepositories(client).Operations.CreateBatch(context.Background(), "spec-1", invalid)
		if !generated.IsValidationError(err) {
			t.Fatalf("error = %v, want Ent ValidationError", err)
		}
		if len(drv.queries) != 0 || len(drv.execs) != 0 {
			t.Fatalf("validation failure reached the driver: queries=%d execs=%d", len(drv.queries), len(drv.execs))
		}
	})

	t.Run("missing_spec_version_id_is_rejected", func(t *testing.T) {
		drv := newFakeSQLDriver()
		client := generated.NewClient(generated.Driver(drv))
		defer func() { _ = client.Close() }()

		err := NewRepositories(client).Operations.CreateBatch(context.Background(), "", sampleBatchOperations())
		if !generated.IsValidationError(err) {
			t.Fatalf("error = %v, want Ent ValidationError for empty spec_version_id", err)
		}
		if len(drv.queries) != 0 || len(drv.execs) != 0 {
			t.Fatalf("validation failure reached the driver: queries=%d execs=%d", len(drv.queries), len(drv.execs))
		}
	})
}

func TestOperationToEntSetsSpecVersionIDAndRoundTrips(t *testing.T) {
	op := domain.Operation{
		ID:            "op-9",
		SpecVersionID: "spec-9",
		Path:          "/pets/{petId}",
		Method:        "PATCH",
		OperationID:   "updatePet",
		Summary:       "Update pet",
		Description:   "Update one pet",
		Parameters: []domain.Parameter{
			{Name: "petId", In: domain.InPath, SchemaRef: "#/components/schemas/Id", Required: true, Description: "pet id"},
			{Name: "trace", In: domain.InHeader, Required: false, Unsupported: true},
		},
		RequestBody: &domain.RequestBodyInfo{MediaType: "application/json", SchemaRef: "#/components/schemas/Pet", Supported: true},
		Responses: []domain.ResponseInfo{
			{Status: "200", Description: "updated", SchemaRef: "#/components/schemas/Pet"},
		},
		Security: []domain.SecurityRequirement{
			{Scheme: "oauth", Scopes: []string{"pets:write"}},
		},
		Deprecated:  true,
		CountKey:    "PATCH /pets/{petId}",
		Unsupported: []domain.DiagnosticReason{domain.ReasonRemoteRef, domain.ReasonNonJSONBody},
	}

	e := operationToEnt(op)
	if e.SpecVersionID != "spec-9" {
		t.Fatalf("operationToEnt SpecVersionID = %q, want %q", e.SpecVersionID, "spec-9")
	}
	out := operationFromEnt(e)
	if !reflect.DeepEqual(out, op) {
		t.Fatalf("operationToEnt/operationFromEnt round trip mismatch:\nin  =%+v\nout =%+v", op, out)
	}
}
