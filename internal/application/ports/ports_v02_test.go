package ports_test

import (
	"context"
	"go/parser"
	"go/token"
	"reflect"
	"strings"
	"testing"

	"github.com/api2mcp/gateway/internal/application/ports"
	"github.com/api2mcp/gateway/internal/domain"
)

var (
	_ ports.ApiServiceRepository       = (*stubServices)(nil)
	_ ports.SpecVersionRepository      = (*stubSpecs)(nil)
	_ ports.OperationRepository        = (*stubOperations)(nil)
	_ ports.ToolRepository             = (*stubTools)(nil)
	_ ports.ParameterMappingRepository = (*stubParameterMappings)(nil)
	_ ports.OutputMappingRepository    = (*stubOutputMappings)(nil)
	_ ports.McpServerRepository        = (*stubServers)(nil)
	_ ports.UnitOfWork                 = (*stubUnitOfWork)(nil)
	_ ports.AuthorizationPolicy        = ports.NoopAuthorizationPolicy{}
)

// The stubs below only exist to prove that the v0.2 repository interfaces can
// be implemented without importing any adapter or Ent type. Methods panic
// because no stub method is invoked in these contract tests.
type stubServices struct{}

func (*stubServices) Create(context.Context, *domain.ApiService) error { panic("unused") }
func (*stubServices) Get(context.Context, string) (*domain.ApiService, error) {
	panic("unused")
}
func (*stubServices) List(context.Context, ports.ListQuery) ([]domain.ApiService, int, error) {
	panic("unused")
}
func (*stubServices) Update(context.Context, *domain.ApiService) error { panic("unused") }
func (*stubServices) UpdateActiveCredential(context.Context, *domain.ApiService) error {
	panic("unused")
}
func (*stubServices) Delete(context.Context, string) error { panic("unused") }

type stubSpecs struct{}

func (*stubSpecs) Create(context.Context, *domain.SpecVersion) error { panic("unused") }
func (*stubSpecs) Get(context.Context, string) (*domain.SpecVersion, error) {
	panic("unused")
}
func (*stubSpecs) List(context.Context, string) ([]domain.SpecVersion, error) {
	panic("unused")
}
func (*stubSpecs) Exists(context.Context, string, string) (bool, error) { panic("unused") }
func (*stubSpecs) References(context.Context, string) ([]ports.Reference, error) {
	panic("unused")
}

type stubOperations struct{}

func (*stubOperations) List(context.Context, string, ports.OperationFilter, ports.Page) ([]domain.Operation, int, error) {
	panic("unused")
}
func (*stubOperations) Get(context.Context, string) (*domain.Operation, error) {
	panic("unused")
}
func (*stubOperations) CreateBatch(context.Context, string, []domain.Operation) error {
	panic("unused")
}

type stubTools struct{}

func (*stubTools) CreateDraft(context.Context, *domain.ToolDraft) error { panic("unused") }
func (*stubTools) GetDraft(context.Context, string) (*domain.ToolDraft, error) {
	panic("unused")
}
func (*stubTools) ListDrafts(context.Context, ports.DraftFilter, ports.Page) ([]domain.ToolDraft, int, error) {
	panic("unused")
}
func (*stubTools) UpdateDraft(context.Context, *domain.ToolDraft) error { panic("unused") }
func (*stubTools) DeleteDraft(context.Context, string) error            { panic("unused") }
func (*stubTools) ExistsByName(context.Context, string, string) (bool, error) {
	panic("unused")
}
func (*stubTools) CreatePublishedVersion(context.Context, *domain.PublishedToolVersion) error {
	panic("unused")
}
func (*stubTools) LatestPublished(context.Context, string) (*domain.PublishedToolVersion, error) {
	panic("unused")
}
func (*stubTools) References(context.Context, string) ([]ports.Reference, error) {
	panic("unused")
}

type stubParameterMappings struct{}

func (*stubParameterMappings) List(context.Context, string) ([]domain.ParameterMapping, error) {
	panic("unused")
}
func (*stubParameterMappings) Replace(context.Context, string, []domain.ParameterMapping) error {
	panic("unused")
}

type stubOutputMappings struct{}

func (*stubOutputMappings) List(context.Context, string) ([]domain.OutputMapping, error) {
	panic("unused")
}
func (*stubOutputMappings) Replace(context.Context, string, []domain.OutputMapping) error {
	panic("unused")
}

type stubServers struct{}

func (*stubServers) Create(context.Context, *domain.McpServer) error { panic("unused") }
func (*stubServers) Get(context.Context, string) (*domain.McpServer, error) {
	panic("unused")
}
func (*stubServers) GetByEndpoint(context.Context, string) (*domain.McpServer, error) {
	panic("unused")
}
func (*stubServers) List(context.Context, ports.Page) ([]domain.McpServer, int, error) {
	panic("unused")
}
func (*stubServers) ExistsByName(context.Context, string) (bool, error)     { panic("unused") }
func (*stubServers) ExistsByEndpoint(context.Context, string) (bool, error) { panic("unused") }
func (*stubServers) Update(context.Context, *domain.McpServer) error        { panic("unused") }
func (*stubServers) Delete(context.Context, string) error                   { panic("unused") }
func (*stubServers) Associate(context.Context, string, string) error        { panic("unused") }
func (*stubServers) ExistsNameInServer(context.Context, string, string) (bool, error) {
	panic("unused")
}
func (*stubServers) Associations(context.Context, string) ([]domain.ServerToolAssociation, error) {
	panic("unused")
}
func (*stubServers) DissolveOnDisable(context.Context, string) error { panic("unused") }

type stubUnitOfWork struct{}

func (*stubUnitOfWork) Within(context.Context, func(ports.Repositories) error) error {
	panic("unused")
}

func TestRepositoryPortsExposeRequiredQueries(t *testing.T) {
	toolRepo := reflect.TypeOf((*ports.ToolRepository)(nil)).Elem()
	if _, ok := toolRepo.MethodByName("GetDraft"); !ok {
		t.Fatal("ToolRepository must expose GetDraft")
	}
	if _, ok := toolRepo.MethodByName("References"); !ok {
		t.Fatal("ToolRepository must expose References")
	}

	serverRepo := reflect.TypeOf((*ports.McpServerRepository)(nil)).Elem()
	if _, ok := serverRepo.MethodByName("ExistsNameInServer"); !ok {
		t.Fatal("McpServerRepository must expose ExistsNameInServer")
	}
	if _, ok := serverRepo.MethodByName("Associate"); !ok {
		t.Fatal("McpServerRepository must expose Associate")
	}
	if _, ok := serverRepo.MethodByName("Associations"); !ok {
		t.Fatal("McpServerRepository must expose Associations")
	}

	ctxType := reflect.TypeOf((*context.Context)(nil)).Elem()
	opRepo := reflect.TypeOf((*ports.OperationRepository)(nil)).Elem()
	createBatch, ok := opRepo.MethodByName("CreateBatch")
	if !ok {
		t.Fatal("OperationRepository must expose CreateBatch for import persistence")
	}
	errorType := reflect.TypeOf((*error)(nil)).Elem()
	stringType := reflect.TypeOf("")
	opsType := reflect.TypeOf([]domain.Operation(nil))
	if createBatch.Type.NumIn() != 3 || createBatch.Type.NumOut() != 1 ||
		createBatch.Type.In(0) != ctxType || createBatch.Type.In(1) != stringType ||
		createBatch.Type.In(2) != opsType || createBatch.Type.Out(0) != errorType {
		t.Fatalf("OperationRepository.CreateBatch signature = %v, want func(context.Context, string, []domain.Operation) error", createBatch.Type)
	}
	reposType := reflect.TypeOf(ports.Repositories{})
	opsField, ok := reposType.FieldByName("Operations")
	if !ok || opsField.Type != opRepo {
		t.Fatalf("ports.Repositories.Operations = %v, want ports.OperationRepository", opsField.Type)
	}

	paramRepo := reflect.TypeOf((*ports.ParameterMappingRepository)(nil)).Elem()
	paramList, ok := paramRepo.MethodByName("List")
	if !ok {
		t.Fatal("ParameterMappingRepository must expose List")
	}
	paramMappingsType := reflect.TypeOf([]domain.ParameterMapping(nil))
	if paramList.Type.NumIn() != 2 || paramList.Type.NumOut() != 2 ||
		paramList.Type.In(0) != ctxType || paramList.Type.In(1) != stringType ||
		paramList.Type.Out(0) != paramMappingsType || paramList.Type.Out(1) != errorType {
		t.Fatalf("ParameterMappingRepository.List signature = %v, want func(context.Context, string) ([]domain.ParameterMapping, error)", paramList.Type)
	}
	paramReplace, ok := paramRepo.MethodByName("Replace")
	if !ok {
		t.Fatal("ParameterMappingRepository must expose Replace")
	}
	if paramReplace.Type.NumIn() != 3 || paramReplace.Type.NumOut() != 1 ||
		paramReplace.Type.In(0) != ctxType || paramReplace.Type.In(1) != stringType ||
		paramReplace.Type.In(2) != paramMappingsType || paramReplace.Type.Out(0) != errorType {
		t.Fatalf("ParameterMappingRepository.Replace signature = %v, want func(context.Context, string, []domain.ParameterMapping) error", paramReplace.Type)
	}

	outputRepo := reflect.TypeOf((*ports.OutputMappingRepository)(nil)).Elem()
	outputList, ok := outputRepo.MethodByName("List")
	if !ok {
		t.Fatal("OutputMappingRepository must expose List")
	}
	outputMappingsType := reflect.TypeOf([]domain.OutputMapping(nil))
	if outputList.Type.NumIn() != 2 || outputList.Type.NumOut() != 2 ||
		outputList.Type.In(0) != ctxType || outputList.Type.In(1) != stringType ||
		outputList.Type.Out(0) != outputMappingsType || outputList.Type.Out(1) != errorType {
		t.Fatalf("OutputMappingRepository.List signature = %v, want func(context.Context, string) ([]domain.OutputMapping, error)", outputList.Type)
	}
	outputReplace, ok := outputRepo.MethodByName("Replace")
	if !ok {
		t.Fatal("OutputMappingRepository must expose Replace")
	}
	if outputReplace.Type.NumIn() != 3 || outputReplace.Type.NumOut() != 1 ||
		outputReplace.Type.In(0) != ctxType || outputReplace.Type.In(1) != stringType ||
		outputReplace.Type.In(2) != outputMappingsType || outputReplace.Type.Out(0) != errorType {
		t.Fatalf("OutputMappingRepository.Replace signature = %v, want func(context.Context, string, []domain.OutputMapping) error", outputReplace.Type)
	}

	paramField, ok := reposType.FieldByName("ParameterMappings")
	if !ok || paramField.Type != paramRepo {
		t.Fatalf("ports.Repositories.ParameterMappings missing or wrong type: %v", paramField.Type)
	}
	outputField, ok := reposType.FieldByName("OutputMappings")
	if !ok || outputField.Type != outputRepo {
		t.Fatalf("ports.Repositories.OutputMappings missing or wrong type: %v", outputField.Type)
	}

	uow := reflect.TypeOf((*ports.UnitOfWork)(nil)).Elem()
	m, ok := uow.MethodByName("Within")
	if !ok {
		t.Fatal("UnitOfWork must expose Within")
	}
	if m.Type.NumIn() != 2 || m.Type.NumOut() != 1 ||
		m.Type.In(0) != ctxType || m.Type.In(1).Kind() != reflect.Func || m.Type.Out(0) != errorType {
		t.Fatalf("UnitOfWork.Within signature = %v, want func(context.Context, func(ports.Repositories) error) error", m.Type)
	}
	fnType := m.Type.In(1)
	if fnType.NumIn() != 1 || fnType.In(0) != reposType || fnType.NumOut() != 1 || fnType.Out(0) != errorType {
		t.Fatalf("UnitOfWork.Within callback = %v, want func(ports.Repositories) error", fnType)
	}
}

func TestRepositoryPortSignaturesUseOnlyDomainAndStdlib(t *testing.T) {
	interfaces := []reflect.Type{
		reflect.TypeOf((*ports.ApiServiceRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.SpecVersionRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.OperationRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.ToolRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.ParameterMappingRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.OutputMappingRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.McpServerRepository)(nil)).Elem(),
		reflect.TypeOf((*ports.UnitOfWork)(nil)).Elem(),
		reflect.TypeOf((*ports.AuthorizationPolicy)(nil)).Elem(),
	}
	ctxType := reflect.TypeOf((*context.Context)(nil)).Elem()

	for _, iface := range interfaces {
		for i := 0; i < iface.NumMethod(); i++ {
			method := iface.Method(i)
			if method.Type.NumIn() == 0 || method.Type.In(0) != ctxType {
				t.Errorf("%s.%s must take context.Context as first parameter", iface.Name(), method.Name)
			}
			for in := 0; in < method.Type.NumIn(); in++ {
				if pkg := method.Type.In(in).PkgPath(); pkg != "" {
					assertNeutralPackage(t, iface.Name()+"."+method.Name, pkg)
				}
			}
			for out := 0; out < method.Type.NumOut(); out++ {
				if pkg := method.Type.Out(out).PkgPath(); pkg != "" {
					assertNeutralPackage(t, iface.Name()+"."+method.Name, pkg)
				}
			}
		}
	}
}

func assertNeutralPackage(t *testing.T, owner, pkg string) {
	t.Helper()
	if strings.Contains(pkg, "/adapter/") || strings.Contains(pkg, "/ent") {
		t.Fatalf("%s leaks non-neutral package %q", owner, pkg)
	}
	switch {
	case pkg == "context",
		pkg == "time",
		pkg == "github.com/api2mcp/gateway/internal/domain",
		pkg == "github.com/api2mcp/gateway/internal/application/ports":
	default:
		t.Fatalf("%s uses unexpected named package %q", owner, pkg)
	}
}

func TestPortsPackageImportsAreNeutral(t *testing.T) {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "ports.go", nil, parser.ImportsOnly)
	if err != nil {
		t.Fatalf("parse ports.go: %v", err)
	}
	for _, imp := range file.Imports {
		path := strings.Trim(imp.Path.Value, `"`)
		switch path {
		// "time" is required by v0.3 ports.Clock, NetworkConfig and
		// AuditQuery, all of which stay standard-library only (T-V03-04).
		case "context", "time", "github.com/api2mcp/gateway/internal/domain":
		default:
			t.Errorf("ports.go imports disallowed package %q", path)
		}
	}
}

func TestNoopAuthorizationPolicyNeverBlocks(t *testing.T) {
	var policy ports.AuthorizationPolicy = ports.NoopAuthorizationPolicy{}
	allowed, err := policy.Check(context.Background(), ports.SubjectPlaceholder{ID: "placeholder"}, ports.Action("tools/call"))
	if err != nil {
		t.Fatalf("no-op policy returned error: %v", err)
	}
	if !allowed {
		t.Fatal("no-op policy must allow v0.2 calls")
	}

	// Even a canceled context is not turned into a fabricated policy denial.
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	allowed, err = policy.Check(canceled, ports.SubjectPlaceholder{}, ports.Action("test"))
	if err != nil || !allowed {
		t.Fatalf("no-op policy on canceled ctx = (%v, %v), want (true, nil)", allowed, err)
	}
}

func TestPortValueTypesAreNeutral(t *testing.T) {
	// These compile-time shapes pin the helper types used by repository
	// signatures so v0.3 authorization work cannot silently replace them with
	// an adapter-specific subject or action type.
	var _ ports.Page = ports.Page{Offset: 1, Limit: 20}
	var _ ports.ListQuery = ports.ListQuery{Search: "pet", Status: domain.ServiceStatusActive}
	var _ ports.OperationFilter = ports.OperationFilter{Search: "pet", Method: "GET", UnsupportedOnly: true}
	var _ ports.DraftFilter = ports.DraftFilter{ServerID: "s", SpecVersionID: "v", OperationID: "o", Status: domain.ToolStatusDraft, Search: "pet"}
	var _ ports.Reference = ports.Reference{Kind: "tool_draft", ID: "d1", Name: "getPet"}
	var _ ports.SubjectPlaceholder = ports.SubjectPlaceholder{ID: "placeholder"}
	var _ ports.Action = ports.Action("tools/call")
}
